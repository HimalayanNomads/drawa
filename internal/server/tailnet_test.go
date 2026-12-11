package server

import "testing"

func TestTailnetAllowsOnlyListedOwnersDevices(t *testing.T) {
	oldUsers, oldWhois := tailnetUsers, whois
	t.Cleanup(func() { tailnetUsers, whois = oldUsers, oldWhois })
	owners := map[string]string{"100.66.8.0": "me@example.com", "100.123.24.15": "friend@example.com"}
	whois = func(ip string) string { return owners[ip] }

	tailnetUsers = map[string]bool{"me@example.com": true}
	for addr, want := range map[string]bool{
		"100.66.8.0":    true,  // my device on the tailnet
		"100.123.24.15": false, // someone else's device on the same tailnet
		"100.99.0.1":    false, // a tailnet address whois can't name
		"192.168.1.20":  false, // the LAN: no Tailscale, no entry
		"8.8.8.8":       false,
		"not an ip":     false,
	} {
		if got := tailnetAllowed(addr); got != want {
			t.Errorf("tailnetAllowed(%s) = %v, want %v", addr, got, want)
		}
	}

	tailnetUsers = map[string]bool{"*": true}
	if !tailnetAllowed("100.123.24.15") || tailnetAllowed("192.168.1.20") {
		t.Error("* should let in any tailnet device and nothing else")
	}
}
