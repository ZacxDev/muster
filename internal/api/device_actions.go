package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/push"
)

// ---------------------------------------------------------------------------
// A PAIRED PHONE'S SIGNED ACTIONS, Phase 2 — asks only (docs/design/android.md,
// "A gated action, step by step", "Which actions are gated", "Action ids";
// the contract an app builds against: "The signed ask actions, as built").
//
//   POST /api/device/challenge            {action, target, text_sha256?}
//     → {nonce, expires_at, message}: a one-time challenge bound to the
//       action, its target and the sha256 of the exact text (internal/devices
//       challenge.go). The app signs `message` with its step-up key.
//   POST /api/device/actions/attention/asks/{id}/answer  {nonce, signature, answer}
//   POST /api/device/actions/attention/asks/{id}/cancel  {nonce, signature}
//   POST /api/device/actions/connectors/requests/{id}/approve  {nonce, signature}
//   POST /api/device/actions/connectors/requests/{id}/deny     {nonce, signature}
//     (a connector request's Approve and Deny: device_connector_actions.go)
//
// 🔴 ONE CORE, TWO DOORS. A verified answer is answerAskFrom — the SAME call
// the Attention view's form and a session's attention_answer make, under the
// device owner's own principal (row-level security: another owner's ask is
// not found) — and a dismissal is cancelAsk. So the notification cleared, the
// waiters woken, the delivery queued: all identical to the web.
//
// 🔴 EVERY ACTION IS SIGNED (operator decision: one rule, refusals included),
// and the challenge is spent before the action is judged, so a retry needs a
// new challenge and a replay is refused.
// ---------------------------------------------------------------------------

// The action wire ids this server serves, each naming exactly one route — the
// app's table (docs/design/android.md, "Action ids"), exact strings.
const (
	actionAskAnswer        = push.ActionAskAnswer
	actionAskDismiss       = push.ActionAskDismiss
	actionConnectorApprove = push.ActionConnectorApprove
	actionConnectorDeny    = push.ActionConnectorDeny
)

const (
	deviceChallengePath  = deviceAPIPrefix + "/challenge"
	deviceActionsPrefix  = deviceAPIPrefix + "/actions"
	deviceAskAnswerRoute = "POST " + deviceActionsPrefix + "/attention/asks/{id}/answer"
	deviceAskCancelRoute = "POST " + deviceActionsPrefix + "/attention/asks/{id}/cancel"
	// A connector request's Approve and Deny (device_connector_actions.go).
	deviceConnectorApproveRoute = "POST " + deviceActionsPrefix + "/connectors/requests/{id}/approve"
	deviceConnectorDenyRoute    = "POST " + deviceActionsPrefix + "/connectors/requests/{id}/deny"
)

// deviceActionRoutes is THE LEDGER of signed action routes: wire id → the one
// route it names. Payload v2 offers only these ids (an ask's: attentionNotification;
// a connector request's: onConnectorRequested), the mux
// registers exactly these routes, and TestEveryDeviceActionIsARouteAndARow
// holds both to the design doc's table.
var deviceActionRoutes = map[string]string{
	actionAskAnswer:  deviceAskAnswerRoute,
	actionAskDismiss: deviceAskCancelRoute,
	// A connector request's Approve and Deny.
	actionConnectorApprove: deviceConnectorApproveRoute,
	actionConnectorDeny:    deviceConnectorDenyRoute,
}

