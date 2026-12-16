package ui

import (
	"regexp"
	"strings"
	"testing"
)

// THE MICROPHONE ON A QUESTION CARD'S OWN-ANSWER BOX (dictate.go
// dictateBoxFor): a mirrored session's question card ("Other", one box per
// question), the chief's question card ("Other") and the inline ask card (its
// answer box). Each box carries the same recorder as every message box, and
// its ↑ clicks THAT card's own Send — so a spoken answer is sent the way a
// typed one is. RED at the base: none of these boxes had a mic.

// boxRecorder finds the mic addressing the box input on page and checks its
// recorder (recorderOf): the waveform after the box, the mic after it, and a
// ↑ that clicks and hides exactly submit, drawn before it. The mic is found by
// the box it names, never by an id this test assumes.
func boxRecorder(t *testing.T, name, page, input, submit string) recorderParts {
	t.Helper()
	m := regexp.MustCompile(`<button id="([^"]+)" type="button" data-dictate="` + TranscribePath + `" data-dictate-input="` + regexp.QuoteMeta(input) + `"`).FindStringSubmatch(page)
	if m == nil {
		t.Errorf("%s: no mic addresses the box #%s", name, input)
		return recorderParts{}
	}
	r := recorderOf(t, name, page, m[1], input, []string{submit}, []string{submit})
	if a, s := strings.Index(page, `id="`+m[1]+`-send"`), strings.Index(page, ` id="`+submit+`"`); !(a >= 0 && s >= 0 && a < s) {
		t.Errorf("%s: the ↑ (%d) is not before its Send #%s (%d)", name, a, submit, s)
	}
	return r
}

// submitID is the id of the one submit button on page carrying attr.
func submitID(t *testing.T, name, page, attr string) string {
	t.Helper()
	ms := regexp.MustCompile(`<button type="submit"[^>]*` + attr + `[^>]* id="([^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(ms) != 1 {
		t.Fatalf("%s: %d Sends carrying %s, want 1", name, len(ms), attr)
	}
	return ms[0][1]
}

// TestEveryOtherBoxOnAQuestionCardHasTheMicrophone: a pending three-question
// card draws a mic on each question's "Other" box, each ↑ clicking the card's
// ONE Submit (askScript's send: the typed answer's path, step-up and all).
func TestEveryOtherBoxOnAQuestionCardHasTheMicrophone(t *testing.T) {
	v := MirrorAskLiveView{Ref: MirrorRef{Host: "lap", Session: "work", Window: "@3"}, ToolID: "toolu_Q", State: AskStatePending,
		Questions: askQs, Dictate: TranscribePath}
	page := renderString(t, MirrorAskLive(v))
	submit := submitID(t, "question card", page, `data-ask-submit`)
	boxes := regexp.MustCompile(`<textarea id="([^"]+)" name="o([0-9])"`).FindAllStringSubmatch(page, -1)
	if len(boxes) != len(askQs) {
		t.Fatalf("%d Other boxes with an id, want %d:\n%s", len(boxes), len(askQs), page)
	}
	for _, b := range boxes {
		boxRecorder(t, "question card, Other "+b[2], page, b[1], submit)
	}
	if n := strings.Count(page, `data-dictate-send=`); n != len(askQs) {
		t.Errorf("%d ↑ drawn, want one per Other box", n)
	}
	// Without a speech-to-text service: no mic, no ↑, no note.
	v.Dictate = ""
	if off := renderString(t, MirrorAskLive(v)); strings.Contains(off, "data-dictate") {
		t.Error("a card drew a mic with dictation off")
	}
	// A card in any other state has no box, and so no mic.
	v.Dictate, v.State = TranscribePath, AskStateTyping
	if typing := renderString(t, MirrorAskLive(v)); strings.Contains(typing, "data-dictate") {
		t.Error("a typing card drew a mic")
	}
}

