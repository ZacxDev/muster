package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
	"github.com/ZacxDev/muster/internal/sse"
)

// THE LANDER'S PAGE FOLLOWS THE LANDER (lander_live.go): what is sent, to whom,
// and when nothing is.

// landerStreams is the operator's event stream and another user's.
type landerStreams struct {
	f             *attnFixture
	owner, member <-chan sse.Event
}

func newLanderStreams(t *testing.T) (*landerStreams, *landerGitHub) {
	t.Helper()
	f, _, _, gh := newLanderFixture(t)
	f.srv.bus = sse.New(64)
	_, owner := f.srv.bus.Subscribe(authz.OperatorUserID)
	_, member := f.srv.bus.Subscribe(f.member)
	return &landerStreams{f: f, owner: owner, member: member}, gh
}

// told waits until the page was looked at and counts what was sent since the
// last time.
func (l *landerStreams) told(t *testing.T) int {
	t.Helper()
	l.f.srv.WaitForPushes()
	count := func(ch <-chan sse.Event) (n int) {
		for {
			select {
			case ev := <-ch:
				if ev.Name == EventLanderChanged {
					if strings.Trim(ev.Data, `{}:" id`) != "" {
						t.Errorf("the event says more than that something changed: %s", ev.Data)
					}
					n++
				}
			default:
				return n
			}
		}
	}
	if n := count(l.member); n != 0 {
		t.Errorf("another user was told %d times", n)
	}
	return count(l.owner)
}

// known has the server see what the page shows now, which it does not know
// when it has just started.
func (l *landerStreams) known(t *testing.T) lander.Lead {
	t.Helper()
	sys := l.f.srv.landerPrincipal(context.Background())
	_, lead, ok, err := l.f.srv.lander.store.Lead(sys, "test", time.Now(), time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	l.f.srv.landerWrote()
	l.told(t)
	return lead
}

// TestEveryWriterOfTheLandersTellsItsOwnerOnce: a request, a review that comes
// in, the owner's press, a token's stop.
func TestEveryWriterOfTheLandersTellsItsOwnerOnce(t *testing.T) {
	l, _ := newLanderStreams(t)
	f, st := l.f, l.f.srv.lander.store
	lead := l.known(t)
	once := func(what string) {
		t.Helper()
		if n := l.told(t); n != 1 {
			t.Errorf("%s: its owner was told %d times, want once", what, n)
		}
	}
	if code, out := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code, out)
	}
	once("a change was added")
	c, err := st.Latest(asUser(1), 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureReviews(asUser(1), lead, c, f.srv.lander.cfg.Pair(), time.Now()); err != nil {
		t.Fatal(err)
	}
	f.srv.landerWrote() // as a pass does
	once("the reviewers were asked")
	_, out := f.landerAPI(t, "POST", "/api/lander/reviews/claim", map[string]any{"key": landerTestKey, "vendor": "claude"})
	r, _ := out["review"].(map[string]any)
	if r == nil {
		t.Fatal(out)
	}
	if n := l.told(t); n != 0 {
		t.Errorf("a review was taken, which the page does not show: told %d times", n)
	}
	if code, out := f.landerAPI(t, "POST", "/api/lander/reviews/"+strconv.Itoa(int(r["id"].(float64)))+"/verdict",
		map[string]any{"key": landerTestKey, "lease": r["lease"], "verdict": `{"verdict":"approve","summary":"ok","findings":[]}`}); code != http.StatusOK {
		t.Fatal(code, out)
	}
	once("a reviewer answered")
	if w := f.landerDo(t, url.Values{"do": {"hold"}, "id": {strconv.FormatInt(c.ID, 10)}}); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	once("its owner pressed Hold")
	if code, _ := f.landerAPI(t, "POST", "/api/lander/stop", nil); code != http.StatusOK {
		t.Fatal(code)
	}
	once("it was stopped with a token")
	if w := f.landerDo(t, url.Values{"do": {"withdraw"}, "id": {"999999"}}); !strings.Contains(w.Header().Get("Location"), "said=changed") {
		t.Fatal(w.Code, w.Header())
	}
	if n := l.told(t); n != 0 {
		t.Errorf("a press that was refused: told %d times", n)
	}
}

