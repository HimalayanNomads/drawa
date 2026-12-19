package server

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stubWhois swaps in a whois and a fresh cache for one test.
func stubWhois(t *testing.T, users map[string]bool, lookup func(string) string) {
	oldUsers, oldWhois := tailnetUsers, whois
	t.Cleanup(func() { tailnetUsers, whois = oldUsers, oldWhois })
	tailnetUsers, whois = users, lookup
	whoisCache.Lock()
	whoisCache.logins, whoisCache.until, whoisCache.inflight = map[string]string{}, map[string]time.Time{}, map[string]*whoisCall{}
	whoisCache.Unlock()
}

func TestTailnetAllowsOnlyListedOwnersDevices(t *testing.T) {
	owners := map[string]string{"100.66.8.0": "me@example.com", "100.123.24.15": "friend@example.com"}
	stubWhois(t, map[string]bool{"me@example.com": true}, func(ip string) string { return owners[ip] })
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
	if tailnetAllowed("100.99.0.1") {
		t.Error("* let in a 100.64.0.0/10 address tailscaled can't name (CGNAT, not the tailnet)")
	}
}

func TestTailnetRetriesAFailedLookupAndSharesOne(t *testing.T) {
	var calls atomic.Int32
	up := atomic.Bool{}
	release := make(chan struct{})
	stubWhois(t, map[string]bool{"me@example.com": true}, func(string) string {
		calls.Add(1)
		<-release
		if up.Load() {
			return "me@example.com"
		}
		return ""
	})

	// tailscaled is down: refused, but not remembered
	close(release)
	if tailnetAllowed("100.66.8.0") {
		t.Fatal("allowed with no owner")
	}
	up.Store(true)
	if !tailnetAllowed("100.66.8.0") {
		t.Fatal("a failed lookup was cached: the owner's device stays locked out")
	}

	// requests that miss together run one lookup
	stubWhois(t, map[string]bool{"me@example.com": true}, func(string) string {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
		return "me@example.com"
	})
	calls.Store(0)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !tailnetAllowed("100.66.8.1") {
				t.Error("refused the owner")
			}
		}()
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("whois ran %d times for one address, want 1", n)
	}
}
