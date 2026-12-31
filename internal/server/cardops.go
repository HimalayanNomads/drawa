package server

import (
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"

	"drawa/internal/checkpoint"
	"drawa/internal/config"
	"drawa/internal/live"
	"drawa/internal/uploads"
)

// modelRe: model names and aliases as Claude takes them ("opus", "claude-opus-4-1", "sonnet[1m]", Bedrock/Vertex
// ARNs with / and @); they end up on its command line, so nothing starting with - (it would read as an option).
var modelRe = regexp.MustCompile(`^[\w.\[\]/@][\w.\[\]:/@-]{0,199}$`)

// taskRe: a background task's id as the CLI makes them ("a3f9…" for an agent, "b4wpo0eg6" for a shell).
var taskRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// handleCardOp is the per-card operations: send a message (or take back a queued one), stop a background task, answer an approval, change mode, answer a canvas
// call, interrupt, or close. live.Mu only guards the Registry map itself (live.Start spawns outside it, so two
// concurrent /api/send calls for a new card still start one process); once a *Live is in hand, every card's I/O
// runs unlocked from every other card's, and its backend serializes writes to that one card's process.
// `backend` in the body names the card's backend (none: live.Default, as pages from before backends send).
func handleCardOp(w http.ResponseWriter, r *http.Request, cid string, body map[string]any) {
	kindName := str(body["backend"])
	kind, known := live.Lookup(kindName)
	if !known {
		http.Error(w, "", 400)
		return
	}
	var lv *live.Live
	var content any
	var id string
	if r.URL.Path == "/api/send" {
		release := beginLocalSend(cid)
		if release == nil {
			sendJSON(w, map[string]any{"error": "This card has a run on the host"}, http.StatusConflict)
			return
		}
		defer release()
		sid, model, effort := str(body["sid"]), str(body["model"]), str(body["effort"])
		if (sid != "" && !kind.SidOK(sid)) || (model != "" && !modelRe.MatchString(model)) || !effortOK(kindName, effort) {
			http.Error(w, "", 400)
			return
		}
		if effort != "" && kindName != "" && kindName != live.Default && !live.Accepts(kindName, model, effort) {
			effort = "" // a level the picked model doesn't take: its own default rather than an error
		}
		switch p := body["p"].(type) {
		case string:
			content = p
		case []any:
			content = p
		default:
			http.Error(w, "", 400)
			return
		}
		id = str(body["uuid"])
		if id != "" && !config.UUIDRe.MatchString(id) {
			http.Error(w, "", 400)
			return
		}
		if kind.TextOnly && uploads.HasDocument(content) {
			name := kind.Title
			if name == "" {
				name = kindName
			}
			sendJSON(w, map[string]any{"error": fmt.Sprintf("%s takes text only; PDFs can't be attached", name)}, 400)
			return
		}
		if err := uploads.ValidateContent(content); err != nil {
			sendJSON(w, map[string]any{"error": err.Error()}, 400)
			return
		}
		if truthy(body["shared"]) { // a guest card: its agent works on the host's project (see share.go)
			link := currentLink()
			if link == nil {
				sendJSON(w, map[string]any{"error": "This card works on a shared project, and this Drawa isn't joined to its host. Join again from Multiplayer."}, http.StatusConflict)
				return
			}
			if link.Host != str(body["host"]) { // its conversation holds that project: it isn't this host's to see
				sendJSON(w, map[string]any{"error": "This card works on another host's project. Join that one again, or start a new session for this one from Multiplayer."}, http.StatusConflict)
				return
			}
			link.MarkCard(cid)
		}
		if truthy(body["offline"]) && live.CardDir(cid) == "" { // it would work in this project instead
			sendJSON(w, map[string]any{"error": "The offline copy this card works in isn't on this machine: open it from Multiplayer (Work you took offline) if it's listed there."}, http.StatusConflict)
			return
		}
		var err error
		if lv, err = live.Start(cid, kindName, sid, str(body["mode"]), model, effort, truthy(body["handover"])); err != nil {
			if errors.Is(err, live.ErrBackendConflict) {
				sendJSON(w, map[string]any{"error": err.Error()}, http.StatusConflict)
				return
			}
			sendJSON(w, map[string]any{"error": startError(kind, err)}, 500)
			return
		}
	} else if r.URL.Path == "/api/close" {
		var err error
		if lv, err = live.TakeForClose(cid, kindName); err != nil {
			sendJSON(w, map[string]any{"error": err.Error()}, http.StatusConflict)
			return
		}
	} else {
		if r.URL.Path == "/api/interrupt" {
			if cancelled, alive := live.CancelStart(cid, kindName); cancelled {
				sendJSON(w, map[string]any{"ok": true, "live": alive}, http.StatusOK)
				return
			}
		}
		live.Mu.Lock()
		lv = live.Registry[cid]
		if lv != nil && kindName != "" && lv.Kind != kindName {
			live.Mu.Unlock()
			sendJSON(w, map[string]any{"error": live.ErrBackendConflict.Error()}, http.StatusConflict)
			return
		}
		live.Mu.Unlock()
	}
	if lv != nil {
		kind, _ = live.Lookup(lv.Kind) // a running card keeps the backend it started with
	}

	var err error // its input broke (the process died): answer 500, and the next send starts a new one
	switch r.URL.Path {
	case "/api/send":
		mode, model := str(body["mode"]), str(body["model"])
		if kind.Modes[mode] && mode != lv.GetMode() {
			lv.ChangeMode(mode)
			lv.SetMode(mode)
		}
		if model != "" && model != lv.GetModel() {
			lv.ChangeModel(model)
			lv.SetModel(model)
		}
		if id != "" && !live.Elsewhere(cid) { // elsewhere, only your own edits would change here: not the turn's to undo
			checkpoint.Start(cid, id) // what the files were before this message: Rewind takes them back to it
		}
		if err = lv.Send(content, id); err != nil && id != "" {
			checkpoint.Cancel(cid, id) // it never reached the agent: the next message's undo mustn't start here
		}

	case "/api/unsend":
		// take back a queued message: {cancelled: false} when the agent has read it already
		id := str(body["uuid"])
		if !config.UUIDRe.MatchString(id) {
			http.Error(w, "", 400)
			return
		}
		cancelled := false
		if lv != nil && lv.Alive() {
			if cancelled, err = lv.Unsend(id); err != nil {
				sendJSON(w, map[string]any{"error": err.Error()}, 502)
				return
			}
		}
		sendJSON(w, map[string]any{"cancelled": cancelled}, 200)
		return

	case "/api/stoptask":
		// stop one background agent by the task id the CLI gave it (task_started); its end comes down the stream
		id := str(body["task_id"])
		if !taskRe.MatchString(id) {
			http.Error(w, "", 400)
			return
		}
		if lv == nil || !lv.Alive() {
			sendJSON(w, map[string]any{"error": "not running"}, 409)
			return
		}
		if can, err := lv.StopTask(id); !can || err != nil {
			msg := "this agent can't stop a task"
			if err != nil {
				msg = err.Error()
			}
			sendJSON(w, map[string]any{"error": msg}, 502)
			return
		}
		sendJSON(w, map[string]any{"ok": true}, 200)
		return

	case "/api/respond":
		if lv == nil || !lv.Alive() { // the process that asked is gone: nothing can take this answer
			sendJSON(w, map[string]any{"error": "not running"}, 409)
			return
		}
		if err = lv.Respond(str(body["request_id"]), answer(body)); err == nil {
			if m := str(body["mode"]); kind.Modes[m] {
				lv.SetMode(m)
				err = lv.ChangeMode(m)
			}
		}

	case "/api/mode":
		m := str(body["mode"])
		if !kind.Modes[m] {
			http.Error(w, "", 400)
			return
		}
		// a card's permission mode changed: switch its running process now (not running: next send starts it so)
		if lv != nil && lv.Alive() && m != lv.GetMode() {
			err = lv.ChangeMode(m) // lv.Mode follows once the agent confirms (classify)
		}

	case "/api/canvas":
		// the page's answer to a canvas tool call (an MCP tool result)
		if lv != nil {
			if result, ok := body["result"].(map[string]any); ok {
				lv.AnswerCanvasCall(str(body["id"]), result)
			}
		}

	case "/api/interrupt":
		if lv != nil && lv.Alive() {
			err = lv.Interrupt()
		}

	case "/api/close":
		uploads.RemoveSession(cid)
		if lv != nil {
			lv.Close() // can take 5s; never held Mu (freed above) so other cards' streams aren't stalled by it
			sendJSON(w, map[string]any{"ok": true, "live": lv.Alive()}, 200)
			return
		}
	}
	if err != nil {
		if errors.Is(err, live.ErrBackendConflict) {
			sendJSON(w, map[string]any{"error": err.Error()}, http.StatusConflict)
			return
		}
		var refused *live.Refused
		if errors.As(err, &refused) {
			sendJSON(w, map[string]any{"error": refused.Error()}, 500)
			return
		}
		http.Error(w, "", 500)
		return
	}
	sendJSON(w, map[string]any{"ok": true, "live": lv != nil && lv.Alive()}, 200)
}

