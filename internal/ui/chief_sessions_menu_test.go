package ui

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// The sessions dropdown's per-row ⋯ menus (docs/chief.md "Primary and side
// chats"), drawn while the operator is on side chat 8 — so every other row's
// menu acts on a chat that is NOT open. Every expectation is a literal: the
// attribute names and routes are spelled out, not read from the code under
// test.

// rowMenuSessions are chiefSheetSessions(8) plus a side chat that is still
// untitled ("New chat").
func rowMenuSessions() []SessionView {
	s := chiefSheetSessions(8)
	return append(s, SessionView{ID: 9, LastActive: time.Now().Add(-3 * time.Hour)})
}

// menuItems is the words of menu's menuitems, in order.
func menuItems(menu *html.Node) []string {
	var out []string
	for _, n := range allAttr(menu, "role") {
		if attrOf(n, "role") == "menuitem" {
			out = append(out, focusNodeText(n))
		}
	}
	return out
}

// hxPosts is every hx-post under n, in order (as the browser reads them:
// entities decoded).
func hxPosts(n *html.Node) []string {
	var out []string
	for _, p := range allAttr(n, "hx-post") {
		out = append(out, attrOf(p, "hx-post"))
	}
	return out
}

// TestEachRowsMenuHoldsItsOwnChatsActions: EVERY row has its own ⋯ (a 44px
// target), whichever chat is open, and its menu holds that chat's actions,
// each naming the chat on screen (current=8), so none moves the operator:
//
//	primary (5)            Fresh primary
//	side, offered (6)      Make primary · Archive · Rename
//	side, open (8)         Archive · Rename   (no runtime offered: no Continue)
//	archived (7)           Unarchive · Rename
//	side, untitled (9)     Archive · Rename
//
// No menu asks a native confirm. RED at the base: only row 8 had a ⋯, and no
// menu had Rename.
func TestEachRowsMenuHoldsItsOwnChatsActions(t *testing.T) {
	for _, c := range []struct {
		surface ChatSurface
		prefix  string
		posts   map[string][]string
	}{
		{ChatSurfacePage, "chief-chat-menu-", map[string][]string{
			"5": {"/agents/42/sessions/fresh-primary?primary=5&current=8"},
			"6": {"/agents/42/sessions/6/default?current=8", "/agents/42/sessions/6/archive?current=8"},
			"8": {"/agents/42/sessions/8/archive?current=8"},
			"7": {"/agents/42/sessions/7/unarchive?current=8"},
			"9": {"/agents/42/sessions/9/archive?current=8"},
		}},
		{ChatSurfaceChiefPanel, "chief-panel-chat-menu-", map[string][]string{
			"5": {"/agents/42/sessions/fresh-primary?primary=5&surface=chief-panel&current=8"},
			"6": {"/agents/42/sessions/6/default?surface=chief-panel&current=8", "/agents/42/sessions/6/archive?surface=chief-panel&current=8"},
			"8": {"/agents/42/sessions/8/archive?surface=chief-panel&current=8"},
			"7": {"/agents/42/sessions/7/unarchive?surface=chief-panel&current=8"},
			"9": {"/agents/42/sessions/9/archive?surface=chief-panel&current=8"},
		}},
	} {
		items := map[string]string{
			"5": "Fresh primary",
			"6": "Make primary | Archive | Rename",
			"8": "Archive | Rename",
			"7": "Unarchive | Rename",
			"9": "Archive | Rename",
		}
		doc := parseFragment(t, renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 8}, "chiefy", rowMenuSessions(), c.surface)))
		var triggers []string
		for _, b := range allAttr(doc, "popovertarget") {
			if id := attrOf(b, "popovertarget"); strings.HasPrefix(id, c.prefix) {
				triggers = append(triggers, strings.TrimPrefix(id, c.prefix))
				if !nodeHasClass(b, "h-11") || !nodeHasClass(b, "w-11") {
					t.Errorf("%s: row %s's ⋯ is not a 44px target: %q", c.surface, strings.TrimPrefix(id, c.prefix), attrOf(b, "class"))
				}
			}
		}
		if got := strings.Join(triggers, ","); got != "5,6,8,9,7" {
			t.Errorf("%s: ⋯ on rows %q, want 5,6,8,9,7 (every row)", c.surface, got)
		}
		for sid, want := range items {
			menu := byID(doc, c.prefix+sid)
			if menu == nil || !hasAttr(menu, "data-chief-chat-menu") {
				t.Errorf("%s: row %s has no ⋯ menu", c.surface, sid)
				continue
			}
			if got := strings.Join(menuItems(menu), " | "); got != want {
				t.Errorf("%s: row %s's menu is %q, want %q", c.surface, sid, got, want)
			}
			if got, want := strings.Join(hxPosts(menu), " "), strings.Join(c.posts[sid], " "); got != want {
				t.Errorf("%s: row %s's menu posts %q, want %q", c.surface, sid, got, want)
			}
			if n := len(allAttr(menu, "hx-confirm")); n != 0 {
				t.Errorf("%s: row %s's menu asks %d native confirms", c.surface, sid, n)
			}
		}
	}
}

