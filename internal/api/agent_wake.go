package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/podstate"
)

// ---------------------------------------------------------------------------
// A SLEEPING AGENT WAKES FOR THE NEXT MESSAGE TO IT (agent_sleep.go's other
// half; docs/provisioner.md, "Sleeping agents").
//
// Whoever sends it — its owner in its chat, the chief's task_forward, a mention,
// an answer to its question, a machine's message or job — the agent is started
// again through the ordinary Start and gets the message once it runs, in the
// same conversation (its CLI resumes it from the volume the Stop kept).
//
//   - The message is STORED before anything else: its chat row, and an
//     agent_wake_queue row naming it (holdForWake). A restart loses neither.
//   - It is sent AT MOST ONCE: claimed waiting -> sending by one conditional
//     write, given back only when the runtime provably took nothing and may
//     take it later (busy, not ready, not reachable), for wakeSendWithin at
//     most, and settled the moment the runtime takes it. One it refuses for
//     good is settled at once. A process that dies in between leaves it
//     `sending`. Whatever did not arrive is said in its chat, and is never in
//     the way of the next.
//   - IN ORDER, PER CHAT: a message waits behind an older one in the same chat
//     (NoteMessage), whatever door either came by; another chat's never waits
//     for it.
//   - WHAT THE SLEEP CARRIED OVER is put back first (RestoreOutside), and only
//     then does a message, an answer or a job reach the agent.
//   - A wake takes a slot like a start (plugins.ReserveWake), making room as a
//     start does; with every slot working it waits, and is tried again by
//     itself. The same queue holds the STARTS that wait for a slot
//     (agent_start_queue.go).
// ---------------------------------------------------------------------------

const (
	// AgentWakeInterval is how often what waits is looked at, besides at once
	// when something is queued.
	AgentWakeInterval = 10 * time.Second
	// wakeRetryAfter is the least time before a wake's second start, doubled
	// for each one after it, and wakeMaxTries how many may fail before it is
	// given up. What asked for it then does not ask again (wake_failed_at).
	wakeRetryAfter = time.Minute
	wakeMaxTries   = 5
	// wakeRestoreWithin is how long after the first try putting its files back is
	// tried. The agent goes on without them podstate.RestoreTimeout later, when
	// the last try has surely ended in its container too.
	wakeRestoreWithin = 5 * time.Minute
	// restoreStartSlack is how much older than the row's start its container may
	// be: a person's Start writes the row once the container is up.
	restoreStartSlack = agentSleepClaimTTL
	// restoreEndsWithin is how long after a start the container before it may
	// still be the one that answers.
	restoreEndsWithin = time.Minute
	// wakeSendWithin and wakeMaxSends bound a message the agent keeps refusing
	// for now; wakeSendAgain is the pause after each try, longer each time up
	// to wakeSendPause.
	wakeSendWithin = 2 * time.Hour
	wakeMaxSends   = 60
	wakeSendAgain  = 10 * time.Second
	wakeSendPause  = 3 * time.Minute
	// wakeReadyWithin is how long a started agent may take to be up.
	wakeReadyWithin = 15 * time.Minute

	agentWakeClaimPrefix = "agent-wake/"
)

// The words a person reads.
const (
	// AgentWakingNotice answers a message to a sleeping agent.
	AgentWakingNotice = "This agent was asleep. It is waking up and gets your message as soon as it is ready."
	wakeGaveUpText    = "the agent did not wake up. It is still asleep: press Wake, then send this again."
	wakeStoppedText   = "the agent was stopped before it got this message. Start it, then send this again."
	wakeFailedText    = "the agent stopped with an error before it got this message. Start it again, then send this again."
	wakeRefusedText   = "the agent refused it, so it was not sent again. Change it and send it again, or open the agent's page to see what is wrong."
	wakeTooLongText   = "the agent was up but could not take it for too long. Send it again."
	wakeKeptText      = "Some files this agent had outside its workspace could not be put back when it woke up. They are saved on its disk, in " + podstate.KeepDir + "."
	// wakeOlderText is followed by where.
	wakeOlderText = "This agent also had files from an earlier time that could not be put back then. They were not mixed with its files of today. They are saved on its disk, in "
	// The last sleep's archive, not put back; each is followed by where.
	wakeStaleText        = "A copy of this agent's files outside its workspace, made on %s, was not put back, because the agent went on working after it was made. It is saved on its disk, in "
	wakeRefusedFilesText = "This agent's files outside its workspace were not put back, because it was running already when it was started. They are saved on its disk, in "
	wakeBesideText       = "When this agent woke up, some of its files outside its workspace had a newer version already. The newer ones are in place; the agent's own are beside them, with names that end in " + podstate.KeptSuffix + "."
	wakeLostText         = "muster restarted while handing this over, so it may not have arrived. Look at the agent's next reply before you send it again."
)

