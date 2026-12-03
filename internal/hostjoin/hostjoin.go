// Package hostjoin is the hub's half of `muster host join <url>`
// (docs/design/three-components.md, PR 4): a machine that wants to join asks
// the hub for a short code, its person types the code on Account → Hosts in a
// browser signed in as an owner, and the hub hands that machine a mirror token
// over the connection it is waiting on.
//
// The shape is the one "Sign in with the muster app" built for phones
// (docs/design/qr-sign-in.md), run for a host:
//
//   - Create: the machine starts an ATTEMPT. Two secrets come back: the CODE
//     (short, typed by a person: internal/attemptcode's XXXX-XXXX-XXXX, 60
//     bits) and the BINDING (32 random bytes, kept by the waiting process and
//     never shown). Only their sha256s are kept.
//   - Lookup: the approving browser shows the attempt's details by its code.
//   - Approve / Deny: the approving browser decides it. Approve runs the mint
//     (the caller's, under the approver's own principal) and keeps the token
//     on the attempt until the machine collects it.
//   - Wait: the machine waits by its BINDING. An approved attempt hands its
//     token to a wait holding that binding: the same token to each such wait
//     until the attempt's end (TTL plus CollectGrace), when it is forgotten.
//   - Cancel: the machine gave up (Ctrl-C), so the code stops working at once.
//
// 🔴 THE CODE ALONE COLLECTS NOTHING. A code read off a screen, a log or a
// photo lets its reader ask for nothing: only the waiting process's binding
// collects the token (the QR flow's F1, an unbound session).
//
// 🔴 SINGLE USE, SHORT LIFE. An attempt is decided once (pending -> approved
// or denied, under the store's lock), an approval mints one token, and every
// step checks TTL against the store's clock: a code past it is unknown.
//
// 🔴 A HAND-OVER IS NOT A DELIVERY. The hub answers a wait and cannot know
// that the machine read the answer: the machine's -wait can run out as the
// owner approves (it closed its connection, but the server has not noticed
// yet, so the wait's context is still live), or a proxy can keep the hub's side
// of a connection open after its client left. Were the token forgotten at its
// first hand-over, the machine's next wait would read "expired", and the
// person would start again over a token minted for nobody. So the binding's
// holder collects the SAME token again until the attempt's end: no second
// mint, and nothing for anyone without the binding, the one secret that could
// collect it the first time.
//
// 🔴 COMPARED IN CONSTANT TIME. A code or binding is hashed, and the hash is
// compared with EVERY live attempt's in constant time (no early exit), so the
// time a look-up takes says nothing about which bytes matched.
//
// 🔴 IN MEMORY, ON PURPOSE. An attempt lives minutes, is useless after a
// restart (its machine waits on a connection to THIS process), and the server
// runs one replica (the chart pins it). Nothing here needs a table: what must
// outlast the process — the token itself and the audit row — is written by the
// caller, to the database, when the approval mints it.
package hostjoin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attemptcode"
)

const (
	// TTL is how long an attempt lives, from its creation: a person has this
	// long to open the hub, sign in again if asked, and approve. Longer than
	// the phone flow's two minutes because the person moves to ANOTHER
	// machine's browser, and may have to confirm a passkey there first.
	TTL = 10 * time.Minute
	// BindingPrefix starts every binding, so a log line or a support paste
	// that holds one is recognisable as one.
	BindingPrefix = "mhj_"
	// MaxLive bounds the attempts held at once (pending or approved). Past
	// it Create refuses (ErrFull): an unauthenticated route cannot grow the
	// hub's memory without bound.
	MaxLive = 100
	// MaxLivePerAddr bounds the attempts held at once for one requesting
	// address (Create refuses past it: ErrAddrFull), so one address cannot
	// hold the whole store and keep every other machine from joining.
	MaxLivePerAddr = 3
	// MaxAgentLen, MaxIPLen and MaxHostLen bound the details kept for the
	// approver's card.
	MaxAgentLen = 120
	MaxIPLen    = 64
	MaxHostLen  = 64
	// encodedLen is the base64url (no padding) length of 32 bytes.
	encodedLen = 43
)

// State is an attempt's state as Wait reports it.
type State string

