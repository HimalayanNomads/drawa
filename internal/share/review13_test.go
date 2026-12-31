package share

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Joining the same host again: what an agent hadn't been told yet is still told, once.
func TestRejoiningKeepsUnreadNews(t *testing.T) {
	join := func() *Link {
		link, err := Join(JoinInfo{Project: "p", Role: "editor", Host: strings.Repeat("ab", 8), Token: strings.Repeat("cd", 32)}, NewFeed(nil))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(link.Leave)
		return link
	}
	old, fresh := join(), join()
	old.mu.Lock()
	old.cards["card"], old.proposed["p-1"] = true, "card"
	old.mu.Unlock()
	old.Event(Event{Seq: 1, Type: "proposal", Proposal: "p-1", Path: "a.go", State: StateRejected})
	fresh.Carry(old)
	if text := fresh.withNotices("card", "ok"); !strings.Contains(text, "p-1 for a.go is rejected") {
		t.Errorf("%q", text)
	}
	if text := fresh.withNotices("card", "ok"); text != "ok" {
		t.Errorf("told again: %q", text)
	}
}

// The reviewer judges the file an edit writes, not only the link it goes through.
func TestTheReviewerSeesWhereALinkLeads(t *testing.T) {
	root := gitProject(t, map[string]string{"scripts/deploy.sh": "a\n"})
	os.Mkdir(filepath.Join(root, "docs"), 0o755)
	os.Symlink("../scripts/deploy.sh", filepath.Join(root, "docs", "setup.txt"))
	h := newHost(t, root)
	asked := make(chan string, 1)
	h.review = func(_, _, text string) (bool, string) {
		asked <- text
		return true, `{"verdict":"ask","reason":"x"}`
	}
	sam, token := invite(t, h, "Sam", "editor")
	h.SetApproval(sam.ID, ApproveAuto, "")
	propose(t, h, token, map[string]any{"path": "docs/setup.txt", "baseHash": sha("a\n"), "diff": "@@ -1 +1 @@\n-a\n+b\n"})
	select {
	case text := <-asked:
		if !strings.Contains(text, "scripts/deploy.sh") {
			t.Error(text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never reviewed")
	}
}
