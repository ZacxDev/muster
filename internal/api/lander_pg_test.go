package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officership"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/sessionwake"
	"github.com/ZacxDev/muster/internal/stepup"
)

// THE LANDER'S DOORS (lander.go, lander_tools.go, lander_page.go) over a real
// Postgres. The queue behind them is internal/lander's tests'.

const (
	landerTestKey  = "a-review-key-of-the-tests-0123456789"
	landerTestHead = "00000000000000000000000000000000000000b7"
)

// landerGitHub knows one pull request, #7, and refuses everything else.
type landerGitHub struct {
	lander.GitHub // nil: a call these tests do not expect panics
	pr            officership.PR
	org           bool
}

func (g *landerGitHub) Access(context.Context) (officership.RepoOwner, error) {
	return officership.RepoOwner{Login: "acme", Organization: g.org}, nil
}

func (g *landerGitHub) PR(_ context.Context, n int) (officership.PR, error) {
	if n != g.pr.Number {
		return officership.PR{}, errors.New("GitHub answered 404")
	}
	return g.pr, nil
}
func (g *landerGitHub) PRFiles(context.Context, int) ([]officership.File, error) {
	return []officership.File{{Path: "a_test.go", Status: "added"}}, nil
}
func (g *landerGitHub) PRComments(context.Context, int) ([]officership.Comment, error) {
	return nil, nil
}
func (g *landerGitHub) CommentTrail(context.Context, int) (officership.CommentTrail, error) {
	return officership.CommentTrail{}, nil
}
func (g *landerGitHub) PRCommits(context.Context, int) ([]officership.CommitDetail, error) {
	return nil, nil
}

func withLander(t *testing.T, s *Server, pool *pgxpool.Pool) *landerGitHub {
	t.Helper()
	gh := &landerGitHub{pr: officership.PR{Number: 7, State: "open", Title: "Make it faster", HeadSHA: landerTestHead, HeadRef: "topic", HeadRepo: "acme/widgets", BaseRef: "main", BaseRepo: "acme/widgets"}}
	clean := func() {
		for _, q := range []string{"lander_reviews", "lander_matches", "lander_records", "lander_changes", "lander_batches", "lander_events", "lander_state"} {
			if _, err := pool.Exec(authz.System(context.Background()), `DELETE FROM `+q+` WHERE owner_id = 1`); err != nil {
				t.Error(err)
			}
		}
	}
	clean()
	t.Cleanup(clean)
	if err := s.EnableLander(LanderConfig{Config: lander.Config{Repo: "acme/widgets", Base: "main", AppID: 1, Workflow: ".github/workflows/ci.yml",
		RequiredJobs: []string{"gate"}, Mode: lander.ModeShadow}, ReviewKey: landerTestKey, GitHub: gh}, lander.NewPG(pool)); err != nil {
		t.Fatal(err)
	}
	return gh
}

func newLanderFixture(t *testing.T) (f *attnFixture, ws, members string, gh *landerGitHub) {
	t.Helper()
	f, ws, _, members = newMirrorMCPFixture(t)
	return f, ws, members, withLander(t, f.srv, f.pool)
}

// hook is a machine call with the shared token, which acts as the operator.
func (f *attnFixture) landerAPI(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	w := f.call(t, method, path, strings.NewReader(string(b)), map[string]string{"X-Muster-Token": connTestHookToken, "Content-Type": "application/json"})
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w.Code, out
}

// TestTheLanderIsItsOwnersAlone: every route answers the operator, and anyone
// else exactly as a server without a Lander does.
func TestTheLanderIsItsOwnersAlone(t *testing.T) {
	f, _, members, _ := newLanderFixture(t)
	if code, out := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatalf("the operator asks: %d %v", code, out)
	}
	serve := func(uid int64, method, path string, h http.HandlerFunc) int {
		r := httptest.NewRequest(method, path, strings.NewReader("")).WithContext(asUser(uid))
		r.SetPathValue("pr", "7")
		r.SetPathValue("id", "1")
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code
	}
	for _, x := range []struct {
		method, path string
		h            http.HandlerFunc
	}{
		{"GET", "/api/lander", f.srv.requireLander(f.srv.handleLander)},
		{"GET", "/api/lander/changes/7", f.srv.requireLander(f.srv.handleLanderChange)},
		{"POST", "/api/lander/changes", f.srv.requireLander(f.srv.handleLanderAsk)},
		{"POST", "/api/lander/changes/7/hold", f.srv.requireLander(f.srv.handleLanderHold)},
		{"POST", "/api/lander/stop", f.srv.requireLander(f.srv.handleLanderStop)},
		{"POST", "/api/lander/reviews/claim", f.srv.requireLander(f.srv.handleLanderClaim)},
		{"POST", "/api/lander/reviews/1/verdict", f.srv.requireLander(f.srv.handleLanderVerdict)},
		{"GET", landerPath, f.srv.handleLanderPage},
		{"POST", landerPath + "/do", f.srv.handleLanderDo},
		{"POST", landerPath + "/allow", f.srv.handleLanderAllow},
	} {
		if code := serve(f.member, x.method, x.path, x.h); code != http.StatusNotFound {
			t.Errorf("%s %s as someone else: %d, want 404", x.method, x.path, code)
		}
		if code := serve(authz.OperatorUserID, x.method, x.path, x.h); code == http.StatusNotFound {
			t.Errorf("%s %s as its owner: 404", x.method, x.path)
		}
	}
	// And a session of another owner's.
	_, r, body := f.mirrorRPC(t, mirrorAs(members, focusSID), mcpToolCall(landRequestTool, map[string]any{"pr": 7}))
	if text, isErr := toolText(t, r); !isErr {
		t.Fatalf("a member's session asked: %s %s", text, body)
	}
}

