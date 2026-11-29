package api

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/clientaddr"
)

// signinLimiter is gotrue mode's sign-in throttle. Its keys, from the narrowest:
//
//   - (ACCOUNT, ADDRESS) — the backoff. An account's failures from one
//     client address (an IPv6 address counts as its /64, signinAddrKey) make
//     THAT pair wait: accountFreeFailures free, then a wait doubling to
//     accountBackoffMax. The owner at another address has a pair of their own,
//     so one attacker address cannot lock the owner out
//     (TestAnAttackerAddressCannotLockTheOwnerOutOfPasswordSignIn). A browser
//     carrying a device cookie for that account (signinAccount.device;
//     withSigninDevice) is its own pair whatever its address
//     (TestADeviceCookieIsItsOwnPairWhateverItsAddress).
//   - ACCOUNT — the ceiling. Failures spread one per address escape every
//     pair's backoff, so each account also counts its failures per
//     accountCeilingWindow (a sliding count: ceilingRecord), and at
//     accountCeilingFailures refuses every attempt until the count falls back
//     under it — except from a browser with a device cookie for the account,
//     or from an address that signed in to it with a password in the last
//     signedInFor (TestAnAddressThatSignedInPassesTheCeiling)
//     (TestAPerAccountCeilingTripsUnderADistributedAttack). One address cannot
//     reach it: its own backoff holds it to 22 failures in its first
//     hour and 12 an hour after (MEASURED by a simulation of the limiter at retry-as-soon-as-allowed).
//   - ADDRESS — a failure count (loginFailureLimit per loginFailureWindow),
//     the secondary, which never refuses before the credential is judged (see
//     below).
//
// Step-up has its OWN table, keyed on the signed-in user (reserveStepUp): an
// anonymous failure at the user's email never touches it, so a stranger cannot
// stop a signed-in person re-proving themselves
// (TestStepUpIsNotThrottledByAnonymousSignInFailures).
//
// 🔴 THE ADDRESS COUNT NEVER REFUSES BEFORE THE CREDENTIAL IS JUDGED. An
// address is shared (a proxy that is not configured as trusted, a NAT, an
// office), so a count that refused there would let anyone lock every client
// at that address out of a sign-in they hold the right credential for (ten
// junk attempts, then everyone's correct password got 429). The attempt is
// judged; a FAILED attempt from an address past loginFailureLimit is answered
// 429 instead of 401 (signinTicket.addrOver), and an attempt at an email that
// is NOT a muster account is refused there unasked (it could not sign in, so
// that bounds an address spraying invented emails without refusing anyone);
// a correct one is admitted
// whatever the count (TestAShareAddressPastItsFailureLimitStillAdmitsACorrectSignIn).
//
// 🔴 RESERVE, THEN CALL GoTrue — NEVER CHECK, CALL, THEN RECORD. reserve
// counts the attempt as a FAILURE up front, against the pair, the account's
// ceiling and the address, before GoTrue is asked; settle refunds it on
// success (and on an answer that judged nothing — GoTrue down or
// rate-limiting). At most ONE attempt per pair is in flight, and every
// reservation counts toward the ceiling before the next is decided, so the
// number of GoTrue calls for one account is bounded by the ceiling however the
// requests are timed (TestParallelSignInsAtOneAccountAreBounded;
// check-then-record let 136-179 of 200 parallel attempts through).
//
// 🔴 WHICH TABLES MAY FORGET, AND WHY THAT IS SAFE.
//
//   - The ceilings (`known`) are keyed by user id: bounded by the number of
//     users, never evicted and never full, so no flood resets one
//     (TestAKnownAccountSurvivesAnyFlood).
//   - The pairs (`pairs`) are a least-recently-touched table capped at
//     signinLimiterCap. Evicting a pair only FORGETS FAILURES of that one
//     (account, address): it can make that pair more lenient, never refuse
//     anyone, and the account's ceiling — which is never evicted — still
//     bounds the guesses. A refused-for-capacity pair would have been a
//     lockout lever (measured on an earlier single-table design: 256 records
//     in backoff plus filler made the operator's CORRECT sign-in 429).
//   - An UNKNOWN email (no muster user) is keyed exactly like an account: its
//     (email, address) pairs in the pair table and its ceiling in `unknown`,
//     a least-recently-touched table capped at unknownCap that evicts freely
//     and never fails closed — guessing a password for an account that does
//     not exist gains nothing, and keying it alike keeps the answers alike.
//
// ⚠ THE TRADE-OFFS, CHOSEN AND STATED.
//   - A distributed attacker can try up to accountCeilingFailures passwords an
//     hour per account (an earlier design held every address together to the
//     3-free-then-doubling backoff); in exchange no single address can lock an
//     account out. Five /64s at full speed (12 an hour each) keep the ceiling
//     tripped for as long as they run (MEASURED by simulating the limiter:
//     the owner at fresh addresses was admitted 0/240 times in hours 2-6 at
//     five, 240/240 at four). Through that the owner still signs in from any
//     browser that signed in to the account before (its device cookie survives
//     sign-out) and from any address that signed in in the last signedInFor;
//     only a new browser at a new address waits, and it waits until the attack
//     stops.
//   - Under a flood big enough to evict unknown ceilings, an unknown email's
//     ceiling can be forgotten while a known account's never is, so a
//     patient attacker can tell which emails are muster users by which keep
//     answering 429. The answers are otherwise identical (same 401 text, same
//     429 text). Equalising it would mean keeping unbounded state for
//     invented emails, which is the lever this design removes.
//
// ⚠ ITS OWN MUTEX, not gotrueState.mu (which every authenticated request
// takes). Address records are evicted least-recently-touched at signinIPCap
// (the address is the forgeable secondary key).
type signinLimiter struct {
	mu       sync.Mutex
	known    map[int64]*ceilingRecord
	pairs    map[signinPair]*list.Element // value: *accountRecord
	pairList *list.List                   // front = most recently touched
	stepup   map[int64]*accountRecord
	unknown  map[string]*list.Element // value: *ceilingRecord, by email
	unkOrder *list.List               // front = most recently touched
	ips      map[string]*list.Element // value: *ipRecord
	ipOrder  *list.List
	gen      uint64
	// unknownCap is the unknown-email ceilings' cap and pairCap the pair
	// table's; 0
	// means signinLimiterCap. Fields so a test can fill them without 10,000
	// requests.
	unknownCap, pairCap int
}

