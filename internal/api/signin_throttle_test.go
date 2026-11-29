package api

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/gotrue/gotruetest"
)

// The sign-in throttle's lockout resistance (signin_limiter.go): a stranger who
// knows an email must not be able to keep its owner out.
//
// The numbers are LITERALS on purpose, not the constants: these tests pin the
// contract (3 free failures per account and address, a ceiling of 50 failures
// in any hour per account), so a change to a constant has to change a test
// too.

const (
	ownerEmail = "owner@example.com"
	ownerPW    = "correct horse battery" // gtFixture.member's password
)

func (f *gtFixture) login(email, pw, ip string, opts ...reqOpt) *loginResult {
	w := do(f.edge, http.MethodPost, "/login", url.Values{"email": {email}, "password": {pw}}, append([]reqOpt{fromIP(ip)}, opts...)...)
	return &loginResult{code: w.Code, cookies: w.Result().Cookies()}
}

type loginResult struct {
	code    int
	cookies []*http.Cookie
}

func withRawCookie(c *http.Cookie) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value}) }
}

// TestAnAttackerAddressCannotLockTheOwnerOutOfPasswordSignIn: one address
// failing at the owner's email for hours — always waiting out its own backoff,
// so it spends every attempt it is given — never refuses the owner's correct
// password from the owner's own address. The attacker's address stays in its
// own backoff throughout.
func TestAnAttackerAddressCannotLockTheOwnerOutOfPasswordSignIn(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	const attacker, owner = "198.51.100.66", "203.0.113.10"
	for i := 0; i < 40; i++ {
		if c := f.login(ownerEmail, "wrong password!!", attacker).code; c != http.StatusUnauthorized {
			t.Fatalf("attacker failure %d: %d, want 401 (it waited out its backoff)", i+1, c)
		}
		// Under the attack, at every point: the owner signs in from their own address.
		if i == 3 || i == 39 {
			if c := f.login(ownerEmail, ownerPW, owner).code; c != http.StatusSeeOther {
				t.Fatalf("the owner's correct password from another address was refused after one attacker address failed %d times: %d (want 303)", i+1, c)
			}
		}
		if i < 39 {
			f.fake.Advance(5*time.Minute + time.Second)
		}
	}
	// The attacker's own address is still held back, without asking GoTrue.
	calls := f.fake.CountCalls(http.MethodPost, "/token")
	if c := f.login(ownerEmail, "wrong password!!", attacker).code; c != http.StatusTooManyRequests {
		t.Fatalf("the attacker's address straight after its last failure: %d, want 429", c)
	}
	if n := f.fake.CountCalls(http.MethodPost, "/token"); n != calls {
		t.Fatalf("a throttled attempt reached GoTrue (%d calls, was %d)", n, calls)
	}
}

// TestAnIPv6PrefixIsOneAddress: rotating addresses inside one /64 is one
// address for the per-address backoff, so it neither escapes the backoff nor
// counts as a distributed attack; another /64 is unaffected.
func TestAnIPv6PrefixIsOneAddress(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	for i := 1; i <= 4; i++ {
		if c := f.login(ownerEmail, "wrong password!!", "2001:db8:1:1::"+strconv.Itoa(i)).code; c != http.StatusUnauthorized {
			t.Fatalf("failure %d inside the /64: %d", i, c)
		}
	}
	if c := f.login(ownerEmail, "wrong password!!", "2001:db8:1:1::99").code; c != http.StatusTooManyRequests {
		t.Fatalf("a fifth address in the same /64: %d, want 429 (one /64 is one address)", c)
	}
	if c := f.login(ownerEmail, ownerPW, "2001:db8:1:2::1").code; c != http.StatusSeeOther {
		t.Fatalf("the owner from another /64: %d, want 303", c)
	}
}

