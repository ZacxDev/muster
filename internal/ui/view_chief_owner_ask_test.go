package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// THE CHIEF'S QUESTION CARD IN A SESSION VIEW'S CHIEF STRIP MUST BE WIRED.
//
// The strip (view_chief.go) is filled by viewChiefScript's innerHTML from the
// chat log's own renderer (ChatLogBody, Surface ChatSurfaceViewStrip), so it
// draws the chief's waiting ask_owner card exactly as the chief's own chat
// does: option buttons (type="button"), boxes, an "Other" box and a Send in a
// form with no action. NOTHING in that markup sends an answer by itself: in
// the chief's chat the chat script (chatClientJS) catches the tap, the submit
// and Enter in the box. A page that draws the card without that wiring has a
// tap that does nothing and a Send that natively GETs the page it is on.

// inlineScripts is every inline <script> body on page, concatenated.
func inlineScripts(t *testing.T, page string) string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "script" && attrOf(n, "src") == "" {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				b.WriteString(c.Data)
				b.WriteString("\n")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return b.String()
}

// ownerAskHandlers are the card's controls a page's script must catch, each
// with the selector the script names it by: the option tap, the form's submit
// (Send), and Enter in the "Other" box.
var ownerAskHandlers = []struct{ control, attr string }{
	{"an option's tap", "data-owner-ask-pick"},
	{"the Send (the form's submit)", "data-owner-ask-form"},
	{"Enter in the Other box", "data-owner-ask-other"},
}

// missingOwnerAskHandlers names each of ownerAskHandlers no inline script on
// page selects.
func missingOwnerAskHandlers(t *testing.T, page string) []string {
	t.Helper()
	js := inlineScripts(t, page)
	var out []string
	for _, h := range ownerAskHandlers {
		if !strings.Contains(js, "'["+h.attr+"]'") && !strings.Contains(js, "'"+h.attr+"'") {
			out = append(out, h.control+" ("+h.attr+")")
		}
	}
	return out
}

// TestTheSessionViewWiresTheChiefStripsQuestionCard: the card the strip's
// fragment draws carries each control, and the session view page that the
// fragment is put into has a script catching each one. The chief's own chat
// page is the positive control: the same check passes there, so a pass on the
// view is not the check seeing nothing.
//
// RED before the fix: the view page carried no script naming the card's
// controls at all, so the strip's Send submitted the action-less form as a GET
// of the view itself and the answer was never recorded.
func TestTheSessionViewWiresTheChiefStripsQuestionCard(t *testing.T) {
	// The strip's fragment: a STORED waiting card (its result names ask 77).
	rows := askRows("ask_owner")
	rows[2].Content = `{"` + OwnerCardAskIDKey + `":77}`
	body, _, err := ChatLogBody(AgentDetailView{Name: "chief", Messages: rows, Dictate: TranscribePath, Surface: ChatSurfaceViewStrip})
	if err != nil {
		t.Fatal(err)
	}
	frag := string(body)
	if !strings.Contains(frag, `data-owner-ask-state="`+OwnerAskWaiting+`"`) || !strings.Contains(frag, `data-owner-ask-id="77"`) {
		t.Fatalf("the strip drew no waiting stored card:\n%s", frag)
	}
	for _, h := range ownerAskHandlers {
		if !strings.Contains(frag, h.attr) {
			t.Fatalf("the strip's card has no %s (%s): the check below would test nothing", h.control, h.attr)
		}
	}

	view := renderString(t, MirrorViewPage(MirrorViewView{Host: "tower", Session: "w", Window: "@1", Interactive: true,
		Chief: true, Dictate: TranscribePath, DraftUser: 1, Nonce: "0123456789abcdef"}))
	if !strings.Contains(view, `id="mv-chief-log"`) {
		t.Fatal("the view drew no chief strip: the check below would test nothing")
	}
	if miss := missingOwnerAskHandlers(t, view); len(miss) > 0 {
		t.Errorf("the session view draws the chief's question card in its strip, but no script catches: %s", strings.Join(miss, "; "))
	}

	// The positive control: the chief's own chat page.
	chat := renderString(t, AgentDetailPage(AgentDetailView{ID: 1, Name: "chief", DisplayName: "chief", Status: "running",
		Sessions: []SessionView{{ID: 92, Title: "Today", Active: true}}, ActiveSessionID: 92}, featuresAllOn))
	if miss := missingOwnerAskHandlers(t, chat); len(miss) > 0 {
		t.Fatalf("positive control: the chief's chat page lacks %s — the check cannot see the wiring", strings.Join(miss, "; "))
	}
}

