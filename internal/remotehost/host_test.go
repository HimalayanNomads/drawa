package remotehost

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"drawa/internal/config"
)

func gitRun(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, data)
	}
	return strings.TrimSpace(string(data))
}

func checkout(t *testing.T) (root, commit string) {
	t.Helper()
	root = t.TempDir()
	gitRun(t, root, "init")
	gitRun(t, root, "remote", "add", "origin", "https://user:password@GitHub.COM/Acme/Project.git?token=secret")
	if err := os.WriteFile(filepath.Join(root, "code"), []byte("clean\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", "code")
	gitRun(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "initial")
	return root, gitRun(t, root, "rev-parse", "HEAD")
}

func TestReadCheckoutReturnsOriginWithoutCredentialsAndReportsTrackedChanges(t *testing.T) {
	root, commit := checkout(t)
	repo, head, top, dirty, err := ReadCheckout(root)
	if err != nil || repo != "github.com/acme/project" || head != commit || dirty || top == "" {
		t.Fatalf("checkout = %q, %q, %v, %v", repo, head, dirty, err)
	}
	if err := os.WriteFile(filepath.Join(root, "code"), []byte("dirty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, dirty, err := ReadCheckout(root); err != nil || !dirty {
		t.Fatalf("unstaged change: dirty=%v err=%v", dirty, err)
	}
	gitRun(t, root, "add", "code")
	if _, _, _, dirty, err := ReadCheckout(root); err != nil || !dirty {
		t.Fatalf("staged change: dirty=%v err=%v", dirty, err)
	}
}

const testToken = "a-long-test-bearer-secret"

var testHosts = []string{"example.com"} // httptest.NewRequest's Host

// TestMain keeps every test off the network: a repo the host lacks "clones" from a path that doesn't exist.
func TestMain(m *testing.M) {
	cloneURL = func(string) string { return filepath.Join(os.TempDir(), "drawa-test-no-such-repo.git") }
	os.Exit(m.Run())
}

func call(t *testing.T, h http.Handler, method, path, token string, request *Request) *httptest.ResponseRecorder {
	t.Helper()
	var body []byte
	if request != nil {
		var err error
		body, err = json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	return out
}

func completed(t *testing.T, h *Host, id string) Run {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second) // returns as soon as it finishes; generous for a loaded `go test ./...`
	for time.Now().Before(deadline) {
		resp := call(t, h, "GET", "/v1/runs/"+id, testToken, nil)
		var run Run
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &run) != nil {
			t.Fatalf("detail = HTTP %d: %s", resp.Code, resp.Body.String())
		}
		if run.FinishedAt != 0 {
			return run
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("run did not finish")
	return Run{}
}

func TestHostPersistsOneRunPerIDWithoutExposingInput(t *testing.T) {
	root, commit := checkout(t)
	dir := t.TempDir()
	h, err := New(dir, root, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	if out := call(t, h, "GET", "/v1/runs", "", nil); out.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list = %d", out.Code)
	}
	request := Request{ID: "run_1", CardID: "card-1", Title: "Continue", Backend: "claude", Repo: "github.com/acme/wrong", Commit: commit, Transcript: "private transcript", Prompt: "private prompt"}
	out := call(t, h, "POST", "/v1/runs", testToken, &request)
	if out.Code != http.StatusAccepted {
		t.Fatalf("submit = HTTP %d: %s", out.Code, out.Body.String())
	}
	first := completed(t, h, request.ID)
	if first.State != "attention" || first.Message == "" {
		t.Fatalf("wrong-checkout result = %+v", first)
	}
	h, err = New(dir, root, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	request.Title = "Changed on retry"
	out = call(t, h, "POST", "/v1/runs", testToken, &request)
	var retry Run
	if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &retry) != nil || retry != first {
		t.Fatalf("idempotent submit = HTTP %d: %s", out.Code, out.Body.String())
	}
	out = call(t, h, "GET", "/v1/runs", testToken, nil)
	var list []Run
	if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].ID != request.ID {
		t.Fatalf("list = HTTP %d: %s", out.Code, out.Body.String())
	}
	for _, private := range []string{request.Transcript, request.Prompt, request.Repo} {
		if strings.Contains(out.Body.String(), private) {
			t.Fatalf("list exposed %q", private)
		}
	}
}

// A request under a name the worker wasn't given is refused even with the right token.
func TestHostRefusesUnknownHostHeader(t *testing.T) {
	root, _ := checkout(t)
	h, err := New(t.TempDir(), root, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/v1/runs", nil)
	req.Host = "attacker.example"
	req.Header.Set("Authorization", "Bearer "+testToken)
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if out.Code != http.StatusForbidden {
		t.Fatalf("wrong Host = HTTP %d, want 403", out.Code)
	}
	if out := call(t, h, "GET", "/v1/runs", testToken, nil); out.Code != http.StatusOK {
		t.Fatalf("listed Host = HTTP %d", out.Code)
	}
}

func TestHostBlocksExternalPreviewsBeforeSubmitting(t *testing.T) {
	root, commit := checkout(t)
	h, err := New(t.TempDir(), root, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	request := Request{ID: "run_1", CardID: "card-1", Backend: "claude", Repo: "github.com/acme/project", Commit: commit, Prompt: "continue"}
	for _, preview := range []string{"file:///etc/passwd", "https://example.com", "http://127.0.0.1@example.com", "http://localhost:0"} {
		request.PreviewURL = preview
		out := call(t, h, "POST", "/v1/runs", testToken, &request)
		if out.Code != http.StatusBadRequest {
			t.Errorf("%s: HTTP %d, want 400", preview, out.Code)
		}
	}
}

func TestHostUsesStructuredAgentResultAndStopsAtApproval(t *testing.T) {
	root, commit := checkout(t)
	oldRoot := config.Root
	config.Root = root
	t.Cleanup(func() { config.Root = oldRoot })
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	h, err := New(t.TempDir(), root, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(bin, "claude")
	for _, tc := range []struct {
		id, events, state, output string
	}{
		{"success", `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"streamed text"}}}
{"type":"result","subtype":"success","is_error":false,"result":"final answer"}`, "done", "final answer"},
		{"ask", `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"partial answer"}}}
{"type":"control_request","request_id":"42","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"secret"}}}
{"type":"result","subtype":"success","is_error":false,"result":"ignore after approval"}`, "attention", "partial answer"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			script := "#!/bin/sh\nIFS= read -r input\ncase \"$input\" in *transcript*prompt*) ;; *) exit 2 ;; esac\ncat <<'EVENTS'\n" + tc.events + "\nEVENTS\n"
			if err := os.WriteFile(claude, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			request := Request{ID: tc.id, CardID: "card-1", Backend: "claude", Repo: "github.com/acme/project", Commit: commit, Transcript: "transcript", Prompt: "prompt"}
			if out := call(t, h, "POST", "/v1/runs", testToken, &request); out.Code != http.StatusAccepted {
				t.Fatalf("submit = HTTP %d: %s", out.Code, out.Body.String())
			}
			run := completed(t, h, request.ID)
			if run.State != tc.state || run.Output != tc.output || strings.Contains(run.Message, "secret") {
				t.Fatalf("result = %+v", run)
			}
		})
	}
}

func TestScheduledRunWaitsAndLetsImmediateRunsPass(t *testing.T) {
	root, commit := checkout(t)
	dir := t.TempDir()
	h, err := New(dir, root, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	scheduled := Request{
		ID: "scheduled", CardID: "card-1", Backend: "claude", Repo: "github.com/acme/wrong",
		Commit: commit, Prompt: "private scheduled prompt", RunAt: time.Now().Add(2 * time.Second).Unix(),
	}
	if out := call(t, h, "POST", "/v1/runs", testToken, &scheduled); out.Code != http.StatusAccepted {
		t.Fatalf("submit = HTTP %d: %s", out.Code, out.Body.String())
	}
	out := call(t, h, "GET", "/v1/runs/scheduled", testToken, nil)
	var run Run
	if err := json.Unmarshal(out.Body.Bytes(), &run); err != nil || run.State != "queued" || run.RunAt != scheduled.RunAt || strings.Contains(out.Body.String(), scheduled.Prompt) {
		t.Fatalf("scheduled detail = %s", out.Body.String())
	}
	immediate := scheduled
	immediate.ID, immediate.RunAt = "immediate", 0
	if out := call(t, h, "POST", "/v1/runs", testToken, &immediate); out.Code != http.StatusAccepted {
		t.Fatalf("submit = HTTP %d: %s", out.Code, out.Body.String())
	}
	if run := completed(t, h, immediate.ID); run.FinishedAt >= scheduled.RunAt {
		t.Fatalf("immediate run completed after the schedule: %+v", run)
	}
	if run := completed(t, h, scheduled.ID); run.FinishedAt < scheduled.RunAt {
		t.Fatalf("scheduled run completed early: %+v", run)
	}
	data, err := os.ReadFile(filepath.Join(dir, "scheduled.json"))
	if err != nil || bytes.Contains(data, []byte(scheduled.Prompt)) {
		t.Fatalf("finished schedule retained its input: %v, %s", err, data)
	}
}

func TestHostRestoresQueuedSchedule(t *testing.T) {
	root, commit := checkout(t)
	dir := t.TempDir()
	created := time.Now().Add(-2 * time.Second).Unix()
	due := time.Now().Add(-1 * time.Second).Unix()
	data, err := json.Marshal(map[string]any{
		"id": "restored", "cardId": "card-1", "title": "Scheduled", "state": "queued",
		"createdAt": created, "runAt": due,
		"pending": Request{ID: "restored", CardID: "card-1", Title: "Scheduled", Backend: "claude",
			Repo: "github.com/acme/wrong", Commit: commit, Prompt: "restore this schedule", RunAt: due},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "restored.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	h, err := New(dir, root, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	run := completed(t, h, "restored")
	if run.State != "attention" || !strings.Contains(run.Message, "could not clone") || run.RunAt != due {
		t.Fatalf("restored result = %+v", run)
	}
}

func TestOriginIdentityResolvesSSHHostAliases(t *testing.T) {
	old := sshHostname
	sshHostname = func(alias string) string {
		if alias == "gh_n1" {
			return "github.com"
		}
		return alias
	}
	t.Cleanup(func() { sshHostname = old })
	want := "github.com/acme/project"
	for _, origin := range []string{
		"gh_n1:Acme/project", "git@gh_n1:acme/project.git", "ssh://git@gh_n1/acme/project.git",
		"https://github.com/acme/project.git",
	} {
		if got := originIdentity(origin); got != want {
			t.Errorf("originIdentity(%q) = %q, want %q", origin, got, want)
		}
	}
}

// fakeClaude answers every prompt with the folder it ran in, then the prompt's first line.
func fakeClaude(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := "#!/bin/sh\nIFS= read -r input\nprintf '{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"%s\"}\\n' \"$(pwd -P)\"\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestHostServesAFolderOfReposInWorktrees(t *testing.T) {
	fakeClaude(t)
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, commit := checkout(t)
	other, _ := checkout(t)
	gitRun(t, other, "remote", "set-url", "origin", "https://github.com/acme/other.git")
	nested := filepath.Join(folder, "work", "renamed")
	if err := os.MkdirAll(filepath.Dir(nested), 0700); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{project: nested, other: filepath.Join(folder, "other")} {
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	bare := filepath.Join(t.TempDir(), "remote.git")
	gitRun(t, nested, "clone", "--quiet", "--bare", nested, bare)
	// fetches of the project's origin go to the local bare repo, never the network
	gitRun(t, nested, "remote", "set-url", "origin", "https://github.com/acme/project.git")
	gitRun(t, nested, "config", "url."+bare+".insteadOf", "https://github.com/acme/project.git")
	if err := os.WriteFile(filepath.Join(nested, "code"), []byte("the host's own edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	oldClone := cloneURL
	cloneURL = func(repo string) string { return bare }
	t.Cleanup(func() { cloneURL = oldClone })
	h, err := New(t.TempDir(), folder, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Stop)
	submit := func(request Request) Run {
		t.Helper()
		if out := call(t, h, "POST", "/v1/runs", testToken, &request); out.Code != http.StatusAccepted {
			t.Fatalf("submit = HTTP %d: %s", out.Code, out.Body.String())
		}
		return completed(t, h, request.ID)
	}
	worktree := filepath.Join(folder, ".drawa-worktrees", "bhada-alert-card-1")

	// found two levels down by origin, named differently, with its own edit: the run gets a worktree instead,
	// started from the newest commit the host has since the session's commit was never pushed
	run := submit(Request{ID: "found", CardID: "card-1", Backend: "claude", Repo: "github.com/acme/project",
		Commit: strings.Repeat("a", 40), Folder: "bhada-alert", Prompt: "go on"})
	if run.State != "done" || run.Output != worktree || !strings.Contains(run.Message, "starts from "+commit[:12]) {
		t.Fatalf("found run = %+v", run)
	}
	if data, _ := os.ReadFile(filepath.Join(nested, "code")); string(data) != "the host's own edit\n" {
		t.Fatalf("host checkout touched: %q", data)
	}

	// the same card's next run carries on in the same worktree
	run = submit(Request{ID: "again", CardID: "card-1", Backend: "claude", Repo: "github.com/acme/project",
		Commit: commit, Folder: "bhada-alert", Prompt: "go on"})
	if run.State != "done" || run.Output != worktree || !strings.Contains(run.Message, "earlier host runs") {
		t.Fatalf("second run = %+v", run)
	}

	// no checkout of this origin: cloned into the folder under the local folder's name, then a worktree
	run = submit(Request{ID: "cloned", CardID: "card-2", Backend: "claude", Repo: "github.com/acme/fresh",
		Commit: commit, Folder: "fresh-app", Prompt: "go on"})
	want := filepath.Join(folder, ".drawa-worktrees", "fresh-app-card-2")
	if _, err := os.Stat(filepath.Join(folder, "fresh-app", ".git")); err != nil || run.State != "done" ||
		run.Output != want || !strings.Contains(run.Message, "cloned") {
		t.Fatalf("cloned run = %+v (%v)", run, err)
	}
}

func TestReadCheckoutFindsTheRepoAboveASubfolder(t *testing.T) {
	root, commit := checkout(t)
	sub := filepath.Join(root, "web", "src")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	repo, head, top, _, err := ReadCheckout(sub)
	want, _ := filepath.EvalSymlinks(root)
	if err != nil || repo != "github.com/acme/project" || head != commit || top != want {
		t.Fatalf("from a subfolder = %q, %q, %q, %v", repo, head, top, err)
	}
	if _, _, _, _, err := ReadCheckout(t.TempDir()); err == nil {
		t.Fatal("a folder outside any repo reported a checkout")
	}
}

func TestHostRunsARepolessHandoffInItsFolder(t *testing.T) {
	fakeClaude(t)
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(t.TempDir(), folder, testToken, "", testHosts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Stop)
	request := Request{ID: "plain", CardID: "card-1", Backend: "claude", Folder: "has spaces/..", Prompt: "go on"}
	if out := call(t, h, "POST", "/v1/runs", testToken, &request); out.Code != http.StatusAccepted {
		t.Fatalf("submit = HTTP %d: %s", out.Code, out.Body.String())
	}
	if run := completed(t, h, "plain"); run.State != "done" || run.Output != folder || !strings.Contains(run.Message, "no Git repository") {
		t.Fatalf("repo-less run = %+v", run)
	}
	half := Request{ID: "half", CardID: "card-2", Backend: "claude", Repo: "github.com/acme/project", Prompt: "go on"}
	if out := call(t, h, "POST", "/v1/runs", testToken, &half); out.Code != http.StatusBadRequest {
		t.Fatalf("repo without commit = HTTP %d", out.Code)
	}
}