// TestAPerAccountCeilingTripsUnderADistributedAttack: failures spread one per
// address are not held back by the per-address backoff, so a ceiling per
// account bounds them — 50 an hour. Below it a fresh address signs in; at it
// every address without a device cookie is refused without asking GoTrue; a
// browser the owner signed in on before (its muster_device cookie) still signs
// in; an hour later the ceiling has passed.
func TestAPerAccountCeilingTripsUnderADistributedAttack(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	// The owner's own browser signs in once and keeps its device cookie.
	first := f.login(ownerEmail, ownerPW, "203.0.113.10")
	var device *http.Cookie
	for _, c := range first.cookies {
		if c.Name == "__Host-"+knownDeviceCookieName {
			device = c
		}
	}
	if first.code != http.StatusSeeOther || device == nil {
		t.Fatalf("the owner's first sign-in: %d, device cookie %v", first.code, device)
	}
	attack := func(from, to int) {
		for i := from; i < to; i++ {
			ip := "198.51." + strconv.Itoa(100+i/250) + "." + strconv.Itoa(i%250+1)
			if c := f.login(ownerEmail, "wrong password!!", ip).code; c != http.StatusUnauthorized {
				t.Fatalf("distributed failure %d: %d, want 401", i+1, c)
			}
		}
	}
	attack(0, 49)
	if c := f.login(ownerEmail, ownerPW, "203.0.113.20").code; c != http.StatusSeeOther {
		t.Fatalf("49 failures from 49 addresses, the owner from a fresh address: %d, want 303 (below the ceiling)", c)
	}
	attack(49, 50)
	calls := f.fake.CountCalls(http.MethodPost, "/token")
	if c := f.login(ownerEmail, ownerPW, "203.0.113.30").code; c != http.StatusTooManyRequests {
		t.Fatalf("50 failures from 50 addresses, the right password from a fresh address: %d, want 429 (the ceiling)", c)
	}
	if c := f.login(ownerEmail, "wrong password!!", "198.51.200.1").code; c != http.StatusTooManyRequests {
		t.Fatalf("at the ceiling, another fresh attacker address: %d, want 429", c)
	}
	if n := f.fake.CountCalls(http.MethodPost, "/token"); n != calls {
		t.Fatalf("an attempt refused by the ceiling reached GoTrue (%d calls, was %d)", n, calls)
	}
	if c := f.login(ownerEmail, ownerPW, "203.0.113.10", withRawCookie(device)).code; c != http.StatusSeeOther {
		t.Fatalf("at the ceiling, the owner's known device with the right password: %d, want 303", c)
	}
	// The count slides: the failures leave it as their hour passes.
	f.fake.Advance(2*time.Hour + time.Second)
	if c := f.login(ownerEmail, ownerPW, "203.0.113.30").code; c != http.StatusSeeOther {
		t.Fatalf("two hours after the ceiling tripped, a fresh address: %d, want 303", c)
	}
}

// TestTheCeilingIsNotResetAtAWindowBoundary: 49 distributed failures, then,
// one second past the hour they started, more from fresh addresses. A fixed
// one-hour window would forget all 49 and admit 50 more (about 100 in two
// seconds); the sliding count still holds about 49 of them, so the third
// failure after the boundary is refused, and so is the owner at a fresh
// address.
func TestTheCeilingIsNotResetAtAWindowBoundary(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	fail := func(i int) int {
		return f.login(ownerEmail, "wrong password!!", "198.51."+strconv.Itoa(100+i/250)+"."+strconv.Itoa(i%250+1)).code
	}
	for i := 0; i < 49; i++ {
		if c := fail(i); c != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i+1, c)
		}
	}
	f.fake.Advance(time.Hour + time.Second)
	for i := 49; i < 51; i++ {
		if c := fail(i); c != http.StatusUnauthorized {
			t.Fatalf("failure %d, just past the boundary: %d, want 401 (49.99 < 50)", i+1, c)
		}
	}
	if c := fail(51); c != http.StatusTooManyRequests {
		t.Fatalf("the third failure just past the hour boundary: %d, want 429 (the count slides, it is not reset)", c)
	}
	if c := f.login(ownerEmail, ownerPW, "203.0.113.30").code; c != http.StatusTooManyRequests {
		t.Fatalf("the owner at a fresh address just past the boundary: %d, want 429", c)
	}
}

