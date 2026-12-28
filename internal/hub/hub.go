package hub

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"drawa/internal/config"
	"drawa/internal/server"
	"drawa/internal/update"
)

// Hub holds the workspaces and their children. Every field after mu is guarded by it.
type Hub struct {
	exe  string // the binary children run
	key  string // the command line's proof that it may add a folder (hub.json)
	base http.Handler

	mu       sync.Mutex
	path     string // workspaces.json
	readOnly bool   // it didn't parse: never write over it
	reg      registry
	children map[string]*child
	extra    map[string][]string // a workspace's environment and trust answer, in memory only
	stopped  bool

	// Quit ends the hub, for `drawa stop`. Set before serving.
	Quit func()
}

// New reads ~/.drawa/workspaces.json. exe is the binary each child runs.
func New(exe string) (*Hub, error) {
	d, err := dir()
	if err != nil {
		return nil, err
	}
	h := &Hub{exe: exe, key: secret(), base: server.Handler(), path: filepath.Join(d, "workspaces.json"),
		children: map[string]*child{}, extra: map[string][]string{}}
	h.reg, err = loadRegistry(h.path)
	if err != nil {
		h.readOnly = true
		log.Printf("%s: %v (running without saving it)", h.path, err)
	}
	return h, nil
}

func secret() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS RNG failing is not something we can recover from
	}
	return hex.EncodeToString(b)
}

// save writes the list. Callers hold mu.
func (h *Hub) save() {
	if h.readOnly {
		return
	}
	if err := writeJSON(h.path, h.reg); err != nil {
		log.Printf("%s: %v", h.path, err)
	}
}

// find is the workspace with this id, or nil. Callers hold mu.
func (h *Hub) find(id string) *Workspace {
	for _, w := range h.reg.Workspaces {
		if w.ID == id {
			return w
		}
	}
	return nil
}

// Add opens root as a workspace and returns its id. env is the whole environment of the command that asked, trust
// the DRAWA_TRUST value it got ("" for a folder of yours); a child already running keeps what it started with.
// A nil env is the page asking: there's no command, so what was saved or given before stands.
func (h *Hub) Add(root string, env []string, trust string) string {
	id := idFor(root)
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.find(id)
	if w == nil {
		w = &Workspace{ID: id, Root: root, Child: ChildState{Status: "stopped"}}
		h.reg.Workspaces = append(h.reg.Workspaces, w)
	}
	w.Open, w.LastUsed, h.reg.LastActive = true, time.Now().UTC(), id
	if env == nil {
		h.save()
		return id
	}
	w.Env = map[string]string{}
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); slices.Contains(savedEnv, k) && v != "" {
			w.Env[k] = v
		}
	}
	if trust != "" {
		env = append(slices.Clone(env), config.TrustEnv+"="+trust)
	}
	h.extra[id] = env
	h.save()
	return id
}

// URL is a workspace's address on this hub.
func URL(port int, id string) string {
	return "http://127.0.0.1:" + strconv.Itoa(port) + "/w/" + id + "/"
}

// ownRoutes are answered by the hub itself, not by a child: what every workspace shares.
func ownRoute(path string) bool {
	return path == "/api/prefs" || path == "/api/version" || path == "/api/images" ||
		strings.HasPrefix(path, "/api/images/") || path == "/api/update" || strings.HasPrefix(path, "/api/update/")
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hd := w.Header() // no other site may frame the page and click through its approvals
	hd.Set("Content-Security-Policy", "frame-ancestors 'none'")
	hd.Set("X-Frame-Options", "DENY")
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/hub/"):
		h.commandRoute(w, r)
	case strings.HasPrefix(p, "/w/"):
		id, rest, slash := strings.Cut(strings.TrimPrefix(p, "/w/"), "/")
		h.workspaceRoute(w, r, id, "/"+rest, slash)
	case p == "/":
		if !server.Guard(w, r) {
			return
		}
		h.mu.Lock()
		last := h.reg.LastActive
		known := h.find(last) != nil
		h.mu.Unlock()
		if !known {
			http.Error(w, "No workspace is open. Run drawa <folder>.", 404)
			return
		}
		http.Redirect(w, r, "/w/"+last+"/", http.StatusFound)
	case strings.HasPrefix(p, "/api/hub/"):
		h.pageRoute(w, r)
	case ownRoute(p):
		h.shared(w, r)
	case strings.HasPrefix(p, "/api/"), strings.HasPrefix(p, "/mcp/"):
		http.NotFound(w, r) // the hub's own config.Root is just the first folder it saw: nothing else may use it
	default:
		h.base.ServeHTTP(w, r) // the UI's files
	}
}

