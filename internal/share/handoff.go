package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A handoff gives a guest's agent a short brief up front and the whole conversation behind it. The brief (the task,
// the user's own messages, where the work stopped) goes in the agent's first message; the conversation stays on
// the host as a transcript the agent reads in pages with get_transcript when the brief isn't enough, so nothing is
// lost and nothing is paid for until it's needed. The files themselves are never copied in: the brief lists what
// changed, and the agent reads it live with read_file and git_diff.
//
// An offline handoff is for a host who is about to disconnect: the guest also gets a snapshot of the files their
// role may read (no denied file, no git history), works on it on their own machine, and later sends the changes
// back as ordinary proposals, which the host reviews like any other edit.
const (
	maxBriefBytes      = 16 << 10
	maxTranscriptBytes = 1 << 20
	transcriptPage     = 24 << 10

	maxSnapshotFile  = 8 << 20   // bigger files are left out of a snapshot and listed in its manifest
	maxSnapshotBytes = 128 << 20 // uncompressed: past this the offline handoff is refused
	snapshotPart     = 512 << 10 // compressed bytes per handoff_snapshot call (base64 in the answer)
	SnapshotManifest = "manifest.json"
)

// HandoffDoc is what the host's page sends: the brief the guest's agent starts from and the full conversation.
type HandoffDoc struct {
	Brief      string `json:"brief"`
	Transcript string `json:"transcript"`
	Offline    bool   `json:"offline"`
}

type handoffState struct {
	active      string // the guest holding the work
	id          string
	brief       string
	transcript  string
	offline     bool
	snapshotTar []byte // offline: the tar.gz, built at handoff
	taken       bool   // offline: the guest has unpacked it, so the host may go
	returnTo    string // the guest allowed to send one reply after release
}

// returnedState is the conversations guests gave back, until the host has dealt with each: the page may be reloading
// when one arrives, and a guest can send it only once.
type returnedState struct{ returned []map[string]any }

// HandledReturn forgets a returned conversation the host sent to their agent or dismissed.
func (h *Host) HandledReturn(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.returned = slices.DeleteFunc(slices.Clone(h.returned), func(one map[string]any) bool { return one["id"] == id }) // (a State may hold the old list)
	h.changed()
}

// SnapshotInfo is the manifest at the root of an offline snapshot.
type SnapshotInfo struct {
	Handoff string   `json:"handoff"`
	Project string   `json:"project"`
	Head    string   `json:"head,omitempty"`    // the host's commit when the snapshot was taken
	Branch  string   `json:"branch,omitempty"`  // and its branch
	Files   []string `json:"files"`             // every file in the snapshot, under files/
	Skipped []string `json:"skipped,omitempty"` // readable, but left out: too big, a link, one Drawa can’t read, or a repository that isn't copied
	Created int64    `json:"created"`
}

