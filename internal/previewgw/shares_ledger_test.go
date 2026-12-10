package previewgw

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/preview/wire"
)

// shareReachable is the gateway's route LEDGER for a session share's holder:
// every route a share's page token or share cookie is served, and what the
// share's role may do there. TestTheShareRoutesAreExactlyThese pins the set
// (literal, grows or shrinks → red) and walks w. as a read share: anything off
// it is refused.
var shareReachable = map[string]string{
	"GET w." + enterPath:  "redeem the share's hand-off: the page, bound to the share",
	"GET w." + listPath:   "the share's window: open previews (and, full only, offers)",
	"POST w." + openPath:  "open an open preview (both roles); open an offer (full only)",
	"POST w." + closePath: "close a preview (full only)",
	"GET p-." + enterPath: "spend a share's entry code: sets the share cookie, never the owner's",
	"GET p-." + checkPath: "the cookie check before the app",
	// Chat inside a preview (chat.go): a share's holder may chat (both
	// roles), as share:<id>.
	"POST p-." + chatTokenPath: "a chat token for the share's viewer of this preview",
	"ANY p-./*":                "the app, proxied (any method, WebSockets), while the share is live and on its window",
}

func TestTheShareRoutesAreExactlyThese(t *testing.T) {
	want := []string{"ANY p-./*", "GET p-./__muster/check", "GET p-./__muster/enter", "GET w./__muster/enter", "GET w./__muster/list",
		"POST w./__muster/close", "POST w./__muster/open", "POST p-./__muster/chat-token"}
	var got []string
	for k := range shareReachable {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("shareReachable is %v; want %v", got, want)
	}
	// 🔴 THE LEDGER IS TIED TO THE HANDLERS: every path w.'s handler
	// switches on, and every path p-'s compares against, must be one the
	// ledger decides (or w.'s "/" notice, which takes no claim). A route
	// added to either handler and not here turns this red.
	ledgerPaths := map[string]bool{}
	for k := range shareReachable {
		host, path, _ := strings.Cut(strings.SplitN(k, " ", 2)[1], "/")
		ledgerPaths[host+"/"+path] = true
	}
	for _, p := range handlerPaths(t, "session.go", "webHandler") {
		if p != "/" && !ledgerPaths["w./"+strings.TrimPrefix(p, "/")] {
			t.Errorf("w.'s handler serves %s, which the share ledger does not decide", p)
		}
	}
	for _, p := range handlerPaths(t, "auth.go", "previewHandler") {
		if !ledgerPaths["p-./"+strings.TrimPrefix(p, "/")] {
			t.Errorf("p-'s handler serves %s, which the share ledger does not decide", p)
		}
	}
	e := newGW(t, gwOpts{})
	e.hostWithOffers(t, wire.Listener{Port: 5173, Process: "vite", Window: "@1"})
	tok := e.shareSession(t, "@1", 46, ShareRead, e.clock.Now().Add(time.Hour))
	for _, p := range []string{"/__muster/share/x", "/__muster/admin", "/__muster/list/extra", "/__muster/enter/x"} {
		if a := e.do(t, http.MethodGet, webHost(), p, bearer(tok), ""); a.status != http.StatusNotFound {
			t.Errorf("a share's page token on w.%s: HTTP %d; want 404", p, a.status)
		}
	}
	if a := e.do(t, http.MethodGet, webHost(), listPath, bearer(tok), ""); a.status != http.StatusOK {
		t.Errorf("CONTROL: the share's list: HTTP %d", a.status)
	}
}

// handlerPaths is every path fn (in file) routes on: the cases of a switch on
// r.URL.Path, and the right side of an r.URL.Path == comparison — each a
// string literal or one of the gateway's path constants. Anything else fails
// the test (a route this reading cannot see is a route the ledger misses):
// a case or comparison it cannot read, and ANY OTHER USE of r.URL.Path in fn —
// a strings.HasPrefix, a != , a TrimPrefix, a copy into a variable — since
// each is a way to route that these two shapes do not show.
func handlerPaths(t *testing.T, file, fn string) []string {
	t.Helper()
	consts := map[string]string{"enterPath": enterPath, "listPath": listPath, "openPath": openPath, "closePath": closePath, "checkPath": checkPath,
		"chatTokenPath": chatTokenPath}
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	isPath := func(e ast.Expr) bool {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Path" {
			return false
		}
		u, ok := sel.X.(*ast.SelectorExpr)
		return ok && u.Sel.Name == "URL"
	}
	value := func(e ast.Expr) string {
		switch v := e.(type) {
		case *ast.BasicLit:
			s, err := strconv.Unquote(v.Value)
			if err == nil {
				return s
			}
		case *ast.Ident:
			if s, ok := consts[v.Name]; ok {
				return s
			}
		}
		t.Fatalf("%s routes on %#v, which this ledger cannot read: name it in handlerPaths' constants", fn, e)
		return ""
	}
	var out []string
	found := false
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != fn {
			continue
		}
		found = true
		read := map[ast.Expr]bool{} // the r.URL.Path uses the two shapes account for
		ast.Inspect(fd, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SwitchStmt:
				if x.Tag != nil && isPath(x.Tag) {
					read[x.Tag] = true
					for _, c := range x.Body.List {
						for _, e := range c.(*ast.CaseClause).List {
							out = append(out, value(e))
						}
					}
				}
			case *ast.BinaryExpr:
				if x.Op == token.EQL && isPath(x.X) {
					read[x.X] = true
					out = append(out, value(x.Y))
				}
			}
			return true
		})
		ast.Inspect(fd, func(n ast.Node) bool {
			if e, ok := n.(ast.Expr); ok && isPath(e) && !read[e] {
				t.Fatalf("%s uses r.URL.Path at offset %d in a way this ledger cannot read (only a switch on it, or == a path): route with one of those, or teach handlerPaths", fn, e.Pos())
			}
			return true
		})
	}
	if !found || len(out) == 0 {
		t.Fatalf("found no routes in %s's %s: the reading sees nothing", file, fn)
	}
	return out
}
