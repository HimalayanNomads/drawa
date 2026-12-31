package share

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A WebRTC guest back with a new code hears the decisions they missed, not the ones they said they got.
func TestToldDecisionsAreNotToldAgain(t *testing.T) {
	h := newHost(t, project(t, map[string]string{"a.txt": "a\n"}))
	sam, token := invite(t, h, "Sam", "editor")
	if _, _, err := h.Connected(token, "webrtc"); err != nil {
		t.Fatal(err)
	}
	guest := h.guests[sam.ID]
	h.mu.Lock()
	h.pushLocked(guest, Event{Type: "proposal", Proposal: "p-1", State: StateApproved})
	h.pushLocked(guest, Event{Type: "proposal", Proposal: "p-2", State: StateRejected})
	heard := guest.events[0].Seq
	h.mu.Unlock()
	h.Told(sam.ID, heard)
	h.Dropped(sam.ID)
	if held := h.Held(sam.ID); len(held) != 1 || held[0].Proposal != "p-2" {
		t.Errorf("%+v", held)
	}
}

// A glob whose braces would be taken as they are finds nothing, which reads as "nothing uses this".
func TestGrepRefusesAGlobItCantRead(t *testing.T) {
	h := newHost(t, project(t, map[string]string{"a.ts": "oldName\n"}))
	_, token := invite(t, h, "Sam", "editor")
	if _, token, _ = h.Connected(token, "webrtc"); token == "" {
		t.Fatal("not connected")
	}
	for _, glob := range []string{"*.{ts,tsx}", "[!b].ts"} {
		if text, failed := run(t, h, token, "grep", map[string]any{"pattern": "oldName", "glob": glob}); !failed {
			t.Errorf("%s: %q", glob, text)
		}
	}
	if text, failed := run(t, h, token, "grep", map[string]any{"pattern": "oldName", "glob": "*.ts"}); failed || !strings.Contains(text, "a.ts") {
		t.Errorf("%v %q", failed, text)
	}
}

// An empty file would stay behind, and the agent would hear that its edit was written.
func TestDeletingAFileIsRefused(t *testing.T) {
	for _, diff := range []string{
		"--- a/old.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-package old\n",
		"diff --git a/old.go b/old.go\ndeleted file mode 100644\n--- a/old.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-package old\n",
	} {
		if text, err := ApplyPatch("package old\n", diff); err == nil || !strings.Contains(err.Error(), "delete") {
			t.Errorf("%q %v", text, err)
		}
	}
	// a line of the file's own that reads like that header
	if text, err := ApplyPatch("a\n", "--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n a\n+++ /dev/null\n"); err != nil || text != "a\n++ /dev/null\n" {
		t.Errorf("%q %v", text, err)
	}
}

// Over Tailscale too, an answer that was cut says so, and a failure stays one.
func TestLongAnswersSayTheyWereCut(t *testing.T) {
	link := webrtcLink(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < 4; i++ {
			json.NewEncoder(w).Encode(Chunk{Text: strings.Repeat("x", maxAnswer/2-1)})
		}
		json.NewEncoder(w).Encode(Chunk{Text: "it broke", Error: true, Done: true})
	}))
	defer server.Close()
	link.mu.Lock()
	link.transport, link.tailnet = "tailnet", strings.TrimPrefix(server.URL, "http://")
	link.mu.Unlock()
	text, failed := link.CallRaw(context.Background(), "list_dir", nil)
	if !failed || !strings.HasSuffix(text, "(answer cut at 1MB)") || strings.Count(text, "cut at") != 1 {
		t.Errorf("%v, %d characters, …%s", failed, len(text), text[max(0, len(text)-60):])
	}
}

// Shared windows' lines say which side they're from: a host you've joined can't pass for your own.
func TestSharedLinesSayTheirSide(t *testing.T) {
	link := webrtcLink(t)
	link.Event(Event{Type: "su", Win: "mine-window", N: 9, Data: "x"})
	h := newHost(t, project(t, nil))
	h.SharedFrames("host", []map[string]any{{"op": "create", "win": "mine-window", "title": "t", "data": ""}})
	h.mu.Lock()
	h.sharedTell(h.wins["mine-window"], Event{Type: "su", Win: "mine-window", N: 1}, "Sam")
	h.mu.Unlock()
	for side, feed := range map[string]*Feed{"guest": link.feed, "host": h.feed} {
		lines, _ := feed.Since(0)
		if all := strings.Join(lines, ""); !strings.Contains(all, `"side":"`+side+`"`) {
			t.Errorf("%s: %s", side, all)
		}
	}
}
