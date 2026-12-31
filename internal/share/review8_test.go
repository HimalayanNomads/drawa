package share

import "testing"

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