// TestStepUpIsNotThrottledByAnonymousSignInFailures: anonymous failures at the
// owner's email — enough to trip the per-account ceiling, some from the
// owner's own address — do not stop the signed-in owner confirming with the
// right password. The step-up confirm has its own count, keyed on the
// session's user.
func TestStepUpIsNotThrottledByAnonymousSignInFailures(t *testing.T) {
	r := newStepUpRig(t)
	at, rt, _ := r.fake.Mint(r.owner)
	const mine = "203.0.113.10"
	for i := 0; i < 60; i++ {
		ip := "198.51.100." + strconv.Itoa(i+1)
		if i%10 == 0 {
			ip = mine
		}
		do(r.edge, http.MethodPost, "/login", url.Values{"email": {"owner@example.com"}, "password": {"wrong password!!"}}, fromIP(ip))
	}
	if c := do(r.edge, http.MethodPost, "/login", url.Values{"email": {"owner@example.com"}, "password": {stepUpOwnerPW}}, fromIP("203.0.113.99")).Code; c != http.StatusTooManyRequests {
		t.Fatalf("control: 60 distributed failures did not trip the sign-in ceiling: %d, want 429", c)
	}
	if w := r.confirm(at, rt, url.Values{"password": {stepUpOwnerPW}}, fromIP(mine)); w.Code != http.StatusOK {
		t.Fatalf("the signed-in owner's step-up after anonymous failures at their email: %d %s, want 200", w.Code, w.Body)
	}
}

// TestAnonymousPromptsCannotExhaustASignedInReProof: with GoTrue's passkey
// limiter on (the fake keys it as v2.197.0 does: the options route, per
// rate-limit header value, burst 30), anonymous sign-in prompts from address A
// use up A's bucket — the anonymous sign-in stays on the address — but the
// signed-in owner at A can still re-prove with a passkey (the step-up confirm
// and the enrolment proof), because a re-proof is keyed on the user
// (reproofRateKey). That allowance is still bounded: 30 at once per user,
// whatever address a session comes from.
func TestAnonymousPromptsCannotExhaustASignedInReProof(t *testing.T) {
	r := newPasskeyStepUpRig(t)
	r.fake.LimitPasskeyOptions(30)
	at, rt, _ := r.fake.Mint(r.owner)
	const shared = "198.51.100.7"
	anon := func(ip string) int {
		return postJSON(r.edge, passkeySignInOptionsPath, map[string]any{}, fromIP(ip)).Code
	}
	for i := 0; i < 30; i++ {
		if c := anon(shared); c != http.StatusOK {
			t.Fatalf("anonymous prompt %d from one address: %d, want 200", i+1, c)
		}
	}
	if c := anon(shared); c != http.StatusTooManyRequests {
		t.Fatalf("control: the 31st anonymous prompt from one address: %d, want 429 (GoTrue's per-address limit)", c)
	}
	reproof := func(path, ip string) int {
		return postJSON(r.edge, path, map[string]any{}, withCookies(at, rt), fromIP(ip)).Code
	}
	if c := reproof(pkConfirmOptions, shared); c != http.StatusOK {
		t.Fatalf("the signed-in owner's step-up passkey prompt from the address anonymous prompts emptied: %d, want 200", c)
	}
	if w := r.passkeyConfirm(t, at, rt, "owner-cred", gotruetest.FlagUPUV, fromIP(shared)); w.Code != http.StatusOK {
		t.Fatalf("the signed-in owner's step-up passkey confirm from that address: %d %s, want 200", w.Code, w.Body)
	}
	if c := reproof(accountPasskeysPath+"/proof/options", shared); c != http.StatusOK {
		t.Fatalf("the signed-in owner's enrolment proof prompt from that address: %d, want 200", c)
	}
	// Bounded per user: three used, 27 more from rotating addresses, then 429.
	for i := 0; i < 27; i++ {
		if c := reproof(pkConfirmOptions, "203.0.113."+strconv.Itoa(i+1)); c != http.StatusOK {
			t.Fatalf("re-proof prompt %d: %d, want 200", i+4, c)
		}
	}
	if c := reproof(pkConfirmOptions, "203.0.113.200"); c != http.StatusTooManyRequests {
		t.Fatalf("the 31st re-proof prompt for one user, from a fresh address: %d, want 429 (one bucket per user)", c)
	}
}