// signinLimiterCap bounds the unknown-email, pair and address tables.
const signinLimiterCap = 10000

// signinIPCap bounds the address table.
const signinIPCap = signinLimiterCap

// signinAccount names whose attempt it is: a known user (by id), an unknown
// email, or nobody (the claim form, limited by address only). device, for a
// known user, is a key for the device cookie this browser carries for that
// user (signinDeviceKey, withSigninDevice); "" when it carries none.
type signinAccount struct {
	known  bool
	uid    int64
	email  string
	device string
}

func (a signinAccount) none() bool { return !a.known && a.email == "" }

// signinPair is a pair table key: an account — a known user by id, or an
// unknown email — and either a client address (signinAddrKey) or a device
// cookie ("device:" + its digest, a prefix no address has).
type signinPair struct {
	uid   int64
	email string
	key   string
}

type accountRecord struct {
	pair signinPair // pair table only
	// gen identifies this record. ⚠ DEFENSIVE: a ticket can only outlive its
	// record if an IN-FLIGHT evictable record is evicted, and eviction skips
	// in-flight records while any other is evictable; the check makes a stale
	// settle a no-op rather than relying on that.
	gen      uint64
	failures int
	until    time.Time
	last     time.Time
	inFlight bool
}

// ceilingRecord is one known account's failures in its current window (n,
// from start) and the window before it (prev).
//
// 🔴 A SLIDING COUNT, NOT A FIXED WINDOW. A fixed window of N admits 2N across
// its boundary (N just before, N just after). The count the ceiling compares
// is prev weighted by how much of the previous window still lies inside the
// last accountCeilingWindow, plus n (TestTheCeilingIsNotResetAtAWindowBoundary).
type ceilingRecord struct {
	email   string // unknown-email ceilings only
	start   time.Time
	n, prev int
	// signedIn is the addresses (signinAddrKey) this account signed in from
	// with a password, most recent last, at most signedInKeep, each with when:
	// known accounts only (see signinLimiter).
	signedIn []signedInAt
}

type signedInAt struct {
	addr string
	at   time.Time
}

// The recently-signed-in addresses a ceiling remembers, and for how long one
// passes it.
const (
	signedInKeep = 8
	signedInFor  = 30 * 24 * time.Hour
)

