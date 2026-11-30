package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestLinkAndConfirmAreNeverARedirectFromAForm (round 1): every page carries
// `form-action 'self'`, and Chromium applies it to the redirect a form POST
// follows, so a 303 to the provider from Link or Confirm is blocked in the
// browser (measured by the auditor in headless Chromium; the Go client applies
// no CSP, which is why the earlier tests passed). Both POSTs must answer a page
// that moves the browser itself — and the start, a plain link (a GET), keeps
// its redirect.
func TestLinkAndConfirmAreNeverARedirectFromAForm(t *testing.T) {
	o := newOIDCFixture(t)
	sub := o.member("r1@example.test", 7, authz.RoleMember)
	at, rt := o.sessionOf(sub)
	for _, path := range []string{accountOIDCLinkPath, accountOIDCConfirmPath} {
		w := do(o.edge, "POST", path, url.Values{}, withCookies(at, rt))
		if w.Code >= 300 && w.Code < 400 {
			t.Fatalf("POST %s answered a %d redirect to %q: a form POST's redirect to another origin is blocked by form-action 'self'",
				path, w.Code, w.Header().Get("Location"))
		}
		if !o.continued(w) || !strings.Contains(w.Body.String(), "location.replace(") {
			t.Fatalf("POST %s: %d %s; want the page that moves the browser to the provider", path, w.Code, w.Body.String())
		}
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self'") || !strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
			t.Fatalf("POST %s: the page's CSP is %q; the fix relies on form-action staying 'self' and inline scripts running", path, csp)
		}
		// The reader is signed in: the page must not run a signed-out page's
		// snapshot purge or cache clear (round 2).
		if strings.Contains(w.Body.String(), ui.SnapPurgeHTML()) || strings.Contains(w.Body.String(), "/auth/clear-caches") {
			t.Fatalf("POST %s: the continue page purges the signed-in reader's snapshots or caches", path)
		}
		if flowCookie(t, w) == nil {
			t.Fatalf("POST %s set no flow cookie", path)
		}
	}
	if w := do(o.edge, "GET", OIDCStartPath, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("control: the GET start: %d, want its 303", w.Code)
	}
}

// TestAConfirmAsksForAnAuthenticationWithinTheWindow (rounds 1, 2): Confirm
// sends max_age=0 (a NEW authentication), so a provider that honours it asks
// for the credential again rather than reporting an old auth_time — which
// would leave the session fresh for only what is left of the window, and
// never for the 5-minute passkey gate. A sign-in and a link send none.
func TestAConfirmAsksForAnAuthenticationWithinTheWindow(t *testing.T) {
	o := newOIDCFixture(t)
	sub := o.member("r2@example.test", 7, authz.RoleMember)
	at, rt := o.sessionOf(sub)
	w := do(o.edge, "POST", accountOIDCConfirmPath, url.Values{}, withCookies(at, rt))
	u, err := url.Parse(authURL(t, w))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := u.Query().Get("max_age"), "0"; got != want || !u.Query().Has("max_age") {
		t.Fatalf("confirm max_age = %q, want %q", got, want)
	}
	s, _ := url.Parse(authURL(t, o.start(t)))
	if s.Query().Has("max_age") {
		t.Fatalf("a sign-in sent max_age=%q", s.Query().Get("max_age"))
	}
	l, _ := url.Parse(authURL(t, do(o.edge, "POST", accountOIDCLinkPath, url.Values{}, withCookies(at, rt))))
	if l.Query().Has("max_age") {
		t.Fatalf("a link sent max_age=%q", l.Query().Get("max_age"))
	}
}

// TestAPasswordSetByAResetLinkMakesARecheckACut (round 1): an account a first
// sign-in made that later sets a password through a reset link has its own way
// in, so losing the role cuts single sign-on instead of disabling it — and the
// new password still signs in.
func TestAPasswordSetByAResetLinkMakesARecheckACut(t *testing.T) {
	for _, c := range []struct {
		name  string
		reset bool
		want  string
	}{{"no reset", false, "oidc.disable"}, {"a reset link redeemed", true, "oidc.cut"}} {
		t.Run(c.name, func(t *testing.T) {
			o := newOIDCFixture(t)
			o.fake.UseRealClock()
			o.s.gt.Accounts = &memAccounts{rows: o.store}
			idn := o.linkWithGrant(t, "4001", "reset@example.test")
			u, _ := o.store.ByID(context.Background(), idn.UserID)
			if c.reset {
				w := do(o.edge, "POST", ResetPath, url.Values{"token": {o.fake.RecoveryHash(u.GotrueSub)},
					"password": {"a-new-long-password"}, "password2": {"a-new-long-password"}})
				if w.Code != http.StatusSeeOther {
					t.Fatalf("reset: %d %s", w.Code, w.Body.String())
				}
			}
			o.idp.SetRoles("4001")
			got, _ := o.ids.IdentityBySubject(context.Background(), o.idp.Issuer(), "4001")
			o.ids.setChecked(got.ID, o.fake.Now().Add(-OIDCRecheckAge-time.Minute))
			o.s.oidcRecheck(context.Background(), got)
			if a := o.lastAction("oidc."); a != c.want {
				t.Fatalf("branch = %q, want %q", a, c.want)
			}
			if o.disabled(t, idn.UserID) != (c.want == "oidc.disable") {
				t.Fatalf("disabled = %v", o.disabled(t, idn.UserID))
			}
			if c.reset {
				code := do(o.edge, "POST", "/login", url.Values{"email": {"reset@example.test"}, "password": {"a-new-long-password"}}).Code
				if code != http.StatusSeeOther {
					t.Fatalf("the reset password does not sign in after the cut: %d", code)
				}
			}
		})
	}
}
