package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// SHARING ONE MIRRORED SESSION (internal/sessionshare, migration 0211;
// docs/auth.md "Sharing one session", docs/mirroring.md "Sharing a session").
//
// The OWNER makes a link to one of their own mirrored windows on its Share
// page (/session-shares), choosing how long it lasts; the page lists the
// window's live links — what each lets its holder do, until when, whether
// someone is watching now — each with Revoke.
//
// The HOLDER of a read-only link opens /w/<token>: a page with that window's
// transcript (or, for a window with no rendered view, its screen) and its live
// updates, and nothing else — no navigation, no composer, no other session.
//
// 🔴 THE LINK IS THE ONLY CREDENTIAL ON /w/, AND IT REACHES ONE WINDOW.
// requireSessionLink looks the token up once, under System, then admits the
// request as the session's OWNER through authz.ViaSessionLink — with role
// member and no teams, whatever the owner is — and puts the link on the
// context. Every handler here takes the window from THAT link, never from the
// request: a query naming another host, session or window is overwritten, so
// the holder reaches the one window the owner shared. The routes the door
// opens are one ledger (sessionLinkRoutes) that a test pins both ways.
//
// 🔴 A LINK THAT IS NOT LIVE IS ONE ANSWER: unknown, malformed, expired,
// revoked or ended — sessionLinkGone's 404, byte for byte, so the answer says
// nothing about which. Failed lookups are counted per client address and
// refused 429 past sessionLinkMissLimit a minute, BEFORE the lookup: the
// browser listener faces the internet, and a guesser must not be able to make
// the database work. (The cost: someone behind the same address as a guesser
// waits a minute.)
//
// 🔴 A LINK NAMES ONE WINDOW FOR GOOD: (host, session, window id) AND the
// host's tmux SERVER (Target.TmuxServer). tmux numbers window ids from @0
// again in a new server, so after a reboot "@0" is some other window; the link
// names the server it was made under, and a host that lists the window under
// another server has closed it. A host that does not report its server (an
// older muster-mirror) cannot make a link at all.
//
// 🔴 AN OPEN VIEW ENDS WITHIN 10 SECONDS of the link expiring (its context's
// deadline is the expiry itself), being revoked (at once: shareLiveClose; the
// chart runs one replica) or its window closing (the sweep, every
// shareLiveSweepEvery). The link follows the WINDOW, not the conversation in
// it: a /clear or a Claude Code restart there keeps it. The window has closed
// when its host is online and lists it no more, or under another tmux server;
// muster then records the link as ended, for good. The same check runs on
// EVERY live link of an owner whenever one of their hosts connects, changes
// its list or drops (sessionSharesHostsChanged) — opened or not — and on
// every lookup. A link holds at most sessionLinkMaxViews open views at once,
// its anonymous watchers and its bound account's together, with one of them
// kept for the account (shareViewAllowed), so one link's holders cannot take
// all of the host's view slots from its owner.
//
// A link that ended because its window went away is not lost: its owner can
// point it at the session's current window (session_share_repoint.go), which
// writes a new row for it, so a link's id still names one window for good.
//
// A FULL-ACCESS link is watched here too, read-only and without an account
// (its join page's "Continue as guest"): the door hands every
// handler its read-only view (sessionshare.Share.ReadOnlyView), which binds
// nothing.
// ---------------------------------------------------------------------------

// The owner's routes.
const (
	sessionSharesPath = "/session-shares"
)

// sessionLinkGone is the one body every refused link gets.
const sessionLinkGone = "This link does not exist, or no longer works.\n"

// The link door's limits. Vars so a test can lower them.
var (
	// sessionLinkMissLimit: failed lookups per client address per
	// sessionLinkWindow; past it the address is answered 429 before any
	// lookup, until the window passes.
	sessionLinkMissLimit = 30
	sessionLinkWindow    = time.Minute
)

// shareLiveSweepEveryDefault is how often the open views' sweep runs: well
// inside the 10 seconds a window's closing has to
// reach an open view in.
const shareLiveSweepEveryDefault = 4 * time.Second

func (s *Server) shareLiveSweepEvery() time.Duration {
	if s.shareLiveEvery > 0 {
		return s.shareLiveEvery
	}
	return shareLiveSweepEveryDefault
}

// sessionSharesOn reports whether links are served: a store and the mirror.
func (s *Server) sessionSharesOn() bool { return s.ext.SessionShares != nil && s.ext.Mirror != nil }