func init() {
	// The page's calls (handoff_context, handback_context, handoff_snapshot, _taken and _decline) use the same authenticated channel as
	// the project tools; the guest's agent can't make them (the guest's server answers them itself). get_transcript
	// is the agent's.
	tools["handoff_context"] = func(_ context.Context, c *call, args map[string]any) error {
		h := c.host
		h.mu.Lock()
		brief, pages, offline := h.brief, len(transcriptPages(h.transcript)), h.offline
		allowed := h.active == c.guest.ID && h.id == str(args, "id")
		h.mu.Unlock()
		if !allowed {
			return errors.New("this handoff is no longer available")
		}
		if !offline {
			brief += c.changedOnHost()
		}
		return c.say(brief + transcriptFooter(pages, offline))
	}
	tools["get_transcript"] = func(_ context.Context, c *call, args map[string]any) error {
		h := c.host
		h.mu.Lock()
		transcript, allowed := h.transcript, h.active == c.guest.ID
		h.mu.Unlock()
		if !allowed {
			return errors.New("no conversation is handed to you right now")
		}
		pages := transcriptPages(transcript)
		if len(pages) == 0 {
			return c.say("The conversation is empty.\n")
		}
		page := num(args, "page", len(pages), len(pages))
		return c.say(fmt.Sprintf("Conversation page %d of %d (page %d is the latest).\n\n%s", page, len(pages), len(pages), pages[page-1]))
	}
	tools["handoff_snapshot"] = func(_ context.Context, c *call, args map[string]any) error {
		h := c.host
		h.mu.Lock()
		snapshot := h.snapshotTar
		allowed := h.active == c.guest.ID && h.id == str(args, "id") && h.offline
		h.mu.Unlock()
		if !allowed {
			return errors.New("this handoff has no snapshot for you")
		}
		parts := (len(snapshot) + snapshotPart - 1) / snapshotPart
		part := num(args, "part", 1, parts)
		end := min(part*snapshotPart, len(snapshot))
		return c.say(fmt.Sprintf("part %d of %d\n%s", part, parts, base64.StdEncoding.EncodeToString(snapshot[(part-1)*snapshotPart:end])))
	}
	// the copy is unpacked on the guest's machine: only now may the host go
	tools["handoff_taken"] = func(_ context.Context, c *call, args map[string]any) error {
		h := c.host
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.active != c.guest.ID || h.id != str(args, "id") || !h.offline {
			return errors.New("this handoff is no longer yours")
		}
		if !h.taken {
			h.taken = true
			h.feed.Push(map[string]any{"type": "snapshot-taken", "id": h.id, "guest": c.guest.Name})
		}
		return c.say("ok")
	}
	tools["handoff_decline"] = func(_ context.Context, c *call, args map[string]any) error {
		h := c.host
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.active == c.guest.ID && h.id == str(args, "id") { // else it was replaced or taken back already
			h.feed.Push(map[string]any{"type": "handoff-declined", "id": h.id, "guest": c.guest.Name})
			h.handoffState = handoffState{}
			h.changed()
		}
		return c.say("ok")
	}
	tools["handback_context"] = func(_ context.Context, c *call, args map[string]any) error {
		doc := HandoffDoc{Brief: str(args, "brief"), Transcript: str(args, "transcript")}
		if doc.Brief == "" { // a guest's Drawa from before briefs sends one Markdown document
			doc.Brief = str(args, "markdown")
		}
		if err := doc.check(); err != nil {
			return err
		}
		h := c.host
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.returnTo != c.guest.ID || h.id != str(args, "id") {
			return errors.New("this handback is no longer accepting context")
		}
		h.returnTo = ""
		event := map[string]any{"type": "handback", "id": h.id, "guest": c.guest.Name, "markdown": doc.Brief}
		if strings.TrimSpace(doc.Transcript) != "" {
			// the host's own agent reads the rest from a file only the host can see (.drawa is denied to guests)
			rel := filepath.ToSlash(filepath.Join(".drawa", "handoff", "handback-"+h.id+".md"))
			abs := filepath.Join(h.guard.Root(), filepath.FromSlash(rel))
			if os.MkdirAll(filepath.Dir(abs), 0o700) == nil && os.WriteFile(abs, []byte(doc.Transcript), 0o600) == nil {
				event["transcript"] = rel
				os.WriteFile(filepath.Join(filepath.Dir(abs), ".gitignore"), []byte("*\n"), 0o600) // private: never in a commit
			}
		}
		h.returned = append(h.returned, maps.Clone(event)) // Push writes to the one it's given
		h.feed.Push(event)
		return nil
	}
	onKick = append(onKick, func(h *Host, guest string) {
		if h.active == guest || h.returnTo == guest {
			h.handoffState = handoffState{}
		}
	})
}

func (doc HandoffDoc) check() error {
	if strings.TrimSpace(doc.Brief) == "" || len(doc.Brief) > maxBriefBytes {
		return errors.New("the handoff brief must be between 1 byte and 16 KiB")
	}
	if len(doc.Transcript) > maxTranscriptBytes {
		return errors.New("the handoff conversation must be at most 1 MiB")
	}
	return nil
}

