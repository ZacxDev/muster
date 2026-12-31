package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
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
//     write, given back only when the runtime provably took nothing
//     (agentgateway.Unsent), and settled the moment the runtime takes it. A
//     process that dies in between leaves it `sending`; it is then said in the
//     chat that it may not have arrived, and never sent again.
//   - IN ORDER: a message waits behind an older one to the same agent
//     (NoteMessage), whatever door either came by.
//   - A wake takes a slot like a start (plugins.ReserveWake), making room as a
//     start does; with every slot working it waits, and is tried again by
//     itself. The same queue holds the STARTS that wait for a slot
//     (agent_start_queue.go).
// ---------------------------------------------------------------------------

const (
	// AgentWakeInterval is how often what waits is looked at, besides at once
	// when something is queued.
	AgentWakeInterval = 10 * time.Second
	// wakeRetryAfter is the least time between two starts of one wake, and
	// wakeMaxTries how many may fail before it is given up.
	wakeRetryAfter = time.Minute
	wakeMaxTries   = 5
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
	wakeLostText      = "muster restarted while handing this over, so it may not have arrived. Look at the agent's next reply before you send it again."
)

// nudgeWake asks the loop to look now.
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
	awake, err := st.NoteMessage(octx, a.ID)
	if err != nil {
		return false, err
	}
	if awake {
		return false, nil
	}
	msg, err := s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: a.ID, SessionID: session.ID, Role: "user",
		Content: text, TypedBy: typedBy})
	if err != nil {
		return true, err
	}
	sender := a.OwnerID
	if typedBy > 0 {
		sender = typedBy
	}
	if _, err := st.EnqueueWake(octx, agents.Waiting{OwnerID: a.OwnerID, Kind: agents.WaitingMessage, AgentID: a.ID,
		MessageID: msg.ID, SenderID: sender, Dedupe: "message:" + strconv.FormatInt(msg.ID, 10)}); err != nil {
		if derr := s.ext.Agents.DeleteChatMessage(context.WithoutCancel(ctx), a.ID, msg.ID); derr != nil {
			s.logger.Printf("agent-wake: agent %d: take back the row of a message that could not be kept: %v", a.ID, derr)
		}
		return true, err
	}
	s.wantWake(octx, a)
	s.broadcastTo(a.OwnerID, EventChatReply, a.Name)
	return true, nil
}

