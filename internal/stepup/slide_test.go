package stepup

import (
	"context"
	"testing"
	"time"
)

// The sliding window and its hard cap (operator decisions: one hour, reset by
// every step-up action that succeeds, never past 12 hours of the last real
// authorization). The clock is the `now` argument throughout — nothing sleeps.

// withMaxAge sets the process's cap for one test and restores the default.
func withMaxAge(t *testing.T, d time.Duration) {
	t.Helper()
	if err := SetMaxAge(d); err != nil {
		t.Fatalf("SetMaxAge(%v): %v", d, err)
	}
	t.Cleanup(func() { _ = SetMaxAge(0) })
}

// slideCtx is a request of the session keyed key in act, signed in at auth.
func slideCtx(act *Activity, key string, auth time.Time) (context.Context, *Session) {
	s := NewSession(act, key)
	return WithSession(WithAuthTime(context.Background(), auth), s), s
}

// act performs one step-up action of session key at now as a request that
// SUCCEEDED (Admit, then Commit), and reports whether the gate admitted it.
func act(a *Activity, key string, auth, now time.Time) bool {
	ctx, s := slideCtx(a, key, auth)
	ok := Admit(ctx, now)
	s.Commit()
	return ok
}

// fresh is Fresh for a NEW request of session key at now (what the next
// request of that session sees).
func fresh(a *Activity, key string, auth, now time.Time) bool {
	ctx, _ := slideCtx(a, key, auth)
	return Fresh(ctx, now)
}

// TestAnActionAt59MinutesExtendsTheWindowAFullHour: the window is one hour
// from the sign-in until a step-up action succeeds inside it; then it is a
// full hour from THAT action. Without the action, 1h01m is stale (the
// control); after an action at 59m, 1h58m is fresh, 1h59m (exactly an hour
// after the action) is fresh, and a second past is stale. FreshUntil and
// FreshStamp follow the action.
func TestAnActionAt59MinutesExtendsTheWindowAFullHour(t *testing.T) {
	var a Activity
	t0 := time.Unix(1_800_000_000, 0)
	if fresh(&a, "s1", t0, t0.Add(61*time.Minute)) {
		t.Fatal("CONTROL: 61 minutes after sign-in, with no action, is fresh")
	}
	at := t0.Add(59 * time.Minute)
	if !act(&a, "s1", t0, at) {
		t.Fatal("an action 59 minutes after sign-in was refused")
	}
	for _, c := range []struct {
		after time.Duration
		want  bool
	}{{61 * time.Minute, true}, {time.Hour + 58*time.Minute, true}, {time.Hour + 59*time.Minute, true}, {time.Hour + 59*time.Minute + time.Second, false}, {3 * time.Hour, false}} {
		if got := fresh(&a, "s1", t0, t0.Add(c.after)); got != c.want {
			t.Errorf("%v after sign-in (action at 59m): Fresh = %v, want %v", c.after, got, c.want)
		}
	}
	ctx, _ := slideCtx(&a, "s1", t0)
	if got := FreshUntil(ctx); !got.Equal(at.Add(time.Hour)) {
		t.Errorf("FreshUntil = %v, want an hour after the action (%v)", got, at.Add(time.Hour))
	}
	if got, ok := FreshStamp(ctx, at); !ok || !got.Equal(at) {
		t.Errorf("FreshStamp = %v, %v; want the action (%v): the cap is 11 hours away", got, ok, at)
	}
}

// TestNoActionForAnHourExpiresAndTheNextActionIsRefused: after the last
// action, an hour with none ends the window; the protected action that comes a
// second later is REFUSED (Admit false) and, refused, extends nothing — a
// second later it is still stale.
func TestNoActionForAnHourExpiresAndTheNextActionIsRefused(t *testing.T) {
	var a Activity
	t0 := time.Unix(1_800_000_000, 0)
	last := t0.Add(40 * time.Minute)
	act(&a, "s1", t0, last)
	if !fresh(&a, "s1", t0, last.Add(time.Hour)) {
		t.Fatal("CONTROL: exactly an hour after the last action is stale")
	}
	late := last.Add(time.Hour + time.Second)
	if act(&a, "s1", t0, late) {
		t.Fatal("a protected action an hour and a second after the last one was admitted")
	}
	if fresh(&a, "s1", t0, late.Add(time.Second)) {
		t.Error("the refused action extended the window")
	}
}

