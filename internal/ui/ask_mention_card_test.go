package ui

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// askCardNow is the fixture's clock: every ask was asked before it.
var askCardNow = time.Date(2031, 3, 4, 12, 0, 0, 0, time.UTC)

// askFixtureCards are the viewer's own asks as the server would read them
// (internal/api askMentionCard), one per state. Every field is distinct from
// every other, from the ids and from the unknown words, so an assertion on one
// cannot pass by finding another.
func askFixtureCards() map[int64]AskCard {
	return map[int64]AskCard{
		7: {ID: 7, Title: "Deploy the billing fix tonight?", Source: "fern on build-box", Asked: askCardNow.Add(-5 * time.Minute), Now: askCardNow,
			Status: AskCardOpen, Href: "/attention/open/ask-7", Options: []string{"Deploy now", "Wait for Monday"}, AnswerPath: "/attention/asks/7/answer"},
		8: {ID: 8, Title: "Which region for the replica?", Source: "release-bot", Asked: askCardNow.Add(-3 * time.Hour), Now: askCardNow,
			Status: AskCardAnswered, Href: "/attention/open/ask-8", Answer: "east", AnsweredBy: "You"},
		9: {ID: 9, Title: "Rotate the staging key?", Source: "ops-helper", Asked: askCardNow.Add(-50 * time.Hour), Now: askCardNow,
			Status: AskCardExpired, Href: "/attention/open/ask-9"},
		10: {ID: 10, Title: "Post to the launch channel?", Source: "muster", Asked: askCardNow.Add(-time.Minute), Now: askCardNow,
			Status: AskCardOpen, Href: "/attention/open/ask-10"},
	}
}

// askLoads counts the loader's calls per id.
type askLoads map[int64]int

// askFixture is an index whose ask cards answer from askFixtureCards, the
// loader's calls counted in loads (nil: not counted).
func askFixture(loads askLoads) *MentionIndex {
	cards := askFixtureCards()
	return NewMentionIndex(nil, nil).WithAskCards(func(id int64) (AskCard, bool) {
		if loads != nil {
			loads[id]++
		}
		c, ok := cards[id]
		return c, ok
	})
}

// askCardCount is how many ask cards html draws.
func askCardCount(html string) int { return strings.Count(html, `data-ask-card="`) }

// TestAnAskMarkerDrawsTheOwnersCard: [[ask:<id>]] naming one of the viewer's
// asks draws its card inline in the sentence — title, who asked, the age in
// words, the state in words, the link that opens it on the Attention view —
// and the marker's raw text is gone.
func TestAnAskMarkerDrawsTheOwnersCard(t *testing.T) {
	html := markdownHTMLWith("Please look at [[ask:8]] when you can.", askFixture(nil))
	if n := askCardCount(html); n != 1 {
		t.Fatalf("%d cards, want 1:\n%s", n, html)
	}
	for _, want := range []string{
		`data-ask-card="answered"`,
		`data-ask-card-id="8"`,
		`>Which region for the replica?</a>`,
		`<span data-ask-card-source="">release-bot</span>`,
		`>3 h ago</time>`,
		`<span data-ask-card-state="">answered</span>`,
		`href="/attention/open/ask-8"`,
		`aria-label="Open the ask Which region for the replica?, from release-bot, answered"`,
		`<span data-ask-card-answer-text="" class="whitespace-pre-wrap break-words text-fg">east</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the card lacks %s:\n%s", want, html)
		}
	}
	if strings.Contains(html, "[[ask:") {
		t.Errorf("the marker's raw text is drawn:\n%s", html)
	}
	if !strings.HasPrefix(html, `<p class="my-1">Please look at <span data-ask-card=`) || !strings.HasSuffix(html, `</span> when you can.</p>`) {
		t.Errorf("the card is not inline in its sentence:\n%s", html)
	}
	// An answered ask answers nothing more: no button, no form.
	if strings.Contains(html, "<button") || strings.Contains(html, "<form") {
		t.Errorf("an answered ask's card draws an answer control:\n%s", html)
	}
}

// TestEachStateIsSaidInWords: open, answered, expired and cancelled each say
// their own words on the card (pinned literally here) and carry their own
// dot, and a state the card does not know is drawn as open, never as nothing.
func TestEachStateIsSaidInWords(t *testing.T) {
	words := map[string]string{AskCardOpen: "open", AskCardAnswered: "answered", AskCardExpired: "expired", AskCardCancelled: "cancelled", "bogus": "open"}
	for st, w := range words {
		html, _ := AskCardHTML(AskCard{ID: 3, Title: "Q", Status: st, Href: "/attention/open/ask-3", Asked: askCardNow, Now: askCardNow})
		drawn := st
		if st == "bogus" {
			drawn = AskCardOpen
		}
		if !strings.Contains(html, `data-ask-card="`+drawn+`"`) || !strings.Contains(html, `<span data-ask-card-state="">`+w+`</span>`) ||
			!strings.Contains(html, `data-ask-card-dot="`+drawn+`"`) || !strings.Contains(html, " "+askCardDotClass[drawn]+`"`) {
			t.Errorf("%s: not said in words %q:\n%s", st, w, html)
		}
	}
}

