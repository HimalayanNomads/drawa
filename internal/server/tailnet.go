package server

import (
	"encoding/json"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"drawa/internal/procx"
)

// With DRAWA_NET_TAILSCALE set, Tailscale stands in for the --net token: a device reaching Drawa over the tailnet
// whose owner is listed (comma-separated Tailscale logins, or * for any device on the tailnet) gets in without a
// link, and everything else, the LAN included, is told to connect to Tailscale. The owner comes from
// `tailscale whois`, so a tailnet shared with someone else doesn't hand them this Drawa.
var tailnetUsers = func() map[string]bool {
	users := map[string]bool{}
	for _, login := range strings.Split(os.Getenv("DRAWA_NET_TAILSCALE"), ",") {
		if login = strings.TrimSpace(login); login != "" {
			users[login] = true
		}
	}
	return users
}()

// Tailscale's address ranges; WireGuard authenticates and encrypts everything arriving from them.
var tailnetRanges = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

const vpnRequired = "VPN connection required: open this Drawa from a device connected to Tailscale and signed in to an allowed account."

// whois names the Tailscale login that owns the device at ip ("" when it can't tell). A variable so tests can stub it.
var whois = func(ip string) string {
	result, err := procx.RunEnvIn("", 3*time.Second, "", nil, "tailscale", "whois", "--json", ip)
	if err != nil || result.Code != 0 {
		return ""
	}
	var who struct{ UserProfile struct{ LoginName string } }
	if json.Unmarshal([]byte(result.Stdout), &who) != nil {
		return ""
	}
	return who.UserProfile.LoginName
}

type whoisCall struct {
	done  chan struct{}
	login string
}

var whoisCache = struct {
	sync.Mutex
	logins   map[string]string
	until    map[string]time.Time
	inflight map[string]*whoisCall
}{logins: map[string]string{}, until: map[string]time.Time{}, inflight: map[string]*whoisCall{}}

// whoisLogin is whois with a minute's memory, since every request of a page load would otherwise run it. Only an
// answer is kept: a failed lookup (tailscaled restarting) is tried again on the next request rather than locking
// the device out for the minute. Requests that miss at once share one lookup.
func whoisLogin(ip string) string {
	c := &whoisCache
	c.Lock()
	if time.Now().Before(c.until[ip]) {
		login := c.logins[ip]
		c.Unlock()
		return login
	}
	if call := c.inflight[ip]; call != nil {
		c.Unlock()
		<-call.done
		return call.login
	}
	call := &whoisCall{done: make(chan struct{})}
	c.inflight[ip] = call
	c.Unlock()

	call.login = whois(ip)
	c.Lock()
	delete(c.inflight, ip)
	if call.login != "" {
		if len(c.logins) > maxNetTracked { // ponytail: a flood of addresses empties the cache; lookups just rerun
			c.logins, c.until = map[string]string{}, map[string]time.Time{}
		}
		c.logins[ip], c.until[ip] = call.login, time.Now().Add(time.Minute)
	}
	c.Unlock()
	close(call.done)
	return call.login
}

// tailnetAllowed reports whether a request from addr is a listed owner's device on the tailnet. Even with *,
// tailscaled has to name the device's owner: 100.64.0.0/10 is also carrier-grade NAT space, so an address in it
// alone proves nothing.
func tailnetAllowed(addr string) bool {
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	if !tailnetRanges[0].Contains(ip) && !tailnetRanges[1].Contains(ip) {
		return false
	}
	login := whoisLogin(ip.String())
	return login != "" && (tailnetUsers["*"] || tailnetUsers[login])
}
