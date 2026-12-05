package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"html"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// The gotrue-mode halves of the login tier, the admin claim, and the account
// page. login.go dispatches here when AuthConfig.Mode is gotrue; password mode
// never reaches this file except for the claim, which works in both modes so
// the admin can be bound BEFORE the mode is flipped (accounts plan §8 step 3).

// Sign-in throttles for gotrue mode (the mechanics: signinLimiter).
//
// 🔴 THE KEY IS (ACCOUNT, ADDRESS), WITH A CEILING PER ACCOUNT, AND THERE IS NO
// GLOBAL CEILING. The client address (clientIP) is the TCP peer unless that
// peer is a trusted proxy, so it is no longer client-typed — but one proxy can
// front every client — so an address-only limit can be walked or shared, and
// a process-wide ceiling (an earlier draft had one) is a lever any anonymous
// caller pulls to lock EVERY user out. An account-only backoff (the design
// before this one) was the same lever aimed at one person: anyone who knew an
// email could keep its owner out of password sign-in indefinitely by failing
// on purpose. So failures are counted per (account, client address): after
// accountFreeFailures, each further failure from that address doubles ITS wait,
// from accountBackoffBase up to accountBackoffMax, and the owner at their own
// address is untouched. Failures spread over many addresses are bounded by the
// per-account ceiling (accountCeilingFailures per accountCeilingWindow),
// which a browser holding the account's device cookie passes. The per-address
// count (loginFailureLimit per loginFailureWindow) counts FAILURES only and
// never refuses before the credential is judged: past it, a wrong guess is
// answered 429, a correct one is admitted (a shared address must not be a
// lockout lever). GoTrue applies its own limits too.
//
// ⚠ WHAT IS LEFT: an attacker with three addresses (IPv6: /64s) at full speed
// reaches the ceiling in a first hour, and five keep it there for as long as
// they run. While they do, the owner signing in from a NEW browser (no device
// cookie for the account) at an address that has not signed in to the account
// in the last 30 days is refused. A browser that signed in before — even one
// signed out since (signinDeviceCookieName) — and an address that signed in
// recently pass it. That is the accepted trade against unbounded distributed
// guessing.
const (
	accountFreeFailures = 3
	accountBackoffBase  = 2 * time.Second
	accountBackoffMax   = 5 * time.Minute
	loginFailureLimit   = 10
	loginFailureWindow  = 10 * time.Minute
)

// normaliseAccount is the key an unknown email is throttled under.
func normaliseAccount(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// signinAccountFor resolves email for the limiter: a muster user (by id, in
// the known table) or an unknown email. The lookup runs as System inside the
// store (users.sys); a database error is returned, never guessed.
func (g *gotrueState) signinAccountFor(ctx context.Context, email string) (signinAccount, error) {
	key := normaliseAccount(email)
	if key == "" {
		return signinAccount{}, nil
	}
	uid, ok, err := g.Users.IDByEmail(ctx, key)
	if err != nil {
		return signinAccount{}, err
	}
	if ok {
		return signinAccount{known: true, uid: uid}, nil
	}
	return signinAccount{email: key}, nil
}

// signinDeviceCookieName is gotrue mode's THROTTLE-ONLY device cookie: set on
// every credential sign-in beside muster_device (setGoTrueKnownDevice), and
// read by nothing but the sign-in limiter (withSigninDevice).
//
// 🔴 IT SURVIVES SIGN-OUT, AND THAT IS WHY IT EXISTS. muster_device also
// vouches for approving an app sign-in, so a sign-out clears it
// (clearGoTrueKnownDevice), and a person who signed out would then sign back
// in as a stranger, held to the account's ceiling like any attacker. This
// one vouches for nothing but "this browser signed in to this account
// before": it admits nothing, a wrong password from it still counts (in its
// own pair), and it only lets its browser past the account's ceiling. Password
// mode's device cookie already survives sign-out for the same reason.
// (TestTheOwnersBrowserPassesTheCeilingAfterSigningOut.)
//
// It is signed under the account: a key from MUSTER_GOTRUE_JWT_SECRET, the
// user id and the user's session cutoff (users.sessions_not_before, which a
// disable and a password reset move), so another account's cookie, a forged
// one, or one from before a reset vouches for nothing.
const signinDeviceCookieName = "muster_signin_device"

func (s *Server) signinDeviceSecret(u users.User) []byte {
	cut := "-"
	if u.SessionsNotBefore != nil {
		cut = strconv.FormatInt(u.SessionsNotBefore.UnixMicro(), 10)
	}
	sum := sha256.Sum256([]byte("muster-signin-device-v1\x00" + string(s.gt.Client.Secret) + "\x00" +
		strconv.FormatInt(u.ID, 10) + "\x00" + cut))
	return sum[:]
}

// setSigninDeviceCookie marks the browser that just signed in as u.
func (s *Server) setSigninDeviceCookie(w http.ResponseWriter, u users.User) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.auth.cookieName(signinDeviceCookieName),
		Value:    auth.SignSession(s.signinDeviceSecret(u), time.Now(), knownDeviceTTL),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   true,
		MaxAge:   int(knownDeviceTTL / time.Second),
	})
}

