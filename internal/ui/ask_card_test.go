package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// THE INLINE ASK CARD (ask_card.go): one card every chat draws an ask with.
// The values below are pinned literally — the routes, the field names the
// answer route reads (internal/api answerFromForm: option, answer, return) —
// never read from the code under test.

// openAsk is an answerable card: two options, a body, a source.
func openAsk() AskCard {
	return AskCard{ID: 41, Title: "Ship the retry fix?", Body: "It touches the billing path.", Source: "fix-login",
		Asked: askCardNow.Add(-10 * 60e9), Now: askCardNow, Status: AskCardOpen, Href: "/attention/open/ask-41",
		AnswerPath: "/attention/asks/41/answer", Options: []string{"Ship it", "Hold"}}
}

// TestAnAnswerableCardOffersEveryWayToAnswer: its options as buttons that
// each answer at once (name=option), a box for an answer of one's own
// (name=answer) and Send — every control naming the ONE form, which posts to
// the ask's answer route. The question's body is drawn too.
func TestAnAnswerableCardOffersEveryWayToAnswer(t *testing.T) {
	inline, form := AskCardHTML(openAsk())
	if form != `<form id="akf-41" method="post" action="/attention/asks/41/answer" hidden hx-boost="false" data-ask-card-form="41"></form>` {
		t.Fatalf("the form: %s", form)
	}
	for _, want := range []string{
		`data-ask-card="open"`, `data-ask-card-id="41"`, `data-ask-card-form-ref="akf-41"`,
		`<button type="submit" form="akf-41" name="option" value="Ship it" data-ask-card-option=""`,
		`<button type="submit" form="akf-41" name="option" value="Hold" data-ask-card-option=""`,
		`<textarea id="akf-41-t" name="answer" rows="1" form="akf-41" data-ask-card-text=""`,
		`<button type="submit" form="akf-41" data-ask-card-send=""`, `>Send</button>`,
		`>It touches the billing path.</span>`,
		`<span data-ask-card-state="">waiting for you</span>`,
	} {
		if !strings.Contains(inline, want) {
			t.Errorf("the card lacks %s:\n%s", want, inline)
		}
	}
	// Free text alone: no options, still the box and Send.
	c := openAsk()
	c.Options = nil
	inline, _ = AskCardHTML(c)
	if strings.Contains(inline, `name="option"`) || !strings.Contains(inline, `name="answer"`) || !strings.Contains(inline, `placeholder="Type your answer"`) {
		t.Errorf("a free-text ask's card:\n%s", inline)
	}
}

// TestAMultiSelectCardTicksBoxes: a multi-select ask's options are checkboxes
// (name=option, each a value) sent with Send — never buttons that answer at once.
func TestAMultiSelectCardTicksBoxes(t *testing.T) {
	c := openAsk()
	c.Multi = true
	inline, _ := AskCardHTML(c)
	if strings.Contains(inline, `data-ask-card-option=""`) {
		t.Errorf("a multi-select card draws one-tap buttons:\n%s", inline)
	}
	for _, o := range []string{"Ship it", "Hold"} {
		if !strings.Contains(inline, `type="checkbox"`) || !strings.Contains(inline, `name="option" value="`+o+`" form="akf-41" data-ask-card-check=""`) {
			t.Errorf("no box for %q:\n%s", o, inline)
		}
	}
}

// TestACardWithoutAnAnswerPathAnswersNothing: an open card the server left
// unanswerable draws Open (its place on the Attention view); one that needs a
// fresh sign-in draws "Confirm it's you" to its own page instead; neither
// draws a control or a form. A session link's holder (Static, no Href) gets
// neither link.
func TestACardWithoutAnAnswerPathAnswersNothing(t *testing.T) {
	c := openAsk()
	c.AnswerPath = ""
	inline, form := AskCardHTML(c)
	if form != "" || strings.Contains(inline, "<button") || strings.Contains(inline, "<textarea") ||
		!strings.Contains(inline, `<a href="/attention/open/ask-41" hx-boost="false" data-ask-card-open-link=""`) || !strings.Contains(inline, `>Open</a>`) {
		t.Errorf("a read-only open card:\n%s%s", inline, form)
	}
	c.StepUpHref = "/attention/asks/41"
	inline, form = AskCardHTML(c)
	if form != "" || strings.Contains(inline, "<button") || strings.Contains(inline, "data-ask-card-open-link") ||
		!strings.Contains(inline, `<a href="/attention/asks/41" hx-boost="false" data-ask-card-stepup=""`) || !strings.Contains(inline, `>Confirm it&#39;s you to answer</a>`) {
		t.Errorf("a step-up card:\n%s%s", inline, form)
	}
	w := openAsk()
	w.AnswerPath, w.Href, w.Static, w.Source = "", "", true, ""
	inline, form = AskCardHTML(w)
	if form != "" || strings.Contains(inline, "<a ") || strings.Contains(inline, "<button") || !strings.Contains(inline, `data-ask-card-static=""`) {
		t.Errorf("a watcher's card:\n%s%s", inline, form)
	}
}

