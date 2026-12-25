// Package sysx is what differs between Unix and Windows: running a program together with everything it starts and
// ending all of it, restarting this server, and a few file and terminal calls. Every agent, git and shell process
// goes through Group, so nothing Drawa starts is left behind on either system.
package sysx

import (
	"os/exec"
	"regexp"
	"strings"
)

// FreePort closes the server's listener and connections before Restart starts the new process, where the system has
// no exec and both exist for a moment. main sets it.
var FreePort func()

// Group is a program and everything it starts. Make it before the program starts, so a timeout set on cmd can call
// Kill at any time; start it with Start, not cmd.Start.
type Group struct {
	cmd *exec.Cmd
	job job
}

// shimRe finds the program an npm or pnpm .cmd shim runs: its last `"%dp0%\path" %*` (npm) or `"%~dp0\path" %*` (pnpm).
var shimRe = regexp.MustCompile(`"%(?:~dp0|dp0%)\\?([^"%]+)"[ \t]+%\*`)

// shimTarget is the program a .cmd shim's text runs, relative to the shim's folder, or "".
func shimTarget(text string) string {
	all := shimRe.FindAllStringSubmatch(text, -1)
	if len(all) == 0 {
		return ""
	}
	return strings.TrimLeft(all[len(all)-1][1], `\/`)
}
