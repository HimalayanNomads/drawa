package share

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What's kept as sent is what the diff carried, whatever the guest's agent writes before it goes.
func TestKeptAsSentIsWhatWent(t *testing.T) {
	root := gitProject(t, map[string]string{"a.go": "one\n"})
	_, link, work := offlineWork(t, root)
	file := filepath.Join(work.Dir, "a.go")
	os.WriteFile(file, []byte("two\n"), 0o644)
	for round, next := range []string{"three\n", "four\n"} { // the first diff is from the snapshot, the second from what went
		going := content(work.Dir, "a.go")
		changes, err := link.sinceSent(context.Background(), work)
		if err != nil || len(changes) != 1 {
			t.Fatalf("%+v %v", changes, err)
		}
		os.WriteFile(file, []byte(next), 0o644) // the agent goes on
		if err := work.keepSent(changes); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(root, "a.go"), []byte(going), 0o644) // the host took what the diff said
		work, _ = readOffline(work.ID)
		changes, err = link.sinceSent(context.Background(), work)
		if err != nil || len(changes) != 1 || changes[0].BaseHash != sha(going) {
			t.Fatalf("round %d: %+v %v", round, changes, err)
		}
	}
}

// Installed packages run on the host's next npm command: an edit to one always waits for them.
func TestInstalledPackagesWaitForTheHost(t *testing.T) {
	g := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"})).guard
	for _, rel := range []string{"node_modules/eslint/lib/api.js", "web/Node_Modules/x/i.js", "lib/python3/site-packages/x.py"} {
		if !g.asks(rel, rel) {
			t.Errorf("%s doesn't wait", rel)
		}
	}
}

// What share.json denies in node_modules is hidden from commands too, also where pnpm's links lead, in a real sandbox.
func TestDeniedPackagesStayHiddenFromCommands(t *testing.T) {
	runner := detectRunner()
	if runner.Name() == "" {
		t.Skip("no sandbox here")
	}
	root := gitProject(t, map[string]string{"a.txt": "a\n", ".gitignore": "node_modules/\n", ConfigFile: `{"deny":["node_modules/@corp/","*.secret"],
		"roles":{"editor":{"read":["**"],"write":["**"]}},"commands":{"look":{"argv":["/bin/sh","-c","find -L node_modules -type f | xargs cat; true"]}}}`})
	for rel, text := range map[string]string{"node_modules/open/i.js": "OPEN", "node_modules/@corp/plain/i.js": "PLAIN", "node_modules/.pnpm/linked@1/i.js": "LINKED", "node_modules/open/x.secret": "FILE"} {
		os.MkdirAll(filepath.Join(root, filepath.Dir(rel)), 0o755)
		os.WriteFile(filepath.Join(root, rel), []byte(text+"\n"), 0o644)
	}
	os.Symlink("../.pnpm/linked@1", filepath.Join(root, "node_modules/@corp/linked"))
	os.Symlink(".pnpm/linked@1", filepath.Join(root, "node_modules/bare.secret"))
	h := newHost(t, root)
	h.runner = runner
	_, token := invite(t, h, "Sam", "editor")
	text, _ := run(t, h, token, "run_named_command", map[string]any{"name": "look"})
	if !strings.Contains(text, "OPEN") {
		t.Errorf("nothing installed is there: %q", text)
	}
	for _, secret := range []string{"PLAIN", "LINKED", "FILE"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s in %q", secret, text)
		}
	}
	results := h.checkCopy(&Proposal{Path: "b.txt", content: []byte("b\n")}, []byte("b\n"), []string{"look"})
	if len(results) != 1 || !strings.Contains(results[0].Output, "OPEN") || strings.Contains(results[0].Output, "PLAIN") {
		t.Errorf("%+v", results)
	}
	profile := SandboxProfile(RunSpec{Root: "/p", Source: "/copy", Hide: []string{"node_modules/@corp/"}, Argv: []string{"x"}}, "/home", "/tmp/x")
	if !strings.Contains(profile, `(subpath "/p/node_modules/@corp")`) {
		t.Error("macOS reads it where the project is")
	}
}
