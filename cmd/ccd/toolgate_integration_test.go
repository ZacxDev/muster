//go:build tmuxit

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestTmuxServeHoldsEveryCLIsFirstTurnForItsTools: the SERVED process has the
// gate (toolgate.go), on the primary and on a lane alike: ccd asks muster about
// each CLI's start, and neither one's first turn is answered before muster has
// said that start has its tools. RED with either install removed from serve():
// that CLI's start is never asked about, and its turn is answered at once.
func TestTmuxServeHoldsEveryCLIsFirstTurnForItsTools(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]bool{}
	listed := false
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mcp/ready":
			mu.Lock()
			asked[r.URL.Query().Get("start")] = true
			ok := listed
			mu.Unlock()
			if !ok {
				time.Sleep(20 * time.Millisecond) // the long poll, short
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"listed": ok, "age_ms": 60_000})
		case "/agent/connectors":
			_, _ = io.WriteString(w, `{"connectors":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)
	r := startServe(t, "MUSTER_CONNECT_URL="+fake.URL, "MUSTER_HOOK_TOKEN=agent-own-token", "HOME="+t.TempDir())
	r.waitHealth(t, "primary start", primaryReady)

	type answer struct {
		who, got, want string
		err            error
	}
	answers := make(chan answer, 2)
	go func() {
		got, err := mustersGatewayNoT(r.gwAddr).Chat(t.Context(), contractAgent, "s", "to the primary", nil)
		answers <- answer{"the primary", got, wantReply("to the primary", ""), err}
	}()
	go func() {
		got, err := r.laneChat("sess-gate", "opus", "to the lane")
		answers <- answer{"the lane", got, wantReply("to the lane", "opus"), err}
	}()
	waitLane(t, "both CLIs' starts asked about", func() bool {
		select {
		case a := <-answers:
			t.Fatalf("%s's turn was answered (%q, %v) before its CLI had its tools; ccd log:\n%s", a.who, a.got, a.err, r.logs.String())
		default:
		}
		mu.Lock()
		defer mu.Unlock()
		return len(asked) == 2
	}, r)
	mu.Lock()
	listed = true
	mu.Unlock()
	for range 2 {
		if a := <-answers; a.err != nil || a.got != a.want {
			t.Errorf("%s, once its CLI has its tools: %q %v, want %q; ccd log:\n%s", a.who, a.got, a.err, a.want, r.logs.String())
		}
	}
}
