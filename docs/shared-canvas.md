# Shared windows (concept)

Status: **phase 1 is built** (one shared scratchpad: live text, view or edit rights, per-person placement, text cursors with names, "via agent" labels, the warning on send, and the content hash that turns an out-of-date copy read-only). Phases 2 to 5 (frames and drawings, highlights, history, the conflict resolver, pictures) are still concepts. It builds on Multiplayer (`docs/multiplayer.md`).

**How phase 1 differs from this text:**
- Only the host shares windows (a guest's own window can't be shared yet), and a shared window starts as one of the host's scratchpads: its tab's right-click menu or Ctrl+K *Share this window…*. *Stop sharing* turns it back into a scratchpad.
- The host's server keeps windows in memory, not under `.drawa/shared/`: the host's page keeps the content (IndexedDB) and makes them again when sharing starts. Rights are given again after a restart. No snapshots or compaction yet (phase 3).
- An update must be made on the latest number (`base` equal to it). A refused one isn't lost: the page applies what it missed and sends it again, so two people typing at once both get through. A copy turns read-only only after it has stayed behind, or cut off, for 2 seconds.
- Presence is shown while your pointer is over the window or you're editing it: your name in its strip, and your cursor and selection in the text. Pointer cursors over the window come with frames (phase 2).
- A change too big for one update (128 KB) goes up in parts. An update that isn't valid Yjs is passed over by every page, so one bad update can't stop a window.
- A guest's right follows their role: one whose role loses its write paths can only view from then on.
- A window whose text can't be read in this browser isn't shown empty: Drawa says so and keeps it in the layout until you say to forget it.
- Stop sharing turns the window back into a scratchpad, or several when its text is longer than one holds.
- Updates aren't summarised in the audit log; creating, removing, rights changes and every refusal are.
- The role ceiling is fixed: a role that can't write files can only view. There's no `shared` key in `share.json` yet.

## The idea

Your canvas has **local** windows, which only you see, and **shared** windows, which every member of that window sees and works in. A shared window's content is shared: text, drawings, edits. Its place is not. Each person puts it where they want in their own canvas, at their own size, pan and zoom.

Each member has their own right on each shared window: **edit** or **view**. Everything an editor types or draws shows up for all members, viewers included.

It should feel like Google Docs: live cursors with names, edits appearing as they're made, Ctrl+Z undoing only your own changes. And it should work like git when people disagree: you can see a conflict, choose a side, look back through history and revert.

## Decisions assumed

These were not answered, so I picked the default I'd recommend. Change any of them.

1. **The shared unit is a group frame.** It already holds windows and drawings (`items/group/`, `groupink`). A single note or doc can be shared too, as a one-item frame.
2. **The creator owns a shared window** and sets each member's right. Any member can share one of their windows.
3. **Membership is per window.** You see only the shared windows you've been added to. The host sees all of them.
4. **Yjs is the CRDT.** This is a new dependency and needs your explicit okay.

## What is shared and what isn't

| Shared (same for every member) | Per person (never synced) |
|---|---|
| Text of notes, docs, scratchpads and diagram sources | Where the window sits, its size, collapse |
| Drawings and shapes inside the frame | Pan, zoom, Select or Hand mode |
| Which items are inside the frame, their order and links | Pins (sidebar and screen) |
| Each member's right (view or edit) | Local windows, agent cards, terminals, Git and GitHub windows |

## How content merges

Each shared window is one Yjs document: text as shared text, strokes as a shared map keyed by stroke id, item fields as shared maps. Concurrent edits always merge and everyone converges on the same result, with no stops. Placement stays a normal local action in your own saved layout, keyed by the window's id.

Local windows keep working exactly as they do now, with the action log and localStorage. Only shared windows use Yjs.

## The Yjs document, per shared window

One document per shared window. Placement is not in it.

