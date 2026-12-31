package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
)

// askCardFields is every field of an item that the Asks page's card reads: a
// walk of askFeedCardHTML through every function of this package it hands the
// item to, following calls by name. A field of the item's own ask (it.ask.X)
// is "ask.X".
func askCardFields(t *testing.T) (fields map[string]bool, funcs int) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	decls := map[string]*ast.FuncDecl{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				decls[fn.Name.Name] = fn
			}
		}
	}
	fields = map[string]bool{}
	seen := map[string]bool{}
	var walk func(string)
	walk = func(name string) {
		fn := decls[name]
		if fn == nil || seen[name] {
			return
		}
		// Its parameters (and receiver) that are items.
		items := map[string]bool{}
		lists := []*ast.FieldList{fn.Recv, fn.Type.Params}
		for _, l := range lists {
			if l == nil {
				continue
			}
			for _, p := range l.List {
				typ := p.Type
				if s, ok := typ.(*ast.StarExpr); ok {
					typ = s.X
				}
				if id, ok := typ.(*ast.Ident); ok && id.Name == "attentionItem" {
					for _, n := range p.Names {
						items[n.Name] = true
					}
				}
			}
		}
		if len(items) == 0 {
			return
		}
		seen[name] = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				switch f := x.Fun.(type) {
				case *ast.Ident:
					walk(f.Name)
				case *ast.SelectorExpr:
					walk(f.Sel.Name)
				}
			case *ast.SelectorExpr:
				if in, ok := x.X.(*ast.SelectorExpr); ok && in.Sel.Name == "ask" {
					if id, ok := in.X.(*ast.Ident); ok && items[id.Name] {
						fields["ask."+x.Sel.Name] = true
						return false
					}
				}
				if id, ok := x.X.(*ast.Ident); ok && items[id.Name] && x.Sel.Name != "ask" && decls[x.Sel.Name] == nil {
					fields[x.Sel.Name] = true
				}
			}
			return true
		})
	}
	walk("askFeedCardHTML")
	return fields, len(seen)
}

// TestThePhoneKnowsEveryPartOfAnAsksCard: phoneCardParts is exactly what the
// card reads of an item. A card that gains a part fails here until the part is
// sent to the phone, withholds the options, or is said to tell nothing about
// the ask. The parts inside a why are pinned by their fields: the phone's
// context is made from each (phoneContextOf).
func TestThePhoneKnowsEveryPartOfAnAsksCard(t *testing.T) {
	got, funcs := askCardFields(t)
	if funcs < 15 || !got["Text"] || !got["Attachments"] || !got["ask.Proposes"] || !got["ask.Contract"] {
		t.Fatalf("instrument: %d functions reached, fields %v", funcs, slices.Sorted(maps.Keys(got)))
	}
	for _, f := range slices.Sorted(maps.Keys(got)) {
		if _, ok := phoneCardParts[f]; !ok {
			t.Errorf("the ask's card draws %q, which phoneCardParts does not list: a phone would answer without it", f)
		}
	}
	for _, f := range slices.Sorted(maps.Keys(phoneCardParts)) {
		if !got[f] {
			t.Errorf("phoneCardParts lists %q, which the card does not read", f)
		}
		if phoneCardParts[f].why == "" {
			t.Errorf("phoneCardParts[%q] does not say why", f)
		}
	}
	var why []string
	for i := range reflect.TypeFor[attention.AskWhy]().NumField() {
		why = append(why, reflect.TypeFor[attention.AskWhy]().Field(i).Name)
	}
	if !slices.Equal(why, []string{"Text", "Focus", "Last"}) {
		t.Errorf("an ask's why has fields %v: phoneContextOf sends or withholds on Text, Focus and Last", why)
	}
}

