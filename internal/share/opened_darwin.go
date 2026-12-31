package share

import (
	"bytes"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// openedPath is the path the kernel holds for an open file: where it really is, links resolved (fcntl F_GETPATH,
// macOS's /proc/self/fd).
func openedPath(f *os.File) (string, error) {
	buf := make([]byte, 1024) // MAXPATHLEN
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		return "", errno
	}
	if n := bytes.IndexByte(buf, 0); n >= 0 {
		buf = buf[:n]
	}
	return string(buf), nil
}

// changeTime is when the file's inode last changed.
func changeTime(info os.FileInfo) time.Time {
	return time.Unix(info.Sys().(*syscall.Stat_t).Ctimespec.Unix())
}
