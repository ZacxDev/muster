package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/agents"
)

// headerCase is one header shape under test: the document, the header row,
// the ⋯ menu, and what each must hold.
type headerCase struct {
	name      string
	doc       *html.Node
	row, menu *html.Node
	// The row's controls, by rowControl's names, in order.
	row_ []string
	// The menu's tools (HeaderEntryAttr values), in order.
	entries []string
	// The status element's id.
	status string
}

// rowControl names an interactive element of a header row for the set
// assertions: one of the kept controls, or "other:…" for anything else (so a
// control that grows into the row is reported, not ignored).
func rowControl(n *html.Node) string {
	for p := n; p != nil; p = p.Parent {
		if p.Type != html.ElementNode {
			continue
		}
		id, _ := ccAttr(p, "id")
		switch {
		case id == "sidebar-open":
			return "nav"
		case id == "preview-slot":
			return "open"
		case id == "mv-context" || id == "chief-context-chip":
			// The context readout: the mirrored view's, in the title's status
			// line; a chief chat's (once its answer has filled its slot).
			return "context"
		case id == MirrorPlaceSheetID+"-open" || id == chiefChatInfoID+"-open":
			// The ⓘ: a mirrored session's place, a chief chat's model and ids.
			return "info"
		case id == AgentMenuID+"-open" || id == MirrorMenuID+"-open":
			return "menu"
		}
		if _, ok := ccAttr(p, "data-agent-title"); ok {
			return "title"
		}
		if _, ok := ccAttr(p, "data-asker-asks-link"); ok {
			return "asks"
		}
	}
	id, _ := ccAttr(n, "id")
	label, _ := ccAttr(n, "aria-label")
	return "other:" + n.Data + "#" + id + "[" + label + "]"
}

