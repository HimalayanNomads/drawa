package share

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"drawa/internal/tailnet"
)

// Link is a guest's connection to one host: the guest's own Drawa holds it, gives the guest's agents the host's
// tools (server/share.go serves them over MCP as drawa_host) and carries each call to the host, over the tailnet
// straight from here, or over WebRTC through this Drawa's page and the host's.
type Link struct {
	Project string // the host's project name, from the invite
	Role    string
	Host    string // which host this is (Host.ID)
	token   string
	tailnet string // the host's tailnet address from the invite ("": none offered)
	feed    *Feed
	http    *http.Client
	ctx     context.Context
	cancel  context.CancelFunc

	mu         sync.Mutex
	transport  string // "", "webrtc", "tailnet"
	autoAccept bool
	failures   []string // why each transport failed, for the error the page shows
	calls      map[string]chan []Chunk
	notices    []notice          // what changed on the host, for each card's next tool result
	noticed    int               // counts notices
	heard      map[string]int    // by card: the last notice its agent was given
	proposed   map[string]string // proposals still waiting -> the card whose agent made them
	cards      map[string]bool   // this Drawa's cards working on the host
	after      int               // the last event seq read over the tailnet
	holding    bool              // the host handed the work to this guest
	card       string            // the card that took it over, once one did
	pending    map[string]any    // a takeover or release the page hasn't dealt with: a reloaded page asks again
	polling    int               // counts tailnet connections, so an older one's reader stops
	ended      string            // why the host ended it ("": it didn't)
	sentBack   map[string]string // proposals from offline work not decided yet -> their handoff (offline.go)
	decided    map[string]Event  // decisions heard before the proposal they're for was known
	returns    map[string]int    // offline work's files on their way back: which send is the latest (offline.go)
	dialing    sync.Mutex        // one dial at a time
	returning  sync.Mutex        // held by the returned file being sent now (offline.go)
}

// JoinInfo is what an invite code carries for this side's server (the WebRTC offer stays in the page).
type JoinInfo struct {
	Project string `json:"project"`
	Role    string `json:"role"`
	Token   string `json:"token"`
	Host    string `json:"host"`
	Tailnet string `json:"tailnet"`
}

var (
	tokenRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	hostIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

const (
	relayWait   = 90 * time.Second
	sharedWait  = 15 * time.Second // typing waits for no one: a batch the host doesn't answer in time is lost, and refetched
	proposeWait = decisionWait + 30*time.Second
	maxAnswer   = 1 << 20
	maxNotices  = 40
	missedPolls = 3 // event polls that fail in a row before the host counts as gone
)

var eventsBackoff = 3 * time.Second

// joinLoopback is for tests: a real invite naming this machine would have Drawa post to whatever listens here.
var joinLoopback = false

// Join starts a link from an invite. Nothing is connected yet: the page tries WebRTC, then the tailnet.
func Join(info JoinInfo, feed *Feed) (*Link, error) {
	if !tokenRe.MatchString(info.Token) {
		return nil, errors.New("this invite code has no valid token")
	}
	if info.Tailnet != "" {
		addrPort, err := netip.ParseAddrPort(info.Tailnet)
		if err != nil || !(tailnet.Contains(addrPort.Addr()) || (joinLoopback && addrPort.Addr().IsLoopback())) {
			return nil, errors.New("the invite's tailnet address isn't a Tailscale address")
		}
	}
	if !hostIDRe.MatchString(info.Host) {
		info.Host = ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Link{
		Host: info.Host, heard: map[string]int{}, proposed: map[string]string{}, sentBack: map[string]string{}, decided: map[string]Event{},
		Project: cleanName(info.Project), Role: cleanName(info.Role), token: info.Token, tailnet: info.Tailnet, feed: feed,
		ctx: ctx, cancel: cancel, calls: map[string]chan []Chunk{}, cards: map[string]bool{}, returns: map[string]int{},
		http: &http.Client{Transport: &http.Transport{DialContext: tailnet.DialContext}, // no proxy: see tailnet.Dialer
			// the host's answers are the host's: a redirect could lead to what listens on this machine
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("the host's address redirects elsewhere")
			}},
	}, nil
}

// Carry takes over what an earlier link to the same host knew of its cards: an agent still at work there goes on with
// the host's tools, and it and the guest hear what became of their edits, also what it hadn't been told yet.
func (l *Link) Carry(old *Link) {
	if old == nil || old == l || l.Host == "" || old.Host != l.Host {
		return
	}
	old.mu.Lock()
	cards, proposed, sentBack := maps.Clone(old.cards), maps.Clone(old.proposed), maps.Clone(old.sentBack)
	notices, noticed, heard, auto := slices.Clone(old.notices), old.noticed, maps.Clone(old.heard), old.autoAccept
	old.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cards, l.proposed, l.sentBack = cards, proposed, sentBack
	l.notices, l.noticed, l.heard, l.autoAccept = notices, noticed, heard, auto
}

// Leave drops the link; calls in flight are answered with an error.
func (l *Link) Leave() {
	l.cancel()
	l.mu.Lock()
	l.dropCallsLocked()
	l.transport = ""
	l.mu.Unlock()
}

// dropCallsLocked fails the relayed calls still waiting: the channel their answers would come down is gone. Callers
// hold l.mu.
func (l *Link) dropCallsLocked() {
	for id, waiting := range l.calls {
		close(waiting)
		delete(l.calls, id)
	}
}

// State is what the guest's Multiplayer panel shows.
func (l *Link) State() map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	cards := []string{}
	for cid := range l.cards {
		cards = append(cards, cid)
	}
	return map[string]any{
		"project": l.Project, "host": l.Host, "role": l.Role, "transport": l.transport, "tailnet": l.tailnet != "",
		"autoAccept": l.autoAccept, "failures": l.failures, "ended": l.ended, "cards": cards, "holding": l.holding, "card": l.card, "pending": l.pending,
	}
}

