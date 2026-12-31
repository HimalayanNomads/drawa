package live

import (
	"errors"
	"regexp"
	"sort"

	"drawa/internal/sessions"
)

// Spec is everything a backend needs to start one card's agent.
type Spec struct {
	Cid, Sid, Mode, Model string
	Effort                string // the reasoning effort: Claude's config.Efforts, else one the model lists in its meta "efforts"
	MCPURL                string // the card's canvas MCP endpoint (it carries the card's token): never put it in argv
	// ShareURL: the card works on another person's project through Drawa multiplayer (internal/share): its agent gets
	// that host's tools as the MCP server drawa_host, and is kept off local file tools where its CLI allows. It carries
	// the card's token too, so the same rule applies. "": a normal card.
	ShareURL string
	// Dir: the folder the card's agent works in when it isn't the project's (an offline handoff's copy of a host's
	// project, see internal/share/offline.go). "": the project folder.
	Dir string
}

// CardDir names the folder a card works in when it isn't the project's (nil or "": the project's).
var CardDir func(cid string) string

// ShareCard reports whether a card works on a host's project (multiplayer's guest side sets it; nil: never).
var ShareCard func(cid string) bool

// Elsewhere: the card works on another person's project or a copy of one, not on this one.
func Elsewhere(cid string) bool {
	return (CardDir != nil && CardDir(cid) != "") || (ShareCard != nil && ShareCard(cid))
}

// Answer is the page's reply to an ask (a tool approval or questions), normalized from /api/respond.
type Answer struct {
	Allow, Always bool
	Message       string // why it was declined
	// ponytail: question text -> the chosen labels joined by ", ", as the page sends them; backends that take a
	// list per question split it. Send lists from the page if a label ever contains ", ".
	Answers map[string]string // nil: not a questions answer
}

// Backend runs one card's agent process. It reports through the Sink it was spawned with, in the wire format
// described in wire.go, whatever its own protocol is.
type Backend interface {
	Send(content any, id string) error       // a user message: a string or Claude content blocks; id: its uuid, or ""
	Respond(rid, ask string, a Answer) error // answer the ask it emitted as line `ask` ("{}" if it's gone)
	SetMode(mode string) error               // a Drawa permission mode (a key of its Kind's Modes)
	SetModel(model string) error
	Interrupt() error
	Close() // graceful: waits up to 5s, then kills
	Kill()  // the whole process group, now
}

// Unsender is a Backend that can take back a message it was sent but hasn't read yet (see Kind.Unsend).
type Unsender interface {
	Unsend(id string) (bool, error) // false: already read (or never queued)
}

// Stopper is a Backend that can stop one of its running background tasks (a sub-agent, a shell) by the task id it
// reported (see Kind.Stop). The task's end then arrives in its output like any other.
type Stopper interface {
	StopTask(id string) error
}

// EffortSetter is a Backend that takes the effort per turn (Codex's turn/start, OpenCode's variant): a new effort
// applies from the next send, where without it Start replaces the idle process.
type EffortSetter interface {
	SetEffort(effort string)
}

// Refused is a backend error meaning the agent turned the request down (a mode it won't switch to mid-turn, say)
// while its process is fine: Live passes it on without treating the process as gone.
type Refused struct{ Err error }

func (r *Refused) Error() string { return r.Err.Error() }
func (r *Refused) Unwrap() error { return r.Err }

func refused(err error) bool {
	var r *Refused
	return errors.As(err, &r)
}

// Sink is how a backend reports; *Live implements it.
type Sink interface {
	Emit(line string) // one output line (no newline): Live classifies and buffers it
	Exited(code int)  // the process is gone: the card stops counting as alive
	Ended()           // its output is drained too: the exit line goes out
}

// History reads a backend's saved sessions for the history list and for reopening one.
type History interface {
	List() []sessions.Info
	Load(sid, agent string) ([]map[string]any, bool) // false: not written yet (the page reads the live stream)
}

// Searcher is a History that searches every saved session, beyond the ones its List returns. A History without it
// is searched by filtering its List.
type Searcher interface {
	Search(query string) []sessions.Info
}

// SidOK: sid has the shape of k's session ids.
func (k Kind) SidOK(sid string) bool { return k.Sid != nil && k.Sid.MatchString(sid) }

// Kind is one backend. Adding one is a package that calls Register from its init().
type Kind struct {
	Bin, Label, Install string          // the executable, how preflight names it, where to get it
	Title               string          // what the page calls it ("Claude Code")
	Blurb               string          // one line on what picking it means, for menus
	Resume              string          // the terminal command that opens a session, followed by its id ("claude --resume")
	Modes               map[string]bool // the Drawa permission modes it accepts
	Unsend              bool            // its Backend is an Unsender: queued messages can be deleted or edited
	Stop                bool            // its Backend is a Stopper: running background agents can be stopped
	Sid                 *regexp.Regexp  // what its session ids look like; the page reads it too (/api/agents)
	Spawn               func(Spec, Sink) (Backend, error)
	Meta                func() map[string]any // {models, commands}; Meta() caches it
	History             History               // nil: it has no history list
	// OneShot answers one prompt about text (on stdin) with a fast model and no tools: commit messages, PR
	// descriptions. (true, its reply) or (false, the error). nil: it can't; Write picks another backend.
	OneShot func(prompt, text string) (bool, string)
	// Review is OneShot for text someone else wrote (a multiplayer guest's diff): it must run with no tools at all,
	// no MCP servers and in an empty folder, so text that talks the agent round can change its answer and nothing
	// else. nil: this agent can't promise that (it reads files or runs commands headless), so it doesn't review.
	Review func(prompt, text string) (bool, string)
	// Shared: its cards can work on a host's project: it takes Spec.ShareURL.
	Shared bool
	// OwnDir: its cards can work in Spec.Dir. All of it must happen there, and nothing in that folder may configure
	// the agent (hooks, MCP servers): the files are someone else's.
	OwnDir bool
	Warn   func() string // a note for preflight when its CLI is installed (e.g. an untested version), or ""
	// NoEffort: it can't take a reasoning effort from Drawa; a link saying why, which the page shows beside a disabled
	// effort picker. "": it takes one (or has no levels to offer, and the picker hides).
	NoEffort string
	TextOnly bool // it can't take images: the page won't attach one to its messages
}

var kinds = map[string]Kind{} // written only by init()s, so read without a lock

// Default is the backend a request that names none gets: pages from before backends existed.
const Default = "claude"

func Register(name string, k Kind) { kinds[name] = k }

// Lookup finds a backend by name; "" means Default.
func Lookup(name string) (Kind, bool) {
	if name == "" {
		name = Default
	}
	k, ok := kinds[name]
	return k, ok
}

// Names lists the registered backends in a fixed order.
func Names() []string {
	names := make([]string, 0, len(kinds))
	for n := range kinds {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
