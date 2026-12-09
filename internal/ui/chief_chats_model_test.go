package ui

import (
	"regexp"
	"strings"
	"testing"
)

// THE "+" MODEL MENU AND THE CHIP'S MODEL TAG (chiefNewChatChip,
// chiefChipModelTag).

var (
	newChatEntryRE = regexp.MustCompile(`<form hx-post="([^"]+)"[^>]*class="contents">(<input type="hidden" name="model" value="([^"]*)">)?<button type="submit" ` +
		`data-chief-new-chat-model="([^"]*)" role="menuitem"[^>]*>([^<]*)</button></form>`)
)

// TestThePlusOpensAModelMenuWhereAModelMayBePicked: with NewChatModels the "+"
// is a popover trigger (not a submit) for a menu of Default and each model, in
// order, each entry a form posting its model (none for Default) to the side
// chat route on the strip's surface. The models are the bar's own list (here
// one the renderer cannot know: a mutant hardcoding a list fails).
func TestThePlusOpensAModelMenuWhereAModelMayBePicked(t *testing.T) {
	for _, c := range []struct {
		surface ChatSurface
		path    string
		menuID  string
	}{
		{ChatSurfacePage, "/agents/42/sessions/side", "chief-new-chat-menu"},
		{ChatSurfaceChiefPanel, "/agents/42/sessions/side?surface=chief-panel", "chief-panel-new-chat-menu"},
	} {
		t.Run(c.menuID, func(t *testing.T) {
			bar := &ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true, NewChatModels: []string{"sonnet", "claude-test-model-9", "haiku"}}
			html := renderString(t, sessionsPanel(bar, "chiefy", chiefSheetSessions(5), c.surface))
			plus := regexp.MustCompile(`<button type="button" data-chief-side-chat="" popovertarget="` + c.menuID + `" aria-haspopup="menu"[^>]*title="New session"[^>]*><span aria-hidden="true"[^>]*>\+</span><span>New session</span></button>`)
			if !plus.MatchString(html) {
				t.Errorf("the \"+\" is not the menu's trigger:\n%s", html)
			}
			if strings.Contains(html, `<button type="submit" data-chief-side-chat`) {
				t.Error("the \"+\" still opens a chat at once")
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
			want := []string{"=Default", "sonnet=Sonnet", "claude-test-model-9=claude-test-model-9", "haiku=Haiku"}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("the menu's entries are %q, want %q", got, want)
			}
		})
	}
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
