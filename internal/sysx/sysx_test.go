package sysx

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary is also the programs the tests run, so they are the same on every system.
func TestMain(m *testing.M) {
	switch os.Getenv("SYSX_TEST") {
	case "parent": // starts a child of its own, says its pid, then both wait
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "SYSX_TEST=child")
		if err := c.Start(); err != nil {
			panic(err)
		}
		os.Stdout.WriteString(strconv.Itoa(c.Process.Pid) + "\n")
		if os.Getenv("SYSX_LEAVE") == "" {
			time.Sleep(time.Minute)
		}
		return
	case "child":
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func startParent(t *testing.T, env ...string) (g *Group, cmd *exec.Cmd, child int) {
	t.Helper()
	cmd = exec.Command(os.Args[0])
	cmd.Env = append(append(os.Environ(), "SYSX_TEST=parent"), env...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	g = NewGroup(cmd)
	if err := g.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if child, _ = strconv.Atoi(strings.TrimSpace(line)); child == 0 {
		t.Fatalf("no child pid: %q %v", line, err)
	}
	if !alive(child) {
		t.Fatal("the child isn't running")
	}
	return g, cmd, child
}

// Stopping a program takes what it started with it.
func TestKillTakesTheChildren(t *testing.T) {
	g, cmd, child := startParent(t)
	defer g.Release()
	if err := g.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	for end := time.Now().Add(10 * time.Second); alive(child); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the child outlived its group")
		}
	}
}

// A program that ends by itself may leave something running (git's own upkeep, a dev server started with &).
func TestReleaseLeavesTheRest(t *testing.T) {
	g, cmd, child := startParent(t, "SYSX_LEAVE=1")
	cmd.Wait()
	g.Release()
	time.Sleep(200 * time.Millisecond)
	if !alive(child) {
		t.Error("the leftover child was ended")
	}
	if p, err := os.FindProcess(child); err == nil {
		p.Kill()
	}
}

func TestReplace(t *testing.T) {
	exe, staged := filepath.Join(t.TempDir(), "drawa.exe"), ""
	staged = exe + ".new"
	for _, text := range []string{"one", "two"} { // onto nothing, then over a file
		os.WriteFile(staged, []byte(text), 0o755)
		if err := Replace(staged, exe); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(exe); string(b) != text {
			t.Fatalf("got %q, want %q", b, text)
		}
	}
	if err := Replace(staged, exe); err == nil {
		t.Fatal("replaced with a file that isn't there")
	}
	if b, _ := os.ReadFile(exe); string(b) != "two" {
		t.Fatalf("a failed replace lost the old file: %q", b)
	}
}

func TestShimTarget(t *testing.T) {
	for text, want := range map[string]string{
		"endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & \"%_prog%\"  \"%dp0%\\node_modules\\@openai\\codex\\bin\\codex.js\" %*\r\n":             `node_modules\@openai\codex\bin\codex.js`,
		"\"%dp0%\\node_modules\\@anthropic-ai\\claude-code\\bin\\claude.exe\"   %*\r\n":                                                                   `node_modules\@anthropic-ai\claude-code\bin\claude.exe`,
		"@IF EXIST \"%~dp0\\node.exe\" (\r\n  \"%~dp0\\node.exe\"  \"%~dp0\\global\\cli.js\" %*\r\n) ELSE (\r\n  node  \"%~dp0\\global\\cli.js\" %*\r\n)": `global\cli.js`,
		"@echo off\r\nsomething else %*\r\n": "",
	} {
		if got := shimTarget(text); got != want {
			t.Errorf("shimTarget(%q) = %q, want %q", text, got, want)
		}
	}
}
