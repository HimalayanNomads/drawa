// Browser UI for Claude Code.
//
//	drawa [--net] [project-folder]   (default: the current folder, like `code .`); opens http://127.0.0.1:8765
//	drawa [--net] <github-url>       clones into the cache and opens it
//	drawa start [folder]           the same in the background: returns once it serves, logging to ~/.drawa/hub.log
//	drawa status | drawa stop      what is running, and stop it (foreground or background)
//	drawa --clean [github-url]       removes cached clones with no unsaved work
//	drawa --update                   installs the latest release over this binary
//	drawa --version
//
// Several folders share one drawa: the first one started is the hub (internal/hub), which runs a child server per
// folder; a later `drawa <folder>` hands its folder to it and exits. --single (and DRAWA_DEV=1, DRAWA_REMOTE_*) is one
// server for one folder, with no hub.
//
// --net also listens on the machine's network address, so another device on the same network can open it;
// without it the server only answers on localhost. Builds web/ on first run (with pnpm, fetched through npm if it
// isn't installed); after UI changes run `pnpm run build` in web/, or use `pnpm run dev` for UI work. DRAWA_PORT
// overrides the port; CLAUDE_CONFIG_DIR overrides where Claude Code's own config/sessions live (see internal/config).
package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "drawa/internal/agy"   // registers the agy backend
	_ "drawa/internal/codex" // registers the codex backend
	"drawa/internal/config"
	"drawa/internal/hub"
	"drawa/internal/live"
	_ "drawa/internal/opencode" // registers the opencode backend
	"drawa/internal/prefs"
	"drawa/internal/qr"
	"drawa/internal/remote"
	"drawa/internal/server"
	"drawa/internal/term"
	"drawa/internal/update"
	"drawa/internal/uploads"
	"drawa/internal/webassets"
)

var binPath = filepath.Join(config.Repo, ".bin", "drawa-server")

const banner = `
██████╗  ██████╗  █████╗ ██╗    ██╗ █████╗
██╔══██╗██╔══██╗██╔══██╗██║    ██║██╔══██╗
██║  ██║██████╔╝███████║██║ █╗ ██║███████║
██║  ██║██╔══██╗██╔══██║██║███╗██║██╔══██║
██████╔╝██║  ██║██║  ██║╚███╔███╔╝██║  ██║
╚═════╝ ╚═╝  ╚═╝╚═╝  ╚═╝ ╚══╝╚══╝ ╚═╝  ╚═╝
`

const (
	green  = "\033[32m"
	yellow = "\033[33m"
	red    = "\033[31m"
	reset  = "\033[0m"
)

// askTrust asks whether a cloned repo's own agent settings may load; their hooks and plugins run commands with no
// approval. The answer rides DRAWA_TRUST through self-restarts, tagged with Root: every child (agents, shells, git)
// inherits the variable, and a drawa started from one on another repo must still ask. No terminal means untrusted.
func askTrust() bool {
	if v, ok := os.LookupEnv(config.TrustEnv); ok {
		if trust, ok := config.TrustFor(v, config.Root); ok {
			return trust
		}
	}
	trust := false
	if config.Child {
		return trust
	}
	// the terminal itself, like sudo: stdin may be /dev/null or a pipe, and stdout may be redirected to a log
	if tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
		fmt.Fprint(tty, "Trust this repo's agent settings? Its hooks and plugins can run commands on your machine. [y/N] ")
		line, _ := bufio.NewReader(tty).ReadString('\n')
		tty.Close()
		answer := strings.ToLower(strings.TrimSpace(line))
		trust = answer == "y" || answer == "yes"
	}
	os.Setenv(config.TrustEnv, map[bool]string{true: "1", false: "0"}[trust]+":"+config.Root)
	return trust
}

