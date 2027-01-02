package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// A FRESH SIGN-IN FOR AN ACTION THAT OUTLIVES OR OUTRANKS THE SESSION
// (requireFreshSignIn).
//
// A stolen session cookie must not be a way to a credential that survives it,
// nor to a shell. So each action below needs the SAME step-up as typing into an
// interactive mirrored host — a password or passkey proof by THIS browser within
// stepup.Window() (internal/stepup; "Confirm it's you") — and not merely a
// session that is still valid:
//
//   - minting an access key (an `mst_` token outlives the session, and Sign out
//     everywhere does not end it);
//   - pairing a phone (its device credential outlives the session too);
//   - approving an agent's connector request (it hands the agent a platform
//     credential).
//
// 🔴 ONE WRAPPER, ONE PREDICATE: requireFreshSignIn runs stepup.Admit (the
// gate's form of stepup.Fresh: it also lets the action slide the window when
// it succeeds, stepup_slide.go) before the handler, for every route in freshGates, and answers every refusal with 403 and
// X-Muster-Step-Up (the header each page's script reads to ask and retry). The
// set is a LEDGER: a gate not in freshGates panics at registration, and
// TestEveryFreshGateRefusesAStaleSession drives each listed route with a stale
// session (it fails when a listed route lost its wrapper).
//
// 🔴 A SESSION ANOTHER DEVICE APPROVED IS STALE FROM ITS FIRST REQUEST ("Sign in
// with the muster app": gotrue.Claims.AuthenticatedAt, auth.Session.Delegated),
// so it confirms with its own credential before any of these.
//
// Two gated actions are not whole routes and keep their check in the handler,
// on the same predicate: an INTERACTIVE agent terminal (its socket also serves
// read-only watching; handleAgentTerminalWS) and the approval a connector
// create carries for a request (handleConnectorCreate creates the connector
// and leaves the request pending when the sign-in is stale).
// ---------------------------------------------------------------------------

// freshGate is one route that needs a fresh sign-in.
type freshGate struct {
	// route is the mux pattern the gate is registered on (the ledger's key).
	route string
	// refusal is the sentence a refused person reads.
	refusal string
	// why is the confirm dialog's sentence about the gate, naming the window.
	why func() string
	// page, when set, answers a refusal by drawing the page the gated form is
	// on (a plain form post), with refusal and the dialog; otherwise the
	// refusal is JSON {"error": refusal} (a script's fetch or an htmx form).
	page func(s *Server, w http.ResponseWriter, r *http.Request, msg string)
}

// The refusals, named so the tests pin them whole.
const (
	AccessKeyStepUp        = "Creating an access key needs a recent sign-in. Confirm it's you, then create it again."
	DevicePairStepUp       = "Pairing a phone needs a recent sign-in. Confirm it's you, then pair it again."
	ConnectorApproveStepUp = "Approving a connector request needs a recent sign-in. Confirm it's you, then approve it again."
	// ConnectorApproveAfterCreateStepUp is what a connector create that came
	// from a request says when the sign-in is stale: the connector was saved,
	// the request was not approved.
	ConnectorApproveAfterCreateStepUp = "The connector was saved. Approving the request needs a recent sign-in: approve it below, and confirm it's you when asked."
)

// AgentTerminalStepUp refuses an interactive agent terminal on a stale sign-in
// (handleAgentTerminalWS), and AgentTerminalStepUpWhy is its dialog sentence.
const AgentTerminalStepUp = "Typing into an agent's terminal needs a recent sign-in. Confirm it's you, then type again."

func AgentTerminalStepUpWhy() string {
	return "Typing into an agent's terminal needs a sign-in from the last " + stepup.WindowText() + "."
}

// AccessKeyStepUpWhy, DevicePairStepUpWhy and ConnectorApproveStepUpWhy are the
// confirm dialog's sentences for the gates.
func AccessKeyStepUpWhy() string {
	return "Creating an access key needs a sign-in from the last " + stepup.WindowText() + "."
}

func DevicePairStepUpWhy() string {
	return "Pairing a phone needs a sign-in from the last " + stepup.WindowText() + "."
}

func ConnectorApproveStepUpWhy() string {
	return "Approving a connector request needs a sign-in from the last " + stepup.WindowText() + "."
}

// The gates.
var (
	accessKeyMintGate = freshGate{route: "POST " + accountTokensPath, refusal: AccessKeyStepUp, why: AccessKeyStepUpWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			s.renderAccountTokens(w, r, http.StatusForbidden, "", msg)
		}}
	devicePairGate       = freshGate{route: "POST " + accountDevicesPairPath, refusal: DevicePairStepUp, why: DevicePairStepUpWhy}
	connectorApproveGate = freshGate{route: "POST " + connectorApprovePath, refusal: ConnectorApproveStepUp, why: ConnectorApproveStepUpWhy}
)

