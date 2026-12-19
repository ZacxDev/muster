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

// The folded line's words are ONE source: the server writes both forms on the
// count (data-ask-pin-one / data-ask-pin-many), and the script that recounts
// as cards leave reads them there — it spells none of its own.
func TestThePinWordsHaveOneSource(t *testing.T) {
	html := renderString(t, chatLogInner(AgentDetailView{Name: "chief", Status: "running", PinnedAsks: pinnedAsks()}))
	for _, want := range []string{askPinOneAttr + `="1 open ask"`, askPinManyAttr + `="{n} open asks"`, ">3 open asks<"} {
		if !strings.Contains(html, want) {
			t.Errorf("the folded line lacks %s:\n%s", want, html)
		}
	}
	if strings.Contains(askCardJS, "open ask") {
		t.Error("askCardJS spells the folded line's words itself")
	}
}

// 🔴 THE BAR'S "+ NEW CHAT" IS ICON-ONLY BELOW sm, NAMED: its words are
// hidden below sm (aria-label keeps its name) and the chat's name keeps a
// 4rem minimum beside it — the dropdown's own row keeps its words.
func TestTheBarsNewChatIsIconOnlyOnAPhone(t *testing.T) {
	bar := ChiefChatBar{AgentID: 42, SessionID: 6, NewChatModels: []string{"opus"}}
	doc := parseFragment(t, renderString(t, chiefCurrentChat(chiefChatView(ChatSurfacePage, bar, leanPickerSessions()))))
	own := findAttr(doc, chiefBarNewChatAttr)
	plus := findAttr(own, chiefSideChatAttr)
	if plus == nil || attrOf(plus, "aria-label") != "New chat" {
		t.Fatalf("the bar's + has no accessible name")
	}
	var words *html.Node
	walkNodes(plus, func(c *html.Node) bool {
		if c.Type == html.TextNode && strings.TrimSpace(c.Data) == "New chat" {
			words = c.Parent
		}
		return true
	})
	if words == nil || !strings.Contains(attrOf(words, "class"), "hidden sm:inline") {
		t.Errorf("the bar's words are not hidden below sm")
	}
	name := findAttr(doc, chiefCurrentChatNameAttr)
	if name == nil || !strings.Contains(attrOf(name, "class"), "min-w-[4rem]") || !strings.Contains(attrOf(name, "class"), "truncate") {
		t.Errorf("the chat's name has no minimum width")
	}
	list := findAttr(doc, "data-chief-chats")
	if lp := findAttr(list, chiefSideChatAttr); lp == nil || attrOf(lp, "aria-label") != "" {
		t.Errorf("the dropdown's + changed")
	}
}
