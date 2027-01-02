package officers

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A BUILTIN OFFICER'S ESCALATION ASKS ONE QUESTION (docs/officers-builtin.md
// "Escalating: one question, a why, options and refs")
//
// An escalation becomes an ask on its owner's Attention view and phone. Its
// card is headed by ONE plain-language question the officer wrote for the
// owner, with one line of why, optionally 2-4 answer labels (buttons) and the
// drafts, items, posts and content entries it mentions (refs: drawn as live
// cards, internal/askref). The officer's summary stays the item's record, and
// the card shows it folded ("More from <officer>").
//
// 🔴 REFUSED, NEVER GUESSED: officer_complete with outcome escalated and no
// question or no why is refused with EscalationNeedsQuestion — one fixed
// message naming exactly what to send — so the instance retries with them.
// muster never derives a question from the summary for a NEW escalation.
// ---------------------------------------------------------------------------

// The bounds of an escalation's ask.
const (
	// MaxEscalationQuestionRunes bounds the question: the card's headline and
	// the phone's notification text.
	MaxEscalationQuestionRunes = 200
	// MaxEscalationWhyRunes bounds the one line of why.
	MaxEscalationWhyRunes = 200
	// MinEscalationOptions and MaxEscalationOptions bound the answer labels
	// (none is allowed: the owner answers in their own words).
	MinEscalationOptions = 2
	MaxEscalationOptions = 4
	// MaxEscalationOptionRunes bounds one answer label (a button).
	MaxEscalationOptionRunes = 60
)

// EscalationAsk is what an escalated item's ask is headed by: the officer's
// question, its why, its answer labels and its references. Stored on the
// item (officer_items.escalation, migration 0206) until its notices are
// raised.
type EscalationAsk struct {
	Question string       `json:"question"`
	Why      string       `json:"why"`
	Options  []string     `json:"options,omitempty"`
	Refs     []askref.Ref `json:"refs,omitempty"`
	// Multi: the options are checkboxes (an expired multi-select ask's
	// escalation keeps it).
	Multi bool `json:"multi,omitempty"`
	// DropOn are the options whose answer FINISHES the item (done,
	// no_action) instead of sending it back to the officer: muster's own
	// escalations only (OverrunEscalation's "Drop it"), never an officer's
	// (CheckEscalationAsk never sets it). Matched to the answer exactly — an
	// option's button sends its label — never by reading free text.
	DropOn []string `json:"drop_on,omitempty"`
	// Contract is the escalation's ask contract when it met it (ask_contract.go):
	// Question is then its decision line, Why its why_now and Options its
	// labels. nil for an escalation from before the contract, one that broke
	// it in warn mode, and muster's own.
	Contract *AskContract `json:"contract,omitempty"`
}

// FallbackEscalationQuestion is the question of an escalation that carries
// none of its own (an item escalated before migration 0206): its ask asks it,
// and the answer reaches the officer under it.
const FallbackEscalationQuestion = "Your officer handed this item to you. What should it do next?"

// QuestionOrFallback is e's question, or FallbackEscalationQuestion for an
// escalation without one (nil included).
func (e *EscalationAsk) QuestionOrFallback() string {
	if e != nil {
		if q := strings.TrimSpace(e.Question); q != "" {
			return q
		}
	}
	return FallbackEscalationQuestion
}

// Drops reports whether answer is one of e's DropOn options: exactly, after
// trimming white space.
func (e *EscalationAsk) Drops(answer string) bool {
	if e == nil {
		return false
	}
	a := strings.TrimSpace(answer)
	for _, d := range e.DropOn {
		if a != "" && a == strings.TrimSpace(d) {
			return true
		}
	}
	return false
}

