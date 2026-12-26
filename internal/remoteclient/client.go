// Package remoteclient queues handoffs locally and follows their results on the configured host.
package remoteclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"drawa/internal/config"
	"drawa/internal/remotehost"
)

var ErrActive = errors.New("this card already has a host run")

// Tailscale's ranges: WireGuard already encrypts traffic to them, so plain HTTP is fine there.
var tailnet = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// plainHTTPAllowed lets an http:// host connect only to loopback or a Tailscale address. It checks the resolved
// IP at dial time, so a name that later resolves somewhere public never gets the key in clear text.
// shortcut: 100.64.0.0/10 is also carrier-grade NAT space; fine while Tailscale routes that range, else check
// the interface too.
func plainHTTPAllowed(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || tailnet[0].Contains(ip) || tailnet[1].Contains(ip) {
		return nil
	}
	return fmt.Errorf("http:// reaches only loopback or Tailscale addresses, not %s; use https", ip)
}

type entry struct {
	Request   remotehost.Request
	Run       remotehost.Run
	Forwarded bool
}

type Client struct {
	mu      sync.Mutex
	dir     string
	url     string
	token   string
	http    *http.Client
	entries map[string]entry
	alert   func(remotehost.Run)
	ready   chan struct{}
}

func New(dir, address, token string, alert func(remotehost.Run)) (*Client, error) {
	target, err := url.Parse(address)
	if err != nil || target.Host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" ||
		(target.Path != "" && target.Path != "/") {
		return nil, errors.New("remote host must be an http(s) base URL")
	}
	if target.Scheme != "https" && target.Scheme != "http" {
		return nil, errors.New("remote host must use https, or http on loopback or a tailnet")
	}
	var transport http.RoundTripper // nil: the default, for https
	if target.Scheme == "http" {
		// no proxy: a proxy would carry the key past the address check
		transport = &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second, Control: plainHTTPAllowed}).DialContext}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	client := &Client{
		dir: dir, url: strings.TrimRight(address, "/"), token: token, alert: alert,
		ready: make(chan struct{}, 1), entries: make(map[string]entry),
		http: &http.Client{
			Transport: transport,
			Timeout:   8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	for _, path := range files {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, readErr
		}
		var record entry
		if json.Unmarshal(raw, &record) != nil || filepath.Base(path) != record.Run.ID+".json" ||
			!config.UUIDRe.MatchString(record.Run.ID) {
			return nil, fmt.Errorf("invalid remote run record %s", filepath.Base(path))
		}
		client.entries[record.Run.ID] = record
	}
	return client, nil
}

func (c *Client) Submit(request remotehost.Request) (remotehost.Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !config.UUIDRe.MatchString(request.ID) || !config.UUIDRe.MatchString(request.CardID) {
		return remotehost.Run{}, errors.New("invalid run or card ID")
	}
	if existing, found := c.entries[request.ID]; found {
		if existing.Run.CardID != request.CardID {
			return remotehost.Run{}, ErrActive
		}
		return existing.Run, nil
	}
	if c.blocks(request.CardID) {
		return remotehost.Run{}, ErrActive
	}
	record := entry{Request: request, Run: remotehost.Run{
		ID: request.ID, CardID: request.CardID, Title: request.Title,
		State: "queued", CreatedAt: time.Now().Unix(), RunAt: request.RunAt,
	}}
	if err := c.save(record); err != nil {
		return remotehost.Run{}, err
	}
	select {
	case c.ready <- struct{}{}:
	default:
	}
	return record.Run, nil
}

func terminal(state string) bool {
	return state == "done" || state == "failed" || state == "attention"
}

func (c *Client) blocks(cardID string) bool {
	for _, record := range c.entries {
		if record.Run.CardID == cardID && !terminal(record.Run.State) {
			return true
		}
	}
	return false
}

func (c *Client) Blocks(cardID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blocks(cardID)
}

func (c *Client) Detail(id string) (remotehost.Run, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, found := c.entries[id]
	return record.Run, found
}

func (c *Client) Runs() []remotehost.Run {
	c.mu.Lock()
	defer c.mu.Unlock()
	runs := make([]remotehost.Run, 0, len(c.entries))
	for _, record := range c.entries {
		run := record.Run
		run.Output, run.Screenshot = "", ""
		runs = append(runs, run)
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].CreatedAt == runs[j].CreatedAt {
			return runs[i].ID > runs[j].ID
		}
		return runs[i].CreatedAt > runs[j].CreatedAt
	})
	return runs
}

func (c *Client) save(record entry) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(c.dir, ".run-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(raw)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), filepath.Join(c.dir, record.Run.ID+".json")); err != nil {
		return err
	}
	c.entries[record.Run.ID] = record
	return nil
}

func (c *Client) active() []entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	var pending []entry
	for _, record := range c.entries {
		if !terminal(record.Run.State) {
			pending = append(pending, record)
		}
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].Run.CreatedAt < pending[j].Run.CreatedAt })
	return pending
}

// Poll is independent of any browser tab. The host's run ID is also the submission's idempotency key.
func (c *Client) Poll(ctx context.Context) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		c.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-c.ready:
		case <-timer.C:
		}
	}
}

func (c *Client) Tick(ctx context.Context) {
	for _, record := range c.active() {
		run, retry, down := c.exchange(ctx, record)
		if down {
			return
		}
		if retry { // one run the host keeps failing must not hold back newer handoffs
			continue
		}
		if run == record.Run && record.Forwarded {
			continue
		}
		record.Run, record.Forwarded = run, true
		// The durable copy on the host now owns the transcript.
		record.Request = remotehost.Request{}
		c.mu.Lock()
		err := c.save(record)
		c.mu.Unlock()
		if err == nil && terminal(run.State) && c.alert != nil {
			c.alert(run)
		}
	}
}

// exchange's second result asks to retry this run later; the third means the host is unreachable, so the rest wait too.
func (c *Client) exchange(ctx context.Context, record entry) (remotehost.Run, bool, bool) {
	path, method := "/v1/runs/"+record.Run.ID, http.MethodGet
	var body io.Reader
	if !record.Forwarded {
		path, method = "/v1/runs", http.MethodPost
		raw, _ := json.Marshal(record.Request) // all fields are strings
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.url+path, body)
	if err != nil {
		return record.Run, true, true
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return record.Run, true, true
	}
	defer response.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(response.Body, 16<<20))
	switch {
	case response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests:
		return record.Run, true, false
	case response.StatusCode >= 200 && response.StatusCode < 300:
		var run remotehost.Run
		if decoder.Decode(&run) != nil || run.ID != record.Run.ID || run.CardID != record.Run.CardID ||
			!(run.State == "queued" || run.State == "running" || terminal(run.State)) {
			return record.Run, true, false
		}
		return run, false, false
	}
	var failure struct{ Error string }
	_ = decoder.Decode(&failure)
	run := record.Run
	run.State, run.FinishedAt = "failed", time.Now().Unix()
	run.Message = failure.Error
	if run.Message == "" {
		run.Message = fmt.Sprintf("Host returned HTTP %d", response.StatusCode)
	}
	return run, false, false
}