func (l *Link) SetAutoAccept(on bool) {
	l.mu.Lock()
	l.autoAccept = on
	l.mu.Unlock()
	l.feed.Push(map[string]any{"type": "guest"})
}

// Token is for the page's WebRTC hello, which the host's server checks.
func (l *Link) Token() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.token
}

// Failed records why a transport didn't connect, so the final error names each failure.
func (l *Link) Failed(transport, why string) {
	l.mu.Lock()
	l.failures = append(l.failures, transport+": "+limitText(why, 300))
	if l.transport == transport { // the link that was up went down (a reloaded page ends its data channel)
		l.transport = ""
	}
	if transport == "webrtc" {
		l.dropCallsLocked()
	}
	l.mu.Unlock()
	l.feed.Push(map[string]any{"type": "guest"})
}

// UseWebRTC: the page's data channel is open and the host swapped the invite code for token, which a later fallback to
// the tailnet needs too ("": a host from before it said so).
func (l *Link) UseWebRTC(token string) {
	l.mu.Lock()
	if tokenRe.MatchString(token) {
		l.token = token
	}
	l.transport = "webrtc"
	l.mu.Unlock()
	l.feed.Push(map[string]any{"type": "guest"})
}

// DialTailnet connects to the host's tailnet address and, once it answers, reads the host's events from there.
func (l *Link) DialTailnet() error {
	l.dialing.Lock()
	defer l.dialing.Unlock()
	l.mu.Lock()
	up := l.transport != ""
	l.mu.Unlock()
	if up { // by a dial this one waited for: it spent the invite code
		return nil
	}
	if l.tailnet == "" {
		err := errors.New("the host isn't on a tailnet (no address in the invite)")
		l.Failed("tailnet", err.Error())
		return err
	}
	var hello struct {
		Project, Role, Token string
	}
	if err := l.post(l.ctx, "/v1/hello", map[string]any{}, &hello); err != nil {
		l.Failed("tailnet", err.Error())
		return err
	}
	l.mu.Lock()
	if tokenRe.MatchString(hello.Token) { // the invite code is spent: the host gave this agent its own token
		l.token = hello.Token
	}
	l.transport = "tailnet"
	l.polling++
	polling := l.polling
	l.mu.Unlock()
	go l.readEvents(polling)
	l.feed.Push(map[string]any{"type": "guest"})
	return nil
}

type refusal struct {
	code int
	why  string
}