// withSigninDevice is acct with the key of the device cookie r carries for
// acct's user: the throttle-only muster_signin_device, or else a muster_device
// (knownDeviceFor) issued before it existed. Such a browser is its own
// (account, device) pair and passes the account's ceiling: an attacker spread
// over many addresses cannot make the owner's own browser wait
// (signinLimiter). The cookie admits nothing on its own; the password is
// still judged and a wrong one counts.
func (s *Server) withSigninDevice(r *http.Request, acct signinAccount) signinAccount {
	if !acct.known {
		return acct
	}
	if ck, err := r.Cookie(s.auth.cookieName(signinDeviceCookieName)); err == nil && ck.Value != "" {
		if u, err := s.gt.Users.ByID(r.Context(), acct.uid); err == nil && !u.Disabled() {
			if _, err := auth.VerifySession(s.signinDeviceSecret(u), ck.Value, time.Now()); err == nil {
				acct.device = signinDeviceKey(ck.Value)
				return acct
			}
		}
	}
	if !s.knownDeviceFor(r, acct.uid) {
		return acct
	}
	ck, err := r.Cookie(s.auth.cookieName(knownDeviceCookieName))
	if err != nil || ck.Value == "" {
		return acct
	}
	acct.device = signinDeviceKey(ck.Value)
	return acct
}

// ClaimPath is the admin claim page. The token is NOT in the path: it rides
// in the URL FRAGMENT (`/auth/claim#<token>`), which a browser never sends to
// a server, and the page's form posts it as a field.
//
// 🔴 A PATH TOKEN WAS WRITTEN TO THE ACCESS LOG. accessLog records
// r.URL.Path for every request, so `GET /auth/claim/<token>` put a live,
// single-use admin credential into muster's logs (and any proxy's). A fragment
// reaches neither (TestTheClaimTokenNeverReachesTheLog).
const ClaimPath = "/auth/claim"

// ClaimTTL is how long a claim link stays redeemable.
const ClaimTTL = 24 * time.Hour

// accountPath is the signed-in account page (sign out, sign out everywhere).
const accountPath = "/account"

// SignOutEverywhereTokenNote sits beside "Sign out everywhere": that button
// ends GoTrue sessions only, and a person must not believe it ended their API
// tokens (accounts PR 6).
const SignOutEverywhereTokenNote = "Paired phones are signed out too. Access keys are not affected — revoke them under Access keys below."

// ResetDoneNote is what /account?reset=1 — where a successful password reset
// lands — says: the reset revoked every personal API token (users.ResetCredentials).
// ⚠ DISPLAY-ONLY: the query flag is not a fact the server checks, so a
// hand-typed /account?reset=1 shows it too. It reaches nothing else.
const ResetDoneNote = "Your password was reset. Your access keys were revoked; create new ones under Access keys below."

// accountResetDonePath is where a successful reset redirects, before
// resetDonePath adds what happened to the passkeys.
const accountResetDonePath = "/account?reset=1"

// resetPasskeysParam carries what the reset did to the passkeys on the
// redirect: "kept" (the person has at least one, and kept it), "none" (they
// had none), "unknown" (kept, but GoTrue could not say how many), or how many
// it removed. ⚠ DISPLAY-ONLY, like reset=1 — with one exception that does not
// trust it either: after a removal the page signals the passkeys GoTrue
// still lists (handleAccountPage), never a set read off the query.
const resetPasskeysParam = "passkeys"

// ResetPasskeysKeptNote follows ResetDoneNote after a reset that kept them —
// only when the person has at least one: said to someone with none, it told
// them of passkeys they never had.
const ResetPasskeysKeptNote = "Your passkeys were kept and still sign you in. Remove any you no longer trust under Passkeys."

// ResetPasskeysUnknownNote follows ResetDoneNote after a reset that kept the
// passkeys when GoTrue could not count them: true whether there are any or not.
const ResetPasskeysUnknownNote = "Any passkeys you have were kept. You can review them under Passkeys."

// resetDonePath is where a reset that set the password redirects: removed
// says whether the person ticked "Also remove all my passkeys"; n is how many
// went, or — unticked — how many the person has (negative: GoTrue could not
// say).
func resetDonePath(removed bool, n int) string {
	v := strconv.Itoa(n)
	if !removed {
		switch {
		case n < 0:
			v = "unknown"
		case n == 0:
			v = "none"
		default:
			v = "kept"
		}
	}
	return accountResetDonePath + "&" + resetPasskeysParam + "=" + v
}

// resetPasskeysNote is the sentence /account?reset=1 adds for the passkeys
// value v, or "" for "none" and for a value resetDonePath never writes.
func resetPasskeysNote(v string) string {
	switch v {
	case "kept":
		return ResetPasskeysKeptNote
	case "unknown":
		return ResetPasskeysUnknownNote
	}
	n, err := strconv.Atoi(v)
	switch {
	case err != nil || n < 0 || strconv.Itoa(n) != v:
		return ""
	case n == 0:
		return "You had no passkeys to remove."
	case n == 1:
		return "Your passkey was removed."
	default:
		return "All " + v + " of your passkeys were removed."
	}
}

