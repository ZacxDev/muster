package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/plugins"
)

// THE RELAY'S LOOP against a stub of muster's plugin API served over HTTP (so
// the real client, Muster, is in the path) and a fake listener. The stub keeps
// muster's contract: the listing carries each agent's keys, a key is refused
// twice (409 key_taken), and a turn is recorded on 202.

type fakeSource struct {
	mu    sync.Mutex
	live  map[string][]Memo
	errs  map[string]error
	asked []string
}

func newFakeSource() *fakeSource {
	return &fakeSource{live: map[string][]Memo{}, errs: map[string]error{}}
}

func (s *fakeSource) Live(_ context.Context, scope string) ([]Memo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, scope)
	if err := s.errs[scope]; err != nil {
		return nil, err
	}
	return append([]Memo(nil), s.live[scope]...), nil
}

func (s *fakeSource) set(scope string, memos ...Memo) {
	s.mu.Lock()
	s.live[scope] = memos
	s.mu.Unlock()
}

func (s *fakeSource) askedFor() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

// stubTurn is one turn the stub recorded.
type stubTurn struct {
	agent int64
	text  string
	keys  []string
}

// stubMuster is muster's plugin API as the relay sees it.
type stubMuster struct {
	t      *testing.T
	mu     sync.Mutex
	agents []Agent
	keys   map[int64]map[string]bool
	turns  []stubTurn
	// answer, when set for an agent, is the status and reason its turns get.
	answer map[int64][2]string
	// listCode, when set, is what the listing answers.
	listCode int
	tokSeen  []string
	srv      *httptest.Server
}

func newStubMuster(t *testing.T, agents ...Agent) *stubMuster {
	m := &stubMuster{t: t, agents: agents, keys: map[int64]map[string]bool{}, answer: map[int64][2]string{}}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	return m
}

const stubToken = "mpl_relaytestRELAYTESTrelaytestRELAYTESTrel"

func (m *stubMuster) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokSeen = append(m.tokSeen, r.Header.Get("Authorization"))
	if r.Header.Get("Authorization") != "Bearer "+stubToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/plugin/v1/agents":
		if m.listCode != 0 {
			w.WriteHeader(m.listCode)
			return
		}
		out := []Agent{}
		for _, a := range m.agents {
			a.Keys = []string{}
			for k := range m.keys[a.ID] {
				a.Keys = append(a.Keys, k)
			}
			slices.Sort(a.Keys)
			out = append(out, a)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": out})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/plugin/v1/agents/") && strings.HasSuffix(r.URL.Path, "/turns"):
		id, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/plugin/v1/agents/"), "/turns"), 10, 64)
		var in struct {
			Text string   `json:"text"`
			Keys []string `json:"keys"`
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &in); err != nil || len(in.Text) > plugins.MaxTurnBytes || len(in.Keys) == 0 || len(in.Keys) > plugins.MaxTurnKeys {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if a, ok := m.answer[id]; ok {
			code, _ := strconv.Atoi(a[0])
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{"reason": a[1]})
			return
		}
		for _, k := range in.Keys {
			if m.keys[id][k] {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"reason": "key_taken"})
				return
			}
		}
		if m.keys[id] == nil {
			m.keys[id] = map[string]bool{}
		}
		for _, k := range in.Keys {
			m.keys[id][k] = true
		}
		m.turns = append(m.turns, stubTurn{agent: id, text: in.Text, keys: in.Keys})
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": len(m.turns), "state": "delivering"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (m *stubMuster) sent() []stubTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]stubTurn(nil), m.turns...)
}

func (m *stubMuster) setAnswer(id int64, code int, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answer[id] = [2]string{strconv.Itoa(code), reason}
}

