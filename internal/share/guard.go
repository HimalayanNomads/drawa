package share

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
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
	return matchAny(BuiltinAlwaysAsk, rel, true) || (realRel != "" && matchAny(BuiltinAlwaysAsk, realRel, true))
}

// Denied: rel is on the denylist for this kind of access, whatever the role says.
func (g *Guard) Denied(rel string, write bool) bool {
	return denied(g.config(), rel, write)
}

func denied(cfg *Config, rel string, write bool) bool {
	if rel == "." {
		return false
	}
	if write && strings.EqualFold(path.Base(rel), "HEAD") {
		return true // with a config beside it git takes the folder for a repository, and runs the programs it names
	}
	return matchAny(BuiltinDeny, rel, true) || matchAny(cfg.Deny, rel, true) || (write && matchAny(BuiltinWriteDeny, rel, true))
}

func (g *Guard) allowed(cfg *Config, role Role, rel string, write bool) error {
	if denied(cfg, rel, write) {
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

const auditArg = 200 // characters of each string argument kept (a diff's start says enough)

// Record appends an entry. A log that can't be written is reported on stderr but doesn't stop the call: the
// host would rather see the session keep going than lose a guest's work over a full disk.
func (g *Guard) Record(entry AuditEntry) {
	if g.audit == "" {
		return
	}
	entry.Time = g.now().UTC().Format(time.RFC3339Nano)
	entry.Args = trimArgs(entry.Args)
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
