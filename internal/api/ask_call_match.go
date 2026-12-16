package api

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A CALL WHOSE RESULT NAMES NO ASK, MATCHED TO ITS ASK BY WHAT IT ASKED.
//
// An opencode-runtime agent's turn records every tool call with NO output
// (ccd's ocTurnOutcome, cmd/ccd/opencode.go), so its attention_ask and
// ask_owner results are stored empty and never name the ask muster filed for
// them. Both chats' cards (askCardsForChat, ownerCardsFor) then find the ask
// by THIS one rule.
//
// 🔴 EXACT, NEVER NEAREST IN TIME. The rule used to take the agent's ask filed
// nearest the call (askAtCall). But a turn's rows — call and result alike —
// are stored when the turn ENDS, so "nearest the call" was nearest the turn's
// END: two calls in one turn swapped their asks (a tap on one card answered
// the other with its answer), a refused call took whatever card was filed
// within seconds of the end (a dispatch approval), and an ask filed early in a
// long turn matched nothing. Now an ask is a call's only when:
//
//   - its stored question and options are EXACTLY the call's arguments, as the
//     store keeps them (attention.New's cleaning: the question trimmed, each
//     option trimmed, blanks dropped);
//   - the caller's kind admits it (keep: the same asker and chat, and for an
//     owner card not one that starts something);
//   - it was filed within the call's turn: no later than the call's result
//     row (the turn's end), and no earlier than the turn's start
//     (turnStartBound) — so another chat's ask with the same question, or an
//     earlier turn's whose call fell out of the chat's window, is not it;
//   - and the pairing is UNIQUE both ways: exactly one unnamed call asked it,
//     and exactly one such ask exists. Anything ambiguous — the same question
//     asked twice — matches nothing: no card is bound to a guess.
// ---------------------------------------------------------------------------

// askCall is a stored call whose result named no ask: its tool id, what it
// asked (askShapeKey), the earliest its turn can have filed an ask
// (turnStartBound) and when its result row was stored — the latest (zero:
// unknown, no bound).
type askCall struct {
	toolID string
	key    string
	from   time.Time
	at     time.Time
}

// askShapeKey is a question and its options as the attention store keeps
// them, as one comparable key; "" for no question.
func askShapeKey(question string, options []string) string {
	q := strings.TrimSpace(question)
	if q == "" {
		return ""
	}
	parts := []string{q}
	for _, o := range options {
		if o = strings.TrimSpace(o); o != "" {
			parts = append(parts, o)
		}
	}
	return strings.Join(parts, "\x1f")
}

// attentionAskCallKey is an attention_ask call's arguments' key ("" for
// arguments it cannot read).
func attentionAskCallKey(arguments string) string {
	var in struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}
	if json.Unmarshal([]byte(arguments), &in) != nil {
		return ""
	}
	return askShapeKey(in.Question, in.Options)
}

// ownerAskCallKey is an ask_owner call's arguments' key: its question and its
// options' labels ("" for arguments the tool refuses, and for a call that
// proposes a route — its buttons are muster's, and its card is opened on its
// own page). The stored call is read as the chat draws it (ui.ReadOwnerAskCall:
// a field the tool does not take, which the runtime's client never sent, is
// ignored), so a call drawn as a card is matched to its ask.
func ownerAskCallKey(arguments string) string {
	ask, err := ui.ReadOwnerAskCall(arguments)
	if err != nil || ask.Proposes != nil {
		return ""
	}
	labels := make([]string, 0, len(ask.Options))
	for _, o := range ask.Options {
		labels = append(labels, o.Label)
	}
	return askShapeKey(ask.Question, labels)
}

// matchAskCalls is THE rule (above): each of calls' asks among cands — that no
// named result took (used) and that keep admits — by the call's tool id.
func matchAskCalls(calls []askCall, cands []attention.Ask, used map[int64]bool, keep func(attention.Ask) bool) map[string]attention.Ask {
	asked := map[string]int{}
	for _, c := range calls {
		if c.key != "" {
			asked[c.key]++
		}
	}
	var out map[string]attention.Ask
	for _, c := range calls {
		if c.key == "" || asked[c.key] != 1 {
			continue // asked twice: ambiguous
		}
		var match attention.Ask
		n := 0
		for _, a := range cands {
			if used[a.ID] || askShapeKey(a.Question, a.Options) != c.key || (!c.at.IsZero() && a.CreatedAt.After(c.at)) ||
				(!c.from.IsZero() && a.CreatedAt.Before(c.from)) {
				continue
			}
			if keep != nil && !keep(a) {
				continue
			}
			match, n = a, n+1
		}
		if n != 1 {
			continue // none, or the same question filed twice: ambiguous
		}
		if out == nil {
			out = map[string]attention.Ask{}
		}
		out[c.toolID] = match
	}
	return out
}

// unnamedAskCalls is lines' calls of tool (any runtime's spelling) whose
// result is stored OK and EMPTY, each with its arguments' key (by keyOf) and
// its turn's bounds (turnStartBound, the result row's time).
func unnamedAskCalls(lines []ui.ChatLine, tool string, keyOf func(string) string) []askCall {
	type called struct {
		args string
		from time.Time
	}
	calls := map[string]called{}
	input := -1 // the newest input row (a user turn's) so far
	var out []askCall
	for i, l := range lines {
		if l.Role == "user" && l.Kind != "tool_result" {
			input = i
			continue
		}
		if l.ToolID == "" || !ui.MusterToolIs(l.ToolName, tool) {
			continue
		}
		switch l.Kind {
		case "tool_call":
			calls[l.ToolID] = called{args: l.Content, from: turnStartBound(lines, input)}
		case "tool_result":
			if l.ToolOK && strings.TrimSpace(l.Content) == "" {
				if c, ok := calls[l.ToolID]; ok {
					out = append(out, askCall{toolID: l.ToolID, key: keyOf(c.args), from: c.from, at: l.At})
				}
			}
		}
	}
	return out
}

// turnStartBound is the earliest an ask of the turn whose input row is
// lines[input] can have been filed (zero: unknown, no bound):
//
//   - the row BEFORE the input row: the previous turn's, stored when that
//     turn ended — before this one began (a session's turns never overlap:
//     the turn gate and the session claim);
//   - with none in lines (the input row is the oldest the chat read), a TYPED
//     input row's own time: runEnteredTurn stores the owner's line FIRST, as
//     its turn begins. 🔴 NOT an untyped one's: a delivered answer's or a
//     plugin relay's input row is stored only AFTER its turn
//     (runDeliveredTurn), so its time is the turn's end, later than the asks
//     the turn filed.
//
// An ask filed before it — another chat's (attention_ask stores no chat), an
// earlier turn's whose call fell out of the chat's window — is never this
// call's.
func turnStartBound(lines []ui.ChatLine, input int) time.Time {
	switch {
	case input < 0:
		return time.Time{}
	case input > 0:
		return lines[input-1].At
	case lines[input].Typed:
		return lines[input].At
	}
	return time.Time{}
}
