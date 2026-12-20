package share

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gitProject is a project with its files committed, so git_status and git_diff have a base.
func gitProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := project(t, files)
	for _, argv := range [][]string{
		{"git", "init", "-q"}, {"git", "add", "-A"},
		{"git", "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-qm", "init"},
	} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", argv, err, out)
		}
	}
	return root
}

func newHost(t *testing.T, root string) *Host {
	t.Helper()
	h, err := NewHost(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.Stop()
		h.bg.Wait() // a decision or check may still be writing the audit log; TempDir's cleanup must come after
	})
	return h
}

// call runs a tool and returns its joined text and whether it was a tool error.
func run(t *testing.T, h *Host, token, tool string, args map[string]any) (string, bool) {
	t.Helper()
	var out strings.Builder
	failed, done := false, false
	h.Call(context.Background(), token, tool, args, func(c Chunk) error {
		out.WriteString(c.Text)
		failed = failed || c.Error
		done = done || c.Done
		return nil
	})
	if !done {
		t.Fatalf("%s: no final chunk", tool)
	}
	return out.String(), failed
}

func invite(t *testing.T, h *Host, name, role string) (Guest, string) {
	t.Helper()
	guest, code, err := h.Invite(name, role)
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := h.Connected(code, "tailnet")
	if err != nil {
		t.Fatal(err)
	}
	return guest, token
}

func sha(text string) string { return HashBytes([]byte(text)) }

func TestReadToolsSeeLiveFilesAndHideDenied(t *testing.T) {
	root := gitProject(t, map[string]string{
		"src/a.go": "package a\n\nfunc A() {}\n", "README.md": "# hi\n", ".env": "TOKEN=secret\n", "secrets/k.txt": "x\n",
	})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "reader")

	text, failed := run(t, h, token, "read_file", map[string]any{"path": "src/a.go"})
	if failed || !strings.Contains(text, "sha256: "+sha("package a\n\nfunc A() {}\n")) || !strings.Contains(text, "func A()") {
		t.Fatalf("read_file: %v %q", failed, text)
	}
	os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("package a\n\nfunc B() {}\n"), 0o644)
	if text, _ := run(t, h, token, "read_file", map[string]any{"path": "src/a.go"}); !strings.Contains(text, "func B()") {
		t.Fatalf("read_file after a host edit didn't see it: %q", text)
	}
	if text, failed := run(t, h, token, "read_file", map[string]any{"path": ".env"}); !failed || strings.Contains(text, "secret") {
		t.Fatalf("read .env: %v %q", failed, text)
	}
	list, _ := run(t, h, token, "list_dir", map[string]any{"path": ""})
	if strings.Contains(list, ".env") || strings.Contains(list, "secrets") || strings.Contains(list, ".git") || !strings.Contains(list, "src/") {
		t.Fatalf("list_dir root: %q", list)
	}
	grep, _ := run(t, h, token, "grep", map[string]any{"pattern": "secret|func"})
	if strings.Contains(grep, ".env") || !strings.Contains(grep, "src/a.go:3:func B() {}") {
		t.Fatalf("grep: %q", grep)
	}
	os.WriteFile(filepath.Join(root, ".env"), []byte("TOKEN=changed\n"), 0o644)
	status, _ := run(t, h, token, "git_status", nil)
	if !strings.Contains(status, "M src/a.go") || strings.Contains(status, ".env") || !strings.Contains(status, "more changed") {
		t.Fatalf("git_status: %q", status)
	}
	diff, _ := run(t, h, token, "git_diff", nil)
	if !strings.Contains(diff, "+func B() {}") || strings.Contains(diff, "TOKEN") {
		t.Fatalf("git_diff: %q", diff)
	}
	if _, failed := run(t, h, token, "git_diff", map[string]any{"path": ".env"}); !failed {
		t.Fatal("git_diff of .env allowed")
	}
	if _, failed := run(t, h, "0000", "read_file", map[string]any{"path": "README.md"}); !failed {
		t.Fatal("a wrong token read a file")
	}
}

func TestGrepStreamsInChunks(t *testing.T) {
	var lines strings.Builder
	for i := range 130 {
		lines.WriteString("match line " + string(rune('a'+i%26)) + "\n")
	}
	h := newHost(t, gitProject(t, map[string]string{"big.txt": lines.String()}))
	_, token := invite(t, h, "Sam", "reader")
	var chunks int
	h.Call(context.Background(), token, "grep", map[string]any{"pattern": "match"}, func(c Chunk) error {
		if c.Text != "" {
			chunks++
		}
		return nil
	})
	if chunks != 3 { // 50 + 50 + 30
		t.Fatalf("grep sent %d chunks, want 3", chunks)
	}
}

