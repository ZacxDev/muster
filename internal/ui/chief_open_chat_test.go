package ui

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestTheOpenChatsMenuIsReachableWhenTheListMissesIt: a list that does not
// hold the open chat — its read
// FAILED (no rows at all), or it returned the others without this one — must
// still draw the open chat's row from the bar's own (ChiefChatBar.Open, as
// internal/api chiefChatBarFor fills it), under its title, with its ⋯ and that
// chat's own actions (Fresh primary, Archive or Unarchive, by its kind; Make
// primary where the row has its DefaultPath), current, on both surfaces, and
// the trigger must name it as the chat on screen. The open chat's ⋯ first,
// then each listed row's own. RED at the base (which has no Open): no ⋯ at all, the actions
// unreachable.
func TestTheOpenChatsMenuIsReachableWhenTheListMissesIt(t *testing.T) {
	now := time.Now()
	others := []SessionView{
		{ID: 90, Title: "Another one", LastActive: now.Add(-time.Minute)},
		{ID: 91, Title: "And another", LastActive: now.Add(-time.Hour)},
	}
	for _, k := range chiefKinds {
		for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
			for _, list := range []struct {
				name     string
				sessions []SessionView
				failed   bool
			}{
				{"a failed read", nil, true},
				{"a list without it", others, false},
			} {
				name := k.kind + " on " + string(surface) + ", " + list.name
				bar := k.bar
				bar.SessionsFailed = list.failed
				id := strconv.FormatInt(bar.SessionID, 10)
				// The open chat's row as sessionViews makes it: a chief's row
				// carries its Make primary route.
				bar.Open = SessionView{ID: bar.SessionID, Title: "Chat " + id, IsDefault: bar.Primary, Archived: bar.Archived,
					DefaultPath: "/agents/42/sessions/" + id + "/default"}
				doc := parseFragment(t, renderString(t, chiefCurrentChat(chiefChatView(surface, bar, list.sessions))))
				prefix := "chief-chat-menu-"
				if surface == ChatSurfaceChiefPanel {
					prefix = "chief-panel-chat-menu-"
				}
				var menus []string
				for _, b := range allAttr(doc, "popovertarget") {
					if strings.Contains(attrOf(b, "popovertarget"), "chat-menu-") {
						menus = append(menus, attrOf(b, "popovertarget"))
					}
				}
				// The open chat's row first (it is not among the rows the
				// list holds), then each listed row's own ⋯.
				want := prefix + id
				for _, o := range list.sessions {
					want += "," + prefix + strconv.FormatInt(o.ID, 10)
				}
				if got := strings.Join(menus, ","); got != want {
					t.Errorf("%s: row ⋯ menus %q, want %q", name, got, want)
					continue
				}
				menu := findAttr(doc, "data-chief-chat-menu")
				if menu == nil || attrOf(menu, "id") != prefix+id {
					t.Errorf("%s: no menu %s", name, prefix+id)
					continue
				}
				if findAttr(menu, k.act) == nil {
					t.Errorf("%s: the open chat's menu lacks %s", name, k.act)
				}
				if got, want := findAttr(menu, chiefMakePrimaryAttr) != nil, k.kind == ChiefChatKindSide; got != want {
					t.Errorf("%s: Make primary in the menu %v, want %v", name, got, want)
				}
				for _, not := range k.notActions {
					if findAttr(menu, not) != nil {
						t.Errorf("%s: the open chat's menu has %s", name, not)
					}
				}
				var row = findAttr(doc, "data-chief-chip")
				for _, r := range allAttr(doc, "data-chief-chip") {
					if attrOf(r, "data-chief-chip") == id {
						row = r
					}
				}
				if attrOf(row, "data-chief-chip") != id || attrOf(row, "data-chief-chip-kind") != k.kind {
					t.Errorf("%s: no %s row for the open chat", name, k.kind)
				} else if link := findAttr(row, "data-chief-chat-row"); link == nil || attrOf(link, "aria-current") != "true" ||
					attrOf(link, "title") != "Chat "+id {
					t.Errorf("%s: the open chat's row is not current under its title", name)
				}
				trig := findAttr(doc, "data-chief-sessions-trigger")
				if attrOf(trig, "data-chief-current-chat") != id {
					t.Errorf("%s: the trigger names chat %q as on screen, want %s", name, attrOf(trig, "data-chief-current-chat"), id)
				}
				label := "Chat " + id
				if bar.Primary {
					label = "Primary"
				}
				if got := focusNodeText(trig); !strings.HasPrefix(got, "Session: ") || !strings.Contains(got, label) {
					t.Errorf("%s: the trigger reads %q, want it to name %q", name, got, label)
				}
				// The others are still listed.
				if n := len(allAttr(doc, "data-chief-chip")); n != len(list.sessions)+1 {
					t.Errorf("%s: %d rows, want %d", name, n, len(list.sessions)+1)
				}
			}
		}
	}
}

// TestTheChipsSlotNamesItsChat: the context chip's slot carries its chat's id
// (data-chief-context-slot) and loads that chat's readout, on both surfaces:
// the page's in its header (chiefHeaderInfo), the panel's on its sessions
// trigger (chiefCurrentChat).
func TestTheChipsSlotNamesItsChat(t *testing.T) {
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		v := chiefChatView(surface, ChiefChatBar{SessionID: 6173}, leanPickerSessions())
		where := chiefCurrentChat(v)
		if surface == ChatSurfacePage {
			where = chiefHeaderInfo(v, "end")
		}
		doc := parseFragment(t, renderString(t, where))
		slots := allAttr(doc, "data-chief-context-slot")
		if len(slots) != 1 || attrOf(slots[0], "data-chief-context-slot") != "6173" || !strings.Contains(attrOf(slots[0], "hx-get"), "session=6173") {
			t.Errorf("%s: %d slots, want one for chat 6173", surface, len(slots))
		}
	}
}
