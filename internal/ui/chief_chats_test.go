package ui

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	g "maragu.dev/gomponents"
)

// chiefChatView is a chief's chat view on surface, on chat sid.
func chiefChatView(surface ChatSurface, bar ChiefChatBar, sessions []SessionView) AgentDetailView {
	bar.AgentID, bar.AgentName = 42, "chiefy"
	return AgentDetailView{ID: 42, Name: "chiefy", ActiveSessionID: bar.SessionID, Surface: surface, ChiefChat: &bar, Sessions: sessions}
}

func renderPane(t *testing.T, v AgentDetailView) string {
	t.Helper()
	var b bytes.Buffer
	if err := agentChatPane(v).Render(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// chiefKinds are the three chats a chief can be on, with the one action of its
// own each has (Fresh primary, Archive, Unarchive) and the two it must not.
var chiefKinds = []struct {
	bar        ChiefChatBar
	kind, act  string
	notActions []string
}{
	{ChiefChatBar{SessionID: 5, Primary: true}, ChiefChatKindPrimary, chiefFreshPrimaryAttr, []string{chiefArchiveAttr, chiefUnarchiveAttr}},
	{ChiefChatBar{SessionID: 6}, ChiefChatKindSide, chiefArchiveAttr, []string{chiefFreshPrimaryAttr, chiefUnarchiveAttr}},
	{ChiefChatBar{SessionID: 7, Archived: true}, ChiefChatKindArchived, chiefUnarchiveAttr, []string{chiefFreshPrimaryAttr, chiefArchiveAttr}},
}

// TestTheChiefChatHasNoChatBar: the chat bar that sat over a chief's transcript
// — its kind, its context chip and its three labelled buttons — is gone from
// the chat pane on BOTH surfaces (both manage chats on the strip of chips,
// drawn outside the pane; the chip is in the header / the panel's title bar).
// Nor does a chief's page draw the session drawer: nothing opens it there.
//
// Replaces TestTheChiefChatBarSaysWhichChatAndOffersItsActions, which pinned the
// bar (operator decision: one consolidated view, not three buttons).
func TestTheChiefChatHasNoChatBar(t *testing.T) {
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		for _, c := range chiefKinds {
			html := renderPane(t, chiefChatView(surface, c.bar, []SessionView{{ID: c.bar.SessionID, Active: true}}))
			for _, banned := range []string{"data-chief-chat-bar", chiefChatsAttr, chiefSideChatAttr, chiefFreshPrimaryAttr,
				chiefArchiveAttr, chiefUnarchiveAttr} {
				if strings.Contains(html, banned) {
					t.Errorf("%s %s: the chat pane carries %s", surface, c.kind, banned)
				}
			}
			if surface == ChatSurfacePage && strings.Contains(html, `id="`+sessionDrawerID+`"`) {
				t.Errorf("%s: the chief's page still draws the session drawer", c.kind)
			}
		}
	}
	// The control: a worker's page keeps its drawer.
	if !strings.Contains(renderPane(t, AgentDetailView{ID: 1, Name: "w"}), `id="`+sessionDrawerID+`"`) {
		t.Error("a worker's page lost its session drawer")
	}
}

// TestThePanelsSessionsDropdownIsAnsweredIntoItsBody: the chief PANEL's bar
// has the page's sessions dropdown — a row switches with an hx-get of the panel
// body (never a navigation), the "+" and the open row's ⋯ actions post with
// ?surface=chief-panel into #chief-panel-body — and its title bar carries no
// context slot (the meter is on the dropdown's trigger, with the panel's own
// id).
func TestThePanelsSessionsDropdownIsAnsweredIntoItsBody(t *testing.T) {
	for _, c := range chiefKinds {
		chat := chiefChatView(ChatSurfaceChiefPanel, c.bar, chiefSheetSessions(c.bar.SessionID))
		p := ChiefPanelView{Configured: true, Chat: chat}
		body := renderString(t, chiefPanelBody(p))
		// The dropdown: the panel's own <details>, whole.
		dd := byID(parseFragment(t, body), "chief-panel-sessions-picker")
		if dd == nil {
			t.Fatalf("%s: the panel body has no sessions dropdown", c.kind)
		}
		strip := htmlOf(t, dd)
		if !strings.Contains(strip, chiefChatKindAttr+`="`+c.kind+`"`) {
			t.Errorf("%s: the tab does not name the chat's kind", c.kind)
		}
		if strings.Contains(strip, "<a ") || strings.Contains(strip, "href=") {
			t.Errorf("%s: a panel row navigates", c.kind)
		}
		for _, id := range []string{"5", "6", "7", "8"} {
			if !regexp.MustCompile(`<button type="button" ` + chiefChatRowAttr + `="` + id + `"[^>]*hx-get="/ui/chief/panel\?session=` + id + `" hx-target="#` + chiefPanelBodyID + `" hx-swap="innerHTML"`).MatchString(strip) {
				t.Errorf("%s: chip %s does not switch the panel body", c.kind, id)
			}
		}
		if !strings.Contains(strip, `<form hx-post="/agents/42/sessions/side?surface=chief-panel" hx-target="#`+chiefPanelBodyID+`" hx-swap="innerHTML" class="contents"><button type="submit" `+chiefSideChatAttr+`=""`) {
			t.Errorf("%s: the panel's + is not answered into the panel body:\n%s", c.kind, strip)
		}
		cur := "&amp;current=" + strconv.FormatInt(c.bar.SessionID, 10)
		wants := map[string][]string{
			ChiefChatKindPrimary: {`hx-post="/agents/42/sessions/fresh-primary?surface=chief-panel` + cur + `" hx-target="#chief-panel-body"`},
			ChiefChatKindSide: {`hx-post="/agents/42/sessions/6/default?surface=chief-panel` + cur + `" hx-target="#chief-panel-body"`,
				`hx-post="/agents/42/sessions/6/archive?surface=chief-panel` + cur + `" hx-target="#chief-panel-body"`},
			ChiefChatKindArchived: {`hx-post="/agents/42/sessions/7/unarchive?surface=chief-panel` + cur + `" hx-target="#chief-panel-body"`},
		}
		for _, want := range wants[c.kind] {
			if !strings.Contains(strip, want) {
				t.Errorf("%s: the panel's sessions dropdown lacks %s", c.kind, want)
			}
		}
		if strings.Contains(strip, `hx-swap="none"`) {
			t.Errorf("%s: a panel action answers with a redirect (hx-swap none)", c.kind)
		}
		if !strings.Contains(strip, `popovertarget="chief-panel-chat-menu-`+strconv.FormatInt(c.bar.SessionID, 10)+`"`) || strings.Contains(strip, `"chief-chat-menu-`) {
			t.Errorf("%s: the panel's menus are not its own ids", c.kind)
		}
		if !strings.Contains(strip, `<span id="chief-panel-context-meter"`) || strings.Contains(strip, `id="chief-context-meter"`) {
			t.Errorf("%s: the panel's trigger has no context meter slot of its own id", c.kind)
		}
		// The menus are placed: the shell the panel lives in has no
		// floatingMenuScript of its own.
		if !strings.Contains(strip, "__musterFloatingMenu") {
			t.Errorf("%s: the panel's sessions dropdown does not bring floatingMenuScript", c.kind)
		}
		// One list of the chats: the panel's thread list is gone (folded into
		// the sessions dropdown).
		for _, banned := range []string{`for="chief-threads"`, `id="chief-thread-search"`, "data-chief-thread=", "data-session-picker"} {
			if strings.Contains(body, banned) {
				t.Errorf("%s: the panel still draws its thread list (%s)", c.kind, banned)
			}
		}
		// No context slot in the panel's title bar: the meter is the
		// dropdown trigger's.
		bar := renderString(t, chiefPanelActions(p))
		if strings.Contains(bar, ChiefContextPath("chiefy", c.bar.SessionID)) {
			t.Errorf("%s: the panel's title bar carries a context slot: %s", c.kind, bar)
		}
	}
}

// TestTheChiefHeaderHasTheChatIndexButtonOnly: a gateway chief's first header
// row has the one list icon a mirrored session's has (chiefIndexButton, onto
// #chat-log, its sheet's first tab the chief's Sessions) — and no ＋, no Chat
// history (clock), no Focus history (target). Every other gateway agent keeps
// its three. (A claude-code chief's folded row has none of them: they are its
// ⋯'s entries, TestEachFoldedHeaderDrawsTheKeptRowAndMovesTheRest.)
//
// Replaces TestTheChiefHeaderHasNoIconOnlyNewChat.
func TestTheChiefHeaderHasTheChatIndexButtonOnly(t *testing.T) {
	render := func(v AgentDetailView) string {
		var b bytes.Buffer
		if err := agentHeaderTools(v).Render(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	v := chiefChatView(ChatSurfacePage, ChiefChatBar{SessionID: 1, Primary: true}, nil)
	v.FocusHistory = "/ui/focus/history?agent=42"
	html := render(v)
	if !strings.Contains(html, `id="chat-index-open"`) || !strings.Contains(html, `data-chat-index-log="chat-log"`) {
		t.Errorf("the chief's header has no chat index button onto #chat-log:\n%s", html)
	}
	if !strings.Contains(html, `aria-label="Your messages and what it worked on"`) || !strings.Contains(html, `aria-controls="chat-index"`) {
		t.Errorf("the chat index button does not name the chief's sheet")
	}
	for _, banned := range []string{`aria-label="New chat session"`, `aria-label="Chat history"`, `id="focus-history-open"`, `for="` + sessionDrawerID + `"`} {
		if strings.Contains(html, banned) {
			t.Errorf("the chief's header still carries %s", banned)
		}
	}
	if n := strings.Count(html, "<button"); n != 1 {
		t.Errorf("%d buttons in the chief's header tools, want 1", n)
	}
	if !strings.Contains(html, " w-11") {
		t.Errorf("the tools' box is not one control wide")
	}
	w := AgentDetailView{ID: 3, Name: "w", FocusHistory: "/ui/focus/history?agent=3"}
	wh := render(w)
	// A worker's: New chat, Chat history and What it worked on.
	for _, want := range []string{`aria-label="New chat session"`, `aria-label="Chat history"`, `id="focus-history-open"`} {
		if !strings.Contains(wh, want) {
			t.Errorf("a worker's header tools lack %s", want)
		}
	}
	if strings.Contains(wh, `id="chat-index-open"`) {
		t.Errorf("a worker's header grew the chat index button")
	}
}

// chiefPage renders a chief's whole page with sessions, on chat bar, of kind
// (a claude-code chief's folded header, or a gateway chief's two rows).
func chiefPage(t *testing.T, kind string, bar ChiefChatBar, sessions []SessionView) string {
	t.Helper()
	v := chiefChatView(ChatSurfacePage, bar, sessions)
	v.Kind = kind
	v.FocusHistory = "/ui/focus/history?agent=42"
	return renderString(t, AgentDetailPage(v, Features{}))
}

// chiefSheetSessions are a chief's chats: the primary, two side chats (one
// unread, one the deployment may make primary), and one archived.
func chiefSheetSessions(active int64) []SessionView {
	now := time.Now()
	s := []SessionView{
		{ID: 5, Title: "Main line", IsDefault: true, LastActive: now.Add(-time.Hour)},
		{ID: 6, Title: "Side one", Unread: true, LastActive: now.Add(-time.Minute), DefaultPath: "/agents/42/sessions/6/default"},
		{ID: 8, Title: "Side two", LastActive: now.Add(-30 * time.Minute)},
		{ID: 7, Title: "Put away", Archived: true, LastActive: now.Add(-2 * time.Hour)},
	}
	for i := range s {
		s[i].Active = s[i].ID == active
	}
	return s
}

// chipIDs is the chat ids of html's chips, in document order.
func chipIDs(html string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<li `+chiefChipAttr+`="(\d+)"`).FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestTheStripSwitchesAndManagesChats: the page's strip, on each kind of chat
// (HX-Redirect answers, no ?surface=):
//   - a chip per chat, in the order given, each a link to its chat, the open
//     one aria-current="true" and no other; the ★ on the primary alone; the
//     unread dot on the unread side chat alone;
//   - the archived chats behind "Archived (n)" (hidden until it expands),
//     unless the archived chat is the one open;
//   - a ⋯ menu on the OPEN chip only (the lean list): Fresh primary (with its
//     confirm) on the primary; Make primary (when offered) and Archive on a
//     side chat; Unarchive on an archived one — each naming the open chat
//     (?current=);
//   - "+" posting to the side chat route, after the chips' scroller.
func TestTheStripSwitchesAndManagesChats(t *testing.T) {
	for _, c := range chiefKinds {
		html := renderString(t, sessionsPanel(chiefChatView(ChatSurfacePage, c.bar, nil).ChiefChat, "chiefy", chiefSheetSessions(c.bar.SessionID), ChatSurfacePage))
		if !strings.Contains(html, chiefChatKindAttr+`="`+c.kind+`"`) {
			t.Errorf("%s: the strip does not name the open chat's kind", c.kind)
		}
		if got := strings.Join(chipIDs(html), ","); got != "5,6,8,7" {
			t.Errorf("%s: chips %s, want 5,6,8,7 (the order given, archived last)", c.kind, got)
		}
		for _, id := range []int64{5, 6, 7, 8} {
			sid := strconv.FormatInt(id, 10)
			row := regexp.MustCompile(`<a href="` + regexp.QuoteMeta(AgentSessionHref("chiefy", id)) + `" ` + chiefChatRowAttr + `="` + sid + `"[^>]*?( aria-current="true")?( class=)`).FindStringSubmatch(html)
			if row == nil {
				t.Errorf("%s: no chip linking to chat %d", c.kind, id)
				continue
			}
			if (row[1] != "") != (id == c.bar.SessionID) {
				t.Errorf("%s: chat %d current=%v, want %v", c.kind, id, row[1] != "", id == c.bar.SessionID)
			}
		}
		if n := strings.Count(html, `aria-current="true" class=`); n != 1 {
			t.Errorf("%s: %d chips current, want 1", c.kind, n)
		}
		// One ★ among the rows (the button carries its own while the primary is
		// the chat on screen: TestTheSessionsButtonNamesTheChatOnScreen).
		rows := html[strings.Index(html, `<nav aria-label="Chief sessions">`):]
		if n := strings.Count(rows, sessionDefaultAttr+`=""`); n != 1 {
			t.Errorf("%s: %d ★ among the rows, want 1", c.kind, n)
		}
		if !regexp.MustCompile(`(?s)<li ` + chiefChipAttr + `="5" ` + chiefChipKindAttr + `="primary".*?★.*?Primary</span>`).MatchString(html) {
			t.Errorf("%s: the primary chip is not ★ Primary", c.kind)
		}
		// The unread dot: chat 6's chip and no other (unread is cleared on the
		// open chat by the server, not here).
		if n := strings.Count(html, chiefUnreadAttr+`=""`); n != 1 {
			t.Errorf("%s: %d unread dots, want 1", c.kind, n)
		}
		if !strings.Contains(regexp.MustCompile(`(?s)<li `+chiefChipAttr+`="6".*?</li>`).FindString(html), chiefUnreadAttr) {
			t.Errorf("%s: the unread dot is not on chat 6's chip", c.kind)
		}
		// The archived chip: hidden behind its toggle unless open.
		archived := regexp.MustCompile(`<li ` + chiefChipAttr + `="7" ` + chiefChipKindAttr + `="archived"( ` + chiefArchivedChipAttr + `="" hidden)?`).FindStringSubmatch(html)
		toggle := strings.Contains(html, `<button type="button" `+chiefArchivedAttr+`="" aria-expanded="false"`)
		if c.bar.Archived {
			if archived == nil || archived[1] != "" || toggle {
				t.Errorf("%s: the open archived chat is hidden behind Archived (toggle %v)", c.kind, toggle)
			}
		} else if archived == nil || archived[1] == "" || !toggle {
			t.Errorf("%s: the archived chat is not hidden behind a collapsed Archived (n) (chip %v, toggle %v)", c.kind, archived, toggle)
		}
		// The menus.
		cur := "?current=" + strconv.FormatInt(c.bar.SessionID, 10)
		menus := map[string][]string{
			"5": {`hx-post="/agents/42/sessions/fresh-primary` + cur + `" hx-swap="none" hx-confirm="` + FreshPrimaryConfirm + `"`},
			"6": {`hx-post="/agents/42/sessions/6/default` + cur + `" hx-swap="none"`, `hx-post="/agents/42/sessions/6/archive` + cur + `" hx-swap="none"`},
			"7": {`hx-post="/agents/42/sessions/7/unarchive` + cur + `" hx-swap="none"`},
		}
		open := strconv.FormatInt(c.bar.SessionID, 10)
		if got := regexp.MustCompile(`popovertarget="chief-chat-menu-(\d+)"`).FindAllStringSubmatch(html, -1); len(got) != 1 || got[0][1] != open {
			t.Errorf("%s: ⋯ menus on %v, want on chat %s alone", c.kind, got, open)
		}
		for sid, want := range menus {
			if sid != open {
				continue
			}
			m := regexp.MustCompile(`(?s)<div id="chief-chat-menu-` + sid + `".*?</div>`).FindString(html)
			if m == "" || !strings.Contains(html, `popovertarget="chief-chat-menu-`+sid+`"`) {
				t.Errorf("%s: chat %s has no ⋯ menu", c.kind, sid)
				continue
			}
			if got := strings.Count(m, `role="menuitem"`); got != len(want) {
				t.Errorf("%s: chat %s's menu has %d items, want %d", c.kind, sid, got, len(want))
			}
			for _, w := range want {
				if !strings.Contains(m, w) {
					t.Errorf("%s: chat %s's menu lacks %s:\n%s", c.kind, sid, w, m)
				}
			}
		}
		want := 0
		if c.kind == ChiefChatKindPrimary {
			want = 1
		}
		if n := strings.Count(html, chiefFreshPrimaryAttr+`=""`); n != want {
			t.Errorf("%s: %d Fresh primary actions, want %d (the open primary's menu only)", c.kind, n, want)
		}
		if strings.Contains(html, "surface=chief-panel") {
			t.Errorf("%s: a page action asks for the panel's answer", c.kind)
		}
		// "+ New session", at the drawer's top, before the rows.
		plus := regexp.MustCompile(`<form hx-post="/agents/42/sessions/side" hx-swap="none" class="contents"><button type="submit" ` + chiefSideChatAttr + `="" title="New session"[^>]*>.*?<span>New session</span></button></form><nav aria-label="Chief sessions">`)
		if !plus.MatchString(html) {
			t.Errorf("%s: no New session posting to the side chat route above the rows", c.kind)
		}
	}
	// Not a chief's chat: no strip.
	if chiefCurrentChat(AgentDetailView{ID: 1, Name: "w"}) != nil || chiefPageStrip(AgentDetailView{ID: 1, Name: "w"}) != nil || chiefIndexSheet(AgentDetailView{ID: 1, Name: "w"}) != nil {
		t.Error("a worker's chat has a chief's bar or sheet")
	}
}

// TestTheArchivedChipCountsItsChats: "Archived (n)" with the literal count
// of the archived chats behind it — 1, 2, 3 — and no such chip with none.
// The open archived chat is not behind it, so it is not counted.
func TestTheArchivedChipCountsItsChats(t *testing.T) {
	bar := &ChiefChatBar{AgentID: 42, AgentName: "chiefy", SessionID: 1, Primary: true}
	sessions := []SessionView{{ID: 1, IsDefault: true, Active: true}}
	toggle := regexp.MustCompile(`<button type="button" ` + chiefArchivedAttr + `="" aria-expanded="false"[^>]*>([^<]*)</button>`)
	for _, want := range []string{"Archived (1)", "Archived (2)", "Archived (3)"} {
		sessions = append(sessions, SessionView{ID: int64(len(sessions) + 10), Title: "old " + want, Archived: true})
		m := toggle.FindStringSubmatch(renderString(t, sessionsPanel(bar, "chiefy", sessions, ChatSurfacePage)))
		if m == nil || m[1] != want {
			t.Errorf("the archived chip reads %v, want %q", m, want)
		}
	}
	// The open archived chat is with the others, not counted.
	open := append([]SessionView{}, sessions...)
	open[1].Active, open[0].Active = true, false
	m := toggle.FindStringSubmatch(renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: open[1].ID, Archived: true}, "chiefy", open, ChatSurfacePage)))
	if m == nil || m[1] != "Archived (2)" {
		t.Errorf("with one archived chat open, the chip reads %v, want \"Archived (2)\"", m)
	}
	if html := renderString(t, sessionsPanel(bar, "chiefy", sessions[:1], ChatSurfacePage)); strings.Contains(html, chiefArchivedAttr+`=""`) {
		t.Error("an Archived chip with no archived chat")
	}
}

// TestASharedRoomsStripOnlySwitches: a member on a team's chief
// (ChiefChatBar.SharedRoom) gets the chips — every chat, switching, the
// current one marked, Archived (n) to expand — and no "+", no ⋯ and no action
// at all (the server refuses every one: internal/api teamAgentRoutes). The
// owner's strip, the same chats, has the "+" and the open chat's ⋯ (the
// control; on the primary that ⋯ holds Fresh primary).
func TestASharedRoomsStripOnlySwitches(t *testing.T) {
	sessions := chiefSheetSessions(5)
	shared := renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true, SharedRoom: true}, "chiefy", sessions, ChatSurfacePage))
	owner := renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true}, "chiefy", sessions, ChatSurfacePage))
	for name, html := range map[string]string{"shared": shared, "owner": owner} {
		if got := strings.Join(chipIDs(html), ","); got != "5,6,8,7" {
			t.Errorf("%s: chips %s, want 5,6,8,7", name, got)
		}
		if n := strings.Count(html, `aria-current="true" class=`); n != 1 {
			t.Errorf("%s: %d current chips, want 1", name, n)
		}
		if !strings.Contains(html, `>Archived (1)<`) {
			t.Errorf("%s: no Archived (1) chip", name)
		}
	}
	for _, attr := range []string{chiefSideChatAttr + `=""`, chiefFreshPrimaryAttr + `=""`, chiefMakePrimaryAttr + `=""`, chiefArchiveAttr + `=""`, chiefUnarchiveAttr + `=""`, chiefChatMenuAttr + `=""`, "popovertarget=", "hx-post="} {
		if strings.Contains(shared, attr) {
			t.Errorf("the shared room's strip carries %s", attr)
		}
	}
	for _, attr := range []string{chiefSideChatAttr + `=""`, chiefFreshPrimaryAttr + `=""`, chiefChatMenuAttr + `=""`, "popovertarget=", "hx-post="} {
		if !strings.Contains(owner, attr) {
			t.Errorf("control: the owner's strip lacks %s", attr)
		}
	}
}

// TestTheContextMeterIsOnTheBarNotTheMenu: the chief page's header carries
// no context slot at all — the ⋯ menu's "Memory used" line is gone, outside the
// menu and in it — and the bar under it (chiefPageStrip) holds the meter's
// slot on the dropdown's trigger: loading its own chat's meter, refreshed when
// a turn of the chief starts or ends or a reply is stored, its own target,
// hidden while empty. Claude-code (folded) and gateway chiefs alike. A
// worker's page has none. RED at the base: the slot was the ⋯ menu's
// (id "chief-context"), and the bar had none.
func TestTheContextMeterIsOnTheBarNotTheMenu(t *testing.T) {
	for _, kind := range []string{"claude-code", "gateway"} {
		for _, c := range chiefKinds {
			v := chiefChatView(ChatSurfacePage, c.bar, []SessionView{{ID: c.bar.SessionID, Active: true}})
			v.Kind = kind
			v.Card = AgentCardView{ID: 42, Name: "chiefy", IsChief: true}
			head := renderString(t, agentDetailHeader(v))
			if !strings.HasPrefix(head, "<header") {
				t.Fatalf("%s: not a header: %.80s", kind, head)
			}
			for _, banned := range []string{"/chat-context", `id="chief-context"`, "data-chief-memory", "data-chief-context-row", "chief-context-chip"} {
				if strings.Contains(head, banned) {
					t.Errorf("%s %s: the header carries %s", kind, c.kind, banned)
				}
			}
			trig := chiefTrigger(t, "page", renderString(t, chiefPageStrip(v)))
			slot := byID(trig, "chief-context-meter")
			if slot == nil {
				t.Errorf("%s %s: no context meter slot on the bar's trigger", kind, c.kind)
				continue
			}
			got := htmlOf(t, slot)
			for _, want := range []string{`hx-get="` + ChiefContextPath("chiefy", c.bar.SessionID) + `"`, `hx-target="this"`, `hx-swap="innerHTML"`,
				`sse:chat.turn[JSON.parse(detail.data).id===`, `sse:chat.reply[JSON.parse(detail.data).id===`, `load, `, "empty:hidden"} {
				if !strings.Contains(got, want) {
					t.Errorf("%s %s: the slot lacks %s: %s", kind, c.kind, want, got)
				}
			}
		}
		w := renderString(t, AgentDetailPage(AgentDetailView{ID: 3, Name: "w", Kind: kind, Card: AgentCardView{ID: 3, Name: "w"}}, Features{}))
		if strings.Contains(w, "/chat-context") || strings.Contains(w, "chief-context-meter") {
			t.Errorf("%s: a worker's page has the chief's context meter", kind)
		}
	}
}

// TestTheChiefSwitcherListsThePrimaryFirstWithUnreadDots: the sessions dropdown, on
// both surfaces, draws the chats in the order given — the server's
// agents.SwitcherOrder — with the primary marked on the primary, an unread dot
// only on an unread chat, and the archived ones last.
func TestTheChiefSwitcherListsThePrimaryFirstWithUnreadDots(t *testing.T) {
	now := time.Now()
	sessions := []SessionView{
		{ID: 9, Title: "Main line", IsDefault: true, Active: true, LastActive: now.Add(-time.Hour)},
		{ID: 2, Title: "Newest side", Unread: true, LastActive: now.Add(-time.Minute)},
		{ID: 4, Title: "Older side", LastActive: now.Add(-30 * time.Minute)},
		{ID: 7, Title: "Put away", Archived: true, LastActive: now.Add(-2 * time.Hour)},
	}
	pos := func(html, s string) int { return strings.Index(html, s) }
	check := func(name, html, primary string, order []string) {
		last := -1
		for _, s := range order {
			p := pos(html, s)
			if p < 0 || p < last {
				t.Errorf("%s: %q out of order (at %d, after %d)", name, s, p, last)
			}
			last = p
		}
		if n := strings.Count(html, chiefUnreadAttr+`=""`); n != 1 {
			t.Errorf("%s: %d unread dots, want 1", name, n)
		}
		dot := pos(html, chiefUnreadAttr)
		if dot < pos(html, "Newest side") || dot > pos(html, "Older side") {
			t.Errorf("%s: the unread dot is not on the unread chat", name)
		}
		if p := pos(html, primary); p < 0 || p > pos(html, "Newest side") {
			t.Errorf("%s: the primary mark is not on the primary", name)
		}
	}
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		tab := renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 9, Primary: true}, "chiefy", sessions, surface))
		check(string(surface)+" tab", tab, "★", []string{"Archived (1)", "Primary", "Newest side", "Older side", "Put away"})
	}
}

// TestTheComposerIsFocusedOnlyWhenTheServerAsks: #chat-input carries
// autofocus, and the pane the focus call, exactly when FocusComposer is set —
// on the page (which also drops ComposerFocusParam from its address) and in
// the panel — and neither without it.
func TestTheComposerIsFocusedOnlyWhenTheServerAsks(t *testing.T) {
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		for _, focus := range []bool{false, true} {
			v := chiefChatView(surface, ChiefChatBar{SessionID: 6}, []SessionView{{ID: 6, Active: true}})
			v.FocusComposer = focus
			html := renderPane(t, v)
			auto := regexp.MustCompile(`<textarea id="chat-input" autofocus`).MatchString(html)
			call := strings.Contains(html, `var i = document.getElementById('chat-input'); if (i) i.focus({ preventScroll: true });`)
			drop := strings.Contains(html, `u.searchParams.delete('`+ComposerFocusParam+`')`)
			if auto != focus || call != focus {
				t.Errorf("%s focus=%v: autofocus %v, focus call %v", surface, focus, auto, call)
			}
			if drop != (focus && surface == ChatSurfacePage) {
				t.Errorf("%s focus=%v: drops the focus parameter from the address %v", surface, focus, drop)
			}
		}
	}
}

// TestTheContextMeterShowsTheShareOfTheWindow: the meter is the share of the
// model's window, rounded DOWN, in the neutral colour below 70%, the warning
// colour from 70% and the error colour from 90% — the boundaries pinned on
// both sides on a 200k window (139,999 is 69%, 140,000 is 70%; 179,999 is
// 89%, 180,000 is 90%) — and its detail is "<used> of <window>", in thousands
// (rounded) or millions. A model whose window is not known (0) gets the
// absolute count alone: no share, no detail to tap. RED at the base: there was
// no meter (the ⋯ menu's line said "Memory used" past 350k only).
func TestTheContextMeterShowsTheShareOfTheWindow(t *testing.T) {
	for _, c := range []struct {
		tokens, window int64
		pct, level     string
		colour         string
		detail         string
	}{
		{76_400, 200_000, "38%", "ok", "text-fg2", "76k of 200k"},
		{139_999, 200_000, "69%", "ok", "text-fg2", "140k of 200k"},
		{140_000, 200_000, "70%", "warn", "text-st-warning-fg", "140k of 200k"},
		{179_999, 200_000, "89%", "warn", "text-st-warning-fg", "180k of 200k"},
		{180_000, 200_000, "90%", "high", "text-st-error-fg", "180k of 200k"},
		{212_345, 200_000, "106%", "high", "text-st-error-fg", "212k of 200k"},
		{372_600, 1_000_000, "37%", "ok", "text-fg2", "373k of 1M"},
		{48_100, 131_072, "36%", "ok", "text-fg2", "48k of 131k"},
	} {
		var b bytes.Buffer
		if err := RenderChiefContextMeter(&b, c.tokens, c.window); err != nil {
			t.Fatal(err)
		}
		n := findAttr(parseFragment(t, b.String()), ChiefContextLevelAttr)
		if n == nil || n.Data != "button" || attrOf(n, "type") != "button" {
			t.Fatalf("%d of %d: the meter is not a button: %s", c.tokens, c.window, b.String())
		}
		if got := attrOf(n, ChiefContextLevelAttr); got != c.level {
			t.Errorf("%d of %d: level %q, want %q", c.tokens, c.window, got, c.level)
		}
		if got := attrOf(n, chiefContextMeterAttr); got != strconv.FormatInt(c.tokens, 10) {
			t.Errorf("%d of %d: the meter carries %q tokens", c.tokens, c.window, got)
		}
		for _, colour := range []string{"text-fg2", "text-st-warning-fg", "text-st-error-fg"} {
			if nodeHasClass(n, colour) != (colour == c.colour) {
				t.Errorf("%d of %d: colour %s is %v, want only %s", c.tokens, c.window, colour, nodeHasClass(n, colour), c.colour)
			}
		}
		if got, want := focusNodeText(n), "Context used: "+c.pct+"· "+c.detail; got != want {
			t.Errorf("%d of %d: the meter reads %q, want %q", c.tokens, c.window, got, want)
		}
		d := findAttr(n, "data-chief-context-detail")
		if d == nil || !nodeHasClass(d, "hidden") || attrOf(n, "aria-expanded") != "false" {
			t.Errorf("%d of %d: the detail is not hidden until a tap", c.tokens, c.window)
		}
		if got := attrOf(n, "title"); got != "Context used: "+c.detail {
			t.Errorf("%d of %d: title %q, want %q", c.tokens, c.window, got, "Context used: "+c.detail)
		}
	}
	// An unknown window: the absolute count, no share, nothing to tap.
	var b bytes.Buffer
	if err := RenderChiefContextMeter(&b, 76_400, 0); err != nil {
		t.Fatal(err)
	}
	n := findAttr(parseFragment(t, b.String()), ChiefContextLevelAttr)
	if n == nil || n.Data != "span" || attrOf(n, ChiefContextLevelAttr) != "unknown" || focusNodeText(n) != "Context used: 76k" {
		t.Errorf("an unknown window's meter: %s", b.String())
	}
	if strings.Contains(b.String(), "%") || strings.Contains(b.String(), " of ") || strings.Contains(b.String(), "<button") {
		t.Errorf("an unknown window's meter guesses a share: %s", b.String())
	}
}

// TestTheSessionsScriptTapsTheMeterWithoutOpeningTheList: a tap on the meter
// (it sits in the dropdown's <summary>) toggles its detail and cancels the
// click, so the <summary> does not open the list. A spelled guard on the
// script's source; the tap itself is e2e's.
func TestTheSessionsScriptTapsTheMeterWithoutOpeningTheList(t *testing.T) {
	js := renderString(t, chiefSessionsScript())
	for _, want := range []string{"METER = '" + chiefContextMeterAttr + "'",
		"var m = t && t.closest ? t.closest('button[' + METER + ']') : null;",
		"e.preventDefault();\n    m.setAttribute('aria-expanded', m.getAttribute('aria-expanded') === 'true' ? 'false' : 'true');"} {
		if !strings.Contains(js, want) {
			t.Errorf("the sessions script lacks %q", want)
		}
	}
}

// TestTheContinuePickerIsOnASideChatOnly: "Continue in a new session" is in the
// open row's ⋯ menu (never a button of the list's own: the lean list), on
// BOTH surfaces, when the chat on screen is a SIDE chat — one
// form per runtime the bar offers (ChiefChatBar.Runtimes), the Claude Code one
// with the "+" menu's models (NewChatModels), each posting runtime + model to
// that chat's continue route the way its surface answers (HX-Redirect on the
// page; the panel body in the panel), with a confirm and its controls disabled
// while the request runs — and on no other chat, nor anywhere when no runtime
// is offered, nor in a team's shared room. RED before the fold: Continue was
// under the panel's thread list, never in the tab, never on the page.
func TestTheContinuePickerIsOnASideChatOnly(t *testing.T) {
	runtimes := []SessionRuntimeView{{Runtime: "claude-code", Label: "Claude Code"}, {Runtime: "opencode", Label: "OpenRouter"}}
	models := []string{"opus", "sonnet", "haiku"}
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		post := `hx-post="/agents/42/sessions/6/continue" hx-swap="none"`
		if surface == ChatSurfaceChiefPanel {
			post = `hx-post="/agents/42/sessions/6/continue\?surface=chief-panel" hx-target="#chief-panel-body" hx-swap="innerHTML"`
		}
		for _, c := range chiefKinds {
			bar := c.bar
			bar.AgentID, bar.Runtimes, bar.NewChatModels = 42, runtimes, models
			html := renderString(t, sessionsPanel(&bar, "chiefy", chiefSheetSessions(bar.SessionID), surface))
			has := strings.Contains(html, chiefContinueAttr+`=""`)
			if has != (c.kind == ChiefChatKindSide) {
				t.Errorf("%s %s: Continue shown=%v, want only on a side chat", surface, c.kind, has)
			}
			if !has {
				continue
			}
			for _, rt := range []string{"claude-code", "opencode"} {
				form := regexp.MustCompile(`<form ` + chiefContinueFormAttr + `="` + rt + `" ` + post + ` hx-confirm="[^"]+" hx-disabled-elt="find button, find select"[^>]*>` +
					`<input type="hidden" name="runtime" value="` + rt + `">`)
				if !form.MatchString(html) {
					t.Errorf("%s side: no %s continue form posting to the chat's continue route:\n%s", surface, rt, html)
				}
			}
			for _, m := range models {
				if !strings.Contains(html, `<option value="`+m+`">`+m+`</option>`) {
					t.Errorf("%s side: the continue picker lacks model %s", surface, m)
				}
			}
			if !strings.Contains(html, ">Continue in a new session</summary>") {
				t.Errorf("%s side: the continue group is not labelled", surface)
			}
			menuID := "chief-chat-menu-6"
			if surface == ChatSurfaceChiefPanel {
				menuID = "chief-panel-chat-menu-6"
			}
			menu := byID(parseFragment(t, html), menuID)
			if menu == nil || findAttr(menu, chiefContinueAttr) == nil || !nodeHasClass(menu, "w-80") {
				t.Errorf("%s side: Continue is not in the open chat's (wide) ⋯ menu", surface)
			}
			bare := bar
			bare.Runtimes = nil
			if strings.Contains(renderString(t, sessionsPanel(&bare, "chiefy", chiefSheetSessions(6), surface)), chiefContinueAttr+`=""`) {
				t.Errorf("%s side: Continue offered with no runtime offered", surface)
			}
			shared := bar
			shared.SharedRoom = true
			if strings.Contains(renderString(t, sessionsPanel(&shared, "chiefy", chiefSheetSessions(6), surface)), chiefContinueAttr+`=""`) {
				t.Errorf("%s side: Continue offered in a shared room", surface)
			}
		}
	}
}

