package api

import (
	"context"
	"html"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/redact"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN ASK'S SENDER LINE AND HEADLINE (docs/attention.md "The sender line" and
// "The headline"; migration 0220).
//
// THE SENDER LINE is who asks, as the ask's notification titles it: one
// function (askSenderTitle) over the push's own title rule (pushTitleFor, the
// one goNotify sends), so the Asks card, the ask page's heading and the push
// title cannot say three different things. It names the asker as the push
// always has (itemWho, notifyName's "Show tmux sessions", the owner's
// "Start notification titles with the tmux name"), and a name past
// maxSenderWhoRunes is cut there, once, for all three.
//
// THE HEADLINE is ONE line that says what the ask needs (askHeadline), drawn
// above the options; the full question is behind the card's own expand (the
// ask page's "Read more" disclosure). In order:
//
//  1. the asker's own `headline` (attention_ask, officer_ask_person);
//  2. muster's one-line SUMMARY of the question (suggest.Headliner, made in
//     the background after the ask is filed: startAskSuggestions) — marked
//     as a summary wherever it is drawn, and escaped like every other text;
//  3. until then (or with summaries off) the question itself when it fits
//     one line, else its first sentence.
//
// 🔴 AN OFFICER ITEM'S SUBJECT IS NOT A HEADLINE SOURCE, though it is
// deterministic: ItemContext.Subject holds the item's SUBJECT KEY
// ("plugin:8:reply-…", officerItemContext), an internal key the top layer
// must not spell. A step-up card keeps its own card, led by its title.
//
// A question that is ALREADY one short line is its own headline: no summary
// is asked for, and there is no more to show.
// ---------------------------------------------------------------------------

// maxSenderWhoRunes cuts an over-long asker's name in an ask's PUSH title
// only (capSenderWho): a lock screen shows one line of it. On the Asks card
// and the ask page the name is never cut — it wraps (operator decision).
const maxSenderWhoRunes = 60

// capSenderWho is w as ask it's title names its asker: whole on a screen
// (it.senderFull, askSenderTitle), else cut past maxSenderWhoRunes with "…".
func capSenderWho(it attentionItem, w string) string {
	if it.senderFull || utf8.RuneCountInString(w) <= maxSenderWhoRunes {
		return w
	}
	return string([]rune(w)[:maxSenderWhoRunes-1]) + "…"
}

// pushTitleFor is THE title a notification n is shown under: its codename-first
// title when codenameFirst (the owner's "Start notification titles with the
// tmux name", read by the caller) and n declares one, else its Title; prefix
// (a team's name, team_notify.go) in front; then the title rule, once, keeping
// the declared verbatim part. goNotify sends exactly this, and askSenderTitle
// draws exactly this.
//
// 🔴 THE ONE PLACE A PUSH TITLE IS PLAINED (textplain's TestTheTitleSinkLedger
// holds goNotify to calling this, and this to applying the rule once).
func pushTitleFor(n RouterNotification, codenameFirst bool, prefix string) string {
	if codenameFirst && n.CodenameTitle != "" {
		n.Title, n.TitleKeep = n.CodenameTitle, n.CodenameKeep
	}
	if n.Title != "" {
		n.Title = prefix + n.Title
	}
	return textplain.TitleKeeping(n.Title, n.TitleKeep)
}

// askSenderTitle is ask it's sender line: its notification's title as
// goNotify sends it to this reader (pushTitleFor over attentionNotification,
// with prefix the team's "<team> · " when the ask is a team's:
// askSenderPrefix) — "Billing migration asks", "platform · Product officer
// (Acme) asks", "mango:1@atlas · Billing migration asks" for an owner who put
// the codename first. The asker's NAME IS NEVER CUT here (senderFull): the
// card wraps it; only the push title caps it (capSenderWho).
//
// 🔴 ONE SUBSTITUTION, FOR THE TOP LAYER'S RULE (no tmux address on a
// screen: TestNoTopLayerOfTheAsksSurfacesSpellsATmuxAddress). A window with
// no human name is titled on the lock screen by its address ("tmux build:7 @
// ws asks", mirror.Where: a target the owner can type). The card and the ask
// page call it by the window's own words instead (attentionTitle: "build
// asks"), the address being the card's ⓘ. Every other sender — a named
// session, an agent, an officer, muster, and every codename-first title the
// owner chose — is the push's title.
func askSenderTitle(it attentionItem, codenameFirst bool, prefix string) string {
	it.senderFull = true
	n := attentionNotification(it, false)
	if (!codenameFirst || n.CodenameTitle == "") && askSenderByWindowWords(it) {
		name, _, _ := attentionTitle(it)
		return prefix + name + askPushTitleSuffix
	}
	return pushTitleFor(n, codenameFirst, prefix)
}

// askSenderByWindowWords reports whether ask it's sender line names its
// window by words rather than the push's address: an ask (its push title is
// the asker's) from a window with no human name.
func askSenderByWindowWords(it attentionItem) bool {
	return it.Kind == attentionKindAsk && it.Name == "" && it.target != "" && it.stepUp == nil && it.pushTitle == ""
}

// The asker's kind, as the sender line's icon says it.
const (
	senderKindOfficer = "officer"
	senderKindAgent   = "agent"
	senderKindSession = "session"
	senderKindMuster  = "muster"
)

// askSenderKind is who asks, by kind: a builtin officer, a dispatched agent,
// one of the owner's own (mirrored) sessions, or muster itself.
func askSenderKind(it attentionItem) string {
	switch {
	case it.OfficerID != "" || it.officerAsk:
		return senderKindOfficer
	case it.subject.Kind == focus.KindAgent:
		return senderKindAgent
	case it.subject.Kind == focus.KindMirror:
		return senderKindSession
	}
	return senderKindMuster
}

// askSenderHeadHTML is an ask card's head lines: the sender line, bold and
// wrapping, with its kind's icon (ui.AskSenderIcon), and under it, quieter,
// how long it has waited, where it runs ("on atlas") and whether its host is
// offline. sender is askSenderTitle's.
func askSenderHeadHTML(it attentionItem, sender string, now time.Time) string {
	esc := html.EscapeString
	var sub []string
	if !it.Since.IsZero() {
		sub = append(sub, `<time datetime="`+it.Since.UTC().Format(time.RFC3339)+`">`+esc(attentionAge(now.Sub(it.Since)))+`</time>`)
	}
	if host := attentionPlaceHost(it); host != "" {
		sub = append(sub, `<span class="`+ui.AsksTargetClass+`" data-attention-source>`+esc(mirror.PlaceWords(host))+`</span>`)
	}
	if it.Offline {
		sub = append(sub, `<span data-attention-offline>host offline</span>`)
	}
	return ui.AskSenderLineHTML(askSenderKind(it), sender, strings.Join(sub, ` · `))
}

// withAskSenders sets each ask's sender line (attentionItem.sender) as ctx's
// principal's push would title it: their codename-first choice read ONCE, and
// only when an ask declares a codename title.
func (s *Server) withAskSenders(ctx context.Context, items []attentionItem) {
	first, read := false, false
	for i := range items {
		if !askHeadlined(items[i]) || read {
			continue
		}
		if n := attentionNotification(items[i], false); n.CodenameTitle != "" {
			first, read = s.notifyCodenameFirstOn(ctx, requestOwner(ctx)), true
		}
	}
	prefixes := map[int64]string{}
	for i := range items {
		if !askHeadlined(items[i]) {
			continue
		}
		o := items[i].owner
		p, ok := prefixes[o]
		if !ok {
			p = s.askSenderPrefix(ctx, o)
			prefixes[o] = p
		}
		items[i].sender = askSenderTitle(items[i], first, p)
	}
}

// headlineKind is where an ask's headline came from.
type headlineKind int

const (
	// headlineNone: nothing to show (no question).
	headlineNone headlineKind = iota
	// headlineAsker: the asker's own `headline`.
	headlineAsker
	// headlineSummary: muster's model-made summary: marked as one.
	headlineSummary
	// headlineFirst: the question's first sentence (the fallback).
	headlineFirst
)

// askHeadline is ask it's headline and where it came from (see the file's
// header for the order). The text is plain (one line, at most
// attention.MaxHeadlineRunes); every caller escapes it.
func askHeadline(it attentionItem) (string, headlineKind) {
	if h := attention.CleanHeadline(it.headline); h != "" {
		return h, headlineAsker
	}
	if h := attention.CleanHeadline(it.headlineSummary); h != "" {
		return h, headlineSummary
	}
	if h := firstSentence(it.Text); h != "" {
		return h, headlineFirst
	}
	return "", headlineNone
}

// askQuestionIsHeadline reports whether a question is already its own
// headline: as one plain line (oneLinePlain) it is at most
// attention.MaxHeadlineRunes. Such an ask needs no summary.
func askQuestionIsHeadline(q string) bool {
	return utf8.RuneCountInString(oneLinePlain(q)) <= attention.MaxHeadlineRunes
}

// askHasMore reports whether ask it's card and page have a full question to
// show (the card's expand, the page's "Read more"): the question as filed is not, character for
// character, its headline. A question with any markup, a link, a path, a
// hidden character or a line break is drawn whole there (askTextHTML: links,
// flags), even when its plain words fit the headline.
func askHasMore(it attentionItem) bool {
	q := strings.TrimSpace(it.Text)
	if q == "" {
		return false
	}
	h, _ := askHeadline(it)
	return q != h
}

// askPushHasMore reports whether ask it's notification carries its question
// after its headline: the question's plain words (oneLinePlain) are not the
// headline itself — a push is plain text, so markup alone adds nothing.
func askPushHasMore(it attentionItem) bool {
	q := oneLinePlain(it.Text)
	if q == "" {
		return false
	}
	h, _ := askHeadline(it)
	return q != h
}

// oneLinePlain is markdown text s as one plain line: the title rule (markup
// and fenced code dropped, line breaks and runs of space folded).
func oneLinePlain(s string) string {
	return strings.Join(strings.Fields(textplain.Title(s)), " ")
}

// firstSentence is question q's fallback headline, plain and on one line: the
// whole question when it fits attention.MaxHeadlineRunes, else its first
// sentence (ended by ".", "?" or "!" and a space), cut to the bound with "…".
func firstSentence(q string) string {
	// Every return is CleanHeadline's: a hidden or control character the
	// title rule keeps is replaced, never drawn as itself.
	p := oneLinePlain(q)
	if p == "" || utf8.RuneCountInString(p) <= attention.MaxHeadlineRunes {
		return attention.CleanHeadline(p)
	}
	rs := []rune(p)
	for i, r := range rs {
		if (r == '.' || r == '?' || r == '!') && i+1 < len(rs) && unicode.IsSpace(rs[i+1]) {
			// "e.g. " is not an end: a single letter before the dot is an
			// abbreviation's.
			if r == '.' && i >= 1 && unicode.IsLetter(rs[i-1]) && (i == 1 || !unicode.IsLetter(rs[i-2])) {
				continue
			}
			p = string(rs[:i+1])
			break
		}
	}
	return attention.CleanHeadline(p)
}

// askHeadlineHTML is an ask's headline as a card and the ask page draw it:
// the text (escaped: a summary is a model's), a summary marked as one
// (ui.AskHeadlineHTML), and cls the size of the place's text. "" for none.
func askHeadlineHTML(it attentionItem, cls string) string {
	h, kind := askHeadline(it)
	from := ui.AskHeadlineFromQuestion
	switch kind {
	case headlineNone:
		return ""
	case headlineAsker:
		from = ui.AskHeadlineFromAsker
	case headlineSummary:
		from = ui.AskHeadlineFromSummary
	}
	return ui.AskHeadlineHTML(h, from, cls, kind == headlineFirst && !askHasMore(it))
}

// askPushHeadline is ask it's headline as its notification's first line: the
// headline, one line, secrets redacted (pushLine), and "Summary: " before a
// summary, so the phone never shows a model's words as the asker's.
//
// 🔴 REDACTED BEFORE IT IS CUT: the headline is made from the question with
// its secrets already redacted (redact.Secrets), so a cut can never leave the
// half of a secret the scan would no longer recognise.
func askPushHeadline(it attentionItem) string {
	it.Text, it.headline, it.headlineSummary = redact.Secrets(it.Text), redact.Secrets(it.headline), redact.Secrets(it.headlineSummary)
	h, kind := askHeadline(it)
	h = pushLine(h)
	if h == "" {
		return ""
	}
	if kind == headlineSummary {
		return ui.AskSummaryPrefix + h
	}
	return h
}

// askNeedsSummary reports whether ask a should get a headline summary: an
// open question to its owner (never a notice, a question to the chief, a
// step-up card or a scheduled job's), with no headline of either kind, whose
// question is not already one short line.
func askNeedsSummary(a attention.Ask) bool {
	switch {
	case a.Kind == attention.KindNotice, a.ToChief, a.Owner <= 0, a.StepUp != nil, a.Status != attention.Open:
		return false
	case a.Headline != "", a.HeadlineSummary != "":
		return false
	}
	return !askQuestionIsHeadline(a.Question)
}

// askHeadlineTimeout bounds one ask's summary, end to end.
const askHeadlineTimeout = 30 * time.Second

// summarizeAsk makes and stores ask a's headline summary, under ctx (its
// owner's principal): the switches and the call are the Headliner's
// (MUSTER_ASK_HEADLINES, the owner's suggested-replies opt-in, their
// OpenRouter key, the caps). It returns the ask as stored and whether the
// store moved it (an open ask with no headline yet): only then is it
// re-pushed, by the caller.
func (s *Server) summarizeAsk(ctx context.Context, a attention.Ask) (attention.Ask, bool) {
	if s.ext.AskHeadlines == nil || s.ext.Attention == nil || !askNeedsSummary(a) {
		return a, false
	}
	text, _, err := s.ext.AskHeadlines.Summarize(ctx, a.Owner, a.Question, a.Options)
	if err != nil || text == "" {
		return a, false
	}
	// One more scan for a secret the model may have repeated: a summary that
	// would be redacted is not kept at all (suggest.FilterHeadline refused it
	// already; this is the push body's own rule, held here too).
	if redact.Secrets(text) != text {
		return a, false
	}
	stored, moved, err := s.ext.Attention.SetHeadlineSummary(ctx, a.ID, text)
	if err != nil {
		s.logger.Printf("attention: store the headline summary of ask %d: %v", a.ID, err)
		return a, false
	}
	return stored, moved
}
