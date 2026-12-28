package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"drawa/internal/config"
	"drawa/internal/server"
)

type child struct {
	cmd     *exec.Cmd
	stdin   io.Closer // the child exits when this closes, so it can't outlive a hub that was killed
	port    int
	key     string
	ready   chan struct{} // closed once it answers, or failed (err says which)
	done    chan struct{} // closed when the process is gone
	err     error
	closing bool        // we asked it to stop: its exit isn't a crash
	ending  atomic.Bool // being stopped: its cut-off streams are expected

	inflight int       // requests being forwarded, an open tab's event stream included
	used     time.Time // when the last one ended
}

// load is what a child's /api/working says.
type load struct{ Working, Processes, Asks, Terminals int }

// idleAfter is how long a workspace nobody looks at keeps its server once nothing runs in it.
var idleAfter = config.IdleSecs * time.Second

var startTimeout = 30 * time.Second

// child is the running server of a workspace, started now if need be. restart also starts one that crashed: by
// itself a crash stays put, so a server that dies on every start isn't started on every request.
func (h *Hub) child(id string, restart bool) (*child, error) {
	h.mu.Lock()
	w := h.find(id)
	if w == nil || h.stopped {
		h.mu.Unlock()
		return nil, errors.New("no such workspace")
	}
	c := h.children[id]
	if c == nil {
		if w.Child.Status == "crashed" && !restart {
			h.mu.Unlock()
			return nil, errors.New("This workspace's server stopped. Restart it from the ☰ menu.")
		}
		var err error
		if c, err = h.start(w); err != nil {
			w.Child = ChildState{Status: "crashed"}
			h.save()
			h.mu.Unlock()
			return nil, err
		}
	}
	h.mu.Unlock()
	<-c.ready
	return c, c.err
}

// start spawns a workspace's server. Callers hold mu.
func (h *Hub) start(w *Workspace) (*child, error) {
	// ponytail: the port is free when picked, not reserved; a child that loses the race shows as crashed and Restart
	// picks another
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	c := &child{port: port, key: secret(), used: time.Now(), ready: make(chan struct{}), done: make(chan struct{})}
	c.cmd = exec.Command(h.exe, w.Root)
	c.cmd.Env = h.env(w, c)
	c.cmd.Stdout, c.cmd.Stderr = os.Stdout, os.Stderr
	// its own group: Ctrl+C reaches only the hub, which then stops the children in order
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if c.stdin, err = c.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if err := c.cmd.Start(); err != nil {
		return nil, err
	}
	h.children[w.ID] = c
	w.Child = ChildState{PID: c.cmd.Process.Pid, Port: port, Status: "starting"}
	h.save()
	go h.wait(w.ID, c)
	go h.probe(w.ID, c)
	return c, nil
}

// env is a child's environment: the command's that opened it, or the hub's plus the saved settings after a restart.
func (h *Hub) env(w *Workspace, c *child) []string {
	env, ok := h.extra[w.ID]
	if !ok {
		env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, config.TrustEnv+"=") })
		for k, v := range w.Env {
			if slices.Contains(savedEnv, k) {
				env = append(env, k+"="+v)
			}
		}
	}
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, config.NetTokenEnv+"=") })
	return append(env, config.ChildKeyEnv+"="+c.key, config.ChildPortEnv+"="+strconv.Itoa(c.port))
}

func (c *child) get(path string, into any) error {
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(c.port)+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set(server.KeyHeader, c.key)
	res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", path, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(into)
}

// probe waits for the child to answer, then lets requests through.
func (h *Hub) probe(id string, c *child) {
	defer close(c.ready)
	deadline := time.Now().Add(startTimeout)
	for {
		var info struct{ Root string }
		if c.get("/api/info", &info) == nil {
			h.mu.Lock()
			defer h.mu.Unlock()
			if w := h.find(id); w != nil && h.children[id] == c {
				w.Child.Status = "running"
				h.save()
			}
			return
		}
		select {
		case <-c.done:
			c.err = errors.New("This workspace's server didn't start: see the drawa terminal.")
			return
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			c.err = errors.New("This workspace's server didn't start in time.")
			c.cmd.Process.Kill()
			return
		}
	}
}

func (h *Hub) wait(id string, c *child) {
	err := c.cmd.Wait()
	h.mu.Lock()
	if h.children[id] == c {
		delete(h.children, id)
		if w := h.find(id); w != nil {
			w.Child = ChildState{Status: "stopped"}
			if !c.closing {
				w.Child.Status = "crashed"
				fmt.Printf("%s's server stopped: %v\n", w.Root, err)
			}
			h.save()
		}
	}
	h.mu.Unlock()
	close(c.done)
}

// stop ends a child, letting it close its agents and terminals first.
func (c *child) stop() {
	c.ending.Store(true)
	c.cmd.Process.Signal(syscall.SIGTERM)
	c.stdin.Close()
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		c.cmd.Process.Kill()
		<-c.done
	}
}

// borrow marks a child as in use until the returned func is called.
func (h *Hub) borrow(c *child) func() {
	h.mu.Lock()
	c.inflight++
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		c.inflight, c.used = c.inflight-1, time.Now()
		h.mu.Unlock()
	}
}

// Sleep stops the servers of workspaces nobody is looking at that have no agent process and no terminal: the next
// visit starts one again, and the page restores the canvas. main runs it for the hub's life.
func (h *Hub) Sleep() {
	for range time.Tick(time.Minute) {
		h.sleepIdle()
	}
}

func (h *Hub) sleepIdle() {
	quiet := func(c *child) bool { return c.inflight == 0 && time.Since(c.used) >= idleAfter }
	h.mu.Lock()
	candidates := map[string]*child{}
	for id, c := range h.children {
		if quiet(c) {
			candidates[id] = c
		}
	}
	h.mu.Unlock()
	for id, c := range candidates {
		var l load
		if c.get("/api/working", &l) != nil || l.Processes > 0 || l.Terminals > 0 {
			continue
		}
		h.mu.Lock()
		still := h.children[id] == c && quiet(c) // a request may have come while it answered
		if still {
			c.closing = true
			delete(h.children, id)
			if w := h.find(id); w != nil {
				w.Child = ChildState{Status: "stopped"}
				h.save()
			}
		}
		h.mu.Unlock()
		if still {
			c.stop()
		}
	}
}

// Close stops a workspace's server and takes it off the list of open ones.
func (h *Hub) Close(id string) {
	h.mu.Lock()
	c := h.children[id]
	if c != nil {
		c.closing = true
	}
	if w := h.find(id); w != nil {
		w.Open, w.Child = false, ChildState{Status: "stopped"}
		if h.reg.LastActive == id {
			h.reg.LastActive = ""
			for _, other := range h.reg.Workspaces {
				if other.Open {
					h.reg.LastActive = other.ID
				}
			}
		}
		h.save()
	}
	delete(h.children, id)
	h.mu.Unlock()
	if c != nil {
		c.stop()
	}
}

// Stop ends every child: before the hub exits or replaces itself. Nothing starts after it.
func (h *Hub) Stop() {
	h.mu.Lock()
	h.stopped = true
	running := h.children
	h.children = map[string]*child{}
	for _, c := range running {
		c.closing = true
	}
	for _, w := range h.reg.Workspaces {
		w.Child = ChildState{Status: "stopped"}
	}
	h.save()
	h.mu.Unlock()
	for _, c := range running {
		c.stop()
	}
}
