// Command benchcmp asks whether a change made something slower. It builds a few
// benchmarks at two commits and runs them in turn on one machine: one run of
// the old, one of the new, then the new first, and so on, so that whatever the
// machine does meanwhile happens to both.
//
//	go run ./tests/benchcmp -base <commit> [-rounds 20] [-benchtime 50ms]
//	    [-budget 9m] [-summary FILE] [-annotate]
//
// Every run also measures itself: one benchmark against itself, where it must
// find nothing, and against a copy that does a quarter more work, where it must
// find that. If that goes wrong in the time, no time of the run counts. If it goes
// wrong in the allocations, it says so and exits 1. Otherwise it exits 0 whatever
// it found: it reports and never judges. docs/testing.md, "Changes that
// make something slower", says how to read it.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// bench is one benchmark that is compared: a -test.bench pattern of a package.
type bench struct {
	dir, pattern string
	what         string
}

// benches is what is compared. Each is work a person waits for, needs no
// database, and takes well under a second.
var benches = []bench{
	{"internal/cctranscript", "^BenchmarkBackfill$", "a session's view opened: the end of a long transcript is read"},
	{"internal/mirrorhost", "^BenchmarkRedactBackfill$", "the same window, secrets taken out"},
	{"internal/ui", "^BenchmarkMarkdownSnippet$", "one card of the board with a long text"},
	{"internal/searchrank", "^BenchmarkTierLongQuery$", "one label against a very long search"},
	{"internal/api", "^BenchmarkTheChiefsSlotRead$", "the cards under the chief's chat"},
	{"internal/api", "^BenchmarkFleetReportArcs$/^(tool|mail)$/^200$", "the report of 200 sessions"},
	{"internal/api", "^BenchmarkFleetArcRows$/^200$", "the list of 200 sessions"},
}

// The control is a benchmark of this package, whose work the linker sets.
const (
	controlDir     = "tests/benchcmp"
	controlPattern = "^BenchmarkControl$"
	controlSame    = "control: the same program twice"
	controlSlower  = "control: a copy that does 25% more"
)

func main() {
	var o options
	flag.StringVar(&o.root, "C", ".", "the module's root")
	flag.StringVar(&o.base, "base", "", "the commit the change is compared with")
	flag.IntVar(&o.rounds, "rounds", 20, "runs of each side of each benchmark")
	flag.DurationVar(&o.benchtime, "benchtime", 50*time.Millisecond, "how long each of the two tries of a run measures")
	flag.DurationVar(&o.budget, "budget", 9*time.Minute, "stop after this long")
	summary := flag.String("summary", "", "append the report to this file")
	annotate := flag.Bool("annotate", false, "print a GitHub warning for each benchmark that got worse")
	flag.Parse()
	rep, err := compare(o, benches)
	if err != nil {
		fmt.Fprintln(os.Stderr, "benchcmp:", err)
		os.Exit(1)
	}
	text := rep.markdown()
	fmt.Print(text)
	if *annotate && rep.trusted() {
		fmt.Print(rep.annotations())
	}
	if *summary != "" {
		f, err := os.OpenFile(*summary, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = f.WriteString(text)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "benchcmp:", err)
			os.Exit(1)
		}
	}
	if rep.rounds > 0 && !rep.trusted() {
		os.Exit(1)
	}
}

type options struct {
	root, base string
	rounds     int
	benchtime  time.Duration
	budget     time.Duration
}

// sample is one line a benchmark printed.
type sample struct{ ns, bytes, allocs float64 }

// row is one benchmark (or one sub-benchmark) with the samples of both sides.
type row struct {
	name, what string
	old, new   []sample
	// unsure: the tests of its package changed too, so the two sides may not
	// measure the same thing.
	unsure bool
}

type report struct {
	base    string
	rounds  int
	rows    []*row
	notes   []string
	control [2]*row
	took    time.Duration
}

// side is one benchmark's program at one commit.
type side struct{ bin, dir string }

type pair struct {
	bench
	old, new side
	unsure   bool
	rename   string // the control's rows are named by hand
}

