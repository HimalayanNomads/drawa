package checkpoint

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"drawa/internal/config"
)

// project makes a git repo with one commit and points Root at dir inside it ("" for its top).
func project(t *testing.T, sub string) (root string, write func(p, s string), read func(p string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo, _ := filepath.EvalSymlinks(t.TempDir())
	root = filepath.Join(repo, sub)
	write = func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s), 0o644)
	}
	read = func(p string) string {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			return "<gone>"
		}
		return string(b)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.email=a@b", "-c", "user.name=a"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write("kept.txt", "kept\n")
	write("edited.txt", "one\n")
	write("gone.txt", "gone\n")
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "init")
	write("untracked.txt", "mine\n") // untracked before the turn: still snapshotted
	saved := config.Root
	config.Root = root
	t.Cleanup(func() {
		config.Root = saved
		Forget("card")
	})
	return root, write, read
}

func turn(t *testing.T, uuid string, edits func()) {
	t.Helper()
	Start("card", uuid)
	edits()
	End("card")
	settle()
}

// settle waits for every after-snapshot End started (they're taken in the background), so a test's next edit can't
// land in the turn before it.
func settle() {
	mu.Lock()
	c := cards["card"]
	mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	spans := append([]*span(nil), c.spans...)
	c.mu.Unlock()
	for _, s := range spans {
		<-s.ended
	}
}

func TestUndoTurn(t *testing.T) {
	for _, sub := range []string{"", "sub"} {
		t.Run("root="+sub, func(t *testing.T) {
			root, write, read := project(t, sub)
			turn(t, "m1", func() {
				write("edited.txt", "two\n")
				write("untracked.txt", "agent rewrote it whole\n")
				write("new/made.txt", "made\n")
				os.Remove(filepath.Join(root, "gone.txt"))
			})
			files, err := Plan("card", "m1")
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"edited.txt": "modified", "untracked.txt": "modified", "new/made.txt": "added", "gone.txt": "deleted"}
			if len(files) != len(want) {
				t.Fatalf("plan = %+v", files)
			}
			for _, f := range files {
				if want[f.Path] != f.Change || f.Stale {
					t.Fatalf("plan = %+v", files)
				}
			}
			restored, left, err := Undo("card", "m1")
			if err != nil || len(restored) != 4 || len(left) != 0 {
				t.Fatalf("undo: %v %v %v", restored, left, err)
			}
			for p, s := range map[string]string{"edited.txt": "one\n", "untracked.txt": "mine\n", "gone.txt": "gone\n", "new/made.txt": "<gone>", "kept.txt": "kept\n"} {
				if got := read(p); got != s {
					t.Errorf("%s = %q, want %q", p, got, s)
				}
			}
			if _, _, err := Undo("card", "m1"); !errors.Is(err, ErrDone) {
				t.Fatalf("second undo: %v", err)
			}
		})
	}
}

// A file changed again after the turn (by a later turn, another session or you) is left as it is.
func TestUndoLeavesLaterChanges(t *testing.T) {
	_, write, read := project(t, "")
	turn(t, "m1", func() {
		write("edited.txt", "two\n")
		write("kept.txt", "turn one\n")
	})
	turn(t, "m2", func() { write("edited.txt", "three\n") })
	files, _ := Plan("card", "m1")
	stale := map[string]bool{}
	for _, f := range files {
		stale[f.Path] = f.Stale
	}
	if !stale["edited.txt"] || stale["kept.txt"] {
		t.Fatalf("plan = %+v", files)
	}
	restored, left, err := Undo("card", "m1")
	if err != nil || !slices.Equal(restored, []string{"kept.txt"}) || !slices.Equal(left, []string{"edited.txt"}) {
		t.Fatalf("undo: %v %v %v", restored, left, err)
	}
	if read("edited.txt") != "three\n" || read("kept.txt") != "kept\n" {
		t.Fatalf("files: %q %q", read("edited.txt"), read("kept.txt"))
	}
	// undoing the newer turn first, then the older one, takes both back
	if _, _, err := Undo("card", "m2"); err != nil {
		t.Fatal(err)
	}
	if read("edited.txt") != "two\n" {
		t.Fatalf("after undoing m2: %q", read("edited.txt"))
	}
}

// A message sent while a turn runs shares its checkpoint; an unknown one, or one whose turn is running, can't be undone.
func TestQueuedAndRunning(t *testing.T) {
	_, write, read := project(t, "")
	Start("card", "m1")
	write("edited.txt", "two\n")
	Start("card", "m2") // queued behind m1
	if _, err := Plan("card", "m2"); !errors.Is(err, ErrBusy) {
		t.Fatalf("running turn: %v", err)
	}
	End("card")
	if _, _, err := Undo("card", "m2"); err != nil {
		t.Fatal(err)
	}
	if read("edited.txt") != "one\n" {
		t.Fatalf("edited.txt = %q", read("edited.txt"))
	}
	if _, err := Plan("card", "nope"); !errors.Is(err, ErrNone) {
		t.Fatalf("unknown message: %v", err)
	}
}

