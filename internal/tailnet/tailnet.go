// Package tailnet knows Tailscale's address ranges: WireGuard already encrypts traffic to them, so a Drawa that
// talks to another machine over plain HTTP may do so only when the connection lands on one (or on loopback).
// Continue on a host (remoteclient) and multiplayer (share) both dial through DialContext.
//
// 100.64.0.0/10 is also carrier-grade NAT space, which some ISPs and other VPNs use. So an IPv4 address there counts
// as Tailscale's only on a Tailscale interface: Addrs lists only those, and DialContext checks that a connection to
// such an address left from one of them. Tailscale's IPv6 range is its own and needs no such check.
package tailnet

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Prefixes are Tailscale's IPv4 (CGNAT) and IPv6 ULA ranges.
var Prefixes = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// Contains: ip is in Tailscale's ranges. For IPv4 that alone doesn't make it Tailscale's: see the package comment.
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
// Prefer DialContext, which also checks that a 100.64/10 connection went out over Tailscale.
func Dialer() *net.Dialer {
	return &net.Dialer{Timeout: 5 * time.Second, Control: PlainHTTPAllowed}
}

// DialContext dials like Dialer, then refuses a connection to a 100.64/10 address that didn't leave from one of
// this machine's Tailscale addresses: there the range is carrier-grade NAT or another network, not WireGuard.
func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := Dialer().DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if err := overTailscale(conn.RemoteAddr(), conn.LocalAddr(), Addrs()); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func overTailscale(remote, local net.Addr, mine []netip.Addr) error {
	remoteIP, local4 := addrOf(remote), addrOf(local)
	if !remoteIP.Is4() || !Prefixes[0].Contains(remoteIP) {
		return nil // loopback or Tailscale's own IPv6 range: PlainHTTPAllowed already settled it
	}
	for _, addr := range mine {
		if addr == local4 {
			return nil
		}
	}
	return fmt.Errorf("%s is in 100.64.0.0/10 but this machine didn't reach it over Tailscale (is Tailscale up?)", remoteIP)
}

func addrOf(addr net.Addr) netip.Addr {
	if tcp, ok := addr.(*net.TCPAddr); ok {
		ip, _ := netip.AddrFromSlice(tcp.IP)
		return ip.Unmap()
	}
	addrPort, _ := netip.ParseAddrPort(addr.String())
	return addrPort.Addr().Unmap()
}

// isTailscale: the interface is one Tailscale makes (tailscale0 on Linux, Tailscale on Windows, a utun on macOS).
func isTailscale(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "tailscale") {
		return true
	}
	return runtime.GOOS == "darwin" && strings.HasPrefix(lower, "utun")
}

// Addrs are this machine's Tailscale addresses, IPv4 first (none: it isn't on a tailnet). An IPv4 address counts
// only on a Tailscale interface, since 100.64/10 elsewhere is carrier-grade NAT.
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
			if err != nil || !Contains(prefix.Addr()) || (prefix.Addr().Unmap().Is4() && !isTailscale(iface.Name)) {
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