func compare(o options, list []bench) (*report, error) {
	start := time.Now()
	if o.base == "" {
		return nil, errors.New("-base is needed")
	}
	if o.rounds < minRounds {
		return nil, fmt.Errorf("-rounds %d: at least %d are needed to tell a difference from noise", o.rounds, minRounds)
	}
	root, err := filepath.Abs(o.root)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "benchcmp")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(context.Background(), o.budget)
	defer cancel()

	old := filepath.Join(tmp, "old")
	if err := checkout(ctx, root, o.base, old); err != nil {
		return nil, err
	}
	diff, err := output(ctx, root, "git", "diff", "--name-only", "--no-renames", o.base, "HEAD", "--", "*_test.go")
	if err != nil {
		return nil, err
	}
	rep := &report{base: o.base}
	var pairs []pair
	built := map[string][2]string{}
	same, unsure := map[string]bool{}, map[string]bool{}
	for _, f := range strings.Fields(string(diff)) {
		unsure[path.Dir(f)] = true
	}
	for _, b := range list {
		inOld, inNew := defines(old, b), defines(root, b)
		switch {
		case inNew == "" && inOld == "":
			return nil, fmt.Errorf("no %s in %s at either commit: take it off the list", b.pattern, b.dir)
		case inNew == "":
			rep.notes = append(rep.notes, fmt.Sprintf("`%s` of `%s` is gone: nothing watches %s now", b.pattern, b.dir, b.what))
			continue
		case inOld == "":
			rep.notes = append(rep.notes, fmt.Sprintf("`%s` of `%s` is new: there is nothing to compare it with yet", b.pattern, b.dir))
			continue
		}
		bins, ok := built[b.dir]
		if !ok {
			for i, tree := range []string{old, root} {
				bins[i] = filepath.Join(tmp, fmt.Sprintf("%d-%d.test", len(built), i))
				if err := build(ctx, tree, b.dir, bins[i], ""); err != nil {
					return nil, err
				}
			}
			built[b.dir] = bins
			if same[b.dir], err = identical(bins[0], bins[1]); err != nil {
				return nil, err
			}
			switch {
			case same[b.dir]:
				rep.notes = append(rep.notes, fmt.Sprintf("`%s` is the same program on both sides, so it was not run", b.dir))
			case unsure[b.dir]:
				rep.notes = append(rep.notes, fmt.Sprintf("Tests of `%s` changed too, so the two sides may not measure the same thing: its rows are not counted", b.dir))
			}
		}
		if same[b.dir] {
			continue
		}
		pairs = append(pairs, pair{bench: b, unsure: unsure[b.dir], old: side{bins[0], filepath.Join(old, b.dir)}, new: side{bins[1], filepath.Join(root, b.dir)}})
	}
	if len(pairs) == 0 {
		rep.took = time.Since(start)
		return rep, nil
	}
	for i, c := range []struct{ name, work string }{{controlSame, "100"}, {controlSlower, "125"}} {
		var bins [2]string
		for j, work := range []string{"100", c.work} {
			bins[j] = filepath.Join(tmp, fmt.Sprintf("control%d-%d.test", i, j))
			if err := build(ctx, root, controlDir, bins[j], work); err != nil {
				return nil, err
			}
		}
		dir := filepath.Join(root, controlDir)
		pairs = append(pairs, pair{bench: bench{controlDir, controlPattern, ""}, old: side{bins[0], dir}, new: side{bins[1], dir}, rename: c.name})
	}

	rows := map[string]*row{}
	var round time.Duration
	for n := range o.rounds {
		began := time.Now()
		// Not started when it would not end in time: every row keeps as many runs
		// of the one side as of the other.
		if left := o.budget - time.Since(start); left < round*5/4 {
			break
		}
		for _, p := range pairs {
			for turn := range 2 {
				s, isNew := p.old, false
				if turn != n%2 {
					s, isNew = p.new, true
				}
				got, order, err := p.run(ctx, s, o.benchtime)
				if err != nil {
					return nil, err
				}
				for _, name := range order {
					r := rows[name]
					if r == nil {
						r = &row{name: name, what: p.what, unsure: p.unsure}
						rows[name] = r
						switch name {
						case controlSame:
							rep.control[0] = r
						case controlSlower:
							rep.control[1] = r
						default:
							rep.rows = append(rep.rows, r)
						}
					}
					if isNew {
						r.new = append(r.new, got[name])
					} else {
						r.old = append(r.old, got[name])
					}
				}
			}
		}
		round = max(round, time.Since(began))
		rep.rounds++
	}
	if rep.rounds < minRounds {
		return nil, fmt.Errorf("only %d of %d rounds fit in %s, and %d are needed to say anything", rep.rounds, o.rounds, o.budget, minRounds)
	}
	rep.oneSided()
	rep.took = time.Since(start)
	for _, r := range rep.control {
		if r != nil {
			fmt.Fprintf(os.Stderr, "%s: every run in turn, µs: before%s, after%s; chance %.2g\n", r.name, series(r.old), series(r.new), r.time().chance)
		}
	}
	return rep, nil
}

