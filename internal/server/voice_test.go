package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"drawa/internal/config"
	"drawa/internal/voice"
)

// Under --net, local voices install and uninstall only from this machine; a device with the link can still use them.
func TestVoiceInstallLocalOnlyUnderNet(t *testing.T) {
	saved := config.Net
	config.Net = true
	t.Cleanup(func() { config.Net = saved })
	for _, op := range []string{"install", "remove"} {
		rec := httptest.NewRecorder()
		voiceOp(rec, &http.Request{RemoteAddr: "192.168.1.20:5555"}, map[string]any{"op": op})
		if rec.Code != 403 {
			t.Errorf("network device ran %s: %d", op, rec.Code)
		}
	}
}

// Without the voices installed, speak and transcribe say so (404), and a bad recording is refused before anything runs.
func TestVoiceNotInstalled(t *testing.T) {
	was := voice.Dir
	voice.Dir = filepath.Join(t.TempDir(), "voices")
	t.Cleanup(func() { voice.Dir = was })
	req := httptest.NewRequest("POST", "/api/speak", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	speak(rec, req, map[string]any{"text": "hi"})
	if rec.Code != 404 {
		t.Errorf("speak: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	transcribe(rec, req, map[string]any{"wav": "not base64!"})
	if rec.Code != 400 {
		t.Errorf("transcribe bad base64: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	voiceOp(rec, req, map[string]any{"op": "format-disk"})
	if rec.Code != 400 {
		t.Errorf("unknown op: %d", rec.Code)
	}
}
