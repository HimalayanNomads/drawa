package voice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Spoken replies on a Mac: the Kokoro model, run by sherpa-onnx's prebuilt program (Piper's own Mac builds are
// broken, and the voices a browser gets from macOS sound robotic). sherpa/ and kokoro/ under Dir hold the two.
var sherpaReleases = map[string]asset{
	"darwin/arm64": {"https://github.com/k2-fsa/sherpa-onnx/releases/download/v1.13.8/sherpa-onnx-v1.13.8-osx-arm64-shared.tar.bz2", "b10e5c7e2c30ea03de9c442655d14860d9edc475c6251d58a8f5f06e913a1d56", 19 << 20},
	"darwin/amd64": {"https://github.com/k2-fsa/sherpa-onnx/releases/download/v1.13.8/sherpa-onnx-v1.13.8-osx-x64-shared.tar.bz2", "54aad64acee9d2d596535a6080d6f22602a720af5460e1d50461b1e1b06bee40", 21 << 20},
}

// The full model, not the smaller int8 one: that takes three times as long per sentence, longer than saying it.
var kokoroModel = asset{"https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/kokoro-en-v0_19.tar.bz2", "912804855a04745fa77a30be545b3f9a5d15c4d66db00b88cbcd4921df605ac7", 304 << 20}

// Voice is one voice spoken replies can use: ID is what the voiceName setting holds, Name what Settings lists.
type Voice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// kokoroVoices is in the model's own order: a voice's place here is its speaker number.
var kokoroVoices = []Voice{
	{"af", "Bella and Sarah, American"}, // the model's own mix of the two
	{"af_bella", "Bella, American"},
	{"af_nicole", "Nicole, American, whispers"},
	{"af_sarah", "Sarah, American"},
	{"af_sky", "Sky, American"},
	{"am_adam", "Adam, American"},
	{"am_michael", "Michael, American"},
	{"bf_emma", "Emma, British"},
	{"bf_isabella", "Isabella, British"},
	{"bm_george", "George, British"},
	{"bm_lewis", "Lewis, British"},
}

// kokoroPaths: sherpa-onnx's program and the model's folder, or "" for both when either is missing.
func kokoroPaths() (bin, model string) {
	bin, model = filepath.Join(Dir, "sherpa", "bin", "sherpa-onnx-offline-tts"), filepath.Join(Dir, "kokoro")
	if _, err := os.Stat(filepath.Join(model, "model.onnx")); err != nil || !executable(bin) {
		return "", ""
	}
	return bin, model
}

// kokoro makes one WAV. It starts the program for each piece of text (about a second for a sentence, loading the
// model included): it has no way to stay up, and the page asks for the next sentence while one plays.
// ponytail: the text is an argument, the only way the program takes it, so for that second other accounts on this
// computer could see it in the process list. Its C library would hide that, and needs cgo.
func kokoro(ctx context.Context, bin, model, name, text string) ([]byte, error) {
	speaker := 0 // the model's own mix, for a voice it doesn't have
	for i, v := range kokoroVoices {
		if v.ID == name {
			speaker = i
		}
	}
	tmp, err := os.MkdirTemp("", "drawa-say-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	wav := filepath.Join(tmp, "out.wav")
	cmd := exec.CommandContext(ctx, bin,
		"--kokoro-model="+filepath.Join(model, "model.onnx"),
		"--kokoro-voices="+filepath.Join(model, "voices.bin"),
		"--kokoro-tokens="+filepath.Join(model, "tokens.txt"),
		"--kokoro-data-dir="+filepath.Join(model, "espeak-ng-data"),
		fmt.Sprintf("--num-threads=%d", max(1, min(4, runtime.NumCPU()))), // more is no faster beside anything else that's running
		fmt.Sprintf("--sid=%d", speaker),
		"--output-filename="+wav,
		"--", text) // "--": text that starts like an option ("--output-filename=...") is still only text
	cmd.Env = childEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("kokoro: %w: %s", err, lastLine(out))
	}
	return os.ReadFile(wav)
}

func installKokoro(program asset, say func(string)) error {
	if bin, _ := kokoroPaths(); bin != "" {
		say("Kokoro is already installed")
		return nil
	}
	if !executable(filepath.Join(Dir, "sherpa", "bin", "sherpa-onnx-offline-tts")) {
		if err := unpack(program, "sherpa-onnx", "sherpa", say); err != nil {
			return err
		}
	}
	if err := unpack(kokoroModel, "the Kokoro voices", "kokoro", say); err != nil {
		return err
	}
	if bin, _ := kokoroPaths(); bin == "" {
		return errors.New("Kokoro's download doesn't hold what Drawa expects")
	}
	return nil
}
