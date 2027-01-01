package lander

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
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
	for _, g := range guarded {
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
		"publishing without waiting":     {"    needs: [gate]\n", ""},
	} {
		check(name, sayWorkflow, e)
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
