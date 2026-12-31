package share

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The wait of a connection that's gone doesn't take the news meant for the one after it.
func TestEveryWaitHearsAnEvent(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	guest, token := invite(t, h, "Sam", "editor")
	const waits = 3
	heard := make(chan int, waits)
	for range waits {
		go func() {
			events, _ := h.Events(context.Background(), token, 0, 3*time.Second)
			heard <- len(events)
		}()
	}
	time.Sleep(200 * time.Millisecond)
	h.mu.Lock()
	h.pushLocked(h.guests[guest.ID], Event{Type: "takeover"})
	h.mu.Unlock()
	for range waits {
		if n := <-heard; n != 1 {
			t.Errorf("a wait ended with %d events", n)
		}
	}
}

// A file an offline copy goes without is listed, whatever kept it out.
func TestSnapshotListsUnreadableFiles(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := gitProject(t, map[string]string{"a.txt": "a\n", "locked.txt": "l\n"})
	os.Chmod(filepath.Join(root, "locked.txt"), 0)
	_, _, work := offlineWork(t, root)
	if !contains(work.Skipped, "locked.txt") {
		t.Errorf("left out without a word: %q", work.Skipped)
	}
}
