package api

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// WHERE AN ASK CAME FROM (ask_source.go): the source row's chips, the officer
// work chips and their popovers, and Details no longer naming an item a chip
// already shows. Every expected string is written out here, never built from
// the code under test.
// ---------------------------------------------------------------------------

// workItem is an officer item as ItemRefOf reads it.
func workItem(id int64, kind, status, outcome, first string) builtin.ItemRef {
	return builtin.ItemRef{ID: id, OwnerID: 1, Officer: "marketing:example", Kind: kind, SubjectKey: "plugin:8:" + kind,
		Status: status, Outcome: outcome, FirstLine: first}
}

// TestTwoWorkItemsReadAsWhatEachWorkIs: two items of plugin kinds — which
// the old card titled alike, "A note from its plugin", over the same "For
// Marketing officer (Example)" — are now two different chips, each opening a
// popover that says what the work actually is (its first line), whose, its
// state in words and a link to the officer's Activity tab; the ids only
// behind the popover's ⓘ.
func TestTwoWorkItemsReadAsWhatEachWorkIs(t *testing.T) {
	plan := itemRefCardOf(workItem(796, "plugin.plan", "waiting", "", "Plan cairn 2026-12-03: angle-honest-reads (x thread)"), 1)
	note := itemRefCardOf(workItem(748, "plugin.note", "open", "", "Reply to the launch thread"), 1)
	plan.Kind, note.Kind = "item", "item"
	row := askSourceRowHTML(askSourceChips(attentionItem{Key: "ask-1365"}, "", askCardSourceAttrs), "")
	if row != "" {
		t.Fatalf("an ask with no source draws a row: %s", row)
	}
	row = askSourceRowHTML(askSourceChips(attentionItem{Key: "ask-1365", refCards: []askRefCard{plan, note}}, "", askCardSourceAttrs), "")
	for _, want := range []string{
		`aria-controls="ask-1365-work-0"`,
		`<span class="inline-flex min-w-0 max-w-full" data-ask-work-item onpointerenter="`,
		`data-ask-work-chip onclick="`,
		`>Plan · waiting</button><div id="ask-1365-work-0" popover="auto" role="dialog"`,
		`data-ask-work-line>Plan cairn 2026-12-03: angle-honest-reads (x thread)</p>`,
		`data-ask-work-for>For Marketing officer (Example)</p>`,
		`data-ask-work-state>Waiting on an answer</p>`,
		`<a href="/officers/marketing:example?tab=activity#officer-timeline" class=`,
		`data-ask-work-link>See it on the officer&#39;s page</a>`,
		`>Note · queued</button><div id="ask-1365-work-1" popover="auto"`,
		`data-ask-work-line>Reply to the launch thread</p>`,
		`data-ask-work-state>In the queue</p>`,
		`data-info-code="">officer marketing:example · item 796 · plugin.plan · plugin:8:plugin.plan</code>`,
	} {
		if !strings.Contains(row, want) {
			t.Errorf("the row lacks %q:\n%s", want, row)
		}
	}
	if strings.Contains(row, "A note from its plugin") {
		t.Errorf("a chip with a first line still says its kind's words:\n%s", row)
	}
	// 🔴 No id on the top layer: the chips' words and the popovers' lines.
	top := regexp.MustCompile(`data-ask-work-(?:chip(?: data-ask-work-final)? onclick="[^"]*">[^<]*|line>[^<]*|for>[^<]*|state>[^<]*)`).FindAllString(row, -1)
	if len(top) != 8 {
		t.Fatalf("CONTROL: %d top-layer pieces found, want 8 (2 chips × chip, line, for, state): %v", len(top), top)
	}
	for _, s := range top {
		if strings.Contains(s, "796") || strings.Contains(s, "748") || strings.Contains(s, "plugin.") || strings.Contains(s, "marketing:example") {
			t.Errorf("an id on the top layer: %q", s)
		}
	}
}