func (r *refusal) Error() string { return fmt.Sprintf("the host refused (%d): %s", r.code, r.why) }

func (l *Link) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+l.tailnet+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+l.Token())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := l.http.Do(req)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, fmt.Errorf("the host's tailnet address %s didn't answer", l.tailnet)
		}
		return nil, fmt.Errorf("couldn't reach the host at %s: %v", l.tailnet, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		var failure struct{ Error string }
		json.NewDecoder(resp.Body).Decode(&failure)
		return nil, &refusal{resp.StatusCode, failure.Error}
	}
	return resp, nil
}

func (l *Link) post(ctx context.Context, path string, body, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := l.request(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(into)
}

// readEvents long-polls the host's events while the link is on the tailnet. A host that stops answering counts as gone
// until it answers again (it slept, the network changed); one that no longer knows this guest ends the link.
func (l *Link) readEvents(polling int) {
	missed := 0
	for l.ctx.Err() == nil {
		l.mu.Lock()
		after, transport := l.after, l.transport
		current := l.polling == polling && (transport == "tailnet" || (transport == "" && missed >= missedPolls))
		l.mu.Unlock()
		if !current {
			return
		}
		ctx, cancel := context.WithTimeout(l.ctx, 40*time.Second)
		resp, err := l.request(ctx, http.MethodGet, fmt.Sprintf("/v1/events?after=%d", after), nil)
		if err != nil {
			cancel()
			var refused *refusal
			if errors.As(err, &refused) && refused.code == http.StatusUnauthorized {
				l.Event(Event{Type: "kicked", Reason: "It no longer knows this connection. Join again with a new code."})
				return
			}
			if missed++; missed == missedPolls {
				l.Failed("tailnet", err.Error())
			}
			select {
			case <-l.ctx.Done():
				return
			case <-time.After(eventsBackoff):
			}
			continue
		}
		var body struct{ Events []Event }
		json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		cancel()
		if missed >= missedPolls {
			l.mu.Lock()
			if l.polling == polling && l.transport == "" {
				l.transport = "tailnet"
			}
			l.mu.Unlock()
			l.feed.Push(map[string]any{"type": "guest"})
		}
		missed = 0
		for _, event := range body.Events {
			l.Event(event)
		}
	}
}

// Event takes one event from the host (read over the tailnet, or forwarded by the page from the data channel).
func (l *Link) Event(event Event) {
	l.mu.Lock()
	if event.Seq != 0 {
		if event.Seq <= l.after { // sent twice (another of the host's tabs took over): a release must not land again
			l.mu.Unlock()
			return
		}
		l.after = event.Seq
	}
	if event.isShared() {
		// another member's update or cursor: for the page, never a notice to the agent, and no state refresh each time
		l.mu.Unlock()
		line := event.line()
		line["side"] = "guest"
		line["by"], line["title"], line["owner"] = cleanName(event.By), cleanTitle(event.Title), cleanName(event.Owner)
		l.feed.Push(line)
		return
	}
	note, card := "", ""
	var line map[string]any // for the page
	switch event.Type {
	case "file_changed":
		note = fmt.Sprintf("%s changed on the host (sha256 %s): re-read it before editing it", event.Path, shortHash(event.Hash))
		if event.Hash == "" {
			note = event.Path + " was deleted on the host"
		}
		if event.Path == "" {
			note = "many files changed on the host at once (another branch, say): re-read any file before editing it"
		}
	case "proposal":
		card = l.proposed[event.Proposal] // none known (this Drawa joined again since): every card is told
		delete(l.proposed, event.Proposal)
		note = fmt.Sprintf("proposal %s for %s is %s", event.Proposal, event.Path, event.State)
		if event.Reason != "" {
			note += " (" + event.Reason + ")"
		}
		if handoff, ok := l.sentBack[event.Proposal]; ok {
			delete(l.sentBack, event.Proposal)
			line = returnedLine(handoff, event)
		} else {
			if len(l.decided) >= 500 {
				clear(l.decided)
			}
			l.decided[event.Proposal] = event
		}
	case "takeover":
		l.holding, l.card = true, ""
		// an offline handoff copies the host's files onto this machine: the guest always says yes to that themselves
		l.pending = map[string]any{"type": "takeover", "id": event.Handoff, "auto": l.autoAccept && !event.Offline, "offline": event.Offline, "project": l.Project}
		line = maps.Clone(l.pending)
	case "release":
		l.holding, l.pending = false, nil
		line = map[string]any{"type": "release", "id": event.Handoff, "reason": cleanItem(event.Reason)}
		if event.Handoff != "" { // the host wants the conversation back; without one it was only replaced
			l.pending = maps.Clone(line)
		}
	case "kicked":
		l.transport, l.ended = "", cleanItem(event.Reason)
		l.dropCallsLocked()
		l.holding, l.pending = false, nil
		line = map[string]any{"type": "kicked", "reason": cleanItem(event.Reason)}
	}
	if note != "" {
		l.noticed++
		l.notices = append(l.notices, notice{l.noticed, card, event.Proposal, cleanItem(note)})
		if len(l.notices) > maxNotices { // changed files go first: propose_edit promised its decision
			oldest := max(0, slices.IndexFunc(l.notices, func(one notice) bool { return one.proposal == "" }))
			l.notices = slices.Delete(l.notices, oldest, oldest+1)
		}
	}
	l.mu.Unlock()
	if line != nil {
		l.feed.Push(line)
	}
	if event.Type == "kicked" {
		l.cancel()
	}
	l.feed.Push(map[string]any{"type": "guest"})
}

// Handled: the page dealt with the pending takeover or release (id); card is the one that took the work over, if any.
func (l *Link) Handled(id, card string) {
	l.mu.Lock()
	if l.pending["id"] == id {
		l.pending = nil
	}
	if card != "" {
		l.card = card
	}
	l.mu.Unlock()
	l.feed.Push(map[string]any{"type": "guest"})
}

// Decline gives a handoff back to the host, whose panel would go on showing this guest at work.
func (l *Link) Decline(ctx context.Context, id string) error {
	if text, failed := l.CallRaw(ctx, "handoff_decline", map[string]any{"id": id}); failed {
		return errors.New(text)
	}
	l.mu.Lock()
	if l.pending["id"] == id {
		l.holding = false
	}
	l.mu.Unlock()
	l.Handled(id, "")
	return nil
}

func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12] + "…"
	}
	return hash
}

