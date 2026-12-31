package share

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A diff that breaks off inside a hunk is refused, not half applied; text after a whole one is still fine.
func TestBrokenHunkIsRefused(t *testing.T) {
	file := "a\nc\ne\n"
	for _, diff := range []string{"@@ -1,3 +1,5 @@\n a\n+b\nc\n+d\n e\n", "@@ -1,1 +1,2 @@\n a\n+b\nc\n+d\n"} {
		if got, err := ApplyPatch(file, diff); err == nil {
			t.Errorf("%q gave %q", diff, got)
		}
	}
	if got, err := ApplyPatch(file, "@@ -1,2 +1,3 @@\n a\n+b\n c\n```\nThat adds b.\n"); err != nil || got != "a\nb\nc\ne\n" {
		t.Errorf("text after the diff: %q, %v", got, err)
	}
}

// Calls past the rate limit, and calls full of made-up arguments, can't fill the audit log.
func TestAuditLogStaysSmall(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n", ConfigFile: `{"roles":{"editor":{"read":["**"],"write":["**"],"perMinute":5}}}`})
	h := newHost(t, root)
	_, token := invite(t, h, "Sam", "editor")
	args := map[string]any{}
	for i := range 20000 {
		args[fmt.Sprint(i, strings.Repeat("k", 50))] = "v"
	}
	for range 50 {
		h.Call(context.Background(), token, "read_file", args, func(Chunk) error { return nil })
		h.Call(context.Background(), token, strings.Repeat("t", 1<<20), nil, func(Chunk) error { return nil })
	}
	frames := []any{}
	for range maxSharedFrames {
		frames = append(frames, map[string]any{"op": "update", "win": "none"})
	}
	for range 50 {
		h.Call(context.Background(), token, "shared", map[string]any{"frames": frames}, func(Chunk) error { return nil })
	}
	log, _ := os.ReadFile(filepath.Join(root, ".drawa", "audit.jsonl"))
	if len(log) > 64<<10 || !bytes.Contains(log, []byte(ErrRateLimited.Error())) || !bytes.Contains(log, []byte("shared_update")) {
		t.Errorf("%d bytes, %d lines", len(log), bytes.Count(log, []byte("\n")))
	}
}

// Looking for links (a walk of the whole project) never holds up the rest of the session.
func TestSlowLinkSearchHoldsNothingUp(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	h := newHost(t, root)
	sam, token := invite(t, h, "Sam", "editor")
	propose(t, h, token, map[string]any{"path": "a.txt", "diff": "@@ -1 +1 @@\n-a\n+b\n", "baseHash": sha("a\n")})
	p := waitPending(t, h, 1)[0]
	h.SetApproval(sam.ID, ApproveAll, "")
	h.guard.links.mu.Lock() // as while it walks
	h.spawn(func() { h.Decide(p.ID, true) })
	h.spawn(func() { h.fileChanged("b.txt") })
	free := true
	for range 30 {
		time.Sleep(5 * time.Millisecond)
		if h.mu.TryLock() {
			h.mu.Unlock()
		} else {
			time.Sleep(20 * time.Millisecond)
			if free = h.mu.TryLock(); !free {
				break
			}
			h.mu.Unlock()
		}
	}
	h.guard.links.mu.Unlock()
	if !free {
		t.Error("the session waits for the walk")
	}
}

// The biggest conversation allowed fits a call over Tailscale, whatever characters it's made of.
func TestBiggestCallFits(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	guest, token := invite(t, h, "Sam", "editor")
	id, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Handback(); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"tool": "handback_context", "args": map[string]any{"id": id, "brief": "b", "transcript": strings.Repeat("<", maxTranscriptBytes)}})
	request := httptest.NewRequest("POST", "http://100.64.0.1:1/v1/call", bytes.NewReader(body))
	request.RemoteAddr = "100.64.0.2:5"
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	answer := httptest.NewRecorder()
	h.tailnetHandler("100.64.0.1:1").ServeHTTP(answer, request)
	if answer.Code != http.StatusOK || strings.Contains(answer.Body.String(), `"error"`) {
		t.Errorf("%d: %.200s", answer.Code, answer.Body.String())
	}
}

// Text that shows in another order than it runs in waits for the host in every mode, and the state read on every
// change leaves the diffs out.
func TestReorderedTextWaits(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, token := invite(t, h, "Sam", "editor")
	h.SetApproval(sam.ID, ApproveAll, "")
	propose(t, h, token, map[string]any{"path": "a.txt", "diff": "@@ -1 +1 @@\n-a\n+/* \u202e return \u2066*/\n", "baseHash": sha("a\n")})
	time.Sleep(200 * time.Millisecond)
	p := waitPending(t, h, 1)[0]
	if p.ReviewNote == "" {
		t.Error("the host isn't told why it waits")
	}
	if shown := h.State()["proposals"].([]Proposal)[0]; shown.Diff != "" {
		t.Error("the state carries the diff")
	}
	if whole, ok := h.Proposal(p.ID); !ok || !strings.Contains(whole.Diff, "\u202e") {
		t.Error("the diff can't be had")
	}
}

// An agent that stops waiting for a relayed call has the host's page told to stop it.
func TestStoppedCallIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	link := &Link{transport: "webrtc", feed: NewFeed(nil), ctx: ctx, cancel: cancel, calls: map[string]chan []Chunk{}}
	call, stop := context.WithCancel(ctx)
	time.AfterFunc(20*time.Millisecond, stop)
	link.CallRaw(call, "run_named_command", nil)
	if lines, _ := link.feed.Since(0); !strings.Contains(strings.Join(lines, ""), `"relay-cancel"`) {
		t.Errorf("the feed: %v", lines)
	}
}
