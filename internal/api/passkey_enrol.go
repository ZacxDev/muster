package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// ADDING A PASSKEY NEEDS MORE THAN THE PASSWORD (operator decision;
// docs/auth.md, "Adding a passkey").
//
// A passkey can decide a step-up card in the browser (stepup_web_confirm.go),
// which before needed the paired phone. So if a password and a fresh sign-in
// were enough to ADD one, a password alone would reach card approval: sign
// in, enrol your own authenticator, approve. 🔴 THE INVARIANT: ONCE AN
// ACCOUNT HAS A PASSKEY OR A PAIRED PHONE WITH A STEP-UP KEY, A PASSWORD ALONE
// NEVER REACHES CARD APPROVAL — not by adding a passkey, not by pairing a
// phone (pairing_gate.go), not by removing either (passkey_removal.go).
//
// So adding a passkey (POST /account/passkeys/options and …/verify, which
// still need a sign-in from the last stepup.CredentialMaxAge) also needs, for
// this browser session, an ENROLMENT TICKET granted by one of:
//
//   - an assertion of a passkey the account ALREADY has (…/proof/options,
//     …/proof/verify: the passkey step-up's own core, verifySessionPasskey);
//   - a confirmation on the paired phone: a step-up card "Add a passkey to
//     your account?" (…/proof/phone), answered Confirm with the phone's
//     signed action — the same proof as every other card. Only the phone
//     decides it (hostDecision.phoneOnly): never a passkey in the browser.
//
// The ticket is single use, lives enrolTicketTTL, and belongs to the GoTrue
// session that asked (a ticket granted for one browser adds nothing in
// another).
//
// 🔴 AN ACCOUNT WITH NEITHER (no passkey, no paired phone with a step-up key)
// has nothing to prove with, so its first passkey is added with the password
// as before — and is recorded as NOT able to decide a step-up card
// (passkeyVouchedKey false). It signs in and confirms "Confirm it's you" like
// any passkey; only the card decision refuses it. Every passkey records
// whether it may: one added with a ticket inherits the proof's standing (an
// assertion of a passkey that may not decide cards vouches for nothing; the
// phone always vouches), and a passkey whose record predates this rule (no
// passkeyVouchedKey) keeps working as it did, card decisions included
// (operator decision: existing passkeys keep working).
//
// 🔴 THE RECORD IS WRITTEN OR THE PASSKEY IS REMOVED. A passkey whose record
// could not be written would read as one that predates the rule — able to
// decide cards. So the add records it (its credential id and passkeyVouchedKey)
// before it answers, and a write that fails deletes the passkey just added and
// refuses.
//
// Every passkey added pushes the owner "A passkey was added to your account"
// — a security notice, sent whatever the notification switches say (an
// attacker holding the password could turn them off first).
// ---------------------------------------------------------------------------

// passkeyVouchedKey is, in a passkey's record (passkeyMetaKey), whether it
// may decide a step-up card in the browser: true when it was added with a
// proof beyond the password, false when with the password alone. Absent: the
// passkey was added before muster recorded it.
const passkeyVouchedKey = "vouched"

// enrolTicketTTL is how long an enrolment ticket is honoured: a registration
// is one GoTrue challenge (five minutes) away, with room for the person to
// reach for the button again.
const enrolTicketTTL = 10 * time.Minute

// enrolProofTarget is the target a passkey assertion for an enrolment is
// minted for in stepUpCardWeb (a card's target is its id, never 0): so a
// prompt made to add a passkey can decide no card, and a card's prompt adds
// no passkey.
const enrolProofTarget int64 = 0

// The enrolment refusals, as the passkeys page shows them.
const (
	PasskeyProofRequired   = "proof_required"
	PasskeyProofNeeded     = "To add a passkey, first confirm with a passkey you already have, or on your paired phone."
	PasskeyEnrolUnchecked  = "muster could not check how to confirm adding a passkey. Try again."
	PasskeyEnrolNoPhone    = "No phone with a confirmation key is paired to this account."
	PasskeyEnrolRecordFail = "The passkey could not be recorded, so it was not kept. Try again."
	PasskeyProofUnknown    = "muster has no record of how that passkey was added, so it cannot confirm this. Confirm on your phone instead."
	PasskeyAddedTitle      = "A passkey was added to your account"
	PasskeyAddedBody       = "If this was not you, remove it under Account, Passkeys, and change your password."
)

