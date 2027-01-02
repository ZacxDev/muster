package api

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/sessionwake"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE ASK PAGE DRAWS THE FEED CARD'S ANSWER FORM (askAnswerFormHTML): the
// operator found controls on an ask's card (the note box) that its page did
// not offer where the card does; the page drew a composer of its own. These
// pin the controls each surface's ONE answer form offers, as literal lists.

// askFormControls is the answer controls of the one answer form in markup
// (data-attention-answer), in document order: "tick:<value>" a multi-select
// box, "option:<value>" an option button, "box:<name>" a textarea, and
// "send:<words>" a submit with no name. Every control must sit inside the form
// and be shown: a control under a hidden ancestor fails the test, as does a
// control associated by form= from outside it.
func askFormControls(t *testing.T, markup string) []string {
	t.Helper()
	doc := parseHTML(t, markup)
	forms := nodesWith(doc, "data-attention-answer", "")
	if len(forms) != 1 {
		t.Fatalf("%d answer forms, want 1:\n%s", len(forms), markup)
	}
	form := forms[0]
	if id, _ := nodeAttr(form, "id"); id != "" {
		for _, n := range nodesWith(doc, "form", id) {
			t.Errorf("a control is associated with the form from outside it: <%s %v>", n.Data, n.Attr)
		}
	}
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			typ, _ := nodeAttr(n, "type")
			name, _ := nodeAttr(n, "name")
			val, _ := nodeAttr(n, "value")
			c := ""
			_, other := nodeAttr(n, "form")
			switch {
			case other:
				// Another form's control drawn in the row (the card's Dismiss,
				// joined by form= to its own /cancel form): not an answer.
			case n.Data == "input" && typ == "checkbox":
				c = "tick:" + val
			case n.Data == "textarea":
				c = "box:" + name
			case n.Data == "button" && typ == "submit" && name == "option":
				c = "option:" + val
			case n.Data == "button" && typ == "submit":
				c = "send:" + nodeText(n)
			}
			if c != "" {
				for p := n; p != nil; p = p.Parent {
					if _, hidden := nodeAttr(p, "hidden"); hidden {
						t.Errorf("the control %s is hidden (under <%s %v>)", c, p.Data, p.Attr)
					}
				}
				out = append(out, c)
			}
		}
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			walk(k)
		}
	}
	walk(form)
	return out
}

// askFormSendClass is the class of the form's submit with no name (Answer).
func askFormSendClass(t *testing.T, markup string) string {
	t.Helper()
	form := nodesWith(parseHTML(t, markup), "data-attention-answer", "")[0]
	for _, b := range nodesWith(form, "type", "submit") {
		_, named := nodeAttr(b, "name")
		_, other := nodeAttr(b, "form")
		if !named && !other {
			c, _ := nodeAttr(b, "class")
			return c
		}
	}
	return ""
}

