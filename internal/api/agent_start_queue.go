package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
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
//
// 🔴 A GATE IS NEVER RELEASED BY A CARRIED SAY-SO. A task the chief filed gated
// is released only in the turn its owner says so (verifyGateRelease), today as
// before: such a start does not wait, and a gate put on a task while its start
// waits ends the wait.
//
// Its owner sees what waits, on their chief's page and on the slots card, each
// with Cancel; the chief takes back a start of its own when its owner no longer
// wants it (chief_slots_card's withdraw).
// ---------------------------------------------------------------------------

// startWaitsFor is how long a start waits, from when it was last asked for,
// before it is given up and the chief told so: past it, it is no longer what
// the owner just asked for.
const startWaitsFor = 4 * time.Hour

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
	// full is set when the retry was refused for the live cap again, later when
	// something it rests on could not be read just now: it waits on.
	full, later bool
}

// retryLater is text, a refusal that a read or a reservation that failed just now
// gave. A start that waited waits on; it is what any other call answers.
func retryLater(ctx context.Context, text string) string {
	if r := startRetryOf(ctx); r != nil {
		r.later = true
	}
	return text
}

// isGone reports whether err is a definite "there is none". Any other error is a
// read that failed, after which a start that waits goes on waiting.
func isGone(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, plugins.ErrNotFound) || errors.Is(err, attention.ErrNotFound)
}

type startRetryKey struct{}

func startRetryOf(ctx context.Context) *startRetry {
	r, _ := ctx.Value(startRetryKey{}).(*startRetry)
	return r
}

// startNext is what the chief reads when its start waits.
const startNext = "Every agent your owner may have at once is working right now, so this start waits. muster starts it by itself as soon as " +
	"one of them finishes, and tells you here. Do not call again for it, and do not ask your owner to do anything: tell them, in one line, " +
	"that it starts when an agent is free. If they no longer want it, take it back with chief_slots_card's withdraw. After 4 hours it is dropped."

