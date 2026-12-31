package share

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A kicked guest's edits still waiting for a review aren't reviewed: each review costs the host.
func TestQueuedReviewsStopWithTheGuest(t *testing.T) {
	files := map[string]string{}
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		files[name+".txt"] = "a\n"
	}
	h := newHost(t, gitProject(t, files))
	sam, token := invite(t, h, "Sam", "editor")
	h.SetApproval(sam.ID, ApproveAuto, "claude")
	var reviews atomic.Int32
	release := make(chan struct{})
	h.review = func(string, string, string) (bool, string) {
		reviews.Add(1)
		<-release
		return true, `{"verdict":"ask","reason":""}`
	}
	for name := range files {
		propose(t, h, token, map[string]any{"path": name, "diff": "@@ -1 +1 @@\n-a\n+b\n", "baseHash": sha("a\n")})
	}
	for range 200 {
		if len(h.State()["proposals"].([]Proposal)) == len(files) && reviews.Load() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	h.Kick(sam.ID)
	close(release)
	time.Sleep(300 * time.Millisecond)
	if n := int(reviews.Load()); n == 0 || n > cap(h.reviews) {
		t.Errorf("%d reviews", n)
	}
}

// Mid-merge git lists a conflicted file three times; grep and the copy for commands see it once.
func TestConflictedFileIsListedOnce(t *testing.T) {
	root := gitProject(t, map[string]string{"f.txt": "one\n"})
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Run() // the merge fails, as it should
	}
	git("checkout", "-qb", "other")
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("two\n"), 0o644)
	git("commit", "-qam", "two")
	git("checkout", "-q", "-")
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("three\n"), 0o644)
	git("commit", "-qam", "three")
	git("merge", "other")
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")
	if text, _ := run(t, h, token, "grep", map[string]any{"pattern": "^two"}); strings.Count(text, "f.txt:") != 1 {
		t.Errorf("grep: %s", text)
	}
}

// One file the host's user can't read doesn't stop every command and check.
func TestUnreadableFileIsLeftOut(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	root := gitProject(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	os.WriteFile(filepath.Join(root, "locked"), nil, 0)
	hashes, err := newHost(t, root).copyProject(t.TempDir())
	if _, locked := hashes["locked"]; err != nil || len(hashes) != 2 || locked {
		t.Errorf("%v, %v", hashes, err)
	}
}

// Searching through a link to a folder finds what's in the folder.
func TestSearchThroughALink(t *testing.T) {
	root := gitProject(t, map[string]string{"config/app.yml": "port: 1\n"})
	os.Symlink("config", filepath.Join(root, "cfg"))
	os.WriteFile(filepath.Join(root, "config", "app.yml"), []byte("port: 2\n"), 0o644)
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")
	for tool, args := range map[string]map[string]any{"grep": {"path": "cfg", "pattern": "port"}, "git_diff": {"path": "cfg"}} {
		if text, _ := run(t, h, token, tool, args); !strings.Contains(text, "port: 2") {
			t.Errorf("%s: %s", tool, text)
		}
	}
}

// A sandbox the system forbids is no sandbox, rather than every command seeming to fail.
func TestForbiddenSandboxIsNone(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/bin/sh\necho 'setting up uid map: Permission denied' >&2\nexit 1\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	h.runner = detectRunner()
	if state := h.State(); state["sandbox"] != "" || state["sandboxError"] != "setting up uid map: Permission denied" {
		t.Errorf("%q, %q", state["sandbox"], state["sandboxError"])
	}
}

// A refusal doesn't tell guests where the project is on the host's disk.
func TestErrorsLeaveOutTheHostsFolders(t *testing.T) {
	root := gitProject(t, map[string]string{"README.md": "a\n"})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	for tool, args := range map[string]map[string]any{
		"propose_edit": {"path": "README.md/x", "diff": "@@ -0,0 +1 @@\n+a\n", "baseHash": ""}, "read_file": {"path": "README.md/x"}, "list_dir": {"path": "README.md/x"},
	} {
		if text, failed := run(t, h, token, tool, args); !failed || strings.Contains(text, filepath.Dir(root)) {
			t.Errorf("%s: %s", tool, text)
		}
	}
}

// The audit log stays out of git in a project with a .drawa/.gitignore of its own.
func TestAuditLogIsIgnoredBesideAnotherList(t *testing.T) {
	root := gitProject(t, map[string]string{".drawa/.gitignore": "notes.md"})
	newHost(t, root)
	newHost(t, root)
	if own, _ := os.ReadFile(filepath.Join(root, ".drawa", ".gitignore")); string(own) != "notes.md\naudit.jsonl\n" {
		t.Errorf("%q", own)
	}
}

// A guest whose access ended is told so, not shown as still joining.
func TestLinkSaysItEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	link := &Link{transport: "webrtc", feed: NewFeed(nil), ctx: ctx, cancel: cancel, calls: map[string]chan []Chunk{}}
	link.Event(Event{Type: "kicked", Reason: "The host stopped sharing."})
	if link.State()["ended"] != "The host stopped sharing." {
		t.Errorf("%v", link.State())
	}
}
