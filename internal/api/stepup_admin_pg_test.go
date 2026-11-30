package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/stepup"
)

// TestTheAdminLinksNeedAFreshSignIn: an invite and a reset link each let
// someone into the server after the session that made them is gone, so both
// are step-up gated (adminInviteGate, adminResetLinkGate) — for EVERY admin,
// whether or not either account has had a strong factor (adminProof asks for
// more only when one has). The admin's session signed in a minute past the
// window is refused 403 with the gate's sentence, and no invite is made; the
// same admin signed in now makes one (control).
func TestTheAdminLinksNeedAFreshSignIn(t *testing.T) {
	w := newInviteWorld(t)
	sub := w.adminSub(t)
	_, rt, sid := w.fake.Mint(sub)
	w.fake.SetSessionAMR(sid, gotrue.AMR{{Method: "password", Timestamp: time.Now().Add(-stepup.Window() - time.Minute).Unix()}})
	sess, err := w.fake.Client().Refresh(context.Background(), "203.0.113.8", rt)
	if err != nil {
		t.Fatal(err)
	}
	stale := withCookies(sess.AccessToken, sess.RefreshToken)
	invites := func() int {
		var n int
		if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM invites`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := invites()
	for _, c := range []struct{ path string }{{"/admin/invites"}, {"/admin/users/1/reset-link"}} {
		rec := do(w.edge, http.MethodPost, c.path, url.Values{"email": {"new@invite.test"}, "expires_hours": {"72"}}, stale)
		if rec.Code != http.StatusForbidden || rec.Header().Get("X-Muster-Step-Up") == "" || !says(rec.Body.String(), AdminStepUp) {
			t.Errorf("%s on a stale sign-in: %d (X-Muster-Step-Up %q) %s", c.path, rec.Code, rec.Header().Get("X-Muster-Step-Up"), truncate(rec.Body.String(), 300))
		}
		if n := strings.Count(rec.Body.String(), `id="term-confirm"`); n != 1 {
			t.Errorf("%s: the refusal page draws %d confirm dialogs; want exactly 1", c.path, n)
		}
	}
	if invites() != before {
		t.Fatal("a stale admin session made an invite")
	}
	w.createInvite("fresh@invite.test") // control: fails the test itself unless a link is made
}

// adminSub is user 1's GoTrue subject in w.
func (w *invWorld) adminSub(t *testing.T) string {
	t.Helper()
	var sub string
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT gotrue_sub::text FROM users WHERE id = 1`).Scan(&sub); err != nil {
		t.Fatal(err)
	}
	return sub
}

// TestTheAdminPagesDrawTheConfirmDialogsTheyNeed: each admin page draws as many
// "Confirm it's you" dialogs as it has gated forms to confirm in place — one on
// Users (Reset link) and Invites (New invite), none on Teams — and so do the
// 403 pages the two gates answer a stale POST with. /admin/apps is
// TestAdminAppsDrawsOneConfirmDialog's. A dialog in the shared admin shell as
// well as in a page is two id="term-confirm" on one page.
func TestTheAdminPagesDrawTheConfirmDialogsTheyNeed(t *testing.T) {
	w := newInviteWorld(t)
	_, rt, sid := w.fake.Mint(w.adminSub(t))
	w.fake.SetSessionAMR(sid, gotrue.AMR{{Method: "password", Timestamp: time.Now().Add(-time.Minute).Unix()}})
	sess, err := w.fake.Client().Refresh(context.Background(), "203.0.113.8", rt)
	if err != nil {
		t.Fatal(err)
	}
	fresh := withCookies(sess.AccessToken, sess.RefreshToken)
	for path, n := range map[string]int{"/admin/users": 1, "/admin/invites": 1, "/admin/teams": 0} {
		rec := do(w.edge, http.MethodGet, path, nil, fresh)
		if got := strings.Count(rec.Body.String(), `id="term-confirm"`); rec.Code != http.StatusOK || got != n {
			t.Errorf("an admin's GET %s: %d, %d confirm dialogs; want 200 and %d", path, rec.Code, got, n)
		}
	}
}