// nudgeWake asks the loop to look now.
//
// 🔴 ONLY WHERE SOMETHING CHANGED. A pass itself looks for room and lets agents
// go: a nudge for a look that found nothing has it look again at once, back to
// back, for as long as a start may wait (TestAFullBudgetIsLookedAtOnceAnInterval).
func (s *Server) nudgeWake() {
	select {
	case s.wakeNudge <- struct{}{}:
	default:
	}
}

// holdForWake is THE door every message to an agent passes before its turn: it
// stamps the message on an awake agent (held false: send it), or stores it for
// one that sleeps or is waking and asks for the wake (held true: nothing more
// to do). ctx is the sender's; typedBy who typed it (notTyped for muster's or
// an agent's words). An error is a message that was NOT kept.
//
// 🔴 CALL IT BEFORE THE TURN GATE: while an agent is being put to sleep the
// gate is closed, and this is what turns that moment into a wait, not a refusal.
func (s *Server) holdForWake(ctx context.Context, a agents.Agent, session agents.ChatSession, text string, typedBy int64) (held bool, err error) {
	st := s.sleepStore()
	if st == nil || a.ID == 0 || !a.Provisioned() {
		return false, nil
	}
	octx := s.attentionPrincipal(context.WithoutCancel(ctx), a.OwnerID)
	awake, err := st.NoteMessage(octx, a.ID, session.ID)
	if err != nil {
		return false, err
	}
	if awake {
		return false, nil
	}
	sender := a.OwnerID
	if typedBy > 0 {
		sender = typedBy
	}
	// 🔴 THE CHAT'S ROW AND THE QUEUE'S ARE ONE TRANSACTION, as the agent's
	// owner: a message on screen that nothing will send, or the reverse, cannot
	// be left by a crash between them.
	tx, ok := s.ext.Agents.(agents.ChatTxStore)
	if !ok {
		return true, errors.New("this store keeps no message for a sleeping agent")
	}
	if err := tx.InChatTx(octx, func(ctx context.Context) error {
		msg, err := s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: a.ID, SessionID: session.ID, Role: "user",
			Content: text, TypedBy: typedBy})
		if err != nil {
			return err
		}
		_, err = st.EnqueueWake(ctx, agents.Waiting{OwnerID: a.OwnerID, Kind: agents.WaitingMessage, AgentID: a.ID,
			MessageID: msg.ID, SenderID: sender, SessionID: session.ID, Dedupe: "message:" + strconv.FormatInt(msg.ID, 10)})
		return err
	}); err != nil {
		return true, err
	}
	s.wantWake(octx, a, askedNow())
	s.broadcastTo(a.OwnerID, EventChatReply, a.Name)
	return true, nil
}

// askedNow is the time of something a person or an agent does now, past any
// wake given up before it on whatever clock.
func askedNow() time.Time { return time.Now().Add(time.Minute) }

// wantWake asks for a to be started if it sleeps, for something that came at
// since: a wake given up later than that is not asked for again by the same
// cause. ctx acts as its owner.
func (s *Server) wantWake(ctx context.Context, a agents.Agent, since time.Time) bool {
	st := s.sleepStore()
	if st == nil {
		return false
	}
	ok, err := st.WantWake(ctx, a.ID, since)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): ask for the wake: %v", a.ID, a.Name, err)
		return false
	}
	if ok {
		s.agentChangedFor(a.OwnerID, a.Name)
		s.nudgeWake()
	}
	return ok
}

