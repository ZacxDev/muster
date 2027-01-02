package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"golang.org/x/net/html"
)

// EVERY PAGE IS WIDE BY DEFAULT; THE NARROW ONES ARE A LEDGER (operator
// decision: widen by default, keep the narrow column only for a page that is
// one small form or one message by design).

// keptNarrowPages is every function that writes a nav page in the narrow
// column (navNarrow), and why. A page joining or leaving the narrow column
// without a line here fails TestTheKeptNarrowPagesAreEnumerated.
var keptNarrowPages = map[string]string{
	"renderNotice":                 "one message (a refusal, a failure, a link that is not good) and its one way on",
	"handleAppSignInDecide":        "approving a sign-in from the muster app: one small form",
	"renderAccountHosts":           "adding a machine by the code it shows: one small form",
	"handleAgentRotateCredentials": "the outcome of rotating an agent's credentials: one message",
	"refuseSessionLink":            "a link that leads nowhere: one message",
	"handleAppPage":                "an app tab that is not there: one message",
	"renderFeatureOff":             "a feature that is turned off: one message and how to turn it on",
}

// TestTheKeptNarrowPagesAreEnumerated scans this package's source for every
// writeNavDocument call passing navNarrow, and holds the set of functions
// making one to keptNarrowPages — both ways: a page newly narrowed, or one
// that stopped being narrow, fails until the ledger says so. It also fails
// on a NavDocumentView built with Narrow set anywhere but writeNavDocument
// (a second way in that the scan would not see).
func TestTheKeptNarrowPagesAreEnumerated(t *testing.T) {
	got := map[string]bool{}
	calls, other := 0, []string{}
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					sel, ok := n.Fun.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "writeNavDocument" {
						return true
					}
					calls++
					for _, a := range n.Args {
						if id, ok := a.(*ast.Ident); ok && id.Name == "navNarrow" {
							got[fd.Name.Name] = true
						}
					}
				case *ast.KeyValueExpr:
					if k, ok := n.Key.(*ast.Ident); ok && k.Name == "Narrow" && fd.Name.Name != "writeNavDocument" {
						other = append(other, name+": "+fd.Name.Name)
					}
				}
				return true
			})
		}
	}
	if calls < 20 {
		t.Fatalf("CONTROL: the scan saw %d writeNavDocument calls — it is not reading this package", calls)
	}
	for fn := range got {
		if _, ok := keptNarrowPages[fn]; !ok {
			t.Errorf("%s keeps its page in the narrow column and keptNarrowPages has no line for it: every page is wide "+
				"by default; narrow is only for one small form or one message by design — say why, or drop navNarrow", fn)
		}
	}
	for fn := range keptNarrowPages {
		if !got[fn] {
			t.Errorf("keptNarrowPages names %s, which no longer passes navNarrow", fn)
		}
	}
	if len(other) > 0 {
		t.Errorf("ui.NavDocumentView.Narrow set outside writeNavDocument (the ledger cannot see it): %v", other)
	}
}

// --- the settings pages draw tiles -------------------------------------------

// settingsLinks is every <a> in page's <main> outside its cards
// ([data-settings-cards]): the settings links the page draws itself, each as
// its id and whether it is a tile (data-tile), in order.
func settingsLinks(t *testing.T, page string) (ids []string, bare []string) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(mainOf(t, page)))
	if err != nil {
		t.Fatal(err)
	}
	var walk func(n *html.Node, inCards bool)
	walk = func(n *html.Node, inCards bool) {
		if n.Type == html.ElementNode {
			if _, ok := layoutAttr(n, "data-settings-cards"); ok {
				inCards = true
			}
			if n.Data == "a" && !inCards {
				id, _ := layoutAttr(n, "id")
				if _, tile := layoutAttr(n, "data-tile"); tile {
					ids = append(ids, id)
				} else {
					href, _ := layoutAttr(n, "href")
					bare = append(bare, id+" "+href)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inCards)
		}
	}
	walk(doc, false)
	return ids, bare
}

// TestTheSettingsPagesDrawTilesNotBareLinks: the Account page, an admin page
// and a team's page draw their links as tiles (an <a data-tile> inside a
// [data-settings-section]) and no bare link beside them; the ids the old links
// carried are tiles now. Literal id lists: the expected sets, not the
// registry's.
//
// 🔴 RED at the base: each page drew its links as bare underlined <a>s.
func TestTheSettingsPagesDrawTilesNotBareLinks(t *testing.T) {
	acct := pageAs(t, plainAccountServer(t).handleAccountPage, "/account", authz.RoleAdmin)
	adm := plainAdminServer(t)
	for _, c := range []struct {
		name, page string
		want       []string
	}{
		// The Errors tile (the error log, docs/errors.md) is every admin's.
		{"account (password server, admin)", acct, []string{"account-tokens", "account-credentials", "account-features", "admin-errors-link"}},
		{"admin users", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderAdminUsers(w, r, http.StatusOK, "", "") }),
			[]string{"admin-users-link", "admin-invites-link", "admin-teams-link", "admin-errors-link"}},
		{"team", render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderTeamPage(w, r, 2, http.StatusOK, "") }),
			// Officers and connectors are off on this server: their tiles are
			// not drawn (TestTheTeamPageDrawsATileOnlyWhereItsPageOpens).
			[]string{"team-chief-link", "team-hosts-link", "team-plugins-link"}},
	} {
		ids, bare := settingsLinks(t, c.page)
		if len(bare) > 0 {
			t.Errorf("%s: bare links beside the tiles: %v", c.name, bare)
		}
		sort.Strings(ids)
		want := append([]string(nil), c.want...)
		sort.Strings(want)
		if strings.Join(ids, " ") != strings.Join(want, " ") {
			t.Errorf("%s: tiles %v, want %v", c.name, ids, want)
		}
		if !strings.Contains(c.page, `<section data-settings-section`) || !strings.Contains(c.page, ` data-settings-scope `) {
			t.Errorf("%s: the tiles are not in a section of a filtered page", c.name)
		}
		if !strings.Contains(c.page, `id="settings-filter"`) {
			t.Errorf("%s: no filter box", c.name)
		}
	}
	// The admin page marks the one shown as current.
	users := render(t, asAdminOf(), func(w http.ResponseWriter, r *http.Request) { adm.renderAdminUsers(w, r, http.StatusOK, "", "") })
	if !strings.Contains(users, `<a id="admin-users-link" href="/admin/users" data-tile="" aria-labelledby="admin-users-link-title" aria-describedby="admin-users-link-desc" aria-current="page"`) {
		t.Error("the Users tile is not marked current on the Users page")
	}
}
