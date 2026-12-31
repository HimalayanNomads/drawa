package share

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A branch switch tells the guests once, so a decision made around then isn't pushed out of the page's feed.
func TestABranchSwitchDoesntDrownADecision(t *testing.T) {
	files := map[string]string{"a.txt": "a\n"}
	for i := range 700 {
		files[fmt.Sprintf("src/f%d.txt", i)] = "old\n"
	}
	root := gitProject(t, files)
	h := newHost(t, root)
	guests := map[string]string{}
	for _, name := range []string{"Sam", "Kim", "Lee"} {
		guest, _ := invite(t, h, name, "editor")
		guests[name] = guest.ID
		h.mu.Lock()
		h.guests[guest.ID].Transport = "webrtc"
		h.mu.Unlock()
	}
	h.scan()
	offset := h.feed.End()
	h.mu.Lock()
	h.pushLocked(h.guests[guests["Sam"]], Event{Type: "proposal", Proposal: "p-1", State: "approved"})
	h.mu.Unlock()
	for i := range 700 {
		os.WriteFile(filepath.Join(root, fmt.Sprintf("src/f%d.txt", i)), []byte("a new one\n"), 0o644)
	}
	h.scan()
	lines, _ := h.feed.Since(offset)
	if all := strings.Join(lines, ""); !strings.Contains(all, `"p-1"`) || strings.Contains(all, `"gap"`) || strings.Count(all, "file_changed") != 3 {
		t.Errorf("%d lines, a gap: %v", len(lines), strings.Contains(all, `"gap"`))
	}
	// and one that changes back afterwards is still announced
	os.WriteFile(filepath.Join(root, "src/f1.txt"), []byte("again\n"), 0o644)
	h.scan()
	if lines, _ := h.feed.Since(offset); !strings.Contains(strings.Join(lines, ""), "src/f1.txt") {
		t.Error("a later change isn't announced")
	}
	link := &Link{feed: NewFeed(nil)}
	link.Event(Event{Type: "file_changed"})
	if len(link.notices) != 1 || !strings.Contains(link.notices[0].text, "many files") {
		t.Errorf("%+v", link.notices)
	}
	// a guest on Tailscale reads its own events: the page has nothing to pass on
	h.mu.Lock()
	lee := h.guests[guests["Lee"]]
	lee.Transport = "tailnet"
	offset, before := h.feed.End(), len(lee.events)
	h.pushLocked(lee, Event{Type: "file_changed", Path: "a.txt"})
	h.mu.Unlock()
	if h.feed.End() != offset || len(lee.events) != before+1 {
		t.Error("the page gets a Tailscale guest's events")
	}
}
