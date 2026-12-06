package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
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
		"GET /shared",
		"GET /shared/{id}",
		"GET /shared/{id}/asks",
		"POST /auth/confirm",
		"POST /auth/confirm/passkey/options",
		"POST /auth/confirm/passkey/verify",
		"POST /mirror/confirm-send",
		"POST /mirror/terminal/send",
		"POST /mirror/view/send",
		"POST /shared/redeem",
		"POST /shared/{id}/asks/{ask}/answer",
		"POST /shared/{id}/preview-handoff",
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
		if grantRefusedRoute(r) {
			t.Errorf("guest route %s is one a grant is refused (grantRefusedRoute)", r)
		}
		if strings.HasPrefix(patternPath(r), "/mirror/") {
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
	assertCallers(t, ".", "aimThroughGrants", []string{"session_guest.go:handleSharedSession", "session_guest.go:liveGrants", "session_guest.go:mirrorGrantGate", "session_guest.go:sharedWindowKey"})
	assertCallers(t, ".", "WithShareGrant", []string{"session_guest.go:sharedGrantCtx"})
}

// TestAGrantIsRefusedTheWholeSendQueue: every /send-queue route the team table
// lets a team operator onto is one a grant is refused (grantRefusedRoute) —
// the set is read from the table, so a new queue route is covered the day it
// is added — and no other route is. A literal count pins the table's side.
func TestAGrantIsRefusedTheWholeSendQueue(t *testing.T) {
	var queue []string
	for r := range mirrorTeamRoutes {
		if strings.HasPrefix(patternPath(r), "/send-queue") {
			queue = append(queue, r)
			if !grantRefusedRoute(r) {
				t.Errorf("%s: a grant reaches it; want it refused", r)
			}
		} else if grantRefusedRoute(r) {
			t.Errorf("%s: refused to a grant, but it is no queue route", r)
		}
	}
	if len(queue) != 14 {
		t.Errorf("the team table has %d /send-queue routes; this ledger knows 14 — read the new one and update the count", len(queue))
	}
}

// TestAGuestIsNeverDrawnTheAppsNavigation: a signed-in page drawn for a GUEST
// (a session-share account) carries no side nav — so no Account link, whose
// page is a 404 to them, and none of the nav's other links, which are too
// (refuseGuestElsewhere) — while the same page for a member and an admin
// carries the nav and its Account link. The page is a notice, the one nav
// document a guest reaches today (a refused redeem, a failed list).
//
// 🔴 RED on the base branch: a guest's notice drew the whole sidebar.
func TestAGuestIsNeverDrawnTheAppsNavigation(t *testing.T) {
	s := plainAccountServer(t)
	notice := func(p authz.Principal) string {
		rec := httptest.NewRecorder()
		ctx := authz.WithPrincipal(context.Background(), p)
		s.renderNotice(rec, httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx), http.StatusNotFound, "This link no longer works", SharedLinkGone)
		return rec.Body.String()
	}
	const accountLink = `<a id="sidebar-account" href="/account"`
	for _, c := range []struct {
		what string
		p    authz.Principal
	}{
		{"a member", authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaSession}},
		{"an admin", authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaSession}},
	} {
		page := notice(c.p)
		if !strings.Contains(page, accountLink) {
			t.Errorf("CONTROL: %s's notice has no sidebar Account link (%s)", c.what, accountLink)
		}
		if roots, _ := navCount(page); roots != 1 {
			t.Errorf("CONTROL: %s's notice draws %d side navs, want 1", c.what, roots)
		}
	}
	page := notice(authz.Principal{UserID: 9, Role: authz.RoleMember, Via: authz.ViaSession, Guest: true})
	if !strings.Contains(page, SharedLinkGone) {
		t.Fatalf("the guest's page is not the notice: %.300s", page)
	}
	if strings.Contains(page, `id="sidebar-account"`) || strings.Contains(page, `href="/account"`) {
		t.Error("a guest's page links the Account page, a 404 to them")
	}
	if roots, opens := navCount(page); roots != 0 || opens != 0 {
		t.Errorf("a guest's page draws %d side nav(s) and %d hamburger(s); a guest has no navigation", roots, opens)
	}
	if !strings.Contains(page, `href="`+sharedPath+`"`) {
		t.Error("a guest's page lost its way back to their shared sessions")
	}
}
