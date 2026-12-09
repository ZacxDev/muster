package ui

import (
	"strings"
	"testing"
	"time"
)

// chiefPanelWithSessions is a chief panel on its primary (92) with two side
// chats on Claude Code models.
func chiefPanelWithSessions() ChiefPanelView {
	now := time.Now()
	bar := ChiefChatBar{AgentID: 105, AgentName: "chief", SessionID: 92, Primary: true,
		NewChatModels: []string{"opus", "sonnet"}, Runtimes: []SessionRuntimeView{{Runtime: "claude-code", Label: "Claude Code"}}}
	return ChiefPanelView{
		Configured: true,
		Chat: AgentDetailView{ID: 105, Name: "chief", Surface: ChatSurfaceChiefPanel, ActiveSessionID: 92, ChiefChat: &bar, Sessions: []SessionView{
			{ID: 92, Title: "the original", Active: true, LastActive: now, IsDefault: true, DefaultPath: "/agents/105/sessions/92/default"},
			{ID: 95, Title: "opus thread", LastActive: now, Runtime: "claude-code", RuntimeLabel: "Claude Code", Model: "opus",
				DefaultPath: "/agents/105/sessions/95/default"},
			{ID: 96, Title: "haiku thread", LastActive: now, Runtime: "claude-code", RuntimeLabel: "Claude Code",
				Model: "claude-haiku-4-5", DefaultPath: "/agents/105/sessions/96/default"},
		}},
	}
}

// TestThePanelHasOneListOfTheChiefsChats: the chief panel draws its chats ONCE
// — its sessions dropdown — and no thread list beside it: no clock
// launcher in its title bar, no checkbox sub-view, no "New session" runtime
// picker, no server-ranked rows. What the thread list did is in the dropdown: each
// chat's row carrying its model (a data attribute: the lean list draws no
// badge), the primary's ★ on exactly one row, and the "+" menu's Claude Code
// models. Make primary is the OPEN side chat's ⋯ (the lean list draws no ⋯ on
// another row): open it, then make it primary. RED before the fold: the panel
// drew the thread list beside the tab (a second list of the same chats).
func TestThePanelHasOneListOfTheChiefsChats(t *testing.T) {
	var b strings.Builder
	if err := RenderChiefPanelBody(&b, chiefPanelWithSessions()); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, banned := range []string{`for="chief-threads"`, `id="chief-threads"`, `id="chief-thread-search"`, `id="chief-thread-results"`,
		"data-chief-thread=", "data-session-picker", "data-new-session=", "data-make-default", "data-session-runtime="} {
		if strings.Contains(html, banned) {
			t.Errorf("the panel still draws its thread list: %s", banned)
		}
	}
	if n := strings.Count(html, "data-chief-chip=\""); n != 3 {
		t.Errorf("%d rows of chats, want 3 (one list)", n)
	}
	for _, want := range []string{
		`data-chief-chip-model="opus"`, `data-chief-chip-model="claude-haiku-4-5"`,
		`data-chief-new-chat-model="opus"`, `data-chief-new-chat-model="sonnet"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the sessions dropdown lacks %s", want)
		}
	}
	if strings.Contains(html, "/default?") {
		t.Error("a ⋯ on the primary offers Make primary (of itself, or of a row that is not open)")
	}
	// On the side chat 95, its own ⋯ makes it the primary.
	p := chiefPanelWithSessions()
	p.Chat.ActiveSessionID, p.Chat.ChiefChat.SessionID, p.Chat.ChiefChat.Primary = 95, 95, false
	for i := range p.Chat.Sessions {
		p.Chat.Sessions[i].Active = p.Chat.Sessions[i].ID == 95
	}
	var side strings.Builder
	if err := RenderChiefPanelBody(&side, p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(side.String(), `hx-post="/agents/105/sessions/95/default?surface=chief-panel&amp;current=95"`) ||
		strings.Contains(side.String(), "/sessions/96/default") {
		t.Error("on side chat 95, its own ⋯ alone offers Make primary")
	}
	if n := strings.Count(html, sessionDefaultAttr+`=""`); n != 2 {
		// The ★ on the primary's row, and on the bar naming it over the transcript.
		t.Errorf("%d ★ marks, want 2 (the primary's row and the bar)", n)
	}
}