// EscalationNeedsQuestion is THE refusal of an escalating officer_complete
// without its question or its why: what to send, worded for the instance,
// which retries with them.
const EscalationNeedsQuestion = "outcome escalated needs question and why. " +
	"question: ONE plain-language question your owner answers, at most 200 characters — it is the card's headline and the phone notification, so write it for a person who has not read the item (no ids, no item kinds). " +
	"why: one line, at most 200 characters, on why you cannot decide it yourself. " +
	"Optional: options (2-4 short answer labels, when the answer is a choice) and refs (every draft, item, post or content entry you mention: " +
	`[{"kind":"draft","id":576},{"kind":"item","id":740},{"kind":"post","url":"https://…"},{"kind":"content_entry","id":12}]). ` +
	"Check a referenced draft's current state first: do not escalate about one that is already sent. Call " + ToolComplete + " again with them."

// EscalationAskInstruction ends a builtin officer's kickoff's step 3: how an
// escalation asks its owner. 🔴 SHORT: the kickoff is a host spawn's first
// message, bounded (mirror.MaxSpawnPrompt), so it names the ask contract's
// fields and leaves the rules to the tools' descriptions
// (AskContractInstruction), which are not part of it.
const EscalationAskInstruction = "An escalation reaches your owner as ONE question on their phone: escalate with " + ToolComplete +
	"{item_id, outcome: \"escalated\", summary, kind, decision, why_now, if_no_answer, options?, recommend?, recommend_why?, used_for?, on_expiry?, detail?, refs?} — " +
	"the ask contract its description spells out. refs: every draft, item, post or content entry you mention " +
	"({kind: draft|item|content_entry, id} or {kind: post, url}). Before escalating about a draft, check its current state: never escalate about one already sent. " +
	"Your summary stays the record."

// AskContractInstruction is THE description of the ask contract every
// builtin officer's question is held to (CheckAskContract): the kickoff, the
// tool descriptions and the attention paragraph all carry it.
const AskContractInstruction = "Every question to your owner (" + ToolAskPerson + ", an escalation, attention_ask) must let them decide from the card alone: " +
	"kind (\"decision\", \"opinion\" or \"info\"); decision (ONE plain line, at most 80 characters: what is decided or asked); " +
	"why_now (one line: why it needs them now). " +
	"A decision has 2-4 options, each {label, effect} (effect: what happens if they pick it), recommend (exactly one option's label) with recommend_why, " +
	"and on_expiry: the label of the option TAKEN if nobody answers (it is shown on the card, and applied once your officer's defaults apply); if_no_answer may add why. " +
	"A decision goes through " + ToolAskPerson + " or an escalation, never attention_ask. " +
	"When a default IS applied, the item comes back with that ask answered by its on_expiry option and marked defaulted: true (asks[].defaulted): that is NOT your owner's choice — nobody answered — so whenever you report on it, say the default was applied because they did not answer. " +
	"An opinion says used_for (what you will use their answer for) and if_no_answer, and has no recommendation; it is never asked again if it goes unanswered. " +
	"An info ask says if_no_answer and may take a free answer. Optional: detail (the longer explanation, shown on tap). " +
	"No ids, item keys, # numbers or markup in those lines: name things in words and put ids in refs. " +
	"An ask that breaks this is refused with every problem listed and a filled example (while your officer is being moved onto the contract it is filed and the problems are shown to you: fix them next time)."

// EscalationFieldsOnlyEscalated is the refusal of question, why, options or
// refs on any outcome but escalated.
const EscalationFieldsOnlyEscalated = "question, why, options and refs are for outcome escalated only: complete without them, or escalate"

