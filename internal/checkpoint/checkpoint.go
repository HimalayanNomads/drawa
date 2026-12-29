// Package checkpoint lets you undo the file changes of one agent turn. Before a card's message goes to its agent, the
// project folder's files are snapshotted as a git tree (a private index, so the repo's own index, branches and stash
// are untouched); when the turn ends, again. Undoing the turn puts every file that changed between the two back as it
// was before, unless it has changed again since (a later turn, another session, you): those are left as they are and
// reported. It works the same for every agent, and for files an agent rewrote whole or changed from a shell command,
// which the diffs on the page can't rebuild. What changed is told apart only by time, not by who changed it: an edit
// another session or you made to the same files while the turn ran is undone with it (the page's confirm says so).
// A file ignored before, after or now (a turn may edit .gitignore) is never touched: one side of the diff can't see it,
// so it would read as added or deleted.
//
// ponytail: snapshots live in memory (a server restart forgets them) and as loose git objects nothing refers to (git
// gc prunes them after gc.pruneExpire, two weeks by default); ignored files aren't snapshotted, and repos in
// subfolders are left out (only Root's own repo is). A message sent while the agent is busy shares the running turn's
// checkpoint, so undoing either undoes both.
package checkpoint

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"drawa/internal/config"
	"drawa/internal/gitx"
	"drawa/internal/live"
)

// Keep is how many turns a card remembers (the oldest go first).
const Keep = 100

var (
	ErrNone = errors.New("there's nothing to undo for this message: only messages sent since Drawa started, " +
		"in a project inside a git repository, can be undone")
	ErrBusy = errors.New("this turn is still running: stop it or wait for it to finish first")
	ErrDone = errors.New("this turn's changes were already undone")
)

// span is one turn's checkpoint: the messages that started it, and the project's files before and after it.
type span struct {
	uuids  []string
	before shot          // before the first message went to the agent
	after  shot          // when the turn ended (no tree until then, or when the snapshot failed)
	ended  chan struct{} // closed once after is taken
	undone bool
}

// shot is one snapshot: the tree of the files git sees, and what the ignore rules hid from it then.
type shot struct {
	tree    string
	ignored []string // relative to Root; a folder ends in / and covers everything in it
}

// hides says whether p is, is inside, or (as a folder) is one of the ignored paths.
func (s shot) hides(p string) bool {
	for _, i := range s.ignored {
		if p == i || i == p+"/" || (strings.HasSuffix(i, "/") && strings.HasPrefix(p, i)) {
			return true
		}
	}
	return false
}

type card struct {
	mu    sync.Mutex // guards spans and open
	spans []*span
	open  *span // the turn under way
}

var (
	mu      sync.Mutex // guards cards and each span's undone
	cards   = map[string]*card{}
	undoing sync.Mutex
)

func init() { live.OnTurnEnd(End) }

func cardOf(cid string) *card {
	mu.Lock()
	defer mu.Unlock()
	c := cards[cid]
	if c == nil {
		c = &card{}
		cards[cid] = c
	}
	return c
}

// Start is called just before message uuid goes to card cid's agent: it snapshots the files, unless a turn is
// already under way, whose checkpoint the message then shares.
func Start(cid, uuid string) {
	c := cardOf(cid)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open != nil {
		c.open.uuids = append(c.open.uuids, uuid)
		return
	}
	before, err := snapshot()
	if err != nil {
		return // not a git repo, or git failed: this message can't be undone (Plan says why)
	}
	c.open = &span{uuids: []string{uuid}, before: before, ended: make(chan struct{})}
	c.spans = append(c.spans, c.open)
	if len(c.spans) > Keep {
		c.spans = c.spans[len(c.spans)-Keep:]
	}
}

// Cancel takes back a Start whose message never reached the agent (the send failed): the message leaves the
// checkpoint, and a checkpoint it alone opened goes, so the next message's undo doesn't reach back past it.
func Cancel(cid, uuid string) {
	mu.Lock()
	c := cards[cid]
	mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.open
	if s == nil {
		return
	}
	for i, id := range s.uuids {
		if id == uuid {
			s.uuids = append(s.uuids[:i], s.uuids[i+1:]...)
			break
		}
	}
	if len(s.uuids) > 0 {
		return
	}
	c.open = nil
	for i, o := range c.spans {
		if o == s {
			c.spans = append(c.spans[:i], c.spans[i+1:]...)
			break
		}
	}
	close(s.ended)
}

