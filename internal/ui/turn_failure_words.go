package ui

import (
	"encoding/json"
	"regexp"
)

// A FAILED TURN IN WORDS. A chat turn the agent's runtime refused used to
// reach the person as its wire text — `a turn failed: responses HTTP 504:
// {"error":{"type":"not_submitted","message":"no UserPromptSubmit matching …
// attach to the pane"}}` — on the chat's error line and the chief's failed-turn
// notice. A failure the runtime TYPES (ccd's failure vocabulary, cmd/ccd
// failure.go) is said here in the person's words, with whether sending the
// same message again is safe (Retry). An untyped failure, or a type with no
// words here, keeps its text.

// The ccd failure types said in words (cmd/ccd failure.go; a wire contract).
const (
	turnFailNotSubmitted = "not_submitted"
	turnFailNotReady     = "not_ready"
	turnFailCapacity     = "capacity"
)

// The words: what happened (turnFailureBase), then what to do — Retry on the
// chat's error line (TurnFailureWords), sending it again on the failed-turn
// notice, which has no Retry of its own (PlainTurnFailure).
const (
	turnFailedNotSubmitted = "Your message did not reach the agent: its session did not take it in time (it may still have been starting). Nothing was lost."
	turnFailedNotReady     = "The agent's session was not ready for a message yet (it was starting or restarting)."
	turnFailedCapacity     = "The agent was busy in all of its sessions, so this message was not started."
	// TurnFailedRetryMove closes a failure's words on the chat's error line.
	TurnFailedRetryMove = " Retry sends the same message again."
	// TurnFailedSendAgainMove closes them on the failed-turn notice.
	TurnFailedSendAgainMove = " Send your message again."
)

// turnFailureBase is what happened, in words, for typ; "" for a type said as
// it is. Each is a failure in which no model turn ran, so the same message may
// be sent again: not_submitted (a resend of the SAME text submits the line
// that may still hold it, alone: ccd's unsentPaste), not_ready (nothing was
// typed), capacity (nothing was started).
func turnFailureBase(typ string) string {
	switch typ {
	case turnFailNotSubmitted:
		return turnFailedNotSubmitted
	case turnFailNotReady:
		return turnFailedNotReady
	case turnFailCapacity:
		return turnFailedCapacity
	}
	return ""
}

// TurnFailureWords is a failed turn's words on the chat's error line when the
// runtime typed it typ (agents.RuntimeError.Type), and whether the line offers
// Retry (a resend of the same text). "", false for a type said as it is.
func TurnFailureWords(typ string) (words string, retry bool) {
	if b := turnFailureBase(typ); b != "" {
		return b + TurnFailedRetryMove, true
	}
	return "", false
}

// The chat's Retry (agentChatScript's "error" case): drawn on the error line of
// a failure the server marked `retry` (internal/api wsTurnError), it sends the
// same text again. ChatRetryAttr marks that line, ChatRetryButtonAttr the
// button.
const (
	ChatRetryLabel      = "Retry"
	ChatRetryAttr       = "data-chat-retry"
	ChatRetryButtonAttr = "data-chat-retry-send"
)

// runtimeFailureRE finds the runtime's typed failure in a stored failure's
// text: agents.RuntimeError's "responses HTTP <status>: <body>" with ccd's
// JSON body (byte-identical to what is stored; internal/agents responses.go).
var runtimeFailureRE = regexp.MustCompile(`responses HTTP [0-9]{3}: (\{.*\})`)

// PlainTurnFailure is a stored failure's reason (an agent's outcome reason,
// a turn's error) as the person reads it: TurnFailureWords for the typed
// failure it carries, else reason unchanged. The words replace ONLY a reason
// whose body is ccd's typed failure; nothing else is rewritten.
func PlainTurnFailure(reason string) string {
	m := runtimeFailureRE.FindStringSubmatch(reason)
	if m == nil {
		return reason
	}
	var body struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(m[1]), &body) != nil {
		return reason
	}
	if b := turnFailureBase(body.Error.Type); b != "" {
		return b + TurnFailedSendAgainMove
	}
	return reason
}