// enrolTicket is one session's permission to add a passkey.
type enrolTicket struct {
	vouched bool
	proof   string // "passkey" or "phone"
	granted time.Time
}

// passkeyEnrolState is the enrolment tickets, by session (enrolKey), and the
// open phone card each session filed. In memory, as hostDecisions is: a
// restart loses a ticket, and the person proves again.
type passkeyEnrolState struct {
	mu      sync.Mutex
	tickets map[string]enrolTicket
	cards   map[string]int64
}

func (e *passkeyEnrolState) grant(key string, t enrolTicket) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tickets == nil {
		e.tickets = map[string]enrolTicket{}
	}
	e.tickets[key] = t
	delete(e.cards, key)
}

// held is key's ticket, unspent and unexpired.
func (e *passkeyEnrolState) held(key string, now time.Time) (enrolTicket, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.tickets[key]
	if !ok || now.Sub(t.granted) > enrolTicketTTL {
		delete(e.tickets, key)
		return enrolTicket{}, false
	}
	return t, true
}

// take removes and returns key's ticket, unspent and unexpired: 🔴 ATOMIC AT
// THE CHECK, so two requests racing on one ticket cannot both use it. A use
// that then fails for a reason that is not the ticket's puts it back
// (giveBack).
func (e *passkeyEnrolState) take(key string, now time.Time) (enrolTicket, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.tickets[key]
	delete(e.tickets, key)
	if !ok || now.Sub(t.granted) > enrolTicketTTL {
		return enrolTicket{}, false
	}
	return t, true
}

// giveBack restores a ticket take returned, when nothing was done with it.
func (e *passkeyEnrolState) giveBack(key string, t enrolTicket) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tickets == nil {
		e.tickets = map[string]enrolTicket{}
	}
	if _, newer := e.tickets[key]; !newer {
		e.tickets[key] = t
	}
}

func (e *passkeyEnrolState) card(key string) (int64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	id, ok := e.cards[key]
	return id, ok
}

func (e *passkeyEnrolState) setCard(key string, id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cards == nil {
		e.cards = map[string]int64{}
	}
	e.cards[key] = id
}

// enrolKey is the browser session a ticket belongs to: the user and GoTrue's
// session id (the user alone for a token that names none).
func enrolKey(uid int64, c gotrueCreds) string {
	return strconv.FormatInt(uid, 10) + "/" + c.claims.SessionID
}

// enrolNeed is what adding a passkey needs of this session now.
type enrolNeed struct {
	// ticket: a ticket is held; add with its standing.
	ticket *enrolTicket
	// open: the account has no passkey and no step-up phone — the password
	// adds a passkey that may NOT decide cards.
	open bool
	// passkey, phone: the proofs this account can give (with no ticket).
	passkey, phone bool
}

// stepUpPhonePaired reports whether ctx's person has a paired phone with a
// step-up key (one that can confirm a card).
func (s *Server) stepUpPhonePaired(ctx context.Context) (bool, error) {
	if s.ext.Devices == nil {
		return false, nil
	}
	list, err := s.ext.Devices.List(ctx)
	if err != nil {
		return false, err
	}
	for _, d := range list {
		if d.HasStepUpKey {
			return true, nil
		}
	}
	return false, nil
}