// answer reads /api/respond's body: allow (optionally always) or deny with feedback, plus AskUserQuestion answers.
func answer(body map[string]any) live.Answer {
	a := live.Answer{Allow: truthy(body["allow"]), Always: truthy(body["always"]), Message: str(body["message"])}
	if answers, ok := body["answers"].(map[string]any); ok { // {question text: chosen label(s)}
		a.Answers = make(map[string]string, len(answers))
		for k, v := range answers {
			a.Answers[k] = fmt.Sprint(v)
		}
	}
	return a
}

// startError says why a card's agent didn't start, in words the page can show as is: a missing CLI gets the
// backend's install hint, anything else the error itself (a bad config, a crash on start).
func startError(k live.Kind, err error) string {
	if _, missing := exec.LookPath(k.Bin); missing != nil {
		return fmt.Sprintf("%s isn't installed (no %s on PATH). To use it, %s, then send again.", k.Title, k.Bin, k.Install)
	}
	return fmt.Sprintf("%s didn't start: %v", k.Title, err)
}

var effortRe = regexp.MustCompile(`^[a-z0-9_-]{1,20}$`)

// effortOK: Claude's spawn flag takes a fixed set; other backends' levels are per model (their meta's "efforts"),
// so only the charset is checked here.
func effortOK(kind, effort string) bool {
	if effort == "" {
		return true
	}
	if kind == "" || kind == live.Default {
		return config.Efforts[effort]
	}
	return effortRe.MatchString(effort)
}
