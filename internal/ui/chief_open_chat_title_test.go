package ui

import "testing"

// TestTheOpenChatsOwnRowIsDrawnWhenTheReadFails: with the bar's own row of the
// open chat (ChiefChatBar.Open, which internal/api fills from the one
// sessionViews), a failed read of the list still draws that chat under its
// title — on the trigger and its row — with Make primary in its ⋯ (the row's
// DefaultPath), on both surfaces.
func TestTheOpenChatsOwnRowIsDrawnWhenTheReadFails(t *testing.T) {
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		bar := ChiefChatBar{SessionID: 6, SessionsFailed: true,
			Open: SessionView{ID: 6, Title: "Side one", DefaultPath: "/agents/42/sessions/6/default"}}
		doc := parseFragment(t, renderString(t, chiefCurrentChat(chiefChatView(surface, bar, nil))))
		if got, want := focusNodeText(findAttr(doc, "data-chief-sessions-trigger")), "Session: Side one"; got != want {
			t.Errorf("%s: the trigger reads %q, want %q", surface, got, want)
		}
		row := findAttr(doc, "data-chief-chat-row")
		if row == nil || attrOf(row, "title") != "Side one" || attrOf(row, "aria-current") != "true" {
			t.Errorf("%s: the open chat's row is not drawn under its title", surface)
		}
		menu := findAttr(doc, "data-chief-chat-menu")
		if menu == nil || findAttr(menu, chiefMakePrimaryAttr) == nil || findAttr(menu, chiefArchiveAttr) == nil {
			t.Errorf("%s: the open chat's ⋯ lacks Make primary or Archive", surface)
		}
	}
}
