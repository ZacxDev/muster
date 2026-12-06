package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/hostjoin"
	"github.com/ZacxDev/muster/internal/loopback"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
	g "maragu.dev/gomponents"
)

// ---------------------------------------------------------------------------
// JOIN A MACHINE FROM THE BROWSER (docs/design/three-components.md, PR 4;
// docs/mirroring.md#join-a-machine-from-the-browser).
//
// `muster host join <url>` on the machine that wants to join:
//
//   - POST /mirror/join          starts an ATTEMPT (internal/hostjoin): a short
//     CODE for the person, and a BINDING (a 256-bit secret) for the waiting
//     process. Unauthenticated, throttled, at most hostjoin.MaxLive live.
//   - POST /mirror/join/wait     the waiting process, by its binding: held up
//     to hostJoinHold, it reads pending, denied, expired — or approved, with
//     the host's mirror token (the same one to each wait on that binding until
//     the attempt's end: an answer sent is not an answer read).
//   - POST /mirror/join/cancel   the process gave up (Ctrl-C): the code stops
//     working at once.
//
// The owner, in a browser, on Account → Hosts:
//
//   - GET  /account/hosts                the owner's machines, and "Add a machine".
//   - POST /account/hosts/add            the typed code: shows what is asking
//     (the name it proposes, its address and program), with Approve and Deny.
//   - POST /account/hosts/add/approve    mints the host's token AS THE APPROVER
//     (row-level security makes it theirs) and hands it to the waiting process.
//   - POST /account/hosts/add/deny       tells the waiting process no.
//
// 🔴 WHY THIS IS SAFE TO HAVE AN HTTP ROUTE (internal/cmd/server mirror_cli.go
// explains why minting had none). A mirror token reaches the owner's
// terminals, so a credential that merely REACHES muster must not be able to
// mint one: the approval takes ONLY an owner's BROWSER SESSION
// (requireHostsOwner: authz.ViaSession, role admin, a role that was read),
// with a FRESH sign-in (hostJoinApproveGate, the step-up). The shared hook
// token, the service token, a personal access key (mst_), a device or an
// agent token never reaches it: requireSession reads only the session cookie,
// and requireHostsOwner refuses any principal that is not a session's
// (TestAHostJoinApprovalTakesOnlyAnOwnersFreshBrowserSession).
//
// 🔴 THE PROPERTIES, AND THE TEST THAT PINS EACH (host_join_test.go,
// internal/hostjoin):
//   - the token goes only to the waiting process that started the attempt: the
//     code alone collects nothing (TestTheCodeAloneCollectsNothing,
//     TestAHostJoinTokenGoesOnlyToTheWaitingConnection);
//   - single use (one decision, one mint) and a ten-minute life
//     (TestATokenIsMintedOnceAndHandedOnlyToItsBinding,
//     TestAnAttemptExpires, TestAHostJoinCodeWorksOnceAndExpires);
//   - hook token, access key, member, stale or delegated sign-in: refused
//     (TestAHostJoinApprovalTakesOnlyAnOwnersFreshBrowserSession);
//   - every unauthenticated door is throttled (TestHostJoinIsRateLimited);
//   - the approver sees the attempt's details before approving, names the
//     host, and the approval is audited (TestAnOwnerApprovesAMachine).
//
// What it does not stop, as the QR sign-in records: a person who approves a
// code they did not start themselves has joined someone else's machine. The
// defences are the details on the card, its warning, and the short life.
// ---------------------------------------------------------------------------

// The routes.
const (
	HostJoinStartPath    = "/mirror/join"
	HostJoinWaitPath     = "/mirror/join/wait"
	HostJoinCancelPath   = "/mirror/join/cancel"
	AccountHostsPath     = "/account/hosts"
	accountHostsAddPath  = "/account/hosts/add"
	accountHostsApprove  = "/account/hosts/add/approve"
	accountHostsDenyPath = "/account/hosts/add/deny"
)

// hostJoinHold is how long one wait is held before it answers pending: under
// the 30-60 s idle timeouts of the proxies in front of a hub.
const hostJoinHold = 25 * time.Second

