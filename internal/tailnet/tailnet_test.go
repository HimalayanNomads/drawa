package tailnet

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const on = `{"BackendState":"Running","Self":{"DNSName":"mac.tail1.ts.net."},"CertDomains":["mac.tail1.ts.net"]}`

// script stands in for the tailscale command: it answers with $FAKE_STATUS and $FAKE_SERVING, logs what it was asked in
// $FAKE_DIR, and shares while it runs, as the real one does in the foreground.
const script = `#!/bin/sh
echo "$*" >> "$FAKE_DIR/asked"
case "$*" in
'status --json') echo "$FAKE_STATUS" ;;
'serve status --json') if kill -0 "$(cat "$FAKE_DIR/up")"; then echo '{"Foreground":{"a":{"TCP":{"8765":{"HTTPS":true}},"Web":{"mac.tail1.ts.net:8765":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:5001"}}}}}}}'; else echo "$FAKE_SERVING"; fi 2>/dev/null ;;
serve*) echo $$ > "$FAKE_DIR/up"; exec sleep 60 ;;
esac
`

// install puts the fake on the PATH, once per test: macOS takes half a second to look a new program over.
func install(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tailscale"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/bin:/usr/bin")
}

// answer sets what the fake says. asked is what it was asked since, sharing whether its share is up.
func answer(t *testing.T, status, serving string) (asked func() string, sharing func() bool) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FAKE_DIR", dir)
	t.Setenv("FAKE_STATUS", status)
	t.Setenv("FAKE_SERVING", serving)
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return strings.TrimSpace(string(b))
	}
	return func() string { return read("asked") }, func() bool {
		pid, err := strconv.Atoi(read("up"))
		return err == nil && syscall.Kill(pid, 0) == nil
	}
}

func TestShare(t *testing.T) {
	install(t)
	const start = "serve --https=8765 http://127.0.0.1:5001"
	at := func(target string) string {
		return `"Web":{"mac.tail1.ts.net:8765":{"Handlers":{"/":{"Proxy":"` + target + `"}}}}`
	}
	for _, c := range []struct{ what, status, serving, wantErr string }{
		{"nothing shared yet", on, `{}`, ""},
		{"another port's share", on, `{"TCP":{"443":{"HTTPS":true}},"Web":{"mac.tail1.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}}}`, ""},
		{"another port's Funnel", on, `{"AllowFunnel":{"mac.tail1.ts.net:443":true}}`, ""},
		{"something else there", on, `{` + at("http://127.0.0.1:3000") + `}`, "already shares"},
		{"the same share, which isn't Drawa's", on, `{` + at("http://127.0.0.1:5001") + `}`, "already shares"},
		{"another command's share there", on, `{"Foreground":{"x":{` + at("http://127.0.0.1:3000") + `}}}`, "already shares"},
		{"a TCP share there", on, `{"TCP":{"8765":{"TCPForward":"127.0.0.1:22"}}}`, "already shares"},
		{"Funnel on there", on, `{"AllowFunnel":{"mac.tail1.ts.net:8765":true}}`, "whole internet"},
		{"signed out", `{"BackendState":"NeedsLogin"}`, `{}`, "isn't connected"},
		{"no certificates", `{"BackendState":"Running","Self":{"DNSName":"mac.tail1.ts.net."}}`, `{}`, "https is off"},
	} {
		asked, sharing := answer(t, c.status, c.serving)
		name, err := Share(8765, 5001)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) || strings.Contains(asked(), "--https") {
				t.Errorf("%s: error %v, want %q and nothing shared", c.what, err, c.wantErr)
			}
			continue
		}
		if err != nil || name != "mac.tail1.ts.net" || !strings.Contains(asked(), start) || !sharing() {
			t.Errorf("%s: %q, %v; asked:\n%s", c.what, name, err, asked())
		}
		if Stop(); sharing() {
			t.Errorf("%s: still shared after Stop", c.what)
		}
	}
}

// Killed outright, with no chance to clean up, a process takes its share with it.
func TestShareDiesWithProcess(t *testing.T) {
	if os.Getenv("SHARE_AND_HANG") != "" {
		if _, err := Share(8765, 5001); err != nil {
			t.Fatal(err)
		}
		select {}
	}
	install(t)
	_, sharing := answer(t, on, `{}`)
	cmd := exec.Command(os.Args[0], "-test.run=^TestShareDiesWithProcess$")
	cmd.Env = append(os.Environ(), "SHARE_AND_HANG=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	until := func(want bool) bool {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if sharing() == want {
				return true
			}
		}
		return false
	}
	up := until(true)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if !up {
		t.Fatal("never shared")
	}
	if !until(false) {
		t.Error("the share outlived the process that made it")
	}
}
