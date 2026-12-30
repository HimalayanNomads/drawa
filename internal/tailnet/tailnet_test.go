package tailnet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fake puts a tailscale on the PATH that answers with these and logs what it was asked.
func fake(t *testing.T, status, serving string) (asked func() string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$*\" >> " + dir + "/asked\ncase \"$*\" in\n" +
		"'status --json') echo '" + status + "' ;;\n'serve status --json') echo '" + serving + "' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "tailscale"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	return func() string { b, _ := os.ReadFile(filepath.Join(dir, "asked")); return string(b) }
}

func TestShare(t *testing.T) {
	const on = `{"BackendState":"Running","Self":{"DNSName":"mac.tail1.ts.net."},"CertDomains":["mac.tail1.ts.net"]}`
	const start = "serve --bg --https=8765 http://127.0.0.1:8765"
	for _, c := range []struct{ what, status, serving, wantErr string }{
		{"nothing shared yet", on, `{}`, ""},
		{"its own share from before a restart", on, `{"Web":{"mac.tail1.ts.net:8765":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:8765"}}}}}`, ""},
		{"another port's share", on, `{"Web":{"mac.tail1.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}}}`, ""},
		{"something else there", on, `{"Web":{"mac.tail1.ts.net:8765":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:3000"}}}}}`, "already shares"},
		{"signed out", `{"BackendState":"NeedsLogin"}`, `{}`, "isn't connected"},
		{"no certificates", `{"BackendState":"Running","Self":{"DNSName":"mac.tail1.ts.net."}}`, `{}`, "https is off"},
	} {
		asked := fake(t, c.status, c.serving)
		name, err := Share(8765)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) || strings.Contains(asked(), "--bg") {
				t.Errorf("%s: error %v, want %q and nothing shared", c.what, err, c.wantErr)
			}
		} else if err != nil || name != "mac.tail1.ts.net" || !strings.Contains(asked(), start) {
			t.Errorf("%s: %q, %v; asked:\n%s", c.what, name, err, asked())
		}
	}
}