// preflight checks the external tools this app shells out to and prints a pass/fail line for each. At least one
// agent backend's CLI is required (every card is one of their processes); the others, and git and gh, are optional
// (the Git/GitHub windows and their per-call code already degrade gracefully without them), so those only warn.
// Only PATH lookups here: version checks run each CLI (seconds for some), so versionWarnings does them after listening.
func preflight() {
	if st, err := os.Stat(config.Root); err != nil || !st.IsDir() { // claude can't start in it: every send would fail
		if arg := firstArg(); strings.Contains(arg, "://") || strings.HasPrefix(arg, "git@") {
			fmt.Printf("%s isn't a supported GitHub repo URL (https://github.com/owner/repo, …/tree/<branch>, or git@github.com:owner/repo.git).\n", arg)
			os.Exit(1)
		}
		fmt.Printf("%s isn't a folder.\n", config.Root)
		if len(os.Args) > 1 && strings.Contains(os.Args[1], "=") {
			fmt.Printf("Environment variables go before the command: %s drawa\n", os.Args[1])
		}
		os.Exit(1)
	}
	type check struct {
		cmd, label, help string
		agent            bool
	}
	var checks []check
	for _, name := range live.Names() {
		k, _ := live.Lookup(name)
		checks = append(checks, check{k.Bin, k.Label, k.Install, true})
	}
	checks = append(checks,
		check{"git", "git", "the Git window and file history won't work", false},
		check{"gh", "gh (GitHub CLI)", "the GitHub window won't work — get it: https://cli.github.com", false},
	)
	agents, missing := 0, false
	var lines []string
	for _, c := range checks {
		if _, err := exec.LookPath(c.cmd); err != nil {
			lines = append(lines, fmt.Sprintf("  [x] %s — not found (%s)", c.label, c.help))
			missing = true
		} else {
			lines = append(lines, fmt.Sprintf("  [✓] %s", c.label))
			if c.agent {
				agents++
			}
		}
	}
	ok := agents > 0
	color, symbol := green, "✓"
	if !ok {
		color, symbol = red, "✗" // no agent CLI at all: can't run
	} else if missing {
		color, symbol = yellow, "!" // git, gh or another backend's CLI missing: degraded, but drawa still runs
	}
	fmt.Printf("%s%s%s Prerequisites\n%s\n\n", color, symbol, reset, strings.Join(lines, "\n"))
	if !ok {
		os.Exit(1)
	}
}

// firstArg is the first non-flag argument anywhere, as config.rootDir reads it ("" if none).
func firstArg() string {
	for _, a := range config.Args() {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// versionWarnings prints each installed backend's note (an untested version), all run at once: the slowest CLI
// takes about two seconds to print its version, and nothing waits on these.
func versionWarnings() {
	var wg sync.WaitGroup
	for _, name := range live.Names() {
		k, _ := live.Lookup(name)
		if k.Warn == nil {
			continue
		}
		if _, err := exec.LookPath(k.Bin); err != nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := k.Warn(); w != "" { // one Printf is one write, so lines don't interleave
				fmt.Printf("%s!%s %s — %s\n", yellow, reset, k.Label, w)
			}
		}()
	}
	wg.Wait()
}

// watchedFiles is every non-test .go source file plus go.mod in the repo (skipping web/ and dot-directories: no reason to walk
// node_modules or .git for a change that can never affect the server).
func watchedFiles() []string {
	var files []string
	filepath.WalkDir(config.Repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != config.Repo && (d.Name() == "web" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		// tests can't change the running server, and a restart kills every live session
		if (strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go")) || d.Name() == "go.mod" {
			files = append(files, path)
		}
		return nil
	})
	return files
}

func mtimeSnapshot() map[string]time.Time {
	m := map[string]time.Time{}
	for _, f := range watchedFiles() {
		if info, err := os.Stat(f); err == nil {
			m[f] = info.ModTime()
		}
	}
	return m
}

func rebuild() error {
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		return err
	}
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Dir = config.Repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

// stopChildren is the hub's part of shutting down.
var stopChildren = func() {}

// single: serve one folder with no hub. The Vite dev server and the remote handoff expect a plain server.
func single() bool {
	return slices.Contains(os.Args[1:], "--single") || os.Getenv("DRAWA_DEV") == "1" ||
		os.Getenv("DRAWA_REMOTE_URL") != "" || os.Getenv("DRAWA_REMOTE_HOST_PORT") != ""
}

// handOver gives this folder to a running hub and opens it there. False: there's none, so we become it.
func handOver(headless bool) bool {
	trust, want := "", 0
	if config.Cloned {
		trust = os.Getenv(config.TrustEnv)
	}
	if os.Getenv("DRAWA_PORT") != "" {
		want = config.Port
	}
	url, err := hub.Register(config.Root, trust, want, config.Net)
	if errors.Is(err, hub.ErrNoHub) {
		return false
	}
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Printf("Opened %s in the running drawa: %s\n", config.Root, url)
	if !headless {
		openBrowser(url)
	}
	return true
}

// serveChild is a hub's server for one folder: loopback only, on the port the hub picked, until the hub goes.
func serveChild() {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", config.Port))
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	quit := func() {
		live.KillAll()
		term.CloseAll()
		os.Exit(0)
	}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		<-sig
		quit()
	}()
	go func() { // the hub holds the other end: it closes however the hub dies
		io.Copy(io.Discard, os.Stdin)
		quit()
	}()
	go live.Reap()
	go sweepUploads()
	if err := http.Serve(ln, server.Handler()); err != nil {
		fmt.Println(err)
		quit()
	}
}

