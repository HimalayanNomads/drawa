package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"drawa/internal/config"
	"drawa/internal/live"
)

// shellDir is where a card's ! command runs: the folder its agent works in. A shared card's is on the host's machine.
func shellDir(body map[string]any) (string, error) {
	cid := str(body["cid"])
	if truthy(body["shared"]) || (live.ShareCard != nil && live.ShareCard(cid)) {
		return "", errors.New("this card works on the host's project, and a ! command would run in yours: ask the agent to run it there")
	}
	if live.CardDir != nil {
		if dir := live.CardDir(cid); dir != "" {
			return dir, nil
		}
	}
	if truthy(body["offline"]) {
		return "", errors.New("the offline copy this card works in isn't on this machine")
	}
	return config.Root, nil
}

// runShell is shell mode (! in the message box): run the command in dir, streaming its output.
// The last chunk is NUL + {"exit": code}. Stop = the page closing the request: the command is killed at once.
func runShell(w http.ResponseWriter, r *http.Request, cmd, dir string) {
	if strings.TrimSpace(cmd) == "" {
		http.Error(w, "", 400)
		return
	}
	c := exec.Command("bash", "-c", cmd)
	c.Dir = dir
	c.Env = append(append([]string{}, os.Environ()...), "NO_COLOR=1", "TERM=dumb")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // its own process group
	stdout, err := c.StdoutPipe()
	if err != nil {
		http.Error(w, "", 500)
		return
	}
	c.Stderr = c.Stdout // merged, like Python's stderr=STDOUT
	if err := c.Start(); err != nil {
		http.Error(w, "", 500)
		return
	}
	defer c.Wait() // reaped on every path (a second Wait after the one below is a no-op error)
	// the page sends nothing after its request: the connection closing means Stop -> kill the whole group
	// (pipelines and whatever the command started), and close our end so a process that left the group and
	// still holds the pipe can't keep the read below blocked
	stop := func() {
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		stdout.Close()
	}
	stopWatch := context.AfterFunc(r.Context(), stop)
	defer stopWatch()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 65536)
	for {
		n, rerr := stdout.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				stop()
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			break
		}
	}
	c.Wait()
	code := -1
	if c.ProcessState != nil {
		code = c.ProcessState.ExitCode()
	}
	tail, _ := json.Marshal(map[string]any{"exit": code})
	w.Write(append([]byte{0}, tail...))
}
