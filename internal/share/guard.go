package share

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// The guard's refusals. Tool results say them to the guest's agent; the audit log records them.
var (
	ErrOutside     = errors.New("that path is outside the shared project")
	ErrDenied      = errors.New("that path is on the host's denylist")
	ErrNotAllowed  = errors.New("your role doesn't cover that path")
	ErrRateLimited = errors.New("too many calls: wait a little and try again")
	ErrStale       = errors.New("the file changed since you read it: read it again and redo the edit")
)

// Guard is the one check every guest tool call goes through: paths are normalized and resolved (no ../, no
// symlink out of the root), checked against the denylist and the guest's role, the guest is rate-limited, and
// the call is appended to the audit log. Enforced here in code, never asked of an agent in a prompt.
type Guard struct {
	root  string // resolved, absolute
	audit string // the audit log's path ("": none)
	now   func() time.Time

	mu      sync.Mutex
	cfg     *Config
	buckets map[string]*bucket

	links links
}

func NewGuard(root string, cfg *Config, audit string) (*Guard, error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return nil, err
	}
	// a Mac's disk ignores case and EvalSymlinks keeps the one that was typed; openGuarded compares with the disk's
	if f, err := os.Open(resolved); err == nil {
		if real, err := openedPath(f); err == nil && filepath.IsAbs(real) {
			resolved = real
		}
		f.Close()
	}
	return &Guard{root: resolved, audit: audit, now: time.Now, cfg: cfg, buckets: map[string]*bucket{}}, nil
}

func (g *Guard) Root() string { return g.root }

func (g *Guard) config() *Config {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// SetConfig swaps in rules the host just edited; calls already past the check keep the old ones.
func (g *Guard) SetConfig(cfg *Config) {
	g.mu.Lock()
	g.cfg = cfg
	g.mu.Unlock()
}

// Clean turns a guest's path into a slash-separated path relative to the root, refusing absolute paths and any
// that climb out lexically. "" and "." are the root itself.
func Clean(p string) (string, error) {
	if strings.ContainsRune(p, 0) || !utf8.ValidString(p) {
		return "", ErrOutside
	}
	// a line break in a name would add lines of the guest's own to the diff the host approves, and a mark that turns the
	// text's direction shows another name
	if strings.ContainsFunc(p, func(r rune) bool {
		return unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp, unicode.Bidi_Control)
	}) {
		return "", errors.New("paths with line breaks or other control characters aren't shared")
	}
	p = strings.ReplaceAll(p, "\\", "/") // a Windows guest's separators; a backslash in a Unix name can't escape anyway
	if path.IsAbs(p) || filepath.IsAbs(p) || (len(p) > 1 && p[1] == ':') {
		return "", ErrOutside
	}
	clean := path.Clean("/" + p) // anchored, so ".." can't go above it...
	if strings.Contains("/"+p+"/", "/../") {
		return "", ErrOutside // ...but a path that tries is refused outright rather than quietly re-rooted
	}
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" {
		clean = "."
	}
	return clean, nil
}

// resolve follows symlinks in p even when its leaf doesn't exist yet (the deepest existing ancestor is resolved
// and the rest re-appended), as config.resolve does for the page's own paths.
func resolve(p string) (string, error) {
	tail := ""
	for {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, tail), nil
		}
		if _, err := os.Lstat(p); err == nil { // exists but won't resolve: dangling or looping
			return "", ErrOutside
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, tail), nil
		}
		tail = filepath.Join(filepath.Base(p), tail)
		p = parent
	}
}

// relInside is abs relative to the root, slash-separated, or ErrOutside.
func (g *Guard) relInside(abs string) (string, error) {
	rel, err := filepath.Rel(g.root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", ErrOutside
	}
	return filepath.ToSlash(rel), nil
}

// Path checks that a guest with role may read (or, with write, change) p, and returns its absolute path and its
// clean relative one. Both the path as named and the file it resolves to must pass: a link inside the project
// pointing at .env is denied like .env.
func (g *Guard) Path(role Role, p string, write bool) (abs, rel string, err error) {
	abs, rel, _, err = g.Paths(role, p, write)
	return abs, rel, err
}

