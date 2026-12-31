package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A folder of the copy swapped for a link doesn't send the host what it leads to.
func TestReturnNeverReadsThroughALink(t *testing.T) {
	root := gitProject(t, map[string]string{"conf/app.json": "a\n"})
	_, link, work := offlineWork(t, root)
	os.WriteFile(filepath.Join(work.Dir, "conf/app.json"), []byte("b\n"), 0o644)
	os.WriteFile(filepath.Join(work.Dir, "conf/new.json"), []byte("n\n"), 0o644) // not in the snapshot: git won't call it deleted
	changes, err := link.sinceSent(context.Background(), work)
	if err != nil || len(changes) != 2 {
		t.Fatalf("%+v %v", changes, err)
	}
	if err := work.keepSent(changes); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "conf/app.json"), []byte("b\n"), 0o644) // the host took both
	os.WriteFile(filepath.Join(root, "conf/new.json"), []byte("n\n"), 0o644)
	private := t.TempDir()
	for _, name := range []string{"app.json", "new.json"} {
		os.WriteFile(filepath.Join(private, name), []byte("PRIVATE\n"), 0o600)
	}
	os.RemoveAll(filepath.Join(work.Dir, "conf"))
	os.Symlink(private, filepath.Join(work.Dir, "conf"))
	work, _ = readOffline(work.ID)
	changes, err = link.sinceSent(context.Background(), work)
	if err != nil {
		t.Fatal(err)
	}
	gone := 0
	for _, change := range changes {
		if strings.Contains(change.Diff+string(change.data), "PRIVATE") {
			t.Errorf("sent: %+v", change)
		}
		if change.Deleted {
			gone++
		}
	}
	if gone != 2 {
		t.Errorf("%d listed as deleted: %+v", gone, changes)
	}
}

// A file Drawa can't read isn't announced as deleted; one that's gone is.
func TestUnreadableFileIsNotDeleted(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	told := func() (string, bool) {
		h.mu.Lock()
		defer h.mu.Unlock()
		hash, ok := h.announced["a.txt"]
		return hash, ok
	}
	file := filepath.Join(root, "a.txt")
	os.Chmod(file, 0)
	h.fileChanged("a.txt")
	if hash, ok := told(); ok {
		t.Errorf("announced with %q", hash)
	}
	os.Remove(file)
	h.fileChanged("a.txt")
	if hash, ok := told(); !ok || hash != "" {
		t.Errorf("a deleted file: %q %v", hash, ok)
	}
}

// An edit approved for the host that can't be written says so where they decide it.
func TestFailedAutomaticWriteIsShown(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	for _, mode := range []string{ApproveAll, ApproveAuto} {
		root := gitProject(t, map[string]string{"src/a.go": original})
		h := newHost(t, root)
		h.review = func(_, _, _ string) (bool, string) { return true, `{"verdict":"approve","reason":"fine"}` }
		sam, token := invite(t, h, "Sam", "editor")
		h.SetApproval(sam.ID, mode, "")
		os.Chmod(filepath.Join(root, "src"), 0o555)
		answer := propose(t, h, token, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)})
		note, id := "", ""
		for i := 0; i < 100 && !strings.Contains(note, "couldn’t be written"); i++ {
			time.Sleep(20 * time.Millisecond)
			h.mu.Lock()
			for _, p := range h.proposals {
				note, id = p.ReviewNote, p.ID
			}
			h.mu.Unlock()
		}
		os.Chmod(filepath.Join(root, "src"), 0o755)
		if !strings.Contains(note, "couldn’t be written") {
			t.Errorf("%s: note %q", mode, note)
		}
		if _, err := h.decide(id, true, ByHost); err != nil { // and the host can still approve it
			t.Error(err)
		}
		<-answer
	}
}
