package api

// --- passkeys: GoTrue v2.197.0's native WebAuthn, proxied by muster ----------
//
// The password stays mandatory; a passkey is a second way IN, added on top.
//
//   - Sign-in (usernameless): POST /auth/passkey/options → the browser's
//     navigator.credentials.get → POST /auth/passkey/verify. A verified
//     passkey yields a gotrue.Session, admitted exactly like a password
//     sign-in (admitFreshSession: a muster user, not disabled) and stored in
//     the same two cookies — so the session cutoff, sign-out-everywhere, the
//     disable sweep and refresh all apply to a passkey session unchanged.
//   - Account: GET /account/passkeys lists them; options/verify add one;
//     /{id}/delete removes one. Adding is a STEP-UP action with its OWN,
//     shorter, fixed window: a sign-in within stepup.CredentialMaxAge (5
//     minutes — NOT the configurable window typing into a mirrored session
//     uses; a new credential outlives the session that mints it), else the
//     password is asked again through the shared POST /auth/confirm
//     (stepup.go).
//   - Admin: /admin/users/{id}/passkeys/delete removes all of a user's.
//   - A password reset removes all of the user's (login_invite.go).
//
// 🔴 THE BROWSER NEVER TALKS TO GoTrue, here as everywhere: every route is on
// muster, every GoTrue call is server-side and carries X-Muster-Client-IP.
// Every route is BROWSER-LISTENER ONLY and every POST must be same-origin.
//
// 🔴 USER VERIFICATION IS muster's CHECK (gotrue/webauthn.go): GoTrue accepts a
// credential without UV; muster refuses one before forwarding it.

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

const (
	passkeySignInOptionsPath = "/auth/passkey/options"
	passkeySignInVerifyPath  = "/auth/passkey/verify"
	accountPasskeysPath      = "/account/passkeys"

	// passkeyMetaKey is the GoTrue app_metadata key under which muster records
	// each passkey's backup flags at registration: GoTrue stores them but its
	// API does not return them, and app_metadata is admin-writable only.
	passkeyMetaKey = "muster_passkeys"

	// passkeyBodyLimit bounds a passkey request body. A WebAuthn credential
	// is a few KB; an attestation with a certificate chain stays well under.
	passkeyBodyLimit = 64 << 10

	// passkeySettingsTTL is how long GoTrue's passkeys_enabled is believed.
	passkeySettingsTTL = 30 * time.Second
)

// The refusals a passkey route answers with. Each is shown to the person.
const (
	PasskeysOffRefusal     = "Passkeys are not enabled on this server."
	PasskeyNoUVRefusal     = "That passkey did not verify you (no PIN, fingerprint, face or device unlock). Use a passkey that asks for one."
	PasskeyRejectedRefusal = "That passkey was not accepted."
	PasskeyUnreadable      = "That passkey response could not be read."
	PasskeyReauthRequired  = "reauth_required"
)

// passkeyGate caches GoTrue's passkeys_enabled: GoTrue is the one source of
// truth (GOTRUE_PASSKEY_ENABLED), so muster needs no setting of its own that
// could disagree with it.
type passkeyGate struct {
	mu sync.Mutex
	at time.Time
	on bool
}

// passkeysOn reports whether GoTrue has passkeys enabled, read through a
// passkeySettingsTTL cache. An unreadable /settings is "off" and not cached.
func (g *gotrueState) passkeysOn(ctx context.Context) bool {
	now := g.now()
	g.pk.mu.Lock()
	if !g.pk.at.IsZero() && now.Sub(g.pk.at) < passkeySettingsTTL {
		on := g.pk.on
		g.pk.mu.Unlock()
		return on
	}
	g.pk.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, gotrue.SettingsTimeout)
	defer cancel()
	st, err := g.Client.Settings(cctx, "muster-server")
	if err != nil {
		if g.logger != nil {
			g.logger.Printf("passkeys: could not read GoTrue /settings (treating passkeys as off): %v", err)
		}
		return false
	}
	g.pk.mu.Lock()
	g.pk.at, g.pk.on = now, st.PasskeysEnabled
	g.pk.mu.Unlock()
	return st.PasskeysEnabled
}

// passkeysServed reports whether this server offers passkeys at all: gotrue
// mode, GoTrue wired, and GoTrue saying passkeys are on.
func (s *Server) passkeysServed(ctx context.Context) bool {
	return s.auth.goTrueMode() && s.gt != nil && s.gt.passkeysOn(ctx)
}

