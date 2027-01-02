package push

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/web"
)

// declaredKinds is every constant of type Kind this package's NON-TEST source
// declares, read from the source itself — so a Kind added anywhere in the
// package is found whether or not anyone remembered to list it.
func declaredKinds(t *testing.T) map[string]Kind {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Kind{}
	for _, p := range pkgs {
		for _, f := range p.Files {
			for _, d := range f.Decls {
				g, ok := d.(*ast.GenDecl)
				if !ok || g.Tok != token.CONST {
					continue
				}
				for _, sp := range g.Specs {
					vs := sp.(*ast.ValueSpec)
					if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Kind" {
						continue
					}
					for i, n := range vs.Names {
						lit, ok := vs.Values[i].(*ast.BasicLit)
						if !ok {
							t.Fatalf("Kind %s is not a string literal", n.Name)
						}
						v, _ := strconv.Unquote(lit.Value)
						out[n.Name] = Kind(v)
					}
				}
			}
		}
	}
	return out
}

// TestEveryKindAndEventHasAnEntry holds the kind table COMPLETE against the
// real enumerations: every event a push can be sent under (Events, the
// toggles every goNotify names) has a default kind with an entry, and every
// Kind constant in this package's source has an entry — and the table has no
// entry for a kind that is not declared, nor one twice.
func TestEveryKindAndEventHasAnEntry(t *testing.T) {
	kinds := declaredKinds(t)
	// Positive control: the source scan found the kinds (a scan that finds
	// none would pass every check below).
	if kinds["KindAsk"] != KindAsk || kinds["KindConfirm"] != KindConfirm || len(kinds) < 10 {
		t.Fatalf("CONTROL: the source scan found %d kinds: %v", len(kinds), kinds)
	}
	for name, k := range kinds {
		if _, ok := SpecOf(k); !ok {
			t.Errorf("Kind %s (%q) has no entry in Kinds: add its badge and its buttons", name, k)
		}
	}
	seen := map[Kind]bool{}
	declared := map[Kind]bool{}
	for _, k := range kinds {
		declared[k] = true
	}
	for _, s := range Kinds {
		if seen[s.Kind] {
			t.Errorf("Kind %q has two entries", s.Kind)
		}
		seen[s.Kind] = true
		if !declared[s.Kind] {
			t.Errorf("Kinds has an entry for %q, which no constant declares", s.Kind)
		}
	}
	if len(Events) < 10 {
		t.Fatalf("CONTROL: Events has %d entries", len(Events))
	}
	for _, e := range Events {
		k, ok := EventKinds[e.Name]
		if !ok {
			t.Errorf("event %q has no default kind in EventKinds", e.Name)
			continue
		}
		if _, ok := SpecOf(k); !ok {
			t.Errorf("event %q's default kind %q has no entry in Kinds", e.Name, k)
		}
	}
	for e := range EventKinds {
		if !KnownEvent(e) {
			t.Errorf("EventKinds names %q, which is no event", e)
		}
	}
}

// TestEveryBadgeShipsAsAMonochromeMask: each kind's badge is a file the
// server serves (web.Static), made from its own source (web/badge-src), a
// 96 px PNG whose every visible pixel is white and which is transparent
// around its glyph — Android draws a badge from its alpha alone and tints it
// for a light or a dark shade, so colour would be lost and an opaque square
// would show as a blob. And the badge directory holds nothing the table does
// not name.
func TestEveryBadgeShipsAsAMonochromeMask(t *testing.T) {
	named := map[string]bool{}
	checked := 0
	for _, s := range Kinds {
		if s.Badge == "" {
			if s.Actions != ActionsNone {
				t.Errorf("kind %q is shown but has no badge", s.Kind)
			}
			continue
		}
		if s.Badge != "/static/badges/"+string(s.Kind)+"-96.png" {
			t.Errorf("kind %q's badge is %q", s.Kind, s.Badge)
		}
		rel := strings.TrimPrefix(s.Badge, "/")
		named[rel] = true
		b, err := fs.ReadFile(web.Static, rel)
		if err != nil {
			t.Errorf("kind %q: its badge %s is not served: %v", s.Kind, s.Badge, err)
			continue
		}
		if _, err := os.Stat(filepath.Join("..", "..", "web", "badge-src", string(s.Kind)+".svg")); err != nil {
			t.Errorf("kind %q: no source web/badge-src/%s.svg", s.Kind, s.Kind)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		r := img.Bounds()
		if r.Dx() != 96 || r.Dy() != 96 {
			t.Errorf("%s is %dx%d, want 96x96", rel, r.Dx(), r.Dy())
		}
		clear, solid, coloured := 0, 0, 0
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				switch {
				case c.A == 0:
					clear++
				case c.R < 250 || c.G < 250 || c.B < 250:
					coloured++
				}
				if c.A == 255 {
					solid++
				}
			}
		}
		if coloured > 0 {
			t.Errorf("%s has %d visible pixels that are not white: a badge is a mask", rel, coloured)
		}
		if clear < 96*96/4 || solid < 96*96/20 {
			t.Errorf("%s: %d clear and %d solid pixels: not a glyph on a transparent ground", rel, clear, solid)
		}
		checked++
	}
	if checked < 10 {
		t.Fatalf("CONTROL: checked %d badges", checked)
	}
	entries, err := fs.ReadDir(web.Static, "static/badges")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !named["static/badges/"+e.Name()] {
			t.Errorf("static/badges/%s is no kind's badge", e.Name())
		}
	}
}

