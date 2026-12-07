package ui

import (
	"regexp"
	"strings"
	"testing"
)

// fleetFixture is an index holding THREE of the viewer's sessions, one per
// status, every field distinct from every other field, from every key and
// from every status word, so an assertion on one cannot pass by finding
// another.
func fleetFixture() *MentionIndex {
	cards := map[string]SessionCard{
		"mirror:cs-heron-0001": {Title: "Billing migration", Computer: "studio-mac", Status: SessionCardBusy,
			Href: "/mirror/view?host=studio-mac&session=heron&window=%401", Address: "tmux heron:1 @ studio-mac"},
		"mirror:cs-wren-0002": {Title: "Invoice export", Computer: "attic-box", Status: SessionCardIdle,
			Href: "/mirror/view?host=attic-box&session=wren&window=%402", Address: "tmux wren:2 @ attic-box"},
		"agent:41": {Title: "Login fix", Status: SessionCardWaiting, Href: "/agents/fix-login", Address: "fix-login"},
	}
	return NewMentionIndex(nil, nil).WithSessionCards(func() map[string]SessionCard { return cards })
}

// cardForms is each drawn card's form, in order.
func cardForms(html string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-session-card="[a-z]+" data-session-card-form="([a-z]+)"`).FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

// gridItems is the number of cards inside each card grid html draws, in order.
func gridItems(html string) []int {
	var out []int
	for _, g := range regexp.MustCompile(`(?s)<ul role="list" data-session-card-grid="" class="[^"]*">(.*?)</ul>`).FindAllStringSubmatch(html, -1) {
		out = append(out, strings.Count(g[1], `data-session-card-form="block"`))
	}
	return out
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameStrings(a, b []string) bool {
	return strings.Join(a, ",") == strings.Join(b, ",") && len(a) == len(b)
}

// TestAMarkerOnItsOwnLineIsABlockCard: the form is decided by where the
// marker sits in the rendered markdown. Alone in a paragraph, alone on a line
// of a paragraph, alone in a code span: a block card in the grid, not in a
// <p>. Inside a sentence, or beside any other word on its line: the pill.
func TestAMarkerOnItsOwnLineIsABlockCard(t *testing.T) {
	for _, c := range []struct {
		name, src string
		forms     []string
		grids     []int
	}{
		{"alone", "[[session:mirror:cs-heron-0001]]", []string{"block"}, []int{1}},
		{"alone, padded", "   [[session:mirror:cs-heron-0001]]  ", []string{"block"}, []int{1}},
		{"alone in code", "`[[session:mirror:cs-heron-0001]]`", []string{"block"}, []int{1}},
		{"a raw id alone", "mirror:cs-heron-0001", []string{"block"}, []int{1}},
		{"in a sentence", "Ask [[session:mirror:cs-heron-0001]] about it.", []string{"inline"}, nil},
		{"leading a sentence", "[[session:mirror:cs-heron-0001]] is done.", []string{"inline"}, nil},
		{"with trailing punctuation", "[[session:mirror:cs-heron-0001]].", []string{"inline"}, nil},
		{"in emphasis", "**[[session:mirror:cs-heron-0001]]**", []string{"inline"}, nil},
		{"in a heading", "## [[session:mirror:cs-heron-0001]]", []string{"inline"}, nil},
		{"lead line then markers", "Your sessions:\n[[session:mirror:cs-heron-0001]]\n[[session:agent:41]]",
			[]string{"block", "block"}, []int{2}},
	} {
		html := markdownHTMLWith(c.src, fleetFixture())
		if got := cardForms(html); !sameStrings(got, c.forms) {
			t.Errorf("%s: forms %v, want %v:\n%s", c.name, got, c.forms, html)
		}
		if got := gridItems(html); !sameInts(got, c.grids) {
			t.Errorf("%s: grids %v, want %v:\n%s", c.name, got, c.grids, html)
		}
		if p := regexp.MustCompile(`(?s)<p class="my-1">.*?</p>`).FindAllString(html, -1); strings.Contains(strings.Join(p, ""), `data-session-card-form="block"`) {
			t.Errorf("%s: a block card is inside a paragraph:\n%s", c.name, html)
		}
	}
	// The lead line stays its paragraph, before the grid.
	html := markdownHTMLWith("Your sessions:\n[[session:mirror:cs-heron-0001]]", fleetFixture())
	if !strings.HasPrefix(html, `<p class="my-1">Your sessions:</p><ul role="list" data-session-card-grid=""`) {
		t.Errorf("the lead line is not a paragraph before the grid:\n%s", html)
	}
}

