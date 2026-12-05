package ui

import (
	"strings"
	"testing"

	g "maragu.dev/gomponents"
	"golang.org/x/net/html"
)

// firstFocusable is the first element in n's document order that a Tab
// reaches: a link with an href, a button, a form field, or anything with a
// tabindex that is not negative.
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

// TestEveryDocumentWithTheSidebarSkipsToItsContent: in every kind of
// document that draws the sidebar — the shell, a server-authored page, an app
// screen, an agent's page, the Rendered view and the terminal — the FIRST
// thing a Tab reaches is the "Skip to content" link (before the menu), and the
// document has exactly one <main> for it to move focus to. The link is hidden
// until focused (sr-only, shown by focus:not-sr-only).
func TestEveryDocumentWithTheSidebarSkipsToItsContent(t *testing.T) {
	docs := navDocuments()
	docs["NavDocument (app screen)"] = NavDocument(NavDocumentView{Title: "Ask", Entry: NavAttention, Feat: navFeatures,
		App: &NavApp{Back: "/attention", BackLabel: "Back to Asks", Heading: "Ask"}, Main: "<p>An ask.</p>"})
	if len(docs) < 7 {
		t.Fatalf("CONTROL: %d documents, want every kind (7)", len(docs))
	}
	for name, doc := range docs {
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
		class, _ := ccAttr(first, "class")
		if !strings.Contains(" "+class+" ", " sr-only ") || !strings.Contains(class, "focus:not-sr-only") {
			t.Errorf("%s: the skip link is not hidden until focused: %q", name, class)
		}
		if onclick, _ := ccAttr(first, "onclick"); !strings.Contains(onclick, "querySelector('main')") || !strings.Contains(onclick, ".focus()") {
			t.Errorf("%s: the skip link does not move focus to <main>: %q", name, onclick)
		}
		if n := strings.Count(b.String(), "<main"); n != 1 {
			t.Errorf("%s: %d <main> elements, want 1 for the link to land on", name, n)
		}
	}
}
