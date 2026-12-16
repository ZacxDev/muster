package api

import (
	"io"
	"io/fs"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE IN-FLOW TAB PANELS' ONE COUPLING: a tab panel (ui.TabsChosen) is drawn as
// its own scroller, for tabs in a fixed-height box; where the DOCUMENT scrolls
// the panels (the Asks page, an officer's page) web/css/input.css undoes that
// for [ui.TabsInFlowAttr] > [role=tabpanel], or a vertical touch drag that
// begins on a panel scrolls nothing (measured: e2e/tests/asks-feed.spec.ts,
// e2e/tests/officer-page-scroll.spec.ts). The rule reaches a panel only when
// the marker is on the panel's PARENT, so these tests pin that relationship,
// rendering by rendering, and the CSS rule's selector.

// tabPanelParents is every role=tabpanel element in doc, each with its parent
// element's attributes.
func tabPanelParents(t *testing.T, doc string) (ids []string, parents []map[string]string) {
	t.Helper()
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	attrs := func(n *html.Node) map[string]string {
		m := map[string]string{}
		for _, a := range n.Attr {
			m[a.Key] = a.Val
		}
		return m
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if a := attrs(n); a["role"] == "tabpanel" {
				ids = append(ids, a["id"])
				p := map[string]string{}
				if n.Parent != nil && n.Parent.Type == html.ElementNode {
					p = attrs(n.Parent)
				}
				parents = append(parents, p)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return ids, parents
}

// TestInFlowTabPanelsAreDirectChildrenOfTheMarker: on an officer's page and
// the Asks page every tab panel is a DIRECT child of an element carrying
// ui.TabsInFlowAttr (and the tab swipe's area, ui.TabSwipeAttr); in the
// session panel — tabs in a fixed-height box, whose panels must scroll inside
// it — no panel's parent carries it. The panel ids are pinned literally, so a
// rendering that draws no panels at all cannot pass. RED before the in-flow
// marker: the officer page's panels sat under a data-tab-swipe alone, which
// the CSS rule (then keyed on data-asks-swipe) never reached.
func TestInFlowTabPanelsAreDirectChildrenOfTheMarker(t *testing.T) {
	card := `<article class="card">a card</article>`
	officer := officerTabsHTML(httptest.NewRequest("GET", "/officers/triage:main", nil), map[string]string{
		officerTabOverview: card, officerTabContent: card, officerTabActivity: card, officerTabChat: card})
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	asks := s.asksHistoryTabsHTML("<ul></ul>", true, []plugins.DraftCard{{}}, "n", "log", asksTabDone)
	panel := renderUI(t, ui.MirrorViewPage(ui.MirrorViewView{Host: "ws", Session: "main", Window: "@1",
		Plugins: &ui.PluginChips{Host: "ws", Session: "main", Window: "@1", PagesOn: true, Pages: 2, Viewer: 9, AsksOn: true}}))

	for _, c := range []struct {
		name, doc, list string // list: the tablist's id
		inFlow, swipe   bool
		want            []string
	}{
		{"an officer's page", officer, officerTabsID, true, true, []string{"officer-tabs-panel-overview", "officer-tabs-panel-content", "officer-tabs-panel-activity", "officer-tabs-panel-chat"}},
		// The Asks History page: tabs in flow, and no swipe (the one feed:
		// asks_history.go; the Asks page itself has no tabs).
		{"the Asks History page", asks, "asks-tabs", true, false, []string{"asks-tabs-panel-done", "asks-tabs-panel-archived", "asks-tabs-panel-nudges", "asks-tabs-panel-log"}},
		{"the session panel", panel, "open-tabs", false, true, []string{"open-tabs-panel-previews", "open-tabs-panel-pages", "open-tabs-panel-asks"}},
	} {
		// This tab set's panels (the mirror page draws other tab sets too).
		var ids []string
		var parents []map[string]string
		allIDs, allParents := tabPanelParents(t, c.doc)
		for i, id := range allIDs {
			if strings.HasPrefix(id, c.list+"-panel-") {
				ids, parents = append(ids, id), append(parents, allParents[i])
			}
		}
		if !slices.Equal(ids, c.want) {
			t.Errorf("%s: tab panels %q, want %q", c.name, ids, c.want)
			continue
		}
		for i, p := range parents {
			_, swipe := p[ui.TabSwipeAttr]
			_, flow := p[ui.TabsInFlowAttr]
			if swipe != c.swipe {
				t.Errorf("%s: panel %s's parent is the tab swipe's area (%s) = %v, want %v: %v", c.name, ids[i], ui.TabSwipeAttr, swipe, c.swipe, p)
			}
			if flow != c.inFlow {
				t.Errorf("%s: panel %s's parent carries %s = %v, want %v (parent %v)", c.name, ids[i], ui.TabsInFlowAttr, flow, c.inFlow, p)
			}
		}
	}
}

// renderUI renders a ui node.
func renderUI(t *testing.T, n interface{ Render(io.Writer) error }) string {
	t.Helper()
	var b strings.Builder
	if err := n.Render(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestEveryTabSetIsClassifiedInFlowOrBoxed: the ledger of every file that
// draws a ui tab set (ui.Tabs / TabsSelected / TabsChosen), each IN FLOW (the
// document scrolls its panels: it must write ui.TabsInFlowAttr) or BOXED (a
// fixed-height box scrolls them: it must not). It fails when the set grows or
// shrinks, so a new tab page has to say which it is — an in-flow page drawn
// without the marker is exactly the page that would not scroll by touch.
func TestEveryTabSetIsClassifiedInFlowOrBoxed(t *testing.T) {
	ledger := map[string]bool{ // file → in flow
		"internal/api/asks_drafts.go":       true,
		"internal/api/officer_page_tabs.go": true,
		"internal/ui/plugin_chip.go":        false, // the session panel
		"internal/ui/chat_index.go":         false, // the session index sheet
		"internal/ui/nav_tabs.go":           false, // the sidebar's lists, in its fixed full-height panel
	}
	call := regexp.MustCompile(`(?:^|[^A-Za-z0-9_])Tabs(?:Selected|Chosen)?\(`)
	comment := regexp.MustCompile(`(?m)^\s*//.*$`)
	got := map[string]bool{}
	root := "../.."
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel == "internal/ui/tabs.go" { // the declarations
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		// Code only: a comment naming the marker is not the marker.
		code := comment.ReplaceAll(b, nil)
		if call.Match(code) {
			got[rel] = strings.Contains(string(code), "TabsInFlowAttr")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for f := range got {
		if _, ok := ledger[f]; !ok {
			t.Errorf("%s draws a tab set and is not in the ledger: are its panels in document flow (write ui.TabsInFlowAttr on their parent) or in a fixed-height box?", f)
		}
	}
	for f, inFlow := range ledger {
		has, ok := got[f]
		switch {
		case !ok:
			t.Errorf("%s is in the ledger but draws no tab set any more", f)
		case has != inFlow:
			t.Errorf("%s: writes ui.TabsInFlowAttr = %v, want %v", f, has, inFlow)
		}
	}
}

// TestTheInFlowPanelRuleIsInTheStylesheet: input.css has the rule, keyed on
// the marker, making the panel no scroller (overflow visible, overscroll
// auto); no rule keys the same on data-tab-swipe alone, which the session
// panel carries too; and the committed build (web/static/app.css, checked
// fresh by make css-check) carries it. RED before: the rule was
// [data-asks-swipe] > [role="tabpanel"], the Asks page's alone.
func TestTheInFlowPanelRuleIsInTheStylesheet(t *testing.T) {
	in, err := os.ReadFile("../../web/css/input.css")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\[` + ui.TabsInFlowAttr + `\] > \[role="tabpanel"\] \{([^}]*)\}`).FindSubmatch(in)
	if m == nil {
		t.Fatalf("input.css has no [%s] > [role=\"tabpanel\"] rule", ui.TabsInFlowAttr)
	}
	for _, decl := range []string{"overflow: visible;", "overscroll-behavior: auto;"} {
		if !strings.Contains(string(m[1]), decl) {
			t.Errorf("the in-flow panel rule lacks %q:\n%s", decl, m[1])
		}
	}
	if regexp.MustCompile(`\[` + ui.TabSwipeAttr + `\]\s*>\s*\[role="?tabpanel"?\]`).Match(in) {
		t.Errorf("input.css keys a panel rule on [%s], which the session panel's scrolling panels carry too", ui.TabSwipeAttr)
	}
	out, err := os.ReadFile("../../web/static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `[`+ui.TabsInFlowAttr+`]>[role=tabpanel]{overflow:visible;overscroll-behavior:auto}`) {
		t.Error("web/static/app.css does not carry the in-flow panel rule: run make css")
	}
}
