// Package schedule keeps messages to send to a session card later. They live on the machine running Drawa, so a
// scheduled message goes out at its time whether or not any page (a phone, a laptop) is open, and survives
// restarts: one missed while Drawa was down goes out when it starts again.
package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Job is one scheduled message: its text, and the card's send settings, which the page keeps current (Card) so the
// message goes out with whatever mode, model, backend and session the card has when it's due.
type Job struct {
	ID      string          `json:"id"`
	Cid     string          `json:"cid"`
	Title   string          `json:"title"`
	Text    string          `json:"text"` // the message, sent as is
	At      int64           `json:"at"`   // Unix seconds
	Card    json.RawMessage `json:"card,omitempty"`
	Error   string          `json:"error,omitempty"`   // why sending failed; the job then waits to be cancelled
	Sending bool            `json:"sending,omitempty"` // saved before the send, so a crash mid-send can't resend it
}

// Later is a send that can't go out yet (the card's model is at its usage limit): the job moves to At.
type Later struct{ At int64 }

func (l Later) Error() string { return fmt.Sprintf("not before %d", l.At) }

// interrupted is the error a job gets when Drawa stopped while sending it.
const interrupted = "Drawa stopped while sending this, so it may or may not have gone out. Cancel it, or schedule it again."

type Store struct {
	dir  string
	send func(Job) error
	mu   sync.Mutex
	jobs map[string]Job
	wake chan struct{}
}

// Open loads the jobs saved in dir and starts sending them as they come due.
func Open(dir string, send func(Job) error) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, send: send, jobs: map[string]Job{}, wake: make(chan struct{}, 1)}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, path := range files {
		var job Job
		if raw, err := os.ReadFile(path); err != nil || json.Unmarshal(raw, &job) != nil || job.ID+".json" != filepath.Base(path) {
			continue // ponytail: an unreadable file is skipped, not fatal; it stays on disk for a look
		}
		if job.Sending { // at most once: it may already be in the card
			job.Sending, job.Error = false, interrupted
			s.save(job)
		}
		s.jobs[job.ID] = job
	}
	go s.loop()
	return s, nil
}

// Add saves a job (replacing one with the same id) and wakes the loop.
func (s *Store) Add(job Job) error {
	if job.ID == "" || job.Cid == "" || job.At <= 0 || len(job.Card) == 0 {
		return errors.New("a scheduled message needs an id, a card, a time and the card's settings")
	}
	s.mu.Lock()
	err := s.save(job)
	if err == nil {
		s.jobs[job.ID] = job
	}
	s.mu.Unlock()
	s.poke()
	return err
}

// Cancel drops a job; false when there was none (it may have just been sent).
func (s *Store) Cancel(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[id]; !ok {
		return false
	}
	delete(s.jobs, id)
	os.Remove(s.path(id))
	return true
}

// SetCard replaces the send settings of a card's jobs (not one being sent).
func (s *Store) SetCard(cid string, card json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, job := range s.jobs {
		if job.Cid != cid || job.Sending {
			continue
		}
		job.Card = card
		if err := s.save(job); err != nil {
			return err
		}
		s.jobs[id] = job
	}
	return nil
}

// CancelCard drops every job of a card (it was closed).
func (s *Store) CancelCard(cid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, job := range s.jobs {
		if job.Cid == cid {
			delete(s.jobs, id)
			os.Remove(s.path(id))
		}
	}
}

// List is every job by time, without the card settings (they can hold a long handover context).
func (s *Store) List() []Job {
	s.mu.Lock()
	list := make([]Job, 0, len(s.jobs))
	for _, job := range s.jobs {
		job.Card = nil
		list = append(list, job)
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].At < list[j].At })
	return list
}

func (s *Store) loop() {
	for {
		now := time.Now().Unix()
		var due []Job
		next := int64(0)
		s.mu.Lock()
		for _, job := range s.jobs {
			switch {
			case job.Error != "" || job.Sending:
			case job.At <= now:
				due = append(due, job)
			case next == 0 || job.At < next:
				next = job.At
			}
		}
		s.mu.Unlock()
		sort.Slice(due, func(i, j int) bool { return due[i].At < due[j].At })
		for _, job := range due {
			s.fire(job)
		}
		if len(due) > 0 {
			continue
		}
		wait := time.Hour // a backstop: Add wakes the loop anyway
		if next > 0 {
			wait = time.Until(time.Unix(next, 0))
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-s.wake:
		}
		timer.Stop()
	}
}

// fire marks a job as sending on disk, sends it outside the lock (a send can start an agent), then forgets it,
// moves it later, or keeps it with the error.
func (s *Store) fire(job Job) {
	s.mu.Lock()
	if current, ok := s.jobs[job.ID]; !ok || current.At != job.At || current.Error != "" {
		s.mu.Unlock()
		return // cancelled or changed since the loop picked it
	}
	job = s.jobs[job.ID]
	job.Sending = true
	if err := s.save(job); err != nil {
		job.Sending, job.Error = false, err.Error()
		s.jobs[job.ID] = job
		s.mu.Unlock()
		return
	}
	s.jobs[job.ID] = job
	s.mu.Unlock()

	err := s.send(job)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[job.ID]; !ok {
		return // cancelled while it was sending
	}
	job.Sending = false
	var later Later
	switch {
	case err == nil:
		delete(s.jobs, job.ID)
		os.Remove(s.path(job.ID))
		return
	case errors.As(err, &later):
		job.At = max(later.At, time.Now().Unix()+60) // never due again at once: that would spin
	default:
		job.Error = err.Error()
	}
	s.jobs[job.ID] = job
	s.save(job)
}

func (s *Store) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id+".json") }

// save writes through a temp file, so a crash never leaves half a job behind.
func (s *Store) save(job Job) error {
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".job-*")
	if err != nil {
		return err
	}
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.path(job.ID))
	}
	if err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("save scheduled message: %w", err)
	}
	return nil
}
