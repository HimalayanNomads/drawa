// Package tailnet shares the server on your Tailscale network (`drawa --tailscale`), at an https address: browsers
// allow the microphone only there or on localhost, and Tailscale is what can give this machine a certificate they trust.
// It drives the tailscale command, whose proxy passes requests to a loopback port only it is told of (internal/server's
// TailnetHandler), so none of them can pass for one made on this machine.
package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// macApp is where the Mac app keeps the command when it isn't on the PATH.
const macApp = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

// command is where the tailscale command is.
func command() (string, error) {
	for _, name := range []string{"tailscale", macApp} {
		if bin, err := exec.LookPath(name); err == nil {
			return bin, nil
		}
	}
	return "", errors.New("Tailscale isn't installed: get it from https://tailscale.com/download")
}

// run is `tailscale args...`, bounded.
func run(args ...string) ([]byte, error) {
	bin, err := command()
	if err != nil {
		return nil, err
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

// site is what Tailscale serves at one name and port.
type site struct {
	Handlers map[string]struct{ Proxy string }
}

// config is `tailscale serve status --json`: the shares that last (--bg), and under Foreground those that end with the
// command that made them.
type config struct {
	TCP         map[string]struct{ HTTPS bool }
	Web         map[string]site
	AllowFunnel map[string]bool
	Foreground  map[string]config
}

func serving() (config, error) {
	var c config
	out, err := run("serve", "status", "--json")
	if err == nil {
		if err = json.Unmarshal(out, &c); err != nil {
			err = fmt.Errorf("tailscale serve status: %w", err)
		}
	}
	return c, err
}

// taken reports whether something is shared at name:port already, and whether Funnel opens it to the internet.
func (c config) taken(name string, port int) (shared, public bool) {
	at := fmt.Sprintf("%s:%d", name, port)
	_, tcp := c.TCP[fmt.Sprint(port)]
	_, web := c.Web[at]
	shared, public = tcp || web, c.AllowFunnel[at]
	for _, f := range c.Foreground {
		s, p := f.taken(name, port)
		shared, public = shared || s, public || p
	}
	return shared, public
}

// serves reports whether name:port passes requests to target.
func (c config) serves(name string, port int, target string) bool {
	if c.Web[fmt.Sprintf("%s:%d", name, port)].Handlers["/"].Proxy == target {
		return true
	}
	for _, f := range c.Foreground {
		if f.serves(name, port, target) {
			return true
		}
	}
	return false
}

// keeper runs a command until its own stdin closes. Drawa holds the other end, which the system closes however Drawa
// ends (a crash and SIGKILL included), and Tailscale drops a foreground share when the command serving it ends: so the
// share can't outlive Drawa. It has a process group of its own, for kill 0.
const keeper = `( "$@"; kill 0 ) & read x; kill 0`

const (
	startWait = 15 * time.Second // `serve` waits for ever on a tailnet that hasn't allowed it
	againWait = 5 * time.Second  // before sharing again, twice as long after each try that fails,
	againMost = time.Minute      // up to this: Tailscale may be off for the day
	goneWait  = 3 * time.Second
)

// share is one running `tailscale serve`.
type share struct {
	hold io.Closer     // closing it ends the share
	done chan struct{} // closed when it has ended
	said strings.Builder
	up   func() bool // whether Tailscale lists it
}

// end waits for Tailscale to drop the share too, a moment after the command has gone: until then the port isn't free.
func (s *share) end() {
	s.hold.Close()
	<-s.done
	for end := time.Now().Add(goneWait); s.up() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
}

var (
	mu      sync.Mutex
	current *share
	stopped bool
)

// Share serves the loopback port `to` at port on this machine's Tailscale name, over https, and returns that name. It
// refuses a port where anything is shared already. The share ends with this process, or at Stop.
func Share(port, to int) (string, error) {
	name, s, err := start(port, to)
	if err != nil {
		return "", err
	}
	mu.Lock()
	current, stopped = s, false
	mu.Unlock()
	go keep(port, to, s)
	return name, nil
}

// keep shares again when the command ends by itself, as it does when Tailscale restarts.
func keep(port, to int, s *share) {
	for {
		<-s.done
		for wait := againWait; ; wait = min(2*wait, againMost) {
			mu.Lock()
			over := stopped
			mu.Unlock()
			if over {
				return
			}
			time.Sleep(wait)
			_, next, err := start(port, to)
			if err != nil {
				continue // Tailscale is still off, say
			}
			mu.Lock()
			if stopped {
				mu.Unlock()
				next.end()
				return
			}
			current, s = next, next
			mu.Unlock()
			break
		}
	}
}

// Stop ends what Share started, and waits for that. Only a restart needs it, to share the same port again: any other
// way of ending ends the share too.
func Stop() {
	mu.Lock()
	s := current
	current, stopped = nil, true
	mu.Unlock()
	if s != nil {
		s.end()
	}
}

// start checks that Tailscale can share here and that the port is free there, then shares.
func start(port, to int) (string, *share, error) {
	out, err := run("status", "--json")
	if err != nil {
		return "", nil, err
	}
	var status struct {
		BackendState string
		Self         struct{ DNSName string }
		CertDomains  []string
	}
	if err := json.Unmarshal(out, &status); err != nil {
		return "", nil, fmt.Errorf("tailscale status: %w", err)
	}
	if status.BackendState != "Running" {
		return "", nil, errors.New("Tailscale isn't connected: turn it on and sign in, then start drawa again")
	}
	name := strings.TrimSuffix(status.Self.DNSName, ".")
	if name == "" || len(status.CertDomains) == 0 {
		return "", nil, errors.New("https is off for your tailnet: turn on MagicDNS and HTTPS Certificates at https://login.tailscale.com/admin/dns, then start drawa again")
	}
	now, err := serving()
	if err != nil {
		return "", nil, err
	}
	if shared, public := now.taken(name, port); public {
		return "", nil, fmt.Errorf("Tailscale Funnel is on for port %d, which would open Drawa to the whole internet: turn it off with `tailscale funnel --https=%d off`, or pick another port with DRAWA_PORT", port, port)
	} else if shared {
		return "", nil, fmt.Errorf("Tailscale already shares something at https://%s:%d: turn that off with `tailscale serve --https=%d off`, or pick another port with DRAWA_PORT", name, port, port)
	}
	bin, err := command()
	if err != nil {
		return "", nil, err
	}
	target := fmt.Sprintf("http://127.0.0.1:%d", to)
	cmd := exec.Command("/bin/sh", "-c", keeper, "sh", bin, "serve", fmt.Sprintf("--https=%d", port), target)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	s := &share{done: make(chan struct{}), up: func() bool {
		now, err := serving()
		return err == nil && now.serves(name, port, target)
	}}
	cmd.Stdout, cmd.Stderr = &s.said, &s.said
	if s.hold, err = cmd.StdinPipe(); err != nil {
		return "", nil, err
	}
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	go func() {
		_ = cmd.Wait()
		close(s.done)
	}()
	for late := time.After(startWait); ; {
		if s.up() {
			return name, s, nil
		}
		select {
		case <-s.done:
		case <-late:
			s.end()
		case <-time.After(100 * time.Millisecond):
			continue
		}
		return "", nil, fmt.Errorf("tailscale serve didn't start\n%s", strings.TrimSpace(s.said.String()))
	}
}
