package share

import "testing"

// Every config a git hook manager reads is refused, whatever its extension.
func TestHookManagersCantBeConfigured(t *testing.T) {
	g := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"})).guard
	for _, rel := range []string{"lefthook.yml", "lefthook.json", "lefthook-local.yaml", "lefthook-local.toml", ".lefthook-local.jsonc", "simple-git-hooks.cjs", "captainhook.json", ".overcommit.yml"} {
		if _, _, err := g.Path(everything, rel, true); err == nil {
			t.Errorf("%s can be written", rel)
		}
	}
	if !g.asks("Taskfile.dist.yml", "Taskfile.dist.yml") {
		t.Error("Taskfile.dist.yml doesn't wait for the host")
	}
}