// End is called when card cid's turn ends (live.OnTurnEnd): the after-snapshot is taken in the background, so the
// card's output isn't held up. ponytail: an edit made in the moment before it's taken counts as the turn's.
func End(cid string) {
	mu.Lock()
	c := cards[cid]
	mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	s := c.open
	c.open = nil // a message sent from now on starts a new checkpoint
	c.mu.Unlock()
	if s == nil {
		return
	}
	go func() {
		s.after, _ = snapshot() // a failed one leaves no tree: nothing to undo, which Plan reports
		close(s.ended)
	}()
}

// Forget drops a closed card's checkpoints.
func Forget(cid string) {
	mu.Lock()
	delete(cards, cid)
	mu.Unlock()
}

// File is one file a turn changed, as undoing it would treat it.
type File struct {
	Path   string `json:"path"`   // relative to Root
	Change string `json:"change"` // what the turn did: added, modified or deleted
	Stale  bool   `json:"stale"`  // changed again since the turn: undo leaves it as it is
	// ignored before, after or now: one snapshot couldn't see it, so the change may be only the ignore rules'. Left.
	Ignored bool `json:"ignored"`
}

// find is the closed checkpoint of the turn message uuid started or joined.
func find(cid, uuid string) (*span, error) {
	mu.Lock()
	c := cards[cid]
	mu.Unlock()
	if c == nil {
		return nil, ErrNone
	}
	c.mu.Lock()
	var found *span
	for _, s := range c.spans {
		for _, id := range s.uuids {
			if id == uuid {
				found = s
			}
		}
	}
	busy := found != nil && found == c.open
	c.mu.Unlock()
	switch {
	case found == nil:
		return nil, ErrNone
	case busy:
		return nil, ErrBusy
	}
	<-found.ended // closed by End, which is running already once the span isn't open
	if found.after.tree == "" {
		return nil, ErrNone
	}
	mu.Lock()
	undone := found.undone
	mu.Unlock()
	if undone {
		return found, ErrDone
	}
	return found, nil
}

// Plan says which files undoing the turn message uuid belongs to would put back, and which it would leave because
// they changed again since.
func Plan(cid, uuid string) ([]File, error) {
	s, err := find(cid, uuid)
	if err != nil {
		return nil, err
	}
	return plan(s)
}

func plan(s *span) ([]File, error) {
	changed, err := diff(s.before.tree, s.after.tree)
	if err != nil {
		return nil, err
	}
	now, err := snapshot()
	if err != nil {
		return nil, err
	}
	since, err := diff(s.after.tree, now.tree)
	if err != nil {
		return nil, err
	}
	// a path counts as changed since when it, a folder above it or anything inside it (it's a folder now) changed
	moved, under := map[string]bool{}, map[string]bool{}
	for _, f := range since {
		moved[f.Path] = true
		for d := path.Dir(f.Path); d != "."; d = path.Dir(d) {
			under[d] = true
		}
	}
	for i := range changed {
		p := changed[i].Path
		stale := moved[p] || under[p]
		for d := path.Dir(p); d != "." && !stale; d = path.Dir(d) {
			stale = moved[d]
		}
		if changed[i].Change == "deleted" {
			// putting it back can only harm something now on disk there: what git can't see (ignored, or a file where
			// a folder of its was) counts as changed since. Nothing there: it goes back, whatever the ignore rules say
			// (a folder git lists as ignored may hold only ignored files once the turn deleted the rest)
			changed[i].Stale = stale || occupied(p)
		} else {
			changed[i].Stale = stale
			changed[i].Ignored = s.before.hides(p) || s.after.hides(p) || now.hides(p)
		}
	}
	return changed, nil
}

// occupied says whether anything is on disk at p (relative to Root), or a non-folder where one of its folders goes.
func occupied(p string) bool {
	if _, err := os.Lstat(filepath.Join(config.Root, filepath.FromSlash(p))); err == nil {
		return true
	}
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		if st, err := os.Lstat(filepath.Join(config.Root, filepath.FromSlash(d))); err == nil {
			return !st.IsDir()
		}
	}
	return false
}

