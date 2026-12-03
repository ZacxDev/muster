package hostjoin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attemptcode"
)

// clock is a settable clock for the store.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newStore() (*Store, *clock) {
	c := &clock{t: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
	return New(c.now), c
}

// mintAs is a Mint that hands out tok as token id.
func mintAs(tok string, id int64, calls *int) Mint {
	return mintRevocable(tok, id, calls, nil)
}

// mintRevocable is mintAs whose token's revocation counts into revoked.
func mintRevocable(tok string, id int64, calls, revoked *int) Mint {
	return func(string) (Minted, error) {
		if calls != nil {
			*calls++
		}
		return Minted{Token: tok, ID: id, Revoke: func() {
			if revoked != nil {
				*revoked++
			}
		}}, nil
	}
}

func create(t *testing.T, s *Store) (code, binding string, a Attempt) {
	t.Helper()
	code, binding, a, err := s.Create("198.51.100.7", "muster/1.2.3 (linux/amd64)", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := attemptcode.Normalize(code); !ok || !BindingShapeOK(binding) {
		t.Fatalf("create minted code %q binding %q", code, binding)
	}
	return code, binding, a
}

// TestTheCodeAloneCollectsNothing: the token goes only to a wait that holds
// the attempt's own binding — never to the code, another attempt's binding or
// a well-shaped invented one.
func TestTheCodeAloneCollectsNothing(t *testing.T) {
	s, _ := newStore()
	code, binding, _ := create(t, s)
	_, other, _ := create(t, s)
	if _, err := s.Approve(code, 1, "laptop", mintAs("mmt_secret", 7, nil)); err != nil {
		t.Fatal(err)
	}
	invented := BindingPrefix + strings.Repeat("A", encodedLen)
	for _, b := range []string{code, invented, "", "mhj_short"} {
		if r, _, err := s.Wait(context.Background(), b, 0); !errors.Is(err, ErrNotFound) || r.Token != "" {
			t.Fatalf("wait with %q: %+v %v; want ErrNotFound and no token", b, r, err)
		}
	}
	// Another attempt's binding reads ITS attempt (pending), never this token.
	if r, _, err := s.Wait(context.Background(), other, 0); err != nil || r.State != StatePending || r.Token != "" {
		t.Fatalf("another attempt's binding: %+v %v; want its own pending state", r, err)
	}
	r, a, err := s.Wait(context.Background(), binding, 0)
	if err != nil || r.State != StateApproved || r.Token != "mmt_secret" || r.Host != "laptop" || a.TokenID != 7 {
		t.Fatalf("the bound wait: %+v %+v %v; want the token", r, a, err)
	}
}

// TestATokenIsMintedOnceAndHandedOnlyToItsBinding: a second approval of the
// code is refused (one mint); a second wait on the same binding is handed the
// SAME token, since the first answer may never have reached the machine; at
// the attempt's end it is forgotten, and the token, handed over, not revoked.
func TestATokenIsMintedOnceAndHandedOnlyToItsBinding(t *testing.T) {
	s, c := newStore()
	code, binding, _ := create(t, s)
	calls, revoked := 0, 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_secret", 7, &calls, &revoked)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve(code, 1, "laptop", mintAs("mmt_other", 8, &calls)); !errors.Is(err, ErrNotFound) || calls != 1 {
		t.Fatalf("a second approval: %v, %d mints; want ErrNotFound and one mint", err, calls)
	}
	if _, err := s.Deny(code); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a denial after the approval: %v; want ErrNotFound", err)
	}
	if r, _, _ := s.Wait(context.Background(), binding, 0); r.Token != "mmt_secret" {
		t.Fatalf("first wait: %+v", r)
	}
	if r, _, err := s.Wait(context.Background(), binding, 0); err != nil || r.State != StateApproved || r.Token != "mmt_secret" || calls != 1 {
		t.Fatalf("second wait: %+v %v (%d mints); want the same token, one mint", r, err, calls)
	}
	if _, err := s.Lookup(code); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a used code still looks up: %v", err)
	}
	if r, _, err := s.Wait(context.Background(), code, 0); !errors.Is(err, ErrNotFound) || r.Token != "" {
		t.Fatalf("the code after the hand-over: %+v %v; want nothing", r, err)
	}
	c.add(TTL + CollectGrace)
	if s.Sweep(); s.Live() != 0 || revoked != 0 {
		t.Fatalf("at the end: %d held, revoked %d; want it forgotten, not revoked", s.Live(), revoked)
	}
	if r, _, err := s.Wait(context.Background(), binding, 0); !errors.Is(err, ErrNotFound) || r.Token != "" {
		t.Fatalf("a wait past the end: %+v %v; want ErrNotFound", r, err)
	}
}

