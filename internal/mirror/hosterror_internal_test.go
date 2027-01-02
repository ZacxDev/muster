package mirror

import (
	"testing"
	"time"
)

// TestAHostsErrorMinuteSurvivesAReconnect: the HostErrorsPerMinute window is
// the host's, so a new connection of the same host does not reset it; another
// host has its own; the next minute starts again. (The audit's finding: the
// window was the connection's, and a reconnect reset it.)
func TestAHostsErrorMinuteSurvivesAReconnect(t *testing.T) {
	h := NewHub(nil)
	now := time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	h.now = func() time.Time { return now }
	got := map[string]int{}
	h.SetHostErrorNotify(func(_ int64, host string, _ HostErrorReport) { got[host]++ })
	m := Msg{Type: TypeHostError, HostError: &HostErrorReport{Kind: "tunnel.lost", Message: "x"}}
	first := &hostConn{key: hostKey{1, "ws"}, version: 2}
	for range HostErrorsPerMinute {
		h.hostErrorReported(first, m)
	}
	again := &hostConn{key: hostKey{1, "ws"}, version: 2} // the same host, reconnected
	h.hostErrorReported(again, m)
	h.hostErrorReported(&hostConn{key: hostKey{1, "other"}, version: 2}, m)
	if got["ws"] != HostErrorsPerMinute || got["other"] != 1 {
		t.Fatalf("reports %v; want %d from ws (the reconnect held to the same minute) and 1 from other", got, HostErrorsPerMinute)
	}
	now = now.Add(time.Minute)
	h.hostErrorReported(again, m)
	if got["ws"] != HostErrorsPerMinute+1 {
		t.Errorf("the next minute: %d", got["ws"])
	}
}
