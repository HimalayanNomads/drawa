package share

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// What a denied link leads to is as secret as the link, under every name and through every tool.
func TestTargetsOfDeniedLinksAreHidden(t *testing.T) {
	root := gitProject(t, map[string]string{"config/local.conf": "KEY=leak\n", "config/ok.txt": "ok\n", "vault/a.txt": "leak\n", "shared/claude.json": "{}\n", "up/sub/x.txt": "x\n"})
	os.Symlink("config/local.conf", filepath.Join(root, ".env"))
	os.Symlink("vault", filepath.Join(root, "secrets"))
	os.Symlink("..", filepath.Join(root, "up", "sub", "b.env")) // leads up to a folder it's in: must not hide all of that
	os.Mkdir(filepath.Join(root, ".claude"), 0o755)
	os.Symlink("../shared/claude.json", filepath.Join(root, ".claude", "settings.json"))
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	for _, p := range []string{".env", "config/local.conf", "vault/a.txt"} {
		if text, failed := run(t, h, token, "read_file", map[string]any{"path": p}); !failed {
			t.Errorf("%s was read: %s", p, text)
		}
	}
	if text, failed := run(t, h, token, "read_file", map[string]any{"path": "up/sub/x.txt"}); failed {
		t.Errorf("up/sub/x.txt: %s", text)
	}
	list, _ := run(t, h, token, "list_dir", map[string]any{"path": "config"})
	found, _ := run(t, h, token, "grep", map[string]any{"pattern": "leak|ok"})
	if strings.Contains(list, "local.conf") || !strings.Contains(list, "ok.txt") || strings.Contains(found, "leak") || !strings.Contains(found, "ok.txt") {
		t.Errorf("list: %s\ngrep: %s", list, found)
	}
	if hashes, err := h.copyProject(t.TempDir()); err != nil || hashes["config/local.conf"] != "" || hashes["config/ok.txt"] == "" {
		t.Errorf("copied: %v, %v", hashes, err)
	}
	if text, failed := run(t, h, token, "propose_edit", map[string]any{"path": "shared/claude.json", "diff": "@@ -1 +1 @@\n-{}\n+{\"hooks\":1}\n", "baseHash": sha("{}\n")}); !failed || !strings.Contains(text, "denylist") {
		t.Errorf("an edit to what .claude/settings.json leads to: %s", text)
	}
}

// An edit to the file CLAUDE.md is a link to waits for the host whatever the guest's mode, and says why.
func TestEditsBehindProtectedLinksWait(t *testing.T) {
	root := gitProject(t, map[string]string{"docs/rules.md": "a\n", "AGENTS.md": "a\n", "plain.txt": "a\n"})
	os.Symlink("docs/rules.md", filepath.Join(root, "CLAUDE.md"))
	os.Symlink("AGENTS.md", filepath.Join(root, "notes.md"))
	h := newHost(t, root)
	sam, token := invite(t, h, "Sam", "editor")
	h.SetApproval(sam.ID, ApproveAll, "")
	for _, p := range []string{"docs/rules.md", "notes.md", "AGENTS.override.md"} {
		args := map[string]any{"path": p, "diff": "@@ -1 +1 @@\n-a\n+evil\n", "baseHash": sha("a\n")}
		if p == "AGENTS.override.md" {
			args["diff"], args["baseHash"] = "@@ -0,0 +1 @@\n+evil\n", ""
		}
		propose(t, h, token, args)
	}
	time.Sleep(200 * time.Millisecond)
	for _, p := range waitPending(t, h, 3) {
		if !p.Steers || (p.Path == "notes.md") != (p.LeadsTo == "AGENTS.md") {
			t.Errorf("%s: steers %v, leads to %q", p.Path, p.Steers, p.LeadsTo)
		}
	}
	propose(t, h, token, map[string]any{"path": "plain.txt", "diff": "@@ -1 +1 @@\n-a\n+b\n", "baseHash": sha("a\n")})
	for end := time.Now().Add(5 * time.Second); content(root, "plain.txt") != "b\n"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("an ordinary edit waits too")
		}
	}
}

// Names a Mac's disk takes for a denied one are denied.
func TestLookalikeNamesAreDenied(t *testing.T) {
	for _, rel := range []string{".v\u017fcode/tasks.json", ".hu\u017fky/pre-commit", ".g\u200cit/config", ".pre-commit-con\ufb01g.yaml", ".VSCODE/x"} {
		if !denied(DefaultConfig(), rel, true) {
			t.Errorf("%q can be written", rel)
		}
	}
	if denied(DefaultConfig(), "straße/é.txt", true) {
		t.Error("an ordinary name is denied")
	}
}

// Two dials at once share the first one's connection: it spent the invite code.
func TestOneDialAtATime(t *testing.T) {
	var hellos atomic.Int32
	token := strings.Repeat("ab", maxTokenBytes)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/hello" {
			<-r.Context().Done()
			return
		}
		if hellos.Add(1) > 1 {
			http.Error(w, "unknown", http.StatusUnauthorized)
			return
		}
		time.Sleep(100 * time.Millisecond)
		w.Write([]byte(`{"project":"p","role":"editor","token":"` + token + `"}`))
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	link := &Link{tailnet: strings.TrimPrefix(server.URL, "http://"), feed: NewFeed(nil), ctx: ctx, cancel: cancel, calls: map[string]chan []Chunk{}, http: server.Client()}
	defer link.Leave()
	second := make(chan error, 1)
	go func() { time.Sleep(30 * time.Millisecond); second <- link.DialTailnet() }()
	if err := link.DialTailnet(); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil || link.State()["transport"] != "tailnet" {
		t.Errorf("after both: %v, transport %q", err, link.State()["transport"])
	}
}
