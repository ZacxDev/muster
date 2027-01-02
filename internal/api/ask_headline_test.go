package api

import (
	"context"
	"html"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// AN ASK'S SENDER LINE AND HEADLINE (ask_headline.go). Literal strings
// throughout: no expectation is derived from the function under test.
// ---------------------------------------------------------------------------

// senderRe is an Asks card's sender line text.
var senderRe = regexp.MustCompile(`data-ask-sender data-attention-title>([^<]*)</span>`)

// cardSender is the sender line card h draws ("" for none).
func cardSender(h string) string {
	m := senderRe.FindStringSubmatch(h)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}

// headingRe is the ask page's top-bar heading.
var headingRe = regexp.MustCompile(`<h1 class="[^"]*">([^<]*)</h1>`)

// TestOneSenderLineForThePushTheCardAndThePage: the title an ask's
// notification is sent under (pushTitleFor over its notification, exactly
// what goNotify sends), its Asks card's sender line and its page's heading
// are ONE text, for an agent, a builtin officer, a named mirrored session,
// and — with the owner's "Start notification titles with the tmux name" on —
// that session's codename-first title.
//
// RED at origin/main: the card's head was the session's name alone
// ("Billing migration", never "… asks") and the page's heading ignored the
// codename-first choice.
func TestOneSenderLineForThePushTheCardAndThePage(t *testing.T) {
	agentAsk := attention.Ask{ID: 31, Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "deploy-bot"}, Question: "Deploy now?", Status: attention.Open, CreatedAt: designNow}
	officerAsk := attention.Ask{ID: 32, Owner: 1, Asker: attention.Asker{System: true, Label: officerAskLabel("marketing:example")}, Question: "Post it?", Status: attention.Open, CreatedAt: designNow}
	sessionAsk := attention.Ask{ID: 33, Owner: 1, Asker: attention.Asker{MirrorHost: "ws", MirrorSession: focusSID, Label: "mango:1 @ ws"}, Question: "Which branch?", Status: attention.Open, CreatedAt: designNow}
	for _, c := range []struct {
		name  string
		a     attention.Ask
		first bool
		want  string
	}{
		{"an agent", agentAsk, false, "deploy-bot asks"},
		{"an agent, codename first on (it has no window)", agentAsk, true, "deploy-bot asks"},
		{"an officer", officerAsk, false, "Marketing officer (Example) asks"},
		{"a named mirrored session", sessionAsk, false, "Billing migration asks"},
		{"a named mirrored session, codename first", sessionAsk, true, "mango:1@ws · Billing migration asks"},
	} {
		s := codenameServer(t, false)
		prefs := s.ext.NotifyPrefs.(*memNotifyPrefs)
		if err := prefs.SetCodenameFirst(context.Background(), authz.OperatorUserID, c.first); err != nil {
			t.Fatal(err)
		}
		s.ext.Users, s.ext.Attention = stubUsers{}, openAsks{asks: []attention.Ask{c.a}}
		ctx := operatorCtx()
		// THE PUSH: the item as its push is built (askPushItem), titled by
		// the one rule goNotify sends (pushTitleFor), with this owner's choice.
		it := s.askPushItem(ctx, c.a)
		push := pushTitleFor(attentionNotification(it, false), c.first, "")
		// THE CARD: as the Asks page builds it (withAskBoxes reads the
		// reader's choice).
		items := []attentionItem{s.askPushItem(ctx, c.a)}
		s.withAskBoxes(ctx, items, true)
		card := cardSender(askFeedCardHTML(items[0], designNow))
		// THE PAGE.
		body := askPageBody(t, s, c.a, askPagePath(c.a.ID))
		m := headingRe.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("%s: no heading on the page", c.name)
		}
		page := html.UnescapeString(m[1])
		if push != c.want || card != c.want || page != c.want {
			t.Errorf("%s: push %q, card %q, page %q; want all %q", c.name, push, card, page, c.want)
		}
	}
}

// TestAnUnnamedWindowsSenderLineIsWordsOnScreen: a window with no human name
// is titled on the lock screen by its tmux address (a target the owner can
// type) — and called by its words on the card and the page (the top layer's
// rule: the address is the card's ⓘ). An invariant guard for the one
// substitution askSenderTitle makes.
func TestAnUnnamedWindowsSenderLineIsWordsOnScreen(t *testing.T) {
	a := whereAsks()[1] // 92: build:7 @ ws, no label, no name
	a.Status = attention.Open
	s := whereServer(t, a)
	ctx := s.attentionPrincipal(context.Background(), 1)
	it := s.askPushItem(ctx, a)
	if got := pushTitleFor(attentionNotification(it, false), false, ""); got != "tmux build:7 @ ws asks" {
		t.Errorf("the push title %q, want the address", got)
	}
	if got := askSenderTitle(it, false, ""); got != "build asks" {
		t.Errorf("the sender line %q, want the window's words", got)
	}
}

