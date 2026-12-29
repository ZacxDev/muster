//go:build windows

package opencodehost

import (
	"errors"
	"os"
)

// 🔴 REFUSED ON WINDOWS, NOT READ WITH WEAKER CHECKS: it has no O_NOFOLLOW, and
// Go reports no file there as private. muster-mirror does not run on Windows;
// this file is only so that the CLI, which `muster doctor` is in, builds there.
var errUnsupported = errors.New("opencode's token files are not supported on Windows")

func openPrivate(string) (*os.File, error) { return nil, errUnsupported }

func isSymlinkErr(error) bool { return false }
