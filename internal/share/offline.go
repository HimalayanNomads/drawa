package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"drawa/internal/config"
	"drawa/internal/procx"
)

// The guest's side of an offline handoff. The snapshot is unpacked into its own folder under OfflineDir, made a git
// repository with one commit (the host's files as they were), and a card is bound to that folder: its agent works
// there with its own tools, needing nothing from the host. Later, connected to the host again, the guest sends
// what changed since that commit back as proposals, which the host's guard and approval settings handle like any
// other edit.

// OfflineDir is where offline handoffs are kept (~/.drawa/handoffs); tests point it elsewhere.
var OfflineDir = func() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".drawa", "handoffs")
}

var handoffIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

const maxOfflineParts = 512 // 256 MB compressed: far past maxSnapshotBytes, so a host can't fill the disk

// OfflineWork is one offline handoff on the guest's machine (meta.json beside its project folder).
type OfflineWork struct {
	ID      string   `json:"id"`
	Card    string   `json:"card"` // the card bound to the folder
	Project string   `json:"project"`
	Host    string   `json:"host"` // whose project it is (Host.ID): the only host its changes go back to
	Dir     string   `json:"dir"`  // the unpacked project
	Base    string   `json:"base"` // the commit holding the snapshot as received
	Head    string   `json:"head,omitempty"`
	Branch  string   `json:"branch,omitempty"`
	Brief   string   `json:"brief"`
	Skipped []string `json:"skipped,omitempty"`
	Created int64    `json:"created"`

	Sent map[string][]string `json:"sent,omitempty"` // by path: the hashes of the versions already sent back
}

var (
	offlineMu sync.Mutex // the meta.json files
	unpackMu  sync.Mutex // one copy unpacked at a time
)

func readOffline(id string) (*OfflineWork, bool) {
	raw, err := os.ReadFile(filepath.Join(OfflineDir(), id, "meta.json"))
	var work OfflineWork
	if err != nil || json.Unmarshal(raw, &work) != nil || work.ID != id {
		return nil, false
	}
	return &work, true
}

// updateOffline changes a copy's record as it is now: a send and an Open can overlap, and neither may undo the other.
func updateOffline(id string, change func(*OfflineWork)) (*OfflineWork, error) {
	offlineMu.Lock()
	defer offlineMu.Unlock()
	work, ok := readOffline(id)
	if !ok {
		return nil, errors.New("no such offline handoff on this machine")
	}
	change(work)
	return work, saveOffline(work)
}

// TakeOffline fetches an offline handoff's snapshot from the host and unpacks it for card.
func (l *Link) TakeOffline(ctx context.Context, id, card string) (*OfflineWork, error) {
	if !handoffIDRe.MatchString(id) {
		return nil, errors.New("bad handoff id")
	}
	taken := func() { // not on ctx, the page's request: it may reload while this unpacks, and the host would stay online for nothing
		ctx, cancel := context.WithTimeout(l.ctx, 30*time.Second)
		defer cancel()
		l.CallRaw(ctx, "handoff_taken", map[string]any{"id": id}) // unheard, the host offers it again
	}
	for _, work := range OfflineWorks() {
		if work.ID == id && work.Host == l.Host {
			taken()
			l.Handled(id, "") // or the page would offer it again on every reload
			return nil, errors.New("this copy is already on this machine: open it from Multiplayer")
		}
	}
	var archive bytes.Buffer
	for part, parts := 1, 1; part <= parts; part++ {
		answer, failed := l.CallRaw(ctx, "handoff_snapshot", map[string]any{"id": id, "part": part})
		if failed {
			return nil, errors.New(answer)
		}
		got, total, data, err := ParseSnapshotPart(answer)
		if err != nil {
			return nil, err
		}
		if got != part || total > maxOfflineParts {
			return nil, errors.New("the host's snapshot came out of order or too big")
		}
		parts = total
		archive.Write(data)
	}
	work, err := unpackOffline(archive.Bytes(), id, card, l.Host)
	if err == nil {
		taken()
		l.Handled(id, card) // here, not when the page says so: it may be reloading
	}
	return work, err
}

