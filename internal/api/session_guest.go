package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// FULL-ACCESS SESSION LINKS AND GUEST ACCOUNTS (migration 0212;
// docs/auth.md "Guest accounts"). PR A's read-only link is a bearer link; a
// FULL-ACCESS link binds to the FIRST account that redeems it — an existing
// member's, or a new GUEST account made through the link the way an invite
// makes a member — so every keystroke is one person's.
//
// Holding a full-access link WITHOUT an account (its join page's "Continue
// as guest", GET /w/<token>/watch) is watching it READ-ONLY,
// exactly as a read link's holder does (operator decision): the link door
// hands every handler the link's read-only view (Share.ReadOnlyView), so it
// binds nothing — redeemed_by is never written there — and the link can
// still be claimed afterwards, by whoever claims it first. A claimed link
// stays watchable that way too; typing stays with the one account.
//
// What the grant opens, it opens THROUGH THE TEAM PATH'S OWN MACHINERY:
//
//   - the mirror routes a grant may reach are mirrorTeamRoutes' — ONE table
//     decides what each route does with another owner's session, for a team
//     member and a grant holder alike (mirrorTeamGate, whose grant arm is
//     mirrorGrantGate: a refused route is refused, a viewing route needs a
//     grant, a typing route a full one);
//   - the mirror plugin's chokepoint decides again, window by window
//     (mirror.ForGrant, accessWindow): a grant reaches the windows it names,
//     never the rest of the owner's;
//   - typing is the team operator's: the person's OWN fresh sign-in and a
//     host that runs -interactive. A grant types into the window NOW or not
//     at all: the send queue stays with the session's owner (a grant holder
//     is refused every /send-queue route, grantRefusedRoute);
//   - Postgres decides a third time (0212's guest policies).
//
// 🔴 A GUEST REACHES NOTHING BUT guestRoutes. admit answers every other route
// 404 for a guest principal, whatever its door, before any handler runs
// (refuseGuestElsewhere), and Postgres refuses a guest's insert into the
// estate tables (guest_none). TestAGuestReachesOnlyItsRoutes pins the set,
// both ways; TestAGuestReachesNothingElse drives the refusals.
// ---------------------------------------------------------------------------

// guestRoutes is EVERY route a guest account is served, with why. Everything
// else is 404 to a guest (refuseGuestElsewhere).
var guestRoutes = map[string]string{
	// Their shared sessions (session_guest.go).
	"GET /shared":                         "the sessions shared with them",
	"GET /shared/{id}":                    "one shared session's page",
	"GET /shared/{id}/asks":               "that session's own open questions",
	"POST /shared/{id}/asks/{ask}/answer": "answering one of that session's own questions",
	"POST /shared/redeem":                 "redeeming another full-access link with this account",
	"POST /shared/{id}/preview-handoff":   "a hand-off to the owner's preview gateway, for that session's window",
	// The session's own view and typing, through the team path's route table
	// (mirrorTeamRoutes) and its grant arm (mirrorGrantGate).
	"GET /mirror/view/ws":                "the session's Rendered stream",
	"GET /mirror/view/subagent":          "an opened subagent card's steps",
	"GET /mirror/terminal/ws":            "the session's screen; live keys with a fresh sign-in",
	"POST /mirror/view/send":             "typing into the session (its Claude pane)",
	"POST /mirror/terminal/send":         "typing into the session (its active pane)",
	"POST /mirror/confirm-send":          "a send that came back through the plain confirm page",
	"POST /auth/confirm":                 "Confirm it's you: the guest's own fresh sign-in",
	"POST /auth/confirm/passkey/options": "Confirm it's you, with a passkey",
	"POST /auth/confirm/passkey/verify":  "Confirm it's you, with a passkey",
}

// sharedPath is the guest's landing page: their shared sessions.
const sharedPath = "/shared"

// sharedSessionPath is the page of grant id.
func sharedSessionPath(id int64) string { return sharedPath + "/" + strconv.FormatInt(id, 10) }

// refuseGuestElsewhere answers a GUEST's request for any route outside
// guestRoutes — 404, as for a route that does not exist, so a guest learns
// nothing of the estate — and reports true. Home is sent to their shared
// sessions instead. Called by admit for every door.
func (s *Server) refuseGuestElsewhere(w http.ResponseWriter, r *http.Request, p authz.Principal) bool {
	if !p.Guest {
		return false
	}
	if _, ok := guestRoutes[r.Pattern]; ok {
		return false
	}
	if r.Method == http.MethodGet && (r.Pattern == "GET /" || r.Pattern == "GET /{$}") {
		http.Redirect(w, r, sharedPath, http.StatusSeeOther)
		return true
	}
	http.NotFound(w, r)
	return true
}

