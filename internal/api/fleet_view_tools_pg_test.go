package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/users"
)

// fleet_view / fleet_search / fleet_focus_history (fleet_view_tools.go) over
// the real POST /mirror/mcp door and a real Postgres: one of the owner's
// mirrored sessions (focusSID on "ws") reads what the owner's OTHER sessions
// have been working on — their focus, their focus history — through the
// chief's own fleet_list and focus_search, under this door's names; another
// owner's session reads none of it.

// TestASessionReadsTheFleetsFocusAndFocusHistory: fleet_view lists the
// owner's other mirrored session (secondSID, on "ws") with its current focus;
// fleet_search finds it by a word of its focus; fleet_focus_history returns its
// past focus titles newest first, an older one included that the current
// focus no longer says; another owner's session on the same door reads the
// history as unknown; and the chief's own names (fleet_list) stay refused here.
func TestASessionReadsTheFleetsFocusAndFocusHistory(t *testing.T) {
	h := newHoldFixture(t)
	h.srv.ext.Users = users.NewPG(h.pool)
	sub := focus.MirrorSubject(secondSID)
	for _, title := range []string{"Reconcile the invoice export", "Billing export: draft pull request open"} {
		if _, err := h.focus.Upsert(h.asOwner, sub, focus.Write{Title: title, Source: focus.SourceSummarizer}); err != nil {
			t.Fatal(err)
		}
	}
	names := h.mirrorListed(t, h.ws)
	for _, n := range []string{fleetViewTool, fleetSearchTool, fleetFocusHistoryTool} {
		if !names[n] {
			t.Fatalf("%s is not listed on the mirror door: %v", n, names)
		}
	}

	text, isErr, rpc := h.tool(t, h.ws, focusSID, fleetViewTool, map[string]any{"view": "full"})
	if rpc != nil || isErr || !strings.Contains(text, `"id":"mirror:`+secondSID+`"`) ||
		!strings.Contains(text, "Billing export: draft pull request open") || !strings.Contains(text, `"untrusted"`) {
		t.Fatalf("fleet_view: %v %s", rpc, text)
	}

	text, isErr, _ = h.tool(t, h.ws, focusSID, fleetSearchTool, map[string]any{"query": "billing export"})
	if isErr || !strings.Contains(text, "mirror:"+secondSID) {
		t.Fatalf("fleet_search: %s", text)
	}

	text, isErr, _ = h.tool(t, h.ws, focusSID, fleetFocusHistoryTool, map[string]any{"subject": "mirror:" + secondSID})
	var hist struct {
		Subject string `json:"subject"`
		Entries []struct {
			Title string `json:"title"`
			At    string `json:"at"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(text), &hist); isErr || err != nil || hist.Subject != "mirror:"+secondSID || len(hist.Entries) != 2 ||
		hist.Entries[0].Title != "Billing export: draft pull request open" || hist.Entries[1].Title != "Reconcile the invoice export" ||
		hist.Entries[0].At == "" {
		t.Fatalf("fleet_focus_history: %s", text)
	}

	// Another owner's session, through its own token, reads none of it: the
	// history rows are row-level-secured to their owner. (This fixture's hub
	// shows the same windows to both owners, so the second owner's read is
	// admitted by the window and answers no entries.)
	text, _, _ = h.tool(t, h.theirWS, focusSID, fleetFocusHistoryTool, map[string]any{"subject": "mirror:" + secondSID})
	if strings.Contains(text, "Billing") || strings.Contains(text, "invoice") {
		t.Fatalf("another owner's session read the history: %s", text)
	}
	text, _, _ = h.tool(t, h.theirWS, focusSID, fleetViewTool, map[string]any{"view": "full"})
	if strings.Contains(text, "Billing") {
		t.Fatalf("another owner's session read the focus: %s", text)
	}
	// The chief's own name is not this door's.
	if names[fleetListToolName] || names[focusSearchToolName] {
		t.Errorf("the chief's fleet tools are listed on the mirror door: %v", names)
	}
}