func transcriptFooter(pages int, offline bool) string {
	switch {
	case pages == 0:
		return ""
	case offline:
		return "\n\n## Full conversation\n\nThe whole earlier conversation is in .drawa/handoff/transcript.md in this folder. Read it only for detail the brief leaves out.\n"
	}
	return fmt.Sprintf("\n\n## Full conversation\n\nThe whole earlier conversation is on the host, in %d page(s): call drawa_host get_transcript with a page number (%d is the latest) only for detail the brief leaves out.\n", pages, pages)
}

// transcriptPages splits the conversation at turn headings into pages of about transcriptPage bytes.
func transcriptPages(transcript string) []string {
	transcript = strings.TrimSpace(transcript)
	if transcript == "" {
		return nil
	}
	var pages []string
	var page strings.Builder
	flush := func() {
		if page.Len() > 0 {
			pages = append(pages, page.String())
			page.Reset()
		}
	}
	for _, section := range splitBefore(transcript, "\n### ") {
		for len(section) > transcriptPage { // one long turn: cut it at a character boundary
			flush()
			cut := transcriptPage
			for cut > 0 && !utf8.RuneStart(section[cut]) {
				cut--
			}
			pages = append(pages, section[:cut])
			section = section[cut:]
		}
		if page.Len()+len(section) > transcriptPage {
			flush()
		}
		page.WriteString(section)
	}
	flush()
	return pages
}

func splitBefore(s, sep string) []string {
	var out []string
	for {
		i := strings.Index(s[min(1, len(s)):], sep)
		if i < 0 {
			return append(out, s)
		}
		i++
		out = append(out, s[:i])
		s = s[i:]
	}
}

// changedOnHost lists the files that differ from the last commit, with line counts, as far as the guest's role may
// see them: references, not contents.
func (c *call) changedOnHost() string {
	h := c.host
	entries, err := h.status()
	if err != nil || len(entries) == 0 {
		return ""
	}
	counts := map[string]string{}
	for _, repo := range h.repos() {
		out, err := h.git(256<<10, "-C", h.at(repo), "diff", "--relative", "--numstat", "HEAD")
		if err != nil {
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			if fields := strings.SplitN(line, "\t", 3); len(fields) == 3 {
				counts[path.Join(repo, fields[2])] = "+" + fields[0] + " -" + fields[1]
			}
		}
	}
	var b strings.Builder
	shown := 0
	for _, entry := range entries {
		if !h.guard.Readable(c.role, entry.path) {
			continue
		}
		if shown == 100 {
			b.WriteString("- …and more: call git_status\n")
			break
		}
		detail := counts[entry.path]
		if strings.TrimSpace(entry.code) == "??" {
			detail = "new"
		}
		fmt.Fprintf(&b, "- %s %s %s\n", strings.TrimSpace(entry.code), entry.path, detail)
		shown++
	}
	if shown == 0 {
		return ""
	}
	return "\n\n## Changed on the host (uncommitted)\n\n" + b.String() + "\nRead them with read_file or git_diff before you continue; they may hold partial work.\n"
}