// TestAMarkerNoAskAnswersForIsTheSamePlainWords: an id the index does not
// hold — another owner's (absent by construction: internal/api pins that
// half), a gone one, a made-up one — a malformed id and an Attention key that
// is not an ask's all draw the SAME words, askMentionUnknown, and nothing of
// the id. The control in the same message does draw.
func TestAMarkerNoAskAnswersForIsTheSamePlainWords(t *testing.T) {
	loads := askLoads{}
	src := "[[ask:404]] | [[ask:0]] | [[ask:012]] | [[ask:7x]] | [[ask:-7]] | [[ask:99999999999999999999]] | " +
		"[[attention:session-0123456789abcdef]] | [[attention:ask-x]] | [[attention:draft-7]] | [[attention:7]] | [[ask:8]]"
	html := markdownHTMLWith(src, askFixture(loads))
	if n := askCardCount(html); n != 1 {
		t.Fatalf("%d cards, want 1 (the control):\n%s", n, html)
	}
	want := strings.Repeat(askMentionUnknown+" | ", 10)
	if !strings.HasPrefix(html, `<p class="my-1">`+want+`<span data-ask-card="answered"`) {
		t.Errorf("an unresolved marker is not the plain words %q:\n%s", askMentionUnknown, html)
	}
	for _, leak := range []string{"404", "012", "7x", "session-0123", "draft-7", "9999"} {
		if strings.Contains(html, leak) {
			t.Errorf("the id %q is drawn:\n%s", leak, html)
		}
	}
	// A malformed id is never even asked about: only 404 and the control are.
	if len(loads) != 2 || loads[404] != 1 || loads[8] != 1 {
		t.Errorf("the loader was asked about %v, want 404 and 8 once each", loads)
	}
}

// TestAnAttentionKeyNamesTheSameAsk: [[attention:ask-<id>]] (attention_list's
// key) draws exactly what [[ask:<id>]] draws, the ask read once for both.
func TestAnAttentionKeyNamesTheSameAsk(t *testing.T) {
	loads := askLoads{}
	html := markdownHTMLWith("[[attention:ask-9]] and [[ask:9]]", askFixture(loads))
	if n := strings.Count(html, `data-ask-card="expired"`); n != 2 {
		t.Fatalf("%d expired cards, want 2:\n%s", n, html)
	}
	if loads[9] != 1 {
		t.Errorf("ask 9 was read %d times, want once", loads[9])
	}
}