// TestTheQuestionCardsShowTheirMics: the cards are put on the page by
// askScript (a fetch, not htmx), so it tells the dictation script to show
// their mics — on every poll's merge and on every card a post redrew.
func TestTheQuestionCardsShowTheirMics(t *testing.T) {
	js := renderString(t, askScript())
	want := `region.dispatchEvent(new Event('` + DictateRevealEvent + `', { bubbles: true }))`
	if !strings.Contains(js, want) {
		t.Fatalf("askScript never dispatches %s", DictateRevealEvent)
	}
	// After the merge, the answer's redraw and the dismissal's redraw.
	if n := strings.Count(js, "revealMics();"); n != 3 {
		t.Errorf("revealMics() is called %d times, want 3 (merge, send, cancel)", n)
	}
}

// TestTheChiefsQuestionCardsOtherBoxHasTheMicrophone: the chief's ask_owner
// card in its chat, drawn from the chat's own view (AgentDetailView.Dictate):
// a waiting card's "Other" box has the mic, its ↑ clicking the card's Send
// (agentChatScript's submit: sent as the owner's next message, as typed).
func TestTheChiefsQuestionCardsOtherBoxHasTheMicrophone(t *testing.T) {
	body, _, err := ChatLogBody(AgentDetailView{Name: "chief", Messages: askRows("ask_owner"), Dictate: TranscribePath})
	if err != nil {
		t.Fatal(err)
	}
	page := string(body)
	box := regexp.MustCompile(`<textarea id="([^"]+)" name="other"`).FindStringSubmatch(page)
	if box == nil {
		t.Fatalf("no Other box with an id:\n%s", page)
	}
	boxRecorder(t, "chief's question card", page, box[1], submitID(t, "chief's question card", page, `data-owner-ask-send`))
	// Off, and an answered card: no mic.
	if off, _, _ := ChatLogBody(AgentDetailView{Name: "chief", Messages: askRows("ask_owner")}); strings.Contains(string(off), "data-dictate") {
		t.Error("the chief's card drew a mic with dictation off")
	}
	answered := askRows("ask_owner", ChatLine{Role: "user", Content: "use whatever is cheapest", Typed: true, ID: 4})
	if a, _, _ := ChatLogBody(AgentDetailView{Name: "chief", Messages: answered, Dictate: TranscribePath}); strings.Contains(string(a), "data-dictate") {
		t.Error("an answered card drew a mic")
	}
}

// TestTheChiefsStoredQuestionCardHasTheMicrophone: a STORED ask_owner card —
// its result names its attention ask, or the server's OwnerCards does — is
// drawn from the ask's state (storedOwnerAskCard), a path the transcript-drawn
// card above never reaches. While the ask is open, its "Other" box carries
// exactly one mic, its ↑ clicking the card's Send.
func TestTheChiefsStoredQuestionCardHasTheMicrophone(t *testing.T) {
	named := askRows("ask_owner")
	named[2].Content = `{"` + OwnerCardAskIDKey + `":77}`
	empty := askRows("ask_owner")
	empty[2].Content = ""
	for _, c := range []struct {
		name string
		v    AgentDetailView
	}{
		{"result names the ask", AgentDetailView{Name: "chief", Messages: named, Dictate: TranscribePath}},
		{"server's OwnerCards names it", AgentDetailView{Name: "chief", Messages: empty, Dictate: TranscribePath,
			OwnerCards: map[string]OwnerCardState{"call_ask_1": {AskID: 77, Status: OwnerCardOpen}}}},
	} {
		body, _, err := ChatLogBody(c.v)
		if err != nil {
			t.Fatal(err)
		}
		page := string(body)
		if !strings.Contains(page, `data-owner-ask-state="`+OwnerAskWaiting+`"`) {
			t.Fatalf("%s: no waiting card drawn:\n%s", c.name, page)
		}
		if n := strings.Count(page, `data-dictate="`+TranscribePath+`"`); n != 1 {
			t.Errorf("%s: the stored waiting card drew %d mics, want exactly 1", c.name, n)
			continue
		}
		box := regexp.MustCompile(`<textarea id="([^"]+)" name="other"`).FindStringSubmatch(page)
		if box == nil {
			t.Fatalf("%s: no Other box with an id:\n%s", c.name, page)
		}
		boxRecorder(t, c.name, page, box[1], submitID(t, c.name, page, `data-owner-ask-send`))
	}
}