// handleAgentWake is POST /agents/{id}/wake: the Wake button.
//
// 🔴 IT STARTS A SLEEPING AGENT ONLY, which is why it asks no fresh sign-in as
// Start does: a message to that agent, which asks none either, does the same.
// An agent a person stopped is refused here and started from its menu.
func (s *Server) handleAgentWake(w http.ResponseWriter, r *http.Request) {
	r, _, a, ok := s.teamLifecycle(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if a.ID == 0 {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, "bad id", http.StatusBadRequest)
			return
		}
		if a, err = s.ext.Agents.Get(ctx, id); err != nil {
			http.NotFound(w, r)
			return
		}
	}
	if !a.AwaitsWake() || !a.Waking() && !s.wantWake(ctx, a, askedNow()) {
		http.Error(w, "This agent is not asleep.", http.StatusConflict)
		return
	}
	if isDocumentNavigation(r) {
		http.Redirect(w, r, agentSendBack(a.Name, "", ""), http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Trigger", "agents:changed")
	w.WriteHeader(http.StatusOK)
}

// AgentWakePass is one look at everything that waits, under ctx's System
// principal: sleeping agents something wants, their messages, and the starts
// that wait for a slot. Each agent, and each owner's starts, is its own piece of
// background work (keyedWork): one slow call delays nobody else.
func (s *Server) AgentWakePass(ctx context.Context) {
	st := s.sleepStore()
	if st == nil {
		return
	}
	waiting, err := st.WaitingWakes(ctx)
	if err != nil {
		s.logger.Printf("agent-wake: read what waits: %v", err)
		return
	}
	type agentWork struct {
		owner    int64
		wanted   *agents.Agent
		messages []agents.Waiting
	}
	work, starts, busy := map[int64]*agentWork{}, map[int64][]agents.Waiting{}, map[int64]agents.Waiting{}
	of := func(id, owner int64) *agentWork {
		if work[id] == nil {
			work[id] = &agentWork{owner: owner}
		}
		return work[id]
	}
	for _, w := range waiting {
		switch w.Kind {
		case agents.WaitingBusy:
			busy[w.OwnerID] = w
		case agents.WaitingMessage:
			x := of(w.AgentID, w.OwnerID)
			if x.messages = append(x.messages, w); len(x.messages) == 1 {
				// A process that died between keeping a message and asking for
				// its wake; a no-op unless the agent sleeps.
				if _, err := st.WantWake(ctx, w.AgentID, w.CreatedAt); err != nil {
					s.logger.Printf("agent-wake: agent %d: ask for the wake: %v", w.AgentID, err)
				}
			}
		default:
			starts[w.OwnerID] = append(starts[w.OwnerID], w)
		}
	}
	wanted, err := st.WakesWanted(ctx)
	if err != nil {
		s.logger.Printf("agent-wake: read the wakes asked for: %v", err)
		return
	}
	for i, a := range wanted {
		of(a.ID, a.OwnerID).wanted = &wanted[i]
	}
	for id, x := range work {
		s.wakeWork.start(s.logger, "agent wake", "agent:"+strconv.FormatInt(id, 10), x.owner, func() {
			if x.wanted != nil {
				s.wakeStep(ctx, st, *x.wanted)
			}
			if len(x.messages) > 0 {
				s.deliverWaiting(ctx, id, x.messages)
			}
		})
	}
	for owner, list := range starts {
		s.wakeWork.start(s.logger, "waiting starts", "starts:"+strconv.FormatInt(owner, 10), owner, func() { s.startWaiting(ctx, st, list) })
	}
	s.wakeWork.start(s.logger, "slots cards", "slots", 0, func() { s.closeSlotsCards(ctx, st, busy) })
}

// wakeStep moves one wanted wake on: start it, see it run, or give it up.
func (s *Server) wakeStep(ctx context.Context, st agents.SleepStore, a agents.Agent) {
	octx := s.reapPrincipal(ctx, a.OwnerID)
	recently := func(d time.Duration) bool { return a.WakeTriedAt != nil && s.now().Sub(*a.WakeTriedAt) < d }
	pause := wakeRetryAfter << max(a.WakeTries-1, 0)
	switch {
	case a.Asleep():
		switch {
		case a.WakeTries >= wakeMaxTries:
			s.giveUpWake(octx, st, a)
		case !recently(pause):
			s.startWake(octx, st, a)
		}
		return
	case a.AsleepAt != nil:
		return // being put to sleep now, or interrupted: finishInterruptedSleep
	}
	idx := s.instancesOfWithin(octx, []agents.Agent{a}, agentSleepReadBound)
	if idx == nil {
		return
	}
	switch status := liveStatusIndexed(a, idx); {
	case status == agents.StatusRunning:
		start, over := s.filesBack(octx, st, a)
		if !over {
			return // seen to at the next pass, before anything reaches it
		}
		if ended, err := st.EndWake(octx, a.ID, start); err != nil || !ended {
			s.logger.Printf("agent-wake: agent %d (%s): the wake is not over (started again meanwhile, or %v)", a.ID, a.Name, err)
			return
		}
		s.logger.Printf("agent-wake: agent %d (%s) is awake", a.ID, a.Name)
		s.agentChangedFor(a.OwnerID, a.Name)
		s.kickJobs(a.ID)
	case status == agents.StatusProvisioning && recently(wakeReadyWithin):
		// Coming up.
	case !recently(wakeRetryAfter):
		// Its start failed, never came up, or died with its process before it
		// began: asleep again, for the next try (or the last).
		s.sleepAgain(octx, st, a)
	}
}

// filesBack puts back what a's sleep carried over and says in its chat what did
// not end where it was. start is the start that was for, nil for none; over is
// false while that is not over: no message reaches a then.
//
// 🔴 COUNTED FROM THE FIRST TRY, NOT FROM THE START, which may itself take longer
// than the tries may; and nothing goes on while a try muster stopped waiting for
// may still be writing in the container.
func (s *Server) filesBack(ctx context.Context, st agents.SleepStore, a agents.Agent) (start *time.Time, over bool) {
	// 🔴 ONLY A START HAS ANYTHING TO PUT BACK. A wake that finds its agent running
	// (its sleep was called off) finds its files live: nothing is due.
	due, is, err := st.BeginRestore(ctx, a.ID)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): begin to put its files back: %v", a.ID, a.Name, err)
		return nil, false
	}
	if !is {
		return nil, true
	}
	pod, ok := s.ext.Provisioner.(sleepPods)
	if !ok || !agents.RunsPodSupervisor(a.Kind) {
		return &due.At, true
	}
	switch {
	case due.Trying >= wakeRestoreWithin+podstate.RestoreTimeout:
		s.logger.Printf("agent-wake: agent %d (%s) goes on without its files from outside its workspace", a.ID, a.Name)
		return &due.At, s.sayInChat(ctx, a, wakeKeptText)
	case due.Trying >= wakeRestoreWithin:
		return nil, false
	}
	// A start writes the row just before its container is made, or up to
	// restoreStartSlack after it.
	what := podstate.Restore{Name: due.Name, Age: due.Started + restoreStartSlack, Seen: due.Seen}
	if due.Stale {
		what.Age = podstate.Never
	}
	r, err := pod.RestoreOutside(ctx, a, what)
	if errors.Is(err, podstate.ErrOwnContainer) && due.Started > restoreEndsWithin {
		// No command reaches a pod that is ending (internal/provision/k8s), so this
		// one never ended: a Start came right after the Stop. Its files are live.
		return &due.At, true
	}
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): put its files back: %v", a.ID, a.Name, err)
		return nil, false
	}
	if r.Empty() {
		return &due.At, true
	}
	s.logger.Printf("agent-wake: agent %d (%s): its files from outside its workspace are back (%d archives; %d files beside a newer one; %d archives set aside; %d older ones apart)",
		a.ID, a.Name, r.Archives, r.Beside, r.Aside, len(r.Older))
	var say []string
	if r.Aside > 0 {
		say = append(say, wakeKeptText)
	}
	if r.Beside > 0 {
		say = append(say, wakeBesideText)
	}
	earlier := r.Older
	if i := slices.Index(earlier, podstate.Apart(due.Name)); i >= 0 {
		// The last sleep's own, and why it was not put back.
		why := wakeRefusedFilesText
		if due.Stale {
			why = fmt.Sprintf(wakeStaleText, due.KeptOn.UTC().Format("2 January 2006, 15:04 UTC"))
		}
		say = append(say, why+podstate.KeepDir+"/"+earlier[i]+".")
		earlier = slices.Delete(slices.Clone(earlier), i, i+1)
	}
	if len(earlier) > 0 {
		say = append(say, wakeOlderText+podstate.KeepDir+"/"+strings.Join(earlier, ", "+podstate.KeepDir+"/")+".")
	}
	if !s.sayInChat(ctx, a, say...) {
		return nil, false // the container gives its answer again
	}
	if err := st.NoteRestored(ctx, a.ID, r.Number); err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): record its restore: %v", a.ID, a.Name, err)
	}
	if err := pod.RestoreRecorded(ctx, a); err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): %v", a.ID, a.Name, err)
		// The files went to a container that is gone: the one there now is next.
		// Any other failure leaves an answer that is not said again (Seen).
		return &due.At, !errors.Is(err, podstate.ErrOtherContainer)
	}
	return &due.At, true
}

