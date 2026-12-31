package share

import (
	"bytes"
	"cmp"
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
	"slices"
	"strings"
	"sync"
	"time"

	"drawa/internal/procx"
)

// A proposed edit's states. checking -> pending -> approved | rejected | bounced. Bounced means it can't apply any
// more (the file changed under it, another edit on the same base won, or its guest was removed): the guest re-reads
// and redoes it.
const (
	StateChecking = "checking"
	StatePending  = "pending"
	StateApproved = "approved"
	StateRejected = "rejected"
	StateBounced  = "bounced"
)

// relayedWait is decisionWait for a guest on WebRTC (see proposeEdit).
var relayedWait = 3 * time.Second

const (
	maxDiff         = 1 << 20
	maxEditedFile   = 4 << 20
	decisionWait    = 4 * time.Minute // propose_edit waits this long for the host before answering "pending"
	maxCheckFiles   = 20_000
	maxCheckBytes   = 512 << 20
	maxKeptDecided  = 200
	checkOutputTail = 8 << 10
	maxOpenPerGuest = 100 // a guest's edits waiting at once: each holds its file in memory
	maxCheckRuns    = 2   // proposals checked at once: each is a copy of the project and a sandboxed run
)

// proposalState is the Host's open and recent edits.
type proposalState struct {
	proposed  int // how many there have been
	proposals map[string]*Proposal
	edits     sync.Mutex // one approval, or one command's changes, is written at a time
	checkRuns chan struct{}
}

func init() {
	tools["propose_edit"] = func(ctx context.Context, c *call, a map[string]any) error { return c.proposeEdit(ctx, a) }
	onNewHost = append(onNewHost, func(h *Host) {
		h.proposals, h.checkRuns = map[string]*Proposal{}, make(chan struct{}, maxCheckRuns)
	})
	onKick = append(onKick, func(h *Host, guest string) {
		for _, p := range h.proposals {
			if p.Guest == guest && !p.writing {
				p.decide(StateBounced, "the guest was removed from the session")
			}
		}
	})
}

var errTooManyEdits = fmt.Errorf("%d of your edits are waiting for the host already: wait for some to be decided", maxOpenPerGuest)

// CheckResult is one configured check run on a temp copy of the project with the edit applied.
type CheckResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
}

// Proposal is a guest's edit waiting for the host. Nothing reaches the file until the host approves it.
type Proposal struct {
	ID         string        `json:"id"`
	Guest      string        `json:"guest"`
	GuestName  string        `json:"guestName"`
	Path       string        `json:"path"`
	BaseHash   string        `json:"baseHash"`
	Diff       string        `json:"diff"`
	State      string        `json:"state"`
	Reason     string        `json:"reason,omitempty"`
	Checks     []CheckResult `json:"checks,omitempty"`
	Created    int64         `json:"created"`
	Decided    int64         `json:"decided,omitempty"`
	NewHash    string        `json:"newHash,omitempty"`
	By         string        `json:"by,omitempty"`         // who approved it: ByHost, ByReviewer or ByAll
	Review     string        `json:"review,omitempty"`     // Auto: what the host's agent made of it
	ReviewNote string        `json:"reviewNote,omitempty"` // its reason, or why it couldn't review
	LeadsTo    string        `json:"leadsTo,omitempty"`    // the file approving writes, when Path is a link to it
	Steers     bool          `json:"steers,omitempty"`     // it changes what the host's agents, CI or build do

	writing bool            // approved, its file being written: too late to bounce
	n       int             // counts up: the order they came in
	content []byte          // the file as it will be written
	done    chan struct{}   // closed once decided
	real    string          // where Path leads once links are followed: what approving writes
	mode    string          // the guest's approval mode when it proposed this: the only one it's decided under
	ctx     context.Context // the guest's: its checks stop when the guest is kicked
}

func (p *Proposal) public() Proposal {
	out := *p
	out.content, out.done = nil, nil
	return out
}

// Proposal is one edit whole, with the diff State leaves out.
func (h *Host) Proposal(id string) (Proposal, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.proposals[id]
	if p == nil {
		return Proposal{}, false
	}
	return p.public(), true
}

// decide moves a proposal to a final state. Callers hold h.mu.
func (p *Proposal) decide(state, reason string) {
	if p.State != StatePending && p.State != StateChecking {
		return
	}
	p.State, p.Reason, p.Decided = state, reason, time.Now().Unix()
	p.content = nil // up to 4 MB, and the decided ones are kept a while for the panel
	close(p.done)
}

