package layout

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"drawa/internal/config"
)

func setup(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := config.Root
	config.Root = filepath.Join(home, "project")
	t.Cleanup(func() { config.Root = old })
	return home
}

func TestSaveAndLoad(t *testing.T) {
	setup(t)
	text, rev, err := Load()
	if err != nil || text != "" || rev != "" {
		t.Fatalf("no layout yet: got %q %q %v", text, rev, err)
	}
	rev, err = Save(`{"view":{"x":1}}`, "")
	if err != nil || rev == "" {
		t.Fatalf("first save: %q %v", rev, err)
	}
	text, got, err := Load()
	if err != nil || text != `{"view":{"x":1}}` || got != rev {
		t.Fatalf("load after save: %q %q %v", text, got, err)
	}
	if rev, err = Save(`{"view":{"x":2}}`, rev); err != nil {
		t.Fatalf("save over the copy it read: %v", err)
	}
	if _, got, _ := Load(); got != rev {
		t.Fatalf("rev after second save: %q, want %q", got, rev)
	}
}

func TestStaleSaveRefused(t *testing.T) {
	setup(t)
	first, _ := Save(`{"a":1}`, "")
	if _, err := Save(`{"a":2}`, first); err != nil {
		t.Fatal(err)
	}
	// a second device still holding the first copy
	if _, err := Save(`{"a":3}`, first); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale save: %v, want ErrChanged", err)
	}
	// and one that never read the file can't create it over an existing one
	if _, err := Save(`{"a":4}`, ""); !errors.Is(err, ErrChanged) {
		t.Fatalf("save with no rev over a layout: %v, want ErrChanged", err)
	}
	if text, _, _ := Load(); text != `{"a":2}` {
		t.Fatalf("kept %q", text)
	}
}

func TestInvalidRefused(t *testing.T) {
	setup(t)
	for _, text := range []string{"", "null", "[]", `"x"`, "{", `{"a":` + strings.Repeat("1", Max) + "}"} {
		if _, err := Save(text, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("Save(%.20q): %v, want ErrInvalid", text, err)
		}
	}
}

func TestProjectsKeptApart(t *testing.T) {
	home := setup(t)
	Save(`{"p":1}`, "")
	config.Root = filepath.Join(home, "other")
	if text, _, _ := Load(); text != "" {
		t.Fatalf("another project read %q", text)
	}
	Save(`{"p":2}`, "")
	files, _ := os.ReadDir(filepath.Join(home, ".drawa", "canvas"))
	if len(files) != 2 {
		t.Fatalf("want one file per project, got %d", len(files))
	}
}
