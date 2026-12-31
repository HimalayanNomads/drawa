package share

import (
	"strings"
	"testing"
)

// Node looks at every folder above a script: on a Mac those may be looked at, but not listed or read.
func TestProfileLetsParentFoldersBeLookedAt(t *testing.T) {
	profile := SandboxProfile(RunSpec{Root: "/Users/sam/app", Source: "/private/var/folders/x/T/copy", Argv: []string{"npm"}, ReadOnly: []string{"/Users/sam/.nvm/v22"}, Deps: []string{"web/node_modules"}}, "/Users/sam", "/private/var/folders/x/T/run")
	_, metadata, ok := strings.Cut(profile, "(allow file-read-metadata")
	if !ok {
		t.Fatal(profile)
	}
	metadata, _, _ = strings.Cut(metadata, "\n")
	for _, dir := range []string{"/Users", "/Users/sam", "/Users/sam/.nvm", "/Users/sam/app", "/Users/sam/app/web", "/private/var/folders", "/private/var/folders/x/T"} {
		if !strings.Contains(metadata, `(literal "`+dir+`")`) {
			t.Errorf("not %s: %s", dir, metadata)
		}
	}
	if strings.Contains(metadata, "subpath") {
		t.Error("more than the folders themselves")
	}
}