// The throttles (every key the client address, plus one process-wide count
// for starting attempts):
//
//   - starting: hostJoinStartLimit a minute per address, hostJoinStartGlobal
//     across all of them;
//   - waits: hostJoinWaitLimit a minute per BINDING (a well-behaved machine
//     waits a few times a minute); a binding naming nothing is counted per
//     address under hostJoinMissLimit, so inventing bindings buys nothing;
//   - an owner's typed codes that name nothing: hostJoinMissLimit a minute per
//     owner. The codes carry 60 bits; this bounds noise, not a guess that
//     could succeed.
const (
	hostJoinStartLimit  = 10
	hostJoinStartGlobal = 60
	hostJoinWaitLimit   = 30
	hostJoinMissLimit   = 10
	hostJoinWindow      = time.Minute
)

// hostJoinState is the server's join attempts and throttles (zero value
// ready).
type hostJoinState struct {
	once  sync.Once
	store *hostjoin.Store
	// hold overrides hostJoinHold. TEST-ONLY.
	hold time.Duration

	start  boundedWindow
	global boundedWindow
	wait   boundedWindow
	miss   boundedWindow
	typed  boundedWindow
}

func (s *Server) hostJoins() *hostjoin.Store {
	s.hostJoin.once.Do(func() {
		st := hostjoin.New(s.now)
		st.SetOnAbandon(func(a hostjoin.Attempt) {
			s.logger.Printf("hosts: join attempt %d (code %s) was approved by user %d as %s, and its machine never collected mirror token %d: revoked it",
				a.ID, a.Fingerprint, a.ApprovedBy, a.ApprovedHost, a.TokenID)
		})
		s.hostJoin.store = st
	})
	return s.hostJoin.store
}

// hostJoinTokens is the mirror token store as joining consumes it
// (*mirror.PGStore, from ext.MirrorTokens).
type hostJoinTokens interface {
	CreateTokenIfFree(ctx context.Context, host string) (string, mirror.Token, error)
	RevokeToken(ctx context.Context, id int64) (bool, error)
}

// The words, named so the tests pin them whole.
const (
	HostJoinNotServed = "This muster cannot add machines from the browser: its mirror is off (MUSTER_MIRROR), or nobody can sign in to approve them."
	// HostsSessionOnly refuses any credential but a browser session.
	HostsSessionOnly = "Adding a machine takes an owner's browser sign-in. An access key, a machine token or an agent cannot do it."
	// HostsOwnerOnly refuses a signed-in person who is not an owner (admin).
	HostsOwnerOnly = "Only an owner of this muster (an admin) adds machines. Ask one to approve the code."
	HostJoinNoCode = "No machine is waiting with that code. Check the code the machine shows (it expires after 10 minutes, and works once); if it ran out, run `muster host join` there again."
	HostJoinTyped  = "Too many codes that name no machine. Wait a minute and try again."
	HostJoinStepUp = "Adding a machine needs a recent sign-in. Confirm it's you, then approve it again."
	// HostJoinGrant is what approving gives the machine, said plainly: its
	// mirror token is a host's whole credential, the tunnel AND the operator
	// tools on /mirror/mcp (docs/auth.md, "Mirror token").
	HostJoinGrant = "Approving lets that machine act as you on muster. Its terminal windows show here as yours, and anyone signed in here can type into them when typing is on. " +
		"Its sessions can use muster's tools as you: answer your questions, approve your agents' connector requests, send plugin replies, start and stop agents, and restart your chief."
	// HostJoinWarning is the confirm card's warning, the QR sign-in's in
	// substance: the code is the only thing tying the card to a machine.
	HostJoinWarning = "Approve only a code you started yourself with `muster host join`, on a machine you control, that shows this same code. " +
		"If you did not start it, deny it."
	HostJoinFull = "Too many machines are waiting to join right now. Try again in a few minutes."
	// HostJoinAddrFull refuses one address past hostjoin.MaxLivePerAddr.
	HostJoinAddrFull = "Too many join codes are waiting from this address. Use one of them, or wait until they expire (10 minutes)."
	// HostJoinBadName refuses a name the hub would not take (mirror.ValidHost).
	HostJoinBadName = "A machine's name is 1-63 lowercase letters, digits and dashes, not starting or ending with a dash."
)

