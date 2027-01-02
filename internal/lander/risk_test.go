package lander

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const root = "../../"

func source(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(root + p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestEveryGuardedPieceIsThereAndCounts: each name of the list is in its file as it
// is now, and a change inside it asks. One that is renamed has to be renamed there
// too.
func TestEveryGuardedPieceIsThereAndCounts(t *testing.T) {
	for _, g := range guarded() {
		files, err := filepath.Glob(root + g.path)
		if err != nil || len(files) == 0 {
			t.Errorf("%s matches nothing", g.path)
		}
		for _, f := range files {
			p := strings.TrimPrefix(f, root)
			if strings.HasSuffix(p, "_test.go") {
				continue
			}
			src := source(t, p)
			if say := alwaysAsks(p, []byte(src), []byte(src+"\n// a remark\n\nfunc another() {}\n")); (say != "") != (g.names == nil) {
				t.Errorf("%s: something beside what is guarded: %q", p, say)
			}
			if g.names == nil {
				if say := alwaysAsks(p, []byte(src), []byte(src+"\n// a remark\n")); say != "" {
					t.Errorf("%s: a remark asks: %q", p, say)
				}
			}
			for _, name := range g.names {
				at := inside(t, src, name)
				if at < 0 {
					t.Errorf("%s has no %s", p, name)
					continue
				}
				more := " + 1 "
				if src[at] == '}' {
					more = "\n_ = 1\n"
				}
				if say := alwaysAsks(p, []byte(src), []byte(src[:at]+more+src[at:])); say != g.say {
					t.Errorf("%s: a change in %s: %q, want %q", p, name, say, g.say)
				}
				if say := alwaysAsks(p, []byte(src), []byte(src[:at]+" /* a remark */ "+src[at:])); say != "" {
					t.Errorf("%s: a remark in %s asks: %q", p, name, say)
				}
			}
			if alwaysAsks(p, []byte(src), nil) == "" {
				t.Errorf("%s may be taken away", p)
			}
			if alwaysAsks(p, []byte(src), []byte("//go:build never\n\n"+src)) == "" {
				t.Errorf("%s may be switched off for the compiler", p)
			}
		}
	}
}

// inside is a place in the declaration of name, after its last value or statement.
func inside(t *testing.T, src, name string) int {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	recv, method, isMethod := strings.Cut(name, ".")
	at := -1
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			r := ""
			if n.Recv != nil {
				r = strings.TrimPrefix(src[fset.Position(n.Recv.List[0].Type.Pos()).Offset:fset.Position(n.Recv.List[0].Type.End()).Offset], "*")
			}
			if (isMethod && r == recv && n.Name.Name == method) || (!isMethod && r == "" && n.Name.Name == name) {
				at = fset.Position(n.Body.Rbrace).Offset
			}
			return false
		case *ast.ValueSpec:
			if n.Names[0].Name == name {
				at = fset.Position(n.End()).Offset
			}
		}
		return true
	})
	return at
}

// TestAnImportThatMeansSomethingElseAsks: the function reads the same.
func TestAnImportThatMeansSomethingElseAsks(t *testing.T) {
	const p = "internal/lander/reviews.go"
	src := source(t, p)
	const was = `"github.com/ZacxDev/muster/internal/landverdict"`
	if strings.Count(src, was) != 1 {
		t.Fatal("control: the import is not there")
	}
	if alwaysAsks(p, []byte(src), []byte(strings.Replace(src, was, `landverdict "github.com/ZacxDev/muster/internal/other"`, 1))) == "" {
		t.Error("another package under the same name asks nobody")
	}
	if say := alwaysAsks(p, []byte(src), []byte(strings.Replace(src, was, was+"\n\t\"strings\"", 1))); say != "" {
		t.Errorf("one import more: %q", say)
	}
}

