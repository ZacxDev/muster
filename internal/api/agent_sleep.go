package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/provision"
)

// ---------------------------------------------------------------------------
// IDLE AGENTS GO TO SLEEP BY THEMSELVES (owner decision: "I don't want to have
// to manage these"; docs/provisioner.md, "Sleeping agents").
//
// A sleep is the agent page's own Stop (Provisioner.Stop), run by muster and
// marked as its own (agents.asleep_at). The next message starts the agent again
// (agent_wake.go). No model decides anything here:
//
//   - WHEN: MUSTER_AGENT_SLEEP_AFTER (AgentSleepAfter), counted from the last
//     sign of life — done or its task complete, failed, anything else idle —
//     or at once, longest idle first, when a start finds every slot taken
//     (makeRoom).
//   - NEVER: the chief, an officer's instance, a machine-job worker, a host
//     window's row, or an agent whose workspace does not outlive its process
//     (sleepable); nor one that is doing anything, or whose state cannot be
//     read (sleepBlocker): unknown is awake.
//
// 🔴 MARK FIRST, THEN LOOK, THEN STOP. BeginSleep marks the row, conditional on
// nothing having moved; from that write on a message waits instead of being
// sent (agents.PGStore.NoteMessage, the same row) and no delivery starts. Only
// then is the agent asked what it is doing. So whatever began before the mark
// is seen by the look, and whatever comes after it wakes the agent up: a
// message that lands in between always wins, on any replica.
//
// 🔴 A CRASH IN BETWEEN LEAVES THE MARK, AND THE NEXT PASS READS THE INSTANCE
// (finishInterruptedSleep): still up, the mark is taken back; already down, the
// stop is finished.
// ---------------------------------------------------------------------------

// AgentSleepAfter is how long an agent is idle before it sleeps, by how its
// work stands. The zero value is off: nothing sleeps, on time or for room.
type AgentSleepAfter struct {
	// Done: it said it finished, or its task is complete.
	Done time.Duration
	// Failed: its status is error, or its last turn failed.
	Failed time.Duration
	// Idle: anything else, waiting for its owner included.
	Idle time.Duration
}

// DefaultAgentSleepAfter is MUSTER_AGENT_SLEEP_AFTER unset.
var DefaultAgentSleepAfter = AgentSleepAfter{Done: 15 * time.Minute, Failed: time.Hour, Idle: 2 * time.Hour}

// On reports whether agents sleep at all.
func (a AgentSleepAfter) On() bool { return a.Done > 0 && a.Failed > 0 && a.Idle > 0 }

func (a AgentSleepAfter) String() string {
	return fmt.Sprintf("done=%s,failed=%s,idle=%s", a.Done, a.Failed, a.Idle)
}

// ParseAgentSleepAfter reads MUSTER_AGENT_SLEEP_AFTER: unset is the default,
// "0" or "off" is off, and otherwise a comma-separated list of done=, failed=
// and idle= Go durations, each at least agentSleepQuiet; one left out keeps
// its default.
func ParseAgentSleepAfter(raw string) (AgentSleepAfter, error) {
	out := DefaultAgentSleepAfter
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return out, nil
	case "0", "off":
		return AgentSleepAfter{}, nil
	}
	for _, part := range strings.Split(raw, ",") {
		name, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil || d < agentSleepQuiet {
			return AgentSleepAfter{}, fmt.Errorf("%q: want off, or a list like done=15m,failed=1h,idle=2h (each at least %s)", part, agentSleepQuiet)
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "done":
			out.Done = d
		case "failed":
			out.Failed = d
		case "idle":
			out.Idle = d
		default:
			return AgentSleepAfter{}, fmt.Errorf("%q: want done=, failed= or idle=", part)
		}
	}
	return out, nil
}

const (
	// agentSleepQuiet is the least time without a sign of life before any
	// sleep, one made for room included. It is a work report's life
	// (agentWorkTTL): sooner than that, "no report" is not yet "no work".
	agentSleepQuiet = agentWorkTTL
	// AgentSleepInterval is how often idle agents are looked for.
	AgentSleepInterval = time.Minute
	// agentSleepsPerPass bounds one pass, so a server that meets many idle
	// agents at once (this feature's first start) sleeps them a few at a time.
	agentSleepsPerPass = 3
	// agentSleepClaimTTL outlives one Stop (agentprovision.DefaultOpTimeout) and
	// the reads before it: past it the sleep's process is taken for dead.
	agentSleepClaimTTL = 7 * time.Minute
	// agentSleepReadBound bounds each read of a pod's state.
	agentSleepReadBound = 20 * time.Second

	agentSleepClaimPrefix = "agent-sleep/"
)