// TestOnlyACommittedAdmissionExtends: a request whose gate ran Fresh (a read,
// a page load) and one that was admitted but never committed (the action
// failed, so the session layer did not commit) extend nothing; Commit with
// nothing admitted records nothing. The positive control is the same request
// admitted AND committed.
func TestOnlyACommittedAdmissionExtends(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	at, later := t0.Add(30*time.Minute), t0.Add(61*time.Minute)

	var reads Activity
	ctx, s := slideCtx(&reads, "s1", t0)
	if !Fresh(ctx, at) {
		t.Fatal("CONTROL: 30 minutes after sign-in is stale")
	}
	if s.Commit() {
		t.Error("Commit after only a Fresh read reported a record")
	}
	if fresh(&reads, "s1", t0, later) {
		t.Error("a read (Fresh, then Commit) extended the window")
	}

	var failed Activity
	ctx, _ = slideCtx(&failed, "s1", t0)
	if !Admit(ctx, at) {
		t.Fatal("CONTROL: the admission was refused")
	}
	// no Commit: the action failed
	if fresh(&failed, "s1", t0, later) {
		t.Error("an admitted action that was never committed (it failed) extended the window")
	}

	var done Activity
	if !act(&done, "s1", t0, at) || !fresh(&done, "s1", t0, later) {
		t.Error("CONTROL: an admitted, committed action did not extend the window")
	}
}

// TestTheCapForcesReauthorizationDespiteContinuousActivity: an action every
// 50 minutes keeps the session fresh up to and including 12 hours after its
// sign-in, and not one second past it — though its last action was minutes
// ago — and nothing admitted after the cap extends it. Then a configured cap
// of 3h moves the boundary to 3h, the same way.
func TestTheCapForcesReauthorizationDespiteContinuousActivity(t *testing.T) {
	if DefaultMaxAge != 12*time.Hour || MaxAge() != 12*time.Hour {
		t.Fatalf("DefaultMaxAge = %v, MaxAge() = %v; want 12h", DefaultMaxAge, MaxAge())
	}
	t0 := time.Unix(1_800_000_000, 0)
	for _, capAt := range []time.Duration{0, 3 * time.Hour} {
		if capAt != 0 {
			withMaxAge(t, capAt)
		}
		limit := MaxAge()
		var a Activity
		var last time.Time
		for d := 50 * time.Minute; d < limit; d += 50 * time.Minute {
			last = t0.Add(d)
			if !act(&a, "s1", t0, last) {
				t.Fatalf("cap %v: an action %v after sign-in (the previous 50 minutes before) was refused", limit, d)
			}
		}
		if !fresh(&a, "s1", t0, t0.Add(limit)) {
			t.Errorf("cap %v: exactly the cap after sign-in, last action %v ago, is stale", limit, t0.Add(limit).Sub(last))
		}
		past := t0.Add(limit + time.Second)
		if past.Sub(last) > Window() {
			t.Fatalf("FIXTURE: the last action (%v before the cap) is not inside the window, so the cap is not what is tested", t0.Add(limit).Sub(last))
		}
		if fresh(&a, "s1", t0, past) {
			t.Errorf("cap %v: a second past the cap is fresh (last action %v ago)", limit, past.Sub(last))
		}
		if act(&a, "s1", t0, past) {
			t.Errorf("cap %v: an action past the cap was admitted", limit)
		}
		ctx, _ := slideCtx(&a, "s1", t0)
		if got := FreshUntil(ctx); !got.Equal(t0.Add(limit)) {
			t.Errorf("cap %v: FreshUntil = %v, want the cap %v", limit, got, t0.Add(limit))
		}
		// A new real authorization starts a new cap: the same session key
		// signed in again is fresh, and its old record is not read.
		t1 := past
		if !fresh(&a, "s1", t1, t1.Add(time.Minute)) || fresh(&a, "s1", t1, t1.Add(61*time.Minute)) {
			t.Errorf("cap %v: a re-authorization did not start its own window", limit)
		}
	}
}

// TestAnotherSessionsWindowIsUnaffected: one session's action leaves another
// session (another device, another person: a different key) exactly as it was,
// and a record made under one authorization is not read by the same key under
// another, older one. A request with no session (a background delivery) neither
// reads nor writes the record.
func TestAnotherSessionsWindowIsUnaffected(t *testing.T) {
	var a Activity
	t0 := time.Unix(1_800_000_000, 0)
	act(&a, "laptop", t0, t0.Add(59*time.Minute))
	at := t0.Add(90 * time.Minute)
	if !fresh(&a, "laptop", t0, at) {
		t.Fatal("CONTROL: the acting session is not extended")
	}
	if fresh(&a, "phone", t0, at) {
		t.Error("another session signed in at the same instant was extended by the laptop's action")
	}
	if fresh(&a, "laptop", t0.Add(-time.Second), at) {
		t.Error("a record made under one authorization was read under another")
	}
	ctx := WithAuthTime(context.Background(), t0)
	if !Admit(ctx, t0.Add(10*time.Minute)) || Fresh(ctx, at) {
		t.Error("a request with no session: admitted inside the window, and then extended")
	}
}