const (
	StatePending  State = "pending"
	StateApproved State = "approved"
	StateDenied   State = "denied"
	// StateExpired is what Wait reports for a binding that names no live
	// attempt: expired, already collected, cancelled, or never minted.
	StateExpired State = "expired"
	// stateApproving is held while an approval's mint runs outside the lock:
	// a second approval, a denial or a cancel meets ErrNotFound, and the
	// machine still reads pending.
	stateApproving State = "approving"
)

var (
	// ErrNotFound: no live, undecided attempt for that code (unknown,
	// expired, decided, cancelled, collected) or no live attempt for that
	// binding. One error for all of them.
	ErrNotFound = errors.New("hostjoin: no such live join attempt")
	// ErrFull: MaxLive attempts are live; try again when some expire.
	ErrFull = errors.New("hostjoin: too many join attempts are waiting")
	// ErrAddrFull: MaxLivePerAddr attempts from this address are live.
	ErrAddrFull = errors.New("hostjoin: too many join attempts are waiting from this address")
	// ErrNoApprover: Approve with no approver.
	ErrNoApprover = errors.New("hostjoin: an approval needs the approver")
)

// Attempt is one attempt's details: what the approver's card shows and the
// audit row records. It never carries the code, the binding or the token.
type Attempt struct {
	ID int64
	// Host is the name the machine proposed (its hostname, or -host): the
	// approver confirms or changes it.
	Host string
	// IP and Agent are the requesting connection's address and User-Agent:
	// the machine's own claims about itself, shown so the approver can tell
	// their own machine from a stranger's.
	IP, Agent string
	Created   time.Time
	Expires   time.Time
	State     State
	// Fingerprint is attemptcode.Fingerprint of the code's hash: what a log
	// line or an audit row names the attempt by, never the code.
	Fingerprint string
	// ApprovedHost, ApprovedBy and TokenID are set by an approval.
	ApprovedHost string
	ApprovedBy   int64
	TokenID      int64
}

// Result is what Wait hands the waiting machine.
type Result struct {
	State State
	// Host and Token: only with StateApproved. Undelivered is run by the
	// caller when it could not hand the token on: the token stays for the
	// machine's next wait, and is revoked at the attempt's end unless a wait
	// was handed it meanwhile.
	Host        string
	Token       string
	Undelivered func()
}

// CollectGrace is how long past TTL an APPROVED attempt's token may still be
// collected by its waiting machine: an approval landing in the code's last
// seconds is not lost to a wait already on its way. Past it the token is
// revoked (Minted.Revoke), never left live and unused.
const CollectGrace = 2 * time.Minute

// Minted is what an approval's mint produced: the token, its id, and how to
// revoke it should the machine never collect it.
type Minted struct {
	Token  string
	ID     int64
	Revoke func()
}

// Mint mints the token an approval hands over, for host: the caller's, run
// under the approver's own principal so the token is the approver's.
type Mint func(host string) (Minted, error)

// Store holds the live attempts. The zero value is not ready: use New.
type Store struct {
	now func() time.Time

	mu   sync.Mutex
	next int64
	live map[int64]*entry
	// onAbandon, when set, is told of each approved token revoked
	// uncollected (SetOnAbandon).
	onAbandon func(Attempt)
	// afterFunc schedules the post-grace sweep (time.AfterFunc; a test
	// replaces it).
	afterFunc func(time.Duration, func())
}

// SetOnAbandon sets what is told of an approved attempt whose token was
// revoked because its machine never collected it (past CollectGrace, or
// cancelled). Call it before the store is used.
func (s *Store) SetOnAbandon(f func(Attempt)) { s.onAbandon = f }

type entry struct {
	a       Attempt
	code    [32]byte
	binding [32]byte
	// token is the minted token from an approval to the attempt's end, and
	// revoke revokes it. handed counts the waits it was handed to and not
	// reported undelivered: while it is above zero the machine may hold the
	// token, so the store never revokes it.
	token  string
	revoke func()
	handed int
	// changed is closed (and replaced) whenever the attempt changes state,
	// waking its waiters.
	changed chan struct{}
}

// New returns an empty store on clock now (time.Now when nil).
func New(now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{now: now, live: map[int64]*entry{}, afterFunc: func(d time.Duration, f func()) { time.AfterFunc(d, f) }}
}

