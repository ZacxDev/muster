package ui

import (
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// THE CHIEF'S SESSIONS DROPDOWN (chiefCurrentChat, chiefSessionsPanel,
// chiefSessionsScript) on the bar over the transcript, and the list icon's
// sheet (chiefIndexButton, chiefIndexSheet) it left: Your messages and What it
// worked on. On the chief's page and in the chief panel. (The file keeps the
// name of the sheet's tab the dropdown replaced, which had replaced a
// drawer.) e2e chief-sessions-tab.spec.ts drives them in a browser.
//
// 🔴 THE PAGE-LEVEL TESTS HERE NAME ONLY WHAT main HAD TOO (AgentDetailPage,
// chiefPanelBody, MirrorViewPage) AND SPELL EVERY MARK AS A LITERAL, so each
// compiles against the code before this change and is shown red there (the
// PR's matrix), and a renamed constant cannot carry its assertion along.

// chiefSurfaces renders a chief on chat on, with sessions, on each surface:
// the page (a gateway chief's two-row header and a claude-code chief's folded
// one) and the panel body — the viewer's own chief (MessageSearch).
func chiefSurfaces(t *testing.T, on int64, sessions []SessionView) map[string]string {
	t.Helper()
	bar := ChiefChatBar{SessionID: on, Primary: on == 5, Archived: on == 7, MessageSearch: true}
	out := map[string]string{}
	for _, kind := range []string{"gateway", "claude-code"} {
		v := chiefChatView(ChatSurfacePage, bar, sessions)
		v.Kind = kind
		v.FocusHistory = "/ui/focus/history?subject=agent%3A42"
		// A card, as every page the server draws has: a claude-code chief's
		// list icon is an entry of its ⋯ menu, which needs one.
		v.Card = AgentCardView{ID: v.ID, Name: v.Name, Kind: kind, IsChief: true}
		out["page/"+kind] = renderString(t, AgentDetailPage(v, Features{}))
	}
	v := chiefChatView(ChatSurfaceChiefPanel, bar, sessions)
	v.FocusHistory = "/ui/focus/history?subject=agent%3A42"
	out["panel"] = renderString(t, chiefPanelBody(ChiefPanelView{Configured: true, Chat: v}))
	return out
}

// sheetOf is surface's sheet and its id: the page's #chat-index, the panel's
// #chief-panel-index.
func chiefSheetOf(t *testing.T, surface, markup string) (*html.Node, string) {
	t.Helper()
	id := "chat-index"
	if surface == "panel" {
		id = "chief-panel-index"
	}
	s := byID(parseFragment(t, markup), id)
	if s == nil {
		t.Fatalf("%s: no sheet #%s", surface, id)
	}
	return s, id
}

// tabIDs is the data-tab of each tab under n, in order.
func tabIDs(n *html.Node) []string {
	var out []string
	for _, tab := range allAttr(n, "data-tab") {
		if attrOf(tab, "role") == "tab" {
			out = append(out, attrOf(tab, "data-tab"))
		}
	}
	return out
}

// chiefPickerOf is surface's sessions dropdown (the <details> on the bar) and
// its id.
func chiefPickerOf(t *testing.T, surface, markup string) (*html.Node, string) {
	t.Helper()
	id := "chief-sessions-picker"
	if surface == "panel" {
		id = "chief-panel-sessions-picker"
	}
	d := byID(parseFragment(t, markup), id)
	if d == nil {
		t.Fatalf("%s: no sessions dropdown #%s", surface, id)
	}
	return d, id
}

// firstElement is n's first element child.
func firstElement(n *html.Node) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			return c
		}
	}
	return nil
}

