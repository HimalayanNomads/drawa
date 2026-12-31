package share

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

var b64 = base64.StdEncoding.EncodeToString

// frame runs one shared-window frame as a guest would (through Host.Call and the guard) and returns its reply.
func frame(t *testing.T, h *Host, token string, f map[string]any) map[string]any {
	t.Helper()
	text, failed := run(t, h, token, "shared", map[string]any{"frames": []any{f}})
	if failed {
		t.Fatalf("shared call failed: %s", text)
	}
	var out struct{ Replies []map[string]any }
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Replies) != 1 {
		t.Fatalf("bad answer %q: %v", text, err)
	}
	return out.Replies[0]
}

// hostFrame runs a frame as the host's own page.
func hostFrame(h *Host, f map[string]any) map[string]any {
	return h.SharedFrames(hostName, []map[string]any{f})[0]
}

func sharedEvents(h *Host, guestID string) []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Event
	for _, event := range h.guests[guestID].events {
		if event.isShared() {
			out = append(out, event)
		}
	}
	return out
}

const win = "win-0001"

func TestSharedWindowSequencesAndRefusesStaleOrViewOnly(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	sam, samToken := invite(t, h, "Sam", "editor")
	ria, riaToken := invite(t, h, "Ria", "editor")
	_, kimToken := invite(t, h, "Kim", "editor")

	if r := hostFrame(h, map[string]any{"op": "create", "win": win, "title": "Plan", "data": b64([]byte("first"))}); r["error"] != nil || r["n"] != 1 {
		t.Fatalf("create: %v", r)
	}
	for name, right := range map[string]string{"Sam": RightEdit, "Ria": RightView} {
		if r := hostFrame(h, map[string]any{"op": "rights", "win": win, "member": name, "right": right}); r["error"] != nil {
			t.Fatalf("rights %s: %v", name, r)
		}
	}

	// an update on the latest copy is the next one
	if r := frame(t, h, samToken, map[string]any{"op": "update", "win": win, "base": 1.0, "data": b64([]byte("two"))}); r["n"] != 2.0 {
		t.Fatalf("update: %v", r)
	}
	// one made on an older copy is refused, with what it missed
	r := frame(t, h, samToken, map[string]any{"op": "update", "win": win, "base": 1.0, "data": b64([]byte("x"))})
	if r["error"] != "stale" || r["latest"] != 2.0 || len(r["updates"].([]any)) != 1 {
		t.Fatalf("stale: %v", r)
	}
	// a viewer reads but can't write, and a non-member can't even read
	if r := frame(t, h, riaToken, map[string]any{"op": "update", "win": win, "base": 2.0, "data": b64([]byte("x"))}); r["error"] != "view only" {
		t.Fatalf("viewer update: %v", r)
	}
	if r := frame(t, h, riaToken, map[string]any{"op": "fetch", "win": win, "after": 0.0}); len(r["updates"].([]any)) != 2 {
		t.Fatalf("viewer fetch: %v", r)
	}
	if r := frame(t, h, kimToken, map[string]any{"op": "fetch", "win": win, "after": 0.0}); r["error"] != "not a member of that window" {
		t.Fatalf("outsider fetch: %v", r)
	}
	if r := frame(t, h, samToken, map[string]any{"op": "create", "win": "win-0002"}); r["error"] == nil {
		t.Fatalf("a guest created a window: %v", r)
	}

	// Sam's update reached Ria (a member) but not Sam himself, and nothing reached Kim
	got := sharedEvents(h, ria.ID)
	if len(got) != 2 || got[0].Type != "sm" || got[1].Type != "su" || got[1].By != "Sam" || got[1].N != 2 {
		t.Fatalf("Ria's events: %+v", got)
	}
	for _, event := range sharedEvents(h, sam.ID) {
		if event.Type == "su" {
			t.Fatalf("Sam heard his own update: %+v", event)
		}
	}

	// the owner sees who has which right; a member doesn't
	list := hostFrame(h, map[string]any{"op": "list"})["windows"].([]map[string]any)
	if members := list[0]["members"].(map[string]string); members["Sam"] != RightEdit || members["Ria"] != RightView {
		t.Fatalf("host's list: %v", list)
	}
	if list := frame(t, h, samToken, map[string]any{"op": "list"})["windows"].([]any); list[0].(map[string]any)["members"] != nil {
		t.Fatalf("a member saw the rights: %v", list)
	}

	// a kicked guest's calls stop at once
	if err := h.Kick(sam.ID); err != nil {
		t.Fatal(err)
	}
	if text, failed := run(t, h, samToken, "shared", map[string]any{"frames": []any{}}); !failed {
		t.Fatalf("kicked guest still called: %s", text)
	}
}

func TestSharedRightsKeepToRoleAndNames(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	invite(t, h, "Sam", "reader")
	hostFrame(h, map[string]any{"op": "create", "win": win, "title": "Plan"})
	if r := hostFrame(h, map[string]any{"op": "rights", "win": win, "member": "Sam", "right": RightEdit}); !strings.Contains(r["error"].(string), "only view") {
		t.Fatalf("a reader got edit: %v", r)
	}
	if r := hostFrame(h, map[string]any{"op": "rights", "win": win, "member": "Sam", "right": RightView}); r["error"] != nil {
		t.Fatalf("a reader can't view: %v", r)
	}
	// rights go by name, so a second Sam is refused
	if _, _, err := h.Invite("sam", "reader"); err == nil {
		t.Fatal("a second guest called Sam was invited")
	}
	// a bad id or an oversized update is refused
	if r := hostFrame(h, map[string]any{"op": "create", "win": "../x"}); r["error"] == nil {
		t.Fatalf("bad id: %v", r)
	}
	big := b64(make([]byte, maxSharedUpdate+1))
	if r := hostFrame(h, map[string]any{"op": "update", "win": win, "base": 0.0, "data": big}); r["error"] == nil {
		t.Fatalf("oversized update: %v", r)
	}
}
