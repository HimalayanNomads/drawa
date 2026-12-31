package share

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"drawa/internal/procx"
)

// The read side of the host's tools. Each runs as one guest (its role) and emits its answer as Chunks; Host.Call
// has already authenticated the guest, rate-limited it and will audit the call.

const (
	maxReadBytes  = 512 << 10 // a file read whole is at most this; read_file takes a line range for bigger ones
	maxSharedFile = 64 << 20  // bigger files are never read or hashed for guests
	maxGrepFile   = 2 << 20   // files bigger than this aren't searched
	maxGrepLine   = 300       // characters of a matching line shown
	grepChunk     = 50        // matches per chunk
	maxDiffBytes  = 256 << 10
	chunkBytes    = 16 << 10 // text per chunk: fits a WebRTC data channel message with room to spare
	gitTimeout    = 15 * time.Second
	defaultGrepN  = 200
	maxGrepN      = 2000
	defaultLinesN = 2000
)

// Chunk is one piece of a tool's answer. The last one has Done set; Error marks the answer a tool error.
type Chunk struct {
	Text  string `json:"text,omitempty"`
	Done  bool   `json:"done,omitempty"`
	Error bool   `json:"error,omitempty"`
}

type call struct {
	host  *Host
	guest *Guest
	role  Role
	emit  func(Chunk) error
	bytes int
}

// say emits text in chunks of at most chunkBytes.
func (c *call) say(text string) error {
	for len(text) > 0 {
		part := limitText(text, chunkBytes)
		if part == "" { // a single character wider than the limit can't happen with 16k, but never loop forever
			part = text
		}
		text = text[len(part):]
		c.bytes += len(part)
		if err := c.emit(Chunk{Text: part}); err != nil {
			return err
		}
	}
	return nil
}

func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func str(args map[string]any, key string) string { s, _ := args[key].(string); return s }

func num(args map[string]any, key string, fallback, most int) int {
	switch v := args[key].(type) {
	case float64:
		if v >= float64(most) { // before the conversion: a float past int's range converts to anything
			return most
		}
		if v >= 1 {
			return int(v)
		}
	case string:
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			return min(n, most)
		}
	}
	return fallback
}

// readGuarded opens a file the guard accepted and checks, after the open, that what was opened is still inside the
// root and not denied: a symlink swapped in between the check and the open would otherwise let the read escape.
func (c *call) readGuarded(p string) (data []byte, rel string, err error) {
	abs, rel, err := c.host.guard.Path(c.role, p, false)
	if err != nil {
		return nil, rel, err
	}
	f, err := c.host.openGuarded(c.role, rel, abs)
	if err != nil {
		return nil, rel, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return nil, rel, errNotFile
	}
	if !info.Mode().IsRegular() {
		return nil, rel, errNotRegular
	}
	if info.Size() > maxSharedFile {
		return nil, rel, errTooLarge
	}
	data, err = io.ReadAll(io.LimitReader(f, maxSharedFile))
	return data, rel, err
}

// openGuarded opens abs, which the guard accepted as rel, and checks what was actually opened: the path the kernel
// reports for the open file (openedPath: Linux and macOS) must be inside the root and readable, and the file must
// be the one rel leads to when the guard looks again. Either check alone leaves a gap a fast enough link swap could
// slip through (no reported path on another system; a swap and a swap back); a file failing either isn't read.
func (h *Host) openGuarded(role Role, rel, abs string) (*os.File, error) {
	if info, err := os.Stat(abs); err == nil && !info.Mode().IsRegular() && !info.IsDir() {
		return nil, errors.New("not a regular file") // a FIFO or device: opening it could block the call for good
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, errNoFile
	}
	refuse := func() (*os.File, error) {
		f.Close()
		return nil, ErrOutside
	}
	if real, err := openedPath(f); err == nil {
		realRel, err := h.guard.relInside(real)
		if err != nil || !h.guard.Readable(role, realRel) {
			return refuse()
		}
	}
	opened, err := f.Stat()
	if err != nil {
		return refuse()
	}
	again, _, err := h.guard.Path(role, rel, false)
	if err != nil {
		return refuse()
	}
	if now, err := os.Stat(again); err != nil || !os.SameFile(opened, now) {
		return refuse()
	}
	return f, nil
}