func (s *Server) registerPasskeyRoutes(mux Mux) {
	mux.HandleFunc("POST /auth/passkey/options", s.handlePasskeySignInOptions)
	mux.HandleFunc("POST /auth/passkey/verify", s.handlePasskeySignInVerify)
	mux.HandleFunc("GET /account/passkeys", s.requireSession(s.handleAccountPasskeys))
	mux.HandleFunc("POST /account/passkeys/options", s.requireSession(s.handlePasskeyAddOptions))
	mux.HandleFunc("POST /account/passkeys/verify", s.requireSession(s.handlePasskeyAddVerify))
	// The enrolment gate's proofs (passkey_enrol.go).
	mux.HandleFunc("POST /account/passkeys/proof/options", s.requireSession(s.handlePasskeyProofOptions))
	mux.HandleFunc("POST /account/passkeys/proof/verify", s.requireSession(s.handlePasskeyProofVerify))
	mux.HandleFunc("POST /account/passkeys/proof/phone", s.requireSession(s.handlePasskeyProofPhone))
	mux.HandleFunc("GET /account/passkeys/proof/status", s.requireSession(s.handlePasskeyProofStatus))
	mux.HandleFunc("POST /account/passkeys/{id}/delete", s.requireSession(s.handlePasskeyDelete))
}

// readPasskeyBody decodes a bounded JSON body into v.
func readPasskeyBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyLimit)
	return json.NewDecoder(r.Body).Decode(v) == nil
}

// --- sign-in ------------------------------------------------------------------

// passkeySignInRefusal answers (and returns true) when this request may not use
// the passkey sign-in: the machine listener, a non-gotrue server, a
// cross-origin POST, or passkeys off in GoTrue.
func (s *Server) passkeySignInRefusal(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case !viaBrowserListener(r):
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": OffBrowserListenerRefusal})
	case !s.isSameOrigin(r):
		s.refuseCrossOrigin(w, r)
	case !s.passkeysServed(r.Context()):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": PasskeysOffRefusal})
	default:
		return false
	}
	return true
}

// writeGoTrueRefusal maps a GoTrue error on a passkey call to an answer.
func (s *Server) writeGoTrueRefusal(w http.ResponseWriter, what string, err error, clientMsg string) {
	var ae *gotrue.APIError
	switch {
	case errors.As(err, &ae) && ae.Status == http.StatusTooManyRequests:
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Too many attempts. Wait a few minutes and try again."})
	case gotrue.IsClientError(err):
		s.logger.Printf("passkeys: GoTrue refused %s: %v", what, err)
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": clientMsg})
	default:
		s.logger.Printf("passkeys: GoTrue %s failed: %v", what, err)
		s.writeJSON(w, http.StatusBadGateway, map[string]any{"error": "Sign-in is unavailable right now. Try again shortly."})
	}
}

// passkeyChallengeCap / passkeyChallengeWindow bound the sign-in challenges
// muster remembers having issued (Server.passkeyChallenges).
//
// 🔴 NO PER-ADDRESS REFUSAL OF OPTIONS, AND WHY. The sign-in page fetches a
// challenge on every load: autofill (conditional mediation) needs one at once,
// and the button must reach WebAuthn with no network between the tap and the
// prompt or iOS drops the gesture (passkeySignInJS). A per-address cap on
// options was therefore spent by page views, so an office or carrier NAT —
// or anyone sharing its address — could block every passkey sign-in there.
// Instead:
//   - options are never refused by muster. What one client can make GoTrue
//     mint is bounded by GoTrue's own per-address limit, which is per real
//     client because gotrue mode requires a declared client topology
//     (internal/cmd/server validateClientTopology);
//   - muster records each challenge it issued in ONE global table, capped at
//     passkeyChallengeCap, the oldest evicted — memory is bounded and no
//     address can be refused;
//   - a verify must name a challenge in that table, used once: one muster
//     never issued, already used, or evicted is refused WITHOUT asking GoTrue
//     (PasskeyChallengeGone), so a flood of junk verifies costs no GoTrue call.
//
// The cost, stated: a flood minting more than passkeyChallengeCap challenges
// within one person's ceremony evicts theirs, and their verify asks them to
// try again (a fresh challenge). That needs the flood spread over many
// addresses, past GoTrue's per-address limit.
const (
	passkeyChallengeCap    = 8192
	passkeyChallengeWindow = 15 * time.Minute
)

