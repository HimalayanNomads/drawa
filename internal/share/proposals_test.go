package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const original = "package a\n\nfunc A() int {\n\treturn 1\n}\n"

func diffReturn(from, to string) string {
	return "--- a/src/a.go\n+++ b/src/a.go\n@@ -3,3 +3,3 @@\n func A() int {\n-\treturn " + from + "\n+\treturn " + to + "\n }\n"
}

// propose runs propose_edit in the background (it waits for the host) and returns its answer when it comes.
func propose(t *testing.T, h *Host, token string, args map[string]any) <-chan string {
	answer := make(chan string, 1)
	h.spawn(func() { // counted: Stop ends it, and its audit line must be written before the project folder goes
		var out strings.Builder
		h.Call(context.Background(), token, "propose_edit", args, func(c Chunk) error {
			out.WriteString(c.Text)
			return nil
		})
		answer <- out.String()
	})
	return answer
}

func waitPending(t *testing.T, h *Host, n int) []Proposal {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if pending := h.Pending(); len(pending) == n {
			return pending
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never got %d pending proposals (have %d)", n, len(h.Pending()))
	return nil
}

func TestProposeEditWaitsForApproval(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	answer := propose(t, h, token, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)})
	pending := waitPending(t, h, 1)
	if data, _ := os.ReadFile(filepath.Join(root, "src", "a.go")); string(data) != original {
		t.Fatal("the file changed before the host approved")
	}
	if _, err := h.Decide(pending[0].ID, true); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(original, "return 1", "return 2", 1)
	if got := <-answer; !strings.Contains(got, "approved and written") || !strings.Contains(got, sha(want)) {
		t.Fatalf("answer: %q", got)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "src", "a.go")); string(data) != want {
		t.Fatalf("file after approval: %q", data)
	}
}

func TestProposeEditRejectsStaleHash(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	text, failed := run(t, h, token, "propose_edit", map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha("old text")})
	if !failed || !strings.Contains(text, "read it again") {
		t.Fatalf("stale hash: %v %q", failed, text)
	}
	if len(h.Pending()) != 0 {
		t.Fatal("a stale proposal reached the host")
	}
	// the host's agent changes the file after the proposal: approving it bounces instead of overwriting
	answer := propose(t, h, token, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)})
	pending := waitPending(t, h, 1)
	hostEdit := strings.Replace(original, "return 1", "return 7", 1)
	os.WriteFile(filepath.Join(root, "src", "a.go"), []byte(hostEdit), 0o644)
	p, _ := h.Decide(pending[0].ID, true)
	if p.State != StateBounced || !strings.Contains(<-answer, "bounced") {
		t.Fatalf("decision on a changed file: %+v", p)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "src", "a.go")); string(data) != hostEdit {
		t.Fatal("a bounced edit overwrote the host's change")
	}
}

func TestProposeEditRefusesDeniedAndReaders(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original, ".claude/settings.json": "{}\n"})
	h := newHost(t, root)
	_, reader := invite(t, h, "Kai", "reader")
	_, editor := invite(t, h, "Sam", "editor")
	if _, failed := run(t, h, reader, "propose_edit", map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)}); !failed {
		t.Fatal("a reader proposed an edit")
	}
	hook := "--- a/.claude/settings.json\n+++ b/.claude/settings.json\n@@ -1 +1 @@\n-{}\n+{\"hooks\":{}}\n"
	if _, failed := run(t, h, editor, "propose_edit", map[string]any{"path": ".claude/settings.json", "diff": hook, "baseHash": sha("{}\n")}); !failed {
		t.Fatal("an editor proposed changing agent settings")
	}
	newFile := "--- /dev/null\n+++ b/src/new.go\n@@ -0,0 +1,2 @@\n+package a\n+// new\n"
	answer := propose(t, h, editor, map[string]any{"path": "src/new.go", "diff": newFile, "baseHash": ""})
	pending := waitPending(t, h, 1)
	h.Decide(pending[0].ID, true)
	<-answer
	if data, _ := os.ReadFile(filepath.Join(root, "src", "new.go")); string(data) != "package a\n// new\n" {
		t.Fatalf("new file: %q", data)
	}
}