// MarkCard makes a card one of this link's: its agent gets the host's tools (live.New asks IsCard).
func (l *Link) MarkCard(cid string) {
	l.mu.Lock()
	if !l.cards[cid] {
		l.heard[cid] = l.noticed // it has read nothing yet that older news could be about
	}
	l.cards[cid] = true
	l.mu.Unlock()
}

func (l *Link) IsCard(cid string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cards[cid]
}

// Call runs one host tool for this guest's agent and returns its text (and whether it's a tool error), with what
// changed on the host since card's last call put in front: the agent only hears of changes through its tool results.
func (l *Link) Call(ctx context.Context, card, tool string, args map[string]any) (string, bool) {
	text, failed := l.CallRaw(ctx, tool, args)
	if ctx.Err() != nil {
		return text, failed // nobody reads this answer: the news waits for the next one
	}
	if m := proposalRe.FindStringSubmatch(text); m != nil && tool == "propose_edit" {
		l.mu.Lock()
		if _, decided := l.decided[m[1]]; !decided {
			l.proposed[m[1]] = card
		}
		for i := range l.notices { // decided before this answer came
			if l.notices[i].proposal == m[1] {
				l.notices[i].card = card
			}
		}
		l.mu.Unlock()
	}
	return l.withNotices(card, text), failed
}

// notice is one piece of news from the host, for one card's agent ("": for all of them).
type notice struct {
	n        int
	card     string
	proposal string // the edit it's about ("": none)
	text     string
}

var proposalRe = regexp.MustCompile(`\bproposal (p-[0-9a-f]+)\b`)

