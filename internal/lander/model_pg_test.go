package lander_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officership"
)

// THE RULE OF records.go AGAINST A SECOND WRITING OF IT, in plain maps, over
// random days at the queue. The model knows what the owner said and what work
// each request held. 🔴 It decides nothing by asking the code under test.

type modelRecord struct {
	kind    string
	origin  int
	reaches map[int]string // pull request -> "origin", "same" or "files"
	freed   map[int]string // pull request -> the one version the owner let go
}

type modelAsk struct {
	pr     int
	tokens []string
	paths  []string
	exact  string // its commit and diff
}

type model struct {
	asks    []modelAsk
	records map[int64]*modelRecord
	landed  map[int]bool
	live    map[int]bool
}

func shares(a, b []string) (n int) {
	for _, x := range a {
		if slices.Contains(b, x) {
			n++
		}
	}
	return n
}

func mostly(a, b []string) bool { return 2*shares(a, b) > min(len(a), len(b)) }

func (m *model) of(pr int) (out []modelAsk) {
	for _, a := range m.asks {
		if a.pr == pr {
			out = append(out, a)
		}
	}
	return out
}

// carries is the requests of every pull request r reaches for the same work.
func (m *model) carries(r *modelRecord) (out []modelAsk) {
	for _, a := range m.asks {
		if how := r.reaches[a.pr]; how == "origin" || how == "same" {
			out = append(out, a)
		}
	}
	return out
}

// settle is rules 2 and 3.
func (m *model) settle() {
	for _, r := range m.records {
		for grew := true; grew; {
			grew = false
			for _, a := range m.asks {
				if m.landed[a.pr] || r.reaches[a.pr] == "origin" || r.reaches[a.pr] == "same" {
					continue
				}
				if slices.ContainsFunc(m.carries(r), func(k modelAsk) bool { return shares(a.tokens, k.tokens) > 0 }) {
					r.reaches[a.pr], grew = "same", true
				}
			}
		}
		for pr := range m.live {
			if r.reaches[pr] == "" && slices.ContainsFunc(m.carries(r), func(k modelAsk) bool { return mostly(m.last(pr).paths, k.paths) }) {
				r.reaches[pr] = "files"
			}
		}
	}
}

func (m *model) last(pr int) modelAsk {
	as := m.of(pr)
	return as[len(as)-1]
}

// blocked is rules 4 and 5.
func (m *model) blocked(pr int) bool {
	for _, r := range m.records {
		if r.reaches[pr] != "" && r.freed[pr] != m.last(pr).exact {
			return true
		}
	}
	return false
}

// TestTheQueueKeepsItsWordOnRandomDays: nothing lands while an uncleared hold
// or refusal reaches it, a release frees nothing it did not name, and the queue
// always goes on.
func TestTheQueueKeepsItsWordOnRandomDays(t *testing.T) {
	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) { randomDay(t, seed, 45) })
	}
}

