package api

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
)

// A PAIRING REQUEST'S NOTIFICATION GOES WHEN THE REQUEST STOPS WAITING
// (plugin_pairing.go pairSettled, withdrawExpiredPairs; docs/push.md "When a
// notification is withdrawn"), decided without a database: the store is
// memPairs, the devices are pairPushes, and the re-check one fan-out later is
// captured (capturedAfter) and never run here — that it sends the withdrawal
// again is TestAPairingWithdrawalIsSentAgainAfterOneFanOut's.

// memPairs is the pairing half of the plugin store in memory. TakeExpiredPairs
// keeps the SQL's contract (internal/plugins TakeExpiredPairs): every pending
// request expired at or before now whose notification is still out, each
// once. The rest of plugins.Store is nil: a call to it panics.
type memPairs struct {
	plugins.Store
	mu   sync.Mutex
	reqs map[int64]*memPair
}

type memPair struct {
	owner     int64
	status    string
	code      string
	expiresAt time.Time
	withdrawn bool // push_withdrawn_at is set
}

func (m *memPairs) CreatePairRequest(context.Context, plugins.PairIn, string, time.Time) (plugins.PairCreated, error) {
	panic("not used")
}
func (m *memPairs) PendingPairs(_ context.Context, now time.Time) ([]plugins.PairRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []plugins.PairRequest
	for id, p := range m.reqs {
		if p.status == plugins.PairPending && now.Before(p.expiresAt) {
			out = append(out, plugins.PairRequest{ID: id, OwnerID: p.owner, Status: p.status})
		}
	}
	return out, nil
}
func (m *memPairs) RedeemPair(context.Context, string, string, time.Time) (plugins.PairPoll, error) {
	panic("not used")
}

// The Attention sweep's other plugin steps find nothing.
func (m *memPairs) DraftChecksDue(context.Context) ([]plugins.DueDraftCheck, error) { return nil, nil }
func (m *memPairs) UnroutedDue(context.Context, time.Time, int) ([]plugins.Message, error) {
	return nil, nil
}
func (m *memPairs) UnroutedAsksToClose(context.Context, int) ([]plugins.UnroutedAsk, error) {
	return nil, nil
}

func (m *memPairs) DecidePair(_ context.Context, id int64, approve, requireCode bool, code, _ string, now time.Time) (plugins.PairRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.reqs[id]
	if !ok || p.status != plugins.PairPending || !now.Before(p.expiresAt) {
		return plugins.PairRequest{}, plugins.ErrNotFound
	}
	if requireCode && code != p.code {
		return plugins.PairRequest{}, plugins.ErrPairCode
	}
	p.status = plugins.PairDenied
	if approve {
		p.status = plugins.PairApproved
	}
	return plugins.PairRequest{ID: id, OwnerID: p.owner, Status: p.status}, nil
}

func (m *memPairs) TakeExpiredPairs(_ context.Context, now time.Time) ([]plugins.ExpiredPair, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []plugins.ExpiredPair
	for id, p := range m.reqs {
		if p.status == plugins.PairPending && !p.expiresAt.After(now) && !p.withdrawn {
			p.withdrawn = true
			out = append(out, plugins.ExpiredPair{ID: id, OwnerID: p.owner})
		}
	}
	return out, nil
}

// pairPushes is the push service in memory: every payload with the user it
// was sent to, and a preference store (nothing muted), which goNotify reads
// before it sends. capturePush supplies the rest of push.Notifier.
type pairPushes struct {
	*capturePush
	prefs *memPush
	mu    sync.Mutex
	sent  []pairSent
}

type pairSent struct {
	to int64
	p  push.Payload
}

func newPairPushes() *pairPushes { return &pairPushes{capturePush: &capturePush{}, prefs: &memPush{}} }

func (p *pairPushes) Store() push.Store { return p.prefs }

func (p *pairPushes) SendTo(_ context.Context, to int64, pl push.Payload) push.Report {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, pairSent{to, pl})
	return push.Report{}
}

// withdrawnTo is the users tag was withdrawn on, one entry per withdrawal.
func (p *pairPushes) withdrawnTo(tag string) []int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int64
	for _, s := range p.sent {
		if s.p.Type == push.TypeResolved && s.p.Tag == tag {
			out = append(out, s.to)
		}
	}
	return out
}

func (p *pairPushes) total() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.sent) }

// pairServer is a server on store with pushes captured, its clock at now and
// its re-checks captured (never run).
func pairServer(t *testing.T, store *memPairs, ext Extensions, now time.Time) (*Server, *pairPushes) {
	t.Helper()
	pushes := newPairPushes()
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	ext.Users, ext.Push, ext.Plugins = stubUsers{}, pushes, store
	s.UseExtensions(ext)
	s.now = func() time.Time { return now }
	s.clearRetry.after = (&capturedAfter{}).after
	return s, pushes
}

// wantPairWithdrawn checks request id was withdrawn exactly on want's users, in
// order (nil: never withdrawn).
func wantPairWithdrawn(t *testing.T, pushes *pairPushes, name string, id int64, want []int64) {
	t.Helper()
	if got := pushes.withdrawnTo(pairKey(id)); !slices.Equal(got, want) {
		t.Errorf("the %s request (%s): withdrawn on users %v, want %v", name, pairKey(id), got, want)
	}
}