// Create starts an attempt from a machine at ip whose User-Agent is agent and
// which proposes the name host. It returns the code (for the person), the
// binding (for the waiting process) and the attempt.
func (s *Store) Create(ip, agent, host string) (code, binding string, a Attempt, err error) {
	binding, err = newBinding()
	if err != nil {
		return "", "", Attempt{}, err
	}
	bh := sha256.Sum256([]byte(binding))
	s.mu.Lock()
	now := s.now()
	_, revokes := s.sweepLocked(now)
	defer func() { s.mu.Unlock(); s.abandon(revokes) }()
	// An attempt whose token was handed over is kept only to hand it over
	// again: it holds no place, so a machine that joined is no reason to
	// refuse the next one.
	held, fromHere := 0, 0
	ipc := Clip(ip, MaxIPLen)
	for _, e := range s.live {
		if e.handed > 0 {
			continue
		}
		held++
		if e.a.IP == ipc {
			fromHere++
		}
	}
	if held >= MaxLive {
		return "", "", Attempt{}, ErrFull
	}
	if fromHere >= MaxLivePerAddr {
		return "", "", Attempt{}, ErrAddrFull
	}
	var ch [32]byte
	for {
		code = attemptcode.New()
		h, ok := attemptcode.Hash(code)
		if !ok {
			return "", "", Attempt{}, fmt.Errorf("hostjoin: a minted code does not parse: %q", code)
		}
		// 60 random bits against at most MaxLive live codes: a collision
		// is astronomically unlikely, and refused anyway, so a typed code
		// always names exactly one attempt.
		if s.byCodeLocked(h) == nil {
			ch = h
			break
		}
	}
	s.next++
	e := &entry{
		a: Attempt{
			ID: s.next, Host: Clip(host, MaxHostLen), IP: ipc, Agent: Clip(agent, MaxAgentLen),
			Created: now, Expires: now.Add(TTL), State: StatePending, Fingerprint: attemptcode.Fingerprint(ch),
		},
		code: ch, binding: bh, changed: make(chan struct{}),
	}
	s.live[e.a.ID] = e
	return code, binding, e.a, nil
}

// Lookup is the live, undecided attempt a typed code names.
func (s *Store) Lookup(code string) (Attempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.pendingLocked(code)
	if e == nil {
		return Attempt{}, ErrNotFound
	}
	return e.a, nil
}

// Fingerprint is the fingerprint a typed code would carry ("" for a
// malformed one): what a refused look-up is logged and audited by.
func Fingerprint(code string) string {
	h, ok := attemptcode.Hash(code)
	if !ok {
		return ""
	}
	return attemptcode.Fingerprint(h)
}

// Approve decides the attempt code names: by approves it, under the name
// host, and mint mints the token the machine will collect. The mint runs
// OUTSIDE the store's lock (it is a database write); meanwhile the attempt is
// claimed, so a second approval, a denial or a cancel meets ErrNotFound. A
// failed mint puts the attempt back to pending.
func (s *Store) Approve(code string, by int64, host string, mint Mint) (Attempt, error) {
	if by <= 0 {
		return Attempt{}, ErrNoApprover
	}
	s.mu.Lock()
	e := s.pendingLocked(code)
	if e == nil {
		s.mu.Unlock()
		return Attempt{}, ErrNotFound
	}
	e.a.State = stateApproving
	s.mu.Unlock()

	m, err := mint(host)

	s.mu.Lock()
	if err != nil {
		if s.live[e.a.ID] == e {
			e.a.State = StatePending
		}
		s.mu.Unlock()
		return Attempt{}, err
	}
	e.a.State, e.a.ApprovedHost, e.a.ApprovedBy, e.a.TokenID = StateApproved, host, by, m.ID
	e.token, e.revoke = m.Token, m.Revoke
	if s.live[e.a.ID] != e {
		// Cancelled or swept while the mint ran: nobody can collect the
		// token, so it is revoked at once. The caller reports it.
		a := e.a
		e.token, e.revoke = "", nil
		s.mu.Unlock()
		s.abandon([]abandoned{{a, m.Revoke}})
		return a, ErrNotFound
	}
	s.signalLocked(e)
	a := e.a
	s.mu.Unlock()
	// Past the code's life and the grace an uncollected token is revoked, even
	// if nothing else touches the store meanwhile.
	s.afterFunc(a.Expires.Add(CollectGrace).Sub(s.now())+time.Second, func() { s.Sweep() })
	return a, nil
}