// Paths is Path, also returning realRel: where p leads once links are followed, relative to the root. A check that
// asks what a path is (an agent's instructions, a CI file) must ask it of both names: "notes.md" can be CLAUDE.md.
func (g *Guard) Paths(role Role, p string, write bool) (abs, rel, realRel string, err error) {
	rel, err = Clean(p)
	if err != nil {
		return "", "", "", err
	}
	real, err := resolve(filepath.Join(g.root, filepath.FromSlash(rel)))
	if err != nil {
		return "", "", "", err
	}
	realRel, err = g.relInside(real)
	if err != nil {
		return "", "", "", err
	}
	cfg := g.config()
	for _, candidate := range []string{rel, realRel} {
		if err := g.allowed(cfg, role, candidate, write); err != nil {
			return "", "", "", err
		}
	}
	return real, rel, realRel, nil
}

// alwaysAsk: an edit to rel (or to realRel, where it leads) waits for the host whatever the guest's mode.
func alwaysAsk(rel, realRel string) bool {
	return asksFirst(rel) || (realRel != "" && asksFirst(realRel))
}

// asksFirst: the file rel is one of BuiltinAlwaysAsk. A name there is a file's own, not that of a folder it's in, or
// Bazel's BUILD would cover all of build/.
func asksFirst(rel string) bool {
	for _, pattern := range BuiltinAlwaysAsk {
		if Match(pattern, rel, true) && (strings.HasSuffix(pattern, "/") || Match(pattern, path.Base(rel), true)) {
			return true
		}
	}
	return false
}

// Denied: rel is on the denylist for this kind of access, whatever the role says.
func (g *Guard) Denied(rel string, write bool) bool {
	return g.deny(g.config(), rel, write)
}

// deny is denied, also covering what a denied link of the host's leads to: with .env -> config/local.conf, both names
// are the secret.
func (g *Guard) deny(cfg *Config, rel string, write bool) bool {
	if denied(cfg, rel, write) {
		return true
	}
	led := g.led(cfg)
	return inAny(led.read, rel) || (write && inAny(led.write, rel))
}

// steers: an edit to rel (which leads to realRel) changes what agents are told, or what CI or the build runs, by its
// name or because a link with such a name leads there. It waits for the host whatever the guest's mode.
func (g *Guard) steers(rel, realRel string) bool {
	return alwaysAsk(rel, realRel) || inAny(g.led(g.config()).ask, realRel)
}

// asks is steers for an edit a guest proposes, where any name with a dot in front waits too: those configure tools, and
// no list has them all. (A named command's outputs may have one, .next say: bringBack asks steers.)
func (g *Guard) asks(rel, realRel string) bool {
	return strings.Contains("/"+rel, "/.") || strings.Contains("/"+realRel, "/.") || g.steers(rel, realRel)
}

// links are where the project's own denied and protected links lead inside it: paths relative to the root.
type links struct {
	mu               sync.Mutex
	cfg              *Config
	until            time.Time
	read, write, ask []string
}

const linksFor = 3 * time.Second // looking for them walks the project, and one search asks for every file

func (g *Guard) led(cfg *Config) *links {
	g.links.mu.Lock()
	defer g.links.mu.Unlock()
	if g.links.cfg == cfg && time.Now().Before(g.links.until) {
		return &links{read: g.links.read, write: g.links.write, ask: g.links.ask}
	}
	began := time.Now()
	found := findLinks(g.root, cfg)
	g.links.cfg, g.links.read, g.links.write, g.links.ask = cfg, found.read, found.write, found.ask
	g.links.until = time.Now().Add(max(linksFor, 10*time.Since(began))) // a huge project isn't walked all the time
	return found
}

func findLinks(root string, cfg *Config) *links {
	found := &links{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		read, write, ask := denied(cfg, rel, false), denied(cfg, rel, true), alwaysAsk(rel, "")
		if info, err := os.Stat(p); ask && err == nil && info.IsDir() {
			ask = asksFirst(rel + "/-") // a folder's name
		}
		if !read && !write && !ask {
			return nil
		}
		target, ok := linkTarget(root, p)
		if !ok || inAny([]string{target}, rel) { // a link up to a folder it's in would cover the whole project
			return nil
		}
		switch {
		case read:
			found.read = append(found.read, target)
		case write:
			found.write = append(found.write, target)
		default:
			found.ask = append(found.ask, target)
		}
		return nil
	})
	return found
}

