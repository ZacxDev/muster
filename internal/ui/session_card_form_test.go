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
	} {
		html := markdownHTMLWith(c.src, fleetFixture())
		if html != c.want {
			t.Errorf("%s: drew\n%s\nwant\n%s", c.name, html, c.want)
		}
	}
}