// TestAListOfMarkersIsAGridOfBlockCards: a list whose items are each a marker
// (the fleet report) is ONE grid of block cards, not a bulleted list;
// consecutive block cards across blank lines and paragraphs join that grid;
// a text item between them splits it and stays a list item (an ordered list
// keeps its count).
func TestAListOfMarkersIsAGridOfBlockCards(t *testing.T) {
	const a, b, c = "[[session:mirror:cs-heron-0001]]", "[[session:mirror:cs-wren-0002]]", "[[session:agent:41]]"
	for _, tc := range []struct {
		name, src string
		grids     []int
		lists     int // bulleted or numbered lists left
	}{
		{"bullets", "- " + a + "\n- " + b + "\n- " + c, []int{3}, 0},
		{"stars", "* " + a + "\n* " + b, []int{2}, 0},
		{"numbered", "1. " + a + "\n2. " + b + "\n3. " + c, []int{3}, 0},
		{"blank lines between", a + "\n\n" + b + "\n\n- " + c, []int{3}, 0},
		{"a text item splits it", "- " + a + "\n- and one more thing\n- " + b, []int{1, 1}, 1},
		{"items in sentences", "- " + a + " is busy\n- " + b + " is idle", nil, 1},
	} {
		html := markdownHTMLWith(tc.src, fleetFixture())
		if got := gridItems(html); !sameInts(got, tc.grids) {
			t.Errorf("%s: grids %v, want %v:\n%s", tc.name, got, tc.grids, html)
		}
		if n := strings.Count(html, `<ul class="my-1 list-disc`) + strings.Count(html, `<ol `); n != tc.lists {
			t.Errorf("%s: %d lists left, want %d:\n%s", tc.name, n, tc.lists, html)
		}
	}
	// The split ordered list keeps counting past the card.
	html := markdownHTMLWith("1. "+a+"\n2. the rest\n3. "+b, fleetFixture())
	if !strings.Contains(html, `<ol start="2" class="my-1 list-decimal space-y-0.5 pl-5"><li>the rest</li></ol>`) {
		t.Errorf("the item after a card lost its number:\n%s", html)
	}
	// The grid is the card grid's ladder, as a list with no bullets.
	if !strings.Contains(html, `<ul role="list" data-session-card-grid="" class="`+sessionCardGridClass+`"><li class="min-w-0"><div data-session-card="busy" data-session-card-form="block"`) {
		t.Errorf("the grid is not the card grid's list:\n%s", html)
	}
}

// TestTheCardGridIsTheNavCardGridLadder: the grid's columns are
// NavCardGridClass's (one on a phone, two from lg, three at 2xl), not a copy,
// and inside the chief panel — a 28rem drawer, not a page column — it keeps
// one column, by the panel's own attribute (chiefPanelAttr).
func TestTheCardGridIsTheNavCardGridLadder(t *testing.T) {
	if !strings.Contains(sessionCardGridClass, NavCardGridClass) {
		t.Errorf("the grid %q does not use NavCardGridClass %q", sessionCardGridClass, NavCardGridClass)
	}
	if want := "[[" + chiefPanelAttr + "]_&]:grid-cols-1"; !strings.Contains(sessionCardGridClass, want) {
		t.Errorf("the grid %q does not keep one column in the chief panel (%s)", sessionCardGridClass, want)
	}
	if !strings.Contains(sessionCardGridClass, "list-none") {
		t.Errorf("the grid %q draws bullets", sessionCardGridClass)
	}
}

