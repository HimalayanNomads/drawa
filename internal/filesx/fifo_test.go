//go:build !windows

package filesx

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestGetRefusesFIFO(t *testing.T) {
	root := useRoot(t)
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Skip("no FIFOs here:", err)
	}
	done := make(chan error, 1)
	go func() { _, err := Get("pipe"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Get read a FIFO")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Get hung on a FIFO")
	}
}