func actionIDs(a []WebAction) string {
	var ids []string
	for _, x := range a {
		ids = append(ids, x.Action+"="+x.Title)
	}
	return strings.Join(ids, ",")
}

// TestWebPresentationPerKind pins, for every kind, its badge and its buttons:
// Open on everything shown, nothing on a withdrawal, and option buttons only
// on an ask handed in as answerable in place with at most two options — never
// on a confirmation, whatever ask it is handed.
func TestWebPresentationPerKind(t *testing.T) {
	plain := &InlineAsk{ID: 41, Options: []string{"Ship it", "Hold"}}
	for _, s := range Kinds {
		for _, ask := range []*InlineAsk{nil, plain} {
			badge, acts := WebPresentation(s.Kind, ask)
			want := "open=Open"
			switch {
			case s.Kind == KindWithdraw:
				want = ""
			case s.Kind == KindAsk && ask != nil:
				want = "answer-0=Ship it,answer-1=Hold"
			}
			if got := actionIDs(acts); got != want {
				t.Errorf("kind %q (ask %v): buttons %q, want %q", s.Kind, ask != nil, got, want)
			}
			if badge != s.Badge {
				t.Errorf("kind %q: badge %q, want %q", s.Kind, badge, s.Badge)
			}
		}
	}
	// The answer buttons carry the ask and the exact option.
	_, acts := WebPresentation(KindAsk, plain)
	if acts[0].Ask != 41 || acts[0].Answer != "Ship it" || acts[1].Ask != 41 || acts[1].Answer != "Hold" {
		t.Fatalf("answer buttons: %+v", acts)
	}
	// Literal: the confirmation kind never answers.
	if _, acts := WebPresentation(KindConfirm, &InlineAsk{ID: 9, Options: []string{"Confirm", "Refuse"}}); actionIDs(acts) != "open=Open" {
		t.Fatalf("a confirmation's buttons: %+v", acts)
	}
	// An ask that cannot be answered from the shade gets Open.
	long := strings.Repeat("x", MaxNativeChip+1)
	for name, a := range map[string]*InlineAsk{
		"three options": {ID: 3, Options: []string{"a", "b", "c"}},
		"no options":    {ID: 3},
		"a long option": {ID: 3, Options: []string{"a", long}},
		"an empty one":  {ID: 3, Options: []string{"a", ""}},
		"no id":         {Options: []string{"a", "b"}},
	} {
		if _, acts := WebPresentation(KindAsk, a); actionIDs(acts) != "open=Open" {
			t.Errorf("%s: %+v", name, acts)
		}
	}
	// One option: its button alone.
	if _, acts := WebPresentation(KindAsk, &InlineAsk{ID: 5, Options: []string{"Go"}}); actionIDs(acts) != "answer-0=Go" {
		t.Fatalf("one option: %+v", acts)
	}
	// An unknown kind is shown as attention: Open, never a button that acts.
	if b, acts := WebPresentation(Kind("nope"), plain); actionIDs(acts) != "open=Open" || b != badgePath(KindAttention) {
		t.Fatalf("unknown kind: %q %+v", b, acts)
	}
}

