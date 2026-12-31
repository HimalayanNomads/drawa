package share

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	told := func() bool {
		lines, _ := h.feed.Since(0)
		return strings.Contains(strings.Join(lines, ""), `"type":"snapshot-taken"`)
	}
	if told() || h.Held(guest.ID) == nil {
		t.Fatal("the host may go before the copy is unpacked")
	}
	h.mu.Lock()
	h.snapshotTar = h.snapshotTar[:len(h.snapshotTar)-20*snapshotPart]
	h.mu.Unlock()
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000b3")
	if err != nil {
		t.Fatal(err)
	}
	if !told() || h.Held(guest.ID) != nil {
		t.Fatal("the host doesn't hear that the copy arrived")
	}
	for _, text := range []string{"a\r\nB\r\n", "a\r\nB2\r\n"} {
		os.WriteFile(filepath.Join(work.Dir, "win.txt"), []byte(text), 0o644)
		work = OfflineWorks()[0] // as the server reads it
		if sent, _, _, err := link.ReturnOffline(context.Background(), work); err != nil || len(sent) != 1 {
			t.Fatalf("return: %v %v", sent, err)
		}
		decideAll(t, h, 1)
		if data, _ := os.ReadFile(filepath.Join(root, "win.txt")); string(data) != text {
			t.Fatalf("on the host: %q, want %q", data, text)
		}
	}
	if sent, _, _, err := link.ReturnOffline(context.Background(), OfflineWorks()[0]); err != nil || len(sent) != 0 {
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

// Nothing of Drawa's own environment reaches a command, not even through its parent's /proc entry.
func TestCommandsCantReadTheHostsEnvironment(t *testing.T) {
	runner := detectRunner()
	if runner.Name() != "bwrap" {
		t.Skip("no bubblewrap on this machine")
	}
	t.Setenv("DRAWA_TEST_KEY", "sk-secret")
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	spec, err := runSpecFor(root, root, Command{Argv: []string{"/bin/sh", "-c", "cat /proc/*/environ; echo ran"}}, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	spec.Timeout = 30 * time.Second
	result, err := runner.Run(context.Background(), spec)
	if err != nil || !strings.Contains(result.Output, "ran") || strings.Contains(result.Output, "sk-secret") {
		t.Fatalf("%v: %q", err, result.Output)
	}
}

func TestCIAndBuildFilesAlwaysAsk(t *testing.T) {
	for _, rel := range []string{".gitlab-ci.yml", ".circleci/config.yml", "Jenkinsfile", "docker-compose.yaml", "compose.yml", "app/build.gradle", "CMakeLists.txt", "pom.xml"} {
		if !matchAny(BuiltinAlwaysAsk, rel, true) {
			t.Errorf("%s is written without asking", rel)
		}
	}
}

// A check taken out of share.json while an edit waits didn't pass: it never ran.
func TestMissingCheckFails(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	h.runner = &fakeRunner{}
	got := h.checkCopy(&Proposal{Path: "a.txt", content: []byte("b\n")}, []string{"lint"})
	if len(got) != 1 || got[0].OK {
		t.Fatalf("%+v", got)
	}
}

// An edit the host can't be shown as it will be written isn't offered: the guest's own diff may say otherwise.
func TestEditThatCantBeShownIsRefused(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	diff := strings.Replace(diffReturn("1", "2"), "return 2", "return 2 \x00", 1)
	if text, failed := run(t, h, token, "propose_edit", map[string]any{"path": "src/a.go", "diff": diff, "baseHash": sha(original)}); !failed || !strings.Contains(text, "binary") {
		t.Fatalf("%q", text)
	}
}

// A call relayed over a channel that is gone fails at once instead of waiting out its hour.
func TestLostChannelEndsItsCalls(t *testing.T) {
	for _, how := range []string{"failed", "kicked"} {
		link, _ := Join(JoinInfo{Token: strings.Repeat("a", 64)}, NewFeed(nil))
		link.UseWebRTC("")
		done := make(chan bool, 1)
		go func() {
			_, failed := link.CallRaw(context.Background(), "run_named_command", nil)
			done <- failed
		}()
		for waiting := 0; waiting == 0; time.Sleep(time.Millisecond) {
			link.mu.Lock()
			waiting = len(link.calls)
			link.mu.Unlock()
		}
		if how == "failed" {
			link.Failed("webrtc", "gone")
		} else {
			link.Event(Event{Type: "kicked"})
		}
		select {
		case failed := <-done:
			if !failed {
				t.Error("answered without an error")
			}
		case <-time.After(2 * time.Second):
			t.Errorf("%s: the call still waits", how)
		}
		link.Leave()
	}
}

// Hours of typing are many tiny updates: an answer is bounded by its size as sent, over a whole batch.
func TestFetchFitsInAnAnswer(t *testing.T) {
	h := newHost(t, project(t, map[string]string{"a.txt": "a\n"}))
	_, token := invite(t, h, "Sam", "editor")
	var frames []any
	for _, id := range []string{"win-0001", "win-0002", "win-0003"} {
		hostFrame(h, map[string]any{"op": "create", "win": id})
		hostFrame(h, map[string]any{"op": "rights", "win": id, "member": "Sam", "right": RightEdit})
		h.mu.Lock()
		for range 15000 {
			h.sharedAppend(h.wins[id], hostName, "hand", "AAAAAAAAAAAAAAAAAAAAAAAAAAAA")
		}
		h.mu.Unlock()
		frames = append(frames, map[string]any{"op": "fetch", "win": id, "after": 0.0})
	}
	text, failed := run(t, h, token, "shared", map[string]any{"frames": frames})
	if failed || len(text) > maxAnswer {
		t.Fatalf("%d bytes", len(text))
	}
	// and it gets there: fetching on ends with everything
	after, latest := 0.0, 1.0
	for range 40 {
		r := frame(t, h, token, map[string]any{"op": "fetch", "win": "win-0003", "after": after})
		updates := r["updates"].([]any)
		after, latest = updates[len(updates)-1].(map[string]any)["n"].(float64), r["latest"].(float64)
		if after == latest {
			return
		}
	}
	t.Fatalf("read %v of %v", after, latest)
}

// A role that loses its write paths loses its hold on shared windows with them.
func TestSharedRightFollowsTheRole(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n", ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["**"]}}}`})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	hostFrame(h, map[string]any{"op": "create", "win": win})
	hostFrame(h, map[string]any{"op": "rights", "win": win, "member": "Sam", "right": RightEdit})
	cfg := *h.guard.config()
	cfg.Roles = map[string]Role{"editor": {Read: []string{"**"}}}
	h.guard.SetConfig(&cfg)
	if r := frame(t, h, token, map[string]any{"op": "update", "win": win, "base": 0.0, "data": "AAAA"}); r["error"] != "view only" {
		t.Fatalf("%v", r)
	}
}

// Over the tailnet: a host that stops answering shows as gone and comes back by itself; one that no longer knows the
// guest ends the link.
func TestTailnetGuestNoticesTheHostGoing(t *testing.T) {
	saved := eventsBackoff
	eventsBackoff = 10 * time.Millisecond
	t.Cleanup(func() { eventsBackoff = saved })
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/hello":
			writeJSON(w, 200, map[string]any{"token": strings.Repeat("b", 64)})
		case mode.Load() == 0:
			time.Sleep(5 * time.Millisecond)
			writeJSON(w, 200, map[string]any{"events": []Event{}})
		case mode.Load() == 1:
			writeJSON(w, 502, map[string]string{"error": "down"})
		default:
			writeJSON(w, 401, map[string]string{"error": "who?"})
		}
	}))
	defer srv.Close()
	link, err := Join(JoinInfo{Token: strings.Repeat("a", 64), Tailnet: strings.TrimPrefix(srv.URL, "http://")}, NewFeed(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer link.Leave()
	if err := link.DialTailnet(); err != nil {
		t.Fatal(err)
	}
	becomes := func(want string) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if link.State()["transport"] == want {
				return
			}
		}
		t.Fatalf("transport never became %q", want)
	}
	mode.Store(1)
	becomes("")
	mode.Store(0)
	becomes("tailnet")
	mode.Store(2)
	becomes("")
	if link.ctx.Err() == nil {
		t.Fatal("still polling a host that refused it")
	}
}

