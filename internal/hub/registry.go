// Package hub is the one drawa you talk to when several folders are open: it keeps the list of workspaces, runs one
// ordinary drawa server (a child) per folder on loopback, and forwards /w/<id>/api/ to it.
package hub

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Workspace struct {
	ID       string            `json:"id"`
	Root     string            `json:"root"`
	Open     bool              `json:"open"`
	LastUsed time.Time         `json:"lastUsed"`
	Env      map[string]string `json:"env,omitempty"`
	Child    ChildState        `json:"child"`
}

// ChildState is what the child is doing now; it means nothing after a hub restart.
type ChildState struct {
	PID    int    `json:"pid,omitempty"`
	Port   int    `json:"port,omitempty"`
	Status string `json:"status"` // stopped, starting, running, crashed
}

type registry struct {
	Version    int          `json:"version"`
	LastActive string       `json:"lastActive"`
	Workspaces []*Workspace `json:"workspaces"`
}

// savedEnv is all of a workspace's environment that reaches disk: the rest can hold secrets.
var savedEnv = []string{"CLAUDE_CONFIG_DIR", "DRAWA_MAX_LIVE"}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// idFor names a folder the same way every time, so its URL (and with it, its tab lock) stays put.
func idFor(root string) string {
	name := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(filepath.Base(root)), "-"), "-")
	if name == "" {
		name = "root"
	}
	return fmt.Sprintf("%s-%x", name[:min(len(name), 40)], sha256.Sum256([]byte(root)))[:min(len(name), 40)+7]
}

func dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".drawa"), nil
}

// loadRegistry reads path. A missing file is an empty list; one that doesn't parse is an error, and the caller must
// then not write over it (people may edit it by hand).
func loadRegistry(path string) (registry, error) {
	reg := registry{Version: 1}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return reg, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &reg)
	}
	if err != nil {
		return registry{Version: 1}, err
	}
	kept := reg.Workspaces[:0]
	for _, w := range reg.Workspaces {
		if w != nil && filepath.IsAbs(w.Root) {
			w.ID = idFor(w.Root) // a hand-edited id can't name a path the routes don't expect
			w.Child = ChildState{Status: "stopped"}
			kept = append(kept, w)
		}
	}
	reg.Workspaces = kept
	return reg, nil
}

// writeJSON replaces path with v, atomically and readable only by you.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
