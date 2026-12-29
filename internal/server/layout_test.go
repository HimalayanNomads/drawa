package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// The saved canvas round-trips through /api/layout, and a save from a page holding an older copy is refused.
func TestLayoutRoutes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(Handler())
	defer srv.Close()
	var got struct {
		Layout *string `json:"layout"`
		Rev    string  `json:"rev"`
	}
	read := func() {
		t.Helper()
		code, body := call(t, srv, "GET", "/api/layout", "")
		if code != 200 || json.Unmarshal([]byte(body), &got) != nil {
			t.Fatalf("GET /api/layout: %d %s", code, body)
		}
	}
	read()
	if got.Layout != nil || got.Rev != "" {
		t.Fatalf("nothing saved yet: %+v", got)
	}
	save := func(layout, rev string) (int, string) {
		b, _ := json.Marshal(map[string]string{"layout": layout, "rev": rev})
		return call(t, srv, "POST", "/api/layout", string(b))
	}
	if code, body := save(`{"view":{"k":1}}`, ""); code != 200 {
		t.Fatalf("first save: %d %s", code, body)
	}
	read()
	if got.Layout == nil || *got.Layout != `{"view":{"k":1}}` || got.Rev == "" {
		t.Fatalf("read back: %+v", got)
	}
	first := got.Rev
	if code, body := save(`{"view":{"k":2}}`, first); code != 200 {
		t.Fatalf("second save: %d %s", code, body)
	}
	if code, _ := save(`{"view":{"k":3}}`, first); code != 409 {
		t.Fatalf("stale save: %d, want 409", code)
	}
	if code, _ := save(`not json`, ""); code != 400 {
		t.Fatalf("bad layout: %d, want 400", code)
	}
}
