package api

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/redact"
	"github.com/ZacxDev/muster/internal/textplain"
)

// WHAT AN ASK'S CARD SHOWS, AND WHAT THE PHONE GETS OF IT (phone_summary.go).
//
// 🔴 AN ANSWER IS OFFERED ON THE PHONE ONLY WHEN EVERYTHING THE CARD SHOWS ABOUT
// THE ASK IS IN WHAT THE PHONE GETS: who asks, the question (`line`), why
// (`context`) and the options. "Proceed?" with Yes and No is a different
// question under "I will drop the customers table next."
//
// phoneCardParts is the ONE list, keyed by the field of the item the card
// reads. TestThePhoneKnowsEveryPartOfAnAsksCard derives the card's fields from
// its source and fails when the two differ, so a card that gains a part is a
// decision here first.

// phoneCardPart is one part: why it needs nothing (sent, or it tells nothing
// about this ask), or when it withholds the options.
type phoneCardPart struct {
	why       string
	withholds func(attentionItem) bool
}

const (
	phonePartFrame   = "where the card links, or how it is drawn: nothing the ask says"
	phonePartNotAsk  = "never on an answerable ask: another kind of item's"
	phonePartControl = "a control of the page's, or how it is drawn"
)

var phoneCardParts map[string]phoneCardPart

func init() {
	phoneCardParts = map[string]phoneCardPart{
		// What the phone gets.
		"Text": {why: "sent as line, whole or the options are withheld", withholds: func(it attentionItem) bool {
			return !phoneSaysAll(it.Text, phoneLine(it.Text))
		}},
		"Why": {why: "sent as context, whole or the options are withheld", withholds: func(it attentionItem) bool {
			_, whole := phoneContextOf(it.Why)
			return !whole
		}},
		"Options": {why: "sent whole, all of them or none", withholds: func(it attentionItem) bool { return !phoneOptionsFit(it.Options) }},
		"Name":    {why: "sent as who"},
		"Source":  {why: "sent as who, without its address"},
		"Since":   {why: "sent"},

		// What it does not get.
		"multi":        {why: "several to pick", withholds: func(it attentionItem) bool { return it.multi }},
		"Attachments":  {why: "a file is on the card", withholds: func(it attentionItem) bool { return len(it.Attachments) > 0 }},
		"refCards":     {why: "what the ask names, as it is now", withholds: func(it attentionItem) bool { return len(it.refs) > 0 || len(it.refCards) > 0 }},
		"Context":      {why: "the officer's account and Details", withholds: func(it attentionItem) bool { return it.Context != nil }},
		"ask.Contract": {why: "a recommendation, and what no answer does", withholds: func(it attentionItem) bool { return it.ask == nil || it.ask.Contract != nil }},
		"ask.Proposes": {why: "the text an approval sends", withholds: func(it attentionItem) bool { return it.ask == nil || it.ask.Proposes != nil }},
		"proposal":     {why: "an owner card's body", withholds: func(it attentionItem) bool { return it.ownerCard || it.proposal != nil }},
		"stepUp":       {why: "a confirmation's own card", withholds: func(it attentionItem) bool { return it.stepUp != nil }},
		"taskID":       {why: "the task it is about", withholds: func(it attentionItem) bool { return it.taskID > 0 }},
		"Detail":       {why: "a second line", withholds: func(it attentionItem) bool { return it.Detail != "" }},
		"Focus":        {why: "a title drawn where there is no why", withholds: func(it attentionItem) bool { return it.Focus != "" }},
		"headline": {why: "the asker's own headline, unless it only repeats the question", withholds: func(it attentionItem) bool {
			h := attention.CleanHeadline(it.headline)
			return h != "" && !phoneSaysAll(h, phoneLine(it.Text))
		}},

		// Tells nothing more about an ask the phone may answer.
		"headlineSummary": {why: "muster's summary of the question, which is sent whole"},
		"suggestions":     {why: "replies muster suggests: offers of an answer, not part of the question"},
		"stepUpWhy":       {why: "a confirmation the browser asks for; the phone's answer is signed"},
		"ask.ExpiresAt":   {why: "drawn with a contract's no-answer line, which withholds"},
		"defaultOff":      {why: "drawn with a contract's no-answer line, which withholds"},
		"followsAsk":      {why: "set only with an officer's Context, which withholds"},
		"pageOpen":        {why: "an owner card's (proposal), which withholds"},
		"aboutSession":    {why: "an owner card's (proposal), which withholds"},
		"ownerCard":       {why: "an owner card's (proposal), which withholds"},
		"sender":          {why: "who asks, another way: sent as who, without its address"},
		"senderFull":      {why: "who asks, another way: sent as who, without its address"},
		"human":           {why: "who asks, another way: sent as who, without its address"},
		"windowName":      {why: "who asks, another way: sent as who, without its address"},
		"at":              {why: "who asks, another way: sent as who, without its address"},
		"target":          {why: "who asks, another way: sent as who, without its address"},
		"Age":             {why: "how old the Focus title is, which withholds"},
		"focusAt":         {why: "how old the Focus title is, which withholds"},
		"Key":             {why: phonePartFrame},
		"AskID":           {why: phonePartFrame},
		"Link":            {why: phonePartFrame},
		"page":            {why: phonePartFrame},
		"sessionLink":     {why: phonePartFrame},
		"originSession":   {why: phonePartFrame},
		"originExact":     {why: phonePartFrame},
		"Offline":         {why: phonePartFrame},
		"subject":         {why: phonePartFrame},
		"Kind":            {why: phonePartControl},
		"dictate":         {why: phonePartControl},
		"noActions":       {why: phonePartControl},
		"optionsOnly":     {why: phonePartControl},
		"pushText":        {why: phonePartControl},
		"pushTitle":       {why: phonePartControl},
		"pushURL":         {why: phonePartControl},
		"phoneDraft":      {why: phonePartControl},
		"doneKept":        {why: phonePartControl},
		"reply":           {why: phonePartControl},
		"OfficerID":       {why: "an ask muster raised for itself or an officer: never answerable here (askAnswersByTap)"},
		"officerAsk":      {why: "an ask muster raised for itself or an officer: never answerable here (askAnswersByTap)"},
		"officerPage":     {why: "an ask muster raised for itself or an officer: never answerable here (askAnswersByTap)"},
		"fromLander":      {why: phonePartNotAsk},
		"report":          {why: phonePartNotAsk},
		"systemAsk":       {why: "an ask muster raised for itself or an officer: never answerable here (askAnswersByTap)"},
		"watchOnly":       {why: "a team's ask: never answerable here (askAnswersByTap)"},
		"chiefSlotsCard":  {why: phonePartNotAsk},
		"choices":         {why: phonePartNotAsk},
		"folded":          {why: phonePartNotAsk},
		"heldLast":        {why: phonePartNotAsk},
		"hostJob":         {why: phonePartNotAsk},
		"openCode":        {why: phonePartNotAsk},
		"slots":           {why: phonePartNotAsk},
		"stepUpDraft":     {why: phonePartNotAsk},
		"stepUpWeb":       {why: phonePartNotAsk},
		"tool":            {why: phonePartNotAsk},
		"upstreamText":    {why: phonePartNotAsk},
	}
}

