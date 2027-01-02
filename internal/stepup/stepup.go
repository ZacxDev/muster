// Package stepup is the "prove it's you again" gate: an action that is worth
// more than an ordinary signed-in request — typing into a mirrored host's tmux,
// which is a shell on that host — needs a sign-in that happened RECENTLY, not
// merely a session that is still valid.
//
// The request's authentication time is put on its context by internal/api's
// session wrapper (WithAuthTime, with the session's sliding record:
// WithSession) and read by whoever gates an action (Admit; Fresh to only show
// it):
// today internal/api's mirror terminal socket and its two send routes, and,
// independently, the mirror plugin's own Attach and Paste (internal/mirror).
// Neither trusts the other to have checked.
//
// 🔴 THE TIME IS THE SIGN-IN'S, NEVER THE TOKEN'S. A GoTrue access token is
// re-minted by every refresh, so its `iat` says nothing about when the person
// last proved who they are; its `amr` timestamp does (gotrue.Claims.
// AuthenticatedAt, measured on v2.189.0 and v2.197.0). In password mode it is the session
// cookie's issue time, which only a sign-in mints.
//
// 🔴 FRESHNESS BELONGS TO ONE SESSION — ONE BROWSER ON ONE DEVICE — NEVER TO
// THE USER. The time rides in that session's own credential (the GoTrue
// session's `amr`, carried by its access cookie; in password mode the session
// cookie itself), and the one thing recorded beside it — the sliding window's
// last step-up action (Activity) — is keyed by that session, so nothing here or
// in internal/api keeps a per-user "last confirmed" anywhere. Confirming on a laptop therefore leaves the same user's
// phone exactly as stale as it was (TestAConfirmOnOneSessionLeavesAnotherStale,
// internal/api). Keep it that way: a per-user clock would let one device's
// confirm unlock every other signed-in device, including a lost one.
//
// 🔴 UNKNOWN IS STALE. A context with no authentication time — a token without
// `amr`, a machine token, no session at all — is never fresh.
package stepup

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The window: how long a session stays fresh enough for a step-up action after
// its last real authorization OR its last step-up action that succeeded (the
// sliding window, below), never longer than MaxAge after that authorization.
//
// It is ONE value for the whole process, read through Window by every gate and
// by every sentence that names it to a person (WindowText) — there is no second
// copy to drift. DefaultWindow unless the deployment configures one
// (MUSTER_STEPUP_WINDOW, read by internal/cmd/server's config → SetWindow).
const (
	// DefaultWindow is the window when nothing configures one.
	//
	// 🔴 ONE HOUR, SLIDING, UNDER A HARD CAP (operator decision; it was a fixed
	// 30 minutes, and 12 hours before that). The window runs from the
	// session's own password or passkey sign-in or confirm (never from a
	// refresh, nor from the moment a cookie is copied) and is RESET to a full
	// window by every step-up action that session performs and that succeeds
	// (Admit + Session.Commit) — but never past MaxAge after that sign-in.
	// Until it ends, that session can type into an interactive mirrored host
	// or agent terminal (a shell), mint an access key, pair a phone, approve a
	// connector request and start an agent; after it, each of those asks for
	// the credential again, and an interactive socket opened inside it loses
	// its keys when it ends (internal/api withStepUpLapse). ⚠ A credential
	// minted inside the window (an access key, a paired phone) outlives it:
	// the window bounds when one can be minted, not how long it lasts.
	DefaultWindow = time.Hour
	// MinWindow and MaxWindow bound a configured window (ParseWindow). Below a
	// minute the confirm dialog could not be answered before it expired again;
	// above a day the gate would no longer mean "recently".
	MinWindow = time.Minute
	MaxWindow = 24 * time.Hour
)