func newTestRelay(t *testing.T, m *stubMuster, src Source, scopes ScopeMap) (*Relay, *bytes.Buffer) {
	t.Helper()
	client, err := NewMuster(m.srv.URL, stubToken, m.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	return NewRelay(client, src, scopes, log.New(&buf, "", 0)), &buf
}

// TestEachAgentIsSentEachMemoOnce: two agents on one scope each get the scope's
// live memos in ONE turn, keyed memo:<scope>:<id>; the next tick sends nothing
// (muster's listing names the keys); a new memo is sent alone; and a restarted
// relay (a new Relay, same muster) sends nothing again.
func TestEachAgentIsSentEachMemoOnce(t *testing.T) {
	src := newFakeSource()
	src.set("widgets", twoMemos(t)...)
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/widgets"}, Agent{ID: 2, Name: "a2", Repo: "example/Widgets.git"})
	r, _ := newTestRelay(t, m, src, nil)
	ctx := context.Background()
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	turns := m.sent()
	if len(turns) != 2 {
		t.Fatalf("first tick: %d turns; want one per agent", len(turns))
	}
	for _, tr := range turns {
		if !slices.Equal(tr.keys, []string{"memo:widgets:7", "memo:widgets:9"}) {
			t.Errorf("agent %d's turn keys %v; want both memos', oldest first", tr.agent, tr.keys)
		}
		if normalise(tr.text) != wantTwoMemos {
			t.Errorf("agent %d's turn is not the rendered block:\n%s", tr.agent, tr.text)
		}
	}
	if err := r.Tick(ctx); err != nil || len(m.sent()) != 2 {
		t.Fatalf("second tick: %v, %d turns in all; want nothing more", err, len(m.sent()))
	}
	src.set("widgets", append(twoMemos(t), memo(t, 11, "widgets", "Lin via ci", "2000-01-04T00:00:00Z", "2000-01-11", "new", "A third."))...)
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := m.sent()[2:]; len(got) != 2 || !slices.Equal(got[0].keys, []string{"memo:widgets:11"}) {
		t.Fatalf("after a new memo: %+v; want one turn per agent carrying only memo 11", got)
	}
	again, _ := newTestRelay(t, m, src, nil)
	if err := again.Tick(ctx); err != nil || len(m.sent()) != 4 {
		t.Fatalf("a restarted relay: %v, %d turns in all; want none more (muster's keys)", err, len(m.sent()))
	}
}

// TestARetractedOrExpiredMemoStopsBeingDelivered: a memo the listener no longer
// lists is not sent to an agent that has not had it.
func TestARetractedOrExpiredMemoStopsBeingDelivered(t *testing.T) {
	src := newFakeSource()
	memos := twoMemos(t)
	src.set("widgets", memos[1])
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/widgets"})
	r, _ := newTestRelay(t, m, src, nil)
	if err := r.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if turns := m.sent(); len(turns) != 1 || !slices.Equal(turns[0].keys, []string{"memo:widgets:9"}) {
		t.Fatalf("turns %+v; want memo 9 alone", turns)
	}
}

// TestADeliveryCarriesAtMostFiveMemosOldestFirst: seven live memos go out five
// then two, oldest first.
func TestADeliveryCarriesAtMostFiveMemosOldestFirst(t *testing.T) {
	src := newFakeSource()
	var memos []Memo
	for i := 7; i >= 1; i-- {
		memos = append(memos, memo(t, int64(i), "widgets", "s", "2000-01-0"+strconv.Itoa(i)+"T00:00:00Z", "2000-02-01", "subj", "body"))
	}
	src.set("widgets", memos...)
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/widgets"})
	r, _ := newTestRelay(t, m, src, nil)
	for range 2 {
		if err := r.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	turns := m.sent()
	if len(turns) != 2 || !slices.Equal(turns[0].keys, []string{"memo:widgets:1", "memo:widgets:2", "memo:widgets:3", "memo:widgets:4", "memo:widgets:5"}) ||
		!slices.Equal(turns[1].keys, []string{"memo:widgets:6", "memo:widgets:7"}) {
		t.Fatalf("turns %+v; want 1-5 then 6-7", turns)
	}
}

// TestATurnNeverPassesMustersCap: five memos whose bodies are 4096 four-byte
// runes each cannot share one 16 KiB turn: each turn carries fewer, every one
// fits, and a single memo too big alone is cut shorter rather than refused.
func TestATurnNeverPassesMustersCap(t *testing.T) {
	src := newFakeSource()
	big := strings.Repeat("😀", maxBodyRunes)
	var memos []Memo
	for i := 1; i <= 5; i++ {
		memos = append(memos, memo(t, int64(i), "widgets", "s", "2000-01-0"+strconv.Itoa(i)+"T00:00:00Z", "2000-02-01", "subj", big))
	}
	src.set("widgets", memos...)
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/widgets"})
	r, _ := newTestRelay(t, m, src, nil)
	for range 10 {
		if err := r.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	turns := m.sent()
	got := 0
	for _, tr := range turns {
		if len(tr.text) > plugins.MaxTurnBytes {
			t.Errorf("a turn of %d bytes; muster's cap is %d", len(tr.text), plugins.MaxTurnBytes)
		}
		got += len(tr.keys)
	}
	if got != 5 || len(turns) < 2 {
		t.Fatalf("%d turns carried %d memos; want all 5, in more than one turn", len(turns), got)
	}
}

// TestTheTurnCapIsMusters: the relay's own copy of the cap is muster's.
func TestTheTurnCapIsMusters(t *testing.T) {
	if maxTurnBytes != plugins.MaxTurnBytes || MaxPerDelivery > plugins.MaxTurnKeys {
		t.Fatalf("maxTurnBytes %d, MaxPerDelivery %d; muster's MaxTurnBytes %d, MaxTurnKeys %d",
			maxTurnBytes, MaxPerDelivery, plugins.MaxTurnBytes, plugins.MaxTurnKeys)
	}
}

// TestARefusedCredentialEndsTheTick: the listener's 401 on the first scope
// stops the tick (the second scope is not asked) and logs the pinned line.
func TestARefusedCredentialEndsTheTick(t *testing.T) {
	src := newFakeSource()
	src.errs["alpha"] = ErrRefused
	src.set("beta", twoMemos(t)...)
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/alpha"}, Agent{ID: 2, Name: "a2", Repo: "example/beta"})
	r, logs := newTestRelay(t, m, src, nil)
	if err := r.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if asked := src.askedFor(); !slices.Equal(asked, []string{"alpha"}) || len(m.sent()) != 0 {
		t.Fatalf("asked %v, sent %d; want alpha alone and nothing sent", asked, len(m.sent()))
	}
	if !strings.Contains(logs.String(), refusedLine) {
		t.Errorf("the log does not carry the refusal line:\n%s", logs)
	}
}

// TestARefusalTellsTheOperatorToRestartOnce pins the operator's instruction whole.
func TestARefusalTellsTheOperatorToRestartOnce(t *testing.T) {
	want := "memorelay: the listener REFUSED the relay's credential; nothing is asked of it for 15m0s. The token is read " +
		"once, at start: fix the Secret behind MEMO_TOKEN, then restart muster-memorelay ONCE. Until then this process " +
		"re-sends the same token every 15m0s. Never restart in a loop: each refused request counts toward the listener's " +
		"lockout of this node."
	if refusedLine != want {
		t.Fatalf("refusedLine:\n%q\nwant\n%q", refusedLine, want)
	}
}

// TestAnUnreachableListenerEndsTheTickButAMissedScopeDoesNot.
func TestAnUnreachableListenerEndsTheTickButAMissedScopeDoesNot(t *testing.T) {
	for name, c := range map[string]struct {
		err       error
		wantAsked []string
		wantSent  int
	}{
		"unreachable": {ErrUnreachable, []string{"alpha"}, 0},
		"a miss":      {ErrScopeUnreadable, []string{"alpha", "beta"}, 1},
		"malformed":   {ErrMalformed, []string{"alpha", "beta"}, 1},
	} {
		src := newFakeSource()
		src.errs["alpha"] = c.err
		src.set("beta", twoMemos(t)...)
		m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/alpha"}, Agent{ID: 2, Name: "a2", Repo: "example/beta"})
		r, _ := newTestRelay(t, m, src, nil)
		if err := r.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if asked := src.askedFor(); !slices.Equal(asked, c.wantAsked) || len(m.sent()) != c.wantSent {
			t.Errorf("%s: asked %v, sent %d; want %v and %d", name, asked, len(m.sent()), c.wantAsked, c.wantSent)
		}
	}
}

// TestAnAgentWithNoResolvableScopeIsSentNothing: no repository and no task
// repository: counted, logged once, never asked about.
func TestAnAgentWithNoResolvableScopeIsSentNothing(t *testing.T) {
	src := newFakeSource()
	m := newStubMuster(t, Agent{ID: 1, Name: "nowhere"})
	r, logs := newTestRelay(t, m, src, nil)
	for range 2 {
		if err := r.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(src.askedFor()) != 0 || r.Counts()["agent/no_scope"] != 2 || strings.Count(logs.String(), "is sent no memos: no_scope") != 1 {
		t.Fatalf("asked %v, counts %v, log:\n%s", src.askedFor(), r.Counts(), logs)
	}
}

// TestTheTaskRepositoryIsTheFallbackScope: an agent with no repository of its
// own reads its task's.
func TestTheTaskRepositoryIsTheFallbackScope(t *testing.T) {
	src := newFakeSource()
	src.set("widgets", twoMemos(t)...)
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", TaskRepo: "example/widgets"})
	r, _ := newTestRelay(t, m, src, nil)
	if err := r.Tick(context.Background()); err != nil || len(m.sent()) != 1 {
		t.Fatalf("%v, %d turns; want 1", err, len(m.sent()))
	}
}

// TestARepositoryMappedToTwoScopesReceivesBothAndEachMemoOnce: a mapped
// repository reads its whole set; each scope's memos are their own keys.
func TestARepositoryMappedToTwoScopesReceivesBothAndEachMemoOnce(t *testing.T) {
	src := newFakeSource()
	src.set("widgets", twoMemos(t)[0])
	src.set("widgets-clone", memo(t, 7, "widgets-clone", "s", "2000-01-05T00:00:00Z", "2000-02-01", "subj", "same id, other scope"))
	scopes, err := ParseScopeMap("widgets=widgets,widgets-clone")
	if err != nil {
		t.Fatal(err)
	}
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/widgets"})
	r, _ := newTestRelay(t, m, src, scopes)
	for range 3 {
		if err := r.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var keys []string
	for _, tr := range m.sent() {
		keys = append(keys, tr.keys...)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"memo:widgets-clone:7", "memo:widgets:7"}) {
		t.Fatalf("keys delivered %v; want memo 7 of each scope, once", keys)
	}
}

// TestMustersAnswersEndOrContinueTheTick: a busy agent (409 session_claimed)
// and one that cannot take a turn (409, 404) are skipped and the tick goes
// on to the next agent; a refused token (401/403), a full limit (429) and an
// unusable muster (5xx) end it at once.
func TestMustersAnswersEndOrContinueTheTick(t *testing.T) {
	for _, c := range []struct {
		code      int
		reason    string
		wantNext  bool
		wantError error
	}{
		{http.StatusConflict, "session_claimed", true, nil},
		{http.StatusConflict, "not_running", true, nil},
		{http.StatusNotFound, "", true, nil},
		{http.StatusForbidden, "", false, ErrMusterRefused},
		{http.StatusUnauthorized, "", false, ErrMusterRefused},
		{http.StatusTooManyRequests, "", false, ErrMusterLimited},
		{http.StatusServiceUnavailable, "", false, ErrMusterUnavailable},
	} {
		src := newFakeSource()
		src.set("widgets", twoMemos(t)...)
		m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/widgets"}, Agent{ID: 2, Name: "a2", Repo: "example/widgets"})
		m.setAnswer(1, c.code, c.reason)
		r, _ := newTestRelay(t, m, src, nil)
		err := r.Tick(context.Background())
		if (c.wantError == nil) != (err == nil) || (c.wantError != nil && !errors.Is(err, c.wantError)) {
			t.Errorf("%d %s: tick error %v; want %v", c.code, c.reason, err, c.wantError)
		}
		if got := len(m.sent()) == 1; got != c.wantNext {
			t.Errorf("%d %s: the next agent was sent its memos %v; want %v", c.code, c.reason, got, c.wantNext)
		}
	}
}

// TestARefusedPluginTokenEndsTheTickBeforeTheListener: muster refusing the
// listing (a revoked token) asks the listener nothing.
func TestARefusedPluginTokenEndsTheTickBeforeTheListener(t *testing.T) {
	src := newFakeSource()
	m := newStubMuster(t, Agent{ID: 1, Name: "a1", Repo: "example/widgets"})
	m.listCode = http.StatusUnauthorized
	r, _ := newTestRelay(t, m, src, nil)
	if err := r.Tick(context.Background()); !errors.Is(err, ErrMusterRefused) || len(src.askedFor()) != 0 {
		t.Fatalf("tick %v, asked %v; want ErrMusterRefused and no listener call", err, src.askedFor())
	}
}

// TestTheConfigurationIsCheckedAtStart: every required variable is named when
// missing; the scope map and the interval are validated.
func TestTheConfigurationIsCheckedAtStart(t *testing.T) {
	full := map[string]string{envMusterURL: "http://muster.example.invalid:8105", envPluginToken: stubToken,
		envMemoURL: "http://memos.example.invalid:8125", envMemoToken: "memo-fixture"}
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if _, err := loadConfig(get(full)); err != nil {
		t.Fatalf("a full configuration: %v", err)
	}
	if _, err := loadConfig(get(map[string]string{})); err == nil ||
		!strings.Contains(err.Error(), "MUSTER_URL, PLUGIN_TOKEN, MEMO_URL, MEMO_TOKEN must be set") {
		t.Errorf("an empty configuration: %v", err)
	}
	for k, v := range map[string]string{envScopeMap: "Widgets=x", envInterval: "5s"} {
		bad := map[string]string{k: v}
		for kk, vv := range full {
			bad[kk] = vv
		}
		if _, err := loadConfig(get(bad)); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%s: %v; want a refusal naming it", k, v, err)
		}
	}
	if _, err := NewMuster("http://muster.example.invalid/x", stubToken, nil); err == nil {
		t.Error("a muster URL with a path was accepted")
	}
	if _, err := NewMuster("http://muster.example.invalid", "mst_personal", nil); err == nil {
		t.Error("a token that is not a plugin token was accepted")
	}
}
