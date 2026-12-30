package voice

import (
	"archive/tar"
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What an install downloads: each from its project's own release, and each checked against a pinned SHA-256 (or,
// for a file Hugging Face serves from git, a pinned commit) before it's used. Bumping one means a new hash here.
type asset struct {
	url, sha string
	size     int64 // roughly, for the progress line
}

// Piper's last standalone release. Its macOS archives hold an x86_64 program with the libraries it links missing,
// so only Linux gets Piper; a Mac gets Kokoro instead (kokoro.go).
// ponytail: Piper's maintained successor (OHF-Voice/piper1-gpl) ships Python wheels only; move to it if Drawa ever
// takes Python as a dependency.
var piperReleases = map[string]asset{
	"linux/amd64": {"https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_x86_64.tar.gz", "a50cb45f355b7af1f6d758c1b360717877ba0a398cc8cbe6d2a7a3a26e225992", 26 << 20},
	"linux/arm64": {"https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_aarch64.tar.gz", "fea0fd2d87c54dbc7078d0f878289f404bd4d6eea6e7444a77835d1537ab88eb", 25 << 20},
}

// speech names what this machine installs for spoken replies and how big it is, or "" when there's nothing for it.
func speech() string {
	platform := runtime.GOOS + "/" + runtime.GOARCH
	if _, ok := piperReleases[platform]; ok {
		return "Piper, about 90MB"
	}
	if _, ok := sherpaReleases[platform]; ok {
		return "Kokoro, about 325MB"
	}
	return ""
}

// The voice: Piper's own list (rhasspy/piper-voices), pinned to a commit so the small config can't change under us.
const (
	voiceName   = "en_US-lessac-medium"
	voiceCommit = "2f8dbe0bb0dde986411632bf014a13cdbe6596e7"
	voicePath   = "https://huggingface.co/rhasspy/piper-voices/resolve/" + voiceCommit + "/en/en_US/lessac/medium/" + voiceName
)

var voiceModel = asset{voicePath + ".onnx", "5efe09e69902187827af646e1a6e9d269dee769f9877d17b16b1b46eeaaf019f", 63 << 20}

// whisper.cpp publishes no Linux or macOS programs, so typing builds whisper-cli from its release tag, checked by
// commit. Models are the project's own (ggerganov/whisper.cpp on Hugging Face).
const (
	whisperRepo   = "https://github.com/ggml-org/whisper.cpp"
	whisperTag    = "v1.9.6"
	whisperCommit = "96ec4d9823e9d0211944172da35f9f29134af990"
)

// WhisperModels: base.en is the default (good English, about a second per clip on a recent CPU); tiny.en is for
// slower machines.
var WhisperModels = map[string]asset{
	"base.en": {"https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.en.bin", "a03779c86df3323075f5e796cb2ce5029f00ec8869eee3fdfb897afe36c6d002", 148 << 20},
	"tiny.en": {"https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-tiny.en.bin", "921e4cf8686fdd993dcd081a5da5b6c365bfde1162e72b08d75ac75289920b1f", 78 << 20},
}

// Options say what to install: Speak is Piper and a voice, or Kokoro on a Mac, Typing is whisper.cpp and Model (a
// WhisperModels key, default base.en).
type Options struct {
	Speak, Typing bool
	Model         string
}

// progress is the one install that may run, and how it's going, for GET /api/voice.
var progress struct {
	sync.Mutex
	running   bool
	line, err string
	percent   int
}

var ErrInstalling = errors.New("an install is already running")

// Start runs Install in the background (Settings' button); Status reports how it goes.
func Start(opts Options) error {
	if err := claim(); err != nil {
		return err
	}
	go func() {
		err := install(opts, func(line string) { setLine(line) })
		finish(err)
	}()
	return nil
}

// Install runs in the foreground, printing each step (`drawa --voices-install`).
func Install(opts Options, out io.Writer) error {
	if err := claim(); err != nil {
		return err
	}
	err := install(opts, func(line string) {
		setLine(line)
		fmt.Fprintln(out, "  "+line)
	})
	finish(err)
	return err
}

func claim() error {
	progress.Lock()
	defer progress.Unlock()
	if progress.running {
		return ErrInstalling
	}
	progress.running, progress.line, progress.err = true, "Starting", ""
	return nil
}

func setLine(line string) {
	progress.Lock()
	progress.line = line
	progress.Unlock()
}

func setPercent(percent int) {
	progress.Lock()
	progress.percent = percent
	progress.Unlock()
}

func finish(err error) {
	progress.Lock()
	defer progress.Unlock()
	progress.running, progress.line = false, ""
	if err != nil {
		progress.err = err.Error()
	}
}

func install(opts Options, say func(string)) error {
	if Dir == "" {
		return errors.New("no home folder to install into")
	}
	model := opts.Model
	if model == "" {
		model = "base.en"
	}
	if opts.Typing {
		if _, ok := WhisperModels[model]; !ok {
			return fmt.Errorf("unknown model %q: base.en or tiny.en", model)
		}
	}
	if err := os.MkdirAll(Dir, 0o755); err != nil {
		return err
	}
	if !opts.Speak && !opts.Typing {
		return errors.New("nothing to install")
	}
	if opts.Speak {
		platform, err := runtime.GOOS+"/"+runtime.GOARCH, error(nil)
		if a, ok := piperReleases[platform]; ok {
			err = installPiper(a, say)
		} else if a, ok := sherpaReleases[platform]; ok {
			err = installKokoro(a, say)
		} else {
			say("Spoken replies: the browser's own voices (there are no others for this computer)")
		}
		if err != nil {
			return err
		}
	}
	if opts.Typing {
		if err := installWhisper(model, say); err != nil {
			return err
		}
	}
	say("Done")
	return nil
}

func installPiper(a asset, say func(string)) error {
	if bin, voice := piperPaths(); bin != "" && voice != "" {
		say("Piper and its voice are already installed")
		return nil
	}
	if bin, _ := piperPaths(); bin == "" {
		if err := unpack(a, "Piper", "piper", say); err != nil {
			return err
		}
	}
	voices := filepath.Join(Dir, "voices")
	if err := os.MkdirAll(voices, 0o755); err != nil {
		return err
	}
	cfg, err := fetchSmall(voicePath+".onnx.json", 64<<10)
	if err != nil {
		return fmt.Errorf("the voice's settings: %w", err)
	}
	if !json.Valid(cfg) {
		return errors.New("the voice's settings aren't valid JSON")
	}
	onnx, err := download(voiceModel, "the "+voiceName+" voice", say)
	if err != nil {
		return err
	}
	dest := filepath.Join(voices, voiceName+".onnx")
	// the config last: piperPaths counts a voice only once both are there
	if err := os.Rename(onnx, dest); err != nil {
		return err
	}
	return os.WriteFile(dest+".json", cfg, 0o644)
}

func installWhisper(model string, say func(string)) error {
	dir := filepath.Join(Dir, "whisper")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if bin, _ := whisperPaths(); bin != "" {
		say("whisper-cli found: " + bin)
	} else if err := buildWhisper(dir, say); err != nil {
		return err
	}
	dest := filepath.Join(dir, "ggml-"+model+".bin")
	if _, err := os.Stat(dest); err == nil {
		say("The " + model + " model is already there")
		return nil
	}
	file, err := download(WhisperModels[model], "the "+model+" model", say)
	if err != nil {
		return err
	}
	// one model at a time: whisperPaths takes the first, and the one you just picked is the one you meant
	if old, _ := filepath.Glob(filepath.Join(dir, "ggml-*.bin")); len(old) > 0 {
		for _, f := range old {
			os.Remove(f)
		}
	}
	return os.Rename(file, dest)
}

// buildWhisper clones the pinned tag, checks its commit, and builds only whisper-cli, statically linked so the one
// file can move into Dir.
func buildWhisper(dir string, say func(string)) error {
	var missing []string
	for _, tool := range []string{"git", "cmake"} {
		if _, err := exec.LookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if !haveCompiler() {
		missing = append(missing, "a C++ compiler")
	}
	if len(missing) > 0 {
		hint := "on Debian or Ubuntu: sudo apt install git cmake g++"
		if runtime.GOOS == "darwin" {
			hint = "or install it with Homebrew instead: brew install whisper-cpp"
		}
		return fmt.Errorf("voice typing needs %s to build whisper.cpp (%s)", strings.Join(missing, ", "), hint)
	}
	src, err := os.MkdirTemp("", "drawa-whisper-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(src)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	run := func(step string, name string, args ...string) error {
		say(step)
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = src
		cmd.Env = childEnv("GIT_TERMINAL_PROMPT=0")
		var out buildOutput
		cmd.Stdout, cmd.Stderr = &out, &out
		defer setPercent(0)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %v: %s", step, err, lastLine(out.all))
		}
		return nil
	}
	if err := run("Fetching whisper.cpp "+whisperTag, "git", "clone", "--quiet", "--depth", "1", "--branch", whisperTag, "-c", "advice.detachedHead=false", whisperRepo, "."); err != nil {
		return err
	}
	head, err := exec.CommandContext(ctx, "git", "-C", src, "rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != whisperCommit {
		return fmt.Errorf("whisper.cpp %s isn't the commit Drawa expects (%s): not building it", whisperTag, whisperCommit[:12])
	}
	// no GPU on a Mac: macOS compiles whisper's GPU code when it isn't cached, which held up the words for 6 to 20
	// seconds; the CPU takes under half a second for a sentence, every time
	if err := run("Configuring whisper.cpp", "cmake", "-S", ".", "-B", "build", "-DCMAKE_BUILD_TYPE=Release",
		"-DBUILD_SHARED_LIBS=OFF", "-DGGML_METAL=OFF", "-DWHISPER_BUILD_TESTS=OFF", "-DWHISPER_BUILD_SERVER=OFF", "-DWHISPER_SDL2=OFF"); err != nil {
		return err
	}
	jobs := fmt.Sprint(max(1, runtime.NumCPU()))
	if err := run("Building whisper-cli (a few minutes)", "cmake", "--build", "build", "--config", "Release", "-j", jobs, "--target", "whisper-cli"); err != nil {
		return err
	}
	built := filepath.Join(src, "build", "bin", "whisper-cli")
	data, err := os.ReadFile(built)
	if err != nil {
		return fmt.Errorf("the build made no whisper-cli: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, "whisper-cli"), data, 0o755)
}

// buildOutput keeps a step's output, and passes on how far along cmake says the build is ("[ 42%] Building ...").
type buildOutput struct{ all []byte }

var built = regexp.MustCompile(`\[ *(\d+)%\]`)

func (o *buildOutput) Write(p []byte) (int, error) {
	if marks := built.FindAllSubmatch(p, -1); marks != nil {
		percent, _ := strconv.Atoi(string(marks[len(marks)-1][1]))
		setPercent(min(99, percent))
	}
	o.all = append(o.all, p...)
	return len(p), nil
}

func haveCompiler() bool {
	for _, cc := range []string{"c++", "g++", "clang++"} {
		if _, err := exec.LookPath(cc); err == nil {
			return true
		}
	}
	return false
}

// unpack downloads an archive and moves the one folder it holds to Dir/name, once all of it is there.
func unpack(a asset, what, name string, say func(string)) error {
	archive, err := download(a, what, say)
	if err != nil {
		return err
	}
	defer os.Remove(archive)
	say("Unpacking " + what)
	folder := name + "/"
	if top, ok := strings.CutSuffix(path.Base(a.url), ".tar.bz2"); ok {
		folder = top + "/" // sherpa-onnx's archives hold a folder of their own name
	}
	dest := filepath.Join(Dir, name)
	os.RemoveAll(dest + ".new")
	if err := untar(archive, folder, dest+".new"); err != nil {
		os.RemoveAll(dest + ".new")
		return fmt.Errorf("unpacking %s: %w", what, err)
	}
	os.RemoveAll(dest)
	return os.Rename(dest+".new", dest)
}

// download fetches a into Dir under a temporary name and checks its SHA-256; the caller renames it into place.
func download(a asset, what string, say func(string)) (string, error) {
	say("Downloading " + what)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", what, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: %s", what, resp.Status)
	}
	f, err := os.CreateTemp(Dir, ".download-*")
	if err != nil {
		return "", err
	}
	defer setPercent(0)
	hash := sha256.New()
	counted := &counter{total: a.size, report: func(pct int) { say(fmt.Sprintf("Downloading %s: %d%%", what, pct)) }}
	// a release file far past its expected size isn't the file we pinned: stop reading rather than fill the disk
	body := &stallReader{r: resp.Body, timer: time.AfterFunc(stallTimeout, cancel)}
	_, err = io.Copy(io.MultiWriter(f, hash, counted), io.LimitReader(body, a.size*2+(1<<20)))
	body.timer.Stop()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("downloading %s: no data for %s, giving up", what, stallTimeout)
	}
	f.Close()
	if err == nil && hex.EncodeToString(hash.Sum(nil)) != a.sha {
		err = fmt.Errorf("%s doesn't match its pinned checksum: not installing it", what)
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

type counter struct {
	done, total int64
	last        int
	report      func(int)
}

func (c *counter) Write(p []byte) (int, error) {
	c.done += int64(len(p))
	if c.total > 0 {
		pct := int(min(99, c.done*100/c.total))
		if pct >= c.last+10 {
			c.last = pct - pct%10
			c.report(c.last)
		}
		setPercent(pct)
	}
	return len(p), nil
}

// A download that has stopped coming in is given up, rather than holding the install (and its lock) for ever. Big
// files get no overall deadline, since a slow line can take minutes over one; they're cut off when they stall.
var stallTimeout = time.Minute // (a test makes it short)

var client = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout:   30 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
}}

