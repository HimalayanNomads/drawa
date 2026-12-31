# Multiplayer

Multiplayer lets teammates' coding agents (Claude Code or Codex, each on its own machine and its own account) work on **your** project through your Drawa. Nothing is synced and no cloud server holds code: every file read, search, git query, edit and command runs on your machine, through one guard, so guests always see your live files. Edits wait for your approval.

It also covers **handoff**: when your agent hits its usage limit (the 5-hour window, say), Drawa offers the work to a connected teammate. Their agent starts from a short brief (the task, your own messages, where the work stopped, what changed) and reads the rest of the conversation in pages only if it needs it, then carries on against your live files. If you're about to go offline, an **offline handoff** gives them a copy of the files they may read instead, and their changes come back later as ordinary proposals.

The person sharing is the **host**; everyone who joins is a **guest**.

## Quick start

1. **Host:** Ctrl+K → *Multiplayer: share or join a project* → **Start sharing**. Type the guest's name, pick a role and press **Make invite code**.
2. Send the invite code (`drawa-invite.…`) to the guest by any chat. It holds a one-time key for that guest: send it only to them. The code works for one connection, within 30 minutes; after that, make a new one.
3. **Guest:** Ctrl+K → *Multiplayer* → paste the invite → **Join**. Send the reply code (`drawa-reply.…`) back.
4. **Host:** paste the reply → **Connect**. The guest shows as connected under *Guests*.
5. **Guest:** **New session on their project** opens a card whose agent uses the host's tools.

The toolbar's people button appears while you share or have joined; its badge counts edits waiting for you.

Shared windows (a scratchpad written together, live) build on this: see [shared-canvas.md](shared-canvas.md).

## Architecture

```mermaid
flowchart LR
  subgraph guestbox["Guest's machine"]
    gagent["Guest's agent (Claude Code / Codex)"] -- "MCP: /share-mcp/card/token" --> gserver["Guest's Drawa server (share.Link)"]
    gserver -- "relay lines on /api/events" --> gpage["Guest's Drawa page"]
  end
  subgraph hostbox["Host's machine"]
    hpage["Host's Drawa page"] -- "POST /api/share call (NDJSON)" --> hserver["Host's Drawa server (share.Host)"]
    hserver --> guard["Guard: paths, roles, denylist, rate limit, audit"]
    guard --> files["Project files, git, sandboxed commands"]
  end
  gpage <-- "WebRTC data channel (DTLS)" --> hpage
  gserver -. "Tailscale (WireGuard): /v1/call, /v1/events" .-> hserver
```