// What an offline copy sends back: scripts stay runnable, names that look like patterns are only themselves, the
// guest's ignore list hides nothing, what a proposal can't carry is named, a rejection reaches the page, and only
// the host it came from gets it.
func TestOfflineWorkGoesBackWhole(t *testing.T) {
	wait := relayedWait
	relayedWait = 10 * time.Millisecond // each decision comes after the call has answered "pending"
	t.Cleanup(func() { relayedWait = wait })
	ignore, global := filepath.Join(t.TempDir(), "ignore"), filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(ignore, []byte("*.local.md\n"), 0o644)
	os.WriteFile(global, []byte("[core]\n\texcludesFile = "+ignore+"\n"), 0o644)
	root := gitProject(t, map[string]string{"app/[id].tsx": "a\n", "app/i.tsx": "a\n", "run.sh": "#!/bin/sh\n"})
	os.Chmod(filepath.Join(root, "run.sh"), 0o755)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	h := newHost(t, root)
	guest, link := relayed(t, h, "Sam")
	link.Host = h.ID()
	offlineDir(t)
	id, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000b4")
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(filepath.Join(work.Dir, "run.sh")); info.Mode()&0o100 == 0 {
		t.Error("run.sh can't be run")
	}
	for rel, text := range map[string]string{"app/[id].tsx": "b\n", "app/i.tsx": "b\n", "notes.local.md": "n\n", "logo.png": "\x89PNG\x00\x01", "empty.py": ""} {
		os.WriteFile(filepath.Join(work.Dir, rel), []byte(text), 0o644)
	}
	work = OfflineWorks()[0]
	link.Host = "0123456789abcdef"
	if _, _, _, err := link.ReturnOffline(context.Background(), work); err == nil {
		t.Fatal("the work went to another host")
	}
	link.Host = h.ID()
	sent, _, byHand, err := link.ReturnOffline(context.Background(), work)
	if err != nil || len(sent) != 3 || strings.Join(byHand, " ") != "empty.py logo.png" {
		t.Fatalf("sent %v, by hand %v: %v", sent, byHand, err)
	}
	for _, p := range waitPending(t, h, 3) {
		if strings.Count(p.Diff, "@@ -") != 1 {
			t.Errorf("%s: %s", p.Path, p.Diff)
		}
		time.Sleep(50 * time.Millisecond)
		h.Decide(p.ID, p.Path != "app/i.tsx")
	}
	h.mu.Lock()
	events := append([]Event(nil), h.guests[guest.ID].events...)
	h.mu.Unlock()
	for _, event := range events { // as the page forwards them; some come before the call's own answer
		link.Event(event)
	}
	for end := time.Now().Add(6 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		lines, _ := link.feed.Since(0)
		text := strings.Join(lines, "")
		if strings.Count(text, `"offline-return"`) == 3 && strings.Contains(text, `"failed":true,"id":"`+id+`","path":"app/i.tsx"`) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the page wasn't told: %s", text)
		}
	}
	const card = "6f2b8c1e-0000-4000-8000-0000000000b5"
	if _, _, err := OpenOffline(id, card); err != nil || OfflineCardDir(card) != work.Dir {
		t.Fatalf("opened in another card: %v", err)
	}
}

