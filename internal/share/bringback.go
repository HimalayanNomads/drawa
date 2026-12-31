package share

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// everything is a role with no limits of its own: the host chose the command, so only the denylists hold.
var everything = Role{Read: []string{"**"}, Write: []string{"**"}}

// bringBack writes what a command changed in its copy of the project to the project itself. before has the hash of each
// file the copy started with. It returns what to tell the guest. Left in the copy: what's denied or protected (named
// so, or led to by a link of the host's), links, and any file the host changed after the run started.
func (c *call) bringBack(command, dir string, before map[string]string, started time.Time) string {
	h := c.host
	changed, removed, left := h.changesIn(dir, before)
	h.edits.Lock()
	defer h.edits.Unlock()
	h.mu.Lock()
	here := h.guests[c.guest.ID] == c.guest
	h.mu.Unlock()
	if !here {
		return ""
	}
	guarded := protectedTargets(h.Root())
	var done []string
	each := func(rel string, write func(abs string) error) {
		abs, _, realRel, err := h.guard.Paths(everything, rel, true)
		if err == nil && (protected(rel) || protected(realRel) || inAny(guarded, realRel)) {
			err = ErrDenied
		}
		if err == nil {
			err = unchangedSince(abs, before[rel], started)
		}
		if err == nil {
			err = write(abs)
		}
		if err != nil {
			left = append(left, rel)
			return
		}
		done = append(done, rel)
	}
	for _, rel := range removed { // first: a folder may have become a file
		each(rel, func(abs string) error {
			if err := os.Remove(abs); err != nil {
				return err
			}
			for up := filepath.Dir(filepath.FromSlash(rel)); up != "."; up = filepath.Dir(up) {
				if _, err := os.Lstat(filepath.Join(dir, up)); !errors.Is(err, os.ErrNotExist) || os.Remove(filepath.Join(h.Root(), up)) != nil {
					break // (only an empty folder can be removed)
				}
			}
			return nil
		})
	}
	for _, rel := range changed {
		each(rel, func(abs string) error {
			data, mode, err := readCopied(dir, rel)
			if err != nil {
				return err
			}
			_, statErr := os.Stat(abs)
			if err := writeAtomic(abs, data); err != nil {
				return err
			}
			if statErr != nil && mode&0o111 != 0 {
				return os.Chmod(abs, 0o755)
			}
			return nil
		})
	}
	if len(done)+len(left) == 0 {
		return ""
	}
	h.guard.Record(AuditEntry{Guest: c.guest.ID, Name: c.guest.Name, Tool: "command_changes",
		Args: map[string]any{"command": command, "written": someOf(done), "left": someOf(left)}, Result: "ok"})
	note := fmt.Sprintf("\n(changed in the project: %s)\n", someOf(done))
	if len(left) > 0 {
		note += fmt.Sprintf("(not brought into the project, because only the host may change them or they changed there meanwhile: %s)\n", someOf(left))
	}
	return note
}

func someOf(list []string) string {
	if len(list) == 0 {
		return "nothing"
	}
	if len(list) > 20 {
		return fmt.Sprintf("%s and %d more", strings.Join(list[:20], ", "), len(list)-20)
	}
	return strings.Join(list, ", ")
}

// unchangedSince: the project's file is still the one the copy started from (hash), or, when the copy had none (git
// ignores it), wasn't written since the run started.
func unchangedSince(abs, hash string, started time.Time) error {
	info, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		if hash != "" {
			return errors.New("deleted meanwhile")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if hash == "" {
		if !info.ModTime().Before(started) {
			return errors.New("changed meanwhile")
		}
		return nil
	}
	data, err := os.ReadFile(abs)
	if err == nil && HashBytes(data) != hash {
		err = errors.New("changed meanwhile")
	}
	return err
}

// changesIn compares the copy with what it started with. left is what can't be brought back whatever the rules say.
// What's protected and new isn't walked: node_modules is the project's own, mounted there.
func (h *Host) changesIn(dir string, before map[string]string) (changed, removed, left []string) {
	var total int64
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.Name() == "node_modules" {
			return skipDir(d)
		}
		if d.IsDir() {
			if protected(rel) && !hadIn(before, rel) {
				left = append(left, rel+"/")
				return filepath.SkipDir
			}
			return nil
		}
		data, _, err := readCopied(dir, rel)
		if err != nil {
			left = append(left, rel)
			return nil
		}
		if HashBytes(data) == before[rel] {
			return nil
		}
		if total += int64(len(data)); total > maxCheckBytes || len(changed) >= maxCheckFiles {
			left = append(left, rel)
			return nil
		}
		changed = append(changed, rel)
		return nil
	})
	for rel := range before {
		// gone for certain: a folder the command made unreadable isn't
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			removed = append(removed, rel)
		}
	}
	slices.Sort(removed)
	return changed, removed, left
}

// hadIn: the copy started with a file in the folder dir.
func hadIn(before map[string]string, dir string) bool {
	for rel := range before {
		if strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return false
}

// inAny: rel is one of paths or in one of them, on a disk that may ignore case.
func inAny(paths []string, rel string) bool {
	rel = strings.ToLower(rel) + "/"
	return slices.ContainsFunc(paths, func(p string) bool { return strings.HasPrefix(rel, strings.ToLower(p)+"/") })
}

// readCopied reads a file the command left in its copy, and only that: the command made it, so it may be a link to one
// of the host's own files, a pipe, or (on macOS, where a process can outlive the run) become one now.
func readCopied(dir, rel string) ([]byte, os.FileMode, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, 0, err
	}
	want := filepath.Join(real, filepath.FromSlash(rel))
	f, err := os.OpenFile(want, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if at, err := openedPath(f); err != nil || at != want || !info.Mode().IsRegular() || info.Size() > maxCheckBytes {
		return nil, 0, errors.New("not a file to bring back")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCheckBytes))
	return data, info.Mode(), err
}

// protectedTargets are where the project's own protected and denied links lead: writing docs/agents.md changes what
// CLAUDE.md -> docs/agents.md says.
func protectedTargets(root string) []string {
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil && protected(filepath.ToSlash(rel)) {
			if inner, _, ok := linkTarget(root, p); ok {
				out = append(out, inner)
			}
		}
		return nil
	})
	return out
}