// TestTheChiefsSessionsAreTheBarsDropdown: on the chief's page (both headers)
// and in the chief panel, the bar over the transcript (data-chief-chat-strip,
// h-11) holds ONE native <details> — drawn closed — whose first child is the
// <summary> trigger (aria-expanded="false", aria-controls naming the list
// inside the same <details>); the list is OUT OF THE FLOW (absolute, a max
// height, its own scroll) and holds every chat (5, 6, 8, 7 in the order given)
// as titled rows in ONE list — no row is a disclosure of its own — with New
// session, a LABELLED search box with the Archived toggle on its line, and the
// "No sessions match" line, hidden. RED at main: the bar was plain text and
// the chats were the sheet's first tab.
func TestTheChiefsSessionsAreTheBarsDropdown(t *testing.T) {
	for surface, markup := range chiefSurfaces(t, 5, chiefSheetSessions(5)) {
		doc := parseFragment(t, markup)
		bars := allAttr(doc, "data-chief-chat-strip")
		if len(bars) != 1 || !nodeHasClass(bars[0], "h-11") {
			t.Fatalf("%s: %d bars (want 1, h-11)", surface, len(bars))
		}
		pickers := allAttr(doc, "data-chief-sessions-picker")
		if len(pickers) != 1 {
			t.Fatalf("%s: %d sessions dropdowns, want 1", surface, len(pickers))
		}
		_, id := chiefPickerOf(t, surface, markup)
		d := pickers[0]
		if attrOf(d, "id") != id || d.Data != "details" || hasAttr(d, "open") || !insideAttr(d, bars[0]) {
			t.Fatalf("%s: the dropdown is not a closed <details> in the bar: <%s open=%v>", surface, d.Data, hasAttr(d, "open"))
		}
		sum := firstElement(d)
		if sum == nil || sum.Data != "summary" || !hasAttr(sum, "data-chief-sessions-trigger") || attrOf(sum, "id") != id+"-open" {
			t.Fatalf("%s: the dropdown's first child is not its <summary> trigger: %v", surface, sum)
		}
		if attrOf(sum, "aria-expanded") != "false" {
			t.Errorf("%s: the trigger is drawn aria-expanded=%q, want false", surface, attrOf(sum, "aria-expanded"))
		}
		list := byID(d, attrOf(sum, "aria-controls"))
		if list == nil || !hasAttr(list, "data-chief-sessions-list") {
			t.Fatalf("%s: the trigger's aria-controls (%q) names no list inside the dropdown", surface, attrOf(sum, "aria-controls"))
		}
		for _, c := range []string{"absolute", "top-full", "overflow-y-auto"} {
			if !nodeHasClass(list, c) {
				t.Errorf("%s: the open list is not out of the flow over the transcript: no %s in %q", surface, c, attrOf(list, "class"))
			}
		}
		if !strings.Contains(attrOf(list, "class"), "max-h-[") {
			t.Errorf("%s: the list has no max height", surface)
		}
		panel := findAttr(list, "data-chief-chats")
		if panel == nil {
			t.Fatalf("%s: the list holds no chats", surface)
		}
		var rows []string
		for _, li := range allAttr(panel, "data-chief-chip") {
			rows = append(rows, attrOf(li, "data-chief-chip"))
			// A row is not a collapsible: no <details>/<summary> of its own
			// (its ⋯ menu's two-step Fresh primary is the popover's, not the
			// row's).
			collapsible := false
			walkNodes(li, func(c *html.Node) bool {
				if c.Type == html.ElementNode && hasAttr(c, "data-chief-chat-menu") {
					return false
				}
				if c.Type == html.ElementNode && (c.Data == "details" || c.Data == "summary") {
					collapsible = true
				}
				return true
			})
			if li.Data != "li" || collapsible {
				t.Errorf("%s: row %s is not a plain row of the one list", surface, attrOf(li, "data-chief-chip"))
			}
		}
		if strings.Join(rows, ",") != "5,6,8,7" {
			t.Errorf("%s: the dropdown's rows are %v, want 5,6,8,7", surface, rows)
		}
		if n := len(allAttr(panel, "data-chief-chat-row")); n != 4 {
			t.Errorf("%s: %d switching rows, want 4", surface, n)
		}
		if findAttr(panel, "data-chief-side-chat") == nil {
			t.Errorf("%s: the dropdown has no New session", surface)
		}
		search := findAttr(panel, "data-chief-sessions-search")
		if search == nil || attrOf(search, "type") != "search" {
			t.Fatalf("%s: no search box", surface)
		}
		var label *html.Node
		for _, l := range allAttr(panel, "for") {
			if attrOf(l, "for") == attrOf(search, "id") && l.Data == "label" {
				label = l
			}
		}
		if attrOf(search, "id") == "" || label == nil || focusNodeText(label) != "Search sessions" {
			t.Errorf("%s: the search box has no label of its own", surface)
		}
		// The search's line: the box and the one Archived toggle, siblings.
		toggle := findAttr(panel, "data-chief-archived")
		if toggle == nil || toggle.Parent != search.Parent || focusNodeText(toggle) != "Archived (1)" {
			t.Errorf("%s: the Archived toggle is not on the search's line", surface)
		}
		none := findAttr(panel, "data-chief-sessions-none")
		if none == nil || !hasAttr(none, "hidden") || focusNodeText(none) != "No sessions match" {
			t.Errorf("%s: no hidden \"No sessions match\" line: %v", surface, none)
		}
	}
}