// sessionLinkRoutes is EVERY route the session link door opens, with what it
// does. TestTheSessionLinkDoorOpensExactlyItsRoutes pins it to the routes
// registered with requireSessionLink, both ways.
var sessionLinkRoutes = map[string]string{
	"GET " + sessionshare.Prefix + "{token}":                  "the holder's page: the window's transcript or screen (a full-access link's: its join page)",
	"GET " + sessionshare.Prefix + "{token}/watch":            "watching read-only without an account (a full-access link's join page offers it; a read link's page again)",
	"GET " + sessionshare.Prefix + "{token}/ws":               "the window's Rendered stream",
	"GET " + sessionshare.Prefix + "{token}/terminal/ws":      "the window's screen, read-only",
	"GET " + sessionshare.Prefix + "{token}/subagent":         "an opened subagent card's steps",
	"POST " + sessionshare.Prefix + "{token}/preview-handoff": "a hand-off to the owner's preview gateway, for the shared window (session_preview.go)",
}

func (s *Server) registerSessionShareRoutes(mux Mux) {
	// The holder's: the link is the credential (requireSessionLink).
	mux.HandleFunc("GET "+sessionshare.Prefix+"{token}", s.requireSessionLink(s.handleSessionLinkPage))
	mux.HandleFunc("GET "+sessionshare.Prefix+"{token}/watch", s.requireSessionLink(s.handleSessionLinkWatch))
	mux.HandleFunc("GET "+sessionshare.Prefix+"{token}/ws", s.requireSessionLink(s.handleSessionLinkViewWS))
	mux.HandleFunc("GET "+sessionshare.Prefix+"{token}/terminal/ws", s.requireSessionLink(s.handleSessionLinkTerminalWS))
	mux.HandleFunc("GET "+sessionshare.Prefix+"{token}/subagent", s.requireSessionLink(s.handleSessionLinkSubagent))
	// The owner's: a signed-in session; writes same-origin too.
	mux.HandleFunc("GET "+sessionSharesPath, s.requireSession(s.handleSessionSharesPage))
	mux.HandleFunc("POST "+sessionSharesPath, s.requireOperatorWrite(s.handleSessionShareCreate))
	mux.HandleFunc("POST "+sessionSharesPath+"/{id}/revoke", s.requireOperatorWrite(s.handleSessionShareRevoke))
	mux.HandleFunc(sessionShareRepointGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleSessionShareRepoint, sessionShareRepointGate)))
}

// --- the link door ------------------------------------------------------------

// sessionLinkCtxKey carries the admitted link to its handler.
type sessionLinkCtxKey struct{}

// sessionLinkOf is the link requireSessionLink admitted.
func sessionLinkOf(ctx context.Context) (sessionshare.Share, bool) {
	l, ok := ctx.Value(sessionLinkCtxKey{}).(sessionshare.Share)
	return l, ok
}

// refuseSessionLink is the one refusal of a link.
func refuseSessionLink(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(sessionLinkGone))
}

// SessionLinkReadOnlyRefusal is what a read-only link's holder is answered on
// a request to type (403).
const SessionLinkReadOnlyRefusal = "this link lets you watch this session, not type into it"

// SessionLinkThrottled is what an address past the failed-lookup limit is
// answered (429).
const SessionLinkThrottled = "Too many requests for links that do not exist. Wait a minute.\n"

// requireSessionLink admits a request holding a live session link, as the
// session's owner through authz.ViaSessionLink, with the link on its context.
//
// 🔴 NO OTHER CREDENTIAL IS READ: not a session cookie, not a bearer.
func (s *Server) requireSessionLink(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The store alone: a link whose window the mirror cannot reach (no
		// plugin) is refused by its handler, with the same answer.
		if s.ext.SessionShares == nil {
			refuseSessionLink(w)
			return
		}
		key := clientIP(r)
		if s.shareLive.misses.count(key, s.now(), sessionLinkWindow) >= sessionLinkMissLimit {
			w.Header().Set("Retry-After", "60")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, strings.TrimSuffix(SessionLinkThrottled, "\n"), http.StatusTooManyRequests)
			return
		}
		miss := func() {
			s.shareLive.misses.add(key, s.now(), sessionLinkWindow)
			refuseSessionLink(w)
		}
		l, err := s.ext.SessionShares.ByToken(r.Context(), r.PathValue("token"))
		if err != nil {
			if !errors.Is(err, sessionshare.ErrNotFound) {
				s.logger.Printf("session share: link lookup failed: %v", err)
			}
			miss()
			return
		}
		if l.OwnerID <= 0 {
			miss()
			return
		}
		// 🔴 A FULL-ACCESS LINK IS A BEARER LINK ONLY FOR WATCHING. Behind
		// this door it is its READ-ONLY VIEW (Share.ReadOnlyView: kind read,
		// bound to nobody) on every route, so each handler here serves it
		// exactly as a read link — no live keys, the read role on a preview
		// hand-off, an anonymous audit row — and nothing here ever binds it.
		// Typing, its questions and a full preview are reached as the account
		// it binds to (session_guest.go), never by holding the link.
		if l.Kind == sessionshare.KindFull {
			l = l.ReadOnlyView()
		}
		ctx := context.WithValue(r.Context(), sessionLinkCtxKey{}, l)
		s.admit(w, r.WithContext(ctx), func(w http.ResponseWriter, r *http.Request) {
			// The window must still be the one the link was made on: one its
			// host no longer lists, or lists under another tmux server, ends
			// the link — the same 404 (checked as the owner, so after admit).
			if s.sessionShareEnded(r.Context(), l) {
				miss()
				return
			}
			next(w, r)
		}, s.sessionLinkPrincipal(r.Context(), l))
	}
}

