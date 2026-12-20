package api

import (
	"context"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/morning"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/push"
)

// PUSHES THAT DECIDE NOTHING ARE NOT SENT (push_quiet.go; docs/push.md "What
// is not pushed"), decided without a database: every store is in memory, the
// devices are pairPushes (every payload, withdrawals included), and the
// re-checks one fan-out later are captured, never run.

// The contract, as literals (never read back from the code under test): a
// question to the chief waits 5 minutes for the chief before its owner is
// told, and that push's title ends so.
const (
	wantChiefGrace       = 5 * time.Minute
	wantChiefTitleSuffix = " asked your chief, still unanswered"
)

// quietAsks is the attention store in memory: the asks by id. Every sweep
// read finds nothing but ChiefQuestionsOverdue, which keeps the SQL's
// contract (internal/attention ChiefQuestionsOverdue): every open question to
// the chief created at or before asked, oldest first. The rest of
// attention.Store is nil: a call to it panics.
type quietAsks struct {
	attention.Store
	mu   sync.Mutex
	asks map[int64]attention.Ask
	// gets counts Get calls (the sweep's re-read as the owner).
	gets int
}

func (m *quietAsks) Get(_ context.Context, id int64) (attention.Ask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gets++
	a, ok := m.asks[id]
	if !ok {
		return attention.Ask{}, attention.ErrNotFound
	}
	return a, nil
}

func (m *quietAsks) ChiefQuestionsOverdue(_ context.Context, asked time.Time, limit int) ([]attention.Ask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []attention.Ask
	for id := int64(1); id < 1000 && len(out) < limit; id++ {
		if a, ok := m.asks[id]; ok && a.ToChief && a.Status == attention.Open && !a.CreatedAt.After(asked) {
			out = append(out, a)
		}
	}
	return out, nil
}

// The attention sweep's other reads find nothing.
func (m *quietAsks) ExpireDue(context.Context) ([]attention.Ask, error)       { return nil, nil }
func (m *quietAsks) QuestionsDue(context.Context, int) ([]attention.Ask, error) { return nil, nil }

// quietServer is a server on asks with pushes captured, its clock at
// startedAt+at and its re-checks captured (never run).
func quietServer(t *testing.T, asks *quietAsks, at time.Duration) (*Server, *pairPushes) {
	t.Helper()
	pushes := newPairPushes()
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, Push: pushes, Attention: asks})
	now := s.startedAt.Add(at)
	s.now = func() time.Time { return now }
	s.clearRetry.after = (&capturedAfter{}).after
	return s, pushes
}

// shown is every notification (not a withdrawal) tag was sent under.
func (p *pairPushes) shown(tag string) []push.Payload {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []push.Payload
	for _, s := range p.sent {
		if s.p.Type != push.TypeResolved && s.p.Tag == tag {
			out = append(out, s.p)
		}
	}
	return out
}

// routingAsk is muster's own ask about plugin message 77 nothing routed
// (raiseMessageAsk's shape), created at.
func routingAsk(id int64, at time.Time) attention.Ask {
	return attention.Ask{ID: id, Owner: 1, Kind: attention.KindAsk, Status: attention.Open,
		Asker:    attention.Asker{System: true, Label: attention.SystemAskerLabel},
		Question: "Discord: a sender — Not routed to a session.", Options: []string{unroutedNoAction},
		PluginMessageID: 77, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}
}

// chiefQuestion is a mirrored session's question to the chief, created at.
func chiefQuestion(id int64, at time.Time) attention.Ask {
	return attention.Ask{ID: id, Owner: 1, Kind: attention.KindAsk, Status: attention.Open, ToChief: true,
		Asker:    attention.Asker{MirrorHost: "host-a", MirrorSession: "sess-" + string(rune('a'+id%26)), Label: "worker"},
		Question: "Which branch should I rebase on?", CreatedAt: at, ExpiresAt: at.Add(time.Hour)}
}

// TestMustersRoutingAskIsListedButNeverPushed: muster's own ask about a plugin
// message nothing routed is filed with no push, and the update its suggested
// replies would send is not sent either. CONTROL: the same system ask with no
// plugin message (any other muster ask) is pushed as before. RED at the base,
// where askFiled pushed every ask.
func TestMustersRoutingAskIsListedButNeverPushed(t *testing.T) {
	s, pushes := quietServer(t, &quietAsks{asks: map[int64]attention.Ask{}}, time.Minute)
	a := routingAsk(41, s.now())
	s.askFiled(a)
	s.repushAsk(a)
	s.WaitForPushes()
	if got := pushes.shown(attentionTag(attentionAskKey(41))); len(got) != 0 {
		t.Fatalf("muster's routing ask pushed %d notification(s) %+v; want none (it decides nothing)", len(got), got)
	}
	ctl := a
	ctl.ID, ctl.PluginMessageID = 42, 0
	s.askFiled(ctl)
	s.WaitForPushes()
	if got := pushes.shown(attentionTag(attentionAskKey(42))); len(got) != 1 {
		t.Fatalf("CONTROL: another muster ask pushed %d notification(s); want 1", len(got))
	}
}

