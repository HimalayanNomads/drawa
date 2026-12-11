package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"drawa/internal/config"
	"drawa/internal/live"
	"drawa/internal/remoteclient"
	"drawa/internal/remotehost"
)

var remoteClient *remoteclient.Client
var nativeRemoteAlerts bool
var attachedHost atomic.Pointer[remotehost.Host]

var remoteAdmission = struct {
	sync.Mutex
	local map[string]int
}{local: make(map[string]int)}

// StartRemote opts into an outgoing host connection, an incoming worker, or both. The worker API listens on a
// separate loopback port so exposing it through Tailscale Serve leaves the Drawa UI on its usual port.
func StartRemote() error {
	address, port := os.Getenv("DRAWA_REMOTE_URL"), os.Getenv("DRAWA_REMOTE_HOST_PORT")
	if address == "" && port == "" {
		return nil
	}
	if config.Untrusted() {
		return errors.New("remote handoff needs a trusted project")
	}
	keyFile := os.Getenv("DRAWA_REMOTE_KEY_FILE")
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return fmt.Errorf("read DRAWA_REMOTE_KEY_FILE: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, " \t\r\n") {
		return errors.New("remote key must contain a single token of 32 to 256 characters")
	}
	state := os.Getenv("DRAWA_REMOTE_STATE_DIR")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		state = filepath.Join(home, ".drawa", "remote")
	}
	var client *remoteclient.Client
	var alert func(remotehost.Run)
	if address != "" {
		if os.Getenv("DRAWA_REMOTE_DESKTOP_NOTIFY") == "1" {
			alert = desktopNotifier()
		}
		localKey := fmt.Sprintf("%x", sha256.Sum256([]byte(config.Root+"\n"+strings.TrimRight(address, "/"))))
		client, err = remoteclient.New(filepath.Join(state, "local", localKey), address, token, alert)
		if err != nil {
			return err
		}
	}
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return errors.New("DRAWA_REMOTE_HOST_PORT must be a TCP port")
		}
		listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
		if err != nil {
			return fmt.Errorf("listen for host runs: %w", err)
		}
		hostKey := fmt.Sprintf("%x", sha256.Sum256([]byte(config.Root)))
		// Tailscale Serve and other proxies forward the public name as Host, so those names are listed too.
		hosts := []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("localhost", port)}
		for _, name := range strings.Split(os.Getenv("DRAWA_REMOTE_HOST_NAMES"), ",") {
			if name = strings.TrimSpace(name); name != "" {
				hosts = append(hosts, name)
			}
		}
		worker, err := remotehost.New(filepath.Join(state, "host", hostKey), config.Root, token, os.Getenv("DRAWA_REMOTE_BROWSER"), hosts)
		if err != nil {
			listener.Close()
			return err
		}
		attachedHost.Store(worker)
		server := &http.Server{Handler: worker, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second}
		go func() {
			if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
				log.Printf("Drawa host: %v", err)
			}
		}()
		fmt.Printf("  - Worker:  http://127.0.0.1:%s\n", port)
	}
	remoteClient, nativeRemoteAlerts = client, alert != nil
	if client != nil {
		go client.Poll(context.Background())
	}
	return nil
}

func StopRemoteHost() {
	if worker := attachedHost.Load(); worker != nil {
		worker.Stop()
	}
}

func remoteRoute(query url.Values) (any, int, error) {
	if remoteClient == nil {
		return map[string]any{"enabled": false, "runs": []remotehost.Run{}}, http.StatusOK, nil
	}
	if id := query.Get("id"); id != "" {
		if run, found := remoteClient.Detail(id); found {
			return map[string]any{"run": run}, http.StatusOK, nil
		}
		return map[string]any{"error": "Host run not found"}, http.StatusNotFound, nil
	}
	return map[string]any{
		"enabled": true, "desktop": nativeRemoteAlerts, "runs": remoteClient.Runs(),
	}, http.StatusOK, nil
}