// reproofRateKey is the rate-limit key a SIGNED-IN passkey re-proof sends
// GoTrue in place of the client address: the step-up confirm
// (handleStepUpPasskeyOptions), a card decision
// (handleStepUpCardPasskeyOptions) and the enrolment proof
// (handlePasskeyProofOptions). It never parses as an address.
//
// 🔴 WHY THE USER, NOT THE ADDRESS. GoTrue v2.197.0 limits exactly one passkey
// route, POST /passkeys/authentication/options (its PasskeyAuthentication
// limiter: GOTRUE_RATE_LIMIT_PASSKEY per 5 minutes, burst 30), keyed on the
// first value of GOTRUE_RATE_LIMIT_HEADER — X-Muster-Client-IP, which this
// client sets on every call. The anonymous sign-in page and the signed-in
// re-proofs all mint challenges there. Keyed on the address, anonymous
// prompts from an address (one attacker, or everyone behind a shared NAT)
// emptied that address's bucket and every signed-in passkey re-proof there
// was refused (TestAnonymousPromptsCannotExhaustASignedInReProof). Keyed on
// the user, a re-proof draws on its own bucket, which nobody anonymous can
// reach.
//
// ⚠ STILL BOUNDED. A held (or stolen) session gets that user's bucket — 30 at
// once and GOTRUE_RATE_LIMIT_PASSKEY per 5 minutes — and no more, whatever
// address it comes from: one per user, not one per address it can rotate
// through. A re-proof's VERIFY is not limited by GoTrue at all (no limiter on
// /passkeys/authentication/verify); muster's step-up count bounds it
// (signinLimiter.reserveStepUp), as it does a password confirm. The anonymous
// sign-in options stay on the client address (handlePasskeySignInOptions),
// which GoTrue limits only when GOTRUE_RATE_LIMIT_HEADER is set
// (docs/auth.md#sign-in-throttling).
func reproofRateKey(uid int64) string { return "muster-user-" + strconv.FormatInt(uid, 10) }

// PasskeyChallengeGone answers a verify naming a challenge muster does not
// hold (never issued, used, or evicted).
const PasskeyChallengeGone = "That passkey prompt has expired. Try again."

func (s *Server) handlePasskeySignInOptions(w http.ResponseWriter, r *http.Request) {
	if s.passkeySignInRefusal(w, r) {
		return
	}
	o, err := s.gt.Client.PasskeySignInOptions(r.Context(), clientIP(r))
	if err != nil {
		s.writeGoTrueRefusal(w, "sign-in options", err, PasskeysOffRefusal)
		return
	}
	opts, err := gotrue.RequireUserVerification(o.Options, false)
	if err != nil {
		s.writeGoTrueRefusal(w, "sign-in options", err, PasskeysOffRefusal)
		return
	}
	s.gt.noteRPID(opts)
	s.passkeyChallenges.add(o.ChallengeID, s.gt.now(), passkeyChallengeWindow)
	s.writeJSON(w, http.StatusOK, map[string]any{"challenge_id": o.ChallengeID, "options": json.RawMessage(opts)})
}

func (s *Server) handlePasskeySignInVerify(w http.ResponseWriter, r *http.Request) {
	if s.passkeySignInRefusal(w, r) {
		return
	}
	var body struct {
		ChallengeID string          `json:"challenge_id"`
		Credential  json.RawMessage `json:"credential"`
		Next        string          `json:"next"`
	}
	if !readPasskeyBody(w, r, &body) || body.ChallengeID == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PasskeyUnreadable})
		return
	}
	// The challenge must be one this muster issued and still holds; it is used
	// once (passkeyChallengeCap's comment).
	if s.passkeyChallenges.count(body.ChallengeID, s.gt.now(), passkeyChallengeWindow) == 0 {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PasskeyChallengeGone})
		return
	}
	s.passkeyChallenges.forget(body.ChallengeID)
	ip := clientIP(r)
	// The ADDRESS side of the sign-in limiter: a passkey assertion names no
	// account muster can key on before GoTrue answers (the user is in the
	// signed userHandle), so it is throttled per client address, reserved
	// before GoTrue is asked like every sign-in (signinLimiter).
	ticket, ok := s.gt.signin.reserve(signinAccount{}, ip, s.gt.now())
	if !ok {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Too many attempts. Wait a few minutes and try again."})
		return
	}
	outcome := outcomeUnjudged
	defer func() { s.gt.signin.settle(ticket, outcome) }()
	flags, canonical, err := gotrue.CanonicalAssertion(body.Credential)
	if err != nil {
		outcome = outcomeFailed
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PasskeyUnreadable})
		return
	}
	// 🔴 THE UV GUARD. Refused BEFORE GoTrue sees it (see gotrue/webauthn.go).
	if !flags.UserPresent || !flags.UserVerified {
		outcome = outcomeFailed
		s.logger.Printf("passkeys: refused a sign-in assertion without user verification from %s", ip)
		if ticket.addrOver {
			s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Too many attempts. Wait a few minutes and try again."})
			return
		}
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PasskeyNoUVRefusal})
		return
	}
	credID, handle, _ := gotrue.AssertionIdentity(canonical)
	sess, err := s.gt.Client.PasskeySignInVerify(r.Context(), ip, body.ChallengeID, canonical)
	if err != nil {
		if gotrue.IsClientError(err) && !isStatus(err, http.StatusTooManyRequests) {
			outcome = outcomeFailed
			if ticket.addrOver { // judged and wrong, from an address past its failure limit
				s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Too many attempts. Wait a few minutes and try again."})
				return
			}
		}
		// A refusal of a credential muster can show is not this account's says
		// so, and lets the page tell the password manager to stop offering it
		// (signalUnknownCredential; passkey_signal.go). Only GoTrue's
		// verification failure is asked about: a 429, a ban or an outage is not
		// about the credential.
		var ae *gotrue.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusBadRequest && ae.Code == "webauthn_verification_failed" &&
			s.credentialUnknown(r.Context(), ip, credID, handle) {
			s.logger.Printf("passkeys: refused a sign-in with a credential that is not registered (from %s)", ip)
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PasskeyUnknownRefusal, "credential_unknown": true})
			return
		}
		s.writeGoTrueRefusal(w, "a passkey sign-in", err, PasskeyRejectedRefusal)
		return
	}
	u, problem, code := s.admitFreshSession(r.Context(), sess)
	if problem != "" {
		if code != http.StatusInternalServerError {
			outcome = outcomeFailed
			// GoTrue issued a session muster will not honour (no muster
			// account): end it there too rather than leave it live.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			_ = s.gt.Client.Logout(ctx, ip, sess.AccessToken, gotrue.ScopeLocal)
			cancel()
		}
		s.writeJSON(w, code, map[string]any{"error": problem})
		return
	}
	outcome = outcomeSucceeded
	s.setGoTrueCookies(w, sess)
	s.setGoTrueKnownDevice(w, u.ID)
	s.backfillCredentialID(r.Context(), ip, u.GotrueSub, credID)
	// The account has a passkey: marked (migration 0189), which closes the
	// gap SQL could not backfill (passkeys live in GoTrue).
	_ = s.markStrongFactor(r.Context(), u.ID)
	s.logger.Printf("login: user %d signed in with a passkey", u.ID)
	s.writeJSON(w, http.StatusOK, map[string]any{"redirect": safeReturnTo(body.Next)})
}

