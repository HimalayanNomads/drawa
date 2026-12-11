// Package remotehost runs one-shot handoffs against a pre-provisioned checkout.
package remotehost

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type Request struct {
	ID         string `json:"id"`
	CardID     string `json:"cardId"`
	Title      string `json:"title"`
	Repo       string `json:"repo"`
	Commit     string `json:"commit"`
	Folder     string `json:"folder,omitempty"` // the local checkout's folder name: a tie-break and a fresh clone's name
	Backend    string `json:"backend"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	Transcript string `json:"transcript"`
	Prompt     string `json:"prompt"`
	PreviewURL string `json:"previewUrl"`
	RunAt      int64  `json:"runAt,omitempty"`
}

type Run struct {
	ID         string `json:"id"`
	CardID     string `json:"cardId"`
	Title      string `json:"title"`
	State      string `json:"state"`
	Message    string `json:"message,omitempty"`
	Output     string `json:"output,omitempty"`
	Screenshot string `json:"screenshot,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	RunAt      int64  `json:"runAt,omitempty"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
}

const (
	maxRequestBytes = 1 << 20
	maxPending      = 8
	maxRunAt        = 253402300799 // 9999-12-31T23:59:59Z
)

var runID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type savedRun struct {
	Run
	Pending *Request `json:"pending,omitempty"`
}

type Host struct {
	dir, root, browser string
	token              [sha256.Size]byte
	hosts              map[string]bool
	ctx                context.Context
	cancel             context.CancelFunc
	stopped            chan struct{}
	wake               chan struct{}
	jobs               map[string]Request
	mu                 sync.Mutex
	runs               map[string]Run // metadata only; fetch a result from disk on demand
}

// hosts are the Host headers the worker answers to: its loopback address and any name a proxy forwards under.
func New(dir, root, token, browser string, hosts []string) (*Host, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("remote host requires a bearer token")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve the remote checkout: %w", err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if browser != "" {
		browser, err = exec.LookPath(browser)
		if err != nil {
			return nil, fmt.Errorf("find the configured preview browser: %w", err)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{
		dir: dir, root: root, browser: browser, token: sha256.Sum256([]byte(token)), hosts: make(map[string]bool),
		ctx: ctx, cancel: cancel, stopped: make(chan struct{}), wake: make(chan struct{}, 1),
		jobs: make(map[string]Request), runs: make(map[string]Run),
	}
	for _, host := range hosts {
		h.hosts[strings.ToLower(host)] = true
	}
	if err := h.restore(); err != nil {
		cancel()
		return nil, err
	}
	go h.work()
	return h, nil
}

// Stop prevents new turns and interrupts an active agent before the host exits.
func (h *Host) Stop() {
	h.cancel()
	select {
	case <-h.stopped:
	case <-time.After(4 * time.Second):
	}
}

func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.hosts[strings.ToLower(r.Host)] { // DNS rebinding, as on the UI port
		writeError(w, http.StatusForbidden, "remote host name not allowed")
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	hash := sha256.Sum256([]byte(token))
	if !ok || subtle.ConstantTimeCompare(hash[:], h.token[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "remote host credentials required")
		return
	}
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeError(w, http.StatusForbidden, "remote host accepts server requests only")
		return
	}
	switch r.URL.Path {
	case "/v1/runs":
		switch r.Method {
		case http.MethodGet:
			h.list(w)
		case http.MethodPost:
			h.submit(w, r)
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	default:
		id, ok := strings.CutPrefix(r.URL.Path, "/v1/runs/")
		if !ok || !runID.MatchString(id) {
			writeError(w, http.StatusNotFound, "run not found")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		h.detail(w, id)
	}
}

func (h *Host) list(w http.ResponseWriter) {
	h.mu.Lock()
	runs := make([]Run, 0, len(h.runs))
	for _, run := range h.runs {
		runs = append(runs, run)
	}
	h.mu.Unlock()
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].CreatedAt == runs[j].CreatedAt {
			return runs[i].ID < runs[j].ID
		}
		return runs[i].CreatedAt > runs[j].CreatedAt
	})
	writeJSON(w, http.StatusOK, runs)
}

func (h *Host) detail(w http.ResponseWriter, id string) {
	h.mu.Lock()
	run, ok := h.runs[id]
	h.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	if run.FinishedAt != 0 {
		stored, err := h.read(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read the saved run")
			return
		}
		if stored.State == run.State {
			run = stored.Run
		}
	}
	writeJSON(w, http.StatusOK, run)
}

func (h *Host) submit(w http.ResponseWriter, r *http.Request) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	var req Request
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	err := decoder.Decode(&req)
	if err == nil {
		if err = decoder.Decode(new(any)); err == io.EOF {
			err = nil
		} else if err == nil {
			err = errors.New("multiple JSON values")
		}
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "remote handoff exceeds the request size limit")
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, "invalid remote handoff JSON")
		return
	}
	if err := validate(req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, status, err := h.enqueue(req)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	if status == http.StatusOK {
		h.detail(w, run.ID)
		return
	}
	writeJSON(w, status, run)
}

