package share

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"drawa/internal/procx"
)

var errNoSandbox = errors.New("named commands need a sandbox: install bubblewrap (bwrap) on Linux; macOS has sandbox-exec built in")

const (
	maxCommandOutput = 64 << 10
	maxRunsPerGuest  = 2 // named commands one guest runs at once: each may use memoryMB, so 120 calls a minute can't mean 120 sandboxes
)

// RunSpec is one sandboxed run: argv in Root, where Source (the project, or a temp copy of it) is mounted.
type RunSpec struct {
	Root, Source string
	Argv         []string
	Timeout      time.Duration
	MemoryMB     int
	TmpMB        int      // the most /tmp holds (0: no limit)
	Write        bool     // Source mounted writable
	ReadOnly     []string // extra folders mounted read-only
	// Hide are paths under Source the command never sees (the denylist): a folder shows empty, a file can't be
	// opened. A folder's entry ends in "/". Slash-separated and relative to Source; masks fills them in.
	Hide []string
	// Deps are the project's installed dependencies (node_modules, relative to Root) that a copy leaves out:
	// shown read-only where they are in the project.
	Deps []string
}

type RunResult struct {
	Code     int
	Output   string // stdout and stderr together, the last maxCommandOutput bytes
	TimedOut bool
}

// Runner runs a command with only the project mounted, no network, and time and memory limits. Name is "" when
// this machine has no sandbox: named commands are then refused rather than run unconfined.
type Runner interface {
	Name() string
	Run(ctx context.Context, spec RunSpec) (RunResult, error)
}

// commandState is the Host's runner for named commands and checks.
type commandState struct {
	runner Runner // swapped in tests
}

func init() {
	tools["run_named_command"] = func(ctx context.Context, c *call, a map[string]any) error { return c.runNamed(ctx, a) }
	onNewHost = append(onNewHost, func(h *Host) { h.runner = detectRunner() })
}

func runSpecFor(root, source string, command Command, cfg *Config) (RunSpec, error) {
	timeout := command.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	memory := command.MemoryMB
	if memory == 0 {
		memory = defaultMemoryMB
	}
	var readOnly []string
	for _, dir := range cfg.Sandbox.ReadOnly {
		readOnly = append(readOnly, expandHome(dir))
	}
	hide, err := masks(source, cfg)
	if err != nil {
		return RunSpec{}, err
	}
	return RunSpec{Root: root, Source: source, Argv: command.Argv, Timeout: time.Duration(timeout) * time.Second,
		MemoryMB: memory, Write: command.Write, ReadOnly: readOnly, Hide: hide}, nil
}

// maxMasks caps how many paths one run hides: past it the command is refused rather than run with
// a command line too long for the sandbox.
const maxMasks = 2000