// landerQuietGitHub is landerGitHub where nothing moves: #7's own tests go on
// running, until green.
type landerQuietGitHub struct {
	*landerGitHub
	green *bool
}

func (g landerQuietGitHub) BranchSHA(context.Context, string) (string, error) {
	return strings.Repeat("a", 40), nil
}
func (g landerQuietGitHub) Rulesets(context.Context) ([]officership.Ruleset, error) { return nil, nil }
func (g landerQuietGitHub) Allowances() []officership.Allowance                     { return nil }
func (g landerQuietGitHub) Looks(_ context.Context, ns []int) map[int]officership.Look {
	out := map[int]officership.Look{}
	for _, n := range ns {
		out[n] = officership.Look{PR: g.pr}
	}
	return out
}
func (g landerQuietGitHub) WorkflowRuns(_ context.Context, path, sha, event string) ([]officership.WorkflowRun, error) {
	r := officership.WorkflowRun{ID: 1, Path: path, Event: event, Branch: "topic", SHA: sha, Status: "in_progress", Attempt: 1, CreatedAt: time.Now()}
	if g.green != nil && *g.green {
		r.Status, r.Conclusion = "completed", "success"
	}
	return []officership.WorkflowRun{r}, nil
}
func (g landerQuietGitHub) RunJobs(context.Context, int64) ([]officership.WorkflowJob, error) {
	return []officership.WorkflowJob{{Name: "gate", Status: "completed", Conclusion: "success"}}, nil
}

// TestAPassThatChangedNothingTellsNobody: whole passes, with a change that
// waits. They write all the same: the lease, and every waiting change again.
func TestAPassThatChangedNothingTellsNobody(t *testing.T) {
	l, gh := newLanderStreams(t)
	rt := l.f.srv.lander
	rt.engine.GH = landerQuietGitHub{landerGitHub: gh}
	sys := l.f.srv.landerPrincipal(context.Background())
	if code, out := l.f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code, out)
	}
	l.f.srv.WaitForPushes() // the look after that request reads rt.now
	looks := 0
	rt.now = func() time.Time { looks++; return time.Now() }
	rt.engine.Now = time.Now // rt.now is the looks' alone
	pass := func() { l.f.srv.landerPass(context.Background()) }
	pass()
	pass()
	if l.told(t) == 0 {
		t.Fatal("CONTROL: the passes that first saw the change told nobody")
	}
	c, err := rt.store.Latest(sys, 7)
	if err != nil || !strings.Contains(c.WaitingOn, "Two reviewers are reading it") {
		t.Fatalf("FIXTURE: it waits on %q, %v", c.WaitingOn, err)
	}
	for i := range 3 {
		looks = 0
		pass()
		if n := l.told(t); n != 0 || looks == 0 {
			t.Errorf("quiet pass %d: looked %d times, its owner was told %d times", i, looks, n)
		}
	}
	gh.pr.Draft = true
	pass()
	if n := l.told(t); n == 0 {
		t.Error("CONTROL: a pass that did change something told nobody")
	}
}

// TestTheLivePartIsWhatAFullLoadShows, byte for byte, its owner's alone; and
// the page opens one stream, at the mark from before what it drew was read.
func TestTheLivePartIsWhatAFullLoadShows(t *testing.T) {
	l, _ := newLanderStreams(t)
	f := l.f
	if code, _ := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code)
	}
	l.told(t)
	at := time.Now()
	f.srv.lander.now = func() time.Time { return at }
	mark := f.srv.bus.Mark(authz.OperatorUserID)
	page := f.call(t, "GET", landerPath, nil, f.operator()).Body.String()
	w := f.call(t, "GET", landerLivePath, nil, f.operator())
	part := w.Body.String()
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(part, `<div id="lander-live"`) || !strings.Contains(part, "Make it faster") {
		t.Fatalf("%d %v %.200s", w.Code, w.Header(), part)
	}
	if strings.Count(page, part) != 1 {
		t.Error("the live part is not what the page shows")
	}
	if n := streamCount(page); n != 1 {
		t.Errorf("the page opens %d streams, want 1", n)
	}
	if got := pageMark(t, page); got != mark {
		t.Errorf("the page's mark is %q, want %q", got, mark)
	}
	if !strings.Contains(page, strconv.Quote(EventLanderChanged)) || !strings.Contains(page, strconv.Quote(landerLivePath)) {
		t.Error("the page does not listen for the event")
	}
	other := httptest.NewRecorder()
	f.srv.handleLanderLive(other, httptest.NewRequest("GET", landerLivePath, nil).WithContext(asUser(f.member)))
	if other.Code != http.StatusNotFound {
		t.Errorf("another user reads it: %d", other.Code)
	}
	if w := f.call(t, "GET", landerLivePath, nil, nil); w.Code == http.StatusOK || strings.Contains(w.Body.String(), "Make it faster") {
		t.Errorf("nobody reads it: %d", w.Code)
	}
}