// sessionLinkPrincipal is who a link's request acts as: the session's OWNER,
// through the link door — with role MEMBER and no team memberships, whatever
// the owner is, so nothing an admin's request may see (an admin's error
// detail, say) reaches a link's holder.
func (s *Server) sessionLinkPrincipal(ctx context.Context, l sessionshare.Share) authz.Principal {
	p := s.principalFor(ctx, l.OwnerID, authz.ViaSessionLink)
	p.Role, p.Teams = authz.RoleMember, ""
	return p
}

// sessionShareEnded reports whether l's window has closed — its host is
// online and lists it no more, or lists it under another tmux server than the
// link was made under — and, when it has, records the link as ended (for
// good). ctx acts as the link's owner. An offline host ends nothing: until it
// is back, nothing of it can be shown.
func (s *Server) sessionShareEnded(ctx context.Context, l sessionshare.Share) bool {
	if s.ext.Mirror == nil {
		return true
	}
	hosts := s.ext.Mirror.Hosts(ctx)
	if requestOwner(ctx) != l.OwnerID {
		// A grant holder's request, aimed at the owner through its grant.
		hosts = s.teamHostsOf(ctx, l.OwnerID)
	}
	var h mirror.HostView
	found := false
	for _, x := range hosts {
		if x.Host == l.Host {
			h, found = x, true
			break
		}
	}
	if !found || !h.Online {
		return false
	}
	e, listed := h.Find(l.Session, l.Window)
	if listed && (l.Window == "" || e.Window == l.Window) && l.TmuxServer != "" && e.TmuxServer == l.TmuxServer {
		return false
	}
	if err := s.ext.SessionShares.End(ctx, l.ID); err != nil {
		s.logger.Printf("session share: record link %d as ended: %v", l.ID, err)
	}
	s.shareLiveClose(l.ID, errSessionShareEnded)
	return true
}

// sessionLinkRequest is r aimed at the link's window: its query's host,
// session and window are the link's, whatever the request said, and its other
// parameters are kept (gen, offset, cols, rows, agent) except mode, which is
// dropped (a read-only link never asks for live keys).
func sessionLinkRequest(r *http.Request, l sessionshare.Share) *http.Request {
	q := r.URL.Query()
	q.Set("host", l.Host)
	q.Set("session", l.Session)
	if l.Window != "" {
		q.Set("window", l.Window)
	} else {
		q.Del("window")
	}
	q.Del("mode")
	q.Del("owner")
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = q.Encode()
	return r2
}

// --- the open views -------------------------------------------------------------

// The causes an open view is ended with.
var (
	errSessionShareRevoked = errors.New("session share: the link was revoked")
	errSessionShareEnded   = errors.New("session share: its window closed")
	errSessionShareExpired = errors.New("session share: the link expired")
)

// shareLiveSet is every open view a link holds, and the lookups' failures.
type shareLiveSet struct {
	mu   sync.Mutex
	open map[int64]map[*shareLive]struct{}
	// sweep starts the periodic sweep with the first registration.
	sweep  sync.Once
	misses boundedWindow
}

// shareLive is one open view: its link, its owner-scoped context (for the
// session check) and its cancel.
type shareLive struct {
	link   sessionshare.Share
	ctx    context.Context
	cancel context.CancelCauseFunc
	// anonymous: a view through the link door (a read link's holder, or a
	// full link watched without an account), not the bound account's.
	anonymous bool
}

