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

// A pattern that could never match is refused, and both spellings of an accented name are the same one.
func TestPatternsThatMatchNothing(t *testing.T) {
	for _, pattern := range []string{"./private/", "a/./b", ".", " private/", "private/ "} {
		if checkPattern(pattern) == nil {
			t.Errorf("%q is taken", pattern)
		}
	}
	for _, name := range [][2]string{{"donn\u00e9es", "donne\u0301es"}, {"\u0439\u043e\u0434", "\u0438\u0306\u043e\u0434"}, {"\ud55c", "\u1112\u1161\u11ab"}, {"\u304c", "\u304b\u3099"}, {"\u1ebf", "e\u0302\u0301"}} {
		for _, pair := range [][2]string{name, {name[1], name[0]}} {
			if !matchAny([]string{pair[0] + "/"}, pair[1]+"/x.txt", true) {
				t.Errorf("%+q doesn't cover %+q", pair[0], pair[1])
			}
		}
	}
	if matchAny([]string{"donn\u00e9es/", "\u5ba2\u6237/", "\u0434\u043e\u043c/"}, "donnees/\u6587\u6863/\u0441\u043e\u043d", true) {
		t.Error("other names are covered too")
	}
}

func TestInstallAndBuildFilesAlwaysAsk(t *testing.T) {
	for _, rel := range []string{"requirements.txt", "requirements-dev.txt", "Pipfile.lock", "poetry.lock", "Cargo.lock", "docker-compose.override.yml", "web/vite.config.ts", "go.sum"} {
		if !matchAny(BuiltinAlwaysAsk, rel, true) {
			t.Errorf("%s is written without asking", rel)
		}
	}
}

// Lines that look like a second file's header, after a hunk whose count was too short, aren't dropped in silence.
func TestShortCountIsRefused(t *testing.T) {
	if got, err := ApplyPatch("a\n-- old note\n", "@@ -1 +1 @@\n-a\n+b\n--- old note\n+-- new note\n"); err == nil {
		t.Errorf("gave %q", got)
	}
}

// The same edit sent again while it waits is one proposal, and its decision reaches both calls.
func TestSameEditTwiceIsOneProposal(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	_, token := invite(t, h, "Sam", "editor")
	edit := map[string]any{"path": "a.txt", "diff": "@@ -1 +1 @@\n-a\n+b\n", "baseHash": sha("a\n")}
	first, second := propose(t, h, token, edit), propose(t, h, token, edit)
	time.Sleep(200 * time.Millisecond)
	h.Decide(waitPending(t, h, 1)[0].ID, true)
	for _, answer := range []<-chan string{first, second} {
		if got := <-answer; !strings.Contains(got, "approved and written") {
			t.Error(got)
		}
	}
	if n := len(h.State()["proposals"].([]Proposal)); n != 1 {
		t.Errorf("%d proposals", n)
	}
}

// A decision made after a WebRTC guest was gone, but before anyone noticed, is told when they're back.
func TestDecisionInADeadChannelIsToldAgain(t *testing.T) {
	for _, noticed := range []bool{true, false} {
		h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
		sam, _ := relayed(t, h, "Sam")
		h.mu.Lock()
		h.pushLocked(h.guests[sam.ID], Event{Type: "proposal", Proposal: "p-1", Path: "a.txt", State: StateApproved})
		h.mu.Unlock()
		if noticed {
			h.Dropped(sam.ID)
		}
		if _, _, err := h.Reinvite(sam.ID); err != nil {
			t.Fatal(err)
		}
		if held := h.Held(sam.ID); len(held) != 1 || held[0].Proposal != "p-1" {
			t.Errorf("noticed %v: %v", noticed, held)
		}
	}
}