// proposeEdit: a guest's unified diff against the file as it was when they read it (baseHash; "" for a new file).
// A stale base is refused now; otherwise the diff is applied in memory, checked, shown to the host, and the call
// waits for the host's decision (up to decisionWait).
func (c *call) proposeEdit(ctx context.Context, args map[string]any) error {
	diff, base := str(args, "diff"), strings.ToLower(strings.TrimSpace(str(args, "baseHash")))
	if diff == "" || len(diff) > maxDiff {
		return errors.New("diff is required (a unified diff of one file, at most 1MB)")
	}
	abs, rel, realRel, err := c.host.guard.Paths(c.role, str(args, "path"), true)
	if err != nil {
		return err
	}
	current, exists, err := readCurrent(abs)
	if err != nil {
		return err
	}
	switch {
	case exists && base != HashBytes(current):
		return ErrStale
	case !exists && base != "":
		return fmt.Errorf("%s doesn't exist on the host any more: %w", rel, ErrStale)
	}
	if exists && binary(current) {
		return errors.New("binary files can't be edited through a diff")
	}
	next, err := ApplyPatch(string(current), diff)
	if err != nil {
		return err
	}
	if next == string(current) {
		return errors.New("the diff changes nothing")
	}
	if binary([]byte(next)) {
		return errors.New("the edit would make this a binary file, which can't be reviewed as a diff")
	}
	if len(next) > maxEditedFile {
		return errors.New("the edited file would be over 4MB")
	}
	// the host and its reviewer see what will be written, not the guest's patch: a patch can say one thing in its
	// context lines and apply as another (fuzz, a misleading header), so the diff is made again from the result
	shown := resultDiff(rel, string(current), next, exists)
	if shown == "" {
		return errors.New("the host couldn't make a diff of that edit to review (too big?): split it into smaller ones")
	}
	p := &Proposal{
		ID: "p-" + randomHex(6), Guest: c.guest.ID, GuestName: c.guest.Name, Path: rel, BaseHash: base,
		Diff:  shown,
		State: StatePending, Created: time.Now().Unix(), content: []byte(next), done: make(chan struct{}),
		real: realRel, ctx: c.guest.ctx, // not the call's: checks go on after propose_edit answers "pending"
	}
	if realRel != rel {
		p.LeadsTo = realRel
	}
	p.Steers = c.host.guard.asks(rel, realRel)
	checks := c.host.guard.config().Checks
	if len(checks) > 0 {
		p.State = StateChecking
	}
	h := c.host
	h.mu.Lock()
	if h.guests[c.guest.ID] != c.guest { // kicked after its token checked out: nothing of it lands in the panel
		h.mu.Unlock()
		return ErrUnknown
	}
	open, again := 0, false
	for _, other := range h.proposals {
		if other.Guest == c.guest.ID && (other.State == StatePending || other.State == StateChecking) {
			open++
			if other.Path == rel && other.BaseHash == base && bytes.Equal(other.content, p.content) {
				p, again = other, true // sent again while it waits: one edit, one decision
			}
		}
	}
	if !again && open >= maxOpenPerGuest {
		h.mu.Unlock()
		return errTooManyEdits
	}
	// a guest on WebRTC holds one of the host page's few connections for as long as this call runs (its relay is a
	// fetch): it hears "pending" soon, and the decision as an event, so its edits can't block the host's own requests
	wait := decisionWait
	if c.guest.Transport == "webrtc" {
		wait = relayedWait
	}
	if !again {
		h.proposed++
		p.n, p.mode = h.proposed, c.guest.Approval
		h.proposals[p.ID] = p
		h.trimDecided()
		if len(checks) == 0 {
			h.readyLocked(p)
		}
		h.changed()
	}
	h.mu.Unlock()
	if len(checks) > 0 && !again {
		h.spawn(func() { h.runChecks(p, checks) })
	}
	select {
	case <-p.done:
	case <-ctx.Done():
	case <-time.After(wait):
	case <-h.stopped:
	}
	h.mu.Lock()
	state, reason, newHash, by, failed := p.State, p.Reason, p.NewHash, p.By, failedCheck(p)
	h.mu.Unlock()
	switch state {
	case StateApproved:
		how := "approved"
		switch by {
		case ByReviewer:
			how = "approved by the host's reviewer"
		case ByAll:
			how = "approved automatically"
		}
		if failed != "" {
			how += " (but the check " + failed + " failed on it: fix that next)"
		}
		return c.say(fmt.Sprintf("%s and written: %s (proposal %s). New sha256: %s\n", how, rel, p.ID, newHash))
	case StateRejected:
		return fmt.Errorf("the host rejected proposal %s for %s%s", p.ID, rel, suffix(reason))
	case StateBounced:
		return fmt.Errorf("proposal %s for %s bounced%s: read the file again and redo the edit", p.ID, rel, suffix(reason))
	}
	return c.say(fmt.Sprintf("proposal %s for %s is %s: the host hasn't decided yet. Go on with other work; you'll be told when it's decided (a later tool result will say so).\n", p.ID, rel, state))
}