// sayInChat writes texts, muster's words, in a's latest chat, and reports whether
// they are stored.
func (s *Server) sayInChat(ctx context.Context, a agents.Agent, texts ...string) bool {
	if len(texts) == 0 {
		return true
	}
	sess, err := s.latestSessionFor(ctx, a, true)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d: open its chat: %v", a.ID, err)
		return false
	}
	var parts []agents.TurnPart
	for _, t := range texts {
		parts = append(parts, agents.TurnPart{Kind: "text", Content: t})
	}
	return s.persistTurn(ctx, a, sess, parts) > 0
}

// startWake starts sleeping agent a: its slot, then the ordinary Start.
func (s *Server) startWake(ctx context.Context, st agents.SleepStore, a agents.Agent) {
	// The provisioner barrier (provisioner_seam_test.go).
	if s.ext.Provisioner == nil {
		return
	}
	claim := agentWakeClaimPrefix + randomHex(6)
	if won, err := s.ext.Agents.ClaimKickoff(ctx, a.ID, claim, agentSleepClaimTTL); err != nil || !won {
		return
	}
	defer s.releaseSleepClaim(ctx, a.ID, claim)
	taken, full, err := s.takeWakeSlot(ctx, st, a)
	switch {
	case err != nil:
		s.logger.Printf("agent-wake: agent %d (%s): take a slot: %v", a.ID, a.Name, err)
		return
	case full != nil:
		s.tellSlotsBusy(ctx, *full)
		return
	case !taken:
		return
	}
	if err := st.NoteWakeTry(ctx, a.ID); err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): count the try: %v", a.ID, a.Name, err)
	}
	started, err := s.startWanted(ctx, a.ID)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): start: %v", a.ID, a.Name, err)
	} else if started {
		s.logger.Printf("agent-wake: agent %d (%s) of user %d is starting", a.ID, a.Name, a.OwnerID)
		s.outcomeRestarted(ctx, a.ID)
	}
	s.agentChangedFor(a.OwnerID, a.Name)
}

