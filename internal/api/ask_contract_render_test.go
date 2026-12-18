package api

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// contractDeadline is the fixtures' deadline; contractFirstShown when their
// officer's first contract ask was shown (its defaults apply 14 days on).
var (
	contractDeadline   = time.Date(2001, 2, 3, 16, 5, 0, 0, time.UTC)
	contractFirstShown = contractDeadline.Add(-20 * 24 * time.Hour)
)

// contractItem is an officer's decision ask that met the contract, as the
// card draws it: its recommended option is the SECOND the officer gave, its
// no-answer default the FIRST, and its defaults already apply.
func contractItem() attentionItem {
	opts := []string{"Drop it", "Retry tonight", "Ask the venue"}
	from, _ := officers.NoAnswerDefaultFrom(nil, contractFirstShown)
	return attentionItem{Kind: attentionKindAsk, Key: "ask-7", AskID: 7, Text: "The refusal named a timeout.", headline: "Retry the refused recap?",
		Options: opts, Why: &attention.AskWhy{Text: "Today's slot closes at nine."},
		ask: &attention.Ask{ID: 7, Owner: 1, ExpiresAt: contractDeadline, Options: opts, Contract: &attention.Contract{
			Kind: "decision", Recommend: "Retry tonight", RecommendWhy: "The refusal was a timeout.", OnExpiry: "Drop it", IfNoAnswer: "A late recap reads stale.",
			OptionEffects: []string{"The recap is closed unsent.", "I file it again at eight.", "I write to the venue first."}, DefaultFrom: from}}}
}

// legacyItem is the same ask from before the contract.
func legacyItem() attentionItem {
	it := contractItem()
	it.ask = &attention.Ask{ID: 7, Owner: 1, ExpiresAt: contractDeadline, Options: it.Options}
	return it
}

var optionButtonRE = regexp.MustCompile(`<button type="submit" name="option" value="([^"]*)"[^>]*>`)

// optionOrder is the option buttons' values, in the order drawn.
func optionOrder(html string) string {
	var order []string
	for _, m := range optionButtonRE.FindAllStringSubmatch(html, -1) {
		order = append(order, m[1])
	}
	return strings.Join(order, "|")
}

