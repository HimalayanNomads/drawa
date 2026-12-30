// Package voice is Drawa's local speech: spoken replies with Piper (Linux) or Kokoro (Mac, kokoro.go) and voice
// typing with whisper.cpp, set up on request under ~/.drawa/voices (install.go) and found there, or whisper-cli on
// PATH, when the page asks. It only makes the audio: the page plays it. Nothing here runs unless you installed it;
// the page falls back to the browser's own speech (web/src/lib/speech.ts).
package voice

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"drawa/internal/config"
)

// Dir holds everything installed: piper/ (the program) and voices/ (its voices), or sherpa/ and kokoro/ on a Mac,
// and whisper/ (whisper-cli and a model).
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
	Speak      bool    `json:"speak"`            // a voice is installed: spoken replies can be local
	Voices     []Voice `json:"voices,omitempty"` // the ones to choose from, then
	Speech     string  `json:"speech,omitempty"` // what this machine can install for that and its size; "" for nothing
	Typing     bool    `json:"typing"`           // whisper-cli and a model are there: voice typing can be local
	Model      string  `json:"model,omitempty"`  // that model's name, like base.en
	Installing bool    `json:"installing"`
	Progress   string  `json:"progress,omitempty"` // the install's last step
	Percent    int     `json:"percent,omitempty"`  // how far along that step is; 0 when it doesn't say
	Error      string  `json:"error,omitempty"`    // why the last install stopped
}

// Status reports what's installed, read from disk each time (an install from the terminal shows up at once).
func Status() State {
	st := State{Speech: speech()}
	if _, voice := piperPaths(); voice != "" {
		name := strings.TrimSuffix(filepath.Base(voice), ".onnx")
		st.Speak, st.Voices = true, []Voice{{name, name}}
	} else if bin, _ := kokoroPaths(); bin != "" {
		st.Speak, st.Voices = true, kokoroVoices
	}
	if _, model := whisperPaths(); model != "" {
		st.Typing, st.Model = true, strings.TrimSuffix(strings.TrimPrefix(filepath.Base(model), "ggml-"), ".bin")
	}
	progress.Lock()
	st.Installing, st.Progress, st.Percent, st.Error = progress.running, progress.line, progress.percent, progress.err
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

// MaxSpeak caps one spoken reply: the page sends a summary-length text, and the time to make it grows with it.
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

// Speak turns text into a WAV with Piper, or else with Kokoro in the voice of that name. Piper takes the text on
// stdin and one process stays up between calls (piperProc), so each sentence costs synthesis only, not loading the
// voice again: what lets the page speak a reply sentence by sentence as it streams.
func Speak(ctx context.Context, text, name string) ([]byte, error) {
	bin, voice := piperPaths()
	program, model := kokoroPaths()
	if voice == "" && program == "" {
		return nil, ErrNotInstalled
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, ErrEmpty
	}
	if r := []rune(text); len(r) > MaxSpeak {
		text = string(r[:MaxSpeak])
	}
	// a line is one utterance: a reply's line breaks would each pause and restart the voice
	text = strings.Join(strings.Fields(text), " ")
	release, err := acquire(ctx, speaking)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if voice == "" {
		return kokoro(ctx, program, model, name, text)
	}
	wav, err := piper.say(ctx, bin, voice, text)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		// a crashed or stale process: start a fresh one and try once more
		piper.close()
		wav, err = piper.say(ctx, bin, voice, text)
	}
	return wav, err
}

// piperProc is the one Piper kept running: `--output_dir` makes it write each stdin line to its own WAV there and
// print that file's path, so a request is one line in and one line out. It stops after PiperIdle without a request.
type piperProc struct {
	sync.Mutex
	cmd        *exec.Cmd
	in         io.WriteCloser
	out        *bufio.Reader
	dir, voice string
	idle       *time.Timer
}

var piper piperProc

// PiperIdle is how long Piper stays loaded after the last request (it holds the voice, ~100MB, in memory).
var PiperIdle = 5 * time.Minute

func (p *piperProc) start(bin, voice string) error {
	dir, err := os.MkdirTemp("", "drawa-piper-")
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "--model", voice, "--config", voice+".json", "--output_dir", dir)
	cmd.Dir = filepath.Dir(bin) // Piper looks for espeak-ng-data beside itself
	cmd.Env = childEnv("LD_LIBRARY_PATH=" + filepath.Dir(bin))
	in, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("piper: %w", err)
	}
	p.cmd, p.in, p.out, p.dir, p.voice = cmd, in, bufio.NewReader(out), dir, voice
	return nil
}

// say writes one line and reads back the WAV Piper wrote for it.
func (p *piperProc) say(ctx context.Context, bin, voice, text string) ([]byte, error) {
	p.Lock()
	defer p.Unlock()
	if p.cmd != nil && p.voice != voice {
		p.stopLocked()
	}
	if p.cmd == nil {
		if err := p.start(bin, voice); err != nil {
			return nil, err
		}
	}
	if p.idle != nil {
		p.idle.Stop()
	}
	p.idle = time.AfterFunc(PiperIdle, p.close)
	type answer struct {
		path string
		err  error
	}
	got := make(chan answer, 1)
	in, out := p.in, p.out // its own copies: a cancelled request clears p's while this still reads
	go func() {
		if _, err := io.WriteString(in, text+"\n"); err != nil {
			got <- answer{err: err}
			return
		}
		line, err := out.ReadString('\n')
		got <- answer{strings.TrimSpace(line), err}
	}()
	var a answer
	select {
	case a = <-got:
	case <-ctx.Done():
		p.stopLocked() // its answer to this line would come back as the next request's
		return nil, ctx.Err()
	}
	if a.err != nil {
		p.stopLocked()
		return nil, fmt.Errorf("piper stopped: %w", a.err)
	}
	// only a file Piper wrote in its own folder is read (and removed)
	if filepath.Dir(filepath.Clean(a.path)) != p.dir || filepath.Ext(a.path) != ".wav" {
		p.stopLocked()
		return nil, fmt.Errorf("piper: unexpected output %q", a.path)
	}
	defer os.Remove(a.path)
	return os.ReadFile(a.path)
}

func (p *piperProc) close() {
	p.Lock()
	defer p.Unlock()
	p.stopLocked()
}

func (p *piperProc) stopLocked() {
	if p.cmd == nil {
		return
	}
	p.in.Close()
	p.cmd.Process.Kill()
	p.cmd.Wait()
	os.RemoveAll(p.dir)
	p.cmd, p.in, p.out = nil, nil, nil
	if p.idle != nil {
		p.idle.Stop()
	}
}

// StopPiper ends the kept Piper process: before a self-restart, and when the voices are removed.
func StopPiper() { piper.close() }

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