// HostJoinNameTaken refuses a name the owner already has a live key for
// (key id): a second key would disconnect that machine.
func HostJoinNameTaken(host string, id int64) string {
	return "You already have a machine named " + host + " (key " + strconv.FormatInt(id, 10) + "). A second key under that name would disconnect it: " +
		"give this machine another name, or revoke the old key first (muster server mirror token revoke " + strconv.FormatInt(id, 10) + ")."
}

// HostJoinStepUpWhy is the confirm dialog's sentence on the page.
func HostJoinStepUpWhy() string {
	return "Adding a machine needs a sign-in from the last " + stepup.WindowText() + "."
}

// hostJoinApproveGate is the approval's step-up (stepup_gate.go's ledger). A
// refused plain form gets the page again, with the card it came from.
var hostJoinApproveGate = freshGate{route: "POST " + accountHostsApprove, refusal: HostJoinStepUp, why: HostJoinStepUpWhy,
	page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
		v := hostsView{problem: msg}
		code := strings.TrimSpace(r.FormValue("code"))
		if a, err := s.hostJoins().Lookup(code); err == nil {
			v.attempt, v.code = &a, code
		}
		s.renderAccountHosts(w, r, http.StatusForbidden, v)
	}}

// hostJoinServed reports whether joining from the browser is offered: a token
// store, and a way to sign someone in to approve.
func (s *Server) hostJoinServed() bool {
	if _, ok := s.ext.MirrorTokens.(hostJoinTokens); !ok || s.ext.MirrorTokens == nil {
		return false
	}
	if s.auth.goTrueMode() {
		return s.gt != nil
	}
	return s.auth.BrowserAuthRefusal() == ""
}

func (s *Server) registerHostJoinRoutes(mux Mux) {
	mux.HandleFunc("POST /mirror/join", s.handleHostJoinStart)
	mux.HandleFunc("POST /mirror/join/wait", s.handleHostJoinWait)
	mux.HandleFunc("POST /mirror/join/cancel", s.handleHostJoinCancel)
	mux.HandleFunc("GET /account/hosts", s.requireSession(s.requireHostsOwner(s.handleAccountHosts)))
	mux.HandleFunc("POST /account/hosts/add", s.requireOperatorWrite(s.requireHostsOwner(s.handleHostJoinLookup)))
	mux.HandleFunc(hostJoinApproveGate.route, s.requireOperatorWrite(s.requireHostsOwner(s.requireFreshSignIn(s.handleHostJoinApprove, hostJoinApproveGate))))
	mux.HandleFunc("POST /account/hosts/add/deny", s.requireOperatorWrite(s.requireHostsOwner(s.handleHostJoinDeny)))
}

// requireHostsOwner is the approving side's door, inside requireSession: the
// principal is a BROWSER SESSION's (never a token's, whatever wrapper admitted
// it) and an owner's — role admin, read, not a fallback.
func (s *Server) requireHostsOwner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := authz.From(r.Context())
		switch {
		case !ok || p.Via != authz.ViaSession || p.Team:
			s.hostsRefuse(w, r, HostsSessionOnly)
		case p.Role != authz.RoleAdmin || p.RoleUncertain:
			s.hostsRefuse(w, r, HostsOwnerOnly)
		case !s.hostJoinServed():
			if isDocumentNavigation(r) {
				s.renderNotice(w, r, http.StatusNotFound, "Hosts", HostJoinNotServed)
				return
			}
			s.writeJSON(w, http.StatusNotFound, map[string]any{"error": HostJoinNotServed})
		default:
			next(w, r)
		}
	}
}

func (s *Server) hostsRefuse(w http.ResponseWriter, r *http.Request, msg string) {
	if isDocumentNavigation(r) {
		s.renderNotice(w, r, http.StatusForbidden, "Hosts", msg)
		return
	}
	s.writeJSON(w, http.StatusForbidden, map[string]any{"error": msg})
}

// --- the joining machine --------------------------------------------------------

// hostJoinBody reads the machine's small JSON body.
func hostJoinBody(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(v)
}