func sweepUploads() {
	_ = uploads.SweepOlderThan(uploads.MaxAge)
	for range time.Tick(uploads.SweepEvery) {
		_ = uploads.SweepOlderThan(uploads.MaxAge)
	}
}

// restartOnChange rebuilds and replaces this process (exec) whenever a source file changes. A build that fails
// to compile keeps the old server running rather than replacing it with nothing.
func restartOnChange() {
	seen := mtimeSnapshot()
	for {
		time.Sleep(time.Second)
		now := mtimeSnapshot()
		if maps.EqualFunc(seen, now, time.Time.Equal) {
			continue
		}
		seen = now
		if err := rebuild(); err != nil {
			fmt.Println("not restarting:", err, "\n(fix the build to pick this up)")
			continue
		}
		fmt.Println("server changed, restarting")
		stopChildren()
		server.StopRemoteHost()
		live.KillAll() // exec would orphan them; the page resumes each session on its next message
		term.CloseAll()
		exe, err := filepath.Abs(binPath)
		if err != nil {
			continue
		}
		if err := syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), os.Environ()); err != nil {
			fmt.Println("restart failed:", err)
		}
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		return
	}
	// its own session: a browser this starts would otherwise sit in the terminal's foreground group, and the
	// Ctrl+C or hangup that stops drawa would close it too
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		go cmd.Wait() // reap xdg-open so it doesn't linger as a zombie
	}
}

// status is `drawa status`.
func status() {
	info, err := hub.Status()
	if err != nil {
		fmt.Println(cmp.Or(noHub(err), err.Error()))
		os.Exit(1)
	}
	fmt.Printf("drawa is running (pid %d) on port %d\n", info.PID, info.Port)
	for _, w := range info.Workspaces {
		fmt.Printf("  %-8s %s  %s\n", w.Child.Status, hub.URL(info.Port, w.ID), w.Root)
	}
}

// noHub is err in words when it only says none is running ("" otherwise).
func noHub(err error) string {
	if errors.Is(err, hub.ErrNoHub) {
		return "drawa isn't running."
	}
	return ""
}

