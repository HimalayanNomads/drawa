package live

import (
	"errors"
	"time"

	"drawa/internal/config"
)

// ReapCap: a working card (a turn, an approval, a background agent) is never reaped as idle, unless it has been silent this long.
// ponytail: a fixed hard cap for a turn stuck forever (a hung tool); make it a setting if real turns ever run longer.
const ReapCap = 24 * time.Hour

var ErrBackendConflict = errors.New("the card's backend changed or is still working")

type startup struct {
	done      chan struct{}
	kind      string
	cancelled bool
}

// Start returns the card's running process, starting one if there is none. Mu is not held while spawning (a
// fork/exec can be slow): the card is reserved in `starting`, so concurrent sends for it still start only one.
// Going over config.MaxLive (when set) closes the least recently used idle card. A different backend requires
// an explicit handover and an idle card.
// An idle process started with another effort is replaced (resuming its session): the CLI has no way to change
// effort on a running process, and a typed "/effort" would show in the chat and could start a turn of its own.
// ponytail: a working one keeps its effort until a send finds it idle.
func Start(cid, kind, sid, mode, model, effort string, handover bool) (*Live, error) {
	if kind == "" {
		kind = Default
	}
	Mu.Lock()
	for {
		pending := starting[cid]
		if pending == nil {
			break
		}
		Mu.Unlock()
		if handover {
			return nil, ErrBackendConflict
		}
		<-pending.done // another send is starting it: use that one (or try again if it failed)
		Mu.Lock()
		if pending.cancelled {
			Mu.Unlock()
			return nil, ErrBackendConflict
		}
	}
	old := Registry[cid]
	// An exited process of another backend is only waiting for Reap: a plain send replaces it, no handover needed.
	switching := old != nil && old.Alive() && old.Kind != kind
	if switching {
		if !handover || !old.reserveHandover() {
			Mu.Unlock()
			return nil, ErrBackendConflict
		}
	} else if old != nil && old.Alive() && !old.otherEffort(effort) {
		Mu.Unlock()
		return old, nil
	}
	pending := &startup{done: make(chan struct{}), kind: kind}
	starting[cid] = pending
	if !switching && old != nil {
		delete(Registry, cid)
	}
	Mu.Unlock()
	if !switching && old != nil && old.Alive() {
		old.replace()
	}

	l, err := New(cid, kind, sid, mode, model, effort)

	Mu.Lock()
	abandoned := pending.cancelled && l != nil
	if err == nil && !pending.cancelled {
		Registry[cid] = l
		if switching {
			Mu.Unlock()
			old.replace()
			Mu.Lock()
		}
	} else if switching && Registry[cid] == old {
		old.cancelHandover()
	}
	cancelled := pending.cancelled
	delete(starting, cid)
	close(pending.done)
	var victim *Live
	if err == nil && !cancelled {
		victim = evictLocked(cid)
	}
	Mu.Unlock()
	Changed.Notify()
	if abandoned {
		l.Close()
	}
	if cancelled {
		return nil, ErrBackendConflict
	}
	if victim != nil {
		go victim.Close() // can take 5s: outside Mu
	}
	return l, err
}

// CancelStart lets Stop cancel a request before its provider is ready to receive the first message.
func CancelStart(cid, kind string) (cancelled, alive bool) {
	Mu.Lock()
	defer Mu.Unlock()
	pending := starting[cid]
	if pending == nil || kind != "" && pending.kind != kind {
		return false, false
	}
	pending.cancelled = true
	l := Registry[cid]
	return true, l != nil && l.Alive()
}

// TakeForClose detaches the running process and cancels any replacement still starting. The caller closes the
// returned process outside Mu so its buffered exit reaches the stream as usual.
func TakeForClose(cid, kind string) (*Live, error) {
	Mu.Lock()
	defer Mu.Unlock()
	l, pending := Registry[cid], starting[cid]
	if l != nil && kind != "" && l.Kind != kind && (pending == nil || pending.kind != kind) {
		return nil, ErrBackendConflict
	}
	if pending != nil {
		pending.cancelled = true
	}
	if l != nil {
		l.mu.Lock()
		l.closing = true
		l.mu.Unlock()
		delete(Registry, cid)
	}
	return l, nil
}

// evictLocked removes and returns the least recently used idle card (not working, not keep) when more are running
// than config.MaxLive (if set); else nil. Called with Mu held.
func evictLocked(keep string) *Live {
	if config.MaxLive <= 0 {
		return nil
	}
	var victim *Live
	var cid string
	var at time.Time
	running := 0
	for id, l := range Registry {
		l.mu.Lock()
		alive, idle, last := !l.exited, !l.working(), l.last
		l.mu.Unlock()
		if !alive {
			continue
		}
		running++
		if id != keep && idle && starting[id] == nil && (victim == nil || last.Before(at)) {
			victim, cid, at = l, id, last
		}
	}
	if running <= config.MaxLive || victim == nil {
		return nil
	}
	delete(Registry, cid)
	return victim
}

// Reap closes live agent processes with no traffic for IdleSecs (the next message resumes them).
func Reap() {
	for {
		time.Sleep(60 * time.Second)
		Mu.Lock()
		var idle []*Live
		for cid, l := range Registry {
			if starting[cid] != nil {
				continue
			}
			l.mu.Lock()
			quiet := time.Since(l.last)
			working := l.working()
			stale := l.exited || (!working && quiet > config.IdleSecs*time.Second) || quiet > ReapCap
			l.mu.Unlock()
			if stale {
				idle = append(idle, l)
				delete(Registry, cid)
			}
		}
		Mu.Unlock()
		for _, l := range idle { // outside Mu: a Close can take 5s, and every page's stream takes Mu
			go l.Close()
		}
	}
}

// Working counts the cards a restart would cut off mid-work (see Live.working).
// Load is what the running processes hold: how many there are, and how many approvals wait for an answer. The
// workspace hub asks, to tell which folder needs you and which server can stop.
func Load() (processes, asks int) {
	Mu.Lock()
	defer Mu.Unlock()
	processes = len(starting)
	for _, l := range Registry {
		l.mu.Lock()
		if !l.exited {
			processes++
			asks += len(l.asks)
		}
		l.mu.Unlock()
	}
	return processes, asks
}

func Working() int {
	Mu.Lock()
	defer Mu.Unlock()
	n := 0
	for _, l := range Registry {
		l.mu.Lock()
		if !l.exited && l.working() {
			n++
		}
		l.mu.Unlock()
	}
	return n
}

// KillAll kills every card's process group (and Meta's), and waits up to 2s in all for them to exit, so they're
// reaped before this server exits or execs itself.
func KillAll() {
	Mu.Lock()
	all := make([]*Live, 0, len(Registry)+1)
	for _, l := range Registry {
		all = append(all, l)
	}
	if metaLive != nil {
		all = append(all, metaLive)
	}
	Mu.Unlock()
	deadline := time.After(2 * time.Second)
	for _, l := range all {
		l.Kill()
	}
	for _, l := range all {
		if l.done == nil { // NewForTest
			continue
		}
		select {
		case <-l.done:
		case <-deadline:
			return
		}
	}
}
