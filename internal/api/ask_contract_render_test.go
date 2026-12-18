package api

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// contractDeadline is the fixtures' deadline.
var contractDeadline = time.Date(2001, 2, 3, 16, 5, 0, 0, time.UTC)

// contractItem is an officer's decision ask that met the contract, as the
// card draws it: its recommended option is the SECOND the officer gave.
func contractItem() attentionItem {
	opts := []string{"Drop it", "Retry tonight", "Ask the venue"}
	return attentionItem{Kind: attentionKindAsk, Key: "ask-7", AskID: 7, Text: "The refusal named a timeout.", headline: "Retry the refused recap?",
		Options: opts, Why: &attention.AskWhy{Text: "Today's slot closes at nine."},
		ask: &attention.Ask{ID: 7, Owner: 1, ExpiresAt: contractDeadline, Options: opts, Contract: &attention.Contract{
			Kind: "decision", Recommend: "Retry tonight", RecommendWhy: "The refusal was a timeout.", IfNoAnswer: "Nothing goes out today.",
			OptionEffects: []string{"The recap is closed unsent.", "I file it again at eight.", "I write to the venue first."}}}}
}

// legacyItem is the same ask from before the contract.
func legacyItem() attentionItem {
	it := contractItem()
	it.ask = &attention.Ask{ID: 7, Owner: 1, ExpiresAt: contractDeadline, Options: it.Options}
	return it
}

var optionButtonRE = regexp.MustCompile(`<button type="submit" name="option" value="([^"]*)"[^>]*>`)

