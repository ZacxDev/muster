//go:build !linux

package mirrorhost

import (
	"errors"
	"net"
)

// unixPeer: only Linux hosts recognise a Codex window (they read /proc), so nothing
// is asked elsewhere.
func unixPeer(*net.UnixConn) (pid, uid int, err error) {
	return 0, 0, errors.New("this system does not say who called")
}
