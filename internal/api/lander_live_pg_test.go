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
// running.
type landerQuietGitHub struct{ *landerGitHub }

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
	return []officership.WorkflowRun{{ID: 1, Path: path, Event: event, Branch: "topic", SHA: sha, Status: "in_progress", Attempt: 1, CreatedAt: time.Now()}}, nil
}

// TestAPassThatChangedNothingTellsNobody: whole passes, with a change that
// waits. They write all the same: the lease, and every waiting change again.
func TestAPassThatChangedNothingTellsNobody(t *testing.T) {
	l, gh := newLanderStreams(t)
	rt := l.f.srv.lander
	rt.engine.GH = landerQuietGitHub{gh}
	sys := l.f.srv.landerPrincipal(context.Background())
	if code, out := l.f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code, out)
	}
	wrote := 0
	look := rt.store.Wrote
	rt.store.Wrote = func() { wrote++; look() }
	pass := func() {
		t.Helper()
		if err := rt.engine.Tick(sys); err != nil {
			t.Fatal(err)
		}
	}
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
		wrote = 0
		pass()
		if n := l.told(t); n != 0 || wrote == 0 {
			t.Errorf("quiet pass %d: %d commits, its owner was told %d times", i, wrote, n)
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

// TestEveryWriteOfTheLandersStoreIsSeen: outside PG.tx nothing in
// internal/lander writes, or an open page would not hear of it.
func TestEveryWriteOfTheLandersStoreIsSeen(t *testing.T) {
	files, err := filepath.Glob("../lander/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	begins := 0
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		begins += strings.Count(string(src), "pgx.BeginFunc(ctx, s.pool")
		for _, m := range regexp.MustCompile("pool\\.(Exec|Begin|BeginTx|SendBatch|CopyFrom|Acquire)\\(|pool\\.Query(Row)?\\(ctx, `\\s*(INSERT|UPDATE|DELETE|WITH)").FindAllString(string(src), -1) {
			t.Errorf("%s: %s is outside PG.tx", p, m)
		}
	}
	if begins != 1 {
		t.Errorf("%d transactions are begun on the pool, want tx's alone", begins)
	}
}