func (s *Server) sleepStore() agents.SleepStore {
	st, _ := s.ext.Agents.(agents.SleepStore)
	return st
}

// RunAgentSleep puts idle agents to sleep every AgentSleepInterval, and wakes,
// delivers and starts what waits (AgentWakePass) every AgentWakeInterval and
// whenever something is queued, until ctx ends. Waking runs whether or not
// sleeping is on: an agent asleep when it was turned off still wakes.
func (s *Server) RunAgentSleep(ctx context.Context) {
	if s.sleepStore() == nil || s.ext.Provisioner == nil {
		return
	}
	// A background loop acts for every owner; see internal/authz.
	ctx = authz.System(ctx)
	sleep, wake := time.NewTicker(AgentSleepInterval), time.NewTicker(AgentWakeInterval)
	defer sleep.Stop()
	defer wake.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sleep.C:
			s.AgentSleepPass(ctx)
		case <-wake.C:
			s.AgentWakePass(ctx)
		case <-s.wakeNudge:
			s.AgentWakePass(ctx)
		}
	}
}

// AgentSleepPass is one look for idle agents, under ctx's System principal. It
// returns how many went to sleep.
func (s *Server) AgentSleepPass(ctx context.Context) int {
	st := s.sleepStore()
	if st == nil {
		return 0
	}
	s.finishInterruptedSleeps(ctx, st)
	if !s.ext.AgentSleep.On() {
		return 0
	}
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		s.logger.Printf("agent-sleep: list agents: %v", err)
		return 0
	}
	idle := s.idleAgents(ctx, list, agents.ProvisionedOnly(list), func(a agents.Agent, idle time.Duration) bool {
		return idle >= agentSleepQuiet && idle >= s.sleepsAfter(ctx, a, idle)
	})
	slept := 0
	for _, c := range idle {
		if slept == agentSleepsPerPass {
			break
		}
		if s.putToSleep(ctx, c.a, "idle for "+c.idle.Round(time.Second).String()) {
			slept++
		}
	}
	return slept
}

// idleAgent is a sleepable agent and how long it has shown no sign of life.
type idleAgent struct {
	a    agents.Agent
	idle time.Duration
}

// idleAgents is the sleepable agents of rows that due accepts, longest idle
// first. all is every agent of each owner in rows, a host's rows included: the
// chief is told from it.
func (s *Server) idleAgents(ctx context.Context, all, rows []agents.Agent, due func(agents.Agent, time.Duration) bool) []idleAgent {
	kept := s.deleteProtection(all) // the chief and the officers' instances
	var may []agents.Agent
	for _, a := range rows {
		if sleepable(a) && !kept(a) && s.officerKeyOf(a) == "" {
			may = append(may, a)
		}
	}
	last, now := s.lastMessageByAgents(ctx, may), s.now()
	var out []idleAgent
	for _, a := range may {
		if d := now.Sub(s.lastSign(a, last[a.ID], now)); due(a, d) {
			out = append(out, idleAgent{a, d})
		}
	}
	slices.SortStableFunc(out, func(x, y idleAgent) int {
		if x.idle != y.idle {
			if x.idle > y.idle {
				return -1
			}
			return 1
		}
		return int(x.a.ID - y.a.ID)
	})
	return out
}

// sleepable is the row's own half of who may sleep.
//
// 🔴 ONLY A KIND WHOSE WORKSPACE OUTLIVES ITS PROCESS, AND THAT SAYS WHAT IT IS
// DOING (agents.RunsPodSupervisor): its /data volume holds the checkout with
// whatever is uncommitted in it, and the conversation its CLI resumes, and ccd
// answers GET /v1/clis. A gateway agent's workspace is an emptyDir unless the
// deployment asks otherwise, so a Stop can lose its work, and nothing says
// whether it is busy: it never sleeps.
func sleepable(a agents.Agent) bool {
	switch {
	case !agents.RunsPodSupervisor(a.Kind), a.WorkerPool != "", a.AwaitsWake():
		return false
	case a.Status == agents.StatusError:
		return true
	}
	// Its first turn is still on its way: never.
	return a.Status == agents.StatusRunning && !agents.KickoffOwed(a)
}

