package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Any file with a dot in front of its name (or its folder's) waits for the host when a guest proposes it, listed or not.
func TestDotFilesWaitForTheHost(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n"})
	h := newHost(t, root)
	sam, token := invite(t, h, "Sam", "editor")
	h.SetApproval(sam.ID, ApproveAll, "")
	for _, rel := range []string{".mvn/wrapper/maven-wrapper.properties", "sub/.some-new-tool/run", ".unheard-of.yml", "netlify.toml", "vercel.json"} {
		propose(t, h, token, map[string]any{"path": rel, "diff": "@@ -0,0 +1 @@\n+x\n"})
		waitPending(t, h, 1)
		if id := h.Pending()[0].ID; h.Pending()[0].Path != rel || !h.Pending()[0].Steers {
			t.Errorf("%+v", h.Pending()[0])
		} else {
			h.Decide(id, false)
		}
	}
	propose(t, h, token, map[string]any{"path": "src/a.b.txt", "diff": "@@ -0,0 +1 @@\n+x\n"})
	for tries := 0; tries < 200 && content(root, "src/a.b.txt") == ""; tries++ {
		time.Sleep(10 * time.Millisecond)
	}
	if content(root, "src/a.b.txt") != "x\n" {
		t.Error("an ordinary file waits too")
	}
	if !h.guard.Denied("x.code-workspace", true) || h.guard.Denied("x.code-workspace", false) {
		t.Error("an editor workspace can be proposed")
	}
	for _, rel := range []string{"terraform.tfstate", "infra/terraform.tfstate.backup", "prod.tfvars", ".kube/config", ".docker/config.json"} {
		if !h.guard.Denied(rel, false) {
			t.Errorf("%s can be read", rel)
		}
	}
}

// What the host's folder has and the offline copy doesn't is named: links, and settings that would run code.
func TestOfflineCopyNamesWhatItLeavesOut(t *testing.T) {
	root := gitProject(t, map[string]string{"config/prod.yml": "a\n", ".gitattributes": "* text\n", ".vscode/tasks.json": "{}\n"})
	os.Symlink("prod.yml", filepath.Join(root, "config", "current"))
	_, _, work := offlineWork(t, root)
	for _, rel := range []string{"config/current", ".gitattributes", ".vscode/tasks.json"} {
		if !strings.Contains(" "+strings.Join(work.Skipped, " ")+" ", " "+rel+" ") {
			t.Errorf("%s left out without a word: %q", rel, work.Skipped)
		}
	}
}

// The host hears that the copy arrived even when the guest's page reloaded meanwhile, which ends its request.
func TestTheHostHearsOfACopyAfterAReload(t *testing.T) {
	h, link, work := offlineWork(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	h.mu.Lock()
	h.taken = false
	h.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	link.TakeOffline(ctx, work.ID, work.Card)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.taken {
		t.Error("the host still waits for the guest to fetch it")
	}
}
