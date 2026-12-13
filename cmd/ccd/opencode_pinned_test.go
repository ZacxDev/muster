package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// THE PINNED OPENCODE LANE (opencode.go, headerOCPinned): the chief's primary
// chat on OpenRouter by its owner's choice is what a pinned Claude lane is —
// never stopped for another lane, not counted against the cap, one pinned lane
// at a time — and starts with the primary's opening lines.

// ocPinnedTurn runs one turn of key, pinned or not, and fails on anything but
// a 200.
func ocPinnedTurn(t *testing.T, srv *server, key string, pinned bool) {
	t.Helper()
	req := ocTurnReq(srv, key, ocTestModel, "hi")
	if pinned {
		req.Header.Set(headerOCPinned, "1")
	}
	rec := httptest.NewRecorder()
	srv.handleOpencodeResponses(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s (pinned %v): %d %s", key, pinned, rec.Code, rec.Body)
	}
}

// TestAPinnedOpencodeLaneIsNeverStoppedForAnother: at a cap of one, the pinned
// primary does not count — a side lane starts beside it — and a second side
// lane stops the first side lane, never the primary. Red before the pin: the
// header was ignored, and the first side lane stopped the primary.
func TestAPinnedOpencodeLaneIsNeverStoppedForAnother(t *testing.T) {
	srv, _, fl := ocTestServer(t, 1)
	ocPinnedTurn(t, srv, "agent:chief:webchat:primary", true)
	ocPinnedTurn(t, srv, "agent:chief:webchat:a", false)
	if fl.procs[0].stopped() {
		t.Fatal("the pinned primary's server was stopped for a side lane")
	}
	ocPinnedTurn(t, srv, "agent:chief:webchat:b", false)
	if fl.procs[0].stopped() {
		t.Fatal("the pinned primary's server was stopped for a second side lane")
	}
	if !fl.procs[1].stopped() {
		t.Fatal("control: the idle side lane was not stopped for the new one (the cap is one unpinned lane)")
	}
}

// TestOneOpencodeLaneIsPinnedAtATime: pinning a second lane (a fresh primary)
// unpins the first, which then counts against the cap and is the one stopped
// for a side lane; a turn without the header unpins its lane.
func TestOneOpencodeLaneIsPinnedAtATime(t *testing.T) {
	srv, _, fl := ocTestServer(t, 1)
	ocPinnedTurn(t, srv, "agent:chief:webchat:old", true)
	ocPinnedTurn(t, srv, "agent:chief:webchat:new", true)
	ocPinnedTurn(t, srv, "agent:chief:webchat:side", false)
	if !fl.procs[0].stopped() {
		t.Fatal("the old primary, unpinned by the new one, was not the lane stopped at the cap")
	}
	if fl.procs[1].stopped() {
		t.Fatal("the new pinned primary was stopped")
	}
	srv.lanes.mu.Lock()
	n := srv.lanes.unpinnedLocked()
	srv.lanes.mu.Unlock()
	if n != 1 {
		t.Fatalf("unpinned lanes = %d, want 1 (the side lane)", n)
	}
	// The latest turn's word: the new primary talked to without the header is
	// unpinned, and the excess that leaves over the cap is trimmed (the idle
	// side lane), so one unpinned lane runs and none is pinned.
	ocPinnedTurn(t, srv, "agent:chief:webchat:new", false)
	srv.lanes.mu.Lock()
	n = srv.lanes.unpinnedLocked()
	pinned := 0
	for _, ln := range srv.lanes.oc {
		if ln.pinned {
			pinned++
		}
	}
	srv.lanes.mu.Unlock()
	if n != 1 || pinned != 0 {
		t.Fatalf("after an unpinned turn: %d unpinned, %d pinned lanes; want 1 and 0", n, pinned)
	}
	if fl.procs[1].stopped() {
		t.Fatal("the lane the unpinned turn ran in was stopped")
	}
}

// TestThePinnedOpencodeLaneStartsAsThePrimary: the pinned lane's instructions
// open with the primary's lines and do not ask it to propose its writes; a
// side lane's still do.
func TestThePinnedOpencodeLaneStartsAsThePrimary(t *testing.T) {
	srv, _, _ := ocTestServer(t, 3)
	ocPinnedTurn(t, srv, "agent:chief:webchat:primary", true)
	ocPinnedTurn(t, srv, "agent:chief:webchat:side", false)
	read := func(key string) string {
		b, err := os.ReadFile(filepath.Join(srv.lanes.ocCfg.runDir, laneID(key), "instructions.md"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	primary, side := read("agent:chief:webchat:primary"), read("agent:chief:webchat:side")
	if !strings.Contains(primary, "in its PRIMARY chat") || strings.Contains(primary, "recon session") {
		t.Fatalf("the primary's instructions open with:\n%s", primary[:min(len(primary), 600)])
	}
	if !strings.Contains(side, "chief side sessions") || !strings.Contains(side, "recon session") {
		t.Fatalf("a side lane's instructions open with:\n%s", side[:min(len(side), 600)])
	}
}