// passkeyEnrolNeed is THE enrolment gate's one read: what adding a passkey
// needs of the session in creds. An error is a refusal (fail closed).
//
// take: a ticket held is TAKEN (the add, a removal), so no second request uses
// it; the caller gives it back if it then did nothing (passkeyEnrol.giveBack).
// Without take it is only looked at (the options).
func (s *Server) passkeyEnrolNeed(ctx context.Context, creds gotrueCreds, ip string, take bool) (enrolNeed, error) {
	uid := authz.MustFrom(ctx).UserID
	key, now := enrolKey(uid, creds), s.stepUpNow()
	var t enrolTicket
	var ok bool
	if take {
		t, ok = s.passkeyEnrol.take(key, now)
	} else {
		t, ok = s.passkeyEnrol.held(key, now)
	}
	if ok {
		// 🔴 A TICKET IS HONOURED ONLY FOR A SESSION STILL GOOD BY A FRESH READ
		// (sessionFresh): tickets live in memory for passkeyEnrolTTL, and a
		// recovery from the CLI (another process) cuts off the session that
		// earned one without reaching this process's memory. A stale one is
		// dropped (TestATicketDoesNotOutliveARecovery).
		if err := s.sessionFresh(ctx); err != nil {
			if !take {
				s.passkeyEnrol.take(key, now)
			}
			return enrolNeed{}, err
		}
		return enrolNeed{ticket: &t}, nil
	}
	f, err := s.accountStrongFactors(ctx, uid)
	if err != nil {
		return enrolNeed{}, err
	}
	open, err := s.openTier(ctx, f)
	if err != nil {
		return enrolNeed{}, err
	}
	return enrolNeed{passkey: f.passkey, phone: f.phone, open: open}, nil
}

// strongFactors is what account has, or has had, beyond its password.
type strongFactors struct {
	passkey bool // a live passkey (GoTrue's admin API)
	phone   bool // a paired phone with a step-up key
	had     bool // the sticky record (users.had_strong_factor_at, 0189)
}

func (f strongFactors) any() bool { return f.passkey || f.phone || f.had }

// accountHasStrongFactor is THE rule for whether account uid is past its
// first factor (the gated tier): it has, or has had, a passkey or a phone
// with a step-up key. Every decision about the tier — the enrolment and
// pairing gates, the removal gates, the admin pages' proof for the acting
// admin and the target — reads it, and nothing else reads the sticky record
// (TestOnlyOneFunctionReadsTheStrongFactorRecord).
func (s *Server) accountHasStrongFactor(ctx context.Context, uid int64) (bool, error) {
	f, err := s.accountStrongFactors(ctx, uid)
	if err != nil {
		return true, err
	}
	open, err := s.openTier(ctx, f)
	return !open, err
}

// errOpenTierStale: the requesting session was issued at or before its
// account's session cutoff as the database has it now.
var errOpenTierStale = errors.New("the session predates its account's cutoff: sign in again")

