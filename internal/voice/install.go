package voice

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
// so only Linux gets Piper; a Mac's own voices are already local, and the page plays them.
// ponytail: Piper's maintained successor (OHF-Voice/piper1-gpl) ships Python wheels only; move to it if Drawa ever
// takes Python as a dependency.
var piperReleases = map[string]asset{
	"linux/amd64": {"https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_x86_64.tar.gz", "a50cb45f355b7af1f6d758c1b360717877ba0a398cc8cbe6d2a7a3a26e225992", 26 << 20},
	"linux/arm64": {"https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_aarch64.tar.gz", "fea0fd2d87c54dbc7078d0f878289f404bd4d6eea6e7444a77835d1537ab88eb", 25 << 20},
}

func piperAsset() *asset {
	if a, ok := piperReleases[runtime.GOOS+"/"+runtime.GOARCH]; ok {
		return &a
	}
	return nil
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

// Options say what to install: Speak is Piper and a voice (Linux only), Typing is whisper.cpp and Model (a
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
	if a := piperAsset(); opts.Speak && a != nil {
		if err := installPiper(*a, say); err != nil {
			return err
		}
	} else if opts.Speak {
		say("Spoken replies: this computer's own voices (Piper runs on Linux only)")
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
		archive, err := download(a, "Piper", say)
		if err != nil {
			return err
		}
		defer os.Remove(archive)
		staging := filepath.Join(Dir, "piper.new")
		os.RemoveAll(staging)
		if err := untar(archive, "piper/", staging); err != nil {
			os.RemoveAll(staging)
			return fmt.Errorf("unpacking Piper: %w", err)
		}
		os.RemoveAll(filepath.Join(Dir, "piper"))
		if err := os.Rename(staging, filepath.Join(Dir, "piper")); err != nil {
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
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v: %s", step, err, lastLine(out))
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
	if err := run("Configuring whisper.cpp", "cmake", "-S", ".", "-B", "build", "-DCMAKE_BUILD_TYPE=Release",
		"-DBUILD_SHARED_LIBS=OFF", "-DWHISPER_BUILD_TESTS=OFF", "-DWHISPER_BUILD_SERVER=OFF", "-DWHISPER_SDL2=OFF"); err != nil {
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

func haveCompiler() bool {
	for _, cc := range []string{"c++", "g++", "clang++"} {
		if _, err := exec.LookPath(cc); err == nil {
			return true
		}
	}
	return false
}

// download fetches a into Dir under a temporary name and checks its SHA-256; the caller renames it into place.
func download(a asset, what string, say func(string)) (string, error) {
	say("Downloading " + what)
	resp, err := http.Get(a.url)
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
	hash := sha256.New()
	counted := &counter{total: a.size, report: func(pct int) { say(fmt.Sprintf("Downloading %s: %d%%", what, pct)) }}
	// a release file far past its expected size isn't the file we pinned: stop reading rather than fill the disk
	_, err = io.Copy(io.MultiWriter(f, hash, counted), io.LimitReader(resp.Body, a.size*2+(1<<20)))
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
		if pct := int(min(99, c.done*100/c.total)); pct >= c.last+10 {
			c.last = pct - pct%10
			c.report(c.last)
		}
	}
	return len(p), nil
}

func fetchSmall(url string, limit int64) ([]byte, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// untar unpacks the entries under prefix into dest, without it. Only files, folders and symlinks to a file beside
// them (the .so version links) are taken; any path that would land outside dest refuses the whole archive.
func untar(archive, prefix, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(h.Name, prefix)
		if !ok || rel == "" {
			continue
		}
		rel = filepath.Clean(filepath.FromSlash(rel))
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path %q", h.Name)
		}
		path := filepath.Join(dest, rel)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode&0o755)|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, io.LimitReader(tr, 200<<20))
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
		}
	}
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
		fmt.Fprintf(out, "Spoken replies (Piper): %s %s\nVoice typing (whisper.cpp): %s %s\n", yes[st.Speak], st.Voice, yes[st.Typing], st.Model)
		if !st.CanSpeak {
			fmt.Fprintln(out, "Piper runs on Linux only; this computer's own voices speak replies here.")
		}
		return true, nil
	}
	return false, nil
}
