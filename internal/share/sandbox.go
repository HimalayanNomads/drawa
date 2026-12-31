package share

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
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
	Write        bool     // Source mounted writable
	ReadOnly     []string // extra folders mounted read-only
	// Hide are paths under Source the command never sees (the denylist): a folder shows empty, a file can't be
	// opened. A folder's entry ends in "/". Protect are paths under Source that stay read-only even when Write is
	// set (protected: files that make a tool run code on the host later, steer its agents, or run at install, build
	// or CI time, and node_modules). On Linux the folders above both can't be renamed. Both are slash-separated and relative to Source; masks fills them in.
	Hide, Protect []string
	// Deps are the project's installed dependencies (node_modules, relative to Root) that a check's copy leaves out:
	// shown read-only where they are in the project.
	Deps []string

	before map[string]string // existing, when beginWrite already listed it
}

type RunResult struct {
	Code     int
	Output   string // stdout and stderr together, the last maxCommandOutput bytes
	TimedOut bool
	SetAside []string // what a writable run left where protected files go (setAside)
}

// Runner runs a command with only the project mounted, no network, and time and memory limits. Name is "" when
// this machine has no sandbox: named commands are then refused rather than run unconfined.
type Runner interface {
	Name() string
	Run(ctx context.Context, spec RunSpec) (RunResult, error)
}

// commandState is the Host's runner for named commands and checks.
type commandState struct {
	runner Runner         // swapped in tests
	writes sync.WaitGroup // writable commands running: Stop waits until they're cleaned up after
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
// project's test can't print .env back to a guest) and every path protected covers (so a writable command can't
// plant a hook, rewrite CLAUDE.md or package.json, or swap a program in node_modules/.bin). Links aren't followed,
// but a denied link that points inside source hides its target too. node_modules isn't walked: the whole folder is
// kept read-only, and walking it on every run would be slow.
func masks(source string, cfg *Config) (hide, protect []string, err error) {
	var under []string // protected folders already listed: what's inside them is read-only with them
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
		link := d.Type()&fs.ModeSymlink != 0
		if denied(cfg, rel, false) {
			if link {
				if inner, dir, ok := linkTarget(source, p); ok {
					hide = append(hide, maskName(inner, dir)) // a denied link that points inside source: its target too
				}
				return nil
			}
			hide = append(hide, maskName(rel, d.IsDir()))
			return skipDir(d)
		}
		if protected(rel) && !inside(under, rel) {
			if link { // writing through package.json -> config/package.json changes what package.json says
				if inner, dir, ok := linkTarget(source, p); ok {
					protect = append(protect, maskName(inner, dir))
				}
				return nil
			}
			protect = append(protect, maskName(rel, d.IsDir()))
			if d.IsDir() {
				if d.Name() == "node_modules" {
					return filepath.SkipDir // other people's code, too big to walk on every run
				}
				under = append(under, rel+"/") // walked on: a denied file inside must still be hidden
			}
		}
		if link {
			return nil
		}
		if len(hide)+len(protect) > maxMasks {
			return fmt.Errorf("the project has over %d denied or protected files, too many to mask in the sandbox", maxMasks)
		}
		return nil
	})
	return hide, protect, err
}

// linkTarget is where the link at p leads, relative to source, if that's inside source; dir: it's a folder.
func linkTarget(source, p string) (inner string, dir, ok bool) {
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false, false
	}
	real, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", false, false
	}
	rel, err := filepath.Rel(real, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "", false, false
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", false, false
	}
	return filepath.ToSlash(rel), info.IsDir(), true
}

func inside(dirs []string, rel string) bool {
	for _, dir := range dirs {
		if strings.HasPrefix(rel, dir) {
			return true
		}
	}
	return false
}