// TestAnAttemptExpires: past TTL the code neither looks up nor approves, the
// wait reads expired, and an approved, uncollected attempt is reported by the
// sweep (its token was never handed over).
func TestAnAttemptExpires(t *testing.T) {
	s, c := newStore()
	code, binding, _ := create(t, s)
	c.add(TTL - time.Second)
	if _, err := s.Lookup(code); err != nil {
		t.Fatalf("CONTROL: a second before expiry the code does not look up: %v", err)
	}
	c.add(time.Second)
	if _, err := s.Lookup(code); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an expired code looks up: %v", err)
	}
	calls := 0
	if _, err := s.Approve(code, 1, "laptop", mintAs("mmt_x", 1, &calls)); !errors.Is(err, ErrNotFound) || calls != 0 {
		t.Fatalf("an expired code approves: %v (%d mints)", err, calls)
	}
	if r, _, err := s.Wait(context.Background(), binding, time.Hour); err != nil || r.State != StateExpired {
		t.Fatalf("the wait on an expired attempt: %+v %v; want expired", r, err)
	}

}

// TestALateApprovalIsStillCollected: an approval that lands in the code's last
// second is collected by its machine's wait a little past the TTL, within
// CollectGrace — not dropped as expired.
func TestALateApprovalIsStillCollected(t *testing.T) {
	s, c := newStore()
	code, binding, _ := create(t, s)
	c.add(TTL - time.Second)
	revoked := 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_late", 4, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	c.add(30 * time.Second)
	r, _, err := s.Wait(context.Background(), binding, 0)
	if err != nil || r.State != StateApproved || r.Token != "mmt_late" || revoked != 0 {
		t.Fatalf("a wait %s past the TTL: %+v %v (revoked %d); want the token", 30*time.Second-time.Second, r, err, revoked)
	}
}

