package main

import (
	"context"
	"errors"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/fence"
)

// DefaultInterval is how often [Relay.Run] looks for memos to deliver. Each tick costs one
// listener request per distinct scope, one at a time, and one muster listing.
const DefaultInterval = time.Minute

// maxTurnBytes is muster's cap on one plugin turn's text (internal/plugins MaxTurnBytes, pinned
// equal by TestTheTurnCapIsMusters). A batch that would render past it carries fewer memos.
const maxTurnBytes = 16 << 10

// keyPrefix begins every key this relay delivers: "memo:<scope>:<id>". A memo's identity is
// (scope, id), so one memo id under two scopes is two keys.
const keyPrefix = "memo:"

// memoKey is the key memo id on scope is delivered under.
func memoKey(scope string, id int64) string {
	return keyPrefix + scope + ":" + strconv.FormatInt(id, 10)
}

// Source is where live memos come from. [Listener] is the production one.
type Source interface {
	Live(ctx context.Context, scope string) ([]Memo, error)
}

// TurnAPI is muster's plugin API as the relay uses it. [Muster] is the production one.
type TurnAPI interface {
	Agents(ctx context.Context) ([]Agent, error)
	Turn(ctx context.Context, agentID int64, text string, keys []string) (TurnResult, error)
}

// Relay delivers memos through muster. Build it with [NewRelay].
type Relay struct {
	muster TurnAPI
	src    Source
	scopes ScopeMap
	log    *log.Logger

	mu sync.Mutex
	// said is the last non-eligible result logged per agent, so a standing reason is logged once.
	said   map[int64]string
	counts map[string]int
}

// NewRelay builds the relay.
func NewRelay(muster TurnAPI, src Source, scopes ScopeMap, logger *log.Logger) *Relay {
	if logger == nil {
		logger = log.New(log.Writer(), "", 0)
	}
	return &Relay{muster: muster, src: src, scopes: scopes, log: logger, said: map[int64]string{}, counts: map[string]int{}}
}

// The closed vocabulary of what one agent's check and one delivery came to (Counts).
const (
	resultEligible = "eligible"
	resultNoScope  = "no_scope" // neither the agent nor its task names a repository
)

// Run ticks every interval until ctx is cancelled.
func (r *Relay) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			r.log.Printf("memorelay: tick: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Counts is a snapshot of everything counted so far, keyed "<family>/<result>" with the families
// `agent`, `upstream` and `delivery`.
func (r *Relay) Counts() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]int, len(r.counts))
	for k, v := range r.counts {
		out[k] = v
	}
	return out
}

func (r *Relay) count(family, result string) {
	r.mu.Lock()
	r.counts[family+"/"+result]++
	r.mu.Unlock()
}

// Tick makes one pass: list the agents muster lets this plugin reach, ask the listener once per
// distinct scope, and deliver to each agent the memos it has no key for.
//
// 🔴 A REFUSED CREDENTIAL ENDS THE TICK. The listener is asked for nothing more — not for the
// next scope, not on the next tick — until [RefusedBackoff] has passed; [Listener] holds that
// rule, and this loop simply stops asking when told. An unreachable listener ends the tick too
// (each further scope would only wait out another timeout), and so does muster refusing the
// plugin's token, its limit, or muster being unusable: the next turn would be answered the same.
func (r *Relay) Tick(ctx context.Context) error {
	agents, err := r.muster.Agents(ctx)
	if err != nil {
		return err
	}
	byScope := map[string][]Agent{}
	listed := map[int64]bool{}
	for _, a := range agents {
		listed[a.ID] = true
		scopes := r.scopesOf(a)
		result := resultEligible
		if len(scopes) == 0 {
			result = resultNoScope
		}
		r.count("agent", result)
		r.say(a, result)
		for _, s := range scopes {
			byScope[s] = append(byScope[s], a)
		}
	}
	r.forget(listed)

	scopes := make([]string, 0, len(byScope))
	for s := range byScope {
		scopes = append(scopes, s)
	}
	sort.Strings(scopes)
	for _, scope := range scopes {
		memos, err := r.src.Live(ctx, scope)
		r.count("upstream", upstreamResult(err))
		switch {
		case err == nil:
		case errors.Is(err, ErrScopeBackedOff):
			continue
		case errors.Is(err, ErrScopeUnreadable), errors.Is(err, ErrMalformed), errors.Is(err, ErrUnexpectedStatus):
			// An ANSWER about this scope says nothing about the next one's, so the tick goes on
			// — and it is logged, because each stops every delivery on the scope (a wrong
			// listener URL, a credential not narrowed to it, a clone kept under another name, a
			// wire the listener changed). The error names a status, a defect or a memo id; never
			// memo text.
			r.log.Printf("memorelay: scope %s: nothing delivered: %v", scope, err)
			continue
		default:
			if errors.Is(err, ErrRefused) {
				r.log.Printf("%s", refusedLine)
			} else if errors.Is(err, ErrUnreachable) {
				r.log.Printf("memorelay: %v", err)
			}
			return nil
		}
		for _, a := range byScope[scope] {
			if err := r.offer(ctx, a, scope, memos); err != nil {
				return err
			}
		}
	}
	return nil
}