// openTier is THE decision that an account is in the open (first-factor)
// tier — so that a passkey or a step-up phone is added on the password, or
// an admin page's change needs no proof. It is true only when f has nothing
// AND the requesting session is still good by a FRESH read of its account's
// row.
//
// 🔴 WHY THE FRESH READ. Every request checks its session against the
// account's cutoff (users.sessions_not_before) — through the user cache,
// which may be up to userCacheTTL old. A cutoff moved in ANOTHER process (the
// server recovery muster-server user reset-factors, or a password reset on
// the CLI, another process) moves it in the same transaction as it clears the mark, so
// the account reads open the moment that commits, while this process may still
// admit the old session from its cache. The open tier is exactly what that
// old session must not be granted: it re-reads the row here, as the API token
// mint does (handleAccountTokenCreate), and refuses a session issued at or
// before the cutoff, or of a disabled account (TestARecoveredAccountIsNotOpenToItsOldSession).
// A session with no issued-at in GoTrue mode is a wiring bug and is refused.
func (s *Server) openTier(ctx context.Context, f strongFactors) (bool, error) {
	if f.any() {
		return false, nil
	}
	if err := s.sessionFresh(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// sessionFresh refuses (errOpenTierStale) the requesting session when a FRESH
// read of its account — not the user cache — says it was issued at or before
// the account's cutoff, or the account is disabled: freshSessionUser, the
// check a refresh makes too. The disabled check is not
// redundant with the cutoff: a disable written without moving the cutoff (a
// row-only write) is still refused (TestARowOnlyDisableIsNotOpen). It is the
// one check behind openTier and every honoured enrolment ticket
// (passkeyEnrolNeed, adminProof). Password mode has no such sessions.
func (s *Server) sessionFresh(ctx context.Context) error {
	if !s.auth.goTrueMode() || s.gt == nil || s.gt.Users == nil {
		return nil
	}
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return errors.New("fresh session check: no requesting account")
	}
	creds, ok := gotrueCredsFrom(ctx)
	if !ok || creds.claims.IssuedAt <= 0 || creds.claims.Subject == "" {
		return errors.New("fresh session check: the request carries no GoTrue session")
	}
	// The ONE fresh-session check (freshSessionUser), shared with a refresh.
	_, err := s.gt.freshSessionUser(ctx, creds.claims)
	if errors.Is(err, errDisabled) || errors.Is(err, errRevoked) {
		s.gt.forgetUser(p.UserID)
		return errOpenTierStale
	}
	return err
}

// accountStrongFactors reads the three sources for account uid:
//
//   - its live passkeys, through GoTrue's ADMIN API by its subject, whatever
//     GoTrue's /settings say (a /settings blip reads as "passkeys off");
//   - its paired phones with a step-up key;
//   - the sticky record, which the live rows alone could never stand in for:
//     the password can empty them (Sign out everywhere unpairs every phone).
//
// 🔴 A LIVE FACTOR FOUND MARKS THE ACCOUNT, so a factor muster sees once is
// remembered however its row goes later (the backfill SQL cannot do this for
// passkeys, which live in GoTrue). 🔴 ANY READ ERROR IS RETURNED: every
// caller refuses on it (fail closed).
func (s *Server) accountStrongFactors(ctx context.Context, uid int64) (strongFactors, error) {
	var f strongFactors
	if uid <= 0 {
		return f, errors.New("no account")
	}
	if s.gt != nil && s.gt.Users != nil {
		u, err := s.gt.Users.ByID(ctx, uid)
		if err != nil {
			return f, err
		}
		if u.GotrueSub != "" {
			list, err := s.gt.Client.AdminPasskeys(ctx, "muster-server", u.GotrueSub)
			if err != nil {
				return f, err
			}
			f.passkey = len(list) > 0
		}
	}
	// Read by account id through the users store, whoever asks (an admin page
	// asks about another account): no principal is minted for uid.
	if st, ok := s.ext.Users.(strongFactorStore); ok && s.ext.Devices != nil {
		phone, err := st.HasStepUpPhone(ctx, uid)
		if err != nil {
			return f, err
		}
		f.phone = phone
	}
	if f.passkey || f.phone {
		_ = s.markStrongFactor(ctx, uid) // the live rows gate meanwhile
	}
	had, err := s.hadStrongFactor(ctx, uid)
	if err != nil {
		return f, err
	}
	f.had = had
	return f, nil
}

// refuseEnrolNeed answers (true) when n gives no way to add a passkey now:
// 403 proof_required, with the proofs this account can give.
func (s *Server) refuseEnrolNeed(w http.ResponseWriter, n enrolNeed) bool {
	if n.ticket != nil || n.open {
		return false
	}
	s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PasskeyProofNeeded, "code": PasskeyProofRequired,
		"proof": map[string]bool{"passkey": n.passkey, "phone": n.phone}})
	return true
}

// accountPasskeys is the passkeys of the account in creds, read through
// GoTrue's ADMIN API by its subject — never with the session's own access
// token, which may be a second from expiry when a page draws a card (GoTrue
// then refuses it, and a refusal here is a card with no Confirm or an
// enrolment refused). The gate's reads are muster's own, about the person the
// session already proved to be.
func (s *Server) accountPasskeys(ctx context.Context, ip string, creds gotrueCreds) ([]gotrue.Passkey, error) {
	return s.gt.Client.AdminPasskeys(ctx, ip, creds.claims.Subject)
}