- **Hub and spoke.** Guests connect only to the host, never to each other. The host's server is the single source of truth.
- **Host tool server** (`internal/share`): `read_file`, `list_dir`, `grep` (streamed in chunks), `git_status`, `git_diff`, `propose_edit`, `run_named_command`. Every call goes through `Host.Call`: authenticate the token, reload `share.json` if it changed, check the role, rate-limit, run the tool, append to the audit log.
- **Guest side** (`share.Link`): a card started from the panel is marked `shared`; its agent gets a `drawa_host` MCP server (`/share-mcp/<card>/<token>`, reachable only by that process) and loses its own file tools (Claude: `--disallowedTools Read,Write,Edit,MultiEdit,NotebookEdit,Glob,Grep,LS,Bash`), so every file operation goes to the host. Read-only tools are pre-approved; `propose_edit` and `run_named_command` still ask the guest first.
- **Directory listings** are cached per guest role and dropped when a file under them changes.
- **Live sync.** After any write (an approved edit, or the host's own changes, which a watcher finds from `git status` every 2 seconds while guests are connected), the host sends `file_changed {path, hash}` to every guest whose role may read that path. A guest's agent sees these as a short notice at the top of its next tool result, so it knows to re-read.

### Sequence: an edit, then a handoff

```mermaid
sequenceDiagram
  participant GA as Guest's agent
  participant GS as Guest's server
  participant GP as Guest's page
  participant HP as Host's page
  participant HS as Host's server
  participant H as Host (person)
  GA->>GS: read_file notes.txt
  GS->>GP: relay {id, tool, args}
  GP->>HP: data channel: call
  HP->>HS: POST /api/share {op: call}
  HS-->>HP: NDJSON chunks (sha256 + text)
  HP-->>GP: data channel: answer
  GP->>GS: POST /api/share {op: answer}
  GS-->>GA: file text and its hash
  GA->>GS: propose_edit {path, diff, baseHash}
  GS->>HS: (same route)
  HS->>HS: hash still current? apply to a temp copy, run checks
  HS->>H: Proposed edits: diff with Approve / Reject
  H->>HS: Approve
  HS->>HS: re-check hash, write atomically, bounce clashing proposals
  HS-->>GA: approved, new sha256
  HS->>GP: file_changed to every guest that may read it
  Note over H,HS: later, the host's agent hits its usage limit
  H->>HP: Review and send the handoff
  HP->>HS: send the reviewed brief and the whole conversation
  HS->>GP: takeover
  GP->>GS: fetch the brief (plus the changed files the guest's role can see)
  GP->>GA: new shared card with the brief as its first message
  GA->>HS: get_transcript {page}, only when the brief isn't enough
```

## Transports

Tried in order; each failure is recorded and the panel lists every one, so a failed connection says what was tried and why it failed.

### 1. WebRTC (default)

A data channel between the two **Drawa pages**, encrypted by DTLS. Signaling is copy-paste: the invite code carries the host's offer (SDP with its ICE candidates, deflated and base64url'd), and the reply code carries the guest's answer. Only public STUN is used (`stun:stun.l.google.com:19302`), no TURN, so two machines behind NATs that can't hole-punch won't connect; the guest then falls back to Tailscale.

The WebRTC stack lives in the browser because Go's standard library has none and Drawa's server takes no third-party modules. So:

- **Both Drawa tabs must stay open** while working. The page relays calls between its server and the channel.
- **A reload ends the channel.** Both servers then mark the link down (calls fail at once with a message saying so), and reconnecting needs a new code and reply, since copy-paste signaling has no way back on its own. **New code** on the guest's row makes one: the guest comes back as themselves, with their waiting edits, shared windows and the work they hold, and their old token stops working. Tailscale has neither limit.
- If the reply isn't pasted within 2 minutes, the guest tries Tailscale too, and goes on waiting for the reply for 30 minutes; **Try Tailscale now** skips the wait. A connection that drops for less than 15 seconds comes back by itself.
- A guest who comes back with a new code is told what they missed: that they hold the work or that the host wants it back, and what was decided on their edits. A card that has the work already keeps it.

**Signaling is pluggable.** `Signaler` in `web/src/session/share/signal.ts` has two methods: `offer(invite) → reply` on the host and `answer(reply)` on the guest. `copyPaste()` is the only implementation today. A relay (a tiny server that only passes codes along, never project data) would be another `Signaler`; nothing else changes.

### 2. Tailscale

When the host is on a tailnet, sharing also listens on the host's first Tailscale address (100.64.0.0/10 or fd7a:115c:a1e0::/48) on a random port, and the invite includes it. The guest's **server** connects directly, server to server; no tab needs to stay open, and reloads don't matter. A host that stops answering shows as disconnected until it answers again. Traffic is encrypted by WireGuard.

A guest whose server hasn't asked for events for 90 seconds (they left, quit, or their machine sleeps) shows as not connected, so work isn't handed to nobody; they're back with their next request.

Setup: install Tailscale on both machines, sign in to the same tailnet, and make sure the tailnet's ACLs let the guest's machine reach the host's. Nothing to configure in Drawa. The listener checks the `Host` header against its own address, refuses requests with an `Origin`, and requires the guest's token as a bearer token. The guest's client dials only loopback or tailnet addresses and never uses a proxy (`internal/tailnet`). Since 100.64.0.0/10 is also carrier-grade NAT space, an IPv4 address there counts only on a Tailscale interface (`tailscale*`, or `utun*` on macOS): the host listens only on those, and the guest's connection to such an address must leave from one of them.

