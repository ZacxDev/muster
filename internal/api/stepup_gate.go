package api

import (
	"net/http"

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
// 🔴 ONE WRAPPER, ONE PREDICATE: requireFreshSignIn runs stepup.Fresh before the
// handler, for every route in freshGates, and answers every refusal with 403 and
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

// connectorApprovePath is the connector request card's Approve.
const connectorApprovePath = "/ui/connector-requests/{id}/approve"

// freshGates is EVERY route requireFreshSignIn guards (the ledger).
var freshGates = []freshGate{accessKeyMintGate, devicePairGate, connectorApproveGate}

// requireFreshSignIn runs next only when the request's sign-in is fresh
// (stepup.Fresh, on the gate's clock stepUpNow). It goes INSIDE requireSession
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
		if stepup.Fresh(r.Context(), s.stepUpNow()) {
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