// Deny decides the attempt code names as denied: its machine is told, and the
// attempt is forgotten once told (or when it expires).
func (s *Store) Deny(code string) (Attempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.pendingLocked(code)
	if e == nil {
		return Attempt{}, ErrNotFound
	}
	e.a.State = StateDenied
	s.signalLocked(e)
	return e.a, nil
}

// Cancel forgets the attempt binding names, whatever its state: its machine
// gave up. A token an approval minted is revoked with it (the returned
// attempt's TokenID names it), whether or not a wait was handed it.
func (s *Store) Cancel(binding string) (Attempt, error) {
	s.mu.Lock()
	e := s.byBindingLocked(binding)
	if e == nil {
		s.mu.Unlock()
		return Attempt{}, ErrNotFound
	}
	a := e.a
	// Even after a hand-over: only the binding's holder cancels, and it
	// cancels only while it has no token, so none of the hand-overs reached it.
	e.handed = 0
	r := s.dropLocked(e)
	s.mu.Unlock()
	s.abandon(r)
	return a, nil
}

// Wait is the waiting machine's read, by its binding: an approved attempt
// hands its token over (the same token to every wait on that binding until
// the attempt's end: a hand-over is not a delivery), a denied one
// says so (and is forgotten), and an undecided one is held until it changes,
// ctx ends, hold passes or the attempt expires, and then reads pending. A
// binding naming no live attempt is ErrNotFound (the caller answers
// StateExpired).
func (s *Store) Wait(ctx context.Context, binding string, hold time.Duration) (Result, Attempt, error) {
	s.mu.Lock()
	e := s.byBindingLocked(binding)
	if e == nil {
		s.mu.Unlock()
		return Result{}, Attempt{}, ErrNotFound
	}
	deadline := s.now().Add(hold)
	for {
		if s.live[e.a.ID] != e {
			// Denied and told to another wait on the same binding,
			// cancelled, or swept, while this one slept.
			s.mu.Unlock()
			return Result{State: StateExpired}, Attempt{}, nil
		}
		now := s.now()
		if !now.Before(endOf(e)) {
			a := e.a
			r := s.dropLocked(e)
			s.mu.Unlock()
			s.abandon(r)
			return Result{State: StateExpired}, a, nil
		}
		switch e.a.State {
		case StateApproved:
			if ctx.Err() != nil {
				// The waiting request already ended: the token stays for the
				// machine's next wait, not lost to a closed connection.
				a := e.a
				s.mu.Unlock()
				return Result{State: StatePending}, a, ctx.Err()
			}
			// Kept, not forgotten: this answer may never reach the machine,
			// whose next wait then collects the same token.
			e.handed++
			r := Result{State: StateApproved, Host: e.a.ApprovedHost, Token: e.token, Undelivered: func() { s.undelivered(e) }}
			a := e.a
			s.mu.Unlock()
			return r, a, nil
		case StateDenied:
			a := e.a
			s.dropLocked(e)
			s.mu.Unlock()
			return Result{State: StateDenied}, a, nil
		}
		if !now.Before(deadline) {
			a := e.a
			s.mu.Unlock()
			return Result{State: StatePending}, a, nil
		}
		wait := deadline.Sub(now)
		if left := e.a.Expires.Sub(now); left < wait {
			wait = left
		}
		ch := e.changed
		s.mu.Unlock()
		t := time.NewTimer(wait)
		select {
		case <-ch:
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			s.mu.Lock()
			a := e.a
			s.mu.Unlock()
			return Result{State: StatePending}, a, ctx.Err()
		}
		t.Stop()
		s.mu.Lock()
	}
}

// undelivered takes back one hand-over of e's token that never reached its
// machine. Still live, the token waits for the machine's next wait (and the
// sweep revokes it if none comes); already forgotten with no hand-over left,
// it is revoked now.
func (s *Store) undelivered(e *entry) {
	s.mu.Lock()
	if e.handed > 0 {
		e.handed--
	}
	var r []abandoned
	if s.live[e.a.ID] != e && e.handed == 0 && e.revoke != nil {
		r = []abandoned{{e.a, e.revoke}}
		e.revoke = nil
	}
	s.mu.Unlock()
	s.abandon(r)
}

