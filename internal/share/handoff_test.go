package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandoffTransfersMarkdownToIntendedGuest(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "x\n"}))
	sam, samToken := invite(t, h, "Sam", "editor")
	_, kaiToken := invite(t, h, "Kai", "editor")

	document := "# Fix the redirect\n\n## Conversation\n\n" + strings.Repeat("Keep existing URLs working.\n", 2000)
	id, err := h.Handoff(sam.ID, document)
	if err != nil {
		t.Fatal(err)
	}
	events, _ := h.Events(context.Background(), samToken, 0, 0)
	if last := events[len(events)-1]; last.Type != "takeover" || last.Handoff != id || last.Data != "" {
		t.Fatalf("unexpected takeover event: %+v", last)
	}
	if _, failed := run(t, h, kaiToken, "handoff_context", map[string]any{"id": id}); !failed {
		t.Fatal("another guest retrieved the conversation")
	}
	if got, failed := run(t, h, samToken, "handoff_context", map[string]any{"id": id}); failed || got != document {
		t.Fatal("the recipient did not get the complete Markdown")
	}
	if _, err := os.Stat(filepath.Join(h.Root(), ".drawa", "handoff.md")); !os.IsNotExist(err) {
		t.Fatalf("handoff created a separate note: %v", err)
	}

	if _, failed := run(t, h, samToken, "handback_context", map[string]any{"id": id, "markdown": document}); !failed {
		t.Fatal("guest returned context before the host requested it")
	}
	if err := h.Handback(); err != nil {
		t.Fatal(err)
	}
	if _, failed := run(t, h, samToken, "handoff_context", map[string]any{"id": id}); !failed {
		t.Fatal("released handoff was still retrievable")
	}
	if _, failed := run(t, h, kaiToken, "handback_context", map[string]any{"id": id, "markdown": document}); !failed {
		t.Fatal("another guest supplied handback context")
	}
	if got, failed := run(t, h, samToken, "handback_context", map[string]any{"id": id, "markdown": document}); failed {
		t.Fatal(got)
	}
	if _, failed := run(t, h, samToken, "handback_context", map[string]any{"id": id, "markdown": document}); !failed {
		t.Fatal("handback was accepted twice")
	}
}

func TestHandoffNeedsAConnectedGuest(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "x\n"}))
	guest, _, _ := h.Invite("Sam", "editor")
	if _, err := h.Handoff(guest.ID, "# Goal"); err == nil {
		t.Fatal("handed off to a guest who never connected")
	}
}
