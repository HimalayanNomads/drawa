// Package tailnet shares the server with your own devices over Tailscale (`drawa --tailscale`), on an https address:
// browsers allow the microphone only there or on localhost, and Tailscale is what can give this machine a
// certificate they trust. It drives the tailscale command; the requests then arrive from its proxy on loopback, which
// names the device they came from (internal/server's remoteAddr).
package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// macApp is where the Mac app keeps the command when it isn't on the PATH.
const macApp = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

// run is `tailscale args...`, bounded: `serve` waits for ever on a tailnet that hasn't allowed it.
func run(args ...string) ([]byte, error) {
	bin, err := exec.LookPath("tailscale")
	if err != nil {
		if bin, err = exec.LookPath(macApp); err != nil {
			return nil, errors.New("Tailscale isn't installed: get it from https://tailscale.com/download")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("tailscale %s: %w\n%s", args[0], err, strings.TrimSpace(said.String()+string(out)))
	}
	return out, nil
}

// Share serves port on this machine's Tailscale name, at the same port over https, and returns that name. Nothing
// already shared there is replaced.
func Share(port int) (string, error) {
	out, err := run("status", "--json")
	if err != nil {
		return "", err
	}
	var status struct {
		BackendState string
		Self         struct{ DNSName string }
		CertDomains  []string
	}
	if err := json.Unmarshal(out, &status); err != nil {
		return "", fmt.Errorf("tailscale status: %w", err)
	}
	if status.BackendState != "Running" {
		return "", errors.New("Tailscale isn't connected: turn it on and sign in, then start drawa again")
	}
	name := strings.TrimSuffix(status.Self.DNSName, ".")
	if name == "" || len(status.CertDomains) == 0 {
		return "", errors.New("https is off for your tailnet: turn on MagicDNS and HTTPS Certificates at https://login.tailscale.com/admin/dns, then start drawa again")
	}
	if out, err = run("serve", "status", "--json"); err != nil {
		return "", err
	}
	var shared struct {
		Web map[string]struct {
			Handlers map[string]struct{ Proxy string }
		}
	}
	if err := json.Unmarshal(out, &shared); err != nil {
		return "", fmt.Errorf("tailscale serve status: %w", err)
	}
	target := fmt.Sprintf("http://127.0.0.1:%d", port)
	for path, handler := range shared.Web[fmt.Sprintf("%s:%d", name, port)].Handlers {
		if path != "/" || handler.Proxy != target {
			return "", fmt.Errorf("Tailscale already shares something else at https://%s:%d: pick another port with DRAWA_PORT", name, port)
		}
	}
	_, err = run("serve", "--bg", fmt.Sprintf("--https=%d", port), target)
	return name, err
}

// Stop ends what Share started.
func Stop(port int) {
	_, _ = run("serve", fmt.Sprintf("--https=%d", port), "off")
}