// More gates: credentials that outlive the session, and starting an agent.
var (
	runnerTokenGate = freshGate{route: "POST " + flowsPath + "/runner-tokens", refusal: RunnerTokenStepUp, why: RunnerTokenStepUpWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			s.renderFlowsPage(w, r, http.StatusForbidden, flowsView{problem: msg})
		}}
	adminInviteGate = freshGate{route: "POST /admin/invites", refusal: AdminStepUp, why: AdminStepUpWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			s.renderAdminInvites(w, r, http.StatusForbidden, msg, "")
		}}
	adminResetLinkGate = freshGate{route: "POST /admin/users/{id}/reset-link", refusal: AdminStepUp, why: AdminStepUpWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			s.renderAdminUsers(w, r, http.StatusForbidden, msg, "")
		}}
	agentStartGate = freshGate{route: "POST /agents/{id}/start", refusal: AgentStartStepUp, why: AgentStartStepUpWhy}
	// Single sign-on (oidc_signin.go): a link is a new way into the account,
	// and an admin removing one changes how another person signs in.
	oidcLinkGate = freshGate{route: "POST " + accountOIDCLinkPath, refusal: OIDCLinkStepUp, why: OIDCLinkWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			s.renderNotice(w, r, http.StatusForbidden, "Confirm it's you", msg)
		}}
	oidcAdminUnlinkGate = freshGate{route: "POST /admin/users/{id}" + adminOIDCUnlinkPathSuffix, refusal: OIDCUnlinkStepUp, why: OIDCUnlinkWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			s.renderAdminUsers(w, r, http.StatusForbidden, msg, "")
		}}
)

// The refusals and dialog sentences of those gates.
const (
	RunnerTokenStepUp = "Connecting a browser needs a recent sign-in. Confirm it's you, then connect it again."
	AdminStepUp       = "Making an invite or a reset link needs a recent sign-in. Confirm it's you, then try again."
	AgentStartStepUp  = "Starting an agent needs a recent sign-in. Confirm it's you, then start it again."
)

func RunnerTokenStepUpWhy() string {
	return "Connecting a browser needs a sign-in from the last " + stepup.WindowText() + "."
}

func AdminStepUpWhy() string {
	return "Making an invite or a reset link needs a sign-in from the last " + stepup.WindowText() + "."
}

func AgentStartStepUpWhy() string {
	return "Starting an agent needs a sign-in from the last " + stepup.WindowText() + "."
}

// AgentStartOrRotateStepUpWhy is the agent page's sentence where its ⋯ menu
// holds both gated actions.
func AgentStartOrRotateStepUpWhy() string {
	return "Starting an agent or rotating its credentials needs a sign-in from the last " + stepup.WindowText() + "."
}

// connectorApprovePath is the connector request card's Approve.
const connectorApprovePath = "/ui/connector-requests/{id}/approve"

// freshGates is EVERY route requireFreshSignIn guards (the ledger).
var freshGates = []freshGate{accessKeyMintGate, devicePairGate, connectorApproveGate,
	runnerTokenGate, adminInviteGate, adminResetLinkGate, agentStartGate, oidcLinkGate, oidcAdminUnlinkGate,
	hostJoinApproveGate, chiefHostGate, sessionShareRepointGate, taskStartAgentGate, updateStartGate, managedSaveGate, managedResumeGate, landerAllowGate}

// requireFreshSignIn runs next only when the request's session is fresh
// (stepup.Admit, on the gate's clock stepUpNow; a success slides its window). It goes INSIDE requireSession
// (which puts the sign-in time on the context): a request without one is
// refused here as stale, never let through.
func (s *Server) requireFreshSignIn(next http.HandlerFunc, g freshGate) http.HandlerFunc {
	listed := false
	for _, f := range freshGates {
		if f.route == g.route {
			listed = true
		}
	}
	if !listed {
		panic("api: requireFreshSignIn on " + g.route + ", which is not in freshGates")
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if stepup.Admit(r.Context(), s.stepUpNow()) {
			next(w, r)
			return
		}
		w.Header().Set("X-Muster-Step-Up", "required")
		if g.page != nil {
			g.page(s, w, r, g.refusal)
			return
		}
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": g.refusal, "step_up": true})
	}
}

// ---------------------------------------------------------------------------
// STARTING AN AGENT ON THE OWNER'S TYPED WORD NEEDS A FRESH SIGN-IN (operator
// decision "Gate dispatch only": "Starting workers (from the chief or a
// dispatch card) needs fresh step-up; plain chat messages to an existing agent
// don't").
//
// The owner's typed turn is what lets the chief start an agent with no
// approval card (owner_asked, chief_owner_release.go). Its marker is written
// on the owner's message, which is plain chat and stays ungated; so whether
// the typer's sign-in was FRESH when they typed it is recorded beside it, here,
// and only dispatchTurnFor — the say-so of agent_dispatch, its gate release and
// a host dispatch — reads it. A stale typer's start falls back to the approval
// card, and that card's answer in the browser needs a fresh sign-in
// (approvalSurfaceRefusal).
//
// ⚠ IN MEMORY, like the passkey card challenges: muster runs one replica. A
// restart forgets the record, and a turn still in flight across one is then
// treated as stale (fail closed: an approval card).
// ---------------------------------------------------------------------------

