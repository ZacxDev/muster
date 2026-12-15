package ui

import (
	"regexp"
	"slices"
	"strconv"
)

// ASK CARDS IN THE CHIEF'S REPLY: the session card's rule (session_card.go),
// for an Attention ask. When the chief names one of its owner's asks, the
// reply draws THE inline ask card (ask_card.go) — the card every chat draws an
// ask with: its question, who asked, how long ago, its state, and, when it may
// be answered here, its options and a box for an answer of the owner's own.
//
// 🔴 THE CHIEF WRITES A MARKER; THE SERVER RESOLVES IT. The markers are
//
//	[[ask:<id>]]           the ask's id, as attention_list's ask_id gives it
//	[[attention:ask-<id>]] the same ask by its Attention key (attention_list's key)
//
// parsed by THE ONE marker rule, chatCardMarkerRe, which session markers go
// through too: same escaping, same code-span rule, same id characters. The id
// is a KEY, never a title: everything the card says is what the server read
// for it (internal/api askCardOf), under the VIEWER's principal, from the
// viewer's OWN asks. So:
//
//   - a marker naming one of the viewer's asks draws its card, in any state
//     (open, answered, expired, cancelled);
//   - any other marker — another owner's ask, a team's, one put to the chief,
//     a deleted or made-up id, a malformed id, an Attention key that names
//     anything but an ask — draws the plain words askMentionUnknown, the SAME
//     words whatever the reason, so the text says nothing about whether the id
//     exists.
//
// What the card may answer in place is the server's rule (internal/api
// askAnswersInline, and ownerCardAnswersInline for the chief's own ask_owner
// card), the same for every chat; its controls post to the ask's own answer
// route, or — the chief's card in the chat it was asked in (AskCard.InChat) —
// send the answer as the owner's next message there.

// askMentionUnknown is what a marker no card answers for draws: one phrase
// for every reason (unknown, another owner's, gone, malformed).
const askMentionUnknown = "an ask"

// askMentionLookupCap bounds how many distinct ask ids one index asks about;
// a marker past it draws askMentionUnknown.
const askMentionLookupCap = 32

// chatCardMarkerRe is THE card marker, in ESCAPED inline text (no character of
// it is one mdEscape changes): [[<kind>:<id>]], kind session, ask or
// attention. Every kind is matched by this one pattern, so a marker's escaping
// and code-span rule cannot differ by kind.
var chatCardMarkerRe = regexp.MustCompile(`\[\[(session|ask|attention):([^\]\s\x00]{1,300})\]\]`)

var (
	// askMentionIDRe is an ask marker's id; askMentionKeyRe an Attention key
	// that names an ask.
	askMentionIDRe  = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
	askMentionKeyRe = regexp.MustCompile(`^ask-([1-9][0-9]{0,17})$`)
)

// askMentionAns is one id's answer, remembered.
type askMentionAns struct {
	card AskCard
	ok   bool
}

// AskMentionMarker is the marker the chief writes for ask id.
func AskMentionMarker(id int64) string { return "[[ask:" + strconv.FormatInt(id, 10) + "]]" }

// markerCard is what marker kind:id draws: its card, stashed in v, or the
// kind's plain words.
func (mc *mentionCtx) markerCard(kind, id string, v *mdVault) string {
	switch kind {
	case "ask", "attention":
		n := askMentionMarkerID(kind, id)
		if c, ok := mc.askCard(n); ok {
			return mc.stashAskCard(c, v)
		}
		return askMentionUnknown
	}
	if c, ok := mc.card(id); ok {
		return mc.stashCard(c, v)
	}
	return sessionCardUnknown
}

// askMentionMarkerID is the ask id an ask or attention marker's id names, 0
// for none (malformed, or an Attention key that is not an ask's).
func askMentionMarkerID(kind, id string) int64 {
	digits := ""
	switch kind {
	case "ask":
		if askMentionIDRe.MatchString(id) {
			digits = id
		}
	case "attention":
		if m := askMentionKeyRe.FindStringSubmatch(id); m != nil {
			digits = m[1]
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// askCard is ask id's card, when the index holds one.
func (mc *mentionCtx) askCard(id int64) (AskCard, bool) {
	if mc == nil || mc.mx == nil || id <= 0 {
		return AskCard{}, false
	}
	c, ok := mc.mx.askCard(id)
	return c, ok && c.ID == id
}

// askPinLessMarked is cards less every ask a marker in the conversation drew
// as its card (mx: the index the log's replies were drawn with, already
// drawn). An ask the chief's reply names in this chat is drawn there, so the
// pin above it does not draw it a second time (two cards, two forms with one
// id). It reads what the renderer DID — code-span rule, lookup cap, viewer's
// own — never a second parse of the text that could disagree with it.
func askPinLessMarked(cards []AskCard, mx *MentionIndex) []AskCard {
	if mx == nil || len(cards) == 0 {
		return cards
	}
	mx.mu.Lock()
	defer mx.mu.Unlock()
	var out []AskCard
	for _, c := range cards {
		if a, seen := mx.asks[c.ID]; seen && a.ok && a.card.ID == c.ID {
			continue
		}
		out = append(out, c)
	}
	return out
}

// askCard is ask id's card, asking the loader once per id.
func (mx *MentionIndex) askCard(id int64) (AskCard, bool) {
	if mx == nil || mx.loadAsk == nil {
		return AskCard{}, false
	}
	mx.mu.Lock()
	defer mx.mu.Unlock()
	if mx.asks == nil {
		mx.asks = map[int64]askMentionAns{}
	}
	if a, seen := mx.asks[id]; seen {
		return a.card, a.ok
	}
	if len(mx.asks) >= askMentionLookupCap {
		return AskCard{}, false
	}
	c, ok := mx.loadAsk(id)
	mx.asks[id] = askMentionAns{card: c, ok: ok}
	return c, ok
}

// stashAskCard stashes card c's inline markup in v and keeps its answer form
// (when it has one) for the end of the message, as a session card's sheet: a
// <form> may not sit inside the paragraph the card is in, so the card's
// controls name it with form=.
func (mc *mentionCtx) stashAskCard(c AskCard, v *mdVault) string {
	inline, form := AskCardHTML(c)
	// One form per ask in a message: a reply naming an ask twice draws two
	// cards whose controls both name the ask's one form (askCardFormID).
	if form != "" && !slices.Contains(mc.sheets, form) {
		mc.sheets = append(mc.sheets, form)
	}
	return v.stash(inline)
}