// TestAskMarkersFollowTheSessionMarkersRules: ONE parser for every marker
// kind — alone in a code span a marker is a card (as a session marker is);
// inside a longer code span or a fenced block it stays code, as written; a
// space or a markup character in the id is no marker; session and ask markers
// mix in one sentence, each resolved by its own index.
func TestAskMarkersFollowTheSessionMarkersRules(t *testing.T) {
	mx := cardFixture().WithAskCards(askFixture(nil).loadAsk)
	for _, c := range []struct {
		name, src      string
		asks, sessions int
		keep           string
	}{
		{"alone in a code span", "see `[[ask:8]]`", 1, 0, ""},
		{"inside a longer code span", "run `echo [[ask:8]]` now", 0, 0, "echo [[ask:8]]"},
		{"in a fenced block", "```\n[[ask:8]]\n```", 0, 0, "[[ask:8]]"},
		{"a space in the id", "[[ask: 8]]", 0, 0, "[[ask: 8]]"},
		{"markup in the id", "[[ask:<b>8</b>]]", 0, 0, ""},
		{"mixed", "[[session:mirror:cs-heron-0001]] asked [[ask:7]], see also [[ask:9]]", 2, 1, ""},
		{"a session marker naming an ask id", "[[session:ask:8]]", 0, 0, sessionCardUnknown},
		{"an ask marker naming a session id", "[[ask:mirror:cs-heron-0001]]", 0, 0, askMentionUnknown},
	} {
		html := markdownHTMLWith(c.src, mx)
		if n := askCardCount(html); n != c.asks {
			t.Errorf("%s: %d ask cards, want %d:\n%s", c.name, n, c.asks, html)
		}
		if n := cardCount(html); n != c.sessions {
			t.Errorf("%s: %d session cards, want %d:\n%s", c.name, n, c.sessions, html)
		}
		if c.keep != "" && !strings.Contains(html, c.keep) {
			t.Errorf("%s: %q is not drawn as written:\n%s", c.name, c.keep, html)
		}
		if strings.Contains(html, "<b>") {
			t.Errorf("%s: markup in a marker reached the page:\n%s", c.name, html)
		}
	}
}

// TestOnlyAPlainOpenAskDrawsItsOptions: an open ask the server marked
// answerable in place (Options + AnswerPath) draws one 44px button per option,
// each submitting the card's own form, which posts to AnswerPath — the
// Attention view's answer route — after the paragraph (a <form> may not sit
// in a <p>). An open ask WITHOUT them (a step-up card, a content-set approval:
// the server leaves them unset) draws NO control at all: it only opens.
func TestOnlyAPlainOpenAskDrawsItsOptions(t *testing.T) {
	html := markdownHTMLWith("Pick one: [[ask:7]]", askFixture(nil))
	forms := regexp.MustCompile(`<form id="(akf-7)" method="post" action="/attention/asks/7/answer" hidden hx-boost="false" data-ask-card-form="7"></form>`).FindAllStringSubmatch(html, -1)
	if len(forms) != 1 {
		t.Fatalf("want ONE form posting to the answer route:\n%s", html)
	}
	id := forms[0][1]
	for _, o := range []string{"Deploy now", "Wait for Monday"} {
		want := `<button type="submit" form="` + id + `" name="option" value="` + o + `" data-ask-card-option="" class="` + AsksOptionClass + `">` + o + `</button>`
		if !strings.Contains(html, want) {
			t.Errorf("no button %q for the card's form:\n%s", o, html)
		}
	}
	if !strings.Contains(html, `data-ask-card-form-ref="`+id+`"`) || !strings.Contains(AsksOptionClass, "min-h-[44px]") {
		t.Errorf("the card does not name its form, or its options are not 44px:\n%s", html)
	}
	p := regexp.MustCompile(`(?s)<p class="my-1">.*?</p>`).FindString(html)
	if strings.Contains(p, "<form") || !strings.Contains(strings.TrimPrefix(html, p), "<form") {
		t.Errorf("the form is inside the paragraph:\n%s", html)
	}

	// No controls: an open card the server left unanswerable, and every
	// closed state.
	for _, id := range []string{"10", "8", "9"} {
		html := markdownHTMLWith("[[ask:"+id+"]]", askFixture(nil))
		if strings.Contains(html, "<button") || strings.Contains(html, "<form") || strings.Contains(html, "data-ask-card-options") || strings.Contains(html, "<textarea") {
			t.Errorf("ask %s draws an answer control:\n%s", id, html)
		}
		if askCardCount(html) != 1 {
			t.Errorf("ask %s draws no card:\n%s", id, html)
		}
	}
	// Options on a card that is not open (a stale read) still draw nothing.
	c := askFixtureCards()[7]
	c.Status = AskCardAnswered
	if html, form := AskCardHTML(c); form != "" || strings.Contains(html, "<button") {
		t.Errorf("an answered card with options draws controls:\n%s%s", html, form)
	}
}