// TestRenameTurnsItsRowIntoAFormThatPostsToTheRenameRoute: a side or archived
// row's ⋯ has Rename (closing the menu as it is picked: data-menu-close),
// naming its chat; the row carries its own rename form, HIDDEN as drawn,
// prefilled with the title the row draws ("" for a "New chat"), bounded to 60
// characters, posting name to the chat's rename route with the open chat
// (current=8), with Save and Cancel. The primary's row has neither: it is
// labelled "Primary" whatever its title. RED at the base: no Rename, no form.
func TestRenameTurnsItsRowIntoAFormThatPostsToTheRenameRoute(t *testing.T) {
	for _, c := range []struct {
		surface ChatSurface
		post    func(sid string) string
	}{
		{ChatSurfacePage, func(sid string) string { return "/agents/42/sessions/" + sid + "/rename?current=8" }},
		{ChatSurfaceChiefPanel, func(sid string) string { return "/agents/42/sessions/" + sid + "/rename?surface=chief-panel&current=8" }},
	} {
		doc := parseFragment(t, renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 8}, "chiefy", rowMenuSessions(), c.surface)))
		rows := map[string]*html.Node{}
		for _, li := range allAttr(doc, "data-chief-chip") {
			rows[attrOf(li, "data-chief-chip")] = li
		}
		for _, r := range []struct{ sid, value string }{{"6", "Side one"}, {"8", "Side two"}, {"7", "Put away"}, {"9", ""}} {
			row := rows[r.sid]
			if row == nil {
				t.Fatalf("%s: no row %s", c.surface, r.sid)
			}
			var item *html.Node
			for _, n := range allAttr(row, "data-chief-rename") {
				item = n
			}
			if item == nil || attrOf(item, "data-chief-rename") != r.sid || attrOf(item, "role") != "menuitem" ||
				!hasAttr(item, "data-menu-close") || focusNodeText(item) != "Rename" || item.Data != "button" || attrOf(item, "type") != "button" {
				t.Errorf("%s: row %s's ⋯ has no Rename item naming it", c.surface, r.sid)
			}
			forms := allAttr(row, "data-chief-rename-form")
			if len(forms) != 1 {
				t.Errorf("%s: row %s has %d rename forms, want 1", c.surface, r.sid, len(forms))
				continue
			}
			f := forms[0]
			if f.Data != "form" || attrOf(f, "data-chief-rename-form") != r.sid || !hasAttr(f, "hidden") {
				t.Errorf("%s: row %s's rename form is not a hidden form naming it", c.surface, r.sid)
			}
			if got := attrOf(f, "hx-post"); got != c.post(r.sid) {
				t.Errorf("%s: row %s's rename posts %q, want %q", c.surface, r.sid, got, c.post(r.sid))
			}
			var box *html.Node
			for _, in := range allAttr(f, "name") {
				if in.Data == "input" && attrOf(in, "name") == "name" {
					box = in
				}
			}
			if box == nil || attrOf(box, "type") != "text" || attrOf(box, "value") != r.value || attrOf(box, "maxlength") != "60" ||
				attrOf(box, "placeholder") != "New chat" {
				t.Errorf("%s: row %s's name box is not a text box holding %q, maxlength 60, placeholder New chat", c.surface, r.sid, r.value)
			}
			var buttons []string
			for _, b := range allAttr(f, "type") {
				if b.Data == "button" {
					buttons = append(buttons, attrOf(b, "type")+":"+focusNodeText(b))
				}
			}
			if got := strings.Join(buttons, " "); got != "submit:Save button:Cancel" {
				t.Errorf("%s: row %s's rename form buttons are %q, want Save (submit) and Cancel", c.surface, r.sid, got)
			}
		}
		if n := len(allAttr(rows["5"], "data-chief-rename")) + len(allAttr(rows["5"], "data-chief-rename-form")); n != 0 {
			t.Errorf("%s: the primary's row offers Rename", c.surface)
		}
	}
	// A team's shared room: no ⋯ and no rename form on any row.
	doc := parseFragment(t, renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 8, SharedRoom: true}, "chiefy", rowMenuSessions(), ChatSurfacePage)))
	if n := len(allAttr(doc, "data-chief-chat-menu")) + len(allAttr(doc, "data-chief-rename-form")); n != 0 {
		t.Errorf("a shared room's rows draw %d menus or rename forms, want none", n)
	}
}

