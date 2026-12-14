// Package tailnet knows Tailscale's address ranges: WireGuard already encrypts traffic to them, so a Drawa that
// talks to another machine over plain HTTP may do so only when the connection lands on one (or on loopback).
// Continue on a host (remoteclient) and multiplayer (share) both dial through Dialer.
package tailnet

import (
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// Prefixes are Tailscale's IPv4 (CGNAT) and IPv6 ULA ranges.
var Prefixes = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// Contains: ip is a Tailscale address.
// ponytail: 100.64.0.0/10 is also carrier-grade NAT space; fine while Tailscale routes that range, else check
// the interface too.
func Contains(ip netip.Addr) bool {
	ip = ip.Unmap()
	return Prefixes[0].Contains(ip) || Prefixes[1].Contains(ip)
}

// PlainHTTPAllowed is a net.Dialer Control that lets a plain-HTTP connection reach only loopback or a Tailscale
// address. It checks the resolved IP at dial time, so a name that later resolves somewhere public never gets a
// key in clear text.
func PlainHTTPAllowed(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || Contains(ip) {
		return nil
	}
	return fmt.Errorf("http:// reaches only loopback or Tailscale addresses, not %s; use https", ip)
}

// Dialer dials only what PlainHTTPAllowed accepts. Use it with no proxy: a proxy would carry the key past the check.
func Dialer() *net.Dialer {
	return &net.Dialer{Timeout: 5 * time.Second, Control: PlainHTTPAllowed}
}

// Addrs are this machine's Tailscale addresses, IPv4 first (none: it isn't on a tailnet).
func Addrs() []netip.Addr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var v4, v6 []netip.Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil || !Contains(prefix.Addr()) {
				continue
			}
			if prefix.Addr().Is4() {
				v4 = append(v4, prefix.Addr())
			} else {
				v6 = append(v6, prefix.Addr())
			}
		}
	}
	return append(v4, v6...)
}
