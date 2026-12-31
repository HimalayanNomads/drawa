package share

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHandoffSendsABriefAndKeepsTheConversationOnTheHost(t *testing.T) {
	root := gitProject(t, map[string]string{"a.txt": "x\n", ".env": "S=1\n"})
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("x\ny\n"), 0o644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("S=2\n"), 0o644)
	h := newHost(t, root)
	sam, samToken := invite(t, h, "Sam", "editor")
	_, kaiToken := invite(t, h, "Kai", "editor")

	brief := "# Task\n\nFix the redirect\n\n## Latest request\n\nKeep existing URLs working."
	transcript := strings.Repeat("### User\n\nKeep existing URLs working.\n\n### Assistant\n\n"+strings.Repeat("Checked the router. ", 400)+"\n\n", 20)
	id, err := h.Handoff(sam.ID, HandoffDoc{Brief: brief, Transcript: transcript})
	if err != nil {
		t.Fatal(err)
	}
	events, _ := h.Events(context.Background(), samToken, 0, 0)
	if last := events[len(events)-1]; last.Type != "takeover" || last.Handoff != id || last.Offline {
		t.Fatalf("unexpected takeover event: %+v", last)
	}
	if _, failed := run(t, h, kaiToken, "handoff_context", map[string]any{"id": id}); !failed {
		t.Fatal("another guest retrieved the brief")
	}
	got, failed := run(t, h, samToken, "handoff_context", map[string]any{"id": id})
	pages := transcriptPages(transcript)
	switch {
	case failed || !strings.HasPrefix(got, brief):
		t.Fatalf("brief: %q", got)
	case !strings.Contains(got, "M a.txt +1 -0") || strings.Contains(got, ".env"):
		t.Fatalf("changed files (a.txt, never .env): %q", got)
	case strings.Contains(got, "Checked the router"), len(got) > 2000:
		t.Fatalf("the conversation went into the brief (%d bytes)", len(got))
	case len(pages) < 4 || !strings.Contains(got, "get_transcript"):
		t.Fatalf("%d pages; footer: %q", len(pages), got)
	}
	// the conversation, page by page, the latest by default; nobody else's
	if _, failed := run(t, h, kaiToken, "get_transcript", map[string]any{}); !failed {
		t.Fatal("another guest read the conversation")
	}
	var whole strings.Builder
	for i := range pages {
		page, failed := run(t, h, samToken, "get_transcript", map[string]any{"page": float64(i + 1)})
		if failed || !strings.HasPrefix(page, "Conversation page ") {
			t.Fatalf("page %d: %q", i+1, page)
		}
		_, body, _ := strings.Cut(page, "\n\n")
		whole.WriteString(body)
		if len(body) > transcriptPage {
			t.Fatalf("page %d is %d bytes", i+1, len(body))
		}
	}
	if whole.String() != strings.TrimSpace(transcript) {
		t.Fatal("the pages don't add up to the conversation")
	}
	if latest, _ := run(t, h, samToken, "get_transcript", map[string]any{}); !strings.HasPrefix(latest, "Conversation page "+strconv.Itoa(len(pages))+" of") {
		t.Fatalf("default page: %.60q", latest)
	}

	// handing back: the brief goes on the feed, the conversation into a file only the host can read
	if _, failed := run(t, h, samToken, "handback_context", map[string]any{"id": id, "brief": "# Progress", "transcript": transcript}); !failed {
		t.Fatal("guest returned context before the host requested it")
	}
	if err := h.Handback(); err != nil {
		t.Fatal(err)
	}
	if _, failed := run(t, h, samToken, "get_transcript", map[string]any{}); !failed {
		t.Fatal("released handoff's conversation was still readable")
	}
	from := h.feed.End()
	if got, failed := run(t, h, samToken, "handback_context", map[string]any{"id": id, "brief": "# Progress", "transcript": "### User\n\nhi\n"}); failed {
		t.Fatal(got)
	}
	lines, _ := h.feed.Since(from)
	saved, _ := os.ReadFile(filepath.Join(root, ".drawa", "handoff", "handback-"+id+".md"))
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], `"transcript":".drawa/handoff/handback-`) || string(saved) != "### User\n\nhi\n" {
		t.Fatalf("handback: %v %q", lines, saved)
	}
	if _, failed := run(t, h, samToken, "read_file", map[string]any{"path": ".drawa/handoff/handback-" + id + ".md"}); !failed {
		t.Fatal("a guest read the returned conversation file")
	}
	if _, failed := run(t, h, samToken, "handback_context", map[string]any{"id": id, "brief": "# Progress"}); !failed {
		t.Fatal("handback was accepted twice")
	}
}

