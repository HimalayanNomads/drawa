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
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var errNoSandbox = errors.New("named commands need a sandbox: install bubblewrap (bwrap) on Linux; macOS has sandbox-exec built in")

const maxCommandOutput = 64 << 10

// RunSpec is one sandboxed run: argv in Root, where Source (the project, or a temp copy of it) is mounted.
type RunSpec struct {
	Root, Source string
	Argv         []string
	Timeout      time.Duration
	MemoryMB     int
	Write        bool     // Source mounted writable
	ReadOnly     []string // extra folders mounted read-only
	// Hide are paths under Source the command never sees (the denylist): a folder shows empty, a file can't be
	// opened. A folder's entry ends in "/". Protect are paths under Source that stay read-only even when Write is
	// set (BuiltinWriteDeny: files that make a tool run code on the host later). Both are slash-separated and
	// relative to Source; masks fills them in.
	Hide, Protect []string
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
	hide, protect, err := masks(source, cfg)
	if err != nil {
		return RunSpec{}, err
	}
	return RunSpec{Root: root, Source: source, Argv: command.Argv, Timeout: time.Duration(timeout) * time.Second,
		MemoryMB: memory, Write: command.Write, ReadOnly: readOnly, Hide: hide, Protect: protect}, nil
}

// maxMasks caps how many paths one run hides or protects: past it the command is refused rather than run with
// a command line too long for the sandbox.
const maxMasks = 2000

// masks lists what the sandbox hides and keeps read-only under source: every path the denylist covers (so a
// project's test can't print .env back to a guest) and every path that runs code later (so a writable command
// can't plant a hook). Links aren't followed, but a denied link that points inside source hides its target too.
// node_modules isn't walked: it's other people's code, and walking it on every run would be slow.
func masks(source string, cfg *Config) (hide, protect []string, err error) {
	err = filepath.WalkDir(source, func(p string, d fs.DirEntry, walkErr error) error {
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
				if target, err := filepath.EvalSymlinks(p); err == nil {
					if real, err := filepath.EvalSymlinks(source); err == nil {
						if inner, err := filepath.Rel(real, target); err == nil && inner != ".." && !strings.HasPrefix(inner, "../") && !filepath.IsAbs(inner) {
							if info, err := os.Stat(target); err == nil {
								hide = append(hide, maskName(filepath.ToSlash(inner), info.IsDir()))
							}
						}
					}
				}
				return nil
			}
			hide = append(hide, maskName(rel, d.IsDir()))
			return skipDir(d)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if matchAny(BuiltinWriteDeny, rel, true) {
			protect = append(protect, maskName(rel, d.IsDir()))
			return skipDir(d)
		}
		if d.IsDir() && d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		if len(hide)+len(protect) > maxMasks {
			return fmt.Errorf("the project has over %d denied files, too many to hide in the sandbox", maxMasks)
		}
		return nil
	})
	return hide, protect, err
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

// runsCodeLater: rel is (or is inside) a path a writable command must never create, because a tool on the host
// would run it later: BuiltinWriteDeny, and git's and Drawa's own folders.
func runsCodeLater(rel string) bool {
	return matchAny(BuiltinWriteDeny, rel, true) || matchAny([]string{".git/", ".drawa/"}, rel, true)
}

// removeCreated deletes what a writable command created that runs code later (the sandbox keeps existing ones
// read-only, but can't mount over a path that doesn't exist yet), and says what it removed.
func removeCreated(spec RunSpec, before map[string]bool) []string {
	var removed []string
	filepath.WalkDir(spec.Source, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == spec.Source {
			return nil
		}
		rel, err := filepath.Rel(spec.Source, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() && d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		if !runsCodeLater(rel) {
			return nil
		}
		if !before[rel] {
			if os.RemoveAll(p) == nil {
				removed = append(removed, rel)
			}
			return skipDir(d)
		}
		return nil
	})
	return removed
}

