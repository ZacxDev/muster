package api

import (
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/push"
)

// A NOTIFICATION'S KIND, BADGE AND BUTTONS (docs/push.md "Notification
// kinds"). What each kind looks like and which buttons it may carry is
// push.Kinds, the one table; this file only says which kind a push is and,
// for an ask, whether its recipient may answer it in place.

// webPresentation is notification m's kind, badge and browser buttons as
// recipient `to` receives it under event: m's own kind (an attention send's)
// or the event's default, and — only for a plain ask its recipient may answer
// in place, by askAnswersByTap (askAnswersInline, the rule every chat's ask
// cards use, for one tapped option) —
// its option buttons. Every other push gets Open (push.WebPresentation).
func webPresentation(event string, m RouterNotification, to int64) (push.Kind, string, []push.WebAction) {
	k := push.KindFor(event, m.pushKind)
	var ask *push.InlineAsk
	if m.inlineAsk != nil && askAnswersByTap(*m.inlineAsk, to) {
		// a contract ask's recommended option is its first button
		// (ask_contract_render.go)
		ask = &push.InlineAsk{ID: m.inlineAsk.ID, Options: cleanChips(askContractOptions(m.inlineAsk.Contract, m.inlineAsk.Options))}
		if len(ask.Options) != len(m.inlineAsk.Options) {
			// An option a secret scan would redact is not drawn as a button,
			// and the shade must never offer a subset of the choices.
			ask = nil
		}
	}
	badge, actions := push.WebPresentation(k, ask)
	return k, badge, actions
}

// attentionPushKind is an attention item's kind, and the ask its buttons may
// answer (nil for none):
//
//   - an ask that needs confirming — a step-up card (a content set's
//     approval is one), an owner card (a chief's proposal, a dispatch
//     approval), an officer's task's dispatch card — is KindConfirm, and
//     never carries an ask to answer: its buttons are Open alone, whatever
//     askAnswersByTap would say;
//   - any other ask is KindAsk, carrying its ask unless the item offers no
//     actions at all (noActions);
//   - a session's held question is KindAsk too, answered on its session
//     (no ask here to answer);
//   - a waiting session and a notice are KindSession.
func attentionPushKind(it attentionItem) (push.Kind, *attention.Ask) {
	switch it.Kind {
	case attentionKindAsk:
		if it.stepUp != nil || it.ownerCard || it.optionsOnly {
			return push.KindConfirm, nil
		}
		if it.noActions || it.ask == nil {
			return push.KindAsk, nil
		}
		return push.KindAsk, it.ask
	case attentionKindQuestion:
		return push.KindAsk, nil
	case attentionKindSession, attentionKindNotice:
		return push.KindSession, nil
	}
	return "", nil
}
