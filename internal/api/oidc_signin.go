package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/oidc"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// SINGLE SIGN-ON (docs/auth.md#single-sign-on): muster as its own OpenID
// Connect client of one outside provider (MUSTER_OIDC_ISSUER). The protocol is
// internal/oidc's; this file decides what a verified provider account may
// become here.
//
// 🔴 A PROVIDER ACCOUNT FINDS ITS MUSTER USER ONLY THROUGH ITS LINK, (issuer,
// subject) in user_identities — NEVER BY EMAIL. A first sign-in by an account
// with no link:
//
//   - holding MUSTER_OIDC_REQUIRED_ROLE, with a verified email no muster user
//     has, creates a MEMBER (never an admin: no provider role is ever read as
//     a muster role) and links it;
//   - whose email a muster user already has is REFUSED, with a page saying
//     to sign in the usual way and link the provider from Account. Matching
//     by email would let whoever controls that address at the provider take
//     the muster account over (TestASignInWithAnExistingUsersEmailIsRefused).
//
// 🔴 THE ROLE IS REQUIRED ON EVERY SIGN-IN, AND RE-CHECKED ABOUT DAILY. The
// userinfo `roles` (MUSTER_OIDC_ROLES_CLAIM) must hold the required role at the
// sign-in, the link and the confirm; and RunOIDCRecheck refreshes each link's
// provider token about once a day. When the role is gone, the provider
// refuses the account, or the re-check has failed for longer than
// OIDCRecheckGrace, single sign-on is CUT for an account with its own way in
// (signed out everywhere, the link removed and revoked; the account stays) and
// an account single sign-on made with no other credential is DISABLED
// (oidcLoseAccess, operator decision "cut SSO only").
//
// There is no self-service unlink (operator decision): an admin removes a
// link from /admin/users (handleAdminOIDCUnlink).
//
// 🔴 A SSO SIGN-IN COUNTS AS A STEP-UP ONLY BY THE PROVIDER'S auth_time, AND
// ONLY WITHIN THE WINDOW. The session muster mints for it is GoTrue's (amr
// "otp"), which is no credential proof; instead the id_token's auth_time is
// recorded for that GoTrue session (oidcStepUps) and is the session's sign-in
// time for the step-up gate (stepup.Fresh) — so it is fresh exactly until
// auth_time + MUSTER_STEPUP_WINDOW, and never by the mint's own time. "Confirm
// with <provider>" (POST /account/oidc/confirm) records a new one for the
// current session. ⚠ auth_time is the PROVIDER'S claim: one that stamps the
// authorization's own time, rather than when the person last entered a
// credential there, makes any round trip through it fresh. docs/auth.md says
// what that means for a deployment. ⚠ The record is this process's memory: a
// restart forgets it, and the session is then stale (it confirms again).
//
// The flow state (state, nonce, PKCE verifier, purpose) is kept HERE, in
// memory, keyed by the state and bound to the browser by a random value in an
// HttpOnly cookie (oidcFlowCookie, `__Host-` on an https deployment) whose
// hash the flow holds: single use (taken on the callback, whatever happens
// next), ten minutes, and never readable by the page or anyone it is sent to.
// ---------------------------------------------------------------------------

// The routes.
const (
	OIDCStartPath       = "/auth/oidc/start"
	OIDCCallbackPath    = "/auth/oidc/callback"
	accountOIDCLinkPath = "/account/oidc/link"
	// adminOIDCUnlinkPath is an admin's removal of a user's link
	// (/admin/users/{id}/oidc/unlink): there is no self-service unlink.
	adminOIDCUnlinkPathSuffix = "/oidc/unlink"
	accountOIDCConfirmPath    = "/account/oidc/confirm"
)

// oidcFlowCookie binds a flow to the browser that started it.
const oidcFlowCookie = "muster_oidc"

const (
	oidcFlowTTL = 10 * time.Minute
	oidcFlowCap = 4096
	// oidcStartLimit bounds new flows per client address per minute; every
	// code exchange (an outbound call to the provider) needs one, so it bounds
	// those too. It is the one limiter of this file's own: the sign-in
	// counters (signin_limiter.go) count failures, and a start is not one.
	// Failed CALLBACKS are counted there (handleOIDCCallback).
	oidcStartLimit = 20
)

// The re-check (RunOIDCRecheck).
const (
	// OIDCRecheckInterval is how often the loop looks for due links.
	OIDCRecheckInterval = 15 * time.Minute
	// OIDCRecheckAge is how old a link's last check may be before it is due.
	OIDCRecheckAge = 24 * time.Hour
	// OIDCRecheckGrace is how long re-checks may keep FAILING (the provider
	// unreachable, the refresh refused) after the last good one before access
	// is taken away (oidcLoseAccess: single sign-on cut, or the account
	// disabled). A provider that answers "this account has no role" or "this
	// account is refused" takes it away at once.
	OIDCRecheckGrace = 72 * time.Hour
	oidcRecheckBatch = 50
)

// The reasons a re-check disables a user (audit_log oidc.disable, detail
// reason).
const (
	OIDCDisableRoleLost      = "role_lost"
	OIDCDisableRefused       = "account_refused"
	OIDCDisableSubject       = "subject_mismatch"
	OIDCDisableCheckFailures = "recheck_failed"
)

// The pages' words, named so the tests pin them whole.
const (
	OIDCFlowInvalid   = "This sign-in is invalid or expired. Start again."
	OIDCNoRole        = "Your account there does not have access to this muster. Ask an admin."
	OIDCEmailInUse    = "A muster account already uses this email. Sign in with your password or passkey, then link this sign-in from Account."
	OIDCNeedsEmail    = "Your account there has no verified email, so muster cannot make an account for it."
	OIDCUnverified    = "The sign-in could not be verified. Start again."
	OIDCUnavailable   = "Single sign-on is unavailable right now. Try again shortly."
	OIDCCancelled     = "The sign-in was cancelled or refused there. Nothing was signed in."
	OIDCLinkTaken     = "That account is already linked to a muster account."
	OIDCAlreadyLinked = "Your account is already linked to an account there. To link another, ask an admin to remove this link first."
	OIDCNotLinked     = "That account is not the one linked to your muster account."
	OIDCSessionMoved  = "Your muster sign-in changed while this was open. Start again from Account."
	OIDCLinkStepUp    = "Linking a sign-in needs a recent sign-in. Confirm it's you, then link again."
	OIDCUnlinkStepUp  = "Removing a user's sign-in link needs a recent sign-in. Confirm it's you, then remove it again."
)