// TestANotificationThatWasNeverShownIsNotWithdrawn: settling an ask sends a
// withdrawal only when its notification can have been shown. A question to
// the chief settled inside wantChiefGrace, and a routing ask this process
// filed, send none; the same question settled past its grace, a routing ask
// an earlier process filed (and pushed), and an ordinary ask are withdrawn.
// RED at the base, which withdrew every settled ask.
func TestANotificationThatWasNeverShownIsNotWithdrawn(t *testing.T) {
	s, pushes := quietServer(t, &quietAsks{asks: map[int64]attention.Ask{}}, 20*time.Minute)
	now := s.now()
	ordinary := attention.Ask{ID: 50, Owner: 1, Kind: attention.KindAsk, Asker: attention.Asker{AgentID: 9, Label: "w"}, CreatedAt: now.Add(-time.Minute)}
	for _, tc := range []struct {
		name     string
		a        attention.Ask
		withdraw bool
	}{
		{"a question to the chief answered after 40 s", chiefQuestion(51, now.Add(-40*time.Second)), false},
		{"a question to the chief answered a second inside its grace", chiefQuestion(52, now.Add(-wantChiefGrace+time.Second)), false},
		{"a question to the chief answered at its grace", chiefQuestion(53, now.Add(-wantChiefGrace)), true},
		{"a question to the chief answered after 12 minutes", chiefQuestion(54, now.Add(-12*time.Minute)), true},
		{"a routing ask this process filed", routingAsk(55, s.startedAt.Add(time.Minute)), false},
		{"a routing ask an earlier process filed", routingAsk(56, s.startedAt.Add(-time.Minute)), true},
		{"an agent's ask", ordinary, true},
	} {
		s.askSettled(tc.a)
		s.WaitForPushes()
		got := len(pushes.withdrawnTo(attentionTag(attentionAskKey(tc.a.ID))))
		if (got > 0) != tc.withdraw {
			t.Errorf("%s: %d withdrawal(s); want withdrawn=%v", tc.name, got, tc.withdraw)
		}
	}
}

// TestAQuestionTheChiefLeavesUnansweredReachesItsOwnerAfterItsGrace: one
// attention sweep pushes the owner every question to the chief still open
// wantChiefGrace after it was asked — once: a second sweep sends nothing
// again. Not pushed: one asked a minute ago, one the chief answered between
// the listing and the push (the re-read), and one whose grace ran out before
// this process started (an earlier process was due to push it). The push
// opens the Asks page (no session to name here), carries no answer chips, and
// its title says the chief has not answered. RED at the base, whose sweep
// never pushed a question to the chief at all.
func TestAQuestionTheChiefLeavesUnansweredReachesItsOwnerAfterItsGrace(t *testing.T) {
	asks := &quietAsks{asks: map[int64]attention.Ask{}}
	s, pushes := quietServer(t, asks, 30*time.Minute)
	now := s.now()
	overdue := chiefQuestion(61, now.Add(-6*time.Minute))
	young := chiefQuestion(62, now.Add(-time.Minute))
	answered := chiefQuestion(63, now.Add(-7*time.Minute))
	beforeStart := chiefQuestion(64, s.startedAt.Add(-wantChiefGrace-time.Second))
	for _, a := range []attention.Ask{overdue, young, answered, beforeStart} {
		asks.asks[a.ID] = a
	}
	// The listing still sees 63 open; the owner's re-read finds it answered.
	settled := answered
	settled.Status = attention.Answered
	s.ext.Attention = &answeredGet{quietAsks: asks, answered: map[int64]attention.Ask{answered.ID: settled}}
	sweep := func() {
		// One pass: a cancelled context ends the sweep after its first round.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s.RunAttentionSweep(ctx, time.Hour)
		s.WaitForPushes()
	}
	sweep()
	got := pushes.shown(attentionTag(attentionAskKey(overdue.ID)))
	if len(got) != 1 {
		t.Fatalf("the overdue question pushed %d notification(s); want 1", len(got))
	}
	if !strings.HasSuffix(got[0].Title, wantChiefTitleSuffix) || got[0].Data["url"] != attentionPath {
		t.Fatalf("the push: title %q url %q; want a title ending %q, opening %s", got[0].Title, got[0].Data["url"], wantChiefTitleSuffix, attentionPath)
	}
	if got[0].Ask != nil || got[0].AskActions {
		t.Fatalf("the push carries an answer (ask %+v, signed actions %v); want none: the question is the chief's", got[0].Ask, got[0].AskActions)
	}
	for _, a := range []attention.Ask{young, answered, beforeStart} {
		if n := len(pushes.shown(attentionTag(attentionAskKey(a.ID)))); n != 0 {
			t.Errorf("question %d pushed %d notification(s); want none", a.ID, n)
		}
	}
	sweep()
	if n := len(pushes.shown(attentionTag(attentionAskKey(overdue.ID)))); n != 1 {
		t.Fatalf("after a second sweep the overdue question was pushed %d times; want still 1", n)
	}
}