// TestAnAnsweredCardSaysWhoAnsweredWhat: the answer, who gave it, no control.
func TestAnAnsweredCardSaysWhoAnsweredWhat(t *testing.T) {
	c := openAsk()
	c.Status, c.Answer, c.AnsweredBy = AskCardAnswered, "Hold until Monday", "Member Two"
	inline, form := AskCardHTML(c)
	if form != "" || strings.Contains(inline, "<button") || strings.Contains(inline, "<textarea") ||
		!strings.Contains(inline, `>Member Two answered</span>`) || !strings.Contains(inline, `>Hold until Monday</span>`) {
		t.Errorf("an answered card:\n%s%s", inline, form)
	}
}

// TestTheFormComesBackWhereItWasPosted: a card with Return carries it in its
// form (the answer route's own return field), for a post without script.
func TestTheFormComesBackWhereItWasPosted(t *testing.T) {
	c := openAsk()
	c.Return = "/officers/x?tab=chat"
	_, form := AskCardHTML(c)
	if !strings.Contains(form, `<input type="hidden" name="return" value="/officers/x?tab=chat"></form>`) {
		t.Errorf("the form: %s", form)
	}
}

// TestTheResultNamesTheAsk: attention_ask's result as muster writes it, as an
// MCP client records its content blocks, and the ones that name nothing.
func TestTheResultNamesTheAsk(t *testing.T) {
	for in, want := range map[string]int64{
		`{"id":12,"status":"pending","expires_at":"x","next":"y"}`: 12,
		` {"id": 7} `: 7,
		`[{"type":"text","text":"{\"id\":33,\"status\":\"pending\"}"}]`: 33,
		``: 0,
		`{"error":"the question could not be filed"}`: 0,
		`{"id":-4}`: 0,
		`not json`:  0,
		`[{"type":"image","text":"{\"id\":9}"},{"type":"text","text":"{\"id\":5}"}]`: 5,
	} {
		got, ok := ReadAskToolResult(in)
		if got != want || ok != (want > 0) {
			t.Errorf("%q: %d %v, want %d", in, got, ok, want)
		}
	}
}

// askChatRows is an agent's chat that called attention_ask between two
// messages of its own (pairwise distinct words), plus a later turn.
func askChatRows(tool string) []ChatLine {
	return []ChatLine{
		{Role: "user", Content: "Fix the flaky login test", Typed: true, ID: 1},
		{Role: "assistant", Content: "Before I change the retry, one question.", ID: 2},
		{Role: "assistant", Kind: "tool_call", ToolID: "call_q", ToolName: tool, Content: `{"question":"Ship the retry fix?"}`, ID: 3},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_q", ToolName: tool, ToolOK: true, Content: `{"id":41,"status":"pending"}`, ID: 4},
		{Role: "assistant", Content: "I have asked; carrying on with the docs meanwhile.", ID: 5},
	}
}

