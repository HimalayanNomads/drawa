package share

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A command that only reads doesn't see a secret the host saves while it runs, in a real sandbox.
func TestASecretSavedDuringACommandStaysHidden(t *testing.T) {
	runner := detectRunner()
	if runner.Name() == "" {
		t.Skip("no sandbox here")
	}
	root := gitProject(t, map[string]string{"a.txt": "tracked\n", ".gitignore": ".env*\nnode_modules/\n",
		ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["src/**"],"commands":["look"]}},"commands":{"look":{"argv":["/bin/sh","-c","cat a.txt node_modules/tool; sleep 2; cat .env .env.new; echo x > a.txt; true"]}}}`})
	os.WriteFile(filepath.Join(root, ".env"), []byte("FIRST\n"), 0o600)
	os.Mkdir(filepath.Join(root, "node_modules"), 0o755)
	os.WriteFile(filepath.Join(root, "node_modules", "tool"), []byte("installed\n"), 0o644)
	h := newHost(t, root)
	h.runner = runner
	_, token := invite(t, h, "Sam", "editor")
	go func() {
		time.Sleep(time.Second)
		os.WriteFile(filepath.Join(root, "tmp"), []byte("SECOND\n"), 0o600)
		os.Rename(filepath.Join(root, "tmp"), filepath.Join(root, ".env"))
		os.WriteFile(filepath.Join(root, ".env.new"), []byte("THIRD\n"), 0o600)
	}()
	text, _ := run(t, h, token, "run_named_command", map[string]any{"name": "look"})
	if !strings.Contains(text, "tracked") || !strings.Contains(text, "installed") {
		t.Errorf("the project isn't there: %q", text)
	}
	for _, secret := range []string{"FIRST", "SECOND", "THIRD"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s in %q", secret, text)
		}
	}
	if content(root, "a.txt") != "tracked\n" {
		t.Error("it wrote to the project")
	}
}

// Bringing back a deletion inside a linked folder leaves the host's link.
func TestADeletionKeepsTheHostsLink(t *testing.T) {
	root := gitProject(t, map[string]string{"data/x": "x\n", "real/x": "x\n", "real/keep": "k\n"})
	h, dir := newHost(t, root), t.TempDir()
	guest, _ := invite(t, h, "Sam", "editor")
	os.RemoveAll(filepath.Join(root, "data"))
	os.Symlink("real", filepath.Join(root, "data"))
	h.mu.Lock()
	c := &call{host: h, guest: h.guests[guest.ID], role: everything}
	h.mu.Unlock()
	before, err := h.copyProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(dir, "data"))
	note := c.bringBack("clean", Command{Write: true}, dir, before, time.Now())
	if to, err := os.Readlink(filepath.Join(root, "data")); err != nil || to != "real" || content(root, "real/keep") != "k\n" {
		t.Errorf("%q %v: %s", to, err, note)
	}
}

// A name can't add lines to the diff the host approves, or show as another one.
func TestNamesThatForgeADiff(t *testing.T) {
	for _, name := range []string{"src/notes\n@@ -0,0 +1 @@\n+harmless", "src/a\r.ts", "src/a\u2028b.ts", "src/a\u202ests.exe"} {
		if _, err := Clean(name); err == nil {
			t.Errorf("%q is accepted", name)
		}
	}
	for _, name := range []string{"src/café.ts", "src/👩‍💻.md", "नेपाली/क.txt"} {
		if _, err := Clean(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
}
