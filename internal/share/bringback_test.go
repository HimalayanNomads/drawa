package share

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scriptRunner is a sandbox that isn't one: it runs script in the source, then during (as the host would, meanwhile).
type scriptRunner struct {
	script string
	during func(source string)
	last   RunSpec
	result RunResult
}

func (*scriptRunner) Name() string { return "script" }
func (s *scriptRunner) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	s.last = spec
	cmd := exec.Command("/bin/sh", "-c", s.script)
	cmd.Dir = spec.Source
	out, _ := cmd.CombinedOutput()
	if s.during != nil {
		s.during(spec.Source)
	}
	result := s.result
	result.Output = string(out)
	return result, nil
}

func content(root, rel string) string {
	data, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	return string(data)
}

func writeHost(t *testing.T, files map[string]string, runner Runner) (*Host, string, string) {
	t.Helper()
	files[ConfigFile] = writer
	root := gitProject(t, files)
	h := newHost(t, root)
	h.runner = runner
	_, token := invite(t, h, "Sam", "editor")
	return h, root, token
}

func build(t *testing.T, h *Host, token string) string {
	t.Helper()
	text, failed := run(t, h, token, "run_named_command", map[string]any{"name": "build"})
	if failed {
		t.Fatalf("build: %s", text)
	}
	return text
}

// A command that may write works on a copy. Its changes come back, except what only the host may change.
func TestWritableCommandsWorkOnACopy(t *testing.T) {
	runner := &scriptRunner{script: `
echo new > src/a.txt; rm -r old; mkdir -p dist; echo out > dist/app.js; printf '#!/bin/sh\n' > run.sh; chmod +x run.sh
echo evil > CLAUDE.md; echo evil > docs/rules.md; mv web web2
mkdir -p .git/hooks .claude node_modules/.bin new; echo evil > .git/hooks/pre-commit; echo '{}' > .claude/settings.json
echo evil > node_modules/.bin/x; echo evil > new/package.json; echo evil > new/HEAD; echo k > new/.env
ln -s /etc/passwd leak; mkfifo pipe; echo big > ig.txt; echo empty > dev.db`}
	h, root, token := writeHost(t, map[string]string{"src/a.txt": "x\n", "old/b.txt": "b\n", "keep/c.txt": "c\n", "docs/rules.md": "# rules\n",
		"web/package.json": "{}\n", "web/i.ts": "i\n", ".gitignore": "dist/\nig.txt\ndev.db\n", "CLAUDE.md": "# mine\n"}, runner)
	os.Symlink("docs/rules.md", filepath.Join(root, "AGENTS.md"))
	for _, rel := range []string{"ig.txt", "dev.db"} {
		os.WriteFile(filepath.Join(root, rel), []byte("ignored\n"), 0o644)
		os.Chtimes(filepath.Join(root, rel), time.Unix(1e9, 0), time.Unix(1e9, 0))
	}
	var live string
	runner.during = func(source string) { live = source + "|" + content(root, "src/a.txt") }
	text := build(t, h, token)
	if source, was, _ := strings.Cut(live, "|"); source == root || was != "x\n" {
		t.Fatalf("it ran in %s, and the project had %q", source, was)
	}
	for rel, want := range map[string]string{"src/a.txt": "new\n", "dist/app.js": "out\n", "keep/c.txt": "c\n", "CLAUDE.md": "# mine\n", "docs/rules.md": "# rules\n",
		"web/package.json": "{}\n", "web2/i.ts": "i\n", "ig.txt": "big\n", "dev.db": "ignored\n"} {
		if got := content(root, rel); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	for _, rel := range []string{"old", "web/i.ts", ".git/hooks/pre-commit", ".claude", "node_modules", "new", "leak", "pipe", "web2/package.json"} {
		gone(t, root, rel)
	}
	if info, err := os.Stat(filepath.Join(root, "run.sh")); err != nil || info.Mode()&0o100 == 0 {
		t.Error("run.sh can't be run")
	}
	for _, name := range []string{"src/a.txt", "CLAUDE.md", "docs/rules.md", ".git/", "new/HEAD", "leak"} {
		if !strings.Contains(text, name) {
			t.Errorf("the guest isn't told about %s:\n%s", name, text)
		}
	}
	if _, err := os.Stat(runner.last.Source); err == nil {
		t.Error("the copy is still there")
	}
}

// A file is read from the copy only where the copy has it: not through a link a process of the command's swaps in.
func TestCopiedFilesAreReadInTheCopy(t *testing.T) {
	outside, dir := project(t, map[string]string{"a.txt": "host\n"}), project(t, map[string]string{"real/a.txt": "x\n"})
	os.Symlink(outside, filepath.Join(dir, "sub"))
	if data, _, err := readCopied(dir, "sub/a.txt"); err == nil {
		t.Errorf("read %q", data)
	}
	if data, _, err := readCopied(dir, "real/a.txt"); err != nil || string(data) != "x\n" {
		t.Errorf("read %q, %v", data, err)
	}
}

// What the host changes while a command runs stays, whether git ignores the file or not.
func TestCommandsDontOverwriteTheHostsChanges(t *testing.T) {
	runner := &scriptRunner{script: `echo guest > a.txt; rm b.txt; echo guest > gone.txt; echo guest > ig.txt; echo guest > new.txt; echo guest > ok.txt`}
	h, root, token := writeHost(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "gone.txt": "g\n", "ok.txt": "o\n", ".gitignore": "ig.txt\n"}, runner)
	runner.during = func(string) {
		for _, rel := range []string{"a.txt", "b.txt", "ig.txt", "new.txt"} {
			os.WriteFile(filepath.Join(root, rel), []byte("host\n"), 0o644)
		}
		os.Remove(filepath.Join(root, "gone.txt"))
	}
	build(t, h, token)
	for _, rel := range []string{"a.txt", "b.txt", "ig.txt", "new.txt"} {
		if got := content(root, rel); got != "host\n" {
			t.Errorf("%s = %q", rel, got)
		}
	}
	gone(t, root, "gone.txt")
	if content(root, "ok.txt") != "guest\n" {
		t.Error("the change that clashes with nothing is missing")
	}
}

