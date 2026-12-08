package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/stepup"
)

// The sliding step-up window end to end, through the real session wrapper
// (requireSession → withStepUpSlide), a real gate (requireFreshSignIn on POST
// /account/tokens) and a real handler, on the password-mode step-up clock
// (stepUpClock). Minting an access key is the step-up action: it answers 200
// when the gate let it through, 403 with X-Muster-Step-Up when it did not.

// slideClock is a settable step-up clock.
type slideClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *slideClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *slideClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// slideServer is freshGateServer on a settable clock, and the instant t0 a
// session signs in at (whole seconds, as the cookie stamps it).
func slideServer(t *testing.T) (*Server, http.Handler, *slideClock, time.Time) {
	t.Helper()
	s, h, _, _ := freshGateServer(t)
	t0 := time.Unix(time.Now().Unix(), 0)
	c := &slideClock{t: t0}
	s.stepUpClock = c.now
	return s, h, c, t0
}

// mint is the step-up action at the clock's now, for the session cookie ck.
func mint(h http.Handler, ck reqOpt) *httptest.ResponseRecorder {
	return do(h, http.MethodPost, accountTokensPath, url.Values{"name": {"laptop"}}, ck)
}

// admitted reports whether a mint got through the gate (and so was performed).
func admitted(t *testing.T, w *httptest.ResponseRecorder) bool {
	t.Helper()
	switch {
	case w.Code == http.StatusOK && w.Header().Get("X-Muster-Step-Up") == "":
		return true
	case w.Code == http.StatusForbidden && w.Header().Get("X-Muster-Step-Up") != "":
		return false
	}
	t.Fatalf("a mint answered %d (X-Muster-Step-Up %q): neither performed nor refused as stale: %s", w.Code, w.Header().Get("X-Muster-Step-Up"), w.Body)
	return false
}

// TestASucceededStepUpActionSlidesTheWindow: a session signed in at t0 is
// stale at 1h01m with nothing done (the control). An action at 59m — performed,
// 200 — makes 1h58m fresh, and an action then keeps it fresh to 2h58m; an
// hour and a second with no action ends it, and the action that comes then is
// refused and extends nothing. The answer to a performed action says how long
// the session now stays fresh (StepUpFreshForHeader: a full hour).
func TestASucceededStepUpActionSlidesTheWindow(t *testing.T) {
	s, h, clk, t0 := slideServer(t)
	ck := passwordCookie(s, t0)

	clk.set(t0.Add(61 * time.Minute))
	if admitted(t, mint(h, passwordCookie(s, t0.Add(-time.Second)))) {
		t.Fatal("CONTROL: a session 61 minutes past its sign-in, with no action, was let through")
	}

	clk.set(t0.Add(59 * time.Minute))
	w := mint(h, ck)
	if !admitted(t, w) {
		t.Fatal("an action 59 minutes after sign-in was refused")
	}
	if got := w.Header().Get(StepUpFreshForHeader); got != strconv.FormatInt(time.Hour.Milliseconds(), 10) {
		t.Errorf("the performed action's %s = %q, want a full hour (%d)", StepUpFreshForHeader, got, time.Hour.Milliseconds())
	}

	clk.set(t0.Add(time.Hour + 58*time.Minute))
	if !admitted(t, mint(h, ck)) {
		t.Fatal("1h58m after sign-in, 59 minutes after an action, was refused: the window did not slide")
	}

	// The last action was at 1h58m: an hour and a second later is stale.
	late := t0.Add(2*time.Hour + 58*time.Minute + time.Second)
	clk.set(late)
	w = mint(h, ck)
	if admitted(t, w) {
		t.Fatal("an hour and a second after the last action was let through")
	}
	if w.Header().Get(StepUpFreshForHeader) != "" {
		t.Errorf("a refused action carries %s", StepUpFreshForHeader)
	}
	clk.set(late.Add(time.Second))
	if admitted(t, mint(h, ck)) {
		t.Error("the refused action extended the window")
	}
}

// TestReadsAndFailedActionsDoNotSlideTheWindow: at 30 minutes a session reads
// the access keys page (200) and performs a gated action that FAILS (a
// connector approval on a server with no connector store: the gate admits it,
// the handler answers 503); at 61 minutes it is stale, exactly as if it had
// done nothing. The control is the same 30-minute point with a performed
// action, after which 61 minutes is fresh.
func TestReadsAndFailedActionsDoNotSlideTheWindow(t *testing.T) {
	s, h, clk, t0 := slideServer(t)
	ck := passwordCookie(s, t0)
	clk.set(t0.Add(30 * time.Minute))
	if w := do(h, http.MethodGet, accountTokensPath, nil, ck); w.Code != http.StatusOK || w.Header().Get(StepUpFreshForHeader) != "" {
		t.Fatalf("the access keys page: %d, %s %q", w.Code, StepUpFreshForHeader, w.Header().Get(StepUpFreshForHeader))
	}
	w := do(h, http.MethodPost, "/ui/connector-requests/7/approve", url.Values{}, ck)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("X-Muster-Step-Up") != "" || !says(w.Body.String(), ConnectorsUnconfigured) {
		t.Fatalf("FIXTURE: the connector approval did not pass the gate and fail: %d %s", w.Code, w.Body)
	}
	if w.Header().Get(StepUpFreshForHeader) != "" {
		t.Errorf("a failed action carries %s", StepUpFreshForHeader)
	}
	clk.set(t0.Add(61 * time.Minute))
	if admitted(t, mint(h, ck)) {
		t.Error("a read and a failed action at 30 minutes slid the window: 61 minutes after sign-in was let through")
	}

	s2, h2, clk2, t2 := slideServer(t)
	ck2 := passwordCookie(s2, t2)
	clk2.set(t2.Add(30 * time.Minute))
	if !admitted(t, mint(h2, ck2)) {
		t.Fatal("CONTROL: an action at 30 minutes was refused")
	}
	clk2.set(t2.Add(61 * time.Minute))
	if !admitted(t, mint(h2, ck2)) {
		t.Error("CONTROL: a performed action at 30 minutes did not slide the window")
	}
}

