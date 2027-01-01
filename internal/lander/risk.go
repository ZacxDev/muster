package lander

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officership"
)

// WHEN A CHANGE TO THE CHECKS NEEDS ITS OWNER'S YES. The whole rule is in this
// file.
//
//  1. A change that touches no file of Config.GatePaths never asks for it.
//  2. One that does asks when a short list says so (alwaysAsks), whatever the
//     reviewers say: what a workflow may do and what starts it, the code that
//     takes the reviewers' answers and the owner's yes, and this rule.
//  3. Else it asks unless EACH of the two reviewers that are configured now, of
//     this commit, called it routine. 🔴 No answer, one nobody can read and one of
//     anybody else are not "routine".
//  4. Asked once, it stays asked for that work: another push, or the same work
//     under another number, does not get reviewers who may say something else
//     (askedBefore), until its owner said yes to a version of it.
//
// It is read when a change is about to take its place in a batch (consider) and
// again right before main is moved (land). Both approvals and the tests are
// needed whatever it says.

// What the owner reads when the list asks.
const (
	sayWorkflow = "It changes what an automatic job on GitHub may do, which secrets it gets, or what starts it."
	sayDoor     = "It changes the code that takes the reviewers' answers or your own yes, or the last look before a change lands."
	sayRule     = "It changes the rule that decides which changes you are asked about."
	sayUnread   = "It changes the checks in a way the Lander cannot read for itself."
	sayTooMany  = "It changes the checks, and is too large for the Lander to look at every part of it."
	sayOld      = "It changes the checks, and was asked for before the Lander could tell a routine change from a sensitive one."
	sayBefore   = "It changes the checks. A reviewer called an earlier version of it sensitive, and you have not answered that."
	saySilent   = "It changes the checks, and a reviewer did not say whether that is routine. The program that does the reviews may be older than this server."
)

// asksOwner is why change c needs its owner's yes to what it does to the checks,
// "" when it does not.
func asksOwner(reviewers []string, c Change, rs []Review) string {
	if len(c.GateFiles) == 0 || c.GateAllowed {
		return ""
	}
	if c.GateRule == nil {
		return sayOld
	}
	if *c.GateRule != "" {
		return *c.GateRule
	}
	routine, silent := 0, false
	for _, v := range reviewers {
		i := slices.IndexFunc(rs, func(r Review) bool {
			return r.ChangeID == c.ID && r.HeadSHA == c.HeadSHA && r.Vendor == v && r.Decided()
		})
		switch {
		case i < 0 || rs[i].Verdict.Risk == nil:
			silent = true
		case rs[i].Verdict.Risk.Answer == landverdict.Routine:
			routine++
		case rs[i].Verdict.Risk.Answer == landverdict.Sensitive:
			return "A reviewer called it sensitive: “" + rs[i].Verdict.Risk.Why + "”"
		default:
			silent = true
		}
	}
	if silent || routine < landverdict.Needed {
		return saySilent
	}
	return ""
}

// askedBefore is rule 4 about the lander_changes row $1: a reviewer's "sensitive"
// brought an earlier request with the same work to its owner, who said nothing. A
// version that was sent back for a defect is not one: fixed, it is another thing.
const askedBefore = `SELECT EXISTS (SELECT 1 FROM lander_changes c JOIN lander_changes o ON o.owner_id = c.owner_id AND o.id < c.id AND (o.pr = c.pr OR o.tokens && c.tokens)
	WHERE c.id = $1 AND o.kind = 'gate' AND o.state IN ('moved', 'gone') AND NOT o.gate_allowed
		AND NOT EXISTS (SELECT 1 FROM lander_changes y WHERE y.owner_id = o.owner_id AND y.pr = o.pr AND y.id > o.id AND y.gate_allowed)
		AND EXISTS (SELECT 1 FROM lander_reviews r WHERE r.owner_id = o.owner_id AND r.change_id = o.id AND r.risk = 'sensitive'))`

// RoutineGate reports whether c changed the checks and went on without its
// owner's yes, which takes both reviewers' "routine".
func (c Change) RoutineGate() bool {
	return len(c.GateFiles) > 0 && !c.GateAllowed && (c.State == Landed || c.State == WouldLand)
}

