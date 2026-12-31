package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// changedLines reads a `git diff -U0` and returns, per file at the new side, the
// lines it added or changed.
func changedLines(diff []byte) map[string]map[int]bool {
	out := map[string]map[int]bool{}
	hunk := regexp.MustCompile(`^@@ -\S+ \+(\d+)(?:,(\d+))? @@`)
	file := ""
	sc := bufio.NewScanner(bytes.NewReader(diff))
	sc.Buffer(nil, 64<<20)
	header := false // between "diff --git" and the first hunk
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "diff --git ") {
			header, file = true, ""
			continue
		}
		if name, ok := strings.CutPrefix(l, "+++ b/"); ok && header {
			file = name
			continue
		}
		m := hunk.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		header = false
		if file == "" {
			continue
		}
		start, _ := strconv.Atoi(m[1])
		n := 1
		if m[2] != "" {
			n, _ = strconv.Atoi(m[2])
		}
		for i := range n {
			if out[file] == nil {
				out[file] = map[int]bool{}
			}
			out[file][start+i] = true
		}
	}
	return out
}

// mutant is one small edit: bytes [from, to) of file become text.
type mutant struct {
	id       int
	dir      string // the package's directory, relative to the module root
	file     string // relative to the module root
	line     int
	fn       string // the function it is in
	what     string // the edit in words
	rank     int    // 0 conditions and comparisons, 1 returns, 2 the rest
	from, to int
	text     string
	stmt     int // where the statement that holds it starts: where Hit goes
}

func (m mutant) String() string {
	return fmt.Sprintf("%s:%d in %s: %s", m.file, m.line, m.fn, m.what)
}

var swaps = map[token.Token]struct {
	to   token.Token
	rank int
}{
	token.EQL: {token.NEQ, 0}, token.NEQ: {token.EQL, 0},
	token.LSS: {token.LEQ, 0}, token.LEQ: {token.LSS, 0},
	token.GTR: {token.GEQ, 0}, token.GEQ: {token.GTR, 0},
	token.LAND: {token.LOR, 0}, token.LOR: {token.LAND, 0},
	token.ADD: {token.SUB, 2}, token.SUB: {token.ADD, 2},
}

// quiet is a call whose removal no test is expected to notice.
var quiet = regexp.MustCompile(`(?i)(^|\.)(log|logf|print|printf|println|debug|info|warn|error|errorf|helper|panic)$`)

// candidates is every mutation the tool knows on the changed lines of one file,
// in the order of the file. Code outside a function has none.
func candidates(src []byte, changed map[int]bool) ([]mutant, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	if ast.IsGenerated(f) {
		return nil, nil
	}
	off := func(p token.Pos) int { return fset.Position(p).Offset }
	var out []mutant
	var stack []ast.Node
	add := func(at token.Pos, rank int, from, to token.Pos, text, what string) {
		line := fset.Position(at).Line
		stmt, fn := place(stack)
		if !changed[line] || stmt == nil {
			return
		}
		out = append(out, mutant{line: line, fn: fn, what: what, rank: rank, from: off(from), to: off(to), text: text, stmt: off(stmt.Pos())})
	}
	source := func(n ast.Node) string { return string(src[off(n.Pos()):off(n.End())]) }
	short := func(n ast.Node) string {
		s := strings.Join(strings.Fields(source(n)), " ")
		if r := []rune(s); len(r) > 60 {
			s = string(r[:57]) + "..."
		}
		return s
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.BinaryExpr:
			s, ok := swaps[n.Op]
			if !ok || s.rank == 2 && (isString(n.X) || isString(n.Y)) {
				break
			}
			add(n.OpPos, s.rank, n.OpPos, n.OpPos+token.Pos(len(n.Op.String())), s.to.String(),
				fmt.Sprintf("`%s` with `%s` for `%s`", short(n), s.to, n.Op))
		case *ast.IfStmt:
			c := n.Cond
			for p, ok := c.(*ast.ParenExpr); ok; p, ok = c.(*ast.ParenExpr) {
				c = p.X
			}
			if b, ok := c.(*ast.BinaryExpr); ok {
				if _, ok := swaps[b.Op]; ok {
					break // its operator is swapped above
				}
			}
			add(c.Pos(), 0, c.Pos(), c.End(), "!("+source(c)+")", fmt.Sprintf("condition `%s` negated", short(c)))
		case *ast.ReturnStmt:
			for _, r := range n.Results {
				if text := otherResult(r); text != "" {
					add(r.Pos(), 1, r.Pos(), r.End(), text, fmt.Sprintf("returns `%s` for `%s`", text, short(r)))
				}
			}
		case *ast.IncDecStmt:
			to := map[token.Token]string{token.INC: "--", token.DEC: "++"}[n.Tok]
			add(n.TokPos, 2, n.TokPos, n.TokPos+2, to, fmt.Sprintf("`%s` with `%s`", short(n), to))
		case *ast.ExprStmt:
			// `if false` keeps the names it uses used, and its lines in place.
			if c, ok := n.X.(*ast.CallExpr); ok && !quiet.MatchString(source(c.Fun)) {
				add(n.Pos(), 2, n.Pos(), n.End(), "if false { "+source(n)+" }", fmt.Sprintf("call `%s` removed", short(n)))
			}
		}
		return true
	})
	return out, nil
}