// --- the grant arm of the mirror route gate ------------------------------------

// MirrorGrantRefusal is what a grant holder is answered on a mirror route the
// table refuses for another owner's session (the chief panel, proposals,
// succession, suggested replies: those run on the OWNER's model or chief) and
// on the send queue (grantRefusedRoute).
const MirrorGrantRefusal = "this session was shared with you: its chief panel, proposals, succession, suggested replies and send queue stay with its owner"

// grantRefusedRoute reports whether pattern is one a GRANT refuses although
// the team table lets a team operator onto it: every /send-queue route. A
// grant types into its window now or not at all — nothing it queued outlives
// it, so there is no delivery re-check to get wrong.
func grantRefusedRoute(pattern string) bool {
	return strings.HasPrefix(patternPath(pattern), "/send-queue")
}

// mirrorGrantGate is mirrorTeamGate's arm for a principal who is NOT a member
// of owner o: their LIVE full-access grants on o's sessions are the one other
// way onto them. None: 404, the same answer as a host that does not exist. A
// route the table refuses: 403. Otherwise the request is aimed at o through
// its grants (aimThroughGrants) — a typing route needs a full grant, which
// every grant here is — and registered with the link's open views, so a
// revoke, an expiry or the window closing ends it.
func (s *Server) mirrorGrantGate(w http.ResponseWriter, r *http.Request, p authz.Principal, o int64, rule mirrorTeamRule) (*http.Request, func(), bool) {
	if s.ext.SessionShares == nil {
		http.NotFound(w, r)
		return nil, nil, false
	}
	// 🔴 THE WINDOW COMES FROM ONE PLACE, the one its handler reads
	// (grantRequestWindow), and the request is aimed at THAT window's grant
	// only: none named, or none of the person's live grants on it, is 404.
	host, session, window, named := grantRequestWindow(w, r)
	if !named {
		http.NotFound(w, r)
		return nil, nil, false
	}
	grants, err := s.ext.SessionShares.MyGrantsOn(r.Context(), o)
	if err != nil {
		s.logger.Printf("session share: read user %d's grants on %d: %v (refused)", p.UserID, o, err)
	}
	var keep []sessionshare.Share
	for _, g := range grants {
		if g.Host == host && g.Session == session && g.Window == window {
			keep = append(keep, g)
		}
	}
	grants = s.liveGrants(r.Context(), p.UserID, keep)
	if len(grants) == 0 {
		http.NotFound(w, r)
		return nil, nil, false
	}
	if rule == mirrorTeamRefused || grantRefusedRoute(r.Pattern) {
		http.Error(w, MirrorGrantRefusal, http.StatusForbidden)
		return nil, nil, false
	}
	// Every write a grant holder makes through it is audited, as the owner's
	// row, before it is attempted (session.share.guest.send).
	if r.Method == http.MethodPost {
		for _, g := range grants {
			if err := s.ext.SessionShares.AuditGuest(r.Context(), g.ID, p.UserID, sessionshare.ActionGuestSend, map[string]any{"route": r.Pattern}); err != nil {
				s.logger.Printf("session share: audit a write through link %d: %v", g.ID, err)
			}
		}
	}
	ctx, done, ok := s.shareLiveOpenAll(s.aimThroughGrants(r.Context(), p.UserID, o, grants), grants)
	if !ok {
		http.Error(w, SessionLinkTooManyViews, http.StatusTooManyRequests)
		return nil, nil, false
	}
	return r.WithContext(ctx), done, true
}

// grantRequestWindow is the window a request through a grant names, from the
// SAME place its handler reads it: a POST's form body (the sends read
// PostFormValue; the body is parsed here under the sends' own size bound, and
// the handler's parse is then a no-op), the query otherwise (the streams').
// named is false for no host or session.
func grantRequestWindow(w http.ResponseWriter, r *http.Request) (host, session, window string, named bool) {
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, mirror.MaxPaste*4)
		if err := r.ParseForm(); err != nil {
			return "", "", "", false
		}
		host, session, window = r.PostFormValue("host"), r.PostFormValue("session"), r.PostFormValue("window")
	} else {
		q := r.URL.Query()
		host, session, window = q.Get("host"), q.Get("session"), q.Get("window")
	}
	return host, session, window, host != "" && session != ""
}

