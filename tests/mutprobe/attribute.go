package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
)

// WHICH TESTS REACH A MUTATION. Go's own coverage says which lines a whole run
// reached, not which test did. So the package is built once with two kinds of
// marks, all on the lines that were there: the statement or condition that holds a
// candidate says "I was reached", and every test says when it starts and ends. A top-level t.Parallel() is taken out of that one build, so that one
// test runs at a time and a mark has one owner.

const markName = "zzmutprobe"

// markSource is the package the marks call. It appends "id test" to path the
// first time each test reaches each mark.
func markSource(path string, marks int) string {
	return fmt.Sprintf(`package %s

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
)

var (
	turn atomic.Int64
	last [%d]atomic.Int64
	mu   sync.Mutex
	test string
)

func Enter(name string) func() {
	mu.Lock()
	defer mu.Unlock()
	test = name
	turn.Add(1)
	return func() {
		mu.Lock()
		defer mu.Unlock()
		test = ""
		turn.Add(1)
	}
}

func At[T any](id int, v T) T {
	Hit(id)
	return v
}

func Hit(id int) {
	if now := turn.Load(); last[id].Swap(now) == now {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if test == "" {
		return
	}
	f, err := os.OpenFile(%q, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	fmt.Fprintf(f, "%%d %%s\n", id, test)
}
`, markName, marks+1, path)
}

type insert struct {
	at   int
	text string
	cut  int // bytes of the source it replaces
}

func splice(src []byte, ins []insert) []byte {
	slices.SortStableFunc(ins, func(a, b insert) int { return a.at - b.at })
	var b strings.Builder
	at := 0
	for _, i := range ins {
		b.Write(src[at:i.at])
		b.WriteString(i.text)
		at = i.at + i.cut
	}
	b.Write(src[at:])
	return []byte(b.String())
}

func importMark(f *ast.File, off func(token.Pos) int, path string) insert {
	return insert{at: off(f.Name.End()), text: fmt.Sprintf("; import %s %q", markName, path)}
}

// markSites is src with the mark of each candidate.
func markSites(src []byte, ms []mutant, importPath string) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	ins := []insert{importMark(f, func(p token.Pos) int { return fset.Position(p).Offset }, importPath)}
	for _, m := range ms {
		if m.mark.to == 0 {
			ins = append(ins, insert{at: m.mark.from, text: fmt.Sprintf("%s.Hit(%d); ", markName, m.id)})
			continue
		}
		ins = append(ins, insert{at: m.mark.from, text: fmt.Sprintf("%s.At(%d, ", markName, m.id)}, insert{at: m.mark.to, text: ")"})
	}
	return splice(src, ins), nil
}

// markTests is a test file whose top-level tests say when they run, one at a
// time, and the names of those tests. With none it is src itself.
func markTests(src []byte, importPath string) ([]byte, []string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	off := func(p token.Pos) int { return fset.Position(p).Offset }
	var ins []insert
	var names []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || fn.Name.Name == "TestMain" || !strings.HasPrefix(fn.Name.Name, "Test") ||
			len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) != 1 {
			continue
		}
		names = append(names, fn.Name.Name)
		ins = append(ins, insert{at: off(fn.Body.Lbrace) + 1, text: fmt.Sprintf(" defer %s.Enter(%q)(); ", markName, fn.Name.Name)})
		t := fn.Type.Params.List[0].Names[0].Name
		for _, s := range fn.Body.List {
			if src := string(src[off(s.Pos()):off(s.End())]); src == t+".Parallel()" {
				ins = append(ins, insert{at: off(s.Pos()), text: "{}", cut: len(src)})
			}
		}
	}
	if len(ins) == 0 {
		return src, nil, nil
	}
	return splice(src, append(ins, importMark(f, off, importPath))), names, nil
}