// passkeyRecords is every recorded passkey record of sub (passkeyMetaKey),
// by passkey id, or the read's error.
func (s *Server) passkeyRecords(ctx context.Context, sub string) (map[string]map[string]any, error) {
	md, err := s.gt.Client.AdminAppMetadata(ctx, "muster-server", sub)
	if err != nil {
		return nil, err
	}
	raw, _ := md[passkeyMetaKey].(map[string]any)
	out := map[string]map[string]any{}
	for id, v := range raw {
		if m, ok := v.(map[string]any); ok {
			out[id] = m
		}
	}
	return out, nil
}

// passkeyStanding is what a passkey may do beyond signing in.
type passkeyStanding int

const (
	// standingUnknown: no record says, and GoTrue created it after muster
	// started recording (passkeyVouchingSince) — added some way that is not
	// muster's add (GoTrue's endpoints called directly, an add whose record
	// was lost). 🔴 FAIL CLOSED: it decides no card and proves no enrolment.
	standingUnknown passkeyStanding = iota
	// standingPasswordOnly: recorded as added with the password alone.
	standingPasswordOnly
	// standingVouched: recorded as added with a proof, or created before
	// muster started recording (it keeps working as it did).
	standingVouched
)

// passkeyStandingOf is THE rule: a record's passkeyVouchedKey when it has one;
// otherwise (no record, or one from before the rule) GoTrue's created_at
// against since — never anything the client sent.
func passkeyStandingOf(rec map[string]any, found bool, created, since time.Time) passkeyStanding {
	if found {
		if v, ok := rec[passkeyVouchedKey].(bool); ok {
			if v {
				return standingVouched
			}
			return standingPasswordOnly
		}
	}
	// A created_at GoTrue did not give (zero) says nothing: not trusted.
	if !since.IsZero() && !created.IsZero() && created.Before(since) {
		return standingVouched
	}
	return standingUnknown
}

// strongFactorStore is the users store's sticky tier (migration 0189), and
// its read of whether an account has a step-up phone.
type strongFactorStore interface {
	HasStepUpPhone(ctx context.Context, id int64) (bool, error)
	HadStrongFactor(ctx context.Context, id int64) (bool, error)
	MarkStrongFactor(ctx context.Context, id int64) error
	ClearStrongFactor(ctx context.Context, id int64) error
}

// hadStrongFactor reports whether account uid has ever had a passkey or a
// step-up phone. With no store to read it from: false (the live rows decide).
func (s *Server) hadStrongFactor(ctx context.Context, uid int64) (bool, error) {
	st, ok := s.ext.Users.(strongFactorStore)
	if !ok {
		return false, nil
	}
	return st.HadStrongFactor(ctx, uid)
}

// markStrongFactor records that account uid has a passkey or a step-up
// phone, and returns the write's error (logged here). 🔴 A caller about to
// REMOVE a factor refuses on an error: the removal would empty the live rows
// with nothing recording the account ever had one. A caller that only ADDED
// one may go on: the live row it just wrote still gates.
func (s *Server) markStrongFactor(ctx context.Context, uid int64) error {
	st, ok := s.ext.Users.(strongFactorStore)
	if !ok || uid <= 0 {
		return nil
	}
	err := st.MarkStrongFactor(ctx, uid)
	if err != nil {
		s.logger.Printf("account: mark user %d as having had a strong factor: %v", uid, err)
	}
	return err
}

// clearStrongFactor reopens account uid's first-factor tier: ONLY a
// completed password reset calls it (login_invite.go); the server's recovery
// clears it in its own transaction (users.PGStore.ResetFactors).
func (s *Server) clearStrongFactor(ctx context.Context, uid int64) {
	st, ok := s.ext.Users.(strongFactorStore)
	if !ok {
		return
	}
	if err := st.ClearStrongFactor(ctx, uid); err != nil {
		s.logger.Printf("reset: clear user %d's strong-factor mark: %v", uid, err)
	}
}

// passkeyVouchingSinceStore is the users store's read of migration 0188.
type passkeyVouchingSinceStore interface {
	PasskeyVouchingSince(ctx context.Context) (time.Time, error)
}

