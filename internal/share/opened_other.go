//go:build !linux && !darwin

package share

import (
	"errors"
	"os"
	"time"
)

// openedPath has no way to ask the kernel here; openGuarded's second check (the same file again) still runs.
func openedPath(*os.File) (string, error) { return "", errors.ErrUnsupported }

// changeTime isn't known here: what a command may have planted always counts as old enough to be its own.
func changeTime(os.FileInfo) time.Time { return time.Time{} }