// masks lists what the sandbox hides under source: every path the denylist covers, so a project's test can't print
// .env back to a guest, and what denied links lead to. node_modules isn't walked: that would be slow on every run.
func masks(source string, cfg *Config) ([]string, error) {
	var all []string
	for _, rel := range findLinks(source, cfg).read {
		if info, err := os.Stat(filepath.Join(source, filepath.FromSlash(rel))); err == nil {
			all = append(all, maskName(rel, info.IsDir()))
		}
	}
	err := filepath.WalkDir(source, func(p string, d fs.DirEntry, walkErr error) error {
		if p == source {
			return walkErr
		}
		if walkErr != nil {
			return nil // unreadable here is unreadable in the sandbox too
		}
		rel, err := filepath.Rel(source, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if denied(cfg, rel, false) {
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			all = append(all, maskName(rel, d.IsDir()))
			if len(all) > maxMasks {
				return fmt.Errorf("the project has over %d denied files, too many to mask in the sandbox", maxMasks)
			}
			return skipDir(d)
		}
		if d.IsDir() && d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		return nil
	})
	// what's in a hidden folder is hidden with it, and has nothing left to mount over
	var hide []string
	for _, rel := range all {
		if !slices.ContainsFunc(all, func(dir string) bool { return dir != rel && strings.HasSuffix(dir, "/") && strings.HasPrefix(rel, dir) }) {
			hide = append(hide, rel)
		}
	}
	return hide, err
}

// protected: what a writable command does to rel (or to anything inside it) stays in its copy. These are what a tool on
// the host runs or follows later: BuiltinWriteDeny, BuiltinAlwaysAsk (agent instructions, CI, build and install
// files), node_modules (npm runs its .bin and its packages' code), and git's and Drawa's own folders.
func protected(rel string) bool {
	return matchAny(BuiltinWriteDeny, rel, true) || asksFirst(rel) ||
		matchAny([]string{"node_modules/", ".git/", ".drawa/"}, rel, true)
}

func maskName(rel string, dir bool) string {
	if dir {
		return rel + "/"
	}
	return rel
}

func skipDir(d fs.DirEntry) error {
	if d.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

func detectRunner() Runner {
	switch runtime.GOOS {
	case "linux":
		if bin, err := exec.LookPath("bwrap"); err == nil {
			// some systems have it and forbid it (Ubuntu's limit on user namespaces): every command would seem to fail
			probe := func(more ...string) (*procx.Result, error) {
				argv := append([]string{"--unshare-all", "--ro-bind", "/", "/", "--proc", "/proc", "--dev", "/dev"}, more...)
				return procx.RunLimitIn("/", 10*time.Second, 4<<10, "", nil, append(append([]string{bin}, argv...), "/bin/sh", "-c", ":")...)
			}
			// ponytail: a bwrap older than 0.7 has no --size, so there /tmp isn't capped (tmpfs's own limit is half the
			// memory); running commands in a cgroup would cap them too.
			sized, err := probe("--size", "1048576", "--tmpfs", "/tmp")
			if err == nil && sized.Code == 0 {
				return &sandboxRunner{name: "bwrap", bin: bin, sized: true}
			}
			result, err := probe()
			if err != nil {
				return noRunner{why: err.Error()}
			}
			if result.Code != 0 {
				return noRunner{why: strings.TrimSpace(limitText(result.Stderr, 300))}
			}
			return &sandboxRunner{name: "bwrap", bin: bin}
		}
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err == nil {
			return &sandboxRunner{name: "sandbox-exec", bin: "/usr/bin/sandbox-exec"}
		}
	}
	return noRunner{}
}

type noRunner struct{ why string } // why: a sandbox is there but doesn't work

func (noRunner) Name() string { return "" }
func (noRunner) Run(context.Context, RunSpec) (RunResult, error) {
	return RunResult{}, errNoSandbox
}

type sandboxRunner struct {
	name, bin string
	sized     bool // bwrap knows --size
}

func (s *sandboxRunner) Name() string { return s.name }

// limited wraps argv in a shell that caps its data size (ulimit -d, in KB) before exec'ing it. Not the address
// space (ulimit -v): V8 and the JVM reserve far more of that than they use, so node or java would die at start.
// Since Linux 4.7 the data limit counts every private writable mapping, which is the memory a program really uses.
// ponytail: macOS doesn't enforce RLIMIT_DATA, so there memory is bounded only by the time limit; a cgroup
// (systemd-run -p MemoryMax) would bound a whole process tree on Linux.
func limited(spec RunSpec) []string {
	return append([]string{"/bin/sh", "-c", `ulimit -d "$1" 2>/dev/null; shift; exec "$@"`, "sh", strconv.Itoa(spec.MemoryMB * 1024)}, spec.Argv...)
}

// systemDirs are mounted read-only so programs can run at all; nothing under $HOME is, unless share.json says.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt", "/nix"}

// BwrapArgv builds the bubblewrap command line: every namespace unshared (so no network), the system folders
// read-only, a private /tmp, the project's source at its own path (read-only unless the command writes) with the
// denied paths masked, an empty environment but for PATH,
// HOME=/tmp and the language.
func BwrapArgv(bin string, spec RunSpec) []string {
	argv := []string{bin, "--die-with-parent", "--new-session", "--unshare-all"} // (Run gives it an empty environment: --clearenv is newer than some systems' bwrap)
	for _, dir := range systemDirs {
		argv = append(argv, "--ro-bind-try", dir, dir)
	}
	argv = append(argv, "--proc", "/proc", "--dev", "/dev")
	for _, dir := range []string{"/dev/shm", "/tmp"} { // files there are memory ulimit doesn't count
		if spec.TmpMB > 0 {
			argv = append(argv, "--size", strconv.Itoa(spec.TmpMB<<20))
		}
		argv = append(argv, "--tmpfs", dir)
	}
	for _, dir := range spec.ReadOnly {
		argv = append(argv, "--ro-bind-try", dir, dir)
	}
	mount := "--ro-bind"
	if spec.Write {
		mount = "--bind"
	}
	argv = append(argv, mount, spec.Source, spec.Root)
	for _, rel := range spec.Deps {
		dir := filepath.Join(spec.Root, filepath.FromSlash(rel))
		argv = append(argv, "--ro-bind-try", dir, dir)
	}
	for _, rel := range spec.Hide {
		dest := filepath.Join(spec.Root, filepath.FromSlash(strings.TrimSuffix(rel, "/")))
		if strings.HasSuffix(rel, "/") {
			argv = append(argv, "--tmpfs", dest, "--remount-ro", dest)
		} else {
			argv = append(argv, "--ro-bind", "/dev/null", dest)
		}
	}
	argv = append(argv, "--remount-ro", "/dev", "--remount-ro", "/") // both are memory too
	argv = append(argv, "--chdir", spec.Root,
		"--setenv", "PATH", "/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin",
		"--setenv", "HOME", "/tmp", "--setenv", "TMPDIR", "/tmp", "--setenv", "LANG", "C.UTF-8",
		"--setenv", "GOFLAGS", "-buildvcs=false", "--") // .git is hidden, so go build can't stamp it
	return append(argv, limited(spec)...)
}

// macLaunchers are programs that reach outside a sandbox-exec profile by asking another process to act (open an
// app, script one, touch the clipboard): denied by path on top of the Apple Events and mach-lookup rules.
var macLaunchers = []string{"/usr/bin/osascript", "/usr/bin/osacompile", "/usr/bin/open", "/usr/bin/automator",
	"/usr/bin/shortcuts", "/usr/bin/pbcopy", "/usr/bin/pbpaste", "/usr/bin/say", "/usr/bin/lsappinfo"}

// macServices are the mach services that let a process start or script other apps, or read the clipboard.
var macServices = []string{"com.apple.coreservices.launchservicesd", "com.apple.lsd.mapdb", "com.apple.lsd.modifydb",
	"com.apple.lsd.open", "com.apple.pasteboard.1", "com.apple.coreservices.appleevents", "com.apple.tccd",
	"com.apple.tccd.system", "com.apple.windowserver.active"}

// SandboxProfile is macOS's: no network, no Apple Events and none of the services or programs that start or script
// other apps; no writes outside the source (when the command writes) and the run's own temp folder; nothing
// under /Users, /Volumes, $HOME, /private/tmp or /private/var/folders (every user's temp and cache folders)
// readable but the source, the run's temp folder and the extra read-only folders; the denylist hidden. (sandbox-exec can't remount, so a temp copy runs where it is.) spec.Source and
// tmp must be resolved (Run does it): the profile matches the paths the kernel sees, so /var/folders/... would
// match nothing where the file is /private/var/folders/.... tmp is the run's own temp folder, "" for none.
// ponytail: it starts from (allow default) and denies; (deny default) with an allowlist would close what isn't
// named here (other users' files outside /Users, sysctl and IPC services), but needs testing against real builds
// on a Mac first.
func SandboxProfile(spec RunSpec, home, tmp string) string {
	quote := func(s string) string { return strconv.Quote(s) }
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny network*)\n(deny appleevent-send)\n")
	b.WriteString("(deny mach-lookup")
	for _, name := range macServices {
		fmt.Fprintf(&b, " (global-name %s)", quote(name))
	}
	b.WriteString(")\n(deny process-exec")
	for _, bin := range macLaunchers {
		fmt.Fprintf(&b, " (literal %s)", quote(bin))
	}
	b.WriteString(")\n(deny file-write*)\n")
	b.WriteString(`(allow file-write* (literal "/dev/null") (literal "/dev/tty")`)
	if tmp != "" {
		fmt.Fprintf(&b, " (subpath %s)", quote(tmp))
	}
	if spec.Write {
		fmt.Fprintf(&b, " (subpath %s)", quote(spec.Source))
	}
	b.WriteString(")\n")
	b.WriteString(`(deny file-read* (subpath "/Users") (subpath "/Volumes") (subpath "/private/tmp") (subpath "/private/var/folders")`)
	if home != "" {
		fmt.Fprintf(&b, " (subpath %s)", quote(home))
	}
	b.WriteString(")\n")
	fmt.Fprintf(&b, "(allow file-read* (subpath %s)", quote(spec.Source))
	if tmp != "" {
		fmt.Fprintf(&b, " (subpath %s)", quote(tmp))
	}
	for _, dir := range spec.ReadOnly {
		fmt.Fprintf(&b, " (subpath %s)", quote(dir))
	}
	for _, rel := range spec.Deps {
		fmt.Fprintf(&b, " (subpath %s)", quote(filepath.Join(spec.Root, filepath.FromSlash(rel))))
	}
	b.WriteString(")\n")
	// Node looks at every folder above a script before it runs it: those may be looked at, not listed
	var parents []string
	below := append([]string{spec.Source, spec.Root, tmp}, spec.ReadOnly...)
	for _, rel := range spec.Deps { // a copy's node_modules is a link to the project's
		below = append(below, filepath.Join(spec.Root, filepath.FromSlash(rel)))
	}
	for _, dir := range below {
		for dir != "" && dir != "/" && dir != "." {
			if dir = filepath.Dir(dir); !contains(parents, dir) {
				parents = append(parents, dir)
			}
		}
	}
	b.WriteString("(allow file-read-metadata")
	for _, dir := range parents {
		fmt.Fprintf(&b, " (literal %s)", quote(dir))
	}
	b.WriteString(")\n")
	if len(spec.Hide) > 0 {
		b.WriteString("(deny file-read* file-write*")
		for _, rel := range spec.Hide {
			for _, root := range []string{spec.Source, spec.Root} { // (Deps are read where the project is)
				full := filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(rel, "/")))
				if strings.HasSuffix(rel, "/") {
					fmt.Fprintf(&b, " (subpath %s)", quote(full))
				} else {
					fmt.Fprintf(&b, " (literal %s)", quote(full))
				}
			}
		}
		b.WriteString(")\n")
	}
	return b.String()
}

