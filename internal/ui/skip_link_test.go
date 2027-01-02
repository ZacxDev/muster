package ui

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
	g "maragu.dev/gomponents"
)

// firstFocusable is the first element in n's document order that a Tab
// reaches: a link with an href, a button, a form field, a summary, or anything
// with a tabindex that is not negative.
func firstFocusable(n *html.Node) *html.Node {
	if n.Type == html.ElementNode {
		_, href := ccAttr(n, "href")
		tab, hasTab := ccAttr(n, "tabindex")
		switch {
		case n.Data == "a" && href, n.Data == "button", n.Data == "input", n.Data == "select", n.Data == "textarea",
			n.Data == "summary", hasTab && !strings.HasPrefix(tab, "-"):
			if v, _ := ccAttr(n, "type"); n.Data != "input" || v != "hidden" {
				return n
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := firstFocusable(c); f != nil {
			return f
		}
	}
	return nil
}

// skipLinkDocuments is EVERY kind of document that draws the sidebar, one
// rendering each, keyed by the file that draws it. sidebarDrawers (below)
// holds the file set to the source, so a new document with a sidebar fails
// TestTheSkipLinkDocumentsAreEveryDocumentWithTheSidebar until it is added
// here.
func skipLinkDocuments() map[string]g.Node {
	nav := NavChrome{Feat: navFeatures}
	return map[string]g.Node{
		"components.go (shell /tasks)":  Page("tasks", navFeatures),
		"components.go (shell /agents)": Page("agents", navFeatures),
		"nav_layout.go (column page)":   NavDocument(NavDocumentView{Title: "Account", Entry: NavAccount, Feat: navFeatures, Main: "<h1>Account</h1>"}),
		"nav_layout.go (app screen)":    NavDocument(NavDocumentView{Title: "Ask", Entry: NavAttention, Feat: navFeatures, App: &NavApp{Back: "/asks", BackLabel: "Back to Asks", Heading: "Ask"}, Main: "<p>An ask.</p>"}),
		"agents_detail.go":              AgentDetailPage(sampleAgentDetailView(), navFeatures),
		"mirror_view.go":                MirrorViewPage(MirrorViewView{Host: "laptop", Session: "work", Interactive: true, Nav: nav}),
		"terminal.go":                   AgentTerminalPage(AgentTerminalView{Name: "keen-wren", RenderedHref: "/agents/keen-wren", Nav: nav}),
		"task_detail.go":                TaskDetailPage(sampleTaskDetailView(), navFeatures),
		"task_not_found.go":             TaskNotFoundPage("613", navFeatures),
		"app_page.go":                   AppPage(sampleAppPageView(NavChrome{Feat: navFeatures})),
	}
}

// sidebarCall is a call that draws the sidebar in a document.
var sidebarCall = regexp.MustCompile(`\b(sidebar|sidebarIn|sidebarRoot|overlayNav)\(`)

// TestTheSkipLinkDocumentsAreEveryDocumentWithTheSidebar: the files that
// draw the sidebar (a sidebar/sidebarIn/overlayNav call outside its own
// definition) are exactly the files skipLinkDocuments renders — failing when
// the set GROWS (a new document unchecked) or SHRINKS (a stale entry).
func TestTheSkipLinkDocumentsAreEveryDocumentWithTheSidebar(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var drawers []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "//") || strings.HasPrefix(l, "func ") || strings.HasPrefix(l, "return sidebarIn(") || strings.HasPrefix(l, "return sidebarRoot(") {
				continue
			}
			if sidebarCall.MatchString(l) && !strings.Contains(l, "`") {
				drawers = append(drawers, f)
				break
			}
		}
	}
	// nav_frame.go is the sidebar with NO content beside it (NavFramePage): a
	// skip link there would lead nowhere, so it draws none.
	if i := slices.Index(drawers, "nav_frame.go"); i < 0 {
		t.Error("nav_frame.go no longer draws the sidebar: drop its exception here")
	} else {
		drawers = slices.Delete(drawers, i, i+1)
	}
	if doc := renderString(t, NavFramePage(navFeatures, NavPages)); strings.Contains(doc, SkipLinkID) || strings.Contains(doc, MainContentID) {
		t.Error("the sidebar's own document has a skip link or its target, and no content")
	}
	slices.Sort(drawers)
	var listed []string
	for k := range skipLinkDocuments() {
		f, _, _ := strings.Cut(k, " ")
		if !slices.Contains(listed, f) {
			listed = append(listed, f)
		}
	}
	slices.Sort(listed)
	if len(drawers) < 5 {
		t.Fatalf("CONTROL: the scan found %d files drawing the sidebar: %v", len(drawers), drawers)
	}
	if !slices.Equal(drawers, listed) {
		t.Errorf("files drawing the sidebar %v, skipLinkDocuments covers %v", drawers, listed)
	}
}

