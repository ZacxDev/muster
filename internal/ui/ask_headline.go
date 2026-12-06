package ui

import "html"

// AN ASK'S SENDER LINE, HEADLINE AND "READ MORE" (internal/api
// ask_headline.go; docs/attention.md "The sender line" and "The headline").
// The classes live here because the stylesheet scans internal/ui, not
// internal/api. Every class below is one the stylesheet already carries.

const (
	// AskSenderRowClass is the sender line's row: the kind's icon, then who
	// asks — WRAPPING, never truncated (the name is cut, once, at
	// maxSenderWhoRunes in internal/api).
	AskSenderRowClass = "flex min-w-0 items-start gap-1.5"
	// AskSenderClass is who asks ("Billing migration asks"): bold.
	AskSenderClass = "min-w-0 break-words text-sm font-semibold leading-snug text-fg"
	// AskSenderIconClass is the kind's icon beside it.
	AskSenderIconClass = "mt-0.5 h-4 w-4 shrink-0 text-fg2"
	// AskHeadlineClass is the headline on an Asks card: one line of what the
	// ask needs, above its options.
	AskHeadlineClass = "break-words text-[15px] font-medium leading-snug text-fg"
	// AskPageHeadlineClass is the headline at the top of the ask page.
	AskPageHeadlineClass = "break-words text-lg font-semibold leading-snug text-fg"
	// AskSummaryPillClass marks a headline that is muster's SUMMARY of the
	// question, not the asker's words (the suggested replies' AI pill's look).
	AskSummaryPillClass = "inline-flex rounded bg-accent/15 px-1.5 py-0.5 align-middle text-xs font-semibold text-fg"
	// AskReadMoreClass is "Read more": a quiet text button under the
	// headline. group/bar: its two labels follow its aria-expanded.
	AskReadMoreClass = "group/bar press inline-flex min-h-[44px] items-center gap-1 self-start rounded-lg px-1 text-sm font-semibold text-accent transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
	// AskFullQuestionClass is the full question behind "Read more".
	AskFullQuestionClass = "whitespace-pre-wrap break-words text-[15px] leading-snug text-fg"
)

// AskSummaryLabel is the word a summary headline is marked with, on a card
// and the ask page; AskSummaryPrefix the same in a notification's text.
const (
	AskSummaryLabel  = "Summary"
	AskSummaryPrefix = "Summary: "
)

// AskReadMoreLabel and AskShowLessLabel are "Read more"'s two labels.
const (
	AskReadMoreLabel = "Read more"
	AskShowLessLabel = "Show less"
)

// The sender kinds' accessible names (internal/api askSenderKind's keys).
var askSenderKindNames = map[string]string{
	"officer": "An officer",
	"agent":   "An agent",
	"session": "Your session",
	"muster":  "muster",
}

// The sender kinds' icons (24-unit strokes, as the app's other icons).
var askSenderIconPaths = map[string]string{
	// A badge: an officer.
	"officer": `<path d="M12 3 4 6v6c0 4.4 3.4 8.3 8 9 4.6-.7 8-4.6 8-9V6l-8-3z"/>`,
	// A robot's head: an agent.
	"agent": `<rect x="5" y="8" width="14" height="11" rx="2"/><path d="M12 4v4M9 13h.01M15 13h.01"/>`,
	// A terminal: one of your sessions.
	"session": `<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3M13 15h4"/>`,
	// A bell: muster itself.
	"muster": `<path d="M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9M10 21h4"/>`,
}

// AskSenderIcon is kind's icon, named for a screen reader; "" for an unknown
// kind.
func AskSenderIcon(kind string) string {
	p, ok := askSenderIconPaths[kind]
	if !ok {
		return ""
	}
	return `<svg class="` + AskSenderIconClass + `" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" role="img" aria-label="` +
		askSenderKindNames[kind] + `" focusable="false" data-ask-sender-kind="` + kind + `">` + p + `</svg>`
}

// AskSenderLineHTML is an ask card's head lines: the kind's icon and sender
// (plain text, escaped here) on the first, wrapping; sub (already HTML: the
// age, where, offline) muted under it, "" for none.
func AskSenderLineHTML(kind, sender, sub string) string {
	out := `<span class="` + AskSenderRowClass + `">` + AskSenderIcon(kind) + `<span class="` + AskSenderClass +
		`" data-ask-sender data-attention-title>` + html.EscapeString(sender) + `</span></span>`
	if sub != "" {
		out += `<span class="` + AsksSubClass + `">` + sub + `</span>`
	}
	return out
}

// The headline's origins (AskHeadlineHTML's from; data-ask-headline).
const (
	// AskHeadlineFromAsker: the asker's own `headline`.
	AskHeadlineFromAsker = "asker"
	// AskHeadlineFromSummary: muster's model-made summary: marked as one.
	AskHeadlineFromSummary = "summary"
	// AskHeadlineFromQuestion: the question itself, or its first sentence.
	AskHeadlineFromQuestion = "question"
)

// AskHeadlineHTML is an ask's headline (plain text, escaped here), with cls
// its place's size (AskHeadlineClass, AskPageHeadlineClass) and from where it
// came (AskHeadlineFrom*): a summary is marked as muster's, never shown as
// the asker's words.
//
// whole: the headline is the whole question as filed (from is
// AskHeadlineFromQuestion and nothing is behind Read more).
func AskHeadlineHTML(text, from, cls string, whole bool) string {
	mark, gap := "", ""
	if from == AskHeadlineFromSummary {
		mark = `<span class="` + AskSummaryPillClass + `" data-ask-summary-pill>` + AskSummaryLabel + `</span>`
		gap = ` class="ml-1.5"`
	}
	// A headline that IS the question, character for character, is also
	// the card's question (data-attention-text): nothing is behind Read more.
	q := ""
	if from == AskHeadlineFromQuestion && whole {
		q = ` data-attention-text`
	}
	return `<p class="` + cls + `" data-ask-headline="` + html.EscapeString(from) + `"` + q + `>` + mark + `<span` + gap + ` data-ask-headline-text>` + html.EscapeString(text) + `</span></p>`
}

// AskReadMoreHTML is "Read more", a toggle of the region controls (an Asks
// card's more region: the feed's script expands the card on it, as on its
// chevron — data-asks-toggle). Its label turns to "Show less" while expanded.
func AskReadMoreHTML(controls string) string {
	return `<button type="button" class="` + AskReadMoreClass + `" aria-expanded="false" aria-controls="` + html.EscapeString(controls) +
		`" data-asks-toggle data-ask-read-more><span class="group-aria-expanded/bar:hidden">` + AskReadMoreLabel +
		`</span><span class="hidden group-aria-expanded/bar:block">` + AskShowLessLabel + `</span></button>`
}

// AskPageReadMoreHTML is the ask page's "Read more": a disclosure, closed,
// whose summary opens the full question (inner, already HTML) in place on a
// tap.
func AskPageReadMoreHTML(inner string) string {
	return `<details class="` + AsksDetailsClass + `" data-ask-read-more><summary class="` + AskPageReadMoreSummaryClass + `">` + AskReadMoreLabel +
		`</summary><div class="pt-1">` + inner + `</div></details>`
}

// AskPageReadMoreSummaryClass is the ask page's "Read more" summary: the
// card's quiet text-button look.
const AskPageReadMoreSummaryClass = "press inline-flex min-h-[44px] cursor-pointer list-none items-center gap-1 rounded-lg px-1 text-sm font-semibold text-accent transition hover:bg-s2 [&::-webkit-details-marker]:hidden"