// TestAContractAskMarksItsRecommendation: the card keeps the officer's
// option order and marks the recommended one (data-ask-recommended on exactly
// that button, with its badge); under the options the badge's REASON alone
// (no option named again), the no-answer line naming the default option, and
// each option's effect behind Read more — in that order.
func TestAContractAskMarksItsRecommendation(t *testing.T) {
	got := askAnswerFormHTML(contractItem(), "7", askFormPlace{})
	if o := optionOrder(got); o != "Drop it|Retry tonight|Ask the venue" {
		t.Fatalf("options drawn %q; want the officer's order", o)
	}
	if n := strings.Count(got, "data-ask-recommended>"); n != 1 ||
		!regexp.MustCompile(`value="Retry tonight"[^>]*data-ask-recommended>Retry tonight <span[^>]*data-ask-recommended-badge>Recommended</span>`).MatchString(got) {
		t.Fatalf("the recommended mark (%d):\n%s", n, got)
	}
	for _, want := range []string{
		`<p class="break-words text-sm text-fg" data-ask-recommend><span class="inline-flex rounded bg-accent/15 px-1.5 py-0.5 align-middle text-xs font-semibold text-fg" data-ask-recommended-badge>Recommended</span> The refusal was a timeout.</p>`,
		`<p class="break-words text-xs text-fg2" data-ask-no-answer><span class="font-semibold">If no answer:</span> <span data-ask-default>Drop it</span> — A late recap reads stale.</p>`,
		`<dt class="font-semibold text-fg">Drop it</dt><dd class="mb-1 text-fg2" data-ask-effect>The recap is closed unsent.</dd>` +
			`<dt class="font-semibold text-fg">Retry tonight</dt><dd class="mb-1 text-fg2" data-ask-effect>I file it again at eight.</dd>` +
			`<dt class="font-semibold text-fg">Ask the venue</dt><dd class="mb-1 text-fg2" data-ask-effect>I write to the venue first.</dd>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the card lacks\n%s\nin\n%s", want, got)
		}
	}
	opts, rec, noAns, more := strings.Index(got, `role="group"`), strings.Index(got, "data-ask-recommend>"), strings.Index(got, "data-ask-no-answer"), strings.Index(got, "data-ask-read-more")
	if !(opts >= 0 && opts < rec && rec < noAns && noAns < more) {
		t.Fatalf("order: options %d, recommend %d, no answer %d, read more %d", opts, rec, noAns, more)
	}
	if !strings.Contains(asksCardContextInner(contractItem(), contractDeadline), `data-ask-why-now><span class="font-semibold">Why now:</span> `) {
		t.Fatalf("why slot: %s", asksCardContextInner(contractItem(), contractDeadline))
	}
}

// TestTheShownDefaultIsTheAppliedOne: the option the card shows as "If no
// answer" is exactly the one expiry settles the ask with
// (officers.PlanAskExpiry); while the officer's defaults are shown only
// (the ask expires on day 13) the card says from when it applies and expiry
// does not apply it; from day 14 it does, and the card says nothing more; an
// override off says it is not applied.
func TestTheShownDefaultIsTheAppliedOne(t *testing.T) {
	c, probs := officers.CheckAskContract(officers.AskContractInput{Kind: "decision", Decision: "Retry the refused recap?", WhyNow: "Today's slot closes at nine.",
		Options:   []officers.AskOption{{Label: "Drop it", Effect: "The recap is closed unsent."}, {Label: "Retry tonight", Effect: "I file it again at eight."}},
		Recommend: "Retry tonight", RecommendWhy: "The refusal was a timeout.", OnExpiry: "Drop it"})
	if len(probs) != 0 {
		t.Fatal(probs)
	}
	off := false
	for _, tc := range []struct {
		name     string
		override *bool
		expires  time.Duration // after the first contract ask was shown
		pending  string
		applies  bool
	}{
		{"day 13", nil, 13*24*time.Hour + 23*time.Hour, "(applies after", false},
		{"day 14", nil, 14 * 24 * time.Hour, "", true},
		{"forced off", &off, 30 * 24 * time.Hour, "(not applied: it comes back to you)", false},
	} {
		expires := contractFirstShown.Add(tc.expires)
		from, never := officers.NoAnswerDefaultFrom(tc.override, contractFirstShown)
		ac := attentionContract(&c)
		ac.DefaultFrom, ac.DefaultNever = from, never
		it := attentionItem{Kind: attentionKindAsk, AskID: 9, headline: c.Decision, Options: c.Labels(), Why: &attention.AskWhy{Text: c.WhyNow},
			ask: &attention.Ask{ID: 9, ExpiresAt: expires, Options: c.Labels(), Contract: ac}}
		card := askAnswerFormHTML(it, "9", askFormPlace{})
		shown := regexp.MustCompile(`<span data-ask-default>([^<]*)</span>`).FindStringSubmatch(card)
		plan := officers.PlanAskExpiry(&c, c.Decision, c.Labels(), false, officers.NoAnswerDefaultApplies(tc.override, contractFirstShown, expires), expires)
		if shown == nil || shown[1] != c.DefaultOption() {
			t.Fatalf("%s: the card shows %v; want %q", tc.name, shown, c.DefaultOption())
		}
		if (plan.Action == officers.AskExpiryApply) != tc.applies || (tc.applies && plan.Answer != shown[1]) {
			t.Errorf("%s: expiry %+v; the card shows %q (applies %t)", tc.name, plan, shown[1], tc.applies)
		}
		if tc.pending == "" && strings.Contains(card, "data-ask-default-pending") || tc.pending != "" && !strings.Contains(card, tc.pending) {
			t.Errorf("%s: pending note (want %q):\n%s", tc.name, tc.pending, card)
		}
	}
}

// TestAnOpinionAskSaysWhatItIsFor: an opinion draws "Used for:" and its
// if_no_answer by the deadline, no recommendation, no badge.
func TestAnOpinionAskSaysWhatItIsFor(t *testing.T) {
	it := contractItem()
	it.ask.Contract = &attention.Contract{Kind: "opinion", UsedFor: "Whether I draft a reply for you.", IfNoAnswer: "I leave it."}
	got := askAnswerFormHTML(it, "7", askFormPlace{})
	if !strings.Contains(got, `data-ask-used-for><span class="font-semibold">Used for:</span> Whether I draft a reply for you.</p>`) ||
		!strings.Contains(got, `data-ask-no-answer>If no answer by <time datetime="2001-02-03T16:05:00Z">Feb 3, 16:05 UTC</time>: I leave it.</p>`) ||
		strings.Contains(got, "data-ask-recommend") || strings.Contains(got, "data-ask-read-more") {
		t.Fatalf("opinion card:\n%s", got)
	}
}

// TestALegacyAskIsDrawnAsBefore: the same ask with no contract keeps the
// asker's order and none of the contract's marks, lines or "Why now".
func TestALegacyAskIsDrawnAsBefore(t *testing.T) {
	got := askAnswerFormHTML(legacyItem(), "7", askFormPlace{})
	if o := optionOrder(got); o != "Drop it|Retry tonight|Ask the venue" {
		t.Fatalf("legacy order %q", o)
	}
	for _, bad := range []string{"data-ask-recommended", "data-ask-contract", "data-ask-no-answer", "data-ask-read-more", "Recommended"} {
		if strings.Contains(got, bad) {
			t.Errorf("a legacy ask carries %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, `<button type="submit" name="option" value="Drop it" class="`) || !strings.Contains(got, `data-attention-option>Drop it</button>`) {
		t.Fatalf("legacy button shape:\n%s", got)
	}
	if w := asksCardContextInner(legacyItem(), contractDeadline); strings.Contains(w, "Why now") || !strings.Contains(w, `<span class="font-semibold">Why:</span>`) {
		t.Fatalf("legacy why: %s", w)
	}
}