// TestALongSenderNameIsWholeOnScreenAndCutOnlyInThePush: the card's and the
// ask page's sender line carry the asker's name WHOLE however long (it wraps:
// no truncate class) — operator decision — while the push title, one lock
// screen line, cuts a name past 60 to 59 and "…". A name of 60 is whole in
// both.
//
// RED at the first push of #1276, which cut the name on the card too.
func TestALongSenderNameIsWholeOnScreenAndCutOnlyInThePush(t *testing.T) {
	sixty := strings.Repeat("n", 60)
	long := strings.Repeat("n", 100)
	for _, c := range []struct{ name, push, screen string }{
		{sixty, sixty + " asks", sixty + " asks"},
		{long, strings.Repeat("n", 59) + "… asks", long + " asks"},
	} {
		it := attentionItem{Key: "ask-5", Kind: attentionKindAsk, AskID: 5, Source: c.name, Text: "Go?", Since: designNow}
		if got := pushTitleFor(attentionNotification(it, false), false, ""); got != c.push {
			t.Errorf("%d runes: push title %q, want %q", len(c.name), got, c.push)
		}
		if got := cardSender(askFeedCardHTML(it, designNow)); got != c.screen {
			t.Errorf("%d runes: card %q, want %q", len(c.name), got, c.screen)
		}
	}
	a := attention.Ask{ID: 64, Owner: 1, Asker: attention.Asker{AgentID: 7, Label: long}, Question: "Go?", Status: attention.Open, CreatedAt: time.Now()}
	m := headingRe.FindStringSubmatch(askPageBody(t, whereServer(t, a), a, askPagePath(a.ID)))
	if m == nil || html.UnescapeString(m[1]) != long+" asks" {
		t.Errorf("the ask page's heading %v, want the whole name", m)
	}
	// A non-ask push (a held question) keeps its name as it always did.
	held := attentionItem{Kind: attentionKindQuestion, Source: long}
	if got := attentionPushTitle(held); got != long+heldPushTitleSuffix {
		t.Errorf("a held question's title %q: its name was not cut before", got)
	}
	if strings.Contains(ui.AskSenderClass, "truncate") || !strings.Contains(ui.AskSenderClass, "break-words") {
		t.Errorf("the sender line must wrap, never truncate: %q", ui.AskSenderClass)
	}
}

// askTeamUsers is a users store whose owner 5 is the team "platform".
type askTeamUsers struct{ stubUsers }

func (askTeamUsers) TeamPushTargets(_ context.Context, owner int64) (users.TeamPushTargets, error) {
	if owner == 5 {
		return users.TeamPushTargets{Team: true, Name: "platform", Notify: []int64{1}, Withdraw: []int64{1}}, nil
	}
	return users.TeamPushTargets{}, nil
}

// TestATeamAsksSenderLineCarriesTheTeamLikeItsPush: a team's ask's card says
// exactly what its push to a member says — "platform · deploy-bot asks", the
// prefix goNotify takes from teamPushRecipients — and the reader's own ask
// carries none.
//
// RED at the first push of #1276, whose card passed no prefix.
func TestATeamAsksSenderLineCarriesTheTeamLikeItsPush(t *testing.T) {
	s := whereServer(t)
	s.ext.Users = askTeamUsers{}
	ctx := operatorCtx()
	team := askItem(attention.Ask{ID: 71, Owner: 5, Asker: attention.Asker{AgentID: 7, Label: "deploy-bot"}, Question: "Go?", Status: attention.Open, CreatedAt: designNow})
	own := askItem(attention.Ask{ID: 72, Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "deploy-bot"}, Question: "Go?", Status: attention.Open, CreatedAt: designNow})
	_, prefix := s.teamPushRecipients(ctx, 5, push.EventAttention, 0, false)
	pushTitle := pushTitleFor(attentionNotification(team, false), false, prefix)
	items := []attentionItem{team, own}
	s.withAskSenders(ctx, items)
	if pushTitle != "platform · deploy-bot asks" || cardSender(askFeedCardHTML(items[0], designNow)) != pushTitle {
		t.Errorf("team: push %q, card %q", pushTitle, cardSender(askFeedCardHTML(items[0], designNow)))
	}
	if got := cardSender(askFeedCardHTML(items[1], designNow)); got != "deploy-bot asks" {
		t.Errorf("CONTROL: the reader's own ask: %q", got)
	}
}

