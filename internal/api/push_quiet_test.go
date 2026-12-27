package api

import (
	"context"
	"io"
	"log"
	"strings"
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

// quietAsks is the attention store, unused by the paths under test: a call
// to it panics.
type quietAsks struct {
	attention.Store
}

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

// TestMustersRoutingAskIsListedButNeverPushed: muster's own ask about a plugin
// message nothing routed is filed with no push, and the update its suggested
// replies would send is not sent either. CONTROL: the same system ask with no
// plugin message (any other muster ask) is pushed as before. RED at the base,
// where askFiled pushed every ask.
func TestMustersRoutingAskIsListedButNeverPushed(t *testing.T) {
	s, pushes := quietServer(t, &quietAsks{}, time.Minute)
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

// quietPages is the pages store in memory, for page_update and page_create:
// every version of page 300 is accepted. The rest of pages.Store is nil.
type quietPages struct {
	pages.Store
	version int
}

func (m *quietPages) Create(_ context.Context, c pages.Creator, title string, _ []pages.Block, _ int, _ ...pages.VersionOption) (pages.Page, pages.Version, error) {
	m.version = 1
	return pages.Page{ID: 300, OwnerID: 1, Title: title, Creator: c}, pages.Version{Version: 1}, nil
}

func (m *quietPages) AddVersion(_ context.Context, c pages.Creator, id int64, title string, _ []pages.Block, _ int, _ ...pages.VersionOption) (pages.Page, pages.Version, error) {
	m.version++
	return pages.Page{ID: id, OwnerID: 1, Title: title, Creator: c}, pages.Version{Version: m.version}, nil
}

func (m *quietPages) VersionAssets(context.Context, int64, int) ([]pages.Asset, error) {
	return nil, nil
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
// 2000-01-02, already recorded, not quiet. ClaimPush counts its calls.
type quietMornings struct {
	morning.Store
	claims int
}

func (m *quietMornings) Get(context.Context, string) (morning.Row, bool, error) {
	return morning.Row{Date: "2000-01-02", Questions: 2}, true, nil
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
	pushed, err := s.morningReportFor(ctx, 1, morning.Day{Date: "2000-01-02"})
	s.WaitForPushes()
	if err != nil || pushed {
		t.Fatalf("morningReportFor = %v, %v; want not pushed, no error", pushed, err)
	}
	if n := len(pushes.shown(morning.PushTag)); n != 0 || store.claims != 0 {
		t.Fatalf("%d morning push(es), %d claim(s); want none of either", n, store.claims)
	}
}