// TestFreshPrimaryConfirmsInsideItsMenu: the primary's Fresh primary is the
// summary of a two-step <details> in its ⋯ — it posts nothing itself — whose
// second step says the confirmation's words and holds "Start fresh primary"
// (the one control that posts, to the fresh-primary route naming the primary
// it replaces and the open chat) and a Cancel that posts nothing. No native
// confirm. On the primary itself (5) and from another chat (8). RED at the
// base: one submit button carrying hx-confirm (and, from 8, no ⋯ on the
// primary at all).
func TestFreshPrimaryConfirmsInsideItsMenu(t *testing.T) {
	const words = "Start a fresh primary chat? This one is archived (its history is kept), the chief writes a short " +
		"handover here and starts the new one with it, and every delivery goes to the new chat from now on."
	wants := map[int64]string{
		5: "submit:Start fresh primary→/agents/42/sessions/fresh-primary?primary=5&current=5 button:Cancel→",
		8: "submit:Start fresh primary→/agents/42/sessions/fresh-primary?primary=5&current=8 button:Cancel→",
	}
	for _, open := range []int64{5, 8} {
		bar := ChiefChatBar{AgentID: 42, SessionID: open, Primary: open == 5}
		sessions := rowMenuSessions()
		for i := range sessions {
			sessions[i].Active = sessions[i].ID == open
		}
		doc := parseFragment(t, renderString(t, sessionsPanel(&bar, "chiefy", sessions, ChatSurfacePage)))
		menu := byID(doc, "chief-chat-menu-5")
		if menu == nil {
			t.Errorf("on %d: the primary's row has no ⋯ menu", open)
			continue
		}
		steps := allAttr(menu, "data-chief-fresh-primary-step")
		if len(steps) != 1 || steps[0].Data != "details" || hasAttr(steps[0], "open") {
			t.Errorf("on %d: Fresh primary is not one closed <details> in the menu (%d)", open, len(steps))
			continue
		}
		step := steps[0]
		item := findAttr(step, "data-chief-fresh-primary")
		if item == nil || item.Data != "summary" || attrOf(item, "role") != "menuitem" || focusNodeText(item) != "Fresh primary" || insideTag(item, "form") {
			t.Errorf("on %d: Fresh primary's item is not its step's summary, outside any form", open)
		}
		var says []string
		for _, p := range allAttr(step, "class") {
			if p.Data == "p" {
				says = append(says, focusNodeText(p))
			}
		}
		if got := strings.Join(says, " | "); got != words {
			t.Errorf("on %d: the step says %q, want %q", open, got, words)
		}
		var controls []string
		for _, b := range allAttr(step, "type") {
			if b.Data != "button" {
				continue
			}
			post := ""
			for p := b.Parent; p != nil; p = p.Parent {
				if p.Type == html.ElementNode && p.Data == "form" {
					post = attrOf(p, "hx-post")
				}
			}
			controls = append(controls, attrOf(b, "type")+":"+focusNodeText(b)+"→"+post)
		}
		if got := strings.Join(controls, " "); got != wants[open] {
			t.Errorf("on %d: the step's controls are %q, want %q", open, got, wants[open])
		}
		if n := len(allAttr(doc, "hx-confirm")); n != 0 {
			t.Errorf("on %d: %d native confirms in the list, want none", open, n)
		}
	}
}

// TestTheRenameBoxHoldsTheStoredTitleNotTheDrawnOne: a title with markdown
// ("C++ *notes*") is DRAWN stripped on its row ("C++ notes"), but its rename
// box holds it as stored, so an unchanged Save keeps it. RED when the box is
// prefilled with the drawn form.
func TestTheRenameBoxHoldsTheStoredTitleNotTheDrawnOne(t *testing.T) {
	sessions := []SessionView{
		{ID: 5, Title: "Main line", IsDefault: true},
		{ID: 6, Title: "C++ *notes*", Active: true},
	}
	doc := parseFragment(t, renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 6}, "chiefy", sessions, ChatSurfacePage)))
	var row *html.Node
	for _, li := range allAttr(doc, "data-chief-chip") {
		if attrOf(li, "data-chief-chip") == "6" {
			row = li
		}
	}
	if row == nil {
		t.Fatal("no row 6")
	}
	if got := focusNodeText(findAttr(row, "data-chief-chat-row")); got != "C++ notes" {
		t.Errorf("control: the row draws %q, want the stripped %q", got, "C++ notes")
	}
	var value string
	for _, in := range allAttr(row, "name") {
		if in.Data == "input" && attrOf(in, "name") == "name" {
			value = attrOf(in, "value")
		}
	}
	if value != "C++ *notes*" {
		t.Errorf("the rename box holds %q, want the stored %q", value, "C++ *notes*")
	}
}