// TestEveryPasskeyOptionsCallIsKeyedOnPurpose is the ledger of every call muster
// makes to GoTrue's one rate-limited passkey route, by file and the key it
// sends: the anonymous sign-in on the client address, the server's own RP-id
// read on its own key, and every signed-in re-proof on the user. It fails when
// a call appears, disappears or changes its key — a new re-proof keyed on the
// address would be refusable by anonymous traffic again. (The card decision's
// re-proof is covered by this ledger only: its behaviour needs a database.)
func TestEveryPasskeyOptionsCallIsKeyedOnPurpose(t *testing.T) {
	want := map[string][]string{
		"passkeys.go":           {"clientIP(r)"},
		"passkey_signal.go":     {`"muster-server"`},
		"stepup.go":             {"reproofRateKey(authz.MustFrom(r.Context()).UserID)"},
		"stepup_web_confirm.go": {"reproofRateKey(authz.MustFrom(r.Context()).UserID)"},
		"passkey_enrol.go":      {"reproofRateKey(authz.MustFrom(r.Context()).UserID)"},
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) < 50 {
		t.Fatalf("instrument: %d Go files found here (%v)", len(files), err)
	}
	call := regexp.MustCompile(`\.PasskeySignInOptions\([^,]+,\s*(.+)\)\s*$`)
	got := map[string][]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if m := call.FindStringSubmatch(line); m != nil {
				got[f] = append(got[f], strings.TrimSpace(m[1]))
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GoTrue passkey options calls by file and key:\n got %v\nwant %v", got, want)
	}
}

// cookieNamed is the response cookie named name (its __Host- form), or nil.
func cookieNamed(cs []*http.Cookie, name string) *http.Cookie {
	for _, c := range cs {
		if c.Name == "__Host-"+name {
			return c
		}
	}
	return nil
}

// tripCeiling fails at email from n fresh addresses (50 from none: the
// account's ceiling).
func (f *gtFixture) tripCeiling(t *testing.T, email string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if c := f.login(email, "wrong password!!", "198.51."+strconv.Itoa(100+i/250)+"."+strconv.Itoa(i%250+1)).code; c != http.StatusUnauthorized {
			t.Fatalf("distributed failure %d at %s: %d", i+1, email, c)
		}
	}
}

// TestAnAccountAndANonAccountAnswerAlike: the same probe — four failures
// from one address, one from another, the first address again, then a
// distributed attack past the ceiling — gets the same answers for a muster
// account and for an email that is none, so the answers do not say which
// emails are accounts.
func TestAnAccountAndANonAccountAnswerAlike(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	probe := func(email string) []int {
		var got []int
		for i := 0; i < 4; i++ {
			got = append(got, f.login(email, "wrong password!!", "203.0.113.10").code)
		}
		got = append(got, f.login(email, "wrong password!!", "203.0.113.11").code)
		got = append(got, f.login(email, "wrong password!!", "203.0.113.10").code)
		for i := 0; i < 45; i++ { // the five counted above make 50: the ceiling
			got = append(got, f.login(email, "wrong password!!", "198.51."+strconv.Itoa(100+i/250)+"."+strconv.Itoa(i%250+1)).code)
		}
		got = append(got, f.login(email, "wrong password!!", "203.0.113.12").code)
		return got
	}
	account, none := probe(ownerEmail), probe("nobody-here@example.com")
	want := []int{401, 401, 401, 401, 401, 429}
	for i := 0; i < 45; i++ {
		want = append(want, 401)
	}
	want = append(want, 429)
	if !reflect.DeepEqual(account, want) || !reflect.DeepEqual(none, want) {
		t.Fatalf("the same probe answered %v for an account and %v for a non-account; want both %v", account, none, want)
	}
}

