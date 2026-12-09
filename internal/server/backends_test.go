package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"drawa/internal/config"
	"drawa/internal/sessions"
)

func call(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Host = selfHost
	if method == "POST" {
		req.Header.Set("Origin", selfOrigin)
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A card op naming a backend nobody registered is refused before anything starts.
func TestUnknownBackendRefused(t *testing.T) {
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	cid := "22222222-2222-2222-2222-222222222222"
	for _, path := range []string{"/api/send", "/api/respond", "/api/mode", "/api/interrupt", "/api/stoptask"} {
		status, _ := call(t, srv, "POST", path, `{"cid":"`+cid+`","backend":"nope","p":"hi","mode":"default"}`)
		if status != 400 {
			t.Errorf("%s with an unknown backend: status %d, want 400", path, status)
		}
	}
}

// The history list and a session read through the claude backend's History, as before backends existed, plus a
// backend tag on each entry; other backends' ids and unknown backends are refused.
func TestSessionsThroughHistory(t *testing.T) {
	saved := config.Sessions
	config.Sessions = t.TempDir()
	t.Cleanup(func() { config.Sessions = saved })
	sid := "33333333-3333-3333-3333-333333333333"
	line := `{"type":"user","message":{"role":"user","content":"hello there"}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(config.Sessions, sid+".jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler())
	defer srv.Close()

	status, body := call(t, srv, "GET", "/api/sessions", "")
	var list []map[string]any
	if status != 200 || json.Unmarshal([]byte(body), &list) != nil || len(list) != 1 {
		t.Fatalf("/api/sessions: %d %s", status, body)
	}
	if list[0]["id"] != sid || list[0]["backend"] != "claude" || list[0]["title"] == nil || list[0]["mtime"] == nil {
		t.Fatalf("/api/sessions entry: %v", list[0])
	}

	for q, want := range map[string]int{
		"?id=" + sid:                               200,
		"?id=" + sid + "&backend=claude":           200,
		"?id=" + sid + "&backend=nope":             404,
		"?id=ses_abc":                              404,
		"?id=44444444-4444-4444-4444-444444444444": 404,
	} {
		if status, body := call(t, srv, "GET", "/api/session"+q, ""); status != want {
			t.Errorf("/api/session%s: %d %s, want %d", q, status, body, want)
		}
	}
	_, body = call(t, srv, "GET", "/api/session?id=44444444-4444-4444-4444-444444444444", "")
	if !strings.Contains(body, `"missing":true`) {
		t.Errorf("a session not written yet should say missing: %s", body)
	}
}

// An agent that can't start answers with why, and a missing CLI with where to get it (not a bare 500).
func TestStartFailureSaysWhy(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no agent CLI anywhere
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	status, body := call(t, srv, "POST", "/api/send", `{"cid":"55555555-5555-5555-5555-555555555555","p":"hi"}`)
	var j map[string]string
	if status != 500 || json.Unmarshal([]byte(body), &j) != nil || !strings.Contains(j["error"], "install it: https://") {
		t.Fatalf("send with no claude on PATH: %d %s", status, body)
	}
}

// panickingHistory is a backend history whose every call panics.
type panickingHistory struct{}

func (panickingHistory) List() []sessions.Info { panic("boom") }
func (panickingHistory) Load(string, string) ([]map[string]any, bool) {
	panic("boom")
}
func (panickingHistory) Search(string) []sessions.Info { panic("boom") }

func TestHistoryOfBackendSurvivesAPanic(t *testing.T) {
	for _, query := range []string{"", "login"} { // its list, and its search (where Codex pages through app-server)
		if found := historyOfBackend("broken", panickingHistory{}, query); found != nil {
			t.Fatalf("a panicking backend should be left out (query %q): %v", query, found)
		}
	}
}

// Stopping a background task takes a task id of the CLI's shape, and a card whose process is running.
func TestStopTaskChecks(t *testing.T) {
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	cid := "55555555-5555-5555-5555-555555555555"
	for body, want := range map[string]int{
		`{"cid":"` + cid + `","task_id":"af76520586ccd1fce"}`: 409, // no process for this card
		`{"cid":"` + cid + `","task_id":"--all"}`:             400,
		`{"cid":"` + cid + `","task_id":""}`:                  400,
		`{"cid":"` + cid + `","task_id":"a b"}`:               400,
		`{"cid":"nope","task_id":"af76520586ccd1fce"}`:        400,
	} {
		if status, got := call(t, srv, "POST", "/api/stoptask", body); status != want {
			t.Errorf("%s: %d %s, want %d", body, status, got, want)
		}
	}
}