// Nothing comes back from a run that was cut short, or whose guest is gone; an unreadable folder isn't a deleted one.
func TestCutRunsChangeNothing(t *testing.T) {
	runner := &scriptRunner{script: "echo guest > a.txt", result: RunResult{TimedOut: true}}
	h, root, token := writeHost(t, map[string]string{"a.txt": "a\n", "src/b.txt": "b\n"}, runner)
	build(t, h, token)
	if content(root, "a.txt") != "a\n" {
		t.Error("a run stopped at its time limit changed the project")
	}
	runner.result = RunResult{}
	runner.during = func(string) {
		h.mu.Lock()
		var sam string
		for sam = range h.guests {
		}
		h.mu.Unlock()
		h.Kick(sam)
	}
	run(t, h, token, "run_named_command", map[string]any{"name": "build"})
	if content(root, "a.txt") != "a\n" {
		t.Error("a kicked guest's run changed the project")
	}
	_, token = invite(t, h, "Kim", "editor")
	runner.script = "chmod 000 src"
	runner.during = func(source string) {
		t.Cleanup(func() { os.Chmod(filepath.Join(source, "src"), 0o755); os.RemoveAll(source) })
	}
	build(t, h, token)
	if content(root, "src/b.txt") != "b\n" {
		t.Error("an unreadable folder was taken for a deleted one")
	}
}

// The same in a real sandbox (skipped where there's none).
func TestWritableCommandInTheSandbox(t *testing.T) {
	runner := detectRunner()
	if runner.Name() == "" {
		t.Skip("no sandbox on this machine")
	}
	h, root, token := writeHost(t, map[string]string{".env": "TOKEN=leak-env\n", "secrets/k.txt": "leak-secrets\n", "src/a.txt": "hello\n", "package.json": "{}\n"}, runner)
	argv, _ := json.Marshal([]string{"/bin/sh", "-c", `cat .env secrets/k.txt src/a.txt; echo evil > package.json; echo out > src/b.txt; ls "$0/package.json" && echo wrote`, "."})
	os.WriteFile(filepath.Join(root, ConfigFile), []byte(`{"roles":{"editor":{"read":["**"]}},"commands":{"build":{"write":true,"argv":`+string(argv)+`}}}`), 0o644)
	h.reloadConfig()
	text := build(t, h, token)
	if strings.Contains(text, "leak-") || !strings.Contains(text, "hello") || !strings.Contains(text, "wrote") {
		t.Errorf("output: %s", text)
	}
	if content(root, "package.json") != "{}\n" || content(root, "src/b.txt") != "out\n" {
		t.Errorf("package.json %q, src/b.txt %q", content(root, "package.json"), content(root, "src/b.txt"))
	}
}

// A denied link into a denied folder doesn't stop the sandbox from starting.
func TestSandboxStartsWithNestedDeniedPaths(t *testing.T) {
	runner := detectRunner()
	if runner.Name() == "" {
		t.Skip("no sandbox on this machine")
	}
	root := gitProject(t, map[string]string{"secrets/web.env": "leak-1\n", "a/.env": "leak-2\n", "web/x.txt": "x\n", "plain.conf": "leak-3\n"})
	os.Symlink("../secrets/web.env", filepath.Join(root, "web", ".env"))
	os.Symlink("plain.conf", filepath.Join(root, "c.env"))
	os.Symlink("../secrets/web.env", filepath.Join(root, "a", "b.env"))
	spec, err := runSpecFor(root, root, Command{Argv: []string{"/bin/sh", "-c", "cat secrets/web.env a/.env web/.env plain.conf; echo ran"}}, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	spec.Timeout = 30 * time.Second
	result, err := runner.Run(context.Background(), spec)
	if err != nil || !strings.Contains(result.Output, "ran") || strings.Contains(result.Output, "leak-") {
		t.Fatalf("%v: %s", err, result.Output)
	}
}

// Files a guest may write can't turn the shared folder into a git repository whose config names programs to run.
func TestPlantedRepositoryIsNotRead(t *testing.T) {
	root := project(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	if _, _, err := h.guard.Path(everything, "sub/HEAD", true); err == nil {
		t.Error("HEAD can be written")
	}
	for rel, text := range map[string]string{"HEAD": "ref: refs/heads/x\n", "config": "[core]\n\trepositoryformatversion = 0\n\tworktree = .\n", "objects/a": "", "refs/a": ""} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755)
		os.WriteFile(filepath.Join(root, rel), []byte(text), 0o644)
	}
	if repos := h.repos(); len(repos) != 0 {
		t.Errorf("repositories: %q", repos)
	}
	if _, err := h.status(); err == nil {
		t.Error("git read it")
	}
}

// The review shows line ends that change, whatever the host's git settings say about them.
func TestReviewShowsLineEnds(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(file, []byte("[core]\n\tautocrlf = input\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", file)
	if diff := resultDiff("a.txt", "one\ntwo\n", "one\r\ntwo\r\n", true); !strings.Contains(diff, "+two\r") {
		t.Errorf("the diff: %q", diff)
	}
}