// TestTakingAFileOutOfTheListAsks, and adding one does not.
func TestTakingAFileOutOfTheListAsks(t *testing.T) {
	src := source(t, gateListFile)
	const one = `"tests/leakscan*", `
	if strings.Count(src, one) != 1 {
		t.Fatal("control: the entry is not there")
	}
	if say := alwaysAsks(gateListFile, []byte(src), []byte(strings.Replace(src, one, "", 1))); say != sayRule {
		t.Errorf("one entry less: %q", say)
	}
	if say := alwaysAsks(gateListFile, []byte(src), []byte(strings.Replace(src, one, one+`"tests/new*", `, 1))); say != "" {
		t.Errorf("one entry more: %q", say)
	}
	// Every entry is still there to read, and the list comes to something else.
	const open, end = "	return []string{", `"internal/officership/sensitive_files.go",
	}
}
`
	if strings.Count(src, end) != 1 {
		t.Fatal("control: the list does not end so")
	}
	at := strings.Index(src, "func DefaultGatePaths() []string {\n"+open)
	if at < 0 {
		t.Fatal("control: the list does not begin so")
	}
	begin := func(now string) string { return src[:at] + strings.Replace(src[at:], open, now, 1) }
	for name, now := range map[string]string{
		"cut":            strings.Replace(src, end, strings.Replace(end, "	}\n}", "	}[:2]\n}", 1), 1),
		"made by a call": strings.Replace(begin("	return some([]string{"), end, strings.Replace(end, "	}\n}", "	})\n}", 1), 1),
		"placed":         strings.Replace(src, end, strings.Replace(end, "	}\n}", "	0: \"x\",\n	}\n}", 1), 1),
		"sometimes":      begin("	if off { return nil }\n" + open),
		"an array":       begin("	return [...]string{"),
		"a variable":     src[:at] + strings.Replace(src[at:], "func DefaultGatePaths() []string {\n	return []string{", "var DefaultGatePaths = func() []string {\n	return []string{", 1),
		"another name":   strings.Replace(src, "func DefaultGatePaths(", "func OldGatePaths(", 1),
	} {
		if now == src || alwaysAsks(gateListFile, []byte(src), []byte(now)) == "" {
			t.Errorf("%s: it asks nobody", name)
		}
	}
	// Nor may the configuration take another.
	const taken = "c.GatePaths = DefaultGatePaths()"
	if strings.Count(src, taken) != 1 || alwaysAsks(gateListFile, []byte(src), []byte(strings.Replace(src, taken, taken+"[:1]", 1))) == "" {
		t.Error("a default that takes less of the list asks nobody")
	}
}

const flow = `name: CI
on:
  push:
    branches: [main, 'lander-batch/**']
  pull_request:
jobs:
  test:
    runs-on: ubuntu
    strategy: {matrix: {shard: [1, 2]}}
    steps:
      - uses: actions/checkout@v4
      - run: go test ./...
  lint:
    permissions: {contents: read}
    steps:
      - run: make lint
        env: {KEY: "${{ secrets.LINT_KEY }}"}
  gate:
    needs: [test, lint]
    steps: [{run: ./gate}]
  publish:
    needs: [gate]
    if: github.ref == 'refs/heads/main'
    permissions: {contents: read, packages: write}
    steps:
      - run: ./publish
        env: {GH_TOKEN: "${{ github.token }}"}
`