func unpackOffline(archive []byte, id, card, host string) (*OfflineWork, error) {
	root := filepath.Join(OfflineDir(), id)
	dir := filepath.Join(root, "project")
	unpackMu.Lock()
	defer unpackMu.Unlock()
	if _, err := os.Stat(filepath.Join(root, "meta.json")); err == nil {
		return nil, errors.New("this handoff was already taken on this machine")
	}
	os.RemoveAll(root) // Drawa stopped while unpacking it: the record is written last, so nobody worked in there
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	fail := func(err error) (*OfflineWork, error) {
		os.RemoveAll(root)
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fail(errors.New("the host's snapshot isn't a gzip archive"))
	}
	var info SnapshotInfo
	var brief, transcript []byte
	var refused []string
	written := int64(0)
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(fmt.Errorf("the host's snapshot is damaged: %v", err))
		}
		if header.Typeflag != tar.TypeReg || header.Size > maxSnapshotFile+1<<20 {
			continue // only plain files: no links, devices or folders that could point outside
		}
		if written += header.Size; written > maxSnapshotBytes+4<<20 {
			return fail(errors.New("the host's snapshot is too big"))
		}
		data, err := io.ReadAll(io.LimitReader(tr, header.Size))
		if err != nil {
			return fail(err)
		}
		switch name := header.Name; {
		case name == SnapshotManifest:
			if json.Unmarshal(data, &info) != nil {
				return fail(errors.New("the host's snapshot manifest is damaged"))
			}
		case name == "brief.md":
			brief = data
		case name == "transcript.md":
			transcript = data
		case strings.HasPrefix(name, "files/"):
			rel, ok := safeRel(strings.TrimPrefix(name, "files/"))
			if !ok || matchAny(BuiltinDeny, rel, true) || matchAny(BuiltinWriteDeny, rel, true) || foldName(path.Base(rel)) == "head" {
				// (HEAD makes a folder a git repository, whose config can run programs)
				refused = append(refused, rel)
				continue // the host's agent and editor config would run its hooks and servers on this machine
			}
			abs := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
				return fail(err)
			}
			mode := os.FileMode(0o600)
			if header.Mode&0o100 != 0 {
				mode = 0o700
			}
			if err := os.WriteFile(abs, data, mode); err != nil {
				return fail(err)
			}
		}
	}
	if info.Handoff != id {
		return fail(errors.New("the host's snapshot is for another handoff"))
	}
	// the conversation and brief sit where the agent was told to look; .drawa stays out of the commit
	handoffDir := filepath.Join(dir, ".drawa", "handoff")
	os.MkdirAll(handoffDir, 0o700)
	os.WriteFile(filepath.Join(handoffDir, "brief.md"), brief, 0o600)
	os.WriteFile(filepath.Join(handoffDir, "transcript.md"), transcript, 0o600)
	os.WriteFile(filepath.Join(dir, ".drawa", ".gitignore"), []byte("*\n"), 0o600)
	base, err := commitSnapshot(dir, info)
	if err != nil {
		return fail(err)
	}
	work := &OfflineWork{
		ID: id, Card: card, Host: host, Project: cleanName(info.Project), Dir: dir, Base: base, Head: info.Head, Branch: info.Branch,
		Brief: string(brief), Skipped: append(info.Skipped, refused...), Created: time.Now().Unix(),
	}
	if err := saveOffline(work); err != nil {
		return fail(err)
	}
	return work, nil
}

// safeRel accepts a relative slash path with no "..", no absolute start and nothing git would treat as its own.
func safeRel(name string) (string, bool) {
	if name == "" || strings.ContainsAny(name, "\\\x00") || path.IsAbs(name) {
		return "", false
	}
	clean := path.Clean(name)
	if clean != name || clean == "." || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", false
	}
	for _, part := range strings.Split(clean, "/") {
		if strings.EqualFold(part, ".git") {
			return "", false
		}
	}
	return clean, true
}

func gitIn(dir string, args ...string) (string, error) { return gitEnv(dir, nil, args...) }