// lastSign is the newest sign of life of a: the watchdog's own reading, a
// message handed to it, an open terminal.
func (s *Server) lastSign(a agents.Agent, lastMessage, now time.Time) time.Time {
	at := agentoutcome.LastActivity(agentoutcome.Input{Agent: a, LastMessage: lastMessage,
		Working: !s.AgentWork(a.ID).IsZero() || s.agentOutcomes.busy(a.ID) || s.turns.busy(a.ID)}, now)
	for _, t := range []*time.Time{a.MessageAt, a.TerminalAt} {
		if t != nil && t.After(at) {
			at = *t
		}
	}
	return at
}

// sleepsAfter is how long a may be idle before it sleeps. idle saves the read
// of its task when that cannot change the answer.
func (s *Server) sleepsAfter(ctx context.Context, a agents.Agent, idle time.Duration) time.Duration {
	th := s.ext.AgentSleep
	if a.Outcome == agentoutcome.Done {
		return th.Done
	}
	after := th.Idle
	if a.Status == agents.StatusError || a.Outcome == agentoutcome.Failed {
		after = th.Failed
	}
	if th.Done < after && idle >= th.Done && idle < after && a.NoteID != nil && s.ext.Notes != nil {
		if n, err := s.ext.Notes.Get(ctx, *a.NoteID); err == nil && n.Status == notes.StatusComplete {
			return th.Done
		}
	}
	return after
}

// putToSleep puts a to sleep and reports whether it did: the mark, the look,
// the Stop (the header's order). a is the row as it was judged idle.
func (s *Server) putToSleep(ctx context.Context, a agents.Agent, why string) bool {
	st := s.sleepStore()
	// The provisioner barrier (provisioner_seam_test.go).
	if st == nil || s.ext.Provisioner == nil {
		return false
	}
	// The stop outlives whoever asked for it, and acts as the agent's owner.
	octx := s.reapPrincipal(context.WithoutCancel(ctx), a.OwnerID)
	claim := agentSleepClaimPrefix + randomHex(6)
	began, err := st.BeginSleep(octx, a, claim, agentSleepQuiet, agentSleepClaimTTL)
	if err != nil {
		s.logger.Printf("agent-sleep: agent %d (%s): mark: %v", a.ID, a.Name, err)
		return false
	}
	if !began {
		return false
	}
	defer s.releaseSleepClaim(octx, a.ID, claim)
	if s.sleepMarked != nil {
		s.sleepMarked(a)
	}
	busy, done := s.sleepBlocker(octx, a)
	defer done()
	if busy != "" {
		if err := st.AbortSleep(octx, a.ID); err != nil {
			s.logger.Printf("agent-sleep: agent %d (%s): take the mark back: %v", a.ID, a.Name, err)
		}
		s.nudgeWake() // a message may have been queued against the mark
		return false
	}
	s.clearAgentWork(a.ID)
	if err := s.ext.Provisioner.Stop(octx, a.ID); err != nil {
		// It may be down all the same: the mark stays, and the next pass reads
		// the instance (finishInterruptedSleeps).
		s.logger.Printf("agent-sleep: agent %d (%s): stop: %v", a.ID, a.Name, err)
		return false
	}
	if s.ext.LimitParks != nil {
		s.ext.LimitParks.Stopped(a.ID)
	}
	s.logger.Printf("agent-sleep: agent %d (%s) of user %d is asleep: %s", a.ID, a.Name, a.OwnerID, why)
	s.agentChangedFor(a.OwnerID, a.Name)
	s.nudgeWake()
	return true
}

func (s *Server) releaseSleepClaim(ctx context.Context, id int64, claim string) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.ext.Agents.ReleaseKickoffClaim(rctx, id, claim); err != nil {
		s.logger.Printf("agent-sleep: agent %d: release its claim: %v", id, err)
	}
}

