// Package layout keeps each project's saved canvas on disk, ~/.drawa/canvas/<project>.json, so every browser and
// device that opens the project (a phone on --net included) gets the same canvas, it isn't capped by the ~5 MB of
// localStorage every project shares, and clearing a browser's data doesn't wipe it. The page owns the format: here
// it's an opaque JSON document, checked only for being JSON and for its size.
package layout

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"drawa/internal/config"
)

// Max is the largest layout kept (the page's layout holds its snippets, notes and drawings, never images).
const Max = 20 << 20

var (
	// ErrChanged: the copy on disk isn't the one the page last read or wrote (another browser or device saved since).
	ErrChanged = errors.New("the canvas was saved from somewhere else since this page read it")
	// ErrInvalid: not a JSON object, or bigger than Max.
	ErrInvalid = errors.New("not a canvas layout")
)

var mu sync.Mutex // one read-compare-write at a time

// Dir is where layouts are kept, ~/.drawa/canvas.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".drawa", "canvas"), nil
}

// path is this project's layout file: named by a hash of its folder, so the name says nothing of where it is and
// two folders with the same name don't share one.
func path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(config.Root))
	return filepath.Join(dir, hex.EncodeToString(sum[:8])+".json"), nil
}

// Rev names a layout's content: the page sends back the one it last read or wrote, and a save over any other is
// refused (ErrChanged). "" is no layout at all.
func Rev(text string) string {
	if text == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// Load is the project's layout as saved ("" when there is none yet) and its Rev.
func Load() (text, rev string, err error) {
	mu.Lock()
	defer mu.Unlock()
	text, err = read()
	return text, Rev(text), err
}

func read() (string, error) {
	p, err := path()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// Save writes text as the project's layout, unless the copy on disk isn't base (the Rev the page last read or
// wrote). Returns the new Rev. Written to a temporary file and renamed, so a crash mid-write leaves the old one.
func Save(text, base string) (string, error) {
	if len(text) > Max || !isObject(text) {
		return "", ErrInvalid
	}
	mu.Lock()
	defer mu.Unlock()
	have, err := read()
	if err != nil {
		return "", err
	}
	if Rev(have) != base {
		return "", ErrChanged
	}
	p, err := path()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".layout-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // gone already once renamed
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return "", fmt.Errorf("saving the canvas: %w", err)
	}
	return Rev(text), nil
}

// isObject: the page's layout is always one JSON object ({} when empty).
func isObject(text string) bool {
	var v map[string]json.RawMessage
	return json.Unmarshal([]byte(text), &v) == nil && v != nil
}