// TestAContractAsksPushLeadsWithItsDecision: the push body is the decision
// line, the recommendation, the options in the officer's order and the
// default taken with no answer — pinned whole; an opinion says what it is
// for; a legacy ask's push is unchanged (no Rec, no No answer).
func TestAContractAsksPushLeadsWithItsDecision(t *testing.T) {
	it := contractItem()
	it.Text = it.headline // nothing more to say than the headline
	got := attentionPushBody(it)
	want := "Retry the refused recap?\nRec: Retry tonight\nOptions: Drop it · Retry tonight · Ask the venue\nNo answer: Drop it"
	if got != want {
		t.Fatalf("push body:\n%q\nwant\n%q", got, want)
	}
	op := contractItem()
	op.Text = op.headline
	op.ask.Contract = &attention.Contract{Kind: "opinion", UsedFor: "Whether I reply.", IfNoAnswer: "I leave it."}
	if got := attentionPushBody(op); !strings.Contains(got, "\nFor: Whether I reply.\n") || strings.Contains(got, "Rec:") || !strings.HasSuffix(got, "\nNo answer: I leave it.") {
		t.Fatalf("opinion push: %q", got)
	}
	lg := legacyItem()
	lg.Text = lg.headline
	if got := attentionPushBody(lg); got != "Retry the refused recap?\nOptions: Drop it · Retry tonight · Ask the venue" {
		t.Fatalf("legacy push: %q", got)
	}
}