func beginLocalSend(cid string) (release func()) {
	if remoteClient == nil {
		return func() {}
	}
	remoteAdmission.Lock()
	defer remoteAdmission.Unlock()
	if remoteClient.Blocks(cid) {
		return nil
	}
	remoteAdmission.local[cid]++
	return func() {
		remoteAdmission.Lock()
		defer remoteAdmission.Unlock()
		if remoteAdmission.local[cid]--; remoteAdmission.local[cid] == 0 {
			delete(remoteAdmission.local, cid)
		}
	}
}

func submitRemote(w http.ResponseWriter, raw []byte) {
	if remoteClient == nil {
		sendJSON(w, map[string]any{"error": "No Drawa host is configured"}, http.StatusConflict)
		return
	}
	var request remotehost.Request
	if json.Unmarshal(raw, &request) != nil ||
		!config.UUIDRe.MatchString(request.ID) || !config.UUIDRe.MatchString(request.CardID) ||
		strings.TrimSpace(request.Title) == "" || len(request.Title) > 384 ||
		strings.TrimSpace(request.Prompt) == "" || len(request.Prompt) > 32_768 ||
		len(request.Transcript) > 196_608 || len(request.PreviewURL) > 2048 ||
		request.RunAt < 0 ||
		(request.Backend != "claude" && request.Backend != "codex") ||
		(request.Model != "" && !modelRe.MatchString(request.Model)) || !effortOK(request.Backend, request.Effort) {
		sendJSON(w, map[string]any{"error": "Invalid host handoff"}, http.StatusBadRequest)
		return
	}
	if existing, found := remoteClient.Detail(request.ID); found && existing.CardID == request.CardID {
		sendJSON(w, map[string]any{"run": existing}, http.StatusAccepted)
		return
	}
	var err error
	var dirty bool
	var top string
	request.Repo, request.Commit, top, dirty, err = remotehost.ReadCheckout(config.Root)
	request.Folder = filepath.Base(top)
	warning := ""
	switch {
	case err != nil: // no repo to hand over is no reason to refuse: the host works in its own folder
		request.Repo, request.Commit, request.Folder = "", "", filepath.Base(config.Root)
		warning = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ", so the host works in its own folder."
	case dirty:
		warning = "Your uncommitted changes stay on this machine. The host carries on without them."
	}
	remoteAdmission.Lock()
	defer remoteAdmission.Unlock()
	if remoteAdmission.local[request.CardID] > 0 || live.CardWorking(request.CardID) {
		sendJSON(w, map[string]any{"error": "Wait for local work to finish before handing off this session"}, http.StatusConflict)
		return
	}
	run, err := remoteClient.Submit(request)
	if errors.Is(err, remoteclient.ErrActive) {
		sendJSON(w, map[string]any{"error": err.Error()}, http.StatusConflict)
		return
	}
	if err != nil {
		log.Printf("queue host run: %v", err)
		sendJSON(w, map[string]any{"error": "Could not save the host run"}, http.StatusInternalServerError)
		return
	}
	sendJSON(w, map[string]any{"run": run, "warning": warning}, http.StatusAccepted)
}

func desktopNotifier() func(remotehost.Run) {
	command := "notify-send"
	if runtime.GOOS == "darwin" {
		command = "osascript"
	}
	path, err := exec.LookPath(command)
	if err != nil {
		log.Printf("Drawa host notifications: %s is unavailable", command)
		return nil
	}
	return func(run remotehost.Run) {
		go func() {
			text := "Host run finished: " + run.Title
			switch run.State {
			case "attention":
				text = "Host run needs attention: " + run.Title
			case "failed":
				text = "Host run failed: " + run.Title
			}
			args := []string{"--app-name=Drawa", "--", "Drawa", text}
			if runtime.GOOS == "darwin" {
				args = []string{"-e", `on run argv
display notification (item 1 of argv) with title "Drawa" sound name "Glass"
end run`, text}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := exec.CommandContext(ctx, path, args...).Run(); err != nil {
				log.Printf("Drawa host notification: %v", err)
			}
		}()
	}
}
