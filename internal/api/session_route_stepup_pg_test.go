package api

import (
	"encoding/json"
	"testing"

	"github.com/ZacxDev/muster/internal/plugins"
)

// THE STEP-UP GATE AND A SESSION'S ROUTE (operator decision on #1429, Q1:
// "exempt both"): on a machine the gate COVERS — "tower", with an agent muster
// started still running there (coverTower), so route_reply's rule 1 is off —
// session_route files no confirmation card, and neither does the target's
// route_reply to a session's route, whatever the owner's "answer without
// confirming" switch says (it is OFF here: the exemption is its own, not the
// switch's). A plugin message's route, from the same machine, is still
// carded, and so is the reply to one.

// coveredSessionRouteFixture is the session-route fixture (opted in) on a
// covered "tower", with the owner's switch OFF.
func coveredSessionRouteFixture(t *testing.T) (*routeFixture, string) {
	t.Helper()
	f, tok := sessionRouteFixture(t, true)
	f.coverTower(t)
	if err := f.srv.ext.NotifyPrefs.SetRouteReplyNoConfirm(f.as(f.owner), f.owner, false); err != nil {
		t.Fatal(err)
	}
	return f, tok
}

// TestASessionRouteAndItsReplyFileNoCardOnACoveredMachine: session_route from
// otherRouteSID routes at once (no card), and routeSID's route_reply to it is
// recorded and relayed at once (no card), with no switch audit row (the
// switch is off and plays no part).
func TestASessionRouteAndItsReplyFileNoCardOnACoveredMachine(t *testing.T) {
	f, tok := coveredSessionRouteFixture(t)
	res, out := f.sessionRoute(t, tok, otherRouteSID, []string{"mirror:" + routeSID}, "Which task do you work under?")
	if carded(out) || len(res.Routed) != 1 {
		t.Fatalf("session_route on a covered machine: %s, want it routed with no card", out)
	}
	id := res.Routed[0].RouteID
	text, isErr := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": id, "body": "hq:41"})
	if isErr || carded(text) {
		t.Fatalf("the reply to a session's route on a covered machine: %s, want no card", text)
	}
	if st := f.routeState(t, id).State; st != plugins.RouteRelayed {
		t.Fatalf("the session route is %s after the reply, want relayed", st)
	}
	if a := f.noConfirmAudits(t, id); len(a) != 0 {
		t.Fatalf("the switch's audit rows %v: the exemption is not the switch's", a)
	}
}

// TestAPluginMessagesRouteAndItsReplyAreStillCardedOnACoveredMachine: the
// exemption is narrow. On the same covered machine, plugin_message_route is
// carded, and so is the routed session's reply to a plugin message's route
// (made while the machine was not covered).
func TestAPluginMessagesRouteAndItsReplyAreStillCardedOnACoveredMachine(t *testing.T) {
	f, tok := sessionRouteFixture(t, true)
	first := f.deliveredMessage(t, f.owner, f.chief.ID, "stepup-session-route-1")
	out, isErr := f.mirrorTool(t, tok, otherRouteSID, pluginMessageRouteTool, map[string]any{"message_id": first.ID, "subject": "mirror:" + routeSID})
	var r struct {
		RouteID string `json:"route_id"`
	}
	if isErr || json.Unmarshal([]byte(out), &r) != nil || r.RouteID == "" {
		t.Fatalf("CONTROL: plugin_message_route on an uncovered machine: %s", out)
	}
	f.coverTower(t)
	if err := f.srv.ext.NotifyPrefs.SetRouteReplyNoConfirm(f.as(f.owner), f.owner, false); err != nil {
		t.Fatal(err)
	}
	if text, _ := f.routeReplyCall(t, tok, routeSID, map[string]any{"route_id": r.RouteID, "body": "Done."}); !carded(text) {
		t.Fatalf("the reply to a plugin message's route on a covered machine: %s, want the card", text)
	}
	second := f.deliveredMessage(t, f.owner, f.chief.ID, "stepup-session-route-2")
	if text, _ := f.mirrorTool(t, tok, otherRouteSID, pluginMessageRouteTool, map[string]any{"message_id": second.ID, "subject": "mirror:" + routeSID}); !carded(text) {
		t.Fatalf("plugin_message_route on a covered machine: %s, want the card", text)
	}
}