// registerAccountRoutes wires the claim and account routes. Literal patterns,
// for the reason registerLoginRoutes gives.
func (s *Server) registerAccountRoutes(mux Mux) {
	mux.HandleFunc("GET /auth/claim", s.handleClaimPage)
	mux.HandleFunc("POST /auth/claim", s.handleClaimSubmit)
	mux.HandleFunc("GET /account", s.requireSession(s.handleAccountPage))
	s.registerPasskeyRoutes(mux)
}

// renderNotice writes a one-message standalone page.
//
// 🔴 WHO IS READING DECIDES WHETHER IT HAS THE SIDE NAV, AND THE REQUEST SAYS.
// A notice shown to someone with a browser session — "Admins only", "Could not
// load users", a passkeys failure — is a page inside the app, and draws the
// nav (writeNavDocument). One shown to someone signed out — a bad or expired
// link, a sign-in that is not configured, "Sign out everywhere did not finish"
// (its session is already revoked and its cookies cleared when it is drawn) —
// stays bare (writeAuthDocument): every nav link there would answer with the
// sign-in form. The test is the principal requireSession attached, so a
// caller cannot pick the wrong one: TestANoticeHasTheNavOnlyForASignedInReader.
//
// extra (at most one) adds to the sentence. Its Sheet, when given, is an ⓘ
// beside it: where the exact detail (a setting, a variable) goes, never in the
// sentence itself. Its Action, when given, is the notice's one way on, a link
// under it; a signed-in reader's notice with none gets "Back to account" (a
// guest's, "Back to your shared sessions").
//
// 🔴 renderNotice stays the ONE function that writes a notice: the document
// ledger (TestEveryAPIDocumentIsNavOrNamedBare) names it, so a variant that
// writes on its own would be a second, unledgered writer.
func (s *Server) renderNotice(w http.ResponseWriter, r *http.Request, code int, heading, body string, extra ...noticeExtra) {
	var sheet ui.InfoSheet
	var act noticeAction
	if len(extra) > 0 {
		sheet, act = extra[0].Sheet, extra[0].Action
	}
	p, ok := authz.From(r.Context())
	inApp := ok && p.Via == authz.ViaSession
	// 🔴 NO DEAD END INSIDE THE APP: a notice drawn for a signed-in reader that
	// names no way on of its own gets one — back to Account (noticeBackToAccount)
	// — so every refusal, failure and "not available" page says where to go
	// next. A GUEST (a session-share account) has no Account — /account is a
	// 404 to them (refuseGuestElsewhere) — so theirs goes back to their shared
	// sessions (noticeBackToShared). A signed-out reader's notice is left as
	// its caller wrote it: every link inside the app answers them with the
	// sign-in form.
	if inApp && act.Href == "" {
		act = noticeBackToAccount
		if p.Guest {
			act = noticeBackToShared
		}
	}
	line := `<p class="text-sm text-fg2">` + html.EscapeString(body) + `</p>`
	if sheet.ID != "" {
		line = `<div class="flex items-center gap-1">` + line + ui.InfoSheetHTML(sheet) + `</div>`
	}
	if act.Href != "" {
		line += `
<p class="text-sm"><a id="` + html.EscapeString(act.ID) + `" class="inline-flex min-h-[44px] items-center font-semibold text-accent underline" href="` +
			html.EscapeString(act.Href) + `">` + html.EscapeString(act.Text) + `</a></p>`
	}
	inner := `<section class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">` + html.EscapeString(heading) + `</h1>
` + line + `
</section>`
	if inApp {
		s.writeNavDocument(w, r, code, heading, "", false, inner)
		return
	}
	writeAuthDocument(w, code, s.uiBrand(r.Context()), heading, inner)
}

// noticeExtra is what a notice may carry beside its sentence (renderNotice).
type noticeExtra struct {
	Sheet  ui.InfoSheet
	Action noticeAction
}

// noticeBackToAccount is a signed-in reader's notice's way on when its caller
// names none (renderNotice).
var noticeBackToAccount = noticeAction{ID: NoticeBackToAccountID, Href: accountPath, Text: "Back to account"}

// NoticeBackToAccountID is that link's id.
const NoticeBackToAccountID = "notice-back-account"

// noticeBackToShared is a GUEST's notice's way on when its caller names none:
// their shared sessions, the one page of theirs (guestRoutes).
var noticeBackToShared = noticeAction{ID: NoticeBackToSharedID, Href: sharedPath, Text: "Back to your shared sessions"}

// NoticeBackToSharedID is that link's id.
const NoticeBackToSharedID = "notice-back-shared"

// noticeAction is a notice's one way on: a plain same-origin link (no script,
// so the pages' CSP has nothing to allow). The zero value draws none.
type noticeAction struct {
	ID, Href, Text string
}

// --- sign-in ------------------------------------------------------------------

