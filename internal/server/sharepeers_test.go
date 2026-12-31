package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A second browser can't see the first one's connection, so it can't end it while that one is open.
func TestAnotherBrowserHoldsThePeer(t *testing.T) {
	const chrome, firefox = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	if peerElsewhere("g-1", firefox) {
		t.Error("held by nobody")
	}
	holdPeer("g-1", chrome)
	closed := browserOpen(chrome)
	second := browserOpen(chrome)
	closed()
	if !peerElsewhere("g-1", firefox) || peerElsewhere("g-1", chrome) {
		t.Error("the browser holding it isn't the one that may end it")
	}
	second()
	if peerElsewhere("g-1", firefox) {
		t.Error("a closed browser still holds it")
	}
}

// Each browser of a guest's is offered a handoff; one starts the work.
func TestOneBrowserTakesTheWork(t *testing.T) {
	const chrome, firefox = "cccccccccccccccc", "dddddddddddddddd"
	closed := browserOpen(chrome)
	defer browserOpen(firefox)()
	if !claimPeer("takeover:1", chrome) || claimPeer("takeover:1", firefox) || !claimPeer("takeover:1", chrome) {
		t.Error("not the first browser's alone")
	}
	closed()
	if !claimPeer("takeover:1", firefox) {
		t.Error("a closed browser still has it")
	}
}

// Back on the same host with a new code, an agent still at work keeps its tools; on another host it doesn't.
func TestCardsStayOnTheirHost(t *testing.T) {
	t.Cleanup(StopSharing)
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	const ana, ben, cid = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "99999999-9999-4999-8999-99999999999b"
	join := func(host string) {
		if status, body := sharePost(t, srv, map[string]any{"op": "join", "join": map[string]any{"project": "p", "role": "editor", "token": strings.Repeat("a", 64), "host": host}}); status != 200 {
			t.Fatalf("join: %d %s", status, body)
		}
	}
	join(ana)
	currentLink().MarkCard(cid)
	join(ana)
	if !currentLink().IsCard(cid) {
		t.Error("lost by joining again")
	}
	sharePost(t, srv, map[string]any{"op": "leave"})
	join(ana)
	if !currentLink().IsCard(cid) {
		t.Error("lost by leaving first, as the panel says to")
	}
	join(ben)
	if currentLink().IsCard(cid) {
		t.Error("another host's now")
	}
}
