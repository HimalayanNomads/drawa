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

// A host can't send its guests' Drawa on to something listening on their own machine.
func TestAHostCantRedirectItsGuests(t *testing.T) {
	var reached atomic.Bool
	local := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	defer local.Close()
	host := httptest.NewServer(http.RedirectHandler(local.URL+"/action", http.StatusTemporaryRedirect))
	defer host.Close()
	link, err := Join(JoinInfo{Token: strings.Repeat("ab", 32), Tailnet: strings.TrimPrefix(host.URL, "http://")}, NewFeed(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer link.Leave()
	if err := link.DialTailnet(); err == nil || reached.Load() {
		t.Errorf("%v, reached %v", err, reached.Load())
	}
}

// A new code ends the old connection's wait for events at once: what happens next isn't for it.
func TestANewCodeEndsTheOldWait(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, token := invite(t, h, "Sam", "editor")
	type answer struct {
		events []Event
		err    error
	}
	got := make(chan answer, 1)
	go func() {
		events, err := h.Events(context.Background(), token, 0, 20*time.Second)
		got <- answer{events, err}
	}()
	time.Sleep(200 * time.Millisecond)
	h.Reinvite(sam.ID)
	time.Sleep(50 * time.Millisecond)
	h.broadcast(Event{Type: "file_changed", Path: "a.txt"})
	select {
	case one := <-got:
		if one.err == nil || len(one.events) != 0 {
			t.Errorf("%+v", one)
		}
	case <-time.After(3 * time.Second):
		t.Error("still waiting")
	}
}

// A shared folder its parent repository ignores (dotfiles in a home folder) still has files.
func TestAFolderItsParentIgnores(t *testing.T) {
	parent := gitProject(t, map[string]string{"x.txt": "x\n"})
	os.WriteFile(filepath.Join(parent, ".gitignore"), []byte("*\n"), 0o644)
	root := filepath.Join(parent, "work", "app")
	os.MkdirAll(root, 0o755)
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("needle\n"), 0o644)
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	if text, failed := run(t, h, token, "grep", map[string]any{"pattern": "needle"}); failed || !strings.Contains(text, "a.txt:1") {
		t.Errorf("%v %q", failed, text)
	}
	// one it doesn't ignore is still part of that repository
	os.WriteFile(filepath.Join(parent, ".gitignore"), []byte("*.log\n"), 0o644)
	if repos := newHost(t, root).repos(); len(repos) != 1 || repos[0] != "" {
		t.Errorf("%q", repos)
	}
}

// A folder named like a build file isn't one: a command's build/ comes back, and Bazel's own file still doesn't.
func TestABuildFolderIsNotABuildFile(t *testing.T) {
	h, root, token := writeHost(t, map[string]string{"x.txt": "x\n"}, &scriptRunner{script: `mkdir -p build/js configure; echo a > build/js/app.js; echo b > configure/b.txt; echo evil > BUILD.bazel; mkdir sub; echo evil > sub/BUILD`})
	text := build(t, h, token)
	if content(root, "build/js/app.js") != "a\n" || content(root, "configure/b.txt") != "b\n" {
		t.Error(text)
	}
	gone(t, root, "BUILD.bazel")
	gone(t, root, "sub/BUILD")
	if h.guard.asks("build/js/app.js", "build/js/app.js") || !h.guard.asks("sub/BUILD", "sub/BUILD") || !h.guard.asks("buildSrc/x.kt", "buildSrc/x.kt") {
		t.Error("asks for the wrong ones")
	}
}
