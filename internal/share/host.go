package share

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	errNoSuch     = errors.New("no such file or folder")
	errNoFile     = errors.New("no such file")
	errNotFile    = errors.New("not a file (use list_dir for folders)")
	errNotRegular = errors.New("not a regular file")
	errTooLarge   = errors.New("file too large to share")
	errNotDir     = errors.New("not a folder")
	ErrUnknown    = errors.New("not a guest of this session (wrong token, kicked, or sharing stopped)")
	errExpired    = errors.New("this invite code expired before it was used: ask the host for a new one")
)

// inviteTTL is how long an invite code works before its first hello. The hello swaps it for a token only the
// connected agent holds, so a code that turns up later in a chat log or a screenshot lets nobody in.
const inviteTTL = 30 * time.Minute

const (
	maxGuests     = 32
	maxEvents     = 500 // a guest's undelivered events kept; older ones are dropped (re-reading is always safe)
	maxGuestName  = 40
	maxTokenBytes = 32
)

// Guest is one invited person. Their agent authenticates every call with the token from their invite code; only
// its hash is kept.
type Guest struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Transport string `json:"transport"` // "": invited, not connected yet; "webrtc" or "tailnet"
	Joined    int64  `json:"joined"`
	Seen      int64  `json:"seen"`
	Calls     int    `json:"calls"`
	Approval  string `json:"approval"`           // how this guest's edits are decided: ApproveAsk, ApproveAuto or ApproveAll
	Reviewer  string `json:"reviewer,omitempty"` // the agent that reviews its edits in Auto ("": the first that can)

	ctx     context.Context // ends when the guest is kicked or sharing stops: its calls still running stop with it
	cancel  context.CancelFunc
	invited time.Time // when its invite code was made
	running int       // its named commands running now (sandbox.go caps them)
	hash    [32]byte
	bound   bool // the invite code was swapped for the connected agent's own token at its first hello
	events  []Event
	missed  []Event // decisions on their edits while they were gone, for a new connection
	seq     int
	wake    chan struct{} // closed, and made anew, when there's something to tell (rouse)
}