// liveGrants is grants (the person's own, live in the store) less every one
// whose window has closed — its host lists it no more, or under another tmux
// server (sessionShareEnded, which records the end). 🔴 THE ONE LIVENESS RULE
// a grant is held to, beside the store's own (revoked, ended, expired): the
// route gate, the shared session's page and its questions all go through it.
func (s *Server) liveGrants(ctx context.Context, person int64, grants []sessionshare.Share) []sessionshare.Share {
	var out []sessionshare.Share
	for _, g := range grants {
		if !s.sessionShareEnded(s.aimThroughGrants(ctx, person, g.OwnerID, []sessionshare.Share{g}), g) {
			out = append(out, g)
		}
	}
	return out
}

// aimThroughGrants is ctx aimed at owner's sessions through person's grants
// (mirror.ForGrant). 🔴 THE ONE CALLER OF mirror.ForGrant
// (TestOnlyTheMirrorGrantGateAimsThroughAGrant): every grant it is handed was
// read as person's own and live.
func (s *Server) aimThroughGrants(ctx context.Context, person, owner int64, grants []sessionshare.Share) context.Context {
	g := mirror.Grant{Owner: owner, Person: person}
	for _, x := range grants {
		g.Windows = append(g.Windows, mirror.GrantWindow{Host: x.Host, Session: x.Session, Window: x.Window, Operate: x.Kind == sessionshare.KindFull})
	}
	return mirror.ForGrant(ctx, g)
}

// shareLiveOpenAll registers ctx with each of grants' open views (shareLiveOpen)
// and returns the context to serve under — ended by the first of them to end
// — and its unregister; ok is false, with nothing registered, when one of
// them already holds sessionLinkMaxViews open views.
func (s *Server) shareLiveOpenAll(ctx context.Context, grants []sessionshare.Share) (context.Context, func(), bool) {
	var dones []func()
	undo := func() {
		for _, d := range dones {
			d()
		}
	}
	for _, g := range grants {
		next, done, ok := s.shareLiveOpen(ctx, g)
		if !ok {
			undo()
			return nil, nil, false
		}
		ctx = next
		dones = append(dones, done)
	}
	return ctx, undo, true
}

// grantOfRequest is the caller's own live grant {id} names, false for none —
// live in the store, and its window still the one it was made on
// (liveGrants).
func (s *Server) grantOfRequest(r *http.Request) (sessionshare.Share, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || s.ext.SessionShares == nil {
		return sessionshare.Share{}, false
	}
	grants, err := s.ext.SessionShares.MyGrants(r.Context())
	if err != nil {
		s.logger.Printf("session share: read a person's grants: %v", err)
		return sessionshare.Share{}, false
	}
	p, _ := authz.From(r.Context())
	for _, g := range grants {
		if g.ID == id {
			if live := s.liveGrants(r.Context(), p.UserID, []sessionshare.Share{g}); len(live) == 1 {
				return g, true
			}
			return sessionshare.Share{}, false
		}
	}
	return sessionshare.Share{}, false
}

// sharedGrantCtx is ctx acting THROUGH grant g (db.WithShareGrant): the one
// place a request may read or answer the asks of g's session (0212's
// guest_read and guest_answer require it). 🔴 Only the shared session's own
// routes call it, after grantOfRequest.
func sharedGrantCtx(ctx context.Context, g sessionshare.Share) context.Context {
	return db.WithShareGrant(ctx, g.ID)
}

// --- the routes -----------------------------------------------------------------

func (s *Server) registerSessionGuestRoutes(mux Mux) {
	mux.HandleFunc("GET "+sharedPath, s.requireSession(s.handleSharedList))
	mux.HandleFunc("GET "+sharedPath+"/{id}", s.requireSession(s.handleSharedSession))
	mux.HandleFunc("GET "+sharedPath+"/{id}/asks", s.requireSession(s.handleSharedAsks))
	mux.HandleFunc("POST "+sharedPath+"/{id}/asks/{ask}/answer", s.requireOperatorWrite(s.handleSharedAskAnswer))
	mux.HandleFunc("POST "+sharedPath+"/redeem", s.requireOperatorWrite(s.handleSharedRedeem))
	// A new guest account through a full-access link: no account yet, the
	// link in the body is the authority (as an invite's).
	mux.HandleFunc("POST "+sharedPath+"/join", s.handleSharedJoin)
}

