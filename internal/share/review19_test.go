package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What a formatter that may write does to its copy isn't what the next check looks at.
func TestEachCheckSeesTheProposedEdit(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original, ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["src/**"]}},
		"commands":{"format":{"argv":["format"],"write":true},"lint":{"argv":["lint"]}},"checks":["format","lint"]}`})
	h := newHost(t, root)
	runner := &scriptRunner{script: `grep -q tidy src/a.go && echo passed on a fixed copy; echo tidy > src/a.go`}
	h.runner = runner
	_, token := invite(t, h, "Sam", "editor")
	propose(t, h, token, map[string]any{"path": "src/a.go", "diff": diffReturn("1", "2"), "baseHash": sha(original)})
	p := waitPending(t, h, 1)[0]
	for i := 0; i < 200 && p.State == StateChecking; i++ {
		time.Sleep(20 * time.Millisecond)
		p = h.Pending()[0]
	}
	if len(p.Checks) != 2 || !p.Checks[1].OK || strings.Contains(p.Checks[1].Output, "fixed copy") {
		t.Errorf("%+v", p.Checks)
	}
	h.Decide(p.ID, false)
}

// Drawa exits right after Stop: the copies of what was running are gone by then.
func TestStopRemovesTheCopies(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	root := gitProject(t, map[string]string{"src/a.go": original,
		ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["src/**"]}},"commands":{"build":{"argv":["build"]}}}`})
	h := newHost(t, root)
	h.runner = &slowStopRunner{started: make(chan struct{})}
	_, token := invite(t, h, "Sam", "editor")
	go h.Call(context.Background(), token, "run_named_command", map[string]any{"name": "build"}, func(Chunk) error { return nil })
	<-h.runner.(*slowStopRunner).started
	if left, _ := filepath.Glob(filepath.Join(temp, "drawa-*")); len(left) == 0 {
		t.Fatal("no copy to remove")
	}
	h.Stop()
	if left, _ := filepath.Glob(filepath.Join(temp, "drawa-*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// slowStopRunner takes a moment to end once it's told to, as a real process does.
type slowStopRunner struct{ started chan struct{} }

func (*slowStopRunner) Name() string { return "slow" }
func (r *slowStopRunner) Run(ctx context.Context, _ RunSpec) (RunResult, error) {
	close(r.started)
	<-ctx.Done()
	time.Sleep(200 * time.Millisecond)
	return RunResult{}, ctx.Err()
}

// A new file gets the mode the host's umask leaves, an existing one keeps its own.
func TestNewFilesKeepToTheUmask(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o077))
	h, root, token := writeHost(t, map[string]string{"old.txt": "x\n"}, &scriptRunner{script: `echo y > old.txt; echo '#!/bin/sh' > tool; chmod 755 tool; echo z > new.txt`})
	os.Chmod(filepath.Join(root, "old.txt"), 0o644)
	text := build(t, h, token)
	for name, want := range map[string]os.FileMode{"old.txt": 0o644, "tool": 0o700, "new.txt": 0o600} {
		if info, err := os.Stat(filepath.Join(root, name)); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v (%s)", name, info, err, want, text)
		}
	}
}