// The machine-readable refusal codes of the signed routes (the `code` of the
// JSON error body), for the app to branch on.
const (
	actionCodeBadRequest    = "bad_request"
	actionCodeNoKey         = "no_stepup_key"
	actionCodeKeyNotAllowed = "key_not_allowed"
	actionCodeInvalid       = "challenge_invalid"
	actionCodeUsed          = "challenge_used"
	actionCodeExpired       = "challenge_expired"
	actionCodeBadSignature  = "bad_signature"
	actionCodeNotFound      = "not_found"
	actionCodeNotOpen       = "not_open"
	actionCodeInvalidAnswer = "invalid_answer"
	actionCodeFailed        = "failed"
	// actionCodeNotOperator: a TEAM's question, and the device's owner is not
	// an operator or a manager of the team now (team sharing 2b.4).
	actionCodeNotOperator = "not_operator"
	// actionCodeNotApprovable: a connector request muster will not approve as
	// it stands (its connector has no credential yet, an officer's or a pool
	// worker's request the Connectors tab refuses too); the sentence says why.
	actionCodeNotApprovable = "not_approvable"
)

func (s *Server) registerDeviceActionRoutes(mux Mux) {
	mux.HandleFunc("POST "+deviceChallengePath, s.logDeviceRoute(s.requireDeviceToken(s.handleDeviceChallenge), "challenge"))
	mux.HandleFunc(deviceAskAnswerRoute, s.logDeviceRoute(s.requireDeviceToken(s.handleDeviceAskAnswer), "signed action"))
	mux.HandleFunc(deviceAskCancelRoute, s.logDeviceRoute(s.requireDeviceToken(s.handleDeviceAskCancel), "signed action"))
	mux.HandleFunc(deviceConnectorApproveRoute, s.logDeviceRoute(s.requireDeviceToken(s.handleDeviceConnectorApprove), "signed action"))
	mux.HandleFunc(deviceConnectorDenyRoute, s.logDeviceRoute(s.requireDeviceToken(s.handleDeviceConnectorDeny), "signed action"))
	// The message to the chief (device_chief_message.go). A literal pattern: the
	// provisioner seam's ledger derives its wrapped routes from the source.
	mux.HandleFunc("POST /api/device/chief/message", s.logDeviceRoute(s.requireDeviceToken(s.requireGatewayProvisioner(s.handleDeviceChiefMessage)), "signed action"))
}

// actionRefuse answers a refused signed request: {error, code}.
func (s *Server) actionRefuse(w http.ResponseWriter, status int, code, msg string) {
	if lw, ok := w.(*deviceLogWriter); ok {
		lw.code = code
	}
	s.writeJSON(w, status, map[string]any{"error": msg, "code": code})
}

// ---------------------------------------------------------------------------
// ONE LOG LINE PER PHONE REQUEST (logDeviceRoute): every POST to the
// challenge route and to a signed action route, whatever its outcome — so a
// tap that failed on the phone can be found in the server's log, and a tap
// that never arrived is the absence of its line.
//
//	devices: challenge outcome=ok action=ask_answer ask=41 device=3 owner=7 status=200 in=12ms
//	devices: signed action outcome=ok action=connector_approve request=17 device=3 owner=7 status=200 in=40ms
//
// The target is named for what it is: `ask=` for an ask's action (and for a
// line whose action is not known yet), `request=` for a connector request's.
// outcome is the route's refusal code (the actionCode* values the app
// branches on), "ok", "bad_token" for a credential requireDeviceToken
// refused, or "status_<n>" for any other answer. 🔴 NOTHING THE REQUEST
// CARRIES IS LOGGED but those ids, read after they parsed: never the token, the
// nonce, the signed message, the signature, or the answer's text.
// ---------------------------------------------------------------------------

// deviceLogWriter is the response of one logged phone request: its status,
// and the refusal code actionRefuse answered with.
type deviceLogWriter struct {
	http.ResponseWriter
	status int
	code   string
	note   deviceLogNote
}

// deviceLogNote is what the handler learned about the request as it parsed it.
type deviceLogNote struct {
	action        string
	ask           int64
	device, owner int64
}