// TestTheAskPageAndItsCardOfferTheSameAnswer: for a multi-select ask, a
// single-select one and a free-text one, the ask page's answer form and the
// Asks feed card's offer the SAME controls — the literal lists below — with
// the same Answer, and the note of a multi-select ask on both, shown, never
// collapsed behind a toggle. RED at the base: the page's form held only the
// box and Answer (its ticks, Send and note were outside it, and a
// single-select ask's box was hidden behind "Other answer…").
func TestTheAskPageAndItsCardOfferTheSameAnswer(t *testing.T) {
	now := time.Now()
	base := attention.Ask{Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "Worker Seven"}, Status: attention.Open, CreatedAt: now}
	multi, single, free := base, base, base
	multi.ID, multi.Question, multi.Options, multi.Multi = 1001, "Which checks?", []string{"lint", "typecheck", "e2e"}, true
	single.ID, single.Question, single.Options = 1002, "Squash or merge?", []string{"Squash", "Merge"}
	free.ID, free.Question = 1003, "Which branch?"
	s := whereServer(t, multi, single, free)
	for _, c := range []struct {
		name string
		a    attention.Ask
		want []string
		send string
	}{
		{"multi-select", multi, []string{"tick:lint", "tick:typecheck", "tick:e2e", "box:answer", "send:Send answer", "box:note"}, ui.AsksCardSendClass},
		{"single-select", single, []string{"option:Squash", "option:Merge", "box:answer", "send:Answer"}, ui.AsksCardSendQuietClass + " " + ui.AsksSendDisabledClass},
		{"free text", free, []string{"box:answer", "send:Answer"}, ui.AsksCardSendClass + " " + ui.AsksSendDisabledClass},
	} {
		surfaces := map[string]string{
			"the card": askFeedCardHTML(askItem(c.a), now),
			"the page": askPageBody(t, s, c.a, askPagePath(c.a.ID)),
		}
		for where, markup := range surfaces {
			if got := askFormControls(t, markup); strings.Join(got, " | ") != strings.Join(c.want, " | ") {
				t.Errorf("%s, %s: the answer controls\n got %q\nwant %q", c.name, where, got, c.want)
			}
			if got := askFormSendClass(t, markup); got != c.send {
				t.Errorf("%s, %s: Answer's class %q, want %q", c.name, where, got, c.send)
			}
		}
	}
	// The note's label and box, literally, on the page (ids the page's own).
	page := askPageBody(t, s, multi, askPagePath(multi.ID))
	for _, want := range []string{
		`<label for="ask-input-note" class="` + ui.AsksNoteLabelClass + `">Note (optional)</label>`,
		`<textarea id="ask-input-note" name="note" rows="1" placeholder="Add a note…" maxlength="1000" class="` + ui.AsksNoteClass + `" data-asks-note></textarea>`,
		`<form id="ask-answer" method="POST" action="/asks/asks/1001/answer" class="flex min-w-0 flex-col gap-2" data-attention-answer data-asks-controls hx-boost="false">
<input type="hidden" name="return" value="/asks/asks/1001">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the multi-select page lacks %s:\n%s", want, page)
		}
	}
	if strings.Contains(page, "Other answer…") || strings.Contains(page, "data-ask-other") {
		t.Errorf("the page still draws an Other answer… toggle:\n%s", page)
	}
}

// TestTheAskPageHasBreadcrumbsBackToAsks: the ask page's breadcrumbs are
// "Asks › Ask #N", Asks linking to the asks list and the ask the current page.
// RED at the base: the page had no breadcrumbs.
func TestTheAskPageHasBreadcrumbsBackToAsks(t *testing.T) {
	a := attention.Ask{ID: 1001, Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "Worker Seven"}, Question: "Which checks?",
		Status: attention.Open, CreatedAt: time.Now()}
	page := askPageBody(t, whereServer(t, a), a, askPagePath(a.ID))
	crumbs := nodesWith(parseHTML(t, page), "aria-label", "Breadcrumb")
	if len(crumbs) != 1 || crumbs[0].Data != "nav" {
		t.Fatalf("%d breadcrumb trails, want one <nav>", len(crumbs))
	}
	if got := nodeText(crumbs[0]); got != "Asks›Ask #1001" {
		t.Errorf("the breadcrumbs read %q, want %q", got, "Asks›Ask #1001")
	}
	links := nodesWith(crumbs[0], "href", "")
	if len(links) != 1 || nodeText(links[0]) != "Asks" {
		t.Fatalf("the breadcrumbs' links: %d, want the one to Asks", len(links))
	}
	if href, _ := nodeAttr(links[0], "href"); href != "/asks" {
		t.Errorf("Asks links %q, want /asks", href)
	}
	cur := nodesWith(crumbs[0], "aria-current", "page")
	if len(cur) != 1 || nodeText(cur[0]) != "Ask #1001" {
		t.Errorf("the current page is not Ask #1001")
	}
}

// wakesFor is a session-wake store holding one wake per ask (ForAsks only).
type wakesFor struct {
	sessionwake.Store
	ws map[int64]sessionwake.Wake
}

func (f wakesFor) ForAsks(_ context.Context, ids []int64) (map[int64]sessionwake.Wake, error) {
	out := map[int64]sessionwake.Wake{}
	for _, id := range ids {
		if w, ok := f.ws[id]; ok {
			out[id] = w
		}
	}
	return out, nil
}

// TestASettledAsksStepUpRetryHasItsConfirmDialog: a settled ask whose session
// wake was not confirmed offers Retry delivery; when the wake carries the
// owner's words that Retry is a step-up form (data-step-up-form), and the page
// must carry the confirm dialog's script, or the post goes straight to the
// server and comes back a refusal page. The control: a Retry that needs no
// step-up draws no step-up form, and a settled page with none carries no
// dialog. RED before: the page wrote the dialog only for a step-up card's
// draft.
func TestASettledAsksStepUpRetryHasItsConfirmDialog(t *testing.T) {
	now := time.Now()
	base := attention.Ask{Owner: 1, Asker: attention.Asker{MirrorHost: "ws", MirrorSession: "s-1", Label: "build"}, Question: "Ship?",
		Status: attention.Answered, Answer: "yes", CreatedAt: now}
	words, bare := base, base
	words.ID, bare.ID = 1021, 1022
	s := whereServer(t, words, bare)
	s.ext.SessionWakes = wakesFor{ws: map[int64]sessionwake.Wake{
		1021: {ID: 31, AskID: 1021, State: sessionwake.Unconfirmed, OperatorText: "yes"},
		1022: {ID: 32, AskID: 1022, State: sessionwake.Unconfirmed},
	}}
	page := askPageBody(t, s, words, askPagePath(words.ID))
	if !strings.Contains(page, `data-step-up-form data-asks-controls><button type="submit"`) || !strings.Contains(page, ">Retry delivery</button>") {
		t.Fatalf("CONTROL: the settled ask draws no step-up Retry:\n%s", page)
	}
	if !strings.Contains(page, ui.StepUpFormScript) {
		t.Errorf("the page draws a step-up Retry but not the confirm dialog's script")
	}
	if !stepUpFormTag.MatchString(page) {
		t.Fatalf("CONTROL: stepUpFormTag does not see the step-up Retry's form")
	}
	page = askPageBody(t, s, bare, askPagePath(bare.ID))
	// A step-up FORM is what is looked for, not the attribute's name anywhere
	// on the page: the page's own answer script names it (askPageScript
	// yields to such a form's dialog).
	if !strings.Contains(page, ">Retry delivery</button>") || stepUpFormTag.MatchString(page) {
		t.Fatalf("CONTROL: the plain Retry is missing, or is a step-up form:\n%s", page)
	}
	if strings.Contains(page, ui.StepUpFormScript) {
		t.Errorf("a settled page with no step-up form carries the confirm dialog")
	}
	// An OPEN ask from a mirrored session can settle live into a step-up
	// Retry (drawn later by the live region), so its page carries the dialog.
	open := base
	open.ID, open.Status, open.Answer = 1023, attention.Open, ""
	if page := askPageBody(t, whereServer(t, open), open, askPagePath(open.ID)); !strings.Contains(page, ui.StepUpFormScript) {
		t.Errorf("an open mirrored session's ask page lacks the confirm dialog its live Retry would need")
	}
}

// TestTheAskPagesLiveRegionIsNeverInsideAForm:the ask page's live region
// (#ask-live) is swapped by innerHTML, and a settled ask's outcome holds a
// form of its own (a session wake's Retry, wakeActionFormHTML). Parsed inside
// another form, that inner <form> is DROPPED and its button submits the outer
// form (measured in Chromium: innerHTML of a <form> inside a form leaves no
// inner form and the button's form owner is the outer one; the same markup
// outside a form keeps its own). So on every page the region is drawn on —
// options, multi-select, free text, settled — no ancestor of #ask-live is a
// form.
func TestTheAskPagesLiveRegionIsNeverInsideAForm(t *testing.T) {
	now := time.Now()
	base := attention.Ask{Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "Worker Seven"}, Status: attention.Open, CreatedAt: now}
	single, multi, free, settled := base, base, base, base
	single.ID, single.Question, single.Options = 1011, "Squash or merge?", []string{"Squash", "Merge"}
	multi.ID, multi.Question, multi.Options, multi.Multi = 1012, "Which checks?", []string{"lint", "e2e"}, true
	free.ID, free.Question = 1013, "Which branch?"
	settled.ID, settled.Question, settled.Status, settled.Answer = 1014, "Ship?", attention.Answered, "yes"
	s := whereServer(t, single, multi, free, settled)
	for _, a := range []attention.Ask{single, multi, free, settled} {
		doc := parseHTML(t, askPageBody(t, s, a, askPagePath(a.ID)))
		live := nodesWith(doc, "id", "ask-live")
		if len(live) != 1 {
			t.Fatalf("ask %d: %d live regions, want 1", a.ID, len(live))
		}
		for p := live[0].Parent; p != nil; p = p.Parent {
			if p.Type == html.ElementNode && p.Data == "form" {
				t.Errorf("ask %d: #ask-live is inside <form %v>", a.ID, p.Attr)
			}
		}
	}
}

// stepUpFormTag matches a <form> start tag carrying data-step-up-form.
var stepUpFormTag = regexp.MustCompile(`<form\b[^>]*\bdata-step-up-form\b`)
