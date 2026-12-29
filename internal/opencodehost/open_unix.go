//go:build !windows

package opencodehost

import (
	"errors"
	"os"
	"syscall"
)

// openPrivate opens path to read, refusing a symlink (isSymlinkErr) and never
// blocking on a pipe. The caller checks the opened file.
func openPrivate(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func isSymlinkErr(err error) bool { return errors.Is(err, syscall.ELOOP) }
