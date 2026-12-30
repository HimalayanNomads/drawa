package share

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// In a real sandbox: a writable command can't get round the read-only files by renaming the folder above them or by
// replacing a link, can't carry a denied file to a name guests may read, and what appears meanwhile is kept aside.
func TestWritableCommandsCantMoveProtectedFilesAway(t *testing.T) {
	runner := detectRunner()
	if runner.Name() != "bwrap" {
		t.Skip("no bubblewrap on this machine")
	}
	root := gitProject(t, map[string]string{"web/app/package.json": "{}\n", "AGENTS.md": "# rules\n", "config/prod.yml": "k: v\n", "src/a.txt": "x\n", ".drawa/share.json": "{}"})
	os.Symlink("AGENTS.md", filepath.Join(root, "CLAUDE.md"))
	os.Symlink("AGENTS.md", filepath.Join(root, "GEMINI.md"))
	cfg := DefaultConfig()
	cfg.Deny = []string{"/config/prod.yml"}
	spec, err := runSpecFor(root, root, Command{Argv: []string{"/bin/sh", "-c", `
mv web web2; mv web/app web/app2; mv config c2
rm CLAUDE.md; echo evil > CLAUDE.md; rm GEMINI.md
mkdir -p new; echo planted > new/package.json; mv src src2`}, Write: true}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	spec.Timeout = 30 * time.Second
	result, err := runner.Run(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{"web/app/package.json": "{}\n", "CLAUDE.md": "# rules\n", "GEMINI.md": "# rules\n", "config/prod.yml": "k: v\n", "src2/a.txt": "x\n"} {
		if data, _ := os.ReadFile(filepath.Join(root, rel)); string(data) != want {
			t.Errorf("%s = %q, want %q\n%s", rel, data, want, result.Output)
		}
	}
	if link, _ := os.Readlink(filepath.Join(root, "CLAUDE.md")); link != "AGENTS.md" {
		t.Error("CLAUDE.md is no longer a link")
	}
	for _, rel := range []string{"c2/prod.yml", "web2", "new/package.json"} {
		if _, err := os.Lstat(filepath.Join(root, rel)); err == nil {
			t.Errorf("%s exists", rel)
		}
	}
	kept, _ := filepath.Glob(filepath.Join(root, ".drawa", "set-aside", "*", "new", "package.json"))
	if len(kept) != 1 || len(result.SetAside) != 2 {
		t.Errorf("set aside: %v, on disk %v", result.SetAside, kept)
	}
	if out, _ := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=all", ".drawa/set-aside").Output(); len(out) != 0 {
		t.Errorf("git sees what was set aside: %s", out)
	}
}

// share.json going away mid-session (a branch without it) doesn't widen what guests may do.
func TestRulesOutliveTheirFile(t *testing.T) {
	root := gitProject(t, map[string]string{"data/c.csv": "x\n", "a.txt": "a\n",
		ConfigFile: `{"roles":{"reader":{"read":["**"]}},"deny":["data/"]}`})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")
	os.Remove(filepath.Join(root, ConfigFile))
	for range 2 {
		if text, failed := run(t, h, token, "read_file", map[string]any{"path": "data/c.csv"}); !failed {
			t.Fatalf("a denied file was read: %q", text)
		}
	}
	os.WriteFile(filepath.Join(root, ConfigFile), []byte(`{"roles":{"reader":{"read":["**"]}}}`), 0o644)
	if text, failed := run(t, h, token, "read_file", map[string]any{"path": "data/c.csv"}); failed {
		t.Fatalf("the file's new rules weren't picked up: %q", text)
	}
}

func TestCredentialFilesAreDenied(t *testing.T) {
	h := newHost(t, project(t, map[string]string{"a.txt": "a\n"}))
	for _, rel := range []string{".npmrc", "web/.npmrc", ".pypirc", "prod.env", "deploy/prod.env"} {
		if !h.guard.Denied(rel, false) {
			t.Errorf("%s can be read", rel)
		}
	}
	if h.guard.Denied("src/environment.ts", false) {
		t.Error("environment.ts is denied")
	}
}

// A shared-window list is encoded after the lock is gone: it mustn't hand out the live members.
func TestSharedListIsACopy(t *testing.T) {
	h := newHost(t, project(t, map[string]string{"a.txt": "a\n"}))
	hostFrame(h, map[string]any{"op": "create", "win": win})
	hostFrame(h, map[string]any{"op": "list"})["windows"].([]map[string]any)[0]["members"].(map[string]string)["Eve"] = RightEdit
	if h.wins[win].members["Eve"] != "" {
		t.Fatal("list answers with the live map")
	}
	if r := hostFrame(h, map[string]any{"op": "update", "win": win, "base": 0.0, "data": ""}); r["error"] == nil {
		t.Fatal("an empty update was accepted: no page can apply it")
	}
}

// A header that counts too many lines doesn't swallow the hunk after it.
func TestMiscountedHunkKeepsTheNext(t *testing.T) {
	got, err := ApplyPatch("a\nb\nc\nd\ne\nf\ng\nh\n", "@@ -1,5 +1,6 @@\n a\n+x\n b\n@@ -7,2 +8,2 @@\n g\n-h\n+H\n")
	if err != nil || got != "a\nx\nb\nc\nd\ne\nf\ng\nH\n" {
		t.Fatalf("%q %v", got, err)
	}
}

// A huge file changing in the project isn't read for its hash.
func TestHugeChangedFileIsNotHashed(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")
	os.WriteFile(filepath.Join(root, "dump.sql"), nil, 0o644)
	os.Truncate(filepath.Join(root, "dump.sql"), maxSharedFile+1)
	h.fileChanged("dump.sql")
	if events, _ := h.Events(context.Background(), token, 0, 0); len(events) != 0 {
		t.Fatalf("announced: %+v", events)
	}
}

type countingRunner struct{ now, most atomic.Int32 }

func (*countingRunner) Name() string { return "counting" }
func (c *countingRunner) Run(context.Context, RunSpec) (RunResult, error) {
	if n := c.now.Add(1); n > c.most.Load() {
		c.most.Store(n)
	}
	time.Sleep(20 * time.Millisecond)
	c.now.Add(-1)
	return RunResult{}, nil
}

// A burst of edits is checked a few at a time, and a guest can only have so many waiting.
func TestBurstOfEditsIsBounded(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n",
		ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["**"],"perMinute":600}},"commands":{"lint":{"argv":["lint"]}},"checks":["lint"]}`})
	h := newHost(t, root)
	runner := &countingRunner{}
	h.runner = runner
	_, token := invite(t, h, "Sam", "editor")
	edit := func(i int) map[string]any {
		return map[string]any{"path": fmt.Sprintf("n%d.txt", i), "diff": "@@ -0,0 +1 @@\n+x\n"}
	}
	for i := range 12 {
		propose(t, h, token, edit(i))
	}
	deadline := time.Now().Add(10 * time.Second)
	for ready := 0; ready < 12; time.Sleep(5 * time.Millisecond) {
		ready = 0
		for _, p := range h.Pending() {
			if p.State == StatePending {
				ready++
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the checks never finished")
		}
	}
	if most := runner.most.Load(); most > maxCheckRuns {
		t.Fatalf("%d checks ran at once", most)
	}
	h.mu.Lock()
	for i := len(h.proposals); i < maxOpenPerGuest; i++ {
		var guest string
		for id := range h.guests {
			guest = id
		}
		h.proposals[fmt.Sprint(i)] = &Proposal{ID: fmt.Sprint(i), Guest: guest, State: StatePending, done: make(chan struct{})}
	}
	h.mu.Unlock()
	if text, failed := run(t, h, token, "propose_edit", edit(99)); !failed || text != errTooManyEdits.Error() {
		t.Fatalf("one too many: %q", text)
	}
}

// A guest whose connection is gone comes back as themselves with a new code: same edits and work, the old token dead.
func TestReinviteKeepsTheGuest(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	sam, old := invite(t, h, "Sam", "editor")
	propose(t, h, old, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)})
	p := waitPending(t, h, 1)[0]
	id, err := h.Handoff(sam.ID, HandoffDoc{Brief: "# Task", Transcript: "### User\n\nhi\n"})
	if err != nil {
		t.Fatal(err)
	}
	_, code, err := h.Reinvite(sam.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, failed := run(t, h, old, "read_file", map[string]any{"path": "src/a.go"}); !failed {
		t.Fatal("the old token still works")
	}
	again, token, err := h.Connected(code, "tailnet")
	if err != nil || again.ID != sam.ID {
		t.Fatalf("back as %s: %v", again.ID, err)
	}
	if text, failed := run(t, h, token, "get_transcript", nil); failed {
		t.Fatalf("lost the work: %q", text)
	}
	events, _ := h.Events(context.Background(), token, 0, 0)
	if len(events) != 1 || events[0].Type != "takeover" || events[0].Handoff != id {
		t.Fatalf("events: %+v", events)
	}
	if _, err := h.Decide(p.ID, true); err != nil {
		t.Fatalf("the waiting edit: %v", err)
	}
}

// Sharing a subfolder of a repository: git's paths are the folder's, and what's outside it stays outside.
func TestSharedSubfolderOfARepository(t *testing.T) {
	top := gitProject(t, map[string]string{"web/a.txt": "a\n", "api/b.txt": "b\n"})
	os.WriteFile(filepath.Join(top, "web", "a.txt"), []byte("changed\n"), 0o644)
	os.WriteFile(filepath.Join(top, "api", "b.txt"), []byte("changed\n"), 0o644)
	h := newHost(t, filepath.Join(top, "web"))
	_, token := invite(t, h, "Sam", "reader")
	if status, _ := run(t, h, token, "git_status", nil); !strings.Contains(status, " M a.txt\n") || strings.Contains(status, "b.txt") {
		t.Errorf("status: %q", status)
	}
	if diff, _ := run(t, h, token, "git_diff", map[string]any{"path": "a.txt"}); !strings.Contains(diff, "+changed") {
		t.Errorf("diff: %q", diff)
	}
	if diff, _ := run(t, h, token, "git_diff", nil); strings.Contains(diff, "b.txt") {
		t.Errorf("the diff leaves the folder: %q", diff)
	}
}

func offlineDir(t *testing.T) {
	saved, dirs := OfflineDir, filepath.Join(t.TempDir(), "handoffs")
	OfflineDir = func() string { return dirs }
	t.Cleanup(func() { OfflineDir = saved })
}

func decideAll(t *testing.T, h *Host, n int) {
	t.Helper()
	for _, p := range waitPending(t, h, n) {
		if _, err := h.Decide(p.ID, true); err != nil {
			t.Fatal(err)
		}
	}
}

// Work taken offline can go back more than once, whatever the guest's line-end settings; fetching the copy doesn't
// use up the guest's calls, and the host hears when it has arrived.
func TestOfflineWorkGoesBackAgain(t *testing.T) {
	global := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(global, []byte("[core]\n\tautocrlf = input\n\tsafecrlf = false\n"), 0o644)
	root := gitProject(t, map[string]string{"win.txt": "a\r\nb\r\n",
		ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["**"],"perMinute":8}}}`})
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	h := newHost(t, root)
	guest, link := relayed(t, h, "Sam")
	offlineDir(t)
	id, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock() // many parts, without a big project
	h.snapshotTar = append(h.snapshotTar, bytes.Repeat([]byte{0}, 20*snapshotPart)...)
	h.mu.Unlock()
	if h.Held(guest.ID) == nil {
		t.Fatal("a guest coming back before fetching the copy isn't offered it")
	}
	for part := 1; part <= 21; part++ {
		if text, failed := link.CallRaw(context.Background(), "handoff_snapshot", map[string]any{"id": id, "part": float64(part)}); failed {
			t.Fatalf("part %d: %s", part, text)
		}
	}
	lines, _ := h.feed.Since(0)
	if h.Held(guest.ID) != nil || !strings.Contains(strings.Join(lines, ""), `"type":"snapshot-taken"`) {
		t.Fatal("the host doesn't hear that the copy arrived")
	}
	h.mu.Lock()
	h.snapshotTar = h.snapshotTar[:len(h.snapshotTar)-20*snapshotPart]
	h.mu.Unlock()
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000b3")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"a\r\nB\r\n", "a\r\nB2\r\n"} {
		os.WriteFile(filepath.Join(work.Dir, "win.txt"), []byte(text), 0o644)
		work = OfflineWorks()[0] // as the server reads it
		if sent, _, err := link.ReturnOffline(context.Background(), work); err != nil || len(sent) != 1 {
			t.Fatalf("return: %v %v", sent, err)
		}
		decideAll(t, h, 1)
		if data, _ := os.ReadFile(filepath.Join(root, "win.txt")); string(data) != text {
			t.Fatalf("on the host: %q, want %q", data, text)
		}
	}
	if sent, _, err := link.ReturnOffline(context.Background(), OfflineWorks()[0]); err != nil || len(sent) != 0 {
		t.Fatalf("nothing new to send: %v %v", sent, err)
	}
}

