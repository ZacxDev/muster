package modulegate

import (
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// THE LAYERING RULES.
//
// linkage_test.go asks "does this package reach a binary at all"; leafdeps_test.go
// asks "does this one leaf pull a heavy client". Neither asks which way the
// module's own packages point at each other, and that is the question a new
// import answers silently: `go build` accepts any acyclic edge, so a store
// package that starts importing the views, or a second package that starts
// importing the HTTP layer, compiles, passes every test, and is found only when
// someone tries to move one of them.
//
// Each rule below is a LEDGER, the same shape as notLinkedLedger: the observed
// set must EQUAL the recorded one, so it fails when the set grows (a new edge
// nobody decided on) AND when it shrinks (an entry whose reason is now false,
// which a reader would otherwise trust). Shrinking is the goal for the entries
// recorded as exceptions; when one goes, delete its line here in the same
// change.
//
// 🔴 THE RULES READ NON-TEST IMPORTS ONLY (`go list`'s .Imports, not
// .TestImports). A _test.go file importing internal/api is how the route tests
// work and is not a layering decision; a production edge is.
// ---------------------------------------------------------------------------

// The HTTP layer, the views, the authorization leaf.
const (
	pkgAPI   = "internal/api"
	pkgUI    = "internal/ui"
	pkgAuthz = "internal/authz"
)

// apiImporters is rule L1: every package whose production code imports
// internal/api. The HTTP layer is wired by exactly the server's assembly and
// the router; anything else importing it is a second assembly, or a store
// reaching UP into handlers for a helper that belongs below them.
var apiImporters = map[string]string{
	"internal/cmd/server": "builds the Server and its Extensions and listens: the one assembly.",
	"internal/router":     "mounts the API's handler beside the permission router's own routes.",
}

// uiImporters is rule L2: every package whose production code imports
// internal/ui (93k lines of views).
var uiImporters = map[string]string{
	"internal/api":        "renders every page; the views are its presentation layer.",
	"internal/cmd/server": "hands the server the views' static assets and theme at assembly.",
	// ⚠ AN EXCEPTION, RECORDED SO IT CAN ONLY GO AWAY. The officer runtime is
	// not a presentation layer; it imports all of internal/ui for the one pure
	// function that names an officer in an escalation ask
	// (internal/officers/escalation_ask.go). Moving that function into a leaf
	// package removes this line, and this test then fails until it is deleted.
	"internal/officers": "EXCEPTION: one pure naming function used by escalation_ask.go.",
}

// hostStorePackages is rule L5: every package of this module that the
// operator-side binary, cmd/muster-mirror, links AND that itself imports the
// Postgres driver. The host never opens a database; it links these for pure
// protocol constants, limits and parsers that happen to live beside a store.
// Each one carries pgx onto every operator machine. The set may only shrink, as
// those pure parts move into packages of their own.
var hostStorePackages = map[string]string{
	"internal/branding":  "theme constants beside the branding store.",
	"internal/db":        "migrations package, reached through a store's import.",
	"internal/mirror":    "the tunnel's wire types beside the hub's stores.",
	"internal/pages":     "page limits and Parse beside the pages store.",
	"internal/telemetry": "the client beside the telemetry store.",
	"internal/uploads":   "FindRefs beside the uploads store.",
	"internal/usageping": "the heartbeat client beside its store.",
	"internal/users":     "account constants beside the users store.",
}

// moduleGraph is one `go list` of the whole module: each package (relative to
// the module path) mapped to its production imports, module-relative where
// they are this module's and full paths otherwise.
type moduleGraph map[string][]string

func listModuleGraph(t *testing.T) moduleGraph {
	t.Helper()
	root := moduleRoot(t)
	// Same cache caveat as depsOf: what the subprocess reads is invisible to
	// the test cache, so the per-run value goes into the key.
	_ = os.Getenv("MUSTER_TEST_NOCACHE")
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}}{{range .Imports}} {{.}}{{end}}", "./...")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("go list ./... in %s: %v\n%s", root, err, stderr)
	}
	g := moduleGraph{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		pkg := relToModule(f[0])
		g[pkg] = nil
		for _, imp := range f[1:] {
			g[pkg] = append(g[pkg], relToModule(imp))
		}
	}
	// 🔴 THE INSTRUMENT IS CHECKED BEFORE ANY RULE READS IT. An empty or
	// mis-parsed listing makes every "nobody imports X" rule pass. So: the
	// listing must cover the module (it is ~170 packages; 100 is a floor no
	// real tree is near), and must contain an edge known to exist — the
	// server's assembly importing the HTTP layer. If either fails, no rule's
	// verdict means anything.
	if len(g) < 100 {
		t.Fatalf("instrument check FAILED: go list saw %d packages; the module has well over 100", len(g))
	}
	if !g.imports("internal/cmd/server", pkgAPI) {
		t.Fatalf("instrument check FAILED: the listing does not show internal/cmd/server importing %s, "+
			"which it does; the parser is reading something else", pkgAPI)
	}
	return g
}

// relToModule turns this module's import paths into module-relative ones and
// leaves every other path alone.
func relToModule(p string) string {
	if p == modulePath {
		return "."
	}
	return strings.TrimPrefix(p, modulePath+"/")
}

