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

// Job is one scheduled message. Body is the /api/send body the page built, sent as is at At.
type Job struct {
	ID    string          `json:"id"`
	Cid   string          `json:"cid"`
	Title string          `json:"title"`
	Text  string          `json:"text"` // what the card lists it as
	At    int64           `json:"at"`   // Unix seconds
	Body  json.RawMessage `json:"body,omitempty"`
	Error string          `json:"error,omitempty"` // why sending failed; the job then waits to be cancelled
}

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
		s.jobs[job.ID] = job
	}
	go s.loop()
	return s, nil
}

// Add saves a job (replacing one with the same id) and wakes the loop.
func (s *Store) Add(job Job) error {
	if job.ID == "" || job.Cid == "" || job.At <= 0 || len(job.Body) == 0 {
		return errors.New("a scheduled message needs an id, a card, a time and a body")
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

// List is every job by time, without bodies (they can hold pasted images).
func (s *Store) List() []Job {
	s.mu.Lock()
	list := make([]Job, 0, len(s.jobs))
	for _, job := range s.jobs {
		job.Body = nil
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
			case job.Error != "":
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

// fire sends one job outside the lock (a send can start an agent), then forgets it, or keeps it with the error.
func (s *Store) fire(job Job) {
	err := s.send(job)
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.jobs[job.ID]; !ok || current.At != job.At {
		return // cancelled or rescheduled while it was sending
	}
	if err == nil {
		delete(s.jobs, job.ID)
		os.Remove(s.path(job.ID))
		return
	}
	job.Error = err.Error()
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
