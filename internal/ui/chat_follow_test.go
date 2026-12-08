package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// THE "NEW MESSAGES" BUTTON (chatNewMessages). agentChatScript shows it while
// the reader is scrolled up and something new arrives, and a press takes the
// chat back to its end; e2e chat-scroll-bottom.spec.ts drives that in a
// browser. These pin the markup the script relies on, on every surface that
// shares the chat pane: the chief's page, the chief panel, a worker's page.

// chatPaneSurfaces is every chat pane agentChatPane draws, by name.
func chatPaneSurfaces() map[string]AgentDetailView {
	return map[string]AgentDetailView{
		"chief page":   chiefChatView(ChatSurfacePage, ChiefChatBar{SessionID: 5, Primary: true}, chiefSheetSessions(5)),
		"chief panel":  chiefChatView(ChatSurfaceChiefPanel, ChiefChatBar{SessionID: 6}, chiefSheetSessions(6)),
		"worker agent": {ID: 1, Name: "w", ActiveSessionID: 3},
	}
}

// paneElements parses a rendered pane: every element in document order, and
// each element's nearest ancestor with an id (for "is it inside #chat-log").
func paneElements(t *testing.T, pane string) []*html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(pane))
	if err != nil {
		t.Fatal(err)
	}
	var out []*html.Node
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

func withID(els []*html.Node, id string) (found []*html.Node, at []int) {
	for i, n := range els {
		if v, ok := nodeAttr(n, "id"); ok && v == id {
			found = append(found, n)
			at = append(at, i)
		}
	}
	return found, at
}

func insideID(n *html.Node, id string) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if v, ok := nodeAttr(p, "id"); ok && v == id {
			return true
		}
	}
	return false
}

// TestEveryChatPaneDrawsTheNewMessagesButton: one button per pane, a real
// <button type="button"> (its role is the element's own: no role attribute
// overrides it), named by ChatNewMessagesLabel, controlling #chat-log, drawn
// hidden, and placed between #chat-log and #chat-form — never inside
// #chat-log, whose refetch replaces every child.
func TestEveryChatPaneDrawsTheNewMessagesButton(t *testing.T) {
	if ChatNewMessagesLabel == "" || ChatNewMessagesID == "" {
		t.Fatal("the button's id or accessible name is empty")
	}
	for name, v := range chatPaneSurfaces() {
		t.Run(name, func(t *testing.T) {
			els := paneElements(t, renderPane(t, v))
			btns, at := withID(els, ChatNewMessagesID)
			if len(btns) != 1 {
				t.Fatalf("want one #%s, got %d", ChatNewMessagesID, len(btns))
			}
			b := btns[0]
			if b.Data != "button" {
				t.Errorf("#%s is a <%s>, want a <button>", ChatNewMessagesID, b.Data)
			}
			if typ, _ := nodeAttr(b, "type"); typ != "button" {
				t.Errorf("type=%q, want button (a submit inside the pane would post the chat form)", typ)
			}
			if role, ok := nodeAttr(b, "role"); ok {
				t.Errorf("role=%q overrides the button's own role", role)
			}
			if label, _ := nodeAttr(b, "aria-label"); label != ChatNewMessagesLabel {
				t.Errorf("aria-label=%q, want ChatNewMessagesLabel", label)
			}
			if ctl, _ := nodeAttr(b, "aria-controls"); ctl != "chat-log" {
				t.Errorf("aria-controls=%q, want chat-log", ctl)
			}
			if _, hidden := nodeAttr(b, "hidden"); !hidden {
				t.Error("the button is drawn shown: it must start hidden (nothing new has arrived on open)")
			}
			// .press:active is transform: scale(.97), which replaces any
			// transform utility on the same element: a press would move it
			// out from under the finger (a phone's tap then misses it).
			if cls, _ := nodeAttr(b, "class"); hasClass(cls, "press") {
				for _, c := range strings.Fields(cls) {
					c = strings.TrimPrefix(strings.TrimPrefix(c, "-"), "!")
					if strings.HasPrefix(c, "translate-") || strings.HasPrefix(c, "scale-") || strings.HasPrefix(c, "rotate-") || strings.HasPrefix(c, "transform") {
						t.Errorf("a .press button carries the transform utility %q, which its :active scale replaces", c)
					}
				}
			}
			if insideID(b, "chat-log") {
				t.Error("the button is inside #chat-log, whose refetch swaps every child")
			}
			_, logAt := withID(els, "chat-log")
			_, formAt := withID(els, "chat-form")
			if len(logAt) != 1 || len(formAt) != 1 {
				t.Fatalf("want one #chat-log and one #chat-form, got %d and %d", len(logAt), len(formAt))
			}
			if !(logAt[0] < at[0] && at[0] < formAt[0]) {
				t.Errorf("document order: #chat-log %d, button %d, #chat-form %d; want the button between them", logAt[0], at[0], formAt[0])
			}
			// The polite live region that says the button appeared: one, a
			// status, empty on open (nothing new yet), and outside #chat-log.
			says, _ := withID(els, ChatNewMessagesStatusID)
			if len(says) != 1 {
				t.Fatalf("want one #%s, got %d", ChatNewMessagesStatusID, len(says))
			}
			if role, _ := nodeAttr(says[0], "role"); role != "status" {
				t.Errorf("live region role=%q, want status", role)
			}
			if live, _ := nodeAttr(says[0], "aria-live"); live != "polite" {
				t.Errorf("live region aria-live=%q, want polite", live)
			}
			if says[0].FirstChild != nil {
				t.Error("the live region says something on open")
			}
			if insideID(says[0], "chat-log") {
				t.Error("the live region is inside #chat-log, whose refetch swaps every child")
			}
		})
	}
}