func (g moduleGraph) imports(pkg, dep string) bool {
	for _, d := range g[pkg] {
		if d == dep {
			return true
		}
	}
	return false
}

// importersOf is every package whose production code imports dep directly.
func (g moduleGraph) importersOf(dep string) map[string]bool {
	out := map[string]bool{}
	for pkg, deps := range g {
		for _, d := range deps {
			if d == dep {
				out[pkg] = true
			}
		}
	}
	return out
}

// diffLedger fails t with the rule's name for every package in got that the
// ledger does not record and every ledger entry got does not contain.
func diffLedger(t *testing.T, rule string, got map[string]bool, ledger map[string]string, grew, shrank string) {
	t.Helper()
	var extra, gone []string
	for p := range got {
		if _, ok := ledger[p]; !ok {
			extra = append(extra, p)
		}
	}
	for p := range ledger {
		if !got[p] {
			gone = append(gone, p)
		}
	}
	sort.Strings(extra)
	sort.Strings(gone)
	if len(extra) > 0 {
		t.Errorf("%s: %v %s", rule, extra, grew)
	}
	if len(gone) > 0 {
		t.Errorf("%s: %v %s", rule, gone, shrank)
	}
}

// TestOnlyTheAssemblyAndTheRouterImportTheHTTPLayer is rule L1.
func TestOnlyTheAssemblyAndTheRouterImportTheHTTPLayer(t *testing.T) {
	g := listModuleGraph(t)
	diffLedger(t, "L1 (importers of internal/api)", g.importersOf(pkgAPI), apiImporters,
		"now import internal/api. The HTTP layer is wired in one place; a helper a store or a "+
			"runtime needs belongs below the handlers, in a package both can import.",
		"no longer import internal/api. Delete the entry from apiImporters in layering_test.go.")
}

// TestTheViewsAreImportedOnlyByTheLayersThatRender is rule L2.
func TestTheViewsAreImportedOnlyByTheLayersThatRender(t *testing.T) {
	g := listModuleGraph(t)
	diffLedger(t, "L2 (importers of internal/ui)", g.importersOf(pkgUI), uiImporters,
		"now import internal/ui. Only the HTTP layer and the assembly render; a pure helper a "+
			"runtime needs belongs in a leaf package of its own, not behind 93k lines of views.",
		"no longer import internal/ui. Delete the entry from uiImporters in layering_test.go "+
			"(for internal/officers: the exception is closed, which is the point).")
}

// TestAuthorizationImportsNothingOfThisModule is rule L3: internal/authz is
// the leaf ~50 packages ask "who is this and what may they do". An import from
// it into any package of this module is a dependency every one of those
// packages then inherits, and the first step towards a cycle the compiler will
// refuse only once it closes.
func TestAuthorizationImportsNothingOfThisModule(t *testing.T) {
	g := listModuleGraph(t)
	deps, ok := g[pkgAuthz]
	if !ok {
		t.Fatalf("L3: %s is not in the listing; the rule would pass vacuously", pkgAuthz)
	}
	// A dependency is this module's exactly when the listing has it as a
	// package: `go list ./...` lists every package of the module and nothing
	// else. (Not "has no dot in it": the standard library's paths have none.)
	var own []string
	for _, d := range deps {
		if _, ok := g[d]; ok {
			own = append(own, d)
		}
	}
	sort.Strings(own)
	if len(own) > 0 {
		t.Errorf("L3 (internal/authz is a leaf): it now imports %v of this module. Every package "+
			"that asks for a principal inherits that dependency; move what authz needs into authz "+
			"or pass it in.", own)
	}
}

// TestTheHostBinaryLinksOnlyTheRecordedStorePackages is rule L5: the set of
// this module's pgx-importing packages that cmd/muster-mirror links,
// transitively. It is the one rule here that needs the TRANSITIVE graph — an
// import-direction linter sees only direct edges, and every one of these
// arrives through a chain.
func TestTheHostBinaryLinksOnlyTheRecordedStorePackages(t *testing.T) {
	g := listModuleGraph(t)
	pgxImporters := map[string]bool{}
	for pkg, deps := range g {
		for _, d := range deps {
			if strings.HasPrefix(d, "github.com/jackc/pgx/v5") {
				pgxImporters[pkg] = true
				break
			}
		}
	}
	// The matcher must see the driver where it is known to be.
	if !pgxImporters["internal/db"] {
		t.Fatalf("instrument check FAILED: internal/db imports pgx and the matcher does not see it")
	}
	got := map[string]bool{}
	for p := range depsOf(t, moduleRoot(t), "./cmd/muster-mirror") {
		if rel := relToModule(p); pgxImporters[rel] {
			got[rel] = true
		}
	}
	diffLedger(t, "L5 (store packages linked by cmd/muster-mirror)", got, hostStorePackages,
		"are now linked into the operator-side binary and import the Postgres driver. The host "+
			"never opens a database: move the pure part it needs into a package without the store.",
		"are no longer linked into cmd/muster-mirror. Delete the entry from hostStorePackages in "+
			"layering_test.go; the host binary got smaller, which is the point.")
}