// TestContinueOffersExactlyTheNewSessionChoices: on a side chat the Continue
// forms offer exactly what the "+ New session" menu does — the Claude Code
// models in order (NewChatModels), and OpenRouter when the menu offers it.
func TestContinueOffersExactlyTheNewSessionChoices(t *testing.T) {
	models := []string{"opus", "sonnet", "haiku", "claude-opus-4-1[1m]"}
	bar := &ChiefChatBar{AgentID: 42, SessionID: 6, NewChatModels: models, OpenRouter: true,
		Runtimes: []SessionRuntimeView{{Runtime: "claude-code", Label: "Claude Code"}, {Runtime: "opencode", Label: "OpenRouter"}}}
	html := renderString(t, sessionsPanel(bar, "chiefy", chiefSheetSessions(6), ChatSurfacePage))
	var cont []string
	for _, f := range regexp.MustCompile(`<form `+chiefContinueFormAttr+`="[^"]*"[\s\S]*?</form>`).FindAllString(html, -1) {
		rt := regexp.MustCompile(`name="runtime" value="([^"]*)"`).FindStringSubmatch(f)[1]
		if rt == "opencode" {
			cont = append(cont, "opencode · search")
			continue
		}
		for _, o := range regexp.MustCompile(`<option value="([^"]*)">`).FindAllStringSubmatch(f, -1) {
			cont = append(cont, rt+" · "+o[1])
		}
	}
	var plus []string
	for _, m := range newChatEntryRE.FindAllStringSubmatch(html, -1) {
		if m[4] != "" {
			plus = append(plus, "claude-code · "+m[4])
		}
	}
	if strings.Contains(html, chiefNewChatOpenRouterAttr) {
		plus = append(plus, "opencode · search")
	}
	if len(plus) != len(models)+1 {
		t.Fatalf("control: the + menu offers %v", plus)
	}
	if strings.Join(cont, "\n") != strings.Join(plus, "\n") {
		t.Errorf("Continue offers %v, + New session offers %v: they must be the same choices", cont, plus)
	}
}