// Handoff gives the work to a connected guest. Only a small event goes out at once; the guest's page then fetches
// the brief (and, offline, the snapshot) over the usual authenticated calls.
func (h *Host) Handoff(guestID string, doc HandoffDoc) (string, error) {
	if err := doc.check(); err != nil {
		return "", err
	}
	h.mu.Lock()
	guest := h.guests[guestID]
	if guest == nil || guest.Transport == "" {
		h.mu.Unlock()
		return "", errors.New("that guest isn't connected")
	}
	role, ok := h.guard.config().role(guest.Role)
	h.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("the role %q is no longer in %s", guest.Role, ConfigFile)
	}
	id := randomHex(16)
	var snapshot []byte
	if doc.Offline {
		var err error
		if snapshot, err = h.buildSnapshot(role, id, doc); err != nil {
			return "", err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.guests[guestID] != guest {
		return "", errors.New("that guest isn't connected")
	}
	previous := h.guests[h.active]
	if previous == nil { // or asked for its progress, which has nowhere to go now
		previous = h.guests[h.returnTo]
	}
	if previous != nil {
		h.pushLocked(previous, Event{Type: "release", Reason: "This handoff was replaced."})
	}
	h.handoffState = handoffState{active: guestID, id: id, brief: doc.Brief, transcript: doc.Transcript, offline: doc.Offline, snapshotTar: snapshot}
	h.pushLocked(guest, Event{Type: "takeover", Handoff: id, Offline: doc.Offline})
	h.changed()
	result := "ok"
	if doc.Offline {
		result = fmt.Sprintf("offline, snapshot of %d bytes", len(snapshot))
	}
	h.guard.Record(AuditEntry{Guest: guestID, Name: guest.Name, Tool: "handoff", Result: result})
	return id, nil
}

func (h *Host) Handback() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	guest := h.guests[h.active]
	if guest == nil {
		return errors.New("no guest holds the work")
	}
	h.returnTo = h.active // until they answer, or the work goes to someone else
	h.active, h.brief, h.transcript, h.snapshotTar = "", "", "", nil
	h.pushLocked(guest, Event{Type: "release", Handoff: h.id, Reason: takingBack})
	h.changed()
	return nil
}

const maxRepoDepth = 5

const takingBack = "The host is taking the work back."

// snapshotFiles lists the files under dir (relative to the root, "" for all of it) that git doesn't ignore, those of the repositories
// and submodules inside it too, and the repositories it leaves out: ignored ones, linked worktrees (the same project
// again) and any git can't list.
func (h *Host) snapshotFiles(dir string, depth int) (files, left []string, err error) {
	at := filepath.Join(h.guard.Root(), filepath.FromSlash(dir))
	out, err := h.git(16<<20, "-C", at, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, nil, err
	}
	for _, name := range strings.Split(out, "\x00") {
		if name == "" {
			continue
		}
		rel := path.Join(dir, name)
		fi, err := os.Lstat(filepath.Join(h.guard.Root(), filepath.FromSlash(rel)))
		if err != nil || !fi.IsDir() {
			files = append(files, rel)
			continue
		}
		if !ownRepo(filepath.Join(at, filepath.FromSlash(name))) || depth == maxRepoDepth {
			left = append(left, rel)
			continue
		}
		inner, innerLeft, err := h.snapshotFiles(rel, depth+1)
		if err != nil {
			left = append(left, rel)
			continue
		}
		files, left = append(files, inner...), append(left, innerLeft...)
	}
	ignored, err := h.git(16<<20, "-C", at, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, nil, err
	}
	for _, name := range strings.Split(ignored, "\x00") {
		if strings.HasSuffix(name, "/") && ownRepo(filepath.Join(at, filepath.FromSlash(name))) {
			left = append(left, path.Join(dir, name))
		}
	}
	return files, left, nil
}

// ownRepo says dir is a repository or submodule checked out there, not a linked worktree of one.
func ownRepo(dir string) bool {
	fi, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil || fi.IsDir() {
		return err == nil
	}
	pointer, _ := os.ReadFile(filepath.Join(dir, ".git"))
	gitDir := strings.TrimSpace(strings.TrimPrefix(string(pointer), "gitdir:"))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	// not by the path: a submodule of a linked worktree has its git folder under .git/worktrees/ too
	_, err = os.Stat(filepath.Join(gitDir, "commondir"))
	return err != nil
}