// TestASessionAsksAndReadsWhy: land_request records the very session that
// asked, refuses a commit that is not there, and land_status shows a
// reviewer's findings.
func TestASessionAsksAndReadsWhy(t *testing.T) {
	f, ws, _, gh := newLanderFixture(t)
	call := func(tool string, args any) (string, bool) {
		t.Helper()
		_, r, body := f.mirrorRPC(t, mirrorAs(ws, focusSID), mcpToolCall(tool, args))
		if r == nil {
			t.Fatal(body)
		}
		return toolText(t, r)
	}
	if text, isErr := call(landRequestTool, map[string]any{"pr": 7, "sha": strings.Repeat("c", 40)}); !isErr || !strings.Contains(text, "not cccccccccccc") {
		t.Fatalf("another commit: %s", text)
	}
	gh.pr.HeadRepo = "someone/widgets"
	if text, isErr := call(landRequestTool, map[string]any{"pr": 7}); !isErr || !strings.Contains(text, "fork") {
		t.Fatalf("a fork: %s", text)
	}
	gh.pr.HeadRepo = "acme/widgets"
	if text, isErr := call(landRequestTool, map[string]any{"pr": 7, "merge": true}); !isErr {
		t.Fatalf("an argument of its own: %s", text)
	}
	text, isErr := call(landRequestTool, map[string]any{"pr": 7, "sha": landerTestHead})
	if isErr || !strings.Contains(text, `"created":true`) {
		t.Fatalf("asked: %s", text)
	}
	if text, _ := call(landRequestTool, map[string]any{"pr": 7}); !strings.Contains(text, `"created":false`) {
		t.Fatalf("asked twice: %s", text)
	}
	c, err := f.srv.lander.store.Latest(asUser(1), 7)
	if err != nil || c.AskHost != "ws" || c.AskSession != focusSID || !c.HasTests {
		t.Fatalf("queued as %+v, %v", c, err)
	}

	// The reviewers answer, through their own door.
	sys := f.srv.landerPrincipal(context.Background())
	st, lead, ok, err := f.srv.lander.store.Lead(sys, "test", time.Now(), time.Minute)
	if err != nil || !ok {
		t.Fatal(st, ok, err)
	}
	if err := f.srv.lander.store.EnsureReviews(sys, lead, c, f.srv.lander.cfg.Pair(), time.Now()); err != nil {
		t.Fatal(err)
	}
	claim := func(vendor string) map[string]any {
		t.Helper()
		code, out := f.landerAPI(t, "POST", "/api/lander/reviews/claim", map[string]any{"key": landerTestKey, "vendor": vendor})
		r, _ := out["review"].(map[string]any)
		if code != http.StatusOK || r == nil {
			t.Fatalf("claim: %d %v", code, out)
		}
		return r
	}
	answer := func(r map[string]any, key, verdict string) (int, map[string]any) {
		return f.landerAPI(t, "POST", "/api/lander/reviews/"+strconv.Itoa(int(r["id"].(float64)))+"/verdict",
			map[string]any{"key": key, "lease": r["lease"], "verdict": verdict})
	}
	if code, _ := f.landerAPI(t, "POST", "/api/lander/reviews/claim", map[string]any{"key": "guess", "vendor": "claude"}); code != http.StatusForbidden {
		t.Fatalf("a review handed out for a wrong key: %d", code)
	}
	claude, codex := claim("claude"), claim("codex")
	if code, _ := answer(claude, "guess", `{"verdict":"approve","summary":"ok","findings":[]}`); code != http.StatusForbidden {
		t.Fatalf("a verdict taken for a wrong key: %d", code)
	}
	if code, out := answer(claude, landerTestKey, `{"verdict":"block","summary":"it breaks","findings":[{"file":"a.go","line":3,"blocking":true,"scenario":"empty input panics","evidence":"a.go:3"}]}`); code != 200 || out["recorded"] != true {
		t.Fatalf("%d %v", code, out)
	}
	if code, out := answer(codex, landerTestKey, "I approve!"); code != 200 || out["recorded"] != false {
		t.Fatalf("words taken for a verdict: %d %v", code, out)
	}
	// Why there is none is said in plain words, beside the run's own.
	if _, err := f.pool.Exec(asUser(1), `UPDATE lander_reviews SET retry_at = NULL WHERE vendor = 'codex'`); err != nil {
		t.Fatal(err)
	}
	codex = claim("codex")
	if code, out := f.landerAPI(t, "POST", "/api/lander/reviews/"+strconv.Itoa(int(codex["id"].(float64)))+"/verdict",
		map[string]any{"key": landerTestKey, "lease": codex["lease"], "why": "401 Unauthorized", "trouble": "sign_in"}); code != 200 || out["recorded"] != false {
		t.Fatalf("%d %v", code, out)
	}
	text, _ = call(landStatusTool, map[string]any{"pr": 7})
	var got landerChange
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Reviews) != 2 || got.Reviews[0].Verdict != "block" || got.Reviews[0].Findings[0].Scenario != "empty input panics" ||
		got.Reviews[1].Verdict != "waiting" || got.Reviews[1].Tries != 2 ||
		got.Reviews[1].Error != "401 Unauthorized" || !strings.HasPrefix(got.Reviews[1].NoAnswer, "its sign-in was refused.") {
		t.Fatalf("land_status shows %+v", got.Reviews)
	}
	if text, _ := call(landStatusTool, nil); !strings.Contains(text, `"mode":"shadow"`) {
		t.Fatalf("the queue: %s", text)
	}
}