// passkeyVouchingSince is when this server started recording which passkeys
// may decide cards. With no store to read it from, the zero time: no passkey
// counts as older than the rule (fail closed).
func (s *Server) passkeyVouchingSince(ctx context.Context) (time.Time, error) {
	st, ok := s.ext.Users.(passkeyVouchingSinceStore)
	if !ok {
		return time.Time{}, nil
	}
	return st.PasskeyVouchingSince(ctx)
}

// accountStandings is every passkey of the account in creds with its record
// and standing: the three reads the rule needs (the admin passkey list, the
// records, the cutover).
type accountPasskey struct {
	p        gotrue.Passkey
	rec      map[string]any
	found    bool
	standing passkeyStanding
}

func (s *Server) accountStandings(ctx context.Context, creds gotrueCreds) ([]accountPasskey, error) {
	list, err := s.accountPasskeys(ctx, "muster-server", creds)
	if err != nil {
		return nil, err
	}
	recs, err := s.passkeyRecords(ctx, creds.claims.Subject)
	if err != nil {
		return nil, err
	}
	since, err := s.passkeyVouchingSince(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]accountPasskey, 0, len(list))
	for _, p := range list {
		rec, found := recs[p.ID]
		out = append(out, accountPasskey{p: p, rec: rec, found: found, standing: passkeyStandingOf(rec, found, p.CreatedAt, since)})
	}
	return out, nil
}

// assertionStanding is the standing of the passkey that made assertion
// credential: the passkey whose record names its credential id; when none
// does, it is one of the passkeys whose records name no id, and it is
// trusted only when EVERY such passkey is older than the rule (the assertion
// does not say which one it is). An error refuses.
func (s *Server) assertionStanding(ctx context.Context, creds gotrueCreds, credential json.RawMessage) (passkeyStanding, error) {
	credID, _, err := gotrue.AssertionIdentity(credential)
	if err != nil {
		return standingUnknown, err
	}
	all, err := s.accountStandings(ctx, creds)
	if err != nil {
		return standingUnknown, err
	}
	for _, a := range all {
		if a.found && recordedCredID(a.rec) == credID {
			return a.standing, nil
		}
	}
	unnamed := 0
	for _, a := range all {
		if a.found && recordedCredID(a.rec) != "" {
			continue
		}
		unnamed++
		if a.standing != standingVouched {
			return standingUnknown, nil
		}
	}
	if unnamed == 0 {
		return standingUnknown, nil
	}
	return standingVouched, nil
}

// accountMayDecideCards reports whether any of the account's passkeys may
// decide a step-up card.
func (s *Server) accountMayDecideCards(ctx context.Context, creds gotrueCreds) (bool, error) {
	all, err := s.accountStandings(ctx, creds)
	if err != nil {
		return false, err
	}
	for _, a := range all {
		if a.standing == standingVouched {
			return true, nil
		}
	}
	return false, nil
}

// recordAddedPasskey writes passkey id's record — its flags, its credential
// id and passkeyVouchedKey — and reports whether it was written. 🔴 THE ADD
// FAILS WITHOUT IT: a passkey with no record reads as one that predates the
// rule.
func (s *Server) recordAddedPasskey(ctx context.Context, sub, id string, rec map[string]any) error {
	if recordedCredID(rec) == "" {
		return errors.New("no credential id")
	}
	if _, ok := rec[passkeyVouchedKey].(bool); !ok {
		return errors.New("no vouched flag")
	}
	s.stepUpCards.forget(sub)
	defer s.passkeyMeta.lock(sub)()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	all, err := s.passkeyRecords(ctx, sub)
	if err != nil {
		return err
	}
	all[id] = rec
	return s.gt.Client.AdminSetAppMetadata(ctx, "muster-server", sub, passkeyMetaKey, all)
}

// notifyPasskeyAdded pushes owner the security notice of a passkey added.
func (s *Server) notifyPasskeyAdded(ctx context.Context, owner int64) {
	s.notifySecurity(ctx, owner, PasskeyAddedTitle, PasskeyAddedBody, accountPasskeysPath)
}