func (w *deviceLogWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *deviceLogWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *deviceLogWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// noteDeviceRequest records, for the request's log line, its action and ask
// and the device that sent it (zero values are left as they were).
func noteDeviceRequest(w http.ResponseWriter, r *http.Request, action string, ask int64) {
	lw, ok := w.(*deviceLogWriter)
	if !ok {
		return
	}
	if action != "" {
		lw.note.action = action
	}
	if ask > 0 {
		lw.note.ask = ask
	}
	if d := deviceFromContext(r.Context()); d.ID > 0 {
		lw.note.device, lw.note.owner = d.ID, d.OwnerID
	}
}

// logDeviceRoute wraps a phone route (OUTSIDE requireDeviceToken, so a refused
// credential is logged too) with its one log line. The handler is the FIRST
// argument, as every route wrapper's is (the route walks read the handler a
// registration closes over from there).
func (s *Server) logDeviceRoute(next http.HandlerFunc, route string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		lw := &deviceLogWriter{ResponseWriter: w}
		next(lw, r)
		status := lw.status
		if status == 0 {
			status = http.StatusOK
		}
		outcome := lw.code
		switch {
		case outcome != "":
		case status < 300:
			outcome = "ok"
		case status == http.StatusUnauthorized:
			outcome = "bad_token"
		default:
			outcome = "status_" + strconv.Itoa(status)
		}
		action := lw.note.action
		if action == "" {
			action = "-"
		}
		key := "ask"
		if isConnectorAction(action) {
			key = "request"
		}
		s.logger.Printf("devices: %s outcome=%s action=%s %s=%d device=%d owner=%d status=%d in=%dms",
			route, outcome, action, key, lw.note.ask, lw.note.device, lw.note.owner, status, time.Since(start).Milliseconds())
	}
}

// challengeRefusal maps a devices error to the route's answer; false when err
// is not one of the challenge's refusals.
func (s *Server) challengeRefusal(w http.ResponseWriter, err error) bool {
	msg := strings.TrimPrefix(func() string {
		if err == nil {
			return ""
		}
		return err.Error()
	}(), "devices: ")
	switch {
	case errors.Is(err, devices.ErrNoStepUpKey):
		s.actionRefuse(w, http.StatusForbidden, actionCodeNoKey, msg)
	case errors.Is(err, devices.ErrKeyNotAllowed):
		s.actionRefuse(w, http.StatusForbidden, actionCodeKeyNotAllowed, msg)
	case errors.Is(err, devices.ErrChallengeInvalid):
		s.actionRefuse(w, http.StatusUnauthorized, actionCodeInvalid, msg)
	case errors.Is(err, devices.ErrChallengeUsed):
		s.actionRefuse(w, http.StatusUnauthorized, actionCodeUsed, msg)
	case errors.Is(err, devices.ErrChallengeExpired):
		s.actionRefuse(w, http.StatusUnauthorized, actionCodeExpired, msg)
	case errors.Is(err, devices.ErrBadSignature):
		s.actionRefuse(w, http.StatusUnauthorized, actionCodeBadSignature, msg)
	case errors.Is(err, devices.ErrBadToken):
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": DeviceTokenRefusal})
	default:
		return false
	}
	return true
}

