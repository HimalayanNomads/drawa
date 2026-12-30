package voice

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// inTemp points Dir at a fresh folder for one test.
func inTemp(t *testing.T) string {
	t.Helper()
	was := Dir
	Dir = filepath.Join(t.TempDir(), "voices")
	t.Cleanup(func() { Dir = was })
	return Dir
}

func wav(rate uint32, channels uint16, samples int) []byte {
	b := make([]byte, 44+samples*2*int(channels))
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], channels)
	binary.LittleEndian.PutUint32(b[24:], rate)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	return b
}

func TestValidWav(t *testing.T) {
	cases := map[string]struct {
		data []byte
		ok   bool
	}{
		"16k mono":    {wav(16000, 1, 1600), true},
		"stereo":      {wav(16000, 2, 1600), false},
		"44.1k":       {wav(44100, 1, 1600), false},
		"too long":    {wav(16000, 1, 16000*121), false},
		"not a wav":   {[]byte(strings.Repeat("x", 100)), false},
		"header only": {wav(16000, 1, 0), true},
	}
	for name, c := range cases {
		if got := validWav(c.data); got != c.ok {
			t.Errorf("%s: validWav = %v, want %v", name, got, c.ok)
		}
	}
}

func TestCleanTranscript(t *testing.T) {
	got := cleanTranscript(" [BLANK_AUDIO]\n Hello there.\n (music) How are   you?\n")
	if got != "Hello there. How are you?" {
		t.Errorf("got %q", got)
	}
}

func makeTar(t *testing.T, entries ...*tar.Header) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		body := []byte("content of " + h.Name)
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write(body)
		}
	}
	tw.Close()
	gz.Close()
	path := filepath.Join(t.TempDir(), "a.tar.gz")
	os.WriteFile(path, buf.Bytes(), 0o600)
	return path
}

func TestUntar(t *testing.T) {
	archive := makeTar(t,
		&tar.Header{Name: "piper/", Typeflag: tar.TypeDir, Mode: 0o755},
		&tar.Header{Name: "piper/piper", Typeflag: tar.TypeReg, Mode: 0o755},
		&tar.Header{Name: "piper/espeak-ng-data/en_dict", Typeflag: tar.TypeReg, Mode: 0o644},
		&tar.Header{Name: "piper/libx.so", Typeflag: tar.TypeSymlink, Linkname: "libx.so.1"},
		&tar.Header{Name: "piper/bin/piper2", Typeflag: tar.TypeLink, Linkname: "piper/piper"},
		&tar.Header{Name: "other/skipped", Typeflag: tar.TypeReg, Mode: 0o644},
	)
	dest := filepath.Join(t.TempDir(), "out")
	if err := untar(archive, "piper/", dest); err != nil {
		t.Fatal(err)
	}
	if !executable(filepath.Join(dest, "piper")) {
		t.Error("piper isn't executable")
	}
	if _, err := os.Stat(filepath.Join(dest, "espeak-ng-data", "en_dict")); err != nil {
		t.Error(err)
	}
	if link, _ := os.Readlink(filepath.Join(dest, "libx.so")); link != "libx.so.1" {
		t.Errorf("link = %q", link)
	}
	if !executable(filepath.Join(dest, "bin", "piper2")) {
		t.Error("a hard link was skipped")
	}
	if _, err := os.Stat(filepath.Join(dest, "skipped")); err == nil {
		t.Error("an entry outside the prefix was unpacked")
	}

	for name, h := range map[string]*tar.Header{
		"dotdot path":            {Name: "piper/../../evil", Typeflag: tar.TypeReg, Mode: 0o644},
		"link outside":           {Name: "piper/evil", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"},
		"link abs":               {Name: "piper/evil", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		"hard link outside":      {Name: "piper/evil", Typeflag: tar.TypeLink, Linkname: "piper/../../evil"},
		"hard link not unpacked": {Name: "piper/evil", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"},
	} {
		if err := untar(makeTar(t, h), "piper/", filepath.Join(t.TempDir(), "out")); err == nil {
			t.Errorf("%s: unpacked", name)
		}
	}

	// a file past the limit refuses the archive: cut short, it would be a broken model that looks installed
	big := &tar.Header{Name: "piper/model", Typeflag: tar.TypeReg, Mode: 0o644, Size: maxFile + 1}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tar.NewWriter(gz).WriteHeader(big)
	gz.Close()
	path := filepath.Join(t.TempDir(), "big.tar.gz")
	os.WriteFile(path, buf.Bytes(), 0o600)
	if err := untar(path, "piper/", filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "too big") {
		t.Errorf("a file past the limit: %v", err)
	}
}

// Kokoro's archives are bzip2, which Go reads but can't write: this one holds kokoro/model.onnx.
func TestUntarBzip2(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString("QlpoOTFBWSZTWbxYZx0AADxdkNIAQAH/BAAA5k+eQAQAAEggAHQgp6Taj1Gg00Gh6mQSShk0AABoB/bO+Rs4EWxcEoh6IFzEthrRGeDIewhsmUjdjZguZ7PkjyQjk4iBAUWgE5gdXRCHRtwwN4TPpStViI/i7kinChIXiwzjoA==")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "k.tar.bz2")
	os.WriteFile(path, data, 0o600)
	dest := filepath.Join(t.TempDir(), "out")
	if err := untar(path, "kokoro/", dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "model.onnx")); string(got) != "the model" {
		t.Errorf("unpacked %q", got)
	}
}

func TestDownloadChecksSha(t *testing.T) {
	inTemp(t)
	os.MkdirAll(Dir, 0o755)
	body := []byte("the release file")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	sum := sha256.Sum256(body)
	good := asset{srv.URL, hex.EncodeToString(sum[:]), int64(len(body))}
	path, err := download(good, "test", func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, body) {
		t.Error("wrong content")
	}
	bad := asset{srv.URL, strings.Repeat("0", 64), int64(len(body))}
	if _, err := download(bad, "test", func(string) {}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("mismatch: err = %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(Dir, ".download-*")); len(left) != 1 {
		t.Errorf("the refused download was left behind: %v", left)
	}
}

// A server that stops sending ends the download, and one that's only slow doesn't.
func TestDownloadStalls(t *testing.T) {
	inTemp(t)
	os.MkdirAll(Dir, 0o755)
	was := stallTimeout
	stallTimeout = 200 * time.Millisecond
	t.Cleanup(func() { stallTimeout = was })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 6 {
			w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			if r.URL.Path == "/slow" {
				time.Sleep(stallTimeout / 4)
				continue
			}
			<-r.Context().Done()
			return
		}
	}))
	defer srv.Close()
	if _, err := download(asset{srv.URL + "/stops", "", 6}, "test", func(string) {}); err == nil || !strings.Contains(err.Error(), "giving up") {
		t.Errorf("stalled: err = %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(Dir, ".download-*")); len(left) != 0 {
		t.Errorf("the stalled download was left behind: %v", left)
	}
	sum := sha256.Sum256([]byte("xxxxxx"))
	if _, err := download(asset{srv.URL + "/slow", hex.EncodeToString(sum[:]), 6}, "test", func(string) {}); err != nil {
		t.Errorf("slow: %v", err)
	}
}

