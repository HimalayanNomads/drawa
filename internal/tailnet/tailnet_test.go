package tailnet

import (
	"net"
	"net/netip"
	"runtime"
	"testing"
)

func TestPlainHTTPReachesOnlyLoopbackOrTailnet(t *testing.T) {
	for address, ok := range map[string]bool{
		"127.0.0.1:8766": true, "[::1]:80": true, "100.75.14.61:80": true, "[fd7a:115c:a1e0::3501:ef2]:80": true,
		"93.184.216.34:80": false, "192.168.1.65:80": false, "[2606:4700::1111]:80": false,
	} {
		if err := PlainHTTPAllowed("tcp", address, nil); (err == nil) != ok {
			t.Errorf("PlainHTTPAllowed(%s) = %v, want allowed=%v", address, err, ok)
		}
	}
}

// 100.64/10 is carrier-grade NAT space too: a connection there counts only when it left from a Tailscale address.
func TestCGNATNeedsATailscaleInterface(t *testing.T) {
	tcp := func(addr string) net.Addr { return net.TCPAddrFromAddrPort(netip.MustParseAddrPort(addr)) }
	mine := []netip.Addr{netip.MustParseAddr("100.101.7.3")}
	for _, c := range []struct {
		remote, local string
		ok            bool
	}{
		{"100.75.14.61:80", "100.101.7.3:51000", true},  // out over tailscale0
		{"100.75.14.61:80", "100.70.0.9:51000", false},  // out over an ISP's CGNAT link
		{"100.75.14.61:80", "192.168.1.5:51000", false}, // routed off the machine
		{"[fd7a:115c:a1e0::2]:80", "[fd7a:115c:a1e0::3]:51000", true},
		{"127.0.0.1:80", "127.0.0.1:51000", true},
	} {
		if err := overTailscale(tcp(c.remote), tcp(c.local), mine); (err == nil) != c.ok {
			t.Errorf("%s from %s: %v, want ok=%v", c.remote, c.local, err, c.ok)
		}
	}
	for name, ok := range map[string]bool{"tailscale0": true, "Tailscale": true, "eth0": false, "wwan0": false} {
		if isTailscale(name) != ok {
			t.Errorf("isTailscale(%q) = %v", name, !ok)
		}
	}
	if isTailscale("utun4") != (runtime.GOOS == "darwin") {
		t.Errorf("utun4 counted on %s", runtime.GOOS)
	}
}