// Outside a git repository nothing is snapshotted, and undo says why.
func TestNoRepo(t *testing.T) {
	saved := config.Root
	config.Root = t.TempDir()
	t.Cleanup(func() { config.Root = saved; Forget("card") })
	Start("card", "m1")
	End("card")
	if _, err := Plan("card", "m1"); !errors.Is(err, ErrNone) {
		t.Fatalf("no repo: %v", err)
	}
}

func TestParseRaw(t *testing.T) {
	out := ":100644 100644 a b M\x00x.go\x00:000000 100644 0 c A\x00dir/ü.txt\x00:160000 160000 d e M\x00nested\x00:100644 000000 f 0 D\x00old\x00"
	got := parseRaw(out)
	want := []File{{Path: "x.go", Change: "modified"}, {Path: "dir/ü.txt", Change: "added"}, {Path: "old", Change: "deleted"}}
	if !slices.Equal(got, want) {
		t.Fatalf("parseRaw = %+v", got)
	}
}

// A turn that changes the ignore rules: the files they newly hide or show are left alone, never deleted or
// overwritten (one snapshot couldn't see them).
func TestIgnoreRulesChanged(t *testing.T) {
	_, write, read := project(t, "")
	write(".gitignore", ".env\n")
	write(".env", "SECRET=1\n")
	turn(t, "m1", func() {
		write(".gitignore", "untracked.txt\n") // shows .env, hides untracked.txt
	})
	write("untracked.txt", "edited after the turn\n")
	files, err := Plan("card", "m1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]File{}
	for _, f := range files {
		got[f.Path] = f
	}
	// .env reads as added (newly shown); untracked.txt as deleted (newly hidden), and it's still on disk
	if !got[".env"].Ignored || !got["untracked.txt"].Stale || got[".gitignore"].Ignored || got[".gitignore"].Stale {
		t.Fatalf("plan = %+v", files)
	}
	restored, left, err := Undo("card", "m1")
	if err != nil || !slices.Equal(restored, []string{".gitignore"}) || len(left) != 2 {
		t.Fatalf("undo: %v %v %v", restored, left, err)
	}
	if read(".env") != "SECRET=1\n" || read("untracked.txt") != "edited after the turn\n" || read(".gitignore") != ".env\n" {
		t.Fatalf("files: %q %q %q", read(".env"), read("untracked.txt"), read(".gitignore"))
	}
}

// A message whose send failed takes its checkpoint back: the next message's turn starts its own.
func TestCancel(t *testing.T) {
	_, write, read := project(t, "")
	Start("card", "m1")
	Cancel("card", "m1")
	write("edited.txt", "made by you, not a turn\n")
	turn(t, "m2", func() { write("kept.txt", "turn\n") })
	if _, err := Plan("card", "m1"); !errors.Is(err, ErrNone) {
		t.Fatalf("cancelled message: %v", err)
	}
	restored, _, err := Undo("card", "m2")
	if err != nil || !slices.Equal(restored, []string{"kept.txt"}) {
		t.Fatalf("undo: %v %v", restored, err)
	}
	if read("edited.txt") != "made by you, not a turn\n" {
		t.Fatalf("edited.txt = %q", read("edited.txt"))
	}
}

// Something now sits where a deleted file would go back, or under it: undo leaves the path alone, never removing the
// folder or file that's there now.
func TestUndoLeavesWhatNowSitsThere(t *testing.T) {
	root, write, read := project(t, "")
	write("d/a.txt", "a\n")
	turn(t, "m1", func() {
		os.Remove(filepath.Join(root, "gone.txt"))
		os.RemoveAll(filepath.Join(root, "d"))
	})
	write("gone.txt/inside.txt", "your folder\n") // a folder where the turn deleted a file
	write("d", "your file\n")                     // a file where the turn deleted a folder's file
	files, err := Plan("card", "m1")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !f.Stale {
			t.Fatalf("plan = %+v", files)
		}
	}
	if _, _, err := Undo("card", "m1"); err != nil {
		t.Fatal(err)
	}
	if read("gone.txt/inside.txt") != "your folder\n" || read("d") != "your file\n" {
		t.Fatalf("files: %q %q", read("gone.txt/inside.txt"), read("d"))
	}
}

// A deleted file comes back even when the folder it was in now holds only ignored files (git then lists the whole
// folder as ignored).
func TestUndoRestoresBesideIgnored(t *testing.T) {
	root, write, read := project(t, "")
	write(".gitignore", "__pycache__/\n")
	write("pkg/mod.py", "code\n")
	write("pkg/__pycache__/mod.pyc", "bytes\n")
	turn(t, "m1", func() { os.Remove(filepath.Join(root, "pkg/mod.py")) })
	restored, left, err := Undo("card", "m1")
	if err != nil || !slices.Equal(restored, []string{"pkg/mod.py"}) || len(left) != 0 {
		t.Fatalf("undo: %v %v %v", restored, left, err)
	}
	if read("pkg/mod.py") != "code\n" {
		t.Fatalf("pkg/mod.py = %q", read("pkg/mod.py"))
	}
}