// TestEveryButtonOfThePageIsItself: each form has an id of its own, so that a
// redraw never turns one button into another.
func TestEveryButtonOfThePageIsItself(t *testing.T) {
	v := landerView{Mode: lander.ModeOn, held: []lander.Record{{ID: 71, Kind: lander.RecordHold, By: lander.ByOwner, PR: 5, Title: "T", Reaches: []lander.Reach{{PR: 5, How: lander.HowOrigin, Request: 5, Blocks: true}}}},
		live: []lander.Change{{ID: 1, PR: 1, State: lander.NeedsOwner, Kind: lander.KindReview}, {ID: 2, PR: 2, State: lander.NeedsOwner, Kind: lander.KindReview}, {ID: 5, PR: 5, State: lander.Waiting, Held: true}, {ID: 71, PR: 9, State: lander.Waiting}}}
	markup := landerPageHTML(v, "", time.Now())
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`<form([^>]*)>`).FindAllStringSubmatch(markup, -1) {
		id := regexp.MustCompile(` id="([^"]+)"`).FindStringSubmatch(m[1])
		if id == nil || seen[id[1]] {
			t.Errorf("a form without an id of its own: %s", m[1])
			continue
		}
		seen[id[1]] = true
	}
	if len(seen) < 10 {
		t.Fatalf("CONTROL: only %d buttons", len(seen))
	}
}

// TestEveryWriterIsFollowed: in this package the Lander's store is used only by its
// two files of doors and by askLander, whose callers are a door and a session's
// tool. Another writer has to look at the page as well (landerWrote).
func TestEveryWriterIsFollowed(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	writes := regexp.MustCompile(`s\.lander\.store\b|\brt := s\.lander\b`)
	in, asks := map[string]int{}, map[string]int{}
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(writes.FindAll(src, -1)); n > 0 {
			in[p] = n
		}
		if n := strings.Count(string(src), "s.askLander("); n > 0 {
			asks[p] = n
		}
	}
	if len(in) != 2 || in["lander.go"] == 0 || in["lander_page.go"] == 0 {
		t.Errorf("the Lander's store is used in %v", in)
	}
	// And each door that may write says so.
	src, err := os.ReadFile("lander.go")
	if err != nil {
		t.Fatal(err)
	}
	doors, reads := 0, 0
	for _, l := range strings.Split(string(src), "\n") {
		switch {
		case !strings.Contains(l, "mux.HandleFunc("):
		case strings.Contains(l, `mux.HandleFunc("GET `):
			reads++
		default:
			doors++
			if !strings.Contains(l, "s.landerTells(s.handleLander") {
				t.Errorf("the page is not looked at after this door: %s", strings.TrimSpace(l))
			}
		}
	}
	if doors < 7 || reads < 4 {
		t.Errorf("CONTROL: %d doors that write and %d that read", doors, reads)
	}
	if len(asks) != 2 || asks["lander.go"] != 1 || asks["lander_tools.go"] != 1 {
		t.Errorf("a change is asked for in %v", asks)
	}
}

// landerSlowGitHub answers about main only when it is let.
type landerSlowGitHub struct {
	landerQuietGitHub
	asked, answer chan struct{}
}

func (g landerSlowGitHub) BranchSHA(ctx context.Context, b string) (string, error) {
	close(g.asked)
	<-g.answer
	return g.landerQuietGitHub.BranchSHA(ctx, b)
}