// Undo puts back the files the turn message uuid belongs to changed, except those changed again since. Returns the
// files put back and the ones left.
func Undo(cid, uuid string) (restored, left []string, err error) {
	undoing.Lock() // one undo at a time, so the same turn isn't undone twice at once
	defer undoing.Unlock()
	s, err := find(cid, uuid)
	if err != nil {
		return nil, nil, err
	}
	files, err := plan(s)
	if err != nil {
		return nil, nil, err
	}
	var checkout []string
	for _, f := range files {
		switch {
		case f.Stale, f.Ignored:
			left = append(left, f.Path)
		case f.Change == "added": // the turn made it: undoing takes it away
			if err := remove(f.Path); err != nil {
				left = append(left, f.Path)
				continue
			}
			restored = append(restored, f.Path)
		default:
			checkout = append(checkout, f.Path)
		}
	}
	if len(checkout) > 0 {
		if err := checkoutFrom(s.before.tree, checkout); err != nil {
			return restored, append(left, checkout...), err
		}
		restored = append(restored, checkout...)
	}
	mu.Lock()
	s.undone = true
	mu.Unlock()
	gitx.Forget() // the Git window's status is out of date
	return restored, left, nil
}

/* ---------- git ---------- */

// snapshot writes the project's files (tracked and untracked, not ignored) to a git tree, and lists what the ignore
// rules hide (folders whole). It starts from a copy of the repo's own index, so only files changed since it was
// written are hashed again.
func snapshot() (shot, error) {
	tree, ignored, err := writeTree()
	return shot{tree, ignored}, err
}

func writeTree() (string, []string, error) {
	dir, err := os.MkdirTemp("", "drawa-checkpoint-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(dir)
	index := filepath.Join(dir, "index")
	if ok, out := gitx.Git("rev-parse", "--git-path", "index"); !ok {
		return "", nil, errors.New(out)
	} else if own, err := os.ReadFile(gitPath(out)); err == nil {
		if err := os.WriteFile(index, own, 0o600); err != nil {
			return "", nil, err
		}
		// keep the index's own time: git rehashes a file changed in the same tick as the index was written ("racily
		// clean") only by comparing with it, and a copy dated now would hide such an edit behind its unchanged stat
		if st, err := os.Stat(gitPath(out)); err == nil {
			if err := os.Chtimes(index, st.ModTime(), st.ModTime()); err != nil {
				return "", nil, err
			}
		}
	}
	o := gitx.Opts{Env: []string{"GIT_INDEX_FILE=" + index}}
	if ok, out := gitx.GitOpts(o, "-c", "advice.addEmbeddedRepo=false", "add", "-A", "--", "."); !ok {
		return "", nil, errors.New(out)
	}
	ok, out := gitx.GitOpts(o, "write-tree")
	if !ok {
		return "", nil, errors.New(out)
	}
	tree := strings.TrimSpace(out)
	// against the index just written: tracked files never count as ignored, whatever the rules say
	ok, out = gitx.GitOpts(o, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory", "--", ".")
	if !ok {
		return "", nil, errors.New(out)
	}
	var ignored []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			ignored = append(ignored, p)
		}
	}
	return tree, ignored, nil
}

// gitPath is a path git printed (relative to Root unless absolute).
func gitPath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(config.Root, p)
}

// diff is what changed between two trees, under Root (renames as a delete and an add; repos in subfolders skipped).
func diff(from, to string) ([]File, error) {
	ok, out := gitx.Git("diff-tree", "-r", "-z", "--no-renames", "--relative", from, to)
	if !ok {
		return nil, errors.New(out)
	}
	return parseRaw(out), nil
}

// parseRaw reads `git diff-tree -r -z` output: ":oldmode newmode oldsha newsha status\0path\0" per file.
func parseRaw(out string) []File {
	var files []File
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(meta) < 5 || meta[0] == "160000" || meta[1] == "160000" { // a repo in a subfolder
			continue
		}
		change := "modified"
		switch meta[4] {
		case "A":
			change = "added"
		case "D":
			change = "deleted"
		}
		files = append(files, File{Path: fields[i+1], Change: change})
	}
	return files
}

// checkoutFrom writes paths (relative to Root) back as tree has them, through a private index.
func checkoutFrom(tree string, paths []string) error {
	dir, err := os.MkdirTemp("", "drawa-checkpoint-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	o := gitx.Opts{Env: []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}}
	if ok, out := gitx.GitOpts(o, "read-tree", tree); !ok {
		return errors.New(out)
	}
	var list bytes.Buffer
	for _, p := range paths {
		if _, err := config.Inside(filepath.Dir(p)); err != nil {
			return err
		}
		list.WriteString(p + "\x00")
	}
	o.Stdin = list.String()
	if ok, out := gitx.GitOpts(o, "checkout-index", "-f", "-z", "--stdin"); !ok {
		return errors.New(out)
	}
	return nil
}

// remove deletes a file the turn added. Its folder is checked to be inside Root (not the file itself: a symlink the
// agent made is removed, never what it points to).
func remove(rel string) error {
	dir, err := config.Inside(filepath.Dir(filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(dir, filepath.Base(rel)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
