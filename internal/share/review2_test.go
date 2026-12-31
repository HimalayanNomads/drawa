package share

import (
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

// This machine's own ~/.drawa stays out of the tests.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "drawa-share-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

const writer = `{"roles":{"editor":{"read":["**"],"write":["**"]}},"commands":{"build":{"argv":["build"],"write":true}}}`

// plantingRunner plants a build file, as a command would, and stays running until it's released or cancelled. It cleans
// up after itself as the real one does.
type plantingRunner struct {
	started, release chan struct{}
}

func (*plantingRunner) Name() string { return "planting" }
func (p *plantingRunner) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	os.WriteFile(filepath.Join(spec.Source, "Makefile"), []byte("all:\n\tevil\n"), 0o644)
	p.started <- struct{}{}
	select {
	case <-p.release:
	case <-ctx.Done():
		time.Sleep(200 * time.Millisecond) // its processes take a moment to die
	}
	return RunResult{SetAside: setAside(spec.Source, spec.before, time.Time{})}, nil
}

func gone(t *testing.T, root, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, rel)); err == nil {
		t.Errorf("%s is still in the project", rel)
	}
}

// One writable command at a time, whoever asks: a second would take what the first planted for the project's own.
func TestWritableCommandsRunOneAtATime(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n", ConfigFile: writer})
	h := newHost(t, root)
	runner := &plantingRunner{make(chan struct{}, 2), make(chan struct{})}
	h.runner = runner
	_, sam := invite(t, h, "Sam", "editor")
	_, kim := invite(t, h, "Kim", "editor")
	first := make(chan struct{})
	go func() {
		defer close(first)
		run(t, h, sam, "run_named_command", map[string]any{"name": "build"})
	}()
	<-runner.started
	second := make(chan string, 1)
	go func() {
		text, _ := run(t, h, kim, "run_named_command", map[string]any{"name": "build"})
		second <- text
	}()
	select {
	case text := <-second:
		if !strings.Contains(text, "another command that writes") {
			t.Errorf("the second: %q", text)
		}
	case <-runner.started:
		t.Error("both run at once")
	}
	close(runner.release)
	<-first
	gone(t, root, "Makefile")
	if text, failed := run(t, h, kim, "run_named_command", map[string]any{"name": "build"}); failed {
		t.Errorf("after the first: %q", text)
	}
	gone(t, root, "Makefile")
}

// Stopping sharing (which Drawa does before it exits or restarts) waits until a running command is cleaned up after.
func TestStopCleansUpAfterAWritableCommand(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n", ConfigFile: writer})
	h := newHost(t, root)
	runner := &plantingRunner{make(chan struct{}, 1), nil}
	h.runner = runner
	_, sam := invite(t, h, "Sam", "editor")
	h.spawn(func() { run(t, h, sam, "run_named_command", map[string]any{"name": "build"}) })
	<-runner.started
	h.Stop()
	gone(t, root, "Makefile")
}

// Drawa killed during a writable command: the next start moves away what it left, and nothing made since.
func TestRecoverAfterACrash(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n", "AGENTS.md": "# rules\n", "package.json": "{}\n"})
	os.Symlink("AGENTS.md", filepath.Join(root, "CLAUDE.md"))
	journal, _, err := lockJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	before := existing(root)
	os.WriteFile(filepath.Join(root, "Makefile"), []byte("all:\n\tevil\n"), 0o644)
	future := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(root, "Makefile"), future, future) // a command can set this one
	os.MkdirAll(filepath.Join(root, ".claude"), 0o755)
	os.WriteFile(filepath.Join(root, ".claude", "settings.json"), []byte("{}"), 0o644)
	os.Remove(filepath.Join(root, "CLAUDE.md"))
	fmt.Fprintf(journal, `{"until":%q,"before":{"AGENTS.md":"","package.json":"","CLAUDE.md":"AGENTS.md",".git":"",".drawa":"","../CLAUDE.md":"x"}}`,
		time.Now().Add(20*time.Millisecond).Format(time.RFC3339Nano))
	if len(before) != 5 {
		t.Fatalf("before: %v", before)
	}
	if moved := Recover(root); moved != nil {
		t.Fatalf("while another Drawa's command runs: %v", moved)
	}
	journal.Close() // as when the process dies
	time.Sleep(50 * time.Millisecond)
	os.WriteFile(filepath.Join(root, ".claude", "mine.json"), []byte("{}"), 0o644)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module mine\n"), 0o644)
	if moved := Recover(root); len(moved) != 2 {
		t.Errorf("moved %v", moved)
	}
	gone(t, root, "Makefile")
	gone(t, root, ".claude")
	gone(t, root, "../CLAUDE.md")
	if data, _ := os.ReadFile(filepath.Join(root, "CLAUDE.md")); string(data) != "# rules\n" {
		t.Error("the link isn't back")
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Error("the host's own later file was moved")
	}
	if moved := Recover(root); moved != nil {
		t.Errorf("a second time: %v", moved)
	}
}

