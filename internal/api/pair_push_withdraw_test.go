package api

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
)

// A PAIRING REQUEST'S NOTIFICATION GOES WHEN THE REQUEST STOPS WAITING
// (plugin_pairing.go pairSettled, withdrawExpiredPairs; docs/push.md "When a
// notification is withdrawn"), decided without a database: the store is
// memPairs, the devices are capturePush, and the re-check one fan-out later is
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

// pairPushes is capturePush with a preference store (nothing muted), which
// goNotify reads before it sends.
type pairPushes struct {
	*capturePush
	prefs *memPush
}

func (p pairPushes) Store() push.Store { return p.prefs }

// withdrawals is how many times tag was withdrawn.
func (c *capturePush) withdrawals(tag string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, p := range c.got {
		if p.Type == push.TypeResolved && p.Tag == tag {
			n++
		}
	}
	return n
}

// TestADecidedOrExpiredPairingRequestIsWithdrawnOnce: approved, denied, or
// expired undecided — each request's push is withdrawn exactly once; a request
// still pending keeps it through the sweep; a second sweep withdraws nothing.
//
// It replaces the database test of the same claims, which raced its own sweep
// (a polling loop against a real sweep and a real re-check timer). Here every
// step is a direct call, and WaitForPushes has no sender left to race.
func TestADecidedOrExpiredPairingRequestIsWithdrawnOnce(t *testing.T) {
	now := time.Unix(1<<31, 0).UTC() // any fixed instant
	const owner = 1
	const approved, denied, expired, pending int64 = 11, 12, 13, 14
	store := &memPairs{reqs: map[int64]*memPair{
		approved: {owner: owner, status: plugins.PairPending, code: "code-a", expiresAt: now.Add(time.Minute)},
		denied:   {owner: owner, status: plugins.PairPending, code: "code-d", expiresAt: now.Add(time.Minute)},
		expired:  {owner: owner, status: plugins.PairPending, code: "code-e", expiresAt: now.Add(-time.Second)},
		pending:  {owner: owner, status: plugins.PairPending, code: "code-p", expiresAt: now.Add(time.Minute)},
	}}
	cp := &capturePush{}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, Push: pairPushes{cp, &memPush{}}, Plugins: store})
	s.now = func() time.Time { return now }
	later := &capturedAfter{}
	s.clearRetry.after = later.after
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: owner, Role: authz.RoleAdmin, Via: authz.ViaSession})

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
	if a, d := cp.withdrawals(pairKey(approved)), cp.withdrawals(pairKey(denied)); a != 1 || d != 1 {
		t.Fatalf("CONTROL: after the decisions the approved request was withdrawn %d times and the denied %d; want 1, 1", a, d)
	}

	// Two sweeps: the first withdraws the expired request, the second nothing.
	s.withdrawExpiredPairs(context.Background())
	s.WaitForPushes()
	s.withdrawExpiredPairs(context.Background())
	s.WaitForPushes()

	for name, c := range map[string]struct {
		id   int64
		want int
	}{"approved": {approved, 1}, "denied": {denied, 1}, "expired": {expired, 1}, "pending": {pending, 0}} {
		if got := cp.withdrawals(pairKey(c.id)); got != c.want {
			t.Errorf("the %s request (%s): withdrawn %d times, want %d", name, pairKey(c.id), got, c.want)
		}
	}
	// Nothing else was sent: no withdrawal under a tag that is not a request's.
	cp.mu.Lock()
	total := len(cp.got)
	cp.mu.Unlock()
	if total != 3 {
		t.Errorf("%d pushes in all, want the 3 withdrawals", total)
	}
}
