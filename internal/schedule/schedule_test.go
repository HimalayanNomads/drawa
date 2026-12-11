package schedule

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

type sent struct {
	mu  sync.Mutex
	ids []string
}

func (s *sent) send(fail map[string]bool) func(Job) error {
	return func(job Job) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.ids = append(s.ids, job.ID)
		if fail[job.ID] {
			return errors.New("card is gone")
		}
		return nil
	}
}

func (s *sent) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ids...)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out waiting for " + what)
}

func job(id string, at int64) Job {
	return Job{ID: id, Cid: "card", Text: id, At: at, Body: json.RawMessage(`{"p":"` + id + `"}`)}
}

func TestScheduledMessagesSendOnTimeAndSurviveRestarts(t *testing.T) {
	dir := t.TempDir()
	got := &sent{}
	s, err := Open(dir, got.send(map[string]bool{"broken": true}))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for _, j := range []Job{job("soon", now+1), job("broken", now), job("cancelled", now+1), job("later", now+3600)} {
		if err := s.Add(j); err != nil {
			t.Fatal(err)
		}
	}
	if !s.Cancel("cancelled") || s.Cancel("cancelled") {
		t.Fatal("cancel should drop the job once")
	}
	waitFor(t, "the due jobs", func() bool { return len(got.list()) == 2 })
	time.Sleep(100 * time.Millisecond) // a failed job must not be retried in a loop
	if ids := got.list(); len(ids) != 2 || ids[0] != "broken" || ids[1] != "soon" {
		t.Fatalf("sent = %v, want [broken soon]", ids)
	}
	list := s.List()
	if len(list) != 2 || list[0].ID != "broken" || list[0].Error != "card is gone" || list[1].ID != "later" || list[1].Body != nil {
		t.Fatalf("left = %+v", list)
	}

	// a restart reloads what's left; one that came due while Drawa was down goes out at once
	if err := s.save(job("missed", now-60)); err != nil {
		t.Fatal(err)
	}
	again := &sent{}
	if _, err := Open(dir, again.send(nil)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the missed job", func() bool { return len(again.list()) == 1 })
	if ids := again.list(); ids[0] != "missed" {
		t.Fatalf("after restart sent %v, want [missed] (broken waits to be cancelled, later isn't due)", ids)
	}
}
