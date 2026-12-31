package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// WHAT COUNTS AS A DIFFERENCE. Two things must both hold: the two sets of runs
// hardly mix (chance would part them so in fewer than one in two hundred
// comparisons of a thing with itself: the Mann-Whitney test), and the middle run
// moved by enough to care about. Time on a shared machine is noisy, so its bar is
// high. Allocations are counted, not timed, and hardly vary, so theirs is low.
const (
	minRounds = 8 // 7 can reach maxChance, but only if no two runs overlap: one to spare
	maxChance = 0.005

	timeBar  = 0.10
	allocBar = 0.01
	bytesBar = 0.05
)

type finding struct {
	old, new float64 // the middle run of each side
	change   float64 // new against old: 0.1 is 10% more
	chance   float64
	spread   float64 // of the noisier side: the middle half of its runs, against its middle
	differs  bool
}

func (f finding) worse() bool  { return f.differs && f.change > 0 }
func (f finding) better() bool { return f.differs && f.change < 0 }

func look(old, new []sample, of func(sample) float64, bar float64) finding {
	a, b := make([]float64, len(old)), make([]float64, len(new))
	for i, s := range old {
		a[i] = of(s)
	}
	for i, s := range new {
		b[i] = of(s)
	}
	f := finding{old: quantile(a, .5), new: quantile(b, .5), chance: mannWhitney(a, b)}
	switch {
	case f.old > 0:
		f.change = f.new/f.old - 1
	case f.new > 0:
		f.change = math.Inf(1) // from none to some
	}
	for _, x := range [][]float64{a, b} {
		if m := quantile(x, .5); m > 0 {
			f.spread = max(f.spread, (quantile(x, .75)-quantile(x, .25))/m)
		}
	}
	f.differs = min(len(a), len(b)) >= minRounds && f.chance < maxChance && math.Abs(f.change) >= bar
	return f
}

func (r *row) time() finding {
	return look(r.old, r.new, func(s sample) float64 { return s.ns }, timeBar)
}
func (r *row) allocs() finding {
	return look(r.old, r.new, func(s sample) float64 { return s.allocs }, allocBar)
}
func (r *row) bytes() finding {
	return look(r.old, r.new, func(s sample) float64 { return s.bytes }, bytesBar)
}

func quantile(x []float64, q float64) float64 {
	if len(x) == 0 {
		return 0
	}
	x = slices.Sorted(slices.Values(x))
	at := q * float64(len(x)-1)
	lo := int(at)
	hi := min(lo+1, len(x)-1)
	return x[lo] + (x[hi]-x[lo])*(at-float64(lo))
}

// mannWhitney is the chance, both ways, of two samples of one thing lying as far
// apart as a and b do: the normal approximation, corrected for ties.
func mannWhitney(a, b []float64) float64 {
	n, m := float64(len(a)), float64(len(b))
	if n == 0 || m == 0 {
		return 1
	}
	var u, ties float64
	for _, x := range a {
		for _, y := range b {
			switch {
			case x > y:
				u++
			case x == y:
				u += .5
			}
		}
	}
	count := map[float64]float64{}
	for _, x := range slices.Concat(a, b) {
		count[x]++
	}
	for _, t := range count {
		ties += t*t*t - t
	}
	sd := math.Sqrt(n * m / 12 * (n + m + 1 - ties/((n+m)*(n+m-1))))
	if sd == 0 {
		return 1 // every run the same
	}
	z := max(0, math.Abs(u-n*m/2)-.5) / sd
	return math.Erfc(z / math.Sqrt2)
}

// trusted says that both controls came out as they must in what is counted. No
// machine is an excuse there: if it is false, this program is broken.
func (r *report) trusted() bool {
	same, slower := r.control[0], r.control[1]
	return same != nil && slower != nil && !same.allocs().differs && !same.bytes().differs && slower.allocs().worse() && slower.bytes().worse()
}

// timed says the same of time. A machine that other work kept interrupting can
// make it false, and then no time of the run is believed.
func (r *report) timed() bool {
	return r.trusted() && !r.control[0].time().differs && r.control[1].time().worse()
}

