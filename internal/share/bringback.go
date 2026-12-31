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
// so, or led to by a link of the host's), links, any file the host changed after the run started, and any file of the
// host's that git ignores, unless it's one of the command's outputs.
func (c *call) bringBack(name string, command Command, dir string, before map[string]string, started time.Time) string {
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
	var done []string
	each := func(rel string, write func(abs string) error) {
		abs, _, realRel, err := h.guard.Paths(everything, rel, true)
		if err == nil && (protected(rel) || protected(realRel) || h.guard.steers(rel, realRel)) {
			err = ErrDenied
		}
		if err == nil {
			err = replaceable(abs, before[rel], started, matchAny(command.Outputs, rel, true))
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
				if _, err := os.Lstat(filepath.Join(dir, up)); !errors.Is(err, os.ErrNotExist) {
					break
				}
				at := filepath.Join(h.Root(), up)
				if info, err := os.Lstat(at); err != nil || !info.IsDir() || os.Remove(at) != nil {
					break // (only an empty folder can be removed, but a link to a full one could be too)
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
				if info, err := os.Stat(abs); err == nil { // whoever may read it may run it
					return os.Chmod(abs, info.Mode().Perm()|info.Mode().Perm()&0o444>>2)
				}
			}
			return nil
		})
	}
	if len(done)+len(left) == 0 {
		return ""
	}
	h.guard.Record(AuditEntry{Guest: c.guest.ID, Name: c.guest.Name, Tool: "command_changes",
		Args: map[string]any{"command": name, "written": someOf(done), "left": someOf(left)}, Result: "ok"})
	note := fmt.Sprintf("\n(changed in the project: %s)\n", someOf(done))
	if len(left) > 0 {
		note += fmt.Sprintf("(not brought into the project, because only the host may change them, they changed there meanwhile, or git ignores them and the host doesn't list them in the command's outputs: %s)\n", someOf(left))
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

// replaceable: the project's file is still the one the copy started from (hash). When the copy had none (git ignores
// it) it may be the host's only one, a local database say: just an output the host named, not written since the run
// started, may be replaced.
func replaceable(abs, hash string, started time.Time, output bool) error {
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
		if !output {
			return errors.New("ignored by git, and not one of the command's outputs")
		}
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
			if protected(rel+"/-") && !hadIn(before, rel) { // (as something in it: a folder may be named build)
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
		// gone for certain (or a folder now): one in a folder the command made unreadable isn't
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || (err == nil && info.IsDir()) {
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