// handleDeviceChallenge is POST /api/device/challenge.
func (s *Server) handleDeviceChallenge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action     string `json:"action"`
		Target     string `json:"target"`
		TextSHA256 string `json:"text_sha256"`
	}
	noteDeviceRequest(w, r, "", 0)
	if err := json.NewDecoder(io.LimitReader(r.Body, maxDeviceBody)).Decode(&body); err != nil {
		s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, `the body is {"action","target","text_sha256"}`)
		return
	}
	if _, ok := deviceActionRoutes[body.Action]; !ok && body.Action != actionChiefMessage {
		s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, "unknown action "+strconv.Quote(body.Action))
		return
	}
	// Only a known action id is logged (never the request's own string).
	noteDeviceRequest(w, r, body.Action, 0)
	var target int64
	if body.Action == actionChiefMessage {
		// A person has one chief: the target is the word, never an id.
		if body.Target != chiefMessageTarget {
			s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, "the target of "+actionChiefMessage+" is "+strconv.Quote(chiefMessageTarget))
			return
		}
	} else if id, err := strconv.ParseInt(body.Target, 10, 64); err == nil && id > 0 && strconv.FormatInt(id, 10) == body.Target {
		target = id
	} else {
		s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, "the target is an id: an ask's, or a connector request's")
		return
	}
	noteDeviceRequest(w, r, "", target)
	var text []byte
	switch body.Action {
	case actionAskAnswer, actionChiefMessage:
		b, err := hex.DecodeString(body.TextSHA256)
		if err != nil || len(b) != 32 || strings.ToLower(body.TextSHA256) != body.TextSHA256 {
			s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, body.Action+" needs text_sha256: the lowercase hex sha256 of the text's UTF-8 bytes")
			return
		}
		text = b
	default:
		if body.TextSHA256 != "" {
			s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, body.Action+" carries no text")
			return
		}
	}
	d := deviceFromContext(r.Context())
	c := devices.Challenge{DeviceID: d.ID, Action: body.Action, Target: body.Target, TextSHA256: text}
	nonce, expires, err := s.ext.Devices.CreateChallenge(r.Context(), c, s.ext.AllowPINKeys)
	if err != nil {
		if s.challengeRefusal(w, err) {
			return
		}
		s.logger.Printf("devices: device %d challenge: %v", d.ID, err)
		s.actionRefuse(w, http.StatusInternalServerError, actionCodeFailed, "the challenge could not be created")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	out := map[string]any{"nonce": nonce, "expires_at": expires.UTC().Format(time.RFC3339),
		"expires_in": int(devices.ChallengeTTL / time.Second), "message": devices.Message(nonce, c)}
	// A step-up confirmation card (host_stepup.go): the card's own text, so
	// the phone's prompt shows what a Confirm (or Refuse) of it decides —
	// the one-tap confirm from its notification. Display only: the challenge
	// and the action are the same as for any ask. 🔴 AN ASK'S ACTION ONLY: a
	// connector request's id is another sequence, and the same number may
	// name a card. A connector request's challenge carries the request
	// instead (connectorRequestConfirms), display only too.
	confirms := ""
	switch {
	case body.Action == actionChiefMessage:
		// The phone's prompt shows the message itself.
	case isConnectorAction(body.Action):
		confirms = s.connectorRequestConfirms(r.Context(), target)
	default:
		confirms = s.stepUpCardConfirms(r.Context(), body.Target)
		if confirms == "" && body.Action == actionAskAnswer {
			// An officer's task's approval card (officer_card.go):
			// what an Approve and start (or Don't start) of it decides.
			confirms = s.officerCardConfirms(r.Context(), body.Target)
		}
		if confirms == "" && body.Action == actionAskAnswer {
			// A phone decision card (phone_decisions.go): what it decides.
			confirms = s.phoneDecisionConfirms(r.Context(), body.Target)
		}
	}
	if confirms != "" {
		out["confirms"] = confirms
	}
	s.writeJSON(w, http.StatusOK, out)
}

// maxDeviceActionBody bounds a signed action's JSON body: an answer of
// attention.MaxAnswerRunes characters at the costliest JSON spelling of one
// (a 4-byte character escaped as a surrogate pair, 12 bytes), plus the nonce,
// the signature and the envelope — so a valid answer is never refused as a
// malformed body before the answer's own rule (invalid_answer) reads it.
const maxDeviceActionBody = attention.MaxAnswerRunes*12 + 4<<10

// deviceAskAction is a signed ask action's common half: the body, the ask id
// from the path, the challenge spent and the signature verified for action
// with text (nil for none). It reports false, the request answered, on any
// refusal; on success, the challenge it verified (for RecordAction).
func (s *Server) deviceAskAction(w http.ResponseWriter, r *http.Request, action string, body any, nonce, sig *string, text func() []byte) (int64, devices.Challenge, bool) {
	return s.deviceSignedAction(w, r, action, "question", body, nonce, sig, text)
}

