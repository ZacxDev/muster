package ui

// A FAILED TURN IN WORDS. A chat turn the agent's runtime refused used to
// reach the person as its wire text — `a turn failed: responses HTTP 504:
// {"error":{"type":"not_submitted","message":"no UserPromptSubmit matching …
// attach to the pane"}}` — on the chat's error line and the chief's failed-turn
// notice. A failure the runtime TYPES (ccd's failure vocabulary, cmd/ccd
// failure.go; its codes, internal/podagent) is said here in the person's
// words, with whether sending the same message again is safe (Retry).
//
// 🔴 RETRY ONLY WHERE THE MESSAGE PROVABLY DID NOT RUN. The CLI has been seen
// to run a not_submitted prompt anyway, and a chief's turn can start an agent:
// a blind resend could do it twice. So Retry is offered for a not_submitted
// whose text ccd took back out of the input line (podagent.CodeInputCleared)
// and for failures in which nothing was typed (not_ready, capacity) — never
// for an unconfirmed one, whose words say it may have run. A text the CLI took
// late is not a failure at all: ccd binds the turn to it (cmd/ccd
// settleUnsubmitted).

// TurnFailureKind is a failed turn's kind as its runtime typed it: ccd's
// failure `type` and `code`, "" for none (stored with the outcome, migration
// 0249).
type TurnFailureKind struct {
	Type, Code string
}

// The ccd failure types and codes said in words (a wire contract: cmd/ccd
// failure.go, internal/podagent wire.go).
const (
	turnFailNotSubmitted  = "not_submitted"
	turnFailNotReady      = "not_ready"
	turnFailCapacity      = "capacity"
	turnCodeInputCleared  = "input_cleared"
	turnCodeInputNotEmpty = "input_not_empty"
	turnCodeToolsMissing  = "tools_not_connected"
)

// The words. Each says what is TRUE of that kind: whether the message ran.
const (
	turnFailedCleared = "Your message did not reach the agent: its session did not take it in time (it may still have been " +
		"starting), so muster took it back out. It did not run."
	turnFailedUnconfirmed = "muster could not confirm your message reached the agent: its session did not report taking it, " +
		"so it may still have run. Look for its reply before you send it again."
	turnFailedNotReady = "The agent's session was not ready for a message yet (it was starting or restarting), so nothing was sent."
	turnFailedDraft    = "The agent's session has text typed in its input that muster did not put there (someone's draft), " +
		"so your message was not added to it: nothing was sent."
	turnFailedTools = "The agent could not connect to muster in time, so your message was not sent. It is trying again, " +
		"which usually takes less than a minute."
	turnFailedCapacity = "The agent was busy in all of its sessions, so this message was not started."
	// TurnFailedGeneric is the notice's words for a failure whose kind was
	// not stored (one recorded before it was).
	TurnFailedGeneric = "The agent's last turn failed."
	// TurnFailedRetryMove closes a retryable failure's words on the chat's
	// error line; TurnFailedSendAgainMove on the failed-turn notice, which has
	// no Retry of its own.
	TurnFailedRetryMove     = " Retry sends the same message again."
	TurnFailedSendAgainMove = " Send it again."
)

// turnFailureBase is what happened, in words, for kind k, and whether the
// message provably did not run (so it may be sent again); "" for a kind said
// as the runtime said it.
func turnFailureBase(k TurnFailureKind) (words string, unrun bool) {
	switch k.Type {
	case turnFailNotSubmitted:
		if k.Code == turnCodeInputCleared {
			return turnFailedCleared, true
		}
		return turnFailedUnconfirmed, false
	case turnFailNotReady:
		if k.Code == turnCodeInputNotEmpty {
			return turnFailedDraft, true
		}
		if k.Code == turnCodeToolsMissing {
			return turnFailedTools, true
		}
		return turnFailedNotReady, true
	case turnFailCapacity:
		return turnFailedCapacity, true
	}
	return "", false
}

// TurnFailureWords is a failed turn's words on the chat's error line for
// kind k, and whether the line offers Retry (a resend of the same text: only
// when it provably did not run). "", false for a kind said as it is.
func TurnFailureWords(k TurnFailureKind) (words string, retry bool) {
	b, unrun := turnFailureBase(k)
	if b == "" {
		return "", false
	}
	if unrun {
		return b + TurnFailedRetryMove, true
	}
	return b, false
}

// outcomeReasonWords is a failed outcome's reason as the notice says it: the
// stored kind's words (k nil: a failure recorded before kinds were stored —
// TurnFailedGeneric), else reason itself (an untyped failure, or a typed one
// with no words here: its own sentence, a rate limit's reset time).
func outcomeReasonWords(reason string, k *TurnFailureKind) string {
	if k == nil {
		return TurnFailedGeneric
	}
	b, unrun := turnFailureBase(*k)
	switch {
	case b == "":
		return reason
	case unrun:
		return b + TurnFailedSendAgainMove
	}
	return b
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
