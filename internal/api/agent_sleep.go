package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/podstate"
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
// 🔴 WHAT A STOP WOULD LOSE IS CARRIED OVER IT. The container's own files — a
// clone in /tmp, a dotfile in its home — are archived onto its volume before the
// Stop and put back at the wake before a message reaches it (internal/podstate).
// What cannot be carried keeps the agent awake.
//
// 🔴 A PERSON'S STOP IS ANOTHER THING: they decided. It is written around their
// Stop (stopByPerson), so whatever a sleep or a wake was doing at that moment
// ends in an agent only a person starts again.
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
	// agentSleepClaimTTL outlives one Stop (agentprovision.DefaultOpTimeout),
	// the reads before it and the archive (podstate.KeepTimeout): past it the
	// sleep's process is taken for dead.
	agentSleepClaimTTL = 10 * time.Minute
	// A candidate that stayed awake is not asked again for a minute, and not
	// for 15 when its files could not be kept: reading them is the costly part.
	agentSleepAskAgain  = time.Minute
	agentSleepKeepAgain = 15 * time.Minute
	// leftoverToldAfter is how long only a leftover process keeps an agent
	// awake before its chief is told.
	leftoverToldAfter = 24 * time.Hour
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
			s.startSleepPass(ctx) // not waited for: a wake does not queue behind a slow stop
		case <-wake.C:
			s.AgentWakePass(ctx)
		case <-s.wakeNudge:
			s.AgentWakePass(ctx)
		}
	}
}

// AgentSleepPass is one look for idle agents, under ctx's System principal. It
// returns how many went to sleep.
func (s *Server) AgentSleepPass(ctx context.Context) int { return s.startSleepPass(ctx)() }

