package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListDirCacheInvalidatesOnChange(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": "package a\n"})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	run(t, h, token, "list_dir", map[string]any{"path": "src"})
	if h.dirs.size() != 1 {
		t.Fatalf("cache holds %d folders after one listing", h.dirs.size())
	}
	os.WriteFile(filepath.Join(root, "src", "b.go"), []byte("package a\n"), 0o644)
	if list, _ := run(t, h, token, "list_dir", map[string]any{"path": "src"}); !strings.Contains(list, "b.go") {
		t.Fatalf("new file missing from the listing: %q", list)
	}
	h.fileChanged("src/b.go")
	if h.dirs.size() != 0 {
		t.Fatal("a file-change event left its folder's listing cached")
	}
}

func TestScanAnnouncesHostChanges(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": "package a\n", ".env": "K=1\n"})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")
	h.scan() // the baseline
	os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a // host's agent\n"), 0o644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("K=2\n"), 0o644)
	h.scan()
	events, _ := h.Events(context.Background(), token, 0, 0)
	if len(events) != 1 || events[0].Type != "file_changed" || events[0].Path != "src/a.go" || events[0].Hash != sha("package a // host's agent\n") {
		t.Fatalf("events after the host's edit: %+v", events)
	}
	os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n"), 0o644) // reverted: leaves git's list
	h.scan()
	events, _ = h.Events(context.Background(), token, events[0].Seq, 0)
	if len(events) != 1 || events[0].Hash != sha("package a\n") {
		t.Fatalf("events after the revert: %+v", events)
	}
	h.fileChanged("src/a.go") // the same content again (an approved edit, then the scan that sees it)
	if again, _ := h.Events(context.Background(), token, events[0].Seq, 0); len(again) != 0 {
		t.Fatalf("one write announced twice: %+v", again)
	}
	for _, line := range h.feed.lines {
		if strings.Contains(line, ".env") {
			t.Fatalf("a denied file's change reached the page feed for guests: %s", line)
		}
	}
}