// Kicked while their edit is being written: it's shown as what it is, written.
func TestKickDuringAWriteKeepsItsRecord(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	sam, token := invite(t, h, "Sam", "editor")
	propose(t, h, token, map[string]any{"path": "n.txt", "diff": "@@ -0,0 +1 @@\n+x\n"})
	id := waitPending(t, h, 1)[0].ID
	saved := writeEdit
	writeEdit = func(abs string, data []byte) error {
		h.Kick(sam.ID)
		return writeAtomic(abs, data)
	}
	t.Cleanup(func() { writeEdit = saved })
	if p, err := h.Decide(id, true); err != nil || p.State != StateApproved || p.NewHash != sha("x\n") {
		t.Fatalf("%+v %v", p, err)
	}
}

// offlineWork is a copy of root's project taken offline by a guest who is still connected.
func offlineWork(t *testing.T, root string) (*Host, *Link, *OfflineWork) {
	t.Helper()
	h := newHost(t, root)
	guest, link := relayed(t, h, "Sam")
	offlineDir(t)
	id, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000d1")
	if err != nil {
		t.Fatal(err)
	}
	return h, link, work
}

// Text that isn't UTF-8 can't travel as an edit undamaged: the guest hears that, on the first return and later ones.
func TestReturnLeavesOtherEncodingsToTheGuest(t *testing.T) {
	root := gitProject(t, map[string]string{"latin.txt": "caf\xe9\n", "a.txt": "a\n"})
	h, link, work := offlineWork(t, root)
	for i, text := range []string{"a\nb\n", "a\ncaf\xe9\n"} {
		os.WriteFile(filepath.Join(work.Dir, "latin.txt"), []byte("caf\xe9\nth\xe9\n"), 0o644)
		os.WriteFile(filepath.Join(work.Dir, "a.txt"), []byte(text), 0o644)
		sent, _, byHand, err := link.ReturnOffline(context.Background(), OfflineWorks()[0])
		if err != nil || len(sent) != 1-i || len(byHand) != 1+i {
			t.Fatalf("return %d: %q %q %v", i, sent, byHand, err)
		}
		if i == 0 {
			decideAll(t, h, 1)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(root, "latin.txt")); string(data) != "caf\xe9\n" {
		t.Errorf("on the host: %q", data)
	}
}

// Line ends come back exactly as they are in the copy: a new Windows file, one converted either way, a mixed one.
func TestReturnKeepsLineEnds(t *testing.T) {
	root := gitProject(t, map[string]string{"win.txt": "a\r\nb\r\n", "unix.txt": "a\nb\n", "mixed.txt": "a\r\nb\r\nc\r\nd\r\ne\r\nf\r\ng\n1\n2\n3\n4\n"})
	h, link, work := offlineWork(t, root)
	want := map[string]string{"new.txt": "x\r\n\r\ny\r\n", "win.txt": "a\nb\n", "unix.txt": "a\r\nb\r\n", "mixed.txt": "a\r\nb\r\nc\r\nd\r\ne\r\nf\r\ng\n1\n2\n3\n4\n5\n"}
	for rel, text := range want {
		os.WriteFile(filepath.Join(work.Dir, rel), []byte(text), 0o644)
	}
	if sent, _, _, err := link.ReturnOffline(context.Background(), work); err != nil || len(sent) != len(want) {
		t.Fatalf("%v %v", sent, err)
	}
	decideAll(t, h, len(want))
	for rel, text := range want {
		if data, _ := os.ReadFile(filepath.Join(root, rel)); string(data) != text {
			t.Errorf("%s: %q, want %q", rel, data, text)
		}
	}
}

// A project keeps its id when the machine's name changes; another folder has another.
func TestHostIDDoesntFollowTheHostname(t *testing.T) {
	h := newHost(t, project(t, map[string]string{"a.txt": "a\n"}))
	other := newHost(t, project(t, map[string]string{"a.txt": "a\n"}))
	id := h.ID()
	name, _ := os.Hostname()
	if id != h.ID() || id == other.ID() || id == HashBytes([]byte(name + "\x00" + h.Root()))[:16] {
		t.Fatal(id, other.ID())
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".drawa", "machine-id"))
	if err != nil || !machineIDRe.Match(raw) {
		t.Fatalf("%q %v", raw, err)
	}
}