// answeredGet is quietAsks whose Get returns answered's asks as they are now
// (settled after the listing read them open).
type answeredGet struct {
	*quietAsks
	answered map[int64]attention.Ask
}

func (m *answeredGet) Get(ctx context.Context, id int64) (attention.Ask, error) {
	if a, ok := m.answered[id]; ok {
		return a, nil
	}
	return m.quietAsks.Get(ctx, id)
}

// quietPages is the pages store in memory, for page_update and page_create:
// every version of page 300 is accepted. The rest of pages.Store is nil.
type quietPages struct {
	pages.Store
	version int
}

func (m *quietPages) Create(_ context.Context, c pages.Creator, title string, _ []pages.Block, _ int) (pages.Page, pages.Version, error) {
	m.version = 1
	return pages.Page{ID: 300, OwnerID: 1, Title: title, Creator: c}, pages.Version{Version: 1}, nil
}

func (m *quietPages) AddVersion(_ context.Context, c pages.Creator, id int64, title string, _ []pages.Block, _ int) (pages.Page, pages.Version, error) {
	m.version++
	return pages.Page{ID: id, OwnerID: 1, Title: title, Creator: c}, pages.Version{Version: m.version}, nil
}

// TestAPagesNewVersionPushesNothing: an agent's page_update publishes the
// version and sends no notification, however many it publishes; the owner
// heard of the page once, from page_create ("Page ready", the CONTROL). RED
// at the base, where each version pushed "Page updated" (up to the sender's
// cap).
func TestAPagesNewVersionPushesNothing(t *testing.T) {
	pushes := newPairPushes()
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, Push: pushes, Pages: &quietPages{}})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaAgent})
	c := pages.Creator{AgentID: 9, Label: "worker"}
	caller := toolCaller{asker: attention.Asker{AgentID: 9, Label: "worker"}}
	out := s.toolPageCreate(ctx, caller, c, `{"title":"Launch plan","blocks":[{"type":"markdown","text":"v1"}]}`)
	if !strings.Contains(out, `"page_id":300`) {
		t.Fatalf("page_create: %s", out)
	}
	for v := 2; v <= 4; v++ {
		if out := s.toolPageUpdate(ctx, caller, c, `{"page_id":300,"title":"Launch plan","blocks":[{"type":"markdown","text":"next"}]}`); !strings.Contains(out, `"version":`) {
			t.Fatalf("page_update: %s", out)
		}
	}
	s.WaitForPushes()
	if got := pushes.shown("page-300-updated"); len(got) != 0 {
		t.Fatalf("page_update pushed %d notification(s) %+v; want none", len(got), got)
	}
	if got := pushes.shown("page-300-ready"); len(got) != 1 {
		t.Fatalf("CONTROL: page_create pushed %d \"Page ready\"; want 1", len(got))
	}
}

// quietMornings is the morning store in memory: one owner's report of
// 2030-01-02, already recorded, not quiet. ClaimPush counts its calls.
type quietMornings struct {
	morning.Store
	claims int
}

func (m *quietMornings) Get(context.Context, string) (morning.Row, bool, error) {
	return morning.Row{Date: "2030-01-02", Questions: 2}, true, nil
}

func (m *quietMornings) ClaimPush(context.Context, string, time.Time) (bool, error) {
	m.claims++
	return true, nil
}

// TestTheMorningReportIsNotPushedByDefault: with the morning report on and
// its push left at its default, a day's report that is not quiet is stored
// and NOT pushed, and its push is never claimed (pushed_at stays empty). RED
// at the base, which pushed every such day.
func TestTheMorningReportIsNotPushedByDefault(t *testing.T) {
	pushes := newPairPushes()
	store := &quietMornings{}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, Push: pushes, MorningReport: &MorningReport{Store: store}})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession})
	pushed, err := s.morningReportFor(ctx, 1, morning.Day{Date: "2030-01-02"})
	s.WaitForPushes()
	if err != nil || pushed {
		t.Fatalf("morningReportFor = %v, %v; want not pushed, no error", pushed, err)
	}
	if n := len(pushes.shown(morning.PushTag)); n != 0 || store.claims != 0 {
		t.Fatalf("%d morning push(es), %d claim(s); want none of either", n, store.claims)
	}
}
