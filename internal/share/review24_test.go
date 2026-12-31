package share

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Of two quick edits to share.json the later one is in force, however the calls that notice them overlap.
func TestLastConfigEditWins(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	file := filepath.Join(root, ConfigFile)
	os.MkdirAll(filepath.Dir(file), 0o755)
	at := time.Now()
	for round := range 150 {
		var calls sync.WaitGroup
		for edit := range 6 {
			// put in place whole, as an editor does
			os.WriteFile(file+".new", fmt.Appendf(nil, `{"deny":["%d-%d"],"roles":{"viewer":{"read":["**"]}}}`, round, edit), 0o644)
			at = at.Add(time.Second)
			os.Chtimes(file+".new", at, at)
			os.Rename(file+".new", file)
			calls.Add(1)
			go func() { defer calls.Done(); h.reloadConfig() }()
		}
		calls.Wait()
		h.reloadConfig()
		if deny := h.guard.config().Deny; len(deny) != 1 || deny[0] != fmt.Sprintf("%d-5", round) {
			t.Fatalf("round %d: %q is in force", round, deny)
		}
	}
}

// Joining the same host again with a new code keeps the guest's choice to take over by itself; another host's doesn't.
func TestAutoAcceptIsCarried(t *testing.T) {
	old := &Link{Host: "h1", autoAccept: true}
	for host, want := range map[string]bool{"h1": true, "h2": false} {
		link := &Link{Host: host}
		link.Carry(old)
		if link.autoAccept != want {
			t.Errorf("%s: %v", host, link.autoAccept)
		}
	}
}
