package share

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func joinOverTailnet(t *testing.T, h *Host, role string) (*Link, Guest) {
	t.Helper()
	addr := h.TailnetAddr()
	if addr == "" {
		var err error
		if addr, err = h.listenOn("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
	}
	guest, token, err := h.Invite("Sam", role)
	if err != nil {
		t.Fatal(err)
	}
	link, err := Join(JoinInfo{Project: h.Name, Role: role, Token: token, Tailnet: addr}, NewFeed(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(link.Leave)
	if err := link.DialTailnet(); err != nil {
		t.Fatal(err)
	}
	return link, guest
}

func TestGuestOverTailnet(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	link, guest := joinOverTailnet(t, h, "editor")
	if state := h.State()["guests"].([]Guest); len(state) != 1 || state[0].Transport != "tailnet" {
		t.Fatalf("host sees %+v", state)
	}
	text, failed := link.Call(context.Background(), "", "read_file", map[string]any{"path": "src/a.go"})
	if failed || !strings.Contains(text, sha(original)) {
		t.Fatalf("read over the tailnet: %v %q", failed, text)
	}
	// the host's agent edits the file: the guest's next tool result says so
	h.scan()
	os.WriteFile(filepath.Join(root, "src", "a.go"), []byte(original+"// more\n"), 0o644)
	h.scan()
	deadline := time.Now().Add(5 * time.Second)
	for {
		text, _ = link.Call(context.Background(), "", "git_status", nil)
		if strings.Contains(text, "src/a.go changed on the host") || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(text, "src/a.go changed on the host") {
		t.Fatalf("no change notice: %q", text)
	}
	checkHandoffTransport(t, h, guest.ID, link)
	// kicked: the next call fails and says why
	h.Kick(guest.ID)
	if text, failed := link.Call(context.Background(), "", "read_file", map[string]any{"path": "src/a.go"}); !failed {
		t.Fatalf("kicked guest still reads: %q", text)
	}
}

func TestTailnetListenerChecks(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "x\n"}))
	_, guest := joinOverTailnet(t, h, "reader")
	_ = guest
	other, err := Join(JoinInfo{Token: strings.Repeat("ab", 32), Tailnet: h.TailnetAddr()}, NewFeed(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.DialTailnet(); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a made-up token connected: %v", err)
	}
	if !strings.Contains(strings.Join(other.State()["failures"].([]string), ";"), "tailnet") {
		t.Fatal("the failure isn't recorded for the page to show")
	}
	for _, bad := range []JoinInfo{{Token: "short"}, {Token: strings.Repeat("ab", 32), Tailnet: "93.184.216.34:443"}} {
		if _, err := Join(bad, nil); err == nil {
			t.Errorf("joined %+v", bad)
		}
	}
}

func TestGuestOverWebRTCRelay(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	_, token, _ := h.Invite("Sam", "editor")
	feed := NewFeed(nil)
	link, err := Join(JoinInfo{Project: h.Name, Role: "editor", Token: token}, feed)
	if err != nil {
		t.Fatal(err)
	}
	defer link.Leave()
	// the pages: the guest's sends hello down the data channel, the host's checks it with its server
	guest, token, err := h.Connected(link.Token(), "webrtc") // the host's page relays calls with the token this returns
	if err != nil {
		t.Fatal(err)
	}
	link.UseWebRTC("")
	// the guest's page reads relay lines from its feed and answers them with what the host's server streamed
	go func() {
		offset := 0
		for range 200 {
			lines, next := feed.Since(offset)
			offset = next
			for _, line := range lines {
				var relay struct {
					Type, ID, Tool string
					Args           map[string]any
				}
				json.Unmarshal([]byte(line), &relay)
				if relay.Type != "relay" {
					continue
				}
				var chunks []Chunk
				h.Call(context.Background(), token, relay.Tool, relay.Args, func(c Chunk) error {
					chunks = append(chunks, c)
					return nil
				})
				link.Answer(relay.ID, chunks)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	text, failed := link.Call(context.Background(), "", "read_file", map[string]any{"path": "src/a.go"})
	if failed || !strings.Contains(text, "func A()") {
		t.Fatalf("relayed read: %v %q", failed, text)
	}
	// a takeover from the host reaches the guest's page, with the auto-accept choice
	link.SetAutoAccept(true)
	checkHandoffTransport(t, h, guest.ID, link)
	events, _ := h.Events(context.Background(), token, 0, 0)
	link.Event(events[len(events)-1])
	lines, _ := feed.Since(0)
	var sawTakeover bool
	for _, line := range lines {
		sawTakeover = sawTakeover || (strings.Contains(line, `"type":"takeover"`) && strings.Contains(line, `"auto":true`))
	}
	if !sawTakeover || !link.State()["holding"].(bool) {
		t.Fatalf("takeover not offered: %v", lines)
	}
}

// A reloaded page ends its data channel: both servers stop treating the link as up, so calls fail at once with a
// message that says what to do, instead of waiting for a page that will never relay them.
func TestReloadedPageDropsWebRTC(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	guest, token, _ := h.Invite("Sam", "editor")
	link, err := Join(JoinInfo{Project: h.Name, Role: "editor", Token: token}, NewFeed(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer link.Leave()
	h.Connected(token, "webrtc")
	link.UseWebRTC("")
	link.Failed("webrtc", "this page reloaded")
	started := time.Now()
	text, failed := link.Call(context.Background(), "", "read_file", map[string]any{"path": "a.txt"})
	if !failed || !strings.Contains(text, "reconnect") || time.Since(started) > time.Second {
		t.Fatalf("call on a dropped link: %v %q after %v", failed, text, time.Since(started))
	}
	if state := link.State(); state["transport"] != "" || len(state["failures"].([]string)) != 1 {
		t.Fatalf("guest state after the drop: %v", state)
	}
	link.Failed("tailnet", "no address") // a failure of another transport leaves the state alone
	h.Dropped(guest.ID)
	h.mu.Lock()
	transport := h.guests[guest.ID].Transport
	h.mu.Unlock()
	if transport != "" {
		t.Fatalf("host still lists the guest as connected over %q", transport)
	}
}

func checkHandoffTransport(t *testing.T, h *Host, guest string, link *Link) {
	t.Helper()
	brief := "# Continue\n\n" + strings.Repeat("Preserve existing URLs and verify the redirect.\n", 300)
	id, err := h.Handoff(guest, HandoffDoc{Brief: brief, Transcript: strings.Repeat("### User\n\nhi\n\n", 5000)})
	if err != nil {
		t.Fatal(err)
	}
	if got, failed := link.CallRaw(context.Background(), "handoff_context", map[string]any{"id": id}); failed || !strings.HasPrefix(got, brief) {
		t.Fatalf("context transfer failed: %v, got %d bytes, want the %d-byte brief first", failed, len(got), len(brief))
	}
}