func (s *Server) handleHostJoinStart(w http.ResponseWriter, r *http.Request) {
	if !s.hostJoinServed() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ip, now := clientIP(r), s.now()
	if !s.hostJoin.start.take(ip, now, hostJoinWindow, hostJoinStartLimit) ||
		!s.hostJoin.global.take("", now, hostJoinWindow, hostJoinStartGlobal) {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Too many join codes from here. Wait a minute and try again."})
		return
	}
	var in struct {
		Host string `json:"host"`
	}
	if r.ContentLength != 0 {
		if err := hostJoinBody(r, &in); err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the body must be JSON: {\"host\": \"<this machine's name>\"}"})
			return
		}
	}
	host := strings.TrimSpace(in.Host)
	if mirror.ValidHost(host) != nil {
		// Only a proposal: the approver names the host. A name the hub would
		// refuse is dropped rather than refused.
		host = ""
	}
	// Revokes (and logs) any approved token nobody collected in time.
	s.hostJoins().Sweep()
	code, binding, a, err := s.hostJoins().Create(ip, r.UserAgent(), host)
	if errors.Is(err, hostjoin.ErrAddrFull) {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": HostJoinAddrFull})
		return
	}
	if errors.Is(err, hostjoin.ErrFull) {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": HostJoinFull})
		return
	}
	if err != nil {
		s.logger.Printf("hosts: could not start a join attempt: %v", err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Joining is unavailable right now. Try again shortly."})
		return
	}
	s.logger.Printf("hosts: join attempt %d (code %s) started from %s, proposing %q", a.ID, a.Fingerprint, a.IP, a.Host)
	s.writeJSON(w, http.StatusOK, map[string]any{
		"code": code, "binding": binding,
		"approve_url": s.hostJoinApproveBase(r) + AccountHostsPath,
		"expires_in":  int(a.Expires.Sub(now).Round(time.Second) / time.Second),
	})
}

// hostJoinApproveBase is the browser address the joining machine is told to
// approve at: MUSTER_PUBLIC_URL — unless that names this machine's own
// loopback (a fresh hub's http://localhost:<port>) while the machine reached
// muster by another name, in which case that name: a person on another
// machine cannot open the hub's localhost.
func (s *Server) hostJoinApproveBase(r *http.Request) string {
	if p := strings.TrimRight(strings.TrimSpace(s.auth.PublicURL), "/"); p != "" {
		u, err := url.Parse(p)
		if err != nil || !loopback.Host(u.Host) || loopback.Host(r.Host) {
			return p
		}
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) handleHostJoinWait(w http.ResponseWriter, r *http.Request) {
	if !s.hostJoinServed() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Binding string `json:"binding"`
	}
	_ = hostJoinBody(r, &in)
	// 🔴 A WAIT IS COUNTED UNDER ITS BINDING ONLY WHEN THE BINDING NAMES AN
	// ATTEMPT (the QR status poll's rule): any other is counted under the
	// address, so inventing bindings buys nothing.
	key := "binding:" + in.Binding
	limit := hostJoinWaitLimit
	if !s.hostJoins().Known(in.Binding) {
		key, limit = "addr:"+clientIP(r), hostJoinMissLimit
	}
	if !s.hostJoin.wait.take(key, s.now(), hostJoinWindow, limit) {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "slow_down"})
		return
	}
	hold := hostJoinHold
	if s.hostJoin.hold != 0 {
		hold = s.hostJoin.hold
	}
	res, a, err := s.hostJoins().Wait(r.Context(), in.Binding, hold)
	switch {
	case errors.Is(err, hostjoin.ErrNotFound):
		s.writeJSON(w, http.StatusOK, map[string]any{"state": string(hostjoin.StateExpired)})
		return
	case err != nil:
		// The machine went away mid-wait: nothing to answer.
		return
	}
	out := map[string]any{"state": string(res.State)}
	if res.State == hostjoin.StateApproved {
		out["host"], out["token"] = res.Host, res.Token
		// 🔴 A TOKEN NOT DELIVERED IS NOT HANDED OVER: a failed write gives the
		// hand-over back, so the machine's next wait collects the token and,
		// if none comes, the store revokes it at the attempt's end. A write
		// that succeeds is still no proof the machine read it (it may have
		// gone, unnoticed yet): the store keeps the token for its binding.
		b, _ := json.Marshal(out)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(append(b, '\n')); err != nil {
			if res.Undelivered != nil {
				res.Undelivered()
			}
			s.logger.Printf("hosts: join attempt %d: handing mirror token %d to its machine failed (%v): kept for its next wait, revoked if none comes", a.ID, a.TokenID, err)
			return
		}
		s.logger.Printf("hosts: join attempt %d (code %s): handed mirror token %d for host %s to its machine", a.ID, a.Fingerprint, a.TokenID, res.Host)
		return
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleHostJoinCancel(w http.ResponseWriter, r *http.Request) {
	if !s.hostJoinServed() {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Binding string `json:"binding"`
	}
	_ = hostJoinBody(r, &in)
	w.Header().Set("Cache-Control", "no-store")
	// A cancel naming no attempt is counted per address, like a wait's: a
	// machine cancels its own attempt once; inventing bindings buys nothing.
	if !s.hostJoins().Known(in.Binding) && !s.hostJoin.miss.take("addr:"+clientIP(r), s.now(), hostJoinWindow, hostJoinMissLimit) {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "slow_down"})
		return
	}
	a, revoked, err := s.hostJoins().Cancel(in.Binding)
	if err != nil {
		s.writeJSON(w, http.StatusOK, map[string]any{"state": string(hostjoin.StateExpired)})
		return
	}
	s.logger.Printf("hosts: join attempt %d (code %s) was cancelled by its machine", a.ID, a.Fingerprint)
	switch {
	case revoked:
		s.logger.Printf("hosts: join attempt %d was cancelled after its approval minted mirror token %d, which no wait was handed: revoked it", a.ID, a.TokenID)
	case a.TokenID != 0:
		s.logger.Printf("hosts: join attempt %d was cancelled after mirror token %d was handed to a wait on its binding: kept it (another run of the command may have saved it)", a.ID, a.TokenID)
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"state": "cancelled"})
}