// The cap: the most time that may pass after a session's last REAL
// authorization (a sign-in, or an explicit "Confirm it's you") before a
// step-up action needs another, however busy the session has been. The
// sliding window never extends a session past it.
const (
	// DefaultMaxAge is the cap when nothing configures one (MUSTER_STEPUP_MAX_AGE).
	// A configured window longer than it raises the unconfigured cap to the
	// window (MaxAge), so a deployment that lengthened the window on purpose
	// keeps it.
	DefaultMaxAge = 12 * time.Hour
	// MaxMaxAge bounds a configured cap from above; from below it is bounded
	// by MinWindow and by the window itself (CheckMaxAge).
	MaxMaxAge = 7 * 24 * time.Hour
)

// CredentialMaxAge is the SHORTER, FIXED window for an action that changes how
// the account can be signed in to — today, adding a passkey (internal/api).
//
// 🔴 IT IS DELIBERATELY NOT THE CONFIGURABLE WINDOW. The window above was
// lengthened so that typing into one's own session is not a password wall on
// every message; a new credential is a different stake — it outlives the
// session that minted it — so a session left open for hours must not be able to
// mint one. It does not follow the configured window.
const CredentialMaxAge = 5 * time.Minute

// window holds the configured window in nanoseconds; 0 means DefaultWindow.
var window atomic.Int64

// Window is how long a sign-in stays fresh enough for a step-up action.
func Window() time.Duration {
	if d := time.Duration(window.Load()); d > 0 {
		return d
	}
	return DefaultWindow
}

// SetWindow configures the window for this process. It refuses anything
// outside [MinWindow, MaxWindow] and leaves the window as it was.
func SetWindow(d time.Duration) error {
	if err := checkWindow(d); err != nil {
		return err
	}
	window.Store(int64(d))
	return nil
}

func checkWindow(d time.Duration) error {
	if d < MinWindow || d > MaxWindow {
		return fmt.Errorf("stepup: a window of %s is outside %s–%s", d, MinWindow, MaxWindow)
	}
	return nil
}

// maxAge holds the configured cap in nanoseconds; 0 means unconfigured.
var maxAge atomic.Int64

// MaxAge is the cap: how long after a session's last real authorization a
// step-up action can still be fresh, however recently the session acted. The
// configured value (SetMaxAge), else DefaultMaxAge — or the window, when a
// configured window is longer than DefaultMaxAge.
func MaxAge() time.Duration {
	if d := time.Duration(maxAge.Load()); d > 0 {
		return d
	}
	return max(DefaultMaxAge, Window())
}

// SetMaxAge configures the cap for this process; 0 returns it to unconfigured
// (MaxAge's default). It refuses anything else that CheckMaxAge refuses against
// the CURRENT window (so set the window first) and leaves the cap as it was.
func SetMaxAge(d time.Duration) error {
	if d == 0 {
		maxAge.Store(0)
		return nil
	}
	if err := CheckMaxAge(d, Window()); err != nil {
		return err
	}
	maxAge.Store(int64(d))
	return nil
}

// CheckMaxAge refuses a cap outside [MinWindow, MaxMaxAge] or shorter than
// window: a cap below the window would make the window a lie.
func CheckMaxAge(d, window time.Duration) error {
	switch {
	case d < MinWindow || d > MaxMaxAge:
		return fmt.Errorf("must be between %s and %s", HumanDuration(MinWindow), HumanDuration(MaxMaxAge))
	case d < window:
		return fmt.Errorf("%s is shorter than the step-up window (%s)", HumanDuration(d), HumanDuration(window))
	}
	return nil
}

// ParseMaxAge reads a configured cap: "" is 0 (unconfigured: MaxAge's own
// default); anything else must be a Go duration that CheckMaxAge accepts
// against window. As ParseWindow, a typo refuses to start.
func ParseMaxAge(v string, window time.Duration) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%q is not a duration (use e.g. 12h, 90m)", v)
	}
	if err := CheckMaxAge(d, window); err != nil {
		return 0, fmt.Errorf("%q: %w", v, err)
	}
	return d, nil
}

// ParseWindow reads a configured window: "" is DefaultWindow; anything else
// must be a Go duration ("12h", "45m", "1h30m") within [MinWindow, MaxWindow].
// Zero, a negative duration, a bare number and an over-long window are all
// errors — a deployment that typed the variable wrong must fail to start rather
// than run with a gate it did not choose.
func ParseWindow(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return DefaultWindow, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%q is not a duration (use e.g. 12h, 45m)", v)
	}
	if err := checkWindow(d); err != nil {
		return 0, fmt.Errorf("%q must be between %s and %s", v, HumanDuration(MinWindow), HumanDuration(MaxWindow))
	}
	return d, nil
}