// TestAPassIsFollowedWhileItRuns: what it wrote is told while it still waits for
// GitHub.
func TestAPassIsFollowedWhileItRuns(t *testing.T) {
	l, gh := newLanderStreams(t)
	rt, sys := l.f.srv.lander, l.f.srv.landerPrincipal(context.Background())
	l.known(t)
	slow := landerSlowGitHub{landerQuietGitHub{landerGitHub: gh}, make(chan struct{}), make(chan struct{})}
	rt.engine.GH = slow
	rt.engine.Holder = "test" // who leads here
	ended := make(chan struct{})
	go func() { defer close(ended); l.f.srv.landerPass(context.Background()) }()
	<-slow.asked
	if err := rt.store.SetMode(sys, lander.ModeOff, rt.cfg.Mode, "in a test", time.Now()); err != nil { // as the pass would write
		t.Fatal(err)
	}
	select {
	case ev := <-l.owner:
		if ev.Name != EventLanderChanged {
			t.Errorf("told %q", ev.Name)
		}
	case <-time.After(20 * time.Second):
		t.Error("nothing is told before the pass has ended")
	}
	close(slow.answer)
	<-ended
	l.told(t)
}

// TestWhyItsOwnerIsAskedReachesAnOpenPage: what a reviewer called a change to the
// checks, that it waits for its owner and why, in a reviewer's words as text, how
// many rounds there were, and that it went on as routine.
func TestWhyItsOwnerIsAskedReachesAnOpenPage(t *testing.T) {
	l, gh := newLanderStreams(t)
	f, rt, sys := l.f, l.f.srv.lander, l.f.srv.landerPrincipal(context.Background())
	green := false
	rt.engine.GH = landerQuietGitHub{gh, &green}
	shows := func(what string, want ...string) {
		t.Helper()
		if l.told(t) == 0 {
			t.Errorf("%s: its owner's page was not told", what)
		}
		part := f.call(t, "GET", landerLivePath, nil, f.operator()).Body.String()
		for _, w := range want {
			if !strings.Contains(part, w) {
				t.Errorf("%s: the page does not show %q", what, w)
			}
		}
		if strings.Contains(part, "<b>") {
			t.Errorf("%s: a reviewer's words are markup", what)
		}
	}
	pass := func() { f.srv.landerPass(context.Background()) }
	sql := func(q string) {
		t.Helper()
		if _, err := f.pool.Exec(asUser(1), q); err != nil {
			t.Fatal(err)
		}
	}
	if code, out := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code, out)
	}
	sql(`UPDATE lander_changes SET gate_files = '{tests/goshard.py}', gate_rule = ''`)
	pass()
	l.told(t)
	answer := func(vendor, verdict string) {
		t.Helper()
		_, out := f.landerAPI(t, "POST", "/api/lander/reviews/claim", map[string]any{"key": landerTestKey, "vendor": vendor})
		r, _ := out["review"].(map[string]any)
		if r == nil {
			t.Fatal(out)
		}
		if code, out := f.landerAPI(t, "POST", "/api/lander/reviews/"+strconv.Itoa(int(r["id"].(float64)))+"/verdict",
			map[string]any{"key": landerTestKey, "lease": r["lease"], "verdict": verdict}); code != 200 || out["recorded"] != true {
			t.Fatal(code, out)
		}
	}
	ok := func(risk, why string) string {
		return `{"verdict":"approve","summary":"ok","findings":[],"risk":{"answer":"` + risk + `","why":"` + why + `"}}`
	}
	answer("claude", ok("sensitive", "It skips <b>a</b> test."))
	shows("a reviewer calls it sensitive", "Calls the change to the checks sensitive: It skips &lt;b&gt;a&lt;/b&gt; test.")
	answer("codex", ok("routine", "Only faster."))
	shows("the other calls it routine", "Calls the change to the checks routine: Only faster.")
	green = true
	pass()
	shows("its owner is asked", `data-testid="lander-needs"`, "A reviewer called it sensitive: “It skips &lt;b&gt;a&lt;/b&gt; test.”</span>", "Yes, it may change the checks")

	c, err := rt.store.Latest(sys, 7)
	if err != nil {
		t.Fatal(err)
	}
	_, lead, held, err := rt.store.Lead(sys, rt.engine.Holder, time.Now(), time.Minute)
	if err != nil || !held {
		t.Fatal(held, err)
	}
	c.State, c.Reason, c.EndedAt = lander.Landed, "", time.Now()
	if saved, err := rt.store.SaveChange(sys, lead, lander.NeedsOwner, c, time.Now()); err != nil || !saved {
		t.Fatal(saved, err)
	}
	f.srv.landerWrote()
	shows("it went on as routine", "It changed the checks, and both reviewers called that routine.")

	// The last round: the count is in what its owner reads.
	gh.pr.HeadSHA = strings.Repeat("c", 40)
	if code, out := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code, out)
	}
	sql(`UPDATE lander_changes SET round = ` + strconv.Itoa(lander.MaxRounds) + ` WHERE state = 'waiting'`)
	pass()
	shows("the last round", "Review round "+strconv.Itoa(lander.MaxRounds))
	answer("claude", `{"verdict":"block","summary":"no","findings":[{"file":"a.go","line":3,"blocking":true,"scenario":"s","evidence":"e"}]}`)
	answer("codex", ok("routine", "Only faster."))
	l.told(t)
	pass()
	shows("it was sent back too often", "Reviewers found a problem in it "+strconv.Itoa(lander.MaxRounds)+" times.")
}