// shareLiveOpen registers an open view of l and returns the context to serve
// it under — ended at l's expiry, by shareLiveClose, or by the sweep — and its
// unregister; ok is false, and nothing is registered, when l's view budget is
// spent (shareViewAllowed). A view through the link door (l.Kind read: a read
// link, or a full link's read-only view) is anonymous; one through a grant is
// its bound account's.
func (s *Server) shareLiveOpen(ctx context.Context, l sessionshare.Share) (context.Context, func(), bool) {
	t := &s.shareLive
	anonymous := l.Kind == sessionshare.KindRead
	t.mu.Lock()
	var v shareViews
	for e := range t.open[l.ID] {
		if e.anonymous {
			v.Anonymous++
		} else {
			v.Account++
		}
	}
	// A link has an account to keep a slot for once a full link is bound: a
	// grant's own view (RedeemedBy), or a read-only view of a claimed link.
	bound := l.Claimed || (!anonymous && l.RedeemedBy != 0)
	if !shareViewAllowed(v, anonymous, bound) {
		t.mu.Unlock()
		return nil, nil, false
	}
	ctx, cancelDeadline := context.WithDeadlineCause(ctx, l.ExpiresAt, errSessionShareExpired)
	ctx, cancel := context.WithCancelCause(ctx)
	e := &shareLive{link: l, ctx: ctx, cancel: cancel, anonymous: anonymous}
	if t.open == nil {
		t.open = map[int64]map[*shareLive]struct{}{}
	}
	if t.open[l.ID] == nil {
		t.open[l.ID] = map[*shareLive]struct{}{}
	}
	t.open[l.ID][e] = struct{}{}
	t.mu.Unlock()
	t.sweep.Do(func() { safeGo(s.logger, "session share sweep", s.runShareLiveSweep) })
	return ctx, func() {
		t.mu.Lock()
		delete(t.open[l.ID], e)
		if len(t.open[l.ID]) == 0 {
			delete(t.open, l.ID)
		}
		t.mu.Unlock()
		cancel(nil)
		cancelDeadline()
	}, true
}

// shareLiveClose ends every open view of link id with cause.
func (s *Server) shareLiveClose(id int64, cause error) {
	t := &s.shareLive
	t.mu.Lock()
	defer t.mu.Unlock()
	for e := range t.open[id] {
		e.cancel(cause)
	}
}

// shareViews is how many views one link has open now: its bound account's
// (through its grant) and anonymous ones (through the link door).
type shareViews struct{ Account, Anonymous int }

// shareWatching is how many views each of ids has open now, of each kind.
func (s *Server) shareWatching(ids []int64) map[int64]shareViews {
	t := &s.shareLive
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[int64]shareViews, len(ids))
	for _, id := range ids {
		var v shareViews
		for e := range t.open[id] {
			if e.anonymous {
				v.Anonymous++
			} else {
				v.Account++
			}
		}
		out[id] = v
	}
	return out
}

// runShareLiveSweep calls sweepShareLive every shareLiveSweepEvery until the
// server's streams end (shutdown).
func (s *Server) runShareLiveSweep() {
	t := time.NewTicker(s.shareLiveSweepEvery())
	defer t.Stop()
	end := s.streams.context()
	for {
		select {
		case <-end.Done():
			return
		case <-t.C:
			s.sweepShareLive(end)
		}
	}
}

// sweepShareLive checks, for every link with an open view, whether its window
// has closed (sessionShareEnded), and ends the views of each that has. A
// revoke ends its views at once (shareLiveClose) and an expiry at its
// deadline, so the sweep reads nothing from the database.
func (s *Server) sweepShareLive(ctx context.Context) {
	t := &s.shareLive
	t.mu.Lock()
	open := make([]*shareLive, 0, len(t.open))
	for _, set := range t.open {
		for e := range set {
			open = append(open, e)
			break
		}
	}
	t.mu.Unlock()
	for _, e := range open {
		s.sessionShareEnded(e.ctx, e.link)
	}
}

// sessionSharesHostsChanged checks EVERY live link of owner against owner's
// hosts now (sessionShareEnded), opened or not. It runs on each of the hub's
// change nudges for owner — a host connected, changed its list or dropped —
// so a link whose window closed, or whose host came back under a new tmux
// server, is ended as soon as muster sees it, not only when someone opens it.
func (s *Server) sessionSharesHostsChanged(owner int64) {
	if !s.sessionSharesOn() || owner <= 0 {
		return
	}
	ctx, ok := s.sessionShareOwnerCtx(context.Background(), owner)
	if !ok {
		return
	}
	links, err := s.ext.SessionShares.Live(ctx)
	if err != nil {
		s.logger.Printf("session share: read user %d's live links: %v", owner, err)
		return
	}
	for _, l := range links {
		s.sessionShareEnded(ctx, l)
	}
}

// sessionShareOwnerCtx is ctx acting as owner for their links' own checks:
// the link door's principal (sessionLinkPrincipal) — the owner, as a member,
// with no teams — so the check reads exactly what a lookup of one of the
// links would. false for a TEAM owner: a team's session is never shared (the
// Share page refuses it), so a team has no links to check.
func (s *Server) sessionShareOwnerCtx(ctx context.Context, owner int64) (context.Context, bool) {
	p := s.sessionLinkPrincipal(ctx, sessionshare.Share{OwnerID: owner})
	if p.Team {
		return nil, false
	}
	return authz.WithPrincipal(ctx, p), true
}

// --- the holder's routes ---------------------------------------------------------

// sessionLinkHeaders are the headers of every answer a holder reads: no
// referrer (the path carries the token), and never framed. Each caller says
// no-store itself (noStore; the subagent steps' handler does).
func sessionLinkHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
}

