package share

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A folder git tracks that has become a link out of the project isn't followed into a copy a guest's code runs on.
func TestCopiesStayInsideTheProject(t *testing.T) {
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "x"), []byte("private\n"), 0o644)
	root := gitProject(t, map[string]string{"data/x": "x\n", "a.txt": "a\n", "secrets/y": "y\n", "conf/y": "z\n"})
	os.RemoveAll(filepath.Join(root, "data"))
	os.Symlink(outside, filepath.Join(root, "data"))
	os.RemoveAll(filepath.Join(root, "conf"))
	os.Symlink("secrets", filepath.Join(root, "conf"))
	h, dir := newHost(t, root), t.TempDir()
	hashes, err := h.copyProject(dir)
	if err != nil || hashes["a.txt"] != sha("a\n") {
		t.Fatalf("%v %v", hashes, err)
	}
	for _, rel := range []string{"data/x", "conf/y", "secrets/y"} {
		if content(dir, rel) != "" || hashes[rel] != "" {
			t.Errorf("%s is in the copy: %q", rel, content(dir, rel))
		}
	}
}

// Approving writes the file the host was shown, not one a link leads to since.
func TestApprovalWritesTheFileShown(t *testing.T) {
	root := gitProject(t, map[string]string{"v1/a": "a\n", "v2/a": "a\n"})
	link := filepath.Join(root, "current")
	os.Symlink("v1", link)
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	propose(t, h, token, map[string]any{"path": "current/config.ts", "diff": "@@ -0,0 +1 @@\n+x\n"})
	id := waitPending(t, h, 1)[0].ID
	os.Remove(link)
	os.Symlink("v2", link)
	if p, _ := h.Decide(id, true); p.State != StateBounced || content(root, "v2/config.ts") != "" {
		t.Errorf("%+v", p)
	}
}

// Git failing to list the files isn't a project without files.
func TestAListThatFailsIsSaid(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "needle\n"})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	h.repos()
	os.WriteFile(filepath.Join(root, ".git", "index"), []byte("broken"), 0o644)
	if text, failed := run(t, h, token, "grep", map[string]any{"pattern": "needle"}); !failed || !strings.Contains(text, "couldn't list") {
		t.Errorf("%v %q", failed, text)
	}
	if _, err := h.copyProject(t.TempDir()); err == nil {
		t.Error("a check would run on an empty copy")
	}
}

// A guest asked for their progress hears when a new handoff leaves it nowhere to go, and the host's page knows of it.
func TestReplacingAGuestStillToAnswer(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, _ := invite(t, h, "Sam", "editor")
	kim, _ := invite(t, h, "Kim", "editor")
	h.Handoff(sam.ID, HandoffDoc{Brief: "# Task"})
	h.Handback()
	if h.State()["returning"] != sam.ID {
		t.Error("the page can't warn")
	}
	h.Handoff(kim.ID, HandoffDoc{Brief: "# Other"})
	h.mu.Lock()
	defer h.mu.Unlock()
	if last := h.guests[sam.ID].events[len(h.guests[sam.ID].events)-1]; last.Type != "release" || last.Handoff != "" || h.returnTo != "" {
		t.Errorf("%+v", last)
	}
}

// Not every system's bwrap knows --clearenv, and an invite can't point Drawa at this machine's own services.
func TestOldBwrapAndLocalInvites(t *testing.T) {
	if slices.Contains(BwrapArgv("bwrap", RunSpec{Argv: []string{"x"}, Root: "/a", Source: "/a"}), "--clearenv") {
		t.Error("--clearenv")
	}
	joinLoopback = false
	defer func() { joinLoopback = true }()
	if _, err := Join(JoinInfo{Token: strings.Repeat("ab", 32), Tailnet: "127.0.0.1:9000"}, NewFeed(nil)); err == nil {
		t.Error("joins a host on this machine")
	}
}
