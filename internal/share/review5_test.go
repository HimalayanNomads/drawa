package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// page answers link's relayed calls as a guest's page would.
func page(t *testing.T, link *Link, answer func(tool string) []Chunk) {
	t.Helper()
	from := link.feed.End()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			lines, next := link.feed.Since(from)
			from = next
			for _, line := range lines {
				var id, tool string
				for _, field := range strings.Split(strings.Trim(line, "{}"), ",") {
					key, value, _ := strings.Cut(field, ":")
					switch key {
					case `"id"`:
						id = strings.Trim(value, `"`)
					case `"tool"`:
						tool = strings.Trim(value, `"`)
					}
				}
				if chunks := answer(tool); strings.Contains(line, `"relay"`) && chunks != nil {
					link.Answer(id, chunks)
				}
			}
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
}

func webrtcLink(t *testing.T) *Link {
	t.Helper()
	link, err := Join(JoinInfo{Project: "p", Role: "editor", Token: strings.Repeat("ab", 32)}, NewFeed(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(link.Leave)
	link.transport = "webrtc"
	return link
}

// Two cards on one host: each hears about its own edits, both about files, and a stopped call swallows nothing.
func TestNoticesReachTheRightCard(t *testing.T) {
	link := webrtcLink(t)
	link.MarkCard("a")
	link.MarkCard("b")
	page(t, link, func(tool string) []Chunk {
		switch tool {
		case "propose_edit":
			return []Chunk{{Text: "proposal p-0a1b for a.txt is pending: the host hasn't decided yet."}, {Done: true}}
		case "run_named_command":
			return nil // still running
		}
		return []Chunk{{Text: "fine"}, {Done: true}}
	})
	link.Call(context.Background(), "b", "propose_edit", nil)
	link.Event(Event{Type: "proposal", Proposal: "p-0a1b", Path: "a.txt", State: StateRejected})
	link.Event(Event{Type: "file_changed", Path: "b.txt", Hash: "00"})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	link.Call(ctx, "b", "run_named_command", nil)
	if text, _ := link.Call(context.Background(), "a", "read_file", nil); strings.Contains(text, "p-0a1b") || !strings.Contains(text, "b.txt changed") {
		t.Errorf("a hears %q", text)
	}
	if text, _ := link.Call(context.Background(), "b", "read_file", nil); !strings.Contains(text, "p-0a1b for a.txt is rejected") || !strings.Contains(text, "b.txt changed") {
		t.Errorf("b hears %q", text)
	}
	if text, _ := link.Call(context.Background(), "b", "read_file", nil); text != "fine" {
		t.Errorf("b hears it twice: %q", text)
	}
	link.MarkCard("c")
	if text, _ := link.Call(context.Background(), "c", "read_file", nil); text != "fine" {
		t.Errorf("a new card hears old news: %q", text)
	}
}

// An answer without its end isn't a whole one.
func TestRelayedAnswerCutOff(t *testing.T) {
	link := webrtcLink(t)
	page(t, link, func(string) []Chunk { return []Chunk{{Text: "half of the file"}} })
	if text, failed := link.Call(context.Background(), "a", "read_file", nil); !failed || !strings.Contains(text, "cut off") {
		t.Errorf("%v %q", failed, text)
	}
}

// The host answers propose_edit within decisionWait, so a dead relay is noticed soon after that.
func TestProposeDoesNotWaitForACommand(t *testing.T) {
	if waitFor("propose_edit") != proposeWait || waitFor("run_named_command") < maxTimeout*time.Second {
		t.Errorf("%v, %v", waitFor("propose_edit"), waitFor("run_named_command"))
	}
}

// Guests who were kicked don't fill up a shared window.
func TestKickedGuestsLeaveTheirWindows(t *testing.T) {
	h := newHost(t, project(t, map[string]string{"a.txt": "a\n"}))
	hostFrame(h, map[string]any{"op": "create", "win": win})
	for i := range maxSharedMembers + 2 {
		name := fmt.Sprintf("Guest %d", i)
		guest, _ := invite(t, h, name, "editor")
		if r := hostFrame(h, map[string]any{"op": "rights", "win": win, "member": name, "right": RightView}); r["error"] != nil {
			t.Fatalf("%s: %v", name, r["error"])
		}
		h.Kick(guest.ID)
	}
}

// A folder of repositories that isn't one itself can be handed off offline.
func TestSnapshotOfAFolderOfRepositories(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"notes.txt": "n\n", "api/a.go": "a\n", "api/local.db": "db\n", "api/.gitignore": "*.db\n", "web/b.ts": "b\n"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
		os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	for _, repo := range []string{"api", "web"} {
		if out, err := exec.Command("git", "-C", filepath.Join(root, repo), "init", "-q").CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	h := newHost(t, root)
	data, err := h.buildSnapshot(DefaultConfig().Roles["editor"], "h-0", HandoffDoc{})
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tr := tar.NewReader(gz); ; {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		names = append(names, header.Name)
	}
	for _, want := range []string{"files/notes.txt", "files/api/a.go", "files/web/b.ts"} {
		if !slices.Contains(names, want) {
			t.Errorf("no %s in %v", want, names)
		}
	}
	if slices.Contains(names, "files/api/local.db") {
		t.Error("an ignored file travels")
	}
}
