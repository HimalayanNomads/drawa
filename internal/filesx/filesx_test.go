package filesx

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"drawa/internal/config"
)

func useRoot(t *testing.T) string {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	old := config.Root
	t.Cleanup(func() { config.Root = old })
	config.Root = root
	return root
}

func TestTreeCapsBigFolders(t *testing.T) {
	root := useRoot(t)
	for i := 0; i < maxTree+5; i++ {
		os.WriteFile(filepath.Join(root, fmt.Sprintf("f%05d", i)), nil, 0o600)
	}
	items, err := Tree("")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != maxTree+1 || items[maxTree].More != 5 || items[maxTree].Name != "" {
		t.Errorf("got %d items, last %+v; want %d + a {More: 5} marker", len(items), items[len(items)-1], maxTree)
	}
}