// TestTheSenderLineCarriesItsKindsIcon: an officer's, an agent's, a
// session's and muster's own asks each draw their kind's icon, named for a
// screen reader.
func TestTheSenderLineCarriesItsKindsIcon(t *testing.T) {
	for _, c := range []struct {
		it   attentionItem
		kind string
	}{
		{askItem(attention.Ask{ID: 1, Asker: attention.Asker{System: true, Label: officerAskLabel("marketing:example")}, Question: "q"}), "officer"},
		{askItem(attention.Ask{ID: 2, Asker: attention.Asker{AgentID: 3, Label: "bot"}, Question: "q"}), "agent"},
		{attentionItem{Key: "ask-3", Kind: attentionKindAsk, AskID: 3, Source: "s", subject: focus.MirrorSubject(focusSID), Text: "q"}, "session"},
		{askItem(attention.Ask{ID: 4, Asker: attention.Asker{System: true, Label: "muster"}, Question: "q"}), "muster"},
	} {
		h := askFeedCardHTML(c.it, designNow)
		if !strings.Contains(h, `data-ask-sender-kind="`+c.kind+`"`) || !strings.Contains(h, `role="img" aria-label="`) {
			t.Errorf("%s: no named %s icon:\n%s", c.it.Key, c.kind, h)
		}
	}
}

// TestTheHeadlineOrder: the asker's headline wins; then muster's summary
// (marked as one); then the question itself when it fits a headline, else its
// first sentence. An officer item's subject KEY is never one.
func TestTheHeadlineOrder(t *testing.T) {
	long := "I found two buckets in the export job. Which one holds the nightly export, the old one or the new one we made last week?"
	for _, c := range []struct {
		name string
		it   attentionItem
		want string
		from string
	}{
		{"the asker's", attentionItem{Kind: attentionKindAsk, Text: long, headline: "Which bucket holds the export?", headlineSummary: "ignored"}, "Which bucket holds the export?", "asker"},
		{"an officer item's subject key is never one", attentionItem{Kind: attentionKindAsk, Text: long, Context: &attention.ItemContext{Subject: "plugin:8:reply-42"}}, "I found two buckets in the export job.", "question"},
		{"the summary", attentionItem{Kind: attentionKindAsk, Text: long, headlineSummary: "Pick the bucket for the nightly export"}, "Pick the bucket for the nightly export", "summary"},
		{"the first sentence", attentionItem{Kind: attentionKindAsk, Text: long}, "I found two buckets in the export job.", "question"},
		{"a question that fits", attentionItem{Kind: attentionKindAsk, Text: "Ship it\n\ntonight?"}, "Ship it tonight?", "question"},
		{"an escalation's subject is not its headline", attentionItem{Kind: attentionKindAsk, Text: "Post it?", Context: &attention.ItemContext{Subject: "plugin:8:posts", Escalated: true}}, "Post it?", "question"},
	} {
		h := askHeadlineHTML(c.it, ui.AskHeadlineClass)
		want := `data-ask-headline="` + c.from + `"`
		if !strings.Contains(h, want) || !strings.Contains(h, `data-ask-headline-text>`+c.want+`</span>`) {
			t.Errorf("%s: %s, want %q from %s", c.name, h, c.want, c.from)
		}
		if summary := strings.Contains(h, "data-ask-summary-pill>Summary<"); summary != (c.from == "summary") {
			t.Errorf("%s: marked as a summary %v", c.name, summary)
		}
	}
}

// TestASummaryIsEscapedAndCannotPassAsTheAskers: a summary carrying markup is
// drawn as text, and always marked "Summary".
func TestASummaryIsEscapedAndCannotPassAsTheAskers(t *testing.T) {
	it := attentionItem{Key: "ask-9", Kind: attentionKindAsk, AskID: 9, Source: "bot", Text: strings.Repeat("Long question words. ", 10),
		headlineSummary: `<img src=x onerror=alert(1)> "go"`, Since: designNow}
	h := askFeedCardHTML(it, designNow)
	if strings.Contains(h, "<img") {
		t.Fatalf("a raw tag reached the card:\n%s", h)
	}
	if !strings.Contains(h, `data-ask-headline="summary"><span class="`+ui.AskSummaryPillClass+`" data-ask-summary-pill>Summary</span><span class="ml-1.5" data-ask-headline-text>&lt;img src=x onerror=alert(1)&gt; &#34;go&#34;</span>`) {
		t.Errorf("the summary is not drawn escaped and marked:\n%s", h)
	}
	if got := firstLine(attentionPushBody(it)); got != `Summary: <img src=x onerror=alert(1)> "go"` {
		t.Errorf("the push's first line %q: a summary must say it is one", got)
	}
}