// TestManyCardsHaveTheirOwnForms: no card, one card, many — each answerable
// ASK its own form id, so a press answers the ask its button belongs to; an
// ask named twice draws two cards and ONE form both name.
func TestManyCardsHaveTheirOwnForms(t *testing.T) {
	if html := markdownHTMLWith("Nothing waits on you.", askFixture(nil)); askCardCount(html) != 0 || strings.Contains(html, "<form") {
		t.Errorf("a reply naming no ask draws a card:\n%s", html)
	}
	html := markdownHTMLWith("[[ask:7]]\n\n- [[ask:8]]\n- [[ask:9]]\n- [[ask:10]]\n\nAgain [[ask:7]]", askFixture(nil))
	if n := askCardCount(html); n != 5 {
		t.Fatalf("%d cards, want 5:\n%s", n, html)
	}
	ids := regexp.MustCompile(`<form id="(akf-[0-9]+)"`).FindAllStringSubmatch(html, -1)
	if len(ids) != 1 || ids[0][1] != "akf-7" {
		t.Fatalf("want one form for ask 7 (named twice): %v\n%s", ids, html)
	}
	// Two cards, each with two options, a text box and Send.
	if n := strings.Count(html, `form="akf-7"`); n != 8 {
		t.Errorf("form akf-7 has %d controls, want 8", n)
	}
}