// WindowText is the window as a person reads it ("12 hours"): what every
// user-facing sentence about the gate is built from.
func WindowText() string { return HumanDuration(Window()) }

// HumanDuration writes d in whole hours, minutes and seconds, largest first,
// omitting the zero parts: "12 hours", "1 hour 30 minutes", "5 minutes".
func HumanDuration(d time.Duration) string {
	d = d.Round(time.Second)
	if d <= 0 {
		return "0 seconds"
	}
	var parts []string
	unit := func(n int64, name string) {
		if n == 1 {
			parts = append(parts, "1 "+name)
		} else if n > 1 {
			parts = append(parts, strconv.FormatInt(n, 10)+" "+name+"s")
		}
	}
	unit(int64(d/time.Hour), "hour")
	unit(int64(d%time.Hour/time.Minute), "minute")
	unit(int64(d%time.Minute/time.Second), "second")
	return strings.Join(parts, " ")
}

// staleError is ErrStale's type: its text names the CURRENT window, so it is
// computed when read rather than frozen when the package loaded.
type staleError struct{}

func (staleError) Error() string {
	return "confirm it's you: typing into this session needs a sign-in from the last " + WindowText()
}

// ErrStale is the refusal for a step-up action on a session that did not sign
// in within Window. Its text is shown to the person, so it names the remedy.
//
// ⚠ WRAP IT WITH A TYPE THAT UNWRAPS TO IT, NOT WITH fmt.Errorf("%w"): Errorf
// formats its message once, so a wrapper built at package load would keep
// naming the default window after SetWindow changed it (mirror.ErrStepUpRequired
// is the worked example).
var ErrStale error = staleError{}

type authTimeKey struct{}

// WithAuthTime records that the request's person authenticated at t.
func WithAuthTime(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, authTimeKey{}, t)
}

// AuthTime is the request's authentication time, and false when none was
// recorded.
func AuthTime(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(authTimeKey{}).(time.Time)
	if !ok || t.IsZero() {
		return time.Time{}, false
	}
	return t, true
}

// --- the sliding window ------------------------------------------------------
//
// 🔴 ONLY A STEP-UP ACTION THAT WAS PERFORMED AND SUCCEEDED SLIDES THE WINDOW.
// A gate admits an action with Admit (Fresh, plus a note on the request's
// Session that it did); the session layer (internal/api) calls Session.Commit
// only once the response shows the action succeeded (a status below 400). So a
// read, a page load, polling, an event stream, a pushed request arriving, a
// refused (stale) request, and an action that answered an error each leave the
// window exactly where it was: none of them called Admit, or none of them
// committed. A background delivery (an agent's retry, the send queue's
// dispatcher) carries no Session, so its Admit records nothing.
//
// 🔴 PER SESSION, AS THE WINDOW ALWAYS WAS. The record is keyed by the
// session's own key (the GoTrue session id; in password mode a hash of the
// session cookie) and remembers the authorization it extends: a record made
// under one sign-in is ignored once the session presents another, and another
// session's, device's or user's record is never read.
//
// 🔴 NEVER PAST THE CAP, NEVER FOR A CREDENTIAL CHANGE. Fresh still requires
// the last real authorization within MaxAge; FreshWithin (CredentialMaxAge)
// measures from the authorization alone and ignores the record.
//
// ⚠ IN MEMORY: the record lives in this process (Activity). A restart forgets
// every extension, and each session falls back to its own sign-in time plus the
// window — exactly what it had before sliding existed — so a restart can only
// shorten a window, never lengthen one.

// Activity is the process's sliding-window record: per session key, the
// authorization a session acted under and the last step-up action it
// performed. The zero value is an empty record, ready to use.
type Activity struct {
	mu sync.Mutex
	m  map[string]activity
}

