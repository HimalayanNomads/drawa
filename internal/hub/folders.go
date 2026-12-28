package hub

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// maxDirs keeps one huge folder from making the picker unusable; typing the path still reaches the rest.
const maxDirs = 500

type listing struct {
	Path   string   `json:"path"`
	Parent string   `json:"parent"` // "" at the top
	Dirs   []string `json:"dirs"`
}

// resolveFolder is path as a workspace root: absolute (~ is your home), symlinks resolved as config.Root's are, a folder.
func resolveFolder(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch {
	case path == "" || path == "~":
		path = home
	case strings.HasPrefix(path, "~/"):
		path = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("give a full path, starting with / or ~")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", errors.New("no such folder: " + path)
	}
	if st, err := os.Stat(resolved); err != nil || !st.IsDir() {
		return "", errors.New("not a folder: " + path)
	}
	return resolved, nil
}

// listDirs is the folders inside path, hidden ones left out.
func listDirs(path string) (listing, error) {
	root, err := resolveFolder(path)
	if err != nil {
		return listing{}, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return listing{}, errors.New("can't read " + root)
	}
	out := listing{Path: root, Dirs: []string{}}
	if p := filepath.Dir(root); p != root {
		out.Parent = p
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || len(out.Dirs) == maxDirs {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			st, err := os.Stat(filepath.Join(root, e.Name()))
			isDir = err == nil && st.IsDir()
		}
		if isDir {
			out.Dirs = append(out.Dirs, e.Name())
		}
	}
	return out, nil
}
