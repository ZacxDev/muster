package api

import (
	"slices"
	"strings"
	"testing"
)

// FLEET PROPOSALS WERE REMOVED (docs/chief.md "Fleet proposals (removed)").
// These pin the removal structurally, on the fully wired server (every
// extension set, as registration_test.go builds it): the chief is offered none
// of the removed tools, and none of the proposal cards' routes is registered.
// The fleet digest and the fleet read tools are the positive controls: they
// stay.

// removedFleetTools are the chief's fleet proposal tools.
var removedFleetTools = []string{"session_instruct", "session_wrap", "work_reassign", "fleet_actions_list", "session_answer"}

func TestTheRemovedFleetProposalToolsAreNotOffered(t *testing.T) {
	s := fullyWiredServer(t)
	var names []string
	for _, tl := range s.agentTools() {
		names = append(names, tl.def.Name)
	}
	// Positive control: the listing is the chief's full registry, fleet read
	// tools included.
	if !slices.Contains(names, "fleet_list") {
		t.Fatalf("instrument check: the fully wired registry has no fleet_list (%d tools): it is not the chief's listing", len(names))
	}
	for _, n := range removedFleetTools {
		if slices.Contains(names, n) {
			t.Errorf("the chief is offered %s, a removed fleet proposal tool", n)
		}
		if chiefOnly, notChief := s.toolAxis(n); chiefOnly || notChief {
			t.Errorf("%s still has a tool axis (chief-only %v, not-chief %v): it is still registered", n, chiefOnly, notChief)
		}
	}
}

func TestTheFleetProposalCardRoutesAreGone(t *testing.T) {
	routes := recordFrom(fullyWiredServer(t).registerAll)
	// Positive control: the digest's own routes stay.
	for _, keep := range []string{"GET /ui/chief/fleet", "GET /ui/chief/fleet/session", "POST /ui/chief/fleet/chat"} {
		if !slices.Contains(routes, keep) {
			t.Fatalf("instrument check: %q is not registered (%d routes): the recording is not the server's", keep, len(routes))
		}
	}
	for _, r := range routes {
		for _, gone := range []string{"/ui/chief/fleet/actions/", "/ui/chief/fleet/bulk", "/ui/chief/fleet/stepup"} {
			if strings.Contains(r, gone) {
				t.Errorf("route %q is registered: the fleet proposal cards' routes were removed", r)
			}
		}
	}
}