// freshOwnerTurns is the set of owner-turn chat messages typed on a fresh
// sign-in, each until its turn budget runs out.
type freshOwnerTurns struct {
	mu    sync.Mutex
	until map[int64]time.Time
}

// freshOwnerTurnsMax bounds the set; the soonest to lapse goes first.
const freshOwnerTurnsMax = 4096

// note records message id as typed on a fresh sign-in, until until.
func (f *freshOwnerTurns) note(id int64, until time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.until == nil {
		f.until = map[int64]time.Time{}
	}
	now := time.Now()
	for k, u := range f.until {
		if !now.Before(u) {
			delete(f.until, k)
		}
	}
	for len(f.until) >= freshOwnerTurnsMax {
		var oldest int64
		var at time.Time
		for k, u := range f.until {
			if at.IsZero() || u.Before(at) {
				oldest, at = k, u
			}
		}
		delete(f.until, oldest)
	}
	f.until[id] = until
}

// fresh reports whether message id was typed on a fresh sign-in and its turn
// has not lapsed.
func (f *freshOwnerTurns) fresh(id int64, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.until[id]
	return ok && now.Before(u)
}

// DispatchCardStepUp refuses an approval card's answer in the browser on a
// stale sign-in, and DispatchCardStepUpWhy is the confirm dialog's sentence.
const DispatchCardStepUp = "Approving an agent start needs a recent sign-in. Confirm it's you, then answer again."

func DispatchCardStepUpWhy() string {
	return "Approving an agent start needs a sign-in from the last " + stepup.WindowText() + "."
}

// approvalCardStepUpWhy is DispatchCardStepUpWhy when owner card a — the
// reader's own — is a chief's approval card for an agent start
// (approvalCardAsk), "" otherwise: the Asks list then draws its answer form
// data-step-up-form, so a stale sign-in confirms in place instead of answering
// into approvalSurfaceRefusal. A card whose hold cannot be read is gated, as
// the refusal is.
func (s *Server) approvalCardStepUpWhy(ctx context.Context, a attention.Ask) string {
	if !a.OwnerCard || a.Owner != requestOwner(ctx) {
		return ""
	}
	if card, err := s.approvalCardAsk(ctx, a.ID); err != nil || card {
		return DispatchCardStepUpWhy()
	}
	return ""
}

// cardStepUpWhy is THE rule for whether owner card a's answer needs a fresh
// sign-in from its reader, as the confirm dialog's sentence ("" for none): a
// team's dispatch or end card (teamCardStepUpWhy), or the reader's own chief's
// approval card (approvalCardStepUpWhy). The Asks list and the ask page both
// draw the answer form from it.
func (s *Server) cardStepUpWhy(ctx context.Context, a attention.Ask) string {
	if why := s.teamCardStepUpWhy(ctx, a); why != "" {
		return why
	}
	// An ask whose answer would be the owner's say-so, on a stale sign-in
	// (chief_say_so.go saySoStepUpWhy).
	if why := s.saySoStepUpWhy(ctx, a); why != "" {
		return why
	}
	// An owner start card's Start agent (owner_start_card.go).
	if why := s.ownerStartStepUpWhy(ctx, a); why != "" {
		return why
	}
	return s.approvalCardStepUpWhy(ctx, a)
}

// errStepUpLapsed is the cause an interactive socket's context ends with when
// its sign-in stops being fresh (withStepUpLapse).
var errStepUpLapsed = errors.New("the sign-in is no longer fresh enough to type")

// TerminalStepUpLapsed is what a terminal page is told when its live keys end
// with the window.
const TerminalStepUpLapsed = "Your sign-in is older than the step-up window, so typing is off. Confirm it's you to type again."

// withStepUpLapse ends an INTERACTIVE socket's context (cause errStepUpLapsed)
// at the instant its request's sign-in stops being fresh (stepup.FreshUntil,
// measured on the gate's own clock, stepUpNow). The upgrade checked the
// sign-in once; without this an interactive terminal opened a minute inside
// the window kept its shell for as long as the browser held the socket.
// A read-only socket is left alone: watching needs no step-up.
func (s *Server) withStepUpLapse(ctx context.Context, interactive bool) (context.Context, context.CancelFunc) {
	if !interactive {
		return context.WithCancel(ctx)
	}
	return context.WithTimeoutCause(ctx, stepup.FreshUntil(ctx).Sub(s.stepUpNow()), errStepUpLapsed)
}