// TestEachStatusSaysItsWord: in both forms every status is drawn in words
// beside its dot (data-session-card-status) and is in the card's accessible
// name: the status is never colour alone. The words are pinned: busy is
// "Busy", idle "Idle", waiting "Waiting on you"; an unknown status is idle.
func TestEachStatusSaysItsWord(t *testing.T) {
	for _, form := range []string{SessionCardBlock, SessionCardInline} {
		for st, want := range map[string][2]string{
			SessionCardBusy:    {"busy", "Busy"},
			SessionCardIdle:    {"idle", "Idle"},
			SessionCardWaiting: {"waiting", "Waiting on you"},
			"weird":            {"idle", "Idle"},
		} {
			html, _ := sessionCardHTML(SessionCard{Title: "Quarterly close", Computer: "attic-box", Href: "/x", Status: st}, "sc-w", form)
			if !regexp.MustCompile(`<span data-session-card-status="` + want[0] + `"[^>]*>` + want[1] + `</span>`).MatchString(html) {
				t.Errorf("%s/%s: the status is not drawn as %q:\n%s", form, st, want[1], html)
			}
			if !strings.Contains(html, `aria-label="Open Quarterly close on attic-box, `+want[1]+`"`) {
				t.Errorf("%s/%s: the accessible name lacks %q:\n%s", form, st, want[1], html)
			}
			if !strings.Contains(html, `data-session-status="`+want[0]+`" aria-hidden="true" title="`+want[1]+`"`) {
				t.Errorf("%s/%s: the dot is not titled %q:\n%s", form, st, want[1], html)
			}
		}
	}
}

// TestACardIsOne44pxTapTarget: in both forms the card is ONE link (the whole
// card opens the session) at least 44px tall, and its ⓘ is a separate 44px
// control beside it. The block card's name may wrap to two lines, then
// clamps; the pill's sits on one.
func TestACardIsOne44pxTapTarget(t *testing.T) {
	for _, c := range []struct{ form, open, title string }{
		{SessionCardBlock, sessionCardBlockOpenClass, "line-clamp-2"},
		{SessionCardInline, sessionCardInlineOpenClass, "truncate"},
	} {
		html, _ := sessionCardHTML(SessionCard{Title: "Billing migration", Computer: "studio-mac", Href: "/x",
			Status: SessionCardBusy, Address: "tmux heron:1 @ studio-mac"}, "sc-z", c.form)
		if n := strings.Count(html, "<a "); n != 1 {
			t.Errorf("%s: %d links, want 1:\n%s", c.form, n, html)
		}
		open := regexp.MustCompile(`<a [^>]*data-session-card-open=""[^>]*class="([^"]*)"`).FindStringSubmatch(html)
		if open == nil || open[1] != c.open || !strings.Contains(" "+open[1]+" ", " min-h-[44px] ") {
			t.Errorf("%s: the link is not the 44px tap target:\n%s", c.form, html)
		}
		info := regexp.MustCompile(`<button [^>]*data-info-open="sc-z"[^>]*class="([^"]*)"`).FindStringSubmatch(html)
		if info == nil || !strings.Contains(" "+info[1]+" ", " h-11 w-11 ") {
			t.Errorf("%s: the ⓘ is not a separate 44px control:\n%s", c.form, html)
		}
		if strings.Index(html, "</a>") > strings.Index(html, "<button") {
			t.Errorf("%s: the ⓘ is inside the link:\n%s", c.form, html)
		}
		if !regexp.MustCompile(`data-session-card-title="" class="[^"]*\b` + c.title + `\b`).MatchString(html) {
			t.Errorf("%s: the name is not %s:\n%s", c.form, c.title, html)
		}
	}
}

// TestAnUnknownMarkerIsPlainWordsInEveryPosition is a SECURITY regression
// guard: a marker the viewer's index does not hold (another owner's session,
// an ended one, a made-up id) draws the plain words "a session" — no card,
// no grid, no id — whether it sits alone in a paragraph, alone in a list item
// or in a sentence. The block form must not draw anything for it.
func TestAnUnknownMarkerIsPlainWordsInEveryPosition(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"alone", "[[session:mirror:ghost-9]]", `<p class="my-1">a session</p>`},
		{"alone in code", "`[[session:mirror:ghost-9]]`", `<p class="my-1">a session</p>`},
		{"a list item", "- [[session:mirror:ghost-9]]", `<ul class="my-1 list-disc space-y-0.5 pl-5"><li>a session</li></ul>`},
		{"a line of a paragraph", "Yours:\n[[session:mirror:ghost-9]]", `<p class="my-1">Yours:<br>a session</p>`},
		{"a sentence", "Ask [[session:mirror:ghost-9]] now.", `<p class="my-1">Ask a session now.</p>`},
		// The fleet report's caption form: an unknown id is the words and its
		// caption as prose, never a card.
		{"a list item with a caption", "- [[session:mirror:ghost-9]] — reading the prod logs",
			`<ul class="my-1 list-disc space-y-0.5 pl-5"><li>a session — reading the prod logs</li></ul>`},
		{"a line with a caption", "[[session:mirror:ghost-9]]: reading the prod logs", `<p class="my-1">a session: reading the prod logs</p>`},
	} {
		html := markdownHTMLWith(c.src, fleetFixture())
		if html != c.want {
			t.Errorf("%s: drew\n%s\nwant\n%s", c.name, html, c.want)
		}
	}
}

