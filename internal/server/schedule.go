package server

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"drawa/internal/config"
	"drawa/internal/live"
	"drawa/internal/schedule"
)

// schedules holds this project's scheduled messages, on the machine running Drawa (see internal/schedule).
var schedules *schedule.Store

// StartSchedule opens the project's scheduled messages under ~/.drawa/schedule and starts sending them.
func StartSchedule() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".drawa", "schedule", fmt.Sprintf("%x", sha256.Sum256([]byte(config.Root)))[:16])
	schedules, err = schedule.Open(dir, sendScheduled)
	return err
}

// scheduledCard is a card's send settings as the page last had them: what its message box would send with now,
// plus the handover context a send after a backend switch carries, and when the current model's usage limit ends.
type scheduledCard struct {
	Sid          string `json:"sid"`
	Mode         string `json:"mode"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Backend      string `json:"backend"`
	Handover     bool   `json:"handover"`
	Context      string `json:"context"`
	LimitedUntil int64  `json:"limitedUntil"`
}

const (
	scheduleTextRunes    = 32_768
	scheduleTitleRunes   = 512
	scheduleContextRunes = 20_000 // the page sends at most ~12,000 characters of history plus its frame
)

// readScheduledCard parses and checks a card's settings: an object, naming a backend this Drawa has.
func readScheduledCard(raw json.RawMessage) (scheduledCard, error) {
	var card scheduledCard
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &card) != nil {
		return card, errors.New("The card's settings are missing")
	}
	if _, known := live.Lookup(card.Backend); !known {
		return card, errors.New("That card's agent isn't available here")
	}
	if utf8.RuneCountInString(card.Context) > scheduleContextRunes {
		return card, errors.New("The card's handover context is too long")
	}
	return card, nil
}

// sendScheduled sends a due message the way the page would have: through /api/send's own handler, so it gets the
// same checks, starts or resumes the card's agent the same way, and shows up in the card like any other message.
// A card whose model is at its usage limit waits for the reset instead (the page's fallback needs the page).
func sendScheduled(job schedule.Job) error {
	card, err := readScheduledCard(job.Card)
	if err != nil {
		return err
	}
	if card.LimitedUntil > time.Now().Unix() {
		return schedule.Later{At: card.LimitedUntil}
	}
	body := map[string]any{
		"cid": job.Cid, "sid": card.Sid, "mode": card.Mode, "model": card.Model, "effort": card.Effort,
		"backend": card.Backend, "handover": card.Handover, "p": job.Text + card.Context, "uuid": newUUID(),
	}
	req, err := http.NewRequest(http.MethodPost, "/api/send", nil)
	if err != nil {
		return err
	}
	out := httptest.NewRecorder() // ponytail: handleCardOp answers an http.ResponseWriter; split out a plain send if a second caller appears
	handleCardOp(out, req, job.Cid, body)
	if out.Code == http.StatusOK {
		return nil
	}
	var answer struct{ Error string }
	if json.Unmarshal(out.Body.Bytes(), &answer) == nil && answer.Error != "" {
		return fmt.Errorf("%s", answer.Error)
	}
	return fmt.Errorf("the send was refused (HTTP %d)", out.Code)
}

// newUUID is a random v4 UUID, the id /api/send's message carries.
func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func scheduleRoute(url.Values) (any, int, error) {
	if schedules == nil {
		return map[string]any{"jobs": []schedule.Job{}}, http.StatusOK, nil
	}
	return map[string]any{"jobs": schedules.List()}, http.StatusOK, nil
}

// scheduleOp is POST /api/schedule: {op: "add", id, cid, title, text, at, card}, {op: "card", cid, card} (the
// card's settings changed) or {op: "cancel", id}.
func scheduleOp(w http.ResponseWriter, raw []byte) {
	if schedules == nil {
		sendJSON(w, map[string]any{"error": "Scheduled messages are unavailable"}, http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Op string `json:"op"`
		schedule.Job
	}
	refuse := func(message string) { sendJSON(w, map[string]any{"error": message}, http.StatusBadRequest) }
	if json.Unmarshal(raw, &req) != nil {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	switch req.Op {
	case "cancel":
		if !config.UUIDRe.MatchString(req.ID) {
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		sendJSON(w, map[string]any{"ok": schedules.Cancel(req.ID)}, http.StatusOK)
	case "card":
		if !config.UUIDRe.MatchString(req.Cid) {
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		if _, err := readScheduledCard(req.Card); err != nil {
			refuse(err.Error())
			return
		}
		if err := schedules.SetCard(req.Cid, req.Card); err != nil {
			sendJSON(w, map[string]any{"error": err.Error()}, http.StatusInternalServerError)
			return
		}
		sendJSON(w, map[string]any{"ok": true}, http.StatusOK)
	case "add":
		if !config.UUIDRe.MatchString(req.ID) || !config.UUIDRe.MatchString(req.Cid) || req.At <= 0 {
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		req.Title, req.Text = strings.TrimSpace(req.Title), strings.TrimSpace(req.Text)
		switch {
		case req.Text == "":
			refuse("Write the message to send.")
			return
		case utf8.RuneCountInString(req.Text) > scheduleTextRunes:
			refuse(fmt.Sprintf("The message is too long: at most %d characters.", scheduleTextRunes))
			return
		case utf8.RuneCountInString(req.Title) > scheduleTitleRunes:
			refuse(fmt.Sprintf("The card's title is too long: at most %d characters.", scheduleTitleRunes))
			return
		}
		if _, err := readScheduledCard(req.Card); err != nil {
			refuse(err.Error())
			return
		}
		req.Error, req.Sending = "", false
		if err := schedules.Add(req.Job); err != nil {
			sendJSON(w, map[string]any{"error": err.Error()}, http.StatusInternalServerError)
			return
		}
		sendJSON(w, map[string]any{"ok": true}, http.StatusOK)
	default:
		http.Error(w, "", http.StatusBadRequest)
	}
}
