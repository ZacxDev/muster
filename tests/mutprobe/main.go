// Command mutprobe looks for tests that cannot fail. It takes the Go lines a
// pull request changed, makes one small mistake in them at a time, and runs the
// tests that reach that line. A mistake no test notices is listed.
//
//	go run ./tests/mutprobe -base <commit> [-budget 9m] [-max 150]
//	    [-worker VAR=VALUE]... [-reset COMMAND] [-summary FILE] [-annotate]
//
// It reports and never judges: it exits 0 whatever it found, and 1 only when it
// could not do its work. What each answer means, and what it cannot see:
// docs/testing.md, "Tests that cannot fail".
//
// Every -worker is one test process at a time, with that variable set, so that
// each can have a database server of its own. -reset is run with the same
// variable when a run may have left something behind there: it makes the
// worker's databases as they were at the start.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type verdict string

const (
	caught      verdict = "caught"
	survived    verdict = "survived"
	noCompile   verdict = "did not compile"
	timedOut    verdict = "timed out"
	noTest      verdict = "no covering test"
	baselineRed verdict = "baseline not green"
	flaky       verdict = "not repeatable"
	broke       verdict = "run broke"
	notTried    verdict = "not tried"
)

// verdicts is every answer, in the order of the report.
var verdicts = []verdict{caught, survived, noCompile, timedOut, noTest, baselineRed, flaky, broke}

// The most a mutation's tests may take when nothing is wrong, and how long a
// batch of tests may take while it is found out what they reach.
const (
	subsetMax  = 30 * time.Second
	chunkTests = 30
	chunkMax   = 3 * time.Minute
	// lastly is too little time to start on another mutation.
	lastly = 20 * time.Second
)

func main() {
	var o options
	flag.StringVar(&o.root, "C", ".", "the module's root")
	flag.StringVar(&o.base, "base", "", "the commit the change is compared with")
	flag.DurationVar(&o.budget, "budget", 9*time.Minute, "stop after this long")
	flag.IntVar(&o.max, "max", 150, "try at most this many mutations")
	flag.Func("worker", "VAR=VALUE of one test process (repeatable)", func(s string) error {
		if !strings.Contains(s, "=") {
			return errors.New("want VAR=VALUE")
		}
		o.workers = append(o.workers, s)
		return nil
	})
	flag.Func("reset", "command that makes a worker as it was at the start", func(s string) error {
		o.reset = strings.Fields(s)
		return nil
	})
	summary := flag.String("summary", "", "append the report to this file")
	annotate := flag.Bool("annotate", false, "print a GitHub warning at each mutation nothing caught")
	flag.Parse()
	rep, err := probe(o, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mutprobe:", err)
		os.Exit(1)
	}
	text := rep.markdown()
	fmt.Print(text)
	if *annotate {
		fmt.Print(rep.annotations())
	}
	if *summary != "" {
		f, err := os.OpenFile(*summary, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = f.WriteString(text)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "mutprobe:", err)
			os.Exit(1)
		}
	}
}

type options struct {
	root, base string
	budget     time.Duration
	max        int
	workers    []string
	reset      []string
}

// pkg is one package with a changed line.
type pkg struct {
	dir       string   // relative to the root
	goFiles   []string // what this machine builds of it, base names
	testFiles []string
	tests     []string
	files     map[string]string // test -> the file it is in
	muts      []mutant

	plain   string // its test binary as it is; "" if it could not be built
	marked  string // and with the marks
	why     string // why one of them is missing
	hits    string // where the marks write
	reached map[int]map[string]bool
	took    map[string]time.Duration // the tests seen to pass
	red     map[string]bool          // the tests seen to fail with nothing mutated
	looked  int                      // tests whose reach is known

	greenMu sync.Mutex
	green   map[string]*green // a set of tests -> how it does with nothing mutated
}

type green struct {
	once  sync.Once
	ok    bool
	took  time.Duration
	skips map[string]bool
}

type result struct {
	mutant
	verdict verdict
	tests   []string // what was run
	of      int      // of how many known to reach it
	detail  string
}

type prober struct {
	options
	tmp   string
	ctx   context.Context
	end   time.Time
	free  chan string // the workers with nothing to do
	stop  context.CancelCauseFunc
	log   *os.File
	logMu sync.Mutex
}

func (p *prober) logf(f string, a ...any) {
	p.logMu.Lock()
	defer p.logMu.Unlock()
	fmt.Fprintf(p.log, "%s "+f+"\n", append([]any{time.Until(p.end).Round(time.Second)}, a...)...)
}