// The progress bar follows cmake's own percentages, and stops short of 100 until the step is over.
func TestBuildOutputPercent(t *testing.T) {
	t.Cleanup(func() { setPercent(0) })
	var out buildOutput
	for _, step := range []struct {
		line string
		want int
	}{{"-- Configuring done\n", 0}, {"[  4%] Building C object\n[ 42%] Building CXX object\n", 42}, {"warning: 80% of\n", 42}, {"[100%] Built target whisper-cli\n", 99}} {
		io.Copy(&out, struct{ io.Reader }{strings.NewReader(step.line)}) // as os/exec hands it over
		if got := Status().Percent; got != step.want {
			t.Errorf("after %q: %d%%, want %d%%", step.line, got, step.want)
		}
	}
	if !strings.HasSuffix(string(out.all), "whisper-cli\n") {
		t.Errorf("output lost: %q", out.all)
	}
}

// script writes an executable shell script: stand-ins for piper and whisper-cli.
func script(t *testing.T, path, body string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSpeakAndTranscribe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-ins")
	}
	inTemp(t)
	if st := Status(); st.Speak || st.Typing {
		t.Fatalf("empty folder reads as installed: %+v", st)
	}
	if _, err := Speak(context.Background(), "hi", ""); err != ErrNotInstalled {
		t.Errorf("Speak before install: %v", err)
	}
	// the stand-in piper, like the real one with --output_dir (its 6th argument), writes each stdin line to a WAV
	// there and prints the file's path
	script(t, filepath.Join(Dir, "piper", "piper"), `n=0; while read -r line; do n=$((n+1)); printf '%s\n' "$line" > "$6/$n.wav"; echo "$6/$n.wav"; done`+"\n")
	t.Cleanup(StopPiper)
	os.MkdirAll(filepath.Join(Dir, "voices"), 0o755)
	os.WriteFile(filepath.Join(Dir, "voices", "v.onnx"), nil, 0o644)
	if Status().Speak {
		t.Error("a voice without its config counts")
	}
	os.WriteFile(filepath.Join(Dir, "voices", "v.onnx.json"), []byte("{}"), 0o644)
	if st := Status(); !st.Speak || len(st.Voices) != 1 || st.Voices[0].ID != "v" {
		t.Errorf("Status = %+v", st)
	}
	out, err := Speak(context.Background(), "Hello\n\nthere", "")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "Hello there\n" {
		t.Errorf("piper got %q (line breaks should join)", out)
	}
	// the same process answers the next sentence: the voice isn't loaded again
	first := piper.cmd
	if out, err := Speak(context.Background(), "Second.", ""); err != nil || string(out) != "Second.\n" || piper.cmd != first {
		t.Errorf("second sentence: %q %v (same process: %v)", out, err, piper.cmd == first)
	}
	// a Piper that died is replaced
	piper.cmd.Process.Kill()
	piper.cmd.Wait()
	if out, err := Speak(context.Background(), "Third.", ""); err != nil || string(out) != "Third.\n" {
		t.Errorf("after a crash: %q %v", out, err)
	}

	script(t, filepath.Join(Dir, "whisper", "whisper-cli"), `echo "[BLANK_AUDIO]"; echo " make the button blue"`+"\n")
	os.WriteFile(filepath.Join(Dir, "whisper", "ggml-tiny.en.bin"), nil, 0o644)
	if st := Status(); !st.Typing || st.Model != "tiny.en" {
		t.Errorf("Status = %+v", st)
	}
	text, err := Transcribe(context.Background(), wav(16000, 1, 160))
	if err != nil {
		t.Fatal(err)
	}
	if text != "make the button blue" {
		t.Errorf("text = %q", text)
	}
	if _, err := Transcribe(context.Background(), wav(48000, 1, 160)); err != ErrBadAudio {
		t.Errorf("48k audio: %v", err)
	}
}

