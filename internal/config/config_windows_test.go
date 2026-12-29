package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInsideWindows(t *testing.T) {
	saved := Root
	t.Cleanup(func() { Root = saved })
	Root, _ = filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(Root, "a.txt"), nil, 0o600)
	for path, ok := range map[string]bool{
		"a.txt":                           true,
		"A.TXT":                           true,
		filepath.ToSlash(Root) + "/a.txt": true,
		strings.ToUpper(Root) + `\a.txt`:  true,
		"new.txt":                         true,
		`..\x`:                            false,
		`\\server\share\x`:                false,
		"//server/share/x":                false,
		`\\?\C:\Windows\win.ini`:          false,
		"a.txt:hidden":                    false,
		`.git::$INDEX_ALLOCATION\config`:  false,
		`\Windows\win.ini`:                false,
		"/etc/passwd":                     false,
		"NUL":                             false,
		"C:a.txt":                         false,
		`C:\Windows\win.ini`:              false,
	} {
		if got, err := Inside(path); (err == nil) != ok {
			t.Errorf("Inside(%q) = %q, %v; want allowed: %v", path, got, err, ok)
		}
	}
	if !SamePath(`\\?\`+Root, strings.ToLower(filepath.ToSlash(Root))) || SamePath(Root, Root+"2") {
		t.Error("SamePath")
	}
}
