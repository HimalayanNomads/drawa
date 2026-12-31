package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"drawa/internal/config"
	"drawa/internal/live"
	"drawa/internal/share"
)

func sharePost(t *testing.T, srv *httptest.Server, body map[string]any) (int, string) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/share", bytes.NewReader(raw))
	req.Host = selfHost
	req.Header.Set("Origin", selfOrigin)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}

// TestShareOverRelay drives one Drawa as both host and guest, the way two pages relay a WebRTC guest: the guest
// card's agent calls drawa_host over MCP, the call surfaces on the feed, is run through the host's `call` op and
// answered back.
func TestShareOverRelay(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("live text\n"), 0o644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=1\n"), 0o644)
	exec.Command("git", "-C", root, "init", "-q").Run()
	old := config.Root
	config.Root = root
	t.Cleanup(func() { config.Root = old; StopSharing() })
	srv := httptest.NewServer(Handler())
	defer srv.Close()

	if status, body := sharePost(t, srv, map[string]any{"op": "start"}); status != 200 {
		t.Fatalf("start: %d %s", status, body)
	}
	status, body := sharePost(t, srv, map[string]any{"op": "invite", "name": "Sam", "role": "reader"})
	var invite struct{ Token, Guest string } // the page puts guest in the invite code as a plain id
	json.Unmarshal([]byte(body), &invite)
	if status != 200 || len(invite.Token) != 64 || !strings.HasPrefix(invite.Guest, "g-") {
		t.Fatalf("invite: %d %s", status, body)
	}
	if status, body := sharePost(t, srv, map[string]any{"op": "hello", "token": strings.Repeat("0", 64)}); status != 401 {
		t.Fatalf("hello with a made-up token: %d %s", status, body)
	}
	status, body = sharePost(t, srv, map[string]any{"op": "hello", "token": invite.Token})
	var hello struct{ Token string } // the page relays calls with this from now on: the invite code is spent
	json.Unmarshal([]byte(body), &hello)
	if status != 200 || len(hello.Token) != 64 || hello.Token == invite.Token {
		t.Fatalf("hello with the invite's token: %d %s", status, body)
	}
	if status, _ := sharePost(t, srv, map[string]any{"op": "hello", "token": invite.Token}); status != 401 {
		t.Fatal("the invite code said hello twice")
	}
	token := hello.Token
	_, streamed := sharePost(t, srv, map[string]any{"op": "call", "token": token, "tool": "read_file", "args": map[string]any{"path": "a.txt"}})
	if !strings.Contains(streamed, "live text") || !strings.Contains(streamed, `"done":true`) {
		t.Fatalf("relayed host call: %s", streamed)
	}
	_, streamed = sharePost(t, srv, map[string]any{"op": "call", "token": token, "tool": "read_file", "args": map[string]any{"path": ".env"}})
	if strings.Contains(streamed, "SECRET") || !strings.Contains(streamed, `"error":true`) {
		t.Fatalf(".env through the relay: %s", streamed)
	}

	// the guest side: join with the token, make a card one of the link's, and let its agent call the host
	if status, body := sharePost(t, srv, map[string]any{"op": "join", "join": map[string]any{"project": "p", "role": "reader", "token": invite.Token}}); status != 200 {
		t.Fatalf("join: %d %s", status, body)
	}
	const cid = "6f2b8c1e-0000-4000-8000-000000000001"
	lv := live.NewForTest("t"+strings.Repeat("2", 31), "g1")
	live.Mu.Lock()
	live.Registry[cid] = lv
	live.Mu.Unlock()
	t.Cleanup(func() { live.Mu.Lock(); delete(live.Registry, cid); live.Mu.Unlock() })
	sharePost(t, srv, map[string]any{"op": "card", "cid": cid})
	sharePost(t, srv, map[string]any{"op": "webrtc"})
	if !live.ShareCard(cid) {
		t.Fatal("the card isn't marked as working on the host")
	}
	from := shareFeed.End()
	go func() { // the guest's page: forward relay lines to the host (here: the same server) and answer
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			lines, next := shareFeed.Since(from)
			from = next
			for _, line := range lines {
				var relay struct {
					Type, ID, Tool string
					Args           map[string]any
				}
				if json.Unmarshal([]byte(line), &relay); relay.Type != "relay" {
					continue
				}
				_, streamed := sharePost(t, srv, map[string]any{"op": "call", "token": token, "tool": relay.Tool, "args": relay.Args})
				var chunks []share.Chunk
				for _, raw := range strings.Split(strings.TrimSpace(streamed), "\n") {
					var chunk share.Chunk
					json.Unmarshal([]byte(raw), &chunk)
					chunks = append(chunks, chunk)
				}
				sharePost(t, srv, map[string]any{"op": "answer", "id": relay.ID, "chunks": chunks})
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	status, raw := mcpPost(t, srv, "/share-mcp/"+cid+"/"+lv.Token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "read_file", "arguments": map[string]any{"path": "a.txt"}}})
	if status != 200 || !strings.Contains(string(raw), "live text") {
		t.Fatalf("guest agent's read: %d %s", status, raw)
	}
	// The canvas tool list doesn't expose the page's private handoff transfer.
	_, raw = mcpPost(t, srv, "/mcp/"+cid+"/"+lv.Token, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if strings.Contains(string(raw), "handoff_context") {
		t.Fatal("a guest card's canvas tools include the private handoff transfer")
	}
}

// Another device's browser (drawa --tailscale) can use Drawa, but never hand out access to the project.
func TestOnlyThisMachineDrivesSharing(t *testing.T) {
	for via, want := range map[string]int{"": 400, "100.64.0.7": 403} { // 400: past the check, to the unknown op
		req := httptest.NewRequest("POST", "/api/share", strings.NewReader(""))
		req.RemoteAddr = "127.0.0.1:5000"
		if via != "" {
			req.Header.Set("X-Forwarded-For", via)
		}
		rec := httptest.NewRecorder()
		if shareOp(rec, req, []byte(`{"op":"none"}`)); rec.Code != want {
			t.Errorf("forwarded from %q: status %d, want %d", via, rec.Code, want)
		}
	}
}