// TestAnAsksCardLeadsWithItsHeadlineAndItsExpandHoldsTheQuestion: a long
// question's card draws its headline, then its more region — whose first part
// is the full question, shown only expanded, the card's chevron controlling
// it — then its options: the list's "Read more" is the card's own expand
// (operator decision), so the card draws no button of its own for it. A
// question that is its own headline has nothing in the region.
func TestAnAsksCardLeadsWithItsHeadlineAndItsExpandHoldsTheQuestion(t *testing.T) {
	q := "I found two buckets in the export job. Which one holds the nightly export, the old one or the new one?"
	it := askItem(attention.Ask{ID: 61, Owner: 1, Asker: attention.Asker{AgentID: 3, Label: "importer"}, Question: q, Headline: "Which bucket holds the export?",
		Options: []string{"Old", "New"}, Status: attention.Open, CreatedAt: designNow})
	h := askFeedCardHTML(it, designNow)
	head, opts := strings.Index(h, `data-ask-headline="asker"`), strings.Index(h, `data-attention-option`)
	region := strings.Index(h, `<div id="ask-61-more" class="asks-more" data-asks-card-more>`)
	full := strings.Index(h, `data-ask-full-question data-attention-text>`+q+`</div>`)
	if head < 0 || region < head || full < region || opts < full {
		t.Fatalf("headline %d, more region %d, full question %d, options %d: want them in that order\n%s", head, region, full, opts, h)
	}
	if !strings.Contains(h, `aria-controls="ask-61-more"`) || strings.Count(h, "data-asks-toggle") != 1 {
		t.Errorf("the card's one toggle (its chevron) does not control the region holding the question:\n%s", h)
	}
	short := askItem(attention.Ask{ID: 62, Owner: 1, Asker: attention.Asker{AgentID: 3, Label: "importer"}, Question: "Ship it?", Status: attention.Open, CreatedAt: designNow})
	if h := askFeedCardHTML(short, designNow); strings.Contains(h, "data-ask-full-question") || !strings.Contains(h, `data-ask-headline-text>Ship it?</span>`) {
		t.Errorf("CONTROL: a question that is its own headline draws it again, or no headline:\n%s", h)
	}
}

// TestTheAskPagesReadMoreHoldsTheFullQuestion: the ask page leads with the
// headline, and its "Read more" disclosure (closed) holds the question as
// filed.
func TestTheAskPagesReadMoreHoldsTheFullQuestion(t *testing.T) {
	q := "I found two buckets.\n\nWhich one holds the **nightly** export, the old one or the new one we made last week?"
	a := attention.Ask{ID: 63, Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "Worker Seven"}, Question: q, Headline: "Which bucket holds the export?",
		Status: attention.Open, CreatedAt: time.Now()}
	body := askPageBody(t, whereServer(t, a), a, askPagePath(a.ID))
	d := regexp.MustCompile(`(?s)<details class="[^"]*" data-ask-read-more><summary class="[^"]*">Read more</summary>(.*?)</details>`).FindStringSubmatch(body)
	if d == nil {
		t.Fatalf("no closed Read more on the page:\n%s", body)
	}
	if !strings.Contains(d[1], "data-ask-question>") || !strings.Contains(d[1], "<strong>nightly</strong>") || !strings.Contains(d[1], "I found two buckets.") {
		t.Errorf("Read more does not hold the full question:\n%s", d[1])
	}
	if h := strings.Index(body, `data-ask-headline="asker"><span data-ask-headline-text>Which bucket holds the export?</span>`); h < 0 || h > strings.Index(body, "data-ask-read-more") {
		t.Errorf("the page does not lead with the headline")
	}
}