// startSleepPass starts one look and returns what waits for it. Each of
// agentSleepsPerPass workers takes the next candidate until one of its own
// sleeps, so a pod that answers slowly holds up its worker and nobody else.
func (s *Server) startSleepPass(ctx context.Context) (slept func() int) {
	none := func() int { return 0 }
	st := s.sleepStore()
	if st == nil {
		return none
	}
	s.finishInterruptedSleeps(ctx, st)
	if !s.ext.AgentSleep.On() {
		return none
	}
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		s.logger.Printf("agent-sleep: list agents: %v", err)
		return none
	}
	idle := s.idleAgents(ctx, list, agents.ProvisionedOnly(list), func(a agents.Agent, idle time.Duration) bool {
		return idle >= agentSleepQuiet && idle >= s.sleepsAfter(ctx, a, idle)
	})
	var (
		wg       sync.WaitGroup
		next, ok atomic.Int32
	)
	for range min(agentSleepsPerPass, len(idle)) {
		wg.Add(1)
		safeGoDone(s.logger, "agent sleep", &wg, func() {
			for i := int(next.Add(1)) - 1; i < len(idle); i = int(next.Add(1)) - 1 {
				c, did := idle[i], false
				s.sleepWork.do("agent:"+strconv.FormatInt(c.a.ID, 10), c.a.OwnerID, func() {
					did = s.putToSleep(ctx, c.a, "idle for "+c.idle.Round(time.Second).String())
				})
				if did {
					ok.Add(1)
					return
				}
			}
		})
	}
	return func() int { wg.Wait(); return int(ok.Load()) }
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
		if sleepable(a) && !kept(a) && !s.sleepAsked.waits(a.ID, s.now()) {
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
	why2, up, left, done := s.sleepBlocker(octx, a)
	defer done()
	again := agentSleepAskAgain
	if why2 == "" && up {
		// Last: nothing runs in it and nothing new can start.
		if why2 = s.keepOutside(octx, a); why2 != "" {
			again = agentSleepKeepAgain
		}
	}
	if why2 != "" {
		s.sleepAsked.wait(a.ID, s.now().Add(again))
		if err := st.AbortSleep(octx, a.ID); err != nil {
			s.logger.Printf("agent-sleep: agent %d (%s): take the mark back: %v", a.ID, a.Name, err)
		}
		if len(left) > 0 {
			s.tellLeftover(octx, st, a, left)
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
// mark. up: its container runs, so it has files to keep. left is set when only
// processes it left behind keep it awake. Until done is called no chat turn and
// no machine job of this process starts on it.
func (s *Server) sleepBlocker(ctx context.Context, a agents.Agent) (why string, up bool, left []podstate.Proc, done func()) {
	var undo []func()
	done = func() {
		for _, f := range undo {
			f()
		}
	}
	busy := func(why string) (string, bool, []podstate.Proc, func()) { return why, true, nil, done }
	if ok, _ := s.turns.closeFor(a.ID); !ok {
		return busy("a turn is running")
	}
	undo = append(undo, func() { s.turns.reopen(a.ID) })
	release, idle, jobWhy := s.holdIdleAgent(ctx, a)
	if !idle {
		return busy(jobWhy)
	}
	undo = append(undo, release)
	switch {
	case s.agentOutcomes.busy(a.ID):
		return busy("a turn is running")
	case !s.AgentWork(a.ID).IsZero():
		return busy("its background work is running")
	case s.AwaitingApproval(a.ID):
		return busy("it waits on a permission prompt")
	}
	idx := s.instancesOfWithin(ctx, []agents.Agent{a}, agentSleepReadBound)
	if idx == nil {
		return busy("its instance could not be read")
	}
	if inst := idx[a.Name]; instanceDown(inst) || agents.InstanceFailed(inst) {
		return "", false, nil, done // observed, and nothing can be running in it
	}
	clis, why := s.cliBlocker(ctx, a)
	if why != "" {
		return busy(why)
	}
	pod, ok := s.ext.Provisioner.(sleepPods)
	if !ok {
		return busy("nothing here can look into its container")
	}
	switch at, err := pod.PendingTimer(ctx, a); {
	case err != nil:
		return busy("its timers could not be read: " + err.Error())
	case at != "":
		return busy(at)
	}
	procs, err := pod.Leftovers(ctx, a, clis)
	switch {
	case err != nil:
		return busy("its processes could not be read: " + err.Error())
	case len(procs) > 0:
		return "a program it started is running: " + procs[0].String(), true, procs, done
	}
	return "", true, nil, done
}

// sleepPods is the provisioner's look into an agent's container, and what it
// carries over a sleep (agentprovision.Adapter, internal/podstate); found by
// assertion. Without it nothing sleeps.
type sleepPods interface {
	Leftovers(ctx context.Context, a agents.Agent, clis []agents.CLIState) ([]podstate.Proc, error)
	PendingTimer(ctx context.Context, a agents.Agent) (string, error)
	KeepOutside(ctx context.Context, a agents.Agent) (files, size int64, err error)
	RestoreOutside(ctx context.Context, a agents.Agent) (archives int, err error)
}

// keepOutside carries a's files outside its volume over the Stop; why it could
// not, or "".
func (s *Server) keepOutside(ctx context.Context, a agents.Agent) string {
	pod, ok := s.ext.Provisioner.(sleepPods)
	if !ok {
		return "nothing here can keep its files"
	}
	files, size, err := pod.KeepOutside(ctx, a)
	if err != nil {
		s.logger.Printf("agent-sleep: agent %d (%s) stays awake: %v", a.ID, a.Name, err)
		return "its files outside its workspace could not be kept"
	}
	if files > 0 {
		s.logger.Printf("agent-sleep: agent %d (%s): kept %d files (%d bytes) from outside its workspace", a.ID, a.Name, files, size)
	}
	return ""
}

// tellLeftover tells the chief that started a, once per idle stretch, that only
// what it left running has kept it awake for a day. Nothing is killed: whose
// program that is, and whether it matters, is not muster's to guess.
func (s *Server) tellLeftover(ctx context.Context, st agents.SleepStore, a agents.Agent, left []podstate.Proc) {
	if a.DispatchedBy == nil || *a.DispatchedBy == a.ID {
		return
	}
	now := s.now()
	since := s.lastSign(a, s.lastMessageByAgents(ctx, []agents.Agent{a})[a.ID], now)
	if now.Sub(since) < leftoverToldAfter {
		return
	}
	chief, err := s.ext.Agents.Get(ctx, *a.DispatchedBy)
	if err != nil || chief.OwnerID != a.OwnerID {
		return
	}
	if told, err := st.TellAwake(ctx, a, since); err != nil || !told {
		return
	}
	names := make([]string, 0, 3)
	for _, p := range left[:min(3, len(left))] {
		names = append(names, p.String())
	}
	note := fmt.Sprintf("[muster] Agent %s (%q, id %d) has done nothing for more than a day, but a program it started is still running, "+
		"so muster keeps it awake and it holds its slot: %s. If the program is not needed, message the agent (task_forward) to end it; "+
		"it then goes to sleep by itself.", a.Name, s.agentLabel(ctx, a), a.ID, strings.Join(names, ", "))
	if err := s.writeChiefNote(ctx, chief, note); err != nil {
		s.logger.Printf("agent-sleep: agent %d: tell its chief what keeps it awake: %v", a.ID, err)
	}
}

// stopByPerson is a PERSON's stop of agent id: stop runs their Stop, and before
// and after it whatever a sleep or a wake left on the row is cleared, so theirs
// is the last word whichever of them it met. Nothing but a person starts the
// agent again; a message to it says it is stopped.
func (s *Server) stopByPerson(ctx context.Context, id int64, stop func() error) error {
	st := s.sleepStore()
	if st == nil {
		return stop()
	}
	if err := st.MarkStopped(ctx, id); err != nil {
		return err
	}
	if err := stop(); err != nil {
		return err
	}
	return st.MarkStopped(ctx, id)
}

// instanceDown: the backend was read and holds nothing that runs.
func instanceDown(inst *provision.Instance) bool {
	return inst == nil || inst.Phase == provision.PhaseStopped
}

// cliBlocker is what a's pod says its CLIs are doing, "" when every one is
// idle (GET /v1/clis: each CLI's own account, its background shells included),
// and those CLIs. A pod that cannot be asked is taken for busy.
func (s *Server) cliBlocker(ctx context.Context, a agents.Agent) ([]agents.CLIState, string) {
	rd, ok := s.ext.Gateway.(cliActivityReader)
	if !ok {
		return nil, "nothing here can ask it what it is doing"
	}
	rctx, cancel := context.WithTimeout(ctx, agentSleepReadBound)
	defer cancel()
	act, err := rd.CLIActivity(rctx, a)
	if err != nil {
		return nil, "it could not be asked what it is doing: " + err.Error()
	}
	for _, c := range act.CLIs {
		if c.Unaccounted || c.Status != agents.CLIStatusIdle {
			return nil, "a program of its is running (" + c.Status + ")"
		}
	}
	return act.CLIs, ""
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

// keyedWork runs work one at a time per key, with a small bound on all of it
// and a smaller one per owner, so no owner's slow pods hold up another's.
// Work past a bound is not queued: the next pass offers it again.
type keyedWork struct {
	mu     sync.Mutex
	busy   map[string]bool
	owners map[int64]int
	wg     sync.WaitGroup
}

const (
	keyedWorkMax      = 8
	keyedWorkPerOwner = 3
)

func (k *keyedWork) enter(key string, owner int64) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.busy[key] || len(k.busy) >= keyedWorkMax || k.owners[owner] >= keyedWorkPerOwner {
		return false
	}
	if k.busy == nil {
		k.busy, k.owners = map[string]bool{}, map[int64]int{}
	}
	k.busy[key] = true
	k.owners[owner]++
	k.wg.Add(1)
	return true
}

func (k *keyedWork) leave(key string, owner int64) {
	k.mu.Lock()
	delete(k.busy, key)
	if k.owners[owner]--; k.owners[owner] <= 0 {
		delete(k.owners, owner)
	}
	k.mu.Unlock()
	k.wg.Done()
}

// do runs fn here, unless key is running or a bound is reached.
func (k *keyedWork) do(key string, owner int64, fn func()) {
	if k.enter(key, owner) {
		defer k.leave(key, owner)
		fn()
	}
}

// start runs fn in the background, unless key is running or a bound is reached.
func (k *keyedWork) start(logger *log.Logger, what, key string, owner int64, fn func()) {
	if k.enter(key, owner) {
		safeGoThen(logger, what, fn, func() { k.leave(key, owner) })
	}
}

// askAgain is when each agent that stayed awake may be asked again.
type askAgain struct {
	mu sync.Mutex
	at map[int64]time.Time
}

func (l *askAgain) wait(id int64, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.at == nil {
		l.at = map[int64]time.Time{}
	}
	l.at[id] = until
}

func (l *askAgain) waits(id int64, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.at[id]
	if ok && !now.Before(until) {
		delete(l.at, id)
		return false
	}
	return ok
}
