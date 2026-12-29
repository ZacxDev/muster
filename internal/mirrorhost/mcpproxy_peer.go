package mirrorhost

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// WHO IS REALLY AT THE OTHER END. A Claude Code caller names its pane in a header,
// and any process of this user that can read the endpoint's secret can send that
// header: a command run by an opencode session, say, naming the Claude Code window
// beside it. muster asks the owner before another runtime's session does certain
// things and does not ask for Claude Code (internal/api's session_tap.go), so a
// pane header alone must not be enough to be taken for Claude Code.
//
// So on a tools/call the proxy asks the kernel which process holds the other end of
// the connection, and looks for it in the Claude Code process the pane header
// names, or in what that process started. Not found there: the call is still bound
// to the window, and marked unproven (mirror.MCPUnprovenHeader), and muster treats
// it as it treats a runtime that must ask.
//
// Codex names its thread in the call, which anything holding the secret can write too,
// and makes its calls from the window's own process: the same question, asked of that
// process (callNamer.callProcess). A Codex window can be the chief or an officer, and
// muster never takes an unproven call for one.
//
// 🔴 WHAT THIS DOES NOT STOP is said in docs/attention.md: a process that reads this
// host's mirror token calls muster itself, without this proxy; and one that types
// into a Claude Code window, or runs inside it, IS that session as far as anything
// here can tell. Where there is no /proc (macOS) nothing is checked.

// peerClaim is whether a call came from the process it is taken for: the Claude Code its
// pane header names, or the Codex of the window showing the thread it names.
type peerClaim int

const (
	// peerUnchecked: this host cannot tell (no proc filesystem to read).
	peerUnchecked peerClaim = iota
	// peerProven: that process, or one it started, holds the connection.
	peerProven
	// peerNotFound: neither does.
	peerNotFound
)

// peerOf says whether the process at the other end of r's connection is process
// pid or one it started. A Codex or opencode it started is not Claude Code, and
// neither is anything under one.
func (p *MCPProxy) peerOf(r *http.Request, pid int) peerClaim {
	if p.Proc == "" {
		return peerUnchecked
	}
	if pid <= 0 {
		return peerNotFound
	}
	local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if local == nil {
		return peerNotFound
	}
	inode := socketInode(p.Proc, r.RemoteAddr, local.String())
	if inode == "" {
		return peerNotFound
	}
	if holdsSocket(p.Proc, pid, inode) { // its own MCP client: the usual case
		return peerProven
	}
	procs, children, err := readProcTable(p.Proc)
	if err != nil {
		return peerNotFound
	}
	seen := map[int]bool{pid: true}
	for next := children[pid]; len(next) > 0; {
		c := next[0]
		next = next[1:]
		if seen[c] || otherAgent(procs[c]) {
			continue
		}
		seen[c] = true
		if holdsSocket(p.Proc, c, inode) {
			return peerProven
		}
		next = append(next, children[c]...)
	}
	return peerNotFound
}

// otherAgent reports whether p is another agent CLI, whatever it was started to do.
func otherAgent(p procInfo) bool {
	return openCodeShape(p) || codexNames[p.comm] || (len(p.argv) > 0 && codexNames[filepath.Base(p.argv[0])])
}

// holdsSocket reports whether process pid has the socket inode open.
func holdsSocket(proc string, pid int, inode string) bool {
	dir := filepath.Join(proc, strconv.Itoa(pid), "fd")
	fds, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	want := "socket:[" + inode + "]"
	for _, fd := range fds {
		if l, err := os.Readlink(filepath.Join(dir, fd.Name())); err == nil && l == want {
			return true
		}
	}
	return false
}

// socketInode is the inode of the socket whose own address is from and whose peer is
// to, "" when the kernel lists none: the CLIENT's end of a connection to this proxy.
func socketInode(proc, from, to string) string {
	f, err1 := netip.ParseAddrPort(from)
	t, err2 := netip.ParseAddrPort(to)
	if err1 != nil || err2 != nil {
		return ""
	}
	for _, table := range []string{"tcp", "tcp6"} {
		b, err := os.ReadFile(filepath.Join(proc, "net", table))
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode
			c := strings.Fields(l)
			if len(c) < 10 {
				continue
			}
			if a, ok := procAddr(c[1]); !ok || a != unmapped(f) {
				continue
			}
			if a, ok := procAddr(c[2]); ok && a == unmapped(t) && c[9] != "0" {
				return c[9]
			}
		}
	}
	return ""
}

func unmapped(a netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(a.Addr().Unmap().WithZone(""), a.Port())
}

// procAddr reads an address as /proc/net/tcp writes it: each 32-bit word of the
// address in this machine's byte order, then the port.
func procAddr(s string) (netip.AddrPort, bool) {
	host, port, ok := strings.Cut(s, ":")
	raw, err := hex.DecodeString(host)
	n, perr := strconv.ParseUint(port, 16, 16)
	if !ok || err != nil || perr != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(raw); i += 4 {
		binary.NativeEndian.PutUint32(raw[i:], binary.BigEndian.Uint32(raw[i:]))
	}
	a, _ := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(a.Unmap(), uint16(n)), true
}