// startWanted starts agent id while its wake is still wanted, and reports
// whether it did. 🔴 A PERSON'S STOP THAT MEETS IT WINS: read before the start,
// under the provisioner's lifecycle lock where it has one, and again after it.
func (s *Server) startWanted(ctx context.Context, id int64) (bool, error) {
	// The provisioner barrier (provisioner_seam_test.go).
	if s.ext.Provisioner == nil {
		return false, nil
	}
	ctx = context.WithoutCancel(ctx)
	var before *time.Time // MarkStopped's stamp as this start began
	wanted := func() (bool, error) {
		a, err := s.ext.Agents.Get(ctx, id)
		before = a.KeptAt
		return err == nil && a.Waking() && a.Status != agents.StatusStopped, err
	}
	var err error
	if p, ok := s.ext.Provisioner.(interface {
		StartIfLive(ctx context.Context, id int64, live func() (bool, error)) (bool, error)
	}); ok {
		var did bool
		if did, err = p.StartIfLive(ctx, id, wanted); !did {
			return false, err
		}
	} else {
		var ok bool
		if ok, err = wanted(); !ok {
			return false, err
		}
		err = s.ext.Provisioner.Start(ctx, id)
	}
	if err != nil {
		return false, err
	}
	if a, err := s.ext.Agents.Get(ctx, id); err == nil && (!a.Waking() || a.KeptAt != nil && (before == nil || !a.KeptAt.Equal(*before))) {
		return false, s.stopByPerson(ctx, id, func() error { return s.ext.Provisioner.Stop(ctx, id) })
	}
	return true, nil
}

// wakeSlots is the chief ledger's half of a wake (plugins.PGStore.ReserveWake).
type wakeSlots interface {
	ReserveWake(ctx context.Context, agentID int64) (taken bool, full *plugins.ChiefBudget, err error)
}

// takeWakeSlot moves a to `provisioning`, making room when it needs a slot and
// none is free; full is the budget when there is still none.
func (s *Server) takeWakeSlot(ctx context.Context, st agents.SleepStore, a agents.Agent) (taken bool, full *plugins.ChiefBudget, err error) {
	slots, ok := s.ext.ChiefDispatch.(wakeSlots)
	if !ok {
		taken, err = st.BeginWake(ctx, a.ID)
		return taken, nil, err
	}
	err = s.withRoom(ctx, a.OwnerID, func() (*plugins.ChiefBudget, error) {
		var err error
		taken, full, err = slots.ReserveWake(ctx, a.ID)
		if err == nil && full != nil {
			err = plugins.ErrChiefLiveCap
		}
		return full, err
	})
	if errors.Is(err, plugins.ErrChiefLiveCap) {
		err = nil
	}
	return taken, full, err
}

// sleepAgain puts a wake's failed start back to asleep, its instance down, so
// it holds no slot between tries.
func (s *Server) sleepAgain(ctx context.Context, st agents.SleepStore, a agents.Agent) {
	// The provisioner barrier (provisioner_seam_test.go).
	if s.ext.Provisioner == nil {
		return
	}
	claim := agentWakeClaimPrefix + randomHex(6)
	if won, err := s.ext.Agents.ClaimKickoff(ctx, a.ID, claim, agentSleepClaimTTL); err != nil || !won {
		return // its start is still running
	}
	defer s.releaseSleepClaim(ctx, a.ID, claim)
	if ok, err := st.SleepAgain(ctx, a); err != nil || !ok {
		return
	}
	if err := s.ext.Provisioner.Stop(context.WithoutCancel(ctx), a.ID); err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): stop a start that failed: %v", a.ID, a.Name, err)
		return
	}
	s.logger.Printf("agent-wake: agent %d (%s) did not come up (try %d)", a.ID, a.Name, a.WakeTries)
	s.agentChangedFor(a.OwnerID, a.Name)
}

