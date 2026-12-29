//go:build !windows

package sysx

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
)

// NonBlock is the open flag that keeps a FIFO from waiting for a writer.
const NonBlock = syscall.O_NONBLOCK

type job struct{}

func NewGroup(cmd *exec.Cmd) *Group {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &Group{cmd: cmd}
}

func (g *Group) Start() error { return g.cmd.Start() }

// Kill ends the whole group at once.
func (g *Group) Kill() error { return g.signal(syscall.SIGKILL) }

// Term asks the whole group to end.
func (g *Group) Term() error { return g.signal(syscall.SIGTERM) }

func (g *Group) signal(s syscall.Signal) error {
	if g.cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-g.cmd.Process.Pid, s)
}

// Release lets go of a group whose program has exited, leaving anything it left running alone.
func (g *Group) Release() {}

// Detach gives cmd its own session: no controlling terminal to ask questions on, and the terminal's Ctrl+C or hangup
// doesn't reach it. A session is a group of its own too, so it can follow NewGroup.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// Restart replaces this process with exe, keeping its arguments. It returns only when that failed.
func Restart(exe string) error {
	return syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), os.Environ())
}

// Replace puts staged, a file beside exe, in exe's place, even while exe runs.
func Replace(staged, exe string) error { return os.Rename(staged, exe) }

// CleanReplaced removes what Replace had to leave behind.
func CleanReplaced(string) {}

func AddrInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

// Writable: whether the user may write the file itself.
func Writable(p string) bool { return syscall.Access(p, 2) == nil } // 2: W_OK

// CopyOwner gives f the owner and group in info, as far as it's allowed to: only root may give a file away.
func CopyOwner(f *os.File, info fs.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		f.Chown(int(st.Uid), int(st.Gid))
	}
}

// OpenTTY opens the terminal itself, to ask a question when stdin or stdout is redirected.
func OpenTTY() (in, out *os.File, err error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	return tty, tty, err
}

// EnableColors makes the terminal understand ANSI colors.
func EnableColors() {}

// Bash is the shell ! commands run in.
func Bash() (string, error) { return exec.LookPath("bash") }
