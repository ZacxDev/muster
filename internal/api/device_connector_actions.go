package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/mirror"
)

// ---------------------------------------------------------------------------
// A CONNECTOR REQUEST'S APPROVE AND DENY, FROM A PAIRED PHONE'S NOTIFICATION
// (docs/design/android.md, "The signed connector actions, as built").
//
//   POST /api/device/actions/connectors/requests/{id}/approve  {nonce, signature}
//   POST /api/device/actions/connectors/requests/{id}/deny     {nonce, signature}
//
// 🔴 ONE CORE, TWO DOORS. A verified tap is decideConnectorGrant — the SAME
// decision the Connectors tab's Approve and Deny make, under the device
// owner's own principal (row-level security: another owner's request, and a
// team's, is not found) — so the grant, its credential source, the shared
// approval (an approval becomes the owner's standing grant and approves the
// requests it covers), the audit line, the withdrawal of every settled
// request's notification and the nudge to open Connectors tabs are the web's.
// The audit line adds where it came from (deviceDecisionNote), and the
// device.action row records the outcome.
//
// 🔴 SIGNED, AS EVERY PHONE ACTION IS (the operator's one rule; Deny
// included). On the web, Approve needs a recent sign-in (connectorApproveGate)
// and Deny none; here both need the step-up key's signature over a challenge
// bound to the action and the request, single use, two minutes. The signature
// is that action's own fresh proof (docs/decisions.md, "A phone approves or
// denies a connector request with a signed action").
// ---------------------------------------------------------------------------

// isConnectorAction reports whether action is a connector request's.
func isConnectorAction(action string) bool {
	return action == actionConnectorApprove || action == actionConnectorDeny
}

// handleDeviceConnectorApprove is POST /api/device/actions/connectors/requests/{id}/approve.
func (s *Server) handleDeviceConnectorApprove(w http.ResponseWriter, r *http.Request) {
	s.deviceConnectorDecide(w, r, actionConnectorApprove, true)
}

// handleDeviceConnectorDeny is POST /api/device/actions/connectors/requests/{id}/deny.
func (s *Server) handleDeviceConnectorDeny(w http.ResponseWriter, r *http.Request) {
	s.deviceConnectorDecide(w, r, actionConnectorDeny, false)
}

// deviceConnectorDecide verifies the signed tap, then makes THE decision.
func (s *Server) deviceConnectorDecide(w http.ResponseWriter, r *http.Request, action string, approve bool) {
	if s.ext.Connectors == nil {
		noteDeviceRequest(w, r, action, 0)
		s.actionRefuse(w, http.StatusNotFound, actionCodeNotFound, "this server serves no connector requests")
		return
	}
	var body struct {
		Nonce     string `json:"nonce"`
		Signature string `json:"signature"`
	}
	id, c, ok := s.deviceSignedAction(w, r, action, "connector request", &body, &body.Nonce, &body.Signature, func() []byte { return nil })
	if !ok {
		return
	}
	// 🔴 SIGNED AND VERIFIED (deviceSignedAction): the decision's audit line
	// names the phone (deviceDecisionNote).
	ctx := withVerifiedDeviceAction(r.Context(), s.stepUpNow())
	g, shared, err := s.decideConnectorGrant(ctx, id, approve, connectors.DecisionSource{})
	outcome := ""
	var missing errConnectorMissing
	var poolWorker errPoolWorkerGitHubGrant
	switch {
	case err == nil:
		outcome = g.Status
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": g.ID, "status": g.Status, "shared": len(shared.Approved)})
	case errors.Is(err, connectors.ErrNotFound):
		outcome = actionCodeNotFound
		s.actionRefuse(w, http.StatusNotFound, actionCodeNotFound, "no such connector request among yours")
	case errors.Is(err, connectors.ErrNotPending):
		outcome = actionCodeNotOpen
		s.actionRefuse(w, http.StatusConflict, actionCodeNotOpen, "that request was already decided")
	case errors.Is(err, errRoleUncertain):
		outcome = actionCodeFailed
		s.actionRefuse(w, http.StatusServiceUnavailable, actionCodeFailed, err.Error())
	case errors.As(err, &missing), errors.As(err, &poolWorker), errors.As(err, new(errOfficerConnector)):
		outcome = actionCodeNotApprovable
		s.actionRefuse(w, http.StatusConflict, actionCodeNotApprovable, err.Error()+"; the request was not approved")
	default:
		outcome = actionCodeFailed
		s.logger.Printf("devices: device %d %s on connector request %d: %v", c.DeviceID, action, id, err)
		s.actionRefuse(w, http.StatusInternalServerError, actionCodeFailed, "could not record the decision")
	}
	if aerr := s.ext.Devices.RecordAction(r.Context(), c, outcome); aerr != nil {
		s.logger.Printf("devices: device %d: audit %s on connector request %s (%s): %v", c.DeviceID, c.Action, c.Target, outcome, aerr)
	}
}

// connectorRequestConfirms is what the phone's prompt shows for a tap on
// connector request id's Approve or Deny: who asks for which connector, and
// why, read from the PENDING request under ctx's principal (the phone's
// owner). "" when it is not theirs, not pending, or unreadable. Display only:
// the challenge binds the action and the request, never this text.
func (s *Server) connectorRequestConfirms(ctx context.Context, id int64) string {
	if s.ext.Connectors == nil {
		return ""
	}
	g, err := s.ext.Connectors.GetGrant(ctx, id)
	if err != nil || g.Status != connectors.StatusPending {
		return ""
	}
	text := g.AgentName + " asks for connector " + g.Connector
	if reason := strings.TrimSpace(g.Reason); reason != "" {
		text += ": " + reason
	}
	return mirror.OneLine(text, 1000)
}

// deviceDecisionNote is what a connector decision's audit line adds when a
// paired phone's step-up key signed it (withVerifiedDeviceAction, set only by
// a signed action's handler after the signature verified): the device's id.
// "" for every other door.
func deviceDecisionNote(ctx context.Context) string {
	if _, ok := verifiedDeviceActionAt(ctx); !ok {
		return ""
	}
	d := deviceFromContext(ctx)
	if d.ID <= 0 {
		return ""
	}
	return " from paired phone " + devices.Object(d.ID) + ", signed by its step-up key"
}