// giveUpWake ends a wake that would not come up: the agent stays asleep, and each
// message that waited for it is said, where its reply would be, not to have been
// delivered. The answer or the job that asked for it does not ask again
// (WantWake); a new message, or Wake, does.
//
// 🔴 ONLY A MESSAGE A PERSON TYPED IS WORTH A PUSH, and one for all of them. A
// wake asked for by the chief, a job or an answer is told to the chief: slots and
// sleep are not the owner's to manage.
func (s *Server) giveUpWake(ctx context.Context, st agents.SleepStore, a agents.Agent) {
	list, err := st.WaitingWakes(ctx)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): read what waits for it: %v", a.ID, a.Name, err)
		return
	}
	if won, err := st.GiveUpWake(ctx, a.ID); err != nil || !won {
		return
	}
	typed := false
	for _, w := range list {
		if w.Kind == agents.WaitingMessage && w.AgentID == a.ID && s.failWaiting(ctx, st, a, w, wakeGaveUpText) {
			msg, err := s.waitingMessage(ctx, w)
			typed = typed || err == nil && msg.TypedBy > 0
		}
	}
	if chief, ok := s.startedBy(ctx, a); ok {
		if err := s.writeChiefNote(ctx, chief, fmt.Sprintf("[muster] Agent %s (%q, id %d) is asleep and could not be woken up: it did not start %d times "+
			"in a row. What was sent to it did not arrive. A new message tries again.", a.Name, s.agentLabel(ctx, a), a.ID, a.WakeTries)); err != nil {
			s.logger.Printf("agent-wake: agent %d: tell its chief: %v", a.ID, err)
		}
	}
	if typed {
		s.pushOutcome(ctx, a, agentoutcome.Failed, "did not get your message", "It is asleep and could not be woken up. Open it and send the message again.")
	}
	s.logger.Printf("agent-wake: agent %d (%s) did not come up after %d tries; given up", a.ID, a.Name, a.WakeTries)
	s.agentChangedFor(a.OwnerID, a.Name)
}

// failWaiting settles message w as not delivered and says so in its chat. ctx
// acts as a's owner.
func (s *Server) failWaiting(ctx context.Context, st agents.SleepStore, a agents.Agent, w agents.Waiting, why string) (ended bool) {
	if ended, err := st.FinishWaiting(ctx, w.ID, false, why); err != nil || !ended {
		return false // settled elsewhere, which said it
	}
	msg, err := s.waitingMessage(ctx, w)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d: read message %d: %v", a.ID, w.MessageID, err)
		return true
	}
	s.persistTurn(ctx, a, agents.ChatSession{ID: msg.SessionID, AgentID: a.ID}, turnFailedParts(errors.New(why)))
	return true
}

func (s *Server) waitingMessage(ctx context.Context, w agents.Waiting) (agents.ChatMessage, error) {
	rd, ok := s.ext.Agents.(ownerTurnStore)
	if !ok {
		return agents.ChatMessage{}, errors.New("this store reads no single message")
	}
	msg, err := rd.ChatMessage(ctx, w.MessageID)
	if err == nil && msg.AgentID != w.AgentID {
		err = errors.New("the message is another agent's")
	}
	return msg, err
}

// turnCount is how many turns of each agent are under way: its chats are
// delivered to side by side, and one that ends is not the last.
type turnCount struct {
	mu sync.Mutex
	n  map[int64]int
}

// begin counts one more for agent id, until the function it returns is called.
func (c *turnCount) begin(id int64) (end func()) {
	c.add(id, 1)
	return func() { c.add(id, -1) }
}

func (c *turnCount) add(id int64, d int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[int64]int{}
	}
	if c.n[id] += d; c.n[id] == 0 {
		delete(c.n, id)
	}
}

func (c *turnCount) any(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[id] > 0
}

// agentSet is the chats whose waiting messages this process is delivering.
type agentSet struct {
	mu sync.Mutex
	m  map[int64]bool
	wg sync.WaitGroup
}

func (l *agentSet) enter(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m[id] {
		return false
	}
	if l.m == nil {
		l.m = map[int64]bool{}
	}
	l.m[id] = true
	l.wg.Add(1)
	return true
}

func (l *agentSet) leave(id int64) {
	l.mu.Lock()
	delete(l.m, id)
	l.mu.Unlock()
	l.wg.Done()
}

// WaitForWakeDeliveries waits for every waiting message this process is
// handing over (shutdown, tests).
func (s *Server) WaitForWakeDeliveries() {
	s.wakeWork.wg.Wait()
	s.wakeDeliveries.wg.Wait()
	s.roomGroup.Wait()
}

