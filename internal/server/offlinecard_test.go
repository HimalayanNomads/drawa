package server

import (
	"context"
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

// A card made for one host's project isn't sent on to another's, whose tools would then answer its agent.
func TestSharedCardsKeepToTheirHost(t *testing.T) {
	t.Cleanup(StopSharing)
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	const ana, ben = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	if status, body := sharePost(t, srv, map[string]any{"op": "join", "join": map[string]any{"project": "p", "role": "reader", "token": strings.Repeat("a", 64), "host": ben}}); status != 200 {
		t.Fatalf("join: %d %s", status, body)
	}
	const cid = "99999999-9999-4999-8999-999999999999"
	status, body := call(t, srv, "POST", "/api/send", `{"cid":"`+cid+`","p":"hi","shared":true,"host":"`+ana+`"}`)
	if status != http.StatusConflict || !strings.Contains(body, "another host") || currentLink().IsCard(cid) {
		t.Fatalf("%d %s", status, body)
	}
}

// The page's own calls aren't the agent's: shared windows' edits would pass as typed by hand.
func TestAgentsGetOnlyTheListedHostTools(t *testing.T) {
	t.Cleanup(StopSharing)
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	const cid = "99999999-9999-4999-8999-99999999999a"
	lv := live.NewForTest("t"+strings.Repeat("4", 31), "g1")
	live.Mu.Lock()
	live.Registry[cid] = lv
	live.Mu.Unlock()
	t.Cleanup(func() { live.Mu.Lock(); delete(live.Registry, cid); live.Mu.Unlock() })
	sharePost(t, srv, map[string]any{"op": "join", "join": map[string]any{"project": "p", "role": "reader", "token": strings.Repeat("a", 64)}})
	sharePost(t, srv, map[string]any{"op": "card", "cid": cid})
	for tool, want := range map[string]string{"shared": "no such tool", "handoff_snapshot": "no such tool", "read_file": "isn't connected"} {
		_, raw := mcpPost(t, srv, "/share-mcp/"+cid+"/"+lv.Token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": map[string]any{}}})
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s: %s", tool, raw)
		}
	}
}

// Guests, roles and pending edits are shown on this machine only, like the rest of multiplayer.
func TestOtherDevicesDontSeeTheShareState(t *testing.T) {
	t.Cleanup(StopSharing)
	sharePost(t, httptest.NewServer(Handler()), map[string]any{"op": "join", "join": map[string]any{"project": "ana-secret", "role": "reader", "token": strings.Repeat("a", 64)}})
	net, token := config.Net, config.NetToken
	config.Net, config.NetToken = true, "testtok1testtok1testtok1"
	t.Cleanup(func() { config.Net, config.NetToken = net, token })
	for via, sees := range map[string]bool{"": true, "100.64.0.7": false} {
		req := httptest.NewRequest("GET", "/api/share", nil)
		req.RemoteAddr = "127.0.0.1:5000"
		req.Host = selfHost
		if via != "" {
			req = req.WithContext(context.WithValue(req.Context(), fromTailnet{}, true))
			req.Header.Set("X-Forwarded-For", via)
			req.AddCookie(&http.Cookie{Name: netCookie, Value: config.NetToken})
		}
		rec := httptest.NewRecorder()
		doGET(rec, req)
		if strings.Contains(rec.Body.String(), "ana-secret") != sees || rec.Code != 200 {
			t.Errorf("from %q: %d %s", via, rec.Code, rec.Body)
		}
	}
}

// A ! command runs where the card's agent works, never in this project when that is elsewhere.
func TestShellRunsWhereTheCardWorks(t *testing.T) {
	const cid = "99999999-9999-4999-8999-99999999999b"
	project, copied := t.TempDir(), t.TempDir()
	root, dir, shared := config.Root, live.CardDir, live.ShareCard
	config.Root = project
	t.Cleanup(func() { config.Root, live.CardDir, live.ShareCard = root, dir, shared })
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	at, guest := "", false
	live.CardDir = func(string) string { return at }
	live.ShareCard = func(string) bool { return guest }
	shell := func(more string) (int, string) {
		return call(t, srv, "POST", "/api/shell", `{"cmd":"pwd -P","cid":"`+cid+`"`+more+`}`)
	}
	if status, body := shell(""); status != 200 || !strings.Contains(body, project) {
		t.Errorf("an ordinary card: %d %s", status, body)
	}
	if status, body := shell(`,"shared":true`); status != http.StatusConflict {
		t.Errorf("a shared card: %d %s", status, body)
	}
	if status, body := shell(`,"offline":true`); status != http.StatusConflict {
		t.Errorf("an offline card with no copy: %d %s", status, body)
	}
	at = copied
	if status, body := shell(`,"offline":true`); status != 200 || !strings.Contains(body, copied) {
		t.Errorf("an offline card: %d %s", status, body)
	}
	at, guest = "", true
	if status, body := shell(""); status != http.StatusConflict {
		t.Errorf("a guest card whose page didn't say so: %d %s", status, body)
	}
}