// guarded is the code of rule 2. names are the functions, constants and
// variables that count, a method as Type.Name; nil is the whole file.
// 🔴 EACH IS COMPARED WHOLE, before and after: one that is renamed, moved or
// removed is changed.
var guarded = []struct {
	path  string
	names []string
	say   string
}{
	{"internal/lander/risk.go", nil, sayRule},
	{"internal/landverdict/*.go", nil, sayDoor},
	{"internal/lander/reviews.go", []string{"judge", "Review.Decided", "ReviewApprove", "ReviewBlock", "ParseVerdict"}, sayDoor},
	{"internal/lander/lander.go", []string{"Config.Pair"}, sayDoor},
	{"internal/lander/gate.go", []string{"pass.gate", "missingJobs"}, sayDoor},
	{"internal/lander/engine.go", []string{"pass.land", "pass.unapproved"}, sayDoor},
	{"internal/lander/pgstore.go", []string{"PG.ClaimReview", "PG.FinishReview", "PG.Decide", "Decisions", "PG.BeginLanding", "PG.ConfirmRule"}, sayDoor},
	{"internal/lander/records.go", []string{"blockedSQL", "stopsSQL", "PG.Release", "PG.End"}, sayDoor},
	{"internal/landreview/landreview.go", []string{"Prompt", "Reviewer.Review", "claudeAnswer"}, sayDoor},
	{"internal/landreview/risk.go", nil, sayRule},
	{"internal/landreview/pair.go", []string{"Together"}, sayDoor},
	{"internal/api/lander.go", []string{"Server.landerReviewKey", "Server.handleLanderVerdict", "Server.handleLanderClaim", "Server.requireLander", "Server.registerLanderRoutes"}, sayDoor},
	{"internal/api/lander_page.go", []string{"landerAllows", "landerAllowGate", "Server.handleLanderAllow", "Server.handleLanderDo", "Server.landerPress"}, sayDoor},
}

// gateList is the variable whose entries decide which changes this rule is
// about: one that is taken out asks, one that is added does not.
const (
	gateListFile = "internal/lander/lander.go"
	gateList     = "DefaultGatePaths"
)

// gateRule is rule 2 about a pull request's commit: what its owner reads, "" when
// nothing of the list is touched. It reads the files themselves, at the commit
// and where it left main, never the lines of a diff: those do not say which
// function or which part of a workflow they are in.
func gateRule(ctx context.Context, cfg Config, gh GitHub, head string) (string, error) {
	cmp, err := gh.Compare(ctx, cfg.Base, head)
	if err != nil {
		return "", err
	}
	if !fullSHA.MatchString(cmp.MergeBase) {
		return "", errors.New("GitHub did not say where it left the main version")
	}
	read := func(p, sha string) ([]byte, error) {
		b, err := gh.FileAt(ctx, p, sha)
		if err == nil && b == nil {
			b = []byte{} // it is there, and empty
		}
		return b, err
	}
	for _, f := range cmp.Files {
		old := f.Path
		if f.Previous != "" && f.Status == "renamed" {
			old = f.Previous
		}
		for _, p := range slices.Compact([]string{old, f.Path}) {
			if len(officership.SensitiveFiles(cfg.GatePaths, []officership.File{{Path: p}})) == 0 || !ruled(p) {
				continue
			}
			var was, is []byte
			if p == old && f.Status != "added" && f.Status != "copied" {
				if was, err = read(p, cmp.MergeBase); err != nil {
					return "", err
				}
			}
			if p == f.Path && f.Status != "removed" {
				if is, err = read(p, head); err != nil {
					return "", err
				}
			}
			if say := alwaysAsks(p, was, is); say != "" {
				return say, nil
			}
		}
	}
	return "", nil
}