// TestAnInlineAskCardsBoxHasTheMicrophone: an answerable inline ask card's
// box has the mic, its ↑ clicking the card's Send (askCardJS's post, or an
// InChat card's chat line), drawn in PHRASING content: the card may sit inside
// a sentence, so the waveform and the note are spans, never a <div> or <p>
// that would end the paragraph.
func TestAnInlineAskCardsBoxHasTheMicrophone(t *testing.T) {
	c := AskCard{ID: 501, Title: "Which region?", Status: AskCardOpen, AnswerPath: "/attention/asks/501/answer",
		Options: []string{"eu-west", "us-east"}, Dictate: TranscribePath}
	inline, form := AskCardHTML(c)
	if form == "" {
		t.Fatal("an answerable card drew no form")
	}
	box := regexp.MustCompile(`<textarea id="([^"]+)" name="answer"`).FindStringSubmatch(inline)
	if box == nil {
		t.Fatalf("no answer box with an id:\n%s", inline)
	}
	boxRecorder(t, "inline ask card", inline, box[1], submitID(t, "inline ask card", inline, `data-ask-card-send`))
	for _, flow := range []string{"<div", "<p ", "<p>"} {
		if strings.Contains(inline, flow) {
			t.Errorf("the card holds %s: not phrasing content", flow)
		}
	}
	// The mic's note is on the card, for the mic to report into.
	if !regexp.MustCompile(`<span id="[^"]+-note" role="status" aria-live="polite" hidden`).MatchString(inline) {
		t.Errorf("the card has no note span for its mic:\n%s", inline)
	}
	c.Dictate = ""
	if off, _ := AskCardHTML(c); strings.Contains(off, "data-dictate") {
		t.Error("a card drew a mic with dictation off")
	}
	// A card the viewer cannot answer here has no box, and so no mic.
	c.Dictate, c.AnswerPath = TranscribePath, ""
	if ro, _ := AskCardHTML(c); strings.Contains(ro, "data-dictate") {
		t.Error("a read-only card drew a mic")
	}
}

// TestCardsRedrawnInPlaceShowTheirMics: the inline cards' live read
// (askCardJS) and a mirrored session's Rendered view (its socket's batches)
// put cards on the page by script, so each tells the dictation script to show
// the mics in what it drew.
func TestCardsRedrawnInPlaceShowTheirMics(t *testing.T) {
	if !strings.Contains(askCardJS, `copy.dispatchEvent(new Event('`+DictateRevealEvent+`', { bubbles: true }))`) {
		t.Error("askCardJS's swap does not show the mics of the card it drew")
	}
	page := renderString(t, MirrorViewPage(MirrorViewView{Host: "host-a", Session: "main", Interactive: true,
		StepUp: stepUpFixture(), Nonce: "0123456789abcdef", Dictate: TranscribePath}))
	if !strings.Contains(page, `log.dispatchEvent(new Event('`+DictateRevealEvent+`', { bubbles: true }))`) {
		t.Error("the Rendered view's batch does not show the mics of the rows it drew")
	}
}

// TestTheChiefStripShowsItsCardsMics: a session view's chief strip is drawn by
// the chat log's own renderer (Surface ChatSurfaceViewStrip), which draws the
// chief's waiting question card with its mic, and put on the page by
// viewChiefScript's innerHTML — so the script tells the dictation script to
// show the mics in what it drew, or the mic stays hidden.
func TestTheChiefStripShowsItsCardsMics(t *testing.T) {
	body, _, err := ChatLogBody(AgentDetailView{Name: "chief", Messages: askRows("ask_owner"), Dictate: TranscribePath,
		Surface: ChatSurfaceViewStrip})
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), `data-dictate="`+TranscribePath+`"`); n != 1 {
		t.Errorf("the strip's waiting question card drew %d mics, want 1", n)
	}
	js := renderString(t, viewChiefScript())
	fill, reveal := strings.Index(js, `log.innerHTML = html;`),
		strings.Index(js, `log.dispatchEvent(new Event('`+DictateRevealEvent+`', { bubbles: true }))`)
	if fill < 0 || reveal < 0 || reveal < fill {
		t.Errorf("viewChiefScript does not show the mics after it fills the strip (fill at %d, reveal at %d)", fill, reveal)
	}
}
