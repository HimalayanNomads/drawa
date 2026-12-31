package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A command that puts a folder where a file was: the project ends up the same.
func TestAFileBecomesAFolder(t *testing.T) {
	h, root, token := writeHost(t, map[string]string{"gen": "old\n", "x.txt": "x\n"}, &scriptRunner{script: `rm gen; mkdir gen; echo a > gen/a.go`})
	if text := build(t, h, token); content(root, "gen/a.go") != "a\n" {
		t.Error(text)
	}
}

// Decided edits are kept a while for the panel, not the whole files they wrote.
func TestDecidedEditsLetGoOfTheirFile(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	for i, approve := range []bool{true, false} {
		propose(t, h, token, map[string]any{"path": "n" + string(rune('0'+i)), "diff": "@@ -0,0 +1 @@\n+x\n"})
		id := waitPending(t, h, 1)[0].ID
		if p, err := h.Decide(id, approve); err != nil || (approve && p.NewHash != sha("x\n")) {
			t.Fatalf("%+v %v", p, err)
		}
		h.mu.Lock()
		if h.proposals[id].content != nil {
			t.Errorf("approved %v: still holds its file", approve)
		}
		h.mu.Unlock()
	}
	if content(root, "n0") != "x\n" {
		t.Error("not written")
	}
}

// macOS matches real paths, so a toolchain folder that's a link is allowed where it leads too.
func TestReadOnlyFoldersBehindLinks(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link, fake := filepath.Join(dir, "real"), filepath.Join(dir, "link"), filepath.Join(dir, "sandbox-exec")
	os.Mkdir(real, 0o755)
	os.Symlink(real, link)
	os.WriteFile(fake, []byte("#!/bin/sh\necho \"$2\"\n"), 0o755)
	spec := RunSpec{Argv: []string{"x"}, Source: dir, Root: dir, Timeout: time.Minute, MemoryMB: 512, ReadOnly: []string{link}}
	result, err := (&sandboxRunner{name: "sandbox-exec", bin: fake}).Run(context.Background(), spec)
	if err != nil || !strings.Contains(result.Output, `(subpath "`+real+`")`) {
		t.Errorf("%v %s", err, result.Output)
	}
}

// The executable bit can't travel, and the guest hears so on later returns as well.
func TestLaterReturnsTellOfTheExecutableBit(t *testing.T) {
	h, link, work := offlineWork(t, gitProject(t, map[string]string{"run.sh": "a\n"}))
	script := filepath.Join(work.Dir, "run.sh")
	back := func() ([]string, []string) {
		t.Helper()
		sent, _, byHand, err := link.ReturnOffline(context.Background(), OfflineWorks()[0])
		if err != nil {
			t.Fatal(err)
		}
		return sent, byHand
	}
	os.WriteFile(script, []byte("b\n"), 0o644)
	if sent, byHand := back(); len(sent) != 1 || len(byHand) != 0 {
		t.Fatalf("%q %q", sent, byHand)
	}
	decideAll(t, h, 1)
	os.Chmod(script, 0o755)
	if sent, byHand := back(); len(sent) != 0 || len(byHand) != 1 {
		t.Errorf("only the bit: %q %q", sent, byHand)
	}
	os.WriteFile(script, []byte("c\n"), 0o755)
	if sent, byHand := back(); len(sent) != 1 || len(byHand) != 1 {
		t.Errorf("both: %q %q", sent, byHand)
	}
	decideAll(t, h, 1)
}
