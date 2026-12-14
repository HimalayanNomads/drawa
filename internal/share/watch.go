package share

import (
	"os"
	"path/filepath"
	"time"
)

// watchState is the changed files' stamps at the Host's last scan.
type watchState struct {
	snapshot  map[string]fileStamp
	announced map[string]string // path: the hash guests were last told, so one write isn't announced twice
}

type fileStamp struct {
	size  int64
	mtime time.Time
}

const watchEvery = 2 * time.Second

func init() {
	onNewHost = append(onNewHost, func(h *Host) { go h.watch() })
}

// watch tells guests about files that change on the host by any hand (the host's own agent, an editor, a build):
// every watchEvery while someone is connected, it stats the files git reports changed and compares them with the
// last look. Approved edits are announced at once by approve() too.
// ponytail: only files git sees as changed are watched (a commit that reverts one is caught when it leaves the list);
// an OS file-watch API would also cover a folder that isn't a repo.
func (h *Host) watch() {
	ticker := time.NewTicker(watchEvery)
	defer ticker.Stop()
	for {
		select {
		case <-h.stopped:
			return
		case <-ticker.C:
		}
		h.mu.Lock()
		anyone := len(h.guests) > 0
		h.mu.Unlock()
		if anyone {
			h.scan()
		}
	}
}

// scan compares the changed files' stamps with the last scan and announces the differences.
func (h *Host) scan() {
	entries, err := h.status()
	if err != nil {
		return
	}
	now := map[string]fileStamp{}
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(h.Root(), filepath.FromSlash(entry.path))); err == nil && info.Mode().IsRegular() {
			now[entry.path] = fileStamp{info.Size(), info.ModTime()}
		} else {
			now[entry.path] = fileStamp{size: -1}
		}
	}
	h.mu.Lock()
	before := h.snapshot
	h.snapshot = now
	h.mu.Unlock()
	if before == nil { // the first look only sets the baseline
		return
	}
	for path, stamp := range now {
		if old, ok := before[path]; !ok || old != stamp {
			h.fileChanged(path)
		}
	}
	for path := range before {
		if _, ok := now[path]; !ok { // left the list: committed, reverted or checked out; its content may differ
			h.fileChanged(path)
		}
	}
}

// fileChanged announces a file's new hash to every guest that may read it, and drops cached listings above it.
func (h *Host) fileChanged(rel string) {
	h.dirs.invalidate(rel)
	hash := ""
	if data, err := os.ReadFile(filepath.Join(h.Root(), filepath.FromSlash(rel))); err == nil {
		hash = HashBytes(data)
	}
	cfg := h.guard.config()
	h.mu.Lock()
	defer h.mu.Unlock()
	// an approved edit announces itself at once, and the next scan sees the same write again
	if last, ok := h.announced[rel]; ok && last == hash {
		return
	}
	if h.announced == nil {
		h.announced = map[string]string{}
	}
	h.announced[rel] = hash
	for _, guest := range h.guests {
		role, ok := cfg.role(guest.Role)
		if ok && h.guard.allowed(cfg, role, rel, false) == nil { // a denied file's name and hash stay on the host
			h.pushLocked(guest, Event{Type: "file_changed", Path: rel, Hash: hash})
		}
	}
}
