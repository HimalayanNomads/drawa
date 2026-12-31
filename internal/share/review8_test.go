package share

import (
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
