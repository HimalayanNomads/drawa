package sysx

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func alive(pid int) bool {
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	ev, _ := syscall.WaitForSingleObject(h, 0)
	return ev == syscall.WAIT_TIMEOUT
}

// An npm shim's program gets its arguments as they are, whatever cmd.exe would make of them.
func TestShimArguments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a & b")
	os.MkdirAll(filepath.Join(dir, "node_modules"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules", "cli.js"), []byte("console.log(JSON.stringify(process.argv.slice(2)))"), 0o644)
	os.WriteFile(filepath.Join(dir, "agent.cmd"), []byte("@\"node\"  \"%~dp0\\node_modules\\cli.js\" %*\r\n"), 0o644)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd := exec.Command("agent", `projects={"C:\\x"={a="b"}}`, "%PATH% & echo hi", "two\nlines")
	var out strings.Builder
	cmd.Stdout = &out
	g := NewGroup(cmd)
	defer g.Release()
	if err := g.Start(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	if want := `["projects={\"C:\\\\x\"={a=\"b\"}}","%PATH% & echo hi","two\nlines"]`; strings.TrimSpace(out.String()) != want {
		t.Fatalf("got  %s\nwant %s", out.String(), want)
	}
	os.WriteFile(filepath.Join(dir, "odd.cmd"), []byte("@echo %*\r\n"), 0o644)
	if err := NewGroup(exec.Command("odd")).Start(); err == nil {
		t.Fatal("started a batch file it can't read")
	}
}

// The program running now can be replaced, and what was left behind goes once it ends.
func TestReplaceRunning(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "run.exe")
	self, _ := os.ReadFile(os.Args[0])
	os.WriteFile(exe, self, 0o755)
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "SYSX_TEST=child")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(exe+".new", []byte("new"), 0o755)
	if err := Replace(exe+".new", exe); err != nil {
		t.Fatal(err)
	}
	olds := func() []string { l, _ := filepath.Glob(exe + ".*" + replacedExt); return l }
	if b, _ := os.ReadFile(exe); !slices.Equal(b, []byte("new")) || len(olds()) != 1 {
		t.Fatalf("got %d bytes, left behind %v", len(b), olds())
	}
	cmd.Process.Kill()
	cmd.Wait()
	if CleanReplaced(exe); len(olds()) != 0 {
		t.Fatalf("not cleaned: %v", olds())
	}
}

func TestBashIsNotWSL(t *testing.T) {
	b, err := Bash()
	if err != nil {
		t.Skip(err)
	}
	out, err := exec.Command(b, "-c", "uname -o").Output()
	if err != nil || strings.TrimSpace(string(out)) != "Msys" {
		t.Fatalf("%s: %q %v", b, out, err)
	}
}