// TestTheQuestionCardHasOneWiring is an INVARIANT guard (not the regression
// test above): both pages that draw the chief's question card carry the one
// shared wiring (ownerAskWireJS) whole, applied to the element the card is
// drawn into, and neither carries a second handler of the card's submit.
func TestTheQuestionCardHasOneWiring(t *testing.T) {
	view := inlineScripts(t, renderString(t, MirrorViewPage(MirrorViewView{Host: "tower", Session: "w", Window: "@1", Interactive: true,
		Chief: true, DraftUser: 1, Nonce: "0123456789abcdef"})))
	chat := inlineScripts(t, renderString(t, AgentDetailPage(AgentDetailView{ID: 1, Name: "chief", DisplayName: "chief", Status: "running",
		Sessions: []SessionView{{ID: 92, Title: "Today", Active: true}}, ActiveSessionID: 92}, featuresAllOn)))
	for _, c := range []struct{ name, js, call string }{
		{"the session view", view, "(" + ownerAskWireJS + ")(log, "},
		{"the chief's chat", chat, "(" + ownerAskWireJS + ")(logEl, "},
	} {
		if n := strings.Count(c.js, c.call); n != 1 {
			t.Errorf("%s applies the shared wiring to its log %d times, want 1", c.name, n)
		}
		if n := strings.Count(c.js, "closest('[data-owner-ask-form]')"); n != 1 {
			t.Errorf("%s has %d handlers of the card's submit, want 1 (the shared one)", c.name, n)
		}
	}
}

// TestTheStripPostsAStoredCardToTheRouteOnTheCard: the answer route is the
// SERVER's (OwnerCardState.AnswerPath, composed in internal/api): an open
// stored card carries it and a settled one does not.
func TestTheStripPostsAStoredCardToTheRouteOnTheCard(t *testing.T) {
	const route = "/e2e-not-a-route/77/go"
	draw := func(st OwnerCardState) string {
		rows := askRows("ask_owner")
		rows[2].Content = ""
		body, _, err := ChatLogBody(AgentDetailView{Name: "chief", Messages: rows, Surface: ChatSurfaceViewStrip,
			OwnerCards: map[string]OwnerCardState{"call_ask_1": st}})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	open := draw(OwnerCardState{AskID: 77, Status: OwnerCardOpen, AnswerPath: route})
	if !strings.Contains(open, `data-owner-ask-state="`+OwnerAskWaiting+`"`) {
		t.Fatalf("no waiting card drawn:\n%s", open)
	}
	if n := strings.Count(open, OwnerAskAnswerPathAttr+`="`+route+`"`); n != 1 {
		t.Errorf("the open card carries its answer route %d times, want 1", n)
	}
	if done := draw(OwnerCardState{AskID: 77, Status: OwnerCardAnswered, Answer: "x", AnswerPath: route}); strings.Contains(done, OwnerAskAnswerPathAttr) {
		t.Error("an answered card still carries an answer route")
	}

	// What the script then DOES with the route — posts to exactly it, with the
	// answer route's fields and header — is e2e/view-chief-strip.test.mjs's,
	// run on the rendered script (TestTheViewChiefScriptFixtureIsCurrent).
}

// TestTheViewChiefScriptFixtureIsCurrent keeps e2e/testdata/view-chief-strip.js
// the rendered viewChiefScript, which e2e/view-chief-strip.test.mjs runs on a
// stub DOM (the strip's question-card answers: route, fields, header, step-up,
// and the no-route cases).
func TestTheViewChiefScriptFixtureIsCurrent(t *testing.T) {
	got := jsSource(t, viewChiefScript())
	path := filepath.Join("..", "..", "e2e", "testdata", "view-chief-strip.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is not the current viewChiefScript (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/ui -run TestTheViewChiefScriptFixtureIsCurrent", path, err)
	}
}