// TestAWorkChipSaysItsFinalStateAndItsBounds: a done item's chip is marked
// final and its popover says it has already happened; a team's item links to
// the team's officer page; a first line is one escaped line of at most 140
// runes; an item with no content of its own falls back to its kind's words.
func TestAWorkChipSaysItsFinalStateAndItsBounds(t *testing.T) {
	for _, c := range []struct {
		name  string
		it    builtin.ItemRef
		chip  string
		state string
		final bool
	}{
		{"done", workItem(9, "plugin.note", "done", "done", "x"), ">Note · done</button>", `data-ask-work-state><strong>This has already happened: </strong>Finished — done</p>`, true},
		{"no action", workItem(9, "plugin.reply", "done", "no_action", "x"), ">Reply · nothing to do</button>", `data-ask-work-state><strong>This has already happened: </strong>Finished — nothing to do</p>`, true},
		{"handed over", workItem(9, "manual.run", "escalated", "escalated", "x"), ">Run · handed to you</button>", `data-ask-work-state>Handed to you</p>`, false},
		{"working", workItem(9, "scheduled.pass", "claimed", "", "x"), ">Scheduled pass · in progress</button>", `data-ask-work-state>Being worked on</p>`, false},
		{"unknown kind", workItem(9, "custom.thing", "open", "", "x"), ">Work · queued</button>", `data-ask-work-state>In the queue</p>`, false},
	} {
		card := itemRefCardOf(c.it, 1)
		card.Kind = "item"
		h := askWorkChipHTML("k", card)
		if !strings.Contains(h, c.chip) || !strings.Contains(h, c.state) || strings.Contains(h, "data-ask-work-final") != c.final {
			t.Errorf("%s: want chip %q, state %q, final %v:\n%s", c.name, c.chip, c.state, c.final, h)
		}
	}
	team := itemRefCardOf(builtin.ItemRef{ID: 3, OwnerID: 50, Officer: "product:acme", Kind: "plugin.plan", Status: "open"}, 1)
	if team.Href != "/officers/product:acme?owner=50&tab=activity#officer-timeline" {
		t.Errorf("a team's item links to %q", team.Href)
	}
	long := strings.Repeat("é", 300)
	bounded := itemRefCardOf(workItem(4, "plugin.plan", "open", "", "**Plan** <b>A</b> & \u202eB "+long), 1)
	if n := utf8.RuneCountInString(bounded.Lead); n != 140 || !strings.HasPrefix(bounded.Lead, "Plan A & \uFFFDB ééé") || !strings.HasSuffix(bounded.Lead, "é…") {
		t.Errorf("the first line is %d runes (%q); want it plain, its bidi override made visible (U+FFFD), cut to 140", n, bounded.Lead)
	}
	if h := askWorkChipHTML("k", bounded); !strings.Contains(h, "data-ask-work-line>Plan A &amp; \uFFFDB ééé") {
		t.Errorf("the first line is not escaped:\n%s", h)
	}
	if h := askWorkChipHTML("k", itemRefCardOf(workItem(5, "plugin.plan", "open", "", ""), 1)); !strings.Contains(h, "data-ask-work-line>A note from its plugin</p>") {
		t.Errorf("an item with no content does not fall back to its kind's words:\n%s", h)
	}
}

// sourceItem is an officer's ask with every source the row can link.
func sourceItem() attentionItem {
	at := time.Unix(1_700_000_000, 0)
	a := attention.Ask{ID: 1365, Owner: 1, Asker: attention.Asker{System: true, Label: officerAskLabel("marketing:example")},
		Question: "Post the thread?", Options: []string{"Post it", "Leave it"}, Status: attention.Open, CreatedAt: at, TaskID: 42,
		Context: &attention.ItemContext{Officer: "marketing:example", ItemID: 796, Kind: "plugin.plan", Subject: "plugin:8:plan",
			Source: &attention.SourceMessage{Plugin: "p", MessageID: 3, Body: "RAW SOURCE BODY"}}}
	it := askItem(a)
	it.sessionLink = "/agents/deploy-bot"
	it.officerPage = "/officers/marketing:example"
	it.aboutSession = "/mirror/view?host=atlas&session=fern&window=%401"
	it.followsAsk = 1362
	card := itemRefCardOf(workItem(796, "plugin.plan", "waiting", "", "Plan cairn"), 1)
	card.Kind = "item"
	it.refCards = []askRefCard{card, {Kind: "draft", Title: "Post on X", State: "Sent", Final: true}}
	return it
}