func probe(o options, log *os.File) (*report, error) {
	start := time.Now()
	root, err := filepath.Abs(o.root)
	if err != nil {
		return nil, err
	}
	o.root = root
	if o.base == "" {
		return nil, errors.New("-base is needed")
	}
	if len(o.workers) == 0 {
		o.workers = []string{""}
	}
	tmp, err := os.MkdirTemp("", "mutprobe")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	p := &prober{options: o, tmp: tmp, end: start.Add(o.budget), log: log, free: make(chan string, len(o.workers))}
	for _, w := range o.workers {
		p.free <- w
	}
	ctx, cancel := context.WithDeadline(context.Background(), p.end)
	defer cancel()
	p.ctx, p.stop = context.WithCancelCause(ctx)
	defer p.stop(nil)

	rep := &report{base: o.base, max: o.max}
	diff, err := p.output("git", "diff", "-U0", "--no-color", "--no-ext-diff", "--diff-filter=AMR", o.base, "HEAD", "--", "*.go")
	if err != nil {
		return nil, err
	}
	mod, err := p.output("go", "list", "-m")
	if err != nil {
		return nil, err
	}
	marks := strings.TrimSpace(string(mod)) + "/internal/" + markName

	pkgs := map[string]*pkg{}
	var all []mutant
	for file, lines := range changedLines(diff) {
		if strings.HasSuffix(file, "_test.go") || strings.Contains("/"+file, "/testdata/") {
			continue
		}
		rep.files++
		rep.lines += len(lines)
		dir := path.Dir(file)
		if pkgs[dir] == nil {
			if pkgs[dir], err = p.load(dir); err != nil {
				return nil, err
			}
		}
		if !slices.Contains(pkgs[dir].goFiles, path.Base(file)) {
			rep.unbuilt = append(rep.unbuilt, file)
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			return nil, err
		}
		ms, err := candidates(src, lines)
		if err != nil {
			return nil, err
		}
		for i := range ms {
			ms[i].file, ms[i].dir = file, dir
		}
		all = append(all, ms...)
	}
	slices.SortStableFunc(all, func(a, b mutant) int { return strings.Compare(a.file, b.file) })
	slices.Sort(rep.unbuilt)
	rep.possible = len(all)
	chosen := choose(all, o.max)
	for i := range chosen {
		chosen[i].id = i + 1
		pkgs[chosen[i].dir].muts = append(pkgs[chosen[i].dir].muts, chosen[i])
	}
	var used []*pkg
	for _, k := range pkgs {
		if len(k.muts) > 0 {
			used = append(used, k)
		}
	}
	slices.SortFunc(used, func(a, b *pkg) int { return strings.Compare(a.dir, b.dir) })
	p.logf("%d changed lines, %d possible mutations, %d chosen, in %d packages", rep.lines, len(all), len(chosen), len(used))

	// Every package goes at its own pace, so that one that takes minutes to
	// build does not keep the others waiting. They share the workers.
	results := make([]result, len(chosen))
	for i, m := range chosen {
		results[i] = result{mutant: m, verdict: notTried}
	}
	touched, err := p.output("git", "diff", "--name-only", o.base, "HEAD")
	if err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	for _, k := range used {
		wg.Go(func() {
			p.build(k, marks)
			p.logf("%s: built", k.dir)
			p.attribute(k, strings.Fields(string(touched)), time.Now().Add(time.Until(p.end)*2/5))
			p.each(len(k.muts), p.end, func(env string, i int) {
				m := k.muts[i]
				r := p.try(env, k, m)
				results[m.id-1] = r
				p.logf("%s: %s", r.verdict, m)
			})
		})
	}
	wg.Wait()
	if err := context.Cause(p.ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	rep.results, rep.pkgs, rep.took = results, used, time.Since(start)
	return rep, nil
}

// each runs f for 0..n-1, in order, as many at once as there are workers free,
// and starts none after until.
func (p *prober) each(n int, until time.Time, f func(env string, i int)) {
	next := make(chan int)
	var wg sync.WaitGroup
	for range p.workers {
		wg.Go(func() {
			for i := range next {
				// Before it waits for a worker, or a long list of nothing to do
				// would wait for one each.
				if time.Now().After(until) {
					continue
				}
				env := <-p.free
				f(env, i)
				p.free <- env
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

func (p *prober) output(name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(p.ctx, name, args...)
	cmd.Dir = p.root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, stderr.Bytes())
	}
	return out, nil
}

func (p *prober) load(dir string) (*pkg, error) {
	b, err := p.output("go", "list", "-e", "-json=GoFiles,TestGoFiles,XTestGoFiles", "./"+dir)
	if err != nil {
		return nil, err
	}
	var l struct {
		GoFiles, TestGoFiles, XTestGoFiles []string
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	return &pkg{dir: dir, goFiles: l.GoFiles, testFiles: slices.Concat(l.TestGoFiles, l.XTestGoFiles),
		reached: map[int]map[string]bool{}, took: map[string]time.Duration{}, red: map[string]bool{},
		files: map[string]string{}, green: map[string]*green{}}, nil
}

// compile builds k's test binary with the replaced files, not optimised, which
// is quicker. No vet: it
// cannot follow a package that is only in the overlay, and its opinion of a
// mistake is not a test noticing it.
func (p *prober) compile(k *pkg, name string, replace map[string][]byte) (bin, output string, err error) {
	over := map[string]string{}
	for file, b := range replace {
		f := filepath.Join(p.tmp, fmt.Sprintf("%s-%d.go", name, len(over)))
		if err := os.WriteFile(f, b, 0o600); err != nil {
			return "", "", err
		}
		over[filepath.Join(p.root, file)] = f
	}
	j, err := json.Marshal(map[string]any{"Replace": over})
	if err != nil {
		return "", "", err
	}
	overlay := filepath.Join(p.tmp, name+".json")
	if err := os.WriteFile(overlay, j, 0o600); err != nil {
		return "", "", err
	}
	bin = filepath.Join(p.tmp, name+".test")
	cmd := exec.CommandContext(p.ctx, "go", "test", "-c", "-vet=off", "-gcflags=-N -l", "-ldflags=-s -w", "-overlay", overlay, "-o", bin, "./"+k.dir)
	cmd.Dir = p.root
	out, err := cmd.CombinedOutput()
	return bin, string(out), err
}

func (p *prober) build(k *pkg, marks string) {
	name := "p" + strconv.Itoa(k.muts[0].id)
	k.hits = filepath.Join(p.tmp, name+".hits")
	replace := map[string][]byte{"internal/" + markName + "/mark.go": []byte(markSource(k.hits, p.max))}
	fail := func(what, out string, err error) { k.why = fmt.Sprintf("%s: %v\n%s", what, err, out) }
	for _, base := range k.testFiles {
		src, err := os.ReadFile(filepath.Join(p.root, k.dir, base))
		if err != nil {
			fail("read", "", err)
			return
		}
		marked, names, err := markTests(src, marks)
		if err != nil {
			fail("read "+base, "", err)
			return
		}
		for _, n := range names {
			k.files[n] = base
		}
		k.tests = append(k.tests, names...)
		if len(names) > 0 {
			replace[path.Join(k.dir, base)] = marked
		}
	}
	if len(k.tests) == 0 {
		return
	}
	by := map[string][]mutant{}
	for _, m := range k.muts {
		by[m.file] = append(by[m.file], m)
	}
	for file, ms := range by {
		src, err := os.ReadFile(filepath.Join(p.root, file))
		if err == nil {
			replace[file], err = markSites(src, ms, marks)
		}
		if err != nil {
			fail("mark "+file, "", err)
			return
		}
	}
	var bins, outs [2]string
	var errs [2]error
	p.each(2, p.end, func(_ string, i int) {
		if i == 0 {
			bins[0], outs[0], errs[0] = p.compile(k, name+"-plain", nil)
		} else {
			bins[1], outs[1], errs[1] = p.compile(k, name+"-marked", replace)
		}
	})
	switch {
	case p.ctx.Err() != nil:
		// Out of time: nothing is known of it, and nothing is wrong with it.
	case errs[0] != nil:
		fail("its tests do not build", outs[0], errs[0])
	case errs[1] != nil:
		fail("its tests do not build with the marks", outs[1], errs[1])
	default:
		k.plain, k.marked = bins[0], bins[1]
	}
}

// run runs tests of a binary of k and returns what they printed.
func (p *prober) run(env string, k *pkg, bin string, tests []string, limit time.Duration) (output string, err error) {
	ctx, cancel := context.WithTimeout(p.ctx, limit+10*time.Second)
	defer cancel()
	// As `go test` does, a process that ends in the middle with a 0 is a panic.
	args := []string{"-test.v=test2json", "-test.paniconexit0", "-test.run", "^(" + strings.Join(tests, "|") + ")$",
		"-test.timeout", limit.String()}
	if bin != k.marked {
		args = append(args, "-test.failfast") // one failure says it all
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = filepath.Join(p.root, k.dir)
	if env != "" {
		cmd.Env = append(cmd.Environ(), env)
	}
	// Its children go with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil && err != nil {
		err = ctx.Err()
	}
	return string(out), err
}

// clean makes the worker as it was at the start. A worker that cannot be made
// clean could only tell lies from here on, so that is the end of the probe.
func (p *prober) clean(env string) {
	if len(p.reset) == 0 || p.ctx.Err() != nil {
		return
	}
	cmd := exec.CommandContext(p.ctx, p.reset[0], p.reset[1:]...)
	cmd.Dir = p.root
	if env != "" {
		cmd.Env = append(cmd.Environ(), env)
	}
	if out, err := cmd.CombinedOutput(); err != nil && p.ctx.Err() == nil {
		p.stop(fmt.Errorf("a worker could not be reset: %w\n%s", err, out))
	}
}

// died says that the tests were cut off, so that nothing they do last was done.
func died(output string) bool {
	return strings.Contains(output, "panic: ") || strings.Contains(output, "fatal error: ")
}

// \x16 is what test2json has the testing package put before its own lines, so
// that a test's output cannot be taken for one.
var ended = regexp.MustCompile(`\x16--- (PASS|FAIL|SKIP): (\w+) \(([0-9.]+)s\)`)

// skipped is every test and subtest that skipped.
func skipped(output string) map[string]bool {
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`\x16 *--- SKIP: (\S+) \(`).FindAllStringSubmatch(output, -1) {
		out[m[1]] = true
	}
	return out
}

// attribute runs k's marked binary until the deadline: the tests of the files
// the change touched first, then those that name a function it touched.
func (p *prober) attribute(k *pkg, touched []string, until time.Time) {
	if k.marked == "" {
		return
	}
	tier := map[string]int{}
	for _, base := range k.testFiles {
		b, _ := os.ReadFile(filepath.Join(p.root, k.dir, base))
		tier[base] = 2
		if slices.ContainsFunc(k.muts, func(m mutant) bool { return m.fn != "" && bytes.Contains(b, []byte(m.fn)) }) {
			tier[base] = 1
		}
		if slices.Contains(touched, path.Join(k.dir, base)) {
			tier[base] = 0
		}
	}
	var chunks [][]string
	for t := range 3 {
		var in []string
		for _, n := range k.tests {
			if tier[k.files[n]] == t {
				in = append(in, n)
			}
		}
		chunks = slices.AppendSeq(chunks, slices.Chunk(in, chunkTests))
	}
	var mu sync.Mutex
	p.each(len(chunks), until, func(env string, i int) {
		left := time.Until(until)
		if left < 5*time.Second {
			return
		}
		out, err := p.run(env, k, k.marked, chunks[i], min(left, chunkMax))
		if judge(out, err, chunks[i]) != survived {
			p.clean(env)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, m := range ended.FindAllStringSubmatch(out, -1) {
			k.looked++
			switch d, _ := time.ParseDuration(m[3] + "s"); m[1] {
			case "PASS":
				k.took[m[2]] = d
			case "FAIL":
				k.red[m[2]] = true
			}
		}
		p.logf("%s: which lines %d tests reach (%v)", k.dir, len(chunks[i]), err)
	})
	b, _ := os.ReadFile(k.hits)
	for l := range strings.Lines(string(b)) {
		id, test, _ := strings.Cut(strings.TrimSpace(l), " ")
		n, _ := strconv.Atoi(id)
		if k.reached[n] == nil {
			k.reached[n] = map[string]bool{}
		}
		k.reached[n][test] = true
	}
}

// covering is the tests of k to run for m: those that reach it and pass, the
// quickest first, as many as fit in subsetMax. of is how many there are, and red
// how many reach it and do not pass even with nothing mutated.
func (k *pkg) covering(m mutant) (tests []string, of int, red []string) {
	for t := range k.reached[m.id] {
		if _, ok := k.took[t]; ok {
			tests = append(tests, t)
		} else if k.red[t] {
			red = append(red, t)
		}
	}
	slices.Sort(red)
	slices.SortFunc(tests, func(a, b string) int {
		if c := k.took[a] - k.took[b]; c != 0 {
			return int(max(-1, min(1, c)))
		}
		return strings.Compare(a, b)
	})
	of = len(tests)
	var sum time.Duration
	for i, t := range tests {
		if sum += k.took[t]; i > 0 && sum > subsetMax {
			tests = tests[:i]
			break
		}
	}
	return tests, of, red
}

// baseline is how the tests do on their own with nothing mutated, asked once.
func (p *prober) baseline(env string, k *pkg, tests []string) *green {
	key := strings.Join(tests, "|")
	k.greenMu.Lock()
	g := k.green[key]
	if g == nil {
		g = &green{}
		k.green[key] = g
	}
	k.greenMu.Unlock()
	g.once.Do(func() {
		start := time.Now()
		out, err := p.run(env, k, k.plain, tests, 2*subsetMax)
		g.ok, g.took, g.skips = judge(out, err, tests) == survived, time.Since(start), skipped(out)
		if !g.ok {
			p.clean(env)
		}
	})
	return g
}

// judge is what a run of tests over a mutation says. Only a test that failed, or
// a panic, is caught: a run that ended badly for another reason is not. And only a
// run in which each of the tests came to an end survived.
func judge(output string, err error, tests []string) verdict {
	result := map[string]bool{}
	for _, m := range ended.FindAllStringSubmatch(output, -1) {
		result[m[2]] = true
	}
	silent := slices.ContainsFunc(tests, func(t string) bool { return !result[t] })
	var exit *exec.ExitError
	switch {
	case strings.Contains(output, "panic: test timed out after"), errors.Is(err, context.DeadlineExceeded):
		return timedOut
	case err == nil && !silent && strings.Contains(output, "\x16--- PASS: "):
		return survived
	case err == nil:
		return broke
	case errors.As(err, &exit) && (strings.Contains(output, "\x16--- FAIL: ") || died(output)):
		return caught
	}
	return broke
}

func (p *prober) try(env string, k *pkg, m mutant) (r result) {
	r = result{mutant: m, verdict: notTried}
	late := func() bool { return time.Until(p.end) < lastly }
	defer func() {
		// What the end of the time cut off says nothing.
		if p.ctx.Err() != nil {
			r.verdict = notTried
		}
	}()
	if k.why != "" {
		r.verdict, r.detail = baselineRed, "the package's tests do not build"
		return r
	}
	tests, of, red := k.covering(m)
	r.tests, r.of = tests, of
	switch {
	case len(tests) == 0 && len(red) > 0:
		r.verdict, r.detail = baselineRed, "fails with nothing mutated: "+strings.Join(red, ", ")
		return r
	case len(tests) == 0 && k.looked == 0 && len(k.tests) > 0:
		return r // the time went before any of its tests was looked at
	case len(tests) == 0:
		r.verdict = noTest
		if k.looked < len(k.tests) {
			r.detail = fmt.Sprintf("Only %d of the package's %d tests were looked at", k.looked, len(k.tests))
		}
		return r
	}
	if late() {
		return r
	}
	g := p.baseline(env, k, tests)
	if !g.ok {
		r.verdict, r.detail = baselineRed, "the tests that reach it do not pass on their own with nothing mutated"
		return r
	}
	if late() {
		return r
	}
	src, err := os.ReadFile(filepath.Join(p.root, m.file))
	if err != nil {
		r.verdict, r.detail = broke, err.Error()
		return r
	}
	bin, out, err := p.compile(k, "m"+strconv.Itoa(m.id), map[string][]byte{m.file: m.apply(src)})
	defer os.Remove(bin)
	if err != nil {
		r.verdict = broke
		if strings.Contains(out, fmt.Sprintf("m%d-0.go:", m.id)) || strings.Contains(out, path.Base(m.file)+":") {
			r.verdict = noCompile
		}
		r.detail = out
		return r
	}
	out, err = p.run(env, k, bin, tests, 3*g.took+10*time.Second)
	r.verdict = judge(out, err, tests)
	switch r.verdict {
	case caught:
		// A mutation before this one may have left something behind that fails
		// these tests, so they must still pass here and now without it. And they
		// must fail again with it: a test may have cleared that away as it
		// failed, or may fail now and then by itself.
		again, err := p.run(env, k, k.plain, tests, 3*g.took+10*time.Second)
		if judge(again, err, tests) != survived {
			r.verdict, r.detail = baselineRed, "the same tests failed right after it with nothing mutated"
		} else if again, err = p.run(env, k, bin, tests, 3*g.took+10*time.Second); judge(again, err, tests) != caught {
			r.verdict, r.detail = flaky, "a test failed with it once, and none did the next time"
		}
		if r.verdict != caught || died(out) || died(again) {
			p.clean(env)
		}
	case timedOut:
		p.clean(env)
	case survived:
		for t := range skipped(out) {
			if !g.skips[t] {
				r.verdict, r.detail = broke, "with it, "+t+" skips instead of running"
				return r
			}
		}
		if len(red) > 0 {
			r.verdict, r.detail = baselineRed, "not noticed, but these reach it too and fail with nothing mutated: "+strings.Join(red, ", ")
		}
	case broke:
		p.clean(env)
		r.detail = fmt.Sprintf("%v: %s", err, out)
	}
	return r
}
