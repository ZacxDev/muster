package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// pinnedAsks are three open asks of the chief's, each with options (and so a
// box and Send of its own).
func pinnedAsks() []AskCard {
	var out []AskCard
	for i, title := range []string{"Keep the night build on?", "Release the gate?", "Which repository?"} {
		out = append(out, AskCard{ID: int64(80 + i), Title: title, Status: AskCardOpen, AnswerPath: "/asks/asks/8" + string(rune('0'+i)) + "/answer",
			Options: []string{"Yes", "No"}})
	}
	return out
}

// 🔴 IN A NEW CHAT THE PINNED ASKS ARE ONE LINE: "3 open asks ›", a closed
// <details> holding the same cards — so the chat opens on nothing but that
// line, the empty state and the composer, not on other chats' cards each with
// a box and Send of its own. With a message in the chat the group is drawn
// open, under its heading, as before.
//
// RED at the base: the group was always the open section.
func TestAskPinFoldsToOneLineInANewChat(t *testing.T) {
	newChat := renderString(t, chatLogInner(AgentDetailView{Name: "chief", Status: "running", PinnedAsks: pinnedAsks()}))
	doc := parseFragment(t, newChat)
	pin := findAttr(doc, "data-ask-pin")
	if pin == nil || pin.Data != "details" || hasAttr(pin, "open") || !hasAttr(pin, askPinFoldedAttr) {
		t.Fatalf("a new chat's pin is not a closed <details>:\n%s", newChat)
	}
	var summary *html.Node
	for c := pin.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "summary" {
			summary = c
			break
		}
	}
	if summary == nil {
		t.Fatalf("no line to open it:\n%s", newChat)
	}
	if got := strings.TrimSpace(focusNodeText(summary)); got != "3 open asks›" {
		t.Errorf("the line says %q, want \"3 open asks›\"", got)
	}
	if findAttr(summary, "data-ask-card-send") != nil || findAttr(summary, "data-ask-card-text") != nil {
		t.Error("a card's box or Send is on the folded line")
	}
	// The same cards, inside it.
	if n := len(allAttr(pin, "data-ask-card-row")); n != 3 {
		t.Errorf("%d cards inside the fold, want 3", n)
	}
	// A chat with a message: the open group, under its heading.
	open := renderString(t, chatLogInner(AgentDetailView{Name: "chief", Status: "running", PinnedAsks: pinnedAsks(),
		Messages: []ChatLine{{Role: "user", Content: "hello", ID: 1, Typed: true}}}))
	odoc := parseFragment(t, open)
	op := findAttr(odoc, "data-ask-pin")
	if op == nil || op.Data != "section" || hasAttr(op, askPinFoldedAttr) || !strings.Contains(open, ">"+AskPinHeading+"</h2>") {
		t.Errorf("a chat with a message does not draw the open group:\n%s", open)
	}
	for n, want := range map[int]string{1: "1 open ask", 2: "2 open asks", 12: "12 open asks"} {
		if got := AskPinFoldedWords(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
}
