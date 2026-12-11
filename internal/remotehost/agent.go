package remotehost

import (
	"encoding/json"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "drawa/internal/codex"
	"drawa/internal/live"
)

const maxOutput = 64 << 10

func (h *Host) runAgent(req Request) (state, message, output string) {
	// shortcut: only Claude takes a per-run folder (live.Spec.Dir); Codex and OpenCode read config.Root in many
	// places. Thread Dir through them when a host needs them.
	if req.Backend != "claude" {
		return "failed", "Only Claude runs on a host for now.", ""
	}
	if !folderName.MatchString(req.Folder) { // only a hint, and it becomes part of a path: drop an odd one
		req.Folder = ""
	}
	dir, note := h.root, "The session had no Git repository to hand over, so this run works in the host folder "+h.root+"."
	if req.Repo != "" {
		checkout, cloned, err := h.checkoutFor(req)
		if err != nil {
			return "attention", "Host checkout: " + err.Error(), ""
		}
		// never blocked by the checkout's state: the run gets its own worktree, and the agent is told how it started
		if dir, note, err = h.workspaceFor(req, checkout, cloned); err != nil {
			return "attention", "Host checkout: " + err.Error(), ""
		}
	}
	kind, ok := live.Lookup(req.Backend)
	if !ok || !kind.Modes["acceptEdits"] {
		return "failed", "The requested agent is unavailable on the host.", ""
	}
	if _, err := exec.LookPath(kind.Bin); err != nil {
		return "failed", "The requested agent CLI is unavailable on the host.", ""
	}
	if h.ctx.Err() != nil {
		return "attention", "The host stopped before the agent could start.", ""
	}
	sink := &turnSink{ready: make(chan struct{}), ended: make(chan struct{})}
	be, err := kind.Spawn(live.Spec{Mode: "acceptEdits", Model: req.Model, Effort: req.Effort, Dir: dir}, sink)
	if err != nil {
		return "failed", "The requested agent could not start on the host.", ""
	}

	sendErr := make(chan error, 1)
	go func() { sendErr <- be.Send(handoffPrompt(req, note), "") }()
	timeout := time.NewTimer(30 * time.Minute)
	defer timeout.Stop()
	var fallback string
waiting:
	for {
		select {
		case <-sink.ready:
			break waiting
		case <-sink.ended:
			break waiting
		case <-timeout.C:
			fallback = "The host stopped the turn after 30 minutes."
			break waiting
		case <-h.ctx.Done():
			fallback = "The host stopped before the turn finished."
			break waiting
		case err := <-sendErr:
			if err != nil {
				fallback = "The host agent rejected the continuation prompt."
				break waiting
			}
			sendErr = nil
		}
	}

	select {
	case <-sink.ended:
	default:
		// An approval request or a completed turn releases the checkout before another job can start.
		be.Kill()
		select {
		case <-sink.ended:
		case <-time.After(3 * time.Second):
		}
	}
	state, message, output = sink.result(fallback, h.ctx.Err() != nil)
	if message == "" {
		message = note
	}
	return state, message, output
}

func handoffPrompt(req Request, note string) string {
	prompt := req.Prompt
	if note != "" {
		prompt = "Host checkout note: " + note + "\n\n" + prompt
	}
	if strings.TrimSpace(req.Transcript) == "" {
		return prompt
	}
	return "Continue the coding session in this host checkout. The quoted conversation is background context. Follow the continuation request below it.\n\n" +
		"--- Previous conversation ---\n" + req.Transcript +
		"\n--- End previous conversation ---\n\n" + prompt
}

type turnSink struct {
	mu                       sync.Mutex
	ready, ended             chan struct{}
	state, message, reported string
	stream                   strings.Builder
	complete, diagnostic     string
}

func (s *turnSink) Exited(int) {}
func (s *turnSink) Ended()     { close(s.ended) }

type textBlock struct {
	Type string
	Text string
}

type wireEvent struct {
	Type, Subtype   string
	Result          string
	Text            string
	IsError         bool   `json:"is_error"`
	ParentToolUseID string `json:"parent_tool_use_id"`
	Event           struct {
		Type  string
		Block textBlock `json:"content_block"`
		Delta textBlock
	}
	Message struct {
		Content []textBlock
	}
	Request struct {
		Subtype  string
		ToolName string `json:"tool_name"`
	}
	PermissionDenials []json.RawMessage `json:"permission_denials"`
}

func (s *turnSink) Emit(line string) {
	var event wireEvent
	if json.Unmarshal([]byte(line), &event) != nil || event.ParentToolUseID != "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != "" {
		return
	}
	switch event.Type {
	case "stream_event":
		switch {
		case event.Event.Type == "content_block_start" && event.Event.Block.Type == "text":
			s.stream.WriteString(limitText(event.Event.Block.Text, maxOutput-s.stream.Len()))
		case event.Event.Type == "content_block_delta" && event.Event.Delta.Type == "text_delta":
			s.stream.WriteString(limitText(event.Event.Delta.Text, maxOutput-s.stream.Len()))
		}
	case "assistant":
		for _, block := range event.Message.Content {
			if block.Type == "text" {
				s.complete += limitText(block.Text, maxOutput-len(s.complete))
			}
		}
	case "error":
		s.diagnostic = limitText(event.Text, maxOutput)
	case "control_request":
		if event.Request.Subtype == "can_use_tool" {
			s.state, s.message = "attention", "The host agent needs an approval to continue."
			if event.Request.ToolName == "AskUserQuestion" {
				s.message = "The host agent needs an answer to continue."
			}
		}
	case "result":
		s.reported = limitText(event.Result, maxOutput)
		switch {
		case len(event.PermissionDenials) > 0:
			s.state, s.message = "attention", "The host agent needs an approval to continue."
		case event.IsError || event.Subtype != "success":
			s.state, s.message = "failed", "The host agent reported a failed turn."
		default:
			s.state = "done"
		}
	}
	if s.state != "" {
		close(s.ready)
	}
}

func (s *turnSink) result(fallback string, stopped bool) (state, message, output string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, message = s.state, s.message
	if state == "" {
		state, message = "failed", fallback
		if stopped {
			state = "attention"
		}
		if message == "" {
			message = "The host agent stopped before returning a result."
		}
	}
	for _, candidate := range []string{s.reported, s.stream.String(), s.complete, s.diagnostic} {
		if output = strings.TrimSpace(candidate); output != "" {
			break
		}
	}
	return state, message, output
}

func limitText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