// buildSnapshot packs what the guest's role may read: tracked and untracked files git doesn't ignore, never a denied
// one, never a symlink, each opened the same guarded way read_file opens it. No .git: no history travels.
func (h *Host) buildSnapshot(role Role, id string, doc HandoffDoc) ([]byte, error) {
	var files, left []string
	repos := h.repos()
	if len(repos) > 0 && repos[0] == "" {
		repos = repos[:1] // snapshotFiles finds the ones inside it
	} else {
		files = h.looseFiles(repos)
	}
	for _, repo := range repos {
		inner, innerLeft, err := h.snapshotFiles(repo, strings.Count(repo, "/"))
		if err != nil {
			return nil, err
		}
		files, left = append(files, inner...), append(left, innerLeft...)
	}
	info := SnapshotInfo{Handoff: id, Project: h.Name, Created: time.Now().Unix()}
	for _, dir := range left {
		if h.guard.Readable(role, dir+"/x") {
			info.Skipped = append(info.Skipped, dir+"/")
		}
	}
	if head, err := h.git(4<<10, "rev-parse", "HEAD"); err == nil {
		info.Head = strings.TrimSpace(head)
	}
	if branch, err := h.git(4<<10, "branch", "--show-current"); err == nil {
		info.Branch = strings.TrimSpace(branch)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, data []byte, mode int64) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: time.Now(), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	total, seen := 0, map[string]bool{}
	for _, rel := range files {
		if seen[rel] || !h.guard.Readable(role, rel) {
			continue
		}
		seen[rel] = true
		abs := filepath.Join(h.guard.Root(), filepath.FromSlash(rel))
		mode := int64(0o644)
		if fi, err := os.Lstat(abs); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			info.Skipped = append(info.Skipped, rel)
			continue
		} else if err != nil || !fi.Mode().IsRegular() {
			continue // deleted in the working tree, or not a file
		} else if fi.Size() > maxSnapshotFile {
			info.Skipped = append(info.Skipped, rel)
			continue
		} else if fi.Mode()&0o100 != 0 { // ./gradlew and the like
			mode = 0o755
		}
		f, err := h.openGuarded(role, rel, abs)
		if err != nil {
			info.Skipped = append(info.Skipped, rel)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, maxSnapshotFile+1))
		f.Close()
		if err != nil || len(data) > maxSnapshotFile {
			info.Skipped = append(info.Skipped, rel)
			continue
		}
		if total += len(data); total > maxSnapshotBytes {
			return nil, fmt.Errorf("the files this guest may read are over %d MB: hand off online instead", maxSnapshotBytes>>20)
		}
		if err := add("files/"+rel, data, mode); err != nil {
			return nil, err
		}
		info.Files = append(info.Files, rel)
	}
	manifest, _ := json.MarshalIndent(info, "", "  ")
	for _, file := range []struct {
		name string
		data []byte
	}{{SnapshotManifest, manifest}, {"brief.md", []byte(doc.Brief)}, {"transcript.md", []byte(doc.Transcript)}} {
		if err := add(file.name, file.data, 0o644); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParseSnapshotPart reads one handoff_snapshot answer: its part number, the part count and the bytes.
func ParseSnapshotPart(answer string) (part, parts int, data []byte, err error) {
	head, body, ok := strings.Cut(answer, "\n")
	fields := strings.Fields(head)
	if !ok || len(fields) != 4 || fields[0] != "part" || fields[2] != "of" {
		return 0, 0, nil, errors.New("the host's snapshot answer isn't one")
	}
	part, err1 := strconv.Atoi(fields[1])
	parts, err2 := strconv.Atoi(fields[3])
	data, err3 := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err1 != nil || err2 != nil || err3 != nil || part < 1 || part > parts {
		return 0, 0, nil, errors.New("the host's snapshot answer is damaged")
	}
	return part, parts, data, nil
}

// cleanItem keeps connection notices on one printable line.
func cleanItem(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, s)
	return limitText(strings.TrimSpace(strings.ReplaceAll(s, "```", "'''")), 300)
}
