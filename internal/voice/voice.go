// Package voice is Drawa's local speech: spoken replies with Piper and voice typing with whisper.cpp, set up on
// request under ~/.drawa/voices (install.go) and found there, or whisper-cli on PATH, when the page asks. Nothing
// here runs unless you installed it; the page falls back to the browser's own speech (web/src/lib/speech.ts).
package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"drawa/internal/config"
)

// Dir holds everything installed: piper/ (the program), voices/ (Piper voices), whisper/ (whisper-cli and a model).
// A variable so tests can point it at a temporary folder.
var Dir = defaultDir()

func defaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".drawa", "voices")
}

// State is what GET /api/voice answers: what's installed, and how an install started from Settings is going.
type State struct {
	Speak      bool   `json:"speak"`           // Piper and a voice are installed: spoken replies can be local
	Voice      string `json:"voice,omitempty"` // that voice's name
	Typing     bool   `json:"typing"`          // whisper-cli and a model are there: voice typing can be local
	Model      string `json:"model,omitempty"` // that model's name, like base.en
	CanSpeak   bool   `json:"canSpeak"`        // this machine can install Piper (Linux on amd64 or arm64)
	Installing bool   `json:"installing"`
	Progress   string `json:"progress,omitempty"` // the install's last step
	Error      string `json:"error,omitempty"`    // why the last install stopped
}

// Status reports what's installed, read from disk each time (an install from the terminal shows up at once).
func Status() State {
	st := State{CanSpeak: piperAsset() != nil}
	if _, voice := piperPaths(); voice != "" {
		st.Speak, st.Voice = true, strings.TrimSuffix(filepath.Base(voice), ".onnx")
	}
	if _, model := whisperPaths(); model != "" {
		st.Typing, st.Model = true, strings.TrimSuffix(strings.TrimPrefix(filepath.Base(model), "ggml-"), ".bin")
	}
	progress.Lock()
	st.Installing, st.Progress, st.Error = progress.running, progress.line, progress.err
	progress.Unlock()
	return st
}

// piperPaths: the program and the first voice, or "" for the voice when either is missing.
func piperPaths() (bin, voice string) {
	bin = filepath.Join(Dir, "piper", "piper")
	if !executable(bin) {
		return "", ""
	}
	voices, _ := filepath.Glob(filepath.Join(Dir, "voices", "*.onnx"))
	for _, v := range voices {
		if _, err := os.Stat(v + ".json"); err == nil {
			return bin, v
		}
	}
	return bin, ""
}

// whisperPaths: whisper-cli (the one we built, else one on PATH, like Homebrew's whisper-cpp) and the first model,
// or "" for the model when either is missing.
func whisperPaths() (bin, model string) {
	bin = filepath.Join(Dir, "whisper", "whisper-cli")
	if !executable(bin) {
		found, err := exec.LookPath("whisper-cli")
		if err != nil {
			return "", ""
		}
		bin = found
	}
	models, _ := filepath.Glob(filepath.Join(Dir, "whisper", "ggml-*.bin"))
	if len(models) == 0 {
		return bin, ""
	}
	return bin, models[0]
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

var (
	ErrNotInstalled = errors.New("local voices aren't installed: run `drawa --voices-install` or use Settings › Voice")
	ErrEmpty        = errors.New("nothing to say")
	ErrBadAudio     = errors.New("audio must be a 16kHz mono 16-bit WAV of at most 2 minutes")
	ErrBusy         = errors.New("the voice engine is busy")
)

// MaxSpeak caps one spoken reply: the page sends a summary-length text, and Piper's time grows with it.
const MaxSpeak = 4000

// One synthesis and one transcription at a time: both take every core they get, and a second one would only make
// the first late.
var speaking, hearing = make(chan struct{}, 1), make(chan struct{}, 1)

func acquire(ctx context.Context, slot chan struct{}) (func(), error) {
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, ErrBusy
	}
}

// Speak turns text into a WAV with Piper. The text goes on stdin, never argv.
func Speak(ctx context.Context, text string) ([]byte, error) {
	bin, voice := piperPaths()
	if voice == "" {
		return nil, ErrNotInstalled
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, ErrEmpty
	}
	if r := []rune(text); len(r) > MaxSpeak {
		text = string(r[:MaxSpeak])
	}
	// Piper reads a line as one utterance: a reply's line breaks would each pause and restart the voice
	text = strings.Join(strings.Fields(text), " ")
	release, err := acquire(ctx, speaking)
	if err != nil {
		return nil, err
	}
	defer release()
	tmp, err := os.MkdirTemp("", "drawa-speak-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	out := filepath.Join(tmp, "out.wav")
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--model", voice, "--config", voice+".json", "--output_file", out)
	cmd.Dir = filepath.Dir(bin) // Piper looks for espeak-ng-data beside itself
	cmd.Env = childEnv("LD_LIBRARY_PATH=" + filepath.Dir(bin))
	cmd.Stdin = strings.NewReader(text + "\n")
	if msg, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("piper: %v: %s", err, lastLine(msg))
	}
	return os.ReadFile(out)
}

// MaxAudio is two minutes of 16kHz mono 16-bit audio plus its header: the most one recording may be.
const MaxAudio = 44 + 16000*2*120

// Transcribe turns a recording into text with whisper.cpp.
func Transcribe(ctx context.Context, wav []byte) (string, error) {
	bin, model := whisperPaths()
	if model == "" {
		return "", ErrNotInstalled
	}
	if !validWav(wav) {
		return "", ErrBadAudio
	}
	release, err := acquire(ctx, hearing)
	if err != nil {
		return "", err
	}
	defer release()
	tmp, err := os.MkdirTemp("", "drawa-hear-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	in := filepath.Join(tmp, "in.wav")
	if err := os.WriteFile(in, wav, 0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	threads := fmt.Sprint(max(1, min(4, runtime.NumCPU())))
	args := []string{"-m", model, "-f", in, "-t", threads, "-nt", "-np"}
	if strings.HasSuffix(model, ".en.bin") {
		args = append(args, "-l", "en")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = childEnv()
	var errOut strings.Builder
	cmd.Stderr = &errOut
	text, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("whisper: %v: %s", err, lastLine([]byte(errOut.String())))
	}
	return cleanTranscript(string(text)), nil
}

// noise is what Whisper writes for audio with no words in it: [BLANK_AUDIO], (music), [ Silence ].
var noise = regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)`)

func cleanTranscript(text string) string {
	return strings.Join(strings.Fields(noise.ReplaceAllString(text, " ")), " ")
}

// validWav accepts only what the page records: PCM, one channel, 16kHz, 16 bits, at most MaxAudio bytes. Anything
// else never reaches whisper-cli's own parser.
func validWav(b []byte) bool {
	if len(b) < 44 || len(b) > MaxAudio || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" || string(b[12:16]) != "fmt " {
		return false
	}
	format, channels := binary.LittleEndian.Uint16(b[20:22]), binary.LittleEndian.Uint16(b[22:24])
	rate, bits := binary.LittleEndian.Uint32(b[24:28]), binary.LittleEndian.Uint16(b[34:36])
	return format == 1 && channels == 1 && rate == 16000 && bits == 16 && string(b[36:40]) == "data"
}

// childEnv is ours without the --net token, as for terminals: the programs we start don't need it.
func childEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, config.NetTokenEnv+"=") {
			env = append(env, kv)
		}
	}
	return append(env, extra...)
}

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