// TestAnUncollectedTokenIsRevoked: an approved token nobody collects is
// revoked — past TTL plus CollectGrace by the sweep (and the abandon hook is
// told), and at once when the machine cancels — never left live and unused.
func TestAnUncollectedTokenIsRevoked(t *testing.T) {
	s, c := newStore()
	var told []Attempt
	s.SetOnAbandon(func(a Attempt) { told = append(told, a) })
	code, _, _ := create(t, s)
	revoked := 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_y", 9, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	c.add(TTL)
	if s.Sweep(); s.Live() != 1 || revoked != 0 || len(told) != 0 {
		t.Fatalf("CONTROL: within the grace the sweep left %d held, revoked %d, told %+v", s.Live(), revoked, told)
	}
	c.add(CollectGrace)
	s.Sweep()
	if s.Live() != 0 || revoked != 1 || len(told) != 1 || told[0].TokenID != 9 {
		t.Fatalf("sweep: %d live, revoked %d, told %+v; want the token revoked and reported", s.Live(), revoked, told)
	}

	code2, binding2, _ := create(t, s)
	if _, err := s.Approve(code2, 1, "laptop", mintRevocable("mmt_z", 10, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	if _, rv, err := s.Cancel(binding2); err != nil || !rv || revoked != 2 {
		t.Fatalf("cancel after the approval: %v, revoked %v/%d; want the token revoked", err, rv, revoked)
	}
	// A collected token is never revoked.
	code3, binding3, _ := create(t, s)
	if _, err := s.Approve(code3, 1, "laptop", mintRevocable("mmt_w", 11, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.Wait(context.Background(), binding3, 0); r.Token != "mmt_w" {
		t.Fatalf("collect: %+v", r)
	}
	c.add(TTL + CollectGrace)
	s.Sweep()
	if revoked != 2 {
		t.Fatalf("a collected token was revoked (%d revocations)", revoked)
	}
}

// TestADenialIsToldAndForgotten.
func TestADenialIsToldAndForgotten(t *testing.T) {
	s, _ := newStore()
	code, binding, _ := create(t, s)
	if _, err := s.Deny(code); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve(code, 1, "laptop", mintAs("mmt_x", 1, nil)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a denied code approves: %v", err)
	}
	if r, _, _ := s.Wait(context.Background(), binding, 0); r.State != StateDenied || r.Token != "" {
		t.Fatalf("wait after deny: %+v", r)
	}
	if r, _, err := s.Wait(context.Background(), binding, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second wait after deny: %+v %v", r, err)
	}
}

// TestACancelledCodeCannotBeApproved: the machine gave up, so the code stops
// working at once.
func TestACancelledCodeCannotBeApproved(t *testing.T) {
	s, _ := newStore()
	code, binding, _ := create(t, s)
	if _, _, err := s.Cancel(binding); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(code); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a cancelled code looks up: %v", err)
	}
	if _, _, err := s.Cancel(binding); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second cancel: %v", err)
	}
}

// TestTheCodeIsTypedLoosely: a code typed in lower case, without dashes or
// with Crockford's look-alikes names the same attempt.
func TestTheCodeIsTypedLoosely(t *testing.T) {
	s, _ := newStore()
	code, _, a := create(t, s)
	typed := strings.ToLower(strings.ReplaceAll(code, "-", " "))
	got, err := s.Lookup(typed)
	if err != nil || got.ID != a.ID || got.Host != "laptop" || got.IP != "198.51.100.7" {
		t.Fatalf("lookup %q: %+v %v", typed, got, err)
	}
	if got.Fingerprint == "" || got.Fingerprint != Fingerprint(typed) {
		t.Fatalf("fingerprint %q, want %q", got.Fingerprint, Fingerprint(typed))
	}
}

// TestAFailedMintLeavesTheAttemptPending.
func TestAFailedMintLeavesTheAttemptPending(t *testing.T) {
	s, _ := newStore()
	code, _, _ := create(t, s)
	boom := errors.New("boom")
	if _, err := s.Approve(code, 1, "laptop", func(string) (Minted, error) { return Minted{}, boom }); !errors.Is(err, boom) {
		t.Fatalf("approve: %v", err)
	}
	if _, err := s.Lookup(code); err != nil {
		t.Fatalf("after a failed mint the code no longer looks up: %v", err)
	}
	if _, err := s.Approve(code, 0, "laptop", mintAs("x", 1, nil)); !errors.Is(err, ErrNoApprover) {
		t.Fatalf("an approval with no approver: %v", err)
	}
}

// TestACancelDuringTheMintDropsTheToken: the machine gives up while the
// approval's mint runs; the token is never handed over, it is revoked, and the
// approval reports it (ErrNotFound with the token's id).
func TestACancelDuringTheMintDropsTheToken(t *testing.T) {
	s, _ := newStore()
	code, binding, _ := create(t, s)
	revoked := 0
	a, err := s.Approve(code, 1, "laptop", func(string) (Minted, error) {
		if _, _, err := s.Cancel(binding); err != nil {
			t.Errorf("cancel during the mint: %v", err)
		}
		return Minted{Token: "mmt_orphan", ID: 5, Revoke: func() { revoked++ }}, nil
	})
	if !errors.Is(err, ErrNotFound) || a.TokenID != 5 || revoked != 1 {
		t.Fatalf("approve: %+v %v (revoked %d); want ErrNotFound naming token 5, revoked", a, err, revoked)
	}
	if r, _, err := s.Wait(context.Background(), binding, 0); r.Token != "" || !errors.Is(err, ErrNotFound) {
		t.Fatalf("wait: %+v %v", r, err)
	}
}

// TestTheStoreIsBounded: past MaxLive live attempts, Create refuses; an
// expired one frees its place.
func TestTheStoreIsBounded(t *testing.T) {
	s, c := newStore()
	for i := 0; i < MaxLive; i++ {
		if _, _, _, err := s.Create(fmt.Sprintf("198.51.100.%d", i), "ua", "h"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := s.Create("203.0.113.1", "ua", "h"); !errors.Is(err, ErrFull) {
		t.Fatalf("create past MaxLive: %v; want ErrFull", err)
	}
	c.add(TTL)
	if _, _, _, err := s.Create("203.0.113.1", "ua", "h"); err != nil {
		t.Fatalf("create after the others expired: %v", err)
	}
}

// TestOneAddressCannotHoldTheStore: past MaxLivePerAddr live attempts from one
// address, Create refuses that address (ErrAddrFull) — and another address
// still gets one; an expired attempt frees the first address's place.
func TestOneAddressCannotHoldTheStore(t *testing.T) {
	s, c := newStore()
	for i := 0; i < MaxLivePerAddr; i++ {
		if _, _, _, err := s.Create("198.51.100.7", "ua", "h"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := s.Create("198.51.100.7", "ua", "h"); !errors.Is(err, ErrAddrFull) {
		t.Fatalf("a fourth attempt from one address: %v; want ErrAddrFull", err)
	}
	if _, _, _, err := s.Create("198.51.100.8", "ua", "h"); err != nil {
		t.Fatalf("another address: %v", err)
	}
	c.add(TTL)
	if _, _, _, err := s.Create("198.51.100.7", "ua", "h"); err != nil {
		t.Fatalf("the first address after its attempts expired: %v", err)
	}
}

// TestATokenIsNotHandedToAClosedRequest: a wait whose request has already
// ended does not take the approved token; the machine's next wait does. A
// hand-over the caller could not deliver (Undelivered) leaves the token for the
// next wait; with none, the attempt's end revokes it.
func TestATokenIsNotHandedToAClosedRequest(t *testing.T) {
	s, c := newStore()
	code, binding, _ := create(t, s)
	revoked := 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_keep", 3, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, _, _ := s.Wait(ctx, binding, 0); r.Token != "" || r.State == StateApproved {
		t.Fatalf("a closed request took %+v", r)
	}
	r, _, err := s.Wait(context.Background(), binding, 0)
	if err != nil || r.Token != "mmt_keep" || r.Undelivered == nil {
		t.Fatalf("the next wait: %+v %v; want the token and Undelivered", r, err)
	}
	r.Undelivered()
	if r, _, err := s.Wait(context.Background(), binding, 0); err != nil || r.Token != "mmt_keep" || revoked != 0 {
		t.Fatalf("the wait after an undelivered hand-over: %+v %v (revoked %d); want the token", r, err, revoked)
	} else {
		r.Undelivered()
	}
	c.add(TTL + CollectGrace)
	if s.Sweep(); s.Live() != 0 || revoked != 1 {
		t.Fatalf("the end, no hand-over delivered: %d held, revoked %d; want it revoked", s.Live(), revoked)
	}
}

// TestAHandOverHeldPastTheEndIsRevokedWhenUndelivered: the attempt ends while
// its one hand-over is still being written; the write then fails, so the
// token, which nothing can collect any more, is revoked at once.
func TestAHandOverHeldPastTheEndIsRevokedWhenUndelivered(t *testing.T) {
	s, c := newStore()
	code, binding, _ := create(t, s)
	revoked := 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_late", 6, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	r, _, _ := s.Wait(context.Background(), binding, 0)
	c.add(TTL + CollectGrace)
	s.Sweep()
	if s.Live() != 0 || revoked != 0 {
		t.Fatalf("CONTROL: %d held, revoked %d; want it forgotten, the handed token kept", s.Live(), revoked)
	}
	r.Undelivered()
	r.Undelivered() // a second report changes nothing
	if revoked != 1 {
		t.Fatalf("revoked %d; want the undelivered token revoked once", revoked)
	}
}

// TestACancelAfterAHandOverKeepsTheToken: two runs of the command on one
// machine share the binding (the kept attempt); run A was handed the token and
// saved it, and run B, still waiting, is stopped with Ctrl-C and cancels. The
// attempt is forgotten, but the token A saved is not revoked. Before any
// hand-over, a cancel revokes (TestAnUncollectedTokenIsRevoked).
func TestACancelAfterAHandOverKeepsTheToken(t *testing.T) {
	s, _ := newStore()
	code, binding, _ := create(t, s)
	revoked := 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_c", 12, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.Wait(context.Background(), binding, 0); r.Token != "mmt_c" {
		t.Fatalf("collect: %+v", r)
	}
	a, rv, err := s.Cancel(binding)
	if err != nil || rv || revoked != 0 || s.Live() != 0 || a.TokenID != 12 {
		t.Fatalf("cancel: %+v %v, revoked %v/%d, %d held; want it forgotten, token 12 kept", a, err, rv, revoked, s.Live())
	}
}

// TestASecondHandOverUndeliveredAfterTheEndKeepsTheToken: two waits are
// handed the token; the attempt ends and is swept while the second answer is
// still being written; that write fails. The first hand-over still stands (its
// machine may hold the token), so nothing is revoked — until the first is
// reported undelivered too.
func TestASecondHandOverUndeliveredAfterTheEndKeepsTheToken(t *testing.T) {
	s, c := newStore()
	code, binding, _ := create(t, s)
	revoked := 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_two", 13, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	first, _, _ := s.Wait(context.Background(), binding, 0)
	second, _, _ := s.Wait(context.Background(), binding, 0)
	if first.Token != "mmt_two" || second.Token != "mmt_two" {
		t.Fatalf("hand-overs: %+v %+v", first, second)
	}
	c.add(TTL + CollectGrace)
	if s.Sweep(); s.Live() != 0 || revoked != 0 {
		t.Fatalf("CONTROL: %d held, revoked %d; want it forgotten, the token kept", s.Live(), revoked)
	}
	second.Undelivered()
	if revoked != 0 {
		t.Fatalf("the second write failed and the token was revoked (%d), though the first hand-over stands", revoked)
	}
	first.Undelivered()
	if revoked != 1 {
		t.Fatalf("both hand-overs undelivered: revoked %d; want 1", revoked)
	}
}

// TestAHandedOverAttemptHoldsNoPlace: an attempt kept only to hand its token
// over again does not count against MaxLivePerAddr (or MaxLive): a machine
// that has joined does not stop the next one from that address.
func TestAHandedOverAttemptHoldsNoPlace(t *testing.T) {
	s, _ := newStore()
	for i := 0; i < MaxLivePerAddr; i++ {
		code, binding, _ := create(t, s)
		if _, err := s.Approve(code, 1, "laptop", mintAs(fmt.Sprintf("mmt_%d", i), int64(i+1), nil)); err != nil {
			t.Fatal(err)
		}
		if r, _, _ := s.Wait(context.Background(), binding, 0); r.State != StateApproved {
			t.Fatalf("collect %d: %+v", i, r)
		}
	}
	if s.Live() != MaxLivePerAddr {
		t.Fatalf("CONTROL: %d held; want the %d handed-over attempts kept", s.Live(), MaxLivePerAddr)
	}
	if _, _, _, err := s.Create("198.51.100.7", "ua", "h"); err != nil {
		t.Fatalf("a new attempt from the address: %v", err)
	}
}

// TestTheRevokeTimerRevokesWithoutASweep: an approval schedules a sweep for
// past TTL plus CollectGrace; when it fires, an uncollected token is revoked
// though nothing else touched the store.
func TestTheRevokeTimerRevokesWithoutASweep(t *testing.T) {
	s, c := newStore()
	var fire func()
	var after time.Duration
	s.afterFunc = func(d time.Duration, f func()) { after, fire = d, f }
	code, _, _ := create(t, s)
	revoked := 0
	if _, err := s.Approve(code, 1, "laptop", mintRevocable("mmt_t", 6, nil, &revoked)); err != nil {
		t.Fatal(err)
	}
	if fire == nil || after < TTL+CollectGrace {
		t.Fatalf("the approval scheduled %v (fire set %v); want a sweep after TTL+CollectGrace", after, fire != nil)
	}
	c.add(after)
	fire()
	if revoked != 1 || s.Live() != 0 {
		t.Fatalf("after the timer: revoked %d, %d live", revoked, s.Live())
	}
}

// TestAWaitWakesOnTheApproval: a wait held on a pending attempt returns the
// token as soon as the approval lands — the approval, not a timer, ends it.
func TestAWaitWakesOnTheApproval(t *testing.T) {
	s := New(nil)
	code, binding, _ := create(t, s)
	got := make(chan Result, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		r, _, _ := s.Wait(context.Background(), binding, time.Hour)
		got <- r
	}()
	<-started
	if _, err := s.Approve(code, 1, "laptop", mintAs("mmt_secret", 7, nil)); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-got:
		if r.State != StateApproved || r.Token != "mmt_secret" {
			t.Fatalf("woken wait: %+v", r)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the held wait did not wake on the approval")
	}
}

// TestAHeldWaitEndsWithItsContext.
func TestAHeldWaitEndsWithItsContext(t *testing.T) {
	s := New(nil)
	_, binding, _ := create(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, _, err := s.Wait(ctx, binding, time.Hour)
	if !errors.Is(err, context.Canceled) || r.State != StatePending {
		t.Fatalf("wait on a cancelled context: %+v %v", r, err)
	}
}

// TestDetailsAreClipped: the machine's claims are bounded and carry no
// control characters (they are shown on a page).
func TestDetailsAreClipped(t *testing.T) {
	s, _ := newStore()
	_, _, a, err := s.Create("ip", "ua\x1b[31m"+strings.Repeat("x", 500), "h\nx")
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(a.Agent)) != MaxAgentLen || strings.ContainsAny(a.Agent+a.Host, "\x1b\n") {
		t.Fatalf("details not clipped: %q %q", a.Agent, a.Host)
	}
}
