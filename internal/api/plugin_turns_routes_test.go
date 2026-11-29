package api

import (
	"net/http"
	"strings"
	"testing"
)

// TestTheTurnRoutesExistBehindTheTurnsCapability: the turn seam is served,
// and behind its capability — a live messages token is past the door on both
// routes and refused there with 403 naming `turns`, not 404 (no such route)
// nor 401. Written with only the plugin door's long-standing fixtures, so it
// also runs at a tree WITHOUT the seam: there both routes answer 404 (the
// base case, red).
func TestTheTurnRoutesExistBehindTheTurnsCapability(t *testing.T) {
	_, h, _ := newPluginsDoorServer(t, &countingPlugins{})
	for _, rt := range []struct{ method, path, body string }{
		{"GET", "/plugin/v1/agents", ""},
		{"POST", "/plugin/v1/agents/5/turns", `{"text":"hello","keys":["k"]}`},
	} {
		rec := pServe(h, rt.method, rt.path, rt.body, pBearer(pgnTok))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `\"turns\" capability`) {
			t.Errorf("%s %s with a messages token: %d %q; want 403 naming the turns capability", rt.method, rt.path, rec.Code, rec.Body.String())
		}
	}
}