// TestADecidedOrExpiredPairingRequestIsWithdrawnOnce: approved, denied, or
// expired undecided — each request's push is withdrawn exactly once, on its
// owner's devices; a request still pending keeps it through the sweep; a
// second sweep withdraws nothing.
//
// The expired request belongs to a user who is not the signed-in one (the
// sweep acts for every owner), so a withdrawal sent to anybody but the
// request's owner shows. The decided ones are the signed-in owner's.
//
// It replaces the database test of the same claims, which raced its own sweep
// (a polling loop against a real sweep and a real re-check timer). Here every
// step is a direct call, and WaitForPushes has no sender left to race.
func TestADecidedOrExpiredPairingRequestIsWithdrawnOnce(t *testing.T) {
	now := time.Unix(1<<31, 0).UTC() // any fixed instant
	const signedIn, other int64 = 1, 7
	const approved, denied, expired, pending int64 = 11, 12, 13, 14
	store := &memPairs{reqs: map[int64]*memPair{
		approved: {owner: signedIn, status: plugins.PairPending, code: "code-a", expiresAt: now.Add(time.Minute)},
		denied:   {owner: signedIn, status: plugins.PairPending, code: "code-d", expiresAt: now.Add(time.Minute)},
		expired:  {owner: other, status: plugins.PairPending, code: "code-e", expiresAt: now.Add(-time.Second)},
		pending:  {owner: other, status: plugins.PairPending, code: "code-p", expiresAt: now.Add(time.Minute)},
	}}
	s, pushes := pairServer(t, store, Extensions{}, now)
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: signedIn, Role: authz.RoleAdmin, Via: authz.ViaSession})

	decide := func(id int64, approve bool, code string) {
		t.Helper()
		form := url.Values{"code": {code}}.Encode()
		req := httptest.NewRequest("POST", "/plugins/pair/"+strconv.FormatInt(id, 10)+"/x", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", strconv.FormatInt(id, 10))
		req = req.WithContext(stepup.WithAuthTime(ctx, time.Now()))
		rec := httptest.NewRecorder()
		if approve {
			s.handlePairApprove(rec, req)
		} else {
			s.handlePairDeny(rec, req)
		}
		if rec.Code != 303 {
			t.Fatalf("decide %d (approve %v): %d %s", id, approve, rec.Code, rec.Body.String())
		}
	}
	decide(approved, true, "code-a")
	decide(denied, false, "")
	s.WaitForPushes()
	if a, d := len(pushes.withdrawnTo(pairKey(approved))), len(pushes.withdrawnTo(pairKey(denied))); a != 1 || d != 1 {
		t.Fatalf("CONTROL: after the decisions the approved request was withdrawn %d times and the denied %d; want 1, 1", a, d)
	}

	// Two sweeps: the first withdraws the expired request, the second nothing.
	s.withdrawExpiredPairs(context.Background())
	s.WaitForPushes()
	s.withdrawExpiredPairs(context.Background())
	s.WaitForPushes()

	wantPairWithdrawn(t, pushes, "approved", approved, []int64{signedIn})
	wantPairWithdrawn(t, pushes, "denied", denied, []int64{signedIn})
	wantPairWithdrawn(t, pushes, "expired", expired, []int64{other})
	wantPairWithdrawn(t, pushes, "pending", pending, nil)
	// Nothing else was sent: no withdrawal under a tag that is not a request's.
	if n := pushes.total(); n != 3 {
		t.Errorf("%d pushes in all, want the 3 withdrawals", n)
	}
}

// sweepAttention is an Attention store with nothing due: the sweep's own
// steps (expireAsks) find nothing. The rest of attention.Store is nil.
type sweepAttention struct{ attention.Store }

func (sweepAttention) ExpireDue(context.Context) ([]attention.Ask, error) { return nil, nil }

// TestTheAttentionSweepWithdrawsAnExpiredPairingRequest: one pass of
// RunAttentionSweep withdraws the push of a request that expired undecided, on
// its owner's devices, and leaves a pending one's.
//
// One pass, with no timer: the sweep runs its steps once before it first waits,
// and its context has already ended, so it returns there instead of waiting
// for the hour's tick. Every other step finds nothing (no agents, no session
// wakes, no chief dispatch: each returns at its own guard).
func TestTheAttentionSweepWithdrawsAnExpiredPairingRequest(t *testing.T) {
	now := time.Unix(1<<31, 0).UTC()
	const owner int64 = 7
	const expired, pending int64 = 21, 22
	store := &memPairs{reqs: map[int64]*memPair{
		expired: {owner: owner, status: plugins.PairPending, expiresAt: now.Add(-time.Second)},
		pending: {owner: owner, status: plugins.PairPending, expiresAt: now.Add(time.Minute)},
	}}
	s, pushes := pairServer(t, store, Extensions{Attention: sweepAttention{}}, now)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.RunAttentionSweep(ctx, time.Hour)
	s.WaitForPushes()

	wantPairWithdrawn(t, pushes, "expired", expired, []int64{owner})
	wantPairWithdrawn(t, pushes, "pending", pending, nil)
	if n := pushes.total(); n != 1 {
		t.Errorf("%d pushes in all, want the one withdrawal", n)
	}
}
