package remoteclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"drawa/internal/remotehost"
)

func TestQueuedRunSurvivesOfflineHostAndRestart(t *testing.T) {
	var requests int
	finished := false
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("missing host authentication")
		}
		if requests == 1 {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		if r.Method == "POST" {
			var request remotehost.Request
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Transcript != "earlier turn" {
				t.Errorf("bad handoff request: %#v (%v)", request, err)
			}
		} else if r.Method != "GET" {
			t.Errorf("unexpected method: %s", r.Method)
		}
		state := "running"
		if finished {
			state = "done"
		}
		json.NewEncoder(w).Encode(remotehost.Run{ID: testRunID, CardID: testRunID, State: state})
	}))
	defer host.Close()

	dir := t.TempDir()
	var alerts []string
	newClient := func() *Client {
		t.Helper()
		client, err := New(dir, host.URL, "test-key", func(run remotehost.Run) { alerts = append(alerts, run.State) })
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	client := newClient()
	request := remotehost.Request{ID: testRunID, CardID: testRunID, Transcript: "earlier turn"}
	if queued, err := client.Submit(request); err != nil || queued.State != "queued" {
		t.Fatalf("submit = %#v, %v", queued, err)
	}
	client.Tick(context.Background())
	if !client.Blocks(testRunID) || client.Runs()[0].State != "queued" {
		t.Fatal("offline host lost its queued run")
	}
	client = newClient()
	client.Tick(context.Background())
	if client.Runs()[0].State != "running" {
		t.Fatal("queued run did not reach reconnected host")
	}
	finished = true
	client = newClient()
	client.Tick(context.Background())
	if client.Blocks(testRunID) || client.Runs()[0].State != "done" {
		t.Fatal("completion did not release the card")
	}
	client.Tick(context.Background())
	if requests != 3 || len(alerts) != 1 || alerts[0] != "done" {
		t.Fatalf("%d requests, alerts %v", requests, alerts)
	}
}

const testRunID = "7361e62c-5281-4c2f-8b23-62c0920397be"

func TestPlainHTTPReachesOnlyLoopbackOrTailnet(t *testing.T) {
	for address, ok := range map[string]bool{
		"127.0.0.1:8766": true, "[::1]:80": true, "100.75.14.61:80": true, "[fd7a:115c:a1e0::3501:ef2]:80": true,
		"93.184.216.34:80": false, "192.168.1.65:80": false, "[2606:4700::1111]:80": false,
	} {
		if err := plainHTTPAllowed("tcp", address, nil); (err == nil) != ok {
			t.Errorf("plainHTTPAllowed(%s) = %v, want allowed=%v", address, err, ok)
		}
	}
}

func TestPlainHTTPRefusesPublicHostAtDial(t *testing.T) {
	client, err := New(t.TempDir(), "http://93.184.216.34", "test-key", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.http.Get("http://93.184.216.34/v1/runs")
	if err == nil {
		resp.Body.Close()
		t.Fatal("plain HTTP to a public address connected")
	}
}

// A run the host keeps failing doesn't hold back a newer one.
func TestFailingRunDoesNotBlockNewer(t *testing.T) {
	const newer = "8361e62c-5281-4c2f-8b23-62c0920397be"
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request remotehost.Request
		json.NewDecoder(r.Body).Decode(&request)
		if request.ID == testRunID {
			http.Error(w, "broken", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(remotehost.Run{ID: request.ID, CardID: request.CardID, State: "running"})
	}))
	defer host.Close()
	client, err := New(t.TempDir(), host.URL, "test-key", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{testRunID, newer} {
		if _, err := client.Submit(remotehost.Request{ID: id, CardID: id}); err != nil {
			t.Fatal(err)
		}
		client.mu.Lock()
		record := client.entries[id]
		record.Run.CreatedAt = int64(i) // the failing one is oldest
		client.entries[id] = record
		client.mu.Unlock()
	}
	client.Tick(context.Background())
	if old, _ := client.Detail(testRunID); old.State != "queued" {
		t.Fatalf("failing run: %s", old.State)
	}
	if run, _ := client.Detail(newer); run.State != "running" {
		t.Fatalf("newer run stuck behind the failing one: %s", run.State)
	}
}