type activity struct {
	auth time.Time // the authorization the action was performed under
	last time.Time // the last step-up action that succeeded
}

// activityCap bounds the record; what can no longer be fresh goes first.
const activityCap = 8192

// last is key's last action under authorization auth, and false when there is
// none (or the record is of another authorization).
func (a *Activity) last(key string, auth time.Time) (time.Time, bool) {
	if a == nil || key == "" {
		return time.Time{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.m[key]
	if !ok || !r.auth.Equal(auth) {
		return time.Time{}, false
	}
	return r.last, true
}

// extend records an action key performed at at under authorization auth.
func (a *Activity) extend(key string, auth, at time.Time) {
	if a == nil || key == "" || auth.IsZero() || at.IsZero() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]activity{}
	}
	if r, ok := a.m[key]; ok && r.auth.Equal(auth) && !at.After(r.last) {
		return
	}
	if _, ok := a.m[key]; !ok && len(a.m) >= activityCap {
		// Drop what can no longer be fresh first; a record dropped here only
		// shortens its session's window (the safe direction).
		for k, r := range a.m {
			if at.Sub(r.auth) > MaxAge() || at.Sub(r.last) > Window() {
				delete(a.m, k)
			}
		}
		for k := range a.m {
			if len(a.m) < activityCap {
				break
			}
			delete(a.m, k)
		}
	}
	a.m[key] = activity{auth: auth, last: at}
}

// Session is one request's handle on its session's sliding record: the
// session's key, and the step-up action the request's gates admitted (Admit),
// waiting for Commit.
type Session struct {
	act *Activity
	key string

	mu       sync.Mutex
	auth, at time.Time // the admitted action, zero for none
}

// NewSession is the handle for the session keyed key in act. An empty key (a
// session with nothing to key it by) slides nothing.
func NewSession(act *Activity, key string) *Session { return &Session{act: act, key: key} }

type sessionCtxKey struct{}

// WithSession puts the request's Session on ctx: its gates read the sliding
// record through it (Fresh) and note what they admitted on it (Admit).
func WithSession(ctx context.Context, s *Session) context.Context {
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, sessionCtxKey{}, s)
}

func sessionOf(ctx context.Context) *Session {
	s, _ := ctx.Value(sessionCtxKey{}).(*Session)
	return s
}

// Commit records the step-up action the request admitted, if any, as its
// session's last one, so the window runs a full Window from it (never past
// MaxAge of its authorization: Fresh checks that). The session layer calls it
// only for a request that succeeded; it is idempotent (true when it recorded).
func (s *Session) Commit() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	auth, at := s.auth, s.at
	s.auth, s.at = time.Time{}, time.Time{}
	s.mu.Unlock()
	if at.IsZero() {
		return false
	}
	s.act.extend(s.key, auth, at)
	return true
}

// Admit is a step-up GATE: Fresh, and — when fresh — a note on the request's
// Session that the gated action was admitted at now, which Session.Commit turns
// into a slid window once the request succeeds. A caller that only SHOWS
// freshness (a page's countdown, whether a control is live) uses Fresh, which
// notes nothing.
func Admit(ctx context.Context, now time.Time) bool {
	if !Fresh(ctx, now) {
		return false
	}
	if s := sessionOf(ctx); s != nil {
		auth, _ := AuthTime(ctx)
		s.mu.Lock()
		if s.at.IsZero() || now.After(s.at) {
			s.auth, s.at = auth, now
		}
		s.mu.Unlock()
	}
	return true
}

// freshness is the request's last real authorization and the instant its
// window runs from (the later of that authorization and its session's last
// step-up action under it); ok is false when there is no authorization.
func freshness(ctx context.Context) (since, auth time.Time, ok bool) {
	auth, ok = AuthTime(ctx)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	since = auth
	if s := sessionOf(ctx); s != nil {
		if last, found := s.act.last(s.key, auth); found && last.After(since) {
			since = last
		}
	}
	return since, auth, true
}