// handleSharedList is GET /shared: the sessions shared with the caller. One
// goes straight to its page.
func (s *Server) handleSharedList(w http.ResponseWriter, r *http.Request) {
	if s.ext.SessionShares == nil {
		http.NotFound(w, r)
		return
	}
	grants, err := s.ext.SessionShares.MyGrants(r.Context())
	if err != nil {
		s.logger.Printf("session share: list a person's grants: %v", err)
		s.renderNotice(w, r, http.StatusServiceUnavailable, "Something went wrong", "Try again in a moment.")
		return
	}
	if len(grants) == 1 {
		http.Redirect(w, r, sharedSessionPath(grants[0].ID), http.StatusSeeOther)
		return
	}
	var b strings.Builder
	b.WriteString(`<div class="flex flex-col gap-3"><h1 class="text-base font-semibold text-fg">Sessions shared with you</h1>`)
	if len(grants) == 0 {
		b.WriteString(`<p class="text-sm text-fg2">Nothing is shared with you right now. A session someone shares with you shows here until its link stops working.</p>`)
	}
	now := s.now()
	for _, g := range grants {
		b.WriteString(`<a class="rounded-lg border border-line bg-s1 px-3 py-2 text-sm" data-shared="` + strconv.FormatInt(g.ID, 10) + `" href="` +
			html.EscapeString(sharedSessionPath(g.ID)) + `">A shared session, ` + ui.PlainUntilHTML(g.ExpiresAt, now) + `</a>`)
	}
	b.WriteString(`</div>`)
	writeAuthDocument(w, http.StatusOK, s.uiBrand(r.Context()), "Shared with you", b.String(), keepSignedIn)
}

// handleSharedSession is GET /shared/{id}: one shared session, to the person
// its grant is bound to — its transcript or screen, its composer when its host
// takes typing, and its own open questions.
func (s *Server) handleSharedSession(w http.ResponseWriter, r *http.Request) {
	g, ok := s.grantOfRequest(r)
	if !ok || s.ext.Mirror == nil {
		http.NotFound(w, r)
		return
	}
	p, _ := authz.From(r.Context())
	ctx := s.aimThroughGrants(r.Context(), p.UserID, g.OwnerID, []sessionshare.Share{g})
	r = r.WithContext(ctx)
	h, e, _, _, ok := s.mirrorEntry(r, g.Host, g.Session, g.Window)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ref := ui.MirrorRef{Owner: g.OwnerID, Host: g.Host, Session: g.Session, Window: g.Window}
	v := ui.SessionLinkView{
		Brand:   s.uiBrand(ctx),
		Title:   "",
		Until:   g.ExpiresAt,
		Self:    sharedSessionPath(g.ID),
		Offline: !h.Online,
		Full:    true,
		AsksSrc: sharedSessionPath(g.ID) + "/asks",
	}
	if e.HasRenderedView() {
		v.ViewWS, v.SubagentSrc = ref.ViewWSPath(), ref.SubagentPath()
	} else {
		v.TerminalWS = ref.TerminalWSPath()
		v.LiveKeys = h.Interactive && stepup.Fresh(ctx, s.stepUpNow())
	}
	if !h.Interactive {
		v.Note = ui.SharedReadOnlyHostNote
	} else {
		v.Composer = &ui.ComposerView{SendPath: ui.MirrorSendPath, Host: g.Host, Session: g.Session, Window: g.Window, Owner: g.OwnerID,
			Placeholder: "Message this session…", Aria: "Message this session", Nonce: newSendNonce(), Pinned: false}
		if !e.HasRenderedView() {
			v.Composer.SendPath = ui.MirrorTerminalSendPath
		}
		v.StepUp = s.stepUpView(r)
	}
	var frameSrc string
	v.Previews, frameSrc = s.sharePreviewChips(ctx, g, e, sharedSessionPath(g.ID)+"/preview-handoff")
	noStore(w)
	// 🔴 NOT sessionLinkHeaders: its no-referrer is for a path that carries a
	// link's token, and /shared/{id} carries none. Under no-referrer a browser
	// sends `Origin: null` on this page's native form POSTs (answering a
	// question), and their routes' requireSameOrigin (requireOperatorWrite)
	// refuses `Origin: null` whatever Sec-Fetch-Site says, by design (auth.go).
	// The app-wide same-origin
	// (securityHeaders) sends muster's real Origin and still no Referer to any
	// other origin, such as the preview gateway this page frames.
	if frameSrc != "" {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy("'none'", frameSrc))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.SessionLinkPage(v).Render(w); err != nil {
		s.logger.Printf("session share: render a shared session's page: %v", err)
	}
}

