package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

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
