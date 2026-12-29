package codex

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"drawa/internal/config"
	"drawa/internal/sysx"
)

// oneOff makes one call on a private, short-lived app-server (no thread, so it costs no tokens): the model list,
// the history list, a saved thread. ponytail: a process per call (about half a second); keep one around if the
// history list is ever opened often enough for that to show.
func oneOff(method string, params, out any) error {
	return oneOffWithin(oneOffTimeout, method, params, out)
}

const oneOffTimeout = 30 * time.Second

// oneOffWithin is oneOff given up after timeout.
func oneOffWithin(timeout time.Duration, method string, params, out any) error {
	args, err := projectArgs()
	if err != nil {
		return err
	}
	cmd := exec.Command("codex", append([]string{"app-server"}, args...)...)
	cmd.Dir = config.Root
	// its own group, killed whole (what it started too), and no waiting on a pipe a leftover child still holds
	group := sysx.NewGroup(cmd)
	defer group.Release()
	cmd.WaitDelay = 2 * time.Second
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := group.Start(); err != nil {
		return err
	}
	defer func() { group.Kill(); cmd.Wait() }()
	timer := time.AfterFunc(timeout, func() { group.Kill() })
	defer timer.Stop()
	hello, _ := json.Marshal(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"clientInfo": map[string]any{"name": "drawa", "version": config.Version}}})
	req, _ := json.Marshal(map[string]any{"id": 2, "method": method, "params": params})
	fmt.Fprintf(stdin, "%s\n%s\n%s\n", hello, `{"method":"initialized"}`, req)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 1<<26) // a long thread's turns come in one line
	for sc.Scan() {
		var r struct {
			ID int `json:"id"`
			reply
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID != 2 {
			continue
		}
		if r.Error != nil {
			return errors.New(r.Error.Message)
		}
		return json.Unmarshal(r.Result, out)
	}
	return fmt.Errorf("codex %s: no answer", method)
}