func TestMultiGuestClashFirstApprovalWins(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	sam, samToken := invite(t, h, "Sam", "editor")
	_, kaiToken := invite(t, h, "Kai", "editor")
	samAnswer := propose(t, h, samToken, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)})
	kaiAnswer := propose(t, h, kaiToken, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "3"), "baseHash": sha(original)})
	pending := waitPending(t, h, 2)
	var samID, kaiID string
	for _, p := range pending {
		if p.Guest == sam.ID {
			samID = p.ID
		} else {
			kaiID = p.ID
		}
	}
	if _, err := h.Decide(kaiID, true); err != nil {
		t.Fatal(err)
	}
	if got := <-kaiAnswer; !strings.Contains(got, "approved") {
		t.Fatalf("Kai: %q", got)
	}
	if got := <-samAnswer; !strings.Contains(got, "approved first") {
		t.Fatalf("Sam: %q", got)
	}
	if _, err := h.Decide(samID, true); err == nil {
		t.Fatal("a bounced edit could still be approved")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "src", "a.go")); !strings.Contains(string(data), "return 3") {
		t.Fatalf("file: %q", data)
	}
	// both guests hear the file changed; Sam also hears his edit bounced
	events, _ := h.Events(context.Background(), samToken, 0, 0)
	var sawChange, sawBounce bool
	for _, e := range events {
		sawChange = sawChange || (e.Type == "file_changed" && e.Path == "src/a.go" && e.Hash != "")
		sawBounce = sawBounce || (e.Type == "proposal" && e.State == StateBounced)
	}
	if !sawChange || !sawBounce {
		t.Fatalf("Sam's events: %+v", events)
	}
}

func TestConcurrentApprovalsWriteOnce(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	var tokens []string
	for _, name := range []string{"A", "B", "C", "D"} {
		_, token := invite(t, h, name, "editor")
		tokens = append(tokens, token)
	}
	var answers []<-chan string
	for i, token := range tokens {
		answers = append(answers, propose(t, h, token, map[string]any{"path": "src/a.go", "diff": diffReturn("1", string(rune('2'+i))), "baseHash": sha(original)}))
	}
	pending := waitPending(t, h, 4)
	var wg sync.WaitGroup
	approved := make(chan string, 4)
	for _, p := range pending {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if out, err := h.Decide(id, true); err == nil && out.State == StateApproved {
				approved <- id
			}
		}(p.ID)
	}
	wg.Wait()
	close(approved)
	for _, answer := range answers {
		<-answer
	}
	if n := len(approved); n != 1 {
		t.Fatalf("%d edits on the same base approved, want 1", n)
	}
}

func TestNamedCommandsOnlyByName(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n",
		ConfigFile: `{"roles":{"dev":{"read":["**"],"commands":["test"]}},"commands":{"test":{"argv":["go","test"]},"deploy":{"argv":["make","deploy"]}}}`})
	h := newHost(t, root)
	fake := &fakeRunner{}
	h.runner = fake
	_, token := invite(t, h, "Sam", "dev")
	for _, name := range []string{"rm -rf /", "deploy", "go test"} {
		if _, failed := run(t, h, token, "run_named_command", map[string]any{"name": name}); !failed {
			t.Errorf("%q ran", name)
		}
	}
	text, failed := run(t, h, token, "run_named_command", map[string]any{"name": "test"})
	if failed || !strings.Contains(text, "exit code 0") || len(fake.specs) != 1 || strings.Join(fake.specs[0].Argv, " ") != "go test" || fake.specs[0].Write {
		t.Fatalf("test: %v %q %+v", failed, text, fake.specs)
	}
	h.runner = noRunner{}
	if text, failed := run(t, h, token, "run_named_command", map[string]any{"name": "test"}); !failed || !strings.Contains(text, "sandbox") {
		t.Fatalf("without a sandbox: %v %q", failed, text)
	}
}

type fakeRunner struct {
	mu    sync.Mutex
	specs []RunSpec
	fail  bool
}

