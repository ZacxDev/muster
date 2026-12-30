package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// A START THAT FOUND EVERY SLOT WORKING WAITS, AND STARTS BY ITSELF (owner
// decision; docs/chief.md "Caps").
//
// The chief's agent_dispatch, and a plugin's auto-start, that were refused for
// the live cap ALONE — after an idle agent was looked for and put to sleep
// (withRoom), and none could be — are kept in agent_wake_queue with the call
// itself, and called again, the same call through the same door, when a slot is
// free. The owner is told once (the slots card), the chief when it went ahead.
//
// 🔴 EVERY CHECK RUNS AGAIN ON THE RETRY: the task, its gate, the repository,
// the caps, a card's hold. ONE THING IS CARRIED: the owner's typed message (or
// chained answer) that authorised the start, because the turn it was typed in
// is over. It is carried only from a call whose say-so was VERIFIED under the
// reservation's lock (dispatchTurnFor, ownerTurnFor's rules), it authorises
// that one stored call and nothing else, and its typer must still speak for the
// chief's owner and not have signed out everywhere since (carriedSaySo).
//
// 🔴 NEVER TWICE. The call's own idempotence is the guard: a task takes one
// start, and a start with no task has a request_key, which replays. So a retry
// cut off by a crash is simply made again.
// ---------------------------------------------------------------------------

// startWaitsFor is how long a start waits before it is given up, and the chief
// told so: past it, it is no longer what the owner just asked for.
const startWaitsFor = 24 * time.Hour

// slotsCardStays is the least time a slots card stays up once raised: its owner
// may be reading it, or stopping agents from it, when the first slot frees.
const slotsCardStays = 10 * time.Minute

// waitingDispatch is a waiting agent_dispatch: the call, and what it rests on.
type waitingDispatch struct {
	In agentDispatchIn `json:"in"`
	// OwnerMessage and Ask are the verified say-so (saySo), 0 for a start that
	// needed none or was approved on a card.
	OwnerMessage int64 `json:"owner_message,omitempty"`
	Ask          int64 `json:"ask,omitempty"`
	// CardOnly: the chief asks before it acts (ownersCardOnly).
	CardOnly bool `json:"card_only,omitempty"`
}

// waitingAutostart is a waiting auto-start.
type waitingAutostart struct {
	Plugin         int64 `json:"plugin"`
	Task           int64 `json:"task"`
	RoutesAssigned bool  `json:"routes_assigned,omitempty"`
}

// startRetry marks ctx as the retry of a waiting start.
type startRetry struct {
	// so is the carried say-so; its msg.ID is 0 when there is none.
	so saySo
	// full is set when the retry was refused for the live cap again.
	full bool
}

type startRetryKey struct{}

func startRetryOf(ctx context.Context) *startRetry {
	r, _ := ctx.Value(startRetryKey{}).(*startRetry)
	return r
}

// startNext is what the chief reads when its start waits.
const startNext = "Every agent your owner may have at once is working right now, so this start waits. muster starts it by itself as soon as " +
	"one of them finishes, and tells you here. Do not call again for it, and do not ask your owner to do anything: tell them, in one line, " +
	"that it starts when an agent is free."

// startWaits is the answer of an agent_dispatch refused for the live cap on b:
// the start is kept, the owner told once. in is the call AS IT CAME; so its
// verified say-so (zero for none).
func (s *Server) startWaits(ctx context.Context, chief agents.Agent, in agentDispatchIn, so saySo, b *plugins.ChiefBudget) string {
	if r := startRetryOf(ctx); r != nil {
		r.full = true
		return dispatchRefusal(chiefDispatchLiveCap, b)
	}
	st := s.sleepStore()
	// A hand-off muster itself runs carries its authority on ctx, which cannot
	// be kept: its officer's own sweep tries it again.
	if _, handoff := handoffOriginOf(ctx); st == nil || handoff {
		return s.liveCapRefusal(ctx, chiefDispatchLiveCap, b)
	}
	owner := agentOwnerID(chief)
	call := waitingDispatch{In: in, OwnerMessage: so.msg.ID, Ask: so.ask.ID, CardOnly: ownersCardOnly(ctx)}
	payload, err := json.Marshal(call)
	if err == nil {
		key, _ := json.Marshal(in)
		_, err = st.EnqueueWake(context.WithoutCancel(ctx), agents.Waiting{OwnerID: owner, Kind: agents.WaitingDispatch, AgentID: chief.ID,
			Payload: payload, Dedupe: "dispatch:" + sha256Hex(string(key))})
	}
	if err != nil {
		s.logger.Printf("agent_dispatch: keep a start that must wait: %v", err)
		return s.liveCapRefusal(ctx, chiefDispatchLiveCap, b)
	}
	if n, ok := s.ownersTaskIf(ctx, chief, in.TaskID > 0, in.TaskID); ok && in.TaskID > 0 {
		s.recordTaskRouted(ctx, n, agentDispatchTool)
	}
	s.logger.Printf("agent_dispatch: a start for user %d waits for a free slot", owner)
	out := map[string]any{"waiting": true, "next": startNext}
	if b != nil {
		out["budget"] = b
		if id := s.tellSlotsBusy(ctx, *b); id > 0 {
			out["slots_card"] = id
		}
	}
	return toolJSON(out)
}