// notifySecurity pushes owner a security notice — a fixed title and body,
// muster's own words — on every device registered for push. 🔴 NOT BEHIND A
// NOTIFICATION SWITCH: the person holding only the password could turn a
// switch off first.
func (s *Server) notifySecurity(ctx context.Context, owner int64, title, body, url string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	rep := s.sendPush(ctx, owner, pushLogEventSecurity, push.Payload{Type: "notify", Title: title, Body: body,
		Tag: "muster-security", Data: map[string]string{"url": url}})
	s.logger.Printf("account: told user %d %q (%d of %d device(s))", owner, title, rep.Delivered, rep.Devices)
}

// --- the proofs -------------------------------------------------------------

// handlePasskeyProofOptions is POST /account/passkeys/proof/options: a sign-in
// challenge (user verification required) for a passkey the account already
// has, minted for this person's enrolment (enrolProofTarget).
func (s *Server) handlePasskeyProofOptions(w http.ResponseWriter, r *http.Request) {
	creds, refused := s.stepUpPasskeyRefusal(w, r)
	if refused {
		return
	}
	ip := clientIP(r)
	list, err := s.accountPasskeys(r.Context(), ip, creds)
	if err != nil {
		s.writeGoTrueRefusal(w, "the passkey list (enrolment proof)", err, PasskeysOffRefusal)
		return
	}
	if len(list) == 0 {
		s.writeJSON(w, http.StatusOK, map[string]any{"available": false})
		return
	}
	// Keyed on the USER, not the address (reproofRateKey).
	o, err := s.gt.Client.PasskeySignInOptions(r.Context(), reproofRateKey(authz.MustFrom(r.Context()).UserID))
	if err != nil {
		s.writeGoTrueRefusal(w, "enrolment proof options", err, PasskeysOffRefusal)
		return
	}
	opts, err := gotrue.RequireUserVerification(o.Options, false)
	if err != nil {
		s.writeGoTrueRefusal(w, "enrolment proof options", err, PasskeysOffRefusal)
		return
	}
	s.stepUpCards.mint(o.ChallengeID, authz.MustFrom(r.Context()).UserID, enrolProofTarget, s.stepUpNow())
	s.writeJSON(w, http.StatusOK, map[string]any{"available": true, "challenge_id": o.ChallengeID, "options": json.RawMessage(opts)})
}

// handlePasskeyProofVerify is POST /account/passkeys/proof/verify: an
// assertion of one of the account's passkeys, on a challenge minted for this
// person's enrolment, grants this session a ticket — able to decide cards
// only when the asserting passkey may (assertionMayDecideCards).
func (s *Server) handlePasskeyProofVerify(w http.ResponseWriter, r *http.Request) {
	creds, refused := s.stepUpPasskeyRefusal(w, r)
	if refused {
		return
	}
	var body struct {
		ChallengeID string          `json:"challenge_id"`
		Credential  json.RawMessage `json:"credential"`
	}
	if !readPasskeyBody(w, r, &body) || body.ChallengeID == "" {
		s.stepUpRefuseUnspent(w, http.StatusBadRequest, PasskeyUnreadable)
		return
	}
	ctx := r.Context()
	me := authz.MustFrom(ctx).UserID
	minted, ok := s.stepUpCards.spend(body.ChallengeID, s.stepUpNow())
	if !ok || minted.user != me || minted.card != enrolProofTarget {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": StepUpCardOtherPrompt})
		return
	}
	s.verifySessionPasskey(w, r, creds, body.ChallengeID, body.Credential, "passkey enrolment proof", false, func(pk sessionPasskey) signinOutcome {
		pk.end()
		st, err := s.assertionStanding(ctx, creds, body.Credential)
		if err != nil {
			s.logger.Printf("passkeys: read user %d's passkey records for an enrolment proof: %v", me, err)
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": PasskeyEnrolUnchecked})
			return outcomeSucceeded
		}
		if st == standingUnknown {
			// 🔴 A passkey muster has no record of, made after it started
			// recording, proves nothing (passkeyStandingOf).
			s.logger.Printf("passkeys: refused user %d's enrolment proof: the passkey has no record and is newer than the rule", me)
			s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PasskeyProofUnknown})
			return outcomeSucceeded
		}
		s.passkeyEnrol.grant(enrolKey(me, creds), enrolTicket{vouched: st == standingVouched, proof: "passkey", granted: s.stepUpNow()})
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return outcomeSucceeded
	})
}