// OIDCNoOffline is the refusal of a sign-in the provider answered with no
// refresh token. The usual cause is the person, not the deployment: some
// providers' consent pages make offline access an opt-in checkbox, unticked by
// default, and issue no refresh token when it is left off. So it asks them to try again and allow it; an admin only when the
// provider never offers it. The page carries a Try again link
// (oidcRetryAction).
func OIDCNoOffline(label string) string {
	return label + " did not let muster stay connected (offline access), which muster needs to re-check your access daily. " +
		"Try again and allow muster to stay connected when " + label + " asks. If it does not ask, ask an admin."
}

// The id of the Try again link on the no-offline refusal.
const oidcRetryID = "oidc-retry"

// oidcRetryAction is the no-offline refusal's way back: a sign-in starts
// again (keeping where it was going); a Link or a Confirm is a POST from
// Account, so it goes back there.
func oidcRetryAction(fl *oidcFlow) noticeAction {
	if fl.purpose == oidcSignIn {
		return noticeAction{ID: oidcRetryID, Href: oidcStartHref(fl.next), Text: "Try again"}
	}
	return noticeAction{ID: oidcRetryID, Href: accountPath, Text: "Try again from Account"}
}

// oidcStartHref is the sign-in start for a browser going to next.
func oidcStartHref(next string) string {
	href := OIDCStartPath
	if n := safeReturnTo(next); n != "/" {
		href += "?next=" + url.QueryEscape(n)
	}
	return href
}

// IdentityStore is what single sign-on needs from internal/users.
type IdentityStore interface {
	IdentityBySubject(ctx context.Context, issuer, subject string) (users.Identity, error)
	IdentityOf(ctx context.Context, uid int64, issuer string) (users.Identity, error)
	CreateMemberWithIdentity(ctx context.Context, email, displayName string, in users.NewIdentity,
		create func(context.Context) (string, error), undo func(sub string)) (users.User, users.Identity, error)
	LinkIdentity(ctx context.Context, by users.Actor, uid int64, in users.NewIdentity) (users.Identity, error)
	UnlinkIdentity(ctx context.Context, by users.Actor, uid int64, issuer string) (users.Identity, error)
	IdentitySignedIn(ctx context.Context, id int64, username string, sealed []byte) error
	IdentitiesDue(ctx context.Context, issuer string, before time.Time, limit int) ([]users.Identity, error)
	ClaimIdentityCheck(ctx context.Context, id int64, before time.Time) (users.Identity, bool, error)
	RecordIdentityCheck(ctx context.Context, id int64, ok bool, sealed []byte, reason string) error
	IdentitiesPasswordSet(ctx context.Context, uid int64) error
	Audit(ctx context.Context, by users.Actor, action, object string, detail map[string]any) error
}

// OIDCWiring is single sign-on's wiring (internal/cmd/server: MUSTER_OIDC_*).
type OIDCWiring struct {
	Provider *oidc.Provider
	Store    IdentityStore
	Sealer   *oidc.Sealer
	// Label is the provider's name on the buttons ("Sign in with <Label>").
	Label string
	// RequiredRole must be among the userinfo's RolesClaim strings.
	RequiredRole string
	RolesClaim   string
}

type oidcState struct {
	OIDCWiring
	flows   oidcFlows
	start   boundedWindow
	stepups oidcStepUps
	// checking serialises the re-checks of one link in this process (the
	// store's claim does it across processes).
	checking keyedLocks
}

// UseOIDC turns single sign-on on. Call before Handler; gotrue mode only
// (internal/cmd/server refuses to boot it in password mode).
func (s *Server) UseOIDC(w OIDCWiring) {
	if w.RolesClaim == "" {
		w.RolesClaim = "roles"
	}
	s.oidc = &oidcState{OIDCWiring: w}
}

// oidcServed: wired, and a GoTrue to mint sessions with.
func (s *Server) oidcServed() bool {
	return s.oidc != nil && s.auth.goTrueMode() && s.gt != nil
}

func (s *Server) registerOIDCRoutes(mux Mux) {
	mux.HandleFunc("GET "+OIDCStartPath, s.handleOIDCStart)
	mux.HandleFunc("GET "+OIDCCallbackPath, s.handleOIDCCallback)
	// Link and an admin's Remove link need a fresh sign-in: freshGates
	// (stepup_gate.go), behind requireOIDC so an instance without single
	// sign-on answers 404 to anyone. The confirm is NOT gated: it is how a
	// stale session becomes fresh (it must come back as the linked account).
	mux.HandleFunc(oidcLinkGate.route, s.requireSession(s.requireOIDC(s.requireFreshSignIn(s.handleOIDCLink, oidcLinkGate))))
	mux.HandleFunc(oidcAdminUnlinkGate.route, s.requireAdmin(s.requireOIDC(s.requireFreshSignIn(s.handleAdminOIDCUnlink, oidcAdminUnlinkGate))))
	mux.HandleFunc("POST "+accountOIDCConfirmPath, s.requireSession(s.handleOIDCConfirm))
}

// requireOIDC answers 404 while single sign-on is off, before any gate runs.
func (s *Server) requireOIDC(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.oidcServed() {
			http.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

// oidcRefusal answers a request this server will not serve, and reports
// whether it did: 404 when single sign-on is off, the off-listener refusal,
// and the same-origin refusal on a POST.
func (s *Server) oidcRefusal(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case !s.oidcServed():
		http.NotFound(w, r)
	case !viaBrowserListener(r):
		s.refuseOffBrowserListener(w, r)
	case r.Method == http.MethodPost && !s.isSameOrigin(r):
		s.refuseCrossOrigin(w, r)
	default:
		return false
	}
	return true
}

// --- the flows ----------------------------------------------------------------

const (
	oidcSignIn  = "signin"
	oidcLink    = "link"
	oidcConfirm = "confirm"
)

type oidcFlow struct {
	purpose  string
	binding  [32]byte // sha256 of the cookie's value
	nonce    string
	verifier string
	next     string
	// uid and sessionID are the signed-in session a link or a confirm was
	// started from; the callback must arrive on the same one.
	uid       int64
	sessionID string
	expires   time.Time
}

// oidcFlows is the pending flows by state, at most oidcFlowCap (the oldest
// dropped first). In memory: a restart drops every flow, and the person
// starts again.
type oidcFlows struct {
	mu    sync.Mutex
	m     map[string]*oidcFlow
	order []string
}

func (f *oidcFlows) put(state string, fl *oidcFlow, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string]*oidcFlow{}
	}
	kept := f.order[:0]
	for _, k := range f.order {
		if v, ok := f.m[k]; ok && now.Before(v.expires) {
			kept = append(kept, k)
		} else {
			delete(f.m, k)
		}
	}
	f.order = kept
	for len(f.order) >= oidcFlowCap {
		delete(f.m, f.order[0])
		f.order = f.order[1:]
	}
	f.m[state] = fl
	f.order = append(f.order, state)
}