// --- the owner's page -----------------------------------------------------------

// hostsView is what Account → Hosts draws besides the list.
type hostsView struct {
	problem string
	notice  string
	// attempt and code: a typed code's attempt, drawn as the confirm card.
	attempt *hostjoin.Attempt
	code    string
}

func (s *Server) handleAccountHosts(w http.ResponseWriter, r *http.Request) {
	s.renderAccountHosts(w, r, http.StatusOK, hostsView{})
}

// handleHostJoinLookup is POST /account/hosts/add (code): the card for the
// attempt the code names, or the page saying no machine waits with it.
func (s *Server) handleHostJoinLookup(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.FormValue("code"))
	a, err := s.hostJoins().Lookup(code)
	if err != nil {
		s.hostJoinMiss(w, r, code)
		return
	}
	s.renderAccountHosts(w, r, http.StatusOK, hostsView{attempt: &a, code: code})
}

// hostJoinMiss answers a typed code that names no waiting machine: the page
// says so, and past hostJoinMissLimit a minute for this owner it refuses.
func (s *Server) hostJoinMiss(w http.ResponseWriter, r *http.Request, code string) {
	p := authz.MustFrom(r.Context())
	key := "user:" + strconv.FormatInt(p.UserID, 10)
	if !s.hostJoin.typed.take(key, s.now(), hostJoinWindow, hostJoinMissLimit) {
		s.renderAccountHosts(w, r, http.StatusTooManyRequests, hostsView{problem: HostJoinTyped})
		return
	}
	s.logger.Printf("hosts: user %d typed a join code (fingerprint %q) no machine waits with", p.UserID, hostjoin.Fingerprint(code))
	s.renderAccountHosts(w, r, http.StatusConflict, hostsView{problem: HostJoinNoCode})
}