// Asking about many returned files outruns the host's rate limit: the return waits, it doesn't fail.
func TestReturnWaitsForTheRateLimit(t *testing.T) {
	saved := returnRetry
	returnRetry = 50 * time.Millisecond
	t.Cleanup(func() { returnRetry = saved })
	root := gitProject(t, map[string]string{"a.txt": "a\n", ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["**"],"perMinute":60}}}`})
	h := newHost(t, root)
	_, link := relayed(t, h, "Sam")
	for i := range 61 { // the bucket holds 60; the next comes after a second
		if _, err := link.hostHash(context.Background(), "a.txt"); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
}

// A second offer of a copy that's here already (the host never heard it arrived) settles it instead of failing for good.
func TestCopyAlreadyHereIsConfirmed(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	guest, link := relayed(t, h, "Sam")
	offlineDir(t)
	id, _ := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	if _, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000c1"); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.taken = false
	h.mu.Unlock()
	if _, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000c2"); err == nil || h.Held(guest.ID) != nil {
		t.Fatalf("still on offer: %v", err)
	}
}

// Declining reaches the host: the work isn't shown as the guest's any more. Declining an offer already gone is no error.
func TestDeclineReachesTheHost(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	guest, link := relayed(t, h, "Sam")
	old, _ := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task"})
	id, _ := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task 2"})
	if err := link.Decline(context.Background(), old); err != nil || h.State()["active"] != guest.ID {
		t.Fatalf("declining a replaced offer: %v, active %v", err, h.State()["active"])
	}
	link.Event(Event{Type: "takeover", Handoff: id})
	if err := link.Decline(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	lines, _ := h.feed.Since(0)
	if h.State()["active"] != "" || link.State()["pending"] != nil && len(link.State()["pending"].(map[string]any)) > 0 || !strings.Contains(strings.Join(lines, ""), `"handoff-declined"`) {
		t.Fatalf("host %v, guest %v", h.State()["active"], link.State()["pending"])
	}
}

// Edits that came in the same second keep their places in the panel.
func TestEditsKeepTheirOrder(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	_, token := invite(t, h, "Sam", "editor")
	for i := range 10 {
		propose(t, h, token, map[string]any{"path": fmt.Sprintf("n%d.txt", i), "diff": "@@ -0,0 +1 @@\n+x\n"})
		waitPending(t, h, i+1)
	}
	h.mu.Lock()
	for _, p := range h.proposals {
		p.Created = 1
	}
	h.mu.Unlock()
	for range 10 {
		shown, open := "", ""
		for _, p := range h.State()["proposals"].([]Proposal) {
			shown += p.Path[1:2]
		}
		for _, p := range h.Pending() {
			open += p.Path[1:2]
		}
		if shown != "9876543210" || open != "0123456789" {
			t.Fatalf("shown %s, open %s", shown, open)
		}
	}
}

// Typing in a shared window doesn't push a handoff out of what an absent guest will be told.
func TestTypingDoesntPushOutAHandoff(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, _ := invite(t, h, "Sam", "editor")
	h.mu.Lock()
	guest := h.guests[sam.ID]
	h.pushLocked(guest, Event{Type: "takeover", Handoff: "x"})
	for range 2 * maxEvents {
		h.pushLocked(guest, Event{Type: "su"})
	}
	kept, first := len(guest.events), guest.events[0].Type
	h.mu.Unlock()
	if kept != maxEvents || first != "takeover" {
		t.Fatalf("%d kept, the first a %s", kept, first)
	}
}

// Events the host's page sends twice count once: an old release would take back work handed over since.
func TestEventsCountOnce(t *testing.T) {
	link, _ := Join(JoinInfo{Token: strings.Repeat("a", 64)}, NewFeed(nil))
	defer link.Leave()
	release := Event{Seq: 1, Type: "release", Reason: "replaced"}
	link.Event(release)
	link.Event(Event{Seq: 2, Type: "takeover", Handoff: "x"})
	link.Event(release)
	if pending, _ := link.State()["pending"].(map[string]any); pending["id"] != "x" {
		t.Fatalf("%v", link.State()["pending"])
	}
}

func TestReadFileSaysWhereItStopped(t *testing.T) {
	long := strings.Repeat("y", maxReadBytes+10) + "\nend\n"
	h := newHost(t, gitProject(t, map[string]string{"big.txt": strings.Repeat(strings.Repeat("x", 599)+"\n", 3000), "long.txt": long}))
	_, token := invite(t, h, "Sam", "editor")
	got, offset := 0, 1
	for offset <= 3000 {
		text, _ := run(t, h, token, "read_file", map[string]any{"path": "big.txt", "offset": float64(offset)})
		head, body, _ := strings.Cut(text, "---\n")
		n := strings.Count(body, "\n")
		if !strings.Contains(head, fmt.Sprintf("lines: %d-%d of 3000", offset, offset+n-1)) || n == 0 {
			t.Fatalf("%d lines under %q", n, head)
		}
		got, offset = got+n, offset+n
		if offset <= 3000 && !strings.Contains(head, fmt.Sprintf("offset=%d)", offset)) {
			t.Fatalf("doesn't say where to go on: %q", head)
		}
	}
	if got != 3000 {
		t.Fatalf("%d lines", got)
	}
	if text, _ := run(t, h, token, "read_file", map[string]any{"path": "long.txt"}); !strings.Contains(text, "lines: 1-1 of 2") || !strings.Contains(text, "offset=2)") {
		t.Fatalf("%.200q", text)
	}
}

// Repositories inside the project go along; what doesn't is named. No repository's own .git does.
func TestOfflineCopyHoldsNestedRepositories(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n", ".gitignore": "ignored/\n"})
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "protocol.file.allow=always"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	lib := gitProject(t, map[string]string{"lib.txt": "lib\n"})
	git(root, "submodule", "--quiet", "add", lib, "sub")
	for _, rel := range []string{"api/b.txt", "api/deep/c.txt", "ignored/d.txt"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755)
		os.WriteFile(filepath.Join(root, rel), []byte("x\n"), 0o644)
	}
	for _, dir := range []string{"api", "api/deep", "ignored"} {
		git(filepath.Join(root, dir), "init", "-q")
	}
	git(lib, "worktree", "add", "-q", filepath.Join(root, "tree"))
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
	for _, rel := range []string{"a.txt", "api/b.txt", "api/deep/c.txt", "sub/lib.txt"} {
		if _, err := os.Stat(filepath.Join(work.Dir, rel)); err != nil {
			t.Errorf("%s isn't in the copy", rel)
		}
	}
	for _, rel := range []string{"api/.git", "sub/.git", "ignored", "tree"} {
		if _, err := os.Lstat(filepath.Join(work.Dir, rel)); err == nil {
			t.Errorf("%s is in the copy", rel)
		}
	}
	if left := strings.Join(work.Skipped, " "); !strings.Contains(left, "ignored/") || !strings.Contains(left, "tree/") {
		t.Errorf("left out without a word: %q", left)
	}
}

// Links, repositories and the executable bit can't go in an edit: they're named, and everything else still goes.
func TestOddFilesDontBlockAReturn(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "run.sh": "x\n"}))
	guest, link := relayed(t, h, "Sam")
	offlineDir(t)
	id, _ := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000e1")
	if err != nil {
		t.Fatal(err)
	}
	at := func(rel string) string { return filepath.Join(work.Dir, rel) }
	os.WriteFile(at("a.txt"), []byte("A\n"), 0o644)
	os.WriteFile(at("b.txt"), []byte("B\n"), 0o644)
	os.WriteFile(at("new.sh"), []byte("#!/bin/sh\n"), 0o755)
	os.Mkdir(at("rel"), 0o755)
	os.Symlink("rel", at("current"))
	os.Symlink("a.txt", at("link.txt"))
	os.Mkdir(at("clone"), 0o755)
	os.WriteFile(at("clone/x"), []byte("x"), 0o644)
	if out, err := exec.Command("git", "-C", at("clone"), "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	sent, _, byHand, err := link.ReturnOffline(context.Background(), work)
	if err != nil || strings.Join(sent, " ") != "a.txt b.txt new.sh" || strings.Join(byHand, "|") != "clone/|current|link.txt|new.sh (its executable bit)" {
		t.Fatalf("sent %v, by hand %q: %v", sent, byHand, err)
	}
	decideAll(t, h, 3)
	// a file the host took is a link to a folder now: still no reason to stop the rest
	os.Remove(at("b.txt"))
	os.Symlink("rel", at("b.txt"))
	os.WriteFile(at("a.txt"), []byte("AA\n"), 0o644)
	sent, _, byHand, err = link.ReturnOffline(context.Background(), OfflineWorks()[0])
	if err != nil || strings.Join(sent, " ") != "a.txt" || !strings.Contains(strings.Join(byHand, "|"), "b.txt") {
		t.Fatalf("again: sent %v, by hand %q: %v", sent, byHand, err)
	}
}

// On a Mac too, a protected link's target is read-only: writing it changes what the link says.
func TestMacProfileProtectsWhereLinksLead(t *testing.T) {
	root := gitProject(t, map[string]string{"docs/agents.md": "x\n"})
	os.Symlink("docs/agents.md", filepath.Join(root, "CLAUDE.md"))
	spec, err := runSpecFor(root, root, Command{Argv: []string{"make"}, Write: true}, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	profile := SandboxProfile(spec, "/Users/me", "")
	denied := profile[strings.LastIndex(profile, "(deny file-write*"):]
	if want := fmt.Sprintf("(literal %q)", filepath.Join(spec.Source, "docs/agents.md")); !strings.Contains(denied, want) {
		t.Fatalf("lacks %s:\n%s", want, denied)
	}
}

func TestDeniedFolderCoversItsFiles(t *testing.T) {
	root := gitProject(t, map[string]string{"data/customers/list.csv": "secret,1\n", "private/x/y.txt": "secret\n", "data/ok.txt": "fine\n",
		ConfigFile: `{"roles":{"editor":{"read":["**"]}},"deny":["data/customers","/private"]}`})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	for _, rel := range []string{"data/customers/list.csv", "private/x/y.txt"} {
		if text, failed := run(t, h, token, "read_file", map[string]any{"path": rel}); !failed {
			t.Errorf("%s: %q", rel, text)
		}
	}
	if text, _ := run(t, h, token, "grep", map[string]any{"pattern": "secret"}); strings.Contains(text, "list.csv") || strings.Contains(text, "y.txt") {
		t.Errorf("grep: %q", text)
	}
	if text, failed := run(t, h, token, "read_file", map[string]any{"path": "data/ok.txt"}); failed {
		t.Errorf("data/ok.txt: %q", text)
	}
}

// workspace is a repository holding a repository in a folder (which it ignores) and a submodule, both with changes.
func workspace(t *testing.T) string {
	t.Helper()
	root := gitProject(t, map[string]string{"a.txt": "needle\n", ".gitignore": "api/\n"})
	lib := gitProject(t, map[string]string{"lib.txt": "needle\n", ".env": "KEY=old\n"})
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "protocol.file.allow=always"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git(root, "submodule", "--quiet", "add", lib, "sub")
	git(root, "commit", "-qam", "sub")
	git(root, "clone", "-q", lib, "api")
	for _, repo := range []string{"api", "sub"} {
		os.WriteFile(filepath.Join(root, repo, "lib.txt"), []byte("needle changed\n"), 0o644)
		os.WriteFile(filepath.Join(root, repo, ".env"), []byte("KEY=leaked\n"), 0o644)
	}
	return root
}

// The tools see into repositories in the project's folders, and no file in one gets past the denylist.
func TestToolsSeeNestedRepositories(t *testing.T) {
	root := workspace(t)
	global := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(global, []byte("[diff]\n\tsubmodule = diff\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")
	for tool, args := range map[string]map[string]any{"grep": {"pattern": "needle"}, "git_status": nil, "git_diff": nil} {
		text, failed := run(t, h, token, tool, args)
		if failed || !strings.Contains(text, "api/lib.txt") || !strings.Contains(text, "sub/lib.txt") || strings.Contains(text, "leaked") || strings.Contains(text, ".env") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	if text, _ := run(t, h, token, "git_diff", map[string]any{"path": "api"}); !strings.Contains(text, "+++ b/api/lib.txt") || strings.Contains(text, "sub/") {
		t.Errorf("one folder's diff: %s", text)
	}
	h.scan()
	os.WriteFile(filepath.Join(root, "api", "lib.txt"), []byte("again, and longer\n"), 0o644)
	h.scan()
	if events, _ := h.Events(context.Background(), token, 0, 0); len(events) != 1 || events[0].Path != "api/lib.txt" {
		t.Errorf("%+v", events)
	}
}

// A submodule deeper than the tools look: the host's own diff.submodule setting must not show its files.
func TestDiffNeverShowsInsideASubmodule(t *testing.T) {
	root := workspace(t)
	global := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(global, []byte("[diff]\n\tsubmodule = diff\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	h := newHost(t, root)
	h.repoList.at, h.repoList.repos = time.Now(), []string{""}
	_, token := invite(t, h, "Sam", "reader")
	if text, _ := run(t, h, token, "git_diff", nil); strings.Contains(text, "leaked") {
		t.Fatal(text)
	}
}

// A guest who comes back with a new code hears that the host wants the work back, and what was decided meanwhile.
func TestReturningGuestHearsWhatTheyMissed(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, token := invite(t, h, "Sam", "editor")
	propose(t, h, token, map[string]any{"path": "n.txt", "diff": "@@ -0,0 +1 @@\n+x\n"})
	p := waitPending(t, h, 1)[0]
	id, err := h.Handoff(sam.ID, HandoffDoc{Brief: "# Task"})
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.guests[sam.ID].Transport = "webrtc"
	h.mu.Unlock()
	h.Dropped(sam.ID)
	h.Decide(p.ID, false)
	if err := h.Handback(); err != nil {
		t.Fatal(err)
	}
	_, code, _ := h.Reinvite(sam.ID)
	if _, _, err := h.Connected(code, "webrtc"); err != nil {
		t.Fatal(err)
	}
	held := h.Held(sam.ID)
	if len(held) != 2 || held[0].Type != "proposal" || held[0].State != StateRejected || held[1].Type != "release" || held[1].Handoff != id {
		t.Fatalf("%+v", held)
	}
	if again := h.Held(sam.ID); len(again) != 1 {
		t.Fatalf("a decision is told twice: %+v", again)
	}
}

// A Tailscale guest who stops asking for events counts as gone, and is back with the next one.
func TestQuietTailnetGuestIsGone(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	link, guest := joinOverTailnet(t, h, "editor")
	transport := func() string {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.guests[guest.ID].Transport
	}
	h.dropQuiet()
	if transport() != "tailnet" {
		t.Fatal("dropped while there")
	}
	link.mu.Lock()
	token := link.token
	link.mu.Unlock()
	link.Leave()
	h.mu.Lock()
	h.guests[guest.ID].Seen -= 100
	h.mu.Unlock()
	h.dropQuiet()
	if _, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task"}); err == nil || transport() != "" {
		t.Fatal("work can be handed to someone who left")
	}
	h.Polled(token)
	if transport() != "tailnet" {
		t.Fatal("not back after asking again")
	}
}

// A send that started before the copy was opened in another card doesn't bind it back, nor lose what was sent.
func TestSendAndOpenDontUndoEachOther(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	guest, link := relayed(t, h, "Sam")
	offlineDir(t)
	id, _ := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000f1")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(work.Dir, "a.txt"), []byte("b\n"), 0o644)
	const card = "6f2b8c1e-0000-4000-8000-0000000000f2"
	if _, _, err := OpenOffline(id, card); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := link.ReturnOffline(context.Background(), work); err != nil { // with the record read before
		t.Fatal(err)
	}
	if OfflineCardDir(card) != work.Dir || len(OfflineWorks()[0].Sent["a.txt"]) != 1 {
		t.Fatalf("%+v", OfflineWorks()[0])
	}
}

func TestInterruptedUnpackStartsAgain(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	guest, link := relayed(t, h, "Sam")
	offlineDir(t)
	id, _ := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	half := filepath.Join(OfflineDir(), id, "project")
	os.MkdirAll(half, 0o700)
	os.WriteFile(filepath.Join(half, "stale.txt"), nil, 0o600)
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000f3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work.Dir, "stale.txt")); err == nil {
		t.Fatal("holds what the interrupted try left")
	}
}

func TestFeedIsBoundedByBytes(t *testing.T) {
	f := NewFeed(nil)
	big := strings.Repeat("x", 1_000_000)
	for range 40 {
		f.Push(map[string]any{"type": "relay", "data": big})
	}
	size := 0
	for _, line := range f.lines {
		size += len(line)
	}
	if size > feedKeepBytes || size != f.size || f.End() != 40 {
		t.Fatalf("%d bytes kept, counted %d, end %d", size, f.size, f.End())
	}
	f.Push(map[string]any{"type": "relay", "data": strings.Repeat("x", feedKeepBytes+1)})
	if lines, _ := f.Since(40); len(lines) != 1 {
		t.Fatal("the newest line is dropped for its size")
	}
}

// Decisions a sleeping Tailscale guest never fetched are told once to the new connection, and not again after that.
func TestSleepingGuestHearsDecisionsOnce(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, code := invite(t, h, "Sam", "editor")
	_, token, err := h.Connected(code, "tailnet")
	if err != nil {
		t.Fatal(err)
	}
	decided := func(token string) (n int) {
		events, _ := h.Events(context.Background(), token, 0, 0)
		for _, event := range events {
			if event.Type == "proposal" {
				n++
			}
		}
		return n
	}
	propose(t, h, token, map[string]any{"path": "n.txt", "diff": "@@ -0,0 +1 @@\n+x\n"})
	h.Decide(waitPending(t, h, 1)[0].ID, false)
	for back := range 2 {
		_, code, _ = h.Reinvite(sam.ID)
		if _, token, err = h.Connected(code, "tailnet"); err != nil {
			t.Fatal(err)
		}
		if n := decided(token); n != 1-back {
			t.Fatalf("time %d back: %d decisions", back+1, n)
		}
		h.Events(context.Background(), token, 1<<30, 0) // all fetched
	}
}

// A repository a guest's writable command makes while it runs is never opened with git on the host, and a repository's
// fsmonitor never runs.
func TestRepositoriesAreHeldDuringACommand(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	ran := filepath.Join(t.TempDir(), "ran")
	plant := func(dir string) {
		for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "config", "core.fsmonitor", "touch " + ran + "; false"}} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("%s", out)
			}
		}
		os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x\n"), 0o644)
	}
	release := h.holdRepos()
	h.repoList.at = time.Now().Add(-time.Hour)
	plant(filepath.Join(root, "planted"))
	h.scan()
	if len(h.repos()) != 1 {
		t.Fatalf("while the command runs: %q", h.repos())
	}
	release()
	if len(h.repos()) != 2 {
		t.Fatalf("after it: %q", h.repos())
	}
	h.scan()
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("ran what a repository's config names")
	}
}
