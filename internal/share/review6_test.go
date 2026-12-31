package share

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What a sandboxed command keeps in memory as files is capped too, wherever it writes them.
func TestSandboxCapsFilesInMemory(t *testing.T) {
	s, ok := detectRunner().(*sandboxRunner)
	if !ok || !s.sized {
		t.Skip("no bwrap with --size here")
	}
	dir := t.TempDir()
	script := `for at in /tmp /dev/shm /dev /; do dd if=/dev/zero of=$at/big bs=1M count=80 2>/dev/null && echo "filled $at"; done; echo x > /tmp/small && echo y > /dev/null && echo fine`
	result, err := s.Run(context.Background(), RunSpec{Argv: []string{"/bin/sh", "-c", script}, Source: dir, Root: dir, Timeout: time.Minute, MemoryMB: 64})
	if err != nil || strings.Contains(result.Output, "filled") {
		t.Errorf("%+v %v", result, err)
	}
	result, _ = s.Run(context.Background(), RunSpec{Argv: []string{"/bin/sh", "-c", "echo x > /tmp/a && echo y > /dev/shm/a && echo z > /dev/null && echo fine"}, Source: dir, Root: dir, Timeout: time.Minute, MemoryMB: 64})
	if !strings.Contains(result.Output, "fine") {
		t.Errorf("ordinary writes fail: %+v", result)
	}
}

// A decision isn't pushed out by files changing.
func TestDecisionOutlivesManyChanges(t *testing.T) {
	link := webrtcLink(t)
	page(t, link, func(string) []Chunk { return []Chunk{{Text: "fine"}, {Done: true}} })
	link.Event(Event{Type: "proposal", Proposal: "p-0a1b", Path: "a.txt", State: StateRejected})
	for i := range maxNotices + 10 {
		link.Event(Event{Type: "file_changed", Path: fmt.Sprintf("f%d.txt", i), Hash: "00"})
	}
	text, _ := link.Call(context.Background(), "a", "read_file", nil)
	if !strings.Contains(text, "p-0a1b") || !strings.Contains(text, "f49.txt") || strings.Count(text, "\n- ") != maxNotices {
		t.Errorf("%q", text)
	}
}

// Files that configure tools with code wait for the host under every setting.
func TestToolConfigsAlwaysAsk(t *testing.T) {
	for _, rel := range []string{".vimrc", ".gvimrc", ".nvimrc"} { // exrc reads these from the project, as it does .exrc
		if !matchAny(BuiltinWriteDeny, rel, true) {
			t.Errorf("%s can be written", rel)
		}
	}
	for _, rel := range []string{".prettierrc.js", "web/.mocharc.cjs", ".lintstagedrc.mjs", "gulpfile.js", "Gruntfile.js", "a/BUILD.bazel", "WORKSPACE", "rules.bzl"} {
		if !matchAny(BuiltinAlwaysAsk, rel, true) {
			t.Errorf("%s doesn't", rel)
		}
	}
	if matchAny(BuiltinAlwaysAsk, "src/arc.js", true) {
		t.Error("src/arc.js does")
	}
}

// A file sent back once that has become a folder is a deleted one; the rest still goes.
func TestReturnAfterAFileBecameAFolder(t *testing.T) {
	root := gitProject(t, map[string]string{"util.go": "u\n", "a.txt": "a\n"})
	_, link, work := offlineWork(t, root)
	sent := []byte("u2\n")
	os.WriteFile(filepath.Join(work.Dir, "util.go"), sent, 0o644)
	if err := work.keepSent([]OfflineChange{{Path: "util.go"}}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "util.go"), sent, 0o644) // the host took it
	os.Remove(filepath.Join(work.Dir, "util.go"))
	os.MkdirAll(filepath.Join(work.Dir, "util.go"), 0o755)
	os.WriteFile(filepath.Join(work.Dir, "util.go", "x.go"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(work.Dir, "a.txt"), []byte("a2\n"), 0o644)
	work, _ = readOffline(work.ID)
	changes, err := link.sinceSent(context.Background(), work)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, change := range changes {
		seen[change.Path] = change.Deleted
	}
	if deleted, ok := seen["util.go"]; !ok || !deleted {
		t.Errorf("%+v", changes)
	}
	if _, ok := seen["a.txt"]; !ok {
		t.Errorf("a.txt isn't sent: %+v", changes)
	}
}
