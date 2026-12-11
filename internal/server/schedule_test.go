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
	add := func(id string, at int64, card any) (int, string) {
		body, _ := json.Marshal(map[string]any{"op": "add", "id": id, "cid": cid, "title": "Nightly",
			"text": "run the report " + id, "at": at, "card": card})
		return call(t, srv, "POST", "/api/schedule", string(body))
	}
	fake := map[string]any{"backend": "schedule-fake", "context": " [earlier turns]"}
	later, now := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	if status, _ := add(later, time.Now().Add(time.Hour).Unix(), fake); status != 200 {
		t.Fatalf("add later = %d", status)
	}
	for name, card := range map[string]any{"unknown backend": map[string]any{"backend": "nope"}, "null card": nil, "not an object": "x"} {
		if status, text := add("33333333-3333-4333-8333-333333333333", time.Now().Unix(), card); status != 400 || !strings.Contains(text, "error") {
			t.Fatalf("%s = %d %s, want a 400 that says why", name, status, text)
		}
	}
	long, _ := json.Marshal(map[string]any{"op": "add", "id": "44444444-4444-4444-8444-444444444444", "cid": cid,
		"text": strings.Repeat("न", scheduleTextRunes+1), "at": time.Now().Unix(), "card": fake})
	if status, text := call(t, srv, "POST", "/api/schedule", string(long)); status != 400 || !strings.Contains(text, "too long") {
		t.Fatalf("too long = %d %s", status, text)
	}
	fits, _ := json.Marshal(map[string]any{"op": "add", "id": "55555555-5555-4555-8555-555555555555", "cid": cid,
		"text": strings.Repeat("न", scheduleTextRunes), "at": time.Now().Add(time.Hour).Unix(), "card": fake})
	if status, text := call(t, srv, "POST", "/api/schedule", string(fits)); status != 200 {
		t.Fatalf("a long non-ASCII message within the character limit = %d %s", status, text)
	}
	call(t, srv, "POST", "/api/schedule", `{"op":"cancel","id":"55555555-5555-4555-8555-555555555555"}`)
	if status, text := call(t, srv, "GET", "/api/schedule", ""); status != 200 || !strings.Contains(text, later) {
		t.Fatalf("list = %d %s", status, text)
	}

	// at its usage limit the card waits for the reset rather than sending or failing
	limited := "66666666-6666-4666-8666-666666666666"
	reset := time.Now().Add(2 * time.Hour).Unix()
	if status, _ := add(limited, time.Now().Unix(), map[string]any{"backend": "schedule-fake", "limitedUntil": reset}); status != 200 {
		t.Fatalf("add limited = %d", status)
	}
	// the page's newer settings for the card are what the due message goes out with
	if status, text := call(t, srv, "POST", "/api/schedule", `{"op":"card","cid":"`+cid+`","card":{"backend":"nope"}}`); status != 400 {
		t.Fatalf("card with an unknown backend = %d %s", status, text)
	}
	if status, _ := add(now, time.Now().Unix()+2, fake); status != 200 {
		t.Fatalf("add now = %d", status)
	}
	if status, text := call(t, srv, "POST", "/api/schedule", `{"op":"card","cid":"`+cid+`","card":{"backend":"schedule-fake","context":" [newer]"}}`); status != 200 {
		t.Fatalf("card = %d %s", status, text)
	}
	select {
	case content := <-backend.got:
		if content != "run the report "+now+" [newer]" {
			t.Fatalf("agent got %v", content)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the due message never reached the agent")
	}
	waitFor := func(what string, ok func(string) bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, text := call(t, srv, "GET", "/api/schedule", ""); ok(text) {
				return
			}
		}
		t.Fatal("timed out waiting for " + what)
	}
	waitFor("the sent message to leave the list", func(text string) bool { return !strings.Contains(text, now) })
	waitFor("the limited one to wait for its reset", func(text string) bool { return strings.Contains(text, fmt.Sprint(reset)) })
	if _, text := call(t, srv, "GET", "/api/schedule", ""); strings.Contains(text, `"error"`) {
		t.Fatalf("nothing should have failed: %s", text)
	}

	// /clear (a plain close) keeps the card's scheduled messages; closing the card itself drops them
	call(t, srv, "POST", "/api/close", `{"cid":"`+cid+`","backend":"schedule-fake"}`)
	if _, text := call(t, srv, "GET", "/api/schedule", ""); !strings.Contains(text, later) {
		t.Fatalf("a plain close dropped the card's messages: %s", text)
	}
	call(t, srv, "POST", "/api/close", `{"cid":"`+cid+`","backend":"schedule-fake","forget":true}`)
	if _, text := call(t, srv, "GET", "/api/schedule", ""); strings.Contains(text, later) || strings.Contains(text, limited) {
		t.Fatalf("after closing the card, list = %s", text)
	}
}