// sleepBlocker is what a is doing that keeps it awake, or "" — asked AFTER the
// mark. Until done is called no chat turn and no machine job of this process
// starts on it.
func (s *Server) sleepBlocker(ctx context.Context, a agents.Agent) (why string, done func()) {
	var undo []func()
	done = func() {
		for _, f := range undo {
			f()
		}
	}
	if ok, _ := s.turns.closeFor(a.ID); !ok {
		return "a turn is running", done
	}
	undo = append(undo, func() { s.turns.reopen(a.ID) })
	release, idle, jobWhy := s.holdIdleAgent(ctx, a)
	if !idle {
		return jobWhy, done
	}
	undo = append(undo, release)
	switch {
	case s.agentOutcomes.busy(a.ID):
		return "a turn is running", done
	case !s.AgentWork(a.ID).IsZero():
		return "its background work is running", done
	case s.AwaitingApproval(a.ID):
		return "it waits on a permission prompt", done
	}
	idx := s.instancesOfWithin(ctx, []agents.Agent{a}, agentSleepReadBound)
	if idx == nil {
		return "its instance could not be read", done
	}
	if inst := idx[a.Name]; instanceDown(inst) || agents.InstanceFailed(inst) {
		return "", done // observed, and nothing can be running in it
	}
	if why := s.cliBlocker(ctx, a); why != "" {
		return why, done
	}
	return s.unsavedBlocker(ctx, a), done
}

// unsavedWorkReader is the provisioner's look for git work outside the agent's
// volume (agentprovision.Adapter.UnsavedWork); found by assertion.
type unsavedWorkReader interface {
	UnsavedWork(ctx context.Context, a agents.Agent) (string, error)
}

// unsavedBlocker is the work a Stop would lose, "" for none. An agent that
// cannot be asked is taken to have some.
func (s *Server) unsavedBlocker(ctx context.Context, a agents.Agent) string {
	rd, ok := s.ext.Provisioner.(unsavedWorkReader)
	if !ok {
		return "nothing here can say whether a stop would lose its work"
	}
	rctx, cancel := context.WithTimeout(ctx, agentSleepReadBound)
	defer cancel()
	switch dirs, err := rd.UnsavedWork(rctx, a); {
	case err != nil:
		return "it could not be asked whether a stop would lose its work: " + err.Error()
	case dirs != "":
		s.logger.Printf("agent-sleep: agent %d (%s) stays awake: a stop would lose git work in %s", a.ID, a.Name, dirs)
		return "it has unsaved work outside its workspace"
	}
	return ""
}

// instanceDown: the backend was read and holds nothing that runs.
func instanceDown(inst *provision.Instance) bool {
	return inst == nil || inst.Phase == provision.PhaseStopped
}

// cliBlocker is what a's pod says its CLIs are doing, "" when every one is
// idle (GET /v1/clis: each CLI's own account, its background shells included).
// A pod that cannot be asked is taken for busy.
func (s *Server) cliBlocker(ctx context.Context, a agents.Agent) string {
	rd, ok := s.ext.Gateway.(cliActivityReader)
	if !ok {
		return "nothing here can ask it what it is doing"
	}
	rctx, cancel := context.WithTimeout(ctx, agentSleepReadBound)
	defer cancel()
	act, err := rd.CLIActivity(rctx, a)
	if err != nil {
		return "it could not be asked what it is doing: " + err.Error()
	}
	for _, c := range act.CLIs {
		if c.Unaccounted || c.Status != agents.CLIStatusIdle {
			return "a program of its is running (" + c.Status + ")"
		}
	}
	return ""
}

// finishInterruptedSleeps settles every sleep whose process died, or whose Stop
// failed, between the mark and the stopped row.
func (s *Server) finishInterruptedSleeps(ctx context.Context, st agents.SleepStore) {
	list, err := st.InterruptedSleeps(ctx)
	if err != nil {
		s.logger.Printf("agent-sleep: read interrupted sleeps: %v", err)
		return
	}
	for _, a := range list {
		s.finishInterruptedSleep(ctx, st, a)
	}
}