// TestTheSourceRowLinksWhereTheAskCameFrom: on the Asks feed's card and the
// card drawn with a return — the morning report's and an officer page's
// Needs you (attentionItemHTML; its head is the session's link already) — the
// row
// right under who links the session, the task,
// the officer's page, the session a proposal is about, the earlier ask and
// the work — each once (the footer no longer draws View in session or the
// task); an ask with none of them draws no row.
func TestTheSourceRowLinksWhereTheAskCameFrom(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	chips := []string{
		`<a href="/agents/deploy-bot" class="`,
		`data-asks-view-session>View in session</a>`,
		`<a href="/tasks/42" class="`, `data-asks-task>Open task #42</a>`,
		`<a href="/officers/marketing:example" class="`, `data-ask-officer-page>Officer&#39;s page</a>`,
		`<a href="/mirror/view?host=atlas&amp;session=fern&amp;window=%401" class="`, `data-ask-about-session>Session it is about</a>`,
		`<a href="/attention/asks/1362" class="`, `data-ask-follows>Follows ask #1362</a>`,
		`>Plan · waiting</button>`,
	}
	rowRe := regexp.MustCompile(`(?s)<div class="[^"]*" data-ask-part="source" data-asks-controls>.*?</button><div id="ask-1365-work-0"`)
	for face, h := range map[string]string{
		"feed card":                       askFeedCardHTML(sourceItem(), now),
		"morning report / Needs-you card": attentionItemHTML(sourceItem(), now, "/s/x"),
	} {
		row := rowRe.FindString(h)
		if row == "" {
			t.Fatalf("%s: no source row:\n%s", face, h)
		}
		want := chips
		if face == "morning report / Needs-you card" {
			// Its head IS the link to the session (attentionHeadHTML): no
			// second "View in session" in its row.
			want = chips[2:]
			if !strings.Contains(h, `<a href="/agents/deploy-bot" class="`+ui.AsksHeadLinkClass+` flex-1" data-attention-session>`) || strings.Contains(h, "View in session") {
				t.Errorf("%s: the head is not the session's link, or the row says View in session too:\n%s", face, h)
			}
		}
		last := -1
		for _, c := range want {
			i := strings.Index(row, c)
			if i < 0 || i < last {
				t.Errorf("%s: the row lacks %q, or has it out of order:\n%s", face, c, row)
				continue
			}
			last = i
			if strings.Count(h, c) != 1 {
				t.Errorf("%s: %q is drawn %d times, want once", face, c, strings.Count(h, c))
			}
		}
		// Right under who: before the question.
		if strings.Index(h, `data-ask-part="source"`) > strings.Index(h, `data-attention-text`) {
			t.Errorf("%s: the source row is not above the question", face)
		}
		if strings.Contains(h, "data-asks-footer") && regexp.MustCompile(`(?s)data-asks-footer>[^\n]*<a `).MatchString(h) {
			t.Errorf("%s: the footer still draws links:\n%s", face, h)
		}
		// The draft stays a card (it shows real content); the item does not.
		if !strings.Contains(h, `data-ask-ref="draft"`) || strings.Contains(h, `data-ask-ref="item"`) {
			t.Errorf("%s: want the draft as a card and the item as a chip only:\n%s", face, h)
		}
	}
	bare := askItem(attention.Ask{ID: 7, Owner: 1, Asker: attention.Asker{AgentID: 3, Label: "w"}, Question: "Which?", Status: attention.Open})
	for face, h := range map[string]string{"feed card": askFeedCardHTML(bare, now), "morning report / Needs-you card": attentionItemHTML(bare, now, "/s/x")} {
		if strings.Contains(h, `data-ask-part="source"`) {
			t.Errorf("%s: an ask with no source draws a source row:\n%s", face, h)
		}
	}
}

// TestAnItemShownAsAChipIsNotRepeatedInDetails: the officer item an ask was
// raised from, when it is also one of its work chips, is not named again in
// the folded Details — only the outside message stays; an item that is NOT a
// chip keeps its line; and with no message either, there is no Details.
func TestAnItemShownAsAChipIsNotRepeatedInDetails(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	details := regexp.MustCompile(`(?s)<details[^>]*data-ask-part="details"[^>]*>.*?</details>`)
	chip := sourceItem()
	d := details.FindString(askFeedCardHTML(chip, now))
	if !strings.Contains(d, "data-officer-source-body>RAW SOURCE BODY</pre>") || strings.Contains(d, "data-officer-context-item") {
		t.Errorf("the chip's item: want its message in Details and no item line:\n%s", d)
	}
	other := sourceItem()
	other.refCards[0].ItemID = 999
	if d := details.FindString(askFeedCardHTML(other, now)); !strings.Contains(d, `data-officer-context-item>Officer marketing:example · item 796 · plugin.plan · plugin:8:plan</p>`) {
		t.Errorf("an item that is no chip lost its Details line:\n%s", d)
	}
	bare := sourceItem()
	bare.Context.Source = nil
	if h := askFeedCardHTML(bare, now); strings.Contains(h, `data-ask-part="details"`) {
		t.Errorf("Details with nothing left in it:\n%s", details.FindString(h))
	}
}

