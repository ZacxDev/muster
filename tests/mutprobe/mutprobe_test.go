package main

import (
	"errors"
	"maps"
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
		"if a >= b && ok {",
		`return false, errors.New("no")`,
		"return true, nil",
		"} else if (!(ok)) {",
		`if false { g("x" + s) }`,
		"for a <= 0 {",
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
		{"\x16--- PASS: TestB (0.00s)\n", nil, broke}, // and TestA?
		{"testing: warning: no tests to run\nPASS\n", nil, broke},
		{"\x16--- SKIP: TestA (0.00s)\nPASS\n", nil, broke},
		{"\x16--- FAIL: TestA (0.00s)\nFAIL\n", exit, caught},
		{"panic: index out of range\n", exit, caught},
		{"panic: test timed out after 1s\n\x16--- FAIL: TestA (1.00s)\n", exit, timedOut},
		{"cannot reach the database\n", exit, broke},
		{"--- FAIL: only a test's own words\n", exit, broke},
		{"", errors.New("no such file"), broke},
	} {
		if got := judge(c.out, c.err, []string{"TestA"}); got != c.want {
			t.Errorf("%q, %v: %s, want %s", c.out, c.err, got, c.want)
		}
	}
}

// module is a small Go module in git with one commit, change, on top of an empty
// package p. It returns its root and the commit to compare with.
func module(t *testing.T, change map[string]string) (root, base string) {
	t.Helper()
	root = t.TempDir()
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
	write(map[string]string{"go.mod": "module example.com/m\n\ngo 1.26\n", "p/p.go": "package p\n"})
	git("add", "go.mod", "p")
	git("commit", "-qm", "base")
	base = git("rev-parse", "HEAD")
	write(change)
	for name := range change {
		git("add", name)
	}
	git("commit", "-qm", "change")
	return root, base
}