// passes reports whether addr signed in to this account within signedInFor.
func (r *ceilingRecord) passes(addr string, now time.Time) bool {
	for _, s := range r.signedIn {
		if s.addr == addr && now.Sub(s.at) < signedInFor {
			return true
		}
	}
	return false
}

// noteSignedIn records a password sign-in from addr at now.
func (r *ceilingRecord) noteSignedIn(addr string, now time.Time) {
	kept := r.signedIn[:0]
	for _, s := range r.signedIn {
		if s.addr != addr {
			kept = append(kept, s)
		}
	}
	r.signedIn = append(kept, signedInAt{addr: addr, at: now})
	if len(r.signedIn) > signedInKeep {
		r.signedIn = r.signedIn[len(r.signedIn)-signedInKeep:]
	}
}

// roll moves r's windows forward to the one holding now.
func (r *ceilingRecord) roll(now time.Time) {
	k := now.Sub(r.start) / accountCeilingWindow
	switch {
	case k <= 0:
		return
	case k == 1:
		r.prev, r.n = r.n, 0
	default:
		r.prev, r.n = 0, 0
	}
	r.start = r.start.Add(k * accountCeilingWindow)
}

// count is the failures in the accountCeilingWindow ending at now (after roll).
func (r *ceilingRecord) count(now time.Time) float64 {
	left := 1 - float64(now.Sub(r.start))/float64(accountCeilingWindow)
	return float64(r.prev)*left + float64(r.n)
}

type ipRecord struct {
	key   string
	start time.Time
	n     int
}

// ticketKind says which table a ticket's account side was reserved in.
type ticketKind int

const (
	ticketAddressOnly ticketKind = iota // the claim form, a passkey sign-in
	ticketAccount                       // a pair, and the account's ceiling
	ticketStepUp                        // a signed-in user's re-proof
)

// signinTicket is one reserved attempt; settle it exactly once.
type signinTicket struct {
	kind         ticketKind
	acct         signinAccount
	pair         signinPair
	ip           string
	gen          uint64
	prevFailures int
	prevUntil    time.Time
	// ceilingStart is the window the reservation was counted in: a refund
	// lands only in that window or, once it rolled, the previous one.
	ceilingStart time.Time
	// at is when it was reserved.
	at time.Time
	// addrOver: the address was past loginFailureLimit when this attempt
	// was reserved. It changes only how a FAILURE is answered (429, not 401);
	// it is never read before the credential is judged.
	addrOver bool
}

// signinOutcome is how an attempt ended.
type signinOutcome int

const (
	// outcomeFailed: the credential was judged wrong. The reservation stands.
	outcomeFailed signinOutcome = iota
	// outcomeSucceeded: signed in. The pair's failures are cleared, and this
	// attempt's reservation on the ceiling and the address refunded.
	outcomeSucceeded
	// outcomeUnjudged: nothing was judged (GoTrue down, rate-limited, a
	// form refused before GoTrue). Every reservation is refunded.
	outcomeUnjudged
)

// The per-account ceiling (see signinLimiter).
const (
	accountCeilingFailures = 50
	accountCeilingWindow   = time.Hour
)

// signinAddrKey is the address a pair and the address count are keyed on:
// clientaddr.RateKey (an IPv6 address as its /64,
// TestAnIPv6PrefixIsOneAddress). The same key goes to GoTrue's limits.
func signinAddrKey(ip string) string { return clientaddr.RateKey(ip) }

// signinDeviceKey is a pair key for a device cookie's value.
func signinDeviceKey(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))
	return "device:" + hex.EncodeToString(sum[:12])
}

func (l *signinLimiter) init() {
	if l.known == nil {
		l.known = map[int64]*ceilingRecord{}
		l.pairs, l.pairList = map[signinPair]*list.Element{}, list.New()
		l.stepup = map[int64]*accountRecord{}
		l.unknown, l.unkOrder = map[string]*list.Element{}, list.New()
		l.ips, l.ipOrder = map[string]*list.Element{}, list.New()
	}
}

// backoffFor is the wait after failures failures.
func backoffFor(failures int) time.Duration {
	over := failures - accountFreeFailures
	if over <= 0 {
		return 0
	}
	if over > 20 {
		return accountBackoffMax
	}
	if d := accountBackoffBase << (over - 1); d < accountBackoffMax {
		return d
	}
	return accountBackoffMax
}

