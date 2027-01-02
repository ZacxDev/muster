package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// A MESSAGE TO THE CHIEF, FROM A PAIRED PHONE (docs/design/android.md, "The
// signed message to the chief, as built"):
//
//	POST /api/device/chief/message  {nonce, signature, text}
//
// 🔴 SIGNED OVER THE EXACT TEXT, as an answer is (device_actions.go): the
// challenge is bound to the action, to "chief" and to the text's sha256, single
// use, two minutes. A signature for other words, or one already used, sends
// nothing.
//
// 🔴 IT IS THE OWNER TYPING TO THEIR CHIEF, WITH A FRESH SIGN-IN. The turn is the
// chief chat's own (startAgentTurn, on the chief's primary chat), recorded as
// typed by the owner, and it marks an owner's turn as a line typed in the
// browser does — so the chief may act on it, start an agent included
// (chief_owner_release.go). What the browser proves with a session and a recent
// sign-in the phone proves with the step-up key: this person, now, these words
// (docs/decisions.md "A paired phone sends a message to the chief"). The device
// credential alone reaches none of it.
//
// It answers none of the chief's open questions, as no line typed to the chief
// does: those have their own signed answer.
// ---------------------------------------------------------------------------

const (
	// actionChiefMessage is the action's wire id and chiefMessageTarget its
	// target. It is not one of deviceActionRoutes: no push offers it.
	actionChiefMessage = "chief_message"
	chiefMessageTarget = "chief"

	// chiefMessageMaxRunes is the longest message.
	chiefMessageMaxRunes = 4000
)

// The outcomes this route adds to the signed actions' (actionCode*).
const (
	actionCodeNoChief     = "no_chief"
	actionCodeChiefNotUp  = "chief_not_running"
	actionCodeInvalidText = "invalid_text"

	// What became of an accepted message: its turn started, or it waits for a
	// chief that was asleep, which is waking.
	chiefMessageSent   = "sent"
	chiefMessageWaking = "waking"
)

// chiefMessageServed reports whether this server takes the message: agents, and
// a gateway to reach them through. Whether the owner HAS a chief is the
// summary's `chief`.
func (s *Server) chiefMessageServed() bool { return s.ext.Agents != nil && s.ext.Gateway != nil }

// handleDeviceChiefMessage is POST /api/device/chief/message.
func (s *Server) handleDeviceChiefMessage(w http.ResponseWriter, r *http.Request) {
	noteDeviceRequest(w, r, actionChiefMessage, 0)
	var body struct {
		Nonce     string `json:"nonce"`
		Signature string `json:"signature"`
		Text      string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxDeviceActionBody)).Decode(&body); err != nil {
		s.actionRefuse(w, http.StatusBadRequest, actionCodeBadRequest, "the body is not the action's JSON")
		return
	}
	c, ok := s.spendDeviceChallenge(w, r, actionChiefMessage, "message to the", chiefMessageTarget, body.Nonce, body.Signature, devices.TextHash(body.Text))
	if !ok {
		return
	}
	outcome, status, code, msg := s.sendChiefMessage(r, body.Text)
	if code == "" {
		s.writeJSON(w, status, map[string]any{"ok": true, "status": outcome})
	} else {
		outcome = code
		s.actionRefuse(w, status, code, msg)
	}
	if err := s.ext.Devices.RecordAction(r.Context(), c, outcome); err != nil {
		s.logger.Printf("devices: device %d: audit %s (%s): %v", c.DeviceID, c.Action, outcome, err)
	}
}

// sendChiefMessage starts the owner's turn for text, whose signature was
// verified: handleAgentSend's steps, in its order. code is "" when it was
// accepted, and sent then says whether its turn started or it waits for the
// chief to wake.
func (s *Server) sendChiefMessage(r *http.Request, text string) (sent string, status int, code, msg string) {
	ctx := r.Context()
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > chiefMessageMaxRunes || strings.ContainsRune(text, 0) {
		return "", http.StatusBadRequest, actionCodeInvalidText, "a message is 1 to 4000 characters"
	}
	if s.ext.Agents == nil {
		return "", http.StatusConflict, actionCodeNoChief, ViewChiefNoChief
	}
	chief, err := s.chiefAgent(ctx)
	switch {
	case errors.Is(err, ErrNoChief):
		return "", http.StatusConflict, actionCodeNoChief, ViewChiefNoChief
	case err != nil:
		s.logger.Printf("devices: chief message: resolve the chief: %v", err)
		return "", http.StatusInternalServerError, actionCodeFailed, "could not read your chief"
	case !s.takesMessages(ctx, chief):
		// Neither running nor asleep: a turn handed to it is queued nowhere
		// (handleAgentSend's rule).
		return "", http.StatusConflict, actionCodeChiefNotUp, AgentNotRunningNotice
	}
	sess, err := s.primarySession(ctx, chief)
	if err != nil {
		s.logger.Printf("devices: chief message: the chief's primary chat: %v", err)
		return "", http.StatusInternalServerError, actionCodeFailed, "could not open your chief's chat"
	}
	// 🔴 VERIFIED (spendDeviceChallenge), so the typer is the phone's owner and
	// the signature is a sign-in made at this moment, for this turn alone.
	// The mark that says so stays on signed: the turn runs on, and calls tools
	// that must never read this message's signature as their own.
	now := s.stepUpNow()
	signed := withVerifiedDeviceAction(ctx, now)
	// A chief that sleeps is woken, and gets the message once it is up: before
	// the turn gate, which is closed while one is being put to sleep.
	switch held, err := s.holdForWake(ctx, chief, sess, text, signedTypedBy(signed)); {
	case err != nil:
		s.logger.Printf("devices: chief message: keep it while the chief wakes: %v", err)
		return "", http.StatusInternalServerError, actionCodeFailed, "the message could not be kept; send it again"
	case held:
		s.logger.Printf("devices: device %d sent a message to %s, which is waking (session %d)", deviceFromContext(ctx).ID, chief.Name, sess.ID)
		return chiefMessageWaking, http.StatusOK, "", ""
	}
	if !s.turns.enter(chief.ID) {
		return "", http.StatusConflict, actionCodeChiefNotUp, ErrAgentBeingReplaced.Error()
	}
	// To the primary, whichever chat that is now (handleViewChief's rule).
	if sess, err = s.afterFreshPrimary(ctx, sess); err != nil {
		s.turns.leave(chief.ID)
		s.logger.Printf("devices: chief message: the chief's new primary chat: %v", err)
		return "", http.StatusInternalServerError, actionCodeFailed, "could not open your chief's chat"
	}
	s.startAgentTurn(stepup.WithAuthTime(withChatAdmitted(ctx), now), chief, sess, text, signedTypedBy(signed), nil)
	s.logger.Printf("devices: device %d sent a message to %s (session %d)", deviceFromContext(ctx).ID, chief.Name, sess.ID)
	return chiefMessageSent, http.StatusOK, "", ""
}

// signedTypedBy is who typed a message a paired phone's step-up key signed: the
// phone's owner, and nobody without that verified signature on ctx
// (withVerifiedDeviceAction, which only a signed route sets).
func signedTypedBy(ctx context.Context) int64 {
	p, ok := authz.From(ctx)
	if _, signed := verifiedDeviceActionAt(ctx); !signed || !ok || p.All() || p.Team || p.Via != authz.ViaDevice {
		return notTyped
	}
	return p.UserID
}