func gitEnv(dir string, env []string, args ...string) (string, error) {
	argv := append([]string{"git", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "core.quotepath=off",
		// the guest's own line-end settings would change what is stored, and so every hash the host checks
		"-c", "core.autocrlf=false", "-c", "core.attributesFile=/dev/null",
		// and their personal ignore list would leave new files out of what goes back
		"-c", "core.excludesFile=/dev/null",
		"-c", "user.name=Drawa", "-c", "user.email=drawa@localhost"}, args...)
	result, err := procx.RunLimitIn(dir, gitTimeout*4, 64<<20, "", env, argv...)
	if err != nil {
		return "", err
	}
	if result.Code != 0 {
		return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(limitText(result.Stderr, 500)))
	}
	return result.Stdout, nil
}

func commitSnapshot(dir string, info SnapshotInfo) (string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", errors.New("git is needed for an offline handoff")
	}
	if _, err := gitIn(dir, "init", "-q"); err != nil {
		return "", err
	}
	// -f: a file the host tracks although its .gitignore matches it belongs in the commit too
	if _, err := gitIn(dir, "add", "-A", "-f", "--", ".", ":(exclude).drawa"); err != nil {
		return "", err
	}
	message := "Snapshot of " + cleanName(info.Project) + " from the host"
	if info.Head != "" {
		message += " (host commit " + limitText(info.Head, 12) + ", uncommitted changes included)"
	}
	if _, err := gitIn(dir, "commit", "-q", "--allow-empty", "-m", message); err != nil {
		return "", err
	}
	head, err := gitIn(dir, "rev-parse", "HEAD")
	return strings.TrimSpace(head), err
}