func (h *Hub) workspaceRoute(w http.ResponseWriter, r *http.Request, id, path string, slash bool) {
	h.mu.Lock()
	ws := h.find(id)
	open := ws != nil && ws.Open
	h.mu.Unlock()
	if ws == nil {
		http.NotFound(w, r)
		return
	}
	// the same request as a plain drawa would see it
	inner := r.Clone(r.Context())
	inner.URL.Path, inner.URL.RawPath = path, ""
	switch {
	case !slash:
		http.Redirect(w, r, "/w/"+id+"/", http.StatusFound)
	case path == "/":
		if server.Guard(w, inner) { // a visit: what `/` and a restart open next
			h.mu.Lock()
			if ws.Open && h.reg.LastActive != id {
				h.reg.LastActive, ws.LastUsed = id, time.Now().UTC()
				h.save()
			}
			h.mu.Unlock()
			h.base.ServeHTTP(w, inner)
		}
	case ownRoute(path):
		h.shared(w, inner)
	case !strings.HasPrefix(path, "/api/"):
		http.NotFound(w, r) // /mcp/ included: each agent calls its own child
	default:
		if !server.Guard(w, inner) {
			return
		}
		if !open {
			unavailable(w, "This workspace is closed. Run drawa on its folder to open it again.")
			return
		}
		c, err := h.child(id, false)
		if err != nil {
			unavailable(w, err.Error())
			return
		}
		defer h.borrow(c)()
		forward(c, !server.Loopback(r) && config.Net).ServeHTTP(w, inner)
	}
}

func unavailable(w http.ResponseWriter, msg string) { reply(w, 503, map[string]any{"error": msg}) }

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

// forward sends a checked request on to a child, as its own page would have sent it.
func forward(c *child, fromDevice bool) http.Handler {
	to := &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(c.port)}
	return &httputil.ReverseProxy{
		ErrorLog:      log.New(proxyLog{c}, "", log.LstdFlags),
		FlushInterval: -1, // /api/events is a stream
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = to.Scheme, to.Host, to.Host
			if p.Out.Header.Get("Origin") != "" {
				p.Out.Header.Set("Origin", to.String())
			}
			p.Out.Header.Del("Cookie") // the --net token is the hub's business
			p.Out.Header.Set(server.KeyHeader, c.key)
			p.Out.Header.Del(server.RemoteHeader)
			if fromDevice {
				p.Out.Header.Set(server.RemoteHeader, "1")
			}
		},
		ModifyResponse: func(res *http.Response) error {
			res.Header.Del("Content-Security-Policy") // already set on the way in; two copies say nothing more
			res.Header.Del("X-Frame-Options")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			unavailable(w, "This workspace's server isn't answering.")
		},
	}
}

// proxyLog drops the proxy's complaint about a stream cut off because we stopped its child (closing a workspace,
// sleeping, shutting down). Anything else still reaches the terminal.
type proxyLog struct{ c *child }

func (l proxyLog) Write(p []byte) (int, error) {
	if l.c.ending.Load() {
		return len(p), nil
	}
	return os.Stderr.Write(p)
}

// shared serves what every workspace shares. The two update calls that touch running agents are the hub's to do.
func (h *Hub) shared(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/update":
		if !server.Guard(w, r) {
			return
		}
		if err := update.Install(); err != nil {
			reply(w, 502, map[string]any{"error": err.Error()})
			return
		}
		reply(w, 200, map[string]any{"ok": true, "working": h.working()})
	case r.Method == http.MethodPost && r.URL.Path == "/api/update/restart":
		if !server.Guard(w, r) {
			return
		}
		if !update.Pending() {
			reply(w, 409, map[string]any{"error": "no update is installed"})
			return
		}
		reply(w, 200, map[string]any{"ok": true})
		go func() {
			time.Sleep(300 * time.Millisecond) // let the answer reach the page first
			h.Stop()
			update.Restart()
		}()
	default:
		h.base.ServeHTTP(w, r)
	}
}

// working counts the cards mid-turn in every child: what a restart would stop.
func (h *Hub) working() (n int) {
	h.mu.Lock()
	var running []*child
	for _, c := range h.children {
		running = append(running, c)
	}
	h.mu.Unlock()
	for _, c := range running {
		var out struct{ Working int }
		if c.get("/api/working", &out) == nil {
			n += out.Working
		}
	}
	return n
}

