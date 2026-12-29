package hub

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"drawa/internal/config"
	"drawa/internal/server"
)

// The test binary doubles as the child: the real server.Handler, bound to the folder it was given.
func TestMain(m *testing.M) {
	if config.Child {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(config.Port))
		if err != nil {
			os.Exit(1)
		}
		go func() { io.Copy(io.Discard, os.Stdin); os.Exit(0) }()
		http.Serve(ln, server.Handler())
	}
	os.Exit(m.Run())
}

const (
	host   = "127.0.0.1:8765" // config.Hosts in a test run
	origin = "http://" + host
)

func setup(t *testing.T) (*Hub, *httptest.Server) {
	t.Helper()
	if config.Port != 8765 {
		t.Skip("DRAWA_PORT is set")
	}
	t.Setenv("HOME", t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(exe)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(func() { h.Stop(); srv.Close() })
	return h, srv
}

func folder(t *testing.T) string {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func do(t *testing.T, srv *httptest.Server, method, path, host, origin, body string, header ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestTwoWorkspaces(t *testing.T) {
	h, srv := setup(t)
	a, b := folder(t), folder(t)
	for _, root := range []string{a, b} {
		id := h.Add(root, os.Environ(), "")
		status, body := do(t, srv, "GET", "/w/"+id+"/api/info", host, "", "")
		var info struct{ Root string }
		json.Unmarshal([]byte(body), &info)
		if status != 200 || info.Root != root {
			t.Fatalf("%s: %d %s, want its own root %s", id, status, body, root)
		}
	}

	// the event stream arrives as it is written, not when it ends
	req, _ := http.NewRequest("GET", srv.URL+"/w/"+idFor(a)+"/api/events?page=0123456789abcdef&c=none:0:", nil)
	req.Host = host
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	res.Body.Close()
	if res.StatusCode != 200 || err != nil {
		t.Fatalf("events: %d %q %v", res.StatusCode, line, err)
	}

	// a child's own port is useless without the hub's secret
	h.mu.Lock()
	port := h.children[idFor(a)].port
	h.mu.Unlock()
	direct, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	direct.Body.Close()
	if direct.StatusCode != 403 {
		t.Errorf("direct to child: %d, want 403", direct.StatusCode)
	}

	// closing stops that one only
	if status, body := do(t, srv, "POST", "/api/hub/close", host, origin, `{"id":"`+idFor(a)+`"}`); status != 200 {
		t.Fatal(status, body)
	}
	if status, _ := do(t, srv, "GET", "/w/"+idFor(a)+"/api/info", host, "", ""); status != 503 {
		t.Errorf("closed workspace: %d, want 503", status)
	}
	if status, _ := do(t, srv, "GET", "/w/"+idFor(b)+"/api/info", host, "", ""); status != 200 {
		t.Errorf("other workspace: %d, want 200", status)
	}
}

func TestCrashStaysUntilRestart(t *testing.T) {
	h, srv := setup(t)
	id := h.Add(folder(t), os.Environ(), "")
	c, err := h.child(id, false)
	if err != nil {
		t.Fatal(err)
	}
	c.cmd.Process.Kill()
	<-c.done
	if status, _ := do(t, srv, "GET", "/w/"+id+"/api/info", host, "", ""); status != 503 {
		t.Errorf("after a crash: %d, want 503", status)
	}
	if status, body := do(t, srv, "POST", "/api/hub/restart", host, origin, `{"id":"`+id+`"}`); status != 200 {
		t.Fatal(status, body)
	}
	if status, _ := do(t, srv, "GET", "/w/"+id+"/api/info", host, "", ""); status != 200 {
		t.Errorf("after restart: %d, want 200", status)
	}
}

func TestHubChecks(t *testing.T) {
	h, srv := setup(t)
	id := h.Add(folder(t), os.Environ(), "")
	add := `{"root":"` + folder(t) + `"}`
	for _, c := range []struct {
		name, method, path, host, origin, body string
		header                                 []string
		want                                   int
	}{
		{"bad host", "GET", "/w/" + id + "/api/info", "evil.com", "", "", nil, 403},
		{"cross-site GET", "GET", "/w/" + id + "/api/info", host, "", "", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"POST evil origin", "POST", "/w/" + id + "/api/shell", host, "http://evil.com", "{}", nil, 403},
		{"POST form", "POST", "/w/" + id + "/api/shell", host, origin, "a=1", []string{"Content-Type", "text/plain"}, 415},
		{"menu, evil origin", "POST", "/api/hub/close", host, "http://evil.com", `{"id":"` + id + `"}`, nil, 403},
		{"add without key", "POST", "/hub/add", host, "", add, nil, 403},
		{"add from a page", "POST", "/hub/add", host, origin, add, []string{server.KeyHeader, h.key}, 403},
		{"add with key", "POST", "/hub/add", host, "", add, []string{server.KeyHeader, h.key}, 200},
		{"status with key", "POST", "/hub/status", host, "", "", []string{server.KeyHeader, h.key}, 200},
		{"stop without key", "POST", "/hub/stop", host, "", "", nil, 403},
		{"stop from a page", "POST", "/hub/stop", host, origin, "", []string{server.KeyHeader, h.key}, 403},
		{"unprefixed api", "GET", "/api/files", host, "", "", nil, 404},
		{"mcp through hub", "POST", "/w/" + id + "/mcp/x/y", host, "", "{}", nil, 404},
		{"unknown workspace", "GET", "/w/nope/api/info", host, "", "", nil, 404},
		{"root", "GET", "/", host, "", "", nil, 302},
	} {
		if status, body := do(t, srv, c.method, c.path, c.host, c.origin, c.body, c.header...); status != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, status, body, c.want)
		}
	}
}

func TestRegistryFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspaces.json")
	if reg, err := loadRegistry(path); err != nil || len(reg.Workspaces) != 0 {
		t.Fatal("missing file:", reg, err)
	}
	os.WriteFile(path, []byte(`{"workspaces":[{"id":"../x","root":"/a/b","open":true,"child":{"pid":1,"status":"running"}}]}`), 0o600)
	reg, err := loadRegistry(path)
	if err != nil || len(reg.Workspaces) != 1 || reg.Workspaces[0].Child.PID != 0 || reg.Workspaces[0].ID != idFor("/a/b") {
		t.Fatalf("stale child or hand-edited id kept: %+v %v", reg.Workspaces, err)
	}

	t.Setenv("HOME", t.TempDir())
	d, _ := dir()
	os.MkdirAll(d, 0o700)
	os.WriteFile(filepath.Join(d, "workspaces.json"), []byte("{broken"), 0o600)
	h, err := New("unused")
	if err != nil {
		t.Fatal(err)
	}
	h.Add("/a/b", []string{"SECRET=1"}, "")
	if data, _ := os.ReadFile(filepath.Join(d, "workspaces.json")); string(data) != "{broken" {
		t.Errorf("a file that doesn't parse was written over: %s", data)
	}
}