// TestAnAsksPushIsItsHeadlineItsOptionsThenItsQuestion pins whole bodies: the
// headline first, the options, then the question as one line; a question
// that is its own headline is not repeated.
func TestAnAsksPushIsItsHeadlineItsOptionsThenItsQuestion(t *testing.T) {
	for _, c := range []struct {
		name string
		it   attentionItem
		want string
	}{
		{"the asker's headline", attentionItem{Kind: attentionKindAsk, Source: "importer", headline: "Which bucket?", Text: "I found two buckets.\nWhich one holds the export?", Options: []string{"Old", "New"}},
			"Which bucket?\nOptions: Old · New\nI found two buckets. Which one holds the export?"},
		{"its own headline", attentionItem{Kind: attentionKindAsk, Source: "importer", Text: "Ship it tonight?", Options: []string{"Yes", "No"}},
			"Ship it tonight?\nOptions: Yes · No"},
		{"a summary", attentionItem{Kind: attentionKindAsk, Source: "importer", headlineSummary: "Pick the export bucket", Text: "I found two buckets.\nWhich one holds the export?"},
			"Summary: Pick the export bucket\nI found two buckets. Which one holds the export?"},
		{"a secret is redacted before the headline is cut", attentionItem{Kind: attentionKindAsk, Source: "ci", Text: "Use ghp_0123abcd9 for the mirror?"},
			"Use «redacted» for the mirror?"},
	} {
		if got := attentionPushBody(c.it); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// A token straddling the headline's cut (rune 79): cut first, its start
	// ("ghp_0") would no longer be a token the scan knows, and would be sent.
	straddle := attentionItem{Kind: attentionKindAsk, Source: "ci", Text: strings.Repeat("a ", 37) + "ghp_0123abcd9 and then a few more words to go past eighty"}
	if got := attentionPushBody(straddle); strings.Contains(got, "ghp_") || !strings.HasPrefix(got, strings.Repeat("a ", 37)+"«reda…\n") {
		t.Errorf("a token at the headline's cut: %q", got)
	}
}

// TestFirstSentence pins the fallback headline.
func TestFirstSentence(t *testing.T) {
	for in, want := range map[string]string{
		"Ship it?": "Ship it?",
		"Use the e.g. form. It is longer than eighty characters altogether, so it must be cut down": "Use the e.g. form.",
		strings.Repeat("word ", 30): strings.Repeat("word ", 16)[:79] + "…",
		"":                          "",
		"**Bold** heading line":     "Bold heading line",
	} {
		if got := firstSentence(in); got != want {
			t.Errorf("firstSentence(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAskNeedsSummary: only an open question to its owner with no headline of
// any kind, longer than a headline, is summarised.
func TestAskNeedsSummary(t *testing.T) {
	long := strings.Repeat("A long question with many words. ", 4)
	base := attention.Ask{ID: 1, Owner: 1, Question: long, Status: attention.Open}
	if !askNeedsSummary(base) {
		t.Fatal("CONTROL: a long open ask with no headline is not summarised")
	}
	for name, mut := range map[string]func(*attention.Ask){
		"an asker's headline":  func(a *attention.Ask) { a.Headline = "h" },
		"a summary already":    func(a *attention.Ask) { a.HeadlineSummary = "h" },
		"a short question":     func(a *attention.Ask) { a.Question = "Ship it?" },
		"a notice":             func(a *attention.Ask) { a.Kind = attention.KindNotice },
		"to the chief":         func(a *attention.Ask) { a.ToChief = true },
		"settled":              func(a *attention.Ask) { a.Status = attention.Answered },
		"a step-up card":       func(a *attention.Ask) { a.StepUp = &attention.StepUpCard{Title: "Post?"} },
		"no owner (a fixture)": func(a *attention.Ask) { a.Owner = 0 },
	} {
		a := base
		mut(&a)
		if askNeedsSummary(a) {
			t.Errorf("%s: summarised", name)
		}
	}
}

// TestEveryMusterAskToolTakesAHeadline: attention_ask (uploads on and off)
// lists `headline` as REQUIRED, one line of at most 80 characters; a builtin
// officer's officer_ask_person takes its headline as the ask contract's
// REQUIRED `decision`, bounded the same (headline stays as its older name).
// (A call without one is still filed:
// TestAMissingHeadlineFallsBackThenTheSummaryArrivesMarked.)
func TestEveryMusterAskToolTakesAHeadline(t *testing.T) {
	var defs []agents.ToolDef
	for _, files := range []bool{true, false} {
		for _, d := range attentionToolDefs(files) {
			if d.Name == attentionAskTool {
				defs = append(defs, d)
			}
		}
	}
	defs = append(defs, builtinToolDef(officers.Officer{}, agents.ToolDef{Name: officers.ToolAskPerson}))
	if len(defs) != 3 {
		t.Fatalf("CONTROL: %d ask tools found, want 3", len(defs))
	}
	for _, d := range defs {
		props, _ := d.Parameters["properties"].(map[string]any)
		key := "headline"
		if d.Name == officers.ToolAskPerson {
			key = "decision"
		}
		h, _ := props[key].(map[string]any)
		req, _ := d.Parameters["required"].([]string)
		if h == nil || h["maxLength"] != attention.MaxHeadlineRunes || !slicesContains(req, key) {
			t.Errorf("%s: %s %v, required %v", d.Name, key, h, req)
		}
	}
}