// handleHostJoinApprove is POST /account/hosts/add/approve (code, host): mint
// the host's token AS THE APPROVER and hand it to the waiting machine.
func (s *Server) handleHostJoinApprove(w http.ResponseWriter, r *http.Request) {
	toks := s.ext.MirrorTokens.(hostJoinTokens) // hostJoinServed checked it
	code := strings.TrimSpace(r.FormValue("code"))
	host := strings.TrimSpace(r.FormValue("host"))
	if err := mirror.ValidHost(host); err != nil {
		v := hostsView{problem: HostJoinBadName}
		if a, lerr := s.hostJoins().Lookup(code); lerr == nil {
			v.attempt, v.code = &a, code
		}
		s.renderAccountHosts(w, r, http.StatusBadRequest, v)
		return
	}
	p := authz.MustFrom(r.Context())
	a, err := s.hostJoins().Approve(code, p.UserID, host, func(host string) (hostjoin.Minted, error) {
		// 🔴 UNDER THE APPROVER'S OWN PRINCIPAL (the request's): owner_id is
		// the column default, the acting user (migration 0008), so the host
		// is the approver's and nobody else's.
		// 🔴 ONE LIVE KEY PER NAME, ATOMICALLY. A newer connection for one
		// (owner, host) replaces the live one (mirror.Service.ServeConnect),
		// so a second key under a used name would silently disconnect that
		// machine: CreateTokenIfFree checks and inserts in one transaction
		// under a per-(owner, host) lock, so two approvals cannot both mint.
		tok, rec, err := toks.CreateTokenIfFree(r.Context(), host)
		if err != nil {
			return hostjoin.Minted{}, err
		}
		// Revoked as the approver too, if the machine never collects it: the
		// request has ended by then, so its values without its cancellation.
		owner := context.WithoutCancel(r.Context())
		return hostjoin.Minted{Token: tok, ID: rec.ID, Revoke: func() {
			ctx, cancel := context.WithTimeout(owner, 10*time.Second)
			defer cancel()
			if _, err := toks.RevokeToken(ctx, rec.ID); err != nil {
				s.logger.Printf("ERROR hosts: revoke uncollected mirror token %d: %v", rec.ID, err)
			}
		}}, nil
	})
	if errors.Is(err, hostjoin.ErrNotFound) && a.TokenID != 0 {
		// The machine gave up while the token was minted: nobody can collect
		// it, so the store revoked it. Said, and audited.
		s.auditHostJoin(r.Context(), p, "host.join.abandoned", a, nil)
		s.renderAccountHosts(w, r, http.StatusConflict, hostsView{problem: "The machine stopped waiting while its key was made, so it did not get it, and the key was revoked. " +
			"Run `muster host join` there again."})
		return
	}
	if errors.Is(err, hostjoin.ErrNotFound) {
		s.hostJoinMiss(w, r, code)
		return
	}
	var taken *mirror.HostTakenError
	if errors.As(err, &taken) {
		v := hostsView{problem: HostJoinNameTaken(host, taken.ID)}
		if a, lerr := s.hostJoins().Lookup(code); lerr == nil {
			v.attempt, v.code = &a, code
		}
		s.renderAccountHosts(w, r, http.StatusConflict, v)
		return
	}
	if err != nil {
		s.logger.Printf("hosts: user %d approving join attempt for %s: %v", p.UserID, host, err)
		s.renderAccountHosts(w, r, http.StatusInternalServerError, hostsView{problem: "The machine's key could not be made. Try again."})
		return
	}
	s.auditHostJoin(r.Context(), p, "host.join.approve", a, nil)
	s.logger.Printf("hosts: user %d approved join attempt %d (code %s) from %s as host %s (mirror token %d)", p.UserID, a.ID, a.Fingerprint, a.IP, host, a.TokenID)
	s.renderAccountHosts(w, r, http.StatusOK, hostsView{notice: "Approved. " + host + " receives its key now (key " + strconv.FormatInt(a.TokenID, 10) +
		"); once its host service runs, its tmux windows show in muster."})
}

