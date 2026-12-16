package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SERVER HALF OF A QUESTION CARD'S MICROPHONE (ui/dictate.go
// dictateBoxFor): the cards draw a mic only when handed the microphone path,
// so these pin that the server hands it — while dictation is on, and only
// then. RED at the base: no card was handed one.

// TestAQuestionCardsOtherBoxHasTheMicWhileDictationIsOn: a mirrored
// session's pending AskUserQuestion, as the Rendered view's live region polls
// it (handleMirrorAsks), draws a mic on every "Other" box with a
// speech-to-text service, and none without one.
func TestAQuestionCardsOtherBoxHasTheMicWhileDictationIsOn(t *testing.T) {
	_, s, ts := askServer(t, true)
	s.ext.Transcriber = stubTranscriber{}
	register(t, ts)
	card := region(t, s, ts, `data-ask-state="pending"`)
	if n := strings.Count(card, `data-dictate="`+ui.TranscribePath+`"`); n != len(gateQs(t)) {
		t.Errorf("%d mics on the pending card, want one per question's Other box (%d):\n%s", n, len(gateQs(t)), card)
	}
	if !strings.Contains(card, `-other-text" data-dictate-note=`) {
		t.Errorf("no mic addresses an Other box:\n%s", card)
	}

	// The other place a card is written: the answer post's redraw
	// (writeAskLive), which draws the form again on a card left answerable.
	rec := httptest.NewRecorder()
	s.writeAskLive(rec, http.StatusConflict, ui.MirrorAskLiveView{Ref: ui.MirrorRef{Host: "ws", Session: "main", Window: "@1"},
		ToolID: "toolu_redraw", State: ui.AskStatePending, Questions: gateQs(t)})
	if n := strings.Count(rec.Body.String(), `data-dictate="`+ui.TranscribePath+`"`); n != len(gateQs(t)) {
		t.Errorf("%d mics on a redrawn card, want %d:\n%s", n, len(gateQs(t)), rec.Body.String())
	}

	// CONTROL: the same card on a server with no speech-to-text service.
	_, off, offTS := askServer(t, true)
	register(t, offTS)
	if c := region(t, off, offTS, `data-ask-state="pending"`); strings.Contains(c, "data-dictate") {
		t.Errorf("a card drew a mic with dictation off:\n%s", c)
	}
}

// TestAnAnswerableInlineCardCarriesTheMic: askCardOf, THE composer of an
// inline ask card, hands an answerable card the microphone path while
// dictation is on, and not while it is off.
func TestAnAnswerableInlineCardCarriesTheMic(t *testing.T) {
	s, now := mentionServer(t)
	a := mentionAskRows(now)[askPlain]
	if c, ok := s.askCardOf(cardsAs(1), a, askCardOwn); !ok || c.AnswerPath == "" || c.Dictate != "" {
		t.Fatalf("with dictation off: %+v", c)
	}
	s.ext.Transcriber = stubTranscriber{}
	c, ok := s.askCardOf(cardsAs(1), a, askCardOwn)
	if !ok || c.AnswerPath == "" || c.Dictate != ui.TranscribePath {
		t.Fatalf("the owner's answerable card: Dictate %q, AnswerPath %q", c.Dictate, c.AnswerPath)
	}
	if inline, _ := ui.AskCardHTML(c); !strings.Contains(inline, `data-dictate-input="akf-501-t"`) {
		t.Errorf("the card's box has no mic:\n%s", inline)
	}
	// INVARIANT GUARD, not regression coverage: askCardOf returns a link
	// holder's card at its ViaSessionLink exit, before the box (AnswerPath)
	// and so before the mic is ever set, so this cannot go red by a change to
	// the mic's own guard. It pins only that the early exit stays ahead of it.
	if w, ok := s.askCardOf(linkWatcher(1), a, askCardOwn); !ok || w.Dictate != "" {
		t.Errorf("a link holder's card (no box) was handed the mic: %+v", w)
	}
}

// TestEveryChatLogDrawsTheChiefsCardWithItsMic: withChatLogLive fills every
// renderer of #chat-log (the page, the chief panel, the refetch, the view
// strip), so a waiting ask_owner card's "Other" box keeps its mic on the
// refetch too — which built its view with no microphone path, and took the
// mic away from the card the page had drawn. This builds the refetch's view;
// the strip's own reveal of the mic its script puts on the page is pinned in
// internal/ui (TestTheChiefStripShowsItsCardsMics).
func TestEveryChatLogDrawsTheChiefsCardWithItsMic(t *testing.T) {
	srv, _ := viewServer(t, nil)
	srv.ext.Transcriber = stubTranscriber{}
	args := `{"question":"Which runtime?","options":[{"label":"Claude"},{"label":"Other model"}]}`
	v := ui.AgentDetailView{Name: "chief", Status: "running", Messages: []ui.ChatLine{
		{Role: "user", Content: "start an agent", Typed: true, ID: 1},
		{Role: "assistant", Kind: "tool_call", ToolID: "call_q", ToolName: ui.OwnerAskTool, Content: args, ID: 2},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_q", ToolName: ui.OwnerAskTool, ToolOK: true, Content: `{"asked":true}`, ID: 3},
	}}
	srv.withChatLogLive(context.Background(), &v, agents.ChatSession{})
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `data-dictate="`+ui.TranscribePath+`"`) {
		t.Errorf("the refetched log's question card has no mic:\n%s", body)
	}
	// CONTROL: no speech-to-text service, no mic.
	srv.ext.Transcriber = nil
	v.Dictate = ui.TranscribePath
	srv.withChatLogLive(context.Background(), &v, agents.ChatSession{})
	if off, _, _ := ui.ChatLogBody(v); strings.Contains(string(off), "data-dictate") {
		t.Error("a mic with dictation off")
	}
}