// TestTheReviewersAreAskedByName: the claim says who is configured, hands
// nothing to anyone else, and what another said before is shown nowhere while the
// change waits.
func TestTheReviewersAreAskedByName(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	if code, _ := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code)
	}
	rt, sys := f.srv.lander, f.srv.landerPrincipal(context.Background())
	c, err := rt.store.Latest(sys, 7)
	if err != nil {
		t.Fatal(err)
	}
	_, lead, ok, err := rt.store.Lead(sys, "test", time.Now(), time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := rt.store.EnsureReviews(sys, lead, c, []string{"claude", "claude-b", "codex"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	rt.cfg.Reviewers = []string{"claude", "claude-b"}
	for vendor, want := range map[string]bool{"": false, "claude": true, "claude-b": true, "codex": false} {
		code, out := f.landerAPI(t, "POST", "/api/lander/reviews/claim", map[string]any{"key": landerTestKey, "vendor": vendor})
		if names, _ := json.Marshal(out["reviewers"]); code != http.StatusOK || string(names) != `["claude","claude-b"]` || (out["review"] != nil) != want {
			t.Errorf("%q: %d %v", vendor, code, out)
		}
	}
	_, got, err := f.srv.landerLatest(sys, 7)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range got.Reviews {
		names = append(names, r.Reviewer)
	}
	if !slices.Equal(names, []string{"claude", "claude-b"}) {
		t.Errorf("it shows the reviews of %v", names)
	}
	v, err := f.srv.landerView(sys)
	if err != nil || !slices.Equal(v.Reviewers, []string{"claude", "claude-b"}) || len(v.Queue) != 1 || len(v.Queue[0].Reviews) != 2 {
		t.Errorf("the queue: %+v, %v", v, err)
	}
}

// TestTheReviewersAreAskedAboutAChangeToTheChecks over the API: an older run, which
// answers without, is heard all the same, and its silence is kept as that. The
// session that asked does not read which reviewer called it what.
func TestTheReviewersAreAskedAboutAChangeToTheChecks(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	rt, sys := f.srv.lander, f.srv.landerPrincipal(context.Background())
	if code, _ := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code)
	}
	if _, err := f.pool.Exec(asUser(1), `UPDATE lander_changes SET gate_files = '{tests/goshard.py}', gate_rule = ''`); err != nil {
		t.Fatal(err)
	}
	c, err := rt.store.Latest(sys, 7)
	if err != nil {
		t.Fatal(err)
	}
	_, lead, ok, err := rt.store.Lead(sys, "test", time.Now(), time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := rt.store.EnsureReviews(sys, lead, c, rt.cfg.Pair(), time.Now()); err != nil {
		t.Fatal(err)
	}
	for vendor, risk := range map[string]string{"claude": `,"risk":{"answer":"sensitive","why":"It skips a test."}`, "codex": ""} {
		_, out := f.landerAPI(t, "POST", "/api/lander/reviews/claim", map[string]any{"key": landerTestKey, "vendor": vendor})
		r, _ := out["review"].(map[string]any)
		if r == nil || r["risk"] != true {
			t.Fatalf("%s is handed %v", vendor, out)
		}
		if code, out := f.landerAPI(t, "POST", "/api/lander/reviews/"+strconv.Itoa(int(r["id"].(float64)))+"/verdict",
			map[string]any{"key": landerTestKey, "lease": r["lease"], "verdict": `{"verdict":"approve","summary":"ok","findings":[]` + risk + `}`}); code != 200 || out["recorded"] != true {
			t.Fatalf("%s: %d %v", vendor, code, out)
		}
	}
	rs, err := rt.store.Reviews(sys, []int64{c.ID})
	if err != nil || len(rs) != 2 || rs[0].Verdict.Risk == nil || rs[0].Verdict.Risk.Why != "It skips a test." || rs[1].Verdict.Risk != nil {
		t.Fatalf("kept as %+v, %v", rs, err)
	}
	_, got, err := f.srv.landerLatest(sys, 7)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(got); strings.Contains(string(b), "sensitive") || strings.Contains(string(b), "skips a test") {
		t.Fatalf("a session reads %s", b)
	}
	if sheet := landerDetails(c, got); !strings.Contains(sheet, "Calls the change to the checks sensitive: It skips a test.") {
		t.Fatalf("its owner reads %s", sheet)
	}
}

// landerDo presses one of the page's buttons as the operator.
func (f *attnFixture) landerDo(t *testing.T, v url.Values) *httptest.ResponseRecorder {
	t.Helper()
	body, hdr := form(v)
	return f.call(t, "POST", landerDoor(v), body, merge(f.operator(), hdr))
}

// landerDoor is where the page sends button v.
func landerDoor(v url.Values) string {
	if strings.Contains(landerButton("x", v.Get("do")), `action="/lander/allow"`) {
		return "/lander/allow"
	}
	return "/lander/do"
}

// TestLettingAnythingThroughNeedsAFreshSignIn: an agent that drives the
// signed-in browser can slow the Lander down and nothing else. Each button that
// lets something through is refused on a stale sign-in, with the page and its
// dialog, and is not taken at the other door either.
func TestLettingAnythingThroughNeedsAFreshSignIn(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	if code, _ := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code)
	}
	store := f.srv.lander.store
	c, err := store.Latest(asUser(1), 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Hold(asUser(1), c.ID, lander.ByOwner, time.Now()); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(c.ID, 10)
	f.srv.stepUpClock = func() time.Time { return time.Now().Add(stepup.Window() + time.Minute) }
	press := func(path, do string) *httptest.ResponseRecorder {
		body, hdr := form(url.Values{"do": {do}, "id": {id}})
		return f.call(t, "POST", path, body, merge(f.operator(), hdr))
	}
	for _, do := range []string{"start", "release", "end", "allow", "again", "allow_gate", "confirm-rule"} {
		w := press("/lander/allow", do)
		if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" || !says(w.Body.String(), LanderStepUp) || !strings.Contains(w.Body.String(), "window.musterStepUpForms") {
			t.Errorf("%s on a stale sign-in: %d", do, w.Code)
		}
		if w := press("/lander/do", do); w.Code != http.StatusBadRequest {
			t.Errorf("%s at the door without the sign-in: %d", do, w.Code)
		}
		if b := landerButton("x", do); !strings.Contains(b, `action="/lander/allow"`) || !strings.Contains(b, "data-step-up-form") {
			t.Errorf("%s: its button does not ask for the sign-in: %s", do, b)
		}
	}
	st, err := store.State(asUser(1))
	if err != nil {
		t.Fatal(err)
	}
	if c, _ = store.Latest(asUser(1), 7); !c.Held || st.Mode(lander.ModeShadow) != lander.ModeShadow {
		t.Fatal("it was let through")
	}
	// What slows it down needs none.
	for _, do := range []string{"hold", "practise", "stop", "withdraw"} {
		if w := press("/lander/do", do); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "said") {
			t.Errorf("%s: %d %s", do, w.Code, w.Header().Get("Location"))
		}
	}
	// The stops made here are told like any other.
	select {
	case <-f.srv.lander.kick:
	default:
		t.Error("no pass was asked for after a stop on the page")
	}
	_, es, _, err := store.Report(asUser(1), time.Now().Add(time.Minute))
	if err != nil || !slices.ContainsFunc(es, func(e lander.Event) bool {
		return e.Kind == lander.EventMode && e.Tell && e.Detail == "off" && strings.Contains(e.Text, "button on the Lander's page")
	}) {
		t.Errorf("a stop on the page is not told: %+v, %v", es, err)
	}
	f.srv.stepUpClock = nil
	if w := press("/lander/allow", "start"); w.Code != http.StatusSeeOther {
		t.Fatalf("start on a fresh sign-in: %d", w.Code)
	}
	select { // told at once, and by name
	case <-f.srv.lander.kick:
	default:
		t.Error("no pass was asked for after a start on the page")
	}
	if _, es, _, err := store.Report(asUser(1), time.Now().Add(time.Minute)); err != nil || !slices.ContainsFunc(es, func(e lander.Event) bool {
		return e.Kind == lander.EventMode && e.Tell && e.Detail == "on" && strings.Contains(e.Text, "was started")
	}) {
		t.Errorf("a start on the page is not told: %+v, %v", es, err)
	}
}