// take removes and returns the flow for state: single use, whatever the
// caller does with it.
func (f *oidcFlows) take(state string, now time.Time) (*oidcFlow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.m[state]
	if !ok {
		return nil, false
	}
	delete(f.m, state)
	return fl, now.Before(fl.expires)
}

// oidcStepUps is, per GoTrue session id, the provider auth_time a single
// sign-on recorded for it (see the file doc). minted marks a session muster
// minted for a sign-in: its own amr ("otp", the mint) is then no sign-in time
// at all.
type oidcStepUps struct {
	mu sync.Mutex
	m  map[string]oidcStepUp
}

type oidcStepUp struct {
	at     time.Time
	minted bool
}

const oidcStepUpCap = 8192

func (o *oidcStepUps) record(sid string, rec oidcStepUp, now time.Time) {
	if sid == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m == nil {
		o.m = map[string]oidcStepUp{}
	}
	if len(o.m) >= oidcStepUpCap {
		// Drop what can no longer be fresh first; a minted session dropped
		// here is merely stale (the safe direction), never fresh.
		for k, v := range o.m {
			if now.Sub(v.at) > stepup.MaxWindow {
				delete(o.m, k)
			}
		}
		for k := range o.m {
			if len(o.m) < oidcStepUpCap {
				break
			}
			delete(o.m, k)
		}
	}
	if prev, ok := o.m[sid]; ok && prev.minted {
		rec.minted = true
	}
	o.m[sid] = rec
}

func (o *oidcStepUps) get(sid string) (oidcStepUp, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	v, ok := o.m[sid]
	return v, ok && sid != ""
}

// sessionAuthTime is the step-up gate's input for a GoTrue session: the later
// of its own credential sign-in (its amr) and a provider auth_time recorded
// for it — except that a session muster minted for a single sign-on has no
// amr sign-in at all (see oidcStepUp.minted).
func (s *Server) sessionAuthTime(c gotrue.Claims) (time.Time, bool) {
	at, ok := c.AuthenticatedAt()
	if s.oidc == nil {
		return at, ok
	}
	rec, found := s.oidc.stepups.get(c.SessionID)
	if !found {
		return at, ok
	}
	if rec.minted {
		at, ok = time.Time{}, false
	}
	if !rec.at.IsZero() && (!ok || rec.at.After(at)) {
		at, ok = rec.at, true
	}
	return at, ok
}

// providerAuthTime is the sign-in time a verified id_token gives the step-up
// gate: its auth_time, never later than now; zero (no credit) without one.
func providerAuthTime(c oidc.IDClaims, now time.Time) time.Time {
	if c.AuthTime.IsZero() {
		return time.Time{}
	}
	if c.AuthTime.After(now) {
		return now
	}
	return c.AuthTime
}

func (s *Server) setOIDCCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: s.auth.cookieName(oidcFlowCookie), Value: value, Path: "/",
		// Lax, not Strict: the callback is a top-level navigation FROM the
		// provider, which a Strict cookie would not ride.
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: true, MaxAge: maxAge,
	})
}

