package ui

import (
	"strings"
	"testing"
)

// THE OPERATOR'S REPORT: in the chief's newest chat — an
// opencode session (runtime opencode, an OpenRouter model) — the chief called
// ask_owner, and the Rendered view drew no question card to answer it with.
//
// The rows below are that session's shape, read from the live database
// (chat_messages of the session, ids 11586–11591), with the question's private
// details replaced: opencode names muster's MCP tools `muster_<tool>`, so the
// call is stored as muster_ask_owner; every opencode tool result is stored
// EMPTY (ccd's ocTurnOutcome passes no output); the run of reads before it is
// muster_* calls too.

// ocAskArgs is the real call's shape: four options, each with a description.
const ocAskArgs = `{"question":"Six things are waiting on you. Which do you want to clear first?","options":[` +
	`{"label":"Fix the relay","description":"Check the relay's sign-in so two asks can be filed again."},` +
	`{"label":"Decide the backfill","description":"Pick the path for the backfill PR."},` +
	`{"label":"Approve the profile","description":"Green-light the five-line profile in the open PR."},` +
	`{"label":"Answer the officer question","description":"Tell the session whether that server runs officers."}]}`

func ocAskRows(extra ...ChatLine) []ChatLine {
	return append([]ChatLine{
		{Role: "user", Content: "Check again.", Typed: true, ID: 11574},
		{Role: "assistant", Kind: "tool_call", ToolID: "call_a", ToolName: "muster_attention_list", Content: `{"limit":40}`, ID: 11576},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_a", ToolName: "muster_attention_list", ToolOK: true, Content: "", ID: 11577},
		{Role: "assistant", Content: "**Checked again.** The fleet is in the same shape.", ID: 11586},
		{Role: "assistant", Kind: "tool_call", ToolID: "call_cf078736dd174a669fada20d", ToolName: "muster_ask_owner", Content: ocAskArgs, ID: 11587},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_cf078736dd174a669fada20d", ToolName: "muster_ask_owner", ToolOK: true, Content: "", ID: 11588},
		{Role: "assistant", Content: "I've put the choice on your screen — pick one and I'll take it from there.", ID: 11589},
	}, extra...)
}

// TestAnOpencodeChiefSessionsAskOwnerIsAQuestionCard: the stored
// muster_ask_owner call is drawn as the question card — waiting, one button
// per option carrying the label it sends, each option's description under it —
// and NOT as a plain tool row. Red at origin/main 0e397198 (the call was a
// plain "Asked you a question" row: musterToolIs knew only the bare and the
// mcp__muster__ spellings).
func TestAnOpencodeChiefSessionsAskOwnerIsAQuestionCard(t *testing.T) {
	doc := ccRenderLog(t, AgentDetailView{Name: "chief", Messages: ocAskRows()})
	cards := ccWithAttr(doc, "data-owner-ask", "")
	if len(cards) != 1 {
		t.Fatalf("%d question cards, want 1 (the opencode session's muster_ask_owner was not drawn as a card)", len(cards))
	}
	card := cards[0]
	if st, _ := ccAttr(card, "data-owner-ask-state"); st != OwnerAskWaiting {
		t.Errorf("state %q, want %q", st, OwnerAskWaiting)
	}
	if id, _ := ccAttr(card, "data-tool-id"); id != "call_cf078736dd174a669fada20d" {
		t.Errorf("card is for tool %q", id)
	}
	for _, row := range ccWithAttr(doc, "data-tool-row", "") {
		if strings.Contains(ccText(row), "Asked you a question") {
			t.Errorf("the ask is ALSO drawn as a tool row: %q", ccText(row))
		}
	}
	var labels []string
	for _, b := range ccWithAttr(card, "data-owner-ask-pick", "") {
		v, _ := ccAttr(b, "data-owner-ask-pick")
		labels = append(labels, v)
	}
	if got := strings.Join(labels, "|"); got != "Fix the relay|Decide the backfill|Approve the profile|Answer the officer question" {
		t.Errorf("option buttons send %q", got)
	}
	if txt := ccText(card); !strings.Contains(txt, "Pick the path for the backfill PR.") {
		t.Errorf("an option's description is missing from the card: %q", txt)
	}
	if n := len(ccWithAttr(card, "data-owner-ask-form", "")); n != 1 {
		t.Errorf("%d answer forms on the waiting card, want 1", n)
	}
}

// TestAnOpencodeChiefSessionsAskOwnerIsAnsweredByTheNextTypedLine: the
// owner's next typed line (here the one they actually typed, row 11591)
// answers the card in the chat — the card shows it as their answer.
func TestAnOpencodeChiefSessionsAskOwnerIsAnsweredByTheNextTypedLine(t *testing.T) {
	answer := "Check if the posts are still blocked."
	doc := ccRenderLog(t, AgentDetailView{Name: "chief", Messages: ocAskRows(
		ChatLine{Role: "user", Content: answer, Typed: true, ID: 11591})})
	cards := ccWithAttr(doc, "data-owner-ask", "")
	if len(cards) != 1 {
		t.Fatalf("%d question cards, want 1", len(cards))
	}
	if st, _ := ccAttr(cards[0], "data-owner-ask-state"); st != OwnerAskAnswered {
		t.Errorf("state %q, want %q", st, OwnerAskAnswered)
	}
	a := ccWithAttr(cards[0], "data-owner-ask-answer", "")
	if len(a) != 1 || !strings.Contains(ccText(a[0]), answer) {
		t.Errorf("answer line %v, want it to carry %q", a, answer)
	}
}

// TestMusterToolIsReadsEverySpellingAndNoOtherServer pins the predicate's
// set, both ways: every runtime's spelling of muster's tool is it, and the
// same tool of ANOTHER MCP server (or a near miss) is not — so widening it
// cannot turn another server's ask_owner into a card.
func TestMusterToolIsReadsEverySpellingAndNoOtherServer(t *testing.T) {
	for _, n := range []string{"ask_owner", "mcp__muster__ask_owner", "muster_ask_owner"} {
		if !MusterToolIs(n, OwnerAskTool) {
			t.Errorf("MusterToolIs(%q) = false, want true", n)
		}
	}
	for _, n := range []string{"mcp__other__ask_owner", "other_ask_owner", "muster_ask_owner_x", "musterask_owner", "mcp__muster_ask_owner", ""} {
		if MusterToolIs(n, OwnerAskTool) {
			t.Errorf("MusterToolIs(%q) = true, want false", n)
		}
	}
	// And the card follows the predicate: another server's ask_owner is a row.
	rows := ocAskRows()
	for i := range rows {
		if rows[i].ToolName == "muster_ask_owner" {
			rows[i].ToolName = "other_ask_owner"
		}
	}
	doc := ccRenderLog(t, AgentDetailView{Name: "chief", Messages: rows})
	if n := len(ccWithAttr(doc, "data-owner-ask", "")); n != 0 {
		t.Errorf("another server's ask_owner drew %d question card(s)", n)
	}
}
