package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInside(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	os.MkdirAll(filepath.Join(base, "root2"), 0o755)
	os.Symlink("/etc", filepath.Join(root, "lnk"))
	os.Symlink(filepath.Join(root, "sub"), filepath.Join(root, "in"))
	os.Symlink(filepath.Join(base, "root2"), filepath.Join(root, "sib"))

	old := Root
	t.Cleanup(func() { Root = old })
	cases := []struct {
		root, rel string
		ok        bool
	}{
		{root, "sub/new.txt", true},
		{root, "", true},
		{root, "in/new.txt", true},
		{root, filepath.Join(root, "sub"), true}, // absolute, but inside
		{root, "..", false},
		{root, "sub/../../x", false},
		{root, "/etc/passwd", false},
		{root, "lnk", false},
		{root, "lnk/passwd", false},
		{root, "lnk/nonexistent/deeper", false},
		{root, "../root2/x", false}, // /root vs /root2 prefix
		{root, "sib/x", false},
		{"/", "etc/passwd", true},
		{"/", "/tmp", true},
	}
	for _, c := range cases {
		Root = c.root
		_, err := Inside(c.rel)
		if (err == nil) != c.ok {
			t.Errorf("Inside(%q) with Root %q: err=%v, want ok=%v", c.rel, c.root, err, c.ok)
		}
	}
}

func TestOpenedCatchesSwappedLink(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	old := Root
	t.Cleanup(func() { Root = old })
	Root = filepath.Join(base, "root")
	os.MkdirAll(Root, 0o755)
	os.WriteFile(filepath.Join(base, "secret"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(Root, "ok"), []byte("x"), 0o600)
	p, err := Inside("f")
	if err != nil {
		t.Fatal(err)
	}
	os.Symlink(filepath.Join(base, "secret"), p) // swapped in after Inside approved the path
	f, _ := os.Open(p)
	defer f.Close()
	if Opened(f, p) == nil {
		t.Error("Opened accepted a file outside Root")
	}
	g, _ := os.Open(filepath.Join(Root, "ok"))
	defer g.Close()
	if err := Opened(g, filepath.Join(Root, "ok")); err != nil {
		t.Errorf("Opened refused a file inside Root: %v", err)
	}
}

func TestNetTokenSurvivesRestart(t *testing.T) {
	oldNet := Net
	t.Cleanup(func() { Net = oldNet; os.Unsetenv(NetTokenEnv) })
	Net = true
	os.Unsetenv(NetTokenEnv)
	a := netToken()
	if len(a) < 22 || os.Getenv(NetTokenEnv) != a {
		t.Fatalf("token %q not long enough or not kept in the environment", a)
	}
	if b := netToken(); b != a {
		t.Errorf("re-exec'd process got a new token %q, want %q", b, a)
	}
}

func TestInCache(t *testing.T) {
	base := "/c/drawa/repos"
	cases := map[string]bool{
		"/c/drawa/repos/github.com/o/r":     true,
		"/c/drawa/repos/github.com/o/r/sub": true, // a subfolder of a clone counts too
		"/c/drawa/repos":                    false,
		"/c/drawa/repos2/github.com/o/r":    false,
		"/home/me/project":                  false,
	}
	for p, want := range cases {
		if got := inCache(p, base); got != want {
			t.Errorf("inCache(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestTrustFor(t *testing.T) {
	cases := []struct {
		v, root   string
		trust, ok bool
	}{
		{"1:/r", "/r", true, true},
		{"0:/r", "/r", false, true},
		{"1:/r", "/other", true, false},
		{"1:/a:b", "/a:b", true, true}, // the root may hold colons
		{"", "/r", false, false},
	}
	for _, c := range cases {
		if trust, ok := TrustFor(c.v, c.root); trust != c.trust || ok != c.ok {
			t.Errorf("TrustFor(%q, %q) = %v, %v; want %v, %v", c.v, c.root, trust, ok, c.trust, c.ok)
		}
	}
}

// A worktree's paths are checked against its own folder: a link in it pointing out is refused.
func TestWithinLink(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	wt := filepath.Join(base, "wt")
	os.MkdirAll(filepath.Join(base, "out"), 0o755)
	os.MkdirAll(wt, 0o755)
	os.Symlink(filepath.Join(base, "out"), filepath.Join(wt, "lnk"))
	for _, rel := range []string{"lnk", "lnk/x", "lnk/../../out"} {
		if _, err := Within(wt, rel); err == nil {
			t.Fatalf("Within(%q) allowed", rel)
		}
	}
	if _, err := Within(wt, "a/b"); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseBuildIgnoresCheckoutInCurrentFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "drawa", "web", "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	root := repoRoot("drawa/internal/config/config.go")
	if _, err := os.Stat(filepath.Join(root, "web", "dist")); err == nil {
		t.Errorf("release build uses the checkout in the current folder: %s", root)
	}
	if source := filepath.Join(dir, "drawa"); repoRoot(filepath.Join(source, "internal", "config", "config.go")) != source {
		t.Error("source build doesn't find its own checkout")
	}
}