func TestRateLimitedCalls(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n", ConfigFile: `{"roles":{"slow":{"read":["**"],"perMinute":2}}}`})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "slow")
	run(t, h, token, "read_file", map[string]any{"path": "a.txt"})
	run(t, h, token, "read_file", map[string]any{"path": "a.txt"})
	if text, failed := run(t, h, token, "read_file", map[string]any{"path": "a.txt"}); !failed || !strings.Contains(text, "too many") {
		t.Fatalf("third call: %v %q", failed, text)
	}
	audit, _ := os.ReadFile(filepath.Join(root, ".drawa", "audit.jsonl"))
	if strings.Count(string(audit), "\n") != 3 || !strings.Contains(string(audit), "too many calls") {
		t.Fatalf("audit log:\n%s", audit)
	}
}

func TestKickEndsOneGuestOnly(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n"})
	h := newHost(t, root)
	sam, samToken := invite(t, h, "Sam", "reader")
	_, kaiToken := invite(t, h, "Kai", "reader")
	if err := h.Kick(sam.ID); err != nil {
		t.Fatal(err)
	}
	if _, failed := run(t, h, samToken, "read_file", map[string]any{"path": "a.txt"}); !failed {
		t.Fatal("a kicked guest still reads")
	}
	if _, failed := run(t, h, kaiToken, "read_file", map[string]any{"path": "a.txt"}); failed {
		t.Fatal("kicking Sam stopped Kai")
	}
}

// A folder (or ".") given to git_diff only shows the files in it that the role may read: the denylist and the
// role apply to every file, not just to the folder's name.
func TestGitDiffOfAFolderHidesDeniedAndOutOfRoleFiles(t *testing.T) {
	root := gitProject(t, map[string]string{
		"docs/a.md": "one\n", "config/prod.pem": "key1\n", "src/secret.go": "package s\n",
		ConfigFile: `{"roles":{"docs":{"read":["docs/**"]}}}`,
	})
	for name, text := range map[string]string{"docs/a.md": "two\n", "config/prod.pem": "key2\n", "src/secret.go": "package t\n"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "docs")
	for _, path := range []string{".", "docs", ""} {
		args := map[string]any{"path": path}
		if path == "" {
			args = nil
		}
		diff, failed := run(t, h, token, "git_diff", args)
		if failed || !strings.Contains(diff, "+two") || strings.Contains(diff, "key2") || strings.Contains(diff, "package t") {
			t.Fatalf("git_diff %q: %v %q", path, failed, diff)
		}
	}
	if diff, _ := run(t, h, token, "git_diff", map[string]any{"path": "config"}); strings.Contains(diff, "key2") {
		t.Fatalf("git_diff config: %q", diff)
	}
}

// An invite code is good for one hello: it can't make calls before it, the hello swaps it for the agent's own
// token, and afterwards (or once it's old) the code lets nobody in.
func TestInviteCodeIsSpentAtHello(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	_, code, err := h.Invite("Sam", "reader")
	if err != nil {
		t.Fatal(err)
	}
	if _, failed := run(t, h, code, "read_file", map[string]any{"path": "a.txt"}); !failed {
		t.Fatal("an unused invite code made a call")
	}
	_, token, err := h.Connected(code, "tailnet")
	if err != nil || token == code {
		t.Fatalf("hello: %v, token changed: %v", err, token != code)
	}
	if _, _, err := h.Connected(code, "tailnet"); err == nil {
		t.Fatal("the invite code said hello twice")
	}
	if text, failed := run(t, h, token, "read_file", map[string]any{"path": "a.txt"}); failed {
		t.Fatalf("call with the agent's token: %s", text)
	}
	if _, again, err := h.Connected(token, "tailnet"); err != nil || again != token {
		t.Fatalf("reconnect with the agent's token: %v", err)
	}
	guest, old, _ := h.Invite("Ada", "reader")
	h.mu.Lock()
	h.guests[guest.ID].Joined = time.Now().Add(-inviteTTL - time.Minute).Unix()
	h.mu.Unlock()
	if _, _, err := h.Connected(old, "webrtc"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("an old invite code: %v", err)
	}
}