// TestAnItemChipLinksTheItemItself: an item chip links THE item on its
// officer's page — the Activity page starting just after the time the
// timeline files it under (ActivityAt), at its own entry — and the timeline
// entry carries that anchor; an open item, which the timeline does not list,
// links the timeline.
func TestAnItemChipLinksTheItemItself(t *testing.T) {
	at := time.Date(2001, 2, 3, 10, 0, 0, 0, time.UTC)
	c := itemRefCardOf(builtin.ItemRef{ID: 740, OwnerID: 1, Officer: "content:main", Kind: "plugin.note", Status: "escalated", Outcome: "escalated",
		UpdatedAt: at.Add(time.Hour), ActivityAt: at}, 1)
	if want := "/officers/content:main?activity_before=2001-02-03T10%3A00%3A00.000001Z&tab=activity#item-740"; c.Href != want {
		t.Fatalf("item chip href %q; want %q", c.Href, want)
	}
	entry := itemEntryHTML(builtin.ActivityItem{ID: 740, Kind: "plugin.note", Status: "done", At: at}, false)
	if !strings.HasPrefix(entry, `<li class="min-w-0" id="item-740" `) {
		t.Fatalf("timeline entry: %s", entry[:min(len(entry), 120)])
	}
	open := itemRefCardOf(builtin.ItemRef{ID: 741, OwnerID: 1, Officer: "content:main", Kind: "plugin.note", Status: "open", UpdatedAt: at}, 1)
	if open.Href != "/officers/content:main?tab=activity#officer-timeline" {
		t.Fatalf("an open item's href %q", open.Href)
	}
}

// TestAnOfficerAskLinksTheSessionItCameFrom: an ask with a stored origin
// gets a chip to it — "Where this came from" for the session it was made
// from, "Its current session" when only that can be linked — and none when
// "View in session" already names that session (by session, not address);
// none without an origin.
func TestAnOfficerAskLinksTheSessionItCameFrom(t *testing.T) {
	it := contractItem()
	it.originSession, it.originExact = "/agents/officer-content-main-1?session=3&m=9#session-moment", true
	chips := strings.Join(askSourceChips(it, "", askCardSourceAttrs), "")
	if !strings.Contains(chips, `href="/agents/officer-content-main-1?session=3&amp;m=9#session-moment" class="`) || !strings.Contains(chips, `data-ask-origin-session>Where this came from</a>`) {
		t.Fatalf("origin chip: %s", chips)
	}
	if chips := strings.Join(askSourceChips(it, "/agents/officer-content-main-1?session=3", askCardSourceAttrs), ""); strings.Contains(chips, "data-ask-origin-session") {
		t.Fatalf("the session View in session names is linked twice: %s", chips)
	}
	if chips := strings.Join(askSourceChips(it, "/agents/officer-content-main-1?session=4", askCardSourceAttrs), ""); !strings.Contains(chips, "data-ask-origin-session") {
		t.Fatalf("another session of the same agent is not linked: %s", chips)
	}
	cur := contractItem()
	cur.originSession = "/sessions/host-alpha/agents/w1"
	if chips := strings.Join(askSourceChips(cur, "", askCardSourceAttrs), ""); !strings.Contains(chips, `data-ask-origin-session>Its current session</a>`) {
		t.Fatalf("a current-session origin: %s", chips)
	}
	if chips := strings.Join(askSourceChips(contractItem(), "", askCardSourceAttrs), ""); strings.Contains(chips, "data-ask-origin-session") {
		t.Fatalf("a chip with no origin: %s", chips)
	}
}

// TestAnAsksOriginIsReadOnItsOwnPageOnly: the origin (an ask's origin row,
// its agent, a pod's latest session) is read for ONE ask, on its own page —
// never per card of the feed (withAskSources does not read it).
func TestAnAsksOriginIsReadOnItsOwnPageOnly(t *testing.T) {
	if got := askGateCallersOf(t, "withAskOrigins"); len(got) != 1 || got["renderAskPageAt"] != 1 {
		t.Fatalf("withAskOrigins is called by %v; want renderAskPageAt once", got)
	}
}