// TestCredentialChangesKeepTheFixedFiveMinutes: however recently the session
// acted, a credential change (FreshWithin CredentialMaxAge) needs a real
// sign-in from the last five minutes — the sliding record is never read there.
func TestCredentialChangesKeepTheFixedFiveMinutes(t *testing.T) {
	var a Activity
	t0 := time.Unix(1_800_000_000, 0)
	act(&a, "s1", t0, t0.Add(5*time.Minute))
	ctx, _ := slideCtx(&a, "s1", t0)
	at := t0.Add(6 * time.Minute)
	if !Fresh(ctx, at) {
		t.Fatal("CONTROL: the session is not fresh for an ordinary step-up")
	}
	if FreshWithin(ctx, at, CredentialMaxAge) {
		t.Error("an action a minute ago made a credential change fresh six minutes after sign-in")
	}
	if !FreshWithin(ctx, t0.Add(4*time.Minute), CredentialMaxAge) {
		t.Error("CONTROL: four minutes after sign-in is stale for a credential change")
	}
}

// TestTheCapIsBoundedAndNeverBelowTheWindow: MUSTER_STEPUP_MAX_AGE's reader
// refuses zero, garbage, anything over a week, and anything below the window,
// and SetMaxAge all but zero of those; unset (and SetMaxAge(0)) is MaxAge's
// default, which is 12h, or the window when a configured window is longer. A
// refused SetMaxAge leaves the cap as it was.
func TestTheCapIsBoundedAndNeverBelowTheWindow(t *testing.T) {
	for _, v := range []string{"0", "-1h", "59s", "169h", "12", "twelve", "30m"} {
		if d, err := ParseMaxAge(v, time.Hour); err == nil {
			t.Errorf("ParseMaxAge(%q, 1h) = %v, want an error", v, d)
		}
	}
	for v, want := range map[string]time.Duration{"": 0, "1h": time.Hour, " 12h ": 12 * time.Hour, "36h": 36 * time.Hour, "168h": MaxMaxAge} {
		if d, err := ParseMaxAge(v, time.Hour); err != nil || d != want {
			t.Errorf("ParseMaxAge(%q, 1h) = %v, %v; want %v", v, d, err, want)
		}
	}
	if _, err := ParseMaxAge("2h", 3*time.Hour); err == nil {
		t.Error("a 2h cap under a 3h window was accepted")
	}
	withWindow(t, 20*time.Hour)
	if got := MaxAge(); got != 20*time.Hour {
		t.Errorf("unconfigured cap under a 20h window = %v, want the window", got)
	}
	withMaxAge(t, 30*time.Hour)
	for _, d := range []time.Duration{-time.Hour, 19 * time.Hour, MaxMaxAge + time.Second} {
		if err := SetMaxAge(d); err == nil {
			t.Errorf("SetMaxAge(%v) under a 20h window was accepted", d)
		}
		if MaxAge() != 30*time.Hour {
			t.Fatalf("a refused SetMaxAge(%v) changed the cap to %v", d, MaxAge())
		}
	}
	if err := SetMaxAge(0); err != nil || MaxAge() != 20*time.Hour {
		t.Errorf("SetMaxAge(0) = %v, MaxAge() = %v; want the unconfigured cap (the 20h window)", err, MaxAge())
	}
}

// TestAStoredStampIsJudgedByTheOneRule: WithinWindow is the rule a queued
// message's or a wake's stamp is checked by: inside the window inclusive, a
// second past is not, and a zero stamp never is.
func TestAStoredStampIsJudgedByTheOneRule(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	if !WithinWindow(t0, t0.Add(Window())) || WithinWindow(t0, t0.Add(Window()+time.Second)) || WithinWindow(time.Time{}, t0) {
		t.Error("WithinWindow: wrong at the boundary, past it, or for a zero stamp")
	}
}