// refusedLine is what the relay logs on the LISTENER's 401. It is the operator's whole
// instruction at that moment, so it is pinned whole (TestARefusalTellsTheOperatorToRestartOnce).
//
// 🔴 IT SAYS "RESTART ONCE" BECAUSE THE TOKEN IS READ ONCE. MEMO_TOKEN comes from the
// environment at start and nothing reloads it, so a corrected Secret is never seen by a running
// process: after the backoff it sends the OLD token again.
var refusedLine = "memorelay: the listener REFUSED the relay's credential; nothing is asked of it for " +
	RefusedBackoff.String() + ". The token is read once, at start: fix the Secret behind " +
	"MEMO_TOKEN, then restart muster-memorelay ONCE. Until then this process re-sends the same token " +
	"every " + RefusedBackoff.String() + ". Never restart in a loop: each refused request counts " +
	"toward the listener's lockout of this node."

// upstreamResult names what one listener call came to.
func upstreamResult(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrNotYet):
		return "not_yet"
	case errors.Is(err, ErrBackedOff):
		return "backed_off"
	case errors.Is(err, ErrRefused):
		return "refused"
	case errors.Is(err, ErrScopeUnreadable):
		return "scope_unreadable"
	case errors.Is(err, ErrScopeBackedOff):
		return "scope_backed_off"
	case errors.Is(err, ErrMalformed):
		return "malformed"
	case errors.Is(err, ErrUnexpectedStatus):
		return "unexpected_status"
	default:
		return "unreachable"
	}
}

// scopesOf is the set of scopes a reads (sorted, possibly empty): its own repository's, else its
// task's, each through the scope map. Derived, never guessed.
func (r *Relay) scopesOf(a Agent) []string {
	if s := r.scopes.scopesFor(a.Repo); len(s) > 0 {
		return s
	}
	return r.scopes.scopesFor(a.TaskRepo)
}

// say logs a non-eligible result once per agent, and again only when it changes.
func (r *Relay) say(a Agent, result string) {
	r.mu.Lock()
	prev := r.said[a.ID]
	r.said[a.ID] = result
	r.mu.Unlock()
	if result == prev || result == resultEligible {
		return
	}
	r.log.Printf("memorelay: agent %d (%s) is sent no memos: %s", a.ID, a.Name, result)
}

// forget drops per-agent memory of agents that are no longer listed.
func (r *Relay) forget(listed map[int64]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range r.said {
		if !listed[id] {
			delete(r.said, id)
		}
	}
}

// offer delivers to a the live memos on scope it has no key for, oldest first, as many as fit one
// turn (at most [MaxPerDelivery]). A non-nil error ends the tick.
//
// 🔴 "ALREADY DELIVERED" IS MUSTER'S RECORD, NOT THIS PROCESS'S. The listing carries the keys muster
// holds for the agent, and muster refuses a key twice; a restarted relay, or two of them, cannot
// send a memo again.
func (r *Relay) offer(ctx context.Context, a Agent, scope string, live []Memo) error {
	have := make(map[string]bool, len(a.Keys))
	for _, k := range a.Keys {
		have[k] = true
	}
	var pending []Memo
	for _, m := range live {
		if !have[memoKey(scope, m.ID)] {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	sort.SliceStable(pending, func(i, j int) bool {
		if !pending[i].created.Equal(pending[j].created) {
			return pending[i].created.Before(pending[j].created)
		}
		return pending[i].ID < pending[j].ID
	})
	text, batch := fitTurn(scope, pending)
	if len(batch) == 0 {
		r.count("delivery", "too_large")
		r.log.Printf("memorelay: agent %d (%s): memo %d on %s does not fit one turn even cut short; skipped",
			a.ID, a.Name, pending[0].ID, scope)
		return nil
	}
	keys := make([]string, len(batch))
	ids := make([]int64, len(batch))
	for i, m := range batch {
		keys[i], ids[i] = memoKey(scope, m.ID), m.ID
	}
	res, err := r.muster.Turn(ctx, a.ID, text, keys)
	if err != nil {
		r.count("delivery", "error")
		if errors.Is(err, ErrMusterRefused) || errors.Is(err, ErrMusterLimited) || errors.Is(err, ErrMusterUnavailable) {
			return err
		}
		r.log.Printf("memorelay: agent %d (%s): memos %v on %s: %v", a.ID, a.Name, ids, scope, err)
		return nil
	}
	r.count("delivery", string(res))
	if res == TurnAccepted {
		r.log.Printf("memorelay: agent %d (%s): memos %v on %s: handed to muster", a.ID, a.Name, ids, scope)
	}
	return nil
}

// fitTurn is the turn for the oldest of pending that fit muster's cap: at most [MaxPerDelivery],
// fewer while the block is too big, and a single memo's body cut shorter until it fits. It
// answers no batch only for a memo that fits in no form (its other fields alone too long).
func fitTurn(scope string, pending []Memo) (string, []Memo) {
	n := min(len(pending), MaxPerDelivery)
	for ; n > 1; n-- {
		if t := Render(scope, pending[:n]); len(t) <= maxTurnBytes {
			return t, pending[:n]
		}
	}
	m := pending[0]
	for runes := maxBodyRunes; runes >= 64; runes /= 2 {
		m.Body = fence.Cut(pending[0].Body, runes)
		if t := Render(scope, []Memo{m}); len(t) <= maxTurnBytes {
			return t, pending[:1]
		}
	}
	return "", nil
}
