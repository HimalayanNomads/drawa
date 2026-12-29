//go:build !windows

package sysx

import (
	"os/exec"
	"strconv"
	"strings"
)

// alive: ps, not kill(pid, 0), which also finds a dead child nobody has reaped yet.
func alive(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && !strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}
