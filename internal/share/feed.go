package share

import (
	"encoding/json"
	"sync"
)

const (
	feedKeep      = 2000
	feedKeepBytes = 16_000_000 // and at most this much text: a line can hold a whole paste or conversation
)

// Feed is an append-only list of JSON lines for this Drawa's own page, read by offset on the page's one
// /api/events stream (the `s=` part): the host's state changes and events to forward to WebRTC guests, or on a
// guest, calls to forward to the host and takeovers to offer. Old lines are dropped past feedKeep and feedKeepBytes; a page that
// fell that far behind refetches the state instead.
type Feed struct {
	mu     sync.Mutex
	lines  []string
	base   int
	size   int
	notify func()
}

// NewFeed makes a feed that calls notify after each push (live.Changed.Notify, which wakes the event streams).
func NewFeed(notify func()) *Feed {
	if notify == nil {
		notify = func() {}
	}
	return &Feed{notify: notify}
}

func (f *Feed) Push(line map[string]any) {
	line["_s"] = 1
	raw, err := json.Marshal(line)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.lines = append(f.lines, string(raw)+"\n")
	f.size += len(raw) + 1
	over := 0
	for over < len(f.lines)-1 && (len(f.lines)-over > feedKeep || f.size > feedKeepBytes) {
		f.size -= len(f.lines[over])
		over++
	}
	if over > 0 {
		f.lines = append([]string(nil), f.lines[over:]...)
		f.base += over
	}
	f.mu.Unlock()
	f.notify()
}

// Since is the lines from offset on, and the offset after them. An offset below what's kept (or past the end,
// after a restart) starts from the oldest line kept, behind a gap line telling the page to refetch.
func (f *Feed) Since(offset int) ([]string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	end := f.base + len(f.lines)
	if offset == end {
		return nil, end
	}
	var out []string
	if offset < f.base || offset > end {
		out = append(out, `{"_s":1,"type":"gap"}`+"\n")
		offset = f.base
	}
	return append(out, f.lines[offset-f.base:]...), end
}

// End is the offset a page starting to read now begins at.
func (f *Feed) End() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.base + len(f.lines)
}