// TestAYesCarriesItsQuestion: the page's button says which question it showed. One
// from a page that shows another, or from an older page that says none, is refused
// and told so.
func TestAYesCarriesItsQuestion(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	if code, _ := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code)
	}
	if _, err := f.pool.Exec(asUser(1), `UPDATE lander_changes SET state = 'needs_owner', kind = 'gate', reason = 'x', waiting_on = '', gate_files = '{a}', gate_shown = '{4:0,4:1}'`); err != nil {
		t.Fatal(err)
	}
	c, err := f.srv.lander.store.Latest(asUser(1), 7)
	if err != nil {
		t.Fatal(err)
	}
	page := f.call(t, "GET", "/lander", nil, f.operator()).Body.String()
	if !strings.Contains(page, `name="shown" value="4:0,4:1"`) {
		t.Fatal("the button does not say what its question showed")
	}
	id := strconv.FormatInt(c.ID, 10)
	for name, v := range map[string]url.Values{
		"an older page":    {"do": {"allow_gate"}, "id": {id}},
		"another question": {"do": {"allow_gate"}, "id": {id}, "shown": {"none"}},
		"half of it":       {"do": {"allow_gate"}, "id": {id}, "shown": {"4:0"}},
	} {
		w := f.landerDo(t, v)
		if at := w.Header().Get("Location"); w.Code != http.StatusSeeOther || at != "/lander?said=question" {
			t.Errorf("%s: %d %s", name, w.Code, at)
		}
		if c, _ = f.srv.lander.store.Latest(asUser(1), 7); c.State != lander.NeedsOwner || c.GateAllowed {
			t.Fatalf("%s: it was taken", name)
		}
	}
	if said := f.call(t, "GET", "/lander?said=question", nil, f.operator()).Body.String(); !strings.Contains(said, "This question has changed. Read it again.") {
		t.Error("the page does not say why")
	}
	if w := f.landerDo(t, url.Values{"do": {"allow_gate"}, "id": {id}, "shown": {"4:0,4:1"}}); w.Header().Get("Location") != "/lander" {
		t.Fatalf("the page as it is: %d %s", w.Code, w.Header().Get("Location"))
	}
	if c, _ = f.srv.lander.store.Latest(asUser(1), 7); !c.GateAllowed {
		t.Fatal("it was not taken")
	}
}

// TestAStopWithATokenIsToldAtOnce, not at the next pass.
func TestAStopWithATokenIsToldAtOnce(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	if code, _ := f.landerAPI(t, "POST", "/api/lander/stop", nil); code != http.StatusOK {
		t.Fatal(code)
	}
	select {
	case <-f.srv.lander.kick:
	default:
		t.Fatal("no pass was asked for")
	}
	_, es, _, err := f.srv.lander.store.Report(asUser(1), time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	told := false
	for _, e := range es {
		told = told || e.Kind == lander.EventMode && e.Tell && strings.Contains(e.Text, "with an access key")
	}
	if !told {
		t.Fatalf("no notice of the stop: %+v", es)
	}
}

// TestACannotIsTakenOnlyAsOneOfTheTwo.
func TestACannotIsTakenOnlyAsOneOfTheTwo(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	for _, bad := range []any{map[string]any{"kind": "approve"}, map[string]any{"kind": "unseen"}} {
		if code, _ := f.landerAPI(t, "POST", "/api/lander/reviews/1/verdict", map[string]any{"key": landerTestKey, "lease": "l", "cannot": bad}); code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", bad, code)
		}
	}
}