// protected: a writable command must leave rel (or anything inside it) as it is, and must not create it. These are
// what a tool on the host runs or follows later: BuiltinWriteDeny, BuiltinAlwaysAsk (agent instructions, CI,
// build and install files), node_modules (npm runs its .bin and its packages' code), and git's and Drawa's own
// folders.
func protected(rel string) bool {
	return matchAny(BuiltinWriteDeny, rel, true) || matchAny(BuiltinAlwaysAsk, rel, true) ||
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

// setAsideDir is where setAside moves things: denied to guests, and out of git by its own .gitignore.
const setAsideDir = ".drawa/set-aside"

// setAside moves away what protected covers and wasn't there before a writable command ran (the sandbox keeps
// existing ones read-only, but can't mount over a path that doesn't exist yet), and puts back protected links the
// command replaced or removed (a link can't be mounted read-only, only its target). Moved, not deleted: the project
// is live, so the host may have made one meanwhile (an npm install, a branch switch). until: when cleaning up after a
// run that was cut short, only what was there by then is moved (zero: everything). It returns what it moved.
func setAside(source string, before map[string]string, until time.Time) []string {
	if _, had := before[".drawa"]; !had {
		os.RemoveAll(filepath.Join(source, ".drawa")) // a check's copy has none: never move things through one a command made
	}
	bin := filepath.Join(source, filepath.FromSlash(setAsideDir), time.Now().Format("20060102-150405-")+randomHex(3))
	var moved []string
	move := func(p, rel string) {
		dest := filepath.Join(bin, filepath.FromSlash(rel))
		err := os.MkdirAll(filepath.Dir(dest), 0o700)
		if err == nil {
			os.WriteFile(filepath.Join(filepath.Dir(bin), ".gitignore"), []byte("*\n"), 0o600)
			err = os.Rename(p, dest)
		}
		if err != nil {
			os.RemoveAll(p) // it can't stay: something would run it
		}
		moved = append(moved, rel)
	}
	filepath.WalkDir(source, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == source {
			return nil
		}
		rel, err := filepath.Rel(source, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !protected(rel) {
			return nil
		}
		link, had := before[rel]
		changed := !had
		if link != "" {
			now, _ := os.Readlink(p)
			changed = now != link
		}
		if changed && (until.IsZero() || thereBy(p, until)) {
			move(p, rel)
		}
		return skipDir(d) // there before, so mounted read-only: nothing inside it can be new
	})
	for rel, link := range before {
		if !filepath.IsLocal(filepath.FromSlash(rel)) { // the list may come from a file
			continue
		}
		p := filepath.Join(source, filepath.FromSlash(rel))
		if _, err := os.Lstat(p); link != "" && errors.Is(err, os.ErrNotExist) {
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.Symlink(link, p)
		}
	}
	return moved
}

// thereBy: p, or anything in it, was last changed by until. By the inode's change time, which a command can't set
// back or forward as it can the modification time.
func thereBy(p string, until time.Time) bool {
	found := false
	filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := d.Info(); err == nil && !changeTime(info).After(until) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// writeJournal notes the writable command running now: what was there before it, so that its run can still be cleaned
// up after if Drawa dies in the middle. Its lock is what keeps two such commands apart (also those of two Drawas on
// one project): each would take what the other planted for something that was there before.
const writeJournal = setAsideDir + "/running.json"

type writeRun struct {
	Until  time.Time         `json:"until"` // the command had ended by then
	Before map[string]string `json:"before"`
}

var errWriting = errors.New("another command that writes to the project is running: try again when it's done")

// lockJournal opens root's journal, holding its lock until it's closed (or this process ends), and cleans up after a
// run that never got to it.
func lockJournal(root string) (journal *os.File, moved []string, err error) {
	name := filepath.Join(root, filepath.FromSlash(writeJournal))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(name), ".gitignore"), []byte("*\n"), 0o600); err != nil {
		return nil, nil, err
	}
	if journal, err = os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return nil, nil, err
	}
	if err := syscall.Flock(int(journal.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		journal.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil, errWriting
		}
		return nil, nil, fmt.Errorf("couldn't lock %s: %w", writeJournal, err)
	}
	var cut writeRun
	if json.NewDecoder(journal).Decode(&cut) == nil && !cut.Until.IsZero() {
		moved = setAside(root, cut.Before, cut.Until)
	}
	if err := journal.Truncate(0); err != nil {
		journal.Close()
		return nil, moved, err
	}
	return journal, moved, nil
}

// beginWrite notes that a command is about to write to root for at most timeout; done says it's over and cleaned up.
func beginWrite(root string, timeout time.Duration) (before map[string]string, done func(), err error) {
	journal, _, err := lockJournal(root)
	if err != nil {
		return nil, nil, err
	}
	before = existing(root)
	raw, err := json.Marshal(writeRun{time.Now().Add(timeout + 10*time.Second), before})
	if err == nil {
		_, err = journal.WriteAt(raw, 0)
	}
	if err == nil {
		err = journal.Sync()
	}
	if err != nil {
		journal.Close()
		return nil, nil, err
	}
	return before, func() { journal.Truncate(0); journal.Close() }, nil
}

// Recover cleans up after a writable command that Drawa died during: the server runs it as it starts, before the
// host's tools find what was planted. It returns what it moved to setAsideDir.
func Recover(root string) []string {
	if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(writeJournal))); err != nil || info.Size() == 0 {
		return nil
	}
	journal, moved, err := lockJournal(root)
	if err == nil {
		journal.Close()
	}
	return moved
}

// existing lists the paths under source that protected covers, before a writable command runs, each with where it
// leads if it's a link ("": it isn't one).
func existing(source string) map[string]string {
	seen := map[string]string{}
	filepath.WalkDir(source, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == source {
			return nil
		}
		if rel, err := filepath.Rel(source, p); err == nil && protected(filepath.ToSlash(rel)) {
			link, _ := os.Readlink(p)
			seen[filepath.ToSlash(rel)] = link
			return skipDir(d)
		}
		return nil
	})
	return seen
}

