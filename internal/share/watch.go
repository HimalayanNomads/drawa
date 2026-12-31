package share

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// watchState is the changed files' stamps at the Host's last scan.
type watchState struct {
	snapshot  map[string]fileStamp
	heads     map[string]string // each repository's commit: a pull or a branch switch leaves a clean tree clean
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
	heads := map[string]string{}
	for _, repo := range h.repos() {
		if head, err := h.git(4096, "-C", h.at(repo), "rev-parse", "--verify", "-q", "HEAD"); err == nil {
			heads[repo] = strings.TrimSpace(head)
		}
	}
	h.mu.Lock()
	before, was := h.snapshot, h.heads
	h.snapshot, h.heads = now, heads
	h.mu.Unlock()
	if before == nil { // the first look only sets the baseline
		return
	}
	var changed []string
	for rel, stamp := range now {
		if old, ok := before[rel]; !ok || old != stamp {
			changed = append(changed, rel)
		}
	}
	for rel := range before {
		if _, ok := now[rel]; !ok { // left the list: committed, reverted or checked out; its content may differ
			changed = append(changed, rel)
		}
	}
	for repo, head := range heads {
		if old := was[repo]; old != "" && old != head {
			names, _ := h.git(4<<20, "-C", h.at(repo), "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--relative", old, head)
			for _, name := range strings.Split(names, "\x00") {
				if name != "" {
					changed = append(changed, path.Join(repo, name))
				}
			}
		}
	}
	if len(changed) > maxAnnounced {
		h.manyChanged(changed)
		return
	}
	for _, rel := range changed {
		h.fileChanged(rel)
	}
}

// maxAnnounced is how many files one look may announce by name.
const maxAnnounced = 100

// manyChanged tells the guests once that a lot of files changed (another branch): one event each would push a decision
// or a handoff out of what the page and the guests' queues hold, and no agent reads a thousand notices.
func (h *Host) manyChanged(paths []string) {
	for _, rel := range paths {
		h.dirs.invalidate(rel)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rel := range paths {
		delete(h.announced, rel)
	}
	for _, guest := range h.guests {
		h.pushLocked(guest, Event{Type: "file_changed"})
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
	info, err := os.Stat(realAbs)
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		return // it may well be there: no hash would say it's deleted
	}
	if err == nil && info.Size() > maxSharedFile {
		return // read_file refuses it, so no guest works from it; hashing a dump as it grows would keep the disk busy
	} else if err == nil && info.IsDir() && ownRepo(realAbs) {
		return // a submodule at another commit: its files are listed by themselves
	} else if err != nil || !info.Mode().IsRegular() {
		// deleted (announced with no hash), a folder, or something opening would block on (a FIFO a command made)
	} else {
		f, err := os.Open(realAbs)
		if err != nil {
			return // there, but not for Drawa to read (or gone just now: the next scan says so)
		}
		defer f.Close()
		if opened, err := openedPath(f); err == nil && !h.isInside(opened) {
			return
		}
		sum := sha256.New()
		if _, err := io.Copy(sum, io.LimitReader(f, maxSharedFile)); err != nil {
			return
		}
		hash = hex.EncodeToString(sum.Sum(nil))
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
