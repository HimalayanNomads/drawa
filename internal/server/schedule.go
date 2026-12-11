package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"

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

// sendScheduled sends a due message the way the page would have: through /api/send's own handler, so it gets the
// same checks, starts or resumes the card's agent the same way, and shows up in the card like any other message.
func sendScheduled(job schedule.Job) error {
	var body map[string]any
	if err := json.Unmarshal(job.Body, &body); err != nil {
		return err
	}
	body["cid"] = job.Cid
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

func scheduleRoute(url.Values) (any, int, error) {
	if schedules == nil {
		return map[string]any{"jobs": []schedule.Job{}}, http.StatusOK, nil
	}
	return map[string]any{"jobs": schedules.List()}, http.StatusOK, nil
}

// scheduleOp is POST /api/schedule: {op: "add", id, cid, title, text, at, body} or {op: "cancel", id}.
func scheduleOp(w http.ResponseWriter, raw []byte) {
	if schedules == nil {
		sendJSON(w, map[string]any{"error": "Scheduled messages are unavailable"}, http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Op string `json:"op"`
		schedule.Job
	}
	if json.Unmarshal(raw, &req) != nil || !config.UUIDRe.MatchString(req.ID) {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	switch req.Op {
	case "cancel":
		sendJSON(w, map[string]any{"ok": schedules.Cancel(req.ID)}, http.StatusOK)
	case "add":
		var body map[string]any
		if !config.UUIDRe.MatchString(req.Cid) || req.At <= 0 || len(req.Title) > 512 || len(req.Text) > 32_768 ||
			json.Unmarshal(req.Body, &body) != nil {
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		if _, known := live.Lookup(str(body["backend"])); !known {
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		req.Error, req.Title = "", strings.TrimSpace(req.Title)
		if err := schedules.Add(req.Job); err != nil {
			sendJSON(w, map[string]any{"error": err.Error()}, http.StatusInternalServerError)
			return
		}
		sendJSON(w, map[string]any{"ok": true}, http.StatusOK)
	default:
		http.Error(w, "", http.StatusBadRequest)
	}
}