// CallRaw is Call without the agent's notices: the page's own calls (shared windows) mustn't swallow what the agent
// is owed.
func (l *Link) CallRaw(ctx context.Context, tool string, args map[string]any) (string, bool) {
	l.mu.Lock()
	transport := l.transport
	l.mu.Unlock()
	var chunks []Chunk
	var err error
	switch transport {
	case "tailnet":
		chunks, err = l.callTailnet(ctx, tool, args)
	case "webrtc":
		chunks, err = l.relay(ctx, tool, args)
	default:
		err = errors.New("this Drawa isn't connected to the host right now: ask the user to reconnect in the Multiplayer panel")
	}
	if err != nil {
		return err.Error(), true
	}
	var out strings.Builder
	failed, cut := false, false
	for _, chunk := range chunks {
		failed = failed || chunk.Error // the last chunk says so, also when the text before it was too long
		if cut {
			continue
		}
		if cut = out.Len()+len(chunk.Text) > maxAnswer; cut {
			out.WriteString("\n(answer cut at 1MB)")
			continue
		}
		out.WriteString(chunk.Text)
	}
	return out.String(), failed
}

func (l *Link) withNotices(card, text string) string {
	var notices []string
	l.mu.Lock()
	for _, one := range l.notices {
		if one.n > l.heard[card] && (one.card == "" || one.card == card) {
			notices = append(notices, one.text)
		}
	}
	l.heard[card] = l.noticed
	l.mu.Unlock()
	if len(notices) == 0 {
		return text
	}
	return "[Drawa: since your last call on the host]\n- " + strings.Join(notices, "\n- ") + "\n\n" + text
}

func (l *Link) callTailnet(ctx context.Context, tool string, args map[string]any) ([]Chunk, error) {
	ctx, cancel := context.WithTimeout(ctx, waitFor(tool))
	defer cancel()
	resp, err := l.request(ctx, http.MethodPost, "/v1/call", map[string]any{"tool": tool, "args": args})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var chunks []Chunk
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	size := 0
	for scanner.Scan() {
		var chunk Chunk
		if json.Unmarshal(scanner.Bytes(), &chunk) != nil {
			continue
		}
		over := size > maxAnswer // the first chunk past it is kept: CallRaw says there that the answer was cut
		size += len(chunk.Text)
		if !over || chunk.Done {
			chunks = append(chunks, chunk)
		}
		if chunk.Done {
			return chunks, nil
		}
	}
	return chunks, errors.New("the host's answer was cut off")
}

// LongestCall is how long an agent may have to wait for one host tool.
const LongestCall = maxTimeout*time.Second + time.Minute

func waitFor(tool string) time.Duration {
	if tool == "shared" {
		return sharedWait
	}
	if tool == "propose_edit" {
		return proposeWait
	}
	if tool == "run_named_command" {
		return time.Duration(maxTimeout)*time.Second + 30*time.Second
	}
	return relayWait
}

// relay hands a call to this Drawa's page, which sends it down the WebRTC data channel to the host's page; Answer
// brings the reply back.
func (l *Link) relay(ctx context.Context, tool string, args map[string]any) ([]Chunk, error) {
	id := "c-" + randomHex(8)
	answer := make(chan []Chunk, 1)
	l.mu.Lock()
	l.calls[id] = answer
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.calls, id)
		l.mu.Unlock()
	}()
	l.feed.Push(map[string]any{"type": "relay", "id": id, "tool": tool, "args": args})
	timer := time.NewTimer(waitFor(tool))
	defer timer.Stop()
	select {
	case chunks, ok := <-answer:
		if !ok {
			return nil, errors.New("the link to the host closed")
		}
		if len(chunks) == 0 || !chunks[len(chunks)-1].Done {
			return nil, errors.New("the host's answer was cut off")
		}
		return chunks, nil
	case <-timer.C:
		l.feed.Push(map[string]any{"type": "relay-cancel", "id": id})
		return nil, errors.New("the host didn't answer (its Drawa tab may be closed, or the connection dropped)")
	case <-ctx.Done(): // the agent was stopped: so is what it started there
		l.feed.Push(map[string]any{"type": "relay-cancel", "id": id})
		return nil, ctx.Err()
	}
}

// Answer is the page's reply to a relayed call.
func (l *Link) Answer(id string, chunks []Chunk) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	waiting, ok := l.calls[id]
	if !ok {
		return false
	}
	delete(l.calls, id)
	waiting <- chunks
	return true
}