func validate(req Request) error {
	switch {
	case !runID.MatchString(req.ID), !runID.MatchString(req.CardID):
		return errors.New("valid run and card IDs are required")
	case !validRepo(req.Repo), !commitID.MatchString(req.Commit):
		return errors.New("a normalized Git origin and full commit ID are required")
	case req.Folder != "" && !folderName.MatchString(req.Folder):
		return errors.New("the folder name must be a single plain path element")
	case req.Backend != "claude" && req.Backend != "codex":
		return errors.New("remote handoff supports Claude and Codex")
	case strings.TrimSpace(req.Prompt) == "":
		return errors.New("a continuation prompt is required")
	case len(req.Title) > 1024, len(req.Model) > 256, len(req.Effort) > 64:
		return errors.New("remote handoff metadata exceeds its size limit")
	case req.RunAt < 0 || req.RunAt > maxRunAt:
		return errors.New("runAt must be a valid Unix timestamp in seconds")
	case req.PreviewURL != "" && !validPreview(req.PreviewURL):
		return errors.New("the preview URL must be an HTTP or HTTPS loopback URL")
	default:
		return nil
	}
}

func (h *Host) enqueue(req Request) (Run, int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if run, exists := h.runs[req.ID]; exists {
		return run, http.StatusOK, nil
	}
	if h.ctx.Err() != nil {
		return Run{}, http.StatusServiceUnavailable, errors.New("the remote host is stopping")
	}
	if len(h.jobs) >= maxPending {
		return Run{}, http.StatusTooManyRequests, errors.New("the remote host queue is full")
	}
	run := Run{ID: req.ID, CardID: req.CardID, Title: req.Title, State: "queued", CreatedAt: time.Now().Unix(), RunAt: req.RunAt}
	if err := h.save(savedRun{Run: run, Pending: &req}); err != nil {
		return Run{}, http.StatusInternalServerError, errors.New("could not save the remote handoff")
	}
	h.runs[req.ID] = run
	h.jobs[req.ID] = req
	select {
	case h.wake <- struct{}{}:
	default:
	}
	return run, http.StatusAccepted, nil
}

func (h *Host) work() {
	defer close(h.stopped)
	for h.ctx.Err() == nil {
		req, run, wait, err := h.take()
		if req.ID == "" {
			if !h.waitForJob(wait) {
				return
			}
			continue
		}
		if err == nil {
			run.State, run.Message, run.Output = h.runAgent(req)
			if run.State == "done" && req.PreviewURL != "" {
				run.Screenshot, run.Message = h.capturePreview(req.PreviewURL)
			}
		} else {
			run.State, run.Message = "failed", "The host could not save the running state."
		}
		run.FinishedAt = time.Now().Unix()
		h.mu.Lock()
		if err := h.save(savedRun{Run: run}); err != nil {
			run.State, run.Message = "attention", "The host could not save the result. Check the host checkout before retrying."
		}
		h.runs[req.ID] = metadata(run)
		h.mu.Unlock()
	}
}

func (h *Host) take() (Request, Run, time.Duration, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return Request{}, Run{}, 0, nil
	}
	var next Run
	var due int64
	for id := range h.jobs {
		run := h.runs[id]
		at := max(run.RunAt, run.CreatedAt)
		if next.ID == "" || at < due || at == due && run.ID < next.ID {
			next, due = run, at
		}
	}
	if next.ID == "" {
		return Request{}, Run{}, 0, nil
	}
	if wait := time.Until(time.Unix(due, 0)); wait > 0 {
		return Request{}, Run{}, wait, nil
	}
	req := h.jobs[next.ID]
	delete(h.jobs, next.ID)
	next.State = "running"
	err := h.save(savedRun{Run: next})
	h.runs[next.ID] = next
	return req, next, 0, err
}

func (h *Host) waitForJob(wait time.Duration) bool {
	var due <-chan time.Time
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		due = timer.C
	}
	select {
	case <-h.ctx.Done():
		return false
	case <-h.wake:
		return true
	case <-due:
		return true
	}
}

func metadata(run Run) Run {
	run.Output, run.Screenshot = "", ""
	return run
}

func (h *Host) read(id string) (savedRun, error) {
	var run savedRun
	data, err := os.ReadFile(filepath.Join(h.dir, id+".json"))
	if err != nil {
		return run, err
	}
	err = json.Unmarshal(data, &run)
	if err == nil && run.ID != id {
		err = errors.New("run ID does not match its file")
	}
	return run, err
}

func (h *Host) save(run savedRun) error {
	tmp, err := os.CreateTemp(h.dir, ".run-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(run)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(h.dir, run.ID+".json"))
}

func (h *Host) restore() error {
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok || !runID.MatchString(id) {
			continue
		}
		run, err := h.read(id)
		if err != nil {
			return fmt.Errorf("restore remote run %s: %w", id, err)
		}
		if run.State == "queued" && run.Pending != nil && run.Pending.ID == id && validate(*run.Pending) == nil {
			h.jobs[id] = *run.Pending
		} else if run.State == "queued" || run.State == "running" {
			// An interrupted turn may already have edited the checkout.
			run.State, run.Message = "attention", "The host restarted before this run finished. Check the host checkout before retrying."
			run.Pending = nil
			run.FinishedAt = time.Now().Unix()
			if err := h.save(run); err != nil {
				return err
			}
		}
		h.runs[id] = metadata(run.Run)
	}
	return nil
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