func isStatus(err error, code int) bool {
	var ae *gotrue.APIError
	return errors.As(err, &ae) && ae.Status == code
}

// --- the account side -----------------------------------------------------------

// passkeyAccountCreds returns the request's GoTrue session for an account
// passkey route, or answers and returns false: passkeys off, no GoTrue session
// on the request, or a cross-origin write.
func (s *Server) passkeyAccountCreds(w http.ResponseWriter, r *http.Request) (gotrueCreds, bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.isSameOrigin(r) {
		s.refuseCrossOrigin(w, r)
		return gotrueCreds{}, false
	}
	creds, ok := gotrueCredsFrom(r.Context())
	if !ok || !s.passkeysServed(r.Context()) {
		if isDocumentNavigation(r) {
			s.renderNotice(w, r, http.StatusNotFound, "Passkeys are not available", PasskeysOffRefusal)
		} else {
			s.writeJSON(w, http.StatusNotFound, map[string]any{"error": PasskeysOffRefusal})
		}
		return gotrueCreds{}, false
	}
	return creds, true
}

// passkeyFlags reads the backup flags muster recorded for sub's passkeys.
// Best effort: an unreadable record shows no flag, it does not fail the page.
func (s *Server) passkeyFlags(ctx context.Context, sub string) map[string]map[string]any {
	md, err := s.gt.Client.AdminAppMetadata(ctx, "muster-server", sub)
	if err != nil {
		s.logger.Printf("passkeys: could not read the recorded passkey flags: %v", err)
		return nil
	}
	raw, _ := md[passkeyMetaKey].(map[string]any)
	out := map[string]map[string]any{}
	for id, v := range raw {
		if m, ok := v.(map[string]any); ok {
			out[id] = m
		}
	}
	return out
}