// rowControls is every control in row that is not inside a popover (the ⋯
// menu, the full-title popover), named by rowControl; consecutive repeats of
// one name (the title's button and its "…") are one.
func rowControls(row *html.Node) []string {
	var out []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if _, pop := ccAttr(n, "popover"); pop {
				return
			}
			switch n.Data {
			case "button", "a", "label", "input", "select", "textarea", "summary":
				name := rowControl(n)
				if len(out) == 0 || out[len(out)-1] != name {
					out = append(out, name)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(row)
	return out
}

// menuEntries is the HeaderEntryAttr value of every entry in menu, in order.
func menuEntries(menu *html.Node) []string {
	var out []string
	for _, n := range ccWithAttr(menu, HeaderEntryAttr, "") {
		v, _ := ccAttr(n, HeaderEntryAttr)
		out = append(out, v)
	}
	return out
}

// htmlOf is n's markup.
func htmlOf(t *testing.T, n *html.Node) string {
	t.Helper()
	var b strings.Builder
	if err := html.Render(&b, n); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// headerOpen is the Open button's view: the pages feature on with two pages.
func headerOpen() *PluginChips { return &PluginChips{PagesOn: true, Pages: 2} }

func foldedCase(t *testing.T, chief bool) headerCase {
	t.Helper()
	v := chiefPageView(chief)
	v.Open = headerOpen()
	v.FocusHistory = FocusHistoryPath("agent:7", "")
	want := []string{HeaderEntrySearch, HeaderEntryNewChat, HeaderEntryHistory, HeaderEntryWorkedOn, HeaderEntryTerminal}
	name := "a dispatched agent"
	row := []string{"nav", "title", "asks", "open", "menu"}
	if chief {
		// A chief's chat: its ⓘ after the title (chief_header_info.go); its
		// context chip is loaded into its slot after the page, so not here.
		row = []string{"nav", "title", "info", "asks", "open", "menu"}
		bar := ChiefChatBar{SessionID: 3, Primary: true, AgentID: 7, AgentName: "chief-cc"}
		v.ChiefChat, v.Surface = &bar, ChatSurfacePage
		v.Sessions = []SessionView{{ID: 3, Active: true}, {ID: 4, Unread: true}}
		want = []string{HeaderEntrySearch, HeaderEntryIndex, HeaderEntryTerminal}
		name = "the chief"
	}
	doc := ccParse(t, renderString(t, AgentDetailPage(v, Features{})))
	header := ccFirst(t, doc, "data-folded-header", "")
	return headerCase{name: name, doc: doc, row: header.FirstChild, menu: ccFirst(t, doc, "id", AgentMenuID),
		row_: row, entries: want, status: "agent-status"}
}

func mirrorCase(t *testing.T) headerCase {
	t.Helper()
	v := MirrorViewView{Host: "host-a", Session: "main", Window: "@1", Interactive: true,
		AsksSrc: "/attention/asker?from=x", Asks: AskerAsksBadgeHTML(2, "/attention?from=x", true), Plugins: headerOpen()}
	doc := ccParse(t, renderString(t, MirrorViewPage(v)))
	menu := ccFirst(t, doc, "id", MirrorMenuID)
	var row *html.Node
	for p := menu.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "header" {
			row = p
			break
		}
	}
	if row == nil {
		t.Fatal("the mirrored view's ⋯ menu is not in its header")
	}
	return headerCase{name: "a mirrored session's Rendered view", doc: doc, row: row, menu: menu,
		row_: []string{"nav", "title", "context", "asks", "open", "menu"}, entries: []string{HeaderEntrySearch, HeaderEntryIndex, HeaderEntryTerminal}, status: "mv-status"}
}

// TestEachFoldedHeaderDrawsTheKeptRowAndMovesTheRest: a dispatched agent's
// folded header, the chief's, and a mirrored session's Rendered view each draw
// EXACTLY the kept controls in the row — ☰, the title, the asks badge, the Open
// button and the ⋯ (and the status) — and EXACTLY their moved tools as entries
// of the ⋯ menu, each with its original id, href or htmx. Both sets are
// asserted whole, so a control that grows into the row, or one that is
// dropped from either, fails.
func TestEachFoldedHeaderDrawsTheKeptRowAndMovesTheRest(t *testing.T) {
	for _, hc := range []headerCase{foldedCase(t, false), foldedCase(t, true), mirrorCase(t)} {
		t.Run(hc.name, func(t *testing.T) {
			if got := strings.Join(rowControls(hc.row), " "); got != strings.Join(hc.row_, " ") {
				t.Errorf("the row's controls: %q, want %q", got, strings.Join(hc.row_, " "))
			}
			if st := ccFirst(t, hc.doc, "id", hc.status); !ccInside(st, hc.row) {
				t.Errorf("#%s is not in the row", hc.status)
			}
			if got := strings.Join(menuEntries(hc.menu), " "); got != strings.Join(hc.entries, " ") {
				t.Errorf("the ⋯ menu's tools: %q, want %q", got, strings.Join(hc.entries, " "))
			}
			for _, n := range ccWithAttr(hc.menu, HeaderEntryAttr, "") {
				if role, _ := ccAttr(n, "role"); role != "menuitem" {
					v, _ := ccAttr(n, HeaderEntryAttr)
					t.Errorf("entry %s is role %q, want menuitem", v, role)
				}
			}
			// No switch and no list icon left anywhere in the document.
			if n := len(ccWithAttr(hc.doc, "id", "view-rendered")); n != 0 {
				t.Errorf("%d Rendered segments: the switch is still drawn", n)
			}
		})
	}
}

// entry is the one menu entry of hc named name.
func entry(t *testing.T, hc headerCase, name string) *html.Node {
	t.Helper()
	got := ccWithAttr(hc.menu, HeaderEntryAttr, name)
	if len(got) != 1 {
		t.Fatalf("%s: %d %q entries, want 1", hc.name, len(got), name)
	}
	return got[0]
}

// wantAttrs fails for every attribute of n that is not as want says.
func wantAttrs(t *testing.T, who string, n *html.Node, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got, ok := ccAttr(n, k); !ok || got != v {
			t.Errorf("%s: %s=%q (present %v), want %q", who, k, got, ok, v)
		}
	}
}

// TestTheMovedEntriesKeepTheirWiring: each moved tool keeps exactly what made
// it work in the row — the literal ids, hrefs, form actions and sheet names —
// and closes the menu as it is picked when it opens something over the page.
func TestTheMovedEntriesKeepTheirWiring(t *testing.T) {
	worker, chief, mirror := foldedCase(t, false), foldedCase(t, true), mirrorCase(t)

	// Terminal: the switch's view-swap link, this session's terminal.
	wantAttrs(t, "worker Terminal", entry(t, worker, HeaderEntryTerminal), map[string]string{
		"id": "view-terminal", "href": "/agents/chief-cc/terminal?session=3", "data-view-swap": ViewTerminal, "hx-boost": "false"})
	wantAttrs(t, "mirror Terminal", entry(t, mirror, HeaderEntryTerminal), map[string]string{
		"id": "view-terminal", "href": "/mirror/terminal?host=host-a&session=main&window=%401", "data-view-swap": ViewTerminal, "hx-boost": "false"})

	// New chat: the same form POST.
	nc := entry(t, worker, HeaderEntryNewChat)
	if nc.Parent.Data != "form" {
		t.Fatalf("New chat is not a form's button: <%s>", nc.Parent.Data)
	}
	wantAttrs(t, "New chat's form", nc.Parent, map[string]string{"hx-post": "/agents/7/sessions", "hx-swap": "none"})
	wantAttrs(t, "New chat", nc, map[string]string{"type": "submit", "aria-label": "New chat session"})

	// Chat history: the drawer's <label for>.
	wantAttrs(t, "Chat history", entry(t, worker, HeaderEntryHistory), map[string]string{
		"for": sessionDrawerID, "tabindex": "0", "data-menu-close": "", "aria-label": "Chat history"})

	// What it worked on: the dialog's opener.
	wantAttrs(t, "What it worked on", entry(t, worker, HeaderEntryWorkedOn), map[string]string{
		"id": "focus-history-open", "data-focus-history-open": "focus-history", "aria-controls": "focus-history",
		"aria-haspopup": "dialog", "aria-expanded": "false", "data-menu-close": ""})
	if byID(worker.doc, "focus-history") == nil {
		t.Error("the dialog What it worked on opens is not on the page")
	}

	// The message index: the sheet's opener onto the page's log.
	wantAttrs(t, "mirror index", entry(t, mirror, HeaderEntryIndex), map[string]string{
		"id": "chat-index-open", chatIndexOpenAttr: "", "data-chat-index-log": "mv-log", "aria-controls": "chat-index",
		"aria-haspopup": "dialog", "aria-expanded": "false", "aria-label": chatIndexLabel, "data-menu-close": ""})
	ci := entry(t, chief, HeaderEntryIndex)
	wantAttrs(t, "chief index", ci, map[string]string{
		"id": "chat-index-open", chatIndexOpenAttr: "", "data-chat-index-log": "chat-log", "aria-controls": "chat-index",
		"aria-label": "Your messages and what it worked on", "data-menu-close": ""})
	// The chief's sessions are the bar's dropdown now, not this sheet's: the
	// entry says nothing of them (its words are the mirrored view's), and
	// neither it nor the ⋯ carries the unread mark — with chat 4 unread, the
	// count is on the dropdown's trigger, outside the header's row and menu.
	if got := focusNodeText(ci); got != "Your messages and what it worked on" {
		t.Errorf("the chief's index entry reads %q", got)
	}
	if n := len(ccWithAttr(chief.row, "data-chief-sessions-count", "")) + len(ccWithAttr(chief.menu, "data-chief-sessions-count", "")); n != 0 {
		t.Errorf("the chief's header carries %d unread counts", n)
	}
	// The ⋯ slot holds the menu's own parts and nothing laid over them.
	if slot := byID(chief.doc, AgentMenuSlot); slot == nil {
		t.Error("control: no ⋯ slot in the chief's header")
	} else {
		for k := slot.FirstChild; k != nil; k = k.NextSibling {
			if k.Type == html.ElementNode && k.Data == "span" {
				t.Errorf("the chief's ⋯ slot carries an extra <span> (%v)", k.Attr)
			}
		}
	}
	if trig := byID(chief.doc, "chief-sessions-picker-open"); trig == nil || len(ccWithAttr(trig, "data-chief-sessions-count", "")) != 1 {
		t.Error("control: the chief's unread chat is not counted on the sessions dropdown's trigger")
	}
	for _, hc := range []headerCase{chief, mirror} {
		if byID(hc.doc, "chat-index") == nil {
			t.Errorf("%s: the index sheet is not on the page", hc.name)
		}
	}
}

// TestTheHeaderMenusAreAccessibleMenus: each header's ⋯ is a button that
// says it opens a menu, says whether it is open, names the menu it controls
// (a native popover="auto": Escape and a tap outside close it, and focus
// returns to the button), and the menu is role="menu" with 44px entries.
func TestTheHeaderMenusAreAccessibleMenus(t *testing.T) {
	for _, hc := range []headerCase{foldedCase(t, false), foldedCase(t, true), mirrorCase(t)} {
		t.Run(hc.name, func(t *testing.T) {
			id, _ := ccAttr(hc.menu, "id")
			trig := ccFirst(t, hc.doc, "id", id+"-open")
			wantAttrs(t, "the ⋯", trig, map[string]string{"type": "button", "aria-haspopup": "menu", "aria-expanded": "false",
				"aria-controls": id, "popovertarget": id})
			if c, _ := ccAttr(trig, "class"); !hasClass(c, "h-11") || !hasClass(c, "w-11") {
				t.Errorf("the ⋯ is not 44px: %q", c)
			}
			wantAttrs(t, "the menu", hc.menu, map[string]string{"role": "menu", "popover": "auto", "data-floating-menu": ""})
			for _, n := range ccWithAttr(hc.menu, HeaderEntryAttr, "") {
				if c, _ := ccAttr(n, "class"); !hasClass(c, "min-h-[44px]") {
					v, _ := ccAttr(n, HeaderEntryAttr)
					t.Errorf("entry %s is not 44px tall: %q", v, c)
				}
			}
		})
	}
}

// TestSearchIsOnEveryHeaderThatHasAChat: the Search entry opens the bar
// (aria-controls), which is on the page, closed, searching the page's log —
// on a dispatched agent's page, the chief's, a mirrored view's, and a gateway
// agent's (its ⋯ in its second row) — and its script is on each.
func TestSearchIsOnEveryHeaderThatHasAChat(t *testing.T) {
	gw := chiefPageView(false)
	gw.Kind, gw.Card.Kind = agents.KindGateway, agents.KindGateway
	gdoc := ccParse(t, renderString(t, AgentDetailPage(gw, Features{})))
	cases := []headerCase{foldedCase(t, false), foldedCase(t, true), mirrorCase(t),
		{name: "a gateway agent", doc: gdoc, menu: ccFirst(t, gdoc, "id", AgentMenuID)}}
	logs := []string{"chat-log", "chat-log", "mv-log", "chat-log"}
	for i, hc := range cases {
		t.Run(hc.name, func(t *testing.T) {
			s := ccWithAttr(hc.menu, HeaderEntryAttr, HeaderEntrySearch)
			if len(s) != 1 {
				t.Fatalf("%d Search entries in the ⋯, want 1", len(s))
			}
			wantAttrs(t, "Search", s[0], map[string]string{"id": "chat-search-open", "data-chat-search-open": "",
				"aria-controls": chatSearchID, "aria-expanded": "false", "data-menu-close": "", "role": "menuitem"})
			bars := ccWithAttr(hc.doc, chatSearchAttr, "")
			if len(bars) != 1 {
				t.Fatalf("%d search bars, want 1", len(bars))
			}
			wantAttrs(t, "the bar", bars[0], map[string]string{"id": chatSearchID, "data-chat-search-log": logs[i], "hidden": "", "role": "search"})
			if byID(hc.doc, logs[i]) == nil {
				t.Errorf("the log #%s the bar searches is not on the page", logs[i])
			}
			// The script (inline under test, a static file when served): its
			// once-bound core.
			scripts := strings.Count(htmlOf(t, hc.doc), "root.musterChatSearchCore = core")
			if scripts != 1 {
				t.Errorf("%d chat-search scripts, want 1", scripts)
			}
		})
	}
}
