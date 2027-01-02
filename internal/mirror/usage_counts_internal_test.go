package mirror

import (
	"io"
	"log"
	"testing"
	"time"
)

// TestUsageCountsCountsConnectedHostsAndAgentWindows: every owner's connected
// hosts, and on them the windows running Claude Code, opencode or Codex; a
// shell window, one whose command alone says codex, and a disconnected host
// are not counted.
func TestUsageCountsCountsConnectedHostsAndAgentWindows(t *testing.T) {
	h := NewHub(log.New(io.Discard, "", 0))
	if hosts, agents := h.UsageCounts(); hosts != 0 || agents != 0 {
		t.Fatalf("empty hub: %d hosts, %d agents", hosts, agents)
	}
	h.mu.Lock()
	h.hosts[hostKey{1, "alpha"}] = &hostConn{windows: []Window{
		{Session: "a", ID: "@1", Claude: true},
		{Session: "a", ID: "@2", Command: "zsh"},
		{Session: "b", ID: "@3", Command: "opencode"},
		{Session: "b", ID: "@4", Command: "zsh", Runtime: "codex"},
		{Session: "b", ID: "@5", Command: "codex"},
	}}
	h.hosts[hostKey{2, "beta"}] = &hostConn{windows: []Window{{Session: "c", ID: "@1", Claude: true}}}
	h.hosts[hostKey{2, "gamma"}] = &hostConn{}
	h.offline[hostKey{3, "delta"}] = offlineHost{since: time.Now(), windows: []Window{{Session: "d", ID: "@1", Claude: true}}}
	h.mu.Unlock()
	if hosts, agents := h.UsageCounts(); hosts != 3 || agents != 4 {
		t.Fatalf("UsageCounts = %d hosts, %d agents; want 3 and 4", hosts, agents)
	}
}