// handleHostJoinDeny is POST /account/hosts/add/deny (code): tell the waiting
// machine no.
func (s *Server) handleHostJoinDeny(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.FormValue("code"))
	a, err := s.hostJoins().Deny(code)
	if err != nil {
		s.hostJoinMiss(w, r, code)
		return
	}
	p := authz.MustFrom(r.Context())
	s.auditHostJoin(r.Context(), p, "host.join.deny", a, nil)
	s.logger.Printf("hosts: user %d denied join attempt %d (code %s) from %s", p.UserID, a.ID, a.Fingerprint, a.IP)
	s.renderAccountHosts(w, r, http.StatusOK, hostsView{notice: "Denied. The machine was told no; nothing was added."})
}

// hostJoinAuditor is the users store's audit write.
type hostJoinAuditor interface {
	Audit(ctx context.Context, by users.Actor, action, object string, detail map[string]any) error
}

// auditHostJoin writes a decision's audit_log row, as the owner who made it:
// the attempt's details as the machine claimed them, the name approved, the
// token minted, and the code's fingerprint (never the code). A failed write
// is logged at ERROR: an auditor must find a minted host credential.
func (s *Server) auditHostJoin(ctx context.Context, p authz.Principal, action string, a hostjoin.Attempt, extra map[string]any) {
	detail := map[string]any{"attempt": a.ID, "code_fingerprint": a.Fingerprint, "ip": a.IP, "agent": a.Agent, "proposed_host": a.Host}
	object := "join_attempt:" + strconv.FormatInt(a.ID, 10)
	if a.TokenID != 0 {
		object = "mirror_token:" + strconv.FormatInt(a.TokenID, 10)
		detail["host"] = a.ApprovedHost
	}
	for k, v := range extra {
		detail[k] = v
	}
	au, ok := s.ext.Users.(hostJoinAuditor)
	if !ok {
		s.logger.Printf("ERROR audit: %s %s by user %d: no audit store, not recorded", action, object, p.UserID)
		return
	}
	if err := au.Audit(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, action, object, detail); err != nil {
		s.logger.Printf("ERROR audit: %s %s by user %d: %v", action, object, p.UserID, err)
	}
}

