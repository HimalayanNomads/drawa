package share

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func hostGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

// A file the host renames with git is gone under its old name: in the diff, and to an agent that has read it.
func TestRenamesTellOfTheOldName(t *testing.T) {
	root := gitProject(t, map[string]string{"a.go": "package a\n\nfunc A() {}\n"})
	h := newHost(t, root)
	sam, token := invite(t, h, "Sam", "editor")
	if _, token, _ = h.Connected(token, "webrtc"); token == "" {
		t.Fatal("not connected")
	}
	h.scan()
	hostGit(t, root, "mv", "a.go", "b.go")
	h.scan()
	if text, failed := run(t, h, token, "git_diff", map[string]any{"staged": true}); failed || !strings.Contains(text, "--- a/a.go\n+++ /dev/null") || !strings.Contains(text, "+++ b/b.go") {
		t.Errorf("%s", text)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, event := range h.guests[sam.ID].events {
		if event.Type == "file_changed" && event.Path == "a.go" && event.Hash == "" {
			return
		}
	}
	t.Errorf("%+v", h.guests[sam.ID].events)
}

// More changed files than one command line takes.
func TestDiffOfVeryManyFiles(t *testing.T) {
	files := map[string]string{}
	long := strings.Repeat("long-name-", 20)
	for i := 0; i < 12_000; i++ {
		files[fmt.Sprintf("d/%s%d", long, i)] = "a\n"
	}
	root := gitProject(t, files)
	for name := range files {
		os.WriteFile(filepath.Join(root, name), []byte("b\n"), 0o644)
	}
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	_, token, _ = h.Connected(token, "webrtc")
	if text, failed := run(t, h, token, "git_diff", nil); failed || !strings.Contains(text, "diff cut at 256KB") {
		t.Errorf("%v %.200s", failed, text)
	}
}

// An empty line between two hunks isn't a line of the first; one with more of the hunk after it is.
func TestBlankLinesAroundHunks(t *testing.T) {
	file := "a\nb\nc\nd\ne\nf\ng\nh\n"
	want := "a\nB\nc\nd\ne\nf\nG\nh\n"
	for _, gap := range []string{"", "\n", "\n\n", "\r\n"} {
		diff := "@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n" + gap + "@@ -6,3 +6,3 @@\n f\n-g\n+G\n h\n" + gap + "That is all.\n"
		if got, err := ApplyPatch(file, diff); err != nil || got != want {
			t.Errorf("gap %q: %q %v", gap, got, err)
		}
	}
	if got, err := ApplyPatch("a\n\nb\n", "@@ -1 +1 @@\n a\n\n-b\n+B\n"); err != nil || got != "a\n\nB\n" { // its counts are too low
		t.Errorf("%q %v", got, err)
	}
}

// Offline work still on its way when the link ends isn't lost without a word, and a decision made after joining again
// still reaches the page.
func TestOfflineWorkAcrossLinks(t *testing.T) {
	_, link, work := offlineWork(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	for i := 0; i < 5; i++ {
		os.WriteFile(filepath.Join(work.Dir, fmt.Sprintf("new%d.txt", i)), []byte("x\n"), 0o644)
	}
	from := link.feed.End()
	if sent, _, _, err := link.ReturnOffline(context.Background(), work); err != nil || len(sent) != 5 {
		t.Fatalf("%v %v", sent, err)
	}
	link.Leave()
	told := func(feed *Feed, from int) string {
		lines, _ := feed.Since(from)
		return strings.Join(lines, "")
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && strings.Count(told(link.feed, from), "connection ended") < 5; {
		time.Sleep(20 * time.Millisecond)
	}
	if text := told(link.feed, from); strings.Count(text, "connection ended") != 5 {
		t.Errorf("%s", text)
	}

	old, again := webrtcLink(t), webrtcLink(t)
	old.Host, again.Host = "aaaaaaaaaaaaaaaa", "aaaaaaaaaaaaaaaa"
	old.awaitDecision("p-0a1b", "h-1")
	again.Carry(old)
	again.Event(Event{Type: "proposal", Proposal: "p-0a1b", Path: "a.txt", State: StateRejected})
	if text := told(again.feed, 0); !strings.Contains(text, "offline-return") {
		t.Errorf("%s", text)
	}
}
