package share

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	onNewHost = append(onNewHost, func(h *Host) { h.spawn(h.watch) })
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
		h.dropQuiet()
		if anyone {
			h.reloadConfig() // so a mistake in it shows while the host is still at it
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
	stamp := func(rel string) {
		if info, err := os.Stat(filepath.Join(h.Root(), filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
			now[rel] = fileStamp{info.Size(), info.ModTime()}
		} else {
			now[rel] = fileStamp{size: -1}
		}
	}
	for _, entry := range entries {
		stamp(entry.path)
		if strings.Contains(entry.code, "R") { // the old name is gone (a copy's is still there, unchanged)
			stamp(entry.from)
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

// fileChanged announces a file's new hash to every guest that may read it, and drops cached listings above it. A
// link is followed only inside the root, and its target must pass for the guest too: an untracked link to .env, or
// to a key outside the project, announces nothing, so not even a hash of what it points at leaves the host.
func (h *Host) fileChanged(rel string) {
	h.dirs.invalidate(rel)
	hash, realRel := "", rel
	abs := filepath.Join(h.Root(), filepath.FromSlash(rel))
	if real, err := resolve(abs); err != nil {
		return // a dangling or looping link: nothing to say
	} else if realRel, err = h.guard.relInside(real); err != nil {
		return // leads out of the project
	}
	realAbs := filepath.Join(h.Root(), filepath.FromSlash(realRel))
	if info, err := os.Stat(realAbs); err == nil && info.Size() > maxSharedFile {
		return // read_file refuses it, so no guest works from it; hashing a dump as it grows would keep the disk busy
	} else if err == nil && info.IsDir() && ownRepo(realAbs) {
		return // a submodule at another commit: its files are listed by themselves
	} else if err != nil || !info.Mode().IsRegular() {
		// deleted (announced with no hash), a folder, or something opening would block on (a FIFO a command made)
	} else if f, err := os.Open(realAbs); err == nil {
		if opened, err := openedPath(f); err != nil || h.isInside(opened) {
			sum := sha256.New()
			if _, err := io.Copy(sum, io.LimitReader(f, maxSharedFile)); err == nil {
				hash = hex.EncodeToString(sum.Sum(nil))
			}
		}
		f.Close()
	}
	// a denied file's name and hash stay on the host, under either name. (Asked before the lock: it may walk the project)
	cfg, may := h.guard.config(), map[string]bool{}
	for name, role := range cfg.Roles {
		may[name] = h.guard.allowed(cfg, role, rel, false) == nil && h.guard.allowed(cfg, role, realRel, false) == nil
	}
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
		if may[guest.Role] {
			h.pushLocked(guest, Event{Type: "file_changed", Path: rel, Hash: hash})
		}
	}
}

// isInside: abs (a path the kernel reported) is inside the root.
func (h *Host) isInside(abs string) bool {
	_, err := h.guard.relInside(abs)
	return err == nil
}