// TestTheOwnersBrowserPassesTheCeilingAfterSigningOut: a browser that signed
// in keeps a throttle-only device cookie through a sign-out (muster_device is
// cleared, muster_signin_device is not), and with it the owner signs in past
// a tripped ceiling from an address that never signed in. A forged cookie,
// and another account's, pass nothing.
func TestTheOwnersBrowserPassesTheCeilingAfterSigningOut(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	f.member("other@example.com", 2, authz.RoleMember)
	in := do(f.edge, http.MethodPost, "/login", url.Values{"email": {ownerEmail}, "password": {ownerPW}}, fromIP("203.0.113.10"))
	dev := cookieNamed(in.Result().Cookies(), signinDeviceCookieName)
	at, rt := cookieNamed(in.Result().Cookies(), accessCookieName), cookieNamed(in.Result().Cookies(), refreshCookieName)
	if in.Code != http.StatusSeeOther || dev == nil || at == nil || rt == nil {
		t.Fatalf("sign-in: %d, throttle cookie %v", in.Code, dev)
	}
	out := do(f.edge, http.MethodPost, "/logout", url.Values{}, withCookies(at.Value, rt.Value), withRawCookie(dev), fromIP("203.0.113.10"))
	if c := cookieNamed(out.Result().Cookies(), signinDeviceCookieName); c != nil && c.MaxAge < 0 {
		t.Fatalf("sign-out cleared the throttle cookie: %v", c)
	}
	if c := cookieNamed(out.Result().Cookies(), knownDeviceCookieName); c == nil || c.MaxAge >= 0 {
		t.Fatalf("control: sign-out did not clear muster_device: %v", c)
	}
	other := cookieNamed(do(f.edge, http.MethodPost, "/login", url.Values{"email": {"other@example.com"}, "password": {ownerPW}}, fromIP("203.0.113.20")).Result().Cookies(), signinDeviceCookieName)
	if other == nil {
		t.Fatal("control: the other account's sign-in set no throttle cookie")
	}
	f.tripCeiling(t, ownerEmail, 50)
	const fresh = "203.0.113.30" // never signed in
	if c := f.login(ownerEmail, ownerPW, fresh).code; c != http.StatusTooManyRequests {
		t.Fatalf("control: at the ceiling, no cookie, a fresh address: %d, want 429", c)
	}
	forged := &http.Cookie{Name: dev.Name, Value: dev.Value[:len(dev.Value)-2] + "xx"}
	if c := f.login(ownerEmail, ownerPW, fresh, withRawCookie(forged)).code; c != http.StatusTooManyRequests {
		t.Fatalf("at the ceiling, a forged throttle cookie: %d, want 429", c)
	}
	if c := f.login(ownerEmail, ownerPW, fresh, withRawCookie(other)).code; c != http.StatusTooManyRequests {
		t.Fatalf("at the ceiling, another account's throttle cookie: %d, want 429", c)
	}
	if c := f.login(ownerEmail, ownerPW, fresh, withRawCookie(dev)).code; c != http.StatusSeeOther {
		t.Fatalf("at the ceiling, the owner's signed-out browser with its throttle cookie: %d, want 303", c)
	}
}

// TestAnAddressThatSignedInPassesTheCeiling: an address the owner signed in
// from with a password in the last 30 days passes the ceiling with no cookie
// at all; any other address does not, and after 30 days neither does that one.
func TestAnAddressThatSignedInPassesTheCeiling(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	const home = "2001:db8:5:5::10"
	if c := f.login(ownerEmail, ownerPW, home).code; c != http.StatusSeeOther {
		t.Fatalf("first sign-in: %d", c)
	}
	f.tripCeiling(t, ownerEmail, 50)
	if c := f.login(ownerEmail, ownerPW, "203.0.113.30").code; c != http.StatusTooManyRequests {
		t.Fatalf("control: at the ceiling, an address that never signed in: %d, want 429", c)
	}
	if c := f.login(ownerEmail, ownerPW, "2001:db8:5:5::77").code; c != http.StatusSeeOther {
		t.Fatalf("at the ceiling, another address in the /64 the owner signed in from: %d, want 303", c)
	}
	f.fake.Advance(31 * 24 * time.Hour)
	f.tripCeiling(t, ownerEmail, 50)
	if c := f.login(ownerEmail, ownerPW, "2001:db8:5:5::78").code; c != http.StatusTooManyRequests {
		t.Fatalf("31 days on, at the ceiling, that /64 again: %d, want 429", c)
	}
}