// Event is something a guest should know about, delivered in order with a sequence number. Its text fields are
// what the host's Drawa wrote, never another guest's words: except the shared-window events (su, sp, sh, sm, sx),
// whose Data is another member's opaque update or presence. Those go to the page only, never to an agent.
type Event struct {
	Seq      int    `json:"seq"`
	Type     string `json:"type"` // file_changed, proposal, takeover, release, kicked; su, sp, sh, sm, sx (shared.go)
	Path     string `json:"path,omitempty"`
	Hash     string `json:"hash,omitempty"` // file_changed: the new sha256 ("" when the file was deleted; no path either: a lot of files); sh: a content hash
	Proposal string `json:"proposal,omitempty"`
	State    string `json:"state,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Handoff  string `json:"handoff,omitempty"` // identifies the conversation being transferred
	Offline  bool   `json:"offline,omitempty"` // takeover: the host is going offline, so the guest gets a snapshot

	Win   string `json:"win,omitempty"` // a shared window's id
	N     int    `json:"n,omitempty"`   // its update number
	By    string `json:"by,omitempty"`  // who made it (a guest's name from their invite, or "host")
	Via   string `json:"via,omitempty"` // "hand" or "agent": what the sender's page said, a label and not proof
	Data  string `json:"data,omitempty"`
	Right string `json:"right,omitempty"`
	Title string `json:"title,omitempty"`
	Owner string `json:"owner,omitempty"`
}

// Host is a sharing session: started when the host starts sharing, stopped (every guest revoked) when they stop.
type Host struct {
	guard   *Guard
	Name    string // the project's folder name, shown to guests
	feed    *Feed  // lines for the host's own page: state changes, and events for guests on WebRTC
	stopped chan struct{}
	copies  map[string]bool // temp copies of the project in use (tempCopy)

	bg sync.WaitGroup // work started in the background (decisions, reviews, checks, the watcher)

	mu        sync.Mutex
	guests    map[string]*Guest
	order     []string // guest ids in the order the host wants handoffs offered
	cfgStamp  time.Time
	reloading sync.Mutex // one reloadConfig at a time; taken before mu
	cfgError  string     // why share.json's latest edit isn't in force ("": it is)
	dirs      dirCache

	// each part's own state, kept in its file
	watchState             // watch.go
	proposalState          // proposals.go
	approvalState          // approval.go
	commandState           // sandbox.go
	handoffState           // handoff.go
	returnedState          // handoff.go
	listenState            // tailnet.go
	sharedState            // shared.go
	repoList      repoList // tools.go
}

// Each part of a sharing session hooks in from its own file: what it sets up on a new Host, and what it does when a
// guest is removed (under h.mu).
var (
	onNewHost []func(*Host)
	onKick    []func(h *Host, guest string)
	onStop    []func(*Host) // after every guest is revoked, outside h.mu
)

// NewHost starts sharing root. The audit log goes to .drawa/audit.jsonl in the project.
func NewHost(root string, feed *Feed) (*Host, error) {
	cfg, err := LoadConfig(root)
	if err != nil {
		return nil, err
	}
	guard, err := NewGuard(root, cfg, filepath.Join(root, ".drawa", "audit.jsonl"))
	if err != nil {
		return nil, err
	}
	if feed == nil {
		feed = NewFeed(nil)
	}
	h := &Host{guard: guard, Name: filepath.Base(guard.Root()), feed: feed, stopped: make(chan struct{}), guests: map[string]*Guest{}}
	for _, setUp := range onNewHost {
		setUp(h)
	}
	if info, err := os.Stat(filepath.Join(guard.Root(), ConfigFile)); err == nil {
		h.cfgStamp = info.ModTime()
	}
	h.ignoreAudit()
	return h, nil
}

// ignoreAudit keeps the audit log out of git, with a line in .drawa/.gitignore unless the project ignores it already.
func (h *Host) ignoreAudit() {
	if _, err := h.git(4<<10, "check-ignore", "-q", "--", ".drawa/audit.jsonl"); err == nil {
		return
	}
	dir := filepath.Join(h.Root(), ".drawa")
	name := filepath.Join(dir, ".gitignore")
	own, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) || slices.Contains(strings.Fields(string(own)), "audit.jsonl") {
		return
	}
	if len(own) > 0 && !strings.HasSuffix(string(own), "\n") {
		own = append(own, '\n')
	}
	if os.MkdirAll(dir, 0o755) == nil {
		os.WriteFile(name, append(own, "audit.jsonl\n"...), 0o644)
	}
}

// Stop ends sharing: every guest is told, then forgotten; their tokens stop working at once.
func (h *Host) Stop() {
	h.mu.Lock()
	select {
	case <-h.stopped:
		h.mu.Unlock()
		return
	default:
	}
	close(h.stopped)
	for _, guest := range h.guests {
		h.pushLocked(guest, Event{Type: "kicked", Reason: "The host stopped sharing."})
		guest.cancel()
	}
	h.guests = map[string]*Guest{}
	h.mu.Unlock()
	h.edits.Lock() // Drawa may be about to exit: a write to the project that has begun finishes first
	h.edits.Unlock()
	h.dropCopies()
	for _, also := range onStop {
		also(h)
	}
	h.feed.Push(map[string]any{"type": "state"})
}

func (h *Host) Root() string { return h.guard.Root() }

// spawn runs f in the background, counted in h.bg so a test can wait for it to finish (it may still be writing the
// audit log or a file in the project).
func (h *Host) spawn(f func()) {
	h.bg.Add(1)
	go func() {
		defer h.bg.Done()
		f()
	}()
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var guestIDRe = regexp.MustCompile(`^g-[0-9a-f]{12}$`)

// cleanName keeps a guest's display name to plain printable text: it is shown in the host's UI and audit log.
func cleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) && r != '<' && r != '>' {
			return r
		}
		return -1
	}, strings.TrimSpace(name))
	return limitText(name, maxGuestName)
}

// Invite makes a guest with a role and returns it with its token (the only time the token exists in clear).
func (h *Host) Invite(name, role string) (Guest, string, error) {
	h.reloadConfig()
	if _, ok := h.guard.config().role(role); !ok {
		return Guest{}, "", fmt.Errorf("no role %q in %s", role, ConfigFile)
	}
	name = cleanName(name)
	if name == "" {
		return Guest{}, "", errors.New("give the guest a name")
	}
	if strings.EqualFold(name, hostName) {
		return Guest{}, "", errors.New(`"host" is kept for you: give the guest another name`)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.guests) >= maxGuests {
		return Guest{}, "", fmt.Errorf("at most %d guests", maxGuests)
	}
	// shared windows give rights by name, so two guests can't share one
	if h.guestNamed(name) != nil {
		return Guest{}, "", fmt.Errorf("a guest is already called %q: give this one another name", name)
	}
	h.sharedForget(name) // a name that was kicked earlier doesn't bring its old rights back
	token := randomHex(maxTokenBytes)
	ctx, cancel := context.WithCancel(context.Background())
	guest := &Guest{
		ID: "g-" + randomHex(6), Name: name, Role: role, Joined: time.Now().Unix(), Approval: ApproveAsk,
		invited: time.Now(), hash: sha256.Sum256([]byte(token)), wake: make(chan struct{}), ctx: ctx, cancel: cancel,
	}
	h.guests[guest.ID] = guest
	h.order = append(h.order, guest.ID)
	h.changed()
	return *guest, token, nil
}

// ID names this project on this machine to guests, the same in every session, so their cards and offline copies know
// which host they belong to. A project moved to another folder is another one.
func (h *Host) ID() string {
	return HashBytes([]byte(machineID() + "\x00" + h.Root()))[:16]
}

var machineIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// machineID is a random name for this machine, kept in ~/.drawa: its hostname changes with the network on some.
func machineID() string {
	home, _ := os.UserHomeDir()
	file := filepath.Join(home, ".drawa", "machine-id")
	if raw, err := os.ReadFile(file); err == nil && machineIDRe.Match(raw) {
		return string(raw)
	}
	id := randomHex(16)
	if err := writeAtomic(file, []byte(id)); err != nil {
		name, _ := os.Hostname()
		return name
	}
	return id
}

// Reinvite makes a new code for a guest whose connection is gone for good (a reloaded page ends WebRTC): they come
// back as themselves, with their role, waiting edits, shared windows and the work they hold. Their old token stops.
func (h *Host) Reinvite(id string) (Guest, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	guest := h.guests[id]
	if guest == nil {
		return Guest{}, "", ErrUnknown
	}
	token := randomHex(maxTokenBytes)
	guest.hash, guest.bound = sha256.Sum256([]byte(token)), false
	if guest.Transport != "" { // still queued, or sent down a connection that may have been gone already
		guest.miss(guest.events...)
	}
	guest.Transport, guest.invited = "", time.Now()
	guest.events = nil // for the connection that's gone; what still matters is told again (Held)
	guest.rouse()      // if it isn't gone, its wait ends now
	h.changed()
	return *guest, token, nil
}

// heldLocked is what to tell a guest who has just come back with a new code: the work they hold, or that the host wants
// it back, and what was decided on their edits meanwhile. Callers hold h.mu.
func (h *Host) heldLocked(guest *Guest) []Event {
	events := guest.missed
	guest.missed = nil
	switch {
	case h.active == guest.ID && !(h.offline && h.taken):
		events = append(events, Event{Type: "takeover", Handoff: h.id, Offline: h.offline})
	case h.returnTo == guest.ID:
		events = append(events, Event{Type: "release", Handoff: h.id, Reason: takingBack})
	}
	return events
}

// Held is heldLocked for the page, which passes it on to a WebRTC guest once their channel is up.
func (h *Host) Held(id string) []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	if guest := h.guests[id]; guest != nil {
		return h.heldLocked(guest)
	}
	return nil
}

// Polled notes that a Tailscale guest is asking for events, which one counted as gone (dropQuiet) does once it's awake again.
func (h *Host) Polled(token string) {
	guest, err := h.Auth(token)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	guest.Seen = time.Now().Unix()
	if guest.Transport == "" {
		guest.Transport, guest.missed = "tailnet", nil // (still queued in its events)
		h.changed()
	}
}

// tailnetQuiet is how long a Tailscale guest may go without asking for events (it does every 25s at the latest) before
// it counts as gone: it left, quit or sleeps, and work handed to it would wait for nobody.
const tailnetQuiet = 90 * time.Second

func (h *Host) dropQuiet() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, guest := range h.guests {
		if guest.Transport == "tailnet" && time.Since(time.Unix(guest.Seen, 0)) > tailnetQuiet {
			guest.Transport = ""
			guest.miss(guest.events...)
			h.changed()
		}
	}
}

// Auth finds the guest a token belongs to, comparing hashes in constant time. Only a connected agent's token
// works: an invite code is good for one hello (see Connected) and nothing else.
func (h *Host) Auth(token string) (*Guest, error) {
	return h.lookup(token, false)
}

// lookup finds a token's guest; with invite set, an unused invite code that hasn't expired counts too.
func (h *Host) lookup(token string, invite bool) (*Guest, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lookupLocked(token, invite)
}

func (h *Host) lookupLocked(token string, invite bool) (*Guest, error) {
	if len(token) != 2*maxTokenBytes {
		return nil, ErrUnknown
	}
	sum := sha256.Sum256([]byte(token))
	var found *Guest
	for _, guest := range h.guests {
		if subtle.ConstantTimeCompare(sum[:], guest.hash[:]) == 1 {
			found = guest
		}
	}
	switch {
	case found == nil:
		return nil, ErrUnknown
	case found.bound:
		return found, nil
	case !invite:
		return nil, ErrUnknown
	case time.Since(found.invited) > inviteTTL:
		return nil, errExpired
	}
	return found, nil
}

// Connected records the transport a guest reached the host over. The first hello swaps the invite code for a new
// token, returned here, that the agent uses from then on; a hello with that token again (a reconnect) keeps it.
func (h *Host) Connected(token, transport string) (Guest, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock() // from here on: of two hellos with one code, the second must find it spent
	guest, err := h.lookupLocked(token, true)
	if err != nil {
		return Guest{}, "", err
	}
	guest.Transport, guest.Seen = transport, time.Now().Unix()
	if !guest.bound {
		token = randomHex(maxTokenBytes)
		guest.hash, guest.bound = sha256.Sum256([]byte(token)), true
		if transport == "tailnet" {
			for _, event := range h.heldLocked(guest) {
				h.pushLocked(guest, event)
			}
		}
	} else if transport == "tailnet" {
		guest.missed = nil // the same connection back: they're still queued in its events
	}
	snapshot := *guest
	h.changed()
	return snapshot, token, nil
}

// Dropped marks a WebRTC guest as not connected: the host's page reloaded, which ends every data channel it held.
// The guest stays invited; reconnecting needs a new invite and reply, as copy-paste signaling has no other way back.
func (h *Host) Dropped(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if guest := h.guests[id]; guest != nil && guest.Transport == "webrtc" {
		guest.Transport = ""
		guest.miss(guest.events...) // it may have gone before these: told twice is better than never
		h.changed()
	}
}

// Kick ends one guest: their token stops working now, their calls still running stop (a named command is killed),
// their pending edits are bounced, and the session goes on.
func (h *Host) Kick(id string) error {
	h.mu.Lock()
	guest := h.guests[id]
	if guest == nil {
		h.mu.Unlock()
		return ErrUnknown
	}
	h.pushLocked(guest, Event{Type: "kicked", Reason: "The host ended your access."})
	guest.cancel()
	delete(h.guests, id)
	h.order = removeString(h.order, id)
	h.sharedForget(guest.Name)
	for _, also := range onKick {
		also(h, id)
	}
	h.changed()
	h.mu.Unlock()
	h.guard.Forget(id)
	h.guard.Record(AuditEntry{Guest: id, Name: guest.Name, Tool: "kick", Result: "ok"})
	return nil
}

func removeString(list []string, s string) []string {
	out := list[:0]
	for _, item := range list {
		if item != s {
			out = append(out, item)
		}
	}
	return out
}

// SetOrder is the default order guests are offered a handoff in.
func (h *Host) SetOrder(ids []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var order []string
	for _, id := range ids {
		if h.guests[id] != nil {
			order = append(order, id)
		}
	}
	for _, id := range h.order { // anyone left out keeps their place at the end
		if !contains(order, id) && h.guests[id] != nil {
			order = append(order, id)
		}
	}
	h.order = order
	h.changed()
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// changed tells the host's page to fetch the state again. Callers hold h.mu.
func (h *Host) changed() { h.feed.Push(map[string]any{"type": "state"}) }

// reloadConfig picks up share.json edits. One that doesn't parse, or that disappears (a branch without it, a stash),
// keeps the rules already in force: the defaults share more than the host's own rules did.
func (h *Host) reloadConfig() {
	h.reloading.Lock() // calls overlap, and the older of two edits must not win
	defer h.reloading.Unlock()
	info, err := os.Stat(filepath.Join(h.Root(), ConfigFile))
	var stamp time.Time
	if err == nil {
		stamp = info.ModTime()
	}
	h.mu.Lock()
	same := stamp.Equal(h.cfgStamp)
	h.cfgStamp = stamp
	h.mu.Unlock()
	if same {
		return
	}
	cfg, err := LoadConfig(h.Root())
	if _, gone := os.Stat(filepath.Join(h.Root(), ConfigFile)); gone != nil { // after the read, which takes no file for the defaults
		err = fmt.Errorf("%s is gone: %w", ConfigFile, gone)
	}
	why := ""
	if err == nil {
		h.guard.SetConfig(cfg)
	} else {
		why = err.Error()
	}
	h.mu.Lock()
	h.cfgError = why
	h.changed()
	h.mu.Unlock()
}

/* ---------- events to guests ---------- */

// pushLocked queues an event for one guest. Callers hold h.mu. Guests on WebRTC get it through the host's page,
// which forwards the feed's "deliver" lines down their data channel; guests on the tailnet read it from Events.
func (h *Host) pushLocked(guest *Guest, event Event) {
	guest.seq++
	event.Seq = guest.seq
	guest.events = append(guest.events, event)
	if guest.Transport == "" {
		guest.miss(event)
	}
	if len(guest.events) > maxEvents {
		// typing and file changes go first: a guest who missed those reads again, but a handoff or a decision is told once
		drop := max(0, slices.IndexFunc(guest.events, func(e Event) bool {
			return e.Type == "sp" || e.Type == "su" || e.Type == "sh" || e.Type == "file_changed"
		}))
		guest.events = slices.Delete(guest.events, drop, drop+1)
	}
	guest.rouse()
	if guest.Transport != "tailnet" {
		h.feed.Push(map[string]any{"type": "deliver", "guest": guest.ID, "event": event})
	}
}

// Told drops an event a WebRTC guest has said it got (one on Tailscale says so with its next poll): a new connection
// isn't told of it again.
func (h *Host) Told(id string, seq int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if guest := h.guests[id]; guest != nil {
		guest.events = slices.DeleteFunc(guest.events, func(event Event) bool { return event.Seq == seq })
	}
}

// miss keeps a decision nobody was there to hear, for when the guest is back with a new code (heldLocked).
func (guest *Guest) miss(events ...Event) {
	for _, event := range events {
		if event.Type == "proposal" {
			event.Seq = 0 // it gets a new one
			guest.missed = append(guest.missed, event)
		}
	}
	guest.missed = guest.missed[max(0, len(guest.missed)-maxOpenPerGuest):]
}

// broadcast sends an event to every guest.
func (h *Host) broadcast(event Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, guest := range h.guests {
		h.pushLocked(guest, event)
	}
}

// rouse ends every wait for this guest's events: after a dropped network the old connection's may still be there next
// to the new one's, and must not take the news for it. Callers hold h.mu.
func (g *Guest) rouse() {
	close(g.wake)
	g.wake = make(chan struct{})
}

// Events waits (up to wait) for a guest's events after seq.
func (h *Host) Events(ctx context.Context, token string, after int, wait time.Duration) ([]Event, error) {
	guest, err := h.Auth(token)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256([]byte(token))
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		h.mu.Lock()
		if h.guests[guest.ID] == guest && guest.hash != hash { // a new code was made meanwhile: this connection is over
			h.mu.Unlock()
			return nil, ErrUnknown
		}
		if h.guests[guest.ID] != guest { // kicked: its last event says so
			h.mu.Unlock()
			return []Event{{Type: "kicked", Reason: "The host ended your access."}}, nil
		}
		guest.Seen = time.Now().Unix()
		var out []Event
		for _, event := range guest.events {
			if event.Seq > after {
				out = append(out, event)
			}
		}
		// what the guest has seen can go
		kept := guest.events[:0]
		for _, event := range guest.events {
			if event.Seq > after {
				kept = append(kept, event)
			}
		}
		guest.events = kept
		wake := guest.wake
		h.mu.Unlock()
		if len(out) > 0 {
			return out, nil
		}
		select {
		case <-wake:
		case <-timer.C:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-h.stopped:
			return []Event{{Type: "kicked", Reason: "The host stopped sharing."}}, nil
		}
	}
}

/* ---------- calls ---------- */

// Call runs one tool for the guest holding token, behind the guard: authenticate, rate-limit, run, audit. emit gets
// the answer's chunks; the last has Done set. A tool error is an answer too (Error set), not a Go error.
func (h *Host) Call(ctx context.Context, token, tool string, args map[string]any, emit func(Chunk) error) {
	if args == nil {
		args = map[string]any{}
	}
	guest, err := h.Auth(token)
	if err != nil {
		emit(Chunk{Text: err.Error(), Error: true, Done: true})
		return
	}
	h.reloadConfig()
	cfg := h.guard.config()
	role, ok := cfg.role(guest.Role)
	entry := AuditEntry{Guest: guest.ID, Name: guest.Name, Tool: tool, Args: args}
	// the shared-window tool is a stream of small batches (typing, cursors): its own bucket, and its frames are
	// audited by what they do (shared.go), not one line a call
	bucket, perMinute := guest.ID, role.PerMinute
	if tool == "shared" {
		bucket, perMinute, entry.Args = guest.ID+"/shared", sharedPerMinute, nil
	}
	if tool == "handoff_snapshot" || tool == "handoff_taken" { // hundreds of parts, one after the other: not the agent's allowance
		bucket, perMinute = guest.ID+"/snapshot", 2*maxOfflineParts
	}
	if tool == "handback_context" || tool == "handoff_snapshot" {
		entry.Args = nil // conversation text is private; a snapshot part is noise
	}
	fail := func(err error) {
		entry.Result = err.Error()
		h.guard.Record(entry)
		emit(Chunk{Text: pathless(err).Error(), Error: true, Done: true})
	}
	if !ok {
		fail(fmt.Errorf("the role %q is no longer in %s", guest.Role, ConfigFile))
		return
	}
	if !h.guard.Allow(bucket, perMinute) {
		if h.guard.sayRefusal(bucket) {
			fail(ErrRateLimited)
			return
		}
		emit(Chunk{Text: ErrRateLimited.Error(), Error: true, Done: true})
		return
	}
	h.mu.Lock()
	guest.Seen = time.Now().Unix()
	guest.Calls++
	h.mu.Unlock()
	c := &call{host: h, guest: guest, role: role, emit: emit}
	run, known := tools[tool]
	if !known {
		fail(fmt.Errorf("no tool %q", tool))
		return
	}
	// the call ends with the guest: kicked, or sharing stopped
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(guest.ctx, cancel)()
	if err := safely(func() error { return run(ctx, c, args) }); err != nil {
		entry.Bytes = c.bytes
		fail(err)
		return
	}
	entry.Bytes, entry.Result = c.bytes, "ok"
	if tool != "shared" {
		h.guard.Record(entry)
	}
	emit(Chunk{Done: true})
}

// pathless is err without the host's own folders in it (their user name is in there): the audit log has it whole.
func pathless(err error) error {
	var file *fs.PathError
	if errors.As(err, &file) {
		return fmt.Errorf("the host couldn't use that file or folder: %w", file.Err)
	}
	var link *os.LinkError
	if errors.As(err, &link) {
		return fmt.Errorf("the host couldn't use that file or folder: %w", link.Err)
	}
	return err
}

// safely runs a tool, turning a panic into an error: the call is still answered and audited.
func safely(run func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "Drawa share: a tool panicked: %v\n", r)
			err = errors.New("the host hit an internal error running that tool")
		}
	}()
	return run()
}

type toolFunc func(context.Context, *call, map[string]any) error

// tools is every tool a guest can call, by name; each file adds its own.
var tools = map[string]toolFunc{
	"read_file":  func(_ context.Context, c *call, a map[string]any) error { return c.readFile(a) },
	"list_dir":   func(_ context.Context, c *call, a map[string]any) error { return c.listDir(a) },
	"grep":       func(ctx context.Context, c *call, a map[string]any) error { return c.grep(ctx, a) },
	"git_status": func(_ context.Context, c *call, a map[string]any) error { return c.gitStatus(a) },
	"git_diff":   func(_ context.Context, c *call, a map[string]any) error { return c.gitDiff(a) },
}