// TestWhatOfAWorkflowAsks: its power does, its work does not.
func TestWhatOfAWorkflowAsks(t *testing.T) {
	type edit struct{ old, now string }
	check := func(name, want string, es ...edit) {
		t.Helper()
		src := flow
		for _, e := range es {
			if strings.Count(src, e.old) != 1 {
				t.Fatalf("%s: control: %q is there %d times", name, e.old, strings.Count(src, e.old))
			}
			src = strings.Replace(src, e.old, e.now, 1)
		}
		if got := alwaysAsks(".github/workflows/ci.yml", []byte(flow), []byte(src)); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	for name, e := range map[string]edit{
		"more shards":                      {"[1, 2]", "[1, 2, 3, 4]"},
		"a remark":                         {"name: CI", "# permissions: write-all, secrets.X\nname: CI"},
		"another command":                  {"make lint", "make lint fast"},
		"a cache":                          {"      - run: go test ./...", "      - uses: actions/cache@v4\n      - run: go test ./..."},
		"a newer action":                   {"checkout@v4", "checkout@v5"},
		"a job like the others":            {"  lint:\n", "  more:\n    steps: [{run: more}]\n  lint:\n"},
		"less power":                       {"{contents: read, packages: write}", "{contents: read}"},
		"GitHub's own token":               {"run: go test ./...", "run: go test ./...\n        env: {T: \"${{ secrets.GITHUB_TOKEN }}\"}"},
		"the order of a job's lines":       {"    needs: [gate]\n    if: github.ref == 'refs/heads/main'", "    if: github.ref == 'refs/heads/main'\n    needs: [gate]"},
		"the publisher waits for one more": {"needs: [gate]", "needs: [gate, lint]"},
	} {
		check(name, "", e)
	}
	check("two jobs folded into one", "", edit{"  lint:\n    permissions: {contents: read}\n    steps:\n", "  lint:\n    permissions: {contents: read}\n    steps:\n      - run: go test ./...\n"},
		edit{"  test:\n    runs-on: ubuntu\n    strategy: {matrix: {shard: [1, 2]}}\n    steps:\n      - uses: actions/checkout@v4\n      - run: go test ./...\n", ""}, edit{"[test, lint]", "[lint]"})
	for name, e := range map[string]edit{
		"a permission":                   {"permissions: {contents: read}", "permissions: {contents: write}"},
		"every permission":               {"permissions: {contents: read}", "permissions: write-all"},
		"permissions for all":            {"jobs:\n", "permissions: write-all\njobs:\n"},
		"permissions left open":          {"    permissions: {contents: read}\n", ""},
		"permissions of nothing":         {"permissions: {contents: read}", "permissions:"},
		"an identity":                    {"permissions: {contents: read}", "permissions: {id-token: write}"},
		"a new job that writes":          {"  lint:\n", "  more:\n    permissions: {contents: write}\n    steps: [{run: more}]\n  lint:\n"},
		"a trigger":                      {"  pull_request:\n", "  pull_request_target:\n"},
		"one trigger more":               {"  pull_request:\n", "  pull_request:\n  issue_comment:\n"},
		"a branch of a trigger":          {"[main, 'lander-batch/**']", "['**']"},
		"another secret":                 {"secrets.LINT_KEY", "secrets.RELEASE_KEY"},
		"a secret to a job without":      {"run: go test ./...", "run: go test ./... ${{ secrets.LINT_KEY }}"},
		"a secret spelled another way":   {"run: go test ./...", "run: \"go test ./... ${{ SECRETS [ 'LINT_KEY' ] }}\""},
		"a secret after a quoted end":    {"run: go test ./...", "run: \"echo ${{ format('}}{0}', secrets.LINT_KEY) }}\""},
		"a secret in an escape":          {"run: go test ./...", `run: "echo ${{ \x73ecrets.LINT_KEY }}"`},
		"all secrets":                    {"run: go test ./...", "run: echo '${{ toJSON(secrets) }}'"},
		"a secret for an action":         {"uses: actions/checkout@v4", "uses: other/thing@v1\n        with: {key: \"${{ secrets.LINT_KEY }}\"}"},
		"a secret for every job":         {"jobs:\n", "env: {K: \"${{ secrets.LINT_KEY }}\"}\njobs:\n"},
		"secrets handed on":              {"  lint:\n", "  more:\n    uses: ./.github/workflows/x.yml\n    secrets: inherit\n  lint:\n"},
		"an environment":                 {"  test:\n", "  test:\n    environment: production\n"},
		"when it publishes":              {"github.ref == 'refs/heads/main'", "always()"},
		"publishing without a condition": {"    if: github.ref == 'refs/heads/main'\n", ""},
		"publishing without the gate":    {"needs: [gate]", "needs: [lint]"},
		"publishing behind a weaker job in place of one that is gone": {"  gate:\n    needs: [test, lint]\n    steps: [{run: ./gate}]\n  publish:\n    needs: [gate]\n",
			"  weaker:\n    steps: [{run: true}]\n  publish:\n    needs: [weaker]\n"},
		"publishing without waiting": {"    needs: [gate]\n", ""},
	} {
		check(name, sayWorkflow, e)
	}
	// What only reports waits for every job there is, and may lose one with it.
	report := flow + "  report:\n    needs: [test, lint, gate]\n    permissions: {issues: write}\n    steps: [{run: ./report}]\n"
	if got := alwaysAsks(".github/workflows/ci.yml", []byte(report), []byte(strings.Replace(report, "needs: [test, lint, gate]", "needs: [test, gate]", 1))); got != "" {
		t.Errorf("a job that only writes issues waits for one less: %q", got)
	}
	for name, e := range map[string]edit{
		"no YAML":             {"jobs:\n", "jobs: [\n"},
		"a key twice":         {"jobs:\n", "on: push\njobs:\n"},
		"two documents":       {"name: CI\n", "name: CI\n---\n"},
		"a merge of mappings": {"  test:\n", "  test:\n    <<: {a: b}\n"},
		"no jobs":             {"jobs:\n", "work:\n"},
	} {
		check(name, sayUnread, e)
	}
	// An action that is given a secret is other code at another version.
	given := strings.Replace(flow, "uses: actions/checkout@v4", "uses: actions/checkout@v4\n        with: {key: \"${{ secrets.LINT_KEY }}\"}", 1)
	if got := alwaysAsks(".github/workflows/ci.yml", []byte(given), []byte(strings.Replace(given, "checkout@v4", "checkout@v5", 1))); got != sayWorkflow {
		t.Errorf("another version of an action that holds a secret: %q", got)
	}
	// So it is where the secret is the job's, or every job's, and where it is handed on.
	for name, e := range map[string]edit{
		"the job's":     {"  test:\n", "  test:\n    env: {KEY: \"${{ secrets.LINT_KEY }}\"}\n"},
		"every job's":   {"jobs:\n", "env: {KEY: \"${{ secrets.LINT_KEY }}\"}\njobs:\n"},
		"its container": {"  test:\n", "  test:\n    container: {image: x, env: {KEY: \"${{ secrets.LINT_KEY }}\"}}\n"},
		"handed on":     {"  lint:\n", "  more:\n    uses: other/flows/.github/workflows/checkout@v4\n    secrets: inherit\n  lint:\n"},
	} {
		src := strings.Replace(flow, e.old, e.now, 1)
		if name == "handed on" {
			src = strings.Replace(src, "uses: actions/checkout@v4", "uses: actions/checkout@v1", 1)
		}
		if got := alwaysAsks(".github/workflows/ci.yml", []byte(src), []byte(strings.Replace(src, "checkout@v4", "checkout@v5", 1))); src == flow || got != sayWorkflow {
			t.Errorf("another version of an action beside a secret, %s: %q", name, got)
		}
	}
	// Taking back a change that left a job with less gives it that again.
	less := strings.Replace(flow, "{contents: read, packages: write}", "{contents: read}", 1)
	if got := alwaysAsks(".github/workflows/ci.yml", []byte(less), []byte(flow)); got != sayWorkflow {
		t.Errorf("a revert: %q", got)
	}
	const p = ".github/workflows/new.yml"
	if alwaysAsks(p, nil, []byte(flow)) != sayWorkflow {
		t.Error("a new workflow asks nobody")
	}
	if got := alwaysAsks(".github/workflows/README.md", nil, []byte("x")); got != "" {
		t.Errorf("a file GitHub does not run: %q", got)
	}
}

// TestTheWorkflowsHereCanBeRead, and what of them is guarded is found.
func TestTheWorkflowsHereCanBeRead(t *testing.T) {
	files, _ := filepath.Glob(root + ".github/workflows/*.y*ml")
	if len(files) < 2 {
		t.Fatalf("control: %v", files)
	}
	for _, f := range files {
		if _, err := workflowOf([]byte(source(t, strings.TrimPrefix(f, root)))); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	w, err := workflowOf([]byte(source(t, ".github/workflows/ci.yml")))
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	for name, j := range w.jobs {
		if j.writes {
			writes = append(writes, name)
		}
	}
	slices.Sort(writes)
	if !slices.Contains(writes, "release") || len(writes) < 5 || len(w.jobs) < 12 {
		t.Errorf("of %d jobs these write: %v", len(w.jobs), writes)
	}
}

// piece is a function, constant or variable of the code a reviewer's answer and the
// rule's own result go through.
type piece struct {
	file, name string
	fn         bool
	words      map[string]bool // the names it uses
	calls      map[string]bool // the ones it calls
	texts      string          // the strings it holds
}

// pathFiles is where that code is.
var pathFiles = []string{"internal/lander/*.go", "internal/landverdict/*.go", "internal/landreview/*.go", "internal/api/lander*.go", "cmd/muster/lander.go", "internal/cmd/server/lander.go",
	"internal/officers/sensitive_match.go", "internal/officership/sensitive_files.go"}

// offPath is what the walk below meets and the answer does not depend on, each with
// why. 🔴 A LINE HERE IS A CLAIM: what it names may be changed on two reviewers' word.
var offPath = func() map[string]string {
	out := map[string]string{}
	for why, names := range map[string]string{
		"it is a command line or a route that only asks, holds or stops": `
			cmd/muster/lander.go: newLanderReviewCmd
			internal/api/lander.go: Server.handleLanderAsk
			internal/api/lander_tools.go: Server.landerToolCall
		`,
		"it is a small helper that no answer, no result of the list and no yes is kept in": `
			internal/api/lander.go: Server.answerLanderErr Server.landerErr Server.landerOn landerHolder
			internal/api/lander_page.go: landerIDs
			internal/lander/ask.go: Refusal.Error isTest pathsOf refusef
			internal/lander/engine.go: Engine.logf short unmerged.Error wrongTree.Error
			internal/lander/lander.go: Config.Owners Mode.Valid
			internal/lander/pgstore.go: NewPG PG.AddEvent at let orNull signInRefused signInWorks
			internal/lander/reviews.go: clean retryAfter
			internal/lander/rule.go: Reverts
			internal/landreview/again.go: failPause newShift shift.ended shift.rest
			internal/landreview/landreview.go: endedByASignal ending.String
			internal/landreview/pair.go: Name Reviewer.isClaude
			internal/landreview/trouble.go: claudeTrouble kindOf troubleOf withTrouble
		`,
		"alwaysAsks compares it by its entries (listOf)": `
			internal/lander/lander.go: DefaultGatePaths
		`,
		"it is about holds, refusals and rounds, which only ever stop a change": `
			internal/lander/ask.go: readComments
			internal/lander/pgstore.go: PG.Withdraw notLanding
			internal/lander/records.go: PG.Hold PG.Records Record.Frees Record.FreesRequests Record.Why comments reach record records rounds theRecord
		`,
		"it is what a reviewer is shown and kept from, and not what becomes of its answer": `
			internal/landreview/again.go: Git.fetch
			internal/landreview/landreview.go: Reviewer.Ready Reviewer.codexReads Reviewer.holdsLogin Reviewer.tail
			internal/landreview/model.go: certain oneModel plainModel
			internal/landreview/pair.go: Reviewer.account Reviewer.tokens resolved
			internal/landreview/prepare.go: Git.git
			internal/landreview/sandbox.go: newSandbox sandbox.close within
			internal/landreview/shown.go: Git.shown
			internal/landreview/wall.go: Reviewer.walled
			internal/landreview/wall_claude.go: Reviewer.walledClaude
		`,
		"it moves changes and batches along: land reads all of it again by itself before main is moved": `
			internal/api/lander.go: landerRuntime.kickNow
			internal/lander/engine.go: pass.checkMembers pass.clean pass.consider pass.drop pass.landed pass.progress pass.stuck
			internal/lander/lander.go: State.Mode
			internal/lander/pgstore.go: PG.Changes PG.EndBatch PG.SaveBatch PG.SaveChange PG.SetMode
		`,
		"it has the owner's page looked at beside the door, after it has answered, and is handed nothing of the request or the answer": `
			internal/api/lander_live.go: Server.landerWrote
		`,
		"it shows, tells or counts what was decided, and decides nothing": `
			internal/api/lander.go: Server.landerLatest Server.landerView landerChangeOf
			internal/api/lander_page.go: Server.renderLanderPage landerButton landerDecisions landerDetails landerPageHTML
			internal/lander/pgstore.go: PG.Ended PG.Latest PG.PublishNow PG.Report PG.Untold
		`,
	} {
		for _, l := range strings.Split(names, "\n") {
			f, ns, _ := strings.Cut(strings.TrimSpace(l), ": ")
			for _, n := range strings.Fields(ns) {
				out[f+" "+n] = why
			}
		}
	}
	return out
}()

func pieces(t *testing.T) (out []piece) {
	t.Helper()
	for _, pat := range pathFiles {
		files, err := filepath.Glob(root + pat)
		if err != nil || len(files) == 0 {
			t.Fatalf("%s matches nothing", pat)
		}
		for _, f := range files {
			p := strings.TrimPrefix(f, root)
			if strings.HasSuffix(p, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), "", source(t, p), 0)
			if err != nil {
				t.Fatal(err)
			}
			add := func(name string, n ast.Node) {
				x := piece{file: p, name: name, words: map[string]bool{}, calls: map[string]bool{}}
				_, x.fn = n.(*ast.FuncDecl)
				ast.Inspect(n, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.Ident:
						x.words[n.Name] = true
					case *ast.CallExpr:
						switch f := n.Fun.(type) {
						case *ast.Ident:
							x.calls[f.Name] = true
						case *ast.SelectorExpr:
							x.calls[f.Sel.Name] = true
						}
					case *ast.BasicLit:
						if n.Kind == token.STRING {
							x.texts += n.Value + "\n"
						}
					}
					return true
				})
				out = append(out, x)
			}
			for _, d := range parsed.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					name := d.Name.Name
					if d.Recv != nil {
						typ := d.Recv.List[0].Type
						if s, ok := typ.(*ast.StarExpr); ok {
							typ = s.X
						}
						name = typ.(*ast.Ident).Name + "." + name
					}
					add(name, d)
				case *ast.GenDecl:
					for _, s := range d.Specs {
						if v, ok := s.(*ast.ValueSpec); ok {
							add(v.Names[0].Name, v)
						}
					}
				}
			}
		}
	}
	return out
}

