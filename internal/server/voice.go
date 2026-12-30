package server

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"

	"drawa/internal/config"
	"drawa/internal/voice"
)

// voiceRoute is GET /api/voice: which local voices are installed, and how an install from Settings is going.
func voiceRoute(q url.Values) (any, int, error) { return voice.Status(), 200, nil }

// voiceOp is POST /api/voice: install or remove the local voices. Only from this machine: with --net, a device
// holding the network link may use the voices, but installing programs on this computer is a step further.
func voiceOp(w http.ResponseWriter, r *http.Request, body map[string]any) {
	if config.Shared() && !loopback(r) {
		sendJSON(w, map[string]any{"error": "local voices install only on the machine running drawa"}, 403)
		return
	}
	var err error
	switch str(body["op"]) {
	case "install":
		speak, _ := body["speak"].(bool)
		typing, _ := body["typing"].(bool)
		model := str(body["model"])
		if _, ok := voice.WhisperModels[model]; !ok {
			model = "base.en"
		}
		err = voice.Start(voice.Options{Speak: speak, Typing: typing, Model: model})
	case "remove":
		err = voice.Remove()
	default:
		sendJSON(w, map[string]any{"error": "unknown op"}, 400)
		return
	}
	if errors.Is(err, voice.ErrInstalling) {
		sendJSON(w, map[string]any{"error": err.Error()}, 409)
		return
	}
	if err != nil {
		sendJSON(w, map[string]any{"error": err.Error()}, 500)
		return
	}
	sendJSON(w, voice.Status(), 200)
}

// speak is POST /api/speak {text, voice}: a WAV of it read aloud, which the page plays.
func speak(w http.ResponseWriter, r *http.Request, body map[string]any) {
	wav, err := voice.Speak(r.Context(), str(body["text"]), str(body["voice"]))
	if err != nil {
		sendJSON(w, map[string]any{"error": err.Error()}, voiceStatus(err))
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(wav)
}

// transcribe is POST /api/transcribe {wav: base64}: the words in a recording. JSON with base64 rather than a raw
// body, because every POST must be application/json (see handle).
func transcribe(w http.ResponseWriter, r *http.Request, body map[string]any) {
	wav, err := base64.StdEncoding.DecodeString(str(body["wav"]))
	if err != nil {
		sendJSON(w, map[string]any{"error": voice.ErrBadAudio.Error()}, 400)
		return
	}
	text, err := voice.Transcribe(r.Context(), wav)
	if err != nil {
		sendJSON(w, map[string]any{"error": err.Error()}, voiceStatus(err))
		return
	}
	sendJSON(w, map[string]any{"text": text}, 200)
}

func voiceStatus(err error) int {
	switch {
	case errors.Is(err, voice.ErrNotInstalled):
		return 404
	case errors.Is(err, voice.ErrEmpty), errors.Is(err, voice.ErrBadAudio):
		return 400
	case errors.Is(err, voice.ErrBusy):
		return 503
	}
	return 500
}
