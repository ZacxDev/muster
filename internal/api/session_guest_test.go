package api

import (
	"sort"
	"strings"
	"testing"
)

// TestAGuestReachesOnlyItsRoutes is the GUEST principal's route LEDGER: the
// routes a guest account is served are exactly these (guestRoutes; every other
// route is 404 to a guest, refuseGuestElsewhere). It fails when the set grows
// OR shrinks. The pinned list is literal, so a change is a reviewed decision.
// Each must be a registered route; each mirror route among them must be one
// the team route table lets another owner's reader onto (not refused), since
// the grant arm (mirrorGrantGate) decides it by that table's rule.
func TestAGuestReachesOnlyItsRoutes(t *testing.T) {
	want := []string{
		"GET /mirror/terminal/ws",
		"GET /mirror/view/subagent",
		"GET /mirror/view/ws",
		"GET /send-queue",
		"GET /shared",
		"GET /shared/{id}",
		"GET /shared/{id}/asks",
		"POST /auth/confirm",
		"POST /auth/confirm/passkey/options",
		"POST /auth/confirm/passkey/verify",
		"POST /mirror/confirm-send",
		"POST /mirror/terminal/send",
		"POST /mirror/view/send",
		"POST /send-queue",
		"POST /send-queue/confirm",
		"POST /shared/redeem",
		"POST /shared/{id}/asks/{ask}/answer",
	}
	var got []string
	for r := range guestRoutes {
		got = append(got, r)
	}
	sort.Strings(got)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("guestRoutes is\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	golden := map[string]bool{}
	for _, r := range readGolden(t) {
		golden[r] = true
	}
	for _, r := range want {
		if !golden[r] {
			t.Errorf("guest route %s is not a registered route", r)
		}
		if strings.HasPrefix(patternPath(r), "/mirror/") || strings.HasPrefix(patternPath(r), "/send-queue") {
			rule, ok := mirrorTeamRoutes[r]
			if !ok || rule == mirrorTeamRefused || rule == mirrorTeamHostDoor {
				t.Errorf("guest route %s: the team route table gives it %v (in it: %v); want a reading or typing rule", r, rule, ok)
			}
		}
	}
}

// TestOnlyTheMirrorGrantGateAimsThroughAGrant: mirror.ForGrant — aiming a
// request at another owner's windows through a person's session grants — is
// called from ONE function (aimThroughGrants), which is called from the
// mirror route gate's grant arm and the shared session's own page, each of
// which read the grants as the person's own and live.
func TestOnlyTheMirrorGrantGateAimsThroughAGrant(t *testing.T) {
	assertCallers(t, ".", "ForGrant", []string{"session_guest.go:aimThroughGrants"})
	assertCallers(t, ".", "aimThroughGrants", []string{"session_guest.go:handleSharedSession", "session_guest.go:mirrorGrantGate"})
}