// renderAccountHosts draws Account → Hosts: the owner's machines, "Add a
// machine", and — for a typed code — the card for what is asking.
func (s *Server) renderAccountHosts(w http.ResponseWriter, r *http.Request, status int, v hostsView) {
	// The command a machine runs names muster's MAIN port, which is this
	// page's own address unless muster serves browsers on a port of their own
	// (MUSTER_BROWSER_PORT): then this page cannot know the other address.
	joinCmd := "muster host join " + strings.TrimRight(s.appSignInBase(r), "/")
	if viaBrowserListener(r) {
		joinCmd = "muster host join <muster's main address, the one its host service connects to>"
	}
	var b strings.Builder
	b.WriteString(problemNode(v.problem))
	if v.notice != "" {
		b.WriteString(`<p class="text-sm font-semibold text-fg" role="status" id="hosts-notice">` + html.EscapeString(v.notice) + `</p>`)
	}
	// The page's one <h1> is the first card's: the asking machine's while one
	// is shown (it is what the person came back to decide), else Add a machine.
	addHeading := "h1"
	if v.attempt != nil {
		addHeading = "h2"
	}
	if v.attempt != nil {
		a := v.attempt
		left := a.Expires.Sub(s.now()).Round(time.Minute)
		if left < time.Minute {
			left = time.Minute
		}
		agent := a.Agent
		if agent == "" {
			agent = "(none given)"
		}
		b.WriteString(`<section class="` + adminCard + `" id="host-join-card"><h1 class="text-base font-semibold text-fg">A machine asks to join your muster</h1>
<dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
<dt class="text-fg2">Asking from</dt><dd class="text-fg" id="host-join-ip">` + html.EscapeString(a.IP) + `</dd>
<dt class="text-fg2">You are at</dt><dd class="text-fg" id="host-join-you">` + html.EscapeString(clientIP(r)) + `</dd>
<dt class="text-fg2">Its program says</dt><dd class="text-fg break-all" id="host-join-agent">` + html.EscapeString(agent) + `</dd>
<dt class="text-fg2">Started</dt><dd class="text-fg">` + fmtTime(a.Created) + `; the code expires in about ` + strconv.Itoa(int(left/time.Minute)) + ` min</dd>
</dl>
<p class="text-sm text-fg" id="host-join-grant">` + html.EscapeString(HostJoinGrant) + `</p>
<p class="text-sm font-medium text-fg" id="host-join-warning">` + html.EscapeString(HostJoinWarning) + `</p>
<form method="POST" action="` + accountHostsApprove + `" class="flex flex-col gap-2" id="host-join-approve" data-step-up-form>
<input type="hidden" name="code" value="` + html.EscapeString(v.code) + `">
<label for="host-join-name" class="text-sm font-medium text-fg">Name this machine</label>
<input id="host-join-name" name="host" required autocomplete="off" spellcheck="false" value="` + html.EscapeString(a.Host) + `" class="` + adminInput + `">
<button type="submit" class="` + adminButton + `">Approve: connect this machine</button></form>
<form method="POST" action="` + accountHostsDenyPath + `" id="host-join-deny"><input type="hidden" name="code" value="` + html.EscapeString(v.code) + `">
<button type="submit" class="` + adminQuiet + `">Deny</button></form></section>`)
	}
	// ONE card, in plain steps (the operator rule: no command, address or
	// variable in the top layer). The exact command, and the installer's way,
	// are behind the step's ⓘ (HostJoinCommandSheet).
	b.WriteString(`<form method="POST" action="` + accountHostsAddPath + `" class="` + adminCard + `" id="host-join-add">
<` + addHeading + ` class="text-base font-semibold text-fg">Add a machine</` + addHeading + `>
<p class="text-sm text-fg2" id="host-join-intro">` + HostJoinIntro + `</p>
<ol class="` + ui.StepsClass + `" id="host-join-steps">
<li><div class="flex items-center gap-1"><span>` + HostJoinStepRun + `</span>` + ui.InfoSheetHTML(HostJoinCommandSheet(joinCmd)) + `</div></li>
<li>` + HostJoinStepType + `</li>
</ol>
<label for="host-join-code" class="text-sm font-medium text-fg">The code the machine shows</label>
<input id="host-join-code" name="code" required autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="XXXX-XXXX-XXXX" class="` + adminInput + `">
<button type="submit" class="` + adminButton + `">Continue</button></form>`)
	b.WriteString(s.stepUpFormsHTML(r, HostJoinStepUpWhy()))
	s.writeNavDocument(w, r, status, "Hosts", ui.NavAccount, true, `<div class="flex flex-col gap-4">`+b.String()+`</div>`, navNarrow)
}

// Account → Hosts' "Add a machine" card, in plain steps (the operator rule:
// muster's top layer carries no command, address or variable). Its tests pin
// them as literals.
const (
	// HostJoinIntro is the card's one sentence of what adding a machine does.
	HostJoinIntro = "Connect one of your computers so its sessions show in muster as yours. It gets a key of its own."
	// HostJoinStepRun is the first step; its ⓘ holds the exact command.
	HostJoinStepRun = "On that computer, run muster's join command."
	// HostJoinStepType is the second step.
	HostJoinStepType = "It shows a code. Type that code below."
	// HostJoinInstallerNote is the command sheet's other way: the installer,
	// which joins and keeps the key as a service.
	HostJoinInstallerNote = "Or run muster's installer on that computer with MUSTER_JOIN_URL set to this server's address: it joins the same way and keeps the key for its host service."
)

// HostJoinCommandSheetID is the ⓘ that holds the join command.
const HostJoinCommandSheetID = "host-join-command"

// HostJoinCommandSheet is the "Add a machine" step's ⓘ: the exact command
// (joinCmd, copied whole) and the installer's way. Never withheld: the page
// is an admin's only (requireHostsOwner).
func HostJoinCommandSheet(joinCmd string) ui.InfoSheet {
	return ui.InfoSheet{
		ID:      HostJoinCommandSheetID,
		Label:   "The join command",
		Heading: "The join command",
		Lead:    "Run this in a terminal on the computer you are adding:",
		Code:    joinCmd,
		Extra:   g.Raw(`<p class="text-sm text-fg2" data-host-join-installer>` + html.EscapeString(HostJoinInstallerNote) + `</p>`),
	}
}