// Until is the instant a session stops being fresh, given its last real
// authorization auth and the instant its window runs from since: a full Window
// after since, but never later than MaxAge after auth.
func Until(auth, since time.Time) time.Time {
	end := since.Add(Window())
	if limit := auth.Add(MaxAge()); limit.Before(end) {
		return limit
	}
	return end
}

// Fresh reports whether the request's session may perform a step-up action at
// now: within Window of its last real authorization or of its last step-up
// action that succeeded, and within MaxAge of that authorization. Unknown is
// not fresh. It notes nothing (Admit is the gate's form).
func Fresh(ctx context.Context, now time.Time) bool {
	since, auth, ok := freshness(ctx)
	return ok && now.Sub(since) <= Window() && now.Sub(auth) <= MaxAge()
}

// FreshWithin reports whether the request's person AUTHENTICATED within maxAge
// of now. Unknown is not fresh. 🔴 It never slides: the sliding record is not
// read here, so the one caller, a credential change on CredentialMaxAge, needs
// a real sign-in from the last five minutes however busy the session has been.
func FreshWithin(ctx context.Context, now time.Time, maxAge time.Duration) bool {
	t, ok := AuthTime(ctx)
	return ok && now.Sub(t) <= maxAge
}

// FreshStamp is what a record keeps as "the sign-in this was decided on", for
// a LATER check against the window (WithinWindow: a queued message, a held
// wake): false, and no stamp, when the request is not fresh at now (Fresh).
//
// 🔴 THE STAMP CARRIES THE CAP. It is Until(auth, since) − Window, so that
// WithinWindow(stamp, t) holds exactly while t ≤ Until — the instant Fresh
// stops holding for this session with nothing more done — and a check of a
// stored stamp can never pass where Fresh would refuse: not past the window
// from the last action, and not past MaxAge from the last real authorization
// (TestAStampAgreesWithFreshEverywhere). It is never earlier than the
// authorization nor later than the last action, so a sign-out cutoff compared
// with it is judged as with either.
func FreshStamp(ctx context.Context, now time.Time) (time.Time, bool) {
	since, auth, ok := freshness(ctx)
	if !ok || now.Sub(since) > Window() || now.Sub(auth) > MaxAge() {
		return time.Time{}, false
	}
	return Until(auth, since).Add(-Window()), true
}

// GateStamp is FreshStamp read on the SAME clock reading as the request's
// gate: at the instant Admit admitted it, when it did, so a gate that let the
// request through cannot be followed by "no stamp" because the clock moved
// past the window's edge in between (audit round 2); FreshStamp at now when
// nothing was admitted (a decision with no gate of its own, a context with no
// Session).
func GateStamp(ctx context.Context, now time.Time) (time.Time, bool) {
	if s := sessionOf(ctx); s != nil {
		s.mu.Lock()
		at := s.at
		s.mu.Unlock()
		if !at.IsZero() {
			return FreshStamp(ctx, at)
		}
	}
	return FreshStamp(ctx, now)
}

// WithinWindow reports whether a stored stamp still authorizes at now: THE rule
// for a stored stamp (a queued message's, a wake's). A stamp is FreshStamp's
// (the cap already in it) or a server-stamped instant of its own; a zero stamp
// never authorizes.
func WithinWindow(stamp, now time.Time) bool {
	return !stamp.IsZero() && now.Sub(stamp) <= Window()
}

// Abandon drops the step-up action the request's gate admitted (Admit), so the
// request slides nothing whatever status it answers with: for a refusal that
// answers a navigation with a redirect (a 3xx, which the session layer would
// otherwise read as success).
func Abandon(ctx context.Context) {
	if s := sessionOf(ctx); s != nil {
		s.mu.Lock()
		s.auth, s.at = time.Time{}, time.Time{}
		s.mu.Unlock()
	}
}

// FreshUntil is the instant the request's session stops being fresh (Until) —
// zero when there is no authentication time. The terminal page uses it to
// decide whether to ask before attaching; the server re-checks regardless.
func FreshUntil(ctx context.Context) time.Time {
	since, auth, ok := freshness(ctx)
	if !ok {
		return time.Time{}
	}
	return Until(auth, since)
}