// TestAnAgentsChatDrawsItsAskWhereItWasAsked: the card sits right after the
// attention_ask call's row and before the agent's next words — in every
// runtime's spelling of the tool — and a call with no card is its row alone.
// RED before the change: the chat drew only the row.
func TestAnAgentsChatDrawsItsAskWhereItWasAsked(t *testing.T) {
	for _, tool := range []string{"attention_ask", "mcp__muster__attention_ask", "muster_attention_ask"} {
		v := AgentDetailView{Name: "fixer", Messages: askChatRows(tool), AskCards: map[string]AskCard{"call_q": openAsk()}}
		body, _, err := ChatLogBody(v)
		if err != nil {
			t.Fatal(err)
		}
		b := string(body)
		before := strings.Index(b, "Before I change the retry")
		card := strings.Index(b, `data-ask-card-row="41"`)
		after := strings.Index(b, "carrying on with the docs")
		if before < 0 || card < 0 || after < 0 || !(before < card && card < after) {
			t.Errorf("%s: the card is not between the call and the next words (%d, %d, %d):\n%s", tool, before, card, after, b)
		}
		if !strings.Contains(b, `id="ask-card-41"`) || !strings.Contains(b, `action="/attention/asks/41/answer"`) {
			t.Errorf("%s: the row or its form is missing:\n%s", tool, b)
		}
	}
	none, _, _ := ChatLogBody(AgentDetailView{Name: "fixer", Messages: askChatRows("attention_ask")})
	if strings.Contains(string(none), "data-ask-card") {
		t.Errorf("a call with no card drew one:\n%s", none)
	}
}

// mirrorAskEvents is a mirrored session's attention_ask call and its result,
// between two of its replies.
func mirrorAskEvents(tool, output string) []cctranscript.Event {
	return []cctranscript.Event{
		{Kind: cctranscript.KindText, Text: "Before I change the retry, one question."},
		{Kind: cctranscript.KindToolCall, ToolID: "toolu_q", Tool: tool, Input: `{"question":"Ship the retry fix?"}`},
		{Kind: cctranscript.KindToolResult, ToolID: "toolu_q", OK: true, Output: output},
		{Kind: cctranscript.KindText, Text: "I have asked; carrying on with the docs meanwhile."},
	}
}

// TestAMirroredSessionDrawsItsAskWhereItWasAsked: the view's ops draw the
// card WHOLE (not a placeholder) after the call's row and before its next
// words, by its row's id; the server's answer decides (a refused id, another
// tool, a result naming none draw nothing). RED before the change: no card op.
func TestAMirroredSessionDrawsItsAskWhereItWasAsked(t *testing.T) {
	asked := []int64{}
	card := func(id int64) (AskCard, bool) {
		asked = append(asked, id)
		if id != 41 {
			return AskCard{}, false
		}
		return openAsk(), true
	}
	tr := MirrorTranscript{AskCard: card}
	ops := tr.Ops(mirrorAskEvents("mcp__muster__attention_ask", `{"id":41,"status":"pending"}`))
	var seq []string
	for _, op := range ops {
		switch {
		case strings.Contains(op.HTML, "Before I change the retry"):
			seq = append(seq, "before")
		case op.ID == "ask-card-41":
			if op.Op != "replace" || !strings.Contains(op.HTML, `data-ask-card="open"`) || !strings.Contains(op.HTML, `name="option" value="Ship it"`) {
				t.Errorf("the card op: %+v", op)
			}
			seq = append(seq, "card")
		case strings.Contains(op.HTML, "carrying on with the docs"):
			seq = append(seq, "after")
		}
	}
	if strings.Join(seq, ",") != "before,card,after" {
		t.Errorf("ops order %v, want before,card,after", seq)
	}
	for _, c := range []struct{ tool, out string }{
		{"mcp__muster__attention_ask", `{"id":42}`},  // the server refuses it
		{"mcp__muster__attention_list", `{"id":41}`}, // not the ask tool
		{"mcp__muster__attention_ask", ``},           // names none
	} {
		tr := MirrorTranscript{AskCard: card}
		for _, op := range tr.Ops(mirrorAskEvents(c.tool, c.out)) {
			if strings.Contains(op.HTML, "data-ask-card") {
				t.Errorf("%s %q drew a card: %+v", c.tool, c.out, op)
			}
		}
	}
	if !slices.Equal(asked, []int64{41, 42}) {
		t.Errorf("the server was asked about %v, want 41 then 42 (never for another tool, nor a result naming none)", asked)
	}
	// No resolver (a server without the queue): the row alone.
	plain := MirrorTranscript{}
	for _, op := range plain.Ops(mirrorAskEvents("mcp__muster__attention_ask", `{"id":41}`)) {
		if strings.Contains(op.HTML, "data-ask-card") {
			t.Errorf("no resolver drew a card: %+v", op)
		}
	}
}