// What a guest gives back waits in the state for a page that was reloading, and never ends up in a commit.
func TestReturnedConversationWaitsForTheHost(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n"})
	h := newHost(t, root)
	sam, token := invite(t, h, "Sam", "editor")
	id, _ := h.Handoff(sam.ID, HandoffDoc{Brief: "# Task"})
	h.Handback()
	if text, failed := run(t, h, token, "handback_context", map[string]any{"id": id, "brief": "# Progress", "transcript": "### User\n\nhi\n"}); failed {
		t.Fatal(text)
	}
	if returned := h.State()["returned"].(map[string]any); returned["id"] != id || returned["markdown"] != "# Progress" {
		t.Fatalf("returned: %v", returned)
	}
	if out, _ := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=all").Output(); strings.Contains(string(out), "handback") {
		t.Fatalf("git would commit it: %s", out)
	}
	h.HandledReturn(id)
	if h.returned != nil {
		t.Fatal("still there once handled")
	}
}

// The guest's side of the same: a takeover or a release stays pending until the page deals with it, and the token the
// host swapped the code for is kept for a fallback to the tailnet.
func TestLinkKeepsWhatThePageHasntSeen(t *testing.T) {
	link, err := Join(JoinInfo{Token: strings.Repeat("a", 64)}, NewFeed(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer link.Leave()
	link.UseWebRTC(strings.Repeat("b", 64))
	if link.Token() != strings.Repeat("b", 64) {
		t.Fatal("the spent invite code is kept")
	}
	pending := func() map[string]any { p, _ := link.State()["pending"].(map[string]any); return p }
	link.Event(Event{Type: "takeover", Handoff: "h1"})
	if pending()["id"] != "h1" {
		t.Fatalf("pending: %v", pending())
	}
	link.Handled("h1", "card")
	if pending() != nil || link.State()["card"] != "card" {
		t.Fatalf("handled: %v", link.State())
	}
	link.Event(Event{Type: "release", Handoff: "h1"})
	if pending()["type"] != "release" || link.State()["card"] != "card" {
		t.Fatalf("release: %v", link.State())
	}
}