func randomDay(t *testing.T, seed uint64, steps int) {
	const prs = 7
	rnd := rand.New(rand.NewPCG(seed, 1))
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = []string{"gate/"} // so the owner is asked, and may refuse
	m := &model{records: map[int64]*modelRecord{}, landed: map[int]bool{}, live: map[int]bool{}}
	var log []string
	note := func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }
	fail := func(f string, a ...any) {
		t.Helper()
		for _, l := range log {
			t.Log(l)
		}
		t.Fatalf(f, a...)
	}
	branch := func(n int) string { return fmt.Sprintf("topic-%d", n) }
	files := func(n int) (out []officership.File) {
		for _, i := range rnd.Perm(3)[:1+rnd.IntN(3)] {
			out = append(out, officership.File{Path: fmt.Sprintf("p%d/%d.go", n, i), Status: "added", Patch: fmt.Sprintf("+%d", rnd.IntN(1000))})
		}
		if rnd.IntN(3) == 0 {
			out = append(out, officership.File{Path: fmt.Sprintf("gate/%d", n), Status: "added", Patch: "+g"})
		}
		return out
	}
	usable := func(n int) bool { pr := w.gh.prs[n]; return pr != nil && pr.State == "open" }
	// Half the time it is one that is blocked, where there is most to go wrong.
	pick := func(ok func(int) bool) int {
		if rnd.IntN(2) == 0 {
			for _, i := range rnd.Perm(prs) {
				if len(m.of(i+1)) > 0 && m.blocked(i+1) && ok(i+1) {
					return i + 1
				}
			}
		}
		for _, i := range rnd.Perm(prs) {
			if ok(i + 1) {
				return i + 1
			}
		}
		return 0
	}
	// held is what the code says of every pull request with a request.
	held := func() map[int]bool {
		out := map[int]bool{}
		for _, a := range m.asks {
			out[a.pr] = w.change(a.pr).Held
		}
		return out
	}
	// sync takes up what the engine did, which the model does not foresee.
	sync := func() {
		for pr := range held() {
			switch w.change(pr).State {
			case lander.Landed:
				if !m.landed[pr] && m.blocked(pr) {
					fail("#%d landed while a hold or a refusal of it is open", pr)
				}
				m.landed[pr] = true
				delete(m.live, pr)
			case lander.Waiting, lander.InBatch, lander.NeedsOwner:
				m.live[pr] = true
			default:
				delete(m.live, pr)
			}
		}
	}
	agree := func() {
		for pr, h := range held() {
			if !m.landed[pr] && h != m.blocked(pr) {
				fail("#%d: held %v, the model says %v", pr, h, m.blocked(pr))
			}
		}
	}
	ask := func(n int) {
		c, err := lander.Prepare(w.ctx, w.eng.Cfg, w.gh, lander.Request{PR: n}, w.now)
		if err != nil {
			fail("prepare #%d: %v", n, err)
		}
		if _, created, err := w.pg.Ask(w.ctx, c); err != nil {
			fail("ask #%d: %v", n, err)
		} else if !created {
			return
		}
		a := modelAsk{pr: n, exact: w.gh.prs[n].HeadSHA + fmt.Sprint(w.gh.files[n]), paths: slices.Clone(c.Paths), tokens: []string{"b " + w.gh.prs[n].HeadRef, "d " + fmt.Sprint(w.gh.files[n])}}
		for x := w.gh.commits[w.gh.prs[n].HeadSHA]; len(x.Parents) == 1 && !w.gh.contains(w.gh.branches["main"], x.SHA); x = w.gh.commits[x.Parents[0]] {
			a.tokens = append(a.tokens, "c "+x.SHA)
		}
		m.asks = append(m.asks, a)
		m.live[n] = true
		m.settle()
	}
	opened := func(kind string, n int) {
		rs, err := w.pg.Records(w.ctx)
		if err != nil {
			fail("%v", err)
		}
		for _, r := range rs {
			if m.records[r.ID] == nil {
				if r.PR != n || r.Kind != kind {
					fail("a %s of #%d made a %s of #%d", kind, n, r.Kind, r.PR)
				}
				m.records[r.ID] = &modelRecord{kind: kind, origin: n, reaches: map[int]string{n: "origin"}, freed: map[int]string{}}
			}
		}
		m.settle()
	}
	tick := func() {
		_ = w.eng.Tick(w.ctx)
		for _, v := range landverdict.Default() {
			verdict := approve()
			if rnd.IntN(8) == 0 {
				verdict = block()
			}
			w.review(v, verdict, "")
		}
		w.gh.finishCI()
		w.now = w.now.Add(1e10)
		sync()
	}
	asked := func(n int) bool { return len(m.of(n)) > 0 && m.live[n] }

	for range steps {
		switch op := rnd.IntN(14); op {
		case 0, 1, 2:
			n := pick(func(n int) bool { return w.gh.prs[n] == nil || usable(n) })
			if n == 0 {
				continue
			}
			if w.gh.prs[n] == nil {
				w.gh.open(n)
				w.gh.files[n] = files(n)
				w.gh.prs[n].HeadRef = branch(n)
				w.gh.prRun(n, "success")
			}
			note("ask #%d", n)
			ask(n)
		case 3, 4: // push, or amend into something with another commit and branch
			n := pick(usable)
			if n == 0 {
				continue
			}
			if op == 3 {
				w.gh.push(n)
			} else {
				w.gh.prs[n].HeadSHA = w.gh.commit("amended", w.gh.branches["main"])
				w.gh.prs[n].HeadRef = fmt.Sprintf("%s-%d", branch(n), rnd.IntN(3))
				w.gh.prRun(n, "success")
			}
			if rnd.IntN(2) == 0 {
				w.gh.files[n] = files(n)
			}
			note("push #%d (amended %v)", n, op == 4)
			if len(m.of(n)) > 0 && rnd.IntN(3) > 0 {
				note("and ask")
				ask(n)
			}
		case 5: // copy another's commits, files or branch under a number of its own
			from := pick(usable)
			n := pick(func(n int) bool { return w.gh.prs[n] == nil })
			if from == 0 || n == 0 {
				continue
			}
			w.gh.open(n)
			w.gh.files[n] = files(n)
			how := min(rnd.IntN(7), 3) // mostly look-alikes: they are the hard ones
			switch how {
			case 0:
				w.gh.prs[n].HeadSHA = w.gh.commit("copy", w.gh.prs[from].HeadSHA)
			case 1:
				w.gh.files[n] = slices.Clone(w.gh.files[from])
			case 2:
				w.gh.prs[n].HeadRef = w.gh.prs[from].HeadRef
			case 3: // squashed, a line changed
				w.gh.files[n] = slices.Clone(w.gh.files[from])
				w.gh.files[n][0].Patch += " "
			}
			w.gh.prRun(n, "success")
			note("copy #%d as #%d (%d)", from, n, how)
			ask(n)
		case 6, 7:
			n := pick(asked)
			if n == 0 {
				continue
			}
			note("hold #%d", n)
			for _, r := range m.records { // said again, it takes a release back
				if r.origin == n && r.kind == lander.RecordHold {
					clear(r.freed)
				}
			}
			w.hold(n)
			opened(lander.RecordHold, n)
		case 8, 9: // let one version go from all that stops it, or end one record
			rs, err := w.pg.Records(w.ctx)
			if err != nil {
				fail("%v", err)
			}
			if len(rs) == 0 {
				continue
			}
			r := rs[rnd.IntN(len(rs))]
			before, named := held(), []int{}
			if op == 8 || rnd.IntN(3) > 0 { // let one version go
				x := r.Reaches[rnd.IntN(len(r.Reaches))]
				var stop []int64
				for id, k := range m.records {
					if k.reaches[x.PR] != "" && k.freed[x.PR] != m.last(x.PR).exact {
						stop = append(stop, id)
					}
				}
				slices.Sort(stop)
				stops := m.live[x.PR] && len(stop) > 0
				shown := stop
				if len(stop) > 1 && rnd.IntN(4) == 0 { // the page did not list them all
					shown, stops = stop[1:], false
				}
				err := w.pg.Release(w.ctx, x.Request, shown, w.now)
				note("release #%d from %v of %v: %v", x.PR, shown, stop, err)
				if (err == nil) != stops {
					fail("answered %v", err)
				}
				if err == nil {
					named = append(named, x.PR)
					for _, id := range stop {
						m.records[id].freed[x.PR] = m.last(x.PR).exact
					}
				}
			} else {
				for _, x := range r.Frees() {
					named = append(named, x.PR)
				}
				note("end record %d (#%d), naming %v", r.ID, r.PR, named)
				if err := w.pg.End(w.ctx, r.ID, r.FreesRequests(), w.now); err != nil {
					fail("end: %v", err)
				}
				delete(m.records, r.ID)
			}
			for pr, h := range held() {
				if before[pr] && !h && !slices.Contains(named, pr) {
					fail("it freed #%d, which it did not name", pr)
				}
			}
		case 10: // the owner's answer: refuse, or check it again
			n := pick(func(n int) bool { return asked(n) && w.change(n).State == lander.NeedsOwner })
			if n == 0 {
				continue
			}
			c := w.change(n)
			ds := lander.Decisions(c.Kind)
			d := ds[rnd.IntN(len(ds))]
			note("%s #%d (%s)", d, n, c.Kind)
			if err := w.pg.Decide(w.ctx, c.ID, d, c.Shown(), w.now); err != nil {
				fail("%v", err)
			}
			sync()
			if d == lander.DecisionTurnDown {
				opened(lander.RecordRefusal, n)
			}
		case 12, 13: // put another's commits, or its files, into one there already is
			from, n := pick(usable), pick(func(n int) bool { return usable(n) && len(m.of(n)) > 0 })
			if from == 0 || n == 0 || from == n {
				continue
			}
			if op == 12 {
				w.gh.prs[n].HeadSHA = w.gh.commit("taken in", w.gh.prs[from].HeadSHA)
			} else {
				w.gh.prs[n].HeadSHA = w.gh.commit("rewritten", w.gh.branches["main"])
				w.gh.files[n] = slices.Clone(w.gh.files[from])
				w.gh.files[n][0].Patch += "'"
			}
			w.gh.prRun(n, "success")
			note("take #%d's work into #%d (%d)", from, n, op)
			ask(n)
		case 11:
			if n := pick(usable); n != 0 && rnd.IntN(3) == 0 {
				note("close #%d", n)
				w.gh.prs[n].State = "closed"
			}
		}
		agree()
		// A landing that does not ask about holds first: the tables refuse it.
		if n := pick(func(n int) bool { return asked(n) && m.blocked(n) && w.change(n).State == lander.Waiting }); n != 0 {
			_, l, ok, err := w.pg.Lead(w.ctx, "a", w.now, 60e9)
			if err != nil || !ok {
				fail("lead: %v, %v", ok, err)
			}
			if b, err := w.pg.ActiveBatch(w.ctx); err != nil {
				fail("%v", err)
			} else if b == nil {
				b, err := w.pg.NewBatch(w.ctx, l, lander.Batch{Mode: lander.ModeOn, BaseSHA: w.gh.branches["main"], CreatedAt: w.now})
				if err != nil {
					fail("%v", err)
				}
				b.State, b.HeadSHA, b.Size, b.TestingAt = lander.BatchTesting, w.gh.prs[n].HeadSHA, 1, w.now
				if ok, err := w.pg.BeginTesting(w.ctx, l, b, []lander.Change{w.change(n)}); ok || err != nil {
					fail("#%d is held and was taken into a batch: %v, %v", n, ok, err)
				}
			}
		}
		for range rnd.IntN(3) {
			tick()
			agree()
		}
	}

	// The owner lets everything go and answers everything: all of it ends.
	note("end all")
	for {
		rs, err := w.pg.Records(w.ctx)
		if err != nil {
			fail("%v", err)
		}
		if len(rs) == 0 {
			break
		}
		if err := w.pg.End(w.ctx, rs[0].ID, rs[0].FreesRequests(), w.now); err != nil {
			fail("%v", err)
		}
	}
	m.records = map[int64]*modelRecord{}
	for range 40 {
		for n := range maps.Clone(m.live) {
			if c := w.change(n); c.State == lander.NeedsOwner {
				if err := w.pg.Decide(w.ctx, c.ID, lander.Decisions(c.Kind)[0], c.Shown(), w.now); err != nil {
					fail("%v", err)
				}
			}
		}
		tick()
	}
	for n := range m.live {
		fail("#%d never ended: %+v", n, w.change(n))
	}
}