// wantWake asks for a to be started if it sleeps. ctx acts as its owner.
func (s *Server) wantWake(ctx context.Context, a agents.Agent) bool {
	st := s.sleepStore()
	if st == nil {
		return false
	}
	ok, err := st.WantWake(ctx, a.ID)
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
	if !a.AwaitsWake() || !a.Waking() && !s.wantWake(ctx, a) {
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
// that wait for a slot.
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
	messages, starts := map[int64][]agents.Waiting{}, []agents.Waiting(nil)
	for _, w := range waiting {
		if w.Kind != agents.WaitingMessage {
			starts = append(starts, w)
			continue
		}
		messages[w.AgentID] = append(messages[w.AgentID], w)
		// A process that died between keeping a message and asking for its
		// wake; a no-op unless the agent sleeps.
		if len(messages[w.AgentID]) == 1 {
			if _, err := st.WantWake(ctx, w.AgentID); err != nil {
				s.logger.Printf("agent-wake: agent %d: ask for the wake: %v", w.AgentID, err)
			}
		}
	}
	wanted, err := st.WakesWanted(ctx)
	if err != nil {
		s.logger.Printf("agent-wake: read the wakes asked for: %v", err)
		return
	}
	for _, a := range wanted {
		s.wakeStep(ctx, st, a)
	}
	for id, list := range messages {
		s.deliverWaiting(ctx, id, list)
	}
	s.startWaiting(ctx, st, starts)
	s.closeSlotsCards(ctx, st)
}

// wakeStep moves one wanted wake on: start it, see it run, or give it up.
func (s *Server) wakeStep(ctx context.Context, st agents.SleepStore, a agents.Agent) {
	octx := s.reapPrincipal(ctx, a.OwnerID)
	recently := func(d time.Duration) bool { return a.WakeTriedAt != nil && s.now().Sub(*a.WakeTriedAt) < d }
	switch {
	case a.Asleep():
		switch {
		case a.WakeTries >= wakeMaxTries:
			s.giveUpWake(octx, st, a)
		case !recently(wakeRetryAfter):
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
		if err := st.EndWake(octx, a.ID); err != nil {
			s.logger.Printf("agent-wake: agent %d (%s): end the wake: %v", a.ID, a.Name, err)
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
	if err := s.ext.Provisioner.Start(context.WithoutCancel(ctx), a.ID); err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): start: %v", a.ID, a.Name, err)
	} else {
		s.logger.Printf("agent-wake: agent %d (%s) of user %d is starting", a.ID, a.Name, a.OwnerID)
		s.outcomeRestarted(ctx, a.ID)
	}
	s.agentChangedFor(a.OwnerID, a.Name)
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

// giveUpWake ends a wake that would not come up: the agent stays asleep, and
// each message that waited for it is said, where its reply would be, not to
// have been delivered.
func (s *Server) giveUpWake(ctx context.Context, st agents.SleepStore, a agents.Agent) {
	list, err := st.WaitingWakes(ctx)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): read what waits for it: %v", a.ID, a.Name, err)
		return
	}
	for _, w := range list {
		if w.Kind == agents.WaitingMessage && w.AgentID == a.ID {
			s.failWaiting(ctx, st, a, w, wakeGaveUpText)
		}
	}
	if err := st.EndWake(ctx, a.ID); err != nil {
		s.logger.Printf("agent-wake: agent %d (%s): give the wake up: %v", a.ID, a.Name, err)
		return
	}
	s.logger.Printf("agent-wake: agent %d (%s) did not come up after %d tries; given up", a.ID, a.Name, a.WakeTries)
	s.agentChangedFor(a.OwnerID, a.Name)
}

// failWaiting settles message w as not delivered and says so in its chat. ctx
// acts as a's owner.
func (s *Server) failWaiting(ctx context.Context, st agents.SleepStore, a agents.Agent, w agents.Waiting, why string) {
	if ended, err := st.FinishWaiting(ctx, w.ID, false, why); err != nil || !ended {
		return // settled elsewhere, which said it
	}
	msg, err := s.waitingMessage(ctx, w)
	if err != nil {
		s.logger.Printf("agent-wake: agent %d: read message %d: %v", a.ID, w.MessageID, err)
		return
	}
	s.persistTurn(ctx, a, agents.ChatSession{ID: msg.SessionID, AgentID: a.ID}, turnFailedParts(errors.New(why)))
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

// agentSet is the agents whose waiting messages this process is delivering.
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
func (s *Server) WaitForWakeDeliveries() { s.wakeDeliveries.wg.Wait() }

// deliverWaiting hands agent id its waiting messages, oldest first, once it
// runs; in the background, one delivery per agent.
func (s *Server) deliverWaiting(ctx context.Context, id int64, list []agents.Waiting) {
	st := s.sleepStore()
	octx := s.attentionPrincipal(context.WithoutCancel(ctx), list[0].OwnerID)
	a, err := s.ext.Agents.Get(octx, id)
	if err != nil || a.OwnerID != list[0].OwnerID {
		return // deleted: its rows go with it
	}
	if w := list[0]; w.Sending {
		// Handed over by a process that never said how it went, for longer than
		// a turn can last: it may have arrived, so it is not sent again.
		if w.ClaimedAt != nil && s.now().Sub(*w.ClaimedAt) > agentTurnBudget(a.Kind)+2*time.Minute {
			s.failWaiting(octx, st, a, w, wakeLostText)
			s.nudgeWake()
		}
		return // in order: nothing passes a message still being handed over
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
		for _, w := range list {
			s.failWaiting(octx, st, a, w, why)
		}
		return
	case s.ext.Gateway == nil || agents.KickoffOwed(a) || !agentCanBeSent(s.liveStatus(octx, a)):
		return // not up yet, or its first turn goes first
	}
	if !s.wakeDeliveries.enter(id) {
		return
	}
	safeGo(s.logger, "agent wake delivery", func() {
		defer s.wakeDeliveries.leave(id)
		for _, w := range list {
			if !s.deliverOne(octx, st, a, w) {
				return
			}
		}
	})
}

// deliverOne is one waiting message's turn; false when it still waits.
func (s *Server) deliverOne(ctx context.Context, st agents.SleepStore, a agents.Agent, w agents.Waiting) bool {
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
	// notTyped: a message that waited is no turn its owner is typing now, so it
	// marks none (markOwnerTurn). Who typed it stands on its row.
	parts, err := s.runEnteredTurn(turnCtx, a, sess, s.teamTurnHeader(turnCtx, a, msg.TypedBy)+msg.Content, notTyped, nil, nil)
	if agentgateway.Unsent(err) != "" || errors.Is(err, ErrAgentBeingReplaced) {
		return giveBack()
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

// withStoredInput marks ctx's turn as the turn of msg, whose chat row is
// already stored: runEnteredTurn stores no second one.
func withStoredInput(ctx context.Context, msg agents.ChatMessage) context.Context {
	return context.WithValue(ctx, storedInputKey{}, msg)
}

// storedInput is ctx's turn's stored row, if it has one.
func storedInput(ctx context.Context) (agents.ChatMessage, bool) {
	m, ok := ctx.Value(storedInputKey{}).(agents.ChatMessage)
	return m, ok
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