func TestKindForFallsBackToTheEventsDefault(t *testing.T) {
	for _, c := range []struct {
		event    string
		explicit Kind
		want     Kind
	}{
		{EventAttention, KindConfirm, KindConfirm},
		{EventAttention, "", KindAttention},
		{EventAttention, Kind("bogus"), KindAttention},
		{EventReview, "", KindTask},
		{EventChiefReply, "", KindChief},
		{"not-an-event", "", KindAttention},
	} {
		if got := KindFor(c.event, c.explicit); got != c.want {
			t.Errorf("KindFor(%q, %q) = %q, want %q", c.event, c.explicit, got, c.want)
		}
	}
}

// TestTheBrowserPayloadCarriesKindBadgeAndButtons, and payload v2 none of
// them (its own `actions` are the signed ones).
func TestTheBrowserPayloadCarriesKindBadgeAndButtons(t *testing.T) {
	badge, acts := WebPresentation(KindAsk, &InlineAsk{ID: 7, Options: []string{"yes", "no"}})
	p := Payload{Type: "attention", Title: "t", Body: "b", Kind: KindAsk, Badge: badge, WebActions: acts}
	b, err := browserBody(p)
	if err != nil {
		t.Fatal(err)
	}
	want := `"kind":"ask","badge":"/static/badges/ask-96.png","actions":[{"action":"answer-0","title":"yes","ask":7,"answer":"yes"},{"action":"answer-1","title":"no","ask":7,"answer":"no"}]`
	if !strings.Contains(string(b), want) {
		t.Fatalf("browser payload %s\nwant it to contain %s", b, want)
	}
	v2, _ := json.Marshal(p.V2())
	if strings.Contains(string(v2), "badge") || strings.Contains(string(v2), `"actions"`) || strings.Contains(string(v2), `"kind"`) {
		t.Fatalf("payload v2 carries the browser's presentation: %s", v2)
	}
	if !strings.Contains(string(v2), `"title":"t"`) {
		t.Fatalf("CONTROL: payload v2 lost its title: %s", v2)
	}
}

// TestABrowserPayloadThatWouldNotFitDropsItsAnswerButtons: the text outlives
// the buttons, which become Open; one that fits keeps them.
func TestABrowserPayloadThatWouldNotFitDropsItsAnswerButtons(t *testing.T) {
	_, acts := WebPresentation(KindAsk, &InlineAsk{ID: 7, Options: []string{strings.Repeat("é", 140), strings.Repeat("ü", 140)}})
	small := Payload{Type: "attention", Title: "t", Body: "b", WebActions: acts}
	b, _ := browserBody(small)
	if !strings.Contains(string(b), `"answer-1"`) {
		t.Fatalf("CONTROL: a payload that fits lost its buttons: %s", b)
	}
	big := small
	big.Body = strings.Repeat(" ", 500) // six bytes each, escaped
	raw, _ := json.Marshal(big)
	if len(raw) <= NativeMaxPlaintext {
		t.Fatalf("CONTROL: the big payload fits (%d bytes)", len(raw))
	}
	b, err := browserBody(big)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"answer-`) || !strings.Contains(string(b), `"actions":[{"action":"open","title":"Open"}]`) {
		t.Fatalf("the too-big payload kept its answer buttons: %s", b[len(b)-200:])
	}
	if !strings.Contains(string(b), `"body":"`) {
		t.Fatal("the body was dropped")
	}
}

// TestTheDocsKindTableIsTheGoTable: docs/push.md's kind table, between its
// markers, is KindsMarkdown exactly.
func TestTheDocsKindTableIsTheGoTable(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "push.md"))
	if err != nil {
		t.Fatal(err)
	}
	const start, end = "<!-- push-kinds:start (generated from internal/push/kinds.go: KindsMarkdown) -->\n", "<!-- push-kinds:end -->"
	s := string(b)
	i, j := strings.Index(s, start), strings.Index(s, end)
	if i < 0 || j < i {
		t.Fatalf("docs/push.md has no kind table markers")
	}
	if got, want := s[i+len(start):j], KindsMarkdown(); got != want {
		t.Fatalf("docs/push.md's kind table is not the Go table. Paste this between the markers:\n%s", want)
	}
}
