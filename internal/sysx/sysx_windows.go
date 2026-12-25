package sysx

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const NonBlock = 0 // no FIFOs in the file system

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	createJobObject     = kernel32.NewProc("CreateJobObjectW")
	setInformationJob   = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJob  = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject  = kernel32.NewProc("TerminateJobObject")
	setConsoleMode      = kernel32.NewProc("SetConsoleMode")
	resumeProcess       = syscall.NewLazyDLL("ntdll.dll").NewProc("NtResumeProcess")
	errGroupKilled      = errors.New("stopped before it started")
	wsaeAddrInUse       = syscall.Errno(10048)
	errNoBash           = errors.New("Commands need Git for Windows (it brings bash). Install it from https://git-scm.com/downloads/win and restart Drawa.")
	createSuspended     = uint32(0x4)
	processAccess       = uint32(0x0001 | 0x0100 | 0x0800) // terminate, set quota (both for the job), suspend and resume
	extendedLimitInfo   = uintptr(9)                       // JobObjectExtendedLimitInformation
	limitKillOnJobClose = uint32(0x2000)
)

// jobLimits is JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
type jobLimits struct {
	perProcessTime, perJobTime int64
	flags                      uint32
	minWorkingSet              uintptr
	maxWorkingSet              uintptr
	activeProcesses            uint32
	affinity                   uintptr
	priority, scheduling       uint32
	io                         [6]uint64
	memory                     [4]uintptr
}

// job is the Job Object holding a group: children join it by themselves, and closing its last handle (this server
// crashing, too) ends whatever is still in it.
type job struct {
	mu     sync.Mutex
	handle syscall.Handle
	killed bool
}

func NewGroup(cmd *exec.Cmd) *Group {
	// its own console group, so this terminal's Ctrl+C doesn't reach it; suspended until it is in the job, so nothing
	// it starts can be outside it
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createSuspended}
	return &Group{cmd: cmd}
}

func (g *Group) Start() error {
	if err := unshim(g.cmd); err != nil {
		return err
	}
	h, _, err := createJobObject.Call(0, 0)
	if h == 0 {
		return fmt.Errorf("CreateJobObject: %w", err)
	}
	g.job.mu.Lock()
	g.job.handle = syscall.Handle(h)
	err = g.job.limit(limitKillOnJobClose)
	g.job.mu.Unlock()
	if err == nil {
		err = g.cmd.Start()
	}
	if err != nil {
		g.Release()
		return err
	}
	if err := g.join(); err != nil {
		g.cmd.Process.Kill()
		g.cmd.Wait()
		g.Release()
		return err
	}
	return nil
}

// join puts the suspended process in the job and lets it run.
func (g *Group) join() error {
	p, err := syscall.OpenProcess(processAccess, false, uint32(g.cmd.Process.Pid))
	if err != nil {
		return os.NewSyscallError("OpenProcess", err)
	}
	defer syscall.CloseHandle(p)
	g.job.mu.Lock()
	defer g.job.mu.Unlock()
	if g.job.killed {
		return errGroupKilled
	}
	if ok, _, err := assignProcessToJob.Call(uintptr(g.job.handle), uintptr(p)); ok == 0 {
		return os.NewSyscallError("AssignProcessToJobObject", err)
	}
	if status, _, _ := resumeProcess.Call(uintptr(p)); status != 0 {
		return fmt.Errorf("NtResumeProcess: status %#x", status)
	}
	return nil
}

func (j *job) limit(flags uint32) error {
	info := jobLimits{flags: flags}
	if ok, _, err := setInformationJob.Call(uintptr(j.handle), extendedLimitInfo, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); ok == 0 {
		return os.NewSyscallError("SetInformationJobObject", err)
	}
	return nil
}

func (g *Group) Kill() error {
	g.job.mu.Lock()
	defer g.job.mu.Unlock()
	g.job.killed = true
	if g.job.handle == 0 {
		return nil
	}
	if ok, _, err := terminateJobObject.Call(uintptr(g.job.handle), 1); ok == 0 {
		return os.NewSyscallError("TerminateJobObject", err)
	}
	return nil
}

// Term is Kill: Windows has no signal a console program without a window can be asked to end with.
func (g *Group) Term() error { return g.Kill() }

func (g *Group) Release() {
	g.job.mu.Lock()
	defer g.job.mu.Unlock()
	if g.job.handle == 0 {
		return
	}
	g.job.limit(0) // or closing it would end what the program left running on purpose
	syscall.CloseHandle(g.job.handle)
	g.job.handle = 0
}

