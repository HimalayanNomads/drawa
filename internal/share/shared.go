package share

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Shared windows (docs/shared-canvas.md): a window whose text every member sees live. The host's server relays and
// orders; it never reads the content, which is an opaque Yjs update the pages merge. Each update names the sequence
// number it was made on (base) and is accepted only on the latest one, so a copy that fell behind is told what it
// missed and must catch up first. Windows live in memory: the host's page keeps its own copy and creates them again
// when sharing restarts (ponytail: no disk log or snapshots yet; History, phase 3, brings both).

const (
	maxSharedWindows = 50
	maxSharedMembers = 16
	maxSharedUpdate  = 128 << 10 // bytes of one update, decoded
	maxSharedBytes   = 16 << 20  // one window's whole log
	maxSharedFrames  = 64        // frames in one batch
	maxPresence      = 1 << 10
	maxSharedTitle   = 80
	sharedPerMinute  = 1200      // 20 a second, in its own bucket: the tool limit would cut off ordinary typing
	sharedFetchBytes = 512 << 10 // base64 in one answer: under the guest link's 1MB answer cap with the JSON around it
	sharedCatchUp    = 200       // updates a stale answer carries; past it (or past sharedFetchBytes) the page fetches
	hostName         = "host"
)

// A member's right on a window.
const (
	RightView = "view"
	RightEdit = "edit"
)

var (
	sharedIDRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	sharedHashRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

type sharedUpdate struct {
	N    int    `json:"n"`
	By   string `json:"by"`
	Via  string `json:"via"`
	Data string `json:"data"` // base64 of a Yjs update, as the sender gave it (checked to decode, never read)
}

type sharedWin struct {
	ID, Title, Owner string
	members          map[string]string // a member's name -> RightView or RightEdit; the host always edits
	seq              int
	log              []sharedUpdate
	size             int
}

// sharedState is the Host's shared windows, guarded by h.mu like its guests.
type sharedState struct{ wins map[string]*sharedWin }

func init() {
	onNewHost = append(onNewHost, func(h *Host) { h.wins = map[string]*sharedWin{} })
	tools["shared"] = func(_ context.Context, c *call, a map[string]any) error { return c.shared(a) }
}

// shared is the guest tool the pages call: a batch of frames, answered as {"replies":[…]}. It isn't in HostTools:
// agents never call it.
func (c *call) shared(args map[string]any) error {
	raw, _ := args["frames"].([]any)
	var frames []map[string]any
	for _, f := range raw {
		if m, ok := f.(map[string]any); ok {
			frames = append(frames, m)
		}
	}
	out, _ := json.Marshal(map[string]any{"replies": c.host.SharedFrames(c.guest.Name, frames)})
	return c.say(string(out))
}

func intArg(f map[string]any, key string) int {
	if v, ok := f[key].(float64); ok && v >= 0 && v < 1<<31 {
		return int(v)
	}
	return -1
}

// cleanTitle is a window's name: plain printable text, as it is shown in other people's tabs.
func cleanTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) && r != '<' && r != '>' {
			return r
		}
		return -1
	}, strings.TrimSpace(s))
	return limitText(s, maxSharedTitle)
}

// checkData accepts base64 of at most maxSharedUpdate bytes. Whether it is a Yjs update is for the pages to say.
func checkData(data string) error {
	if len(data) > base64.StdEncoding.EncodedLen(maxSharedUpdate) {
		return errSharedBig
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return errSharedData
	}
	if len(decoded) > maxSharedUpdate { // base64's length rounds up: the decoded size is the limit
		return errSharedBig
	}
	return nil
}

type sharedErr string

func (e sharedErr) Error() string { return string(e) }

const (
	errSharedBig  = sharedErr("that update is too big")
	errSharedData = sharedErr("that update isn't base64")
)

// size is about what an update takes in an answer: many small ones are mostly their JSON.
func (u sharedUpdate) size() int { return len(u.Data) + 6*len(u.By) + 64 }

// sharedRight is a member's right on w now: what the owner gave, no more than their role still allows. Callers hold
// h.mu.
func (h *Host) sharedRight(w *sharedWin, who string) string {
	right := w.members[who]
	if right == RightEdit && who != hostName {
		if guest := h.guestNamed(who); guest == nil || !h.mayEdit(guest) {
			return RightView
		}
	}
	return right
}