// beginOIDC starts fl: a fresh state, nonce, PKCE verifier and browser
// binding; the flow kept; the cookie set; a 303 to the provider.
func (s *Server) beginOIDC(w http.ResponseWriter, r *http.Request, fl oidcFlow) {
	vals := make([]string, 4)
	for i, n := range []int{24, 24, 32, 32} {
		v, err := oidc.RandomString(n)
		if err != nil {
			s.renderNotice(w, r, http.StatusInternalServerError, "Sign-in failed", OIDCUnavailable)
			return
		}
		vals[i] = v
	}
	state, binding := vals[0], vals[3]
	fl.nonce, fl.verifier = vals[1], vals[2]
	// A confirm asks for a NEW authentication (max_age=0, OIDC Core's
	// prompt=login equivalent), so a provider that honours it asks for the
	// credential again and reports auth_time now. max_age = the window would
	// let it return a session minutes old, fresh for only what is left of the
	// window — and never for the 5-minute passkey gate.
	to, err := s.oidc.Provider.AuthCodeURL(r.Context(), state, fl.nonce, fl.verifier, fl.purpose == oidcConfirm)
	if err != nil {
		s.logger.Printf("oidc: cannot start a sign-in: %v", err)
		s.renderNotice(w, r, http.StatusServiceUnavailable, "Sign-in with "+s.oidc.Label+" is unavailable", OIDCUnavailable)
		return
	}
	now := s.gt.now()
	fl.binding, fl.expires = sha256.Sum256([]byte(binding)), now.Add(oidcFlowTTL)
	s.oidc.flows.put(state, &fl, now)
	s.setOIDCCookie(w, binding, int(oidcFlowTTL/time.Second))
	if r.Method == http.MethodGet {
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	// 🔴 A FORM POST IS NEVER ANSWERED WITH A REDIRECT TO THE PROVIDER. Every
	// page carries `form-action 'self'` (middleware.go), and Chromium applies
	// it to the redirect a form submission follows: a 303 to the provider from
	// Link or Confirm was blocked, and the button did nothing. So the POST is
	// answered with a page that sends the browser on itself — a top-level
	// navigation, which form-action does not govern — with a link for a page
	// whose script does not run.
	// 🔴 keepSignedIn: this reader is signed in (a Link, or a Confirm from the
	// step-up dialog), so the page must not purge the browser's snapshots of
	// mirrored sessions or clear its caches, as a signed-out page does.
	writeAuthDocument(w, http.StatusOK, s.uiBrand(r.Context()), "Continuing to "+s.oidc.Label, oidcContinueHTML(s.oidc.Label, to), keepSignedIn)
}

// oidcContinueHTML is the page a Link or Confirm POST answers with: it moves
// the browser to the provider's authorization URL (see beginOIDC).
func oidcContinueHTML(label, to string) string {
	js, _ := json.Marshal(to)
	return `<section class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<p class="text-sm text-fg2">Continuing to ` + html.EscapeString(label) + `…</p>
<a id="oidc-continue" href="` + html.EscapeString(to) + `" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Continue</a>
</section><script>location.replace(` + string(js) + `);</script>`
}

// --- sign-in ------------------------------------------------------------------

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if s.oidcRefusal(w, r) {
		return
	}
	next := safeReturnTo(r.URL.Query().Get("next"))
	// A browser that is signed in already goes where it was going (the
	// sign-in page does the same); linking is Account's.
	if sess, err := s.resolveGoTrueSession(r); err == nil {
		if sess.refreshed != nil {
			s.setGoTrueCookies(w, *sess.refreshed)
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	if !s.oidc.start.take(clientIP(r), s.gt.now(), time.Minute, oidcStartLimit) {
		s.renderNotice(w, r, http.StatusTooManyRequests, "Too many attempts", "Wait a minute and try again.")
		return
	}
	s.beginOIDC(w, r, oidcFlow{purpose: oidcSignIn, next: next})
}

// oidcResult is a verified provider answer.
type oidcResult struct {
	claims oidc.IDClaims
	info   oidc.UserInfo
	tokens oidc.Tokens
}

// oidcVerify exchanges the code and checks everything the provider said: the
// id_token (internal/oidc VerifyIDToken), userinfo's subject against it, the
// required role, and a refresh token to re-check with. A refusal returns its
// status and sentence.
func (s *Server) oidcVerify(ctx context.Context, code string, fl *oidcFlow) (oidcResult, int, string) {
	p := s.oidc.Provider
	if code == "" {
		return oidcResult{}, http.StatusBadRequest, OIDCFlowInvalid
	}
	tok, err := p.Exchange(ctx, code, fl.verifier)
	switch {
	case errors.Is(err, oidc.ErrNoIDToken):
		// 🔴 A refusal, not a sign-in without one: nothing else ties this
		// code to the nonce this browser was given.
		s.logger.Printf("oidc: refused a sign-in: the provider answered the code with no id_token")
		return oidcResult{}, http.StatusForbidden, OIDCUnverified
	case errors.Is(err, oidc.ErrInvalidGrant):
		s.logger.Printf("oidc: refused a sign-in: %v", err)
		return oidcResult{}, http.StatusForbidden, OIDCFlowInvalid
	case err != nil:
		s.logger.Printf("oidc: code exchange: %v", err)
		return oidcResult{}, http.StatusBadGateway, OIDCUnavailable
	}
	c, err := p.VerifyIDToken(ctx, tok.IDToken, fl.nonce)
	if err != nil {
		s.logger.Printf("oidc: refused a sign-in: %v", err)
		return oidcResult{}, http.StatusForbidden, OIDCUnverified
	}
	info, err := p.UserInfo(ctx, tok.AccessToken)
	switch {
	case errors.Is(err, oidc.ErrUserInfoRefused):
		s.logger.Printf("oidc: refused a sign-in: %v", err)
		return oidcResult{}, http.StatusForbidden, OIDCNoRole
	case err != nil:
		s.logger.Printf("oidc: userinfo: %v", err)
		return oidcResult{}, http.StatusBadGateway, OIDCUnavailable
	}
	// 🔴 userinfo describes the id_token's account, or nothing is believed
	// (OIDC Core §5.3.2).
	if info.Subject != c.Subject {
		s.logger.Printf("oidc: refused a sign-in: userinfo names another subject than the id_token")
		return oidcResult{}, http.StatusForbidden, OIDCUnverified
	}
	// 🔴 THE ROLE GATE.
	if !info.HasRole(s.oidc.RolesClaim, s.oidc.RequiredRole) {
		s.logger.Printf("oidc: refused a sign-in by subject %s: no %q in %q", c.Subject, s.oidc.RequiredRole, s.oidc.RolesClaim)
		return oidcResult{}, http.StatusForbidden, OIDCNoRole
	}
	if tok.RefreshToken == "" {
		s.logger.Printf("oidc: refused a sign-in: the provider issued no refresh token — the person did not allow offline access, or the client is not granted offline_access")
		return oidcResult{}, http.StatusBadGateway, OIDCNoOffline(s.oidc.Label)
	}
	return oidcResult{claims: c, info: info, tokens: tok}, 0, ""
}

func (s *Server) oidcSealFor(issuer, subject, token string) func(int64) ([]byte, error) {
	return func(uid int64) ([]byte, error) { return s.oidc.Sealer.Seal(uid, issuer, subject, token) }
}

func (s *Server) oidcAudit(ctx context.Context, by users.Actor, action string, uid int64, detail map[string]any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if detail == nil {
		detail = map[string]any{}
	}
	detail["issuer"] = s.oidc.Provider.Issuer()
	if err := s.oidc.Store.Audit(ctx, by, action, users.UserObject(uid), detail); err != nil {
		s.logger.Printf("oidc: audit %s for user %d: %v", action, uid, err)
	}
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidcRefusal(w, r) {
		return
	}
	ip, now := clientIP(r), s.gt.now()
	q := r.URL.Query()
	binding := cookieValue(r, s.auth.cookieName(oidcFlowCookie))
	s.setOIDCCookie(w, "", -1)
	// 🔴 THE SIGN-IN COUNTERS' ADDRESS COUNT (signinLimiter), as a password
	// sign-in's: the callback is reserved as a failure of this address before
	// anything is judged and refunded unless it failed, and — as there — it
	// never refuses before judging: a callback that fails from an address past
	// loginFailureLimit is answered 429 instead, and one that succeeds is
	// admitted whatever the count. No account is keyed: the provider, not a
	// guessed password, says who this is. An answer that judged nothing (the
	// provider or muster unavailable, 5xx) is refunded too.
	ticket, _ := s.gt.signin.reserve(signinAccount{}, ip, now)
	outcome := outcomeUnjudged
	defer func() { s.gt.signin.settle(ticket, outcome) }()
	refuseWith := func(code int, msg string, act noticeAction) {
		if code < http.StatusInternalServerError {
			outcome = outcomeFailed
			if ticket.addrOver {
				s.renderNotice(w, r, http.StatusTooManyRequests, "Too many attempts", "Wait a few minutes and try again.")
				return
			}
		}
		s.renderNotice(w, r, code, "Sign-in with "+s.oidc.Label+" did not complete", msg, noticeExtra{Action: act})
	}
	refuse := func(code int, msg string) { refuseWith(code, msg, noticeAction{}) }
	fl, ok := s.oidc.flows.take(q.Get("state"), now)
	sum := sha256.Sum256([]byte(binding))
	// 🔴 THE STATE IS SPENT ABOVE, BEFORE IT IS JUDGED: a replay finds nothing.
	if !ok || binding == "" || subtle.ConstantTimeCompare(sum[:], fl.binding[:]) != 1 {
		refuse(http.StatusBadRequest, OIDCFlowInvalid)
		return
	}
	if e := q.Get("error"); e != "" {
		s.logger.Printf("oidc: the provider ended a sign-in with %q", e)
		refuse(http.StatusForbidden, OIDCCancelled)
		return
	}
	res, code, problem := s.oidcVerify(r.Context(), q.Get("code"), fl)
	if problem != "" {
		var act noticeAction
		if problem == OIDCNoOffline(s.oidc.Label) {
			act = oidcRetryAction(fl)
		}
		refuseWith(code, problem, act)
		return
	}
	switch fl.purpose {
	case oidcSignIn:
		s.oidcSignInAs(w, r, fl, res, refuse)
	case oidcLink, oidcConfirm:
		s.oidcFinishSignedIn(w, r, fl, res, refuse)
	default:
		refuse(http.StatusBadRequest, OIDCFlowInvalid)
	}
}

// oidcSignInAs signs the provider account in: its link's user, or a new
// member for an unlinked account whose email no muster user has.
func (s *Server) oidcSignInAs(w http.ResponseWriter, r *http.Request, fl *oidcFlow, res oidcResult, refuse func(int, string)) {
	ctx, ip := r.Context(), clientIP(r)
	issuer, subject := s.oidc.Provider.Issuer(), res.claims.Subject
	idn, err := s.oidc.Store.IdentityBySubject(ctx, issuer, subject)
	created := false
	switch {
	case err == nil:
	case errors.Is(err, users.ErrNotFound):
		if res.info.Email == "" || !res.info.EmailVerified {
			refuse(http.StatusForbidden, OIDCNeedsEmail)
			return
		}
		// 🔴 NO TAKEOVER BY EMAIL (the file doc). Refused here, and again by the
		// store inside its transaction (ErrEmailTaken).
		if uid, taken, err := s.gt.Users.IDByEmail(ctx, res.info.Email); err != nil {
			s.logger.Printf("oidc: email lookup: %v", err)
			refuse(http.StatusServiceUnavailable, OIDCUnavailable)
			return
		} else if taken {
			s.logger.Printf("oidc: refused a first sign-in by subject %s: its email is user %d's", subject, uid)
			s.oidcAudit(ctx, users.Actor{Via: "oidc"}, "oidc.signin_refused", uid, map[string]any{"reason": "email_in_use", "subject": subject})
			refuse(http.StatusForbidden, OIDCEmailInUse)
			return
		}
		pw, err := oidc.RandomString(32)
		if err != nil {
			refuse(http.StatusInternalServerError, OIDCUnavailable)
			return
		}
		// The login's password is random and never shown: it signs nobody in.
		create, undo, createErr := s.gotrueCreate(r, ip, res.info.Email, pw, "oidc")
		var u users.User
		u, idn, err = s.oidc.Store.CreateMemberWithIdentity(ctx, res.info.Email, res.info.PreferredUsername,
			users.NewIdentity{Issuer: issuer, Subject: subject, Username: res.info.PreferredUsername,
				Seal: s.oidcSealFor(issuer, subject, res.tokens.RefreshToken)}, create, undo)
		var ae *gotrue.APIError
		switch {
		case errors.Is(err, users.ErrEmailTaken):
			s.oidcAudit(ctx, users.Actor{Via: "oidc"}, "oidc.signin_refused", 0, map[string]any{"reason": "email_in_use", "subject": subject})
			refuse(http.StatusForbidden, OIDCEmailInUse)
			return
		case *createErr != nil && errors.As(*createErr, &ae) && ae.Status == http.StatusUnprocessableEntity:
			// GoTrue has a login with this email that no muster user is bound
			// to: refused the same way — never adopted.
			s.logger.Printf("oidc: refused a first sign-in by subject %s: GoTrue already has a login for its email", subject)
			refuse(http.StatusForbidden, OIDCEmailInUse)
			return
		case err != nil:
			s.logger.Printf("oidc: creating an account for subject %s: %v", subject, err)
			refuse(http.StatusServiceUnavailable, OIDCUnavailable)
			return
		}
		s.gt.forgetUser(u.ID)
		created = true
		s.logger.Printf("oidc: user %d (member) created by a first sign-in", u.ID)
	default:
		s.logger.Printf("oidc: identity lookup: %v", err)
		refuse(http.StatusServiceUnavailable, OIDCUnavailable)
		return
	}
	sess, u, code, problem := s.issueGoTrueSessionFor(ctx, ip, idn.UserID)
	if problem != "" {
		refuse(code, problem)
		return
	}
	if !created {
		s.oidcStoreSignIn(ctx, idn, res)
	}
	s.setGoTrueCookies(w, sess)
	s.setGoTrueKnownDevice(w, u.ID)
	if c, err := s.gt.Verifier.Verify(sess.AccessToken); err == nil {
		s.oidc.stepups.record(c.SessionID, oidcStepUp{at: providerAuthTime(res.claims, s.gt.now()), minted: true}, s.gt.now())
	}
	s.oidcAudit(ctx, users.Actor{UserID: u.ID, Via: "oidc"}, "oidc.signin", u.ID, map[string]any{"subject": res.claims.Subject, "created": created})
	s.logger.Printf("login: user %d signed in (single sign-on)", u.ID)
	http.Redirect(w, r, safeReturnTo(fl.next), http.StatusSeeOther)
}

// oidcStoreSignIn keeps a linked account's new refresh token (and revokes the
// one it replaces, best effort) and records that the provider confirmed the
// account just now.
func (s *Server) oidcStoreSignIn(ctx context.Context, idn users.Identity, res oidcResult) {
	unlock := s.oidc.checking.lock(strconv.FormatInt(idn.ID, 10))
	defer unlock()
	sealed, err := s.oidc.Sealer.Seal(idn.UserID, idn.Issuer, idn.Subject, res.tokens.RefreshToken)
	if err == nil {
		err = s.oidc.Store.IdentitySignedIn(ctx, idn.ID, res.info.PreferredUsername, sealed)
	}
	if err != nil {
		s.logger.Printf("oidc: recording user %d's sign-in on link %d: %v", idn.UserID, idn.ID, err)
		return
	}
	if old, err := s.oidc.Sealer.Open(idn.UserID, idn.Issuer, idn.Subject, idn.RefreshSealed); err == nil && old != res.tokens.RefreshToken {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := s.oidc.Provider.Revoke(rctx, old); err != nil {
			s.logger.Printf("oidc: revoking link %d's previous refresh token: %v", idn.ID, err)
		}
	}
}

// --- linking, unlinking and confirming (Account) -------------------------------

// oidcSignedIn is the request's GoTrue session, which a link or a confirm is
// started from and must come back to.
func (s *Server) oidcSignedIn(r *http.Request) (gotrueCreds, bool) {
	creds, ok := gotrueCredsFrom(r.Context())
	return creds, ok && creds.claims.SessionID != ""
}

func (s *Server) handleOIDCLink(w http.ResponseWriter, r *http.Request) {
	if s.oidcRefusal(w, r) {
		return
	}
	creds, ok := s.oidcSignedIn(r)
	if !ok {
		s.renderNotice(w, r, http.StatusForbidden, "Sign in again", OIDCSessionMoved)
		return
	}
	// 🔴 A LINK IS A NEW WAY INTO THE ACCOUNT: its route is a freshGate.
	s.beginOIDC(w, r, oidcFlow{purpose: oidcLink, next: accountPath, uid: requestOwner(r.Context()), sessionID: creds.claims.SessionID})
}

func (s *Server) handleOIDCConfirm(w http.ResponseWriter, r *http.Request) {
	if s.oidcRefusal(w, r) {
		return
	}
	creds, ok := s.oidcSignedIn(r)
	if !ok {
		s.renderNotice(w, r, http.StatusForbidden, "Sign in again", OIDCSessionMoved)
		return
	}
	next := accountPath
	if v := r.PostFormValue("next"); v != "" {
		next = safeReturnTo(v)
	}
	s.beginOIDC(w, r, oidcFlow{purpose: oidcConfirm, next: next, uid: requestOwner(r.Context()), sessionID: creds.claims.SessionID})
}

// oidcFinishSignedIn completes a link or a confirm: the callback must arrive
// on the session that started it.
func (s *Server) oidcFinishSignedIn(w http.ResponseWriter, r *http.Request, fl *oidcFlow, res oidcResult, refuse func(int, string)) {
	ctx := r.Context()
	sess, err := s.resolveGoTrueSession(r)
	if err != nil || sess.user.ID != fl.uid || sess.claims.SessionID != fl.sessionID {
		refuse(http.StatusForbidden, OIDCSessionMoved)
		return
	}
	if sess.refreshed != nil {
		s.setGoTrueCookies(w, *sess.refreshed)
	}
	issuer, subject := s.oidc.Provider.Issuer(), res.claims.Subject
	by := users.Actor{UserID: fl.uid, Via: authz.ViaSession}
	if fl.purpose == oidcConfirm {
		idn, err := s.oidc.Store.IdentityBySubject(ctx, issuer, subject)
		if err != nil || idn.UserID != fl.uid {
			refuse(http.StatusForbidden, OIDCNotLinked)
			return
		}
		s.oidcStoreSignIn(ctx, idn, res)
		s.oidc.stepups.record(sess.claims.SessionID, oidcStepUp{at: providerAuthTime(res.claims, s.gt.now())}, s.gt.now())
		s.oidcAudit(ctx, by, "oidc.confirm", fl.uid, map[string]any{"subject": subject})
		http.Redirect(w, r, safeReturnTo(fl.next), http.StatusSeeOther)
		return
	}
	idn, err := s.oidc.Store.LinkIdentity(ctx, by, fl.uid, users.NewIdentity{Issuer: issuer, Subject: subject,
		Username: res.info.PreferredUsername, Seal: s.oidcSealFor(issuer, subject, res.tokens.RefreshToken)})
	switch {
	case errors.Is(err, users.ErrIdentityTaken):
		refuse(http.StatusConflict, OIDCLinkTaken)
		return
	case errors.Is(err, users.ErrAlreadyLinked):
		refuse(http.StatusConflict, OIDCAlreadyLinked)
		return
	case err != nil:
		s.logger.Printf("oidc: linking user %d: %v", fl.uid, err)
		refuse(http.StatusServiceUnavailable, OIDCUnavailable)
		return
	}
	s.logger.Printf("oidc: user %d linked a sign-in (link %d)", fl.uid, idn.ID)
	http.Redirect(w, r, accountPath+"?oidc=linked", http.StatusSeeOther)
}

// handleAdminOIDCUnlink is an admin removing user {id}'s link (operator
// decision: no self-service unlink): it needs the acting admin's fresh sign-in,
// removes the row (audited as that admin) and revokes its refresh token at the
// provider. ⚠ An account a first sign-in created has no other way in until it
// gets a password reset link or a passkey; the page says so beside the button.
func (s *Server) handleAdminOIDCUnlink(w http.ResponseWriter, r *http.Request) {
	if s.oidcRefusal(w, r) {
		return
	}
	u, ok := s.adminUserTarget(w, r)
	if !ok {
		return
	}
	// The acting admin's fresh sign-in: the route is a freshGate.
	idn, err := s.oidc.Store.UnlinkIdentity(r.Context(), actorOf(r), u.ID, s.oidc.Provider.Issuer())
	if errors.Is(err, users.ErrNotFound) {
		http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.logger.Printf("oidc: admin unlinking user %d: %v", u.ID, err)
		s.renderAdminUsers(w, r, http.StatusInternalServerError, "The sign-in link could not be removed. Try again.", "")
		return
	}
	s.oidcRevokeStored(r.Context(), idn)
	s.logger.Printf("oidc: user %d's sign-in link %d removed by admin %d", u.ID, idn.ID, requestOwner(r.Context()))
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

// oidcRevokeStored revokes a removed link's refresh token at the provider,
// best effort.
func (s *Server) oidcRevokeStored(ctx context.Context, idn users.Identity) {
	rt, err := s.oidc.Sealer.Open(idn.UserID, idn.Issuer, idn.Subject, idn.RefreshSealed)
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.oidc.Provider.Revoke(rctx, rt); err != nil {
		s.logger.Printf("oidc: revoking link %d's refresh token: %v", idn.ID, err)
	}
}

// adminOIDCHTML is a user's single sign-on line on /admin/users: whether they
// are linked, and Remove link. "" when single sign-on is off or they are not.
func (s *Server) adminOIDCHTML(r *http.Request, u users.User) string {
	if !s.oidcServed() {
		return ""
	}
	idn, err := s.oidc.Store.IdentityOf(r.Context(), u.ID, s.oidc.Provider.Issuer())
	if err != nil {
		return ""
	}
	id := strconv.FormatInt(u.ID, 10)
	warn := ""
	if idn.CreatedUser {
		warn = ` <span class="text-xs text-muted">(made by this sign-in: give them a reset link or a passkey first)</span>`
	}
	return `<form method="POST" action="/admin/users/` + id + adminOIDCUnlinkPathSuffix + `" data-step-up-form data-step-up-why="` +
		html.EscapeString(OIDCUnlinkWhy()) + `"><button type="submit" id="admin-oidc-unlink-` + id + `" class="` + adminQuiet + `">Remove ` +
		html.EscapeString(s.oidc.Label) + ` link</button>` + warn + `</form>`
}

// --- the pages ------------------------------------------------------------------

// oidcSignInHTML is the sign-in page's button, "" when single sign-on is off.
// A plain link: the provider's page is a top-level navigation (in the Android
// app's WebView it opens outside the app, which is why the app signs in with
// "Sign in with the muster app" instead: docs/auth.md).
func (s *Server) oidcSignInHTML(next string) string {
	if !s.oidcServed() {
		return ""
	}
	href := oidcStartHref(next)
	return `<section class="mt-4 flex flex-col gap-2"><a id="oidc-signin" href="` + html.EscapeString(href) +
		`" class="press inline-flex min-h-[44px] w-full items-center justify-center rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Sign in with ` +
		html.EscapeString(s.oidc.Label) + `</a></section>`
}

// OIDCLinkWhy and OIDCUnlinkWhy are the confirm dialog's sentences.
func OIDCLinkWhy() string {
	return "Linking a sign-in needs a sign-in from the last " + stepup.WindowText() + "."
}

func OIDCUnlinkWhy() string {
	return "Removing a user's sign-in link needs a sign-in from the last " + stepup.WindowText() + "."
}

// accountOIDCSection is Account's single sign-on card: Link, or the linked
// account with Confirm (an admin removes a link). "" when single sign-on is
// off.
func (s *Server) accountOIDCSection(r *http.Request) string {
	if !s.oidcServed() {
		return ""
	}
	uid := requestOwner(r.Context())
	label := html.EscapeString(s.oidc.Label)
	note := ""
	switch r.URL.Query().Get("oidc") {
	case "linked":
		note = `<p class="text-sm font-semibold text-fg" role="status">Linked. You can now sign in with ` + label + `.</p>`
	}
	btn := `class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge"`
	body := ""
	idn, err := s.oidc.Store.IdentityOf(r.Context(), uid, s.oidc.Provider.Issuer())
	switch {
	case err == nil:
		who := ""
		if idn.Username != "" {
			who = ` as <span class="font-semibold text-fg">` + html.EscapeString(idn.Username) + `</span>`
		}
		body = `<p class="text-sm text-fg2" id="account-oidc-linked">Linked to ` + label + who + `.</p>
<form method="POST" action="` + accountOIDCConfirmPath + `"><button type="submit" id="account-oidc-confirm" ` + btn + `>Confirm it's you with ` + label + `</button></form>
`
		body += `<p class="text-xs text-muted">To remove this link, ask an admin.</p>`
	case errors.Is(err, users.ErrNotFound):
		body = `<p class="text-sm text-fg2">Sign in to this muster with your ` + label + ` account.</p>
<form method="POST" action="` + accountOIDCLinkPath + `" data-step-up-form data-step-up-why="` + html.EscapeString(OIDCLinkWhy()) + `"><button type="submit" id="account-oidc-link" ` + btn + `>Link ` + label + `</button></form>`
	default:
		s.logger.Printf("oidc: account page: %v", err)
		body = `<p class="text-sm text-fg2">Could not read your ` + label + ` link right now.</p>`
	}
	return `<section id="account-oidc" data-settings-card class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h2 class="text-balance text-base font-semibold text-fg">` + label + `</h2>
` + note + body + `
</section>` + s.stepUpFormsHTML(r, OIDCLinkWhy())
}

// oidcStepUpOffer is the confirm dialog's "Confirm with <provider>" for the
// request's user, or "" (off, or no link).
func (s *Server) oidcStepUpOffer(r *http.Request) (path, label string) {
	if !s.oidcServed() {
		return "", ""
	}
	p, ok := authz.From(r.Context())
	if !ok || p.Via != authz.ViaSession {
		return "", ""
	}
	if _, err := s.oidc.Store.IdentityOf(r.Context(), p.UserID, s.oidc.Provider.Issuer()); err != nil {
		return "", ""
	}
	return accountOIDCConfirmPath, s.oidc.Label
}

// --- the role re-check ------------------------------------------------------------

// RunOIDCRecheck re-checks every due link (OIDCRecheckAge), at boot and every
// interval, until ctx ends. It returns at once when single sign-on is off.
func (s *Server) RunOIDCRecheck(ctx context.Context, interval time.Duration) {
	if !s.oidcServed() {
		return
	}
	s.oidcRecheckPass(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.oidcRecheckPass(ctx)
		}
	}
}

// oidcRecheckPass re-checks the due links, a batch at a time, and returns how
// many it checked.
func (s *Server) oidcRecheckPass(ctx context.Context) int {
	n := 0
	for ctx.Err() == nil {
		due, err := s.oidc.Store.IdentitiesDue(ctx, s.oidc.Provider.Issuer(), s.gt.now().Add(-OIDCRecheckAge), oidcRecheckBatch)
		if err != nil {
			s.logger.Printf("oidc: re-check: listing due links: %v", err)
			return n
		}
		for _, idn := range due {
			if s.oidcRecheck(ctx, idn) != "" {
				n++
			}
		}
		if len(due) < oidcRecheckBatch {
			return n
		}
	}
	return n
}

// oidcRecheck re-checks one link and returns what it found ("" when another
// re-check had claimed it): "ok", a disable reason, or "failed".
func (s *Server) oidcRecheck(ctx context.Context, due users.Identity) string {
	unlock := s.oidc.checking.lock(strconv.FormatInt(due.ID, 10))
	defer unlock()
	now := s.gt.now()
	idn, claimed, err := s.oidc.Store.ClaimIdentityCheck(ctx, due.ID, now.Add(-OIDCRecheckAge))
	if err != nil {
		s.logger.Printf("oidc: re-check: claiming link %d: %v", due.ID, err)
		return ""
	}
	if !claimed {
		return ""
	}
	var sealed []byte
	record := func(ok bool, reason string) {
		if err := s.oidc.Store.RecordIdentityCheck(ctx, idn.ID, ok, sealed, reason); err != nil {
			s.logger.Printf("oidc: re-check: recording link %d: %v", idn.ID, err)
		}
	}
	// failed is a re-check that learned nothing about the account: counted,
	// and a disable only once the last good check is older than the grace.
	failed := func(reason string) string {
		record(false, reason)
		if now.Sub(idn.LastOKAt) > OIDCRecheckGrace {
			s.oidcLoseAccess(ctx, idn, OIDCDisableCheckFailures, reason)
			return OIDCDisableCheckFailures
		}
		s.logger.Printf("oidc: re-check of user %d failed (%s); within the grace", idn.UserID, reason)
		return "failed"
	}
	disable := func(reason, detail string) string {
		record(false, detail)
		s.oidcLoseAccess(ctx, idn, reason, detail)
		return reason
	}
	rt, err := s.oidc.Sealer.Open(idn.UserID, idn.Issuer, idn.Subject, idn.RefreshSealed)
	if err != nil {
		return failed("the stored refresh token does not open")
	}
	p := s.oidc.Provider
	tok, err := p.Refresh(ctx, rt)
	if err != nil {
		return failed(err.Error())
	}
	if tok.RefreshToken != "" {
		// Rotated: the new one is kept whatever else this check finds.
		if sealed, err = s.oidc.Sealer.Seal(idn.UserID, idn.Issuer, idn.Subject, tok.RefreshToken); err != nil {
			sealed = nil
			s.logger.Printf("oidc: re-check: sealing link %d's rotated refresh token: %v", idn.ID, err)
		}
	}
	info, err := p.UserInfo(ctx, tok.AccessToken)
	switch {
	case errors.Is(err, oidc.ErrUserInfoRefused):
		return disable(OIDCDisableRefused, "the provider refused the account")
	case err != nil:
		return failed(err.Error())
	case info.Subject != idn.Subject:
		return disable(OIDCDisableSubject, "userinfo named another subject")
	case !info.HasRole(s.oidc.RolesClaim, s.oidc.RequiredRole):
		return disable(OIDCDisableRoleLost, "the account no longer has the required role")
	}
	record(true, "")
	return "ok"
}

// oidcLoseAccess is what a failed re-check does to a link's user (operator
// decision, "cut SSO only"), one of two branches, audited as which ran:
//
//   - oidc.cut: the account has a way in of its OWN — it predates its link
//     (it was linked from Account, so it signed in with its password or
//     passkey first), or a first sign-in made it and it has since added a
//     passkey. Single sign-on is cut and the account is left enabled: every
//     session is signed out (GoTrue's refresh side, this process's access
//     tokens and every open stream and terminal, the paired phones and the
//     queued messages: what Sign out everywhere does), the link is removed and
//     its refresh token revoked at the provider. Its password and passkeys
//     still sign it in — an admin's included.
//   - oidc.disable: the account was made by a first sign-in and has no other
//     credential (its GoTrue password is random and nobody knows it), so the
//     link was its only way in: it is DISABLED through the admin's own path
//     (DisableUserAs). 🔴 A passkey count GoTrue cannot answer is read as
//     none — the disable — because the provider has just said this person
//     should not get in.
//
// It returns the branch's audit action.
func (s *Server) oidcLoseAccess(ctx context.Context, idn users.Identity, reason, detail string) string {
	by := users.Actor{Via: "oidc"}
	d := map[string]any{"reason": reason, "detail": detail, "subject": idn.Subject}
	if s.oidcHasOwnCredential(ctx, idn) {
		err := s.oidcCut(ctx, by, idn)
		if err != nil {
			d["error"] = err.Error()
		}
		s.oidcAudit(ctx, by, "oidc.cut", idn.UserID, d)
		s.logger.Printf("oidc: cut user %d's single sign-on (%s: %s); the account stays enabled; err=%v", idn.UserID, reason, detail, err)
		return "oidc.cut"
	}
	err := s.DisableUserAs(ctx, by, idn.UserID, true)
	if err != nil {
		d["error"] = err.Error()
	}
	s.oidcAudit(ctx, by, "oidc.disable", idn.UserID, d)
	s.logger.Printf("oidc: disabled user %d (%s: %s) err=%v", idn.UserID, reason, detail, err)
	return "oidc.disable"
}

// oidcPasswordSet records that uid has set a password of their own (a reset
// link redeemed): their link is no longer their only way in. Logged, never
// fatal: the reset itself has succeeded.
//
// It is recorded while single sign-on is OFF too (through the account store),
// so a link kept from before does not read as the only way in once it is
// turned back on.
func (s *Server) oidcPasswordSet(ctx context.Context, uid int64) {
	type passwordSetter interface {
		IdentitiesPasswordSet(ctx context.Context, uid int64) error
	}
	var st passwordSetter
	switch {
	case s.oidc != nil:
		st = s.oidc.Store
	case s.gt != nil:
		st, _ = s.gt.Accounts.(passwordSetter)
	}
	if st == nil {
		return
	}
	if err := st.IdentitiesPasswordSet(context.WithoutCancel(ctx), uid); err != nil {
		s.logger.Printf("oidc: recording user %d's new password on their links: %v", uid, err)
	}
}

// oidcHasOwnCredential: the link's user can sign in without it (see
// oidcLoseAccess). A link a first sign-in made stops counting as the only
// way in once the user sets a password through a reset link
// (oidcPasswordSet); otherwise a passkey is the other credential.
func (s *Server) oidcHasOwnCredential(ctx context.Context, idn users.Identity) bool {
	if !idn.CreatedUser {
		return true
	}
	u, err := s.gt.Users.ByID(ctx, idn.UserID)
	if err != nil || u.GotrueSub == "" {
		return false
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	list, err := s.gt.Client.AdminPasskeys(pctx, "muster-server", u.GotrueSub)
	if err != nil {
		s.logger.Printf("oidc: counting user %d's passkeys: %v (read as none)", idn.UserID, err)
		return false
	}
	return len(list) > 0
}

// oidcCut signs idn's user out everywhere and removes the link.
func (s *Server) oidcCut(ctx context.Context, by users.Actor, idn users.Identity) error {
	u, err := s.gt.Users.ByID(ctx, idn.UserID)
	if err != nil {
		return err
	}
	var errs []error
	if u.GotrueSub != "" {
		if err := s.gt.Client.AdminSignOutEverywhere(ctx, "muster-server", u.GotrueSub); err != nil {
			errs = append(errs, err)
		}
		s.gt.revoke(u.ID, gotrue.Claims{Subject: u.GotrueSub}, gotrue.ScopeGlobal)
	}
	if err := s.signedOutEverywhere(ctx, u.ID); err != nil {
		errs = append(errs, err)
	}
	gone, err := s.oidc.Store.UnlinkIdentity(ctx, by, u.ID, idn.Issuer)
	if err != nil {
		errs = append(errs, err)
	} else {
		s.oidcRevokeStored(ctx, gone)
	}
	return errors.Join(errs...)
}