// Sweep forgets every attempt past its end (TTL; for an approved one, TTL plus
// CollectGrace), revokes each approved token nobody collected, and returns
// those attempts.
func (s *Store) Sweep() []Attempt {
	s.mu.Lock()
	out, revokes := s.sweepLocked(s.now())
	s.mu.Unlock()
	s.abandon(revokes)
	return out
}

// Known reports whether binding names a live attempt, changing nothing: what a
// throttle keys a wait by.
func (s *Store) Known(binding string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byBindingLocked(binding) != nil
}

// Live reports how many attempts are held.
func (s *Store) Live() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.live)
}

// endOf is when an attempt stops being collectable: its expiry, or for an
// approved one its expiry plus CollectGrace.
func endOf(e *entry) time.Time {
	if e.a.State == StateApproved {
		return e.a.Expires.Add(CollectGrace)
	}
	return e.a.Expires
}

func (s *Store) sweepLocked(now time.Time) ([]Attempt, []abandoned) {
	var out []Attempt
	var revokes []abandoned
	for _, e := range s.live {
		if now.Before(endOf(e)) {
			continue
		}
		if e.a.State == StateApproved && e.handed == 0 {
			out = append(out, e.a)
		}
		revokes = append(revokes, s.dropLocked(e)...)
	}
	return out, revokes
}

// abandoned is an approved, uncollected token to revoke.
type abandoned struct {
	a      Attempt
	revoke func()
}

// dropLocked forgets e and returns its token's revocation when an approval
// minted one no wait holds: the caller runs it (abandon) after unlocking. A
// token handed over is not revoked; its revocation is kept for undelivered.
func (s *Store) dropLocked(e *entry) []abandoned {
	var out []abandoned
	if e.token != "" && e.revoke != nil && e.handed == 0 {
		out = append(out, abandoned{e.a, e.revoke})
		e.revoke = nil
	}
	e.token = ""
	delete(s.live, e.a.ID)
	s.signalLocked(e)
	return out
}

// abandon revokes each uncollected token and tells onAbandon. Outside the
// lock: a revocation is a database write.
func (s *Store) abandon(list []abandoned) {
	for _, x := range list {
		if x.revoke != nil {
			x.revoke()
		}
		if s.onAbandon != nil {
			s.onAbandon(x.a)
		}
	}
}

func (s *Store) signalLocked(e *entry) {
	close(e.changed)
	e.changed = make(chan struct{})
}

// pendingLocked is the live, undecided, unexpired attempt code names, or nil.
func (s *Store) pendingLocked(code string) *entry {
	h, ok := attemptcode.Hash(code)
	if !ok {
		return nil
	}
	e := s.byCodeLocked(h)
	if e == nil || e.a.State != StatePending || !s.now().Before(e.a.Expires) {
		return nil
	}
	return e
}

// byCodeLocked compares h with EVERY live attempt's code hash in constant
// time, with no early exit.
func (s *Store) byCodeLocked(h [32]byte) *entry {
	var found *entry
	for _, e := range s.live {
		if subtle.ConstantTimeCompare(h[:], e.code[:]) == 1 {
			found = e
		}
	}
	return found
}

// byBindingLocked is the live attempt binding names, or nil, compared with
// every live attempt's binding hash in constant time.
func (s *Store) byBindingLocked(binding string) *entry {
	if !BindingShapeOK(binding) {
		return nil
	}
	h := sha256.Sum256([]byte(binding))
	var found *entry
	for _, e := range s.live {
		if subtle.ConstantTimeCompare(h[:], e.binding[:]) == 1 {
			found = e
		}
	}
	return found
}

func newBinding() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("hostjoin: mint a binding: %w", err)
	}
	return BindingPrefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// BindingShapeOK reports whether s is shaped like a minted binding.
func BindingShapeOK(s string) bool {
	rest, ok := strings.CutPrefix(s, BindingPrefix)
	if !ok || len(rest) != encodedLen {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	return err == nil && len(b) == 32
}

// Clip bounds a detail to max runes, dropping invalid UTF-8 and control
// characters: every detail is the machine's own claim, shown on a page.
func Clip(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if n >= max {
			break
		}
		if r == utf8.RuneError || r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