func saveOffline(work *OfflineWork) error {
	raw, _ := json.MarshalIndent(work, "", "  ")
	meta := filepath.Join(filepath.Dir(work.Dir), "meta.json")
	if err := os.WriteFile(meta+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(meta+".new", meta) // a card starting meanwhile reads which folder it works in from it
}

// OfflineWorks lists this machine's offline handoffs, newest first.
func OfflineWorks() []*OfflineWork {
	offlineMu.Lock()
	defer offlineMu.Unlock()
	entries, _ := os.ReadDir(OfflineDir())
	var works []*OfflineWork
	for _, entry := range entries {
		if work, ok := readOffline(entry.Name()); ok {
			works = append(works, work)
		}
	}
	for i := 1; i < len(works); i++ {
		for j := i; j > 0 && works[j].Created > works[j-1].Created; j-- {
			works[j], works[j-1] = works[j-1], works[j]
		}
	}
	return works
}

// OfflineCardDir is the folder a card bound to an offline handoff works in ("": not one).
func OfflineCardDir(card string) string {
	if card == "" {
		return ""
	}
	for _, work := range OfflineWorks() {
		if work.Card == card {
			return work.Dir
		}
	}
	return ""
}

// OfflineChange is one file the guest changed in an offline handoff, as a proposal for the host.
type OfflineChange struct {
	Path     string `json:"path"`
	BaseHash string `json:"baseHash"` // "" for a new file
	Diff     string `json:"diff"`
	ByHand   bool   `json:"byHand,omitempty"`  // nor carry this change (a binary or empty file, one that isn't UTF-8, a link): listed too
	ExecBit  bool   `json:"execBit,omitempty"` // goes as a proposal, which leaves out that it can (or can't) be run now
	Deleted  bool   `json:"deleted,omitempty"` // proposals can't delete: listed for the host to do by hand
	data     []byte // the file as Diff leaves it: the guest's agent may write to it again before it goes
}

// Changes are the files that differ from the snapshot as received, committed or not. A throwaway index lets new
// files show up without touching the guest's own index.
func (work *OfflineWork) Changes() ([]OfflineChange, error) {
	scratch, err := os.CreateTemp("", "drawa-index-")
	if err != nil {
		return nil, err
	}
	scratch.Close()
	os.Remove(scratch.Name()) // git makes it; an empty file isn't an index
	defer os.Remove(scratch.Name())
	env := append(os.Environ(), "GIT_INDEX_FILE="+scratch.Name())
	// from the snapshot, so its tracked-but-ignored files stay tracked here
	if _, err := gitEnv(work.Dir, env, "read-tree", work.Base); err != nil {
		return nil, err
	}
	others, err := gitEnv(work.Dir, env, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var changes []OfflineChange
	add := []string{"add", "-A", "--", "."}
	for _, name := range strings.Split(others, "\x00") {
		if strings.HasSuffix(name, "/") { // a repository cloned or made in the copy: git can't add its files
			changes = append(changes, OfflineChange{Path: name, ByHand: true})
			add = append(add, ":(exclude,literal)"+strings.TrimSuffix(name, "/"))
		}
	}
	if _, err := gitEnv(work.Dir, env, add...); err != nil {
		return nil, err
	}
	// ":<old mode> <new mode> <old id> <new id> <status>", then the path
	out, err := gitEnv(work.Dir, env, "diff", "--cached", "--raw", "-z", "--no-renames", work.Base)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		about, rel := strings.Fields(fields[i]), fields[i+1]
		if len(about) != 5 {
			return nil, errors.New("git's list of changes can't be read")
		}
		oldMode, newMode, status := strings.TrimPrefix(about[0], ":"), about[1], about[4]
		const file, script = "100644", "100755"
		if status != "D" && newMode != file && newMode != script { // a link, or a repository
			changes = append(changes, OfflineChange{Path: rel, ByHand: true})
			continue
		}
		change := OfflineChange{Path: rel, ExecBit: status != "D" && (oldMode == script) != (newMode == script)}
		if status != "A" {
			before, err := gitIn(work.Dir, "show", work.Base+":"+rel)
			if err != nil {
				return nil, err
			}
			change.BaseHash = HashBytes([]byte(before))
		}
		if status == "D" {
			change.Deleted = true
			changes = append(changes, change)
			continue
		}
		// literally: a name like [id].tsx is also a pattern, one that matches i.tsx
		diff, err := gitEnv(work.Dir, append(env, "GIT_LITERAL_PATHSPECS=1"), "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-color", work.Base, "--", rel)
		if err != nil {
			return nil, err
		}
		at := strings.Index(diff, "\n@@")
		if at < 0 {
			change.ByHand = true
			changes = append(changes, change)
			continue
		}
		from := "a/" + rel
		if status == "A" {
			from = "/dev/null"
		}
		change.Diff = "--- " + from + "\n+++ b/" + rel + diff[at:]
		change.ByHand = !utf8.ValidString(change.Diff) // it travels as JSON, which would replace those bytes
		now, err := gitEnv(work.Dir, env, "show", ":"+rel)
		if err != nil {
			return nil, err
		}
		change.data = []byte(now)
		changes = append(changes, change)
	}
	return changes, nil
}

var sha256Re = regexp.MustCompile(`sha256:? ([0-9a-f]{64})`)

// hostHash asks the host for a file's hash now ("": it has no such file, or the guest may not read it).
func (l *Link) hostHash(ctx context.Context, rel string) (string, error) {
	text, failed := l.CallRaw(ctx, "read_file", map[string]any{"path": rel, "limit": 1.0})
	for failed && text == ErrRateLimited.Error() && ctx.Err() == nil { // one call a file: a big return outruns the limit
		select {
		case <-ctx.Done():
		case <-time.After(returnRetry):
		}
		text, failed = l.CallRaw(ctx, "read_file", map[string]any{"path": rel, "limit": 1.0})
	}
	if m := sha256Re.FindStringSubmatch(text); m != nil {
		return m[1], nil
	}
	nothing := func(err error) bool { return text == err.Error() } // the host has no file there for this guest
	if failed && !slices.ContainsFunc([]error{errNoFile, errNotFile, errNotRegular, errTooLarge, ErrOutside, ErrDenied, ErrNotAllowed}, nothing) {
		return "", fmt.Errorf("couldn't ask the host about %s: %s", rel, text)
	}
	return "", nil
}

// sentFile is where a returned version of a file is kept, by its hash.
func (work *OfflineWork) sentFile(hash string) string {
	return filepath.Join(filepath.Dir(work.Dir), "sent", hash)
}

// sinceSent is Changes with every file the host already took from an earlier return diffed against that version
// instead of the snapshot's: what the host has now is what this guest sent, so the next change builds on it.
func (l *Link) sinceSent(ctx context.Context, work *OfflineWork) ([]OfflineChange, error) {
	changes, err := work.Changes()
	if err != nil || len(work.Sent) == 0 {
		return changes, err
	}
	var out []OfflineChange
	for _, change := range changes {
		if len(work.Sent[change.Path]) == 0 {
			out = append(out, change)
		}
	}
	paths := make([]string, 0, len(work.Sent))
	for rel := range work.Sent {
		paths = append(paths, rel)
	}
	sortStrings(paths)
	now := map[string]OfflineChange{}
	for _, change := range changes {
		now[change.Path] = change
	}
	for _, rel := range paths {
		if now[rel].ByHand { // a link or a repository by now
			out = append(out, now[rel])
			continue
		}
		hash, err := l.hostHash(ctx, rel)
		if err != nil {
			return nil, err
		}
		var base []byte
		if contains(work.Sent[rel], hash) {
			base, err = os.ReadFile(work.sentFile(hash))
		}
		if base == nil || err != nil { // not one of ours: rejected, still waiting, or the host changed it since
			if change, changed := now[rel]; changed {
				out = append(out, change)
			}
			continue
		}
		data := now[rel].data // as git has it; a file it doesn't list is as in the snapshot, or ignored by now
		if data == nil && !now[rel].Deleted {
			data, err = work.readOwn(rel)
		}
		switch {
		case now[rel].Deleted:
			out = append(out, now[rel])
		case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.EISDIR): // (a folder now)
			out = append(out, OfflineChange{Path: rel, Deleted: true})
		case err != nil:
			return nil, err
		case !bytes.Equal(data, base):
			diff := resultDiff(rel, string(base), string(data), true)
			out = append(out, OfflineChange{Path: rel, BaseHash: hash, Diff: diff, ByHand: diff == "" || binary(data) || !utf8.ValidString(diff), ExecBit: now[rel].ExecBit, data: data})
		case now[rel].ExecBit: // the host has the text, but an edit can't carry the bit
			out = append(out, OfflineChange{Path: rel, ByHand: true, ExecBit: true})
		}
	}
	return out, nil
}