// deliverWaiting hands agent id its waiting messages, oldest first in each chat,
// once it runs: in the background, one delivery per chat.
func (s *Server) deliverWaiting(ctx context.Context, id int64, list []agents.Waiting) {
	st := s.sleepStore()
	octx := s.attentionPrincipal(context.WithoutCancel(ctx), list[0].OwnerID)
	a, err := s.ext.Agents.Get(octx, id)
	if err != nil || a.OwnerID != list[0].OwnerID {
		return // deleted: its rows go with it
	}
	chats, order := map[int64][]agents.Waiting{}, []int64(nil)
	for _, w := range list {
		if chats[w.SessionID] == nil {
			order = append(order, w.SessionID)
		}
		chats[w.SessionID] = append(chats[w.SessionID], w)
	}
	// A message handed over by a process that never said how it went, for longer
	// than a turn can last, may have arrived: it is not sent again. Until then
	// its chat waits for it.
	for sid, ws := range chats {
		if w := ws[0]; w.Sending {
			if w.ClaimedAt == nil || s.now().Sub(*w.ClaimedAt) <= agentTurnBudget(a.Kind)+2*time.Minute {
				delete(chats, sid)
				continue
			}
			s.failWaiting(octx, st, a, w, wakeLostText)
			chats[sid] = ws[1:]
		}
	}
	switch {
	case a.AwaitsWake():
		return
	case a.Status == agents.StatusStopped, a.Status == agents.StatusError:
		// A person stopped it meanwhile, or it failed once it was up: nothing
		// would send these any more, and they would keep it from ever sleeping.
		why := wakeStoppedText
		if a.Status == agents.StatusError {
			why = wakeFailedText
		}
		for _, ws := range chats {
			for _, w := range ws {
				s.failWaiting(octx, st, a, w, why)
			}
		}
		return
	case s.ext.Gateway == nil || agents.KickoffOwed(a) || !agentCanBeSent(s.liveStatus(octx, a)):
		return // not up yet, or its first turn goes first
	}
	for _, sid := range order {
		ws := chats[sid]
		if len(ws) == 0 || !s.wakeDeliveries.enter(sid) {
			continue
		}
		safeGoThen(s.logger, "agent wake delivery", func() {
			for i, w := range ws {
				if !s.deliverOne(octx, st, a, w) || i+1 < len(ws) && s.waitsAgain(octx, a.ID) {
					return
				}
			}
		}, func() { s.wakeDeliveries.leave(sid) })
	}
}

// waitsAgain reports whether agent id is being woken again since its chat's last
// message: it was moved to a new container (keepOverMove). An agent that cannot
// be read is asked at the next pass.
func (s *Server) waitsAgain(ctx context.Context, id int64) bool {
	a, err := s.ext.Agents.Get(ctx, id)
	return err != nil || a.AwaitsWake()
}

// sendRefusedForGood reports whether err, a send that provably reached no one,
// would come out the same if it were made again (agentgateway.Unsent's reasons).
// An agent that could not be looked up is not among them: that is as often a
// database or a cluster that did not answer for a moment.
func sendRefusedForGood(err error) bool {
	switch agentgateway.Unsent(err) {
	case agentgateway.UnsentRejected, agentgateway.UnsentUnauthorized:
		return true
	}
	return false
}

// deliverOne is one waiting message's turn; false when it still waits, and its
// chat with it.
func (s *Server) deliverOne(ctx context.Context, st agents.SleepStore, a agents.Agent, w agents.Waiting) bool {
	now := s.now()
	if w.Tries >= wakeMaxSends || w.FirstTry != nil && now.Sub(*w.FirstTry) > wakeSendWithin {
		s.failWaiting(ctx, st, a, w, wakeTooLongText)
		return true
	}
	if w.ClaimedAt != nil && now.Sub(*w.ClaimedAt) < min(time.Duration(w.Tries)*wakeSendAgain, wakeSendPause) {
		return false
	}
	if won, err := st.ClaimWaiting(ctx, w.ID); err != nil || !won {
		return false
	}
	giveBack := func() bool {
		if err := st.ReturnWaiting(ctx, w.ID); err != nil {
			s.logger.Printf("agent-wake: agent %d: return message %d to the queue: %v", a.ID, w.MessageID, err)
		}
		return false
	}
	msg, err := s.waitingMessage(ctx, w)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d: read message %d: %v", a.ID, w.MessageID, err)
		return giveBack()
	}
	sess, err := s.ext.Agents.GetSession(ctx, msg.SessionID)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d: read the chat of message %d: %v", a.ID, w.MessageID, err)
		return giveBack()
	}
	if !s.turns.enter(a.ID) {
		return giveBack()
	}
	defer s.turns.leave(a.ID)
	// 🔴 AS THE PERSON WHO WROTE IT: on a team's agent their role is read again
	// before it is sent (turnActingContext), as for any message that waited.
	turnCtx := ctx
	if w.SenderID > 0 && w.SenderID != a.OwnerID {
		turnCtx = s.attentionPrincipal(ctx, w.SenderID)
	}
	turnCtx, cancel := context.WithTimeout(turnCtx, agentTurnBudget(a.Kind))
	defer cancel()
	outer := turnCtx
	turnCtx = agents.WithTurnAccepted(withStoredInput(turnCtx, msg), func(acc agents.TurnAcceptance) {
		if _, err := st.FinishWaiting(ctx, w.ID, true, ""); err != nil {
			s.logger.Printf("agent-wake: agent %d: record message %d as delivered: %v", a.ID, w.MessageID, err)
		}
		agents.MarkTurnAccepted(outer, acc)
	})
	defer s.countSessionTurn(a, sess.SessionKey)()
	defer s.wokenTurns.begin(a.ID)()
	// notTyped: a message that waited is no turn its owner is typing now, so it
	// marks none (markOwnerTurn). Who typed it stands on its row.
	parts, err := s.runEnteredTurn(turnCtx, a, sess, s.teamTurnHeader(turnCtx, a, msg.TypedBy)+msg.Content, notTyped, nil, nil)
	switch {
	case sendRefusedForGood(err):
		// 🔴 SETTLED, NEVER SENT AGAIN: it would be refused at every pass, and
		// hold back every later message of its chat.
		s.logger.Printf("agent-wake: agent %d (%s) refused message %d: %v", a.ID, a.Name, w.MessageID, err)
		s.failWaiting(ctx, st, a, w, wakeRefusedText)
		return true
	case agentgateway.Unsent(err) != "" || errors.Is(err, ErrAgentBeingReplaced):
		return giveBack()
	case s.goesToNewAccount(turnCtx, a, err):
		s.logger.Printf("agent-wake: agent %d (%s): message %d goes to its new Claude account: %v", a.ID, a.Name, w.MessageID, err)
		giveBack()
		// Taken by the old container, it was settled as delivered: it waits anew.
		w.Payload = nil
		if _, err := st.EnqueueWake(ctx, w); err != nil {
			s.logger.Printf("agent-wake: agent %d: queue message %d again: %v", a.ID, w.MessageID, err)
			break
		}
		return false
	}
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): the turn of a message that waited failed: %v", a.ID, a.Name, err)
		parts = turnFailedParts(err)
	}
	s.persistTurn(ctx, a, sess, parts)
	if _, err := st.FinishWaiting(ctx, w.ID, true, ""); err != nil {
		s.logger.Printf("agent-wake: agent %d: record message %d as delivered: %v", a.ID, w.MessageID, err)
	}
	return true
}