// handleSessionLinkPage is GET /w/{token}: the holder's page — for a
// full-access link, its join page.
func (s *Server) handleSessionLinkPage(w http.ResponseWriter, r *http.Request) {
	l, _ := sessionLinkOf(r.Context())
	if l.Anonymous {
		// A full-access link's page: sign up (a guest account), log in and
		// come back, continue with the account this browser is signed in to
		// (session_guest.go), or watch as a guest (/watch). The session itself
		// is not shown here. ⚠ writeAuthDocument then REPLACES
		// sessionLinkHeaders' no-referrer with same-origin, which its forms
		// need (a no-referrer form POST carries `Origin: null`): the token in
		// this page's URL reaches muster's own requests' Referer, and no other
		// site's (TestTheJoinPagesLogInComesBackToTheLink).
		sessionLinkHeaders(w)
		v := sharedJoinView{Token: l.Token, SignUp: r.URL.Query().Get(sharedJoinSignUpQuery) == "1", Visitor: s.sharedJoinVisitorOf(w, r),
			SignUpOn: s.auth.goTrueMode()}
		writeAuthDocument(w, http.StatusOK, s.uiBrand(r.Context()), "Join this session", sharedJoinForm(v), keepSignedIn, authDocTop)
		return
	}
	s.renderSessionLinkWatch(w, r, l)
}

// handleSessionLinkWatch is GET /w/{token}/watch: the window, read-only,
// without an account — what a read link's page shows, for a full-access link
// too (its join page's "Continue as guest"). 🔴 It never binds the
// link: the door handed it the link's read-only view.
func (s *Server) handleSessionLinkWatch(w http.ResponseWriter, r *http.Request) {
	l, _ := sessionLinkOf(r.Context())
	s.renderSessionLinkWatch(w, r, l)
}

// renderSessionLinkWatch draws the read-only holder's page of l (a read link,
// or a full link's read-only view), recording its first open.
func (s *Server) renderSessionLinkWatch(w http.ResponseWriter, r *http.Request, l sessionshare.Share) {
	h, e, _, _, ok := s.mirrorEntry(sessionLinkRequest(r, l), l.Host, l.Session, l.Window)
	if !ok {
		refuseSessionLink(w)
		return
	}
	base := sessionshare.Path(l.Token)
	self := base
	switch {
	case l.Anonymous:
		if err := s.ext.SessionShares.MarkWatched(r.Context(), l.ID); err != nil {
			s.logger.Printf("session share: record link %d's first watch without an account: %v", l.ID, err)
		}
		self = base + "/watch"
	case l.Kind == sessionshare.KindRead:
		if err := s.ext.SessionShares.MarkOpened(r.Context(), l.ID); err != nil {
			s.logger.Printf("session share: record link %d's first open: %v", l.ID, err)
		}
	}
	v := ui.SessionLinkView{
		Brand:   s.uiBrand(r.Context()),
		Title:   s.sessionLinkTitle(r.Context(), e),
		Until:   l.ExpiresAt,
		Self:    self,
		Offline: !h.Online,
	}
	if l.Anonymous && !l.Claimed {
		// Nobody has taken it yet: its join page can still bind it, to them.
		v.JoinPath = base
	}
	if e.HasRenderedView() {
		v.ViewWS, v.SubagentSrc = base+"/ws", base+"/subagent"
	} else {
		v.TerminalWS = base + "/terminal/ws"
	}
	var frameSrc string
	v.Previews, frameSrc = s.sharePreviewChips(r.Context(), l, e, base+"/preview-handoff")
	sessionLinkHeaders(w)
	if frameSrc != "" {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy("'none'", frameSrc))
	}
	noStore(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.SessionLinkPage(v).Render(w); err != nil {
		s.logger.Printf("session share: render the holder's page: %v", err)
	}
}

// sessionLinkTitle is the session's name as its holder reads it: the owner's
// human name for it, else "" (the page says "Shared session") — never a
// technical name, a tmux address or a host.
func (s *Server) sessionLinkTitle(ctx context.Context, e mirror.SessionView) string {
	if n := s.mirrorNameUnlessTeamCtx(ctx, e); n.Human() {
		return n.Text
	}
	return ""
}

// handleSessionLinkViewWS is GET /w/{token}/ws: the window's Rendered stream,
// with none of the owner's own extras (serveMirrorViewStream, owned false).
func (s *Server) handleSessionLinkViewWS(w http.ResponseWriter, r *http.Request) {
	l, _ := sessionLinkOf(r.Context())
	ctx, done, ok := s.shareLiveOpen(r.Context(), l)
	if !ok {
		http.Error(w, SessionLinkTooManyViews, http.StatusTooManyRequests)
		return
	}
	defer done()
	s.serveMirrorViewStream(w, sessionLinkRequest(r.WithContext(ctx), l), l.Host, l.Session, l.Window, false)
}

