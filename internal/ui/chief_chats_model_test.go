package ui

import (
	"regexp"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// THE "+" MODEL MENU AND THE CHIP'S MODEL TAG (chiefNewChatChip,
// chiefChipModelTag).

var (
	newChatEntryRE = regexp.MustCompile(`<form hx-post="([^"]+)"[^>]*class="contents">(<input type="hidden" name="model" value="([^"]*)">)?<button type="submit" ` +
		`data-chief-new-chat-model="([^"]*)" role="menuitem"[^>]*>([^<]*)</button></form>`)
)

// TestThePlusStartsAChatAtOnceAndItsChevronPicksAModel: "+ New chat" is ONE
// TAP to a new chat on the chief's own model — a submit posting no model to
// the side chat route on the strip's surface — and, where a model may be
// picked (NewChatModels), a chevron beside it is the popover trigger for a menu
// whose first entry NAMES the chief's own model (no bare "Default") and then
// each model, in order, each entry a form posting its model. The models and
// the default are the bar's own (values the renderer cannot know: a mutant
// hardcoding either fails).
//
// RED at the base: the "+" was the menu's trigger, and the first entry said
// "Default".
func TestThePlusStartsAChatAtOnceAndItsChevronPicksAModel(t *testing.T) {
	for _, c := range []struct {
		surface ChatSurface
		path    string
		menuID  string
	}{
		{ChatSurfacePage, "/agents/42/sessions/side", "chief-new-chat-menu"},
		{ChatSurfaceChiefPanel, "/agents/42/sessions/side?surface=chief-panel", "chief-panel-new-chat-menu"},
	} {
		t.Run(c.menuID, func(t *testing.T) {
			bar := &ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true, NewChatModels: []string{"sonnet", "claude-test-model-9", "haiku"},
				DefaultModel: "claude-test-default-7"}
			html := renderString(t, sessionsPanel(bar, "chiefy", chiefSheetSessions(5), c.surface))
			plus := regexp.MustCompile(`<form hx-post="` + regexp.QuoteMeta(c.path) + `"[^>]*class="contents"><button type="submit" data-chief-side-chat="" title="New chat"[^>]*>` +
				`<span aria-hidden="true"[^>]*>\+</span><span>New chat</span></button></form>`)
			if !plus.MatchString(html) {
				t.Errorf("the \"+\" is not one tap to a new chat:\n%s", html)
			}
			if regexp.MustCompile(`data-chief-side-chat="" popovertarget`).MatchString(html) {
				t.Error("the \"+\" still opens the model menu first")
			}
			chev := `<button type="button" data-chief-new-chat-models="" popovertarget="` + c.menuID + `" aria-haspopup="menu"`
			if !strings.Contains(html, chev) {
				t.Errorf("no model chevron opening %q:\n%s", c.menuID, html)
			}
			if !strings.Contains(html, `<div id="`+c.menuID+`" data-chief-new-chat-menu="" popover="auto" role="menu"`) {
				t.Errorf("no popover menu %q", c.menuID)
			}
			var got []string
			for _, m := range newChatEntryRE.FindAllStringSubmatch(html, -1) {
				if m[1] != c.path {
					t.Errorf("entry %q posts to %q, want %q", m[5], m[1], c.path)
				}
				if m[3] != m[4] {
					t.Errorf("entry %q posts model %q but is marked %q", m[5], m[3], m[4])
				}
				got = append(got, m[4]+"="+m[5])
			}
			want := []string{"=claude-test-default-7 (default)", "sonnet=Sonnet", "claude-test-model-9=claude-test-model-9", "haiku=Haiku"}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("the menu's entries are %q, want %q", got, want)
			}
		})
	}
	// No turn has said which model the chief's own is: the entry says so, in
	// words — never a bare "Default".
	html := renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true, NewChatModels: []string{"opus"}},
		"chiefy", chiefSheetSessions(5), ChatSurfacePage))
	if !strings.Contains(html, `data-chief-new-chat-model="" role="menuitem"`) || !strings.Contains(html, "Your account&#39;s default model") ||
		strings.Contains(html, ">Default<") {
		t.Errorf("the unknown default:\n%s", html)
	}
}

