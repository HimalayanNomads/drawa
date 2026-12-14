package share

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

func runSpecFor(root, source string, command Command, cfg *Config) RunSpec {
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
	return RunSpec{Root: root, Source: source, Argv: command.Argv, Timeout: time.Duration(timeout) * time.Second,
		MemoryMB: memory, Write: command.Write, ReadOnly: readOnly}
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
// read-only, a private /tmp, the project's source at its own path (read-only unless the command writes), an empty
// environment but for PATH, HOME=/tmp and the language.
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
	argv = append(argv, mount, spec.Source, spec.Root, "--chdir", spec.Root,
		"--setenv", "PATH", "/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin",
		"--setenv", "HOME", "/tmp", "--setenv", "TMPDIR", "/tmp", "--setenv", "LANG", "C.UTF-8", "--")
	return append(argv, limited(spec)...)
}

// SandboxProfile is macOS's: no network, no writes outside the source and temp, and nothing under $HOME readable
// but the source and the extra read-only folders. (sandbox-exec can't remount, so a temp copy runs where it is.)
func SandboxProfile(spec RunSpec, home string) string {
	quote := func(s string) string { return strconv.Quote(s) }
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny network*)\n(deny file-write*)\n")
	fmt.Fprintf(&b, "(allow file-write* (literal \"/dev/null\") (subpath \"/private/tmp\") (subpath \"/private/var/folders\")")
	if spec.Write {
		fmt.Fprintf(&b, " (subpath %s)", quote(spec.Source))
	}
	b.WriteString(")\n")
	if home != "" {
		fmt.Fprintf(&b, "(deny file-read* (subpath %s))\n", quote(home))
	}
	fmt.Fprintf(&b, "(allow file-read* (subpath %s)", quote(spec.Source))
	for _, dir := range spec.ReadOnly {
		fmt.Fprintf(&b, " (subpath %s)", quote(dir))
	}
	b.WriteString(")\n")
	return b.String()
}

func (s *sandboxRunner) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	var argv []string
	dir := spec.Root
	switch s.name {
	case "bwrap":
		argv = BwrapArgv(s.bin, spec)
	default:
		home, _ := os.UserHomeDir()
		if real, err := filepath.EvalSymlinks(home); err == nil {
			home = real
		}
		argv = append([]string{s.bin, "-p", SandboxProfile(spec, home)}, limited(spec)...)
		dir = spec.Source
	}
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	if s.name != "bwrap" {
		cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin:/opt/homebrew/bin", "HOME=/tmp", "TMPDIR=/tmp", "LANG=en_US.UTF-8"}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	out := &tailBuffer{max: maxCommandOutput}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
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
	result, err := c.host.runner.Run(ctx, runSpecFor(c.host.Root(), c.host.Root(), command, cfg))
	if err != nil {
		return err
	}
	status := fmt.Sprintf("%s: exit code %d", name, result.Code)
	if result.TimedOut {
		status = fmt.Sprintf("%s: stopped at its time limit", name)
	}
	return c.say(status + "\n---\n" + result.Output)
}