func isGuarded(x piece) bool {
	return slices.ContainsFunc(guarded(), func(g guard) bool {
		ok, _ := filepath.Match(g.path, x.file)
		return ok && (g.names == nil || slices.Contains(g.names, x.name))
	})
}

var (
	fieldNames  = []string{"GateRule", "GateAllowed", "GateShown", "GateOpen", "GateFiles", "GatePaths", "DefaultGatePaths", "Risk", "risk", "RiskSchema", "RoutineGate"}
	columnNames = regexp.MustCompile(`\b(gate_(rule|allowed|files|said|shown|open|yes)|risk|risk_why|allow_gate)\b`)
)

// unguarded is what of the path is neither guarded nor in offPath, each with how it
// was found. What names a field or a column of it carries an answer, and so does
// whoever calls that. What either of them, or anything guarded, calls is on the path
// too. It goes no further from what is in offPath.
func unguarded(all []piece, guard func(piece) bool, seen map[string]bool) map[string]string {
	out := map[string]string{}
	type step struct {
		piece
		carries bool
	}
	on := map[string]bool{}
	var todo []step
	put := func(x piece, carries bool, why string) {
		key := x.file + " " + x.name
		if on[key+" carries"] || (on[key] && !carries) {
			return
		}
		on[key] = true
		on[key+" carries"] = carries
		if offPath[key] != "" {
			seen[key] = true
			return
		}
		if !guard(x) {
			out[key] = why
		}
		todo = append(todo, step{x, carries})
	}
	for _, x := range all {
		for _, f := range fieldNames {
			if x.words[f] {
				put(x, true, "it uses "+f)
			}
		}
		if c := columnNames.FindString(x.texts); c != "" && !strings.HasPrefix(x.file, "internal/landreview/") {
			put(x, true, "it names "+c)
		}
		if guard(x) {
			put(x, false, "it is guarded")
		}
	}
	uses := func(x, y piece) bool {
		short := y.name[strings.Index(y.name, ".")+1:]
		if short == "_" || (!ast.IsExported(short) && filepath.Dir(x.file) != filepath.Dir(y.file)) {
			return false
		}
		if y.fn {
			return x.calls[short]
		}
		return x.words[short]
	}
	for len(todo) > 0 {
		x := todo[0]
		todo = todo[1:]
		for _, y := range all {
			if y.fn && uses(x.piece, y) {
				put(y, false, x.name+" calls it")
			}
			if x.carries && uses(y, x.piece) {
				put(y, true, "it uses "+x.name)
			}
		}
	}
	return out
}