func isWorkflow(p string) bool {
	return strings.HasPrefix(p, ".github/workflows/") && (strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml"))
}

// ruled reports whether the list has anything to say about file p.
func ruled(p string) bool {
	if isWorkflow(p) || p == gateListFile {
		return true
	}
	for _, g := range guarded {
		if ok, _ := path.Match(g.path, p); ok && !strings.HasSuffix(p, "_test.go") {
			return true
		}
	}
	return false
}

// alwaysAsks is rule 2 about one file, before and after; nil is a file that is
// not there.
func alwaysAsks(p string, was, is []byte) string {
	if isWorkflow(p) {
		a, err := workflowOf(was)
		b, err2 := workflowOf(is)
		switch {
		case err2 != nil, err != nil:
			return sayUnread
		case !a.allows(b):
			return sayWorkflow
		}
		return ""
	}
	for _, g := range guarded {
		if ok, _ := path.Match(g.path, p); !ok || strings.HasSuffix(p, "_test.go") {
			continue
		}
		a, err := codeOf(was, g.names)
		b, err2 := codeOf(is, g.names)
		if err != nil || err2 != nil {
			return sayUnread
		}
		if a != b {
			return g.say
		}
	}
	if p == gateListFile {
		a, err := codeOf(was, []string{gateList})
		b, err2 := codeOf(is, []string{gateList})
		if err != nil || err2 != nil {
			return sayUnread
		}
		now := strings.Split(b, "\n")
		for _, l := range strings.Split(a, "\n") {
			if !slices.Contains(now, l) {
				return sayRule
			}
		}
	}
	return ""
}

// --- a workflow -----------------------------------------------------------------

// workflow is what of a workflow file decides its power.
type workflow struct {
	on string // what starts it, whole
	// grants are what a job may do or is given: one more asks, one less does not.
	grants map[string]bool
	jobs   map[string]power
}

// power is what a job may do on GitHub.
type power struct {
	// usual: it names no permissions, so it has the repository's own default.
	usual bool
	// writes: it names one to write. Then the condition it runs under and the jobs
	// it waits for are what keeps it from publishing.
	writes bool
	cond   string
	needs  []string
}

// allows reports whether b may do nothing that a may not.
func (a workflow) allows(b workflow) bool {
	if b.on != "" && a.on != b.on { // one that is gone starts nothing
		return false
	}
	for g := range b.grants {
		if !a.grants[g] {
			return false
		}
	}
	usual := false
	for _, was := range a.jobs {
		usual = usual || was.usual
	}
	for name, now := range b.jobs {
		was, there := a.jobs[name]
		// The default is nobody's gain where a job beside it has it already; to one
		// that had less, or where none had it, it is.
		if now.usual && (!usual || (there && !was.usual)) {
			return false
		}
		if !now.writes || !there {
			continue // a new one that writes is a new grant
		}
		if was.cond != now.cond || (len(was.needs) > 0 && len(now.needs) == 0) {
			return false
		}
		for _, n := range was.needs {
			if _, still := b.jobs[n]; still && !slices.Contains(now.needs, n) {
				return false
			}
		}
	}
	return true
}

var secretUse = regexp.MustCompile(`(?i)\bsecrets\b(\s*\.\s*[a-z0-9_-]+)?`)

// secretsIn is the secrets a text names, "*" for a way that does not say which.
// GITHUB_TOKEN is none: what that one may do is the permissions' to say. It
// looks at everything after the first ${{, since where an expression ends is not
// for a pattern to say.
func secretsIn(s string) (out []string) {
	_, s, _ = strings.Cut(s, "${{")
	for _, m := range secretUse.FindAllStringSubmatch(s, -1) {
		name := strings.ToUpper(strings.Trim(m[1], ". \t\n"))
		if name == "" {
			name = "*"
		}
		if name != "GITHUB_TOKEN" {
			out = append(out, name)
		}
	}
	return out
}

// tree reads a YAML node into plain values: a string, a list or a map. It
// refuses what GitHub refuses (a key said twice), what it does not know (a merge
// key) and what never ends.
func tree(n *yaml.Node, left *int) (any, error) {
	if *left--; *left < 0 {
		return nil, errors.New("too much of it")
	}
	switch n.Kind {
	case yaml.AliasNode:
		return tree(n.Alias, left)
	case yaml.ScalarNode:
		return n.Value, nil
	case yaml.SequenceNode:
		out := []any{}
		for _, c := range n.Content {
			v, err := tree(c, left)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		out := map[string]any{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.Tag == "!!merge" {
				return nil, errors.New("a key that is not a word")
			}
			if _, twice := out[k.Value]; twice {
				return nil, errors.New("a key said twice")
			}
			v, err := tree(n.Content[i+1], left)
			if err != nil {
				return nil, err
			}
			out[k.Value] = v
		}
		return out, nil
	}
	return nil, errors.New("not YAML")
}

func workflowOf(src []byte) (workflow, error) {
	w := workflow{grants: map[string]bool{}, jobs: map[string]power{}}
	if src == nil {
		return w, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(src))
	var doc, more yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return w, err
	}
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return w, errors.New("more than one document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return w, errors.New("not one document")
	}
	left := 200_000
	v, err := tree(doc.Content[0], &left)
	if err != nil {
		return w, err
	}
	top, ok := v.(map[string]any)
	jobs, ok2 := top["jobs"].(map[string]any)
	if !ok || !ok2 || top["on"] == nil {
		return w, errors.New("not a workflow")
	}
	w.on = fmt.Sprintf("%q", top["on"]) // maps print in the order of their keys
	gives := func(job string, v any) {
		var walk func(at string, v any)
		walk = func(at string, v any) {
			switch v := v.(type) {
			case string:
				for _, s := range secretsIn(v) {
					w.grants["secret "+s+" in "+job+" for "+at] = true
				}
			case []any:
				for _, x := range v {
					walk(at, x)
				}
			case map[string]any:
				// Of a step, whose code it is given to.
				if u, ok := v["uses"].(string); ok {
					at, _, _ = strings.Cut(u, "@")
				} else if _, ok := v["run"]; ok {
					at = "a command"
				}
				for _, x := range v {
					walk(at, x)
				}
			}
		}
		walk("the job", v)
	}
	for k, v := range top {
		if k != "jobs" {
			gives("every job", v)
		}
	}
	for name, v := range jobs {
		job, ok := v.(map[string]any)
		if !ok {
			return w, errors.New("a job that is none")
		}
		gives(name, job)
		if s, ok := job["secrets"]; ok {
			w.grants[fmt.Sprintf("%s hands on %q", name, s)] = true
		}
		if e, ok := job["environment"]; ok {
			w.grants[fmt.Sprintf("%s is in %q", name, e)] = true
		}
		perms, said := job["permissions"]
		if !said {
			perms, said = top["permissions"]
		}
		can := []string{}
		switch p := perms.(type) {
		case map[string]any:
			for what, level := range p {
				if level != "read" && level != "none" {
					can = append(can, what)
				}
			}
		case string:
			if p != "read-all" {
				can = append(can, "everything")
			}
		default:
			can = append(can, "everything")
		}
		x := power{usual: !said, writes: said && len(can) > 0}
		for _, c := range can {
			if said {
				w.grants[name+" may write "+c] = true
			}
		}
		if c, ok := job["if"]; ok {
			x.cond = fmt.Sprintf("%q", c)
		}
		switch n := job["needs"].(type) {
		case string:
			x.needs = []string{n}
		case []any:
			for _, s := range n {
				x.needs = append(x.needs, fmt.Sprint(s))
			}
		}
		w.jobs[name] = x
	}
	return w, nil
}

// --- Go -------------------------------------------------------------------------

// codeOf is the named declarations of a Go file as their words, one per line,
// with the imports they use; names nil is the whole file. Comments are left out,
// but for those the compiler obeys. Of a name that is not there it says so.
func codeOf(src []byte, names []string) (string, error) {
	if src == nil {
		return "", nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	file := fset.File(f.FileStart)
	words, orders := wordsOf(src)
	if names == nil {
		return strings.Join(slices.Concat(orders, words), "\n"), nil
	}
	found := map[string][]string{}
	add := func(name string, n ast.Node) {
		if slices.Contains(names, name) {
			w, _ := wordsOf(src[file.Offset(n.Pos()):file.Offset(n.End())])
			found[name] = append(found[name], w...)
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) == 1 {
				t := d.Recv.List[0].Type
				if s, ok := t.(*ast.StarExpr); ok {
					t = s.X
				}
				if id, ok := t.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			add(name, d)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if v, ok := s.(*ast.ValueSpec); ok {
					for _, n := range v.Names {
						add(n.Name, v)
					}
				}
			}
		}
	}
	out := orders
	used := map[string]bool{}
	for _, name := range names {
		if found[name] == nil {
			found[name] = []string{"missing"}
		}
		out = append(append(out, "= "+name), found[name]...)
		for _, w := range found[name] {
			used[w] = true
		}
	}
	// An import says what a word means.
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		name := path.Base(p)
		if major.MatchString(name) {
			name = path.Base(path.Dir(p))
		}
		if im.Name != nil {
			name = im.Name.Name
		}
		if used[name] || name == "." {
			out = append(out, "import "+name+" "+p)
		}
	}
	return strings.Join(out, "\n"), nil
}

var major = regexp.MustCompile(`^v[0-9]+$`)

// wordsOf is the tokens of a piece of Go, and the comments the compiler obeys.
func wordsOf(src []byte) (words, orders []string) {
	fset := token.NewFileSet()
	var s scanner.Scanner
	s.Init(fset.AddFile("", fset.Base(), len(src)), src, nil, scanner.ScanComments)
	for {
		_, t, lit := s.Scan()
		switch {
		case t == token.EOF:
			return words, orders
		case t == token.COMMENT:
			if strings.HasPrefix(lit, "//go:") || strings.HasPrefix(lit, "// +build") || strings.HasPrefix(lit, "//+build") {
				orders = append(orders, lit)
			}
		case t == token.SEMICOLON && lit == "\n": // the end of a line
			words = append(words, ";")
		case t == token.STRING:
			words = append(words, strconv.Quote(lit)) // one line, whatever it holds
		case lit != "":
			words = append(words, lit)
		default:
			words = append(words, t.String())
		}
	}
}