// TestTheRecordIsBounded: past activityCap sessions, the record drops entries
// rather than growing without bound, and the newest entry survives.
func TestTheRecordIsBounded(t *testing.T) {
	var a Activity
	t0 := time.Unix(1_800_000_000, 0)
	for i := 0; i < activityCap+50; i++ {
		act(&a, "k"+time.Duration(i).String(), t0, t0.Add(time.Minute))
	}
	if n := len(a.m); n > activityCap {
		t.Errorf("the record holds %d entries, over its cap %d", n, activityCap)
	}
	last := "k" + time.Duration(activityCap+49).String()
	if !fresh(&a, last, t0, t0.Add(61*time.Minute)) {
		t.Error("the newest entry was dropped")
	}
}

// TestAStampAgreesWithFreshEverywhere is the property the stored-stamp rule
// must keep (audit round 1): for a session with a given history of actions, a
// stamp taken at n0 (FreshStamp) exists exactly when Fresh holds at n0, and
// WithinWindow(stamp, t) holds exactly when Fresh holds at t, for every later t
// with nothing more done — so a deferred check (a held wake, a queued message)
// can never authorize past the window OR past the cap. Swept over: the default
// cap and a configured 90-minute one (which binds inside a single window);
// histories of no action, one at 59m, and one every 50m to the cap; stamp and
// check instants on grids of odd steps (7m13s, 3m17s) that overshoot the cap by
// two windows, plus each history's exact boundaries and a second either side.
func TestAStampAgreesWithFreshEverywhere(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	checked, binding := 0, 0
	for _, capAt := range []time.Duration{0, 90 * time.Minute} {
		if capAt != 0 {
			withMaxAge(t, capAt)
		}
		limit, win := MaxAge(), Window()
		var every []time.Duration
		for d := 50 * time.Minute; d < limit; d += 50 * time.Minute {
			every = append(every, d)
		}
		for _, hist := range [][]time.Duration{nil, {59 * time.Minute}, every} {
			var a Activity
			last := time.Duration(0)
			for _, d := range hist {
				if d > limit {
					continue
				}
				act(&a, "s1", t0, t0.Add(d))
				last = d
			}
			ctx, _ := slideCtx(&a, "s1", t0)
			end := limit + 2*win
			var points []time.Duration
			for d := last; d <= end; d += 7*time.Minute + 13*time.Second {
				points = append(points, d)
			}
			for _, b := range []time.Duration{last + win, limit} {
				points = append(points, b-time.Second, b, b+time.Second)
			}
			for _, n0 := range points {
				if n0 < last {
					continue
				}
				now := t0.Add(n0)
				stamp, ok := FreshStamp(ctx, now)
				if ok != Fresh(ctx, now) {
					t.Fatalf("cap %v, history %v: at %v FreshStamp ok=%v but Fresh=%v", limit, hist, n0, ok, Fresh(ctx, now))
				}
				if !ok {
					continue
				}
				if Until(t0, t0.Add(last)).Before(t0.Add(last).Add(win)) {
					binding++
				}
				checks := []time.Duration{}
				for d := n0; d <= end; d += 3*time.Minute + 17*time.Second {
					checks = append(checks, d)
				}
				for _, b := range []time.Duration{last + win, limit} {
					checks = append(checks, b-time.Second, b, b+time.Second)
				}
				for _, c := range checks {
					if c < n0 {
						continue
					}
					at := t0.Add(c)
					checked++
					if got, want := WithinWindow(stamp, at), Fresh(ctx, at); got != want {
						t.Fatalf("cap %v, history %v: stamp taken at %v, checked at %v: WithinWindow=%v, Fresh=%v", limit, hist, n0, c, got, want)
					}
				}
			}
		}
	}
	// CONTROL: the sweep reached stamps where the cap, not the window, ends
	// freshness, and checked thousands of instants.
	if binding == 0 || checked < 1000 {
		t.Fatalf("CONTROL: %d stamps where the cap binds, %d checks", binding, checked)
	}
}

// TestAbandonDropsTheAdmission: a refusal answered with a redirect calls
// Abandon, after which the session layer's Commit records nothing. Control:
// the same admission without Abandon is recorded.
func TestAbandonDropsTheAdmission(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	for _, abandon := range []bool{true, false} {
		var a Activity
		ctx, s := slideCtx(&a, "s1", t0)
		if !Admit(ctx, t0.Add(30*time.Minute)) {
			t.Fatal("CONTROL: the admission was refused")
		}
		if abandon {
			Abandon(ctx)
		}
		if got := s.Commit(); got == abandon {
			t.Errorf("abandon=%v: Commit recorded %v", abandon, got)
		}
		if got := fresh(&a, "s1", t0, t0.Add(61*time.Minute)); got == abandon {
			t.Errorf("abandon=%v: fresh at 61 minutes = %v", abandon, got)
		}
	}
}
