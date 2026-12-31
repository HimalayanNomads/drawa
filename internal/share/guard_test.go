package share

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// project makes a root with files (path -> content) and returns its resolved path.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func guardFor(t *testing.T, root string, cfg *Config) *Guard {
	t.Helper()
	g, err := NewGuard(root, cfg, filepath.Join(root, ".drawa", "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

var editor = Role{Read: []string{"**"}, Write: []string{"src/**"}, PerMinute: 60}

func TestGuardBlocksPathEscapes(t *testing.T) {
	root := project(t, map[string]string{"src/a.go": "package a", "README.md": "hi"})
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("nope"), 0o644)
	os.Symlink(outside, filepath.Join(root, "src", "out"))                            // a folder link out of the root
	os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "leak.txt")) // a file link out
	os.Symlink(filepath.Join(root, "missing"), filepath.Join(root, "dangling"))
	g := guardFor(t, root, DefaultConfig())
	for _, p := range []string{
		"../x", "src/../../x", "/etc/passwd", "src/../../../etc/passwd", `..\x`, "C:/Windows", "src/out/secret.txt",
		"src/out/new.txt", "leak.txt", "a\x00b", "dangling",
	} {
		if _, _, err := g.Path(editor, p, false); err == nil {
			t.Errorf("read %q: allowed, want refused", p)
		}
		if _, _, err := g.Path(editor, p, true); err == nil {
			t.Errorf("write %q: allowed, want refused", p)
		}
	}
	// a lexical climb that stays inside is still refused: the guest named a path it shouldn't need
	if _, _, err := g.Path(editor, "src/../README.md", false); !errors.Is(err, ErrOutside) {
		t.Errorf("src/../README.md: %v, want ErrOutside", err)
	}
	abs, rel, err := g.Path(editor, "./src//a.go", false)
	if err != nil || rel != "src/a.go" || abs != filepath.Join(root, "src", "a.go") {
		t.Errorf("./src//a.go = %q %q %v", abs, rel, err)
	}
	if _, rel, err := g.Path(editor, "", false); err != nil || rel != "." {
		t.Errorf("root: %q %v", rel, err)
	}
}

func TestGuardDenylistAlwaysWins(t *testing.T) {
	root := project(t, map[string]string{
		".env": "K=1", "config/.env.local": "K=2", "certs/site.pem": "x", "id.KEY": "x", "secrets/a.txt": "x",
		"deep/secrets/b.txt": "x", ".git/config": "x", ".drawa/share.json": "{}", "src/ok.go": "x",
		"private/notes.md": "x", ".claude/settings.json": "{}", ".ENV": "upper",
	})
	os.Symlink(filepath.Join(root, ".env"), filepath.Join(root, "src", "env-link"))
	cfg := DefaultConfig()
	cfg.Deny = []string{"private/"}
	g := guardFor(t, root, cfg)
	all := Role{Read: []string{"**"}, Write: []string{"**"}} // a role that "allows everything"
	for _, p := range []string{
		".env", "config/.env.local", "certs/site.pem", "id.KEY", "secrets/a.txt", "deep/secrets/b.txt", ".git/config",
		".drawa/share.json", "private/notes.md", "src/env-link", ".ENV", "secrets",
	} {
		if _, _, err := g.Path(all, p, false); !errors.Is(err, ErrDenied) {
			t.Errorf("read %q: %v, want ErrDenied", p, err)
		}
	}
	if _, _, err := g.Path(all, ".claude/settings.json", false); err != nil {
		t.Errorf("reading .claude/settings.json: %v", err)
	}
	for _, p := range []string{".claude/settings.json", ".mcp.json", ".githooks/pre-commit", ".vscode/tasks.json"} {
		if _, _, err := g.Path(all, p, true); !errors.Is(err, ErrDenied) {
			t.Errorf("write %q: %v, want ErrDenied", p, err)
		}
	}
	if _, _, err := g.Path(all, "src/ok.go", true); err != nil {
		t.Errorf("src/ok.go: %v", err)
	}
}

