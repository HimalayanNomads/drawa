package share

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Files a tool runs by itself wait for the host under every setting.
func TestMoreBuildFilesAlwaysAsk(t *testing.T) {
	for _, rel := range []string{"binding.gyp", "native/common.gypi", "pytest.ini", ".mocharc.json", "web/.mocharc.yml", ".lintstagedrc", ".lintstagedrc.yaml", ".eslintrc.json", ".babelrc",
		".prettierrc", "jest.config.json", "SConstruct", "wscript", "configure", "build.zig", "project/plugins.sbt", "default.nix", "BUILD", ".config/nextest.toml"} {
		if !matchAny(BuiltinAlwaysAsk, rel, true) {
			t.Errorf("%s doesn't", rel)
		}
	}
	for _, rel := range []string{"src/arc.js", "src/main.go", "docs/build.md", "config/app.json"} {
		if matchAny(BuiltinAlwaysAsk, rel, true) {
			t.Errorf("%s does", rel)
		}
	}
}

// Two hellos with one invite code: whoever is told they're in has a token that works.
func TestTwoHellosWithOneCode(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	for i := 0; i < 300; i++ {
		guest, code, err := h.Invite("Sam", "editor")
		if err != nil {
			t.Fatal(err)
		}
		start, tokens := make(chan struct{}), make([]string, 32)
		var all sync.WaitGroup
		for n := range tokens {
			all.Add(1)
			go func() {
				defer all.Done()
				<-start
				_, tokens[n], _ = h.Connected(code, "webrtc")
			}()
		}
		close(start)
		all.Wait()
		in := 0
		for _, token := range tokens {
			if token == "" {
				continue
			}
			in++
			if _, err := h.lookup(token, false); err != nil {
				t.Fatalf("try %d: told it's in, but its token is refused", i)
			}
		}
		if in != 1 {
			t.Fatalf("%d got in", in)
		}
		h.Kick(guest.ID)
	}
}

// The host switches a guest away from Auto while an edit queues for its review: it doesn't look like one is coming.
func TestAQueuedReviewThatWontRun(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, token := invite(t, h, "Sam", "editor")
	h.review = func(string, string, string) (bool, string) { return true, `{"verdict":"approve","reason":"x"}` }
	for range cap(h.reviews) {
		h.reviews <- struct{}{}
	}
	h.SetApproval(sam.ID, ApproveAuto, "")
	propose(t, h, token, map[string]any{"path": "n.txt", "diff": "@@ -0,0 +1 @@\n+x\n"})
	p := waitPending(t, h, 1)[0]
	if p.Review != ReviewRunning {
		t.Fatalf("%+v", p)
	}
	h.SetApproval(sam.ID, ApproveAsk, "")
	for range cap(h.reviews) {
		<-h.reviews
	}
	for range 100 {
		if h.Pending()[0].Review == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("%+v", h.Pending()[0])
}

// A branch switch leaves a clean tree clean, and still changes files: guests hear which.
func TestABranchSwitchIsAnnounced(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n", "gone.txt": "g\n", "same.txt": "s\n", ".env": "K=1\n"})
	hostGit(t, root, "checkout", "-q", "-b", "other")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("b\n"), 0o644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("K=2\n"), 0o644)
	os.Remove(filepath.Join(root, "gone.txt"))
	hostGit(t, root, "add", "-A", "-f")
	hostGit(t, root, "commit", "-qm", "x")
	hostGit(t, root, "checkout", "-q", "-")
	h := newHost(t, root)
	sam, _ := invite(t, h, "Sam", "editor")
	h.scan()
	hostGit(t, root, "checkout", "-q", "other")
	h.scan()
	h.mu.Lock()
	defer h.mu.Unlock()
	told := map[string]string{}
	for _, event := range h.guests[sam.ID].events {
		if event.Type == "file_changed" {
			told[event.Path] = event.Hash
		}
	}
	if hash, ok := told["gone.txt"]; len(told) != 2 || told["a.txt"] != sha("b\n") || !ok || hash != "" {
		t.Errorf("%v", told)
	}
}

// Work that comes back before an earlier return is dealt with doesn't replace it.
func TestTwoReturnsWait(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	var ids []string
	for _, name := range []string{"Sam", "Kim"} {
		guest, token := invite(t, h, name, "editor")
		id, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task"})
		if err != nil {
			t.Fatal(err)
		}
		h.Handback()
		if text, failed := run(t, h, token, "handback_context", map[string]any{"id": id, "brief": "# From " + name}); failed {
			t.Fatal(text)
		}
		ids = append(ids, id)
	}
	list := h.State()["returned"].([]map[string]any)
	if len(list) != 2 || list[0]["markdown"] != "# From Sam" || list[1]["markdown"] != "# From Kim" {
		t.Fatalf("%v", list)
	}
	h.HandledReturn(ids[0])
	if left := h.State()["returned"].([]map[string]any); len(left) != 1 || left[0]["id"] != ids[1] || list[0]["id"] != ids[0] {
		t.Errorf("%v", left)
	}
}
