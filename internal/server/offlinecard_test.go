package server

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"drawa/internal/checkpoint"
	"drawa/internal/config"
	"drawa/internal/live"
)

// A card that works on someone else's project never falls back to this one, and its turns can't be undone here.
func TestCardsThatWorkElsewhere(t *testing.T) {
	const cid, msg = "77777777-7777-4777-8777-777777777777", "88888888-8888-4888-8888-888888888888"
	root, dir := t.TempDir(), live.CardDir
	saved := config.Root
	config.Root = root
	t.Cleanup(func() { config.Root, live.CardDir = saved, dir; checkpoint.Forget(cid) })
	if err := exec.Command("git", "-C", root, "init", "-q").Run(); err != nil {
		t.Skip("no git")
	}
	backend := &closingTestBackend{}
	live.Register("works-elsewhere", live.Kind{OwnDir: true, Spawn: func(_ live.Spec, sink live.Sink) (live.Backend, error) {
		backend.sink = sink
		return backend, nil
	}})
	srv := httptest.NewServer(Handler())
	defer srv.Close()

	live.CardDir = func(string) string { return "" }
	if status, body := call(t, srv, "POST", "/api/send", `{"cid":"`+cid+`","backend":"works-elsewhere","p":"hi","offline":true}`); status != http.StatusConflict || !strings.Contains(body, "offline copy") {
		t.Fatalf("an offline card with no copy: %d %s", status, body)
	}

	live.CardDir = func(string) string { return root }
	defer func() { call(t, srv, "POST", "/api/close", `{"cid":"`+cid+`"}`) }()
	if status, body := call(t, srv, "POST", "/api/send", `{"cid":"`+cid+`","backend":"works-elsewhere","p":"hi","offline":true,"uuid":"`+msg+`"}`); status != 200 {
		t.Fatalf("send: %d %s", status, body)
	}
	if status, body := call(t, srv, "POST", "/api/rewind", `{"cid":"`+cid+`","uuid":"`+msg+`"}`); status != 404 {
		t.Fatalf("its turn can be undone in this project: %d %s", status, body)
	}
}