// insideAttr: n is a descendant of ancestor.
func insideAttr(n, ancestor *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p == ancestor {
			return true
		}
	}
	return false
}

// TestTheIndexSheetHasExactlyTwoTabs: the list icon's sheet, on the chief's
// page (both headers) and in the chief panel, has exactly two tabs — messages,
// focus — and none of the chief's chats: no Sessions tab, no row, no chip, no
// search, no New session. RED at main: three tabs, sessions first.
func TestTheIndexSheetHasExactlyTwoTabs(t *testing.T) {
	for surface, markup := range chiefSurfaces(t, 5, chiefSheetSessions(5)) {
		sheet, id := chiefSheetOf(t, surface, markup)
		if got := strings.Join(tabIDs(sheet), ","); got != "messages,focus" {
			t.Errorf("%s: the sheet's tabs are %q, want messages,focus", surface, got)
		}
		if byID(sheet, id+"-tabs-tab-sessions") != nil || byID(sheet, id+"-tabs-panel-sessions") != nil {
			t.Errorf("%s: the sheet still has a Sessions tab", surface)
		}
		for _, mark := range []string{"data-chief-chats", "data-chief-chip", "data-chief-filter", "data-chief-sessions-search", "data-chief-side-chat", "data-chief-sessions-picker"} {
			if findAttr(sheet, mark) != nil {
				t.Errorf("%s: the sheet carries %s", surface, mark)
			}
		}
	}
}

// TestTheMirroredViewsSheetHasNoSessionsTab: a mirrored session's sheet keeps
// its two tabs and carries none of the chief's chats. An invariant guard (the
// change did not touch the mirrored view's tabs): green at main and here.
func TestTheMirroredViewsSheetHasNoSessionsTab(t *testing.T) {
	page := renderString(t, MirrorViewPage(MirrorViewView{Host: "host-a", Session: "main", Window: "@2"}))
	sheet := byID(parseFragment(t, page), "chat-index")
	if sheet == nil {
		t.Fatal("no index sheet")
	}
	if got := strings.Join(tabIDs(sheet), ","); got != "messages,focus" {
		t.Errorf("the mirrored view's tabs are %q, want messages,focus", got)
	}
	for _, banned := range []string{"data-chief-chats", "data-chief-chip", "data-chief-filter", "data-chief-sessions-search", "data-chief-side-chat"} {
		if strings.Contains(page, banned) {
			t.Errorf("the mirrored view carries %s", banned)
		}
	}
}

// TestNoSessionsDrawerIsLeft: the drawer is gone from the chief's page and
// panel — no Sessions button, no drawer, no ✕ or backdrop of its own, neither
// of its ids — and the bar over the transcript holds ONE control outside the
// dropdown's list: its <summary>. RED at main for the second half: the bar was
// plain text (no <summary>).
func TestNoSessionsDrawerIsLeft(t *testing.T) {
	for _, on := range []int64{5, 8} {
		for surface, markup := range chiefSurfaces(t, on, chiefSheetSessions(on)) {
			for _, banned := range []string{"data-chief-sessions-open", "data-chief-sessions-drawer", "data-chief-sessions-close",
				"data-chief-sessions-backdrop", `id="chief-sessions"`, `id="chief-panel-sessions"`} {
				if strings.Contains(markup, banned) {
					t.Errorf("%s on %d: still carries %s", surface, on, banned)
				}
			}
			bars := allAttr(parseFragment(t, markup), "data-chief-chat-strip")
			if len(bars) != 1 {
				t.Fatalf("%s on %d: %d bars, want 1", surface, on, len(bars))
			}
			var controls []string
			walkNodes(bars[0], func(c *html.Node) bool {
				if c.Type != html.ElementNode {
					return true
				}
				if hasAttr(c, "data-chief-sessions-list") {
					return false // the open list's own controls
				}
				switch c.Data {
				case "button", "a", "input", "form", "summary", "select":
					controls = append(controls, c.Data)
				}
				return true
			})
			if strings.Join(controls, ",") != "summary" {
				t.Errorf("%s on %d: the bar's controls outside the list are %v, want [summary]", surface, on, controls)
			}
		}
	}
}

