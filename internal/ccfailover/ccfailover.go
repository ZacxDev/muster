// Package ccfailover is per-agent Claude ACCOUNT FAILOVER: when a turn on a
// claude-code agent fails on its account's usage limit or `auth_failed`, the
// agent is REBOUND to another of its owner's Claude accounts that is usable,
// instead of staying on the exhausted one until its limit resets.
//
// 🔴 A TRANSIENT 429 IS NOT A USAGE LIMIT AND MOVES NOTHING. ccd types both
// `rate_limited`; which one a failure is, is decided once, by
// ccpool.AccountFailure, and every caller passes ITS answer as `failure` (the
// gateway, the job runner). A caller that passed the runtime's raw type would
// fail agents over on a passing throttle.
//
// # Why
//
// A claude-code agent runs on one account: its pod's CLAUDE_CODE_OAUTH_TOKEN.
// The account cooldown (internal/ccpool) only steers which worker a NEW pool
// job goes to, so a deployment with ONE worker (or one officer instance) on an
// exhausted account stalled even with a second account free.
//
// # What happens
//
// internal/agentgateway calls [Service.AccountFailed] after it marks the
// account (ccpool.Pool.MarkFailure), for every turn shape — a chat, a kickoff,
// an officer re-prompt, a job. AccountFailed:
//
//  1. ignores every failure but rate_limited (the usage limit, as
//     ccpool.AccountFailure reads it) and auth_failed;
//  2. does nothing when failover is off (MUSTER_AGENT_CC_FAILOVER=off), or the
//     agent is PINNED (its account was named at creation — a dispatch pin, the
//     chief's, an officer's `cc_account`) and has not opted in (cc_failover);
//  3. picks the target with ccpool.ChooseFailover — another account of the
//     owner's that is neither auth_failed for its current token nor cooling
//     down; never rate-limited first, then rate-limited longest ago, then the
//     name. None usable (every account cooling): nothing happens, as before;
//  4. moves the agent (agentprovision.Adapter.Rebind): the row's cc_account
//     changes (conditionally on the old one) and its spec is re-applied, so its
//     pod restarts on the new token, keeping its volume, namespace and identity;
//  5. records an event (cc_account_failovers) and logs one line — account
//     NAMES, the reason and the reset time, never a token.
//
// The "stays on account" line of step 3 is logged once per (agent, account,
// failure, why), then again only when it changes, the agent is moved, or
// repeatlog.Every has passed (with the count not logged): with every account
// cooling, each turn and pool submission asks again, and it flooded the log
// for days (2026-12-03).
//
// # A pool submission overrides a pin (AccountFailedForPool)
//
// A worker pool refuses a job upfront when every worker's account is cooling
// down or failed authentication; a refused submission runs no turn, so no
// failover fires and the pool stays refused until the account resets
// (2026-11-07: ~2.5 days, with a second account usable the whole time). So the
// job API fails one such worker over itself (internal/api createPoolJob)
// through [Service.AccountFailedForPool], which is AccountFailed except that a
// pool worker's PIN does not stop the move: for a pool, nothing being stuck
// wins over the account it was created on (operator, 2026-11-07). It applies
// to agents in a worker pool only; a named agent, an officer instance and the
// chief keep their pin as before, and failover off
// (MUSTER_AGENT_CC_FAILOVER=off) still moves nothing.
//
// # Idempotent on (agent, from account)
//
// Two turns on one agent failing at once produce ONE rebind: in this process a
// per-agent lock and a re-read of the row under it (an agent no longer on the
// failed account was already moved); across processes the row's conditional
// move (WHERE cc_account = from). A later caller for the same (agent, from)
// gets Rebound false and Moved true, with the move's details from a short memo
// — which is how the job runner, which also asks after the gateway already
// did, learns where its agent went and which pod it replaced.
//
// # No fail-back
//
// Once moved, an agent stays on its new account when the old one resets: a
// move back would restart its pod again for nothing. It moves again only when
// the new account in turn fails.
//
// # Why a pod restart, not a token re-read
//
// The token is an environment variable the CLI (and each job lane's CLI) is
// started with. A cheaper path — ccd re-reading a mounted Secret file and
// restarting its CLIs — would need new ccd code, a Secret volume the kubelet
// refreshes on its own schedule (up to a minute late, and never for a subPath
// mount), and would still restart every CLI the pod runs. The pod restart is
// the path muster already uses for a rotated token (Stop → Start), costs a
// cold start (the running CLI session restarts; the volume, transcripts and
// checkout are kept), and leaves exactly one place the token is written
// (agentspec, the per-agent Secret).
package ccfailover