// oneSided takes out what was measured on one side only, a sub-benchmark that is
// new, gone or renamed, and says so.
func (r *report) oneSided() {
	r.rows = slices.DeleteFunc(r.rows, func(x *row) bool {
		if len(x.old) > 0 && len(x.new) > 0 {
			return false
		}
		when := "after"
		if len(x.new) == 0 {
			when = "before"
		}
		r.notes = append(r.notes, fmt.Sprintf("`%s` was there only %s the change: there is nothing to compare it with", x.name, when))
		return true
	})
}

func series(l []sample) string {
	var b strings.Builder
	for _, s := range l {
		fmt.Fprintf(&b, " %.1f", s.ns/1e3)
	}
	return b.String()
}

func output(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s%s", name, strings.Join(args, " "), err, out, stderr.Bytes())
	}
	return out, nil
}

// checkout puts the tree of a commit into dir without touching the repository.
func checkout(ctx context.Context, root, commit, dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	tar := dir + ".tar"
	if _, err := output(ctx, root, "git", "archive", "--format=tar", "-o", tar, commit); err != nil {
		return err
	}
	_, err := output(ctx, dir, "tar", "-xf", tar)
	return err
}

// defines is the test file of b's package in tree that has the benchmark,
// relative to tree, "" for none.
func defines(tree string, b bench) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(b.pattern, "^"), "$")
	files, _ := filepath.Glob(filepath.Join(tree, b.dir, "*_test.go"))
	for _, f := range files {
		if src, err := os.ReadFile(f); err == nil && bytes.Contains(src, []byte("\nfunc "+name+"(")) {
			rel, _ := filepath.Rel(tree, f)
			return filepath.ToSlash(rel)
		}
	}
	return ""
}

// build makes a test binary that does not remember which tree it came from.
func build(ctx context.Context, tree, dir, bin, work string) error {
	args := []string{"test", "-c", "-vet=off", "-trimpath", "-buildvcs=false", "-o", bin}
	if work != "" {
		mod, err := output(ctx, tree, "go", "list", "-m")
		if err != nil {
			return err
		}
		args = append(args, "-ldflags", "-X "+strings.TrimSpace(string(mod))+"/"+dir+".controlWork="+work)
	}
	_, err := output(ctx, tree, "go", append(args, "./"+dir)...)
	return err
}

func identical(a, b string) (bool, error) {
	var sums [2][]byte
	for i, name := range []string{a, b} {
		f, err := os.Open(name)
		if err != nil {
			return false, err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		if err = errors.Join(err, f.Close()); err != nil {
			return false, err
		}
		sums[i] = h.Sum(nil)
	}
	return bytes.Equal(sums[0], sums[1]), nil
}

var benchLine = regexp.MustCompile(`(?m)^(Benchmark\S*?)(?:-\d+)?\s+\d+\s+([0-9.e+]+) ns/op(?:\s+[0-9.e+]+ MB/s)?\s+(\d+) B/op\s+(\d+) allocs/op`)

// tries is how often a run measures each benchmark. The best one counts: what
// else the machine does can only make a try slower, never faster.
const tries = "2"

func parse(out []byte) (map[string]sample, []string) {
	got := map[string]sample{}
	var order []string
	for _, m := range benchLine.FindAllSubmatch(out, -1) {
		var s sample
		s.ns, _ = strconv.ParseFloat(string(m[2]), 64)
		s.bytes, _ = strconv.ParseFloat(string(m[3]), 64)
		s.allocs, _ = strconv.ParseFloat(string(m[4]), 64)
		name := string(m[1])
		if was, again := got[name]; again {
			s = sample{min(s.ns, was.ns), min(s.bytes, was.bytes), min(s.allocs, was.allocs)}
		} else {
			order = append(order, name)
		}
		got[name] = s
	}
	return got, order
}

func (p pair) run(ctx context.Context, s side, benchtime time.Duration) (map[string]sample, []string, error) {
	out, err := output(ctx, s.dir, s.bin, "-test.run", "^$", "-test.bench", p.pattern, "-test.benchmem", "-test.count", tries, "-test.benchtime", benchtime.String())
	if err != nil {
		return nil, nil, err
	}
	got, order := parse(out)
	if p.rename != "" {
		if len(order) == 0 {
			return nil, nil, fmt.Errorf("the control measured nothing:\n%s", out)
		}
		return map[string]sample{p.rename: got[order[0]]}, []string{p.rename}, nil
	}
	return got, order, nil
}
