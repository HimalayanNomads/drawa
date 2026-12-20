package live

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	launchedRe = regexp.MustCompile(`(?:Async agent launched[^"]*?agentId|Workflow launched in background\. Task ID): ([\w-]+)`)
	taskIDRe   = regexp.MustCompile(`<task-id>([\w-]+)</task-id>`)
)

// trackTasks keeps the set of background agents still running: added when an Agent call answers "Async agent
// launched" (its id), a Workflow call "Workflow launched in background" (its task id) or a SendMessage call that
// resumed one ("resumedAgentId"), removed by a task notification naming that id (a live task_notification line, or the
// <task-notification> message, which may list several). ponytail: a notification the CLI never sends keeps the
// card from counting as idle until ReapCap; tracking the CLI's own task list would need a protocol for it.
func (l *Live) trackTasks(line string) {
	id := resumedID(line)
	if m := launchedRe.FindStringSubmatch(line); m != nil {
		id = m[1]
	}
	if id != "" {
		l.mu.Lock()
		if l.tasks == nil {
			l.tasks = map[string]bool{}
		}
		l.tasks[id] = true
		l.mu.Unlock()
		return
	}
	var ids []string
	if strings.Contains(line, `"subtype":"task_notification"`) {
		var d struct {
			TaskID string `json:"task_id"`
		}
		if json.Unmarshal([]byte(line), &d) == nil && d.TaskID != "" {
			ids = append(ids, d.TaskID)
		}
	}
	if strings.Contains(line, "<task-notification>") {
		for _, m := range taskIDRe.FindAllStringSubmatch(line, -1) {
			ids = append(ids, m[1])
		}
	}
	if len(ids) == 0 {
		return
	}
	l.mu.Lock()
	for _, id := range ids {
		delete(l.tasks, id)
	}
	l.mu.Unlock()
}

// working reports whether the card is doing something a close would cut off: a turn, an open approval, or a
// background agent. Called with l.mu held.
func (l *Live) working() bool { return l.busy || len(l.asks) > 0 || len(l.tasks) > 0 }

// resumedID is the agent a SendMessage call woke up: "resumedAgentId" in a user line's tool_use_result, or in a
// tool_result whose whole content is that JSON reply. Parsed rather than matched, so a file or a message that only
// mentions the key (a Read of this file) adds no phantom task.
func resumedID(line string) string {
	if !strings.Contains(line, "resumedAgentId") {
		return ""
	}
	var d struct {
		Type    string          `json:"type"`
		Result  json.RawMessage `json:"tool_use_result"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(line), &d) != nil || d.Type != "user" {
		return ""
	}
	var reply struct {
		ID string `json:"resumedAgentId"`
	}
	if len(d.Result) > 0 && json.Unmarshal(d.Result, &reply) == nil && reply.ID != "" {
		return reply.ID
	}
	var blocks []struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(d.Message.Content, &blocks) != nil {
		return ""
	}
	for _, b := range blocks {
		var text string
		if b.Type == "tool_result" && json.Unmarshal(b.Content, &text) == nil && json.Unmarshal([]byte(text), &reply) == nil && reply.ID != "" {
			return reply.ID
		}
	}
	return ""
}