func binary(data []byte) bool { return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 }

// readFile: a text file, or a range of its lines, with the whole file's sha256 that propose_edit wants back.
func (c *call) readFile(args map[string]any) error {
	data, rel, err := c.readGuarded(str(args, "path"))
	if err != nil {
		return err
	}
	if binary(data) {
		return fmt.Errorf("%s is a binary file (%d bytes, sha256 %s)", rel, len(data), HashBytes(data))
	}
	lines := strings.SplitAfter(string(data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	offset := num(args, "offset", 1, max(len(lines), 1))
	limit := num(args, "limit", defaultLinesN, 1_000_000)
	end := min(len(lines), offset-1+limit)
	body := strings.Join(lines[min(offset-1, len(lines)):end], "")
	more := ""
	if len(body) > maxReadBytes {
		if cut := strings.LastIndexByte(body[:maxReadBytes], '\n') + 1; cut > 0 {
			body = body[:cut]
			end = offset - 1 + strings.Count(body, "\n")
			more = fmt.Sprintf(" (cut at 512KB: more: offset=%d)", end+1)
		} else { // one line that long: its start is all there is to give
			body, end = limitText(body, maxReadBytes), offset
			more = " (that line is cut at 512KB)"
			if end < len(lines) {
				more = fmt.Sprintf(" (that line is cut at 512KB; more: offset=%d)", end+1)
			}
		}
	} else if end < len(lines) {
		more = fmt.Sprintf(" (more: offset=%d)", end+1)
	}
	header := fmt.Sprintf("path: %s\nsha256: %s\nlines: %d-%d of %d%s\n---\n", rel, HashBytes(data), offset, end, len(lines), more)
	return c.say(header + body)
}

// listDir: a folder's entries the role may see, from the cache.
func (c *call) listDir(args map[string]any) error {
	abs, rel, realRel, err := c.host.guard.Paths(c.role, str(args, "path"), false)
	if err != nil {
		return err
	}
	entries, err := c.host.dirs.list(abs, rel)
	if err != nil {
		return err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s/\n", rel)
	shown := 0
	for _, entry := range entries {
		// each entry under the name the guest used and under where the folder really is: through a link to config/,
		// a denied config/prod.yml must stay hidden as cfg/prod.yml too
		if !c.host.guard.Readable(c.role, join(rel, entry.Name)) || !c.host.guard.Readable(c.role, join(realRel, entry.Name)) {
			continue
		}
		shown++
		if entry.Dir {
			fmt.Fprintf(&out, "%s/\n", entry.Name)
		} else {
			fmt.Fprintf(&out, "%s\t%d\n", entry.Name, entry.Size)
		}
	}
	if shown == 0 {
		out.WriteString("(empty, or nothing your role may see)\n")
	}
	return c.say(out.String())
}

func join(dir, name string) string {
	if dir == "." || dir == "" {
		return name
	}
	return dir + "/" + name
}

const (
	maxGlob         = 256 // characters in grep's glob
	maxGlobSegments = 32
)

// grep: a regular expression (RE2: no catastrophic backtracking) over the project's files, streamed back
// grepChunk matches at a time. It stops when the call does (the guest's agent gave up, or the guest was kicked).
func (c *call) grep(ctx context.Context, args map[string]any) error {
	pattern := str(args, "pattern")
	if pattern == "" || len(pattern) > 1000 {
		return errors.New("pattern is required (at most 1000 characters)")
	}
	if args["ignoreCase"] == true {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("bad pattern: %v", err)
	}
	under := "."
	if p := str(args, "path"); p != "" {
		// where the folder really is: git lists its files there, not under a link to it
		if _, _, under, err = c.host.guard.Paths(c.role, p, false); err != nil {
			return err
		}
	}
	glob := str(args, "glob")
	if len(glob) > maxGlob || strings.Count(glob, "/") >= maxGlobSegments {
		return fmt.Errorf("glob is too long (at most %d characters and %d segments)", maxGlob, maxGlobSegments)
	}
	if glob != "" {
		if err := checkPattern(glob); err != nil { // it would match nothing, which reads as "no matches"
			return err
		}
	}
	limit := num(args, "maxResults", defaultGrepN, maxGrepN)
	var batch strings.Builder
	found, inBatch := 0, 0
	flush := func() error {
		if inBatch == 0 {
			return nil
		}
		text := batch.String()
		batch.Reset()
		inBatch = 0
		return c.say(text)
	}
	files, err := c.host.files()
	if err != nil { // "no matches" would be wrong
		return err
	}
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if under != "." && rel != under && !strings.HasPrefix(rel, under+"/") {
			continue
		}
		if glob != "" && !Match(glob, rel, false) && !Match(glob, filepath.Base(rel), false) {
			continue
		}
		abs, _, err := c.host.guard.Path(c.role, rel, false)
		if err != nil {
			continue
		}
		data, err := c.host.readSmall(c.role, rel, abs, maxGrepFile)
		if err != nil || binary(data) {
			continue
		}
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 64<<10), maxGrepFile)
		for line := 1; scanner.Scan(); line++ {
			text := scanner.Text()
			if !re.MatchString(text) {
				continue
			}
			if len(text) > maxGrepLine {
				text = limitText(text, maxGrepLine) + "…"
			}
			fmt.Fprintf(&batch, "%s:%d:%s\n", rel, line, text)
			found++
			if inBatch++; inBatch >= grepChunk {
				if err := flush(); err != nil {
					return err
				}
			}
			if found >= limit {
				flush()
				return c.say(fmt.Sprintf("(stopped at %d matches: narrow the pattern, path or glob)\n", limit))
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if found == 0 {
		return c.say("no matches\n")
	}
	return nil
}

// readSmall reads a regular file of at most limit bytes through openGuarded (grep's files).
func (h *Host) readSmall(role Role, rel, abs string, limit int64) ([]byte, error) {
	f, err := h.openGuarded(role, rel, abs)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("not searched")
	}
	return io.ReadAll(io.LimitReader(f, limit))
}

// git runs git in the root, never reading the user's pager or external diff tools, nor starting a repository's fsmonitor
// (a command its config names): the watcher runs status with no one asking. Nor does it take a folder for a repository
// because it holds files named like a bare one's, which a guest could propose.
func (h *Host) git(limit int, args ...string) (string, error) {
	argv := append([]string{"git", "--no-optional-locks", "-c", "core.quotepath=off", "-c", "color.ui=never", "-c", "core.fsmonitor=false", "-c", "safe.bareRepository=explicit"}, args...)
	result, err := procx.RunLimitIn(h.guard.Root(), gitTimeout, limit, "", nil, argv...)
	if err != nil {
		return "", err
	}
	if result.Code != 0 && !result.Truncated {
		if args[0] == "-C" {
			args = args[2:]
		}
		return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(limitText(result.Stderr, 500)))
	}
	return result.Stdout, nil
}

// repoList is where the project's repositories are, looked for again every repoEvery.
type repoList struct {
	mu    sync.Mutex
	at    time.Time
	repos []string
}

const (
	repoEvery = 30 * time.Second
	maxRepos  = 40 // each one is a git status per scan
	repoDepth = 4
)

// repos lists the project's own repository ("", also when the shared folder is inside one) and those in its folders,
// submodules included: git asked at the top sees none of what's in them. Linked worktrees are the same project again.
func (h *Host) repos() []string {
	l := &h.repoList
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.at.IsZero() && time.Since(l.at) < repoEvery {
		return l.repos
	}
	l.at, l.repos = time.Now(), h.findRepos()
	return l.repos
}

var errNoRepo = errors.New("the shared folder is not a git repository")

func (h *Host) findRepos() []string {
	var found []string
	if _, err := h.git(4<<10, "rev-parse", "--git-dir"); err == nil && !h.ignoredByParent() {
		found = append(found, "")
	}
	root := h.guard.Root()
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || strings.Count(rel, string(filepath.Separator)) >= repoDepth {
			return filepath.SkipDir
		}
		if ownRepo(p) {
			if found = append(found, filepath.ToSlash(rel)); len(found) >= maxRepos {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return found
}

// ignoredByParent: the repository git finds is one around the shared folder that ignores it (a home folder of dotfiles):
// it would list no files at all.
func (h *Host) ignoredByParent() bool {
	if _, err := h.git(4<<10, "check-ignore", "-q", h.guard.Root()); err != nil {
		return false
	}
	tracked, err := h.git(4<<10, "ls-files")
	return err == nil && tracked == ""
}

// at is the absolute folder of a repository repos listed.
func (h *Host) at(repo string) string { return filepath.Join(h.guard.Root(), filepath.FromSlash(repo)) }

// statusEntry is one line of `git status --porcelain -z`: its two status letters and path (and a rename's source).
type statusEntry struct{ code, path, from string }

// status is the changed files of the project's own repository and of the ones in its folders.
func (h *Host) status() ([]statusEntry, error) {
	repos := h.repos()
	if len(repos) == 0 {
		return nil, errNoRepo
	}
	var all []statusEntry
	for _, repo := range repos {
		entries, err := h.statusOf(repo)
		if err != nil {
			if repo == "" {
				return nil, err
			}
			continue // one broken repository doesn't hide the others
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.path, "/") { // a repository in there: listed by itself
				continue
			}
			entry.path = path.Join(repo, entry.path)
			if entry.from != "" {
				entry.from = path.Join(repo, entry.from)
			}
			all = append(all, entry)
		}
	}
	return all, nil
}

func (h *Host) statusOf(repo string) ([]statusEntry, error) {
	out, err := h.git(4<<20, "-C", h.at(repo), "status", "--porcelain=v1", "-z", "--untracked-files=all", "--", ".")
	if err != nil {
		return nil, err
	}
	entries := parseStatus(out)
	// status names paths from the repository's top, which is above the shared folder when that's a subfolder
	prefix, err := h.git(16<<10, "-C", h.at(repo), "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	if prefix = strings.TrimSuffix(prefix, "\n"); prefix != "" {
		for i := range entries {
			entries[i].path, entries[i].from = strings.TrimPrefix(entries[i].path, prefix), strings.TrimPrefix(entries[i].from, prefix)
		}
	}
	return entries, nil
}

// parseStatus reads `git status --porcelain=v1 -z`. A rename or copy, staged ("R ") or in the work tree (" R", an
// intent-to-add file git pairs with a deleted one), is followed by a field naming where it came from.
func parseStatus(out string) []statusEntry {
	fields := strings.Split(out, "\x00")
	var entries []statusEntry
	for i := 0; i < len(fields); i++ {
		if len(fields[i]) < 4 {
			continue
		}
		entry := statusEntry{code: fields[i][:2], path: fields[i][3:]}
		if strings.ContainsAny(entry.code, "RC") {
			if i+1 < len(fields) {
				entry.from = fields[i+1]
				i++
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// gitStatus: the branch and the changed files the role may see.
func (c *call) gitStatus(map[string]any) error {
	entries, err := c.host.status()
	if err != nil {
		return err
	}
	var out strings.Builder
	for _, repo := range c.host.repos() {
		branch, _ := c.host.git(4096, "-C", c.host.at(repo), "rev-parse", "--abbrev-ref", "HEAD")
		if repo == "" {
			fmt.Fprintf(&out, "branch: %s\n", strings.TrimSpace(branch))
		} else if c.host.guard.Readable(c.role, repo+"/x") {
			fmt.Fprintf(&out, "branch in %s: %s\n", repo, strings.TrimSpace(branch))
		}
	}
	hidden := 0
	for _, entry := range entries {
		if !c.host.guard.Readable(c.role, entry.path) || (entry.from != "" && !c.host.guard.Readable(c.role, entry.from)) {
			hidden++
			continue
		}
		if entry.from != "" {
			fmt.Fprintf(&out, "%s %s -> %s\n", entry.code, entry.from, entry.path)
		} else {
			fmt.Fprintf(&out, "%s %s\n", entry.code, entry.path)
		}
	}
	if len(entries) == 0 {
		out.WriteString("clean\n")
	}
	if hidden > 0 {
		fmt.Fprintf(&out, "(%d more changed paths your role can't see)\n", hidden)
	}
	return c.say(out.String())
}

const maxPathArgs = 64 << 10 // bytes of paths on one git command line: systems limit how long it may be

// gitDiff: the working tree's (or with staged, the index's) diff, of one path or of every changed path the role
// may read. The changed files are always listed first and each one is checked on its own, so a folder (or ".")
// can't pull in files the denylist or the role keep from the guest. Paths go to git as literal pathspecs, so a
// name can't act as a glob or a flag.
func (c *call) gitDiff(args map[string]any) error {
	// relative: the shared folder may be a repository's subfolder. submodule: the host's own setting could show the
	// changes inside one under its folder's name, past the check of each file. no-renames: a rename lists only the new
	// name, and the old file's end would go unsaid
	base := []string{"diff", "--no-ext-diff", "--no-textconv", "--relative", "--submodule=short", "--no-renames"}
	if args["staged"] == true {
		base = append(base, "--cached")
	}
	under := "" // "": every changed file; otherwise only this file, or the files in this folder
	if p := str(args, "path"); p != "" {
		_, _, rel, err := c.host.guard.Paths(c.role, p, false)
		if err != nil {
			return err
		}
		if rel != "." {
			under = rel
		}
	}
	repos := c.host.repos()
	if len(repos) == 0 {
		return errNoRepo
	}
	out := ""
	for _, repo := range repos {
		in := append([]string{"-C", c.host.at(repo)}, base...)
		names, err := c.host.git(4<<20, append(slices.Clone(in), "--name-only", "-z")...)
		if err != nil {
			if repo == "" {
				return err
			}
			continue
		}
		var paths []string
		for _, name := range strings.Split(names, "\x00") {
			rel := path.Join(repo, name)
			if name == "" || !c.host.guard.Readable(c.role, rel) || (under != "" && rel != under && !strings.HasPrefix(rel, under+"/")) {
				continue
			}
			paths = append(paths, ":(literal)"+name)
		}
		if len(paths) == 0 || len(out) >= maxDiffBytes {
			continue
		}
		if repo != "" {
			in = append(in, "--src-prefix=a/"+repo+"/", "--dst-prefix=b/"+repo+"/")
		}
		for in = append(in, "--"); len(paths) > 0 && len(out) < maxDiffBytes; {
			n, size := 0, 0
			for ; n < len(paths) && size < maxPathArgs; n++ {
				size += len(paths[n]) + 1
			}
			diff, err := c.host.git(maxDiffBytes-len(out), append(slices.Clone(in), paths[:n]...)...)
			if err != nil {
				return err
			}
			out, paths = out+diff, paths[n:]
		}
	}
	if out == "" {
		out = "no differences\n"
	}
	if len(out) >= maxDiffBytes {
		out += "\n(diff cut at 256KB: ask for one path at a time)\n"
	}
	return c.say(out)
}

/* ---------- the project's files, for grep ---------- */

// files lists the project's files as git sees them (so .gitignore applies), or by walking a folder that isn't a repo.
// One broken repository inside the project doesn't hide the rest; one that is the project does.
func (h *Host) files() ([]string, error) {
	var files []string
	repos := h.repos()
	for _, repo := range repos {
		out, err := h.git(32<<20, "-C", h.at(repo), "ls-files", "-co", "--exclude-standard", "-z")
		if err != nil && repo == "" {
			return nil, fmt.Errorf("couldn't list the project's files: %w", err)
		}
		for _, f := range strings.Split(out, "\x00") {
			if f != "" && !strings.HasSuffix(f, "/") { // (a repository in there: listed by itself)
				files = append(files, path.Join(repo, f))
			}
		}
	}
	sorted := func() []string {
		sort.Strings(files)
		return slices.Compact(files) // in a merge conflict git lists a file once per side
	}
	if len(repos) > 0 && repos[0] == "" {
		return sorted(), nil
	}
	files = append(files, h.looseFiles(repos)...)
	return sorted(), nil
}

// looseFiles are the files in a shared folder that isn't a repository itself, without those of the repositories in it.
func (h *Host) looseFiles(repos []string) []string {
	var files []string
	root := h.guard.Root()
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(files) > 50_000 {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if p != root && (d.Name() == ".git" || d.Name() == "node_modules" || slices.Contains(repos, rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, rel)
		return nil
	})
	return files
}