## `.drawa/share.json`

Optional. Without it, the roles are `reader` (read everything not denied) and `editor` (also propose edits to anything not denied), and no command can run. Unknown keys are an error, and so is a file that doesn't parse: sharing won't start (or keeps the last good rules mid-session) rather than run on rules you didn't mean. It's re-read when it changes. If it disappears mid-session (a branch without it), the rules already in force stay.

```json
{
  "roles": {
    "reader":   { "read": ["**"], "write": [] },
    "frontend": { "read": ["**"], "write": ["web/**"], "commands": ["test", "lint"], "perMinute": 60 },
    "editor":   { "read": ["**"], "write": ["**"] }
  },
  "deny": ["data/customers/", "*.sqlite"],
  "commands": {
    "test":  { "argv": ["env", "GOMODCACHE=/home/me/go/pkg/mod", "go", "test", "./..."], "timeoutSeconds": 300, "memoryMB": 2048 },
    "lint":  { "argv": ["pnpm", "--dir", "web", "run", "lint"] },
    "build": { "argv": ["pnpm", "--dir", "web", "run", "build"], "write": true, "outputs": ["web/dist/"] }
  },
  "checks": ["lint"],
  "sandbox": { "readOnly": ["/home/me/go/pkg/mod"] }
}
```

- **Patterns** are gitignore-like: `*` within a path segment, `**` across segments, a trailing `/` for a folder and everything under it, and a pattern without `/` matches a name at any depth. A leading `/` anchors a pattern at the project root (`/config/prod.yml`, `/secret.txt`). A pattern with an empty or `.` segment (`a//b`, `./a`), `..`, a space at either end, braces (`*.{a,b}`), `[!…]`, or a glob that doesn't parse (`data/[ab`) stops `share.json` from loading, so a typo can't leave a denylist matching nothing.
- **`roles`**: `read` and `write` lists of patterns; `commands` limits which named commands the role may run (omitted: all of them); `perMinute` is the role's rate limit (default 120 tool calls a minute).
- **`deny`** (a pattern that names a folder hides everything in it, with or without the trailing `/`) adds to the built-in denylist, which always wins over any role, matched case-insensitively, and to whatever a denied link leads to: `.env*`, `*.env`, `*.pem`, `*.key`, `*.p12`, `*.pfx`, `*.jks`, `*.keystore`, `id_rsa*` and the other SSH key names, `.netrc`, `.git-credentials`, `.pgpass`, `.npmrc`, `.pypirc`, `credentials.json`, `.ssh/`, `.aws/`, `secrets/`, Terraform state and variables (`*.tfstate`, `*.tfvars`, `.terraform/`), `.kube/`, `kubeconfig`, `.docker/`, `.htpasswd`, `.vault-token`, `*.kdbx`, `*.ppk`, `.git/`, `.drawa/`. **Files git ignores aren't hidden by that alone:** a role that reads `**` can read a local database or log by its path, so name those in `deny`. Writes are also always refused to files that configure tools which run code: `.claude/`, `.codex/`, `.mcp.json`, `opencode.json`, `.opencode/`, `.gemini/`, `.cursor/`, `.githooks/`, `.husky/`, `.pre-commit-config.yaml`, `lefthook.yml`, `.vscode/`, `*.code-workspace`, `.idea/`, `.zed/`, `.nvim.lua`, `.exrc`, `.vimrc`, `.devcontainer/`, `.envrc`, `.gitmodules`, `.gitattributes`.
- **`commands`**: name → `argv` (never a shell string), `timeoutSeconds` (default 300), `memoryMB` (default 2048, the data size limit, enforced on Linux; `/tmp` holds as much again with bubblewrap 0.7 or newer), `write` (for a build or formatter that writes files). Every command runs on a temporary copy of the project, never on the project itself. Without `write` it can't change even the copy. With it, when the command ends its changes are brought into the project, whatever its exit code. What only you may change stays behind: denied files, agent instructions, CI, build and install files (and what a link of that name leads to), `node_modules`, links, any file you changed while it ran, and any file of yours that git ignores (a local database, say), unless the command's `outputs` list it (`"outputs": ["dist/"]`; without it only the first build's `dist/` arrives). The guest is told what was left out, and the audit log lists both. A command that hits its time limit, or whose guest is kicked, changes nothing. The copy is the same one checks get (below): it has no files git ignores but `node_modules` (so not a `.venv` in the project either), a build starts without its earlier output and can't delete it, and a project with over 20,000 files or 512MB is too big for commands. Guests can only name commands, and one guest runs at most two at once.
- **`checks`**: commands run on a temporary copy of the project with a proposed edit applied, before it reaches your review, two proposals at a time. Each looks at the edit as it was proposed, not as a formatter before it left it. Their output shows beside the diff. A check runs the guest's proposed code before you've approved it (inside the sandbox, on a copy without denied files), so name only checks you'd run on an untrusted patch. The copy has no files git ignores, except that `node_modules` is there read-only (a check that writes in it, a cache say, needs its cache moved).
- **`sandbox.readOnly`**: extra absolute folders mounted read-only for commands (a toolchain or package cache under your home folder). Commands start with an empty environment and `HOME=/tmp`, so tell them where it is through `env`, as `test` does above for Go's modules. For a Node from nvm: `["env", "PATH=/home/me/.nvm/versions/node/v22.0.0/bin:/usr/bin:/bin", "npm", "test"]`.

## Edits

`propose_edit` takes a unified diff of one file plus the sha256 of the file as the guest read it. A guest can have 100 edits waiting at once.

1. **Stale base:** if the file changed since, the edit is refused at once; the guest re-reads and redoes it.
2. The diff is applied to a copy (hunks may sit a few lines off; context must match), then `checks` run on a temp copy of the project.
3. It shows under **Proposed edits** with the diff and check results. The diff you see is made again from the file as it will be written, not copied from the guest; an edit no diff can be made for (a binary result, a very long one) is refused. What happens next depends on that guest's setting (below).
4. On approval the hash is checked again and the file written atomically. **The first approved edit wins**: other pending edits of the same file on the same base are bounced, and their guests re-read.

### Who approves: per guest

Each guest's row has an **Edits** picker, so one teammate's edits can be written straight away while another's wait. Every guest starts on **Ask me**. An edit is decided under the setting it was proposed in, and only while the guest is still in it: switching to **Allow everything** never writes an edit proposed under **Ask me** (even one whose checks are still running), and switching back to **Ask me** stops a review that's already running from writing.

| Setting | What happens to that guest's edits |
|---|---|
| **Ask me** | Each one waits for **Approve and write** or **Reject**. |
| **Auto review** | Your own Claude Code (your account) reviews the diff, run with no tools at all (`--tools ""`), no MCP servers, only your user settings, in an empty folder: whatever the diff talks it into can change its answer and nothing else. Other agents can't promise that headless, so they don't review; without Claude Code the setting is off. If it answers exactly `{"verdict":"approve",…}` the edit is written; any other answer (a flag, an error, an answer that doesn't parse) leaves it waiting for you with the agent's reason shown. The agent can say yes for you, never no. Edits whose checks failed or whose diff is over 64KB aren't reviewed; at most two reviews run at once. Each review costs tokens on your account, roughly doubling what an edit costs. |
| **Allow everything** | Each one is written as soon as its checks pass; one whose check failed waits for you. |

In **Auto review** and **Allow everything**, edits to files that steer agents, CI or the build (`CLAUDE.md`, `AGENTS.md`, `GEMINI.md`, `.agents/`, lockfiles, `requirements.txt`, `*.config.ts` and the like, `.github/`, `.gitlab-ci.yml`, `.circleci/`, `Jenkinsfile`, `package.json`, `Makefile`, `CMakeLists.txt`, `build.gradle`, `pom.xml`, `go.mod`, `pyproject.toml`, `Cargo.toml`, `Dockerfile`, Compose files, installed packages in `node_modules/` and the like, at any depth; the full list is `BuiltinAlwaysAsk` in `config.go`) still wait for you, whether the guest names them, a file such a name links to (`CLAUDE.md -> docs/agents.md`), or a symlink that leads to them (`notes.md` → `CLAUDE.md`, `docs/` → `.github/`). This is checked again just before a setting writes.

In every setting the guard (role paths, the denylist, the write denylist) and the base-hash check run first and again on writing: a setting only changes who says yes. Each edit shows who approved it (you, your agent, or automatically), and the audit log records setting changes, reviews and approvals with `by`.

The reviewer gets the guest's diff on stdin between two lines holding a random boundary the guest can't know, with a prompt that treats everything inside as data and answers `ask` to anything that talks to a reviewer. Its reason reaches only your panel, never the guest.

`propose_edit` waits up to 4 minutes for your decision and then answers "pending"; the guest's agent gets the outcome as a notice on its next call. For a guest on WebRTC it waits only 3 seconds: its call holds one of your page's few connections to your server while it runs, so a few slow decisions mustn't block your own requests (the page also relays at most three guest calls at once).

## Usage-limit handoff

- **When:** a card's agent reports a usage-limit rejection (Claude Code or Codex) and the card has no fallback agent of its own to switch to, or the card is past 90% of its 5-hour window while a turn runs (offered once per window). You only see the offer while sharing with at least one connected guest.
- **Start a handoff** from the session header, its right-click menu, or a guest's row in Multiplayer. The header and menu also work when the session is pinned in the sidebar. **Fallback · Hand off to a guest** offers a teammate handoff at the model's limit.
- **Brief and conversation:** Drawa builds two things from the saved user and assistant turns (earlier provider sessions on the card included). The **brief**, at most 16 KiB and usually 1 to 3, is what the receiving agent gets as its first message: the task, your latest request, where the work stopped (the last reply, cut at 2,000 characters), and your earlier messages, oldest first. The host adds a list of uncommitted changed files with line counts, filtered to what the guest's role can see: names, never contents. The **conversation** (at most 1 MiB, newest turns kept) stays on the host. The agent reads it in pages of about 24 KiB with the `get_transcript` tool, only for detail the brief leaves out, so nothing is lost and nothing is paid for until needed. You review and edit the brief before sending.
- **Who takes over:** the first connected guest in the panel's order is suggested. The host can choose another guest before sending. The guest confirms unless they have enabled automatic takeover. If they decline, the host is told and the work is theirs again. Only Claude Code and Codex can work on a host's project: Drawa refuses to start a shared card with another agent. A shared card belongs to the host it was made for: it refuses to send while you're joined to another one, also when it's opened again from History.
- **Hand back:** taking the work back lets the guest review and send a brief and their conversation, any time until you hand the work to someone else. The brief goes to the host's review dialog. The conversation is saved as `.drawa/handoff/handback-<id>.md` (guests can't read `.drawa`, and git ignores it), and shown in the same dialog. The host's agent is pointed to it only if the host ticks *Let my agent read the guest's whole conversation too*, since it's text someone else wrote. A takeover, a release or a returned brief that arrives while a page reloads is asked about again when it's back.
- **Offline handoff:** tick *I'm going offline* in the handoff dialog. The host packs a snapshot of the files the guest's role may read: tracked and untracked files git doesn't ignore, never a denied file, symlink or `.git` history, at most 8 MB a file and 128 MB in all. Repositories and submodules inside the project go along; ignored ones, linked worktrees and files that are too big are left out, and the guest and their agent are told which. The guest always confirms (automatic takeover doesn't apply), and their Drawa unpacks it under `~/.drawa/handoffs/<id>/project` as a git repository with one commit. Files that configure an agent or editor (the write denylist, such as `.claude/` and `.mcp.json`) are left out while unpacking, so the host's hooks never run on the guest's machine. A new card works in that folder with the agent's own tools and needs nothing from the host once the copy is fetched: stay online until Drawa says the guest has it, which it does only once the copy is unpacked there. Only Claude Code can run it: it starts with the user's own settings, never the folder's. The brief is its first message, and the conversation is `.drawa/handoff/transcript.md` in that folder. When both are connected again (a new invite), **Send changes back** in the guest's Multiplayer panel proposes every changed or new file against the snapshot's version, or against the version you already took from an earlier return, so work can go back more than once. The guest is told about each one that isn't written, and about changes a diff can't carry (binary or empty files, text that isn't UTF-8, links, repositories made in the copy, the executable bit), to pass on another way. The work goes back only to the host it came from: that project, in that folder, on that machine. If its card was closed, **Open** beside it in the Multiplayer panel carries on in the same copy. Each one goes through the guard, the base-hash check and the guest's approval setting like any edit. A file you changed meanwhile comes back stale and needs redoing, and deletions are listed for you to make by hand.
- **Transport:** the takeover event carries an ID. Only the selected guest can fetch the brief, the conversation pages and the snapshot, through the same authenticated connection used for project tools, and only while they hold the work. The guest's agent can call `get_transcript` but not the page's own calls (brief, snapshot, handback). These stay in memory on the host, and their text is left out of the audit log.