// readOwn reads a file of the copy, never through a link: a folder swapped for one leads to files that aren't the
// host's to see. Behind a link it counts as gone.
func (work *OfflineWork) readOwn(rel string) ([]byte, error) {
	at := work.Dir
	for _, name := range strings.Split(rel, "/") {
		at = filepath.Join(at, name)
		info, err := os.Lstat(at)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, os.ErrNotExist
		}
	}
	return os.ReadFile(at)
}

// keepSent remembers the version of each file that is about to go (sinceSent).
func (work *OfflineWork) keepSent(changes []OfflineChange) error {
	if err := os.MkdirAll(filepath.Join(filepath.Dir(work.Dir), "sent"), 0o700); err != nil {
		return err
	}
	sent := map[string]string{}
	for _, change := range changes {
		if change.Deleted || change.ByHand {
			continue
		}
		hash := HashBytes(change.data)
		if err := os.WriteFile(work.sentFile(hash), change.data, 0o600); err != nil {
			return err
		}
		sent[change.Path] = hash
	}
	_, err := updateOffline(work.ID, func(now *OfflineWork) {
		if now.Sent == nil {
			now.Sent = map[string][]string{}
		}
		for rel, hash := range sent {
			if !contains(now.Sent[rel], hash) {
				now.Sent[rel] = append(now.Sent[rel], hash)
			}
		}
	})
	return err
}

var (
	returnRetry = 5 * time.Second
	returnPace  = time.Second // between two returned files: half the calls a guest gets by default
)

// linkEndedText: the link ended (left, joined again, or ended by the host) with files still to go or undecided.
const linkEndedText = "the connection ended before the host took it: join again and send the changes back once more"

var undecidedRe = regexp.MustCompile(`^proposal (p-[0-9a-f]+) for `)

// returnedLine tells the page how the host decided one file of an offline handoff.
func returnedLine(handoff string, event Event) map[string]any {
	text := "the host rejected it"
	if event.State != StateRejected {
		text = event.State
	}
	if event.Reason != "" {
		text += ": " + event.Reason
	}
	return map[string]any{"type": "offline-return", "id": handoff, "path": event.Path, "failed": event.State != StateApproved, "text": cleanItem(text)}
}