// TestAContractAskLeadsWithItsRecommendation: the card's options put the
// recommended one FIRST, marked (data-ask-recommended on exactly that
// button, with its badge); under them the recommendation and its reason, the
// no-answer line with the deadline, and each option's effect behind Read
// more — in that order, after the options.
func TestAContractAskLeadsWithItsRecommendation(t *testing.T) {
	got := askAnswerFormHTML(contractItem(), "7", askFormPlace{})
	var order []string
	for _, m := range optionButtonRE.FindAllStringSubmatch(got, -1) {
		order = append(order, m[1])
	}
	if strings.Join(order, "|") != "Retry tonight|Drop it|Ask the venue" {
		t.Fatalf("options drawn %q; want the recommended first", order)
	}
	if n := strings.Count(got, "data-ask-recommended>"); n != 1 || !strings.Contains(got, `value="Retry tonight" class="`) ||
		!regexp.MustCompile(`value="Retry tonight"[^>]*data-ask-recommended>Retry tonight <span[^>]*data-ask-recommended-badge>Recommended</span>`).MatchString(got) {
		t.Fatalf("the recommended mark (%d):\n%s", n, got)
	}
	for _, want := range []string{
		`<p class="break-words text-sm text-fg" data-ask-recommend><span class="font-semibold">Recommend:</span> Retry tonight — The refusal was a timeout.</p>`,
		`<p class="break-words text-xs text-fg2" data-ask-no-answer>If no answer by <time datetime="2001-02-03T16:05:00Z">Feb 3, 16:05 UTC</time>: Nothing goes out today.</p>`,
		`<dt class="font-semibold text-fg">Retry tonight</dt><dd class="mb-1 text-fg2" data-ask-effect>I file it again at eight.</dd>` +
			`<dt class="font-semibold text-fg">Drop it</dt><dd class="mb-1 text-fg2" data-ask-effect>The recap is closed unsent.</dd>` +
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

// TestAnOpinionAskSaysWhatItIsFor: an opinion draws "Used for:" and no
// recommendation, no badge.
func TestAnOpinionAskSaysWhatItIsFor(t *testing.T) {
	it := contractItem()
	it.ask.Contract = &attention.Contract{Kind: "opinion", UsedFor: "Whether I draft a reply for you.", IfNoAnswer: "I leave it."}
	got := askAnswerFormHTML(it, "7", askFormPlace{})
	if !strings.Contains(got, `data-ask-used-for><span class="font-semibold">Used for:</span> Whether I draft a reply for you.</p>`) ||
		strings.Contains(got, "data-ask-recommend") || strings.Contains(got, "data-ask-read-more") {
		t.Fatalf("opinion card:\n%s", got)
	}
}

// TestALegacyAskIsDrawnAsBefore: the same ask with no contract keeps the
// asker's order and none of the contract's marks, lines or "Why now".
func TestALegacyAskIsDrawnAsBefore(t *testing.T) {
	got := askAnswerFormHTML(legacyItem(), "7", askFormPlace{})
	var order []string
	for _, m := range optionButtonRE.FindAllStringSubmatch(got, -1) {
		order = append(order, m[1])
	}
	if strings.Join(order, "|") != "Drop it|Retry tonight|Ask the venue" {
		t.Fatalf("legacy order %q", order)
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
// line, the recommendation, the options (recommended first) and the
// no-answer line — pinned whole; an opinion says what it is for; a legacy
// ask's push is unchanged (no Rec, no No answer).
func TestAContractAsksPushLeadsWithItsDecision(t *testing.T) {
	it := contractItem()
	it.Text = it.headline // nothing more to say than the headline
	got := attentionPushBody(it)
	want := "Retry the refused recap?\nRec: Retry tonight\nOptions: Retry tonight · Drop it · Ask the venue\nNo answer: Nothing goes out today."
	if got != want {
		t.Fatalf("push body:\n%q\nwant\n%q", got, want)
	}
	op := contractItem()
	op.Text = op.headline
	op.ask.Contract = &attention.Contract{Kind: "opinion", UsedFor: "Whether I reply.", IfNoAnswer: "I leave it."}
	if got := attentionPushBody(op); !strings.Contains(got, "\nFor: Whether I reply.\n") || strings.Contains(got, "Rec:") {
		t.Fatalf("opinion push: %q", got)
	}
	lg := legacyItem()
	lg.Text = lg.headline
	if got := attentionPushBody(lg); got != "Retry the refused recap?\nOptions: Drop it · Retry tonight · Ask the venue" {
		t.Fatalf("legacy push: %q", got)
	}
}

// TestAnItemChipLinksTheItemItself: an item chip links THE item on its
// officer's page — the Activity page starting just after its last change, at
// its own entry — and the timeline entry carries that anchor.
func TestAnItemChipLinksTheItemItself(t *testing.T) {
	at := time.Date(2001, 2, 3, 10, 0, 0, 0, time.UTC)
	c := itemRefCardOf(builtin.ItemRef{ID: 740, OwnerID: 1, Officer: "content:main", Kind: "plugin.note", Status: "escalated", Outcome: "escalated", UpdatedAt: at}, 1)
	if want := "/officers/content:main?activity_before=2001-02-03T10%3A00%3A00.000001Z&tab=activity#item-740"; c.Href != want {
		t.Fatalf("item chip href %q; want %q", c.Href, want)
	}
	entry := itemEntryHTML(builtin.ActivityItem{ID: 740, Kind: "plugin.note", Status: "done", At: at}, false)
	if !strings.HasPrefix(entry, `<li class="min-w-0" id="item-740" `) {
		t.Fatalf("timeline entry: %s", entry[:min(len(entry), 120)])
	}
}

// TestAnOfficerAskLinksTheSessionItCameFrom: an ask with a stored origin
// gets a "Where this came from" chip to that session; one without, none.
func TestAnOfficerAskLinksTheSessionItCameFrom(t *testing.T) {
	it := contractItem()
	it.originSession = "/agents/officer-content-main-1?session=3&m=9"
	chips := strings.Join(askSourceChips(it, "", askCardSourceAttrs), "")
	if !strings.Contains(chips, `href="/agents/officer-content-main-1?session=3&amp;m=9" class="`) || !strings.Contains(chips, `data-ask-origin-session>Where this came from</a>`) {
		t.Fatalf("origin chip: %s", chips)
	}
	if chips := strings.Join(askSourceChips(contractItem(), "", askCardSourceAttrs), ""); strings.Contains(chips, "data-ask-origin-session") {
		t.Fatalf("a chip with no origin: %s", chips)
	}
}