// setPasskeyFlag records (flags non-nil) or forgets (nil) one passkey's
// backup flags; with id "" it forgets them all. Best effort, logged.
func (s *Server) setPasskeyFlag(ctx context.Context, sub, id string, flags map[string]any) {
	// Whether the account has a passkey is cached for its step-up cards
	// (stepup_web_confirm.go); a passkey added or removed changes it now.
	s.stepUpCards.forget(sub)
	// One writer of this account's records at a time (keyedLocks).
	defer s.passkeyMeta.lock(sub)()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if id == "" {
		if err := s.gt.Client.AdminSetAppMetadata(ctx, "muster-server", sub, passkeyMetaKey, nil); err != nil {
			s.logger.Printf("passkeys: could not clear the recorded passkey flags: %v", err)
		}
		return
	}
	// 🔴 NEVER WRITE OVER RECORDS THAT COULD NOT BE READ: the write replaces
	// every passkey's record, and a passkey whose record is lost reads as one
	// that predates the enrolment rule — one that may decide step-up cards
	// (passkey_enrol.go). A failed read writes nothing.
	all, err := s.passkeyRecords(ctx, sub)
	if err != nil {
		s.logger.Printf("passkeys: could not read the recorded passkey flags, so none were written: %v", err)
		return
	}
	if flags == nil {
		delete(all, id)
	} else {
		all[id] = flags
	}
	if err := s.gt.Client.AdminSetAppMetadata(ctx, "muster-server", sub, passkeyMetaKey, all); err != nil {
		s.logger.Printf("passkeys: could not record the passkey flags: %v", err)
	}
}

func (s *Server) handleAccountPasskeys(w http.ResponseWriter, r *http.Request) {
	creds, ok := s.passkeyAccountCreds(w, r)
	if !ok {
		return
	}
	s.renderAccountPasskeys(w, r, http.StatusOK, creds, "")
}

func (s *Server) renderAccountPasskeys(w http.ResponseWriter, r *http.Request, code int, creds gotrueCreds, problem string) {
	ctx := r.Context()
	var list []gotrue.Passkey
	err := s.asGoTrueUser(w, r, &creds, func(accessToken string) (err error) {
		list, err = s.gt.Client.Passkeys(ctx, clientIP(r), accessToken)
		return err
	})
	if s.answerUserTokenRefreshFailure(w, r, err) {
		return
	}
	if err != nil {
		s.logger.Printf("passkeys: list: %v", err)
		s.renderNotice(w, r, http.StatusBadGateway, "Passkeys could not be loaded", "Try again in a moment.")
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	flags := s.passkeyFlags(ctx, creds.claims.Subject)
	var b strings.Builder
	if r.URL.Query().Get("welcome") == "1" {
		b.WriteString(`<p class="text-sm font-semibold text-fg" role="status" id="passkey-welcome">Your account is ready. Add a passkey on this device to sign in next time without typing your password.</p>`)
	}
	b.WriteString(problemNode(problem))
	b.WriteString(`<p class="text-sm text-fg2">A passkey signs you in with this device's fingerprint, face, PIN or screen lock. Your password keeps working.</p>`)
	b.WriteString(`<ul class="flex flex-col gap-3" id="passkey-list">`)
	if len(list) == 0 {
		b.WriteString(`<li class="text-sm text-fg2" id="passkey-none">No passkeys yet.</li>`)
	}
	for _, p := range list {
		name := p.FriendlyName
		if name == "" {
			name = "Passkey"
		}
		used := "never used"
		if p.LastUsedAt != nil {
			used = "last used " + fmtTime(*p.LastUsedAt)
		}
		syncNote := ""
		if f, ok := flags[p.ID]; ok {
			if bs, _ := f["synced"].(bool); bs {
				syncNote = `<span data-passkey-synced="true">synced</span> · `
			} else {
				syncNote = `<span data-passkey-synced="false">this device only</span> · `
			}
		}
		b.WriteString(`<li class="flex flex-col gap-2 rounded-lg border border-line px-3 py-3" data-passkey-id="` + html.EscapeString(p.ID) + `">
<span class="font-semibold text-fg" data-passkey-name>` + html.EscapeString(name) + `</span>
<span class="text-xs text-fg2">` + syncNote + `added ` + fmtTime(p.CreatedAt) + ` · ` + used + `</span>
<form method="POST" action="` + accountPasskeysPath + `/` + html.EscapeString(p.ID) + `/delete"><button type="submit" class="` + adminQuiet + `">Remove</button></form>
</li>`)
	}
	b.WriteString(`</ul>`)
	skip := ""
	if r.URL.Query().Get("welcome") == "1" {
		skip = `<a href="/" class="inline-flex min-h-[44px] items-center text-sm text-accent underline" id="passkey-skip">Skip for now</a>`
	}
	s.writeNavDocument(w, r, code, "Passkeys", ui.NavAccount, true, navCards(`<section class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">Passkeys</h1>
`+b.String()+`
<p class="text-sm text-fg2" id="passkey-status" role="status" aria-live="polite"></p>
<button type="button" id="passkey-add" class="`+adminButton+`">Add a passkey on this device</button>
<div id="passkey-proof" hidden class="flex flex-col gap-2">
<p class="text-sm text-fg2" id="passkey-proof-why">To add a passkey, first confirm it is you: with a passkey you already have, or on your paired phone.</p>
<button type="button" id="passkey-proof-passkey" hidden class="`+adminButton+`">Confirm with a passkey you have</button>
<button type="button" id="passkey-proof-phone" hidden class="`+adminQuiet+`">Confirm on my phone</button>
</div>
<form id="passkey-reauth" hidden class="flex flex-col gap-2">
<p class="text-sm text-fg2">To add a passkey, enter your password again.</p>
<label for="passkey-password" class="text-sm font-medium text-fg">Password</label>
<input id="passkey-password" type="password" autocomplete="current-password" class="`+adminInput+`">
<button type="submit" class="`+adminButton+`">Continue</button>
</form>
`+skip+`
<a href="/account" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Back to account</a>
</section>`, "")+`<script>`+ui.PasskeyJS+passkeyAddJS+`</script>`+s.passkeySignalNode(ctx, creds, list, flags))
}

// passkeySignalNode is the Signal API hand-off for the person in creds, whose
// passkeys GoTrue listed as list (flags: their records), or "" when there is
// nothing to send. Drawn on every /account/passkeys — so a removal, which
// redirects there, is signalled on the page it lands on.
func (s *Server) passkeySignalNode(ctx context.Context, creds gotrueCreds, list []gotrue.Passkey, flags map[string]map[string]any) string {
	sig, ok := s.signalFor(ctx, creds.claims.Subject, creds.claims.Email, list, flags)
	if !ok {
		return ""
	}
	return signalNode(sig)
}

// refuseStaleCredentialChange answers 401 reauth_required unless the request's
// person signed in within stepup.CredentialMaxAge — the short fixed window, not
// stepup.Window (see CredentialMaxAge on why they differ). The sign-in time is
// the one requireGoTrueSession put on the context from the token's amr
// (stepup.WithAuthTime).
func (s *Server) refuseStaleCredentialChange(w http.ResponseWriter, r *http.Request) bool {
	if stepup.FreshWithin(r.Context(), s.stepUpNow(), stepup.CredentialMaxAge) {
		return false
	}
	s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PasskeyReauthRequired})
	return true
}

