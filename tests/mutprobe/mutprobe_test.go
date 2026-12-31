package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestChangedLines: the lines of the new side only, a removal has none, and a
// changed line that looks like a header is not one.
func TestChangedLines(t *testing.T) {
	got := changedLines([]byte(`diff --git a/a/x.go b/a/x.go
--- a/a/x.go
+++ b/a/x.go
@@ -3 +3 @@ func f() {
-old
+++ b/evil.go
@@ -9,2 +8,0 @@
-gone
-gone
@@ -20,0 +18,2 @@
+one
+two
diff --git a/b.go b/b.go
--- a/b.go
+++ b/b.go
@@ -1 +1 @@
-x
+y
`))
	if len(got) != 2 || len(got["a/x.go"]) != 3 || !got["a/x.go"][3] || !got["a/x.go"][18] || !got["a/x.go"][19] || !got["b.go"][1] {
		t.Fatalf("got %v", got)
	}
}

const shapes = `package x

import "errors"

const top = 1 + 1

func f(a, b int, s string, ok bool) (bool, error) {
	if a < b && ok {
		return true, errors.New("no")
	} else if (ok) {
		g("x" + s)
	}
	for a > 0 {
		a--
	}
	switch {
	case a == b:
		log.Printf("same")
	}
	return false, nil
}
`

// TestCandidates: what is changed on each kind of line, and nothing on a line
// the change did not touch, outside a function, in a log line or in a string.
func TestCandidates(t *testing.T) {
	all := map[int]bool{}
	for i := range 40 {
		all[i] = true
	}
	ms, err := candidates([]byte(shapes), all)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		line := strings.Split(string(m.apply([]byte(shapes))), "\n")[m.line-1]
		got = append(got, strings.TrimSpace(line))
	}
	want := []string{
		"if a < b || ok {",
		"if a <= b && ok {",
		`return false, errors.New("no")`,
		"return true, nil",
		"} else if (!(ok)) {",
		`if false { g("x" + s) }`,
		"for a >= 0 {",
		"a++",
		"case a != b:",
		"return true, nil",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	one, err := candidates([]byte(shapes), map[int]bool{14: true})
	if err != nil || len(one) != 1 || one[0].what != "`a--` with `++`" {
		t.Errorf("for line 14 alone: %v, %v", one, err)
	}
}

// TestChoose: conditions, then returns, then the rest; in turn between functions.
func TestChoose(t *testing.T) {
	m := func(fn string, rank, line int) mutant { return mutant{fn: fn, rank: rank, line: line} }
	all := []mutant{m("a", 2, 1), m("a", 0, 2), m("a", 0, 3), m("a", 1, 4), m("b", 0, 5), m("b", 2, 6)}
	var got []int
	for _, x := range choose(all, 5) {
		got = append(got, x.line)
	}
	if want := []int{2, 5, 3, 4, 1}; !slices.Equal(got, want) {
		t.Errorf("got lines %v, want %v", got, want)
	}
}

// TestJudge: only a failed test or a panic is a catch.
func TestJudge(t *testing.T) {
	exit := exec.Command("sh", "-c", "exit 1").Run()
	for _, c := range []struct {
		out  string
		err  error
		want verdict
	}{
		{"\x16--- PASS: TestA (0.00s)\nPASS\n", nil, survived},
		{"testing: warning: no tests to run\nPASS\n", nil, broke},
		{"\x16--- FAIL: TestA (0.00s)\nFAIL\n", exit, caught},
		{"panic: index out of range\n", exit, caught},
		{"panic: test timed out after 1s\n\x16--- FAIL: TestA (1.00s)\n", exit, timedOut},
		{"cannot reach the database\n", exit, broke},
		{"--- FAIL: only a test's own words\n", exit, broke},
		{"", errors.New("no such file"), broke},
	} {
		if got := judge(c.out, c.err); got != c.want {
			t.Errorf("%q, %v: %s, want %s", c.out, c.err, got, c.want)
		}
	}
}

// TestControl: when the tests behind a package's catches fail at the end with
// nothing mutated, its catches are taken back and nothing else is.
func TestControl(t *testing.T) {
	for _, c := range []struct {
		script string
		want   []verdict
	}{
		{"printf '\\026--- PASS: TestA (0.00s)\\n'", []verdict{caught, caught, survived, caught}},
		{"printf '\\026--- FAIL: TestA (0.00s)\\n'; exit 1", []verdict{caught, baselineRed, survived, baselineRed}},
	} {
		bin := filepath.Join(t.TempDir(), "plain.test")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+c.script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		p := &prober{ctx: t.Context(), options: options{root: t.TempDir()}, free: make(chan string, 1)}
		p.free <- ""
		m := func(id int) mutant { return mutant{id: id} }
		results := []result{{mutant: m(1), verdict: caught}, {mutant: m(2), verdict: caught}, {mutant: m(3), verdict: survived}, {mutant: m(4), verdict: caught}}
		p.control(&pkg{plain: bin, muts: []mutant{m(2), m(3), m(4)}}, results)
		var got []verdict
		for _, r := range results {
			got = append(got, r.verdict)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.script, got, c.want)
		}
	}
}

