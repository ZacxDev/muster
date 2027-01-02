package attention

import (
	"fmt"
	"strings"
)

// PhoneDecision is a PHONE DECISION CARD's binding (migration 0235;
// internal/api phone_decisions.go): an ask muster files so that a decision
// waiting on its owner — an officer's draft, an outreach batch, a held
// officer — gets buttons on the owner's paired phone, whose app draws an
// ask's options as buttons and signs the one tapped (ask_answer).
//
// Verbs are parallel to the ask's Options: the tapped option's verb is the
// one decision muster makes, and nothing else. Kind and Subject name what it
// is made on; the hashes bind it to what the notification showed, so a
// notification that went stale (the batch changed, the draft is another)
// can never approve what it did not show — the store that decides re-checks
// them under its own row lock.
type PhoneDecision struct {
	// Kind is what the card decides (internal/api phoneDecisionKind).
	Kind string `json:"kind"`
	// Subject is the thing decided: a draft's id, a batch's id, an
	// officer's id.
	Subject string `json:"subject"`
	// Officer is the officer the decision is about.
	Officer string `json:"officer,omitempty"`
	// Verbs are the decisions, one per option, in the options' order.
	Verbs []string `json:"verbs"`
	// BodySHA256 and MediaSHA256 are a draft's text and media, as the
	// notification showed them (plugins.DraftDecision's binding).
	BodySHA256  string   `json:"body_sha256,omitempty"`
	MediaSHA256 []string `json:"media_sha256,omitempty"`
	// BatchSHA256 and Approve are an outreach batch's binding: the batch as
	// the notification counted it, and the entries "Approve all" approves
	// (plugins.BatchDecision).
	BatchSHA256 string  `json:"batch_sha256,omitempty"`
	Approve     []int64 `json:"approve,omitempty"`
	// Agent is a held instance's agent name (a restart's subject).
	Agent string `json:"agent,omitempty"`
	// Shown: a draft's card filed for an owner whose every paired phone
	// shows a draft in full (push.CapDraftMedia; migration 0236). Its push
	// names the hashes (payload v2 `draft`), and its Approve is taken only
	// with the hashes the phone signed it drew — equal to BodySHA256 and
	// MediaSHA256 (internal/api phone_decisions.go, shownRefusal). false: the
	// card of a phone that shows only a short text, approved by its button
	// alone, as before.
	Shown bool `json:"shown,omitempty"`
}

// Verb is the decision option answer takes on card p with options opts: ""
// when answer is not one of them.
func (p *PhoneDecision) Verb(opts []string, answer string) string {
	if p == nil {
		return ""
	}
	for i, o := range opts {
		if o == answer && i < len(p.Verbs) {
			return p.Verbs[i]
		}
	}
	return ""
}

// cleanPhoneDecision checks n can carry its phone decision: muster's own
// asker, a question with one option per verb, never a notice, a
// multi-select, a card, a step-up card or a question to the chief.
func cleanPhoneDecision(n New) (*PhoneDecision, error) {
	p := n.PhoneDecision
	if p == nil {
		return nil, nil
	}
	switch {
	case !n.Asker.System:
		return nil, fmt.Errorf("%w: a phone decision card is muster's own", ErrInvalid)
	case n.Notice, n.Multi, n.OwnerCard, n.StepUp != nil, n.ToChief, n.Proposes != nil:
		return nil, fmt.Errorf("%w: a phone decision card is a plain question with its buttons", ErrInvalid)
	case strings.TrimSpace(p.Kind) == "" || strings.TrimSpace(p.Subject) == "":
		return nil, fmt.Errorf("%w: a phone decision card names what it decides", ErrInvalid)
	case len(p.Verbs) == 0 || len(p.Verbs) != len(n.Options):
		return nil, fmt.Errorf("%w: a phone decision card has one verb per option", ErrInvalid)
	}
	c := *p
	return &c, nil
}