// TestEachChipsMenuIsNamedForItsChat: the open chip's ⋯ (and its menu) is
// "Actions for <the chip's label>" — "Primary" on the primary, the chat's title
// on the others — and no other chip has one; and "Archived (n)" controls
// exactly the archived chips it shows and hides, by their ids, on both
// surfaces.
func TestEachChipsMenuIsNamedForItsChat(t *testing.T) {
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		for _, c := range []struct {
			bar  ChiefChatBar
			want string
		}{
			{ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true}, "Actions for Primary"},
			{ChiefChatBar{AgentID: 42, SessionID: 8}, "Actions for Side two"},
			{ChiefChatBar{AgentID: 42, SessionID: 7, Archived: true}, "Actions for Put away"},
		} {
			html := renderString(t, sessionsPanel(&c.bar, "chiefy", chiefSheetSessions(c.bar.SessionID), surface))
			var names []string
			for _, m := range regexp.MustCompile(`aria-haspopup="menu" aria-expanded="false" aria-label="([^"]*)"`).FindAllStringSubmatch(html, -1) {
				names = append(names, m[1])
			}
			if got := strings.Join(names, " | "); got != c.want {
				t.Errorf("%s on %d: the ⋯ names are %q, want %q", surface, c.bar.SessionID, got, c.want)
			}
		}
		html := renderString(t, sessionsPanel(&ChiefChatBar{AgentID: 42, SessionID: 5, Primary: true}, "chiefy", chiefSheetSessions(5), surface))
		prefix := "chief-chip-"
		if surface == ChatSurfaceChiefPanel {
			prefix = "chief-panel-chip-"
		}
		if !strings.Contains(html, `aria-controls="`+prefix+`7"`) || !regexp.MustCompile(`<li `+chiefChipAttr+`="7" `+chiefChipKindAttr+`="archived" `+chiefArchivedChipAttr+`="" hidden(="")? id="`+prefix+`7"`).MatchString(html) {
			t.Errorf("%s: Archived (n) does not control the archived chip by its id", surface)
		}
	}
}