// unshim points cmd at the program behind an npm .cmd shim. Started as it is, a batch file goes through cmd.exe, which
// reads quotes, % and & in the arguments its own way: a prompt or a folder name could then break the command, or run
// another one.
func unshim(cmd *exec.Cmd) error {
	ext := strings.ToLower(filepath.Ext(cmd.Path))
	if cmd.Err != nil || ext != ".cmd" && ext != ".bat" {
		return nil
	}
	text, err := os.ReadFile(cmd.Path)
	if err != nil {
		return err
	}
	target := shimTarget(string(text))
	if target == "" {
		return fmt.Errorf("%s is a batch file Drawa can't start safely: install the program's own Windows version, or with npm", cmd.Path)
	}
	dir := filepath.Dir(cmd.Path)
	target = filepath.Join(dir, target)
	if strings.EqualFold(filepath.Ext(target), ".exe") {
		cmd.Path = target
		cmd.Args = append([]string{target}, cmd.Args[1:]...)
		return nil
	}
	node := filepath.Join(dir, "node.exe") // the shim's own order
	if _, err := os.Stat(node); err != nil {
		if node, err = exec.LookPath("node"); err != nil {
			return fmt.Errorf("%s needs Node.js: %w", cmd.Path, err)
		}
	}
	cmd.Path = node
	cmd.Args = append([]string{node, target}, cmd.Args[1:]...)
	return nil
}

func Detach(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
}

// Restart runs exe with this process's arguments and terminal, and ends with it. Windows can't replace a running
// process, and leaving at once would give the terminal back to the shell while Drawa still writes to it.
// shortcut: each restart leaves one waiting process behind until Drawa stops; start from a supervisor if that shows.
func Restart(exe string) error {
	if FreePort != nil {
		FreePort()
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Println("restart failed, run drawa again:", err)
		os.Exit(1) // the port is already closed: staying would be a server nobody can reach
	}
	cmd.Wait()
	os.Exit(cmd.ProcessState.ExitCode())
	return nil
}

const replacedExt = ".old"

// Replace: a running .exe can't be written to or deleted, but it can be renamed out of the way.
func Replace(staged, exe string) error {
	old := exe + "." + strconv.FormatInt(time.Now().UnixNano(), 36) + replacedExt
	if err := os.Rename(exe, old); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return os.Rename(staged, exe)
		}
		return err
	}
	if err := os.Rename(staged, exe); err != nil {
		if back := os.Rename(old, exe); back != nil {
			return fmt.Errorf("%w (the previous version is at %s)", err, old)
		}
		return err
	}
	os.Remove(old) // works when nothing runs from it; CleanReplaced gets the rest
	return nil
}

func CleanReplaced(exe string) {
	olds, _ := filepath.Glob(exe + ".*" + replacedExt)
	for _, old := range olds {
		os.Remove(old) // fails while a drawa still runs from it
	}
}

func AddrInUse(err error) bool { return errors.Is(err, wsaeAddrInUse) }

func Writable(p string) bool {
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

func CopyOwner(*os.File, fs.FileInfo) {} // a new file already belongs to the user

func OpenTTY() (in, out *os.File, err error) {
	if in, err = os.OpenFile("CONIN$", os.O_RDWR, 0); err != nil {
		return nil, nil, err
	}
	if out, err = os.OpenFile("CONOUT$", os.O_RDWR, 0); err != nil {
		in.Close()
		return nil, nil, err
	}
	return in, out, nil
}

func EnableColors() {
	h := syscall.Handle(os.Stdout.Fd())
	var mode uint32
	if syscall.GetConsoleMode(h, &mode) == nil {
		setConsoleMode.Call(uintptr(h), uintptr(mode|0x4)) // ENABLE_VIRTUAL_TERMINAL_PROCESSING
	}
}

// Bash finds Git for Windows' bash. Not the bash on PATH: that is usually System32's, which opens WSL, another system
// with its own files and programs.
func Bash() (string, error) {
	if p := os.Getenv("CLAUDE_CODE_GIT_BASH_PATH"); p != "" { // where Claude Code was told to find the same one
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", errNoBash
	}
	// git.exe is in cmd, bin or mingw64\bin of the folder that has bin\bash.exe
	for dir := filepath.Dir(git); ; dir = filepath.Dir(dir) {
		p := filepath.Join(dir, "bin", "bash.exe")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		if dir == filepath.Dir(dir) {
			return "", errNoBash
		}
	}
}