// start runs the hub detached from this terminal and returns once it serves. The questions were asked here (trust
// rides DRAWA_TRUST): the background process has no terminal to ask on.
func start(headless bool) {
	exe, err := os.Executable()
	// from source, exe may be `go run`'s temporary file, gone as soon as this command returns
	if _, statErr := os.Stat(filepath.Join(config.Repo, "go.mod")); config.Version == "dev" && statErr == nil {
		exe, err = binPath, rebuild()
	}
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	logPath := filepath.Join(home, ".drawa", "hub.log")
	os.MkdirAll(filepath.Dir(logPath), 0o700)
	os.Remove(logPath) // a fresh 0600 file: under --net it holds the link's token
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	defer log.Close()
	cmd := exec.Command(exe, config.Args()...)
	cmd.Env = append(os.Environ(), "DRAWA_OPENED=1") // this command opens the tab
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // closing the terminal leaves it running
	if err := cmd.Start(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	failed := func(why string) {
		out, _ := os.ReadFile(logPath)
		fmt.Printf("%s\n%s: %s\n", out, why, logPath)
		os.Exit(1)
	}
	for deadline := time.Now().Add(5 * time.Minute); ; { // a first run builds the UI
		if info, err := hub.Status(); err == nil && info.PID == cmd.Process.Pid {
			url := hub.URL(info.Port, hub.ID(config.Root))
			if config.Net { // the network link and its QR code are only in the log
				out, _ := os.ReadFile(logPath)
				fmt.Printf("%s\n", out)
			}
			fmt.Printf("drawa is running in the background (pid %d): %s\nLog: %s\nStop it with: drawa stop\n", info.PID, url, logPath)
			if !headless {
				openBrowser(url)
			}
			return
		}
		select {
		case <-exited:
			failed("drawa didn't start")
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			failed("drawa didn't start in time")
		}
	}
}

// portTaken explains a failed listen. `same`: the port is held by a drawa already serving this folder (a second
// `drawa` in the same project), so its tab is the right one to open. Any other holder is never opened: that tab
// would show another project, or something that isn't drawa at all.
// Not picking the next free port on our own: the canvas is saved per browser origin (host and port), so a
// floating port would make a project's canvas seem to vanish on its next start.
func portTaken(err error, url, root string) (msg string, same bool) {
	if !errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Sprintf("Can't listen on port %d: %v", config.Port, err), false
	}
	again := strings.TrimSpace(fmt.Sprintf("DRAWA_PORT=%d drawa %s", config.Port+1, strings.Join(config.Args(), " ")))
	c := http.Client{Timeout: 2 * time.Second}
	var info struct{ Root string }
	if resp, err := c.Get(url + "/api/info"); err == nil {
		json.NewDecoder(resp.Body).Decode(&info)
		resp.Body.Close()
	}
	switch info.Root {
	case root:
		return fmt.Sprintf("Drawa is already running for %s at %s", root, url), true
	case "":
		return fmt.Sprintf("Port %d is taken by another program. Pick another port for drawa, e.g.:\n\n  %s", config.Port, again), false
	}
	return fmt.Sprintf("Port %d is taken by drawa for another project (%s). Open this one on another port, e.g.:\n\n  %s\n\nEach port keeps its own canvas in the browser, so use the same port for this project next time.", config.Port, info.Root, again), false
}