// deviceSignedAction is every signed action's common half (deviceAskAction is
// an ask's): the body, the target's id from the path ({id}), the challenge
// spent and the signature verified for action with text. noun names the
// target in the refusal of an id that is not one ("no such question").
func (s *Server) deviceSignedAction(w http.ResponseWriter, r *http.Request, action, noun string, body any, nonce, sig *string, text func() []byte) (int64, devices.Challenge, bool) {
	pathID, _ := askIDParam(r)
	noteDeviceRequest(w, r, action, pathID)
	if err := json.NewDecoder(io.LimitReader(r.Body, maxDeviceActionBody)).Decode(body); err != nil {
		s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, "the body is not the action's JSON")
		return 0, devices.Challenge{}, false
	}
	id, ok := askIDParam(r)
	if !ok {
		s.actionRefuse(w, http.StatusNotFound, actionCodeNotFound, "no such "+noun)
		return 0, devices.Challenge{}, false
	}
	c, ok := s.spendDeviceChallenge(w, r, action, noun, strconv.FormatInt(id, 10), *nonce, *sig, text())
	return id, c, ok
}

// spendDeviceChallenge spends nonce and verifies sig for action on target with
// text's hash: THE one check of every signed route. It reports false, the
// request answered, on any refusal.
func (s *Server) spendDeviceChallenge(w http.ResponseWriter, r *http.Request, action, noun, target, nonce, sig string, text []byte) (devices.Challenge, bool) {
	sigBytes, err := devices.DecodeSignature(sig)
	if err != nil {
		s.actionRefuse(w, http.StatusUnauthorized, actionCodeBadSignature, "the signature is not base64")
		return devices.Challenge{}, false
	}
	d := deviceFromContext(r.Context())
	c := devices.Challenge{DeviceID: d.ID, Action: action, Target: target, TextSHA256: text}
	if err := s.ext.Devices.SpendChallenge(r.Context(), nonce, c, sigBytes, s.ext.AllowPINKeys); err != nil {
		if s.challengeRefusal(w, err) {
			if !errors.Is(err, devices.ErrBadToken) {
				s.logger.Printf("devices: device %d %s on %s %s refused: %v", d.ID, action, noun, target, err)
			}
			return devices.Challenge{}, false
		}
		s.logger.Printf("devices: device %d %s on %s %s: %v", d.ID, action, noun, target, err)
		s.actionRefuse(w, http.StatusInternalServerError, actionCodeFailed, "the action could not be checked")
		return devices.Challenge{}, false
	}
	return c, true
}

// verifiedDeviceActionKey carries, on an action's context, that its paired
// phone's step-up key SIGNED it — set only by withVerifiedDeviceAction, which
// only the signed-action handlers call, after deviceAskAction's
// SpendChallenge verified the signature. Never read from a header or derived
// from the principal's door.
type verifiedDeviceActionKey struct{}

// withVerifiedDeviceAction records on ctx that the action was signed by the
// device's step-up key and the signature verified at at: the same proof the
// phone's step-up confirmations rest on, so the decision counts as a fresh
// sign-in made at that moment (wakeDecisionSignIn).
func withVerifiedDeviceAction(ctx context.Context, at time.Time) context.Context {
	return context.WithValue(ctx, verifiedDeviceActionKey{}, at)
}

// verifiedDeviceActionAt is when ctx's action's signature was verified, and
// false when it carries none.
func verifiedDeviceActionAt(ctx context.Context) (time.Time, bool) {
	at, ok := ctx.Value(verifiedDeviceActionKey{}).(time.Time)
	return at, ok && !at.IsZero()
}