// TestALongTitleWraps: a long title and source wrap inside the bubble — the
// title, source line and options are break-words and the card is capped at
// its container's width — never truncated into one line nor overflowing.
func TestALongTitleWraps(t *testing.T) {
	long := strings.Repeat("supercalifragilistic", 12)
	c := AskCard{ID: 5, Title: long, Source: long + "-source", Status: AskCardOpen, Href: "/attention/open/ask-5",
		Options: []string{long + "-option"}, AnswerPath: "/attention/asks/5/answer"}
	html, _ := AskCardHTML(c)
	for _, want := range []string{
		`class="flex w-full min-w-0 flex-col gap-2 rounded-xl`,
		`class="inline-flex min-h-[44px] min-w-0 items-center break-words font-medium text-fg underline-offset-2 hover:underline">` + long + `</a>`,
		`data-ask-card-meta="" class="min-w-0 break-words text-xs text-muted"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the card lacks %s:\n%s", want, html)
		}
	}
	if strings.Contains(html, "truncate") || strings.Contains(html, "whitespace-nowrap") {
		t.Errorf("the card can overflow or truncates:\n%s", html)
	}
}

// TestTheCardIsDrawnInThemeTokens: the dark theme is the palette's custom
// properties (web/css/tokens.css), so every colour class on the card is a
// token's — no raw palette colour, no arbitrary colour value, no white/black.
func TestTheCardIsDrawnInThemeTokens(t *testing.T) {
	c := askFixtureCards()[7]
	// The palette's own names (web/css/tokens.css), written out here rather
	// than read from the card's code, so a raw colour slipped into the card is
	// not on this list.
	tokens := map[string]bool{"bg-bg/60": true, "ring-line": true, "text-fg": true, "hover:bg-s2": true, "text-muted": true,
		"bg-s2": true, "hover:bg-s3": true, "ring-edge": true, "focus-visible:ring-focus": true,
		"bg-st-warning-fg": true, "bg-accent": true, "bg-idle-5": true, "text-fg2": true, "bg-bg": true, "placeholder:text-muted": true,
		"focus:ring-focus": true, "text-on-accent": true, "hover:bg-accent/90": true, "hover:text-fg": true, "text-st-error-fg": true,
		"text-accent": true, "border-edge": true, "focus-visible:ring-offset-bg": true}
	var html, form string
	for _, st := range []string{AskCardOpen, AskCardAnswered, AskCardExpired, AskCardCancelled} {
		c.Status = st
		h, f := AskCardHTML(c)
		html, form = html+h, form+f
	}
	for _, v := range []AskCard{{ID: 1, Status: AskCardOpen, Href: "/x", StepUpHref: "/y"}, {ID: 2, Status: AskCardOpen, Href: "/x"},
		{ID: 3, Status: AskCardOpen, AnswerPath: "/a", Options: []string{"a"}, Multi: true}} {
		h, f := AskCardHTML(v)
		html, form = html+h, form+f
	}
	colour := regexp.MustCompile(`^(hover:|focus-visible:|focus:|placeholder:)?(bg|text|ring|border|from|to|fill|stroke)-`)
	sizes := regexp.MustCompile(`^text-(xs|sm|base|lg|center|left)$|^(focus-visible:|focus:)?ring-(1|2|inset|offset-2)$`)
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(html+form, -1) {
		for _, cls := range strings.Fields(m[1]) {
			if colour.MatchString(cls) && !sizes.MatchString(cls) && !tokens[cls] {
				t.Errorf("colour class %q is not a theme token's", cls)
			}
		}
	}
	if strings.Contains(html, "#") && regexp.MustCompile(`(bg|text|ring)-\[#`).MatchString(html) {
		t.Errorf("a raw colour value:\n%s", html)
	}
}

// TestAReplyWithNoMarkerIsByteIdentical: turning ask cards on changes nothing
// in a reply that names no ask — the same bytes as with no cards and with
// session cards alone, mentions, code, links and lookalikes included.
func TestAReplyWithNoMarkerIsByteIdentical(t *testing.T) {
	src := "Hello **there** — see `code [x]`, [a link](https://example.test/a), #12, ask:7, [ask:7], [[ask]], " +
		"[[ask:]] and [ [ask:7] ].\n\n- one\n- two\n\n```\n[[ask:7\n```"
	plain := markdownHTMLWith(src, nil)
	sessions := markdownHTMLWith(src, cardFixture())
	loads := askLoads{}
	both := markdownHTMLWith(src, cardFixture().WithAskCards(askFixture(loads).loadAsk))
	asks := markdownHTMLWith(src, askFixture(loads))
	if sessions != plain || both != plain || asks != plain {
		t.Errorf("a reply with no marker changed:\nplain:    %s\nsessions: %s\nboth:     %s\nasks:     %s", plain, sessions, both, asks)
	}
	if len(loads) != 0 {
		t.Errorf("no marker, yet the loader was asked about %v", loads)
	}
}

// TestAskCardsAreTheChiefsOnly: an index without ask cards (any chat but the
// chief's) draws the marker as written — nothing looked up, no card.
func TestAskCardsAreTheChiefsOnly(t *testing.T) {
	html := markdownHTMLWith("[[ask:7]]", NewMentionIndex(nil, nil))
	if askCardCount(html) != 0 || !strings.Contains(html, "[[ask:7]]") {
		t.Errorf("a chat without ask cards draws one:\n%s", html)
	}
}

// TestTheLoaderIsCapped: past askMentionLookupCap distinct ids a marker is the
// plain words, and the loader is never asked about it.
func TestTheLoaderIsCapped(t *testing.T) {
	loads := askLoads{}
	var b strings.Builder
	for i := 1000; i < 1000+askMentionLookupCap; i++ {
		b.WriteString("[[ask:" + strconv.Itoa(i) + "]] ")
	}
	b.WriteString("[[ask:8]]")
	html := markdownHTMLWith(b.String(), askFixture(loads))
	if len(loads) != askMentionLookupCap || loads[8] != 0 || askCardCount(html) != 0 {
		t.Errorf("past the cap: %d ids asked about (ask 8: %d), %d cards", len(loads), loads[8], askCardCount(html))
	}
}
