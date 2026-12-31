package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"drawa/internal/config"
	"drawa/internal/live"
	"drawa/internal/sessions"
	"drawa/internal/share"
)

// Multiplayer (internal/share): this Drawa can host a sharing session, be a guest of another's, or both. The page
// drives both through POST /api/share and reads their changes on its one /api/events stream (the `s=` part).
var (
	shareFeed = share.NewFeed(live.Changed.Notify)
	shareMu   sync.Mutex
	sharing   *share.Host // this project, shared with guests (nil: not sharing)
	guestLink *share.Link // another person's project this Drawa works on as a guest
	leftLink  *share.Link // the one before, once left: a new code for the same host takes its cards on
)

func currentHost() *share.Host {
	shareMu.Lock()
	defer shareMu.Unlock()
	return sharing
}

func startSharing() error {
	shareMu.Lock()
	defer shareMu.Unlock()
	if sharing != nil {
		return nil
	}
	started, err := share.NewHost(config.Root, shareFeed)
	if err != nil {
		return err
	}
	if _, err := started.ListenTailnet(); err != nil {
		log.Printf("Drawa share: tailnet listener: %v", err) // WebRTC still works
	}
	sharing = started
	return nil
}

func currentLink() *share.Link {
	shareMu.Lock()
	defer shareMu.Unlock()
	return guestLink
}

func init() {
	live.ShareCard = func(cid string) bool {
		link := currentLink()
		return link != nil && link.IsCard(cid)
	}
	// a card bound to an offline handoff works in that handoff's copy of the host's project, not this one
	live.CardDir = share.OfflineCardDir
	sessions.Elsewhere = func() []string { // and its transcript is kept under that copy's name
		var dirs []string
		for _, work := range share.OfflineWorks() {
			if dir, err := filepath.EvalSymlinks(work.Dir); err == nil {
				dirs = append(dirs, config.SessionsOf(dir))
			}
		}
		return dirs
	}
	// Auto approval reviews guests' edits with the host's own agent and account, with no tools in an empty folder
	share.Reviewer, share.CanReview = live.Review, live.CanReview
}

// A WebRTC connection lives in a page, and pages see only the other tabs of their own browser. So the server keeps
// which browser holds each one (by guest, "" for this Drawa's own link) and which have the canvas open: a second
// browser can't tell that one is up, and mustn't end it.
var peers = struct {
	sync.Mutex
	holder map[string]string
	open   map[string]int
}{holder: map[string]string{}, open: map[string]int{}}

func holdPeer(peer, browser string) {
	peers.Lock()
	peers.holder[peer] = browser
	peers.Unlock()
}

// claimPeer is holdPeer for the first browser only: false when another one that's still open has it.
func claimPeer(peer, browser string) bool {
	peers.Lock()
	defer peers.Unlock()
	if holder, held := peers.holder[peer]; held && holder != browser && peers.open[holder] > 0 {
		return false
	}
	peers.holder[peer] = browser
	return true
}

// peerElsewhere says whether another browser that's still open holds peer's connection.
func peerElsewhere(peer, browser string) bool {
	peers.Lock()
	defer peers.Unlock()
	holder := peers.holder[peer]
	return holder != browser && peers.open[holder] > 0
}

// browserOpen counts a page's event stream for its browser, until the returned func is called.
func browserOpen(browser string) func() {
	count := func(by int) {
		peers.Lock()
		if peers.open[browser] += by; peers.open[browser] == 0 {
			delete(peers.open, browser)
		}
		peers.Unlock()
	}
	count(1)
	return func() { count(-1) }
}

// StopSharing ends a sharing session and a guest link, before the server exits or restarts: guests are told,
// and their tokens die with the process anyway.
func StopSharing() {
	shareMu.Lock()
	host, link := sharing, guestLink
	sharing, guestLink, leftLink = nil, nil, nil
	shareMu.Unlock()
	if host != nil {
		host.Stop()
	}
	if link != nil {
		link.Leave()
	}
}