// verdict is what became of the benchmark, without its time unless timed.
func (r *row) verdict(timed bool) string {
	if r.unsure {
		return "not counted: its tests changed too"
	}
	var worse, better []string
	for _, x := range []struct {
		f    finding
		name string
	}{{r.time(), "time"}, {r.allocs(), "allocations"}, {r.bytes(), "memory"}} {
		if x.name == "time" && !timed {
			continue
		}
		if x.f.worse() {
			worse = append(worse, x.name)
		}
		if x.f.better() {
			better = append(better, x.name)
		}
	}
	var out []string
	if len(worse) > 0 {
		out = append(out, "**worse: "+strings.Join(worse, ", ")+"**")
	}
	if len(better) > 0 {
		out = append(out, "better: "+strings.Join(better, ", "))
	}
	if len(out) == 0 {
		return "no difference shown"
	}
	return strings.Join(out, "; ")
}

func (f finding) percent() string {
	if math.IsInf(f.change, 1) {
		return "from none"
	}
	return fmt.Sprintf("%+.1f%%", 100*f.change)
}

func (r *report) markdown() string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p("## Benchmarks, before and after (advisory)\n")
	if r.rounds == 0 {
		p("**Nothing to compare** against %.12s.\n", r.base)
		for _, x := range r.notes {
			p("- %s", x)
		}
		return b.String()
	}
	n, of := 0, 0
	for _, x := range r.rows {
		if !x.unsure {
			of++
		}
		if strings.HasPrefix(x.verdict(r.timed()), "**worse") {
			n++
		}
	}
	if r.trusted() {
		p("**%d of %d got worse** against %.12s. %d runs of each side, in turn, in %s.", n, of, r.base, r.rounds, r.took.Round(time.Second))
	} else {
		p("**This run says nothing: its own controls went wrong.** Against %.12s, %d runs of each side, in %s.", r.base, r.rounds, r.took.Round(time.Second))
	}
	if r.trusted() && !r.timed() {
		p("**No time below counts: the machine was too noisy to time even the controls.** Allocations and memory do count.")
	}
	p("\n| benchmark | time before | time after | change | spread | allocations | memory | |")
	p("|---|---|---|---|---|---|---|---|")
	for _, x := range append(slices.Clone(r.rows), r.control[:]...) {
		if x == nil {
			continue
		}
		t, a, m := x.time(), x.allocs(), x.bytes()
		name := x.name
		if x.what != "" {
			name = "`" + x.name + "` (" + x.what + ")"
		}
		p("| %s | %s | %s | %s | %.1f%% | %.0f to %.0f | %s | %s |", name, duration(t.old), duration(t.new), t.percent(), 100*t.spread, a.old, a.new, m.percent(), x.verdict(r.timed()))
	}
	p("\nWorse means the runs hardly mix and the middle one moved by at least %.0f%% in time, %.0f%% in allocations or %.0f%% in memory. "+
		"Spread is how far apart the middle half of one side's runs lie: a change smaller than that does not show here.\n", 100*timeBar, 100*allocBar, 100*bytesBar)
	for _, x := range r.notes {
		p("- %s", x)
	}
	return b.String()
}

func duration(ns float64) string {
	switch {
	case ns >= 1e6:
		return fmt.Sprintf("%.2f ms", ns/1e6)
	case ns >= 1e3:
		return fmt.Sprintf("%.2f µs", ns/1e3)
	}
	return fmt.Sprintf("%.1f ns", ns)
}

func (r *report) annotations() string {
	var b strings.Builder
	for _, x := range r.rows {
		if v := x.verdict(r.timed()); strings.HasPrefix(v, "**worse") {
			t, a, m := x.time(), x.allocs(), x.bytes()
			fmt.Fprintf(&b, "::warning title=A benchmark got worse::%s: time %s, allocations %.0f to %.0f, memory %s\n", x.name,
				strings.ReplaceAll(t.percent(), "%", "%25"), a.old, a.new, strings.ReplaceAll(m.percent(), "%", "%25"))
		}
	}
	return b.String()
}