// waiting reports whether r refuses an attempt at now (one in flight, or its
// backoff); it first forgets a record idle for an hour.
func (r *accountRecord) waiting(now time.Time) bool {
	if !r.inFlight && now.Sub(r.last) > time.Hour {
		r.failures, r.until = 0, time.Time{}
	}
	return r.inFlight || now.Before(r.until)
}

// begin counts an attempt on r up front (as a failure), recording what a
// refund restores on t.
func (r *accountRecord) begin(t *signinTicket, now time.Time) {
	t.gen = r.gen
	t.prevFailures, t.prevUntil = r.failures, r.until
	r.inFlight = true
	r.failures++
	r.last = now
	if d := backoffFor(r.failures); d > 0 {
		r.until = now.Add(d)
	}
}

// end settles r for t.
func (r *accountRecord) end(t signinTicket, outcome signinOutcome) {
	if r == nil || r.gen != t.gen {
		return // defensive: see accountRecord.gen
	}
	r.inFlight = false
	switch outcome {
	case outcomeSucceeded:
		r.failures, r.until = 0, time.Time{}
	case outcomeUnjudged:
		r.failures, r.until = t.prevFailures, t.prevUntil
	}
}

// reserve claims one attempt for acct from ip at now. ok is false when the
// attempt must wait: the pair's backoff or an attempt already in flight on
// it, the account's ceiling (not for a device-cookie attempt), or an unknown
// email's backoff; the address never makes it false for a muster user (see
// signinLimiter).
func (l *signinLimiter) reserve(acct signinAccount, ip string, now time.Time) (signinTicket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	addr := signinAddrKey(ip)
	ipr := l.ipRecordLocked(addr, now)
	t := signinTicket{acct: acct, ip: addr, addrOver: ipr.n >= loginFailureLimit}
	// The one refusal the address may make before GoTrue is asked, and the
	// work bound on one address spraying invented emails: an email that is not
	// a muster account cannot sign in whatever its password (admitFreshSession
	// refuses it), so refusing it unasked refuses no correct credential.
	if t.addrOver && !acct.known && !acct.none() {
		return signinTicket{}, false
	}
	if !acct.none() {
		// 🔴 A MUSTER USER AND AN UNKNOWN EMAIL ARE KEYED THE SAME WAY — a pair
		// per (account, address) and a ceiling per account — so the same
		// probe gets the same answers from both, and which emails are accounts
		// cannot be read off them (TestAnAccountAndANonAccountAnswerAlike).
		pk := signinPair{uid: acct.uid, key: addr}
		if !acct.known {
			pk = signinPair{email: acct.email, key: addr}
		}
		if acct.device != "" {
			pk.key = acct.device
		}
		pr := l.pairRecordLocked(pk, now)
		if pr.waiting(now) {
			return signinTicket{}, false
		}
		cr := l.ceilingRecordLocked(acct, now)
		if acct.device == "" && !cr.passes(addr, now) && cr.count(now) >= accountCeilingFailures {
			return signinTicket{}, false
		}
		t.kind, t.pair, t.at = ticketAccount, pk, now
		pr.begin(&t, now)
		cr.n++
		t.ceilingStart = cr.start
	}
	ipr.n++
	return t, true
}

// reserveStepUp claims one step-up attempt — a signed-in user re-proving a
// password or passkey — for user uid at now. It is keyed on the USER alone and
// touches no sign-in table, so anonymous sign-in failures at that user's email
// never refuse it, and a step-up failure never throttles a sign-in. Its own
// backoff is the sign-in one (accountFreeFailures free, then doubling), so a
// held session guesses no faster than one address at /login.
func (l *signinLimiter) reserveStepUp(uid int64, now time.Time) (signinTicket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	r := l.stepup[uid]
	if r == nil {
		l.gen++
		r = &accountRecord{last: now, gen: l.gen}
		l.stepup[uid] = r
	}
	if r.waiting(now) {
		return signinTicket{}, false
	}
	t := signinTicket{kind: ticketStepUp, acct: signinAccount{known: true, uid: uid}}
	r.begin(&t, now)
	return t, true
}