// CheckEscalationAsk is an escalating complete's question, why, options and
// refs (raw as sent) as the item stores them, or why they are refused (one
// sentence for the instance). The missing-field refusal is always exactly
// EscalationNeedsQuestion.
func CheckEscalationAsk(question, why string, options []string, refs json.RawMessage) (*EscalationAsk, string) {
	q, w := oneLineText(question), oneLineText(why)
	if q == "" || w == "" {
		return nil, EscalationNeedsQuestion
	}
	if n := utf8.RuneCountInString(q); n > MaxEscalationQuestionRunes {
		return nil, fmt.Sprintf("question is %d characters; it must be at most %d: ask the one thing your owner decides, plainly (the detail stays in the summary)", n, MaxEscalationQuestionRunes)
	}
	if n := utf8.RuneCountInString(w); n > MaxEscalationWhyRunes {
		return nil, fmt.Sprintf("why is %d characters; it must be one line of at most %d (the detail stays in the summary)", n, MaxEscalationWhyRunes)
	}
	var opts []string
	seen := map[string]bool{}
	for _, o := range options {
		o = oneLineText(o)
		if o == "" {
			continue
		}
		if utf8.RuneCountInString(o) > MaxEscalationOptionRunes {
			return nil, fmt.Sprintf("option %q is longer than %d characters: an option is a short answer label", o, MaxEscalationOptionRunes)
		}
		if seen[strings.ToLower(o)] {
			return nil, fmt.Sprintf("option %q is listed twice", o)
		}
		seen[strings.ToLower(o)] = true
		opts = append(opts, o)
	}
	if len(opts) > 0 && (len(opts) < MinEscalationOptions || len(opts) > MaxEscalationOptions) {
		return nil, fmt.Sprintf("options holds %d to %d short answer labels (or none, for a free answer); it has %d", MinEscalationOptions, MaxEscalationOptions, len(opts))
	}
	rs, bad := askref.Parse(refs)
	if bad != "" {
		return nil, bad
	}
	return &EscalationAsk{Question: q, Why: w, Options: opts, Refs: rs}, ""
}

// oneLineText is s on one line: runs of white space (line breaks included)
// folded to one space, trimmed.
func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }

// ItemKindWords is an item's kind as a person reads it: "A reply to one of
// your posts"; "A piece of work" for a kind with no words of its own. THE one
// table (internal/api itemKindWords reads it).
func ItemKindWords(kind string) string {
	switch kind {
	case "manual.run":
		return "A run you asked for"
	case "scheduled.pass":
		return "Its scheduled pass"
	case "draft.refused":
		return "A refused draft"
	case "plugin.reply":
		return "A reply to one of your posts"
	case "plugin.engagement":
		return "Someone engaged with your posts"
	case "plugin.note", "plugin.snapshot", "plugin.plan":
		return "A note from its plugin"
	case "session.stalled":
		return "A stopped session"
	case TaskDoneKind:
		return "A task it asked for is finished"
	case HandoffNotStartedKind:
		return "A task it handed off did not start"
	case InstructionsDeclinedKind:
		return "A change to its instructions was not applied"
	}
	return unknownItemKindWords
}

// unknownItemKindWords is ItemKindWords' words for a kind with none of its
// own (KnownItemKindWords tells them apart).
const unknownItemKindWords = "A piece of work"

// The answers of the wall-time cap's escalation (OverrunEscalation), each
// with its one effect: OverrunTryAgain sends the item back to the officer
// (the answer path's default: SettleEscalation re-opens it), OverrunDropIt
// finishes it with nothing done (EscalationAsk.DropOn).
const (
	OverrunTryAgain = "Try again"
	OverrunDropIt   = "Drop it"
)

// OverrunEscalation is the question a builtin officer's item stopped at the
// wall-time cap asks its owner (Completion.Escalation): what should happen to
// the work, with answers muster can honour — try again (the item goes back to
// the officer) or drop it (the item is finished, nothing done). The instance
// and the cap's numbers are in the summary.
func OverrunEscalation(o Officer, it Item) *EscalationAsk {
	what := strings.ToLower(ItemKindWords(it.Kind)[:1]) + ItemKindWords(it.Kind)[1:]
	q := ui.OfficerSourceName(o.ID) + " ran out of time on " + what + ". What should happen?"
	if utf8.RuneCountInString(q) > MaxEscalationQuestionRunes {
		q = "Your officer ran out of time on " + what + ". What should happen?"
	}
	return &EscalationAsk{
		Question: q,
		Why:      fmt.Sprintf("muster stopped it after %d minutes, before it finished. Try again sends the work back to it; Drop it closes it with nothing done.", int(o.ItemCap()/time.Minute)),
		Options:  []string{OverrunTryAgain, OverrunDropIt},
		DropOn:   []string{OverrunDropIt},
	}
}