// handleSessionLinkTerminalWS is GET /w/{token}/terminal/ws: the window's
// screen, attached read-only (sessionLinkRequest drops any mode).
//
// 🔴 A READ-ONLY LINK NEVER TYPES: a request for live keys is refused 403
// (SessionLinkReadOnlyRefusal), before anything attaches — not quietly served
// read-only, so a client that believes it is typing is told it is not.
func (s *Server) handleSessionLinkTerminalWS(w http.ResponseWriter, r *http.Request) {
	l, _ := sessionLinkOf(r.Context())
	if r.URL.Query().Get("mode") == terminalModeInteractive {
		http.Error(w, SessionLinkReadOnlyRefusal, http.StatusForbidden)
		return
	}
	ctx, done, ok := s.shareLiveOpen(r.Context(), l)
	if !ok {
		http.Error(w, SessionLinkTooManyViews, http.StatusTooManyRequests)
		return
	}
	defer done()
	s.handleMirrorTerminalWS(w, sessionLinkRequest(r.WithContext(ctx), l))
}

// handleSessionLinkSubagent is GET /w/{token}/subagent?agent=: an opened
// subagent card's steps, of the link's window only.
func (s *Server) handleSessionLinkSubagent(w http.ResponseWriter, r *http.Request) {
	l, _ := sessionLinkOf(r.Context())
	sessionLinkHeaders(w)
	s.handleMirrorSubagent(w, sessionLinkRequest(r, l))
}

// --- the owner's routes ----------------------------------------------------------

// sessionLinkMaxViews is how many views one link may hold open at once (its
// page's stream or screen, in any number of tabs), anonymous and the bound
// account's together: under the host's own caps (mirror.MaxWatchesPerHost,
// MaxStreamsPerHost, 8 each), so ONE link's holders cannot take all of its
// owner's view slots. It is a per-link bound, not a per-host one: several
// links to one host's windows can together reach the host's caps.
const sessionLinkMaxViews = 3

// shareViewAllowed is THE rule for one more view of a link that holds v now:
// one budget of sessionLinkMaxViews for the link, of which, once a full link
// is bound to an account, ONE slot is kept for that account — anonymous
// viewers then get at most sessionLinkMaxViews-1, and the account always
// opens its first view. (A link claimed while sessionLinkMaxViews anonymous
// views were already open lets its account's first view past the budget, so
// such a link holds at most one view more until one of them closes.)
func shareViewAllowed(v shareViews, anonymous, bound bool) bool {
	if !anonymous && v.Account == 0 {
		return true
	}
	if v.Account+v.Anonymous >= sessionLinkMaxViews {
		return false
	}
	return !(anonymous && bound && v.Anonymous >= sessionLinkMaxViews-1)
}

// SessionLinkTooManyViews is what the view past sessionLinkMaxViews is
// answered (429).
const SessionLinkTooManyViews = "This link is already open in 3 places. Close one of them, then try again."

// sessionShareLifetimes are the form's choices, in order, with their words.
var sessionShareLifetimes = []ui.SessionShareChoice{
	{Value: "1h", Words: "1 hour", D: time.Hour},
	{Value: "8h", Words: "8 hours", D: 8 * time.Hour},
	{Value: "24h", Words: "24 hours", D: 24 * time.Hour},
	{Value: "7d", Words: "7 days", D: 7 * 24 * time.Hour},
	{Value: "14d", Words: "14 days", D: 14 * 24 * time.Hour},
}

// sessionShareLifetime is the form value v's duration, false for none of them.
func sessionShareLifetime(v string) (time.Duration, bool) {
	for _, c := range sessionShareLifetimes {
		if c.Value == v {
			return c.D, true
		}
	}
	return 0, false
}

// sessionShareTarget resolves the owner's window a request names (host,
// session, window — the query, or a POST's form). Only the principal's OWN
// window: a team's session (owner=) is refused, as is a window the host does
// not list.
func (s *Server) sessionShareTarget(r *http.Request) (mirror.HostView, mirror.SessionView, bool) {
	if !s.sessionSharesOn() || mirrorOwnerParam(r) != "" {
		return mirror.HostView{}, mirror.SessionView{}, false
	}
	host, session, window := r.FormValue("host"), r.FormValue("session"), r.FormValue("window")
	h, e, listed, _, ok := s.mirrorEntry(r, host, session, window)
	if !ok || !listed || (window != "" && e.Window != window) {
		return mirror.HostView{}, mirror.SessionView{}, false
	}
	return h, e, true
}

// sessionSharesPageQuery is the owner's Share page's address of e.
func sessionSharesPageQuery(e mirror.SessionView) string {
	q := url.Values{"host": {e.Host}, "session": {e.Session}}
	if e.Window != "" {
		q.Set("window", e.Window)
	}
	return sessionSharesPath + "?" + q.Encode()
}

// handleSessionSharesPage is GET /session-shares?host=&session=&window=.
func (s *Server) handleSessionSharesPage(w http.ResponseWriter, r *http.Request) {
	s.renderSessionShares(w, r, "", nil)
}

