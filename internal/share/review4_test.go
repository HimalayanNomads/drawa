package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Rules the host wrote and that wouldn't count stop sharing from starting.
func TestRulesThatWouldNotCountAreRefused(t *testing.T) {
	for _, raw := range []string{
		`{"roles":{"reader":{"read":["**"]}}}, "deny":["data/"]}`, `{"roles":{"reader":{"read":["**"]}},"deny":["*.{sqlite,db}"]}`, `{"roles":{"reader":{"read":["**"]}},"deny":["data[!0-9]*.csv"]}`,
	} {
		root := t.TempDir()
		os.MkdirAll(filepath.Join(root, ".drawa"), 0o755)
		os.WriteFile(filepath.Join(root, ConfigFile), []byte(raw), 0o644)
		if _, err := LoadConfig(root); err == nil {
			t.Errorf("%s is taken", raw)
		}
	}
	if err := checkPattern(`routes/\{slug\}/`); err != nil || !matchAny([]string{`routes/\{slug\}/`}, "routes/{slug}/a.ts", true) {
		t.Errorf("an escaped brace: %v", err)
	}
}

// A bwrap that can't even start is no sandbox, not a crash.
func TestSandboxThatCannotStart(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/no/such/interpreter\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if runner, ok := detectRunner().(noRunner); !ok || runner.why == "" {
		t.Errorf("%#v", detectRunner())
	}
}

// A host's snapshot can't make a folder on the guest's machine a git repository with a config of its own.
func TestSnapshotMakesNoRepository(t *testing.T) {
	offlineDir(t)
	const id = "h-0123456789ab"
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	for name, text := range map[string]string{
		"manifest.json": `{"handoff":"` + id + `","project":"p"}`, "brief.md": "b", "files/a.txt": "a\n",
		"files/vendor/HEAD": "ref: refs/heads/main\n", "files/vendor/config": "[core]\n\tfsmonitor = touch /tmp/x\n", "files/vendor/objects/x": "", "files/vendor/refs/x": "",
	} {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg})
		tw.Write([]byte(text))
	}
	tw.Close()
	gz.Close()
	work, err := unpackOffline(archive.Bytes(), id, "6f2b8c1e-0000-4000-8000-0000000000c1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work.Dir, "vendor", "HEAD")); err == nil {
		t.Error("vendor is a repository now")
	}
	if _, err := os.Stat(filepath.Join(work.Dir, "a.txt")); err != nil {
		t.Error(err)
	}
}

// In a folder of repositories that isn't one itself, what they ignore stays out of the list all the same.
func TestIgnoredFilesInAFolderOfRepositories(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "api"), 0o755)
	for name, text := range map[string]string{"notes.txt": "n\n", "api/a.go": "a\n", "api/local.db": "db\n", "api/.gitignore": "*.db\n"} {
		os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	if out, err := exec.Command("git", "-C", filepath.Join(root, "api"), "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if files := newHost(t, root).files(); slices.Contains(files, "api/local.db") || !slices.Contains(files, "api/a.go") || !slices.Contains(files, "notes.txt") {
		t.Errorf("%v", files)
	}
}

// A command that ends well but leaves something running has ended well, and what it left is stopped.
func TestLeftoverProcess(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "bwrap")
	os.WriteFile(fake, []byte("#!/bin/sh\necho built\nsleep 20 &\necho $! > "+dir+"/pid\n"), 0o755)
	result, err := (&sandboxRunner{name: "bwrap", bin: fake}).Run(context.Background(), RunSpec{Argv: []string{"x"}, Source: dir, Root: dir, Timeout: time.Minute, MemoryMB: 512})
	if err != nil || result.Code != 0 || !strings.Contains(result.Output, "built") {
		t.Errorf("%+v, %v", result, err)
	}
	pid, _ := os.ReadFile(filepath.Join(dir, "pid"))
	time.Sleep(100 * time.Millisecond)
	var ended *exec.ExitError
	if err := exec.Command("kill", "-0", strings.TrimSpace(string(pid))).Run(); !errors.As(err, &ended) {
		t.Error("it still runs")
	}
}

// Checks run on an edit to a read-only file too.
func TestCheckOfAReadOnlyFile(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	os.Chmod(filepath.Join(root, "a.txt"), 0o444)
	h := newHost(t, root)
	h.runner = &fakeRunner{}
	h.guard.SetConfig(&Config{Roles: DefaultConfig().Roles, Commands: map[string]Command{"lint": {Argv: []string{"true"}}}, Checks: []string{"lint"}})
	if got := h.checkCopy(&Proposal{Path: "a.txt", content: []byte("b\n")}, []string{"lint"}); len(got) != 1 || !got[0].OK {
		t.Errorf("%+v", got)
	}
}