type storedInputKey struct{}

// waitedInput is the turn of a message that waited: its chat row, and whether
// the turn has called a tool.
type waitedInput struct {
	msg   agents.ChatMessage
	acted atomic.Bool
}

// withStoredInput marks ctx's turn as the turn of msg, whose chat row is
// already stored: runEnteredTurn stores no second one.
func withStoredInput(ctx context.Context, msg agents.ChatMessage) context.Context {
	return context.WithValue(ctx, storedInputKey{}, &waitedInput{msg: msg})
}

func waitedInputOf(ctx context.Context) *waitedInput {
	in, _ := ctx.Value(storedInputKey{}).(*waitedInput)
	return in
}

// goesToNewAccount reports whether err, the end of a's turn in ctx, is only its
// Claude account's (signed out, or at its limit), and a was moved to another one
// for it: a message that waited is then sent again there, and the turn is no
// failure of the agent's. Not one that already called a tool.
//
// 🔴 AN AGENT ASLEEP FOR WEEKS OFTEN WAKES ON AN ACCOUNT THAT ENDED MEANWHILE, and
// nobody is at its chat to send the message twice.
func (s *Server) goesToNewAccount(ctx context.Context, a agents.Agent, err error) bool {
	in := waitedInputOf(ctx)
	var rt *agents.RuntimeError
	if in == nil || in.acted.Load() || s.ext.AccountFailover == nil || !errors.As(err, &rt) ||
		ccpool.AccountFailure(rt.Type, rt.UsageLimit, rt.Status) == "" {
		return false
	}
	r, ok := s.ext.AccountFailover.Rebinding(a.ID)
	return ok && r.Moved && r.From == a.CCAccount && r.To != "" && r.To != a.CCAccount
}

// keepOverMove carries the files of a, which a message has just woken, over the
// new container an account's failure gives it: it runs before that one is made.
// What cannot be kept is lost with the container, as at any other move.
func (s *Server) keepOverMove(ctx context.Context, a agents.Agent) {
	pod, ok := s.ext.Provisioner.(sleepPods)
	st := s.sleepStore()
	if !ok || st == nil || !s.wokenTurns.any(a.ID) {
		return
	}
	octx := s.attentionPrincipal(context.WithoutCancel(ctx), a.OwnerID)
	kept, err := pod.KeepOutside(octx, a)
	if err == nil && kept.Name != "" {
		err = st.MarkMoved(octx, a.ID, kept.Name)
	}
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): its files are not carried to its new account's container: %v", a.ID, a.Name, err)
	}
}

// storedInput is ctx's turn's stored row, if it has one.
func storedInput(ctx context.Context) (agents.ChatMessage, bool) {
	if in := waitedInputOf(ctx); in != nil {
		return in.msg, true
	}
	return agents.ChatMessage{}, false
}

// waitingPayload decodes a waiting start's payload.
func waitingPayload[T any](w agents.Waiting) (T, error) {
	var v T
	err := json.Unmarshal(w.Payload, &v)
	return v, err
}

// asOwner is ctx acting as owner for a start that waited.
func (s *Server) asOwner(ctx context.Context, owner int64) (context.Context, bool) {
	octx := s.attentionPrincipal(ctx, owner)
	p, ok := authz.From(octx)
	return octx, ok && !p.RoleUncertain
}