func TestHandoffNeedsAConnectedGuest(t *testing.T) {
	h := newHost(t, gitProject(t, map[string]string{"a.txt": "x\n"}))
	guest, _, _ := h.Invite("Sam", "editor")
	if _, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Goal"}); err == nil {
		t.Fatal("handed off to a guest who never connected")
	}
}

// relayed joins a guest over a test relay (what the two pages do for WebRTC): its calls run on h with the token
// the host's page would hold.
func relayed(t *testing.T, h *Host, name string) (Guest, *Link) {
	t.Helper()
	guest, code, _ := h.Invite(name, "editor")
	feed := NewFeed(nil)
	link, err := Join(JoinInfo{Project: h.Name, Role: "editor", Token: code}, feed)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(link.Leave)
	_, token, err := h.Connected(code, "webrtc")
	if err != nil {
		t.Fatal(err)
	}
	link.UseWebRTC("")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		offset := 0
		for ctx.Err() == nil {
			lines, next := feed.Since(offset)
			offset = next
			for _, line := range lines {
				var relay struct {
					Type, ID, Tool string
					Args           map[string]any
				}
				json.Unmarshal([]byte(line), &relay)
				if relay.Type != "relay" {
					continue
				}
				h.spawn(func() {
					var chunks []Chunk
					h.Call(ctx, token, relay.Tool, relay.Args, func(c Chunk) error {
						chunks = append(chunks, c)
						return nil
					})
					link.Answer(relay.ID, chunks)
				})
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return guest, link
}

// Offline: the guest gets what their role may read (never a denied file, never .git), works on it without the
// host, and sends the changes back as proposals the host reviews.
func TestOfflineHandoffRoundTrip(t *testing.T) {
	root := gitProject(t, map[string]string{"src/a.go": original, "README.md": "# hi\n", ".env": "S=1\n", "secrets/k.txt": "k\n", "old.txt": "bye\n"})
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("uncommitted\n"), 0o644)
	h := newHost(t, root)
	guest, link := relayed(t, h, "Sam")
	saved, dirs := OfflineDir, filepath.Join(t.TempDir(), "handoffs")
	OfflineDir = func() string { return dirs }
	t.Cleanup(func() { OfflineDir = saved })

	id, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task\n\nMake A return 2", Transcript: "### User\n\nMake A return 2\n", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	brief, _ := link.CallRaw(context.Background(), "handoff_context", map[string]any{"id": id})
	if !strings.Contains(brief, ".drawa/handoff/transcript.md") || strings.Contains(brief, "Changed on the host") {
		t.Fatalf("offline brief: %q", brief)
	}
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000b1")
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]bool{"src/a.go": true, "README.md": true, "notes.txt": true, ".env": false, "secrets/k.txt": false, ".drawa/share.json": false} {
		if _, err := os.Stat(filepath.Join(work.Dir, rel)); (err == nil) != want {
			t.Errorf("%s in the snapshot: %v, want %v", rel, err == nil, want)
		}
	}
	if transcript, _ := os.ReadFile(filepath.Join(work.Dir, ".drawa", "handoff", "transcript.md")); string(transcript) != "### User\n\nMake A return 2\n" {
		t.Fatalf("transcript: %q", transcript)
	}
	if OfflineCardDir(work.Card) != work.Dir || OfflineCardDir("other") != "" {
		t.Fatal("the card isn't bound to the snapshot folder")
	}
	if _, err := link.TakeOffline(context.Background(), id, work.Card); err == nil {
		t.Fatal("the same handoff was unpacked twice")
	}

	// the host goes away; the guest's agent edits, adds and deletes, committing some of it
	h.Kick(guest.ID)
	os.WriteFile(filepath.Join(work.Dir, "src", "a.go"), []byte(strings.Replace(original, "return 1", "return 20", 1)), 0o644)
	if _, err := gitIn(work.Dir, "commit", "-qam", "return 2"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(work.Dir, "src", "b.go"), []byte("package a\n"), 0o644)
	os.Remove(filepath.Join(work.Dir, "old.txt"))
	changes, err := work.Changes()
	if err != nil || len(changes) != 3 {
		t.Fatalf("changes: %+v %v", changes, err)
	}
	if status, _ := gitIn(work.Dir, "status", "--porcelain"); !strings.Contains(status, "?? src/b.go") {
		t.Fatalf("listing the changes touched the guest's index: %q", status)
	}

	// back online with a new invite: the changes arrive as proposals, the deletion as a note
	_, link2 := relayed(t, h, "Sam")
	sent, deleted, _, err := link2.ReturnOffline(context.Background(), work)
	if err != nil || len(sent) != 2 || len(deleted) != 1 || deleted[0] != "old.txt" {
		t.Fatalf("return: %v %v %v", sent, deleted, err)
	}
	for _, p := range waitPending(t, h, 2) {
		if _, err := h.Decide(p.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a, _ := os.ReadFile(filepath.Join(root, "src", "a.go"))
		b, _ := os.ReadFile(filepath.Join(root, "src", "b.go"))
		if strings.Contains(string(a), "return 20") && string(b) == "package a\n" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the approved offline changes weren't written on the host")
}

// A host's agent and editor config never lands on the guest's machine, and a file tracked although it's ignored
// survives the trip back.
func TestOfflineCopyDropsAgentConfigAndKeepsIgnoredTrackedFiles(t *testing.T) {
	root := gitProject(t, map[string]string{
		"a.txt": "x\n", ".gitignore": "*.gen\n", ".claude/settings.json": `{"hooks":{}}`, "sub/.Claude/settings.json": "{}",
		".mcp.json": "{}", ".codex/config.toml": "x\n",
	})
	os.WriteFile(filepath.Join(root, "api.gen"), []byte("one\n"), 0o644)
	if _, err := gitIn(root, "add", "-f", "api.gen"); err != nil {
		t.Fatal(err)
	}
	h := newHost(t, root)
	guest, link := relayed(t, h, "Sam")
	saved, dirs := OfflineDir, filepath.Join(t.TempDir(), "handoffs")
	OfflineDir = func() string { return dirs }
	t.Cleanup(func() { OfflineDir = saved })
	id, err := h.Handoff(guest.ID, HandoffDoc{Brief: "# Task", Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	work, err := link.TakeOffline(context.Background(), id, "6f2b8c1e-0000-4000-8000-0000000000b2")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".claude", "sub/.Claude", ".mcp.json", ".codex"} {
		if _, err := os.Stat(filepath.Join(work.Dir, rel)); err == nil {
			t.Errorf("%s was unpacked on the guest's machine", rel)
		}
	}
	if changes, err := work.Changes(); err != nil || len(changes) != 0 {
		t.Fatalf("an untouched copy has changes: %+v %v", changes, err)
	}
	if tracked, _ := gitIn(work.Dir, "ls-files", ".drawa"); tracked != "" {
		t.Errorf("Drawa's own files are in the snapshot commit: %q", tracked)
	}
	os.WriteFile(filepath.Join(work.Dir, "api.gen"), []byte("two\n"), 0o644)
	changes, err := work.Changes()
	if err != nil || len(changes) != 1 || changes[0].Path != "api.gen" || changes[0].BaseHash != HashBytes([]byte("one\n")) {
		t.Fatalf("changes: %+v %v", changes, err)
	}
}
