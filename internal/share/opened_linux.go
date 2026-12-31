package share

import (
	"os"
	"strconv"
	"syscall"
	"time"
)

// openedPath is the path the kernel holds for an open file: where it really is, links resolved.
func openedPath(f *os.File) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
}

// changeTime is when the file's inode last changed.
func changeTime(info os.FileInfo) time.Time {
	return time.Unix(info.Sys().(*syscall.Stat_t).Ctim.Unix())
}