// resultDiff is a unified diff from current to next, made by git so it shows exactly what approving writes. ""
// when git can't make one (too long, binary): there's then nothing the host could judge.
func resultDiff(rel, current, next string, exists bool) string {
	dir, err := os.MkdirTemp("", "drawa-diff-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	before, after := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if os.WriteFile(before, []byte(current), 0o600) != nil || os.WriteFile(after, []byte(next), 0o600) != nil {
		return ""
	}
	result, err := procx.RunLimitIn(dir, gitTimeout, maxDiff, "", nil, "git", "-c", "color.ui=never",
		// the host's own settings would hide line ends that change
		"-c", "core.autocrlf=false", "-c", "core.attributesFile=/dev/null", "diff",
		"--no-index", "--no-ext-diff", "--no-textconv", "--no-color", "-U3", "--", "a", "b")
	if err != nil || result.Code != 1 || result.Truncated { // --no-index exits 1 when the files differ
		return ""
	}
	at := strings.Index(result.Stdout, "\n@@")
	if at < 0 {
		return ""
	}
	from := "a/" + rel
	if !exists {
		from = "/dev/null"
	}
	return "--- " + from + "\n+++ b/" + rel + result.Stdout[at:]
}

func suffix(reason string) string {
	if reason == "" {
		return ""
	}
	return ": " + reason
}

func readCurrent(abs string) ([]byte, bool, error) {
	info, err := os.Stat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("not a regular file")
	}
	if info.Size() > maxEditedFile {
		return nil, false, errors.New("file too large to edit through a diff")
	}
	data, err := os.ReadFile(abs)
	return data, true, err
}

// trimDecided keeps at most maxKeptDecided decided proposals for the panel's history. Callers hold h.mu.
func (h *Host) trimDecided() {
	var decided []*Proposal
	for _, p := range h.proposals {
		if p.Decided != 0 {
			decided = append(decided, p)
		}
	}
	if len(decided) <= maxKeptDecided {
		return
	}
	sortProposals(decided)
	for _, p := range decided[maxKeptDecided:] {
		delete(h.proposals, p.ID)
	}
}