// captionOf is the caption of each block card html draws, in order ("" for a
// card with none).
func captionOf(html string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`(?s)<div data-session-card="[a-z]+" data-session-card-form="block".*?(?:<div data-session-card-caption="" class="[^"]*">(.*?)</div></div>|</div></div>)`).FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestAFleetReportLineWithACaptionIsABlockCard is the owner's real case: the
// chief's fleet report lists each session as "- [[session:x]] — what it's
// doing". A list item or paragraph line that STARTS with a card and goes on
// with a separator (an em dash, an en dash, a colon, a spaced hyphen) and
// words is a block card, the words its caption; consecutive ones join one
// grid with lone-marker cards; the caption's inline markdown renders, and a
// marker in it stays a pill.
func TestAFleetReportLineWithACaptionIsABlockCard(t *testing.T) {
	const a, b, c = "[[session:mirror:cs-heron-0001]]", "[[session:mirror:cs-wren-0002]]", "[[session:agent:41]]"
	for _, tc := range []struct {
		name, src string
		grids     []int
		captions  []string
	}{
		{"em dash", "- " + a + " — rewriting the ledger", []int{1}, []string{"rewriting the ledger"}},
		{"em dash, unspaced", "- " + a + "—rewriting the ledger", []int{1}, []string{"rewriting the ledger"}},
		{"en dash", "- " + a + " – rewriting the ledger", []int{1}, []string{"rewriting the ledger"}},
		{"colon", "- " + a + ": rewriting the ledger", []int{1}, []string{"rewriting the ledger"}},
		{"spaced hyphen", "- " + a + " - rewriting the ledger", []int{1}, []string{"rewriting the ledger"}},
		{"a paragraph line", "Your sessions:\n" + a + " — rewriting the ledger", []int{1}, []string{"rewriting the ledger"}},
		{"numbered", "1. " + a + " — rewriting the ledger", []int{1}, []string{"rewriting the ledger"}},
		{"a fleet report", "- " + a + " — rewriting the ledger\n- " + b + ": waiting on CI\n- " + c,
			[]int{3}, []string{"rewriting the ledger", "waiting on CI", ""}},
		{"inline markdown in the caption", "- " + a + " — **blocked** on `make ci`", []int{1},
			[]string{`<strong>blocked</strong> on <code class="rounded bg-bg/60 px-1 py-0.5 font-mono text-[0.85em]">make ci</code>`}},
	} {
		html := markdownHTMLWith(tc.src, fleetFixture())
		if got := gridItems(html); !sameInts(got, tc.grids) {
			t.Errorf("%s: grids %v, want %v:\n%s", tc.name, got, tc.grids, html)
		}
		if got := captionOf(html); !sameStrings(got, tc.captions) {
			t.Errorf("%s: captions %q, want %q:\n%s", tc.name, got, tc.captions, html)
		}
		if strings.Contains(html, "<li>") {
			t.Errorf("%s: a captioned card is still a bullet:\n%s", tc.name, html)
		}
	}
	// A marker in the caption is a pill inside it; the caption is outside the
	// card's link (it may hold links of its own).
	html := markdownHTMLWith("- "+a+" — handed off to "+c, fleetFixture())
	cap := captionOf(html)
	if len(cap) != 1 || !strings.HasPrefix(cap[0], "handed off to <span data-session-card=\"waiting\" data-session-card-form=\"inline\"") {
		t.Errorf("the caption's marker is not a pill in it: %q\n%s", cap, html)
	}
	if strings.Index(html, "</a>") > strings.Index(html, "data-session-card-caption") {
		t.Errorf("the caption is inside the card's link:\n%s", html)
	}
	if !regexp.MustCompile(`data-session-card-caption="" class="[^"]*\bline-clamp-3\b`).MatchString(html) {
		t.Errorf("the caption is not clamped to three lines:\n%s", html)
	}
}