func (f *fakeRunner) Name() string { return "fake" }
func (f *fakeRunner) Run(_ context.Context, spec RunSpec) (RunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, spec)
	data, _ := os.ReadFile(filepath.Join(spec.Source, "src", "a.go"))
	code := 0
	if f.fail {
		code = 1
	}
	return RunResult{Code: code, Output: string(data)}, nil
}

func TestChecksRunOnACopyBeforeTheHostSeesIt(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original,
		ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["src/**"]}},"commands":{"lint":{"argv":["lint"]}},"checks":["lint"]}`})
	h := newHost(t, root)
	fake := &fakeRunner{fail: true}
	h.runner = fake
	_, token := invite(t, h, "Sam", "editor")
	answer := propose(t, h, token, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)})
	defer func() { <-answer }()
	deadline := time.Now().Add(5 * time.Second)
	var p Proposal
	for time.Now().Before(deadline) {
		if pending := h.Pending(); len(pending) == 1 && pending[0].State == StatePending {
			p = pending[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(p.Checks) != 1 || p.Checks[0].OK || !strings.Contains(p.Checks[0].Output, "return 2") {
		t.Fatalf("checks: %+v", p.Checks)
	}
	if fake.specs[0].Source == root || fake.specs[0].Root != root {
		t.Fatalf("the check ran on the live project: %+v", fake.specs[0])
	}
	if data, _ := os.ReadFile(filepath.Join(root, "src", "a.go")); string(data) != original {
		t.Fatal("checking changed the live file")
	}
	if out, _ := h.Decide(p.ID, false); out.State != StateRejected {
		t.Fatalf("reject: %+v", out)
	}
}

func TestSandboxCommandLines(t *testing.T) {
	spec := RunSpec{Root: "/work/app", Source: "/tmp/copy", Argv: []string{"go", "test", "./..."}, MemoryMB: 512, ReadOnly: []string{"/home/me/go"},
		Hide: []string{".env", "secrets/"}, Protect: []string{".claude/", ".mcp.json"}}
	argv := strings.Join(BwrapArgv("/usr/bin/bwrap", spec), " ")
	for _, want := range []string{"--unshare-all", "--clearenv", "--ro-bind /tmp/copy /work/app", "--chdir /work/app", "--ro-bind-try /home/me/go /home/me/go", "sh 524288 go test ./...",
		"--ro-bind /dev/null /work/app/.env", "--tmpfs /work/app/secrets --remount-ro /work/app/secrets",
		"--ro-bind /tmp/copy/.claude /work/app/.claude", "--ro-bind /tmp/copy/.mcp.json /work/app/.mcp.json"} {
		if !strings.Contains(argv, want) {
			t.Errorf("bwrap argv lacks %q:\n%s", want, argv)
		}
	}
	if strings.Contains(argv, "--share-net") || strings.Contains(argv, "/home/me ") {
		t.Errorf("bwrap argv shares the network or home:\n%s", argv)
	}
	spec.Write = true
	if argv := strings.Join(BwrapArgv("bwrap", spec), " "); !strings.Contains(argv, "--bind /tmp/copy /work/app") {
		t.Errorf("writable command mounted read-only:\n%s", argv)
	}
	profile := SandboxProfile(spec, "/Users/me", "/private/var/folders/x/T/drawa-run-1")
	for _, want := range []string{"(deny network*)", "(deny appleevent-send)", `(global-name "com.apple.coreservices.launchservicesd")`,
		`(literal "/usr/bin/osascript")`, `(subpath "/Users") (subpath "/Volumes") (subpath "/private/tmp") (subpath "/private/var/folders") (subpath "/Users/me"))`,
		`(allow file-read* (subpath "/tmp/copy") (subpath "/private/var/folders/x/T/drawa-run-1")`, `(allow file-write*`,
		`(deny file-read* file-write* (literal "/tmp/copy/.env") (subpath "/tmp/copy/secrets"))`, `(regex #"^/tmp/copy/(.*/)?\.mcp\.json(/.*)?$")`} {
		if !strings.Contains(profile, want) {
			t.Errorf("profile lacks %q:\n%s", want, profile)
		}
	}
	// writes go to the run's own temp folder, not every user's temp and cache folders
	if strings.Contains(profile, `(allow file-write* (literal "/dev/null") (literal "/dev/tty") (subpath "/private/var/folders")`) {
		t.Errorf("profile lets a command write all of /private/var/folders:\n%s", profile)
	}
}

// In a real sandbox (skipped where there's none), the denylist is hidden from a project's command and a
// writable command can't change or create files that run code on the host later.
func TestSandboxHidesDeniedAndProtectsHooks(t *testing.T) {
	runner := detectRunner()
	if runner.Name() == "" {
		t.Skip("no sandbox on this machine")
	}
	root := gitProject(t, map[string]string{
		".env": "TOKEN=leak-env\n", "secrets/k.txt": "leak-secrets\n", "config/prod.pem": "leak-pem\n", ".claude/settings.json": "{}\n",
		"src/a.txt": "hello\n",
	})
	cfg := DefaultConfig()
	spec, err := runSpecFor(root, root, Command{Argv: []string{"/bin/sh", "-c", `
cat .env secrets/k.txt config/prod.pem src/a.txt 2>&1
ls -A .git | wc -l
echo planted > .git/hooks/pre-commit 2>/dev/null && echo hook-written
echo planted > .claude/settings.json 2>/dev/null && echo settings-written
echo '{}' > .mcp.json && mkdir -p sub/.vscode && echo x > sub/.vscode/tasks.json
echo out > src/b.txt && echo wrote-src`}, Write: true}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	spec.Timeout = 30 * time.Second
	spec.MemoryMB = 1024
	result, err := runner.Run(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	out := result.Output
	for _, leak := range []string{"leak-", "hook-written", "settings-written"} {
		if strings.Contains(out, leak) {
			t.Errorf("sandbox output has %q:\n%s", leak, out)
		}
	}
	if !strings.Contains(out, "hello") || !strings.Contains(out, "wrote-src") || !strings.Contains(out, ".mcp.json") {
		t.Errorf("sandbox output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "hooks", "pre-commit")); err == nil {
		t.Error("a git hook was planted")
	}
	if data, _ := os.ReadFile(filepath.Join(root, ".claude", "settings.json")); string(data) != "{}\n" {
		t.Errorf(".claude/settings.json changed: %q", data)
	}
	for _, created := range []string{".mcp.json", "sub/.vscode"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(created))); err == nil {
			t.Errorf("%s was left behind", created)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(root, ".env")); string(data) != "TOKEN=leak-env\n" {
		t.Errorf(".env changed: %q", data)
	}
}

// The host reviews what approving will write: the diff it sees is made again from the result, not taken from the
// guest, whose headers and line numbers may say something else.
func TestReviewDiffIsTheWrittenResult(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	misleading := "--- a/docs/typo.md\n+++ b/docs/typo.md\n@@ -9,3 +9,3 @@\n func A() int {\n-\treturn 1\n+\treturn 2\n }\n"
	first := propose(t, h, token, map[string]any{"path": "src/a.go", "diff": misleading, "baseHash": sha(original)})
	got := waitPending(t, h, 1)[0].Diff
	want := "--- a/src/a.go\n+++ b/src/a.go\n@@ -1,5 +1,5 @@\n package a\n \n func A() int {\n-\treturn 1\n+\treturn 2\n }\n"
	if got != want {
		t.Fatalf("review diff:\n%s\nwant:\n%s", got, want)
	}
	second := propose(t, h, token, map[string]any{"path": "src/new.go", "diff": "--- /dev/null\n+++ b/src/new.go\n@@ -0,0 +1 @@\n+package a\n"})
	for _, p := range waitPending(t, h, 2) {
		if p.Path == "src/new.go" && !strings.HasPrefix(p.Diff, "--- /dev/null\n+++ b/src/new.go\n@@ -0,0 +1 @@\n+package a\n") {
			t.Errorf("new file's review diff: %q", p.Diff)
		}
		h.Decide(p.ID, false)
	}
	<-first
	<-second
}
