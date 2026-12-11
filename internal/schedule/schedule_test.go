package schedule

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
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
	return Job{ID: id, Cid: "card", Text: id, At: at, Card: json.RawMessage(`{"mode":"default"}`)}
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
	if len(list) != 2 || list[0].ID != "broken" || list[0].Error != "card is gone" || list[1].ID != "later" || list[1].Card != nil {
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

func TestASendCutShortIsNotResent(t *testing.T) {
	dir := t.TempDir()
	s := &Store{dir: dir}
	cut := job("cut", time.Now().Unix()-10)
	cut.Sending = true // Drawa stopped between marking it and the send's answer
	if err := s.save(cut); err != nil {
		t.Fatal(err)
	}
	got := &sent{}
	again, err := Open(dir, got.send(nil))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(got.list()) != 0 {
		t.Fatal("a job that may have gone out was sent again")
	}
	if list := again.List(); len(list) != 1 || list[0].Error != interrupted || list[0].Sending {
		t.Fatalf("left = %+v, want it kept with the interrupted error", list)
	}
}

func TestSendingIsOnDiskBeforeTheSend(t *testing.T) {
	dir := t.TempDir()
	var s *Store
	onDisk := make(chan bool, 1)
	s, err := Open(dir, func(job Job) error {
		raw, _ := os.ReadFile(s.path(job.ID))
		var saved Job
		json.Unmarshal(raw, &saved)
		onDisk <- saved.Sending
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(job("now", time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	select {
	case sending := <-onDisk:
		if !sending {
			t.Fatal("the job wasn't marked as sending on disk before the send")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never sent")
	}
}

func TestCardSettingsLaterAndCancelCard(t *testing.T) {
	dir := t.TempDir()
	cards := make(chan string, 4)
	limited := true
	var mu sync.Mutex
	s, err := Open(dir, func(job Job) error {
		mu.Lock()
		defer mu.Unlock()
		cards <- string(job.Card)
		if limited {
			limited = false
			return Later{At: time.Now().Unix() + 3600}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if err := s.Add(job("waits", now)); err != nil {
		t.Fatal(err)
	}
	if card := <-cards; card != `{"mode":"default"}` {
		t.Fatalf("sent with %s", card)
	}
	waitFor(t, "the job to move to the reset", func() bool { l := s.List(); return len(l) == 1 && l[0].At > now+60 })
	if list := s.List(); list[0].Error != "" {
		t.Fatalf("a usage limit isn't an error: %+v", list[0])
	}
	if err := s.SetCard("card", json.RawMessage(`{"mode":"plan"}`)); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(s.path("waits")); !strings.Contains(string(raw), `"plan"`) {
		t.Fatalf("SetCard didn't save the new settings: %s", raw)
	}
	other := job("other", now+3600)
	other.Cid = "other card"
	s.Add(other)
	s.CancelCard("card")
	if list := s.List(); len(list) != 1 || list[0].ID != "other" {
		t.Fatalf("after CancelCard: %+v", list)
	}
	raw, _ := os.ReadFile(s.path("waits"))
	if len(raw) != 0 {
		t.Fatal("a cancelled card's job is still on disk")
	}
}