func (s *Server) finishInterruptedSleep(ctx context.Context, st agents.SleepStore, a agents.Agent) {
	// The provisioner barrier (provisioner_seam_test.go).
	if s.ext.Provisioner == nil {
		return
	}
	octx := s.reapPrincipal(context.WithoutCancel(ctx), a.OwnerID)
	claim := agentSleepClaimPrefix + randomHex(6)
	if won, err := s.ext.Agents.ClaimKickoff(octx, a.ID, claim, agentSleepClaimTTL); err != nil || !won {
		return
	}
	defer s.releaseSleepClaim(octx, a.ID, claim)
	idx := s.instancesOfWithin(octx, []agents.Agent{a}, agentSleepReadBound)
	if idx == nil {
		return // not observed: the next pass looks again
	}
	if instanceDown(idx[a.Name]) {
		if err := s.ext.Provisioner.Stop(octx, a.ID); err != nil {
			s.logger.Printf("agent-sleep: agent %d (%s): finish an interrupted stop: %v", a.ID, a.Name, err)
			return
		}
		s.logger.Printf("agent-sleep: agent %d (%s) is asleep: an interrupted stop was finished", a.ID, a.Name)
	} else if err := st.AbortSleep(octx, a.ID); err != nil {
		s.logger.Printf("agent-sleep: agent %d (%s): take an interrupted mark back: %v", a.ID, a.Name, err)
		return
	}
	s.agentChangedFor(a.OwnerID, a.Name)
	s.nudgeWake()
}

// idleHolders is owner's agents that hold one of b's slots and may be put to
// sleep to make room, longest idle first, before anything is asked of them; and
// the context that acts as owner.
func (s *Server) idleHolders(ctx context.Context, owner int64, b *plugins.ChiefBudget) (context.Context, []idleAgent) {
	if b == nil || owner <= 0 || !s.ext.AgentSleep.On() || s.sleepStore() == nil {
		return ctx, nil
	}
	octx := s.reapPrincipal(context.WithoutCancel(ctx), owner)
	list, err := s.ext.Agents.List(octx)
	if err != nil {
		s.logger.Printf("agent-sleep: make room for user %d: list agents: %v", owner, err)
		return octx, nil
	}
	held := recordedSlots(*b)
	return octx, s.idleAgents(octx, list, agents.ProvisionedOnly(list), func(a agents.Agent, idle time.Duration) bool {
		return idle >= agentSleepQuiet && a.OwnerID == owner && slices.Contains(held, a.ID)
	})
}

// makeRoom frees one slot of full budget b by putting the longest-idle agent
// that holds one to sleep, before its time, and reports whether it did. owner
// is whose budget it is.
func (s *Server) makeRoom(ctx context.Context, owner int64, b *plugins.ChiefBudget) bool {
	octx, idle := s.idleHolders(ctx, owner, b)
	for _, c := range idle {
		if s.putToSleep(octx, c.a, "a slot was needed; it was idle for "+c.idle.Round(time.Second).String()) {
			return true
		}
	}
	return false
}

// withRoom runs reserve and, while it is refused because every slot of the
// owner's lane is taken, puts an idle agent to sleep and runs it again. THE ONE
// WAY a door reserves a start. budget is the budget reserve was refused on.
func (s *Server) withRoom(ctx context.Context, owner int64, reserve func() (budget *plugins.ChiefBudget, err error)) error {
	for try := 0; ; try++ {
		b, err := reserve()
		if !errors.Is(err, plugins.ErrChiefLiveCap) && !errors.Is(err, plugins.ErrOfficerLaneLiveCap) {
			return err
		}
		// A freed slot can be taken by another start first: a few tries.
		if try == 3 || !s.makeRoom(ctx, owner, b) {
			return err
		}
	}
}

// roomNow is ctx's principal's budget after making room for one start when it
// has none: what a door reads before it asks for anything.
func (s *Server) roomNow(ctx context.Context) *plugins.ChiefBudget {
	b := s.chiefBudgetNow(ctx)
	if b != nil && b.LiveFull() && s.makeRoom(ctx, requestOwner(ctx), b) {
		return s.chiefBudgetNow(ctx)
	}
	return b
}

// agentOnIt reports whether agent a counts as being on its task: it is live,
// or it sleeps and the next message brings it back.
func agentOnIt(a agents.Agent) bool { return agentLive(a.Status) || a.Asleep() }

// agentReachable reports whether a message can be handed to a: it runs, or it
// sleeps or is being woken, and gets it once it is up.
func agentReachable(a agents.Agent) bool { return agentCanBeSent(a.Status) || a.AwaitsWake() }