// ancestors are the folders above paths (Hide and Protect), outermost first, without source itself.
func ancestors(paths ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, rel := range paths {
		for dir := path.Dir(strings.TrimSuffix(rel, "/")); dir != "." && !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
			out = append(out, dir)
		}
	}
	sort.Strings(out) // a folder sorts before what's inside it
	return out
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
	if spec.Write {
		// a mount pins only itself: its folder could still be renamed and made again with another package.json in it,
		// or carry a denied file to a name the denylist doesn't know. A folder that is a mount can't be renamed either
		// ponytail: a rename from one of these folders to another fails with EXDEV (mv copies instead); a tool that
		// can't cope needs a seccomp filter on rename instead of mounts
		for _, rel := range ancestors(append(append([]string{}, spec.Protect...), spec.Hide...)...) {
			name := filepath.FromSlash(rel)
			argv = append(argv, "--bind", filepath.Join(spec.Source, name), filepath.Join(spec.Root, name))
		}
	}
	// protected paths first, the check's dependencies over their empty places, hidden ones last: a read-only bind of .github/ mounted later would show a denied file
	// inside it again
	for _, rel := range spec.Protect {
		name := filepath.FromSlash(strings.TrimSuffix(rel, "/"))
		argv = append(argv, "--ro-bind", filepath.Join(spec.Source, name), filepath.Join(spec.Root, name))
	}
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
// readable but the source, the run's temp folder and the extra read-only folders; the denylist hidden and the
// protected files never written. (sandbox-exec can't remount, so a temp copy runs where it is.) spec.Source and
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
	// Protected files: never written, whether they exist yet or not, at any depth.
	b.WriteString("(deny file-write*")
	names := append(append([]string{".git", ".drawa", "node_modules"}, BuiltinWriteDeny...), BuiltinAlwaysAsk...)
	for _, name := range names {
		name = strings.TrimSuffix(name, "/")
		fmt.Fprintf(&b, " (regex #\"^%s/(.*/)?%s(/.*)?$\")", regexp.QuoteMeta(spec.Source), regexp.QuoteMeta(name))
	}
	for _, rel := range spec.Protect { // where a protected link leads, too: its name isn't one of those
		full := filepath.Join(spec.Source, filepath.FromSlash(strings.TrimSuffix(rel, "/")))
		if strings.HasSuffix(rel, "/") {
			fmt.Fprintf(&b, " (subpath %s)", quote(full))
		} else {
			fmt.Fprintf(&b, " (literal %s)", quote(full))
		}
	}
	b.WriteString(")\n")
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
	before := spec.before
	if spec.Write && before == nil {
		before = existing(spec.Source)
	}
	var argv, env []string
	dir := spec.Root
	switch s.name {
	case "bwrap":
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
	result := RunResult{Output: out.String(), TimedOut: ctx.Err() == context.DeadlineExceeded}
	if spec.Write {
		if result.SetAside = setAside(spec.Source, before, time.Time{}); len(result.SetAside) > 0 {
			result.Output += "\n(moved aside what appeared during the run and would run code on the host later: " + strings.Join(result.SetAside, ", ") + ")\n"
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
	if command.Write {
		h.writes.Add(1)
		defer h.writes.Done()
	}
	c.guest.running++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		c.guest.running--
		h.mu.Unlock()
	}()
	var before map[string]string
	if command.Write {
		var done func()
		var err error
		if before, done, err = beginWrite(h.Root(), time.Duration(cmp.Or(command.Timeout, defaultTimeout))*time.Second); err != nil {
			return err
		}
		defer done()
		defer h.holdRepos()()
	}
	spec, err := runSpecFor(c.host.Root(), c.host.Root(), command, cfg)
	if err != nil {
		return err
	}
	spec.before = before
	result, err := c.host.runner.Run(ctx, spec)
	if err != nil {
		return err
	}
	if len(result.SetAside) > 0 { // the host may have made one of them: say where they went
		h.guard.Record(AuditEntry{Guest: c.guest.ID, Name: c.guest.Name, Tool: "set_aside", Args: map[string]any{"command": name, "paths": strings.Join(result.SetAside, ", ")}, Result: "ok"})
		h.feed.Push(map[string]any{"type": "set-aside", "command": name, "paths": result.SetAside, "dir": setAsideDir})
	}
	status := fmt.Sprintf("%s: exit code %d", name, result.Code)
	if result.TimedOut {
		status = fmt.Sprintf("%s: stopped at its time limit", name)
	}
	return c.say(status + "\n---\n" + result.Output)
}