func (s *Server) handlePasskeyAddOptions(w http.ResponseWriter, r *http.Request) {
	creds, ok := s.passkeyAccountCreds(w, r)
	if !ok || s.refuseStaleCredentialChange(w, r) {
		return
	}
	// 🔴 THE ENROLMENT GATE (passkey_enrol.go): a ticket, or an account with
	// nothing to prove with.
	need, err := s.passkeyEnrolNeed(r.Context(), creds, clientIP(r), false)
	if err != nil {
		s.logger.Printf("passkeys: the enrolment gate could not read the account: %v", err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": PasskeyEnrolUnchecked})
		return
	}
	if s.refuseEnrolNeed(w, need) {
		return
	}
	// The gate first, then GoTrue as the person (asGoTrueUser refreshes a
	// token GoTrue would refuse).
	var o gotrue.PasskeyOptions
	err = s.asGoTrueUser(w, r, &creds, func(accessToken string) (err error) {
		o, err = s.gt.Client.PasskeyRegisterOptions(r.Context(), clientIP(r), accessToken)
		return err
	})
	if s.answerUserTokenRefreshFailure(w, r, err) {
		return
	}
	if err != nil {
		s.writeGoTrueRefusal(w, "registration options", err, "A passkey cannot be added right now.")
		return
	}
	opts, err := gotrue.RequireUserVerification(o.Options, true)
	if err != nil {
		s.writeGoTrueRefusal(w, "registration options", err, "A passkey cannot be added right now.")
		return
	}
	s.gt.noteRPID(opts)
	s.writeJSON(w, http.StatusOK, map[string]any{"challenge_id": o.ChallengeID, "options": json.RawMessage(opts)})
}

func (s *Server) handlePasskeyAddVerify(w http.ResponseWriter, r *http.Request) {
	creds, ok := s.passkeyAccountCreds(w, r)
	if !ok || s.refuseStaleCredentialChange(w, r) {
		return
	}
	var body struct {
		ChallengeID string          `json:"challenge_id"`
		Credential  json.RawMessage `json:"credential"`
	}
	if !readPasskeyBody(w, r, &body) || body.ChallengeID == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PasskeyUnreadable})
		return
	}
	// What the passkey is, read before anything is spent: its flags, and 🔴
	// ITS ID FROM THE SIGNED AUTHENTICATOR DATA. GoTrue stores the credential
	// under that id and never compares the rawId the client sends, so a
	// recorded rawId could name nothing — and a passkey no record names is
	// judged by its age, not trusted (passkey_enrol.go).
	flags, canonical, err := gotrue.CanonicalAttestation(body.Credential)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PasskeyUnreadable})
		return
	}
	if !flags.UserPresent || !flags.UserVerified {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PasskeyNoUVRefusal})
		return
	}
	credID, err := gotrue.AttestedCredentialID(canonical)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": PasskeyUnreadable})
		return
	}
	// 🔴 THE ENROLMENT GATE again, at the add itself (passkey_enrol.go): a
	// ticket is TAKEN here, so two adds racing on one cannot both use it.
	uid := authz.MustFrom(r.Context()).UserID
	key := enrolKey(uid, creds)
	need, err := s.passkeyEnrolNeed(r.Context(), creds, clientIP(r), true)
	if err != nil {
		s.logger.Printf("passkeys: the enrolment gate could not read user %d's account: %v", uid, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": PasskeyEnrolUnchecked})
		return
	}
	if s.refuseEnrolNeed(w, need) {
		return
	}
	vouched, proof := false, "password"
	if need.ticket != nil {
		vouched, proof = need.ticket.vouched, need.ticket.proof
	}
	var p gotrue.Passkey
	err = s.asGoTrueUser(w, r, &creds, func(accessToken string) (err error) {
		p, err = s.gt.Client.PasskeyRegisterVerify(r.Context(), clientIP(r), accessToken, body.ChallengeID, canonical)
		return err
	})
	if err != nil && need.ticket != nil {
		s.passkeyEnrol.giveBack(key, *need.ticket) // nothing was added: the proof is not spent
	}
	if s.answerUserTokenRefreshFailure(w, r, err) {
		return
	}
	if err != nil {
		s.writeGoTrueRefusal(w, "a passkey registration", err, "That passkey could not be added.")
		return
	}
	rec := map[string]any{"synced": flags.BackedUp, "can_sync": flags.BackupEligible, passkeyVouchedKey: vouched,
		// The credential id too: GoTrue does not return it, and the Signal
		// API and the card decision (assertionStanding) need it.
		passkeyCredIDKey: credID}
	// 🔴 RECORDED, OR NOT KEPT (passkey_enrol.go). A passkey whose clean-up
	// also fails stays with no record, newer than the rule: it decides no
	// card and proves nothing (passkeyStandingOf).
	if err := s.recordAddedPasskey(r.Context(), creds.claims.Subject, p.ID, rec); err != nil {
		s.logger.Printf("passkeys: user %d's new passkey could not be recorded (%v); removing it", uid, err)
		if derr := s.asGoTrueUser(w, r, &creds, func(accessToken string) error {
			return s.gt.Client.DeletePasskey(context.WithoutCancel(r.Context()), clientIP(r), accessToken, p.ID)
		}); derr != nil {
			s.logger.Printf("passkeys: remove user %d's unrecorded passkey %s: %v (it stays, deciding no card)", uid, p.ID, derr)
		}
		if need.ticket != nil {
			s.passkeyEnrol.giveBack(key, *need.ticket)
		}
		s.writeJSON(w, http.StatusBadGateway, map[string]any{"error": PasskeyEnrolRecordFail})
		return
	}
	_ = s.markStrongFactor(r.Context(), uid) // the new passkey gates meanwhile
	s.auditPasskeyAdded(r.Context(), uid, p.ID, clientIP(r), proof, vouched)
	s.logger.Printf("passkeys: user %d added a passkey (proof: %s; decides step-up cards: %t)", uid, proof, vouched)
	s.notifyPasskeyAdded(r.Context(), uid)
	s.writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "decides_cards": vouched})
}