func sortProposals(list []*Proposal) {
	for i := 1; i < len(list); i++ { // newest first; small lists
		for j := i; j > 0 && list[j].Decided > list[j-1].Decided; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

// Decide is the host's Approve or Reject. Approving re-checks the base against the file now (the host's own agent
// may have changed it meanwhile), writes atomically, and bounces every other open edit made on the same base: the
// first approved edit wins.
func (h *Host) Decide(id string, approve bool) (Proposal, error) {
	return h.decide(id, approve, ByHost)
}

// decide is Decide on behalf of by: the host, or their approval mode (approval.go).
func (h *Host) decide(id string, approve bool, by string) (Proposal, error) {
	h.edits.Lock()
	defer h.edits.Unlock()
	h.mu.Lock()
	p := h.proposals[id]
	if p == nil {
		h.mu.Unlock()
		return Proposal{}, errors.New("no such proposal")
	}
	if p.State != StatePending {
		snapshot := p.public()
		h.mu.Unlock()
		return snapshot, fmt.Errorf("that edit is %s, not waiting for a decision", p.State)
	}
	guest, content := h.guests[p.Guest], p.content
	h.mu.Unlock()
	if !approve {
		return h.finish(p, StateRejected, "", nil), nil
	}
	if guest == nil {
		return h.finish(p, StateBounced, "the guest is no longer in the session", nil), nil
	}
	role, ok := h.guard.config().role(guest.Role)
	if !ok {
		return h.finish(p, StateBounced, "the guest's role is gone from share.json", nil), nil
	}
	abs, rel, realRel, err := h.guard.Paths(role, p.Path, true) // again: a link swapped in since the proposal, or new rules
	if err != nil {
		return h.finish(p, StateBounced, err.Error(), nil), nil
	}
	if p.real != "" && realRel != p.real {
		return h.finish(p, StateBounced, "a link in its path leads to another file than when it was proposed", nil), nil
	}
	current, exists, err := readCurrent(abs)
	if err != nil {
		return h.finish(p, StateBounced, err.Error(), nil), nil
	}
	if (exists && HashBytes(current) != p.BaseHash) || (!exists && p.BaseHash != "") {
		return h.finish(p, StateBounced, "the file changed on the host since the guest read it", nil), nil
	}
	steers := h.guard.asks(rel, realRel) // (may walk the project: not under the lock)
	h.mu.Lock()
	if by != ByHost { // a mode approving for the host: checked again now, against the file as it is
		why := heldBack(p, steers)
		if why == "" && (p.mode != modeFor(by) || guest.Approval != p.mode || h.guests[p.Guest] != guest) {
			why = "the guest's approval mode changed since it proposed this"
		}
		if why != "" {
			p.Review, p.ReviewNote = ReviewFlagged, why
			h.changed()
			snapshot := p.public()
			h.mu.Unlock()
			return snapshot, errors.New("left for the host: " + why)
		}
	}
	here := func() bool { return h.guests[p.Guest] == guest }
	if p.writing = here(); !p.writing {
		h.mu.Unlock()
		return h.finish(p, StateBounced, "the guest is no longer in the session", nil), nil
	}
	h.mu.Unlock()
	if err := writeEdit(abs, content); err != nil {
		h.mu.Lock()
		p.writing = false
		if by != ByHost { // nobody is there to read the error: it waits for the host, who should know why
			p.Review, p.ReviewNote = ReviewFlagged, oneLine("it was approved, but couldn’t be written: "+err.Error())
			h.changed()
		}
		stays := here()
		h.mu.Unlock()
		if !stays {
			h.finish(p, StateBounced, "the guest is no longer in the session", nil)
		}
		return Proposal{}, fmt.Errorf("couldn't write %s: %w", rel, err)
	}
	out := h.finish(p, StateApproved, "", func() {
		p.NewHash, p.By = HashBytes(content), by
		for _, other := range h.proposals { // the first approved edit wins; later ones on that base can't apply
			if other != p && other.Path == p.Path && other.BaseHash == p.BaseHash {
				if other.State == StatePending || other.State == StateChecking {
					other.decide(StateBounced, "another edit to this file was approved first")
					if g := h.guests[other.Guest]; g != nil {
						h.pushLocked(g, Event{Type: "proposal", Proposal: other.ID, Path: other.Path, State: other.State, Reason: other.Reason})
					}
				}
			}
		}
	})
	h.guard.Record(AuditEntry{Guest: p.Guest, Name: p.GuestName, Tool: "approve", Args: map[string]any{"proposal": p.ID, "path": p.Path, "by": by}, Bytes: len(content), Result: "ok"})
	h.fileChanged(rel)
	return out, nil
}

// finish decides p, runs also under the lock, tells its guest and the page.
func (h *Host) finish(p *Proposal, state, reason string, also func()) Proposal {
	h.mu.Lock()
	defer h.mu.Unlock()
	p.decide(state, reason)
	if also != nil {
		also()
	}
	if g := h.guests[p.Guest]; g != nil {
		h.pushLocked(g, Event{Type: "proposal", Proposal: p.ID, Path: p.Path, State: p.State, Reason: p.Reason, Hash: p.NewHash})
	}
	h.changed()
	return p.public()
}

// writeEdit writes an approved edit (a variable so a test can act while it does).
var writeEdit = writeAtomic

// writeAtomic replaces abs through a temp file in its folder, keeping an existing file's mode.
func writeAtomic(abs string, data []byte) error {
	mode, keep := os.FileMode(0o644), false // a new file's, less what the host's umask takes off
	if info, err := os.Stat(abs); err == nil {
		mode, keep = info.Mode().Perm(), true
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	tmp, err := os.OpenFile(filepath.Join(filepath.Dir(abs), ".drawa-edit-"+randomHex(8)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode&0o666|0o200)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil && keep {
		err = tmp.Chmod(mode)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), abs)
}

// Pending is the open proposals, oldest first.
func (h *Host) Pending() []Proposal {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Proposal
	for _, p := range h.proposals {
		if p.State == StatePending || p.State == StateChecking {
			out = append(out, p.public())
		}
	}
	slices.SortFunc(out, func(a, b Proposal) int { return cmp.Compare(a.n, b.n) })
	return out
}

/* ---------- checks on a temp copy ---------- */

// runChecks copies the project to a temp folder, applies the edit there, and runs each configured check in the
// sandbox with the copy mounted where the project is. Then the edit waits for the host.
// ponytail: the copy is O(project); a copy-on-write clone (reflink, overlayfs) would make big repos cheap.
func (h *Host) runChecks(p *Proposal, names []string) {
	select {
	case h.checkRuns <- struct{}{}:
	case <-p.done: // decided while it waited: bounced, its guest kicked
		return
	case <-h.stopped:
		return
	}
	h.mu.Lock()
	content, waiting := p.content, p.State == StateChecking
	h.mu.Unlock()
	var results []CheckResult
	if waiting {
		results = h.checkCopy(p, content, names)
	}
	<-h.checkRuns
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.State == StateChecking {
		p.Checks, p.State = results, StatePending
		h.readyLocked(p)
	}
	h.changed()
}

func (h *Host) checkCopy(p *Proposal, content []byte, names []string) []CheckResult {
	fail := func(output string) []CheckResult {
		var out []CheckResult
		for _, name := range names {
			out = append(out, CheckResult{Name: name, Output: output})
		}
		return out
	}
	if h.runner.Name() == "" {
		return fail("not run: " + errNoSandbox.Error())
	}
	dir, done, err := h.editedCopy(p, content)
	if err != nil {
		return fail("not run: " + err.Error())
	}
	defer func() { done() }()
	ctx := p.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, wrote := h.guard.config(), false
	deps, hide, err := h.dependencies(cfg)
	if err != nil {
		return fail("not run: " + err.Error())
	}
	var out []CheckResult
	for _, name := range names {
		command, ok := cfg.Commands[name]
		if !ok { // share.json changed while the edit waited: nothing ran, so nothing passed
			out = append(out, CheckResult{Name: name, Output: "not run: share.json no longer has this command"})
			continue
		}
		if wrote { // a formatter's fixes aren't in the edit: the next check mustn't pass on them
			done()
			if dir, done, err = h.editedCopy(p, content); err != nil {
				out = append(out, CheckResult{Name: name, Output: "not run: " + err.Error()})
				continue
			}
		}
		wrote = command.Write
		spec, err := runSpecFor(h.Root(), dir, command, cfg)
		spec.Deps, spec.Hide = deps, append(spec.Hide, hide...)
		var result RunResult
		if err == nil {
			result, err = h.runner.Run(ctx, spec)
		}
		check := CheckResult{Name: name, OK: err == nil && result.Code == 0}
		if err != nil {
			check.Output = err.Error()
		} else {
			check.Output = tail(result.Output, checkOutputTail)
		}
		out = append(out, check)
	}
	return out
}

// editedCopy is a copy of the project with p's edit in it. done removes it.
func (h *Host) editedCopy(p *Proposal, content []byte) (dir string, done func(), err error) {
	dir, _, done, err = h.tempCopy()
	if err != nil {
		return "", done, err
	}
	// where approving writes: a link isn't copied, so writing its own name would leave what it points at unchanged
	target := filepath.Join(dir, filepath.FromSlash(cmp.Or(p.real, p.Path)))
	err = os.MkdirAll(filepath.Dir(target), 0o755)
	if info, statErr := os.Stat(target); statErr == nil {
		os.Chmod(target, info.Mode()|0o200) // approving replaces a read-only file; here it's written over
	}
	if err == nil {
		err = writeCheckFile(target, content, 0o644)
	}
	if err != nil { // the checks would run on the old code and could pass
		done()
		return "", func() {}, fmt.Errorf("couldn't put the edit in the copy: %w", err)
	}
	return dir, done, nil
}

// tempCopy copies the project into a temp folder of its own. done removes it.
func (h *Host) tempCopy() (dir string, before map[string]string, done func(), err error) {
	done = func() {}
	if dir, err = os.MkdirTemp("", "drawa-copy-*"); err != nil {
		return "", nil, done, err
	}
	h.mu.Lock()
	if h.copies == nil {
		h.copies = map[string]bool{}
	}
	h.copies[dir] = true
	h.mu.Unlock()
	done = func() {
		os.RemoveAll(dir)
		h.mu.Lock()
		delete(h.copies, dir)
		h.mu.Unlock()
	}
	if before, err = h.copyProject(dir); err != nil {
		done()
		return "", nil, func() {}, err
	}
	return dir, before, done, nil
}

// dropCopies waits for the runs sharing's end has just stopped to remove their copies: Drawa may be about to exit, and
// nothing would remove them after that.
func (h *Host) dropCopies() {
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		h.mu.Lock()
		var left []string
		for dir := range h.copies {
			left = append(left, dir)
		}
		h.mu.Unlock()
		if len(left) == 0 {
			return
		}
		if time.Now().After(end) {
			for _, dir := range left {
				os.RemoveAll(dir)
			}
			return
		}
	}
}

// writeCheckFile writes the edit into the check copy (a variable so a test can make it fail).
var writeCheckFile = os.WriteFile

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := len(s) - n
	for cut < len(s) && (s[cut]&0xC0) == 0x80 {
		cut++
	}
	return "…" + s[cut:]
}

// copyProject copies the project's files (git's list, so ignored build output stays behind) into dir, leaving out
// what the denylist covers: a check runs the guest's code, so it never gets the host's secrets to read. It returns the
// hash of each file it copied.
func (h *Host) copyProject(dir string) (map[string]string, error) {
	files, err := h.files()
	if err != nil { // a check on half a project could pass for want of anything to look at
		return nil, err
	}
	if len(files) > maxCheckFiles {
		return nil, fmt.Errorf("the project has over %d files, too many to copy for a command", maxCheckFiles)
	}
	hashes := make(map[string]string, len(files))
	var total int64
	for _, rel := range files {
		info, err := os.Lstat(filepath.Join(h.Root(), filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() {
			continue // links and deleted files: a check that needs one fails and says so
		}
		// git still lists data/x once data/ has become a link, maybe to a folder outside the project
		src, _, err := h.guard.Path(everything, rel, false)
		if err != nil {
			continue
		}
		if total += info.Size(); total > maxCheckBytes {
			return nil, errors.New("the project is too big to copy for a command")
		}
		in, err := h.openGuarded(everything, rel, src)
		if err != nil {
			continue // one the host can't read either (a container's), or that has just gone or changed places
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			in.Close()
			return nil, err
		}
		hash, err := copyFile(in, dst, info.Mode().Perm())
		if err != nil {
			return nil, err
		}
		hashes[rel] = hash
	}
	return hashes, nil
}

// dependencies are the project's node_modules folders that git ignores: too big to copy, and a command without them can't
// run npm's tools at all.
// ponytail: only node_modules; another tool's folder has to sit outside the project and be named in sandbox.readOnly
// hide is what's in them that the host's own denylist covers (the built-in one there would only hide what packages ship).
func (h *Host) dependencies(cfg *Config) (found, hide []string, err error) {
	for _, repo := range h.repos() {
		out, err := h.git(16<<20, "-C", h.at(repo), "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
		if err != nil {
			continue
		}
		for _, name := range strings.Split(out, "\x00") {
			rel := path.Join(repo, name)
			if strings.HasSuffix(name, "/") && path.Base(rel) == "node_modules" && !h.guard.Denied(rel, true) {
				found = append(found, rel)
			}
		}
	}
	if len(cfg.Deny) == 0 {
		return found, nil, nil // no walk through all of it on every run
	}
	root := h.guard.Root()
	for _, dep := range found {
		filepath.WalkDir(h.at(dep), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			if rel = filepath.ToSlash(rel); !matchAny(cfg.Deny, rel, true) {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 { // pnpm's: the package is where it leads
				real, err := resolve(p)
				if err != nil {
					return nil
				}
				if rel, err = h.guard.relInside(real); err != nil || !inAny(found, rel) {
					return nil // not in there: the copy has it without what's denied, or the sandbox has nothing
				}
			}
			info, err := os.Stat(p)
			if err != nil {
				return nil
			}
			if name := maskName(rel, info.IsDir()); !slices.Contains(hide, name) {
				hide = append(hide, name)
			}
			return skipDir(d)
		})
	}
	if len(hide) > maxMasks {
		return nil, nil, fmt.Errorf("node_modules has over %d denied files, too many to mask in the sandbox", maxMasks)
	}
	return found, hide, nil
}

// copyFile copies in to dst, closes it, and returns the hash of what it copied.
func copyFile(in *os.File, dst string, mode os.FileMode) (string, error) {
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, sum), in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return hex.EncodeToString(sum.Sum(nil)), err
}