// carriedSaySo is the say-so ctx's retried start carries, checked again.
func (s *Server) carriedSaySo(ctx context.Context, chief agents.Agent) (so saySo, carried bool, why string) {
	r := startRetryOf(ctx)
	if r == nil || r.so.msg.ID <= 0 {
		return saySo{}, false, ""
	}
	if ownersCardOnly(ctx) {
		return saySo{}, true, chiefReleaseCardOnly
	}
	if !s.typerSpeaksForOwner(ctx, chief, r.so.msg.TypedBy, false) {
		return saySo{}, true, chiefReleaseNotOwnersTurn
	}
	if why := s.typerSignedOutSince(ctx, r.so.msg.TypedBy, r.so.msg); why != "" {
		return saySo{}, true, why
	}
	return r.so, true, ""
}

// startWaiting tries the starts that wait, oldest first, one owner at a time:
// an owner with no free slot, and no idle agent to put to sleep, is left for
// the next pass.
func (s *Server) startWaiting(ctx context.Context, st agents.SleepStore, list []agents.Waiting) {
	full := map[int64]bool{}
	for _, w := range list {
		octx, ok := s.asOwner(context.WithoutCancel(ctx), w.OwnerID)
		if !ok || full[w.OwnerID] {
			continue
		}
		if s.now().Sub(w.CreatedAt) > startWaitsFor {
			s.endWaitingStart(octx, st, w, false, "it waited a day for a free slot, so it was dropped")
			continue
		}
		if w.Sending && (w.ClaimedAt == nil || s.now().Sub(*w.ClaimedAt) < agentSleepClaimTTL) {
			continue // being tried now
		}
		if b := s.roomNow(octx); b == nil || b.LiveFull() {
			full[w.OwnerID] = true
			continue
		}
		if w.Sending {
			if err := st.ReturnWaiting(octx, w.ID); err != nil {
				continue
			}
		}
		if won, err := st.ClaimWaiting(octx, w.ID); err != nil || !won {
			continue
		}
		if s.retryStart(octx, st, w) {
			full[w.OwnerID] = true
			if err := st.ReturnWaiting(octx, w.ID); err != nil {
				s.logger.Printf("agent-wake: return a waiting start %d: %v", w.ID, err)
			}
		}
	}
}

// retryStart makes waiting start w's call again; again true when it was
// refused for the live cap once more. Everything else ends it, and is told.
func (s *Server) retryStart(ctx context.Context, st agents.SleepStore, w agents.Waiting) (again bool) {
	switch w.Kind {
	case agents.WaitingDispatch:
		return s.retryDispatch(ctx, st, w)
	case agents.WaitingAutostart:
		return s.retryAutostart(ctx, st, w)
	}
	return false
}

func (s *Server) retryDispatch(ctx context.Context, st agents.SleepStore, w agents.Waiting) (again bool) {
	call, err := waitingPayload[waitingDispatch](w)
	if err != nil {
		s.endWaitingStart(ctx, st, w, false, "it could not be read back")
		return false
	}
	chief, err := s.ext.Agents.Get(ctx, w.AgentID)
	if err != nil || chief.OwnerID != w.OwnerID || !s.chiefActing(ctx, chief) {
		s.endWaitingStart(ctx, st, w, false, "the chief that asked for it is off")
		return false
	}
	r := &startRetry{}
	if call.OwnerMessage > 0 {
		rd, ok := s.ext.Agents.(ownerTurnStore)
		if !ok {
			return true
		}
		if r.so.msg, err = rd.ChatMessage(ctx, call.OwnerMessage); err != nil || r.so.msg.AgentID != chief.ID {
			s.endWaitingStart(ctx, st, w, false, "your owner's message it rests on is gone")
			return false
		}
		r.so.ask = attention.Ask{ID: call.Ask}
		if call.Ask > 0 && s.ext.Attention != nil {
			if a, err := s.ext.Attention.Get(ctx, call.Ask); err == nil {
				r.so.ask = a
			}
		}
	}
	rctx := context.WithValue(ctx, startRetryKey{}, r)
	if call.CardOnly {
		rctx = withOwnersCardOnly(rctx)
	}
	out := s.toolAgentDispatch(rctx, chief, call.In)
	if r.full {
		return true
	}
	var got struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Error != "" {
		s.endWaitingStart(ctx, st, w, false, firstNonBlank(got.Error, "it was refused"))
		return false
	}
	s.endWaitingStart(ctx, st, w, true, out)
	return false
}

