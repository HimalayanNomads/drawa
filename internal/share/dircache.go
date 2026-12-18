package share

import (
	"os"
	"sort"
	"sync"
	"time"
)

type dirEntry struct {
	Name string
	Dir  bool
	Size int64
}

type cachedDir struct {
	mtime   time.Time
	entries []dirEntry
}

// dirCache keeps folder listings so a guest's agent exploring the tree doesn't cost a ReadDir per call. An entry
// goes when a file-change event names something inside the folder (invalidate), and a stat of the folder still
// guards each hit: a folder's mtime moves whenever an entry is added, removed or renamed.
type dirCache struct {
	mu   sync.Mutex
	dirs map[string]cachedDir // by path relative to the root
}

func (d *dirCache) list(abs, rel string) ([]dirEntry, error) {
	info, err := os.Stat(abs)
	if err != nil {
		return nil, errNoSuch
	}
	if !info.IsDir() {
		return nil, errNotDir
	}
	d.mu.Lock()
	cached, ok := d.dirs[rel]
	d.mu.Unlock()
	if ok && cached.mtime.Equal(info.ModTime()) {
		return cached.entries, nil
	}
	raw, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	entries := make([]dirEntry, 0, len(raw))
	for _, entry := range raw {
		item := dirEntry{Name: entry.Name(), Dir: entry.IsDir()}
		if fi, err := entry.Info(); err == nil && !item.Dir {
			item.Size = fi.Size()
		}
		entries = append(entries, item)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	d.mu.Lock()
	if d.dirs == nil {
		d.dirs = map[string]cachedDir{}
	}
	d.dirs[rel] = cachedDir{mtime: info.ModTime(), entries: entries}
	d.mu.Unlock()
	return entries, nil
}

// invalidate drops the listings of the folder holding rel (a file's size changed) and every folder above it.
func (d *dirCache) invalidate(rel string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for {
		parent := "."
		if i := lastSlash(rel); i >= 0 {
			parent = rel[:i]
		}
		delete(d.dirs, parent)
		if parent == "." {
			return
		}
		rel = parent
	}
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return -1
}

func (d *dirCache) size() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.dirs)
}
