package server

import "testing"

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