func (s *sandboxRunner) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	for _, rel := range spec.Deps { // a place to mount each on; macOS can't mount, so a link there
		at := filepath.Join(spec.Source, filepath.FromSlash(rel))
		if s.name == "bwrap" {
			os.MkdirAll(at, 0o755)
		} else {
			os.MkdirAll(filepath.Dir(at), 0o755)
			os.Symlink(filepath.Join(spec.Root, filepath.FromSlash(rel)), at)
		}
	}
	var argv, env []string
	dir := spec.Root
	switch s.name {
	case "bwrap":
		if s.sized {
			spec.TmpMB = spec.MemoryMB
		}
		argv = BwrapArgv(s.bin, spec)
		// not Drawa's own environment: bwrap is process 1 in there, so /proc/1/environ would show the host's API keys
		env = []string{"PATH=/usr/bin:/bin"}
	default:
		home, _ := os.UserHomeDir()
		if real, err := filepath.EvalSymlinks(home); err == nil {
			home = real
		}
		tmp, err := os.MkdirTemp("", "drawa-run-*") // the run's own, not /tmp, which other programs share
		if err != nil {
			return RunResult{}, err
		}
		defer os.RemoveAll(tmp)
		if real, err := filepath.EvalSymlinks(tmp); err == nil {
			tmp = real
		}
		if real, err := filepath.EvalSymlinks(spec.Source); err == nil {
			spec.Source = real // a check's copy is under /var/folders, which is /private/var/folders to the kernel
		}
		for _, folder := range slices.Clone(spec.ReadOnly) { // (cloned: the config's own list stays as it is)
			if real, err := filepath.EvalSymlinks(folder); err == nil && !slices.Contains(spec.ReadOnly, real) {
				spec.ReadOnly = append(slices.Clip(spec.ReadOnly), real)
			}
		}
		argv = append([]string{s.bin, "-p", SandboxProfile(spec, home, tmp)}, limited(spec)...)
		env = []string{"PATH=/usr/local/bin:/usr/bin:/bin:/opt/homebrew/bin", "HOME=" + tmp, "TMPDIR=" + tmp, "LANG=en_US.UTF-8", "GOFLAGS=-buildvcs=false"}
		dir = spec.Source
	}
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	out := &tailBuffer{max: maxCommandOutput}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what it left running (macOS: bwrap's own namespace ends with it)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // the command itself ended well; something it left running still held its output
	}
	result := RunResult{Output: out.String(), TimedOut: ctx.Err() == context.DeadlineExceeded}
	if cmd.ProcessState != nil {
		result.Code = cmd.ProcessState.ExitCode()
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) && !result.TimedOut {
		return result, err
	}
	return result, nil
}