// TestTheAskPageDrawsItsSourceRowAfterWho: the ask's own page draws the same
// row under its head — View in session and the task, with the markers the
// page's links always carried — and no footer of links.
func TestTheAskPageDrawsItsSourceRowAfterWho(t *testing.T) {
	a := attention.Ask{ID: 94, Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "Worker Seven"}, Question: "Which branch?", CreatedAt: time.Now(), TaskID: 12,
		Status: attention.Open}
	s := whereServer(t, a)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", askPagePath(a.ID), nil).WithContext(s.attentionPrincipal(context.Background(), 1))
	s.renderAskPage(rec, r, a)
	body := rec.Body.String()
	row := regexp.MustCompile(`(?s)<div class="[^"]*" data-ask-part="source" data-asks-controls>(.*?)</div>\n`).FindStringSubmatch(body)
	if row == nil {
		t.Fatalf("the ask page draws no source row:\n%s", body)
	}
	if !strings.Contains(row[1], `data-ask-task>Open task #12</a>`) || !strings.Contains(row[1], `<a href="/tasks/12" class="`) {
		t.Errorf("the row lacks the task:\n%s", row[1])
	}
	if strings.Count(body, "Open task #12") != 1 || strings.Contains(body, "data-asks-footer") {
		t.Errorf("the task is drawn twice, or the footer of links is still there")
	}
	if strings.Index(body, `data-ask-part="source"`) > strings.Index(body, `data-ask-question`) {
		t.Errorf("the source row is not above the question")
	}
}

// TestAnAsksWorkIsReadRaisedFromItemFirst: the refs an ask's cards and chips
// are read from put the item it was raised from first among the items —
// added when the ask does not reference it, moved (never repeated) when it
// does — and leave an ask with no item context's refs as they are.
func TestAnAsksWorkIsReadRaisedFromItemFirst(t *testing.T) {
	own := &attention.ItemContext{Officer: "marketing:example", ItemID: 796}
	draft, post := askref.Ref{Kind: "draft", ID: 5}, askref.Ref{Kind: "post", URL: "https://x.com/i/web/status/12345"}
	for _, c := range []struct {
		name string
		refs []askref.Ref
		ctx  *attention.ItemContext
		want []askref.Ref
	}{
		{"not referenced", []askref.Ref{draft, {Kind: "item", ID: 748}}, own, []askref.Ref{{Kind: "item", ID: 796}, draft, {Kind: "item", ID: 748}}},
		{"referenced last", []askref.Ref{{Kind: "item", ID: 748}, post, {Kind: "item", ID: 796}}, own, []askref.Ref{{Kind: "item", ID: 796}, {Kind: "item", ID: 748}, post}},
		{"no refs", nil, own, []askref.Ref{{Kind: "item", ID: 796}}},
		{"no item context", []askref.Ref{draft, {Kind: "item", ID: 748}}, nil, []askref.Ref{draft, {Kind: "item", ID: 748}}},
		{"a draft with the item's id", []askref.Ref{{Kind: "draft", ID: 796}}, own, []askref.Ref{{Kind: "item", ID: 796}, {Kind: "draft", ID: 796}}},
	} {
		if got := askReadRefs(c.refs, c.ctx); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// followsFake is an Attention store whose FollowedAsks answers got.
type followsFake struct {
	openAsks
	got map[int64]attention.FollowedAsk
}

func (f followsFake) FollowedAsks(context.Context, []int64) (map[int64]attention.FollowedAsk, error) {
	return f.got, nil
}

// TestAnAsksFollowsChipNeedsTheEarlierAsksPage: the "Follows ask #N" chip
// links B's page only where the reader may open it, judged on B's OWN row
// (askHasPage: B's owner, B's to_chief) — never on the ask it is drawn on.
// The store's rule keeps B to A's owner; this is the render's own check, so a
// store that ever named another owner's ask (or a question to the chief)
// still links nothing.
func TestAnAsksFollowsChipNeedsTheEarlierAsksPage(t *testing.T) {
	for _, c := range []struct {
		name string
		b    attention.FollowedAsk
		want int64
	}{
		{"the reader's own", attention.FollowedAsk{ID: 1362, Owner: 1}, 1362},
		{"another owner's", attention.FollowedAsk{ID: 1362, Owner: 50}, 0},
		{"a question to the chief", attention.FollowedAsk{ID: 1362, Owner: 1, ToChief: true}, 0},
	} {
		s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
		s.UseExtensions(Extensions{Users: stubUsers{}, Attention: followsFake{got: map[int64]attention.FollowedAsk{1365: c.b}}})
		items := []attentionItem{askItem(attention.Ask{ID: 1365, Owner: 1, Asker: attention.Asker{System: true, Label: officerAskLabel("marketing:example")},
			Question: "Post it?", Status: attention.Open, Context: &attention.ItemContext{Officer: "marketing:example", ItemID: 796}})}
		s.withAskSources(s.attentionPrincipal(context.Background(), 1), items, true)
		if items[0].followsAsk != c.want {
			t.Errorf("%s: follows %d, want %d", c.name, items[0].followsAsk, c.want)
		}
	}
}
