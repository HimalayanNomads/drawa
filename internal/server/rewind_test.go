package server

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"drawa/internal/checkpoint"
	"drawa/internal/config"
)

// The rewind route checks its ids, says what an undo would do, then does it once.
func TestRewindRoute(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	git := exec.Command("git", "init", "-q")
	git.Dir = root
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	file := filepath.Join(root, "a.txt")
	os.WriteFile(file, []byte("before\n"), 0o644)
	saved := config.Root
	config.Root = root
	const cid, msg = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	t.Cleanup(func() { config.Root = saved; checkpoint.Forget(cid) })

	checkpoint.Start(cid, msg)
	os.WriteFile(file, []byte("after\n"), 0o644)
	checkpoint.End(cid)

	srv := httptest.NewServer(Handler())
	defer srv.Close()
	for _, bad := range []string{`{"cid":"` + cid + `","uuid":"x"}`, `{"cid":"x","uuid":"` + msg + `"}`} {
		if code, _ := call(t, srv, "POST", "/api/rewind", bad); code != 400 {
			t.Fatalf("bad ids: %d", code)
		}
	}
	ids := `"cid":"` + cid + `","uuid":"` + msg + `"`
	if code, body := call(t, srv, "POST", "/api/rewind", `{`+ids+`}`); code != 200 || !strings.Contains(body, `{"path":"a.txt","change":"modified","stale":false,"ignored":false}`) {
		t.Fatalf("plan: %d %s", code, body)
	}
	if b, _ := os.ReadFile(file); string(b) != "after\n" {
		t.Fatalf("a plan changed the file: %q", b)
	}
	if code, body := call(t, srv, "POST", "/api/rewind", `{`+ids+`,"apply":true}`); code != 200 || !strings.Contains(body, `"restored":["a.txt"]`) {
		t.Fatalf("undo: %d %s", code, body)
	}
	if b, _ := os.ReadFile(file); string(b) != "before\n" {
		t.Fatalf("a.txt = %q", b)
	}
	if code, _ := call(t, srv, "POST", "/api/rewind", `{`+ids+`,"apply":true}`); code != 409 {
		t.Fatalf("second undo: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/rewind", `{"cid":"`+cid+`","uuid":"33333333-3333-3333-3333-333333333333"}`); code != 404 {
		t.Fatalf("unknown message: %d", code)
	}
}
