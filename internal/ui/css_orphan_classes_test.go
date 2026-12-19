package ui

import (
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 🔴 A CLASS WRITTEN WHERE TAILWIND DOES NOT LOOK IS NO CLASS AT ALL.
//
// tailwind.config.js scans internal/ui (and a handful of named internal/api
// files) for the classes it emits. A utility written in any OTHER Go file —
// internal/api above all — reaches web/static/app.css only if some scanned
// file happens to write it too; when none does, the build is green, the
// stylesheet valid, and the element silently unstyled. The officer page's
// preview frame was the browser's default 150px for exactly this reason (its
// height classes lived in internal/api/officer_page.go).
//
// This guard reads every non-test Go file OUTSIDE internal/ui (internal/pages
// and internal/pingcollector excepted: each serves a stylesheet of its own)
// and checks each utility it writes against the classes app.css defines:
//
//   - the value of every class="…" in a string literal (a value cut by a
//     concatenation loses only its cut last token);
//   - the tail of a class="…" value an earlier literal opened (` whitespace-
//     normal" data-x>`: before its first '"', every token a dashed utility);
//   - every CLASS-SHAPED literal: all tokens utility-shaped (no data-, aria-
//     or hx- attribute names), at least one with a '-' or ':', and at least
//     half of them classes app.css knows (a class list constant).
//
// The fix for a finding is the frame's: move the class list into an
// internal/ui constant, run `make css`. A class that is deliberately not a
// stylesheet rule (a JavaScript hook) goes in cssOrphanHooks with why.
// ---------------------------------------------------------------------------

// cssOrphanHooks are class names written outside internal/ui that are NOT
// utilities and need no rule: hooks scripts or htmx select by.
var cssOrphanHooks = map[string]string{}

// cssUtilityShape is a token that could be a Tailwind utility: lower case,
// variants and arbitrary values allowed, no URL, no sentence punctuation at
// its end.
var cssUtilityShape = regexp.MustCompile(`^!?-?[a-z][a-z0-9]*([-:/][a-z0-9.%]*[a-z0-9%]|[-:/][a-z0-9]|\[[^\s]*?\]|[-:]\[[^\s]*?\])*$`)

// cssOrphanRoots are the trees the guard reads, from internal/ui.
var cssOrphanRoots = []string{"..", "../../cmd"}

// cssOrphanSkipped are the directories it does not read (relative to
// internal/): Tailwind's own (ui) and the two with stylesheets of their own.
var cssOrphanSkipped = map[string]bool{"ui": true, "pages": true, "pingcollector": true}

// cssOrphanFinding is one utility a file writes that app.css does not define.
type cssOrphanFinding struct{ file, class string }

// cssOrphans is every finding in the Go source src of file, against classes.
func cssOrphans(file, src string, classes map[string]bool) []cssOrphanFinding {
	var out []cssOrphanFinding
	seen := map[string]bool{}
	flag := func(tok string) {
		if tok == "" || classes[tok] || seen[tok] || cssOrphanHooks[tok] != "" || !cssUtilityShape.MatchString(tok) {
			return
		}
		seen[tok] = true
		out = append(out, cssOrphanFinding{file, tok})
	}
	fset := token.NewFileSet()
	var sc scanner.Scanner
	sc.Init(fset.AddFile(file, -1, len(src)), []byte(src), nil, 0)
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.STRING {
			continue
		}
		s, err := strconv.Unquote(lit)
		if err != nil {
			continue
		}
		for _, t := range cssClassTail(s) {
			flag(t)
		}
		for _, v := range cssClassAttrValues(s) {
			for _, t := range v {
				flag(t)
			}
		}
		if toks, ok := cssClassShaped(s, classes); ok {
			for _, t := range toks {
				flag(t)
			}
		}
	}
	return out
}

// cssClassAttrValues is the tokens of every class="…" value in s; a value
// the literal ends inside (concatenated on) loses its last token unless the
// literal ends in a space.
func cssClassAttrValues(s string) [][]string {
	var out [][]string
	for rest := s; ; {
		i := strings.Index(rest, `class="`)
		if i < 0 {
			return out
		}
		rest = rest[i+len(`class="`):]
		j := strings.IndexByte(rest, '"')
		v := rest
		if j >= 0 {
			v, rest = rest[:j], rest[j+1:]
		} else {
			rest = ""
		}
		toks := strings.Fields(v)
		if j < 0 && len(toks) > 0 && !strings.HasSuffix(v, " ") {
			toks = toks[:len(toks)-1]
		}
		out = append(out, toks)
	}
}