func TestGuardRoles(t *testing.T) {
	root := project(t, map[string]string{"src/a.go": "x", "docs/b.md": "x"})
	g := guardFor(t, root, DefaultConfig())
	reader := Role{Read: []string{"src/**"}}
	if _, _, err := g.Path(reader, "docs/b.md", false); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("reader docs: %v", err)
	}
	if _, _, err := g.Path(reader, "src/a.go", true); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("reader write: %v", err)
	}
	if _, _, err := g.Path(editor, "docs/b.md", true); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("editor outside its write list: %v", err)
	}
	if _, _, err := g.Path(editor, "src/new/file.go", true); err != nil {
		t.Errorf("editor new file: %v", err)
	}
	if _, _, err := g.Path(Role{}, "", false); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("no-access role listing the root: %v", err)
	}
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, rel string
		want         bool
	}{
		{"**", "a/b/c", true}, {"src/**", "src", true}, {"src/**", "src/a/b.go", true}, {"src/**", "srcx/a", false},
		{"src/", "src/a", true}, {"web/*.ts", "web/a.ts", true}, {"web/*.ts", "web/x/a.ts", false},
		{"web/**/*.ts", "web/x/y/a.ts", true}, {"web/**/*.ts", "web/a.ts", true}, {"*.pem", "a/b/c.pem", true},
		{"secrets/", "x/secrets/y", true}, {".env*", ".envrc", true}, {".env*", "a.env", false}, {"**", ".", true},
	} {
		if got := Match(c.pattern, c.rel, false); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pattern, c.rel, got, c.want)
		}
	}
}

func TestGuardRateLimit(t *testing.T) {
	g := guardFor(t, project(t, nil), DefaultConfig())
	now := time.Unix(1_700_000_000, 0)
	g.now = func() time.Time { return now }
	for i := range 10 {
		if !g.Allow("sam", 10) {
			t.Fatalf("call %d refused within the burst", i)
		}
	}
	if g.Allow("sam", 10) {
		t.Fatal("11th call in the same instant allowed")
	}
	if !g.Allow("kai", 10) {
		t.Fatal("one guest's limit held back another")
	}
	now = now.Add(6 * time.Second) // 10 a minute: one call back every 6s
	if !g.Allow("sam", 10) || g.Allow("sam", 10) {
		t.Fatal("refill after 6s should allow exactly one call")
	}
	now = now.Add(time.Hour)
	for range 10 {
		g.Allow("sam", 10)
	}
	if g.Allow("sam", 10) {
		t.Fatal("bucket refilled past its burst")
	}
}

func TestGuardAuditLog(t *testing.T) {
	root := project(t, nil)
	g := guardFor(t, root, DefaultConfig())
	g.Record(AuditEntry{Guest: "g1", Name: "Sam", Tool: "propose_edit", Args: map[string]any{"path": "a.go", "diff": strings.Repeat("+x\n", 500)}, Bytes: 42, Result: "ok"})
	g.Record(AuditEntry{Guest: "g1", Tool: "read_file", Args: map[string]any{"path": ".env"}, Result: ErrDenied.Error()})
	f, err := os.Open(filepath.Join(root, ".drawa", "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var entries []AuditEntry
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var entry AuditEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	if len(entries) != 2 || entries[0].Bytes != 42 || entries[0].Time == "" || entries[1].Result != ErrDenied.Error() {
		t.Fatalf("entries %+v", entries)
	}
	if diff := entries[0].Args["diff"].(string); len(diff) > auditArg+40 {
		t.Fatalf("diff argument kept whole in the audit log: %d bytes", len(diff))
	}
}

func TestLoadConfig(t *testing.T) {
	root := project(t, map[string]string{ConfigFile: `{"roles":{"tester":{"read":["**"],"commands":["test"]}},"commands":{"test":{"argv":["go","test","./..."]}},"checks":["test"]}`})
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if role, _ := cfg.role("tester"); role.PerMinute != DefaultPerMinute || !role.mayRun("test") || role.mayRun("lint") {
		t.Fatalf("tester role %+v", role)
	}
	for _, bad := range []string{
		`{"roles":{"x":{"read":["../**"]}}}`, `{"roles":{}}`, `{"roles":{"x":{}},"dney":["a"]}`,
		`{"roles":{"x":{"commands":["nope"]}}}`, `{"roles":{"x":{}},"commands":{"t":{"argv":[]}}}`,
	} {
		os.WriteFile(filepath.Join(root, ConfigFile), []byte(bad), 0o644)
		if _, err := LoadConfig(root); err == nil {
			t.Errorf("%s: loaded, want an error", bad)
		}
	}
}