## Security and threat model

**Assets:** the host's files and secrets, the host's machine, each person's agent account.

**Enforced in code, never by prompt:**

| Threat | Defence |
|---|---|
| A guest reads secrets | Built-in denylist (always wins), role allow-lists, case-insensitive matching; a denied file's name and hash never reach guests in change events; grep, `git_status` and `git_diff` also look in the repositories and submodules inside the project (up to 4 folders deep), under the same rules; `git_diff` of a folder lists the changed files first and checks each one; denied files are hidden inside the command sandbox and left out of the copy checks run on |
| Path tricks (`../`, absolute paths, symlinks out of the project, NUL, backslashes) | Every path is cleaned, then resolved through symlinks, and both forms are checked against the project root and the rules (listings check each entry under both too); after a file is opened, the path the kernel reports for it (Linux and macOS) and the file the guard resolves again must both agree; the live feed doesn't follow a link to a denied file or out of the project |
| A guest writes something that runs code later (hooks, editor or agent config) | Built-in write denylist, in every approval setting; agent, CI and build files, and any file or folder whose name starts with a dot, wait for the host in every setting, checked by name and by where a link leads; under **Ask me** every write needs the host's approval |
| A guest's diff talks the host's reviewer into approving, or into doing something (Auto review) | The reviewer runs with no tools, no MCP servers and in an empty folder, so it can only answer; the reviewer and the host see a diff Drawa makes from the result, not the guest's; it is data between a random boundary; agent, CI and build files always wait for the host; only an exact `approve` verdict writes, anything else waits for the host; failed checks and big diffs are never auto-reviewed; the guard still applies |
| Lost or racing edits | Base-hash check on proposal and again on approval; first approved edit wins, the rest bounce |
| Arbitrary command execution | Only commands named in `share.json`, as argv, run in a sandbox: bubblewrap on Linux (`--unshare-all`, so no network; empty environment, and Drawa's own isn't passed to the sandbox's parent process either; only system folders and a copy of the project mounted, read-only unless the command has `write`) or `sandbox-exec` on macOS (no network, no Apple Events, no programs or services that open or script other apps, no writes outside the project copy and the run's own temp folder, nothing under `/Users`, `/Volumes`, `/private/tmp`, `/private/var/folders` or the home folder readable but the project; it still starts from `(allow default)`, untested against a `(deny default)` allowlist); in both, denied paths (`.env*`, `secrets/`, `.git/`, `.drawa/`…) are hidden, and nothing a guest runs can write to the project itself: a `write` command's changes come back from its copy only after it ends, past the same rules, without the write-denied files, agent, CI and build files, `node_modules` and links; time and memory limits (memory on Linux only), at most two commands per guest at once; the process group is killed at the limit, and when the guest is kicked. **With no sandbox installed, commands and checks are refused** rather than run bare |
| A guest floods the host | Per-guest token-bucket rate limit; output caps per tool; at most 100 edits waiting per guest and two proposals checked at once; files over 64 MB are never read or hashed |
| A stolen invite | 256-bit token per guest, compared by hash in constant time; the invite code is swapped for a new token at the first hello and expires unused after 30 minutes, so a code found later lets nobody in; the name `host` is kept for the host; **Kick** revokes one guest at once (their calls still running stop, their pending edits bounce) without ending the session; stopping sharing revokes everyone |
| Guest output steering the host's agent | Returned Markdown reaches the host's review dialog. The host must explicitly send the reviewed text to their agent |
| A malicious project shared by someone else | A project Drawa doesn't trust (a cloned URL you didn't approve) can't be shared, since its `share.json` would be attacker-written. A guest's card refuses to start without a live link |
| Cross-site requests to either Drawa | Same checks as every Drawa endpoint (Host, Origin, JSON body, `Sec-Fetch-Site`); `/share-mcp/…` refuses any request with an `Origin` and needs the card's per-process token; `/api/share` is loopback-only under `--net` (another device's page is told nothing is shared) |