// cssClassTail is the tokens of a literal that CONTINUES a class="…" value
// opened by an earlier literal (`class="` + ui.X + ` whitespace-normal"
// data-y>`): its text before its first '"', when it starts with a space and
// every token there is a dashed utility shape; nil otherwise.
func cssClassTail(s string) []string {
	j := strings.IndexByte(s, '"')
	if !strings.HasPrefix(s, " ") || j < 0 {
		return nil
	}
	toks := strings.Fields(s[:j])
	for _, t := range toks {
		if !cssUtilityShape.MatchString(t) || !strings.ContainsAny(t, "-:") {
			return nil
		}
	}
	return toks
}

// cssClassShaped reports whether s reads as a class list (see the header),
// and its tokens.
func cssClassShaped(s string, classes map[string]bool) ([]string, bool) {
	if strings.ContainsAny(s, `"<>=`) {
		return nil, false
	}
	toks := strings.Fields(s)
	if len(toks) == 0 {
		return nil, false
	}
	dashed, known := false, 0
	for _, t := range toks {
		if !cssUtilityShape.MatchString(t) || strings.HasPrefix(t, "data-") || strings.HasPrefix(t, "aria-") || strings.HasPrefix(t, "hx-") {
			return nil, false
		}
		if strings.ContainsAny(t, "-:") {
			dashed = true
		}
		if classes[t] {
			known++
		}
	}
	return toks, dashed && 2*known >= len(toks)
}

// cssOrphanScan is every finding under the guard's roots, against app.css.
func cssOrphanScan(t *testing.T) []cssOrphanFinding {
	t.Helper()
	css, err := os.ReadFile("../../web/static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	classes := cssClasses(string(css))
	if !classes["flex"] || !classes["lg:col-span-2"] {
		t.Fatalf("the stylesheet's class set is not read (positive control: flex, lg:col-span-2): %d classes", len(classes))
	}
	var out []cssOrphanFinding
	for _, root := range cssOrphanRoots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if rel, _ := filepath.Rel("..", path); cssOrphanSkipped[rel] {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out = append(out, cssOrphans(path, string(b), classes)...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// TestNoClassIsWrittenWhereTailwindDoesNotLook: no Go file outside
// internal/ui writes a utility app.css lacks (the header).
//
// 🔴 RED on the tree before this change: the officer page frame's height
// classes, and nine more in internal/api (answers, branding, host join, the
// step-up card, the progress chart, the session-minder note, the minted
// plugin token, a draft's state pill).
func TestNoClassIsWrittenWhereTailwindDoesNotLook(t *testing.T) {
	found := cssOrphanScan(t)
	var lines []string
	for _, f := range found {
		lines = append(lines, f.file+": "+f.class)
	}
	sort.Strings(lines)
	if len(lines) > 0 {
		t.Errorf("%d class(es) written outside internal/ui that web/static/app.css does not define — move each into an internal/ui constant and run make css:\n%s",
			len(lines), strings.Join(lines, "\n"))
	}
}

// TestTheOrphanGuardSeesEachShape: the guard's reader, on fixtures, finds a
// class="…" value's missing utility (and not its cut last token), a
// concatenated tail's, a class list constant's — and nothing in prose, SQL, a
// URL or a known class.
func TestTheOrphanGuardSeesEachShape(t *testing.T) {
	classes := map[string]bool{"flex": true, "text-sm": true, "rounded-md": true}
	src := "package x\n" +
		"var a = `<p class=\"flex text-zz-orphan\">x</p>`\n" +
		"var b = `<p class=\"flex text-sm text-cut` + tone + `\">`\n" +
		"var c = `<span class=\"` + X + ` whitespace-zz-tail\" data-x>`\n" +
		"var c2 = ` from:document`\n" +
		"var d = \"rounded-md max-w-zz-const\"\n" +
		"var e = \"the read-only item is gone\"\n" +
		"var f = `SELECT id FROM officer_items WHERE kind = 'plugin.reply'`\n" +
		"var g = \"https://example.test/a-b\"\n" +
		"var h = \"flex text-sm\"\n"
	var got []string
	for _, f := range cssOrphans("x.go", src, classes) {
		got = append(got, f.class)
	}
	if want := "text-zz-orphan whitespace-zz-tail max-w-zz-const"; strings.Join(got, " ") != want {
		t.Errorf("found %q, want %q", strings.Join(got, " "), want)
	}
}