func TestOnlyNamedEnvIsSaved(t *testing.T) {
	h, _ := setup(t)
	h.Add("/a/b", []string{"SECRET=hunter2", "CLAUDE_CONFIG_DIR=/c"}, "1:/a/b")
	data, _ := os.ReadFile(h.path)
	if strings.Contains(string(data), "hunter2") || strings.Contains(string(data), "1:/a/b") || !strings.Contains(string(data), `"CLAUDE_CONFIG_DIR": "/c"`) {
		t.Errorf("saved: %s", data)
	}
}

func TestStoppingIsQuiet(t *testing.T) {
	c := &child{}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stderr
	os.Stderr = write
	defer func() { os.Stderr = was }()
	proxyLog{c}.Write([]byte("crash"))
	c.ending.Store(true)
	proxyLog{c}.Write([]byte("stopped"))
	write.Close()
	if got, _ := io.ReadAll(read); string(got) != "crash" {
		t.Errorf("logged %q", got)
	}
}

// Only the hub says a request came from another device: what a client claims is dropped.
func TestDeviceHeader(t *testing.T) {
	got := make(chan string, 1)
	to := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got <- r.Header.Get(server.RemoteHeader) }))
	defer to.Close()
	port, _ := strconv.Atoi(to.URL[strings.LastIndex(to.URL, ":")+1:])
	for _, c := range []struct {
		device bool
		want   string
	}{{false, ""}, {true, "1"}} {
		req := httptest.NewRequest("GET", "/api/info", nil)
		req.Header.Set(server.RemoteHeader, "forged")
		forward(&child{port: port}, c.device).ServeHTTP(httptest.NewRecorder(), req)
		if h := <-got; h != c.want {
			t.Errorf("device %v: header %q, want %q", c.device, h, c.want)
		}
	}
}

func TestOpenFromPage(t *testing.T) {
	h, srv := setup(t)
	root := folder(t)
	os.Mkdir(filepath.Join(root, "sub"), 0o755)
	os.Mkdir(filepath.Join(root, ".hidden"), 0o755)
	status, body := do(t, srv, "GET", "/api/hub/dirs?path="+root, host, "", "")
	if status != 200 || !strings.Contains(body, `"dirs":["sub"]`) {
		t.Fatal(status, body)
	}
	if status, body := do(t, srv, "POST", "/api/hub/open", host, "http://evil.com", `{"root":"`+root+`"}`); status != 403 {
		t.Error("evil origin:", status, body)
	}
	if status, body := do(t, srv, "POST", "/api/hub/open", host, origin, `{"root":"relative"}`); status != 400 {
		t.Error("relative path:", status, body)
	}
	h.Add(root, []string{"CLAUDE_CONFIG_DIR=/c"}, "")
	h.Close(idFor(root))
	if status, body := do(t, srv, "POST", "/api/hub/open", host, origin, `{"root":"`+root+`"}`); status != 200 || !strings.Contains(body, idFor(root)) {
		t.Fatal(status, body)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if w := h.find(idFor(root)); !w.Open || w.Env["CLAUDE_CONFIG_DIR"] != "/c" {
		t.Errorf("reopened: %+v", w)
	}
}

// An idle workspace's server stops and comes back on the next visit; one with a request in flight stays.
func TestSleep(t *testing.T) {
	h, srv := setup(t)
	id := h.Add(folder(t), os.Environ(), "")
	c, err := h.child(id, false)
	if err != nil {
		t.Fatal(err)
	}
	was := idleAfter
	idleAfter = 0
	defer func() { idleAfter = was }()

	release := h.borrow(c)
	h.sleepIdle()
	if h.list()[0].Status != "running" {
		t.Fatal("slept with a request in flight")
	}
	release()
	h.sleepIdle()
	<-c.done
	if got := h.list()[0]; got.Status != "stopped" || !got.Open {
		t.Fatalf("after sleeping: %+v", got)
	}
	if status, _ := do(t, srv, "GET", "/w/"+id+"/api/info", host, "", ""); status != 200 {
		t.Errorf("visit after sleeping: %d, want 200", status)
	}
}
