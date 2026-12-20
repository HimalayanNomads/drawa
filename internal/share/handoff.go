package share

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
)

const (
	maxHandoffBytes = 96 << 10
	releaseGrace    = 3 * time.Minute
)

type handoffState struct {
	active   string // the guest holding the work
	id       string
	markdown string
	returnTo string // the guest allowed to send one reply after release
	deadline time.Time
}

func init() {
	// Page calls use the same authenticated channels as project tools.
	tools["handoff_context"] = func(_ context.Context, c *call, args map[string]any) error {
		h := c.host
		h.mu.Lock()
		document := h.markdown
		allowed := h.active == c.guest.ID && h.id == str(args, "id")
		h.mu.Unlock()
		if !allowed {
			return errors.New("this handoff is no longer available")
		}
		return c.say(document)
	}
	tools["handback_context"] = func(_ context.Context, c *call, args map[string]any) error {
		document := str(args, "markdown")
		if err := checkHandoff(document); err != nil {
			return err
		}
		h := c.host
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.returnTo != c.guest.ID || h.id != str(args, "id") || time.Now().After(h.deadline) {
			return errors.New("this handback is no longer accepting context")
		}
		h.returnTo = ""
		h.feed.Push(map[string]any{"type": "handback", "id": h.id, "guest": c.guest.Name, "markdown": document})
		return nil
	}
	onKick = append(onKick, func(h *Host, guest string) {
		if h.active == guest || h.returnTo == guest {
			h.handoffState = handoffState{}
		}
	})
}

func checkHandoff(document string) error {
	if len(document) > maxHandoffBytes || strings.TrimSpace(document) == "" {
		return errors.New("handoff Markdown must be between 1 byte and 96 KiB")
	}
	return nil
}

// Handoff sends a small notification first so the full conversation can travel in the usual response chunks.
func (h *Host) Handoff(guestID, document string) (string, error) {
	if err := checkHandoff(document); err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	guest := h.guests[guestID]
	if guest == nil || guest.Transport == "" {
		return "", errors.New("that guest isn't connected")
	}
	if previous := h.guests[h.active]; previous != nil {
		h.pushLocked(previous, Event{Type: "release", Reason: "This handoff was replaced."})
	}
	id := randomHex(16)
	h.handoffState = handoffState{active: guestID, id: id, markdown: document}
	h.pushLocked(guest, Event{Type: "takeover", Handoff: id})
	h.changed()
	h.guard.Record(AuditEntry{Guest: guestID, Name: guest.Name, Tool: "handoff", Result: "ok"})
	return id, nil
}

func (h *Host) Handback() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	guest := h.guests[h.active]
	if guest == nil {
		return errors.New("no guest holds the work")
	}
	h.returnTo, h.deadline = h.active, time.Now().Add(releaseGrace)
	h.active, h.markdown = "", ""
	h.pushLocked(guest, Event{Type: "release", Handoff: h.id, Reason: "The host is taking the work back."})
	h.changed()
	return nil
}

// cleanItem keeps connection notices on one printable line.
func cleanItem(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, s)
	return limitText(strings.TrimSpace(strings.ReplaceAll(s, "```", "'''")), 300)
}