// place is the innermost statement around the top of the stack that stands in a
// list of statements, so another can go before it, and the function around it.
func place(stack []ast.Node) (stmt ast.Stmt, fn string) {
	for i := len(stack) - 1; i > 0; i-- {
		s, ok := stack[i].(ast.Stmt)
		if ok && stmt == nil {
			var list []ast.Stmt
			switch p := stack[i-1].(type) {
			case *ast.BlockStmt:
				list = p.List
			case *ast.CaseClause:
				list = p.Body
			case *ast.CommClause:
				list = p.Body
			}
			_, isCase := s.(*ast.CaseClause)
			_, isComm := s.(*ast.CommClause)
			for _, x := range list {
				if x == s && !isCase && !isComm {
					stmt = s
				}
			}
		}
		if d, ok := stack[i].(*ast.FuncDecl); ok {
			fn = d.Name.Name
		}
	}
	return stmt, fn
}

func isString(e ast.Expr) bool {
	l, ok := e.(*ast.BasicLit)
	return ok && l.Kind == token.STRING
}

// otherResult is what a returned expression becomes, "" for none known.
func otherResult(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return map[string]string{"true": "false", "false": "true", "err": "nil"}[e.Name]
	case *ast.BasicLit:
		switch {
		case e.Kind == token.INT && e.Value == "0":
			return "1"
		case e.Kind == token.INT:
			return "0"
		case e.Kind == token.STRING && len(e.Value) > 2:
			return `""`
		}
	case *ast.CallExpr:
		if s, ok := e.Fun.(*ast.SelectorExpr); ok {
			if x, ok := s.X.(*ast.Ident); ok && (x.Name == "fmt" && s.Sel.Name == "Errorf" || x.Name == "errors" && s.Sel.Name == "New") {
				return "nil"
			}
		}
	}
	return ""
}

// choose takes at most n, the conditions first, then the returns, then the
// rest, and within a rank one from every function in turn, so that one long
// function does not use up the time of all the others.
func choose(all []mutant, n int) []mutant {
	var out []mutant
	for rank := range 3 {
		var order []string
		by := map[string][]mutant{}
		for _, m := range all {
			if m.rank != rank {
				continue
			}
			k := m.file + " " + m.fn
			if by[k] == nil {
				order = append(order, k)
			}
			by[k] = append(by[k], m)
		}
		for took := true; took; {
			took = false
			for _, k := range order {
				if len(by[k]) == 0 {
					continue
				}
				if len(out) == n {
					return out
				}
				out, by[k], took = append(out, by[k][0]), by[k][1:], true
			}
		}
	}
	return out
}

// apply is src with m's edit.
func (m mutant) apply(src []byte) []byte {
	return []byte(string(src[:m.from]) + m.text + string(src[m.to:]))
}