// TestThePanelsEscapeStepsAsideForAnOpenPopover: the panel's Escape handler
// returns while a popover (a chip's ⋯ menu) is open, so that Escape closes the
// menu and not the panel. e2e chief-ux drives the keys.
func TestThePanelsEscapeStepsAsideForAnOpenPopover(t *testing.T) {
	js := renderString(t, chiefPanelScript())
	esc := strings.Index(js, `if (e.key !== 'Escape' || e.defaultPrevented) return;`)
	guard := strings.Index(js, `try { if (document.querySelector(':popover-open')) return; } catch (err) {}`)
	shut := -1
	if guard > esc && esc >= 0 {
		shut = strings.Index(js[guard:], `setOpen(false);`)
	}
	if esc < 0 || guard < esc || shut < 0 || shut > 400 {
		t.Errorf("the panel's Escape handler has no :popover-open guard before it shuts the panel (%d, %d, %d)", esc, guard, shut)
	}
}

// sessionsPanel is the sessions dropdown's body for b on surface (in that
// surface's dropdown).
func sessionsPanel(b *ChiefChatBar, name string, sessions []SessionView, surface ChatSurface) g.Node {
	return chiefSessionsPanel(b, name, sessions, surface, chiefSessionsPickerID(surface))
}

// TestTheSessionsScriptReadsTextNotMarkup: the sessions dropdown's filter reads
// a row's words by textContent and an attribute's value — never innerHTML or
// innerText's markup-sensitive cousins — and a ⋯ action's answer reopens the
// dropdown the action was in (its closest dropdown). A spelled
// guard on the script's source, paired with e2e's behaviour; a title carrying
// markup is escaped where it is drawn (TestFocusTextIsEscapedEverywhereItIsDrawn's
// rule, textplain).
func TestTheSessionsScriptReadsTextNotMarkup(t *testing.T) {
	js := renderString(t, chiefSessionsScript())
	for _, banned := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "eval("} {
		if strings.Contains(js, banned) {
			t.Errorf("the Sessions script uses %s", banned)
		}
	}
	for _, want := range []string{"a.textContent", "var d = el.closest(PICKER);", "if (!d || !d.matches(PICKER)) return;", "d.open = true;", "if (s) { try { s.focus({ preventScroll: true }); } catch (e) {} }"} {
		if !strings.Contains(js, want) {
			t.Errorf("the Sessions script lacks %s", want)
		}
	}
	// A title with markup in it is text in the row and in the bar.
	sessions := chiefSheetSessions(8)
	sessions[2].Title = `<svg onload="alert(1)">x`
	for surface, markup := range chiefSurfaces(t, 8, sessions) {
		if strings.Contains(markup, `<svg onload`) {
			t.Errorf("%s: a title's markup is drawn as markup", surface)
		}
	}
}