**Audit:** every call is appended to `.drawa/audit.jsonl` (time, guest id and name, tool, arguments trimmed to 200 characters, result size, outcome), along with approvals, kicks and handoffs. `.drawa/.gitignore` keeps it out of git.

**Not covered:**

- A guest with read access can copy what they read. Roles are the boundary; share with people you'd give the repo to.
- WebRTC needs a STUN server (Google's public one) to learn public addresses; it sees IP addresses, not traffic.
- The host page is trusted: whoever controls the host's browser tab controls approvals.
- Codex cards on the guest keep their own shell, which runs on the guest's machine and can't reach the host's files; only the `drawa_host` tools do.

## Defaults chosen

These were picked without asking; change them in code if they don't fit:

- WebRTC runs in the browser (needs both tabs open); Tailscale runs server to server.
- A guest confirms each takeover unless they opt in to auto-accept per connection.
- Predicted handoff is offered at 90% of the 5-hour window, once per window.
- `propose_edit` waits 4 minutes for a decision (3 seconds over WebRTC); a relayed call times out after 90 seconds.
- Rate limit: 120 tool calls a minute per guest.
- Every guest starts on **Ask me**; their setting lasts while they're connected to this sharing session.
- Commands need a sandbox; there is no unsandboxed fallback.
- A turn on a shared or offline card has no Undo: it changes someone else's project, or a copy of it, not yours.
- A `!` command in an offline card runs in the copy. A shared card refuses it: it would run in your own project.
- Restarting the host's Drawa server ends sharing; guests join again with new codes.

## Code map

| Where | What |
|---|---|
| `internal/share/config.go`, `glob.go`, `guard.go` | `share.json`, patterns, the guard (paths, roles, deny, rate limit, audit) |
| `internal/share/host.go`, `tools.go`, `mcp.go`, `dircache.go` | Guests, tokens, the tool server and its MCP schemas, listing cache |
| `internal/share/watch.go`, `feed.go` | File-change events, the page feed |
| `internal/share/proposals.go`, `approval.go`, `patch.go`, `sandbox.go` | Edit proposals, each guest's approval setting and the reviewer, diff application, named commands |
| `internal/share/handoff.go` | Markdown transfer, takeover and handback |
| `internal/share/tailnet.go`, `guest.go`, `state.go` | Tailscale listener, the guest's link, the panel's state |
| `internal/tailnet` | Tailnet address checks and the proxy-free dialer |
| `internal/server/share.go` | `/api/share`, `/share-mcp/…`, the `s=` part of `/api/events` |
| `web/src/session/share/` | Codes, signaling, WebRTC, the panel, edits, handoff |