// askActionResult answers a performed (or refused) ask action, as the web
// route's errors map, and audits the verified action WITH that outcome
// (devices.RecordAction): the ask's new status, or the refusal's code.
func (s *Server) askActionResult(w http.ResponseWriter, r *http.Request, c devices.Challenge, a attention.Ask, err error) {
	outcome := string(a.Status)
	var refused phoneRefusal
	switch {
	case err == nil:
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": a.ID, "status": a.Status})
	case errors.As(err, &refused):
		// A phone decision card answered, its decision refused by the
		// subject's own path (phone_decisions.go): the card is closed, so
		// the buttons go, and the phone says why.
		outcome = actionCodeNotOpen
		s.actionRefuse(w, http.StatusConflict, actionCodeNotOpen, refused.msg)
	case errors.Is(err, errTeamAskNotOperator):
		outcome = actionCodeNotOperator
		s.actionRefuse(w, http.StatusForbidden, actionCodeNotOperator, TeamAskPhoneNotOperator)
	case errors.Is(err, attention.ErrNotFound):
		outcome = actionCodeNotFound
		s.actionRefuse(w, http.StatusNotFound, actionCodeNotFound, attentionErrText(err, a))
	case errors.Is(err, attention.ErrNotOpen), errors.Is(err, attention.ErrNotice):
		outcome = actionCodeNotOpen
		s.actionRefuse(w, http.StatusConflict, actionCodeNotOpen, attentionErrText(err, a))
	case errors.Is(err, errHostDecisionBusy):
		// A step-up card another door is deciding this moment: retryable
		// (its write may fail and put the decision back).
		outcome = actionCodeFailed
		s.actionRefuse(w, http.StatusServiceUnavailable, actionCodeFailed, strings.TrimPrefix(err.Error(), "step-up: "))
	case errors.Is(err, attention.ErrInvalid):
		outcome = actionCodeInvalidAnswer
		s.actionRefuse(w, http.StatusBadRequest, actionCodeInvalidAnswer, attentionErrText(err, a))
	default:
		outcome = actionCodeFailed
		s.logger.Printf("devices: ask action: %v", err)
		s.actionRefuse(w, http.StatusInternalServerError, actionCodeFailed, attentionErrText(err, a))
	}
	if aerr := s.ext.Devices.RecordAction(r.Context(), c, outcome); aerr != nil {
		s.logger.Printf("devices: device %d: audit %s on ask %s (%s): %v", c.DeviceID, c.Action, c.Target, outcome, aerr)
	}
}

// handleDeviceAskAnswer is POST /api/device/actions/attention/asks/{id}/answer.
// The signed text is the answer EXACTLY as sent: its sha256 is what the
// challenge binds, before the answer is trimmed like any other.
func (s *Server) handleDeviceAskAnswer(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil {
		s.actionRefuse(w, http.StatusNotFound, actionCodeNotFound, "this server serves no questions")
		return
	}
	var body struct {
		Nonce     string `json:"nonce"`
		Signature string `json:"signature"`
		Answer    string `json:"answer"`
		// Shown: what a draft_media phone drew of an officer's draft, with
		// its answer to the draft's phone decision card (phone_decisions.go
		// ShownDraft). When present, the signed text is shownAnswerText —
		// the answer AND these hashes — not the answer alone.
		Shown *ShownDraft `json:"shown"`
	}
	signed := func() []byte {
		if body.Shown != nil {
			return devices.TextHash(shownAnswerText(body.Answer, *body.Shown))
		}
		return devices.TextHash(body.Answer)
	}
	id, c, ok := s.deviceAskAction(w, r, actionAskAnswer, &body, &body.Nonce, &body.Signature, signed)
	if !ok {
		return
	}
	if err := s.teamPhoneAskRefusal(r.Context(), id); err != nil {
		s.askActionResult(w, r, c, attention.Ask{}, err)
		return
	}
	if body.Shown != nil && !s.isDraftPhoneCard(r.Context(), id) {
		// Hashes of a drawn draft answer a draft's card and nothing else.
		s.askActionResult(w, r, c, attention.Ask{}, fmt.Errorf("%w: only a draft's card on your phone is answered with what it showed", attention.ErrInvalid))
		return
	}
	// 🔴 SIGNED AND VERIFIED (deviceAskAction): the decision's proof travels
	// with it to its session wake, as a fresh sign-in at this moment — and
	// what the phone signed it drew, to the card's check (shownRefusal).
	ctx := withShownDraft(withVerifiedDeviceAction(r.Context(), s.stepUpNow()), body.Shown)
	// Its channel (migration 0255): the notification's signed button, or the
	// app's own screen when it drew the draft in full first.
	ch := attention.ChannelShadeButton
	if body.Shown != nil {
		ch = attention.ChannelApp
	}
	a, err := s.answerAskFrom(attention.WithAnswerChannel(ctx, ch), id, body.Answer, attention.AnswerSource{})
	s.askActionResult(w, r, c, a, err)
}