import (
	"context"
	"fmt"
	"io"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agentprovision"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/repeatlog"
)

// Event is one recorded rebind.
type Event struct {
	ID        int64     `json:"id"`
	OwnerID   int64     `json:"-"`
	AgentID   int64     `json:"agent_id"`
	AgentName string    `json:"agent"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Reason    string    `json:"reason"`
	ResetsAt  time.Time `json:"resets_at,omitzero"`
	At        time.Time `json:"at"`
}

// String is the event's one log line: names, reason and reset — never a token
// (an Event holds none).
func (e Event) String() string {
	resets := "unknown"
	if !e.ResetsAt.IsZero() {
		resets = e.ResetsAt.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("account_failover from %s to %s, reason %s, resets %s", e.From, e.To, e.Reason, resets)
}

// Result is what [Service.AccountFailed] found or did.
type Result struct {
	// AgentName is the agent's name ("" when it could not be read).
	AgentName string
	// From is the account the failure was reported for.
	From string
	// To is the account the agent is on after the call, when it is not From.
	To string
	// Moved: the agent is on To, not From — by this call or an earlier one.
	Moved bool
	// Rebound: THIS call moved it.
	Rebound bool
	// PrevInstance is the instance that ran before the move ("" unknown).
	PrevInstance string
	// Event is the recorded rebind, when Moved by a call this service made.
	Event Event
	// Why is why the agent was not moved ("" when it was).
	Why string
	// NoTarget: not moved because no other account of the owner's is usable.
	// Every agent of that owner on the same account gets the same answer, so a
	// caller trying several of them stops there (internal/api
	// failoverBlockedWorker).
	NoTarget bool
}

// Pool is the part of ccpool.Pool a failover reads.
type Pool interface {
	FailoverTarget(ctx context.Context, owner int64, from string) (string, bool, error)
	CoolingUntil(ctx context.Context, owner int64, account string) (time.Time, error)
}

// Agents reads an agent's row.
type Agents interface {
	Get(ctx context.Context, id int64) (agents.Agent, error)
}

// Rebinder is the lifecycle half (agentprovision.Adapter.Rebind).
type Rebinder interface {
	Rebind(ctx context.Context, agentID int64, from, to string, prepare func(context.Context, agents.Agent) error) (agentprovision.RebindResult, error)
}

// Store records rebinds.
type Store interface {
	Record(ctx context.Context, e Event) (Event, error)
	ForAgent(ctx context.Context, agentID int64, limit int) ([]Event, error)
}

// Config builds a [Service].
type Config struct {
	// Enabled is MUSTER_AGENT_CC_FAILOVER (default on). Off: nothing is moved.
	Enabled  bool
	Pool     Pool
	Agents   Agents
	Rebinder Rebinder
	// Store is optional: without one a rebind is logged but not recorded.
	Store Store
	// Instances lists the backend's instances, for AwaitRebound. Optional:
	// without it AwaitRebound returns at once.
	Instances func(ctx context.Context) ([]provision.Instance, error)
	Logger    *log.Logger
	// Now is a test seam (time.Now when nil).
	Now func() time.Time
	// ReadyPoll and ReadyWait bound AwaitRebound (defaults 3s and 5m).
	ReadyPoll, ReadyWait time.Duration
}

// Policy reports, for an agent, whether its account is pinned and whether
// it opted in to failover anyway, beyond what its row says (the officer
// runtime answers for an officer's configured `cc_account` / `cc_failover`).
type Policy func(agents.Agent) (pinned, optIn bool)

// Prepare runs after a move and before the re-apply (agentprovision.Adapter.Rebind).
type Prepare func(context.Context, agents.Agent) error

// Service is the failover.
type Service struct {
	cfg Config
	log *log.Logger

	hookMu  sync.RWMutex
	policy  Policy
	prepare Prepare

	mu    sync.Mutex
	lanes map[int64]*sync.Mutex
	memo  map[memoKey]memoEntry
	// recent is each agent's latest rebind made by this process (Rebinding).
	recent map[int64]memoEntry
	// stays rate-limits the "stays on account" line per agent (repeatlog).
	stays repeatlog.Limiter
}

type memoKey struct {
	agent int64
	from  string
}

type memoEntry struct {
	res Result
	at  time.Time
}

// memoTTL is how long a (agent, from) rebind's details (the replaced instance,
// the event) are kept for a later caller that finds the agent already moved.
// It only has to outlive the turns that failed together.
const memoTTL = 15 * time.Minute

// New builds a service. Pool, Agents and Rebinder are required.
func New(cfg Config) (*Service, error) {
	if cfg.Pool == nil || cfg.Agents == nil || cfg.Rebinder == nil {
		return nil, fmt.Errorf("ccfailover: a pool, an agents store and a rebinder are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ReadyPoll <= 0 {
		cfg.ReadyPoll = 3 * time.Second
	}
	if cfg.ReadyWait <= 0 {
		cfg.ReadyWait = 5 * time.Minute
	}
	lg := cfg.Logger
	if lg == nil {
		lg = log.New(io.Discard, "", 0)
	}
	return &Service{cfg: cfg, log: lg, lanes: map[int64]*sync.Mutex{}, memo: map[memoKey]memoEntry{},
		recent: map[int64]memoEntry{}}, nil
}

// Rebinding is agentID's latest move made by THIS process within the last
// memoTTL, so a job about to run on it can wait for its replacement pod
// (AwaitRebound) instead of sending a turn into a restart. ok is false when
// there is none.
func (s *Service) Rebinding(agentID int64) (Result, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.recent[agentID]
	if !ok || s.cfg.Now().Sub(e.at) >= memoTTL {
		return Result{}, false
	}
	return e.res, true
}

// Enabled reports MUSTER_AGENT_CC_FAILOVER.
func (s *Service) Enabled() bool { return s.cfg.Enabled }

// UseHooks installs the pin policy and the pre-apply hook (internal/api's
// officer runtime). Either may be nil.
func (s *Service) UseHooks(policy Policy, prepare Prepare) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.policy, s.prepare = policy, prepare
}

func (s *Service) hooks() (Policy, Prepare) {
	s.hookMu.RLock()
	defer s.hookMu.RUnlock()
	return s.policy, s.prepare
}

func (s *Service) lane(agentID int64) func() {
	s.mu.Lock()
	m, ok := s.lanes[agentID]
	if !ok {
		m = &sync.Mutex{}
		s.lanes[agentID] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// Eligible reports whether ag is an agent a failover can move at all: a
// claude-code agent running on a named account. One that is not (another
// kind, or no account — a host-run instance) is never moved, whatever
// [Service.Allowed] says.
func Eligible(ag agents.Agent) bool {
	return agents.ResolveKind(ag.Kind) == agents.KindClaudeCode && ag.CCAccount != ""
}

// Allowed reports whether ag may be failed over, and why not.
func (s *Service) Allowed(ag agents.Agent) (bool, string) {
	if !s.cfg.Enabled {
		return false, "account failover is off (MUSTER_AGENT_CC_FAILOVER=off)"
	}
	pinned, optIn := ag.CCAccountPinned, ag.CCFailover
	if policy, _ := s.hooks(); policy != nil {
		p, o := policy(ag)
		pinned, optIn = pinned || p, optIn || o
	}
	if pinned && !optIn {
		return false, fmt.Sprintf("the agent is pinned to account %q and has not opted in to failover", ag.CCAccount)
	}
	return true, ""
}

// AccountFailed is the failover's entry point: a turn on agentID, running on
// account, failed with failure (ccpool.AccountFailure of ccd's typed error, so
// rate_limited only for a usage limit) and detail (its message).
// It never returns an error: what it could not do is in Result.Why and the log.
func (s *Service) AccountFailed(ctx context.Context, agentID int64, account, failure, detail string) Result {
	return s.accountFailed(ctx, agentID, account, failure, detail, false)
}

// AccountFailedForPool is AccountFailed for a WORKER POOL's member, called by
// a pool submission that found no worker it could use: the member's pin does
// not stop the move (see the package doc). An agent in no pool is treated
// exactly as AccountFailed treats it, pin included.
func (s *Service) AccountFailedForPool(ctx context.Context, agentID int64, account, failure, detail string) Result {
	return s.accountFailed(ctx, agentID, account, failure, detail, true)
}

// accountFailed is AccountFailed; forPool lets a pool member's pin be
// overridden.
func (s *Service) accountFailed(ctx context.Context, agentID int64, account, failure, detail string, forPool bool) Result {
	res := Result{From: account}
	if failure != ccpool.FailureRateLimited && failure != ccpool.FailureAuthFailed {
		res.Why = "not an account failure"
		return res
	}
	if account == "" || agentID <= 0 {
		res.Why = "no agent or account"
		return res
	}
	defer s.lane(agentID)()
	key := memoKey{agentID, account}
	now := s.cfg.Now()

	ag, err := s.cfg.Agents.Get(ctx, agentID)
	if err != nil {
		res.Why = "the agent could not be read: " + err.Error()
		return res
	}
	res.AgentName = ag.Name
	if !Eligible(ag) {
		res.Why = "not a claude-code agent"
		return res
	}
	// 🔴 THE IDEMPOTENCY KEY IS (agent, from): an agent no longer on the account
	// that failed was already moved off it — by a concurrent turn's call that
	// held this lane first, or by another process — so this call moves nothing
	// and answers where it went (with that move's details when this process
	// made it).
	if ag.CCAccount != account {
		res.To, res.Moved = ag.CCAccount, true
		s.stays.Reset(staysScope(agentID))
		s.mu.Lock()
		m, ok := s.memo[key]
		s.mu.Unlock()
		if ok && now.Sub(m.at) < memoTTL && m.res.To == ag.CCAccount {
			res.PrevInstance, res.Event = m.res.PrevInstance, m.res.Event
		}
		return res
	}
	// 🔴 A POOL SUBMISSION OVERRIDES A POOL WORKER'S PIN, AND ONLY THAT. Off is
	// still off, and an agent in no pool keeps its pin whoever asks.
	if ok, why := s.Allowed(ag); !ok && !(forPool && s.cfg.Enabled && ag.WorkerPool != "") {
		res.Why = why
		return res
	}
	to, ok, err := s.cfg.Pool.FailoverTarget(ctx, ag.OwnerID, account)
	if err != nil {
		res.Why = "the accounts could not be read: " + err.Error()
		s.log.Printf("ccfailover: agent %s: %s", ag.Name, res.Why)
		return res
	}
	if !ok {
		res.NoTarget = true
		res.Why = "no other Claude account is usable (every other one is cooling down or failed authentication)"
		line := fmt.Sprintf("ccfailover: agent %s stays on account %s after %s: %s", ag.Name, account, failure, res.Why)
		if ok, n := s.stays.Allow(staysScope(agentID), line, now); ok {
			s.log.Print(line + repeatlog.Note(n))
		}
		return res
	}
	_, prepare := s.hooks()
	rr, err := s.cfg.Rebinder.Rebind(ctx, agentID, account, to, prepare)
	if !rr.Rebound {
		if rr.Current != "" && rr.Current != account {
			res.To, res.Moved = rr.Current, true
			s.stays.Reset(staysScope(agentID))
			return res
		}
		res.Why = rr.Skipped
		if err != nil {
			res.Why = err.Error()
			s.log.Printf("ccfailover: agent %s: rebind from %s to %s: %v", ag.Name, account, to, err)
		}
		return res
	}
	res.To, res.Moved, res.Rebound, res.PrevInstance = to, true, true, rr.PrevInstance
	s.stays.Reset(staysScope(agentID))
	ev := Event{OwnerID: ag.OwnerID, AgentID: ag.ID, AgentName: ag.Name, From: account, To: to, Reason: failure, At: now}
	if failure == ccpool.FailureRateLimited {
		if until, cerr := s.cfg.Pool.CoolingUntil(ctx, ag.OwnerID, account); cerr == nil {
			ev.ResetsAt = until
		}
	}
	if s.cfg.Store != nil {
		if rec, rerr := s.cfg.Store.Record(context.WithoutCancel(ctx), ev); rerr != nil {
			s.log.Printf("ccfailover: agent %s: record the rebind: %v", ag.Name, rerr)
		} else {
			ev = rec
		}
	}
	res.Event = ev
	s.log.Printf("ccfailover: agent %s (id %d): %s", ag.Name, ag.ID, ev)
	if err != nil {
		s.log.Printf("ccfailover: agent %s: moved to %s, but re-applying its spec failed: %v", ag.Name, to, err)
	}
	s.mu.Lock()
	s.memo[key] = memoEntry{res: res, at: now}
	s.recent[agentID] = memoEntry{res: res, at: now}
	s.mu.Unlock()
	return res
}

// staysScope is an agent's repeatlog scope.
func staysScope(agentID int64) string { return strconv.FormatInt(agentID, 10) }

// NoteAccountFailure is AccountFailed for a caller that needs no answer
// (internal/agentgateway, after it marks the account).
func (s *Service) NoteAccountFailure(ctx context.Context, agentID int64, account, failure, detail string) {
	s.AccountFailed(ctx, agentID, account, failure, detail)
}

// AwaitRebound waits until a moved agent's replacement instance is ready: an
// instance of r.AgentName that is Ready and is not r.PrevInstance. It returns
// nil at once when the service cannot list instances, and an error when ctx
// ends or ReadyWait passes first.
func (s *Service) AwaitRebound(ctx context.Context, r Result) error {
	if !r.Moved || r.AgentName == "" {
		return fmt.Errorf("ccfailover: the agent was not moved")
	}
	if s.cfg.Instances == nil {
		return nil
	}
	wctx, cancel := context.WithTimeout(ctx, s.cfg.ReadyWait)
	defer cancel()
	for {
		if list, err := s.cfg.Instances(wctx); err == nil {
			for _, in := range list {
				if in.Ref.Name == r.AgentName && in.Ready && (r.PrevInstance == "" || in.InstanceID != r.PrevInstance) {
					return nil
				}
			}
		}
		select {
		case <-wctx.Done():
			return fmt.Errorf("ccfailover: agent %s's instance on account %s was not ready in time: %w", r.AgentName, r.To, wctx.Err())
		case <-time.After(s.cfg.ReadyPoll):
		}
	}
}

// Events is agentID's recorded rebinds, newest first (none without a store).
func (s *Service) Events(ctx context.Context, agentID int64, limit int) ([]Event, error) {
	if s.cfg.Store == nil {
		return nil, nil
	}
	return s.cfg.Store.ForAgent(ctx, agentID, limit)
}