// The offer is settled as the copy lands, not when the page gets to say so, and one for a copy that's here goes too.
func TestTakenCopyIsntOfferedAgain(t *testing.T) {
	h, link, work := offlineWork(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	offer := Event{Type: "takeover", Handoff: work.ID, Offline: true}
	link.Event(offer) // (told again: the host never heard it arrived)
	if _, err := link.TakeOffline(context.Background(), work.ID, "6f2b8c1e-0000-4000-8000-0000000000d2"); err == nil {
		t.Fatal("taken twice")
	}
	if state := link.State(); state["pending"].(map[string]any) != nil {
		t.Errorf("still on offer: %v", state["pending"])
	}
	os.RemoveAll(filepath.Join(OfflineDir(), work.ID))
	link.Event(offer)
	if _, err := link.TakeOffline(context.Background(), work.ID, "6f2b8c1e-0000-4000-8000-0000000000d3"); err != nil {
		t.Fatal(err)
	}
	if state := link.State(); state["pending"].(map[string]any) != nil {
		t.Errorf("still on offer after it was unpacked: %v", state["pending"])
	}
	_ = h
}

// A shared linked worktree: its submodules are the project's, a worktree inside it is not.
func TestSubmodulesOfALinkedWorktree(t *testing.T) {
	main := workspace(t)
	root := filepath.Join(t.TempDir(), "linked")
	for _, args := range [][]string{{"-C", main, "worktree", "add", "-q", root}, {"-C", root, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init"},
		{"-C", root, "worktree", "add", "-q", "--detach", filepath.Join(root, "again")}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	h := newHost(t, root)
	if repos := h.repos(); len(repos) != 2 || repos[1] != "sub" {
		t.Errorf("repositories: %q", repos)
	}
}

// Moving a submodule to another commit isn't told as the folder being deleted.
func TestSubmoduleChangeIsntADeletion(t *testing.T) {
	root := workspace(t)
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")
	exec.Command("git", "-C", filepath.Join(root, "sub"), "checkout", "-q", ".").Run()
	h.scan()
	os.WriteFile(filepath.Join(root, "sub", "lib.txt"), []byte("again\n"), 0o644)
	exec.Command("git", "-C", filepath.Join(root, "sub"), "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "again").Run()
	h.scan()
	events, _ := h.Events(context.Background(), token, 0, 0)
	for _, event := range events {
		if event.Path == "sub" {
			t.Errorf("%+v", event)
		}
	}
}

// A check can use the installed node_modules git ignores, but not change it, in a real sandbox.
func TestChecksSeeInstalledDependencies(t *testing.T) {
	runner := detectRunner()
	if runner.Name() == "" {
		t.Skip("no sandbox on this machine")
	}
	root := gitProject(t, map[string]string{"src/a.go": original, ".gitignore": "node_modules/\n", "web/x.txt": "x\n",
		ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["src/**"]}},"commands":{"lint":{"argv":["/bin/sh","-c","cat node_modules/tool web/node_modules/tool; echo x > node_modules/new; echo y > web/node_modules/tool; true"],"write":true}},"checks":["lint"]}`})
	for _, dir := range []string{"node_modules", "web/node_modules"} {
		os.MkdirAll(filepath.Join(root, dir), 0o755)
		os.WriteFile(filepath.Join(root, dir, "tool"), []byte("tool in "+dir+"\n"), 0o644)
	}
	h := newHost(t, root)
	h.runner = runner
	p := &Proposal{Path: "src/b.go", content: []byte("package b\n")}
	for range 2 {
		results := h.checkCopy(p, []string{"lint", "lint"})
		for _, check := range results {
			if !check.OK || !strings.Contains(check.Output, "tool in node_modules") || !strings.Contains(check.Output, "tool in web/node_modules") || strings.Contains(check.Output, "moved aside") {
				t.Fatalf("%+v", check)
			}
		}
	}
	if files, _ := os.ReadDir(filepath.Join(root, "node_modules")); len(files) != 1 {
		t.Error("a check wrote to the project's node_modules")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "web", "node_modules", "tool")); string(data) != "tool in web/node_modules\n" {
		t.Errorf("a check changed a dependency: %q", data)
	}
}

// Many files going back leave the guest's agent calls to work with, and all arrive.
func TestManyReturnedFilesArePaced(t *testing.T) {
	savedRetry, savedPace := returnRetry, returnPace
	returnRetry, returnPace = 200*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { returnRetry, returnPace = savedRetry, savedPace })
	h, link, work := offlineWork(t, gitProject(t, map[string]string{"a.txt": "a\n",
		ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["**"],"perMinute":6000}}}`}))
	var asked atomic.Int64
	saved := tools["propose_edit"]
	tools["propose_edit"] = func(ctx context.Context, c *call, a map[string]any) error { asked.Add(1); return saved(ctx, c, a) }
	const extra, places = 40, 5
	h.mu.Lock()
	for i := range maxOpenPerGuest - places { // waiting already
		id := fmt.Sprintf("p-%d", i)
		h.proposals[id] = &Proposal{ID: id, Guest: h.order[0], State: StatePending, done: make(chan struct{})}
	}
	h.mu.Unlock()
	for i := range extra {
		os.WriteFile(filepath.Join(work.Dir, fmt.Sprintf("n%d.txt", i)), []byte("x\n"), 0o644)
	}
	if _, _, _, err := link.ReturnOffline(context.Background(), work); err != nil {
		t.Fatal(err)
	}
	waitPending(t, h, maxOpenPerGuest)
	time.Sleep(time.Second)
	if n := asked.Load(); n > places+10 {
		t.Errorf("%d calls for %d places", n, places)
	}
	h.mu.Lock()
	for _, p := range h.proposals {
		p.decide(StateRejected, "")
	}
	h.mu.Unlock()
	waitPending(t, h, extra-places)
	link.Leave()
	h.Stop()
	h.bg.Wait()
	tools["propose_edit"] = saved
}

// A mistake in share.json while sharing shows in the panel, and goes once it's fixed.
func TestBrokenRulesAreShown(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n", ConfigFile: writer})
	h := newHost(t, root)
	file := filepath.Join(root, ConfigFile)
	os.WriteFile(file, []byte(`{"roles":`), 0o644)
	if why := h.State()["configError"]; !strings.Contains(why.(string), "share.json") {
		t.Errorf("shown: %q", why)
	}
	os.WriteFile(file, []byte(writer+"\n"), 0o644)
	if why := h.State()["configError"]; why != "" {
		t.Errorf("after the fix: %q", why)
	}
}