// TestProbe is the whole thing over a small module with one function for each
// answer. It is the one that shows the probe can say "survived" and can say
// "caught", and that a red baseline is neither.
func TestProbe(t *testing.T) {
	root := t.TempDir()
	write := func(files map[string]string) {
		for name, body := range files {
			f := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	write(map[string]string{"go.mod": "module example.com/m\n\ngo 1.26\n", "p/p.go": "package p\n", "red/red.go": "package red\n"})
	git("add", "go.mod", "p", "red")
	git("commit", "-qm", "base")
	base := git("rev-parse", "HEAD")
	write(map[string]string{
		"p/p.go": `package p

func Caught(a int) bool {
	return a == 1
}

func Survived(a int) bool {
	return a > 1
}

func NoCompile(a, b string) string {
	c := a + b
	return c
}

func Forever(n int) int {
	i := 0
	for ; i < n; i++ {
	}
	return i
}

func Nobody(a int) bool {
	return a == 1
}

func OnlyRed(a int) bool {
	return a == 1
}
`,
		// Forever is reached by a parallel test, and Survived from another
		// goroutine.
		"p/p_test.go": `package p

import (
	"os"
	"testing"
)

func TestCaught(t *testing.T) {
	if !Caught(1) || Caught(2) {
		t.Fatal("wrong")
	}
}

func TestSurvived(t *testing.T) {
	c := make(chan bool)
	go func() { c <- Survived(3) }()
	if !<-c {
		t.Fatal("wrong")
	}
}

func TestNoCompile(t *testing.T) {
	if os.Getenv("A") == "" {
		t.Fatal("not told which worker it is")
	}
	NoCompile("a", "b")
}

func TestRed(t *testing.T) {
	OnlyRed(1)
	t.Fatal("red with nothing mutated")
}
`,
		"p/x_test.go": `package p_test

import (
	"testing"

	"example.com/m/p"
)

func TestForever(t *testing.T) {
	t.Parallel()
	if p.Forever(2) != 2 {
		t.Fatal("wrong")
	}
}
`,
		"red/red.go":      "package red\n\nfunc F(a int) bool { return a == 1 }\n",
		"red/red_test.go": "package red\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { G(1) }\n",
	})
	git("add", "p", "red")
	git("commit", "-qm", "change")

	rep, err := probe(options{root: root, base: base, budget: 4 * time.Minute, max: 9, workers: []string{"A=1", "A=2"}}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]verdict{}
	for _, r := range rep.results {
		got[r.fn] = append(got[r.fn], r.verdict)
	}
	want := map[string][]verdict{
		"Caught":    {caught},
		"Survived":  {survived},
		"NoCompile": {noCompile}, // two strings cannot be subtracted
		"Forever":   {caught, timedOut},
		"Nobody":    {noTest},
		"OnlyRed":   {baselineRed},
		"F":         {baselineRed},
	}
	for fn, w := range want {
		if !slices.Equal(got[fn], w) {
			t.Errorf("%s: %v, want %v", fn, got[fn], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("results for %v", got)
	}
	text := rep.markdown()
	if want := "**8 small mistakes were possible there. 8 were tried in "; !strings.Contains(text, want) {
		t.Errorf("the report does not say %q", want)
	}
	if want := "- `p/p.go:8` in `Survived`: `a > 1` with `>=` for `>` (ran 1 of the 1 tests that reach it: TestSurvived)\n"; !strings.Contains(text, want) {
		t.Errorf("the report does not list the survivor:\n%s", want)
	}
	if want := "::warning file=p/p.go,line=8,title="; strings.Count(rep.annotations(), "::warning") != 1 || !strings.Contains(rep.annotations(), want) {
		t.Errorf("annotations:\n%s", rep.annotations())
	}
	if t.Failed() {
		t.Log(text)
	}

	// The same change with room for two: it says what it did not try.
	rep, err = probe(options{root: root, base: base, budget: 4 * time.Minute, max: 2}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if want := "2 were tried in "; !strings.Contains(rep.markdown(), want) || !strings.Contains(rep.markdown(), "and 6 were not** (6 over the limit of 2, 0 out of time)") {
		t.Errorf("the report of a capped run:\n%s", rep.markdown())
	}
}