// startWaits is the answer of an agent_dispatch refused for the live cap on b:
// the start is kept, the owner told once. in is the call AS IT CAME; so its
// verified say-so (zero for none); gated, that the start would release a gate.
func (s *Server) startWaits(ctx context.Context, chief agents.Agent, in agentDispatchIn, so saySo, gated bool, b *plugins.ChiefBudget) string {
	if r := startRetryOf(ctx); r != nil {
		r.full = true
		return dispatchRefusal(chiefDispatchLiveCap, b)
	}
	if gated {
		return s.liveCapRefusal(ctx, chiefDispatchLiveCapGated, b)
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
	s.phoneWorkChanged(owner)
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
		r.later = why == chiefReleaseUnverifiable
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
		if s.now().Sub(w.AskedAt) > startWaitsFor {
			s.endWaitingStart(octx, st, w, false, "it waited 4 hours for a free slot, so it was dropped")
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
		// Its owner is not full for that: the next of their starts asks roomNow.
		if s.retryStart(octx, st, w) {
			if err := st.ReturnWaiting(octx, w.ID); err != nil {
				s.logger.Printf("agent-wake: return a waiting start %d: %v", w.ID, err)
			}
		}
	}
}

// retryStart makes waiting start w's call again; again true when it was
// refused for the live cap once more, or something it rests on could not be read
// just now. Everything else ends it, and is told.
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
	later := func(err error) bool {
		s.logger.Printf("agent-wake: a start of user %d waits on: %v", w.OwnerID, err)
		return true
	}
	chief, err := s.ext.Agents.Get(ctx, w.AgentID)
	if err != nil && !isGone(err) {
		return later(err)
	}
	acting := false
	if err == nil && chief.OwnerID == w.OwnerID {
		if _, acting, err = s.agentIsChief(ctx, chief.ID); err == nil && acting {
			acting, err = s.chiefOnFor(ctx, chief.OwnerID)
		}
		if err != nil && !isGone(err) {
			return later(err)
		}
	}
	if err != nil || !acting {
		s.endWaitingStart(ctx, st, w, false, "the chief that asked for it is off")
		return false
	}
	r := &startRetry{}
	if call.OwnerMessage > 0 {
		rd, ok := s.ext.Agents.(ownerTurnStore)
		if !ok {
			return true
		}
		if r.so.msg, err = rd.ChatMessage(ctx, call.OwnerMessage); err != nil && !isGone(err) {
			return later(err)
		}
		if err != nil || r.so.msg.AgentID != chief.ID {
			s.endWaitingStart(ctx, st, w, false, "your owner's message it rests on is gone")
			return false
		}
		r.so.ask = attention.Ask{ID: call.Ask}
		if call.Ask > 0 && s.ext.Attention != nil {
			switch a, err := s.ext.Attention.Get(ctx, call.Ask); {
			case err == nil:
				r.so.ask = a
			case !isGone(err):
				return later(err)
			}
		}
	}
	rctx := context.WithValue(ctx, startRetryKey{}, r)
	if call.CardOnly {
		rctx = withOwnersCardOnly(rctx)
	}
	out := s.toolAgentDispatch(rctx, chief, call.In)
	if r.full || r.later {
		return true
	}
	var got struct {
		Error string `json:"error"`
		// Changed: the task is not as its card showed, and the owner was asked again
		// (start_as_shown.go).
		Changed bool `json:"task_changed"`
	}
	if json.Unmarshal([]byte(out), &got) == nil && got.Changed {
		s.endWaitingStart(ctx, st, w, false, startAskedAgain)
		return false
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
	s.phoneWorkChanged(w.OwnerID)
	s.logger.Printf("agent-wake: a start of user %d that waited for a slot: started %v", w.OwnerID, started)
	if w.Kind != agents.WaitingDispatch {
		return
	}
	what := "The start you asked for" + waitingStartName(w)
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
	s.phoneWorkChanged(requestOwner(ctx))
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
	if err != nil && !isGone(err) {
		return true
	}
	if err != nil || p.RevokedAt != nil {
		s.endWaitingStart(ctx, st, w, false, "its plugin is gone")
		return false
	}
	n, err := s.ext.Notes.Get(ctx, call.Task)
	if err != nil && !isGone(err) {
		return true
	}
	if err != nil {
		s.endWaitingStart(ctx, st, w, false, "its task is gone")
		return false
	}
	r := &startRetry{}
	started := s.autostartPluginTask(context.WithValue(ctx, startRetryKey{}, r), p, n, autostartRequest{routesAssigned: call.RoutesAssigned})
	if r.full || r.later {
		return true
	}
	s.endWaitingStart(ctx, st, w, started, "")
	return false
}

// tellSlotsBusy tells ctx's principal that every slot is working and something
// waits: their slots card, whose id it returns, 0 for none.
//
// 🔴 ONCE PER BUSY SPELL. The spell is a row of its own (agents.WaitingBusy),
// open from the first time they were told until slots were free again
// (closeSlotsCards): a card they dismissed does not come back while it lasts.
// It is never pushed (raiseChiefSlotsCard). One still open only gains the new occupants.
func (s *Server) tellSlotsBusy(ctx context.Context, b plugins.ChiefBudget) int64 {
	st := s.sleepStore()
	if !s.chiefSlotsOn() || st == nil || !b.LiveFull() || b.Lane != "" {
		return 0
	}
	owner := requestOwner(ctx)
	first, err := st.EnqueueWake(ctx, agents.Waiting{OwnerID: owner, Kind: agents.WaitingBusy, Dedupe: agents.WaitingBusy})
	if err != nil {
		s.logger.Printf("chief slots: tell user %d: %v", owner, err)
		return 0
	}
	if !first {
		if _, open := s.openChiefSlotsCard(ctx); !open {
			return 0
		}
	}
	a, _, err := s.raiseChiefSlotsCard(ctx, b)
	if err != nil {
		s.logger.Printf("chief slots: tell user %d: %v", owner, err)
		if first {
			s.endBusySpell(ctx, st)
		}
		return 0
	}
	return a.ID
}

// endBusySpell ends ctx's principal's busy spell: the next one is told again.
func (s *Server) endBusySpell(ctx context.Context, st agents.SleepStore) {
	list, err := st.WaitingWakes(ctx)
	if err != nil {
		s.logger.Printf("chief slots: end the busy spell: %v", err)
		return
	}
	for _, w := range list {
		if w.Kind == agents.WaitingBusy {
			if _, err := st.FinishWaiting(ctx, w.ID, true, ""); err != nil {
				s.logger.Printf("chief slots: end the busy spell: %v", err)
			}
		}
	}
}

// waitingStartRow is a start that waits for a slot: its task (0 for none) and its
// brief.
type waitingStartRow struct {
	agents.Waiting
	task   int64
	prompt string
}

// waitingStartRows is ctx's principal's starts that wait for a slot, oldest
// first: what their chief's page and a phone's summary list.
func (s *Server) waitingStartRows(ctx context.Context) ([]waitingStartRow, error) {
	st := s.sleepStore()
	if st == nil {
		return nil, nil
	}
	list, err := st.WaitingWakes(ctx)
	if err != nil {
		return nil, err
	}
	var out []waitingStartRow
	for _, w := range list {
		if w.Kind != agents.WaitingDispatch && w.Kind != agents.WaitingAutostart || w.OwnerID != requestOwner(ctx) {
			continue
		}
		r := waitingStartRow{Waiting: w}
		if call, err := waitingPayload[waitingDispatch](w); err == nil && w.Kind == agents.WaitingDispatch {
			r.task, r.prompt = call.In.TaskID, call.In.Prompt
		}
		if call, err := waitingPayload[waitingAutostart](w); err == nil && w.Kind == agents.WaitingAutostart {
			r.task = call.Task
		}
		out = append(out, r)
	}
	return out, nil
}

// waitingStarts is waitingStartRows as their owner's chief's page draws them.
func (s *Server) waitingStarts(ctx context.Context) []ui.WaitingStart {
	list, err := s.waitingStartRows(ctx)
	if err != nil {
		s.logger.Printf("chief slots: read the starts that wait: %v", err)
		return nil
	}
	var out []ui.WaitingStart
	for _, w := range list {
		task, what := w.task, "A new agent"
		if line := firstNonEmptyLine(w.prompt); line != "" {
			what = "A new agent: " + truncate(line, 100)
		}
		if task > 0 {
			what = "An agent for task #" + strconv.FormatInt(task, 10)
			if n, err := s.ext.Notes.Get(ctx, task); err == nil && n.OwnerID == w.OwnerID {
				what += ": " + truncate(taskLabelPlain(n), 100)
			}
		}
		out = append(out, ui.WaitingStart{ID: w.ID, What: what})
	}
	return out
}

// withdrawStart takes back waiting start id of ctx's principal; false when it
// does not wait any more: it is starting, or was ended.
func (s *Server) withdrawStart(ctx context.Context, st agents.SleepStore, id int64) bool {
	// One write: a pass that is making it right now keeps it.
	ended, err := st.WithdrawWaiting(ctx, id, "taken back")
	s.phoneWorkChanged(requestOwner(ctx))
	return err == nil && ended
}

// handleWaitingStartCancel is POST /agents/waiting-starts/{id}/cancel: its
// owner's Cancel on a start that waits. Lands back where it was pressed.
func (s *Server) handleWaitingStartCancel(w http.ResponseWriter, r *http.Request) {
	ctx, st := r.Context(), s.sleepStore()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || st == nil {
		http.NotFound(w, r)
		return
	}
	var row *agents.Waiting
	list, err := st.WaitingWakes(ctx)
	if err != nil {
		http.Error(w, "It could not be cancelled now. Try again.", http.StatusInternalServerError)
		return
	}
	for i := range list {
		if x := &list[i]; x.ID == id && x.OwnerID == requestOwner(ctx) && (x.Kind == agents.WaitingDispatch || x.Kind == agents.WaitingAutostart) {
			row = x
		}
	}
	if row == nil {
		http.Error(w, "It is not waiting any more.", http.StatusNotFound)
		return
	}
	if !s.withdrawStart(ctx, st, id) {
		http.Error(w, "It is starting right now, so it was not cancelled. You can stop the agent on its page.", http.StatusConflict)
		return
	}
	s.logger.Printf("agent-wake: user %d cancelled a start that waited", row.OwnerID)
	if row.Kind == agents.WaitingDispatch {
		if chief, err := s.ext.Agents.Get(ctx, row.AgentID); err == nil {
			if err := s.writeChiefNote(ctx, chief, "[muster] Your owner cancelled a start of yours that waited for a free slot"+
				waitingStartName(*row)+". Do not make it again unless they ask."); err != nil {
				s.logger.Printf("agent-wake: tell the chief its start was cancelled: %v", err)
			}
			s.agentChangedFor(chief.OwnerID, chief.Name)
		}
	}
	back := attentionPath
	if to := r.PostFormValue("return"); to != "" {
		back = safeReturnTo(to)
	}
	if card, open := s.openChiefSlotsCard(ctx); open {
		s.attentionChanged(card.Owner, attentionAskKey(card.ID))
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// waitingStartName is how a note names dispatch w: " (task 12)", or its key.
func waitingStartName(w agents.Waiting) string {
	call, err := waitingPayload[waitingDispatch](w)
	switch {
	case err != nil:
		return ""
	case call.In.TaskID > 0:
		return " (task " + strconv.FormatInt(call.In.TaskID, 10) + ")"
	case call.In.RequestKey != "":
		return " (request_key " + call.In.RequestKey + ")"
	}
	return ""
}

// withdrawOwnStart is the chief's own withdrawal: the waiting start chief asked
// for on task, or under key. It stops no agent.
func (s *Server) withdrawOwnStart(ctx context.Context, chief agents.Agent, task int64, key string) string {
	st := s.sleepStore()
	if st == nil {
		return toolErr("nothing waits here")
	}
	list, err := st.WaitingWakes(ctx)
	if err != nil {
		return toolErr("what waits could not be read; call again")
	}
	for _, w := range list {
		call, err := waitingPayload[waitingDispatch](w)
		if err != nil || w.Kind != agents.WaitingDispatch || w.OwnerID != agentOwnerID(chief) || w.AgentID != chief.ID ||
			!(task > 0 && call.In.TaskID == task || key != "" && call.In.RequestKey == key) {
			continue
		}
		if !s.withdrawStart(ctx, st, w.ID) {
			return toolErr("that start is being made right now, so it was not taken back; tell your owner, who can stop the agent")
		}
		s.agentChangedFor(chief.OwnerID, chief.Name)
		return toolJSON(map[string]any{"withdrawn": true, "next": "It will not start. Tell your owner in one line."})
	}
	return toolErr("no start of yours waits for that task or request_key: it was made already, dropped, or never waited")
}

// closeSlotsCards ends every busy spell (busy: one per owner) whose owner has
// room again, and closes every open slots card whose owner has room and nothing
// waiting: there is nothing left to tell. ctx is System's.
func (s *Server) closeSlotsCards(ctx context.Context, st agents.SleepStore, busy map[int64]agents.Waiting) {
	if !s.chiefSlotsOn() {
		return
	}
	for owner, w := range busy {
		octx := s.attentionPrincipal(ctx, owner)
		if b := s.chiefBudgetNow(octx); b == nil || b.LiveFull() {
			continue
		}
		if _, err := st.FinishWaiting(octx, w.ID, true, ""); err != nil {
			s.logger.Printf("chief slots: end the busy spell of user %d: %v", owner, err)
		}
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
		if err != nil || slices.ContainsFunc(waits, func(w agents.Waiting) bool { return w.Kind != agents.WaitingBusy }) {
			continue
		}
		if _, err := s.cancelAsk(octx, a.ID); err != nil && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("chief slots: close card %d: %v", a.ID, err)
		}
	}
}