// handlePasskeyProofPhone is POST /account/passkeys/proof/phone: files (or
// finds this session's open) step-up card "Add a passkey to your account?",
// which only the paired phone answers; its Confirm grants this session a
// ticket that may decide cards.
func (s *Server) handlePasskeyProofPhone(w http.ResponseWriter, r *http.Request) {
	creds, ok := s.passkeyAccountCreds(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	p := authz.MustFrom(ctx)
	phone, err := s.stepUpPhonePaired(ctx)
	if err != nil {
		s.logger.Printf("passkeys: read user %d's devices: %v", p.UserID, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": PasskeyEnrolUnchecked})
		return
	}
	if !phone || s.ext.Attention == nil {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": PasskeyEnrolNoPhone})
		return
	}
	key := enrolKey(p.UserID, creds)
	if id, ok := s.passkeyEnrol.card(key); ok {
		if _, pending := s.hostDecisions.peek(id); pending {
			s.writeJSON(w, http.StatusOK, map[string]any{"card": id})
			return
		}
	}
	card := &attention.StepUpCard{Tool: passkeyAddCardTool, Title: "Add a passkey to your account?",
		Why: "A browser signed in to your account asks to add a passkey. Confirm only if that is you, now.",
		Details: "Requested from " + clientIP(r) + ", " + firstNonBlank(r.UserAgent(), "an unnamed browser") +
			". Confirming lets that browser session add one passkey in the next ten minutes; refusing adds nothing."}
	ask, err := s.ext.Attention.Create(s.attentionPrincipal(ctx, p.UserID), attention.New{
		Asker:   attention.Asker{System: true, Label: hostDecisionLabel},
		StepUp:  card,
		Options: []string{hostDecisionConfirm, hostDecisionRefuse},
	})
	if err != nil {
		s.logger.Printf("passkeys: file user %d's enrolment card: %v", p.UserID, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "The confirmation could not be sent to your phone. Try again."})
		return
	}
	s.hostDecisions.put(ask.ID, hostDecision{owner: p.UserID, tool: passkeyAddCardTool, question: ask.Question, phoneOnly: true,
		confirm: func(context.Context) string {
			s.passkeyEnrol.grant(key, enrolTicket{vouched: true, proof: "phone", granted: s.stepUpNow()})
			return "granted"
		}})
	s.passkeyEnrol.setCard(key, ask.ID)
	s.askFiled(ask)
	s.logger.Printf("passkeys: user %d asked to add a passkey; card %d waits for the paired phone", p.UserID, ask.ID)
	s.writeJSON(w, http.StatusOK, map[string]any{"card": ask.ID})
}

// passkeyAddCardTool is the enrolment card's tool name: muster's own, never a
// mirror door tool (hostStepUpTools does not list it, so it wakes no session).
const passkeyAddCardTool = "passkey_add"

// auditPasskeyAdded writes the add's audit row: which passkey, how it was
// allowed, and whether it may decide cards.
func (s *Server) auditPasskeyAdded(ctx context.Context, uid int64, id, ip, proof string, vouched bool) {
	if s.gt.Accounts == nil {
		return
	}
	if err := s.gt.Accounts.Audit(ctx, users.Actor{UserID: uid, Via: authz.ViaSession}, "user.passkey_added",
		users.UserObject(uid), map[string]any{"passkey_id": id, "ip": ip, "proof": proof, "decides_cards": vouched}); err != nil {
		s.logger.Printf("passkeys: audit user %d's added passkey: %v", uid, err)
	}
}