// settle ends a reserved attempt.
func (l *signinLimiter) settle(t signinTicket, outcome signinOutcome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	if t.kind == ticketStepUp {
		l.stepup[t.acct.uid].end(t, outcome)
		return
	}
	if outcome != outcomeFailed {
		if e, ok := l.ips[t.ip]; ok {
			if r := e.Value.(*ipRecord); r.n > 0 {
				r.n--
			}
		}
	}
	if t.kind != ticketAccount {
		return
	}
	if e, ok := l.pairs[t.pair]; ok {
		e.Value.(*accountRecord).end(t, outcome)
	}
	cr := l.lookupCeilingLocked(t.acct)
	if outcome == outcomeFailed || cr == nil {
		return
	}
	switch {
	case cr.start.Equal(t.ceilingStart) && cr.n > 0:
		cr.n--
	case cr.start.Equal(t.ceilingStart.Add(accountCeilingWindow)) && cr.prev > 0:
		cr.prev--
	}
	if outcome == outcomeSucceeded && t.acct.known && t.acct.device == "" {
		cr.noteSignedIn(t.ip, t.at)
	}
}

// lookupCeilingLocked is acct's ceiling, or nil.
func (l *signinLimiter) lookupCeilingLocked(acct signinAccount) *ceilingRecord {
	if acct.known {
		return l.known[acct.uid]
	}
	if e, ok := l.unknown[acct.email]; ok {
		return e.Value.(*ceilingRecord)
	}
	return nil
}

// ceilingRecordLocked returns acct's ceiling, rolled forward to now: a known
// user's, never evicted, or an unknown email's, least-recently-touched past
// unknownCap (see signinLimiter).
func (l *signinLimiter) ceilingRecordLocked(acct signinAccount, now time.Time) *ceilingRecord {
	var cr *ceilingRecord
	switch e, ok := l.unknown[acct.email]; {
	case acct.known:
		if cr = l.known[acct.uid]; cr == nil {
			cr = &ceilingRecord{start: now}
			l.known[acct.uid] = cr
		}
	case ok:
		l.unkOrder.MoveToFront(e)
		cr = e.Value.(*ceilingRecord)
	default:
		cr = &ceilingRecord{email: acct.email, start: now}
		l.unknown[acct.email] = l.unkOrder.PushFront(cr)
		for len(l.unknown) > capOr(l.unknownCap) {
			oldest := l.unkOrder.Back()
			l.unkOrder.Remove(oldest)
			delete(l.unknown, oldest.Value.(*ceilingRecord).email)
		}
	}
	cr.roll(now)
	return cr
}

// pairRecordLocked returns pk's record, creating it (and evicting past the
// cap) when absent.
func (l *signinLimiter) pairRecordLocked(pk signinPair, now time.Time) *accountRecord {
	if e, ok := l.pairs[pk]; ok {
		l.pairList.MoveToFront(e)
		return e.Value.(*accountRecord)
	}
	l.gen++
	ar := &accountRecord{pair: pk, last: now, gen: l.gen}
	l.pairs[pk] = l.pairList.PushFront(ar)
	for len(l.pairs) > capOr(l.pairCap) {
		victim := evictionVictim(l.pairList)
		l.pairList.Remove(victim)
		delete(l.pairs, victim.Value.(*accountRecord).pair)
	}
	return ar
}

func capOr(n int) int {
	if n <= 0 {
		return signinLimiterCap
	}
	return n
}

// evictionVictim is the least recently touched record not in flight; an
// in-flight one goes only when every other is in flight too (its settle is
// then a no-op).
func evictionVictim(order *list.List) *list.Element {
	victim := order.Back()
	for e := victim; e != nil; e = e.Prev() {
		if !e.Value.(*accountRecord).inFlight {
			return e
		}
	}
	return victim
}

// ipRecordLocked returns ip's window, resetting it once the window passed.
func (l *signinLimiter) ipRecordLocked(ip string, now time.Time) *ipRecord {
	if e, ok := l.ips[ip]; ok {
		l.ipOrder.MoveToFront(e)
		r := e.Value.(*ipRecord)
		if now.Sub(r.start) >= loginFailureWindow {
			r.start, r.n = now, 0
		}
		return r
	}
	r := &ipRecord{key: ip, start: now}
	l.ips[ip] = l.ipOrder.PushFront(r)
	for len(l.ips) > signinIPCap {
		oldest := l.ipOrder.Back()
		l.ipOrder.Remove(oldest)
		delete(l.ips, oldest.Value.(*ipRecord).key)
	}
	return r
}

// sizes reports the tables' sizes (tests).
func (l *signinLimiter) sizes() (known, unknown, ips int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.known), len(l.unknown), len(l.ips)
}

// pairCount reports the pair table's size (tests).
func (l *signinLimiter) pairCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.pairs)
}