// awaitDecision reports a returned file's decision to the page when it comes (or now, if it came first).
func (l *Link) awaitDecision(proposal, handoff string) {
	l.mu.Lock()
	event, decided := l.decided[proposal]
	if decided {
		delete(l.decided, proposal)
	} else {
		l.sentBack[proposal] = handoff
	}
	l.mu.Unlock()
	if decided {
		l.feed.Push(returnedLine(handoff, event))
	}
}

// OpenOffline binds an offline copy to another card (the one it had was closed) and returns the copy with its newest
// conversation's transcript id ("": none yet).
func OpenOffline(id, card string) (*OfflineWork, string, error) {
	if !handoffIDRe.MatchString(id) {
		return nil, "", errors.New("bad handoff id")
	}
	work, err := updateOffline(id, func(work *OfflineWork) { work.Card = card })
	if err != nil {
		return nil, "", err
	}
	dir, err := filepath.EvalSymlinks(work.Dir)
	if err != nil {
		return nil, "", err
	}
	sid, newest := "", time.Time{}
	transcripts, _ := filepath.Glob(filepath.Join(config.SessionsOf(dir), "*.jsonl"))
	for _, file := range transcripts {
		if info, err := os.Stat(file); err == nil && info.ModTime().After(newest) {
			sid, newest = strings.TrimSuffix(filepath.Base(file), ".jsonl"), info.ModTime()
		}
	}
	return work, sid, nil
}

// ReturnOffline sends an offline handoff's changes to the host as proposals, one per file, and returns at once:
// each proposal waits for the host's decision in the background, and its outcome reaches the page as a guest event
// ("offline-return"). One the host has no room for yet (the rate limit, too many edits waiting) goes again until it
// has, unless a later send of the same file replaces it.
func (l *Link) ReturnOffline(ctx context.Context, work *OfflineWork) (sent, deleted, byHand []string, err error) {
	if work.Host != l.Host {
		return nil, nil, nil, fmt.Errorf("this work is from another host's project (%s): connect to that one to send it back", work.Project)
	}
	changes, err := l.sinceSent(ctx, work)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := work.keepSent(changes); err != nil {
		return nil, nil, nil, err
	}
	for _, change := range changes {
		if change.Deleted {
			deleted = append(deleted, change.Path)
			continue
		}
		if change.ByHand {
			byHand = append(byHand, change.Path)
			continue
		}
		if change.ExecBit {
			byHand = append(byHand, change.Path+" (its executable bit)")
		}
		sent = append(sent, change.Path)
		key := work.ID + "/" + change.Path
		l.mu.Lock()
		l.returns[key]++
		turn := l.returns[key]
		l.mu.Unlock()
		go func(change OfflineChange) {
			var text string
			var failed bool
			for {
				// one file starts at a time, and one the host has no room for holds up the rest: hundreds of them asking
				// again each would use up the calls the guest's agent needs
				l.returning.Lock()
				next := sync.OnceFunc(l.returning.Unlock)
				l.mu.Lock()
				replaced := l.returns[key] != turn
				l.mu.Unlock()
				if replaced {
					next()
					return
				}
				if l.ctx.Err() != nil {
					next()
					failed = true
					break
				}
				pace := time.AfterFunc(returnPace, next) // the call itself lasts until the host decides
				ctx, cancel := context.WithTimeout(l.ctx, decisionWait+time.Minute)
				text, failed = l.CallRaw(ctx, "propose_edit", map[string]any{"path": change.Path, "diff": change.Diff, "baseHash": change.BaseHash})
				cancel()
				if !failed || (text != ErrRateLimited.Error() && text != errTooManyEdits.Error()) {
					break
				}
				pace.Stop()
				select {
				case <-l.ctx.Done():
				case <-time.After(returnRetry):
				}
				next()
			}
			if failed && l.ctx.Err() != nil {
				text = linkEndedText
			}
			if m := undecidedRe.FindStringSubmatch(text); m != nil && !failed {
				l.awaitDecision(m[1], work.ID)
				return
			}
			l.feed.Push(map[string]any{"type": "offline-return", "id": work.ID, "path": change.Path, "failed": failed, "text": limitText(text, 500)})
		}(change)
	}
	return sent, deleted, byHand, nil
}