// findTag is the first element named tag under n (n included).
func findTag(n *html.Node, tag string) *html.Node {
	var out *html.Node
	walkNodes(n, func(c *html.Node) bool {
		if out == nil && c.Type == html.ElementNode && c.Data == tag {
			out = c
		}
		return out == nil
	})
	return out
}

// chiefTrigger is surface's dropdown trigger (its <summary>).
func chiefTrigger(t *testing.T, surface, markup string) *html.Node {
	t.Helper()
	d, _ := chiefPickerOf(t, surface, markup)
	s := findAttr(d, "data-chief-sessions-trigger")
	if s == nil || s.Data != "summary" {
		t.Fatalf("%s: no <summary> trigger", surface)
	}
	return s
}

// TestTheBarNamesTheChatOnScreen: the dropdown's trigger — a <summary> whose
// accessible name is its content (no aria-label to override it) — names the
// chat on screen and is marked with its id: "★Primary" on the primary (the ★
// hidden from a screen reader, which hears "Session: Primary"), else its
// title, "New chat" while it has none — never its model, in words or as an
// attribute (the lean list). Pairwise-distinct
// titles, so a trigger naming the wrong chat reads differently. RED at main:
// there was no trigger (the bar was plain text).
func TestTheBarNamesTheChatOnScreen(t *testing.T) {
	for _, c := range []struct {
		on    int64
		model string
		text  string
		star  bool
	}{
		{5, "", "Session: ★Primary", true},
		{8, "", "Session: Side two", false},
		{8, "sonnet", "Session: Side two", false},
		{7, "", "Session: Put away", false},
		{9, "", "Session: New chat", false},
	} {
		sessions := append(chiefSheetSessions(c.on), SessionView{ID: 9, Active: c.on == 9})
		for i := range sessions {
			sessions[i].Unread = false // no count in the trigger's words
			if sessions[i].ID == c.on {
				sessions[i].Model = c.model
			}
		}
		for surface, markup := range chiefSurfaces(t, c.on, sessions) {
			trig := chiefTrigger(t, surface, markup)
			if got := focusNodeText(trig); got != c.text {
				t.Errorf("%s on %d: the trigger reads %q, want %q", surface, c.on, got, c.text)
			}
			if hasAttr(trig, "aria-label") || hasAttr(trig, "aria-labelledby") {
				t.Errorf("%s on %d: the trigger's name is not its words", surface, c.on)
			}
			if got := attrOf(trig, "data-chief-current-chat"); got != strconv.FormatInt(c.on, 10) {
				t.Errorf("%s on %d: the trigger marks chat %q", surface, c.on, got)
			}
			star := findAttr(trig, "data-session-default")
			if (star != nil) != c.star || (star != nil && attrOf(star, "aria-hidden") != "true") {
				t.Errorf("%s on %d: ★ %v, want %v (aria-hidden)", surface, c.on, star != nil, c.star)
			}
			if tag := findAttr(trig, "data-chief-chip-model"); tag != nil {
				t.Errorf("%s on %d: the trigger carries a model attribute", surface, c.on)
			}
		}
	}
}

