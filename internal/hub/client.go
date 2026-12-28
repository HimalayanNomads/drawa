package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"drawa/internal/server"
)

// hubFile is ~/.drawa/hub.json: how a later `drawa <folder>` finds the running hub.
type hubFile struct {
	PID  int    `json:"pid"`
	Port int    `json:"port"`
	Net  bool   `json:"net"`
	Key  string `json:"key"`
}

type addRequest struct {
	Root  string   `json:"root"`
	Env   []string `json:"env"`
	Trust string   `json:"trust"`
}

// ErrNoHub: nothing to hand the folder to.
var ErrNoHub = errors.New("no hub is running")

func hubPath() (string, error) {
	d, err := dir()
	return filepath.Join(d, "hub.json"), err
}

// Announce writes hub.json once the hub is listening.
func (h *Hub) Announce(port int, net bool) error {
	p, err := hubPath()
	if err != nil {
		return err
	}
	return writeJSON(p, hubFile{PID: os.Getpid(), Port: port, Net: net, Key: h.key})
}

// Forget removes hub.json on the way out.
func Forget() {
	if p, err := hubPath(); err == nil {
		os.Remove(p)
	}
}

// Info is what a running hub says about itself.
type Info struct {
	PID        int         `json:"pid"`
	Port       int         `json:"port"`
	Net        bool        `json:"net"`
	Workspaces []Workspace `json:"workspaces"` // the open ones
}

// ID is the workspace id root gets on any hub.
func ID(root string) string { return idFor(root) }

// call sends one command to the running hub. ErrNoHub: none answers, or it isn't the hub hub.json was written by.
func call(path string, in, out any) (hubFile, error) {
	var f hubFile
	p, err := hubPath()
	if err != nil {
		return f, err
	}
	data, err := os.ReadFile(p)
	if err != nil || json.Unmarshal(data, &f) != nil {
		return f, ErrNoHub
	}
	body, err := json.Marshal(in)
	if err != nil {
		return f, err
	}
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(f.Port)+path, bytes.NewReader(body))
	if err != nil {
		return f, err
	}
	req.Header.Set(server.KeyHeader, f.Key)
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return f, ErrNoHub // a stale file: the hub was killed
	}
	defer res.Body.Close()
	if res.StatusCode == 403 {
		return f, ErrNoHub // something else took the port since
	}
	if res.StatusCode != 200 {
		var e struct{ Error string }
		json.NewDecoder(res.Body).Decode(&e)
		return f, fmt.Errorf("the running drawa refused: %s %s", res.Status, e.Error)
	}
	return f, json.NewDecoder(res.Body).Decode(out)
}

// Status asks the running hub what it has open.
func Status() (Info, error) {
	var info Info
	f, err := call("/hub/status", nil, &info)
	info.Port, info.Net = f.Port, f.Net
	return info, err
}

// Shutdown stops the running hub and returns once it has gone.
func Shutdown() (pid int, err error) {
	var ok struct{}
	f, err := call("/hub/stop", nil, &ok)
	if err != nil {
		return 0, err
	}
	// hub.json goes first and the children after it, so wait for the process itself
	for range 200 {
		if syscall.Kill(f.PID, 0) != nil {
			return f.PID, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return f.PID, fmt.Errorf("drawa (pid %d) didn't exit", f.PID)
}

// Register hands root to the running hub and returns its URL. wantPort is the port asked for (0: any) and wantNet
// whether --net was passed: a hub that differs is reported, not reconfigured.
func Register(root, trust string, wantPort int, wantNet bool) (string, error) {
	var out struct{ ID string }
	f, err := call("/hub/add", addRequest{Root: root, Env: os.Environ(), Trust: trust}, &out)
	if err != nil {
		return "", err
	}
	if (wantPort != 0 && wantPort != f.Port) || (wantNet && !f.Net) {
		fmt.Printf("Note: the drawa already running (pid %d) is on port %d%s; stop it to change that.\n", f.PID, f.Port, map[bool]string{true: " with --net", false: " without --net"}[f.Net])
	}
	return URL(f.Port, out.ID), nil
}