// TestAMarkerFollowedByWordsWithoutASeparatorStaysAPill: only a card FIRST,
// then a separator, then words is a captioned card. A sentence that starts
// with the card, names it later, or has a separator with nothing after it is
// the pill in its line, as before.
func TestAMarkerFollowedByWordsWithoutASeparatorStaysAPill(t *testing.T) {
	const a = "[[session:mirror:cs-heron-0001]]"
	for _, src := range []string{
		"- " + a + " is rewriting the ledger",
		"- Ask " + a + " — it is rewriting the ledger",
		"- Ask " + a + ": now",
		"- " + a + " —",
		"- " + a + ":",
		"- " + a + ":rewriting",
		"- " + a + "-rewriting",
		"- **" + a + " — rewriting**",
		a + " is rewriting the ledger",
		"Then " + a + " — rewriting the ledger",
	} {
		html := markdownHTMLWith(src, fleetFixture())
		if got := cardForms(html); !sameStrings(got, []string{"inline"}) {
			t.Errorf("%q: forms %v, want one pill:\n%s", src, got, html)
		}
	}
}

// TestAStreamedLineIsNotABlockCardUntilItEnds: a streamed reply is
// re-rendered as it arrives (internal/api wsChatStream), so its last line,
// still open, would flip block ↔ pill word by word ("[[session:x]]" is a
// block, "[[session:x]] is" a pill, "[[session:x]] is — busy" a block…). While
// it streams that line stays a pill; once a newline closes it, or the bubble
// ends (ChatStreamEndHTML), it is the block card.
func TestAStreamedLineIsNotABlockCardUntilItEnds(t *testing.T) {
	const a = "[[session:mirror:cs-heron-0001]]"
	for _, src := range []string{
		"- " + a,
		"- " + a + " — rewriting",
		"Your sessions:\n" + a,
		"Your sessions:\n" + a + " — rewriting",
		"- [[session:agent:41]]\n- " + a + " — rewriting",
	} {
		open := markdownRender(src, false, mentionFor(fleetFixture(), src, true))
		final := markdownRender(src, false, mentionFor(fleetFixture(), src, false))
		closed := markdownRender(src+"\n", false, mentionFor(fleetFixture(), src+"\n", true))
		last := func(h string) string {
			f := cardForms(h)
			if len(f) == 0 {
				return ""
			}
			return f[len(f)-1]
		}
		if got := last(open); got != "inline" {
			t.Errorf("%q streaming, last line open: the card is %q, want inline:\n%s", src, got, open)
		}
		if got := last(final); got != "block" {
			t.Errorf("%q final: the card is %q, want block:\n%s", src, got, final)
		}
		if got := last(closed); got != "block" {
			t.Errorf("%q streaming, last line closed: the card is %q, want block:\n%s", src, got, closed)
		}
		if end := ChatStreamEndHTML("assistant", src, fleetFixture()); last(end) != "block" {
			t.Errorf("%q: the bubble's end render is not the block card:\n%s", src, end)
		}
	}
	// An earlier, closed line is a block card while the last one streams.
	src := "- [[session:agent:41]]\n- " + a
	if got := cardForms(markdownRender(src, false, mentionFor(fleetFixture(), src, true))); !sameStrings(got, []string{"block", "inline"}) {
		t.Errorf("streaming: forms %v, want [block inline]", got)
	}
}

// scIDs normalises the ⓘ sheets' process-wide numbers, which differ between
// two renders of one text.
var scIDs = regexp.MustCompile(`sc-[0-9]+`)