// TestNoPassWaitsForThePage or fails with it: the look at what the page shows
// hangs, panics, cannot read, or has no stream to tell, and the passes go on.
// The next write is told all the same.
func TestNoPassWaitsForThePage(t *testing.T) {
	l, gh := newLanderStreams(t)
	f, rt, sys := l.f, l.f.srv.lander, l.f.srv.landerPrincipal(context.Background())
	rt.engine.GH = landerQuietGitHub{landerGitHub: gh}
	rt.engine.Now = time.Now // the page alone reads rt.now below
	store := rt.store
	change := func(what string, m lander.Mode) {
		t.Helper()
		if _, err := f.pool.Exec(asUser(1), `UPDATE lander_state SET main_sha = ''`); err != nil {
			t.Fatal(err)
		}
		f.srv.landerPass(context.Background())
		if st, err := store.State(sys); err != nil || st.MainSHA == "" {
			t.Errorf("%s: the pass did not do its work: %v", what, err)
		}
		if err := store.SetMode(sys, m, rt.cfg.Mode, "in a test", time.Now()); err != nil {
			t.Errorf("%s: a write failed: %v", what, err)
		}
		f.srv.landerWrote()
	}
	change("as it is", lander.ModeOff)
	if l.told(t) == 0 {
		t.Fatal("CONTROL: nothing is told")
	}

	stuck, hangs := make(chan struct{}), make(chan struct{}, 100)
	rt.now = func() time.Time { hangs <- struct{}{}; <-stuck; return time.Now() }
	change("the look hangs", lander.ModeShadow) // would not return if it waited
	<-hangs
	change("the look still hangs", lander.ModeOff)
	change("the look still hangs", lander.ModeShadow)
	if n := len(hangs); n != 0 {
		t.Errorf("%d more looks were begun beside the one that hangs", n)
	}
	close(stuck)
	if l.told(t) == 0 {
		t.Error("what was written while a look hung is never told")
	}

	rt.now = func() time.Time { panic("the page cannot be drawn") }
	change("the look panics", lander.ModeOff)
	if n := l.told(t); n != 0 {
		t.Errorf("FIXTURE: told %d times", n)
	}
	rt.now = time.Now
	change("after a panic", lander.ModeOff)
	if l.told(t) == 0 {
		t.Error("after a panic nothing is told any more")
	}

	closed, err := pgxpool.NewWithConfig(context.Background(), f.pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	rt.store = lander.NewPG(closed)
	change("the look cannot read", lander.ModeShadow)
	if n := l.told(t); n != 0 {
		t.Errorf("FIXTURE: told %d times", n)
	}
	rt.store = store
	change("after it could not read", lander.ModeShadow)
	if l.told(t) == 0 {
		t.Error("after a failed read nothing is told any more")
	}

	f.srv.bus = nil
	change("no event bus", lander.ModeOff)
	f.srv.WaitForPushes()
}