func main() {
	headless := slices.Contains(os.Args[1:], "--headless")
	switch config.Command {
	case "status":
		status()
		return
	case "stop":
		pid, err := hub.Shutdown()
		if err != nil {
			fmt.Println(cmp.Or(noHub(err), err.Error()))
			os.Exit(1)
		}
		fmt.Printf("Stopped drawa (pid %d).\n", pid)
		return
	case "start":
		if single() {
			fmt.Println("drawa start runs the hub: not with --single, DRAWA_DEV or DRAWA_REMOTE_*.")
			os.Exit(1)
		}
	}
	if slices.Contains(os.Args[1:], "--version") {
		fmt.Println("drawa", config.Version)
		return
	}
	if slices.Contains(os.Args[1:], "--update") { // before preflight: updating doesn't need claude
		if err := update.CLI(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	if slices.Contains(os.Args[1:], "--clean") { // before preflight: cleaning doesn't need claude
		if err := remote.Clean(firstArg()); err != nil { // `drawa <url> --clean` cleans only <url>
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	if !config.Child {
		fmt.Print(banner)
	}
	if config.Cloned { // before preflight, which needs Root to exist
		if _, err := exec.LookPath("git"); err != nil {
			fmt.Println("git is needed to open a GitHub URL.")
			os.Exit(1)
		}
		if config.CloneURL != "" { // empty: a clone's folder opened directly, nothing to clone
			if err := remote.Ensure(config.Root, config.CloneURL, config.CloneRef); err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
		}
		config.Trusted = askTrust()
		if config.Untrusted() {
			fmt.Println("Opening untrusted: the repo's own agent settings (hooks, permissions, MCP servers, plugins) are ignored.")
		}
	}
	if config.Child { // the hub already checked the tools, built the UI and watches the sources
		serveChild()
		return
	}
	useHub := !single()
	if useHub && handOver(headless) {
		return
	}
	if config.Command == "start" {
		start(headless)
		return
	}
	preflight()
	if _, err := os.Stat(filepath.Join(config.Dist, "index.html")); err != nil && !webassets.Available() {
		// first run from a fresh clone: build the UI so there is one command to learn. A standalone release
		// binary skips this: its UI is embedded, and config.Repo (baked in at its own build time) names a path
		// that only existed on the machine that built it.
		fmt.Println("Building the UI (first run only)...")
		// pnpm if it's installed, else npm fetches it (pnpm 10 then switches to the version in package.json's
		// packageManager), so Node alone is enough
		cmd := exec.Command("sh", "-c", `if command -v pnpm >/dev/null 2>&1; then p=pnpm; else p="npx --yes pnpm@10"; fi; $p install --frozen-lockfile && $p run build`)
		cmd.Dir = filepath.Join(config.Repo, "web")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Println("UI build failed. Needs Node.js 20.19+ (and pnpm, or npm to fetch it).")
			os.Exit(1)
		}
	}
	if _, err := prefs.Load(); err != nil { // writes ~/.drawa/config.json with the defaults on the first run
		fmt.Println("Settings:", err)
	}
	go sweepUploads()
	url := fmt.Sprintf("http://127.0.0.1:%d", config.Port)
	addr := fmt.Sprintf("127.0.0.1:%d", config.Port) // localhost only unless --net: this endpoint runs Claude Code with your permissions
	if config.Net {
		addr = fmt.Sprintf(":%d", config.Port) // every interface, not just loopback; config.Hosts still keeps DNS rebinding and outside hosts out
	}
	// bind before opening a tab: with the port taken, the tab would show whatever project holds it
	ln, err := net.Listen("tcp", addr)
	if errors.Is(err, syscall.EADDRINUSE) && useHub {
		for range 10 { // two started at once: the other one is about to write hub.json
			time.Sleep(300 * time.Millisecond)
			if handOver(headless) {
				return
			}
		}
	}
	if err != nil {
		msg, same := portTaken(err, url, config.Root)
		fmt.Println(msg)
		if same && !headless && os.Getenv("DRAWA_OPENED") == "" {
			openBrowser(url)
			return
		}
		os.Exit(1)
	}
	handler, page, forget := server.Handler(), url, func() {}
	if useHub {
		exe, err := os.Executable()
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		h, err := hub.New(exe)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		trust := ""
		if config.Cloned {
			trust = os.Getenv(config.TrustEnv)
		}
		id := h.Add(config.Root, os.Environ(), trust)
		if err := h.Announce(config.Port, config.Net); err != nil {
			fmt.Println("Other folders can't be added:", err)
		}
		handler, page, forget, stopChildren = h, hub.URL(config.Port, id), hub.Forget, h.Stop
	}
	shutdown := func(code int) {
		forget()
		stopChildren()
		server.StopRemoteHost()
		live.KillAll()
		term.CloseAll()
		os.Exit(code)
	}
	if h, ok := handler.(*hub.Hub); ok {
		h.Quit = func() { shutdown(0) }
		go h.Sleep()
	}
	go restartOnChange()
	go func() { // each claude runs in its own process group, so Ctrl+C in this terminal no longer reaches it
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		<-sig
		shutdown(130)
	}()
	go live.Reap()
	fmt.Printf("Opening drawa UI for %s\n\n", config.Root)
	fmt.Printf("  - Local:   %s\n", url)
	if config.Net {
		for _, ip := range config.LocalIPs() {
			link := fmt.Sprintf("http://%s:%d/?token=%s", ip, config.Port, config.NetToken)
			fmt.Printf("  - Network: %s\n\n%s", link, qr.Terminal(link))
		}
		fmt.Println("\nThat Network link's token lasts until you stop drawa (restarts after code changes keep it), and a browser that opens the link keeps it in a cookie. Anyone who has it can run commands as you, so don't share it beyond people you trust on this network.")
	} else {
		fmt.Println()
	}
	if err := server.StartRemote(); err != nil {
		fmt.Println("Remote host:", err)
		ln.Close()
		os.Exit(1)
	}
	if !headless && os.Getenv("DRAWA_OPENED") == "" { // set before exec, so self-restarts don't open another tab
		os.Setenv("DRAWA_OPENED", "1")
		openBrowser(page)
	}
	go versionWarnings()
	if err := http.Serve(ln, handler); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
