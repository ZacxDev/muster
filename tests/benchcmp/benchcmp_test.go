package main

import (
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMannWhitney against values worked out elsewhere: apart, the same, mixed.
func TestMannWhitney(t *testing.T) {
	ten := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	for _, c := range []struct {
		name string
		a, b []float64
		want float64
	}{
		{"apart", ten, []float64{11, 12, 13, 14, 15, 16, 17, 18, 19, 20}, 0.000183},
		{"itself", ten, ten, 1},
		{"all one value", []float64{3, 3, 3}, []float64{3, 3, 3}, 1},
		{"mixed", []float64{1, 3, 5, 7}, []float64{2, 4, 6, 8}, 0.6650},
	} {
		if got := mannWhitney(c.a, c.b); math.Abs(got-c.want) > 0.0005 {
			t.Errorf("%s: %.6f, want %.6f", c.name, got, c.want)
		}
	}
}

// runs is n runs around a time, with the noise of a shared machine: a twentieth
// either way, and one run in slow that takes half as long again.
func runs(r *rand.Rand, n int, ns, allocs float64, slow int) (out []sample) {
	for range n {
		s := sample{ns: ns * (0.95 + 0.1*r.Float64()), allocs: allocs, bytes: allocs * 64}
		if r.IntN(slow) == 0 {
			s.ns *= 1.5
		}
		out = append(out, s)
	}
	return out
}

// TestItDoesNotCryWolf, with the runs of one comparison in CI: over 4,000
// comparisons of a thing with itself, at most two differences on a machine where
// one run in seven is slow, and none where one in twenty is. A quarter slower is
// found nine times in ten on the first and nearly always on the second.
func TestItDoesNotCryWolf(t *testing.T) {
	const n = 4000
	for _, c := range []struct{ slow, alarms, found int }{{7, 2, n * 90 / 100}, {20, 0, n * 99 / 100}} {
		r := rand.New(rand.NewPCG(1, 1))
		alarms, found := 0, 0
		for range n {
			if x := (&row{old: runs(r, 20, 1000, 7, c.slow), new: runs(r, 20, 1000, 7, c.slow)}); x.verdict(true) != "no difference shown" {
				alarms++
			}
			if x := (&row{old: runs(r, 20, 1000, 7, c.slow), new: runs(r, 20, 1250, 7, c.slow)}); x.time().worse() {
				found++
			}
		}
		t.Logf("one slow run in %d: %d false alarms, %d of %d slowdowns found", c.slow, alarms, found, n)
		if alarms > c.alarms || found < c.found {
			t.Errorf("one slow run in %d: %d false alarms, want at most %d; %d slowdowns found of %d, want at least %d", c.slow, alarms, c.alarms, found, n, c.found)
		}
	}
}

// TestWhatCounts: one more allocation counts, a time under the bar does not
// however sure it is, faster is not worse, and too few runs say nothing.
func TestWhatCounts(t *testing.T) {
	flat := func(n int, ns, allocs float64) (out []sample) {
		for i := range n {
			out = append(out, sample{ns: ns + float64(i)/100, allocs: allocs, bytes: 1000})
		}
		return out
	}
	for _, c := range []struct {
		name     string
		old, new []sample
		want     string
	}{
		{"one more allocation of 20", flat(10, 100, 20), flat(10, 100, 21), "**worse: allocations**"},
		{"the first allocation", flat(10, 100, 0), flat(10, 100, 1), "**worse: allocations**"},
		{"9% slower", flat(10, 100, 1), flat(10, 109, 1), "no difference shown"},
		{"11% slower", flat(10, 100, 1), flat(10, 111, 1), "**worse: time**"},
		{"faster, more allocations", flat(10, 100, 1), flat(10, 50, 2), "**worse: allocations**; better: time"},
		{"7 runs", flat(7, 100, 1), flat(7, 200, 2), "no difference shown"},
		{"8 runs", flat(8, 100, 1), flat(8, 200, 1), "**worse: time**"},
	} {
		if got := (&row{old: c.old, new: c.new}).verdict(true); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestTheControlsAreBelieved: when a control goes wrong in what is counted the
// run says nothing; when only its time does, no time of the run counts, the rest
// does, and a benchmark that got slower is not called worse.
func TestTheControlsAreBelieved(t *testing.T) {
	at := func(ns, allocs float64) (out []sample) {
		for range 10 {
			out = append(out, sample{ns: ns, allocs: allocs, bytes: allocs * 10})
		}
		return out
	}
	is := func(old, new []sample) *row { return &row{old: old, new: new} }
	same, slower := is(at(100, 100), at(100, 100)), is(at(100, 100), at(125, 125))
	for _, c := range []struct {
		name           string
		control        [2]*row
		trusted, timed bool
		says           string
	}{
		{"as they must be", [2]*row{same, slower}, true, true, "**1 of 1 got worse**"},
		{"a difference in nothing", [2]*row{slower, slower}, false, false, "**This run says nothing"},
		{"nothing in a difference", [2]*row{same, same}, false, false, "**This run says nothing"},
		{"not there", [2]*row{}, false, false, "**This run says nothing"},
		{"the slowdown not timed", [2]*row{same, is(at(100, 100), at(100, 125))}, true, false, "**No time below counts"},
		{"a time in nothing", [2]*row{is(at(100, 100), at(150, 100)), slower}, true, false, "**0 of 1 got worse**"},
	} {
		rep := &report{rounds: 10, control: c.control, rows: []*row{is(at(100, 1), at(200, 1))}}
		if rep.trusted() != c.trusted || rep.timed() != c.timed {
			t.Errorf("%s: trusted %v and timed %v, want %v and %v", c.name, rep.trusted(), rep.timed(), c.trusted, c.timed)
		}
		if !strings.Contains(rep.markdown(), c.says) {
			t.Errorf("%s: the report does not say %q:\n%s", c.name, c.says, rep.markdown())
		}
	}
}

// TestReport: the lines a person reads.
func TestReport(t *testing.T) {
	at := func(ns, allocs float64) (out []sample) {
		for range 10 {
			out = append(out, sample{ns: ns, allocs: allocs, bytes: allocs * 10})
		}
		return out
	}
	rep := &report{base: "0123456789abcdef", rounds: 10, rows: []*row{
		{name: "BenchmarkA", what: "opening", old: at(2e6, 10), new: at(3e6, 10)},
		{name: "BenchmarkB", what: "closing", old: at(1500, 0), new: at(1500, 3)},
		{name: "BenchmarkC", what: "neither", old: at(15, 1), new: at(15, 1)},
	}, control: [2]*row{
		{name: controlSame, old: at(100, 10), new: at(100, 10)},
		{name: controlSlower, old: at(100, 10), new: at(125, 12)},
	}}
	text := rep.markdown()
	for _, want := range []string{
		"**2 of 3 got worse** against 0123456789ab. 10 runs of each side",
		"| `BenchmarkA` (opening) | 2.00 ms | 3.00 ms | +50.0% | 0.0% | 10 to 10 | +0.0% | **worse: time** |\n",
		"| `BenchmarkB` (closing) | 1.50 µs | 1.50 µs | +0.0% | 0.0% | 0 to 3 | from none | **worse: allocations, memory** |\n",
		"| `BenchmarkC` (neither) | 15.0 ns | 15.0 ns | +0.0% | 0.0% | 1 to 1 | +0.0% | no difference shown |\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the report lacks\n%s\nit is\n%s", want, text)
		}
	}
	want := "::warning title=A benchmark got worse::BenchmarkA: time +50.0%25, allocations 10 to 10, memory +0.0%25\n" +
		"::warning title=A benchmark got worse::BenchmarkB: time +0.0%25, allocations 0 to 3, memory from none\n"
	if got := rep.annotations(); got != want {
		t.Errorf("annotations\n%s\nwant\n%s", got, want)
	}
}

// small is a module with package p at two commits; it returns its root and the
// first of them.
func small(t *testing.T, before, after map[string]string) (root, base string) {
	t.Helper()
	root = t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(files map[string]string) string {
		for name, body := range files {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			git("add", name)
		}
		git("commit", "-qm", "x", "--allow-empty")
		return git("rev-parse", "HEAD")
	}
	git("init", "-q")
	own, err := os.ReadFile("control_test.go")
	if err != nil {
		t.Fatal(err)
	}
	before = maps.Clone(before)
	before["go.mod"] = "module example.com/m\n\ngo 1.26\n"
	before[controlDir+"/control_test.go"] = string(own)
	base = commit(before)
	commit(after)
	return root, base
}

const subs = `package p

import "testing"

func BenchmarkA(b *testing.B) {
	for _, name := range names {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				Work()
			}
		})
	}
}
`

func work(names string, n string) string {
	return "package p\n\nvar names = []string{" + names + "}\n\nvar sink []byte\n\nfunc Work() {\n\tfor range " + n + " {\n\t\tsink = make([]byte, 64)\n\t}\n}\n"
}

// TestWhatIsNotCompared: the same program is not run at all; a benchmark that
// was renamed is said to be there on one side and never to be no different; and
// one whose tests changed too is shown and not counted, nor warned of.
//
// The budget is longer than any test run may take, so how long the builds need on
// this machine decides nothing: only go test's own -timeout can end it.
func TestWhatIsNotCompared(t *testing.T) {
	o := options{rounds: 8, benchtime: time.Millisecond, budget: 24 * time.Hour}
	list := []bench{{"p", "^BenchmarkA$", "work"}}
	run := func(before, after map[string]string) *report {
		t.Helper()
		o.root, o.base = small(t, before, after)
		rep, err := compare(o, list)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	files := func(names, n string) map[string]string {
		return map[string]string{"p/p.go": work(names, n), "p/p_test.go": subs}
	}

	rep := run(files(`"x"`, "10"), nil)
	if text := rep.markdown(); rep.rounds != 0 || !strings.Contains(text, "**Nothing to compare**") || !strings.Contains(text, "`p` is the same program on both sides") {
		t.Errorf("the same program ran %d rounds:\n%s", rep.rounds, text)
	}

	rep = run(files(`"x", "old"`, "10"), map[string]string{"p/p.go": work(`"x", "new"`, "20")})
	text := rep.markdown()
	for _, want := range []string{"**1 of 1 got worse**", "- `BenchmarkA/old` was there only before", "- `BenchmarkA/new` was there only after"} {
		if !strings.Contains(text, want) {
			t.Errorf("a renamed benchmark: the report lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "| `BenchmarkA/old`") || strings.Contains(text, "| `BenchmarkA/new`") {
		t.Errorf("a benchmark measured on one side has a row:\n%s", text)
	}

	// Not the file that holds the benchmark, but one it could use.
	rep = run(files(`"x"`, "10"), map[string]string{"p/p.go": work(`"x"`, "20"), "p/help_test.go": "package p\n"})
	text = rep.markdown()
	if !strings.Contains(text, "**0 of 0 got worse**") || !strings.Contains(text, "Tests of `p` changed too") ||
		!strings.Contains(text, "not counted: its tests changed too |") || rep.annotations() != "" {
		t.Errorf("a benchmark whose tests changed:\n%s%s", text, rep.annotations())
	}
}

func TestParse(t *testing.T) {
	got, order := parse([]byte(`goos: linux
BenchmarkA/held-4         	     100	   1234.5 ns/op	     640 B/op	       7 allocs/op
BenchmarkA/held-4         	     100	   1200 ns/op	     641 B/op	       7 allocs/op
BenchmarkB-4   	 2	 5e+06 ns/op	 812.10 MB/s	 10 B/op	 0 allocs/op
PASS
`))
	if len(order) != 2 || got["BenchmarkA/held"] != (sample{1200, 640, 7}) || got["BenchmarkB"] != (sample{5e6, 10, 0}) {
		t.Errorf("got %v in %v", got, order)
	}
}

// TestEveryListedBenchmarkIsThere: a benchmark renamed away would leave the
// comparison without a word on the next pull request.
func TestEveryListedBenchmarkIsThere(t *testing.T) {
	for _, b := range benches {
		if defines("../..", b) == "" {
			t.Errorf("no %s in %s", b.pattern, b.dir)
		}
	}
	if defines("../..", bench{dir: "internal/ui", pattern: "^BenchmarkThatIsNot$"}) != "" {
		t.Error("control: found a benchmark that is not there")
	}
}

// TestWhatCannotBeComparedIsRefused before anything is built.
func TestWhatCannotBeComparedIsRefused(t *testing.T) {
	for want, o := range map[string]options{
		"-base is needed":       {rounds: 8, budget: time.Minute},
		"at least 8 are needed": {base: "HEAD", rounds: 7, budget: time.Minute},
	} {
		if _, err := compare(o, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", o, err, want)
		}
	}
}
