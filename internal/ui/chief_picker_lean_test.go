package ui

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// leanPickerSessions are a chief's chats with models on them: the primary (on
// the chief's own model), a side chat on an OpenRouter model (the one open), a
// side chat on a Claude model, and an archived one.
func leanPickerSessions() []SessionView {
	now := time.Now()
	return []SessionView{
		{ID: 5, Title: "Main line", IsDefault: true, LastActive: now.Add(-time.Hour)},
		{ID: 6, Title: "Side one", Active: true, Model: "openrouter/deepseek/deepseek-v4.1-flash", LastActive: now.Add(-time.Minute),
			DefaultPath: "/agents/42/sessions/6/default"},
		{ID: 8, Title: "Side two", Unread: true, Model: "sonnet", LastActive: now.Add(-30 * time.Minute)},
		{ID: 7, Title: "Put away", Archived: true, LastActive: now.Add(-2 * time.Hour)},
	}
}

// TestTheSessionsPickerIsALeanList: the sessions dropdown, on both surfaces,
// on a side chat where every runtime is offered (so Continue is):
//   - no filter chips — no All, no Unread, no per-model chip;
//   - the search and ONE Archived toggle on the search's line;
//   - ONE "New session" control, and "Continue in a new session" only inside
//     the open chat's ⋯ menu, never a control of the list's own;
//   - a ⋯ on the open row alone (6), none on the others;
//   - no model drawn anywhere — not on a row, not on the trigger — though the
//     rows carry their model as a data attribute (a state, not words).
//
// RED at the base: the chip row (All, Unread, Archived, deepseek-v4.1-flash),
// a Continue group of the list's own, a ⋯ on every row and a model badge on
// rows 6 and 8 and the trigger.
func TestTheSessionsPickerIsALeanList(t *testing.T) {
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		bar := ChiefChatBar{SessionID: 6, NewChatModels: []string{"opus", "sonnet", "haiku"}, OpenRouter: true,
			Runtimes: []SessionRuntimeView{{Runtime: "claude-code", Label: "Claude Code"}, {Runtime: "opencode", Label: "OpenRouter"}}}
		v := chiefChatView(surface, bar, leanPickerSessions())
		doc := parseFragment(t, renderString(t, chiefCurrentChat(v)))
		list := findAttr(doc, "data-chief-chats")
		if list == nil {
			t.Fatalf("%s: no sessions list", surface)
		}
		if n := len(allAttr(doc, "data-chief-filter")); n != 0 {
			t.Errorf("%s: %d filter chips, want none", surface, n)
		}
		var buttons []string
		walkNodes(list, func(c *html.Node) bool {
			if c.Type != html.ElementNode {
				return true
			}
			if hasAttr(c, "data-chief-chat-menu") || hasAttr(c, "data-chief-new-chat-menu") {
				return false // the popovers' own items
			}
			if strings.Contains(attrOf(c, "popovertarget"), "chat-menu-") {
				return false // a row's ⋯: counted below
			}
			if c.Data == "button" || c.Data == "summary" {
				buttons = append(buttons, focusNodeText(c))
			}
			return true
		})
		// The list's own controls, in order: the Archived toggle, New
		// session and the four rows' switches (a panel row is a button; a
		// page row is a link, so not listed).
		want := "Archived (1) | +New session"
		if surface == ChatSurfaceChiefPanel {
			want += " | ★Primary | Side one | Side two | Put away"
		}
		if got := strings.Join(buttons, " | "); got != want {
			t.Errorf("%s: the list's own controls are %q, want %q", surface, got, want)
		}
		search := findAttr(list, "data-chief-sessions-search")
		toggle := findAttr(list, "data-chief-archived")
		if search == nil || toggle == nil || toggle.Parent != search.Parent {
			t.Errorf("%s: the Archived toggle is not on the search's line", surface)
		}
		if n := len(allAttr(list, "data-chief-side-chat")); n != 1 {
			t.Errorf("%s: %d New session controls, want 1", surface, n)
		}
		for _, c := range allAttr(doc, "data-chief-continue") {
			in := false
			for p := c.Parent; p != nil; p = p.Parent {
				if hasAttr(p, "data-chief-chat-menu") {
					in = true
				}
			}
			if !in {
				t.Errorf("%s: a Continue control outside the open chat's ⋯ menu", surface)
			}
		}
		if n := len(allAttr(doc, "data-chief-continue")); n != 1 {
			t.Errorf("%s: %d Continue groups, want 1 (in the open chat's ⋯)", surface, n)
		}
		var menus []string
		for _, b := range allAttr(list, "popovertarget") {
			if strings.Contains(attrOf(b, "popovertarget"), "chat-menu-") {
				menus = append(menus, attrOf(b, "popovertarget"))
			}
		}
		wantMenu := "chief-chat-menu-6"
		if surface == ChatSurfaceChiefPanel {
			wantMenu = "chief-panel-chat-menu-6"
		}
		if got := strings.Join(menus, ","); got != wantMenu {
			t.Errorf("%s: row ⋯ menus %q, want %q (the open row's alone)", surface, got, wantMenu)
		}
		// No model drawn: the words of the trigger and of every row.
		trig := findAttr(doc, "data-chief-sessions-trigger")
		if got, want := focusNodeText(trig), "Session: Side one1, 1 unread in other sessions"; got != want {
			t.Errorf("%s: the trigger reads %q, want %q", surface, got, want)
		}
		for _, r := range allAttr(list, "data-chief-chip") {
			row := findAttr(r, "data-chief-chat-row")
			if got := focusNodeText(row); strings.Contains(got, "deepseek") || strings.Contains(got, "sonnet") {
				t.Errorf("%s: row %s draws its model: %q", surface, attrOf(r, "data-chief-chip"), got)
			}
		}
		if got := attrOf(findAttr(list, `data-chief-chat-row`), "data-chief-chip-model"); got != "" {
			t.Errorf("%s: the primary (the chief's own model) carries model %q", surface, got)
		}
		for id, model := range map[string]string{"6": "openrouter/deepseek/deepseek-v4.1-flash", "8": "sonnet"} {
			var got string
			for _, r := range allAttr(list, "data-chief-chat-row") {
				if attrOf(r, "data-chief-chat-row") == id {
					got = attrOf(r, "data-chief-chip-model")
				}
			}
			if got != model {
				t.Errorf("%s: row %s carries model %q, want %q", surface, id, got, model)
			}
		}
	}
}