// SharedFrames runs one member's batch. who is a guest's name (set by the host's server from the invite) or "host".
// Every answer is for the frame at the same place; a frame that can't be done answers with an "error".
func (h *Host) SharedFrames(who string, frames []map[string]any) []map[string]any {
	if len(frames) > maxSharedFrames {
		frames = frames[:maxSharedFrames]
	}
	replies := make([]map[string]any, 0, len(frames))
	room := sharedFetchBytes // for the updates in the whole answer: past maxAnswer, the guest's end cuts it
	refused := false         // one refusal a batch in the audit log: a guest can send thousands a minute
	for _, f := range frames {
		reply := h.sharedFrame(who, f, &room, !refused)
		_, failed := reply["error"]
		refused = refused || failed
		replies = append(replies, reply)
	}
	return replies
}

func (h *Host) sharedFrame(who string, f map[string]any, room *int, say bool) map[string]any {
	op, id := str(f, "op"), str(f, "win")
	reply := map[string]any{"op": op, "win": id}
	var audits []AuditEntry
	note := func(result string) {
		audits = append(audits, AuditEntry{Name: who, Tool: "shared_" + op, Args: map[string]any{"win": id}, Result: result})
	}
	fail := func(msg string) map[string]any {
		reply["error"] = msg
		if say {
			note(msg)
		}
		return reply
	}
	h.mu.Lock()
	defer func() {
		h.mu.Unlock()
		for _, entry := range audits {
			h.guard.Record(entry)
		}
	}()
	select {
	case <-h.stopped:
		return fail("sharing has stopped")
	default:
	}
	w := h.wins[id]
	right := ""
	if w != nil {
		right = h.sharedRight(w, who)
	}
	owner := who == hostName || (w != nil && who == w.Owner)
	stranger := "not a member of that window"
	if who == hostName { // a member of every window there is: its page makes this one again
		stranger = "no such window"
	}
	switch op {
	case "list":
		mine := []map[string]any{}
		for _, w := range h.wins {
			if r := h.sharedRight(w, who); r != "" {
				entry := map[string]any{"win": w.ID, "title": w.Title, "owner": w.Owner, "right": r, "n": w.seq}
				if who == hostName || who == w.Owner { // who may see what: only for the one who sets it
					entry["members"] = maps.Clone(w.members) // the answer is encoded after the lock is gone
				}
				mine = append(mine, entry)
			}
		}
		sort.Slice(mine, func(i, j int) bool { return mine[i]["win"].(string) < mine[j]["win"].(string) })
		reply["windows"] = mine
	case "create":
		if who != hostName {
			return fail("only the host can share a window yet")
		}
		if !sharedIDRe.MatchString(id) {
			return fail("bad window id")
		}
		if w != nil { // the host's page made it again (a reload): same window, same content
			reply["n"], reply["exists"] = w.seq, true
			return reply
		}
		if len(h.wins) >= maxSharedWindows {
			return fail("too many shared windows")
		}
		data := str(f, "data")
		if err := checkData(data); err != nil {
			return fail(err.Error())
		}
		w = &sharedWin{ID: id, Title: cleanTitle(str(f, "title")), Owner: hostName, members: map[string]string{hostName: RightEdit}}
		h.wins[id] = w
		if data != "" {
			h.sharedAppend(w, hostName, "hand", data)
		}
		reply["n"] = w.seq
		note("ok")
	case "rights":
		if w == nil {
			return fail("no such window")
		}
		if !owner {
			return fail("only the window's owner sets rights")
		}
		guest := h.guestNamed(str(f, "member"))
		if guest == nil {
			return fail("no such guest")
		}
		set := str(f, "right")
		if set != "" && set != RightView && set != RightEdit {
			return fail("right is view, edit or empty")
		}
		if set == RightEdit && !h.mayEdit(guest) {
			return fail(guest.Name + "'s role can't write files, so they can only view")
		}
		if set == "" {
			delete(w.members, guest.Name)
			h.pushLocked(guest, Event{Type: "sx", Win: w.ID})
		} else {
			if w.members[guest.Name] == "" && len(w.members) >= maxSharedMembers {
				return fail("too many members")
			}
			w.members[guest.Name] = set
			h.pushLocked(guest, Event{Type: "sm", Win: w.ID, Title: w.Title, Owner: w.Owner, Right: set, N: w.seq})
		}
		note(guest.Name + " " + set)
	case "remove":
		if w == nil {
			return fail("no such window")
		}
		if !owner {
			return fail("only the window's owner removes it")
		}
		h.sharedTell(w, Event{Type: "sx", Win: w.ID}, who)
		delete(h.wins, id)
		note("ok")
	case "fetch":
		if right == "" {
			return fail(stranger)
		}
		after := max(intArg(f, "after"), 0)
		if after > w.seq {
			reply["reset"], reply["latest"] = true, w.seq // the numbers began again: sharing stopped and started
			return reply
		}
		var out []sharedUpdate
		more := false
		for _, u := range w.log {
			if u.N <= after {
				continue
			}
			if *room -= u.size(); *room < 0 {
				more = true
				break
			}
			out = append(out, u)
		}
		reply["updates"], reply["latest"], reply["more"] = out, w.seq, more
	case "update":
		if right != RightEdit {
			if right == "" {
				return fail(stranger)
			}
			return fail("view only")
		}
		data, base := str(f, "data"), intArg(f, "base")
		if err := checkData(data); err != nil || data == "" || base < 0 {
			return fail("bad update")
		}
		if base != w.seq { // a copy that isn't the latest can't commit: tell it what it missed, at once when that's few
			reply["error"], reply["latest"] = "stale", w.seq
			switch {
			case base > w.seq:
				reply["reset"] = true // the host's server restarted: the numbers began again
			case w.seq-base <= sharedCatchUp && logBytes(w.log[base:]) <= *room:
				*room -= logBytes(w.log[base:])
				reply["updates"] = w.log[base:]
			}
			return reply
		}
		if w.size+len(data) > maxSharedBytes {
			return fail("this shared window is full")
		}
		via := "hand"
		if str(f, "via") == "agent" {
			via = "agent"
		}
		reply["n"] = h.sharedAppend(w, who, via, data)
	case "presence":
		if right == "" {
			return fail("not a member of that window")
		}
		data := str(f, "data")
		if len(data) > maxPresence {
			return fail("presence too big")
		}
		h.sharedTell(w, Event{Type: "sp", Win: w.ID, By: who, Data: data, Right: right}, who) // a viewer shows as one
	case "hash":
		if right != RightEdit {
			return fail("only editors report a hash")
		}
		hash, n := str(f, "hash"), intArg(f, "n")
		if !sharedHashRe.MatchString(hash) || n < 0 {
			return fail("bad hash")
		}
		h.sharedTell(w, Event{Type: "sh", Win: w.ID, By: who, N: n, Hash: hash}, who)
	default:
		return fail("unknown op")
	}
	return reply
}

