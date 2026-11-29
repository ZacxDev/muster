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
		if !strings.Contains(rec.Body.String(), `id="term-confirm"`) {
			t.Errorf("%s: the refusal page has no confirm dialog", c.path)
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
