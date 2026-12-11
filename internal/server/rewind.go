package server

import (
	"errors"
	"net/http"

	"drawa/internal/checkpoint"
	"drawa/internal/config"
)

// rewind undoes the file changes of the turn a sent message started (or joined while it ran): {cid, uuid} lists
// what would change, and with apply:true does it. Files changed again since that turn are left as they are and
// listed under left. 404: nothing to undo (no checkpoint, or no git repo); 409: the turn is running, or was undone.
func rewind(w http.ResponseWriter, body map[string]any) {
	cid, uuid := str(body["cid"]), str(body["uuid"])
	if !config.UUIDRe.MatchString(cid) || !config.UUIDRe.MatchString(uuid) {
		http.Error(w, "", 400)
		return
	}
	if !truthy(body["apply"]) {
		files, err := checkpoint.Plan(cid, uuid)
		if err != nil {
			sendJSON(w, map[string]any{"error": err.Error()}, rewindStatus(err))
			return
		}
		sendJSON(w, map[string]any{"files": files}, 200)
		return
	}
	restored, left, err := checkpoint.Undo(cid, uuid)
	if err != nil {
		sendJSON(w, map[string]any{"error": err.Error(), "restored": restored}, rewindStatus(err))
		return
	}
	sendJSON(w, map[string]any{"restored": restored, "left": left}, 200)
}

func rewindStatus(err error) int {
	switch {
	case errors.Is(err, checkpoint.ErrNone):
		return http.StatusNotFound
	case errors.Is(err, checkpoint.ErrBusy), errors.Is(err, checkpoint.ErrDone):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}
