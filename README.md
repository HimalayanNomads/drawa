<div align="center">

<img src="web/public/favicon.svg" width="72" alt="">

# Drawa

**Your coding agents, on a canvas.**

Run Claude Code, OpenCode, Codex and Antigravity side by side, watch every file they read, edit and run as a live map, and review each change without leaving the browser.

**[drawa.cc](https://drawa.cc)**

[![Latest release](https://img.shields.io/github/v/release/HimalayanNomads/drawa)](https://github.com/HimalayanNomads/drawa/releases/latest)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)
![Platforms](https://img.shields.io/badge/platform-macOS%20%7C%20Linux-lightgrey)

[Install](#install) · [Quick start](#quick-start) · [Features](#features) · [Shortcuts](#keyboard-shortcuts) · [Contributing](CONTRIBUTING.md)

</div>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero-dark.png">
  <img src="docs/readme/hero-light.png" alt="The Drawa canvas: session cards, each wired to a window of the files its agent read, edited and wrote, with a diagram beside them">
</picture>

## Why Drawa

In a terminal, an agent's work scrolls past as a transcript. Drawa lays it out as a map instead.

- **Several agents at once.** Each session is a card on the canvas: Claude Code, OpenCode, Codex or Antigravity, side by side, on the same project.
- **Work drawn as a map.** The files each agent reads, edits and writes appear in a window wired to its card, colored by what happened to them. The commands it runs collect beside it.
- **Review in place.** Click any file for its diff from every session, and approve or answer the agent from the card it's running in.

Drawa runs entirely on your machine. It drives the agent CLIs you already have, with your logins, settings, skills and MCP servers, and serves the UI on `127.0.0.1`.

## Requirements

| | |
|---|---|
| [Claude Code](https://claude.com/claude-code) | **One agent is required.** `claude` on `PATH` and logged in, for your Claude subscription. |
| [OpenCode](https://opencode.ai) | Or, instead or as well: `opencode` on `PATH`, for any other provider or its free models. See below. Tested with OpenCode 1.18.32. |
| [Codex](https://developers.openai.com/codex/cli) | Or: `codex` on `PATH` and logged in, for your ChatGPT plan or an OpenAI API key. See below. Tested with Codex 0.158.0. |
| [Antigravity](https://antigravity.google) | Or: `agy` on `PATH`, signed in once by running `agy` in a terminal. Limited: see below. Tested with agy 1.2.16. |
| `git` | Optional, 2.36 or later. Powers the Git window and file history. |
| [`gh`](https://cli.github.com) | Optional. Powers the GitHub window. |
| [universal-ctags](https://github.com/universal-ctags/ctags) | Optional. Code symbols: `Ctrl+K` finds functions, classes and the like by name, and clicking a name in a diff shows where it's defined. `brew install universal-ctags` on a Mac. Turn it off in Settings. |
| OS | macOS or Linux. Windows isn't supported yet. |

### Choosing an agent

No Claude subscription? [OpenCode](https://opencode.ai) is an open-source coding agent that works with most model providers (OpenRouter, Google, OpenAI, local models and more), [Codex](https://developers.openai.com/codex/cli) is OpenAI's, and [Antigravity](https://antigravity.google) is Google's. With any installed, **New session ▾** in the toolbar offers it next to Claude Code, and each session card picks its model from that agent's list. Drawa's startup check lists the agents it finds, and warns if a version isn't the one Drawa was tested with.

| | Claude Code | OpenCode | Codex | Antigravity |
|---|---|---|---|---|
| **Sign in with** | Your Claude subscription | Any provider, via `opencode auth login`; its own free models need no key | Your ChatGPT plan or an OpenAI API key, via `codex login` | Your Google sign-in, via `agy` in a terminal |
| **Install** | [claude.com/claude-code](https://claude.com/claude-code) | `curl -fsSL https://opencode.ai/install \| bash` ([docs](https://opencode.ai/docs)) | [Codex CLI docs](https://developers.openai.com/codex/cli) | [antigravity.google](https://antigravity.google) |
| **Tested with** | Not pinned | 1.18.32 | 0.158.0 | 1.2.16 |
| **Approvals, files and commands windows, canvas tools, history** | ✓ | ✓ | ✓ (looking at the canvas never asks) | Files, commands and history; no approvals (turns down edits) unless in Allow everything; no canvas tools |
| **Pasted images** | ✓ | ✓ | ✓ | – |
| **Sub-agents** | Own window | Own window | One row, not their own window | – |
| **Auto mode** | ✓ | – | – | – |
| **Effort setting** | ✓ | – | – (uses its default) | – (models name their own level) |
| **Usage windows in the status line** | ✓ | – | ✓ (ChatGPT plan; none with an API key) | – |
| **Take back a queued message** | ✓ | – | – | – |
| **Memory per session** | Its own `claude` process | About 300 MB (its own `opencode` server) | About 250 MB (its own `codex app-server`) | Its own `agy` process |

Neither OpenCode, Codex nor Antigravity has an agent-specific process limit: set `DRAWA_MAX_LIVE` if your machine needs one. The Git window's **Write with ▾** picks which agent writes commit messages and pull request descriptions.

- **OpenCode privacy.** A session's prompts, and the files it reads, go to the provider you pick. OpenCode's free models are run by third parties that may use what you send to improve their models (check [OpenCode Zen's terms](https://opencode.ai/docs/zen/)), so don't use them on code you can't share.
- **Antigravity is limited.** `agy` can't ask for approval when run headless, so a card streams replies, shows the tools it calls, resumes and reopens past sessions, and writes commit messages, but anything that needs approval (most commands) is turned down and listed under the reply (since agy 1.5 its default mode edits files inside the project without asking), unless you start the session in **Allow everything** (`agy --dangerously-skip-permissions`: every tool runs without asking). There's no Stop, no mode or model switch mid-session (pick both before the first message), no pasted images, no slash commands, no canvas tools and no cost. Drawa keeps its own list of the project's Antigravity sessions in `~/.drawa/agy/`, and doesn't start one in a cloned repo you didn't trust. See [#34](https://github.com/HimalayanNomads/drawa/issues/34).
- **Codex trust.** For a local folder, Drawa marks it trusted for Codex, so, as with Claude Code, its `.codex/` settings and `AGENTS.md` load. A cloned GitHub repo you didn't trust is marked untrusted, so they don't. Either way nothing is written to `~/.codex/config.toml`.

<details>
<summary><b>How the permission modes map onto Codex</b></summary>

**Ask first** asks before edits and before any command Codex doesn't consider safe. **Plan only** never asks, nothing it runs can write, and it doesn't hand you a plan to approve: it answers in the chat. **Allow edits** approves file changes inside the project only (not in `.git`, `.codex`, `.agents` or `.claude`, and not renames out of it). **Always allow** covers a command or edit until the card's Codex process closes (after 30 idle minutes, or to stay under `DRAWA_MAX_LIVE`; it asks again after resuming), and Drawa doesn't save Codex's permanent command rules; canvas changes ask each time. A mode change applies from the next turn (a message sent mid-turn joins the running one), except that leaving **Allow everything** stops a running turn, since it can't lose full access mid-turn.

</details>

<details>
<summary><b>How the permission modes map onto Antigravity</b></summary>

Headless `agy` cannot prompt for approval during a turn. **Ask first** (the default) runs agy in its own default mode, whatever your agy settings say: reads and file edits inside the project run, and any action requiring confirmation (most commands) is automatically turned down and listed under the reply. **Allow everything** starts the session with `--dangerously-skip-permissions`, letting all tools run without asking. Modes cannot be switched mid-session; pick either before sending your first message. Other modes (**Plan only**, **Allow edits**, **Auto**) are not supported.

</details>

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/HimalayanNomads/drawa/main/install.sh | sh
```

This downloads the right [release binary](https://github.com/HimalayanNomads/drawa/releases/latest) for your OS and architecture and installs it to `~/.local/bin/drawa`. You don't need Go or Node.

Update later with `drawa --update`. For manual downloads, custom install locations and uninstalling, see [INSTALL.md](INSTALL.md).

<details>
<summary><b>Build from source</b></summary>

Needs Go 1.22+, Node 20.19+ (or 22.12+) and [pnpm](https://pnpm.io/installation) (`npm install -g pnpm`, or `corepack enable`).

```sh
git clone https://github.com/HimalayanNomads/drawa.git
cd drawa/web && pnpm install && pnpm run build
cd .. && go build -o drawa .
```

</details>

## Quick start

```sh
cd ~/my/project
drawa
```

Drawa opens http://127.0.0.1:8765 in your browser, and Claude works in that folder. Press `N` for a new session and start typing.

```sh
drawa                  # the current folder
drawa ~/some/project   # any other folder
drawa --net .          # also reachable from other devices on the network
drawa --tailscale .    # also reachable over your Tailscale network, on https (voice works there)
drawa https://github.com/owner/repo   # clones it into a cache folder and opens it (reruns reuse the clone)
drawa --clean          # removes cached clones (or pass one repo's URL)
```

Opening a GitHub URL, or a folder inside its clone, asks on each launch whether to trust the repo (only the server's own restarts after code changes reuse the answer). Answer `n` (the default) and its own `.claude/` settings, hooks, `.mcp.json`, `CLAUDE.md`, OpenCode project config, and Codex's `.codex/` config and `AGENTS.md` are ignored, since they could run commands on your machine.

`--clean` keeps any clone with uncommitted, unpushed, stashed or ignored files. Don't run it while a Drawa is open on that clone. A GitHub folder link (`/tree/main/docs`) opens the repo on its default branch.

In the message box, `/` opens skills and slash commands and `@` references files or canvas items. The message bar picks the permission mode, and the row under it the model and effort (on a phone, behind its **⋮**).

By default Drawa only answers on localhost. Pass `--net` (in any position) and, like a Vite or Next.js dev server, it also listens on the machine's network address and prints both:

```
  - Local:   http://127.0.0.1:8765
  - Network: http://192.168.1.23:8765/?token=fpKZrzCN
```

It also prints a QR code of the Network link, so a phone can open it with its camera. The Network link lets another device on the same network — a laptop, a phone — open the same workspace. It only works with its `?token=` (a fresh one each run, checked once, then kept in a cookie and dropped from the address), and an address that guesses wrong 5 times locks out for a few minutes. See [Security](#security).

`--tailscale` is the same over [Tailscale](https://tailscale.com), at an `https://<this machine>.<your tailnet>.ts.net` address: devices your tailnet's access rules let through reach it, on any network, and the browser allows the microphone there. That can include other people's devices, if you share your tailnet, so the token is what keeps it yours. It needs Tailscale on both devices, with MagicDNS and HTTPS Certificates on in its [DNS settings](https://login.tailscale.com/admin/dns). The link has a QR code and a token too, and the sharing ends when Drawa does, even if it crashes. Drawa won't start sharing on a port where Tailscale already shares something or has Funnel on.

## Features

- **Parallel sessions.** Each card is a live agent process: Claude Code, OpenCode, Codex or Antigravity, picked per session. Type any time; messages queue while the agent or its sub-agents work.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/agents-dark.png">
  <img src="docs/readme/agents-light.png" width="480" alt="The New session menu listing the installed agents: Claude Code and OpenCode">
</picture>

- **Your work, drawn as a map.** Files the agent reads, edits and writes are linked to its card and colored by action. Commands it runs collect in their own window.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/files-dark.png">
  <img src="docs/readme/files-light.png" alt="A session card wired to its files window: dom.ts edited (+2 −1), keys.ts read, and a commands window below">
</picture>

- **Review in place.** An edit waiting for approval shows its diff inside the card. Click any file for its changes from every session, plus the file itself with Markdown and Mermaid preview. Relative links in Markdown open the linked project file in the viewer; heading fragments on file links are ignored.

<img src="docs/readme/review-dark.png" alt="An edit to dom.ts waiting for approval, its diff shown inside the card above Deny, Always allow and Allow">

- **Undo an agent's turn.** Hover a message you sent and press its undo button to put the project's files back as they were before it, even ones the agent rewrote whole or deleted. Files changed again since (by a later turn, another session or you) are left alone, and Drawa lists them first. Edits someone else made to the same files while the turn was running are undone with it, and the confirm says so. It works in a git repository, for messages sent since Drawa started (with agents other than Claude Code, until the page reloads).
- **Sub-agents in the open.** Each sub-agent gets its own window showing its work as it happens, and you can message it directly.
- **Agents can use the canvas too.** They can read, create, edit and link canvas items through built-in tools, with changes going through the normal approval flow.
- **A whiteboard around your code.** Sticky notes, a Markdown scratchpad, Mermaid diagrams, pictures, pinned snippets, shapes, arrows and freehand ink; Claude can draw on it too, and does so on its own when a picture explains something better than text. `@`-reference any of them in a message, or drop them on a card.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/diagram-dark.png">
  <img src="docs/readme/diagram-light.png" alt="A Mermaid diagram Claude drew on the canvas, in full view: how a window, its reference chip and its arrows relate">
</picture>

- **Git and GitHub built in.** Browse status and history, commit and push. Repos in subfolders (a folder of cloned repos, or repos inside your project) get a group each in the Git window, with their own pull request, and the GitHub window switches between them. Open pull requests and issues through `gh`, and send a PR, its failing checks or its reviews straight to a session.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/github-dark.png">
  <img src="docs/readme/github-light.png" alt="The GitHub window pinned to the sidebar beside a session card, showing a pull request with Send to Claude, Merge and its conversation">
</picture>

- **Terminals on the canvas.** A real shell in a window: the **Terminal** button, ``Ctrl+` `` or the right-click menu opens one in your project folder, as your own user with your aliases; its tab follows the shell's title (the folder you're in) until you rename it. Run vim, htop, tmux or a dev server; a reload replays its output and picks up the same shell. While you type in it, every key goes to the shell (the window lights up); `Ctrl+\` hands the keys back to the canvas, and `i` returns. Font, size, cursor and shell are in Settings → Terminal.
  - **Ctrl+W, Ctrl+T and Ctrl+N** never reach a web page, so in a normal tab they act on the browser (Drawa asks before the tab closes). The ⤢ button on a terminal's tab goes fullscreen with the keyboard locked (Chrome, Edge), where they reach the shell.
  - **Stuck in fullscreen?** Press and hold **Esc** until the browser leaves fullscreen (about two seconds), or click the **×** that appears at the top of the screen. `Ctrl+\`, the shell exiting and the server stopping also leave it.
- **Talk to it.** The microphone in a message box (`Alt+V`) types what you say. Voice mode (`Alt+Shift+V`) works like a live voice model: it listens, sends when you pause, speaks the reply sentence by sentence as it's written (naming code and tables rather than reading them), then listens again. Talk over a reply, or press `Esc`, to stop it and say something new; say "stop voice mode" to end it. Settings → Voice → Read replies aloud: **Always** reads the focused card's replies after typed messages too, on the device you sent them from. By default it uses the browser's own speech: Chrome and Edge can run it on your computer after a one-time language download, and Drawa asks before a browser would send your voice to its maker. For private, offline voices in any browser, install natural voices for spoken replies (Piper on Linux, 90MB; Kokoro on a Mac, 325MB, with eleven voices to pick from) and whisper.cpp (voice typing) from Settings → Voice or with `drawa --voices-install [--typing] [--tiny]`; all are free and live in `~/.drawa/voices` (`drawa --voices-remove` deletes them). The microphone works only on `localhost` or https, so to talk from your phone start Drawa with `--tailscale`, not `--net`.
- **Picks up where you left off.** Resume past sessions from history. The whole layout survives a reload, and a reload re-attaches to sessions that are still running.
- **All your sessions in one list.** The **Sessions** button (`Alt+W`) lists every session: the ones that need you first, then failed (its turn ended on an error), working, done and idle, each with where it left off. Click one to go to it. **Put away** hides a session with the windows it made and leaves a chip on the canvas; click the chip to bring them back where they were.
- **Find finished work.** Settings → Notifications has separate choices for **When a turn ends** (defaults to **Show alerts**: a three-second toast with **Show** to focus and center the session while you're in Drawa, or a browser notification while you're away; sessions that fail together, as when the server restarts, share one) and **Needs you** (questions, approvals and plans: a message that stays until you answer, go to the session or dismiss it, and a browser notification while you're away), plus a per-browser **Browser notifications** switch showing the current browser permission state. Toasts skip a card already visible and focused. **Do nothing** turns those alerts off; the unread tab count and screen-reader announcements stay on.
- **A tab of its own.** Any window (a session, Git, GitHub, a plan, a terminal, a file, a scratchpad) opens in its own browser tab from its tab's button, the right-click menu (**⋮** on a touch screen) or `Shift+O`, with the whole page to itself. It stays live on the canvas too: answer in either, edits are saved.
- **Works on your phone.** Start with `--tailscale` (or `--net` on the same Wi-Fi, without the microphone) and scan the QR code. It's the same canvas, laid out for a thumb: it opens on your last session, and one finger pans while two zoom. The **⤢** on a window's tab fills the screen with it, a tap does the same for one too small to read, and the **⋮** in the message bar opens the session's settings (model, effort, context and usage limits). Your computer's own view of the canvas stays where you left it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/phone-dark.png">
  <img src="docs/readme/phone-light.png" width="300" alt="Drawa on a phone: a session between a row of buttons at the top and one at the bottom">
</picture>

- **Themes.** Light and dark, with Rosé Pine, Catppuccin, Tokyo Night, Gruvbox, Nord, Kanagawa, Everforest, Solarized and GitHub color schemes.

## Multiplayer

Teammates' coding agents (Claude Code or Codex, on their own machines and accounts) can work on your project through your Drawa: every read, search, edit and command runs on your machine through one guard, edits wait for your approval (or, per teammate, your own agent reviews them, or they're written straight away), and nothing is synced or stored in the cloud. When your agent hits its usage limit, Drawa can hand the work to a connected teammate's agent and take it back when your limit resets. Ctrl+K → *Multiplayer* to start; connections go over a direct WebRTC channel (copy-paste invite codes) or Tailscale. See [docs/multiplayer.md](docs/multiplayer.md) for setup, `.drawa/share.json` and the threat model.

A guest's session card on your project loses its own file tools and gets a `drawa_host` MCP server instead. Every tool runs on your machine, within the guest's role:

| Tool | What it does |
|---|---|
| `read_file` | Reads a file (`path`, optional `offset` and `limit` in lines) and returns its sha256 for `propose_edit`. |
| `list_dir` | Lists a folder: subfolders end in `/`, files show their size. `""` is the root. |
| `grep` | Searches git's file list with an RE2 `pattern`, optionally narrowed by `glob`, `path`, `ignoreCase` and `maxResults`. |
| `git_status` | The checkout's branch and changed files. |
| `git_diff` | The uncommitted diff of one `path` or every file the guest may see; `staged` for the staged diff. |
| `propose_edit` | Proposes a unified diff of one file against the `baseHash` it was read at. Nothing is written until the edit is approved; a stale hash is refused at once. |
| `run_named_command` | Runs a command named in `.drawa/share.json` (such as `test`, `lint` or `build`) in a sandbox and returns its exit code and output. |

Read-only tools run without asking; `propose_edit` and `run_named_command` ask the guest first.

### Multiplayer controls

Open the Multiplayer panel with Ctrl+K → *Multiplayer: share or join a project*, or, while you share or have joined, with the people button in the toolbar. Its badge counts edits waiting for you.

**As the host:**

- **Start sharing** (only for a project you trust), then **Invite a teammate**: type their name, pick a role from `.drawa/share.json` and press **Make invite code**. Send them the code, paste the reply code they send back and press **Connect**.
- Each guest's row shows their role, connection (WebRTC or Tailscale), call count and when they were last seen, with:
  - **Edits**: how their edits are approved. **Ask me** (the default) waits for you, **Auto review** has your own Claude Code review each one with no tools (the ones it doesn't call safe still wait for you), and **Allow everything** writes each edit once its checks pass. Agent, CI and build files always wait for you.
  - **↑ / ↓**: their place in the handoff order. The first connected guest gets the work when your agent hits its usage limit.
  - **Hand off**: review the conversation as Markdown and send it to their shared card. You can also open this from the session header, including when pinned in the sidebar, or from its right-click menu.
  - **Kick**: revoke their access at once. Their running calls stop and their pending edits bounce.
- Choose **Fallback · Hand off to a guest** in the model picker to use a teammate handoff when your model hits its usage limit. Drawa opens the handoff for review before sharing the conversation.
- **Proposed edits** lists each edit with its diff and check results, and your agent's verdict under Auto review. Press **Approve and write** or **Reject**.
- **Take the work back** (or **Take it back** when your limit resets) ends a guest's turn. They can review and send their conversation back, and you can review it before resuming your agent. **Stop sharing** revokes everyone.

**As a guest:**

- Paste the invite and press **Join**, then send back the reply code it shows.
- **New session on their project** opens a card whose agent works through the host's tools.
- **Take over automatically when the host hands work to me** skips the **Take it over** / **Decline** prompt on a handoff.
- **Try Tailscale now** skips waiting on WebRTC when the host is on a tailnet. **Leave** ends your connection.

**Shared windows:** while you share, right-click a scratchpad's tab (or Ctrl+K → *Share this window…*) to share it live, and give each guest **View** or **Edit**. Everyone sees the text change as it's typed, with each other's cursors and names, and each person puts the window wherever they like on their own canvas. Ctrl+Z undoes only your own changes. Sending a message that references a shared window others are editing asks first. See [docs/shared-canvas.md](docs/shared-canvas.md).

## Continue on a host

Use a second machine to finish a session or queue a one-off run for later. Drawa sends the conversation and your next instruction to a host running Claude Code or Codex. Both machines need a trusted Git checkout of the same repository and commit. Commit and sync any changes the host will need before you hand off. The host works in its checkout.

1. Put the same random key in a private file on both machines. For a new key, run `mkdir -p ~/.drawa && (umask 077 && openssl rand -hex 32 > ~/.drawa/remote.key)` on one machine and copy the file securely to the other.
2. On the host, open its checkout and start Drawa with a worker port. Use `--headless` to skip opening a browser tab. List in `DRAWA_REMOTE_HOST_NAMES` (comma-separated) every name the other machine reaches the host by, such as its Tailscale Serve name: the worker refuses requests for any other name, besides its own loopback address.

   ```sh
   DRAWA_REMOTE_KEY_FILE="$HOME/.drawa/remote.key" \
     DRAWA_REMOTE_HOST_PORT=8766 \
     DRAWA_REMOTE_HOST_NAMES="your-host.your-tailnet.ts.net" \
     drawa --headless /path/to/checkout
   ```

3. Publish the worker port privately with `tailscale serve --bg http://127.0.0.1:8766`. Copy the HTTPS URL it prints. The worker port serves the authenticated job API and the Drawa UI stays on its own port. [Tailscale Serve](https://tailscale.com/docs/features/tailscale-serve) Plain `http://` works too when the host's address is a Tailscale one (or a name that resolves to it, such as your own DNS record pointing at the host's tailnet IP behind a reverse proxy): WireGuard already encrypts that traffic. Drawa checks the address it actually connects to and refuses plain HTTP to anything else.
4. Start Drawa on your other machine with that URL and the key file.

   ```sh
   DRAWA_REMOTE_KEY_FILE="$HOME/.drawa/remote.key" \
     DRAWA_REMOTE_URL="https://your-host.your-tailnet.ts.net" \
     DRAWA_REMOTE_DESKTOP_NOTIFY=1 \
     drawa /path/to/checkout
   ```

5. With an idle Claude or Codex session selected, use **Continue on host** from `Ctrl+K`. Enter the next instruction and, optionally, a date and time. Find the completed run, including its output, under **Host runs**.

For a screenshot after a run, set `DRAWA_REMOTE_BROWSER` to a Chromium-compatible executable on the host and enter a host-local preview URL such as `http://127.0.0.1:5173` in the handoff. The preview must be reachable on the host when the agent finishes.

Drawa saves handoffs locally until the host accepts them. Accepted runs, including delayed runs, can finish with your laptop off. When your local Drawa runs again, it picks up any results it missed. With `DRAWA_REMOTE_DESKTOP_NOTIFY=1`, the local Drawa process also sends an OS alert using `osascript` on macOS or `notify-send` in a Linux desktop session. A running local Drawa can do this with its browser tab closed. Browser notifications are available when the local tab is open and has notification permission.

Run history and queued handoffs live under `~/.drawa/remote`. Set `DRAWA_REMOTE_STATE_DIR` to move that data to a different private directory.

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `DRAWA_PORT` | `8765` | Port to serve on. Set it to run two projects at once. |
| `CLAUDE_CONFIG_DIR` | `~/.claude` | Claude Code's config directory, if you keep a separate login or set of skills for Drawa. |
| `DRAWA_NET_TOKEN` | a fresh one per run | The `--net` token. Drawa sets it itself so the token survives its self-restarts; set it only to pick your own. |
| `DRAWA_MAX_LIVE` | unset (no cap) | Most agent processes kept running at once, of any agent (each takes a few hundred MB). Past it, the least recently used idle session is closed; its next message resumes it. Idle sessions close after 30 minutes either way. |
| `DRAWA_DEV` | unset | `1` trusts the Vite dev server's origin (port 5173). `pnpm run dev` sets it; see `CONTRIBUTING.md`. |

```sh
DRAWA_PORT=8766 CLAUDE_CONFIG_DIR=$HOME/.claude-work drawa ~/other/project
```

### Settings file

Settings that follow you to every project and browser live in `~/.drawa/config.json`. Drawa writes it with the defaults the first time it starts, and the Settings panel (in the toolbar's ☰ menu) changes it. You can also edit it by hand: the change applies the next time you reload the page. A file that isn't valid JSON is left alone, and the defaults apply until it's fixed.

```json
{
  "attention": "alert",
  "completion": "toast",
  "darkScheme": "claude-dark",
  "lightScheme": "claude-light",
  "symbols": "auto",
  "theme": "system",
  "ui": "full",
  "vim": "off"
}
```

| Key | Default | Values |
|---|---|---|
| `completion` | `toast` | **Show alerts** (`toast`) shows a three-second notice while present and a system notification while away (if allowed); `none` turns completion alerts off. Missing values use `toast`; the old `browser` value migrates to `toast`, while an existing `none` stays off. Invalid values use the default without overwriting the hand edit. Play sound is unavailable pending [#151](https://github.com/HimalayanNomads/drawa/issues/151). |
| `attention` | `alert` | **Show alerts** (`alert`) is for questions, approvals and plans: a message that stays until you answer, go to the session or dismiss it, plus a browser notification while away (if allowed); `none` skips both. The count on the Sessions button, screen-reader announcements and the unread tab count stay on. |
| `ui` | `full` | `full` shows every window's title tab; `minimal` shows a window's tab only when you hover or focus it. A session card waiting for your approval keeps its tab either way. |
| `theme` | `system` | `system` follows your computer's light or dark mode; `light` or `dark` fixes it. |
| `lightScheme`, `darkScheme` | `claude-light`, `claude-dark` | The color scheme for each mode: the ids in `web/src/lib/theme.ts`, such as `rose-pine-dawn`, `catppuccin-mocha` or `nord`. |
| `symbols` | `auto` | `auto` reads code symbols with universal-ctags when it's installed; `off` never runs it. |
| `vim` | `off` | `on` gives the file editor and scratchpads Vim motions (`:w` saves, `:q` stops editing, `:q!` drops unsaved changes). Yanked text flashes so you see what was taken. Yanks and deletes go to the system clipboard, and `p` pastes what you copied elsewhere (once the browser lets the page read the clipboard). |
| `terminalFont` | `""` | A font list for terminals, such as `"Fira Code"`; empty uses an installed Nerd Font, else the code font. Nerd Font icons show with any choice. |
| `terminalFontSize` | `13` | Terminal text size in px: `10`–`24`. |
| `terminalCursor` | `block` | `block`, `bar` or `underline`. |
| `terminalShell` | `""` | The shell new terminals start; empty uses your login shell (`$SHELL`). Only shells listed in `/etc/shells` are accepted. |
| `terminalClipboard` | `off` | `on` lets programs in a terminal copy to your clipboard (OSC 52, as vim and tmux do). Off by default: anything a terminal prints can carry it, a file you `cat` included. |
| `canvasBg` | `dots` | The canvas's pattern: `dots`, `grid` or `plain`. Also in Settings → Appearance and Ctrl+K. |
| `canvasTint` | `default` | The canvas's color: `default` (your color scheme's own), `paper` (warm), `cool` (blue-grey), `sage` (soft green) or `slate` (a step darker, so windows stand out more). Each follows light and dark mode. Also in Settings → Appearance and Ctrl+K. |
| `voiceInput` | `auto` | What turns speech into text: `auto` uses local whisper.cpp once it's installed, else the browser's; `local` or `browser` picks one. Also in Settings → Voice. |
| `voiceOutput` | `auto` | What reads replies aloud in voice mode: `auto` uses the local voice (Piper on Linux, Kokoro on a Mac) once it's installed, else the browser's voices; `local` or `browser` picks one. |
| `voiceName` | `af_bella` | Which of Kokoro's voices reads replies: `af_bella`, `af_nicole`, `af_sarah`, `af_sky`, `am_adam`, `am_michael`, `bf_emma`, `bf_isabella`, `bm_george`, `bm_lewis`, or `af`, a mix of Bella and Sarah. Settings → Voice plays each as you pick it. |
| `readAloud` | `voice` | `voice` reads replies aloud in voice mode only; `always` also reads the focused card's replies after a typed message. |
| `voiceBargeIn` | `on` | `on` stops a reply being read the moment you start talking over it (best with headphones); `off` leaves that to `Esc`. |
| `cardContent` | `external` | Where the windows and agents a session makes open: `external` onto the canvas beside its card, `inline` as tabs inside the card (listed in its count menu, behind the chat; a plan to review shows in front). A card's right-click menu can pick its own, which wins and is saved with the layout. It only decides where new ones start: you can still pull windows in or pop them out. Also in Settings → Sessions. |

Fonts, which key sends a message and the browser voice are kept per browser.

The canvas itself is saved on disk, in `~/.drawa/canvas/` (one file per project folder), so every browser and device that opens the project gets the same canvas, and clearing a browser's data doesn't lose it. A canvas saved by an older Drawa in the browser is moved there the first time you open the project.

## Keyboard shortcuts

Shortcuts follow Excalidraw's where the tool exists, and don't fire while you're typing. Press `?` in the app for this list, and `Ctrl+K` to run any action by name. A short tip shows in the corner at launch; **Hide tips** turns them off.

| Area | Keys |
|---|---|
| **Canvas** | `V`/`1` select · `H` hand (hold `Space` to pan) · `Shift+1` fit all · `Shift+2` zoom to selection · `Shift+0` zoom 100% · `F` fit · `+`/`-` zoom in/out · arrows pan (`Shift`: bigger steps; with a selection they nudge it instead) |
| **Items** | `N` new session · `C`/`Shift+C` next/previous session (`Enter` to type) · `Alt+W` all sessions · `Alt+J` next session that needs you · `T` sticky note · `S` scratchpad · `9` insert picture · `G` Git (again to close it) · `Shift+G` GitHub · `Ctrl/Cmd+Shift+H` history (search past sessions, or continue one by its ID) · `Ctrl/Cmd+Shift+E` files (search by name or code symbol) · `Ctrl+K` find a window, file, code symbol or command · `Ctrl/Cmd+,` settings · `?` all shortcuts |
| **Windows** | `W`/`Shift+W` next/previous window (selects it, so `Delete`, arrows and `Ctrl+G` act on it) · `M` collapse/expand · `Shift+F` full view · `Shift+O` open in its own browser tab · `F2` rename · `Shift+P` pin to the sidebar · `Shift+S` stick to the screen. They act on the selected window, else the one in front |
| **Terminal** | ``Ctrl+` `` new terminal · typing in one sends every key to the shell · `Ctrl+\` back to the canvas (normal mode: `j`/`k`, `Ctrl+D`/`Ctrl+U`, `gg`/`G` scroll) · `i`, `a` or `Enter` back to the shell · stuck in fullscreen: hold `Esc` |
| **File editor** | the pencil on a file window, a double-click on its text, or **Edit** at the top of the file inspector edits it · `Ctrl/Cmd+S` save · the pencil again stops editing (asks first if there are unsaved changes) · with Vim motions on (Settings): `:w` save · `:q` stop · `:q!` drop changes · `:wq` or `:x` save and stop · `gd` / `gD` the name's first use in the function / file (where it's declared), `Ctrl+O` back · `Esc` then `Tab` leaves the editor |
| **Draw** | `D` toggle Draw mode · `P`/`7` pen · `A`/`5` arrow between items · `E`/`0` eraser · `T`/`8` text · `R`/`2` rectangle · `3` diamond · `O`/`4` ellipse · `L`/`6` line (`Shift` for square, circle, 45°) · after one shape, text or arrow you're back to selecting it, `Q` keeps the tool on · double-click a shape to label it · `Ctrl+Z` undo · `Ctrl+Shift+Z`/`Ctrl+Y` redo · `Esc` stop |
| **Selection** | `Ctrl/Cmd+A` select all · arrows nudge (`Shift`: 10px) · `Delete` remove · `Esc` clear · `Ctrl/Cmd+G` group the selected windows (groups in it merge; nothing selected: an empty group) · `Ctrl/Cmd+Shift+G` ungroup the selected groups |
| **Message box** | `Enter` send · `Shift+Enter` new line (or `Ctrl+Enter` send and `Enter` new line: pick in Settings, in the ☰ menu) · `Esc` leave the box · `↑` at the start / `↓` at the end: previous/next message or `!` command you sent in this session (past the newest: your draft) |

**Mouse:** drag the background to select (Select mode) or pan (Hand mode). The middle button and the wheel always pan. `Ctrl/Cmd+scroll` or pinch zooms; `Shift+scroll` scrolls sideways. The zoom is saved with the canvas. Jumping to a window (`Ctrl+K`, `C`, a notification) keeps the zoom unless the window would be under 50% or wouldn't fit, then it zooms to fit that window (at most 100%). Click a picture or diagram for full view, and click it again to zoom and pan it. Phones start in Hand mode.

## Security

Drawa is built to run locally for one user:

- The server listens on `127.0.0.1` only, unless you pass `--net` (see [Quick start](#quick-start); `--tailscale` keeps it so, with Tailscale passing requests to a second port on `127.0.0.1`, where every request needs the token), and checks the `Host` header on every request either way.
- With `--net` or `--tailscale`, the shared address additionally needs its one-time `?token=`; wrong guesses lock that address out after 5 tries. Still only pass `--net` on a network you trust, and treat the printed link like a password — don't post it anywhere public.
- Changing requests must come from Drawa's own page (a matching `Origin`).
- File access is confined to the project folder you opened.
- Claude's canvas tools use a per-process token, so only that session's own `claude` process can call them.
- Terminals run as you, in the project folder, with no extra rights. With `--net` or `--tailscale` they open only on the machine running Drawa, and a shell never sees the `--net` token.

To report a vulnerability, see [SECURITY.md](SECURITY.md): please open a [private security advisory](https://github.com/HimalayanNomads/drawa/security/advisories/new) rather than a public issue.

## Contributing

Questions, ideas and things you built with Drawa go to [Discussions](https://github.com/HimalayanNomads/drawa/discussions). Issues and pull requests are welcome. Maintainers cut the releases; a merged pull request ships in the next one. See [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and an architecture overview, and [CLAUDE.md](CLAUDE.md) for the conventions the codebase follows. Everyone taking part is expected to follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

Drawa is licensed under the [GNU Affero General Public License v3.0](LICENSE).