// shareRoute is GET /api/share: this Drawa's sharing session and guest link, and where the feed is now.
func shareRoute(url.Values) (any, int, error) {
	out := map[string]any{"feed": shareFeed.End(), "host": map[string]any{"sharing": false}, "guest": nil,
		"trusted": !config.Untrusted()}
	if host := currentHost(); host != nil {
		out["host"] = host.State()
	}
	if link := currentLink(); link != nil {
		out["guest"] = link.State()
	}
	return out, 200, nil
}

// shareOp is POST /api/share. Only from this machine, never another device's browser (--tailscale, --net): it hands out project access.
func shareOp(w http.ResponseWriter, r *http.Request, raw []byte) {
	if !loopback(r) {
		sendJSON(w, map[string]any{"error": "multiplayer is driven only from the machine running drawa"}, 403)
		return
	}
	var body struct {
		Op         string           `json:"op"`
		Name       string           `json:"name"`
		Role       string           `json:"role"`
		Guest      string           `json:"guest"`
		Guests     []string         `json:"guests"`
		Seq        int              `json:"seq"`
		Proposal   string           `json:"proposal"`
		Approve    bool             `json:"approve"`
		Markdown   string           `json:"markdown"`
		Brief      string           `json:"brief"`
		Transcript string           `json:"transcript"`
		Offline    bool             `json:"offline"`
		Token      string           `json:"token"`
		Tool       string           `json:"tool"`
		Args       map[string]any   `json:"args"`
		Join       share.JoinInfo   `json:"join"`
		ID         string           `json:"id"`
		Chunks     []share.Chunk    `json:"chunks"`
		Event      share.Event      `json:"event"`
		On         bool             `json:"on"`
		Cid        string           `json:"cid"`
		Kind       string           `json:"kind"`
		Browser    string           `json:"browser"` // which browser this page is in: it may hold a WebRTC connection
		Why        string           `json:"why"`
		Mode       string           `json:"mode"`
		Backend    string           `json:"backend"`
		As         string           `json:"as"`     // shared: "host" when the page speaks for this Drawa's own host, else its guest link
		Frames     []map[string]any `json:"frames"` // shared: a batch of frames (internal/share/shared.go)
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		sendJSON(w, map[string]any{"error": "bad request"}, 400)
		return
	}
	fail := func(status int, err error) { sendJSON(w, map[string]any{"error": err.Error()}, status) }
	okay := func(v map[string]any) {
		if v == nil {
			v = map[string]any{}
		}
		v["ok"] = true
		sendJSON(w, v, 200)
	}
	host, link := currentHost(), currentLink()
	needHost := func() bool {
		if host == nil {
			fail(409, errors.New("this project isn't being shared"))
			return false
		}
		return true
	}
	needLink := func() bool {
		if link == nil {
			fail(409, errors.New("not joined to a host"))
			return false
		}
		return true
	}
	switch body.Op {
	/* ---- hosting ---- */
	case "start":
		if config.Untrusted() {
			fail(403, errors.New("share only a project you trust: its share.json decides what guests may do and run"))
			return
		}
		if err := startSharing(); err != nil {
			fail(400, err)
			return
		}
		okay(nil)
	case "stop":
		shareMu.Lock()
		stopping := sharing
		sharing = nil
		shareMu.Unlock()
		if stopping != nil {
			stopping.Stop()
		}
		okay(nil)
	case "invite":
		if !needHost() {
			return
		}
		var guest share.Guest
		var token string
		var err error
		if body.Guest != "" { // someone already invited, whose connection is gone
			guest, token, err = host.Reinvite(body.Guest)
		} else {
			guest, token, err = host.Invite(body.Name, body.Role)
		}
		if err != nil {
			fail(400, err)
			return
		}
		okay(map[string]any{"guest": guest.ID, "token": token, "role": guest.Role, "tailnet": host.TailnetAddr(), "project": host.Name, "host": host.ID()})
	case "kick":
		if needHost() {
			if err := host.Kick(body.Guest); err != nil {
				fail(404, err)
				return
			}
			okay(nil)
		}
	case "order":
		if needHost() {
			host.SetOrder(body.Guests)
			okay(nil)
		}
	case "edit": // one proposed edit with its diff, for the row that shows it
		if !needHost() {
			return
		}
		p, ok := host.Proposal(body.Proposal)
		if !ok {
			fail(404, errors.New("no such proposal"))
			return
		}
		okay(map[string]any{"proposal": p})
	case "decide":
		if !needHost() {
			return
		}
		p, err := host.Decide(body.Proposal, body.Approve)
		if err != nil {
			fail(409, err)
			return
		}
		okay(map[string]any{"proposal": p})
	case "approval":
		if !needHost() {
			return
		}
		if k, ok := live.Lookup(body.Backend); body.Backend != "" && (!ok || k.Review == nil) {
			fail(400, errors.New("no agent called "+body.Backend+" can review edits without tools"))
			return
		}
		if err := host.SetApproval(body.Guest, body.Mode, body.Backend); err != nil {
			fail(400, err)
			return
		}
		okay(nil)
	case "handoff":
		if !needHost() {
			return
		}
		if body.Brief == "" { // a page from before briefs sends one Markdown document
			body.Brief = body.Markdown
		}
		id, err := host.Handoff(body.Guest, share.HandoffDoc{Brief: body.Brief, Transcript: body.Transcript, Offline: body.Offline})
		if err != nil {
			fail(409, err)
			return
		}
		okay(map[string]any{"id": id})
	case "handoff-context", "handback-context":
		if !needLink() {
			return
		}
		tool := "handoff_context"
		args := map[string]any{"id": body.ID}
		if body.Op == "handback-context" {
			tool = "handback_context"
			args["brief"], args["transcript"] = body.Brief, body.Transcript
			if body.Brief == "" {
				args["brief"] = body.Markdown
			}
		} else if !claimPeer("takeover:"+body.ID, body.Browser) { // each browser is offered it, and one starts the work
			okay(map[string]any{"taken": true})
			return
		}
		text, failed := link.CallRaw(r.Context(), tool, args)
		if failed {
			fail(409, errors.New(text))
			return
		}
		okay(map[string]any{"markdown": text})
	case "handoff-offline": // the host is going offline: unpack its snapshot here and bind the card to it
		if !needLink() {
			return
		}
		if !config.UUIDRe.MatchString(body.Cid) {
			fail(400, errors.New("bad card id"))
			return
		}
		work, err := link.TakeOffline(r.Context(), body.ID, body.Cid)
		if err != nil {
			fail(409, err)
			return
		}
		okay(map[string]any{"dir": work.Dir, "project": work.Project, "skipped": work.Skipped})
	case "offline-list": // offline handoffs on this machine, to send back
		okay(map[string]any{"works": share.OfflineWorks()})
	case "offline-open": // carry on an offline copy in a new card
		if !config.UUIDRe.MatchString(body.Cid) {
			fail(400, errors.New("bad card id"))
			return
		}
		work, sid, err := share.OpenOffline(body.ID, body.Cid)
		if err != nil {
			fail(404, err)
			return
		}
		okay(map[string]any{"dir": work.Dir, "sid": sid, "brief": work.Brief})
	case "offline-return": // connected to the host again: send an offline handoff's changes as proposals
		if !needLink() {
			return
		}
		var work *share.OfflineWork
		for _, candidate := range share.OfflineWorks() {
			if candidate.ID == body.ID {
				work = candidate
			}
		}
		if work == nil {
			fail(404, errors.New("no such offline handoff on this machine"))
			return
		}
		sent, deleted, byHand, err := link.ReturnOffline(r.Context(), work)
		if err != nil {
			fail(409, err)
			return
		}
		okay(map[string]any{"sent": sent, "deleted": deleted, "byHand": byHand})
	case "handback":
		if needHost() {
			if err := host.Handback(); err != nil {
				fail(409, err)
				return
			}
			okay(nil)
		}
	case "returned-handled": // the host sent a returned conversation to their agent, or dismissed it
		if needHost() {
			host.HandledReturn(body.ID)
			okay(nil)
		}
	case "dropped": // this page reloaded: the WebRTC guests it carried are gone until they're invited again
		if needHost() {
			if peerElsewhere(body.Guest, body.Browser) {
				okay(map[string]any{"held": true})
				return
			}
			host.Dropped(body.Guest)
			okay(nil)
		}
	case "told": // a WebRTC guest has this decision
		if needHost() {
			host.Told(body.Guest, body.Seq)
			okay(nil)
		}
	case "hello": // a WebRTC guest's first message, relayed by this page: is its token one of ours?
		if !needHost() {
			return
		}
		guest, token, err := host.Connected(body.Token, "webrtc")
		if err != nil {
			fail(401, err)
			return
		}
		holdPeer(guest.ID, body.Browser)
		// token: the page relays this guest's calls with it from now on; the invite code no longer works
		okay(map[string]any{"guest": guest.ID, "project": host.Name, "role": guest.Role, "token": token, "held": host.Held(guest.ID)})
	case "call": // a WebRTC guest's tool call, relayed by this page: the answer streams back as NDJSON chunks
		if !needHost() {
			return
		}
		relayCall(w, r, host, body.Token, body.Tool, body.Args)
	case "shared": // a batch of shared-window frames (internal/share/shared.go) for this Drawa's host, or its host's
		if body.As == "host" {
			if needHost() {
				okay(map[string]any{"replies": host.SharedFrames("host", body.Frames)})
			}
			return
		}
		if !needLink() {
			return
		}
		text, failed := link.CallRaw(r.Context(), "shared", map[string]any{"frames": body.Frames})
		var answer map[string]any
		if failed || json.Unmarshal([]byte(text), &answer) != nil {
			fail(502, errors.New(text))
			return
		}
		okay(answer)
	/* ---- joining ---- */
	case "join":
		joined, err := share.Join(body.Join, shareFeed)
		if err != nil {
			fail(400, err)
			return
		}
		shareMu.Lock()
		old := guestLink
		if guestLink = joined; old != nil {
			joined.Carry(old)
		} else {
			joined.Carry(leftLink)
		}
		leftLink = nil
		shareMu.Unlock()
		if old != nil {
			old.Leave()
		}
		holdPeer("", body.Browser)
		okay(map[string]any{"token": joined.Token()})
	case "leave":
		shareMu.Lock()
		old := guestLink
		if guestLink = nil; old != nil {
			leftLink = old
		}
		shareMu.Unlock()
		if old != nil {
			old.Leave()
		}
		okay(nil)
	case "tailnet":
		if needLink() {
			if err := link.DialTailnet(); err != nil {
				fail(502, err)
				return
			}
			okay(nil)
		}
	case "webrtc": // the page's data channel is open and the host said hello back
		if needLink() {
			holdPeer("", body.Browser)
			link.UseWebRTC(body.Token)
			okay(nil)
		}
	case "failed":
		if needLink() {
			if body.Kind == "webrtc" && peerElsewhere("", body.Browser) {
				okay(map[string]any{"held": true})
				return
			}
			link.Failed(body.Kind, body.Why)
			okay(nil)
		}
	case "answer":
		if needLink() {
			okay(map[string]any{"taken": !peerElsewhere("", body.Browser) && link.Answer(body.ID, body.Chunks)})
		}
	case "event":
		if needLink() {
			link.Event(body.Event)
			okay(nil)
		}
	case "handled": // the page took over (cid: the card that did) or answered a release
		if needLink() {
			link.Handled(body.ID, body.Cid)
			okay(nil)
		}
	case "decline":
		if !needLink() {
			return
		}
		if err := link.Decline(r.Context(), body.ID); err != nil {
			fail(409, err)
			return
		}
		okay(nil)
	case "auto":
		if needLink() {
			link.SetAutoAccept(body.On)
			okay(nil)
		}
	case "card":
		if !needLink() {
			return
		}
		if !config.UUIDRe.MatchString(body.Cid) {
			fail(400, errors.New("bad card id"))
			return
		}
		link.MarkCard(body.Cid)
		okay(nil)
	default:
		fail(400, errors.New("unknown op"))
	}
}

