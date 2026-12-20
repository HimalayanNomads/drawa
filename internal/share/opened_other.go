//go:build !linux && !darwin

package share

import (
	"errors"
	"os"
)

// openedPath has no way to ask the kernel here; openGuarded's second check (the same file again) still runs.
func openedPath(*os.File) (string, error) { return "", errors.ErrUnsupported }
