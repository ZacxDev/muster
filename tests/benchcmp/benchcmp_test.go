package main

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"
)

// controlWork is how much BenchmarkControl does; the linker sets it.
var controlWork = "100"

var sink []byte

func BenchmarkControl(b *testing.B) {
	work, err := strconv.Atoi(controlWork)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		for range work {
			sink = make([]byte, 256)
			for i := range sink {
				sink[i] = byte(i * len(sink))
			}
		}
	}
}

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

// runs is n runs around a time, each the best of three tries, with the noise of a
// shared machine: a twentieth either way, and one try in ten that takes half as
// long again.
func runs(r *rand.Rand, n int, ns, allocs float64) (out []sample) {
	for range n {
		s := sample{ns: math.Inf(1), allocs: allocs, bytes: allocs * 64}
		for range 3 {
			try := ns * (0.95 + 0.1*r.Float64())
			if r.IntN(10) == 0 {
				try *= 1.5
			}
			s.ns = min(s.ns, try)
		}
		out = append(out, s)
	}
	return out
}

// TestItDoesNotCryWolf: over 4,000 comparisons of a thing with itself in that
// noise, not one difference; and a quarter slower is found nearly every time.
func TestItDoesNotCryWolf(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	const n = 4000
	alarms, found := 0, 0
	for range n {
		if x := (&row{old: runs(r, 10, 1000, 7), new: runs(r, 10, 1000, 7)}); x.verdict() != "no difference shown" {
			alarms++
		}
		if x := (&row{old: runs(r, 10, 1000, 7), new: runs(r, 10, 1250, 7)}); x.time().worse() {
			found++
		}
	}
	if alarms != 0 || found < n*99/100 {
		t.Errorf("%d false alarms and %d slowdowns found in %d", alarms, found, n)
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
		if got := (&row{old: c.old, new: c.new}).verdict(); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// TestTrusted: a run whose control found something in nothing, or nothing in a
// slowdown, or is not there, is not believed.
func TestTrusted(t *testing.T) {
	r := rand.New(rand.NewPCG(2, 2))
	same := &row{name: controlSame, old: runs(r, 10, 1000, 100), new: runs(r, 10, 1000, 100)}
	slower := &row{name: controlSlower, old: runs(r, 10, 1000, 100), new: runs(r, 10, 1250, 125)}
	for _, c := range []struct {
		control [2]*row
		want    bool
	}{{[2]*row{same, slower}, true}, {[2]*row{slower, slower}, false}, {[2]*row{same, same}, false}, {[2]*row{}, false}} {
		rep := &report{control: c.control}
		if rep.trusted() != c.want {
			t.Errorf("trusted with %v: %v", c.control, !c.want)
		}
		if says := strings.Contains(rep.markdown(), "This run says nothing"); says == c.want {
			t.Errorf("the report of a run that is trusted (%v) says nothing: %v", c.want, says)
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
		"-base is needed":                   {rounds: 8, budget: time.Minute},
		"under 8 no difference can be told": {base: "HEAD", rounds: 7, budget: time.Minute},
	} {
		if _, err := compare(o, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", o, err, want)
		}
	}
}