// TestTheTriggerCountsUnreadChatsElsewhere: the dropdown's trigger counts the
// chats OTHER than the one on screen with an unread reply (2 is not 1, so a
// count stuck at one is caught; the one on screen unread counts for nothing),
// and says so in its name; and the list icon (the page's header's
// #chat-index-open — on a claude-code chief's page an entry of its ⋯ menu —
// the panel title bar's #chief-panel-index-open) opens its own sheet, named
// "Your messages and what it worked on" whatever is unread, with no dot. RED at
// main: the count was on the sheet's first tab and the dot on the icon.
func TestTheTriggerCountsUnreadChatsElsewhere(t *testing.T) {
	for _, c := range []struct {
		on     int64
		unread []int64
		count  string // "" = no count
	}{
		{5, nil, ""},
		{6, []int64{6}, ""},
		{5, []int64{6}, "1"},
		{5, []int64{6, 7}, "2"},
	} {
		sessions := chiefSheetSessions(c.on)
		for i := range sessions {
			sessions[i].Unread = false
			for _, u := range c.unread {
				if sessions[i].ID == u {
					sessions[i].Unread = true
				}
			}
		}
		for surface, markup := range chiefSurfaces(t, c.on, sessions) {
			doc := parseFragment(t, markup)
			_, id := chiefSheetOf(t, surface, markup)
			icon := byID(doc, id+"-open")
			if icon == nil || attrOf(icon, "aria-controls") != id || attrOf(icon, "aria-haspopup") != "dialog" {
				t.Fatalf("%s: no list icon opening #%s: %v", surface, id, icon)
			}
			if surface != "panel" && !insideTag(icon, "header") {
				t.Errorf("%s: the list icon is not in the header", surface)
			}
			if got := attrOf(icon, "aria-label"); got != "Your messages and what it worked on" {
				t.Errorf("%s on %d: the icon is named %q", surface, c.on, got)
			}
			// The icon holds its svg and nothing else (a ⋯ menu entry, its svg
			// and its label): no mark rides on it.
			var kids []string
			for k := icon.FirstChild; k != nil; k = k.NextSibling {
				if k.Type == html.ElementNode {
					kids = append(kids, k.Data)
				}
			}
			want := "svg"
			if attrOf(icon, "role") == "menuitem" {
				want = "svg,span"
			}
			if strings.Join(kids, ",") != want {
				t.Errorf("%s on %d: the list icon holds %v, want %s", surface, c.on, kids, want)
			}
			trig := chiefTrigger(t, surface, markup)
			cnt := findAttr(trig, "data-chief-sessions-count")
			got := ""
			if cnt != nil {
				got = attrOf(cnt, "data-chief-sessions-count")
			}
			if got != c.count {
				t.Errorf("%s on %d, unread %v: the trigger counts %q, want %q", surface, c.on, c.unread, got, c.count)
			}
			if n := len(allAttr(doc, "data-chief-sessions-count")); n != len(c.count) {
				t.Errorf("%s on %d: %d counts on the page, want %d", surface, c.on, n, len(c.count))
			}
			if c.count != "" && !strings.HasSuffix(focusNodeText(trig), c.count+", "+c.count+" unread in other sessions") {
				t.Errorf("%s: the trigger reads %q", surface, focusNodeText(trig))
			}
		}
	}
}

// TestThePanelsSheetIsInThePanelsColumn: the panel's sheet is ABSOLUTE in the
// panel body's column — never fixed, which inside the transformed panel would
// be placed by the panel — and the column it lands in is the relative,
// overflow-hidden one carrying the active-session mark; the page's sheet is
// fixed over the screen. Both a fixed height. The panel's sessions dropdown
// is in the same column (its bar a child of it), so its open list is clipped to
// the panel. The panel's title bar holds the icon (out of band) and no
// thread-list launcher.
func TestThePanelsSheetIsInThePanelsColumn(t *testing.T) {
	ms := chiefSurfaces(t, 5, chiefSheetSessions(5))
	page, _ := chiefSheetOf(t, "page/gateway", ms["page/gateway"])
	panel, _ := chiefSheetOf(t, "panel", ms["panel"])
	if !nodeHasClass(page, "fixed") || nodeHasClass(page, "absolute") {
		t.Errorf("the page's sheet is not fixed: %s", attrOf(page, "class"))
	}
	if !nodeHasClass(panel, "absolute") || nodeHasClass(panel, "fixed") {
		t.Errorf("the panel's sheet is not absolute: %s", attrOf(panel, "class"))
	}
	col := panel.Parent
	if col == nil || !hasAttr(col, "data-chief-active-session") || !nodeHasClass(col, "relative") || !nodeHasClass(col, "overflow-hidden") {
		t.Errorf("the panel's sheet is not a child of the relative, clipping column: %v", col)
	}
	picker := byID(col, "chief-panel-sessions-picker")
	if picker == nil {
		t.Fatal("the panel's sessions dropdown is not in the panel body's column")
	}
	if bar := picker.Parent; bar == nil || !hasAttr(bar, "data-chief-chat-strip") || bar.Parent != col {
		t.Errorf("the panel's sessions dropdown is not on a bar in the panel body's column")
	}
	for name, s := range map[string]*html.Node{"page": page, "panel": panel} {
		box := findAttr(s, "data-chat-index-close").NextSibling
		if !nodeHasClass(box, "h-[70dvh]") {
			t.Errorf("%s: the sheet is not a fixed height", name)
		}
	}
	slot := byID(parseFragment(t, ms["panel"]), "chief-panel-actions")
	if slot == nil || attrOf(slot, "hx-swap-oob") != "true" || byID(slot, "chief-panel-index-open") == nil || findAttr(slot, "for") != nil {
		t.Errorf("the panel's title bar does not carry the list icon alone (no thread-list launcher): %v", slot)
	}
}