// linkTarget is where the link at p leads, relative to root, if that's inside it.
func linkTarget(root, p string) (inner string, ok bool) {
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(real, target)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// inAny: rel is one of paths or in one of them, on a disk that may ignore case.
func inAny(paths []string, rel string) bool {
	if len(paths) == 0 {
		return false
	}
	rel = foldName(rel) + "/"
	return slices.ContainsFunc(paths, func(p string) bool { return strings.HasPrefix(rel, foldName(p)+"/") })
}

func denied(cfg *Config, rel string, write bool) bool {
	if rel == "." {
		return false
	}
	if write && foldName(path.Base(rel)) == "head" {
		return true // with a config beside it git takes the folder for a repository, and runs the programs it names
	}
	return matchAny(BuiltinDeny, rel, true) || matchAny(cfg.Deny, rel, true) || (write && matchAny(BuiltinWriteDeny, rel, true))
}

func (g *Guard) allowed(cfg *Config, role Role, rel string, write bool) error {
	if g.deny(cfg, rel, write) {
		return ErrDenied
	}
	if rel == "." { // the root folder itself: listing it needs some read access, never a write
		if write || len(role.Read) == 0 {
			return ErrNotAllowed
		}
		return nil
	}
	patterns := role.Read
	if write {
		patterns = role.Write
	}
	if !matchAny(patterns, rel, false) {
		return ErrNotAllowed
	}
	return nil
}

// Readable: a listing or search may show rel to this role (no error worth reporting per entry).
func (g *Guard) Readable(role Role, rel string) bool {
	cfg := g.config()
	return g.allowed(cfg, role, rel, false) == nil
}

/* ---------- rate limiting: a token bucket per guest ---------- */

type bucket struct {
	tokens float64
	at     time.Time
	said   time.Time // a refusal was last put in the audit log
}

// Allow takes one call from the guest's bucket: perMinute calls a minute, in bursts of up to perMinute.
func (g *Guard) Allow(guest string, perMinute int) bool {
	if perMinute <= 0 {
		perMinute = DefaultPerMinute
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	b := g.buckets[guest]
	if b == nil {
		b = &bucket{tokens: float64(perMinute), at: now}
		g.buckets[guest] = b
	}
	b.tokens = min(float64(perMinute), b.tokens+now.Sub(b.at).Minutes()*float64(perMinute))
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// sayRefusal: a call refused by the rate limit goes in the audit log, but once a minute: a guest can send them without
// end, and the log is on the host's disk.
func (g *Guard) sayRefusal(guest string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.buckets[guest]
	if b == nil || g.now().Sub(b.said) < time.Minute {
		return false
	}
	b.said = g.now()
	return true
}

// Forget drops a guest's bucket (kicked, or left).
func (g *Guard) Forget(guest string) {
	g.mu.Lock()
	delete(g.buckets, guest)
	g.mu.Unlock()
}

/* ---------- the audit log ---------- */

// AuditEntry is one line of the audit log (JSON Lines, appended, never rewritten).
type AuditEntry struct {
	Time   string         `json:"time"`
	Guest  string         `json:"guest"`
	Name   string         `json:"name,omitempty"`
	Tool   string         `json:"tool"`
	Args   map[string]any `json:"args,omitempty"`
	Bytes  int            `json:"bytes"`
	Result string         `json:"result"` // "ok", or the refusal or error
}

const (
	auditArg  = 200 // characters of each string argument kept (a diff's start says enough)
	auditArgs = 20  // arguments kept: no tool has as many, but a guest can send any
)

// Record appends an entry. A log that can't be written is reported on stderr but doesn't stop the call: the
// host would rather see the session keep going than lose a guest's work over a full disk.
func (g *Guard) Record(entry AuditEntry) {
	if g.audit == "" {
		return
	}
	entry.Time = g.now().UTC().Format(time.RFC3339Nano)
	entry.Args = trimArgs(entry.Args)
	entry.Tool, entry.Result = limitText(entry.Tool, auditArg), limitText(entry.Result, 5*auditArg)
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(g.audit), 0o700); err == nil {
		var f *os.File
		if f, err = os.OpenFile(g.audit, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, err = f.Write(append(line, '\n'))
			f.Close()
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Drawa share: audit log: %v\n", err)
	}
}

func trimArgs(args map[string]any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any, len(args))
	for key, value := range args {
		if len(out) == auditArgs {
			out["…"] = strconv.Itoa(len(args)-auditArgs) + " more"
			break
		}
		key = limitText(key, auditArg)
		switch v := value.(type) {
		case string:
			if len(v) > auditArg {
				v = limitText(v, auditArg) + "… (" + strconv.Itoa(len(v)) + " bytes)"
			}
			out[key] = v
		case bool, float64, int, nil:
			out[key] = v
		default:
			raw, _ := json.Marshal(v)
			out[key] = limitText(string(raw), auditArg)
		}
	}
	return out
}

// limitText cuts s to at most limit bytes on a character boundary.
func limitText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
