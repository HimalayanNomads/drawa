package share

import "testing"

// A page whose window or numbers the server doesn't have learns which: it makes the window again, or reads from the start.
func TestSharedWindowsTheServerLost(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "a\n"}))
	invite(t, h, "Sam", "editor")
	ask := func(as string, frame map[string]any) map[string]any {
		return h.SharedFrames(as, []map[string]any{frame})[0]
	}
	for _, op := range []string{"fetch", "update"} {
		if got := ask(hostName, map[string]any{"op": op, "win": "window-1234", "data": "AAAA"}); got["error"] != "no such window" {
			t.Errorf("%s: %v", op, got)
		}
		if got := ask("Sam", map[string]any{"op": op, "win": "window-1234", "data": "AAAA"}); got["error"] != "not a member of that window" {
			t.Errorf("a guest's %s: %v", op, got)
		}
	}
	ask(hostName, map[string]any{"op": "create", "win": "window-1234", "data": "AAAA"})
	if got := ask(hostName, map[string]any{"op": "fetch", "win": "window-1234", "after": 50.0}); got["reset"] != true {
		t.Errorf("%v", got)
	}
}

func TestOnlyOneVerdictApproves(t *testing.T) {
	for _, answer := range []string{`{"verdict":"approve"}} {"verdict":"ask"}`, `{"verdict":"approve"}]`, `{"verdict":"approve"}{}`, `{"verdict":"approve"} no`} {
		if verdict, _ := parseVerdict(answer); verdict != ReviewFailed {
			t.Errorf("%s: %s", answer, verdict)
		}
	}
	if verdict, _ := parseVerdict("```json\n{\"verdict\":\"approve\",\"reason\":\"fine\"}\n```"); verdict != ReviewSafe {
		t.Error(verdict)
	}
}