// TestThePathOfAnAnswerIsGuarded finds the path by itself: from the fields and the
// columns an answer, the list's result and the owner's yes are kept in, and from
// everything guarded, it follows what each uses. Whatever is met is guarded, or is in
// offPath with a reason.
func TestThePathOfAnAnswerIsGuarded(t *testing.T) {
	all := pieces(t)
	seen := map[string]bool{}
	for key, why := range unguarded(all, isGuarded, seen) {
		t.Errorf("%s is on the path of an answer (%s), and neither guarded nor in offPath", key, why)
	}
	for key := range offPath {
		if !seen[key] {
			t.Errorf("offPath names %s, which the walk does not meet", key)
		}
	}
	// It finds each by itself: with any one taken off the list, it is missed.
	for _, g := range guarded() {
		for _, name := range g.names {
			if besides[name] {
				continue
			}
			without := func(x piece) bool { return isGuarded(x) && !(x.file == g.path && x.name == name) }
			if unguarded(all, without, map[string]bool{})[g.path+" "+name] == "" {
				t.Errorf("taken off the list, %s %s is not missed", g.path, name)
			}
		}
	}
}

// besides is what is guarded and the walk does not meet: what decides something else
// that must hold (the tests, who reviews, what they are asked, who may press), and
// what nothing here calls by its name. 🔴 THE WALK CANNOT SEE a function that is only
// handed over, as an http handler or an io.Writer is: a new one on the path has to be
// put on the list by hand.
var besides = map[string]bool{"pass.gate": true, "missingJobs": true, "PG.EnsureReviews": true, "ReviewApprove": true, "ReviewBlock": true, "Prompt": true,
	"Config.Counted": true, "Together": true, "landerQueue.Reviewers": true, "Server.registerLanderRoutes": true, "landerAllowGate": true, "codexTurn.Write": true, "enableLander": true}

// TestNothingGuardedIsAVariable: another file of the package could give one another
// value, in an init say, and nothing that is guarded would have changed.
func TestNothingGuardedIsAVariable(t *testing.T) {
	// What is left of them, and why no value of theirs lets anything by.
	harmless := map[string]string{
		"landerAllowGate": "the check is requireFreshSignIn's, whatever is in it: this is the route's name and its words",
		"ErrUnreadable":   "an error's text",
	}
	for _, pat := range pathFiles {
		files, _ := filepath.Glob(root + pat)
		for _, f := range files {
			p := strings.TrimPrefix(f, root)
			if strings.HasSuffix(p, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), "", source(t, p), 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range parsed.Decls {
				g, ok := d.(*ast.GenDecl)
				if !ok || g.Tok != token.VAR {
					continue
				}
				for _, s := range g.Specs {
					for _, n := range s.(*ast.ValueSpec).Names {
						if isGuarded(piece{file: p, name: n.Name}) && harmless[n.Name] == "" {
							t.Errorf("%s: %s is guarded, and any code of its package can change it", p, n.Name)
						}
					}
				}
			}
		}
	}
}