// sharedAsk is ask id if it is an open question the granted WINDOW raised:
// its host, and the conversation the window shows NOW (a link follows the
// window, so after a /clear the new conversation's questions are the ones it
// answers). Read as the caller: 0212's guest_read shows a grant holder the
// asks of the hosts they hold a live grant on, and this narrows it to the
// window's own conversation.
func (s *Server) sharedAsk(ctx context.Context, g sessionshare.Share, id int64) (attention.Ask, bool) {
	if s.ext.Attention == nil {
		return attention.Ask{}, false
	}
	key := s.sharedWindowKey(ctx, g)
	if key == "" {
		return attention.Ask{}, false
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil {
		return attention.Ask{}, false
	}
	return a, a.Kind == attention.KindAsk && a.Owner == g.OwnerID && a.Asker.MirrorHost == g.Host && a.Asker.MirrorSession == key
}

// sharedWindowKey is the conversation grant g's window shows now (its
// mirror.SessionView.SessionKey), read through the grant; "" when its host is
// offline, the window is gone, or it runs no conversation.
func (s *Server) sharedWindowKey(ctx context.Context, g sessionshare.Share) string {
	if s.ext.Mirror == nil {
		return ""
	}
	p, _ := authz.From(ctx)
	ctx = s.aimThroughGrants(ctx, p.UserID, g.OwnerID, []sessionshare.Share{g})
	for _, h := range s.teamHostsOf(ctx, g.OwnerID) {
		if h.Host != g.Host || !h.Online {
			continue
		}
		if e, ok := h.Find(g.Session, g.Window); ok && (g.Window == "" || e.Window == g.Window) {
			return e.SessionKey()
		}
	}
	return ""
}

// handleSharedAsks is GET /shared/{id}/asks: the session's own open
// questions, each with its answers (a fragment the page polls).
func (s *Server) handleSharedAsks(w http.ResponseWriter, r *http.Request) {
	g, ok := s.grantOfRequest(r)
	if !ok || s.ext.Attention == nil {
		http.NotFound(w, r)
		return
	}
	ctx := sharedGrantCtx(r.Context(), g)
	open, err := s.ext.Attention.Open(ctx)
	if err != nil {
		s.logger.Printf("session share: read a shared session's asks: %v", err)
		http.Error(w, "the questions could not be read just now", http.StatusServiceUnavailable)
		return
	}
	var asks []ui.SharedAsk
	for _, a := range open {
		if mine, ok := s.sharedAsk(ctx, g, a.ID); ok {
			asks = append(asks, ui.SharedAsk{ID: mine.ID, Question: mine.Question, Options: mine.Options,
				Action: sharedSessionPath(g.ID) + "/asks/" + strconv.FormatInt(mine.ID, 10) + "/answer"})
		}
	}
	noStore(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.SharedAsksFragment(asks).Render(w); err != nil {
		s.logger.Printf("session share: render a shared session's asks: %v", err)
	}
}

// SharedAskRefusal is the answer to a question that is not the shared
// session's own (or no longer open).
const SharedAskRefusal = "this question is not one this session asked, or it has been answered"

// handleSharedAskAnswer is POST /shared/{id}/asks/{ask}/answer (answer): the
// ONE answer path (answerAskFrom), as the caller — who is recorded as the
// answerer — for a question the granted session itself raised only.
func (s *Server) handleSharedAskAnswer(w http.ResponseWriter, r *http.Request) {
	g, ok := s.grantOfRequest(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("ask"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	ctx := sharedGrantCtx(r.Context(), g)
	if _, mine := s.sharedAsk(ctx, g, id); !mine {
		http.Error(w, SharedAskRefusal, http.StatusForbidden)
		return
	}
	answer := r.PostFormValue("answer")
	if _, err := s.answerAskFrom(ctx, id, answer, attention.AnswerSource{}); err != nil {
		s.logger.Printf("session share: a shared session's ask %d: %v", id, err)
		http.Error(w, SharedAskRefusal, http.StatusConflict)
		return
	}
	p, _ := authz.From(r.Context())
	if err := s.ext.SessionShares.AuditGuest(r.Context(), g.ID, p.UserID, sessionshare.ActionGuestAnswer, map[string]any{"ask": id}); err != nil {
		s.logger.Printf("session share: audit an answer through link %d: %v", g.ID, err)
	}
	http.Redirect(w, r, sharedSessionPath(g.ID), http.StatusSeeOther)
}

// The redemption's words.
const (
	// SharedLinkTaken: a full-access link another account already redeemed.
	SharedLinkTaken = "This link is already in use by someone else. Ask the person who shared it for a new one."
	// SharedLinkGone: no such live full-access link.
	SharedLinkGone = "This link does not exist, or no longer works."
)

// handleSharedRedeem is POST /shared/redeem (token): the signed-in person
// takes a full-access link — its first redemption binds it to them; their own
// estate is unchanged — and lands on the session.
func (s *Server) handleSharedRedeem(w http.ResponseWriter, r *http.Request) {
	if s.ext.SessionShares == nil {
		http.NotFound(w, r)
		return
	}
	p, _ := authz.From(r.Context())
	g, err := s.ext.SessionShares.Redeem(r.Context(), postedLinkToken(r), p.UserID)
	switch {
	case errors.Is(err, sessionshare.ErrAlreadyRedeemed):
		s.renderNotice(w, r, http.StatusConflict, "This link is taken", SharedLinkTaken)
		return
	case err != nil:
		if !errors.Is(err, sessionshare.ErrNotFound) {
			s.logger.Printf("session share: redeem: %v", err)
		}
		s.renderNotice(w, r, http.StatusNotFound, "This link no longer works", SharedLinkGone)
		return
	}
	http.Redirect(w, r, sharedSessionPath(g.ID), http.StatusSeeOther)
}

// handleSharedJoin is POST /shared/join (token, display_name, email,
// password, password2): a new GUEST account through a full-access link, made
// the way an invite makes a member (users.CreateGuest beside RedeemInvite):
// the GoTrue user created confirmed, the account and the link's binding in
// one transaction, then a real sign-in. GoTrue mode only.
func (s *Server) handleSharedJoin(w http.ResponseWriter, r *http.Request) {
	if s.inviteRefusal(w, r) {
		return
	}
	if s.ext.SessionShares == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	ip := clientIP(r)
	if !s.inviteLimits.ip.take(ip, s.gt.now(), inviteIPWindow, inviteIPLimit) {
		s.renderNotice(w, r, http.StatusTooManyRequests, "Too many attempts", "Wait a minute and try again.")
		return
	}
	token := postedLinkToken(r)
	email := strings.TrimSpace(r.PostFormValue("email"))
	name := strings.TrimSpace(r.PostFormValue("display_name"))
	pw, pw2 := r.PostFormValue("password"), r.PostFormValue("password2")
	form := func(code int, problem string) {
		writeAuthDocument(w, code, s.uiBrand(r.Context()), "Join this session",
			sharedJoinForm(sharedJoinView{Token: token, Email: email, Name: name, Problem: problem, Visitor: s.sharedJoinVisitorOf(w, r), SignUpOn: s.auth.goTrueMode()}), authDocTop)
	}
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		form(http.StatusBadRequest, "Enter a valid email address.")
		return
	}
	if name == "" || utf8.RuneCountInString(name) > 80 {
		form(http.StatusBadRequest, "Enter your name (under 80 characters).")
		return
	}
	if len(pw) < gotrue.MinPasswordLength {
		form(http.StatusBadRequest, "The password must be at least 12 characters.")
		return
	}
	if pw != pw2 {
		form(http.StatusBadRequest, "The two passwords are different.")
		return
	}
	var bound sessionshare.Share
	create, undo, createErr := s.gotrueCreate(r, ip, email, pw, "guest")
	_, err := s.gt.Accounts.CreateGuest(r.Context(), email, name, create, undo, func(ctx context.Context, tx pgx.Tx, uid int64) error {
		var berr error
		bound, berr = s.ext.SessionShares.BindTx(ctx, tx, token, uid)
		return berr
	})
	switch {
	case errors.Is(err, sessionshare.ErrAlreadyRedeemed):
		s.renderNotice(w, r, http.StatusConflict, "This link is taken", SharedLinkTaken)
		return
	case errors.Is(err, sessionshare.ErrNotFound):
		s.renderNotice(w, r, http.StatusNotFound, "This link no longer works", SharedLinkGone)
		return
	case errors.Is(err, users.ErrEmailTaken):
		form(http.StatusConflict, "That email already has an account here: sign in with it instead.")
		return
	case nameRefused(err):
		form(http.StatusBadRequest, nameCharSentence("Your name", err))
		return
	case err != nil && *createErr != nil:
		s.logger.Printf("session share: GoTrue create for a guest failed: %v", *createErr)
		form(http.StatusBadGateway, "Accounts can't be made right now. Try again shortly.")
		return
	case err != nil:
		s.logger.Printf("session share: make a guest: %v", err)
		form(http.StatusInternalServerError, "The account could not be made. Try again.")
		return
	}
	s.signInNewLogin(w, r, ip, email, pw, sharedSessionPath(bound.ID))
}

// sharedJoinView is what the page a full-access link opens draws.
type sharedJoinView struct {
	Token string
	// Email, Name and Problem are a failed sign-up's: what was typed, and why
	// it was refused. A Problem opens the sign-up form.
	Email, Name, Problem string
	// SignUp opens the sign-up form: the no-JavaScript route to it (GET
	// /w/<token>?signup=1, sharedJoinSignUpQuery). With JavaScript, Sign up
	// and Back switch the card in place (sharedJoinJS).
	SignUp bool
	// Visitor is who this browser is signed in as (sharedJoinVisitorOf).
	Visitor sharedJoinVisitor
	// SignUpOn draws Sign up and its form: GoTrue mode only, where a guest
	// account can be made (handleSharedJoin).
	SignUpOn bool
}

// sharedJoinVisitor is who opened a join page: SignedIn, and the name its
// Continue button says ("" for one muster cannot read: "Continue with my
// account").
type sharedJoinVisitor struct {
	SignedIn bool
	Name     string
}

// sharedJoinSignUpQuery is the join page's no-JavaScript route to its
// sign-up form: GET /w/<token>?signup=1.
const sharedJoinSignUpQuery = "signup"

// sharedJoinLoginHref is the join page's Log in: the sign-in page, with a
// next that brings the visitor back to this same join page (safeReturnTo
// keeps a /w/<token> path as it is). 🔴 THE TOKEN RIDES IN THAT QUERY. muster
// writes no query anywhere: the access log and every span carry the path
// only (accessLogPath, telemetry.Middleware), and both pages send a Referer to
// muster alone (writeDocumentHeaders' same-origin).
func sharedJoinLoginHref(token string) string {
	return loginPath + "?next=" + url.QueryEscape(sessionshare.Path(token))
}

// sharedJoinVisitorOf is who r's browser is signed in as, read from its own
// session cookies — NOT from the request's principal, which on a link's page
// is the link door's (the owner's): the session the login page reads
// (resolveGoTrueSession; a refreshed pair is set on w, as every reader of it
// does). GoTrue mode only: a full-access link is (fullLinksOn), so in password
// mode nobody is read and the page offers Log in.
func (s *Server) sharedJoinVisitorOf(w http.ResponseWriter, r *http.Request) sharedJoinVisitor {
	if !s.auth.goTrueMode() || s.gt == nil {
		return sharedJoinVisitor{}
	}
	sess, err := s.resolveGoTrueSession(r)
	if err != nil {
		return sharedJoinVisitor{}
	}
	if sess.refreshed != nil {
		s.setGoTrueCookies(w, *sess.refreshed)
	}
	return sharedJoinVisitor{SignedIn: true, Name: sharedJoinName(sess.user)}
}

// sharedJoinName is the name a visitor's Continue button says: their display
// name, else their email (it is their own), else "".
func sharedJoinName(u users.User) string {
	if n := strings.Join(strings.Fields(u.DisplayName), " "); n != "" {
		return n
	}
	return strings.TrimSpace(u.Email)
}

// The join page's words.
const (
	// SharedJoinHeading is the card's heading.
	SharedJoinHeading = "You've been invited to a session"
	// SharedJoinGuestWords is the line under Continue as guest.
	SharedJoinGuestWords = "Watch only: you can't type or answer."
	// SharedJoinAccountWords is the sign-up form's first line: what the
	// account it makes reaches.
	SharedJoinAccountWords = "Make an account to join: it lets you into this session and nothing else."
)

// sharedJoinIcon is ui kit icon name, inline, sized for a button's label.
func sharedJoinIcon(name string) string {
	var b strings.Builder
	_ = ui.IconSVG(name, "h-5 w-5").Render(&b)
	return b.String()
}

// The join page's buttons: one full-width row each, an icon and its words.
const (
	sharedJoinPrimary   = "press flex min-h-[44px] w-full items-center justify-center gap-2 rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent transition hover:bg-accent/90"
	sharedJoinSecondary = "press flex min-h-[44px] w-full items-center justify-center gap-2 rounded-md bg-s2 px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-line"
)

// sharedJoinForm is the page a full-access link opens: ONE card, with three
// choices — Sign up (a guest account through the link), Log in (and come
// back here), Continue as guest (watch read-only, /watch) — or, for a
// browser already signed in, Continue as <them> in place of the first two.
// Sign up opens the sign-up form in the same card (#shared-join-form), with
// Back to the choices. Both panes are drawn and one is hidden, so the switch
// is in place with JavaScript (sharedJoinJS) and a plain link without it
// (?signup=1, and the page itself).
func sharedJoinForm(v sharedJoinView) string {
	field := func(id, fname, label, typ, auto, value string) string {
		return `<label for="` + id + `" class="text-sm font-medium text-fg">` + label + `</label>
<input id="` + id + `" name="` + fname + `" type="` + typ + `" autocomplete="` + auto + `" required value="` + html.EscapeString(value) + `"
 class="min-h-[44px] rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus">`
	}
	tok := `<input type="hidden" name="token" value="` + html.EscapeString(v.Token) + `">`
	page := sessionshare.Path(v.Token)
	open := v.SignUpOn && (v.Problem != "" || (v.SignUp && !v.Visitor.SignedIn))
	hidden := func(h bool) string {
		if h {
			return " hidden"
		}
		return ""
	}
	var account string
	if v.Visitor.SignedIn {
		words := "Continue with my account"
		if v.Visitor.Name != "" {
			words = "Continue as " + v.Visitor.Name
		}
		account = `<form method="POST" action="` + sharedPath + `/redeem">
` + tok + `
<button id="shared-continue" type="submit" class="` + sharedJoinPrimary + `">` + sharedJoinIcon("log-in") + `<span class="min-w-0 truncate">` + html.EscapeString(words) + `</span></button>
</form>`
	} else {
		if v.SignUpOn {
			account = `<a id="shared-signup" href="` + html.EscapeString(page+"?"+sharedJoinSignUpQuery+"=1") + `" data-join-open class="` + sharedJoinPrimary + `">` + sharedJoinIcon("person-plus") + `Sign up</a>
`
		}
		account += `<a id="shared-login" href="` + html.EscapeString(sharedJoinLoginHref(v.Token)) + `" class="` + sharedJoinSecondary + `">` + sharedJoinIcon("log-in") + `Log in</a>`
	}
	out := `<div id="shared-join" class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">` + html.EscapeString(SharedJoinHeading) + `</h1>
<p class="text-sm text-fg2">` + html.EscapeString(ui.SharedFullWords) + `</p>
<div id="shared-join-choices" class="flex flex-col gap-3"` + hidden(open) + `>
` + account + `
<div class="flex flex-col gap-1">
<a id="shared-watch" href="` + html.EscapeString(page+"/watch") + `" aria-describedby="shared-watch-words" class="` + sharedJoinSecondary + `">` + sharedJoinIcon("eye") + `Continue as guest</a>
<p id="shared-watch-words" class="text-center text-xs text-fg2">` + html.EscapeString(SharedJoinGuestWords) + `</p>
</div>
</div>`
	// The sign-up form: drawn for a browser that may use it (signed out, or
	// one whose sign-up just failed), hidden until opened.
	if v.SignUpOn && (!v.Visitor.SignedIn || open) {
		out += `
<form id="shared-join-form" method="POST" action="` + sharedPath + `/join" class="flex flex-col gap-4"` + hidden(!open) + `>
<p id="shared-join-account-words" class="text-sm text-fg2">` + html.EscapeString(SharedJoinAccountWords) + `</p>
` + problemNode(v.Problem) + `
` + field("join-name", "display_name", "Your name", "text", "name", v.Name) + `
` + field("join-email", "email", "Email", "email", "username", v.Email) + `
` + field("join-password", "password", "Password (at least 12 characters)", "password", "new-password", "") + `
` + field("join-password2", "password2", "Password again", "password", "new-password", "") + `
` + tok + `
<button type="submit" class="` + sharedJoinPrimary + `">` + sharedJoinIcon("person-plus") + `Sign up</button>
<a id="shared-join-back" href="` + html.EscapeString(page) + `" data-join-back class="` + sharedJoinSecondary + `">` + sharedJoinIcon("chevron-left") + `Back</a>
</form>`
	}
	return out + `
</div>
<script>` + sharedJoinJS + `</script>`
}

// sharedJoinJS switches the join card between its choices and its sign-up
// form in place. Sign up and Back are links, which without it load the page
// again (?signup=1, and the page itself). A click with a modifier is left to
// the browser.
const sharedJoinJS = `(function () {
  var card = document.getElementById('shared-join');
  var choices = document.getElementById('shared-join-choices');
  var form = document.getElementById('shared-join-form');
  if (!card || !choices || !form) { return; }
  card.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('[data-join-open], [data-join-back]');
    if (!a || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) { return; }
    e.preventDefault();
    var opening = a.hasAttribute('data-join-open');
    choices.hidden = opening;
    form.hidden = !opening;
    var to = document.getElementById(opening ? 'join-name' : 'shared-signup');
    if (to) { to.focus({ preventScroll: true }); }
  });
})();`