// TestTheCapEndsAContinuouslyActiveSession: an action every 50 minutes keeps a
// session fresh through 11h40m, and at 12h — its last action 20 minutes ago — it
// is still fresh; a second past 12 hours it is refused, whatever it did.
func TestTheCapEndsAContinuouslyActiveSession(t *testing.T) {
	s, h, clk, t0 := slideServer(t)
	ck := passwordCookie(s, t0)
	for d := 50 * time.Minute; d < 12*time.Hour; d += 50 * time.Minute {
		clk.set(t0.Add(d))
		if !admitted(t, mint(h, ck)) {
			t.Fatalf("an action %v after sign-in, 50 minutes after the last, was refused", d)
		}
	}
	clk.set(t0.Add(12 * time.Hour))
	if !admitted(t, mint(h, ck)) {
		t.Fatal("exactly 12 hours after sign-in, 20 minutes after the last action, was refused")
	}
	clk.set(t0.Add(12*time.Hour + time.Second))
	if admitted(t, mint(h, ck)) {
		t.Error("a second past the 12-hour cap, a second after the last action, was let through")
	}
}

// TestAnotherSessionsWindowDoesNotSlide: two sessions (two browsers: two
// cookies, signed in a second apart) — the first acts at 59 minutes, and at 90
// minutes the first is fresh and the second is stale, as it would be had the
// first done nothing.
func TestAnotherSessionsWindowDoesNotSlide(t *testing.T) {
	s, h, clk, t0 := slideServer(t)
	laptop, phone := passwordCookie(s, t0), passwordCookie(s, t0.Add(time.Second))
	clk.set(t0.Add(59 * time.Minute))
	if !admitted(t, mint(h, laptop)) {
		t.Fatal("the laptop's action at 59 minutes was refused")
	}
	clk.set(t0.Add(90 * time.Minute))
	if admitted(t, mint(h, phone)) {
		t.Error("the phone's session slid with the laptop's action")
	}
	if !admitted(t, mint(h, laptop)) {
		t.Error("CONTROL: the laptop's own session did not slide")
	}
}

// TestAnInteractiveAttachDoesNotSlideTheWindow (audit round 1, 🟡): opening
// an interactive terminal is GATED on freshness but is not an action that
// slides the window — the page re-attaches rw by itself (on load, on a
// reconnect, on a restore from the back-forward cache), so an idle open tab
// would otherwise keep its session fresh up to the cap. A session signed in at
// t0 attaches rw at 50 and 55 minutes; at 61 minutes the attach is refused.
// Control: the same session with a step-up ACTION committed at 50 minutes
// (the record the session layer writes for a performed action) attaches at 61.
func TestAnInteractiveAttachDoesNotSlideTheWindow(t *testing.T) {
	for _, acted := range []bool{false, true} {
		s, ts := terminalServer(t, newFakeTerminal())
		t0 := time.Unix(time.Now().Unix(), 0)
		clk := &slideClock{t: t0}
		s.stepUpClock = clk.now
		value := auth.SignSession(s.auth.uiSessionSecret(), t0, sessionTTL)
		dial := func() (*websocket.Conn, *http.Response, error) {
			h := http.Header{}
			h.Set("Cookie", sessionCookieName+"="+value)
			h.Set("Origin", ts.URL)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/agents/keen-wren/terminal/ws?mode=rw", &websocket.DialOptions{HTTPHeader: h})
		}
		for _, at := range []time.Duration{50 * time.Minute, 55 * time.Minute} {
			clk.set(t0.Add(at))
			c, _, err := dial()
			if err != nil {
				t.Fatalf("acted=%v: the rw attach at %v was refused: %v", acted, at, err)
			}
			if m, _ := readUntil(t, c, "ready"); m["mode"] != "rw" {
				t.Fatalf("acted=%v: attached %q at %v, want rw", acted, m["mode"], at)
			}
			c.Close(websocket.StatusNormalClosure, "")
		}
		if acted {
			sess := stepup.NewSession(&s.stepUpActivity, stepUpCookieKey(value))
			ctx := stepup.WithSession(stepup.WithAuthTime(context.Background(), t0), sess)
			if !stepup.Admit(ctx, t0.Add(50*time.Minute)) || !sess.Commit() {
				t.Fatal("FIXTURE: the control's action was not recorded")
			}
		}
		clk.set(t0.Add(61 * time.Minute))
		c, resp, err := dial()
		switch {
		case acted && err != nil:
			t.Errorf("CONTROL: after an action at 50 minutes, the attach at 61 was refused: %v", err)
		case !acted && err == nil:
			c.CloseNow()
			t.Error("rw attaches at 50 and 55 minutes slid the window: the attach at 61 minutes was let through")
		case !acted && (resp == nil || resp.StatusCode != http.StatusForbidden):
			t.Errorf("the attach at 61 minutes failed, but not as a 403 refusal: %v", err)
		}
		if err == nil {
			c.CloseNow()
		}
	}
}