// renderSessionShares draws the owner's Share page; made is the link just
// made, shown once (its address is in no other answer).
func (s *Server) renderSessionShares(w http.ResponseWriter, r *http.Request, notice string, made *sessionshare.Share) {
	s.renderSessionSharesStatus(w, r, http.StatusOK, notice, made)
}

// renderSessionSharesStatus is renderSessionShares answering status.
func (s *Server) renderSessionSharesStatus(w http.ResponseWriter, r *http.Request, status int, notice string, made *sessionshare.Share) {
	h, e, ok := s.sessionShareTarget(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	links, err := s.ext.SessionShares.ListForWindow(r.Context(), e.Host, e.Session, e.Window)
	if err != nil {
		s.logger.Printf("session share: list links of %s/%s%s: %v", e.Host, e.Session, e.Window, err)
		http.Error(w, "the links could not be read just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	ids := make([]int64, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.ID)
	}
	ended, err := s.ext.SessionShares.ListRepointable(r.Context(), e.Host, e.Session)
	if err != nil {
		s.logger.Printf("session share: list ended links of %s/%s: %v", e.Host, e.Session, err)
		http.Error(w, "the links could not be read just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	gone, err := s.sessionSharesGone(r.Context(), e)
	if err != nil {
		s.logger.Printf("session share: list ended links on gone sessions: %v", err)
		http.Error(w, "the links could not be read just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	watching := s.shareWatching(ids)
	v := ui.SessionSharesView{
		Title: s.mirrorWindowName(r.Context(), e), Back: mirrorRef(e).ViewPath(),
		Host: e.Host, Session: e.Session, Window: e.Window, Interactive: h.Interactive,
		Choices: sessionShareLifetimes, Default: "24h", Notice: notice, Action: sessionSharesPath,
		FullOffered: s.fullLinksOn(),
		HostTooOld:  e.TmuxServer == "", TmuxServer: e.TmuxServer,
	}
	if !e.HasRenderedView() {
		v.Back = mirrorRef(e).TerminalPath()
	}
	for _, l := range links {
		row := ui.SessionShareRow{ID: l.ID, Kind: string(l.Kind), Until: l.ExpiresAt, Opened: !l.RedeemedAt.IsZero(),
			Revoke: sessionSharesPath + "/" + strconv.FormatInt(l.ID, 10) + "/revoke",
			Guest:  s.sessionShareGuestName(r.Context(), l)}
		// A read link's every view is anonymous; a full link's are its bound
		// account's and, apart, those watching it without an account.
		if wv := watching[l.ID]; l.Kind == sessionshare.KindFull {
			row.Watching, row.Anonymous, row.AnonOpened = wv.Account, wv.Anonymous, !l.AnonOpenedAt.IsZero()
		} else {
			row.Watching = wv.Anonymous
		}
		v.Links = append(v.Links, row)
	}
	for _, l := range ended {
		idp := sessionSharesPath + "/" + strconv.FormatInt(l.ID, 10)
		v.Ended = append(v.Ended, ui.SessionShareRow{ID: l.ID, Kind: string(l.Kind), Until: l.ExpiresAt,
			Revoke: idp + "/revoke", Repoint: idp + "/repoint", Guest: s.sessionShareGuestName(r.Context(), l)})
	}
	for _, l := range gone {
		v.Gone = append(v.Gone, ui.SessionShareRow{ID: l.ID, Kind: string(l.Kind), Until: l.ExpiresAt,
			Revoke: sessionSharesPath + "/" + strconv.FormatInt(l.ID, 10) + "/revoke", Guest: s.sessionShareGuestName(r.Context(), l)})
	}
	if made != nil {
		v.Made = &ui.SessionShareMade{Kind: string(made.Kind), Until: made.ExpiresAt, URL: s.sessionLinkURL(*made)}
	}
	var inner strings.Builder
	if err := ui.SessionSharesMain(v).Render(&inner); err != nil {
		s.logger.Printf("session share: render the Share page: %v", err)
		http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
		return
	}
	if len(v.Ended) > 0 && !v.HostTooOld {
		// "Point at this window" is a step-up form (sessionShareRepointGate):
		// a stale sign-in confirms in place before it posts.
		inner.WriteString(s.stepUpFormsHTML(r, SessionShareRepointStepUpWhy()))
	}
	s.writeNavDocument(w, r, status, "Share this session", "", true, inner.String())
}

// sessionSharesGone is the owner's re-pointable links whose own session's
// Share page cannot be drawn now — its host lists no such session (it, or the
// host, is gone) — other than e's own: every Share page offers to REVOKE
// them. 🔴 Without this a link whose session went away for good could be
// neither revoked nor re-pointed, and the guest account it holds
// (sessionshare guestEnded) would stay until the link expired.
func (s *Server) sessionSharesGone(ctx context.Context, e mirror.SessionView) ([]sessionshare.Share, error) {
	all, err := s.ext.SessionShares.ListRepointableAll(ctx)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	listed := map[[2]string]bool{}
	for _, h := range s.ext.Mirror.Hosts(ctx) {
		if !h.Online {
			continue
		}
		for _, x := range h.Entries() {
			listed[[2]string{h.Host, x.Session}] = true
		}
	}
	var out []sessionshare.Share
	for _, l := range all {
		if (l.Host == e.Host && l.Session == e.Session) || listed[[2]string{l.Host, l.Session}] {
			continue
		}
		out = append(out, l)
	}
	return out, nil
}

// fullLinksOn reports whether full-access links can be made here: GoTrue
// accounts (a guest account is one), beside the link store.
func (s *Server) fullLinksOn() bool {
	return s.ext.SessionShares != nil && s.auth.goTrueMode() && s.gt != nil && s.gt.Accounts != nil
}

// sessionShareGuestName is the name of the account a full link bound to, ""
// for none (or a read link).
func (s *Server) sessionShareGuestName(ctx context.Context, l sessionshare.Share) string {
	if l.RedeemedBy == 0 || s.gt == nil || s.gt.Users == nil {
		return ""
	}
	u, err := s.gt.Users.ByID(ctx, l.RedeemedBy)
	if err != nil {
		return "someone"
	}
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return "someone"
}

// sessionLinkURL is a NEW link's address, the once it is shown: absolute under
// MUSTER_PUBLIC_URL, else a path on this server.
func (s *Server) sessionLinkURL(l sessionshare.Share) string {
	return strings.TrimRight(s.ext.PublicURL, "/") + sessionshare.Path(l.Token)
}

// handleSessionShareCreate is POST /session-shares (host, session, window,
// lifetime): a new read-only link to the owner's window.
func (s *Server) handleSessionShareCreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	_, e, ok := s.sessionShareTarget(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ttl, ok := sessionShareLifetime(r.PostFormValue("lifetime"))
	if !ok {
		http.Error(w, sessionshare.ErrBadLifetime.Error(), http.StatusBadRequest)
		return
	}
	kind := sessionshare.KindRead
	switch k := r.PostFormValue("kind"); {
	case k == "" || k == string(sessionshare.KindRead):
	case k == string(sessionshare.KindFull) && s.fullLinksOn():
		// A full-access link binds to the first account that redeems it —
		// an existing one, or a guest account made through it (GoTrue only:
		// the password mode has one login, the operator's).
		kind = sessionshare.KindFull
	default:
		http.Error(w, "this kind of link cannot be made here", http.StatusBadRequest)
		return
	}
	// 🔴 THE WINDOW THE OWNER SAW: the form carries the tmux server its page
	// was drawn under. After a tmux restart the same session and window id
	// name another window, and a page drawn before it must not make a link to
	// that one.
	if r.PostFormValue("tmux_server") != e.TmuxServer {
		s.renderSessionShares(w, r, ui.SessionShareWindowChanged, nil)
		return
	}
	l, err := s.ext.SessionShares.Create(r.Context(), sessionshare.Target{Host: e.Host, Session: e.Session, Window: e.Window, TmuxServer: e.TmuxServer}, kind, ttl)
	switch {
	case errors.Is(err, sessionshare.ErrNoTmuxServer):
		// The page says why (SessionSharesView.HostTooOld) in place of the form.
		s.renderSessionShares(w, r, "", nil)
		return
	case errors.Is(err, sessionshare.ErrTooMany):
		s.renderSessionShares(w, r, "This session already has as many links as it can. Revoke one first.", nil)
		return
	case err != nil:
		s.logger.Printf("session share: make a link to %s/%s%s: %v", e.Host, e.Session, e.Window, err)
		http.Error(w, "the link could not be made just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	s.renderSessionShares(w, r, "", &l)
}

// handleSessionShareRevoke is POST /session-shares/{id}/revoke: the link stops
// working at once, and every view open on it ends now.
func (s *Server) handleSessionShareRevoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	if !s.sessionSharesOn() {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	l, err := s.ext.SessionShares.Revoke(r.Context(), id)
	switch {
	case errors.Is(err, sessionshare.ErrNotFound):
		// Already not live, or not the caller's (row-level security): one
		// answer for both.
		http.NotFound(w, r)
		return
	case err != nil:
		s.logger.Printf("session share: revoke link %d: %v", id, err)
		http.Error(w, "the link could not be revoked just now; retry shortly", http.StatusServiceUnavailable)
		return
	default:
		s.shareLiveClose(l.ID, errSessionShareRevoked)
	}
	back := sessionSharesPath
	if host, session := r.PostFormValue("host"), r.PostFormValue("session"); host != "" && session != "" {
		back = sessionSharesPageQuery(mirror.SessionView{Host: host, Session: session, Window: r.PostFormValue("window")})
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