// sharedAppend commits an update as the window's next one and tells everyone else. Callers hold h.mu.
func (h *Host) sharedAppend(w *sharedWin, by, via, data string) int {
	w.seq++
	w.log = append(w.log, sharedUpdate{N: w.seq, By: by, Via: via, Data: data})
	w.size += len(data)
	h.sharedTell(w, Event{Type: "su", Win: w.ID, N: w.seq, By: by, Via: via, Data: data}, by)
	return w.seq
}

// sharedTell sends an event to every member but except: connected guests as events, the host's own page by the feed.
// Callers hold h.mu.
func (h *Host) sharedTell(w *sharedWin, event Event, except string) {
	for _, guest := range h.guests {
		if w.members[guest.Name] != "" && guest.Name != except {
			h.pushLocked(guest, event)
		}
	}
	if except != hostName {
		line := event.line()
		line["side"] = hostName
		h.feed.Push(line)
	}
}

func logBytes(updates []sharedUpdate) int {
	size := 0
	for _, u := range updates {
		size += len(u.Data)
	}
	return size
}

// mayEdit is a guest's ceiling on shared windows: a role that can't write files can only view (it never edits
// anything else of the host's either). Callers hold h.mu; the guard has its own lock.
func (h *Host) mayEdit(guest *Guest) bool {
	role, ok := h.guard.config().role(guest.Role)
	return ok && len(role.Write) > 0
}

// guestNamed finds a guest by name, ignoring case. Callers hold h.mu.
func (h *Host) guestNamed(name string) *Guest {
	for _, guest := range h.guests {
		if strings.EqualFold(guest.Name, name) {
			return guest
		}
	}
	return nil
}

// sharedForget drops a name from every window: an invite makes a fresh guest, who starts with no rights. Callers
// hold h.mu.
func (h *Host) sharedForget(name string) {
	for _, w := range h.wins {
		delete(w.members, name)
	}
}

// line is an event as a page's feed line (a guest's, from the host; the host's own, from itself).
func (e Event) line() map[string]any {
	line := map[string]any{"type": e.Type, "win": e.Win}
	for key, value := range map[string]string{"by": e.By, "via": e.Via, "data": e.Data, "hash": e.Hash, "right": e.Right,
		"title": e.Title, "owner": e.Owner} {
		if value != "" {
			line[key] = value
		}
	}
	if e.N != 0 {
		line["n"] = e.N
	}
	return line
}

// isShared says whether an event is about a shared window (the guest's link hands those to the page, not the agent).
func (e Event) isShared() bool {
	switch e.Type {
	case "su", "sp", "sh", "sm", "sx":
		return true
	}
	return false
}