| Key | Holds |
|---|---|
| `meta` | Kind (`frame` or `item`), title, who created it |
| `items` | A map by item id: its kind (note, doc, diagram, snippet, shape), its fields (title, language, type), its position and size inside the frame (these are the board's content, so they are shared), an order key, and for text kinds a shared text |
| `strokes` | A map by stroke id: pen, points, author. A stroke is written once when the pen lifts. Erasing deletes the key |
| `highlights` | A map by id: author, item id, and either a pair of text positions (Yjs relative positions) or an area in frame coordinates |
| `links` | A map by id: from item, to item (the arrows) |
| `conflicts` | A map by id: the path, both versions, their authors, and `resolvedBy` once someone chose |

Not in the document: placement, pins, presence, and each member's right. The server holds the rights, because it can't read the document and a viewer's page can't be trusted to write them.

**What goes into the hash:** canonical JSON of `meta`, `items`, `strokes`, `highlights`, `links` and `conflicts`, with keys sorted and ids in order, and text as plain strings. Placement and presence are left out. It is shortened to 128 bits (32 hex characters) on the wire. Every client must produce the same bytes: two copies fed the same updates in any order have to hash equal, and the test plan checks exactly that.

## Conflicts: a git-style resolver

A CRDT never reports a conflict, so the resolver is a layer on top of it:

- **What counts as a conflict:** two people changed the same field or overlapping text in incompatible ways, or someone edited what another person deleted, at nearly the same moment. A member can't edit a copy that is out of date (see "Staying current"), so a divergent offline copy never comes back to be merged.
- **What happens:** the merge still happens, so nothing blocks. The losing version is kept as a conflict record (the path, both versions, who wrote them). The window shows a marker, and a person chooses **Keep mine**, **Keep theirs** or **Keep both**, shown side by side.

**Detection rules (first version).** Yjs doesn't report conflicts, so the page decides. Two edits are *concurrent* when neither author had seen the other's update. Each update names the sequence number it was made on (`base`, see "Wire protocol"), so two updates are concurrent when each one's `base` is lower than the other's sequence number. Then:
- **Text:** a conflict only if the two edits changed some of the same characters (a replace against a replace, or an edit inside a range the other deleted). Inserts at different places never conflict. Two inserts at the same spot are ordered by Yjs and don't conflict either.
- **Fields** (title, language, a box's size inside a frame): a conflict if both wrote different values to the same field.
- **Delete against edit:** a conflict if one deleted an item or range that the other edited inside.
- **Everything else merges silently:** strokes, highlights and arrows are separate items, so they never clash.
- **Who sees the marker:** the two authors and the window's owner.

**What the spike must find out** before these rules are final:
1. Can the page get the changed ranges from a remote update reliably? Yjs's change events carry them.
2. When the losing text sits inside a range the winner deleted, where is it kept and how is it shown?
3. How often do two people typing in one note touch the same characters? If it's rare the resolver is cheap. If it's common these rules are too noisy.
4. Does choosing a side converge for everyone? The choice is itself an update, so it should, but it needs a test with three members.

## Staying current: the content hash

Every shared window emits a hash of its content and drawings. Each member compares it with their own copy and fetches the latest version when it differs. Editing an out-of-date copy is not possible.

- **What is hashed:** the window's canonical content: its text, item fields, strokes (sorted by id) and highlights. Not its placement, which is per person. Each client hashes its own copy, at most about once a second, because hashing a big drawing on every keystroke would cost frame time.
- **What is emitted:** the window, its sequence number and the hash, a few dozen bytes, over the same channel as updates. The host's server relays it.
- **Behind:** a copy with a lower sequence number than the latest is out of date. Its window turns read-only with a notice ("Out of date, fetching the latest version"), it fetches the missing updates (or the latest snapshot, if it's far behind), and editing comes back by itself.
- **Damaged:** the same sequence number with a different hash means the copy is broken. The client drops it and fetches the snapshot again.
- **The server enforces it without reading content.** Every update names the sequence number it was made on, and the server rejects one made on a copy that is too far behind. A modified page can't keep editing old state.
- **A small lag is allowed.** Requiring the exact latest version before every keystroke would reject one of two people typing at once whenever the other's update lands in between. So a copy a few updates behind (about 2 seconds) can still edit, and the CRDT merges those edits. Further behind is read-only until it catches up. This is the one place I bent your rule, so it's an open question below.
- **Offline:** a disconnected member's copy is read-only until they reconnect and catch up. Nothing is edited offline and merged later.
- **MD5 or SHA-256:** you asked for MD5. The browser's built-in crypto (WebCrypto) has no MD5, only SHA-1, SHA-256, SHA-384 and SHA-512, so MD5 would need hand-written code or a library on the page. I recommend SHA-256, which the page computes with no extra code and which multiplayer already uses for files. Either one is only a change detector here, not a security check, since members who can edit can already change the content.
- **A member's reported hash is untrusted.** It only decides whether to fetch again, and it is rate limited. What the server enforces comes from sequence numbers the host assigns.

## History

Each shared window keeps named snapshots, written periodically and on request, with who and when. You can look at an old version and revert to it, and the revert is itself a new change that everyone receives. Undo stays per person, using Yjs's undo manager.

## The server

The host's Go server only relays and stores. It can't read Yjs updates, and writing a CRDT in Go with no third-party modules is a large job, so it doesn't try.

- **It enforces** who may write to which window (viewers' updates are rejected), size limits per update and per window, and the rate limit. It checks the token and role through the same guard and records them in the audit log (updates summarized, see below).
- **It stores** each window's updates and snapshots under `.drawa/shared/<window id>/`, gitignored with the rest of `.drawa/`.
- **Compaction:** because the server can't merge updates, a client uploads a snapshot every so many updates and the server drops the updates it replaces.
- **Joining or reconnecting:** a member gets the latest snapshot, then the updates after it. Updates are sequenced by the host, so reconnecting resumes from the last one seen.

### Storage, limits, audit and rights

**Files**, under `.drawa/shared/<window id>/`: `meta.json`, `members.json`, the last three snapshots, and the update log. `.drawa/` is already gitignored and on the guests' denylist, so guests can't read these through `read_file`.

**Limits** (proposed; they sit near existing ones such as the 4 MB edited-file cap and the 16,000-character channel frame):

| What | Limit |
|---|---|
| One update | 128 KB |
| One presence message | 1 KB |
| One snapshot | 4 MB |
| One window's stored data | 16 MB |
| Updates in the log before the server asks an editor for a snapshot | 2,000, or 8 MB |
| Members per window | 16 |
| Shared windows per host | 50 |
| Updates per guest | 20 a second across all windows, in their own bucket. The 120-calls-a-minute tool limit would cut off ordinary typing |
| Presence | 10 a second per window |
| Hash reports | 1 a second per window |
| Fetches | 30 a minute |

**Snapshots can't be checked by the server, so they are protected by agreement.** Only editors upload them. The server keeps the last three and trims the log only up to a snapshot whose hash a second member also reported for the same sequence number. Without that, one editor could upload a snapshot that leaves out others' work and make it unrecoverable. A window with a single editor keeps its full log until the size limit asks for a snapshot.

**Rights.** Each member's right on a window is `view` or `edit`, held in `members.json`, set by the window's owner or by the host (the host can always change any). It can't be higher than the member's role allows: roles in `share.json` get an optional `shared` ceiling (`none`, `view` or `edit`), defaulting to `view` for a role that can't write anything and `edit` for one that can. Rights are keyed by the guest's name, so Invite has to refuse a name another guest already has. Today it only reserves "host" (`internal/share/host.go`, `Invite`).

**Audit.** One line each for: creating, deleting, sharing or unsharing a window; a rights change; a member joining or leaving a window; a snapshot accepted; every refusal (stale, view-only, too big, rate limit); every hash mismatch. Updates are summarized as one line per member per window per minute, with a count and a byte total, because a line per update at ten a second would drown the log. Presence isn't logged.

**One guard path.** Shared traffic is a tool in `tools`, registered from `init()` in a new file `internal/share/shared.go`, so it goes through `Host.Call` (token, role, rate limit, audit) like every other guest call. It is not listed in `HostTools` or `ReadOnly`: agents never call it, the page does.

All shared-window traffic goes through the host, as multiplayer does, so guests still never connect to each other. This also means the host's machine holds every shared window's content.

## Presence and cursors

While your pointer is over a shared window, every other member sees it there, as a coloured cursor with your name. It disappears when you leave the window. Text selections and the item you're editing are shown the same way. Presence is not stored, is throttled to about ten updates a second, and a member who can only view still shows up, with a view-only mark.

**Cursor positions are in the window's own space, never canvas coordinates.** Each person puts the window somewhere else, at another size and zoom, so a canvas position means nothing to anyone else.
- Over text, the cursor and selection are anchored to a position in the text (a Yjs relative position), so it points at the same word however each person's window wraps the lines.
- Over a frame's drawings and items, the cursor is in the frame's own coordinates, and each person's page scales it to their own size and zoom.

## Highlight mode

A tool in the Draw toolbar. (Canvas modes aren't a registry: Select and Hand are fixed in `canvas/core/mode.ts`, and Draw mode is set up in `canvas/ink/ink.ts`, so the highlight tool is added there, not as a new mode.) With it picked, you highlight part of a shared window, text or an area of a frame, and every member sees the highlight in your colour with your name.

- **Highlights are content, not drawings.** In text they're anchored like the cursor, so they stay on the same words when others edit around them. In a frame they cover an area in the frame's coordinates.
- **They stay until removed.** Their author or the window's owner removes one. Viewers can't add one, since a highlight changes the shared content.
- **Undo** removes your own highlight, like any of your changes.
- **Open:** a second, temporary kind that fades after a few seconds, for pointing something out while talking, would be a separate option. It's listed as a question below.

## Agents, and referencing a shared window

**Who changed it is always shown.** Every change and every cursor carries the member's name and how it was made: **by hand** or **via an agent**. The host's server sets the name from the member's invite, so nobody can call themselves someone else. An agent at work shows as its own cursor, labelled for example "Prajwol's agent". When a member points an agent at a shared window, the other members see "Prajwol's agent is working on this window" while it runs. History shows the same, as "Prajwol, via agent".

**Agents have no extra reach.** A member's own agent, on their machine and account, can read a shared window the member references, and edit it only if that member may. It never has more rights than its member. Its changes are ordinary Yjs changes, so everyone sees them live.

**Warning on send.** Referencing a shared window with `@`, or dropping it on a card, works as for any item. When you send, if other members are editing that window you see a warning before the message goes, for example:

- one editor: "Prajwol is editing this window."
- two: "Prajwol and Sita are editing this window."
- more: "Prajwol, Sita and 3 other users are editing this window." The number is everyone editing except you, minus the two named. For three editors it reads "1 other user".

You choose **Send anyway** or **Wait**. It is advice only, nothing is locked: the window still merges edits, but your agent reads the text as it is when you send, so it can be out of date a moment later and can edit text someone is typing.

**What counts as editing**, as I read your last message (see the open question):
- **Edited recently:** a member with edit rights who changed this window in the last 10 minutes. Only changes to this window count, not changes anywhere else on their canvas. The warning lists these members, most recent first, with the sentence above.
- **Editing now:** the same, but within the last 5 seconds. This drives the live "editing now" mark on a member's cursor in the window.

Viewers and members who are only looking aren't counted, and an agent counts as its member. Names are shown as plain text.

**Where it hooks in.** The composer takes a message's references with `S.refs.splice(0)` when it sends (`web/src/session/composer/composer.ts`, around line 140) and puts them back with `putBack()` if the send doesn't happen. `referable()` in `canvas/core/refs.ts` gets one optional `warn(el)` that returns the warning text or nothing. The composer asks every reference before that splice and shows the answer with `confirmBox(title, body, action)` from `lib/dom.ts`, with **Send anyway** as the action. Whether its cancel button's label can be set to **Wait** I haven't checked. If the answer is to wait, nothing has been taken, so nothing needs putting back. Other kinds of item could use the same hook later.

## The interface

- **Starting to share.** The window's tab menu and Ctrl+K get "Share this window…", registered as a command like the others (`web/CLAUDE.md`). A dialog, built like the Multiplayer panel's (`hostDialog`), lists the connected members, each with a View or Edit picker, and **Stop sharing**. Only the owner or the host sees it. A shared window's tab shows a people icon and the colours of the members in it now.
- **Member colours.** `tokens.css` gets eight presence tokens, `--p-1` to `--p-8`, derived from the colour scheme like the others, since `DESIGN.md` forbids raw colours. This gives colour a new meaning beyond the action colours, so a name always sits beside it and colour is never the only signal.
- **Cursor.** A small arrow in the member's colour, with their name in a square-cut label (no pills, and no glow or blurred shadow, per the performance rule). It moves by `transform` once per frame (`perFrame()`), and under `prefers-reduced-motion` it jumps instead of gliding. A view-only member's label carries a mark.
- **Out of date.** A strip at the top of the window, "Out of date, fetching the latest version", with the body read-only (`data-state="stale"`). It goes away by itself.
- **Conflict.** A marker in the margin beside the clashing text, or on the item for a field (`data-state="conflict"`). The tab stays visible in the minimal interface, since this state waits on the user. Clicking the marker opens two columns, Mine and Theirs, with **Keep mine**, **Keep theirs** and **Keep both**, fully usable from the keyboard. The choice is an ordinary update that everyone receives.
- **Highlight.** A tool in the Draw toolbar, in your colour. A view-only member doesn't see it. Clicking your own highlight removes it. The key isn't chosen yet: H is Hand and P is the pen, so check the `?` sheet when picking.
- **View-only windows.** Editing controls are disabled. Selecting and copying still work.
- **Phones.** The member list collapses to a count. Check at 390px, and in light and dark, as the root `CLAUDE.md` asks.

## Wire protocol and transport

The CRDT runs in the page, so the page sends and receives shared-window traffic on both transports.

**Up (a member's page to the host), in batches.** At most one request every 100 ms carries everything the page has to say, as a list of frames. Binary parts are base64.
- `update {win, base, update}`: a Yjs update. `base` is the highest sequence number the sender had applied. The answer is `{seq}`, or a refusal (`stale`, `view-only`, `too-big`, `rate`) with the latest sequence number.
- `presence {win, cursor?, selection?, now?, via?}`: not stored.
- `hash {win, seq, hash}`.
- `fetch {win, after}`: the answer is the latest snapshot plus the updates after it (or only the updates), and `latest`.
- `create`, `delete` and `rights {win, member, right}`: the owner or the host only.

**Down (the host to members), as events** on the path guests already have: the `/v1/events` poll on Tailscale, `event` frames on WebRTC.
- `su {win, seq, by, via, update}`: a sequenced update.
- `sp {win, by, …}`: presence.
- `sh {win, seq, hash, by}`: a hash report.
- `sm {win, members}`: rights changed.
- `sx {win}`: the window was removed.

The server sets `by` from the guest's invite and assigns `seq`. `via` ("hand" or "agent") is what the sender's page said, so it's a label, not proof. Events go to the window's members only (`pushLocked` for each member, not `broadcast`, which reaches every guest).

**Lost events are expected.** A guest keeps at most 500 undelivered events (`maxEvents` in `internal/share/host.go`), and older ones are dropped. A gap in `seq` is how a page finds out it is behind, and it sends `fetch`. Presence events can simply be dropped.

**Why its own lane and not ordinary calls.** The host's page relays guests' calls at most three at once (`MAX_RELAYS` in `rtc.ts`), because each holds one of the browser's few connections to your server, and a named command can hold one for minutes. Typing and presence sent as ordinary calls would queue behind a long command. So `shared` calls are short (bounded at 5 seconds), batched, and skip that queue. They still enter through `Host.Call`.

**The host's own edits** go from the host's page straight to its server, as the name `host`.

**WebRTC:** batches ride the data channel as `call` frames and events as `event` frames. A reload ends the channel, as today, and both tabs must stay open.

**Tailscale:** the guest's page posts the batch to its own server, which forwards it to `/v1/call`. Events come back on `/v1/events` and reach the page on its one event stream (the `s=` part), so there is no new request per window, which the root `CLAUDE.md` forbids. **The page still has to be open**: the Yjs copy lives in the page, so a closed tab can't edit or hash. What Tailscale removes is the relay and the reload problem, since after a reload the page just fetches again.

A stroke is written when the pen lifts. While it is being drawn, others see a preview through presence.

## Safety

- **Guest-written content can't be checked by the server.** Updates are opaque to it, so safety moves to rendering. Checked: Markdown goes through DOMPurify (`md()` in `web/src/lib/markdown.ts`), which forbids forms, iframes, objects and inline styles, and loads pictures only from data and blob addresses, GitHub, and this server's own origin. Mermaid uses `securityLevel: 'strict'` (`web/src/items/diagram.ts`). **Still to check:** a picture pointing at this server's own origin makes the viewer's browser send a GET to their own Drawa. The GET routes I read (`getRoutes` in `internal/server/handler.go`) look read-only, but every one needs an audit before shared Markdown ships. DOMPurify also keeps `data-*` attributes such as `data-enhance`, which only triggers code highlighting and diagram drawing, so it looks harmless.
- **Text from other members reaching your agent is data.** When your agent reads a shared window with `canvas_read`, the text is labelled untrusted, as for guests' diffs and note items.
- **A member's agent has no more rights than the member.** It reads a shared window the member references and edits it only if the member may. What it reads from other members is data, labelled untrusted, as above.
- **Names in presence and the warning come from the host's server**, not from what a member's page claims.
- **"Via an agent" is a claim, not a fact.** The server knows who sent an update, not how it was made, so the page's word is shown as a label and no rule depends on it.
- **Kick** stops a guest's updates at once. Their content stays.
- **A hash is not authentication.** It detects a copy that is behind or broken. Who may write is decided by the guard and each member's right.

## Phases

0. **Prerequisite:** a decision on Yjs, a spike on conflict detection, unique guest names in Invite, and an audit of the server's GET routes.
1. **One shared window:** a shared doc or note with live text, view or edit rights, per-person placement, cursors, "by hand or via an agent" on every change, the warning when you send a message that references a window others are editing, and the content hash that makes an out-of-date copy read-only. This is the smallest end-to-end version, and it lets Prajwol see your edits live.
2. **Shared frames:** drawings and several items in one frame, and highlight mode.
3. **History:** snapshots, looking back and revert.
4. **The resolver:** conflict markers and the choose-a-side flow.
5. **Pictures:** shared images, uploaded to the host and fetched through the guard.

## Open questions

1. Is Yjs approved as a new dependency?
2. Can a viewer see which members are editing right now? I assume yes.
3. Should a shared window you own stay on the host's machine if you leave? I assume yes, until you delete it.
4. Is a member allowed to copy a shared window's content into a local window? I assume yes, since they can already read it.
5. Highlights: should they stay until removed (my assumption), or fade after a few seconds, or both as two options?
6. Should viewers be able to add a temporary pointer-style highlight that isn't saved? I assume no.
7. **Editing, for the warning:** I read your note as "list members who edited this window in the last 10 minutes, and mark those within the last 5 seconds as editing now". Is that what you meant? The sentence says "are editing", which is odd for someone who stopped 8 minutes ago. Should it say "have edited" for them?
8. Should the warning only advise (Send anyway), as I assume, or block sending while someone is editing?
9. Hash: SHA-256, as I recommend, or MD5 as you asked, with its extra code on the page?
10. Is a short lag allowed (about 2 seconds behind can still edit), or must a copy be exactly the latest before every edit? Exact would make two people typing at once reject each other's keystrokes.
11. Must guest names be unique within a sharing session? Rights are keyed by name, and Invite doesn't refuse a duplicate today. I assume yes, and that Invite refuses one.
12. Are eight new presence colours (`--p-1` to `--p-8`) acceptable, given `DESIGN.md`'s rule that colour carries meaning? I assume yes, with a name always beside the colour.
13. A snapshot is only trusted once a second member's hash agrees with it, so a window with one editor keeps its whole log until the 16 MB limit. Is that acceptable?
14. Which key picks the highlight tool?

## Test plan

**Go** (`internal/share`, table tests like `guard_test.go` and `host_test.go`):
- Sequence numbers are assigned in order, and a stale `base` is refused.
- A viewer's update is refused. Too-big updates, rate limits and the member cap are enforced.
- A kicked guest's updates stop at once.
- Events reach members only, and a gap in `seq` is recoverable through `fetch`.
- Snapshot rules: only editors upload, three are kept, and the log is trimmed only up to a snapshot a second member confirmed.
- A member's right never exceeds their role's ceiling, and Invite refuses a duplicate name.
- Audit lines: one per refusal, and summarized update lines.

**TypeScript** (`*.check.ts`, run with `cd web && pnpm dlx tsx <file>` as the others are). Keep these as pure functions so they can be checked without a browser:
- The hash input is canonical: placement is excluded, and key and id order don't matter.
- **Convergence:** two copies fed the same updates in different orders hash equal. This is the most important check.
- The conflict rules: concurrent or not (from `base` and `seq`), and overlap against no overlap.
- The warning text for 1, 2, 3 and 5 editors, including "1 other user".
- The "editing" test: 10 minutes against 5 seconds, per window, viewers excluded.

**By hand**, per the root `CLAUDE.md`: two browsers on two profiles, screenshots in light and dark, a reload (placement survives and content refetches), a dropped connection (the window turns read-only, then recovers), 390px width. The WebRTC and Tailscale paths need two real machines, which can't be run in CI.

## Changes to the repo's guides when it is built

- **Root `CLAUDE.md`:** a Server bullet for shared windows (`internal/share/shared.go`, the `shared` tool, member-only events, storage under `.drawa/shared`, rights and the role ceiling); the performance rules gain batching at 100 ms, hashing at most once a second, and cursors moved by `transform`; the security rules gain "content from other members is untrusted at render time".
- **`web/CLAUDE.md`:** the shared-window folder and its modules, the new optional `warn(el)` on `referable()`, a new `types/shared.ts` for the enums (kinds, conflict kinds, rights), and the highlight tool in the Draw toolbar.
- **`web/DESIGN.md`:** the presence colour tokens and the cursor label rule.
- **`docs/multiplayer.md`:** a link to this design and a line in its code map.
- **`CONTRIBUTING.md`:** a shared-window sync box in the architecture diagram.
- **`README.md`:** a paragraph in the Multiplayer section.
- **`web/package.json`:** Yjs, only if you approve it.

## Checked against the code

Confirmed as written: the action log and `defineAction` (`web/src/lib/actions.ts`); `items/group/` and `groupink`; `referable()` in `canvas/core/refs.ts`; the composer's reference handling and `putBack`; `confirmBox` in `lib/dom.ts`; Mermaid's strict mode; the guard path through `Host.Call`; the channel frames and the Tailscale routes (`/v1/hello`, `/v1/call`, `/v1/events`).

Corrected in this version:
- Canvas modes are not a registry, so the highlight is a tool in the Draw toolbar, not a new mode.
- On Tailscale the page must stay open, because the Yjs copy lives in it.
- Typing and presence can't use ordinary calls, which queue three at a time behind long commands.
- "Via an agent" can't be proved by the server.
- Guest names aren't unique today.
- Markdown is sanitized with DOMPurify. The same-origin picture case still needs an audit.

Not checked: the full list of GET routes, whether `confirmBox`'s cancel label can be set, and how Yjs behaves under the staleness rule.

## Not in this concept

- Live sharing of files on a guest's machine. Files already go through the host's tools.
- Terminals.
- Editing offline and merging later.
- Shared-window tools for a guest's shared card, the agent that works on the host's project through `drawa_host`. It has none at first.
- More than one host per shared window.
