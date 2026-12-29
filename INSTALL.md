# Installing drawa

Needs at least one agent CLI on `PATH`: [Claude Code](https://claude.com/claude-code) (`claude`), [OpenCode](https://opencode.ai) (`opencode`), [Codex](https://developers.openai.com/codex/cli) (`codex`) or [Antigravity](https://antigravity.google) (`agy`). Drawa checks at startup and doesn't run without one. `git` and [`gh`](https://cli.github.com) are optional: without them the Git and GitHub windows don't work, but everything else does.

## Quick install (macOS, Linux)

```sh
curl -fsSL https://raw.githubusercontent.com/HimalayanNomads/drawa/main/install.sh | sh
```

Checks your platform, downloads the right release binary, verifies its SHA-256 checksum, and installs it to `~/.local/bin/drawa`. Set `DRAWA_INSTALL_DIR` first to install somewhere else:

```sh
DRAWA_INSTALL_DIR=/usr/local/bin curl -fsSL https://raw.githubusercontent.com/HimalayanNomads/drawa/main/install.sh | sh
```

(needs `sudo sh` instead of `sh` if that directory isn't writable by your user). If the install directory isn't already on `PATH`, the script tells you the line to add to your shell's rc file.

## Quick install (Windows, beta)

In PowerShell, on 64-bit Windows 10 or 11:

```powershell
irm https://raw.githubusercontent.com/HimalayanNomads/drawa/main/install.ps1 | iex
```

Downloads the release build, verifies its SHA-256 checksum, installs it to `%LOCALAPPDATA%\Programs\drawa` and adds that folder to your user `PATH`. Set `$env:DRAWA_INSTALL_DIR` first to install somewhere else. It needs no administrator rights.

What's different on Windows for now:

- Terminal windows aren't there yet.
- `!` commands run in the bash that comes with [Git for Windows](https://git-scm.com/downloads/win), not in PowerShell or WSL. If it's somewhere unusual, set `CLAUDE_CODE_GIT_BASH_PATH` to its `bash.exe` (Claude Code reads the same variable).
- Stopping a session ends its agent at once, since Windows has no way to ask it to finish first.
- An agent installed with npm needs Node.js on `PATH`. Drawa runs the program behind npm's `.cmd` file itself, and says so if it can't.
- Windows on ARM runs the same build through emulation.

## Manual install

Pick the archive matching your machine from the [Releases page](https://github.com/HimalayanNomads/drawa/releases/latest), or with `curl`:

**macOS, Apple Silicon (M1/M2/M3/…):**
```sh
curl -fsSLO https://github.com/HimalayanNomads/drawa/releases/latest/download/drawa-darwin-arm64.tar.gz
tar -xzf drawa-darwin-arm64.tar.gz
```

**macOS, Intel:**
```sh
curl -fsSLO https://github.com/HimalayanNomads/drawa/releases/latest/download/drawa-darwin-amd64.tar.gz
tar -xzf drawa-darwin-amd64.tar.gz
```

**Linux, x86_64:**
```sh
curl -fsSLO https://github.com/HimalayanNomads/drawa/releases/latest/download/drawa-linux-amd64.tar.gz
tar -xzf drawa-linux-amd64.tar.gz
```

**Linux, arm64:**
```sh
curl -fsSLO https://github.com/HimalayanNomads/drawa/releases/latest/download/drawa-linux-arm64.tar.gz
tar -xzf drawa-linux-arm64.tar.gz
```

**Windows, x86_64 (PowerShell):**
```powershell
curl.exe -fsSLO https://github.com/HimalayanNomads/drawa/releases/latest/download/drawa-windows-amd64.tar.gz
tar -xzf drawa-windows-amd64.tar.gz
```

Not sure which architecture: `uname -m` (`arm64`/`aarch64` → arm64, `x86_64` → amd64).

Each archive extracts to a single `drawa` binary (`drawa.exe` on Windows: move it to a folder on your `PATH`). On macOS and Linux, put it on `PATH`:

```sh
chmod +x drawa
sudo mv drawa /usr/local/bin/          # or: mkdir -p ~/.local/bin && mv drawa ~/.local/bin/
```

## From source

Needs Go and Node. See [Build from source](README.md#install) in the README — `git clone`, build the UI with `npm`, then `go build -o drawa .`.

## Verify it's installed

```sh
which drawa
drawa .   # opens the current folder; Ctrl+C to stop
```

## Updating

```sh
drawa --update
```

This installs the latest release over the binary you ran, with the same checksum check as the install script (`drawa --version` shows which one you have). While drawa is open, it also asks when a new release is out. **Update** installs it, then you choose **Restart now** or **Restart later** (the new version starts the next time you run drawa). Restarting stops sessions that are still working, so the dialog tells you first when there are any. **Not now** asks again in a day, and **Skip this version** waits for the next release.

Re-running the install script or repeating the manual steps works too. Either one overwrites the old binary. A build from source doesn't update itself: `git pull` and rebuild.

## Uninstalling

```sh
rm "$(command -v drawa)"
```

On Windows, stop drawa, then in PowerShell: `Remove-Item -Recurse "$env:LOCALAPPDATA\Programs\drawa"`. The folder's entry in your user `PATH` can stay or go.

## Troubleshooting

- **Every agent under Prerequisites says "not found"**: install one of the agents above first; `drawa` won't start without one.
- **Port already in use** — another `drawa` (or something else) is on 8765. Run with `DRAWA_PORT=<port> drawa .` instead (PowerShell: `$env:DRAWA_PORT=<port>; drawa .`).
- **macOS: "drawa cannot be opened because the developer cannot be verified"** — release binaries aren't code-signed or notarized. This only happens when the file carries a quarantine flag (typically from a browser download, not `curl`). Clear it once: `xattr -d com.apple.quarantine /path/to/drawa`.
- **Windows: "Windows protected your PC"**: release binaries aren't code-signed, so SmartScreen may ask about one downloaded in a browser. Choose **More info**, then **Run anyway**, or use the install script.
- **`command not found: drawa` after installing** — the install directory isn't on `PATH` yet; the install script prints the export line to add, or check manually with `echo $PATH`.