// TestADeviceCookieIsItsOwnPairWhateverItsAddress: failures from a browser
// with a device cookie put THAT browser in backoff wherever it connects from,
// and do not touch the pair of its address.
func TestADeviceCookieIsItsOwnPairWhateverItsAddress(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	dev := cookieNamed(do(f.edge, http.MethodPost, "/login", url.Values{"email": {ownerEmail}, "password": {ownerPW}}, fromIP("203.0.113.40")).Result().Cookies(), signinDeviceCookieName)
	if dev == nil {
		t.Fatal("sign-in set no throttle cookie")
	}
	for i := 0; i < 4; i++ {
		if c := f.login(ownerEmail, "wrong password!!", "203.0.113.41", withRawCookie(dev)).code; c != http.StatusUnauthorized {
			t.Fatalf("device failure %d: %d", i+1, c)
		}
	}
	if c := f.login(ownerEmail, ownerPW, "203.0.113.42", withRawCookie(dev)).code; c != http.StatusTooManyRequests {
		t.Fatalf("the device's backoff, from another address: %d, want 429 (the pair is the device)", c)
	}
	if c := f.login(ownerEmail, ownerPW, "203.0.113.41").code; c != http.StatusSeeOther {
		t.Fatalf("the address the device failed from, without the cookie: %d, want 303 (its pair is untouched)", c)
	}
}

// TestARefundLandsInThePreviousWindow: an attempt reserved in one hour and
// refunded (it succeeded) after the count rolled into the next leaves the
// previous hour's count, not the new one's.
func TestARefundLandsInThePreviousWindow(t *testing.T) {
	var l signinLimiter
	t0 := time.Unix(946684800, 0)
	acct := signinAccount{known: true, uid: 1}
	ip := 0
	fail := func(at time.Time) bool {
		ip++
		tk, ok := l.reserve(acct, "198.51."+strconv.Itoa(100+ip/250)+"."+strconv.Itoa(ip%250+1), at)
		if ok {
			l.settle(tk, outcomeFailed)
		}
		return ok
	}
	for i := 0; i < 48; i++ {
		if !fail(t0) {
			t.Fatalf("failure %d refused", i+1)
		}
	}
	pending, ok := l.reserve(acct, "203.0.113.1", t0.Add(59*time.Minute))
	if !ok {
		t.Fatal("the pending attempt was refused")
	}
	// Past the hour: the count rolls (prev 49 at ~0.98, n 0), one failure fits.
	at := t0.Add(time.Hour + time.Minute)
	if !fail(at) {
		t.Fatal("the failure after the roll was refused")
	}
	l.settle(pending, outcomeSucceeded) // refunded into the previous hour: prev 48
	// 48*(59/60) + 1 = 48.2 < 50, so two more fit; without the refund
	// 49*(59/60) + 1 = 49.18, and the second is refused.
	if !fail(at) || !fail(at) {
		t.Fatal("after a refund into the previous hour, two more failures did not fit under the ceiling")
	}
}

// TestGoTrueLimitsCountAnIPv6ClientAsItsPrefix: the rate-limit key muster
// sends GoTrue for an IPv6 client is its /64, for a password sign-in and a
// passkey prompt alike, so GoTrue's per-address limits cannot be walked by
// rotating addresses inside one /64; an IPv4 client's is its address.
func TestGoTrueLimitsCountAnIPv6ClientAsItsPrefix(t *testing.T) {
	f := newGoTrueFixture(t)
	f.member(ownerEmail, 1, authz.RoleAdmin)
	f.fake.EnablePasskeys()
	f.fake.LimitPasskeyOptions(30)
	f.login(ownerEmail, "wrong password!!", "2001:db8:7:7::1")
	f.login(ownerEmail, "wrong password!!", "198.51.100.9")
	for i := 1; i <= 30; i++ {
		if c := postJSON(f.edge, passkeySignInOptionsPath, map[string]any{}, fromIP("2001:db8:7:7::"+strconv.FormatInt(int64(i), 16))).Code; c != http.StatusOK {
			t.Fatalf("prompt %d inside one /64: %d", i, c)
		}
	}
	if c := postJSON(f.edge, passkeySignInOptionsPath, map[string]any{}, fromIP("2001:db8:7:7::ff")).Code; c != http.StatusTooManyRequests {
		t.Fatalf("the 31st prompt from a 31st address inside one /64: %d, want 429 (GoTrue counts the /64)", c)
	}
	keys := map[string]bool{}
	for _, c := range f.fake.Calls() {
		if c.Path == "/token" || c.Path == "/passkeys/authentication/options" {
			keys[c.ClientIP] = true
		}
	}
	if want := map[string]bool{"2001:db8:7:7::/64": true, "198.51.100.9": true}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("rate-limit keys GoTrue saw: %v, want %v", keys, want)
	}
}