// Kokoro's program takes the text as an argument: a reply that reads like one of its options must stay text.
func TestSpeakKokoro(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-ins")
	}
	inTemp(t)
	// the stand-in, like the real one, takes options until "--"; its "audio" is the speaker's number and the text
	script(t, filepath.Join(Dir, "sherpa", "bin", "sherpa-onnx-offline-tts"), `while [ $# -gt 0 ] && [ "$1" != "--" ]; do
	case "$1" in --sid=*) sid="${1#*=}" ;; --output-filename=*) out="${1#*=}" ;; esac
	shift
done
shift
printf '%s|%s' "$sid" "$*" > "$out"
`)
	if Status().Speak {
		t.Error("the program without its model counts")
	}
	os.MkdirAll(filepath.Join(Dir, "kokoro"), 0o755)
	os.WriteFile(filepath.Join(Dir, "kokoro", "model.onnx"), nil, 0o644)
	if st := Status(); !st.Speak || len(st.Voices) != len(kokoroVoices) {
		t.Errorf("Status = %+v", st)
	}
	for _, c := range []struct{ text, name, want string }{
		{"Hello\n\nthere", "bf_emma", "7|Hello there"},
		{"No such voice", "../evil", "0|No such voice"},
		{"--output-filename=/tmp/evil --sid=3", "af_bella", "1|--output-filename=/tmp/evil --sid=3"},
	} {
		if out, err := Speak(context.Background(), c.text, c.name); err != nil || string(out) != c.want {
			t.Errorf("%q in %q: %q %v, want %q", c.text, c.name, out, err, c.want)
		}
	}
}

func TestRemove(t *testing.T) {
	dir := inTemp(t)
	os.MkdirAll(filepath.Join(dir, "piper"), 0o755)
	if err := Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("still there")
	}
	Dir = t.TempDir() // not a folder named voices
	if err := Remove(); err == nil {
		t.Error("removed an unexpected folder")
	}
}

func TestCLI(t *testing.T) {
	inTemp(t)
	var out bytes.Buffer
	if handled, _ := CLI([]string{"--net", "."}, &out); handled {
		t.Error("handled other flags")
	}
	if handled, err := CLI([]string{"--voices"}, &out); !handled || err != nil {
		t.Errorf("--voices: %v %v", handled, err)
	}
	if !strings.Contains(out.String(), "Spoken replies: not installed") {
		t.Errorf("status: %q", out.String())
	}
}

// A page that goes away mid-sentence stops Piper while its answer is still being read: that reader must not touch
// the process's cleared pipes, or the whole server goes down with it. Run with -race to see it.
func TestSpeakCancelled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-ins")
	}
	inTemp(t)
	bin := filepath.Join(Dir, "piper", "piper")
	script(t, bin, "exec sleep 5\n") // never answers
	p := &piperProc{}
	t.Cleanup(p.close)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already gone: Piper is stopped as its reader starts
	for range 20 {
		if _, err := p.say(ctx, bin, "v", "hi"); err != context.Canceled {
			t.Fatalf("say = %v", err)
		}
		if p.cmd != nil {
			t.Fatal("the process is still kept")
		}
	}
}