// TestInvariantTwoSheetsOnOneDocumentEachOpenTheirOwn — 🔴 AN INVARIANT GUARD,
// NOT REGRESSION COVERAGE: no page muster serves today holds both sheets (the
// chief page and the mirrored view are their own documents; the panel lives
// in the home shell only), so no served path has ever hit the hazard. It pins
// the opener-scoped lookup so a FUTURE document holding both works: the page's
// sheet and sessions dropdown and the panel's share NO id — not the sheet's,
// not the dropdown's, not a tab's, not a part's — each opener controls its own
// (aria-controls), and the scripts find a part INSIDE the sheet or dropdown it
// belongs to, never by a document-wide id (the old chatIndexScript looked up
// 'chat-index', 'chat-index-open' and 'chat-index-list' by id). e2e's "two
// sheets" case is the same guard in a browser.
func TestInvariantTwoSheetsOnOneDocumentEachOpenTheirOwn(t *testing.T) {
	ms := chiefSurfaces(t, 5, chiefSheetSessions(5))
	ids := func(markup string, roots ...string) map[string]bool {
		out := map[string]bool{}
		for _, root := range roots {
			s := byID(parseFragment(t, markup), root)
			if s == nil {
				t.Fatalf("no #%s", root)
			}
			out[root] = true
			for _, n := range allAttr(s, "id") {
				out[attrOf(n, "id")] = true
			}
		}
		return out
	}
	page := ids(ms["page/gateway"], "chat-index", "chief-sessions-picker")
	panel := ids(ms["panel"], "chief-panel-index", "chief-panel-sessions-picker")
	if len(page) < 10 || len(panel) < 10 {
		t.Fatalf("control: too few ids to compare (%d, %d)", len(page), len(panel))
	}
	for id := range page {
		if panel[id] {
			t.Errorf("both sheets carry id %q", id)
		}
	}
	js := renderString(t, chatIndexScript()) + renderString(t, chiefSessionsScript())
	for _, banned := range []string{"getElementById('chat-index", `getElementById("chat-index`, "#chat-index",
		"getElementById('chief-", "#chief-sessions-picker", "#chief-panel-sessions-picker", "'chief-sessions-picker", "'chief-panel-sessions-picker"} {
		if strings.Contains(js, banned) {
			t.Errorf("a script finds a part by one surface's id: %s", banned)
		}
	}
}