// relayCall streams a relayed guest call's chunks as NDJSON, flushing each so the page can forward it at once.
func relayCall(w http.ResponseWriter, r *http.Request, host *share.Host, token, tool string, args map[string]any) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	rc := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	host.Call(r.Context(), token, tool, args, func(chunk share.Chunk) error {
		if err := encoder.Encode(chunk); err != nil {
			return err
		}
		return rc.Flush()
	})
}

// shareCalls are the guest cards' calls still running (callKey -> context.CancelFunc).
var shareCalls sync.Map

// callKey names a request of one agent process (its token); an id may be a number or a string, and 1 isn't "1".
func callKey(token string, id any) string { return fmt.Sprintf("%s %T %v", token, id, id) }

// handleShareMCP is the host's tools for one of this Drawa's guest cards (/share-mcp/<card>/<token>), as an MCP
// server like the canvas one: only that card's agent knows the token, and a browser (it sends an Origin) can't call.
func handleShareMCP(w http.ResponseWriter, r *http.Request, cid, token string) {
	live.Mu.Lock()
	lv := live.Registry[cid]
	live.Mu.Unlock()
	link := currentLink()
	if r.Header.Get("Origin") != "" || lv == nil || subtle.ConstantTimeCompare([]byte(token), []byte(lv.Token)) != 1 {
		http.Error(w, "", 403)
		return
	}
	raw, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	var req map[string]any
	if json.Unmarshal(raw, &req) != nil {
		rpcError(w, nil, -32700, "parse error")
		return
	}
	id, hasID := req["id"]
	method, _ := req["method"].(string)
	params, _ := req["params"].(map[string]any)
	if !hasID {
		if method == "notifications/cancelled" { // the agent was stopped; its client may leave the request itself open
			if cancel, ok := shareCalls.Load(callKey(token, params["requestId"])); ok {
				cancel.(context.CancelFunc)()
			}
		}
		w.WriteHeader(202)
		return
	}
	var result any
	switch method {
	case "initialize":
		version, _ := params["protocolVersion"].(string)
		if version == "" {
			version = "2025-06-18"
		}
		result = map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "drawa-host", "version": "1"}, "instructions": share.Instructions}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": share.HostTools}
	case "tools/call":
		name, _ := params["name"].(string)
		args, _ := params["arguments"].(map[string]any)
		text, isError := "This card isn't joined to a host any more.", true
		if !slices.ContainsFunc(share.HostTools, func(tool map[string]any) bool { return tool["name"] == name }) {
			text = "no such tool: " + name // handoff transfers and shared windows are the page's own calls
		} else if link != nil && link.IsCard(cid) {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			key := callKey(token, id)
			shareCalls.Store(key, cancel)
			defer shareCalls.Delete(key)
			text, isError = link.Call(ctx, cid, name, args)
		}
		result = map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isError}
	default:
		rpcError(w, id, -32601, "unknown method "+method)
		return
	}
	sendJSON(w, map[string]any{"jsonrpc": "2.0", "id": id, "result": result}, 200)
}

// shareLines is what's new on the multiplayer feed since *offset, for the page's event stream.
func shareLines(offset *int) []string {
	if *offset < 0 {
		return nil
	}
	lines, next := shareFeed.Since(*offset)
	*offset = next
	return lines
}

func shareOffset(q url.Values) int {
	if !q.Has("s") {
		return -1
	}
	n, err := strconv.Atoi(q.Get("s"))
	if err != nil || n < 0 {
		return shareFeed.End()
	}
	return n
}
