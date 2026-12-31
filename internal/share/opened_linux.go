package share

import (
	"os"
	"strconv"
)

// openedPath is the path the kernel holds for an open file: where it really is, links resolved.
func openedPath(f *os.File) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
}
