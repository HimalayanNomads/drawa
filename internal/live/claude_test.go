package live

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"drawa/internal/config"
)

func TestClaudeUsageLimitResults(t *testing.T) {
	input := []string{
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":2000000000}}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":2000000000}}`,
		`{"type":"result","subtype":"success","is_error":true}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true}`,
		`{"type":"assistant","error":"rate_limit","parent_tool_use_id":"subagent"}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true}`,
		`{"type":"assistant","error":"rate_limit","parent_tool_use_id":null}`,
		`{"type":"result","subtype":"success","is_error":true}`,
		`{"type":"result","subtype":"success","is_error":true,"api_error_status":429}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}`,
		`{"type":"result","subtype":"success","is_error":false}`,
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	_, err = io.WriteString(w, strings.Join(input, "\n")+"\n")
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	sink := NewForTest("token", "gen")
	sink.done = make(chan struct{})
	sink.Exited(0)
	(&claude{p: &Proc{Out: r}}).pump(sink)
	lines, _ := sink.LinesFrom(0)
	want := []struct {
		limited bool
		resetAt int64
	}{{}, {true, 2000000000}, {}, {}, {}, {}, {}}
	i := 0
	for _, line := range lines {
		var result struct {
			Type       string
			UsageLimit bool  `json:"usage_limit"`
			ResetAt    int64 `json:"resets_at"`
		}
		if err := json.Unmarshal([]byte(line), &result); err != nil {
			t.Fatal(err)
		}
		if result.Type != "result" {
			continue
		}
		if i >= len(want) || result.UsageLimit != want[i].limited || result.ResetAt != want[i].resetAt {
			t.Fatalf("unexpected result %d: %s", i, line)
		}
		i++
	}
	if i != len(want) {
		t.Fatalf("got %d results, want %d", i, len(want))
	}
}

// Unsend writes cancel_async_message for the message's uuid and returns what the CLI's control_response says.
func TestClaudeUnsend(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		r, w := io.Pipe()
		c := &claude{stdin: w}
		go func() {
			line, _ := bufio.NewReader(r).ReadBytes('\n')
			var req struct {
				RequestID string `json:"request_id"`
				Request   map[string]any
			}
			json.Unmarshal(line, &req)
			if req.Request["subtype"] != "cancel_async_message" || req.Request["message_uuid"] != "m1" {
				t.Errorf("wrote %s", line)
			}
			resp, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": req.RequestID, "response": map[string]any{"cancelled": cancelled}}})
			c.answered(string(resp))
		}()
		got, err := c.Unsend("m1")
		if err != nil || got != cancelled {
			t.Errorf("Unsend = %v, %v; want %v", got, err, cancelled)
		}
	}
}

// StopTask writes stop_task for the task's id, and passes on the CLI's refusal.
func TestClaudeStopTask(t *testing.T) {
	for _, refusal := range []string{"", "no such task"} {
		r, w := io.Pipe()
		c := &claude{stdin: w}
		go func() {
			line, _ := bufio.NewReader(r).ReadBytes('\n')
			var req struct {
				RequestID string `json:"request_id"`
				Request   map[string]any
			}
			json.Unmarshal(line, &req)
			if req.Request["subtype"] != "stop_task" || req.Request["task_id"] != "af7652" {
				t.Errorf("wrote %s", line)
			}
			resp := map[string]any{"subtype": "success", "request_id": req.RequestID, "response": map[string]any{}}
			if refusal != "" {
				resp = map[string]any{"subtype": "error", "request_id": req.RequestID, "error": refusal}
			}
			b, _ := json.Marshal(map[string]any{"type": "control_response", "response": resp})
			c.answered(string(b))
		}()
		if err := c.StopTask("af7652"); (err != nil) != (refusal != "") {
			t.Errorf("StopTask with refusal %q: %v", refusal, err)
		}
	}
}

// An untrusted clone's card and one-shot calls start with the user's settings only.
func TestUntrustedArgv(t *testing.T) {
	cloned, trusted := config.Cloned, config.Trusted
	defer func() { config.Cloned, config.Trusted = cloned, trusted }()
	for _, c := range []struct{ cloned, trusted, want bool }{{false, false, false}, {true, true, false}, {true, false, true}} {
		config.Cloned, config.Trusted = c.cloned, c.trusted
		if got := strings.Contains(strings.Join(buildArgv(Spec{}, ""), " "), "--setting-sources user"); got != c.want {
			t.Errorf("cloned=%v trusted=%v: --setting-sources user in argv = %v", c.cloned, c.trusted, got)
		}
	}
}

// Multiplayer's Auto review runs Claude on a guest's diff with no tools and no MCP servers: what the diff talks it
// into can change the verdict and nothing else.
func TestReviewRunsWithoutTools(t *testing.T) {
	argv := strings.Join(reviewArgv, " ")
	for _, want := range []string{"-p", `--tools  --strict-mcp-config`, "--setting-sources user", "--disable-slash-commands", "--no-session-persistence"} {
		if !strings.Contains(argv, want) {
			t.Errorf("review argv lacks %q: %q", want, argv)
		}
	}
	if i := slices.Index(reviewArgv, "--tools"); i < 0 || reviewArgv[i+1] != "" {
		t.Fatalf("--tools isn't given an empty list: %q", reviewArgv)
	}
	if k, _ := Lookup("claude"); k.Review == nil {
		t.Fatal("Claude doesn't offer review")
	}
}

// An offline handoff's folder is another person's: the user's own settings only, even while this project is trusted.
func TestOfflineCardSkipsProjectSettings(t *testing.T) {
	cloned, trusted := config.Cloned, config.Trusted
	defer func() { config.Cloned, config.Trusted = cloned, trusted }()
	config.Cloned, config.Trusted = false, true
	if argv := strings.Join(buildArgv(Spec{Dir: "/x"}, ""), " "); strings.Count(argv, "--setting-sources user") != 1 {
		t.Errorf("offline card's argv: %q", argv)
	}
}