// TestTheDropdownsKeysAndClicksAreItsOwn: the sessions dropdown's script —
// (1) keeps the trigger's aria-expanded in step with the <details> from its
// toggle event (a capture listener: toggle does not bubble); (2) takes Escape
// in a CAPTURE listener on document (before the chief panel's, which would
// shut the whole panel) only when the key's TARGET is inside an open dropdown
// (an Escape in the composer's slash menu or the chat search is theirs),
// returning while a popover (a row's ⋯, the "+" menu) is open, and only then
// preventDefault, stopPropagation and the shut that puts the focus back on the
// trigger; (3) shuts an open dropdown on a click whose target it does not
// contain, and on focus moving to a control outside it, without moving the
// focus. A spelled guard
// on the source; e2e chief-sessions-tab.spec.ts drives the keys and clicks.
func TestTheDropdownsKeysAndClicksAreItsOwn(t *testing.T) {
	js := renderString(t, chiefSessionsScript())
	listener := func(head string) string {
		i := strings.Index(js, head)
		if i < 0 {
			t.Fatalf("no listener %s", head)
		}
		body := js[i:]
		end := strings.Index(body, "}, true);")
		if end < 0 {
			t.Fatalf("%s is not a capture listener", head)
		}
		return body[:end]
	}
	tg := listener(`document.addEventListener('toggle', function (e) {`)
	if !strings.Contains(tg, `if (s) s.setAttribute('aria-expanded', d.open ? 'true' : 'false');`) {
		t.Error("the toggle listener does not set the trigger's aria-expanded from the <details>")
	}
	kd := listener(`document.addEventListener('keydown', function (e) {`)
	esc := strings.Index(kd, `if (e.key !== 'Escape' || e.defaultPrevented) return;`)
	guard := strings.Index(kd, `try { if (document.querySelector(':popover-open')) return; } catch (err) {}`)
	pd := strings.Index(kd, `e.preventDefault();`)
	sp := strings.Index(kd, `e.stopPropagation();`)
	inside := strings.Index(kd, `var d = t && t.closest ? t.closest(PICKER + '[open]') : null;`)
	mine := strings.Index(kd, `if (!d || d.closest('[inert]')) return;`)
	shut := strings.Index(kd, `shut(d, true);`)
	if !(esc >= 0 && esc < inside && inside < mine && mine < guard && guard < pd && pd < shut && guard < sp && sp < shut) {
		t.Errorf("Escape: want the dropdown found from the key's target and returned on when there is none, the popover guard, then preventDefault and stopPropagation, then the shut (%d %d %d %d %d %d %d)", esc, inside, mine, guard, pd, sp, shut)
	}
	fo := listener(`document.addEventListener('focusout', function (e) {`)
	if !strings.Contains(fo, `if (!d || !to || d.contains(to)) return;`) || !strings.Contains(fo, `shut(d, false);`) {
		t.Error("focus leaving for a control outside does not shut the dropdown")
	}
	if !strings.Contains(js, `if (focus && s) { try { s.focus({ preventScroll: true }); } catch (e) {} }`) {
		t.Error("the shut does not put the focus back on the trigger")
	}
	ck := listener(`document.addEventListener('click', function (e) {
    var t = e.target, ds`)
	if !strings.Contains(ck, `if (!(t && t.nodeType === 1 && ds[i].contains(t))) shut(ds[i], false);`) {
		t.Error("a click outside does not shut the dropdown")
	}
}

// TestTheSheetsEscapeIsCapturedAndStepsAsideForAPopover: the sheet's keydown
// listener is a CAPTURE listener on document (so it runs before the chief
// panel's, which would shut the whole panel), it returns while a popover (a
// row's ⋯ menu) is open, and only then takes the key — preventDefault (the
// panel's handler skips a prevented Escape) and stopPropagation — and shuts
// the sheet. RED at main: the sheet's Escape was a bubbling listener that shut
// it whatever was open. e2e drives the keys.
func TestTheSheetsEscapeIsCapturedAndStepsAsideForAPopover(t *testing.T) {
	js := renderString(t, chatIndexScript())
	start := strings.Index(js, `document.addEventListener('keydown', function (e) {`)
	if start < 0 {
		t.Fatal("no keydown listener")
	}
	body := js[start:]
	end := strings.Index(body, "}, true);")
	if end < 0 {
		t.Fatal("the keydown listener is not a capture listener")
	}
	body = body[:end]
	esc := strings.Index(body, `if (e.key === 'Escape') {`)
	guard := strings.Index(body, `try { if (document.querySelector(':popover-open')) return; } catch (err) {}`)
	pd := strings.Index(body, `e.preventDefault();`)
	sp := strings.Index(body, `e.stopPropagation();`)
	shut := strings.Index(body, `close();`)
	if !(esc >= 0 && esc < guard && guard < pd && pd < shut && guard < sp && sp < shut) {
		t.Errorf("Escape: want the popover guard, then preventDefault and stopPropagation, then the shut (%d %d %d %d %d)", esc, guard, pd, sp, shut)
	}
	if !strings.Contains(renderString(t, chiefPanelScript()), `if (e.key !== 'Escape' || e.defaultPrevented) return;`) {
		t.Error("the panel's Escape does not skip a prevented one")
	}
	// Tab too: a popover above the sheet (the switcher's search palette, a ⋯
	// menu) keeps it; the trap steps aside before it moves any focus.
	tab := strings.Index(body, `if (e.key !== 'Tab') return;`)
	tabGuard := strings.Index(body[max(tab, 0):], `try { if (document.querySelector(':popover-open')) return; } catch (err) {}`)
	trap := strings.Index(body[max(tab, 0):], `var f = focusables(cur);`)
	if tab < 0 || tabGuard < 0 || trap < 0 || tabGuard > trap {
		t.Errorf("Tab: want the popover guard before the trap (%d %d %d)", tab, tabGuard, trap)
	}
}