// TestOnlyThePageLetsAnythingThrough: a token stops and holds; starting and
// letting go need the browser, from muster's own page.
func TestOnlyThePageLetsAnythingThrough(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	if code, _ := f.landerAPI(t, "POST", "/api/lander/changes", map[string]any{"pr": 7}); code != http.StatusCreated {
		t.Fatal(code)
	}
	mode := func() lander.Mode {
		st, err := f.srv.lander.store.State(asUser(1))
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode(lander.ModeShadow)
	}
	change := func() lander.Change {
		c, err := f.srv.lander.store.Latest(asUser(1), 7)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if code, _ := f.landerAPI(t, "POST", "/api/lander/stop", nil); code != 200 || mode() != lander.ModeOff {
		t.Fatalf("stop: %d, mode %s", code, mode())
	}
	if code, _ := f.landerAPI(t, "POST", "/api/lander/changes/7/hold", nil); code != 200 || !change().Held {
		t.Fatalf("hold: %d", code)
	}
	id := strconv.FormatInt(change().ID, 10)
	rs, err := f.srv.lander.store.Records(asUser(1))
	if err != nil || len(rs) != 1 || rs[0].By != lander.ByToken {
		t.Fatalf("%+v, %v", rs, err)
	}
	release := url.Values{"do": {landerDoRelease}, "records": {strconv.FormatInt(rs[0].ID, 10)}, "id": {id}}
	for _, v := range []url.Values{{"do": {landerDoStart}}, release} {
		body, hdr := form(v)
		if w := f.call(t, "POST", landerDoor(v), body, merge(hdr, map[string]string{"X-Muster-Token": connTestHookToken})); w.Code < 300 {
			t.Fatalf("a token pressed %v: %d", v, w.Code)
		}
		body, _ = form(v)
		cross := merge(merge(f.operator(), hdr), map[string]string{"Origin": "https://elsewhere.example"})
		if w := f.call(t, "POST", landerDoor(v), body, cross); w.Code < 400 {
			t.Fatalf("another site pressed %v: %d", v, w.Code)
		}
	}
	if mode() != lander.ModeOff || !change().Held {
		t.Fatal("it was let through")
	}
	if w := f.landerDo(t, url.Values{"do": {landerDoStart}}); w.Code != http.StatusSeeOther || mode() != lander.ModeOn {
		t.Fatalf("start: %d, mode %s", w.Code, mode())
	}
	stale := maps.Clone(release)
	stale["id"] = []string{"999999"} // the page showed another request
	if w := f.landerDo(t, stale); !strings.Contains(w.Header().Get("Location"), "said=changed") || !change().Held {
		t.Fatalf("released another request than the page showed: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := f.landerDo(t, release); w.Code != http.StatusSeeOther || change().Held {
		t.Fatalf("release: %d", w.Code)
	}
	if w := f.landerDo(t, url.Values{"do": {lander.DecisionAllow}, "id": {id}}); !strings.Contains(w.Header().Get("Location"), "said=changed") || change().OwnerAllowed {
		t.Fatalf("overruling reviewers that have not spoken: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := f.landerDo(t, url.Values{"do": {"merge"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("a button that is not there: %d", w.Code)
	}
}

// TestTheLandersPageIsPlain: every kind of change in its place, and nothing
// technical above the ⓘ.
func TestTheLandersPageIsPlain(t *testing.T) {
	now := time.Date(2000, 1, 5, 12, 0, 0, 0, time.UTC)
	mk := func(id int64, st lander.ChangeState, more func(*lander.Change)) lander.Change {
		c := lander.Change{ID: id, PR: 4000 + int(id), HeadSHA: landerTestHead, Title: "Title " + strconv.Itoa(int(id)), State: st, Round: 1, EndedAt: now.Add(-3 * time.Hour), AskedBy: "a session"}
		if more != nil {
			more(&c)
		}
		return c
	}
	held := []lander.Record{
		{ID: 71, Kind: lander.RecordHold, By: lander.ByOwner, PR: 4005, Title: "Title 5", Reaches: []lander.Reach{{PR: 4005, Title: "Title 5", How: lander.HowOrigin, Request: 5, Blocks: true, Only: true},
			{PR: 4002, Title: "Title 2", How: "commit", Request: 2, Blocks: true, Only: true, Live: true}, {PR: 4010, Title: "Title 10", How: "commit", Request: 10, Blocks: true}, {PR: 4001, How: "files", Request: 1, Let: true}}},
		{ID: 72, Kind: lander.RecordRefusal, By: lander.ByOwner, PR: 4099, Title: "An old one", Reaches: []lander.Reach{{PR: 4099, How: lander.HowOrigin, Request: 99, Blocks: true, Only: true}, {PR: 4010, Title: "Title 10", How: lander.HowFiles, Request: 10, Blocks: true}}},
	}
	v := landerView{held: held, Mode: lander.ModeOn, Rule: lander.RuleEdited, batch: &lander.Batch{Size: 2}, state: lander.State{RuleNow: "f00d"},
		live: []lander.Change{mk(1, lander.InBatch, nil), mk(2, lander.Waiting, func(c *lander.Change) { c.WaitingOn, c.Held = "Two reviewers are reading it.", true }),
			mk(3, lander.NeedsOwner, func(c *lander.Change) { c.Kind, c.Reason = lander.KindReview, "A reviewer found a problem again." }),
			mk(4, lander.NeedsOwner, func(c *lander.Change) { c.Kind, c.Reason = lander.KindUnclear, "Its tests gave no clear answer." }),
			mk(5, lander.Waiting, func(c *lander.Change) { c.Held, c.WaitingOn = true, "You put it on hold." }),
			mk(8, lander.NeedsOwner, func(c *lander.Change) {
				c.Kind, c.Reason, c.GateFiles = lander.KindGate, "A reviewer called it sensitive: “It lets a failed & skipped test through.”", []string{"internal/gate.yml"}
			}),
			mk(9, lander.NeedsOwner, func(c *lander.Change) {
				c.Kind, c.Reason = lander.KindUnseen, "The reviewers cannot be shown all of it: internal/tool (it is not text)"
			}),
			mk(10, lander.NeedsOwner, func(c *lander.Change) {
				c.Kind, c.Reason, c.Held = lander.KindUnclear, "Its tests gave no clear answer.", true
			})},
		recent: []lander.Change{mk(6, lander.Landed, nil), mk(11, lander.Landed, func(c *lander.Change) { c.GateFiles = []string{"internal/gate.yml"} }),
			mk(12, lander.Landed, func(c *lander.Change) { c.GateFiles, c.GateAllowed = []string{"internal/gate.yml"}, true }), mk(7, lander.Rejected, func(c *lander.Change) {
				c.Reason, c.CheckName, c.CheckURL = "A test failed.", "test (postgres, shard 3)", "https://example.test/job"
			})}}
	for _, c := range append(append([]lander.Change{}, v.live...), v.recent...) {
		v.Queue = append(v.Queue, landerChangeOf(c, []lander.Review{{ChangeID: c.ID, Vendor: "codex", State: lander.ReviewBlock,
			Verdict: lander.Verdict{Verdict: "block", Summary: "<script>alert(1)</script>", Findings: []lander.Finding{{File: "internal/x.go", Line: 3, Blocking: true, Scenario: "s", Evidence: "e"}}}}}, held))
	}
	markup := landerPageHTML(v, "", now)
	if strings.Contains(markup, "<script>alert") {
		t.Fatal("a reviewer's words are markup")
	}
	if !strings.Contains(markup, "internal/x.go:3") || !strings.Contains(markup, "test (postgres, shard 3)") {
		t.Fatal("the details are nowhere on the page")
	}
	top := stripSheets(markup)
	for _, tech := range []string{"#400", landerTestHead[30:], "http", "postgres", "internal/", "codex", "f00d ", "pull request", "branch", "commit", "main_ci", "SHA"} {
		if strings.Contains(strings.ReplaceAll(top, `value="f00d"`, ""), tech) {
			t.Errorf("the page's top layer says %q", tech)
		}
	}
	noJargonInTopLayer(t, "the Lander's page", markup)
	for id, want := range map[string][]string{
		"1":  {"together with the others", `value="hold"`},
		"2":  {"Two reviewers are reading it.", `value="hold"`, "You held “Title 5”. This one has the same work in it.", "Let this version go on", "it waits again", `name="id" value="2"`},
		"3":  {"Land it anyway", "Check it again", "Turn it down"},
		"4":  {"Check it again", "Turn it down"},
		"5":  {"You held “Title 5”.", "Let this version go on", `name="id" value="5"`, "Take it out"},
		"8":  {"A reviewer called it sensitive: “It lets a failed &amp; skipped test through.”", "Yes, it may change the checks", "Turn it down"},
		"11": {"Landed 3 hours ago. It changed the checks, and both reviewers called that routine."},
		"9":  {"Part of it cannot be shown", "I looked at it, go on", "they judge the rest", "Turn it down"},
		"10": {"Check it again", "You held “Title 5”.", "You turned “An old one” down. This one changes mostly the same files", "from all 2, as it is now", `name="records" value="71,72"`},
		"6":  {"Landed 3 hours ago."},
		"12": {"Landed 3 hours ago."},
		"7":  {"A test failed. (3 hours ago)"},
	} {
		_, row, ok := strings.Cut(top, `data-lander-change="`+id+`"`)
		if !ok {
			t.Fatalf("change %s is not on the page", id)
		}
		row, _, _ = strings.Cut(row, "</li>")
		for _, w := range want {
			if !strings.Contains(row, w) {
				t.Errorf("change %s does not say %q", id, w)
			}
		}
		if id != "11" && strings.Contains(row, "called that routine") {
			t.Errorf("change %s is said to be routine", id)
		}
		if slices.Contains([]string{"4", "8", "10"}, id) && strings.Contains(row, "Land it anyway") {
			t.Errorf("change %s may be landed anyway", id)
		}
	}
	// What was held or turned down stays in sight when its change is gone.
	if _, rest, ok := strings.Cut(top, "You held or turned down"); !ok || !strings.Contains(rest, "You turned “An old one” down.") || !strings.Contains(rest, `name="frees" value="2,5"`) || !strings.Contains(rest, "It keeps back: “Title 5”, “Title 2”. You let one version go on already. Ending it frees all of that, and everything pushed to it later.") {
		t.Error("a refusal of a change that is gone is nowhere on the page")
	}
	// One button for all that stops a change, and a word about a hold that is old.
	if _, row, _ := strings.Cut(top, `data-lander-change="10"`); strings.Count(strings.SplitN(row, "</li>", 2)[0], "Let this version go on") != 1 {
		t.Error("a change that two things stop has not one button")
	}
	for at, want := range map[time.Time]bool{now.Add(-6 * 24 * time.Hour): false, now.Add(-8 * 24 * time.Hour): true} {
		if got := strings.Contains(landerRecordHTML(lander.Record{ID: 1, PR: 1, Title: "T", By: lander.ByOwner, At: at}, now), "Do you still need it?"); got != want {
			t.Errorf("a hold of %s: asked %v", now.Sub(at), got)
		}
	}
	// The first rule is the owner's to confirm, told what could not be read.
	first := landerPageHTML(landerView{Mode: lander.ModeOn, Rule: lander.RuleUnconfirmed, state: lander.State{RuleNow: "f00d", RuleHidden: true}}, "", now)
	noJargonInTopLayer(t, "the Lander's page, before the rule is confirmed", first)
	for _, want := range []string{"You have not confirmed the rule", "could not read one part of it: who else may pass it", `value="confirm-rule"`, "Bypass list"} {
		if !strings.Contains(first, want) {
			t.Errorf("the unconfirmed rule does not say %q", want)
		}
	}
	for m, want := range map[lander.Mode]string{lander.ModeOff: "Start landing", lander.ModeShadow: "Start landing", lander.ModeOn: "Stop"} {
		if got := landerPageHTML(landerView{Mode: m}, "", now); !strings.Contains(got, want) {
			t.Errorf("mode %s: no %q", m, want)
		}
	}
}

// TestAnOrganizationsRepositoryDoesNotStart without the names of its owner.
func TestAnOrganizationsRepositoryDoesNotStart(t *testing.T) {
	f, _, _, gh := newLanderFixture(t)
	gh.org = true
	cfg := f.srv.lander.cfg
	cfg.GitHub = gh
	if err := f.srv.EnableLander(cfg, f.srv.lander.store); !errors.Is(err, lander.ErrNobody) {
		t.Fatalf("it starts: %v", err)
	}
	cfg.OwnerLogins = []string{"someone"}
	if err := f.srv.EnableLander(cfg, f.srv.lander.store); err != nil {
		t.Fatal(err)
	}
}

// TestThePageIsServedToItsOwner, linked from their Account page.
func TestThePageIsServedToItsOwner(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	if w := f.call(t, "GET", landerPath, nil, f.operator()); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Practising") {
		t.Fatalf("%d", w.Code)
	}
	r := httptest.NewRequest("GET", accountPath, nil)
	if !strings.Contains(f.srv.accountLanderSection(r.WithContext(asUser(1))), `href="`+landerPath+`"`) || f.srv.accountLanderSection(r.WithContext(asUser(f.member))) != "" {
		t.Fatal("the Account page's link is wrong")
	}
}

// TestTheLanderTellsItsOwnerWithANotice: pushed, but for a slow reviewer,
// which is only listed. (One whose sign-in was refused waits for its owner.)
func TestTheLanderTellsItsOwnerWithANotice(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	sys := f.srv.landerPrincipal(context.Background())
	for news, wantPush := range map[string]bool{lander.EventDirect: true, lander.EventReview: false, lander.EventReview + " " + landverdict.SignIn: true} {
		kind, detail, _ := strings.Cut(news, " ")
		before := len(f.pusher.to(ep("attn-operator")))
		if err := (landerVoice{f.srv}).TellOwner(sys, lander.Event{Kind: kind, Detail: detail, Text: "news of " + news}); err != nil {
			t.Fatal(err)
		}
		f.srv.WaitForPushes()
		if got := len(f.pusher.to(ep("attn-operator"))) > before; got != wantPush {
			t.Errorf("%s: pushed %v, want %v", news, got, wantPush)
		}
		if sent := f.pusher.to(ep("attn-operator")); wantPush && !strings.Contains(fmt.Sprint(sent[len(sent)-1]), "the Lander has news for you") {
			t.Errorf("%s: the push reads %v", news, sent[len(sent)-1])
		}
		open, err := f.attn.Open(asUser(1))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, a := range open {
			found = found || a.Question == "news of "+news
		}
		if !found {
			t.Errorf("%s: no notice", news)
		}
	}
}

// TestTheLandersQuestionEndsWithItsChange: the question about a change stays,
// without a deadline, while the change needs its owner; one asked again is one
// card; and it closes by itself once the change does not, its notification with
// it. Another change's question and every other notice stay.
func TestTheLandersQuestionEndsWithItsChange(t *testing.T) {
	f, _, _, _ := newLanderFixture(t)
	f.noNotices(t)
	sys, v := f.srv.landerPrincipal(context.Background()), landerVoice{f.srv}
	tell := func(kind, key, text string) {
		t.Helper()
		if err := v.TellOwner(sys, lander.Event{Kind: kind, Key: key, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	open := func() (out []string) {
		t.Helper()
		as, err := f.attn.Open(asUser(1))
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range as {
			out = append(out, a.Question)
			if stays := strings.HasPrefix(a.Question, "change"); a.StaysOpen() != stays {
				t.Errorf("%q has no deadline: %v, want %v", a.Question, a.StaysOpen(), stays)
			}
		}
		slices.Sort(out)
		return out
	}
	want := func(when string, settle []int64, qs ...string) {
		t.Helper()
		if err := v.SettleOwner(sys, settle); err != nil {
			t.Fatal(err)
		}
		if got := open(); !slices.Equal(got, qs) {
			t.Errorf("%s: open %q, want %q", when, got, qs)
		}
	}
	tell(lander.EventOwner, "owner:5:100", "change 5")
	tell(lander.EventOwner, "owner:55:100", "change 55")
	tell(lander.EventRule, "rule:1:x", "the rule is off")
	want("both need the owner", []int64{5, 55}, "change 5", "change 55", "the rule is off")
	tell(lander.EventOwner, "owner:5:200", "change 5 again")
	want("one asked again", []int64{5, 55}, "change 5 again", "change 55", "the rule is off")
	as, _ := f.attn.Open(asUser(1))
	want("#5 was decided", []int64{55}, "change 55", "the rule is off")
	for _, a := range as {
		if a.Question != "change 5 again" {
			continue
		}
		got, err := f.attn.Get(asUser(1), a.ID)
		if err != nil || got.CancelledBy != "system" || got.Status != "cancelled" {
			t.Errorf("closed as %s by %q: %v", got.Status, got.CancelledBy, err)
		}
	}
	want("nothing needs the owner", nil, "the rule is off")
}

// TestTheScoreboardIsOnePageRewritten: private, the same page every time, and
// made again when its owner deleted it.
func TestTheScoreboardIsOnePageRewritten(t *testing.T) {
	var store *pages.PGStore
	f, _, _, _ := newMirrorMCPFixture(t, func(ext *Extensions, pool *pgxpool.Pool) {
		store = pages.NewPG(pool)
		ext.Pages = store
	})
	withLander(t, f.srv, f.pool)
	sys := f.srv.landerPrincipal(context.Background())
	from := lander.WeekStart(time.Now()).AddDate(0, 0, -7)
	first, err := f.srv.publishScoreboard(sys, lander.State{}, from, from.AddDate(0, 0, 7))
	if err != nil || first <= 0 {
		t.Fatal(first, err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM pages WHERE id >= $1`, first)
	})
	again, err := f.srv.publishScoreboard(sys, lander.State{PageID: first, WatchedAt: from.Add(-time.Hour)}, from, from.AddDate(0, 0, 7))
	if err != nil || again != first {
		t.Fatalf("written as page %d after %d: %v", again, first, err)
	}
	v, err := store.Version(sys, first, 0)
	if err != nil || v.Version != 2 || !strings.Contains(v.Blocks[0].Text, "Not measured: the Lander was not landing changes that week") {
		t.Fatalf("version %d: %v", v.Version, err)
	}
	if _, err := store.Version(asUser(f.member), first, 0); !errors.Is(err, pages.ErrNotFound) {
		t.Fatalf("someone else reads it: %v", err)
	}
}

// TestTheSessionThatAskedIsTold in muster's words, once its window is idle.
func TestTheSessionThatAskedIsTold(t *testing.T) {
	f := newWakeFixture(t)
	n := sessionwake.New{Kind: sessionwake.KindChangeOutcome, Component: "rejected-review", Count: 7, Host: "tower", Session: routeSID}
	if !f.srv.fileWake(f.ownerCtx(), f.owner, n) {
		t.Fatal("no wake was filed")
	}
	f.srv.WaitForAttentionDeliveries()
	f.tick(t)
	if got := f.onePaste(t); !strings.Contains(got, "did not land #7: a reviewer found a problem") || !strings.Contains(got, "land_status{pr: 7}") {
		t.Fatalf("it was told %q", got)
	}
	for _, bad := range []sessionwake.New{{Kind: n.Kind, Count: 7, Host: "tower", Session: routeSID}, {Kind: n.Kind, Component: "landed", Host: "tower", Session: routeSID},
		{Kind: n.Kind, Component: "landed", Count: 7, OperatorText: "words", Host: "tower", Session: routeSID}} {
		if bad.Valid() == nil {
			t.Errorf("a wake %+v is valid", bad)
		}
	}
	// Every end has its own words.
	seen := map[string]bool{}
	for _, c := range []lander.Change{{State: lander.Landed}, {State: lander.WouldLand}, {State: lander.Moved}, {State: lander.Gone}, {State: lander.NeedsOwner},
		{State: lander.Rejected, Kind: lander.KindChecks}, {State: lander.Rejected, Kind: lander.KindReview}, {State: lander.Rejected, Kind: lander.KindConflict},
		{State: lander.Rejected, Kind: lander.KindOwner}, {State: lander.Rejected, Kind: lander.KindSize}} {
		line := landerOutcomeLine(c.Outcome(), 7, "")
		if seen[line] || strings.HasPrefix(line, "the request this session made to land") {
			t.Errorf("%s has no words of its own: %q", c.Outcome(), line)
		}
		seen[line] = true
	}
}

// TestANoticeThatIsOutOfDateIsNotSent: the session was busy when its request
// ended. By the time it is idle it has pushed and asked again, or the owner has
// decided: what it would be told to do is done. Looked at when the line is
// queued in its window and again when it is pasted.
func TestANoticeThatIsOutOfDateIsNotSent(t *testing.T) {
	old, cur := strings.Repeat("a", 40), strings.Repeat("b", 40)
	now := time.Now()
	for name, c := range map[string]struct {
		word   string
		newest lander.Change // the pull request's newest request when it is sent
		sent   bool
	}{
		"moved, asked again":               {"moved", lander.Change{HeadSHA: cur, State: lander.Waiting}, false},
		"moved, asked again and landed":    {"moved", lander.Change{HeadSHA: cur, State: lander.Landed}, false},
		"moved, and nobody asked":          {"moved", lander.Change{HeadSHA: old, State: lander.Moved}, true},
		"sent back, asked again":           {"rejected-checks", lander.Change{HeadSHA: cur, State: lander.Waiting}, false},
		"sent back, asked for it as it is": {"rejected-checks", lander.Change{HeadSHA: old, State: lander.Waiting}, false},
		"sent back":                        {"rejected-checks", lander.Change{HeadSHA: old, State: lander.Rejected, Kind: lander.KindChecks}, true},
		"sent back twice for the same":     {"rejected-checks", lander.Change{HeadSHA: cur, State: lander.Rejected, Kind: lander.KindChecks}, false},
		"gone, opened and asked again":     {"gone", lander.Change{HeadSHA: cur, State: lander.InBatch}, false},
		"needs its owner, who decided":     {"needs-owner", lander.Change{HeadSHA: old, State: lander.Waiting}, false},
		"needs its owner":                  {"needs-owner", lander.Change{HeadSHA: old, State: lander.NeedsOwner}, true},
		"held, and let go":                 {lander.WaitHeld, lander.Change{HeadSHA: old, State: lander.Waiting}, false},
		"held":                             {lander.WaitHeld, lander.Change{HeadSHA: old, State: lander.Waiting, Held: true}, true},
		"waited a day, goes on":            {lander.WaitsLong, lander.Change{HeadSHA: old, State: lander.Waiting, WaitSince: now.Add(-time.Hour)}, false},
		"waits for a day":                  {lander.WaitsLong, lander.Change{HeadSHA: old, State: lander.Waiting, WaitSince: now.Add(-25 * time.Hour)}, true},
		"landed, and more was asked":       {"landed", lander.Change{HeadSHA: cur, State: lander.Waiting}, true},
		"turned down, and asked again":     {"rejected-owner", lander.Change{HeadSHA: cur, State: lander.Waiting}, true},
	} {
		if got := c.newest.Current(c.word, old, now); got != c.sent {
			t.Errorf("%s: still so: %v, want %v", name, got, c.sent)
		}
	}
	if (lander.Change{HeadSHA: cur, State: lander.Waiting}).Current("moved", "", now) {
		t.Error("one filed before the commit was in it is sent beside a live request")
	}

	for _, when := range []string{"before it is queued", "before it is pasted", "never"} {
		t.Run(when, func(t *testing.T) {
			f := newWakeFixture(t)
			withLander(t, f.srv, f.pool)
			ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleMember, Via: authz.ViaSession})
			ask := func(sha string) lander.Change {
				t.Helper()
				c, created, err := f.srv.lander.store.Ask(ctx, lander.Change{PR: 7, HeadSHA: sha, Title: "x", AskedAt: time.Now()})
				if err != nil || !created {
					t.Fatal(created, err)
				}
				return c
			}
			t.Cleanup(func() {
				for _, q := range []string{"lander_reviews", "lander_matches", "lander_records", "lander_changes", "lander_state"} {
					_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM `+q+` WHERE owner_id = $1`, f.owner)
				}
			})
			first := ask(old)
			if _, err := f.pool.Exec(ctx, `UPDATE lander_changes SET state = 'moved', ended_at = now() WHERE id = $1`, first.ID); err != nil {
				t.Fatal(err)
			}
			if when == "before it is queued" {
				ask(cur)
			}
			w, fresh := f.srv.fileWakeRow(f.ownerCtx(), f.owner, sessionwake.New{Kind: sessionwake.KindChangeOutcome, Component: landerWord("moved", old), Count: 7, Host: "tower", Session: routeSID})
			if !fresh {
				t.Fatal("no wake was filed")
			}
			f.srv.WaitForAttentionDeliveries()
			if when == "before it is pasted" {
				if got, err := f.wakes.Get(ctx, w.ID); err != nil || got.State != sessionwake.Delivering {
					t.Fatalf("FIXTURE: it is not in the window's queue: %+v, %v", got, err)
				}
				ask(cur)
			}
			for range 3 { // nor later
				f.tick(t)
				f.sweep()
			}
			got, err := f.wakes.Get(ctx, w.ID)
			if err != nil {
				t.Fatal(err)
			}
			if when == "never" {
				if line := f.onePaste(t); !strings.Contains(line, "#7 (commit aaaaaaaaaaaa) has a new commit") || got.State != sessionwake.Delivered {
					t.Fatalf("told %q; %s", line, got.State)
				}
				return
			}
			if n := len(f.host.taken()); n != 0 || got.State != sessionwake.Unconfirmed || got.Detail != SendQueueWakeOld || got.Attempts > 1 {
				t.Fatalf("%d pastes, the wake is %+v", n, got)
			}
			if when == "before it is queued" && got.Attempts != 0 {
				t.Fatal("it was put into the window's queue")
			}
		})
	}
}