// tailBuffer keeps the last max bytes written to it: a test run's verdict is at its end.
type tailBuffer struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	max  int
	lost bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if over := t.buf.Len() - t.max; over > 0 {
		t.buf.Next(over)
		t.lost = true
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lost {
		return "…" + t.buf.String()
	}
	return t.buf.String()
}

// runNamed runs a command share.json defines by name, never free text, in the sandbox, on a copy of the project; when
// it may write, its changes are brought back after it (bringBack). Never on the project itself: a mask over .env goes
// away when the host's editor saves by renaming a new file over it, and one created meanwhile never had a mask. Its
// answer is the exit code and the output's tail: data for the guest's agent.
func (c *call) runNamed(ctx context.Context, args map[string]any) error {
	name := str(args, "name")
	cfg := c.host.guard.config()
	command, ok := cfg.Commands[name]
	if !ok {
		names := make([]string, 0, len(cfg.Commands))
		for n := range cfg.Commands {
			names = append(names, n)
		}
		sortStrings(names)
		if len(names) == 0 {
			return fmt.Errorf("no command named %q: the host defined none", name)
		}
		return fmt.Errorf("no command named %q (there are: %s)", name, strings.Join(names, ", "))
	}
	if !c.role.mayRun(name) {
		return fmt.Errorf("your role may not run %q", name)
	}
	if c.host.runner.Name() == "" {
		return errNoSandbox
	}
	h := c.host
	h.mu.Lock()
	if c.guest.running >= maxRunsPerGuest {
		h.mu.Unlock()
		return fmt.Errorf("%d of your commands are running already: wait for one to finish", maxRunsPerGuest)
	}
	select {
	case <-h.stopped:
		h.mu.Unlock()
		return ErrUnknown
	default:
	}
	c.guest.running++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		c.guest.running--
		h.mu.Unlock()
	}()
	started := time.Now()
	source, before, done, err := h.tempCopy()
	if err != nil {
		return err
	}
	defer done()
	spec, err := runSpecFor(h.Root(), source, command, cfg)
	if err != nil {
		return err
	}
	deps, hide, err := h.dependencies(cfg)
	if err != nil {
		return err
	}
	spec.Deps, spec.Hide = deps, append(spec.Hide, hide...)
	result, err := h.runner.Run(ctx, spec)
	if err != nil {
		return err
	}
	if command.Write {
		if result.TimedOut || ctx.Err() != nil {
			result.Output += "\n(it was stopped, so none of its changes were brought into the project)\n"
		} else {
			result.Output += c.bringBack(name, command, source, before, started)
		}
	}
	status := fmt.Sprintf("%s: exit code %d", name, result.Code)
	if result.TimedOut {
		status = fmt.Sprintf("%s: stopped at its time limit", name)
	}
	return c.say(status + "\n---\n" + result.Output)
}