// phoneSaysAll reports whether plain, a plain-text line made from raw, still
// says all of raw: only code and bold marks were dropped, nothing was cut,
// redacted or taken away (a link's address, a second line), and nothing in it
// is invisible — the web card flags a hidden character, a notification cannot.
func phoneSaysAll(raw, plain string) bool {
	marks := strings.NewReplacer("`", "", "**", "")
	return marks.Replace(strings.TrimSpace(raw)) == marks.Replace(plain) &&
		!strings.ContainsFunc(plain, func(r rune) bool { return unicode.Is(unicode.Cf, r) })
}

// phoneOptionsFit reports whether the phone can draw every option whole. All of
// them or none: a list that hides one is not the question.
func phoneOptionsFit(options []string) bool {
	if len(options) == 0 || len(options) > phoneAnswerOptions {
		return false
	}
	seen := map[string]bool{}
	for _, o := range options {
		if o == "" || seen[o] || utf8.RuneCountInString(o) > phoneAnswerOptRunes || pushLine(o) != o || !phoneSaysAll(o, o) {
			return false
		}
		seen[o] = true
	}
	return true
}

const (
	// phoneContextRunes is the longest context; phoneContextCut ends one that
	// was cut, within it.
	phoneContextRunes = 280
	phoneContextCut   = "… (cut: open it for the rest)"
)

// phoneContextOf is an ask's why as the phone gets it, one plain paragraph, and
// whether it is all the card shows: the asker's own reason, or what muster says
// the session is working on.
//
// 🔴 THE SESSION'S LAST WORDS ARE NEVER SENT: they are a chat's, which a device
// credential does not read (docs/decisions.md). The card shows them, so an ask
// that has them is not whole, and none of its why is sent: half of it would
// read as all of it.
func phoneContextOf(w *attention.AskWhy) (text string, whole bool) {
	raw := ""
	switch {
	case w == nil:
		return "", true
	case w.Text != "":
		raw = w.Text
	case w.Last != "":
		return "", false
	case w.Focus != "":
		raw = "Working on: " + w.Focus
	default:
		return "", true
	}
	text = mirror.OneLine(redact.Secrets(textplain.Title(redact.Secrets(raw))), 1<<20)
	if utf8.RuneCountInString(text) > phoneContextRunes {
		room := phoneContextRunes - utf8.RuneCountInString(phoneContextCut)
		return strings.TrimSuffix(push.CutClusters(text, room+1), "…") + phoneContextCut, false
	}
	return text, phoneSaysAll(raw, text)
}

// phoneAnswerOf is what the phone may answer ask item it with; nil when it must
// be opened. An ask a notification's own buttons may answer (askAnswersByTap:
// the reader's own open question, one option to pick), of whose card no part
// withholds the options (phoneCardParts).
func phoneAnswerOf(it attentionItem, viewer int64) *phoneAnswer {
	a := it.ask
	if a == nil || !askAnswersByTap(*a, viewer) || a.PhoneDecision != nil {
		return nil
	}
	for _, p := range phoneCardParts {
		if p.withholds != nil && p.withholds(it) {
			return nil
		}
	}
	return &phoneAnswer{Ask: a.ID, Options: slices.Clone(a.Options)}
}