// endWaitingStart settles start w and tells the chief that asked for it what
// became of it: a note in its chat, never a push.
func (s *Server) endWaitingStart(ctx context.Context, st agents.SleepStore, w agents.Waiting, started bool, detail string) {
	if ended, err := st.FinishWaiting(ctx, w.ID, started, detail); err != nil || !ended {
		return
	}
	s.logger.Printf("agent-wake: a start of user %d that waited for a slot: started %v", w.OwnerID, started)
	if w.Kind != agents.WaitingDispatch {
		return
	}
	what := "The start you asked for"
	if call, err := waitingPayload[waitingDispatch](w); err == nil {
		if call.In.TaskID > 0 {
			what += " on task " + strconv.FormatInt(call.In.TaskID, 10)
		} else if call.In.RequestKey != "" {
			what += " (request_key " + call.In.RequestKey + ")"
		}
	}
	note := "[muster] " + what + ", which waited for a free slot, did NOT go ahead: " + detail +
		". Tell your owner in one line, and what you suggest."
	if started {
		note = "[muster] " + what + ", which waited for a free slot, has gone ahead by itself. agent_dispatch answered: " + detail
	}
	chief, err := s.ext.Agents.Get(ctx, w.AgentID)
	if err != nil {
		return
	}
	if err := s.writeChiefNote(ctx, chief, note); err != nil {
		s.logger.Printf("agent-wake: tell the chief about a start that waited: %v", err)
	}
}

// autostartWaits keeps an auto-start of p's task that found every slot
// working; false when it cannot be kept.
func (s *Server) autostartWaits(ctx context.Context, p plugins.Plugin, task int64, req autostartRequest, b *plugins.ChiefBudget) bool {
	st := s.sleepStore()
	if st == nil {
		return false
	}
	payload, err := json.Marshal(waitingAutostart{Plugin: p.ID, Task: task, RoutesAssigned: req.routesAssigned})
	if err == nil {
		_, err = st.EnqueueWake(ctx, agents.Waiting{OwnerID: requestOwner(ctx), Kind: agents.WaitingAutostart, Payload: payload,
			Dedupe: "autostart:" + strconv.FormatInt(task, 10)})
	}
	if err != nil {
		s.logger.Printf("auto-start: task %d: keep a start that must wait: %v", task, err)
		return false
	}
	s.logger.Printf("auto-start: task %d of plugin %d waits for a free slot", task, p.ID)
	if b != nil {
		s.tellSlotsBusy(ctx, *b)
	}
	return true
}

func (s *Server) retryAutostart(ctx context.Context, st agents.SleepStore, w agents.Waiting) (again bool) {
	call, err := waitingPayload[waitingAutostart](w)
	if err != nil || s.ext.Plugins == nil || s.ext.Notes == nil {
		s.endWaitingStart(ctx, st, w, false, "it could not be read back")
		return false
	}
	p, err := s.ext.Plugins.Plugin(ctx, call.Plugin)
	if err != nil || p.RevokedAt != nil {
		s.endWaitingStart(ctx, st, w, false, "its plugin is gone")
		return false
	}
	n, err := s.ext.Notes.Get(ctx, call.Task)
	if err != nil {
		s.endWaitingStart(ctx, st, w, false, "its task is gone")
		return false
	}
	r := &startRetry{}
	started := s.autostartPluginTask(context.WithValue(ctx, startRetryKey{}, r), p, n, autostartRequest{routesAssigned: call.RoutesAssigned})
	if r.full {
		return true
	}
	s.endWaitingStart(ctx, st, w, started, "")
	return false
}

// tellSlotsBusy tells ctx's principal, ONCE while it lasts, that every slot is
// working and something waits: their slots card, raised or refreshed. Its id,
// 0 for none.
func (s *Server) tellSlotsBusy(ctx context.Context, b plugins.ChiefBudget) int64 {
	if !s.chiefSlotsOn() || !b.LiveFull() || b.Lane != "" {
		return 0
	}
	a, _, err := s.raiseChiefSlotsCard(ctx, b)
	if err != nil {
		s.logger.Printf("chief slots: tell user %d: %v", requestOwner(ctx), err)
		return 0
	}
	return a.ID
}

// closeSlotsCards closes every open slots card whose owner has room again and
// nothing waiting: there is nothing left to tell. ctx is System's.
func (s *Server) closeSlotsCards(ctx context.Context, st agents.SleepStore) {
	if !s.chiefSlotsOn() {
		return
	}
	open, err := s.ext.Attention.Open(ctx)
	if err != nil {
		s.logger.Printf("chief slots: read the open cards: %v", err)
		return
	}
	for _, a := range open {
		if !a.ChiefSlots || a.Status != attention.Open || s.now().Sub(a.CreatedAt) < slotsCardStays {
			continue
		}
		octx := s.attentionPrincipal(ctx, a.Owner)
		b := s.chiefBudgetNow(octx)
		if b == nil || b.LiveFull() {
			continue
		}
		waits, err := st.WaitingWakes(octx)
		if err != nil || len(waits) > 0 {
			continue
		}
		if _, err := s.cancelAsk(octx, a.ID); err != nil && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("chief slots: close card %d: %v", a.ID, err)
		}
	}
}
