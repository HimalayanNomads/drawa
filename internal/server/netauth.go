// Guards the addresses --net and --tailscale open up. Only a loopback peer (by RemoteAddr: the Host header is the
// client's to forge) skips it, and only on the server's own port: everything on the one Tailscale passes requests to is
// from another device. A valid ?token= is swapped for a cookie so the rest of a browser's own requests
// pass automatically, and an address that guesses wrong too many times is locked out for a while.
package server

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"drawa/internal/config"
)

const (
	netCookie      = "drawa_net"
	maxNetAttempts = 5
	netLockout     = 5 * time.Minute
	maxNetTracked  = 1000
)

var (
	netAuthMu sync.Mutex
	netFails  = map[string]int{}       // remote address -> consecutive wrong tokens
	netLocked = map[string]time.Time{} // remote address -> locked out until
)

// netAuthorized reports whether this request may proceed; when it returns false it has already answered
// (403, or the redirect that drops a valid ?token= from the address bar).
func netAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if loopback(r) {
		return true
	}
	if !config.Shared() { // some proxy on this machine (a share left on for this port): there's no token to ask for
		netRefuse(w, r, "Drawa isn't shared with other devices. Start it with --tailscale or --net to open it there.")
		return false
	}
	addr := remoteAddr(r)
	if lockedOut(addr) {
		netRefuse(w, r, "Too many wrong Drawa links from this device. Wait 5 minutes, then open the link drawa printed in its terminal.")
		return false
	}
	token := r.URL.Query().Get("token")
	if token == "" {
		// ponytail: wrong cookies aren't counted as guesses, so a stale one from an earlier run can't lock the
		// browser out; the 128-bit token is what stops guessing, the lockout is only a backstop for ?token=
		if c, err := r.Cookie(netCookie); err == nil && validNetToken(c.Value) {
			return true
		}
		netRefuse(w, r, staleLink)
		return false
	}
	if !validNetToken(token) {
		netFailed(addr)
		netRefuse(w, r, staleLink)
		return false
	}
	netAuthMu.Lock()
	delete(netFails, addr)
	netAuthMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: netCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.Header.Get("X-Forwarded-Proto") == "https"})
	if r.Method != http.MethodGet {
		return true
	}
	// keep the token out of the address bar, history and Referer: the cookie carries it from here
	u := *r.URL
	q := u.Query()
	q.Del("token")
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.RequestURI(), http.StatusFound)
	return false
}

// staleLink: every start of drawa makes a new token, so the usual cause is a link or cookie from an earlier run.
const staleLink = "This Drawa link is out of date or incomplete: each start of drawa makes a new one. Open the link drawa printed in its terminal (or scan its QR code) again."

// netRefuse answers 403 with words to act on: JSON for the page's own requests (connection.ts shows it as signed
// out), plain text for a page load, which would otherwise be a blank page.
func netRefuse(w http.ResponseWriter, r *http.Request, msg string) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		sendJSON(w, map[string]any{"error": msg, "signedOut": true}, 403)
		return
	}
	http.Error(w, msg, 403)
}

func validNetToken(t string) bool {
	return subtle.ConstantTimeCompare([]byte(t), []byte(config.NetToken)) == 1
}

// lockedOut also drops an expired lock, so the map only holds addresses locked right now.
func lockedOut(addr string) bool {
	netAuthMu.Lock()
	defer netAuthMu.Unlock()
	until, ok := netLocked[addr]
	if ok && time.Now().After(until) {
		delete(netLocked, addr)
		return false
	}
	return ok
}

func netFailed(addr string) {
	netAuthMu.Lock()
	defer netAuthMu.Unlock()
	if len(netFails) > maxNetTracked { // ponytail: a flood of addresses resets everyone's count; per-subnet if that's abused
		netFails = map[string]int{}
		for a, until := range netLocked {
			if time.Now().After(until) {
				delete(netLocked, a)
			}
		}
	}
	netFails[addr]++
	if netFails[addr] >= maxNetAttempts {
		netLocked[addr] = time.Now().Add(netLockout)
		delete(netFails, addr)
	}
}

func loopback(r *http.Request) bool {
	ip := net.ParseIP(remoteAddr(r))
	return ip != nil && ip.IsLoopback()
}

// fromTailnet marks a request that came in on the port only Tailscale's proxy uses.
type fromTailnet struct{}

// TailnetHandler is Handler for that port. Its requests all arrive over loopback, whoever made them, so where they came
// in is what says they're another device's, not a header a proxy may leave out.
func TailnetHandler() http.Handler {
	h := Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), fromTailnet{}, true)))
	})
}

// remoteAddr is the device a request came from. A proxy on this machine (tailscale serve) connects over loopback and
// names the device in X-Forwarded-For: whatever Host such a request claims, it isn't this machine's own. From anywhere
// else the header is the client's to forge, so it's ignored.
func remoteAddr(r *http.Request) string {
	addr := r.RemoteAddr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		addr = h
	}
	if ip := net.ParseIP(addr); ip != nil && ip.IsLoopback() {
		via := r.Header.Values("X-Forwarded-For")
		if len(via) > 0 || r.Context().Value(fromTailnet{}) != nil {
			return "via " + strings.Join(via, ", ") // never parses as an address, so never as loopback
		}
	}
	return addr
}