// TestAParagraphWithNoBlockCardIsDrawnAsBefore: a paragraph is split only at
// a line that BECOMES a block card. A line that merely starts with a marker is
// drawn with its neighbours in one inline render, as every paragraph was
// before session cards had forms — so emphasis spanning lines still closes and
// a hard-wrapped sentence stays one paragraph. Byte for byte (the ⓘ sheets'
// numbers aside) the base renderer's paragraph: one <p>, its lines joined.
func TestAParagraphWithNoBlockCardIsDrawnAsBefore(t *testing.T) {
	for _, c := range []struct{ name, src, has string }{
		{"emphasis across lines", "**Note:\n[[session:mirror:cs-heron-0001]] is busy\nok**", "<strong>Note:<br>"},
		{"a hard-wrapped sentence", "We moved the ledger work to\n[[session:mirror:cs-heron-0001]] and it is\nhalfway done.", "We moved the ledger work to<br>"},
		{"an unknown marker leading a line", "Ask\n[[session:mirror:ghost-9]] — later\nplease", "Ask<br>a session — later<br>please"},
	} {
		got := markdownHTMLWith(c.src, fleetFixture())
		// The base renderer's paragraph: every line escaped, joined, ONE inline
		// render, then the message's sheets.
		mc := mentionFor(fleetFixture(), c.src, false)
		var esc []string
		for _, l := range strings.Split(c.src, "\n") {
			esc = append(esc, mdEscape(l))
		}
		want := `<p class="my-1">` + mdInlineOpts(strings.Join(esc, "<br>"), mdOpts{mc: mc}) + `</p>` + strings.Join(mc.sheets, "")
		if scIDs.ReplaceAllString(got, "sc-N") != scIDs.ReplaceAllString(want, "sc-N") {
			t.Errorf("%s: drew\n%s\nwant (base)\n%s", c.name, got, want)
		}
		if strings.Count(got, `<p class="my-1">`) != 1 || !strings.Contains(got, c.has) || strings.Contains(got, "**") {
			t.Errorf("%s: not one paragraph with %q:\n%s", c.name, c.has, got)
		}
	}
}

// TestThePillGivesWayStatusThenComputerThenName pins the pill's truncation
// order as shrink weights far apart (flex-shrink is weighted by each part's
// size, so close factors like 4 and 8 let a long name shrink alongside): the
// status words 10000, the computer 1000, the name the default 1 — each able
// to shrink to nothing (min-w-0). The status is drawn on a phone too (never
// hidden below a breakpoint): busy and waiting are close colours.
func TestThePillGivesWayStatusThenComputerThenName(t *testing.T) {
	for _, c := range []struct{ name, class, want string }{
		{"status", sessionCardInlineStatusClass, "min-w-0 shrink-[10000] truncate text-sm text-muted"},
		{"computer", sessionCardInlineComputerClass, "min-w-0 shrink-[1000] truncate text-sm text-muted"},
		{"name", sessionCardInlineTitleClass, "min-w-0 truncate font-medium"},
	} {
		if c.class != c.want {
			t.Errorf("the pill's %s is %q, want %q", c.name, c.class, c.want)
		}
	}
	html, _ := sessionCardHTML(SessionCard{Title: "Billing migration", Computer: "studio-mac", Href: "/x", Status: SessionCardWaiting}, "sc-p", SessionCardInline)
	for _, want := range []string{
		`<span data-session-card-title="" class="` + sessionCardInlineTitleClass + `">Billing migration</span>`,
		`<span class="` + sessionCardInlineComputerClass + `"><span data-session-card-computer="">studio-mac</span></span>`,
		`<span data-session-card-status="waiting" class="` + sessionCardInlineStatusClass + `">Waiting on you</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the pill lacks\n%s\nin\n%s", want, html)
		}
	}
}

// TestWaitingIsARingNotOnlyAColour: busy's and waiting's dots are close
// colours, so waiting's is a different shape — a hollow ring — and neither
// busy nor idle is one.
func TestWaitingIsARingNotOnlyAColour(t *testing.T) {
	if w := sessionCardDotClass[SessionCardWaiting]; !strings.Contains(" "+w+" ", " ring-2 ") || strings.Contains(w, "bg-") {
		t.Errorf("waiting's dot %q is not a hollow ring", w)
	}
	for _, st := range []string{SessionCardBusy, SessionCardIdle} {
		if strings.Contains(sessionCardDotClass[st], "ring-") {
			t.Errorf("%s's dot %q is a ring too", st, sessionCardDotClass[st])
		}
	}
}
