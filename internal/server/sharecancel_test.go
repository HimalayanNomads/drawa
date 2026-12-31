package server

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"drawa/internal/config"
	"drawa/internal/live"
)

// An agent that's stopped says so with a message of its own and may leave its request open: the call on the host ends.
func TestCancelledNotificationEndsTheCall(t *testing.T) {
	old := config.Root
	config.Root, _ = filepath.EvalSymlinks(t.TempDir())
	t.Cleanup(func() { config.Root = old; StopSharing() })
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	const cid = "6f2b8c1e-0000-4000-8000-0000000000c2"
	lv := live.NewForTest("t"+strings.Repeat("3", 31), "g1")
	live.Mu.Lock()
	live.Registry[cid] = lv
	live.Mu.Unlock()
	t.Cleanup(func() { live.Mu.Lock(); delete(live.Registry, cid); live.Mu.Unlock() })
	for _, op := range []map[string]any{
		{"op": "join", "join": map[string]any{"project": "p", "role": "editor", "token": strings.Repeat("ab", 32)}},
		{"op": "card", "cid": cid}, {"op": "webrtc"},
	} {
		if status, body := sharePost(t, srv, op); status != 200 {
			t.Fatalf("%v: %d %s", op["op"], status, body)
		}
	}
	from := shareFeed.End()
	saw := func(kind string) bool {
		lines, _ := shareFeed.Since(from)
		for _, line := range lines {
			var got struct{ Type string }
			if json.Unmarshal([]byte(line), &got); got.Type == kind {
				return true
			}
		}
		return false
	}
	at := "/share-mcp/" + cid + "/" + lv.Token
	done := make(chan struct{})
	go func() {
		defer close(done)
		mcpPost(t, srv, at, map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{"name": "run_named_command", "arguments": map[string]any{"name": "test"}}})
	}()
	for end := time.Now().Add(5 * time.Second); !saw("relay"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the call never went out")
		}
	}
	mcpPost(t, srv, at, map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": 7}})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		sharePost(t, srv, map[string]any{"op": "leave"})
		t.Fatal("the call goes on")
	}
	if !saw("relay-cancel") {
		t.Error("the host isn't told")
	}
}
