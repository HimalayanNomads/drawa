package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"drawa/internal/live"
)

type scheduledBackend struct {
	fakeBackendForPDF
	got chan any
}

func (b *scheduledBackend) Send(content any, id string) error {
	b.got <- content
	return nil
}

func TestScheduledMessageGoesThroughSend(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	backend := &scheduledBackend{got: make(chan any, 4)}
	live.Register("schedule-fake", live.Kind{Spawn: func(live.Spec, live.Sink) (live.Backend, error) { return backend, nil }})
	if err := StartSchedule(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	const cid = "5c4e1d1e-6a0b-4b8e-9d55-0d8f1b2a7c11"
	defer call(t, srv, "POST", "/api/close", `{"cid":"`+cid+`","backend":"schedule-fake"}`)
	add := func(id string, at int64, backend string) int {
		body, _ := json.Marshal(map[string]any{"op": "add", "id": id, "cid": cid, "title": "Nightly", "text": "run the report",
			"at": at, "body": map[string]any{"backend": backend, "p": "run the report " + id}})
		status, _ := call(t, srv, "POST", "/api/schedule", string(body))
		return status
	}
	later, now := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	if status := add(later, time.Now().Add(time.Hour).Unix(), "schedule-fake"); status != 200 {
		t.Fatalf("add later = %d", status)
	}
	if status := add("33333333-3333-4333-8333-333333333333", time.Now().Unix(), "nope"); status != 400 {
		t.Fatalf("unknown backend = %d, want 400", status)
	}
	if status, text := call(t, srv, "GET", "/api/schedule", ""); status != 200 || !strings.Contains(text, later) {
		t.Fatalf("list = %d %s", status, text)
	}
	if status := add(now, time.Now().Unix(), "schedule-fake"); status != 200 {
		t.Fatalf("add now = %d", status)
	}
	select {
	case content := <-backend.got:
		if content != "run the report "+now {
			t.Fatalf("agent got %v", content)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the due message never reached the agent")
	}
	if status, text := call(t, srv, "POST", "/api/schedule", fmt.Sprintf(`{"op":"cancel","id":%q}`, later)); status != 200 || !strings.Contains(text, "true") {
		t.Fatalf("cancel = %d %s", status, text)
	}
	if _, text := call(t, srv, "GET", "/api/schedule", ""); strings.Contains(text, later) || strings.Contains(text, now) {
		t.Fatalf("after sending and cancelling, list = %s", text)
	}
}