// TestWhatAMutationLeavesBehind: the tests share a store that outlives them, as
// a worker's database does. A mutation that leaves something in it must not make
// the next one look caught, and after a panic the store is made anew even though
// the tests that panicked would pass again.
func TestWhatAMutationLeavesBehind(t *testing.T) {
	root, base := module(t, map[string]string{
		"p/p.go": `package p

import "os"

func Leaves(done bool) {
	if done {
		os.Remove(os.Getenv("STORE") + "/one")
	}
}

func NextToLeaves(a int) bool { return a == 1 }

func Panics(a int) {
	if a != 1 {
		panic("no")
	}
}

func AfterPanics(a int) bool { return a == 1 }

func LeavesQuietly(done bool) {
	if done {
		os.Remove(os.Getenv("STORE") + "/four")
	}
}

func NextToQuietly(a int) bool { return a == 1 }
`,
		"p/p_test.go": `package p

import (
	"os"
	"testing"
)

func put(t *testing.T, name string) {
	if err := os.WriteFile(os.Getenv("STORE")+"/"+name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOne(t *testing.T) {
	if _, err := os.Stat(os.Getenv("STORE") + "/one"); err == nil {
		t.Fatal("something was left behind")
	}
	put(t, "one")
	NextToLeaves(1)
	Leaves(true)
}

func TestTwo(t *testing.T) {
	_, before := os.Stat(os.Getenv("STORE") + "/two")
	put(t, "two")
	Panics(1)
	if before != nil {
		os.Remove(os.Getenv("STORE") + "/two")
	}
}

func TestThree(t *testing.T) {
	if _, err := os.Stat(os.Getenv("STORE") + "/two"); err == nil {
		t.Fatal("something was left behind")
	}
	AfterPanics(1)
}

// It clears away what it trips over.
func TestFour(t *testing.T) {
	if os.Remove(os.Getenv("STORE")+"/four") == nil {
		t.Fatal("something was left behind")
	}
	put(t, "four")
	NextToQuietly(1)
	LeavesQuietly(true)
}
`,
	})
	store := t.TempDir()
	reset := filepath.Join(t.TempDir(), "reset")
	if err := os.WriteFile(reset, []byte("#!/bin/sh\nrm -f \"$STORE\"/one \"$STORE\"/two\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	o := options{root: root, base: base, budget: 4 * time.Minute, max: 6, workers: []string{"STORE=" + store}, reset: []string{reset}}
	rep, err := probe(o, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]verdict{}
	for _, r := range rep.results {
		got[r.fn] = r.verdict
	}
	want := map[string]verdict{"Leaves": survived, "NextToLeaves": baselineRed, "Panics": caught, "AfterPanics": survived,
		"LeavesQuietly": survived, "NextToQuietly": flaky}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	o.reset = []string{"false"}
	if _, err := probe(o, os.Stderr); err == nil || !strings.Contains(err.Error(), "could not be reset") {
		t.Errorf("with a reset that fails: %v", err)
	}
}

// TestProbe is the whole thing over a small module with one function for each
// answer. It is the one that shows the probe can say "survived" and can say
// "caught", and that a red baseline is neither.
func TestProbe(t *testing.T) {
	root, base := module(t, map[string]string{
		"p/p.go": `package p

import "os"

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
	for i != n {
		i++
	}
	return i
}

func Nobody(a int) bool {
	return a == 1
}

func OnlyRed(a int) bool {
	return a == 1
}

func ElseIf(a int) int {
	if a == 1 {
		return a
	} else if a == 2 {
		return a
	}
	return a
}

func Right(a, b int) bool {
	return a == 1 && b == 1
}

func Case(a int) int {
	switch {
	case a == 1:
		return a
	case a == 2:
		return a
	}
	return a
}

func Skips(a int) bool {
	return a == 1
}

func SubSkips(a int) bool {
	return a == 1
}

func Exits(a, b int) {
	if a == 1 && b != 1 {
		os.Exit(0)
	}
}

func Post(n int) {
	for i := 0; i != n; i++ {
		return
	}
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
	<-c
}

// Each reaches the first condition and not the second.
func TestFirstOnly(t *testing.T) {
	ElseIf(1)
	Case(1)
	Post(1)
	if Right(2, 1) {
		t.Fatal("wrong")
	}
}

func TestSkips(t *testing.T) {
	if !Skips(1) {
		t.Skip("not here")
	}
}

func TestExits(t *testing.T) { Exits(2, 1) }

func TestExitsToo(t *testing.T) { Exits(1, 1) }

func TestSubSkips(t *testing.T) {
	t.Run("part", func(t *testing.T) {
		if !SubSkips(1) {
			t.Skip("not here")
		}
	})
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

	rep, err := probe(options{root: root, base: base, budget: 4 * time.Minute, max: 30, workers: []string{"A=1", "A=2"}}, os.Stderr)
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
		"ElseIf":    {survived, noTest},
		"Right":     {caught, caught, noTest},
		"Case":      {survived, noTest},
		"Skips":     {broke},                            // its only test skips then, which is not a pass
		"SubSkips":  {broke},                            // passes, but the part that looked at it did not run
		"Exits":     {caught, survived, caught, noTest}, // ending early with a 0 is not passing
		"Post":      {survived},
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
	if want := "**22 small mistakes were possible there. 22 were tried in "; !strings.Contains(text, want) {
		t.Errorf("the report does not say %q", want)
	}
	if want := "- `p/p.go:10` in `Survived`: `a > 1` with `<=` for `>` (ran 1 of the 1 tests that reach it: TestSurvived)\n"; !strings.Contains(text, want) {
		t.Errorf("the report does not list the survivor:\n%s", want)
	}
	if want := "::warning file=p/p.go,line=10,title="; strings.Count(rep.annotations(), "::warning") != 5 || !strings.Contains(rep.annotations(), want) {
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
	if want := "2 were tried in "; !strings.Contains(rep.markdown(), want) || !strings.Contains(rep.markdown(), "and 20 were not** (20 over the limit of 2, 0 out of time)") {
		t.Errorf("the report of a capped run:\n%s", rep.markdown())
	}
}
