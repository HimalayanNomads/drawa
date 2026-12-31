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
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
		return nil, rel, errors.New("not a file (use list_dir for folders)")
	}
	if !info.Mode().IsRegular() {
		return nil, rel, errors.New("not a regular file")
	}
	if info.Size() > maxSharedFile {
		return nil, rel, errors.New("file too large to share")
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
		if _, under, err = c.host.guard.Path(c.role, p, false); err != nil {
			return err
		}
	}
	glob := str(args, "glob")
	if len(glob) > maxGlob || strings.Count(glob, "/") >= maxGlobSegments {
		return fmt.Errorf("glob is too long (at most %d characters and %d segments)", maxGlob, maxGlobSegments)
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
	for _, rel := range c.host.files() {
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

// git runs git in the root, never reading the user's pager or external diff tools.
func (h *Host) git(limit int, args ...string) (string, error) {
	argv := append([]string{"git", "--no-optional-locks", "-c", "core.quotepath=off", "-c", "color.ui=never"}, args...)
	result, err := procx.RunLimitIn(h.guard.Root(), gitTimeout, limit, "", nil, argv...)
	if err != nil {
		return "", err
	}
	if result.Code != 0 && !result.Truncated {
		return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(limitText(result.Stderr, 500)))
	}
	return result.Stdout, nil
}

// statusEntry is one line of `git status --porcelain -z`: its two status letters and path (and a rename's source).
type statusEntry struct{ code, path, from string }

func (h *Host) status() ([]statusEntry, error) {
	out, err := h.git(4<<20, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--", ".")
	if err != nil {
		return nil, err
	}
	entries := parseStatus(out)
	// status names paths from the repository's top, which is above the shared folder when that's a subfolder
	prefix, err := h.git(16<<10, "rev-parse", "--show-prefix")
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
	branch, _ := c.host.git(4096, "rev-parse", "--abbrev-ref", "HEAD")
	entries, err := c.host.status()
	if err != nil {
		return err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "branch: %s\n", strings.TrimSpace(branch))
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

// gitDiff: the working tree's (or with staged, the index's) diff, of one path or of every changed path the role
// may read. The changed files are always listed first and each one is checked on its own, so a folder (or ".")
// can't pull in files the denylist or the role keep from the guest. Paths go to git as literal pathspecs, so a
// name can't act as a glob or a flag.
func (c *call) gitDiff(args map[string]any) error {
	base := []string{"diff", "--no-ext-diff", "--no-textconv", "--relative"} // relative: the shared folder may be a repository's subfolder
	if args["staged"] == true {
		base = append(base, "--cached")
	}
	under := "" // "": every changed file; otherwise only this file, or the files in this folder
	if p := str(args, "path"); p != "" {
		_, rel, err := c.host.guard.Path(c.role, p, false)
		if err != nil {
			return err
		}
		if rel != "." {
			under = rel
		}
	}
	names, err := c.host.git(4<<20, append(append([]string{}, base...), "--name-only", "-z")...)
	if err != nil {
		return err
	}
	var paths []string
	for _, name := range strings.Split(names, "\x00") {
		if name == "" || !c.host.guard.Readable(c.role, name) {
			continue
		}
		if under != "" && name != under && !strings.HasPrefix(name, under+"/") {
			continue
		}
		paths = append(paths, name)
	}
	if len(paths) == 0 {
		return c.say("no differences\n")
	}
	argv := append(base, "--")
	for _, p := range paths {
		argv = append(argv, ":(literal)"+p)
	}
	out, err := c.host.git(maxDiffBytes, argv...)
	if err != nil {
		return err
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
func (h *Host) files() []string {
	if out, err := h.git(32<<20, "ls-files", "-co", "--exclude-standard", "-z"); err == nil {
		var files []string
		for _, f := range strings.Split(out, "\x00") {
			if f != "" {
				files = append(files, f)
			}
		}
		sort.Strings(files)
		return files
	}
	var files []string
	root := h.guard.Root()
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(files) > 50_000 {
			return nil
		}
		if d.IsDir() {
			if p != root && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files
}