// TestEveryDocumentWithTheSidebarSkipsToItsContent: in every kind of
// document that draws the sidebar (skipLinkDocuments, held to the source by
// the test above) the FIRST thing a Tab reaches is the "Skip to content" link
// (before the menu), hidden until focused. Its href is a real fragment,
// #main-content, and the document has exactly one such element: focusable
// without joining the Tab order (tabindex="-1"), the same empty element in
// every document, immediately before the document's one <main>.
func TestEveryDocumentWithTheSidebarSkipsToItsContent(t *testing.T) {
	for name, doc := range skipLinkDocuments() {
		var b strings.Builder
		if err := g.Node(doc).Render(&b); err != nil {
			t.Fatal(err)
		}
		root := ccParse(t, b.String())
		first := firstFocusable(root)
		if first == nil {
			t.Fatalf("%s: nothing focusable", name)
		}
		if id, _ := ccAttr(first, "id"); id != "skip-to-content" {
			t.Errorf("%s: the first Tab reaches <%s id=%q>, want the skip link", name, first.Data, id)
			continue
		}
		if href, _ := ccAttr(first, "href"); href != "#main-content" || ccText(first) != "Skip to content" {
			t.Errorf("%s: the skip link is %q → %q", name, ccText(first), href)
		}
		if _, js := ccAttr(first, "onclick"); js {
			t.Errorf("%s: the skip link runs a script; its fragment is the whole mechanism", name)
		}
		class, _ := ccAttr(first, "class")
		if !strings.Contains(" "+class+" ", " sr-only ") || !strings.Contains(class, "focus:not-sr-only") {
			t.Errorf("%s: the skip link is not hidden until focused: %q", name, class)
		}
		targets := ccWithAttr(root, "id", "main-content")
		if len(targets) != 1 {
			t.Errorf("%s: %d #main-content, want 1", name, len(targets))
			continue
		}
		tgt := targets[0]
		if tab, _ := ccAttr(tgt, "tabindex"); tab != "-1" {
			t.Errorf("%s: #main-content has tabindex %q, want -1", name, tab)
		}
		next := tgt.NextSibling
		for next != nil && next.Type != html.ElementNode {
			next = next.NextSibling
		}
		// Never the <main> itself: htmx settles a same-id element's attributes
		// across a boosted navigation (skip_link.go), so the target must be an
		// element whose attributes are the same in every document.
		if tgt.Data == "main" || next == nil || next.Data != "main" {
			t.Errorf("%s: #main-content is a <%s>, want the empty element just before <main>", name, tgt.Data)
		}
		if got := b.String()[strings.Index(b.String(), `id="main-content"`)-6:]; !strings.HasPrefix(got, `<span id="main-content" tabindex="-1" data-main-start="" class="sr-only"></span>`) {
			t.Errorf("%s: the target's markup differs from every other document's: %.90s", name, got)
		}
		if n := len(ccElems(root, "main")); n != 1 {
			t.Errorf("%s: %d <main> elements, want 1", name, n)
		}
	}
}

// ccElems is every element named tag under n.
func ccElems(n *html.Node, tag string) []*html.Node {
	var out []*html.Node
	if n.Type == html.ElementNode && n.Data == tag {
		out = append(out, n)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, ccElems(c, tag)...)
	}
	return out
}
