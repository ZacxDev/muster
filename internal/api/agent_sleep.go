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
	"github.com/ZacxDev/muster/internal/repeatlog"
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
	// A container that gave no answer about its files keepMaxFails times in a
	// row is taken to refuse, and not asked again for keepGivenUpFor unless the
	// agent worked since.
	keepMaxFails   = 3
	keepGivenUpFor = 6 * time.Hour
	// awakeToldAfter is how long only a leftover process keeps an agent awake
	// before its chief is told.
	awakeToldAfter = 24 * time.Hour
	// roomWithin is how long a start waits for room to be made, in all; past it the
	// start is kept, and made when the slot is free. roomLookGrace is how long
	// the longest-idle agent may take to answer when another one has, and
	// roomLooks how many are asked at once.
	roomWithin    = 15 * time.Second
	roomLookGrace = 5 * time.Second
	roomLooks     = 5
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
func (s *Server) AgentSleepPass(ctx context.Context) int {
	defer s.sleepWork.wg.Wait() // the interrupted ones
	return s.startSleepPass(ctx)()
}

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
		if sleepable(a) && !kept(a) && !s.sleepAsked.waits(a.ID, s.now()) && !keepGivenUp(a, s.now()) {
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

// keepGivenUp: a's container gives no answer about its files, and nothing has
// changed that would make it.
func keepGivenUp(a agents.Agent, now time.Time) bool {
	return a.KeepFails >= keepMaxFails && a.KeepTriedAt != nil && now.Sub(*a.KeepTriedAt) < keepGivenUpFor &&
		(a.ActivityAt == nil || a.ActivityAt.Before(*a.KeepTriedAt))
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

// fallingAgent is an agent marked, looked at and found free to sleep: nothing
// reaches it until it is stopped or let go, one of which its holder must do.
type fallingAgent struct {
	ctx     context.Context // its owner's, and it outlives whoever asked
	a       agents.Agent
	up      bool // its container runs, so it has files to keep
	release func()
}

// putToSleep puts a to sleep and reports whether it did: the mark, the look,
// the Stop (the header's order). a is the row as it was judged idle.
func (s *Server) putToSleep(ctx context.Context, a agents.Agent, why string) bool {
	f := s.beginFalling(ctx, a)
	return f != nil && s.fallAsleep(f, why)
}

// beginFalling marks a and looks at it; nil when it stays awake.
func (s *Server) beginFalling(ctx context.Context, a agents.Agent) *fallingAgent {
	st := s.sleepStore()
	if st == nil {
		return nil
	}
	octx := s.reapPrincipal(context.WithoutCancel(ctx), a.OwnerID)
	claim := agentSleepClaimPrefix + randomHex(6)
	began, err := st.BeginSleep(octx, a, claim, agentSleepQuiet, agentSleepClaimTTL)
	if err != nil {
		s.logger.Printf("agent-sleep: agent %d (%s): mark: %v", a.ID, a.Name, err)
		return nil
	}
	if !began {
		return nil
	}
	if s.sleepMarked != nil {
		s.sleepMarked(a)
	}
	why, up, left, done := s.sleepBlocker(octx, a)
	f := &fallingAgent{ctx: octx, a: a, up: up, release: func() {
		done()
		s.releaseSleepClaim(octx, a.ID, claim)
	}}
	if why == "" {
		return f
	}
	line := fmt.Sprintf("agent-sleep: agent %d (%s) stays awake: %s", a.ID, a.Name, podstate.OneLine(why))
	if ok, n := s.sleepStays.Allow(strconv.FormatInt(a.ID, 10), line, s.now()); ok {
		s.logger.Print(line + repeatlog.Note(n))
	}
	s.sleepAsked.wait(a.ID, s.now().Add(agentSleepAskAgain))
	s.letGo(f)
	if len(left) > 0 {
		s.tellLeftover(octx, st, a, left)
	}
	return nil
}

// letGo ends f's fall: the agent is awake.
func (s *Server) letGo(f *fallingAgent) {
	defer f.release()
	wanted, err := s.sleepStore().AbortSleep(f.ctx, f.a.ID)
	if err != nil {
		s.logger.Printf("agent-sleep: agent %d (%s): take the mark back: %v", f.a.ID, f.a.Name, err)
	}
	if wanted {
		s.nudgeWake() // a message was queued against the mark
	}
}

// fallAsleep keeps f's files and stops it, or lets it go.
func (s *Server) fallAsleep(f *fallingAgent, why string) bool {
	octx, a := f.ctx, f.a
	// The provisioner barrier (provisioner_seam_test.go).
	if s.ext.Provisioner == nil {
		s.letGo(f)
		return false
	}
	if f.up {
		// Last: nothing runs in it and nothing new can start.
		if err := s.keepOutside(octx, a); err != nil {
			s.sleepAsked.wait(a.ID, s.now().Add(agentSleepKeepAgain))
			s.letGo(f)
			s.tellUnkept(octx, s.sleepStore(), a, err)
			return false
		}
	}
	defer f.release()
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
	KeepOutside(ctx context.Context, a agents.Agent) (podstate.Kept, error)
	RestoreOutside(ctx context.Context, a agents.Agent, what podstate.Restore) (podstate.Restored, error)
	RestoreRecorded(ctx context.Context, a agents.Agent) error
}

// keepOutside carries a's files outside its volume over the Stop.
func (s *Server) keepOutside(ctx context.Context, a agents.Agent) error {
	pod, ok := s.ext.Provisioner.(sleepPods)
	if !ok {
		return &podstate.Refused{Why: "nothing here can keep its files"}
	}
	kept, err := pod.KeepOutside(ctx, a)
	var no *podstate.Refused
	answered := err == nil || errors.As(err, &no)
	if fails, nerr := s.sleepStore().NoteKeep(ctx, a.ID, answered); nerr != nil {
		s.logger.Printf("agent-sleep: agent %d (%s): count a try to keep its files: %v", a.ID, a.Name, nerr)
	} else if fails >= keepMaxFails {
		// 🔴 SILENCE, AGAIN AND AGAIN, IS A REFUSAL: told, and not asked at every
		// pass, each of which reads all its files.
		err = fmt.Errorf("%w (%v)", &podstate.Refused{Why: "putting them aside takes too long"}, err)
	}
	if err != nil {
		s.logger.Printf("agent-sleep: agent %d (%s) stays awake: its files outside its workspace could not be kept: %v", a.ID, a.Name, err)
		return err
	}
	if err := s.sleepStore().MarkKept(ctx, a.ID, kept.Name); err != nil {
		s.logger.Printf("agent-sleep: agent %d (%s) stays awake: record that its files are kept: %v", a.ID, a.Name, err)
		return err
	}
	if kept.Files > 0 {
		s.logger.Printf("agent-sleep: agent %d (%s): kept %d files (%d bytes) from outside its workspace", a.ID, a.Name, kept.Files, kept.Bytes)
	}
	return nil
}

// tellUnkept tells the chief that started a, once per idle stretch, that a cannot
// sleep because its files outside its workspace cannot be kept, how much that is
// and where. Its owner is not told: slots are not theirs to manage. A container
// that did not answer is asked again first (keepMaxFails).
func (s *Server) tellUnkept(ctx context.Context, st agents.SleepStore, a agents.Agent, err error) {
	var no *podstate.Refused
	if !errors.As(err, &no) {
		return
	}
	what := no.Why
	if no.Files > 0 {
		what += ": " + strconv.FormatInt(no.Files, 10) + " files, " + megabytes(no.Bytes)
		if no.Folder != "" {
			what += ", most of it in " + no.Folder
		}
	}
	s.tellChiefOnce(ctx, a, a.UnkeptToldAt, 0, st.NoteUnkeptTold, func() string {
		return fmt.Sprintf("[muster] Agent %s (%q, id %d) is idle, but muster cannot put it to sleep, so it holds its slot: its files outside "+
			"its workspace cannot be put aside (%s). Message the agent (task_forward) to commit and push them, move them into its workspace, "+
			"or delete what it no longer needs; it then goes to sleep by itself.", a.Name, s.agentLabel(ctx, a), a.ID, what)
	})
}

// tellChiefOnce writes note in the chat of the chief that started a, once a has
// been idle for after, unless told says it was since a's last sign of life; done
// records it, once it is written.
func (s *Server) tellChiefOnce(ctx context.Context, a agents.Agent, told *time.Time, after time.Duration,
	done func(context.Context, int64) error, note func() string) {
	now := s.now()
	since := s.lastSign(a, s.lastMessageByAgents(ctx, []agents.Agent{a})[a.ID], now)
	if now.Sub(since) < after || told != nil && told.After(since) {
		return
	}
	chief, ok := s.startedBy(ctx, a)
	if !ok {
		return
	}
	err := s.writeChiefNote(ctx, chief, note())
	if err == nil {
		err = done(ctx, a.ID)
	}
	if err != nil {
		s.logger.Printf("agent-sleep: agent %d: tell its chief what keeps it awake: %v", a.ID, err)
	}
}

// megabytes is n bytes in words.
func megabytes(n int64) string {
	if n < 1<<20 {
		return "less than 1 MB"
	}
	return strconv.FormatInt(n>>20, 10) + " MB"
}

// startedBy is the chief that started a, when it is still its owner's.
func (s *Server) startedBy(ctx context.Context, a agents.Agent) (agents.Agent, bool) {
	if a.DispatchedBy == nil || *a.DispatchedBy == a.ID {
		return agents.Agent{}, false
	}
	chief, err := s.ext.Agents.Get(ctx, *a.DispatchedBy)
	return chief, err == nil && chief.OwnerID == a.OwnerID
}

// tellLeftover tells the chief that started a, once per idle stretch, that only
// what it left running has kept it awake for a day. Nothing is killed: whose
// program that is, and whether it matters, is not muster's to guess.
func (s *Server) tellLeftover(ctx context.Context, st agents.SleepStore, a agents.Agent, left []podstate.Proc) {
	names := make([]string, 0, 3)
	for _, p := range left[:min(3, len(left))] {
		names = append(names, p.String())
	}
	s.tellChiefOnce(ctx, a, a.AwakeToldAt, awakeToldAfter, st.NoteAwakeTold, func() string {
		return fmt.Sprintf("[muster] Agent %s (%q, id %d) has done nothing for more than a day, but a program it started is still running, "+
			"so muster keeps it awake and it holds its slot: %s. If the program is not needed, message the agent (task_forward) to end it; "+
			"it then goes to sleep by itself.", a.Name, s.agentLabel(ctx, a), a.ID, strings.Join(names, ", "))
	})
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
		s.sleepWork.start(s.logger, "interrupted sleep", "agent:"+strconv.FormatInt(a.ID, 10), a.OwnerID, func() { s.finishInterruptedSleep(ctx, st, a) })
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
	} else {
		// It stayed awake: asked again a minute later, as any other, and not by the
		// pass that settles it, which reads the idle agents meanwhile.
		s.sleepAsked.wait(a.ID, s.now().Add(agentSleepAskAgain))
		if _, err := st.AbortSleep(octx, a.ID); err != nil {
			s.logger.Printf("agent-sleep: agent %d (%s): take an interrupted mark back: %v", a.ID, a.Name, err)
			return
		}
		s.logger.Printf("agent-sleep: agent %d (%s) is awake: its interrupted sleep was called off", a.ID, a.Name)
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

// roomWork is one owner's room being made; ok is read once done is closed.
type roomWork struct {
	done chan struct{}
	ok   bool
}

// makeRoom frees one slot of full budget b by putting the longest-idle agent
// that holds one to sleep, before its time, and reports whether it did before
// until. owner is whose budget it is.
//
// 🔴 IT GOES ON WITHOUT ITS CALLER, ONCE PER OWNER. Keeping an agent's files can
// take a minute, and a tool call must not: past roomWithin the start is kept,
// and made when the slot is free. A caller that comes meanwhile waits for the
// same room, so two never put two agents to sleep for one slot.
func (s *Server) makeRoom(ctx context.Context, owner int64, b *plugins.ChiefBudget, until time.Time) bool {
	s.roomMu.Lock()
	w := s.roomBeing[owner]
	if w == nil {
		w = &roomWork{done: make(chan struct{})}
		if s.roomBeing == nil {
			s.roomBeing = map[int64]*roomWork{}
		}
		s.roomBeing[owner] = w
		s.roomGroup.Add(1)
		safeGoThen(s.logger, "make room", func() {
			octx, idle := s.idleHolders(ctx, owner, b)
			w.ok = s.roomFrom(octx, idle)
		}, func() {
			s.roomMu.Lock()
			delete(s.roomBeing, owner)
			s.roomMu.Unlock()
			close(w.done)
			if w.ok {
				s.nudgeWake() // for a start whose door did not wait this long
			}
			s.roomGroup.Done()
		})
	}
	s.roomMu.Unlock()
	t := time.NewTimer(time.Until(until))
	defer t.Stop()
	select {
	case <-w.done:
		return w.ok
	case <-t.C:
		return false
	}
}

// roomFrom puts one of idle to sleep. They are asked side by side, roomLooks at
// a time, and of those free the longest idle sleeps; the others are let go
// before it is stopped.
func (s *Server) roomFrom(ctx context.Context, idle []idleAgent) bool {
	for len(idle) > 0 {
		n := min(roomLooks, len(idle))
		c, f, settled := s.longestFree(ctx, idle[:n])
		switch {
		case f == nil:
			idle = idle[n:]
		case s.fallAsleep(f, "a slot was needed; it was idle for "+c.idle.Round(time.Second).String()):
			return true
		default: // its files could not be kept: ask the others again, once let go
			<-settled
			idle = slices.DeleteFunc(slices.Clone(idle), func(x idleAgent) bool { return x.a.ID == c.a.ID })
		}
	}
	return false
}

// longestFree looks at all of idle (longest idle first) at once and is the first
// of them that is free, the rest let go; f is nil when none is. One that has not
// answered roomLookGrace after another was found free is passed over. settled is
// closed when every other one is let go.
func (s *Server) longestFree(ctx context.Context, idle []idleAgent) (c idleAgent, f *fallingAgent, settled <-chan struct{}) {
	type answer struct {
		i int
		f *fallingAgent
	}
	answers := make(chan answer, len(idle))
	for i, c := range idle {
		s.roomGroup.Add(1)
		safeGoThen(s.logger, "make room: look", func() {
			// The answer is given even when the look panics.
			a := answer{i: i}
			defer func() { answers <- a }()
			a.f = s.beginFalling(ctx, c.a)
		}, s.roomGroup.Done)
	}
	got, seen := make([]*fallingAgent, len(idle)), make([]bool, len(idle))
	var grace <-chan time.Time
	left := len(idle)
	pick := func(any bool) int {
		for i := range idle {
			if got[i] != nil {
				return i
			}
			if !seen[i] && !any {
				return -1
			}
		}
		return -1
	}
	best := -1
	for left > 0 && best < 0 {
		select {
		case a := <-answers:
			left--
			seen[a.i], got[a.i] = true, a.f
			if a.f != nil && grace == nil {
				grace = time.After(roomLookGrace)
			}
			best = pick(false)
		case <-grace:
			best = pick(true)
		}
	}
	for i, f := range got {
		if f != nil && i != best {
			s.letGo(f)
		}
	}
	gone := make(chan struct{})
	s.roomGroup.Add(1)
	safeGoThen(s.logger, "make room: let go", func() { // the passed over ones, as they answer
		for range left {
			if a := <-answers; a.f != nil {
				s.letGo(a.f)
			}
		}
	}, func() { close(gone); s.roomGroup.Done() })
	if best < 0 {
		return idleAgent{}, nil, gone
	}
	return idle[best], got[best], gone
}

// withRoom runs reserve and, while it is refused because every slot of the
// owner's lane is taken, puts an idle agent to sleep and runs it again. THE ONE
// WAY a door reserves a start. budget is the budget reserve was refused on.
func (s *Server) withRoom(ctx context.Context, owner int64, reserve func() (budget *plugins.ChiefBudget, err error)) error {
	until := time.Now().Add(roomWithin)
	for try := 0; ; try++ {
		b, err := reserve()
		if !errors.Is(err, plugins.ErrChiefLiveCap) && !errors.Is(err, plugins.ErrOfficerLaneLiveCap) {
			return err
		}
		// A freed slot can be taken by another start first: a few tries.
		if try == 3 || !s.makeRoom(ctx, owner, b, until) {
			return err
		}
	}
}

// roomNow is ctx's principal's budget after making room for one start when it
// has none: what a door reads before it asks for anything.
func (s *Server) roomNow(ctx context.Context) *plugins.ChiefBudget {
	b := s.chiefBudgetNow(ctx)
	if b != nil && b.LiveFull() && s.makeRoom(ctx, requestOwner(ctx), b, time.Now().Add(roomWithin)) {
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

// wait puts agent id off until then, never sooner than it is already.
func (l *askAgain) wait(id int64, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.at == nil {
		l.at = map[int64]time.Time{}
	}
	if until.After(l.at[id]) {
		l.at[id] = until
	}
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