type item struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Root   string `json:"root"`
	Status string `json:"status"`
	Open   bool   `json:"open"`
	Busy   int    `json:"working"`
	Asks   int    `json:"asks"`
}

// list is every workspace, each running one asked what it is doing.
func (h *Hub) list() []item {
	out := []item{}
	running := map[int]*child{}
	h.mu.Lock()
	for _, ws := range h.reg.Workspaces {
		if c := h.children[ws.ID]; c != nil && ws.Child.Status == "running" {
			running[len(out)] = c
		}
		out = append(out, item{ID: ws.ID, Name: filepath.Base(ws.Root), Root: ws.Root, Status: ws.Child.Status, Open: ws.Open})
	}
	h.mu.Unlock()
	var wg sync.WaitGroup
	for i, c := range running {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var l load
			if c.get("/api/working", &l) == nil {
				out[i].Busy, out[i].Asks = l.Working, l.Asks
			}
		}()
	}
	wg.Wait()
	return out
}

// pageRoute is the workspace menu and the folder picker: list, browse, open, close, restart.
func (h *Hub) pageRoute(w http.ResponseWriter, r *http.Request) {
	if !server.Guard(w, r) {
		return
	}
	// browsing this machine's folders and starting agents in one is, like a terminal, not for another device
	if (r.URL.Path == "/api/hub/dirs" || r.URL.Path == "/api/hub/open") && config.Net && !server.Loopback(r) {
		reply(w, 403, map[string]any{"error": "Folders open only on the machine running drawa."})
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/hub/dirs" {
		out, err := listDirs(r.URL.Query().Get("path"))
		if err != nil {
			reply(w, 404, map[string]any{"error": err.Error()})
			return
		}
		reply(w, 200, out)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/hub/open" {
		var body struct{ Root string }
		json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body)
		root, err := resolveFolder(body.Root)
		if err != nil {
			reply(w, 400, map[string]any{"error": err.Error()})
			return
		}
		reply(w, 200, map[string]any{"id": h.Add(root, nil, "")})
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/hub/workspaces" {
		reply(w, 200, h.list())
		return
	}
	var body struct{ ID string }
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	h.mu.Lock()
	known := h.find(body.ID) != nil
	h.mu.Unlock()
	switch {
	case r.Method != http.MethodPost || !known:
		http.NotFound(w, r)
	case r.URL.Path == "/api/hub/close":
		h.Close(body.ID)
		reply(w, 200, map[string]any{"ok": true})
	case r.URL.Path == "/api/hub/restart":
		if _, err := h.child(body.ID, true); err != nil {
			unavailable(w, err.Error())
			return
		}
		reply(w, 200, map[string]any{"ok": true})
	default:
		http.NotFound(w, r)
	}
}

// commandRoute is the command line talking to the running hub: add a folder, status, stop. No page may call it: it
// takes the key from hub.json, from this machine, with no Origin.
func (h *Hub) commandRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !config.Hosts[r.Host] || r.Header.Get("Origin") != "" || !server.Loopback(r) ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get(server.KeyHeader)), []byte(h.key)) != 1 {
		http.Error(w, "", 403)
		return
	}
	switch r.URL.Path {
	case "/hub/add":
		var req addRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || !filepath.IsAbs(req.Root) {
			http.Error(w, "", 400)
			return
		}
		if st, err := os.Stat(req.Root); err != nil || !st.IsDir() {
			reply(w, 400, map[string]any{"error": req.Root + " isn't a folder"})
			return
		}
		reply(w, 200, map[string]any{"id": h.Add(req.Root, req.Env, req.Trust)})
	case "/hub/status":
		out := Info{PID: os.Getpid()}
		h.mu.Lock()
		for _, ws := range h.reg.Workspaces {
			if ws.Open {
				out.Workspaces = append(out.Workspaces, *ws)
				out.Workspaces[len(out.Workspaces)-1].Env = nil
			}
		}
		h.mu.Unlock()
		reply(w, 200, out)
	case "/hub/stop":
		if h.Quit == nil {
			http.NotFound(w, r)
			return
		}
		reply(w, 200, map[string]any{"ok": true})
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		go h.Quit()
	default:
		http.NotFound(w, r)
	}
}
