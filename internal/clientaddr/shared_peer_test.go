package clientaddr

import (
	"fmt"
	"strings"
	"testing"
)

// TestASharedNonPublicPeerIsWarnedOnce: under WatchSharedPeer, the 50th
// request from one non-public peer with no other seen logs ONE warning naming
// the peer, the reason and the variables to set; the 49th does not, and more
// requests add nothing. A second peer, a public peer, a policy with no watch,
// and a policy with trusted proxies never warn.
func TestASharedNonPublicPeerIsWarnedOnce(t *testing.T) {
	const why = "the reason under test"
	watch := func(p *Policy) (*Policy, *[]string) {
		var lines []string
		return p.WithLog(func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }), &lines
	}
	shared := func(lines []string) []string {
		var out []string
		for _, l := range lines {
			if strings.Contains(l, "non-public address") {
				out = append(out, l)
			}
		}
		return out
	}

	for _, peer := range []string{"fd00::5", "127.0.0.1", "100.100.1.2", "fd00::7"} {
		p, lines := watch(mustNew(t, "", "").WatchSharedPeer(why))
		for i := 1; i <= 49; i++ {
			p.Resolve(req("["+peer+"]:4000", nil))
		}
		if got := shared(*lines); len(got) != 0 {
			t.Fatalf("%s: warned after 49 requests: %q", peer, got)
		}
		for i := 0; i < 100; i++ {
			p.Resolve(req("["+peer+"]:4000", nil))
		}
		got := shared(*lines)
		if len(got) != 1 {
			t.Fatalf("%s: %d warnings after 149 requests, want 1: %q", peer, len(got), got)
		}
		for _, want := range []string{"WARNING", "the last 50 requests all came from " + peer, why, "T and H"} {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: warning %q lacks %q", peer, got[0], want)
			}
		}
	}

	none := map[string]*Policy{
		"a second peer":   mustNew(t, "", "").WatchSharedPeer(why),
		"a public peer":   mustNew(t, "", "").WatchSharedPeer(why),
		"no watch":        mustNew(t, "", ""),
		"trusted proxies": mustNew(t, "192.0.2.0/24", "X-Real-IP").WatchSharedPeer(why),
	}
	for name, base := range none {
		p, lines := watch(base)
		for i := 0; i < 200; i++ {
			peer := "[fd00::5]:4000"
			switch {
			case name == "a public peer":
				peer = "198.51.100.7:4000"
			case name == "a second peer" && i == 3:
				peer = "[fd00::6]:4000"
			}
			p.Resolve(req(peer, nil))
		}
		if got := shared(*lines); len(got) != 0 {
			t.Errorf("%s: warned %q, want nothing", name, got)
		}
	}
}

// TestDescribeCarriesTheSharedPeerWarning: the boot line of a watched strict
// policy warns, with the reason; an unwatched one does not.
func TestDescribeCarriesTheSharedPeerWarning(t *testing.T) {
	d := mustNew(t, "", "").WatchSharedPeer("the reason under test").Describe()
	for _, want := range []string{"client address: STRICT", "WARNING — the reason under test", "declare it in T and H"} {
		if !strings.Contains(d, want) {
			t.Errorf("watched Describe = %q, want %q in it", d, want)
		}
	}
	if d := mustNew(t, "", "").Describe(); strings.Contains(d, "WARNING") {
		t.Errorf("unwatched Describe warns: %q", d)
	}
}