// stallReader cancels the download (via timer) when no data arrives for stallTimeout.
type stallReader struct {
	r     io.Reader
	timer *time.Timer
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.timer.Reset(stallTimeout)
	}
	return n, err
}

func fetchSmall(url string, limit int64) ([]byte, error) {
	small := *client
	small.Timeout = time.Minute
	resp, err := small.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// maxFile is the most one file in an archive may be: Kokoro's model is 346MB.
const maxFile = 400 << 20

// untar unpacks the entries under prefix from a .tar.gz or .tar.bz2 into dest, without it. Only files, folders,
// symlinks to a file beside them (the .so version links) and hard links are taken; any path that would land outside
// dest, or a file past maxFile, refuses the whole archive. The progress bar follows how much of the archive has been read.
func untar(archive, prefix, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	defer setPercent(0)
	in := bufio.NewReader(io.TeeReader(f, &counter{total: info.Size(), report: func(int) {}}))
	unzipped := bzip2.NewReader(in)
	if magic, _ := in.Peek(3); string(magic) != "BZh" {
		if unzipped, err = gzip.NewReader(in); err != nil {
			return err
		}
	}
	tr := tar.NewReader(unzipped)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		path, err := unpacked(h.Name, prefix, dest)
		if err != nil {
			return err
		}
		if path == "" {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if h.Size > maxFile {
				return fmt.Errorf("%q is too big", h.Name)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode&0o755)|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			out.Close()
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if strings.ContainsAny(h.Linkname, `/\`) || h.Linkname == ".." || h.Linkname == "." {
				return fmt.Errorf("unsafe link %q -> %q", h.Name, h.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, path); err != nil {
				return err
			}
		case tar.TypeLink: // a second name for a file earlier in the archive
			from, err := unpacked(h.Linkname, prefix, dest)
			if err != nil {
				return err
			}
			if from == "" {
				return fmt.Errorf("%q links to %q, which isn't unpacked", h.Name, h.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.Link(from, path); err != nil {
				return err
			}
		}
	}
}

// unpacked is where an archive's entry goes in dest: "" for one outside prefix, an error for one that would leave dest.
func unpacked(name, prefix, dest string) (string, error) {
	rel, ok := strings.CutPrefix(name, prefix)
	if !ok || rel == "" {
		return "", nil
	}
	rel = filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe path %q", name)
	}
	return filepath.Join(dest, rel), nil
}

// Remove deletes everything under Dir; refused while an install runs.
func Remove() error {
	progress.Lock()
	defer progress.Unlock()
	if progress.running {
		return ErrInstalling
	}
	progress.err = ""
	if Dir == "" || filepath.Base(Dir) != "voices" {
		return errors.New("not removing an unexpected folder")
	}
	StopPiper()
	return os.RemoveAll(Dir)
}

// CLI handles `drawa --voices`, `--voices-install [--typing] [--tiny]` and `--voices-remove`; handled is false
// when the arguments name none of them.
func CLI(args []string, out io.Writer) (handled bool, err error) {
	has := func(flag string) bool {
		for _, a := range args {
			if a == flag {
				return true
			}
		}
		return false
	}
	switch {
	case has("--voices-install"):
		opts := Options{Speak: true, Typing: has("--typing"), Model: "base.en"}
		if has("--tiny") {
			opts.Model = "tiny.en"
		}
		fmt.Fprintf(out, "Installing local voices into %s\n", Dir)
		return true, Install(opts, out)
	case has("--voices-remove"):
		if err := Remove(); err != nil {
			return true, err
		}
		fmt.Fprintf(out, "Removed %s\n", Dir)
		return true, nil
	case has("--voices"):
		st := Status()
		yes := map[bool]string{true: "installed", false: "not installed"}
		speech := st.Speech
		if speech == "" {
			speech = "nothing to install for this computer: the browser's own voices speak"
		}
		fmt.Fprintf(out, "Spoken replies: %s (%s)\nVoice typing (whisper.cpp): %s %s\n", yes[st.Speak], speech, yes[st.Typing], st.Model)
		return true, nil
	}
	return false, nil
}