func (s *Server) handlePasskeyDelete(w http.ResponseWriter, r *http.Request) {
	creds, ok := s.passkeyAccountCreds(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	uid := authz.MustFrom(r.Context()).UserID
	// 🔴 THE SAME PROOF AS ADDING ONE (passkey_enrol.go): deleting a passkey
	// changes how the account is reached. A passkey that is not the
	// account's spends nothing; one the account has needs a ticket — which a
	// proof with that very passkey gives, so a passkey can always be removed
	// by proving with it.
	list, err := s.accountPasskeys(r.Context(), clientIP(r), creds)
	if err != nil {
		s.logger.Printf("passkeys: delete: list: %v", err)
		s.renderAccountPasskeys(w, r, http.StatusBadGateway, creds, "That passkey could not be removed right now.")
		return
	}
	if !slices.ContainsFunc(list, func(p gotrue.Passkey) bool { return p.ID == id }) {
		s.renderAccountPasskeys(w, r, http.StatusNotFound, creds, "That passkey is not one of yours.")
		return
	}
	// The account has a passkey: it is marked as having had a factor
	// (migration 0189), so deleting this one never reopens the first-factor
	// tier.
	if err := s.markStrongFactor(r.Context(), uid); err != nil {
		s.renderAccountPasskeys(w, r, http.StatusServiceUnavailable, creds, PasskeyEnrolUnchecked)
		return
	}
	need, err := s.passkeyEnrolNeed(r.Context(), creds, clientIP(r), true)
	if err != nil {
		s.renderAccountPasskeys(w, r, http.StatusServiceUnavailable, creds, PasskeyEnrolUnchecked)
		return
	}
	if need.ticket == nil {
		s.renderAccountPasskeys(w, r, http.StatusForbidden, creds, PasskeyDeleteProofNeeded)
		return
	}
	err = s.asGoTrueUser(w, r, &creds, func(accessToken string) error {
		return s.gt.Client.DeletePasskey(r.Context(), clientIP(r), accessToken, id)
	})
	if err != nil {
		s.passkeyEnrol.giveBack(enrolKey(uid, creds), *need.ticket) // nothing was removed
	}
	if s.answerUserTokenRefreshFailure(w, r, err) {
		return
	}
	if err != nil {
		if gotrue.IsClientError(err) {
			s.renderAccountPasskeys(w, r, http.StatusNotFound, creds, "That passkey is not one of yours.")
			return
		}
		s.logger.Printf("passkeys: delete: %v", err)
		s.renderAccountPasskeys(w, r, http.StatusBadGateway, creds, "That passkey could not be removed right now.")
		return
	}
	s.notifySecurity(r.Context(), uid, PasskeyRemovedTitle, RemovedBody, accountPasskeysPath)
	s.setPasskeyFlag(r.Context(), creds.claims.Subject, id, nil)
	if s.gt.Accounts != nil {
		_ = s.gt.Accounts.Audit(r.Context(), users.Actor{UserID: uid, Via: authz.ViaSession}, "user.passkey_removed",
			users.UserObject(uid), map[string]any{"passkey_id": id})
	}
	http.Redirect(w, r, accountPasskeysPath, http.StatusSeeOther)
}

// --- admin ------------------------------------------------------------------------

// handleAdminUserPasskeysDelete removes every passkey a user has (their
// password, sessions and tokens are untouched — Disable or a reset link for
// those).
func (s *Server) handleAdminUserPasskeysDelete(w http.ResponseWriter, r *http.Request) {
	u, ok := s.adminUserTarget(w, r)
	if !ok {
		return
	}
	// 🔴 NOT FOR THE ADMIN'S OWN ACCOUNT: removing your own passkeys is
	// Account → Passkeys, which asks for the proof (passkey_enrol.go).
	if u.ID == requestOwner(r.Context()) {
		s.renderAdminUsers(w, r, http.StatusForbidden, AdminSelfRefusal, "")
		return
	}
	if u.GotrueSub == "" {
		s.renderAdminUsers(w, r, http.StatusConflict, "That user has no login.", "")
		return
	}
	// 🔴 An account that has had a factor is stripped only with the acting
	// admin's proof, from an account that has had one (admin_proof.go).
	why, giveBack := s.adminProof(r, s.targetMarked(r, u), true)
	if why != "" {
		s.renderAdminUsers(w, r, http.StatusForbidden, why, "")
		return
	}
	// The account had a passkey: it stays gated after they are removed
	// (migration 0189), and it is told.
	if err := s.markStrongFactor(r.Context(), u.ID); err != nil {
		s.renderAdminUsers(w, r, http.StatusServiceUnavailable, PasskeyEnrolUnchecked, "")
		return
	}
	n := 0
	err := s.gt.Accounts.Audited(r.Context(), actorOf(r), "user.passkeys_removed", users.UserObject(u.ID), nil, func() error {
		var err error
		n, err = s.gt.Client.AdminDeleteAllPasskeys(r.Context(), clientIP(r), u.GotrueSub)
		return err
	})
	if err != nil {
		if giveBack != nil && n == 0 {
			giveBack() // nothing was removed: the proof is not spent
		}
		s.logger.Printf("admin: remove passkeys of user %d (%d removed before the failure): %v", u.ID, n, err)
		s.renderAdminUsers(w, r, http.StatusBadGateway, "The passkeys could not all be removed. Try again.", "")
		return
	}
	s.setPasskeyFlag(r.Context(), u.GotrueSub, "", nil)
	s.logger.Printf("admin: removed %d passkeys of user %d", n, u.ID)
	if n > 0 {
		s.notifySecurity(r.Context(), u.ID, AdminRemovedPasskeysTitle, RemovedBody, accountPasskeysPath)
	}
	who := u.Email
	if who == "" {
		who = u.DisplayName
	}
	s.renderAdminUsers(w, r, http.StatusOK, "", `<p class="text-sm font-semibold text-fg" role="status" id="admin-passkeys-removed">Removed `+
		plural(n, "passkey")+` of `+html.EscapeString(who)+`.</p>`)
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}