// TestEachPartThePhoneDoesNotGetWithholdsTheOptions: one case for every part
// that withholds, over an ask that is otherwise answerable, and none missing.
func TestEachPartThePhoneDoesNotGetWithholdsTheOptions(t *testing.T) {
	base := func() attentionItem {
		a := attention.Ask{ID: 7, Kind: attention.KindAsk, Owner: 3, Status: attention.Open, Asker: attention.Asker{AgentID: 5, Label: "importer"},
			Question: "Proceed?", Options: []string{"Yes", "No"}}
		return askItem(a)
	}
	offered := func(it attentionItem) bool {
		return phoneItemDecision(it, phoneNames{}, 3).Answer != nil
	}
	if !offered(base()) {
		t.Fatal("control: the plain ask is not answerable")
	}
	cases := map[string]func(*attentionItem){
		"Text": func(it *attentionItem) { it.Text += "\nIt cannot be undone."; it.ask.Question = it.Text },
		"Options": func(it *attentionItem) {
			it.Options = append(it.Options, strings.Repeat("x", 41))
			it.ask.Options = it.Options
		},
		"multi": func(it *attentionItem) { it.multi, it.ask.Multi = true, true },
		"Why": func(it *attentionItem) {
			it.Why = &attention.AskWhy{Focus: "Clean up", Last: "I will drop the customers table next."}
		},
		"Attachments":  func(it *attentionItem) { it.Attachments = []attention.Attachment{{Name: "plan.png"}} },
		"refCards":     func(it *attentionItem) { it.refs = []askref.Ref{{}} },
		"Context":      func(it *attentionItem) { it.Context = &attention.ItemContext{} },
		"ask.Contract": func(it *attentionItem) { it.ask.Contract = &attention.Contract{} },
		"ask.Proposes": func(it *attentionItem) { it.ask.Proposes = &attention.Proposal{} },
		"proposal":     func(it *attentionItem) { it.ownerCard, it.ask.OwnerCard = true, true },
		"headline":     func(it *attentionItem) { it.headline = "Drop the customers table" },
		"stepUp":       func(it *attentionItem) { it.stepUp = &attention.StepUpCard{Title: "Post?"}; it.ask.StepUp = it.stepUp },
		"taskID":       func(it *attentionItem) { it.taskID, it.ask.TaskID = 9, 9 },
		"Detail":       func(it *attentionItem) { it.Detail = "and one more thing" },
		"Focus":        func(it *attentionItem) { it.Focus = "Clean up" },
	}
	for part, p := range phoneCardParts {
		if p.withholds == nil {
			continue
		}
		change, ok := cases[part]
		if !ok {
			t.Errorf("no case for %q, which withholds the options", part)
			continue
		}
		it := base()
		change(&it)
		if !p.withholds(it) {
			t.Errorf("%s: its own rule does not withhold", part)
		}
		if offered(it) {
			t.Errorf("%s: the options are offered without it", part)
		}
		delete(cases, part)
	}
	for part := range cases {
		t.Errorf("a case for %q, which withholds nothing", part)
	}
}

// TestTheContextSaysWhoseAndWhetherItIsWhole: what goes with the question.
func TestTheContextSaysWhoseAndWhetherItIsWhole(t *testing.T) {
	exact := strings.Repeat("a", 280)
	for _, c := range []struct {
		name  string
		why   *attention.AskWhy
		want  string
		whole bool
	}{
		{"none", nil, "", true},
		{"the asker's reason", &attention.AskWhy{Text: "The import is ready. Yes starts it."}, "The import is ready. Yes starts it.", true},
		{"with code marks, all of its words", &attention.AskWhy{Text: "`make ship` is **ready**."}, "make ship is ready.", true},
		{"a link's address is lost", &attention.AskWhy{Text: "See [the plan](https://example.com/p)."}, "See the plan.", false},
		{"280 characters", &attention.AskWhy{Text: exact}, exact, true},
		{"281 characters", &attention.AskWhy{Text: exact + "a"}, strings.Repeat("a", 280-len([]rune(phoneContextCut))) + phoneContextCut, false},
		{"what the session works on", &attention.AskWhy{Focus: "Clean up the shop"}, "Working on: Clean up the shop", true},
		// Its last words are a chat's: never sent, so never complete.
		{"its last words", &attention.AskWhy{Focus: "Clean up", Last: "LASTCANARY"}, "", false},
		{"a hidden character", &attention.AskWhy{Text: "Safe \u202eeteled"}, "Safe eteled", false},
	} {
		got, whole := phoneContextOf(c.why)
		if got != c.want || whole != c.whole {
			t.Errorf("%s: %q whole=%v, want %q whole=%v", c.name, got, whole, c.want, c.whole)
		}
	}
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	if got, whole := phoneContextOf(&attention.AskWhy{Text: "With " + secret + " ."}); whole || strings.Contains(got, secret) {
		t.Errorf("a secret: %q whole=%v", got, whole)
	}
}
