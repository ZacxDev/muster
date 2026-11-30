package clientaddr

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// resolved is the client address Middleware hands h's request, served by wrap.
func resolved(t *testing.T, p *Policy, public bool, peer string, hdr map[string]string) string {
	t.Helper()
	var got string
	var h http.Handler = p.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = Of(r) }))
	if public {
		h = PublicListener(h)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = peer
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	h.ServeHTTP(httptest.NewRecorder(), r)
	return got
}

func mustPolicy(t *testing.T, trusted, header string) *Policy {
	t.Helper()
	p, err := New(Config{TrustedProxies: trusted, Header: header})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestOnlyOnPublicListenersBelievesTheHeaderOnlyThere: a trusted peer's header
// is the client on a PublicListener and nowhere else, for every header kind;
// an untrusted peer is its own address everywhere; an unrestricted policy
// believes it on every listener (the no-browser-listener deployment).
func TestOnlyOnPublicListenersBelievesTheHeaderOnlyThere(t *testing.T) {
	for _, h := range []string{HeaderCFConnectingIP, HeaderXForwardedFor, HeaderXRealIP} {
		base := mustPolicy(t, "192.0.2.0/24", h)
		only := base.OnlyOnPublicListeners()
		spoof := map[string]string{h: "198.51.100.7"}
		for _, c := range []struct {
			name   string
			p      *Policy
			public bool
			peer   string
			want   string
		}{
			{"restricted, machine port, trusted peer", only, false, "192.0.2.9:5000", "192.0.2.9"},
			{"restricted, public listener, trusted peer", only, true, "192.0.2.9:5000", "198.51.100.7"},
			{"restricted, public listener, untrusted peer", only, true, "203.0.113.4:5000", "203.0.113.4"},
			{"unrestricted, machine port, trusted peer", base, false, "192.0.2.9:5000", "198.51.100.7"},
			{"unrestricted, public listener, trusted peer", base, true, "192.0.2.9:5000", "198.51.100.7"},
		} {
			if got := resolved(t, c.p, c.public, c.peer, spoof); got != c.want {
				t.Errorf("%s, %s: %q, want %q", h, c.name, got, c.want)
			}
		}
		if base.publicListenersOnly || !only.publicListenersOnly {
			t.Errorf("%s: publicListenersOnly %v/%v, want false/true (the copy must not change the base)", h, base.publicListenersOnly, only.publicListenersOnly)
		}
	}
	// A nil policy stays nil (strict everywhere), and the copy leaves the base alone.
	if (*Policy)(nil).OnlyOnPublicListeners() != nil {
		t.Error("nil.OnlyOnPublicListeners() is not nil")
	}
}

// TestTheMarkSurvivesWithLog: WithLog's copy keeps the restriction (the api
// package wraps the configured policy in it), and the refusal on another
// listener is logged at most once a minute, naming the header and the peer.
func TestTheMarkSurvivesWithLog(t *testing.T) {
	var lines []string
	p := mustPolicy(t, "192.0.2.0/24", HeaderCFConnectingIP).OnlyOnPublicListeners().WithLog(func(f string, a ...any) {
		lines = append(lines, f)
	})
	for i := 0; i < 3; i++ {
		if got := resolved(t, p, false, "192.0.2.9:5000", map[string]string{HeaderCFConnectingIP: "198.51.100.7"}); got != "192.0.2.9" {
			t.Fatalf("WithLog dropped the restriction: %q", got)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "this listener is not a public listener") {
		t.Fatalf("log lines %q, want one naming the listener", lines)
	}
}

// publicLedger is EVERY non-test site, by file, that decides where the header
// may be believed or reads the configured policy: marking a listener public
// (PublicListener), restricting a policy (OnlyOnPublicListeners), and every
// read of the server config's ClientAddr field. A new public listener, a second
// place deciding the restriction, or the raw policy handed to a Handler (which
// would believe the header on every listener) turns this red by file.
var publicLedger = map[string][]string{
	// The browser listener and the public pages listener: the doors a proxy fronts.
	"internal/api/accounts.go":     {"clientaddr.PublicListener"},
	"internal/api/pages_public.go": {"clientaddr.PublicListener"},
	// config.clientAddrPolicy: the one place the restriction is applied; the
	// field's other reads are Header() for the topology checks.
	"internal/cmd/server/config.go": {".ClientAddr", ".ClientAddr", ".ClientAddr", ".ClientAddr", ".ClientAddr", ".OnlyOnPublicListeners"},
	// The public pages listener passes the configured header name on.
	"internal/cmd/server/main.go": {".ClientAddr"},
	// The api's own Extensions field: Handler's middleware (one read).
	"internal/api/middleware.go": {".ClientAddr"},
}

func TestEveryPublicListenerDecisionIsInTheLedger(t *testing.T) {
	root := moduleRoot(t)
	got := map[string][]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "testdata", "vendor", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "internal/clientaddr/") {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch {
			case s.Sel.Name == "PublicListener":
				if id, ok := s.X.(*ast.Ident); ok && id.Name == "clientaddr" {
					got[rel] = append(got[rel], "clientaddr.PublicListener")
				}
			case s.Sel.Name == "OnlyOnPublicListeners":
				got[rel] = append(got[rel], ".OnlyOnPublicListeners")
			case s.Sel.Name == "ClientAddr" && (strings.HasPrefix(rel, "internal/cmd/server/") || strings.HasPrefix(rel, "internal/api/")):
				got[rel] = append(got[rel], ".ClientAddr")
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]bool{}
	for f := range got {
		files[f] = true
	}
	for f := range publicLedger {
		files[f] = true
	}
	var names []string
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		have := append([]string(nil), got[f]...)
		want := append([]string(nil), publicLedger[f]...)
		sort.Strings(have)
		sort.Strings(want)
		if strings.Join(have, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %q, ledger says %q. Where the client-address header is believed is decided in ONE place "+
				"(config.clientAddrPolicy) and marked on the public listeners only (clientaddr.PublicListener).", f, have, want)
		}
	}
	// Control: the scanner sees the restriction where it is applied.
	if len(got["internal/cmd/server/config.go"]) == 0 {
		t.Fatal("CONTROL: the scanner found nothing in internal/cmd/server/config.go")
	}
}