// existing lists the paths under source that runsCodeLater covers, before a writable command runs.
func existing(source string) map[string]bool {
	seen := map[string]bool{}
	filepath.WalkDir(source, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == source {
			return nil
		}
		if d.IsDir() && d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		if rel, err := filepath.Rel(source, p); err == nil && runsCodeLater(filepath.ToSlash(rel)) {
			seen[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	return seen
}

func detectRunner() Runner {
	switch runtime.GOOS {
	case "linux":
		if bin, err := exec.LookPath("bwrap"); err == nil {
			return &sandboxRunner{name: "bwrap", bin: bin}
		}
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err == nil {
			return &sandboxRunner{name: "sandbox-exec", bin: "/usr/bin/sandbox-exec"}
		}
	}
	return noRunner{}
}

type noRunner struct{}

func (noRunner) Name() string { return "" }
func (noRunner) Run(context.Context, RunSpec) (RunResult, error) {
	return RunResult{}, errNoSandbox
}

type sandboxRunner struct{ name, bin string }

func (s *sandboxRunner) Name() string { return s.name }

// limited wraps argv in a shell that caps its address space (ulimit -v, in KB) before exec'ing it.
func limited(spec RunSpec) []string {
	return append([]string{"/bin/sh", "-c", `ulimit -v "$1" 2>/dev/null; shift; exec "$@"`, "sh", strconv.Itoa(spec.MemoryMB * 1024)}, spec.Argv...)
}

// systemDirs are mounted read-only so programs can run at all; nothing under $HOME is, unless share.json says.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt", "/nix"}

// BwrapArgv builds the bubblewrap command line: every namespace unshared (so no network), the system folders
// read-only, a private /tmp, the project's source at its own path (read-only unless the command writes) with the
// denied paths masked and the ones that run code later kept read-only, an empty environment but for PATH,
// HOME=/tmp and the language.
func BwrapArgv(bin string, spec RunSpec) []string {
	argv := []string{bin, "--die-with-parent", "--new-session", "--unshare-all", "--clearenv"}
	for _, dir := range systemDirs {
		argv = append(argv, "--ro-bind-try", dir, dir)
	}
	argv = append(argv, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp")
	for _, dir := range spec.ReadOnly {
		argv = append(argv, "--ro-bind-try", dir, dir)
	}
	mount := "--ro-bind"
	if spec.Write {
		mount = "--bind"
	}
	argv = append(argv, mount, spec.Source, spec.Root)
	for _, rel := range spec.Hide {
		dest := filepath.Join(spec.Root, filepath.FromSlash(strings.TrimSuffix(rel, "/")))
		if strings.HasSuffix(rel, "/") {
			argv = append(argv, "--tmpfs", dest, "--remount-ro", dest)
		} else {
			argv = append(argv, "--ro-bind", "/dev/null", dest)
		}
	}
	for _, rel := range spec.Protect {
		name := filepath.FromSlash(strings.TrimSuffix(rel, "/"))
		argv = append(argv, "--ro-bind", filepath.Join(spec.Source, name), filepath.Join(spec.Root, name))
	}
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
// under /Users, /Volumes, $HOME or /private/tmp readable but the source, the run's temp folder and the extra
// read-only folders; the denylist hidden and the files that run code later never written. (sandbox-exec can't
// remount, so a temp copy runs where it is.) tmp is the run's own temp folder, "" for none.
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
	b.WriteString(`(allow file-write* (literal "/dev/null") (literal "/dev/tty") (subpath "/private/var/folders")`)
	if tmp != "" {
		fmt.Fprintf(&b, " (subpath %s)", quote(tmp))
	}
	if spec.Write {
		fmt.Fprintf(&b, " (subpath %s)", quote(spec.Source))
	}
	b.WriteString(")\n")
	b.WriteString(`(deny file-read* (subpath "/Users") (subpath "/Volumes") (subpath "/private/tmp")`)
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
	b.WriteString(")\n")
	if len(spec.Hide) > 0 {
		b.WriteString("(deny file-read* file-write*")
		for _, rel := range spec.Hide {
			full := filepath.Join(spec.Source, filepath.FromSlash(strings.TrimSuffix(rel, "/")))
			if strings.HasSuffix(rel, "/") {
				fmt.Fprintf(&b, " (subpath %s)", quote(full))
			} else {
				fmt.Fprintf(&b, " (literal %s)", quote(full))
			}
		}
		b.WriteString(")\n")
	}
	// Files that run code later: never written, whether they exist yet or not, at any depth.
	b.WriteString("(deny file-write*")
	names := append([]string{".git", ".drawa"}, BuiltinWriteDeny...)
	for _, name := range names {
		name = strings.TrimSuffix(name, "/")
		fmt.Fprintf(&b, " (regex #\"^%s/(.*/)?%s(/.*)?$\")", regexp.QuoteMeta(spec.Source), regexp.QuoteMeta(name))
	}
	b.WriteString(")\n")
	return b.String()
}

func (s *sandboxRunner) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	var before map[string]bool
	if spec.Write {
		before = existing(spec.Source)
	}
	var argv, env []string
	dir := spec.Root
	switch s.name {
	case "bwrap":
		argv = BwrapArgv(s.bin, spec)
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
		argv = append([]string{s.bin, "-p", SandboxProfile(spec, home, tmp)}, limited(spec)...)
		env = []string{"PATH=/usr/local/bin:/usr/bin:/bin:/opt/homebrew/bin", "HOME=" + tmp, "TMPDIR=" + tmp, "LANG=en_US.UTF-8", "GOFLAGS=-buildvcs=false"}
		dir = spec.Source
	}
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	out := &tailBuffer{max: maxCommandOutput}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	result := RunResult{Output: out.String(), TimedOut: ctx.Err() == context.DeadlineExceeded}
	if spec.Write {
		if removed := removeCreated(spec, before); len(removed) > 0 {
			result.Output += "\n(removed what the command created that would run code on the host later: " + strings.Join(removed, ", ") + ")\n"
		}
	}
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

// runNamed runs a command share.json defines by name, never free text, on the live project, in the sandbox. Its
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
	spec, err := runSpecFor(c.host.Root(), c.host.Root(), command, cfg)
	if err != nil {
		return err
	}
	result, err := c.host.runner.Run(ctx, spec)
	if err != nil {
		return err
	}
	status := fmt.Sprintf("%s: exit code %d", name, result.Code)
	if result.TimedOut {
		status = fmt.Sprintf("%s: stopped at its time limit", name)
	}
	return c.say(status + "\n---\n" + result.Output)
}