func (s *Server) handleGoTrueLoginPage(w http.ResponseWriter, r *http.Request) {
	if !viaBrowserListener(r) {
		s.refuseOffBrowserListener(w, r)
		return
	}
	if s.gt == nil {
		s.renderNotice(w, r, http.StatusServiceUnavailable, "Sign-in is not configured",
			"This server is in gotrue mode but has no GoTrue configured, so it cannot sign anyone in.")
		return
	}
	if sess, err := s.resolveGoTrueSession(r); err == nil {
		if sess.refreshed != nil {
			s.setGoTrueCookies(w, *sess.refreshed)
		}
		http.Redirect(w, r, safeReturnTo(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	s.renderGoTrueLogin(w, http.StatusOK, r.URL.Query().Get("next"), "", "")
}

func (s *Server) renderGoTrueLogin(w http.ResponseWriter, code int, next, email, problem string) {
	passkey := ""
	// "username webauthn" lets the browser offer the account's passkeys in
	// the email field's suggestions (autofill; passkeySignInJS starts the
	// conditional request that fills them). Only when passkeys are served:
	// with them off there is no request to fill them.
	emailAutocomplete := "username"
	if s.gt != nil && s.gt.passkeysOn(context.Background()) {
		emailAutocomplete = "username webauthn"
		// Outside the form: the passkey buttons post nothing, so the form's
		// required email/password never block them. The script prefetches the
		// sign-in options and runs the ceremonies (passkeySignInJS).
		passkey = `<section class="mt-4 flex flex-col gap-2">
<button type="button" id="passkey-signin" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Sign in with a passkey</button>
<button type="button" id="passkey-signin-phone" class="press min-h-[44px] w-full rounded-md px-3 py-2 text-sm font-medium text-accent underline">Use a passkey from my phone</button>
<p class="text-sm text-fg2" id="passkey-signin-status" role="status" aria-live="polite"></p>
</section>
<script>` + ui.PasskeyJS + passkeySignInJS + `</script>`
	}
	inner := s.loginBrandHTML(context.Background()) + `<form method="POST" action="` + loginPath + `" class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">Sign in</h1>
` + problemNode(problem) + `
<label for="muster-email" class="text-sm font-medium text-fg">Email</label>
<input id="muster-email" name="email" type="email" autocomplete="` + emailAutocomplete + `" autofocus required value="` + html.EscapeString(email) + `"
 class="min-h-[44px] rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus">
<label for="muster-password" class="text-sm font-medium text-fg">Password</label>
<input id="muster-password" name="password" type="password" autocomplete="current-password" required
 class="min-h-[44px] rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus">
<input type="hidden" name="next" value="` + html.EscapeString(safeReturnTo(next)) + `">
<button type="submit" class="press min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent transition hover:bg-accent/90">Sign in</button>
</form>` + passkey + signInProgressJS
	inner += s.oidcSignInHTML(next)
	inner += s.appSignInHTML(next)
	writeAuthDocument(w, code, s.uiBrand(context.Background()), "Sign in", inner)
}

func (s *Server) handleGoTrueLoginSubmit(w http.ResponseWriter, r *http.Request) {
	if !viaBrowserListener(r) {
		s.refuseOffBrowserListener(w, r)
		return
	}
	if s.gt == nil {
		s.renderNotice(w, r, http.StatusServiceUnavailable, "Sign-in is not configured",
			"This server is in gotrue mode but has no GoTrue configured.")
		return
	}
	if !s.isSameOrigin(r) {
		// Login CSRF: a cross-site form could otherwise sign the victim's
		// browser into the ATTACKER'S account. Every browser sends Origin on
		// a form POST, and muster's own form is same-origin.
		s.refuseCrossOrigin(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderGoTrueLogin(w, http.StatusBadRequest, "", "", "That form could not be read.")
		return
	}
	next, email, password := r.FormValue("next"), strings.TrimSpace(r.FormValue("email")), r.FormValue("password")
	ip := clientIP(r)
	// The account is resolved FIRST: a muster user is throttled in the known
	// table (never evicted, never full), anything else in the evictable one
	// (see signinLimiter).
	acct, err := s.gt.signinAccountFor(r.Context(), email)
	if err != nil {
		s.logger.Printf("login: could not resolve the account: %v", err)
		s.renderGoTrueLogin(w, http.StatusServiceUnavailable, next, email, "Sign-in is unavailable right now. Try again shortly.")
		return
	}
	acct = s.withSigninDevice(r, acct)
	// Reserved BEFORE GoTrue is asked (see signinLimiter): the attempt counts
	// as a failure until settle says otherwise, and a second attempt at the
	// same account from the same address while this one is in flight is
	// refused here.
	ticket, ok := s.gt.signin.reserve(acct, ip, s.gt.now())
	if !ok {
		// 429, not 401: the credential was never judged.
		s.renderGoTrueLogin(w, http.StatusTooManyRequests, next, email, "Too many attempts. Wait a few minutes and try again.")
		return
	}
	outcome := outcomeUnjudged
	defer func() { s.gt.signin.settle(ticket, outcome) }()
	sess, err := s.gt.Client.PasswordGrant(r.Context(), ip, email, password)
	if err != nil {
		var ae *gotrue.APIError
		switch {
		case errors.As(err, &ae) && ae.Status == http.StatusTooManyRequests:
			// GoTrue's own rate limit, not muster's sign-in limiter: logged so
			// the two are told apart (they show the person the same words).
			s.logger.Printf("login: GoTrue rate-limited a sign-in from %s: %v", ip, err)
			s.renderGoTrueLogin(w, http.StatusTooManyRequests, next, email, "Too many attempts. Wait a few minutes and try again.")
		case gotrue.IsClientError(err):
			outcome = outcomeFailed
			s.logger.Printf("login: rejected a sign-in attempt from %s", ip)
			if ticket.addrOver {
				s.renderGoTrueLogin(w, http.StatusTooManyRequests, next, email, "Too many attempts. Wait a few minutes and try again.")
				return
			}
			s.renderGoTrueLogin(w, http.StatusUnauthorized, next, email, "That email and password do not match.")
		default:
			s.logger.Printf("login: GoTrue is unavailable: %v", err)
			s.renderGoTrueLogin(w, http.StatusBadGateway, next, email, "Sign-in is unavailable right now. Try again shortly.")
		}
		return
	}
	u, problem, code := s.admitFreshSession(r.Context(), sess)
	if problem != "" {
		if code != http.StatusInternalServerError {
			outcome = outcomeFailed // no muster account / disabled: still throttled
		}
		s.renderGoTrueLogin(w, code, next, email, problem)
		return
	}
	outcome = outcomeSucceeded
	s.setGoTrueCookies(w, sess)
	s.setGoTrueKnownDevice(w, u.ID)
	s.logger.Printf("login: user %d signed in", u.ID)
	http.Redirect(w, r, safeReturnTo(next), http.StatusSeeOther)
}

// admitFreshSession checks a pair GoTrue just issued: the access token must
// verify with muster's own settings, and its subject must be a muster user
// who is not disabled. A refusal returns the message and status to show.
func (s *Server) admitFreshSession(ctx context.Context, sess gotrue.Session) (users.User, string, int) {
	c, err := s.gt.Verifier.Verify(sess.AccessToken)
	if err != nil {
		s.logger.Printf("login: a token GoTrue just issued does not verify (%v) — check "+
			"MUSTER_GOTRUE_JWT_SECRET and the issuer/audience against GoTrue's", err)
		return users.User{}, "Sign-in is misconfigured on this server.", http.StatusInternalServerError
	}
	u, err := s.gt.user(ctx, c.Subject)
	if errors.Is(err, users.ErrNotFound) {
		return users.User{}, "This login has no muster account.", http.StatusForbidden
	}
	if err != nil {
		s.logger.Printf("login: user lookup failed: %v", err)
		return users.User{}, "Sign-in is unavailable right now. Try again shortly.", http.StatusInternalServerError
	}
	if u.Disabled() {
		return users.User{}, "This account is disabled.", http.StatusForbidden
	}
	s.gt.signedIn(c)
	return u, "", 0
}

// handleGoTrueLogout ends the session: GoTrue /logout (scope global when the
// form asks for "everywhere"), this process's revocation of the access token,
// and the cookies.
func (s *Server) handleGoTrueLogout(w http.ResponseWriter, r *http.Request) {
	if !s.isSameOrigin(r) {
		s.refuseCrossOrigin(w, r)
		return
	}
	scope := gotrue.ScopeLocal
	if r.FormValue("scope") == "global" {
		scope = gotrue.ScopeGlobal
	}
	// failed is why a Sign out everywhere did not complete; the person is told
	// rather than redirected as though it had (it also ends paired phones).
	var failed string
	if s.gt != nil && viaBrowserListener(r) {
		sess, err := s.resolveGoTrueSession(r)
		if err != nil && scope == gotrue.ScopeGlobal {
			s.logger.Printf("logout: a sign-out everywhere could not resolve its session: %v", err)
			failed = SignOutEverywhereUnresolved
		}
		if err == nil {
			// The session's own token signs it out of GoTrue, refreshed first
			// when GoTrue would refuse it: a refused /logout leaves the
			// refresh side alive in GoTrue. The cookies are cleared below
			// whatever happens, the refreshed pair's included.
			creds := gotrueCreds{access: sess.access, refresh: sess.refresh, claims: sess.claims}
			if err := s.asGoTrueUser(w, r, &creds, func(accessToken string) error {
				return s.gt.Client.Logout(r.Context(), clientIP(r), accessToken, scope)
			}); err != nil {
				// The local revocation below still applies; the refresh side
				// may survive in GoTrue, so it is logged rather than swallowed.
				s.logger.Printf("logout: GoTrue /logout failed for user %d: %v", sess.user.ID, err)
			}
			s.gt.revoke(sess.user.ID, sess.claims, scope)
			if signsOutEverywhere(sess.claims, scope) {
				// Told FIRST, while the phones and push targets still exist:
				// signing out unpairs them, and a person holding only the
				// password must not be able to do it unseen.
				s.notifySecurity(r.Context(), sess.user.ID, SignedOutEverywhereTitle, SignedOutEverywhereBody, "/login")
				// Signed out of every session: nothing queued from one is sent,
				// and every paired phone is signed out.
				if err := s.signedOutEverywhere(r.Context(), sess.user.ID); err != nil {
					failed = SignOutEverywhereUnrecorded
				}
			}
			// This browser's push subscription goes with its session.
			s.forgetPushDevice(w, r, sess.user.ID)
			s.logger.Printf("logout: user %d signed out (%s)", sess.user.ID, scope)
		}
	}
	clearSiteCaches(w)
	s.clearGoTrueCookies(w)
	s.clearGoTrueKnownDevice(w)
	if failed != "" {
		s.renderNotice(w, r, http.StatusInternalServerError, "Sign out everywhere did not finish", failed)
		return
	}
	http.Redirect(w, r, loginPath, http.StatusSeeOther)
}

// The two ways a Sign out everywhere can fail, as the person is told.
const (
	SignOutEverywhereUnresolved = "muster could not confirm your sign-in, so your other sessions and paired phones were NOT signed out. " +
		"Sign in again and use Sign out everywhere again."
	SignOutEverywhereUnrecorded = "Your sign-ins were ended, but muster could not record the sign-out, so paired phones and queued messages " +
		"may still be active. Sign in again and use Sign out everywhere again, or remove phones on Account → Devices."
)

// --- the account page ---------------------------------------------------------

// AccountSharedPasswordLine is the Account page's "who is signed in" on a
// password server: everyone signs in with the one shared password, so it
// names no person.
const AccountSharedPasswordLine = `<p class="text-sm text-fg2" id="account-who">Signed in with the shared password.</p>`

func (s *Server) handleAccountPage(w http.ResponseWriter, r *http.Request) {
	s.renderAccountPage(w, r, http.StatusOK, "")
}

// renderAccountPage draws the Account page with status, and problem — a
// refusal a gated form on it was answered with (chiefHostGate) — as an alert
// at its top ("" for none).
func (s *Server) renderAccountPage(w http.ResponseWriter, r *http.Request, status int, problem string) {
	// Who is signed in, in words: the shared password on a password server
	// (the jargon audit's F079: it said "Signed in as the operator
	// password"), else the user's email.
	signedIn := AccountSharedPasswordLine
	if s.auth.goTrueMode() && s.gt != nil {
		// The principal requireSession attached names the user; read the row
		// rather than resolving the cookies a second time.
		if u, err := s.gt.Users.ByID(r.Context(), authz.MustFrom(r.Context()).UserID); err == nil {
			signedIn = `<p class="text-sm text-fg2" id="account-who">Signed in as <span class="font-semibold text-fg">` + html.EscapeString(u.Email) + `</span>.</p>`
		}
	}
	everywhere := ""
	if s.auth.goTrueMode() {
		everywhere = `<form method="POST" action="/logout"><input type="hidden" name="scope" value="global">
<button type="submit" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Sign out everywhere</button></form>
<p class="text-sm text-fg2">` + SignOutEverywhereTokenNote + `</p>`
	}
	// The Passkeys link is there in every gotrue-mode server, whatever
	// GoTrue's /settings says: a failed or slow read hid it, and the page
	// itself says when passkeys are off (passkeyAccountCreds).
	passkeysLink := ""
	if s.auth.goTrueMode() && s.gt != nil {
		passkeysLink = `<a href="` + accountPasskeysPath + `" id="account-passkeys" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Passkeys</a>`
	}
	// Account → Teams (team sharing phase 2b.1): your teams and each one's
	// notify switch.
	if s.accountTeams() != nil {
		passkeysLink += `<a href="` + accountTeamsPath + `" id="account-teams-link" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Teams</a>`
	}
	// Account → Hosts (host_join.go): an owner's machines, and adding one by
	// the code `muster host join` shows.
	if p, ok := authz.From(r.Context()); ok && p.Role == authz.RoleAdmin && s.hostJoinServed() {
		passkeysLink += `<a href="` + AccountHostsPath + `" id="account-hosts-link" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Hosts</a>`
	}
	// Account → Apps (server-installed apps, account_apps.go): what each app
	// installed for everyone may do, and Hide / Show.
	if s.adminAppsServed() {
		passkeysLink += `<a href="` + accountAppsPath + `" id="account-apps-link" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Apps</a>`
	}
	resetNote := ""
	if r.URL.Query().Get("reset") == "1" {
		note := ResetDoneNote
		v := r.URL.Query().Get(resetPasskeysParam)
		if pk := resetPasskeysNote(v); pk != "" {
			note += " " + pk
		}
		resetNote = `<p class="text-sm font-semibold text-fg" role="status">` + html.EscapeString(note) + `</p>`
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			resetNote += s.resetSignalNode(w, r)
		}
	}
	if problem != "" {
		resetNote = `<p class="text-sm font-semibold text-fg" role="alert" id="account-problem">` + html.EscapeString(problem) + `</p>` + resetNote
	}
	s.writeNavDocument(w, r, status, "Account", ui.NavAccount, false, `<div class="flex flex-col gap-4"><section class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">Account</h1>
`+resetNote+`
`+signedIn+`
<form method="POST" action="/logout">
<button type="submit" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge transition hover:bg-s2">Sign out</button></form>
`+everywhere+`
`+passkeysLink+`
<a href="/account/credentials" id="account-credentials" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">`+CredentialsTitle+`</a>
<a href="`+FeaturesPagePath+`" id="account-features" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Features</a>
`+s.accountAppearanceLink(r)+`
<p class="pt-2 text-xs font-medium uppercase tracking-wide text-muted" id="account-advanced">Advanced</p>
<a href="`+accountTokensPath+`" id="account-tokens" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">`+AccessKeysLinkText+`</a>
<a href="/" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Back to muster</a>
</section>
`+s.accountOIDCSection(r)+`
`+s.accountDevicesSection(r)+`
`+s.accountNotificationsSection(r)+`
`+s.accountPagesSection(r)+`
`+s.accountJobsSection(r)+`
`+s.accountChiefSection(r)+`
`+s.accountSuggestSection(r)+`</div>`)
}

// resetSignalNode is, on the page a reset that REMOVED passkeys lands on, the
// Signal API hand-off of the passkeys the account still has — so the password
// manager stops offering the removed ones. 🔴 The set is GoTrue's list, read
// now, never the query's count (which anyone can type): a hand-typed
// ?reset=1&passkeys=3 signals only what is really there. "" when GoTrue
// cannot list them.
//
// Any failure — a refresh asGoTrueUser could not make included — is only
// logged: the note is an extra on the account page, which the session gate
// already admitted.
func (s *Server) resetSignalNode(w http.ResponseWriter, r *http.Request) string {
	creds, ok := gotrueCredsFrom(r.Context())
	if !ok || s.gt == nil {
		return ""
	}
	var list []gotrue.Passkey
	err := s.asGoTrueUser(w, r, &creds, func(accessToken string) (err error) {
		list, err = s.gt.Client.Passkeys(r.Context(), clientIP(r), accessToken)
		return err
	})
	if err != nil {
		s.logger.Printf("passkeys: list for the reset signal: %v", err)
		return ""
	}
	return s.passkeySignalNode(r.Context(), creds, list, s.passkeyFlags(r.Context(), creds.claims.Subject))
}

// --- the admin claim ------------------------------------------------------------
//
// `muster-server invite --claim-admin` mints a single-use link; redeeming it
// creates a GoTrue user and binds it to users.id = 1 (the operator, whose
// gotrue_sub is NULL until then). It is the ONLY invite flow in this PR; general
// invites are accounts PR 5.

// ClaimMinter is what minting a claim link needs from the store.
type ClaimMinter interface {
	CreateClaimInvite(ctx context.Context, tokenHash []byte, claimUserID, createdBy int64, expiresAt time.Time) error
}

// NewAdminClaimLink mints a claim invite for user 1 and returns the link. The
// token is shown once here and stored only as its sha256.
func NewAdminClaimLink(ctx context.Context, store ClaimMinter, publicURL string, now time.Time) (string, error) {
	if strings.TrimSpace(publicURL) == "" {
		return "", errors.New("MUSTER_PUBLIC_URL is not set, so there is no address to put in the link")
	}
	token, err := auth.RandomToken(32)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(token))
	if err := store.CreateClaimInvite(ctx, sum[:], adminUserID, adminUserID, now.Add(ClaimTTL)); err != nil {
		return "", err
	}
	return strings.TrimRight(publicURL, "/") + ClaimPath + "#" + token, nil
}

// adminUserID is the seeded operator row the claim binds.
const adminUserID int64 = 1

func claimHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// claimRefusal reports why this request may not use the claim flow, or "".
func (s *Server) claimRefusal(r *http.Request) (int, string) {
	if s.gt == nil {
		return http.StatusNotFound, ""
	}
	if !viaBrowserListener(r) {
		return http.StatusForbidden, "This port serves muster's machine API only. Open the link at muster's public address" + s.publicURLSuffix() + "."
	}
	return 0, ""
}

func (s *Server) renderInvalidClaim(w http.ResponseWriter, r *http.Request) {
	// ONE page for every way a link can be bad, so it cannot be used to learn
	// which tokens exist.
	s.renderNotice(w, r, http.StatusNotFound, "This link is invalid or expired",
		"Ask the operator for a new link.")
}

func (s *Server) handleClaimPage(w http.ResponseWriter, r *http.Request) {
	if code, msg := s.claimRefusal(r); code != 0 {
		if msg == "" {
			http.NotFound(w, r)
			return
		}
		s.renderNotice(w, r, code, "Open this link at the public address", msg)
		return
	}
	// The token is in the fragment, so the server cannot check it here; the
	// page reads it into the form and the POST is where it is judged.
	s.renderClaimForm(w, http.StatusOK, "", "", "")
}

func (s *Server) renderClaimForm(w http.ResponseWriter, code int, token, email, problem string) {
	field := func(id, name, label, typ, auto, value string) string {
		return `<label for="` + id + `" class="text-sm font-medium text-fg">` + label + `</label>
<input id="` + id + `" name="` + name + `" type="` + typ + `" autocomplete="` + auto + `" required value="` + html.EscapeString(value) + `"
 class="min-h-[44px] rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus">`
	}
	writeAuthDocument(w, code, s.uiBrand(context.Background()), "Claim the admin account", s.loginBrandHTML(context.Background())+`<form id="claim-form" method="POST" action="`+ClaimPath+`" class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">Claim the admin account</h1>
<p class="text-sm text-fg2">Choose the email and password you will sign in to muster with. This link works once.</p>
`+problemNode(problem)+`
`+field("claim-email", "email", "Email", "email", "username", email)+`
`+field("claim-password", "password", "Password (at least 12 characters)", "password", "new-password", "")+`
`+field("claim-password2", "password2", "Password again", "password", "new-password", "")+`
`+linkTokenField("claim-token", token)+`
<button type="submit" class="press min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent transition hover:bg-accent/90">Claim</button>
</form>
`+linkTokenScript("claim-form", "claim-token", false))
}

func (s *Server) handleClaimSubmit(w http.ResponseWriter, r *http.Request) {
	if code, msg := s.claimRefusal(r); code != 0 {
		if msg == "" {
			http.NotFound(w, r)
			return
		}
		s.renderNotice(w, r, code, "Open this link at the public address", msg)
		return
	}
	if !s.isSameOrigin(r) {
		s.refuseCrossOrigin(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderClaimForm(w, http.StatusBadRequest, "", "", "That form could not be read.")
		return
	}
	ip := clientIP(r)
	ticket, ok := s.gt.signin.reserve(signinAccount{}, ip, s.gt.now())
	if !ok {
		s.renderNotice(w, r, http.StatusTooManyRequests, "Too many attempts", "Wait a few minutes and try again.")
		return
	}
	outcome := outcomeUnjudged
	defer func() { s.gt.signin.settle(ticket, outcome) }()
	// invalid answers a claim that failed: the uniform invalid page, or 429
	// once this address is past its failure count (signinTicket.addrOver).
	// A valid claim token is never refused for its address.
	invalid := func() {
		outcome = outcomeFailed
		if ticket.addrOver {
			s.renderNotice(w, r, http.StatusTooManyRequests, "Too many attempts", "Wait a few minutes and try again.")
			return
		}
		s.renderInvalidClaim(w, r)
	}
	token := postedLinkToken(r)
	email := strings.TrimSpace(r.FormValue("email"))
	pw, pw2 := r.FormValue("password"), r.FormValue("password2")
	if token == "" {
		invalid()
		return
	}
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		s.renderClaimForm(w, http.StatusBadRequest, token, email, "Enter a valid email address.")
		return
	}
	if len(pw) < gotrue.MinPasswordLength {
		s.renderClaimForm(w, http.StatusBadRequest, token, email, "The password must be at least 12 characters.")
		return
	}
	if pw != pw2 {
		s.renderClaimForm(w, http.StatusBadRequest, token, email, "The two passwords are different.")
		return
	}
	// Compensation (undo): the GoTrue user exists but its muster binding did
	// not commit. Delete it, so the email is not stranded in GoTrue.
	create, undo, createErrp := s.gotrueCreate(r, ip, email, pw, "claim")
	u, err := s.gt.Users.RedeemClaim(r.Context(), claimHash(token), email, create, undo)
	createErr := *createErrp
	switch {
	case errors.Is(err, users.ErrInvalidInvite):
		invalid()
		return
	case err != nil && createErr != nil:
		var ae *gotrue.APIError
		if errors.As(createErr, &ae) && ae.Status == http.StatusUnprocessableEntity {
			s.renderClaimForm(w, http.StatusUnprocessableEntity, token, email, "GoTrue refused that email or password ("+ae.Code+").")
			return
		}
		s.logger.Printf("claim: GoTrue create failed: %v", createErr)
		s.renderClaimForm(w, http.StatusBadGateway, token, email, "Sign-in is unavailable right now. Try again shortly.")
		return
	case err != nil:
		s.logger.Printf("claim: redeem failed: %v", err)
		s.renderClaimForm(w, http.StatusInternalServerError, token, email, "The account could not be claimed. Try again.")
		return
	}
	outcome = outcomeSucceeded
	s.gt.forgetUser(u.ID)
	s.logger.Printf("claim: user %d is now bound to a GoTrue login", u.ID)
	// Prove the new login works before telling anyone it does.
	sess, err := s.gt.Client.PasswordGrant(r.Context(), ip, email, pw)
	if err != nil {
		s.logger.Printf("claim: the new login could not sign in: %v", err)
		s.renderNotice(w, r, http.StatusBadGateway, "Claimed, but sign-in failed",
			"The account is bound, but signing in with it failed. Try signing in again in a moment.")
		return
	}
	if !s.auth.goTrueMode() {
		s.renderNotice(w, r, http.StatusOK, "Admin account claimed",
			"Your sign-in works. This server still uses the shared password; once it is switched to "+
				"GoTrue sign-in (MUSTER_AUTH_MODE=gotrue) you will sign in with this email and password.")
		return
	}
	admitted, problem, code := s.admitFreshSession(r.Context(), sess)
	if problem != "" {
		s.renderNotice(w, r, code, "Claimed, but sign-in failed", problem)
		return
	}
	s.setGoTrueCookies(w, sess)
	s.setGoTrueKnownDevice(w, admitted.ID)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