// isDraftPhoneCard reports whether ask id is a phone decision card on an
// officer's draft, read under the caller's principal.
func (s *Server) isDraftPhoneCard(ctx context.Context, id int64) bool {
	a, err := s.ext.Attention.Get(ctx, id)
	return err == nil && a.PhoneDecision != nil && a.PhoneDecision.Kind == phoneDecideDraft
}

// TeamAskPhoneNotOperator is why a paired phone's answer to — or dismissal
// of — a TEAM's question is refused: its owner is a viewer of the team now.
const TeamAskPhoneNotOperator = "this is a team's question: only an operator or a manager of the team answers it"

// errTeamAskNotOperator is teamPhoneAskRefusal's refusal of a viewer.
var errTeamAskNotOperator = errors.New(TeamAskPhoneNotOperator)

// teamPhoneAskRefusal is THE PHONE DOOR'S TEAM CHECK (team sharing 2b.4;
// docs/design/team-sharing.md A, "answer the session's Attention asks"): for
// ask id when it is a TEAM's — one of a team the device's owner is a member
// of — nil only when that person is an operator or a manager of the team on
// a FRESH read (teamOperatorNow: an enabled person, their role re-read). A
// team's dispatch card, which no phone answers, is refused on the answer
// path inside answerAskFrom (teamCardRefusal → refuseTeamDispatchCardOnPhone;
// TestAStaleTypedTurnFallsBackToTheCardAndTheCardsDoorIsGuarded) and on the
// dismissal by its handler. Any other ask — the person's own, one they cannot
// read — is nil: the answer path decides it as before.
//
// 🔴 A VIEWER IS REFUSED BY NAME, BEFORE ANYTHING IS RECORDED. Row-level
// security alone (attention_asks: read at viewer, write at operator) would
// let a viewer's phone read the ask and then find its write filtered out —
// answered as if the question were already closed.
func (s *Server) teamPhoneAskRefusal(ctx context.Context, id int64) error {
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.Team || s.ext.Attention == nil {
		return nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Owner <= 0 || a.Owner == p.UserID {
		return nil
	}
	if _, in := p.TeamScope().RoleIn(a.Owner); !in {
		return nil
	}
	if !s.teamOperatorNow(ctx, p.UserID, a.Owner) {
		return errTeamAskNotOperator
	}
	return nil
}

// refuseTeamDispatchCardOnPhone is THE phone-door refusal of a TEAM's
// dispatch card (team sharing 4.7, plan §4): such a card is answered only in
// muster in a browser, with a fresh sign-in, so a paired phone's answer to it
// — this route's, handleDeviceAskAnswer, which reaches it through
// answerAskFrom → approvalSurfaceRefusal → teamCardRefusal, before anything is
// recorded — is refused by name (TeamCardNotFromPhone) and the card stays
// open. A card whose hold cannot be read is refused too (fail closed). Any
// other ask: nil. ONE function, so every phone door that answers a team's ask
// refuses alike — the answer path through teamCardRefusal, and the
// dismissal route (handleDeviceAskCancel) by name.
func (s *Server) refuseTeamDispatchCardOnPhone(ctx context.Context, id int64) error {
	_, card, err := s.teamDispatchCard(ctx, id)
	switch {
	case err != nil:
		return err
	case card:
		return errReleaseRefused(TeamCardNotFromPhone)
	}
	return nil
}

// TeamCardPushBody leads a TEAM's dispatch card's push (teamDispatchCardPush):
// what the lock screen says in place of answer chips.
const TeamCardPushBody = "A team's dispatch card: open it in muster in a browser to approve it (not from the phone)"

// teamDispatchCardPush is THE PUSH half of refuseTeamDispatchCardOnPhone: ask
// a's notification item it, made fit for a phone that may not answer it. When
// a is a TEAM's dispatch card (teamCardHold, the same test the answer path
// runs), the push carries NO answer actions — no chips, no options line, no
// signed answer action, no suggested replies — and its body says to open it in
// muster in a browser; every phone door would refuse an answer anyway
// (TeamCardNotFromPhone), so a chip on the lock screen could only fail. A hold
// that cannot be read is taken as a card (fail closed: a push loses its chips,
// never gains one). Any other ask: it, unchanged. askPushItem, the one item
// every ask push is built from (askFiled, proposalCardFiled, officerAskFiled,
// repushAsk), calls it.
//
// It recognises a card by its HOLD, so a card must be notified after its hold
// is filed. Every team card is today: a team's dispatch cards are the
// approval card and — for a team lent the GitHub App (slice 4.8), after
// "Change repo" — the repo card (no host, so no host or runtime card); both
// are approval-blank cards, which fileHeldDispatch notifies
// (proposalCardFiled) only after raiseHeldCard committed the card with its
// hold. A team card pushed before its hold must be notified the same way.
func (s *Server) teamDispatchCardPush(ctx context.Context, a attention.Ask, it attentionItem) attentionItem {
	if !a.OwnerCard || a.Owner <= 0 || !s.ownerIsTeam(ctx, a.Owner) {
		return it
	}
	if card, err := s.teamCardHold(ctx, a); err == nil && !card {
		return it
	}
	it.noActions, it.Options, it.suggestions = true, nil, nil
	it.pushText = TeamCardPushBody + ". " + mirror.OneLine(a.Question, 1<<20)
	return it
}

// handleDeviceAskCancel is POST /api/device/actions/attention/asks/{id}/cancel.
func (s *Server) handleDeviceAskCancel(w http.ResponseWriter, r *http.Request) {
	if s.ext.Attention == nil {
		s.actionRefuse(w, http.StatusNotFound, actionCodeNotFound, "this server serves no questions")
		return
	}
	var body struct {
		Nonce     string `json:"nonce"`
		Signature string `json:"signature"`
	}
	id, c, ok := s.deviceAskAction(w, r, actionAskDismiss, &body, &body.Nonce, &body.Signature, func() []byte { return nil })
	if !ok {
		return
	}
	// A team's dispatch card is not dismissed from a phone either: the answer
	// path refuses it inside answerAskFrom (teamCardRefusal), and cancelAsk
	// has no such check, so it is asked here, by name.
	if err := s.refuseTeamDispatchCardOnPhone(r.Context(), id); err != nil {
		s.askActionResult(w, r, c, attention.Ask{}, err)
		return
	}
	if err := s.teamPhoneAskRefusal(r.Context(), id); err != nil {
		s.askActionResult(w, r, c, attention.Ask{}, err)
		return
	}
	ctx := withVerifiedDeviceAction(r.Context(), s.stepUpNow())
	a, err := s.cancelAsk(attention.WithCancelActor(ctx, attention.CancelledByOwner), id)
	if err == nil {
		// The owner's Dismiss from their phone: as the Asks page's
		// (session_wake.go).
		s.wakeDismissed(ctx, a)
	}
	s.askActionResult(w, r, c, a, err)
}