// TestTheBarHasItsOwnNewChat: "+ New chat" is on the bar over the transcript
// itself, beside the chat's name, not only inside the dropdown: the same one
// tap (a submit posting no model to the side chat route), its chevron opening
// a menu of its own id — and none in a team's shared room, where the server
// refuses a member a new chat.
//
// RED at the base: the bar held the dropdown's trigger and nothing else.
func TestTheBarHasItsOwnNewChat(t *testing.T) {
	for _, c := range []struct {
		surface ChatSurface
		path    string
		menuID  string
	}{
		{ChatSurfacePage, "/agents/42/sessions/side", "chief-bar-new-chat-menu"},
		{ChatSurfaceChiefPanel, "/agents/42/sessions/side?surface=chief-panel", "chief-panel-bar-new-chat-menu"},
	} {
		bar := ChiefChatBar{AgentID: 42, SessionID: 6, NewChatModels: []string{"opus"}, DefaultModel: "claude-test-default-7"}
		doc := parseFragment(t, renderString(t, chiefCurrentChat(chiefChatView(c.surface, bar, leanPickerSessions()))))
		strip := findAttr(doc, "data-chief-chat-strip")
		own := findAttr(strip, "data-chief-bar-new-chat")
		if own == nil {
			t.Fatalf("%s: no \"+ New chat\" on the bar", c.surface)
		}
		if list := findAttr(strip, "data-chief-sessions-list"); list != nil && isInside(own, list) {
			t.Fatalf("%s: the bar's \"+ New chat\" is inside the dropdown", c.surface)
		}
		plus := findAttr(own, "data-chief-side-chat")
		form := plus
		for form != nil && form.Data != "form" {
			form = form.Parent
		}
		if plus == nil || attrOf(plus, "type") != "submit" || form == nil || attrOf(form, "hx-post") != c.path {
			t.Errorf("%s: the bar's + is not one tap to the side chat route", c.surface)
		}
		if form != nil && findAttrValue(form, "name", "model") != nil {
			t.Errorf("%s: the bar's + posts a model", c.surface)
		}
		chev := findAttr(own, "data-chief-new-chat-models")
		if chev == nil || attrOf(chev, "popovertarget") != c.menuID {
			t.Errorf("%s: the bar's chevron does not open %q", c.surface, c.menuID)
		}
		shared := bar
		shared.SharedRoom = true
		if html := renderString(t, chiefCurrentChat(chiefChatView(c.surface, shared, leanPickerSessions()))); strings.Contains(html, "data-chief-bar-new-chat") {
			t.Errorf("%s: a team's shared room draws a \"+ New chat\" on the bar", c.surface)
		}
	}
}

// isInside reports whether n is a descendant of root.
func isInside(n, root *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p == root {
			return true
		}
	}
	return false
}

// findAttrValue is the first element under n whose attribute key is val.
func findAttrValue(n *html.Node, key, val string) *html.Node {
	var out *html.Node
	walkNodes(n, func(c *html.Node) bool {
		if out == nil && c.Type == html.ElementNode && attrOf(c, key) == val {
			out = c
		}
		return out == nil
	})
	return out
}

// TestThePlusOpensAChatAtOnceWithoutModels: no NewChatModels (the runtimes
// gate off) is today's "+": a submit, no menu, no entries.
func TestThePlusOpensAChatAtOnceWithoutModels(t *testing.T) {
	html := renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true}, "chiefy", chiefSheetSessions(5), ChatSurfacePage))
	if !strings.Contains(html, `<form hx-post="/agents/42/sessions/side" hx-swap="none" class="contents"><button type="submit" data-chief-side-chat=""`) {
		t.Errorf("the \"+\" is not today's one-tap form:\n%s", html)
	}
	for _, banned := range []string{"data-chief-new-chat-menu", "data-chief-new-chat-model", `popovertarget="chief-new-chat-menu"`} {
		if strings.Contains(html, banned) {
			t.Errorf("gate off: the strip draws %s", banned)
		}
	}
}

// TestNoRowCarriesItsChatsModel: a chat opened on a model shows it nowhere in
// its row — no tag, no text, no attribute (the lean list dropped the model
// badge, and the model is read from the session, never from the markup).
func TestNoRowCarriesItsChatsModel(t *testing.T) {
	sessions := chiefSheetSessions(5)
	for i := range sessions {
		if sessions[i].ID == 6 {
			sessions[i].Model = "sonnet"
		}
	}
	html := renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true}, "chiefy", sessions, ChatSurfacePage))
	i := strings.Index(html, `<li data-chief-chip="6"`)
	if i < 0 {
		t.Fatal("no chip 6")
	}
	row := html[i:]
	row = row[:strings.Index(row, "</li>")]
	if strings.Contains(row, "sonnet") || strings.Contains(html, "data-chief-chip-model") {
		t.Errorf("the sonnet chat's row carries its model:\n%s", row)
	}
}
