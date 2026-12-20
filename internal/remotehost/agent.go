package remotehost

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "drawa/internal/codex"
	"drawa/internal/config"
	"drawa/internal/live"
)

const maxOutput = 64 << 10

func (h *Host) runAgent(req Request) (state, message, output string) {
	repo, commit, err := ReadCheckout(h.root)
	switch {
	case err != nil:
		return "attention", "Host checkout: " + err.Error(), ""
	case repo != req.Repo:
		return "attention", "The host checkout has a different Git origin.", ""
	case commit != req.Commit:
		return "attention", "The host checkout is on a different commit.", ""
	}
	root, err := filepath.EvalSymlinks(config.Root)
	if err != nil || root != h.root {
		return "failed", "The host agent working directory differs from the configured checkout.", ""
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
	be, err := kind.Spawn(live.Spec{Mode: "acceptEdits", Model: req.Model, Effort: req.Effort}, sink)
	if err != nil {
		return "failed", "The requested agent could not start on the host.", ""
	}

	sendErr := make(chan error, 1)
	go func() { sendErr <- be.Send(handoffPrompt(req), "") }()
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
	return sink.result(fallback, h.ctx.Err() != nil)
}

func handoffPrompt(req Request) string {
	if strings.TrimSpace(req.Transcript) == "" {
		return req.Prompt
	}
	return "Continue the coding session in this host checkout. The quoted conversation is background context. Follow the continuation request below it.\n\n" +
		"--- Previous conversation ---\n" + req.Transcript +
		"\n--- End previous conversation ---\n\n" + req.Prompt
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
