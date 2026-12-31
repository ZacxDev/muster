package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE CHIEF'S SLOTS CARD (owner decision "Card with Stop buttons";
// docs/attention.md "The chief's slots card", docs/chief.md "Caps").
//
// The chief's starts are capped (plugins.MaxChiefLiveAgents live), and it can
// free nothing: Stop is the owner's, in the browser, and agent_destroy is
// refused to the chief by design. So when the cap filled with agents that had
// been idle for weeks, every chief start was refused until a human found and
// stopped them one by one.
//
//   - 🔴 IT IS RAISED ONLY WHEN THE CAP IS TRULY REACHED AND NO AGENT CAN BE PUT
//     TO SLEEP TO MAKE ROOM (agent_sleep.go makeRoom, tried first by every
//     door), and something waits for a slot: a start of the chief's or of a
//     plugin's (agent_start_queue.go) or a sleeping agent's wake. It asks its
//     owner for nothing: what waits starts by itself. The chief's
//     chief_slots_card obeys the same rule and otherwise answers with what is
//     free (it once raised "nearly full" at 2 of 10). raiseChiefSlotsCard
//     refuses a budget that is not full, whoever calls it. A notice muster owns
//     (attention.New.ChiefSlots, migration 0237).
//   - 🔴 ONE OPEN CARD PER OWNER: 0237's unique index refuses a second, and a
//     refused insert REFRESHES the open card instead: the occupants it does
//     not list yet are added (AddChiefSlotsAgents). No second card, no second
//     push.
//   - The card LISTS agents (attention.Ask.ChiefSlotsAgents: its occupants
//     when raised, and those each refresh added); what it shows of them is
//     read WHEN IT IS DRAWN (chiefSlotsViewFor): its name, its task's number
//     and status, its last activity, "Working now" while a turn of its runs,
//     and a Stop while it runs — or "Stopped", with no button, once it does
//     not. A start still in flight and a host window hold a slot too, and are
//     shown without a Stop (they are stopped elsewhere).
//   - Stop STOPS (never deletes): the agent keeps its chat and its task, and
//     can be started again. A row whose agent is working asks once more
//     before it cuts the turn off; any other row stops on one tap.
//   - The card stays open after a stop, and closes when the owner dismisses
//     it, when no agent it lists is still running, or by itself once there is
//     room again and nothing waits (closeSlotsCards). Each stop or deletion of
//     an agent it lists — from the card, the agent's own page, its task
//     completing, the auto-start's Stop ask, or a destroy (chiefSlotsAfterStop,
//     chiefSlotsAfterDestroy) — redraws or closes it and tells the chief in its
//     default session (writeChiefNote, as an outcome is). An agent that ends
//     by itself (an error) is told as its outcome; the chief's words say every
//     answer carries its budget, so it retries when that shows a free slot.
//
// 🔴 THE STOP IS THE BROWSER STOP'S OWN AUTHORIZATION, AND NARROWER: the
// route is requireSession + requireLifecycleProvisioner + requireSameOrigin
// (the owner's session, the provisioner, same-origin), the card is read under
// the reader's row-level security AND checked to be THEIR OWN open slots card
// (card.Owner == the reader: attention_asks is team-shared and an admin reads
// every card, so row-level security alone would let a team member or an
// admin through to another owner's card), the agent must be one the card lists NOW (a slot of the reader's own
// chief budget, read as the reader, that the card lists), and the stop itself goes through
// teamLifecycle and lifecycleNow — the agent page's Stop's body, the
// provisioner reading the agent under the acting principal again. A Stop
// needs no fresh sign-in, as the agent page's does not (agents.go: "Stop does
// not"). The chief can only RAISE the card: nothing here is a tool that stops.
// ---------------------------------------------------------------------------

const (
	// chiefSlotsCardTool is the chief's tool that raises (or reuses) the card.
	chiefSlotsCardTool = "chief_slots_card"
	// chiefSlotsLabel is the card's asker label: its head on the Asks feed.
	chiefSlotsLabel = "Chief's slots"
	// chiefSlotsTimeout is how long a card stays open untouched.
	chiefSlotsTimeout = 24 * time.Hour
	// chiefSlotsStopPath is the route each row's Stop posts to: the card
	// ({ask}) and the agent ({id}, the name teamLifecycle reads).
	chiefSlotsStopPath = attentionPath + "/chief-slots/{ask}/agents/{id}/stop"
)

// The card's words.
const (
	chiefSlotsFullTitle = "All your agents are busy"
	chiefSlotsAsk       = "The next one starts by itself as soon as one of these finishes. You don't need to do anything. " +
		"If you want room now, stop one: it keeps its chat and task."
	chiefSlotsStopLabel   = "Stop"
	chiefSlotsConfirmText = "It is working right now: stopping cuts its turn off. It keeps its chat and task."
	chiefSlotsConfirmStop = "Stop it now"
	chiefSlotsWorking     = "Working now"
	chiefSlotsStarting    = "Starting: no agent yet"
	chiefSlotsHostWindow  = "Runs in a window on its host: stop it there"
	chiefSlotsUnreadable  = "The agents holding the slots could not be read now."
	chiefSlotsStopped     = "Stopped"
	chiefSlotsAsleep      = "Asleep"
	chiefSlotsTitle0      = "Your agents"
	chiefSlotsClosedText  = "All your agents were busy for a while, and the next one waited for one of them to finish."
)

// The chief's words: its refusal points at the card, and a stop tells it.
const (
	chiefSlotsToolDescription = "Ask whether you can start another agent now. You rarely need it: agent_dispatch finds room by itself. " +
		"muster puts agents to sleep when they are idle, and when a start finds every slot taken it puts the longest-idle one to sleep. " +
		"This answers with free (and idle: slots a start can take that way) and your budget, and stops nothing. Only when every slot is " +
		"truly working does it show your owner one card saying so (slots_card, its ask id; raised is false when it was already open): the next start " +
		"waits and goes ahead by itself, and your owner has nothing to do. Never tell your owner their slots are nearly full, and never " +
		"ask them to stop an agent. You cannot stop one yourself. When your owner no longer wants a start of yours that waits for a slot, " +
		"take it back with withdraw."
	successionLiveCap = "all your agents are working right now; try again when one of them has finished"
)

// chiefSlotsToolDef is chief_slots_card's listing.
func chiefSlotsToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: chiefSlotsCardTool, Description: chiefSlotsToolDescription,
		Parameters: objSchema(map[string]any{"withdraw": map[string]any{"type": "object",
			"description": "Take back a start of yours that is waiting for a free slot, named by the task_id or the request_key you started it " +
				"with. It stops no agent.",
			"properties": map[string]any{
				"task_id":     intProp("The task it was for.", 1, 1<<53),
				"request_key": strProp("Its request_key.")}}})}
}

// chiefSlotsQuestion is the card's stored text: its push (title line, then
// the ask) and what an older image or a closed card shows.
func chiefSlotsQuestion(b plugins.ChiefBudget) string {
	return chiefSlotsFullTitle + ": " + strconv.Itoa(b.Live) + " of " + strconv.Itoa(b.LiveCap) + " working\n" + chiefSlotsAsk
}

// chiefSlotsOn reports whether the card can work here: the chief's ledger,
// the queue and the agents store.
func (s *Server) chiefSlotsOn() bool {
	return s.ext.ChiefDispatch != nil && s.ext.Attention != nil && s.ext.Agents != nil
}

// errSlotsFree refuses a slots card while a slot is free.
var errSlotsFree = errors.New("a slot is free, so no slots card is raised")

// raiseChiefSlotsCard raises ctx's principal's slots card for budget b, or
// reuses the one already open (created false; ErrChiefSlotsOpen is the
// dedupe). A new card is pushed once and the queue redrawn; a reused one is
// redrawn only, its rows being read when it is drawn. The zero Ask and an
// error when nothing could be raised (logged by the caller).
func (s *Server) raiseChiefSlotsCard(ctx context.Context, b plugins.ChiefBudget) (attention.Ask, bool, error) {
	if !s.chiefSlotsOn() {
		return attention.Ask{}, false, errors.New("the slots card is off here")
	}
	if !b.LiveFull() {
		return attention.Ask{}, false, errSlotsFree
	}
	ids := recordedSlots(b)
	a, err := s.ext.Attention.Create(ctx, attention.New{Asker: attention.Asker{System: true, Label: chiefSlotsLabel},
		Question: chiefSlotsQuestion(b), Notice: true, ChiefSlots: true, ChiefSlotsAgents: ids, Timeout: chiefSlotsTimeout,
		AskedSession: s.slotsAskedSession(ctx)})
	switch {
	case err == nil:
		s.attentionNotify(a.Owner, s.askPushItem(s.attentionPrincipal(context.Background(), a.Owner), a))
		s.attentionChanged(a.Owner, attentionAskKey(a.ID))
		return a, true, nil
	case errors.Is(err, attention.ErrChiefSlotsOpen):
		open, ok := s.openChiefSlotsCard(ctx)
		if !ok {
			return attention.Ask{}, false, errors.New("an open slots card exists but could not be read")
		}
		// The refresh: the occupants it does not list yet are added.
		if add, ok := s.ext.Attention.(chiefSlotsAdder); ok {
			if got, err := add.AddChiefSlotsAgents(ctx, open.ID, ids); err == nil {
				open = got
			} else {
				s.logger.Printf("chief slots: refresh card %d: %v", open.ID, err)
			}
		}
		s.attentionChanged(open.Owner, attentionAskKey(open.ID))
		return open, false, nil
	}
	return attention.Ask{}, false, err
}

// slotsAskedSession is the chief chat whose call has the slots card raised in
// ctx, "" for none (an auto-start, a session's own dispatch request): that
// chat draws the card while it is open, whatever became of the call
// (chiefHeldAsk). A card reused by a later call keeps the chat it was first
// raised in, and is drawn at the later call too.
func (s *Server) slotsAskedSession(ctx context.Context) string {
	if k, _ := ctx.Value(turnSessionKey{}).(string); k != "" {
		return k
	}
	if a, ok := agentFromContext(ctx); ok {
		return s.chiefAskedSession(ctx, a.ID)
	}
	return ""
}

// chiefSlotsAdder is the attention store's refresh of an open slots card
// (attention.PGStore.AddChiefSlotsAgents; forwarded by the ask log's wrapper).
type chiefSlotsAdder interface {
	AddChiefSlotsAgents(ctx context.Context, id int64, ids []int64) (attention.Ask, error)
}

// recordedSlots is the recorded agents among b's live entries, oldest first:
// what a card lists.
func recordedSlots(b plugins.ChiefBudget) []int64 {
	var out []int64
	for _, la := range b.LiveAgents {
		if la.ID != nil && la.HostDispatch == 0 {
			out = append(out, *la.ID)
		}
	}
	return out
}

// openChiefSlotsCard is ctx's principal's open slots card, if any.
func (s *Server) openChiefSlotsCard(ctx context.Context) (attention.Ask, bool) {
	asks, err := s.ext.Attention.Open(ctx)
	if err != nil {
		s.logger.Printf("chief slots: read the open asks: %v", err)
		return attention.Ask{}, false
	}
	owner := requestOwner(ctx)
	for _, a := range asks {
		if a.ChiefSlots && a.Owner == owner && a.Status == attention.Open {
			return a, true
		}
	}
	return attention.Ask{}, false
}

// liveCapRefusal is the answer of a door whose start was refused for the live
// cap and does not wait: msg and the budget. No card: nothing waits, so there
// is nothing to tell the owner. (The chief's own start waits: startWaits.)
func (s *Server) liveCapRefusal(_ context.Context, msg string, b *plugins.ChiefBudget) string {
	return dispatchRefusal(msg, b)
}

// toolChiefSlotsCard is chief_slots_card, for the chief's owner (ctx's
// principal): the answer says what is free, and the card is raised only when
// every slot is taken and no agent that holds one is idle. 🔴 It puts nothing to
// sleep itself: the chief has no tool that stops an agent, and the start it is
// about to make finds the room.
func (s *Server) toolChiefSlotsCard(ctx context.Context, chief agents.Agent, arguments string) string {
	if !chiefDispatchOn(s.ext) || !s.chiefSlotsOn() {
		return toolErr("%s", chiefDispatchOffText)
	}
	var in struct {
		Withdraw struct {
			TaskID     int64  `json:"task_id"`
			RequestKey string `json:"request_key"`
		} `json:"withdraw"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil {
		return toolErr("arguments are {withdraw?: {task_id?, request_key?}}")
	}
	if in.Withdraw.TaskID > 0 || in.Withdraw.RequestKey != "" {
		return s.withdrawOwnStart(ctx, chief, in.Withdraw.TaskID, in.Withdraw.RequestKey)
	}
	b := s.chiefBudgetNow(ctx)
	if b == nil {
		return toolErr("your budget could not be read now; call again")
	}
	if !b.LiveFull() {
		return toolJSON(map[string]any{"raised": false, "free": b.LiveCap - b.Live, "budget": b,
			"next": "There is room: start the agent. Nothing was shown to your owner."})
	}
	if _, idle := s.idleHolders(ctx, requestOwner(ctx), b); len(idle) > 0 {
		return toolJSON(map[string]any{"raised": false, "free": 0, "idle": len(idle), "budget": b,
			"next": "Every slot is taken, but an agent holding one is idle: start the agent, and muster puts the idle one to sleep to make " +
				"room. Nothing was shown to your owner."})
	}
	out := map[string]any{"raised": false, "free": 0, "budget": b,
		"next": "Every slot is working. Start the agent anyway: it waits, and goes ahead by itself when one finishes."}
	_, open := s.openChiefSlotsCard(ctx)
	if id := s.tellSlotsBusy(ctx, *b); id > 0 {
		out["slots_card"], out["raised"] = id, !open
	}
	return toolJSON(out)
}

// --- the card's rows ------------------------------------------------------------

// chiefSlotsView is what a slots card draws besides its words, read now.
type chiefSlotsView struct {
	ask       int64
	live, cap int
	full      bool
	rows      []chiefSlotRow
	// waiting is what waits for a slot, each with Cancel.
	waiting []ui.WaitingStart
	// unread: the budget could not be read; the card says so, with no rows.
	unread bool
	// back is where a Stop lands: the ask's page, the Asks feed, or the
	// chief's chat the card is drawn in (chiefSlotsBackChat: chat, its page).
	back string
	chat string
	// now is when it was read: the rows' ages are drawn from it.
	now time.Time
}

// chiefSlotRow is one slot.
type chiefSlotRow struct {
	agentID   int64
	name      string
	href      string
	task      int64
	taskTitle string
	taskState string
	activity  *time.Time
	working   bool
	// stoppable: a recorded agent of the reader's, drawn with Stop; note says
	// why a row has none.
	stoppable bool
	// stopped: a listed agent that no longer runs (its row reads Stopped, or
	// Asleep when muster stopped it for being idle).
	stopped, asleep bool
	note            string
}

// chiefSlotsBack values: where a Stop from the card lands.
const (
	chiefSlotsBackFeed = "feed"
	chiefSlotsBackPage = "page"
	chiefSlotsBackChat = "chat"
)

// chiefSlotsChatReturn is where a Stop tapped in the chief's chat lands: the
// chat's own page it posted (an agent page, a local path only), else "".
func chiefSlotsChatReturn(v string) string {
	if v == "" || safeReturnTo(v) != v || !strings.HasPrefix(v, "/agents/") {
		return ""
	}
	return v
}

// chiefSlotsViewFor is ask a's card as ctx's principal reads it now; nil when
// a is not the reader's slots card. back is chiefSlotsBackFeed or
// chiefSlotsBackPage.
func (s *Server) chiefSlotsViewFor(ctx context.Context, a attention.Ask, back string) *chiefSlotsView {
	if !a.ChiefSlots || a.Kind != attention.KindNotice || !s.chiefSlotsOn() || a.Owner != requestOwner(ctx) {
		return nil
	}
	v := &chiefSlotsView{ask: a.ID, back: back, now: s.now()}
	b, err := s.ext.ChiefDispatch.ChiefDispatchBudget(ctx)
	if err != nil {
		s.logger.Printf("chief slots: card %d: read the budget: %v", a.ID, err)
		v.unread = true
		return v
	}
	v.live, v.cap, v.full = b.Live, b.LiveCap, b.LiveFull()
	tasks := map[int64]int64{}
	for _, la := range b.LiveAgents {
		if la.ID != nil {
			tasks[*la.ID] = la.Task
		}
	}
	v.waiting = s.waitingStarts(ctx)
	for _, id := range a.ChiefSlotsAgents {
		v.rows = append(v.rows, s.chiefSlotRowOf(ctx, plugins.ChiefLiveAgent{ID: &id, Task: tasks[id]}))
	}
	// What else holds a slot and is no agent of muster's to stop: a start in
	// flight, a host window.
	for _, la := range b.LiveAgents {
		if la.ID == nil || la.HostDispatch > 0 {
			v.rows = append(v.rows, s.chiefSlotRowOf(ctx, la))
		}
	}
	return v
}

// chiefSlotsViewByID is chiefSlotsViewFor of the reader's item id.
func (s *Server) chiefSlotsViewByID(ctx context.Context, id int64, back string) *chiefSlotsView {
	if !s.chiefSlotsOn() || id <= 0 {
		return nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil {
		return nil
	}
	return s.chiefSlotsViewFor(ctx, a, back)
}

// chiefSlotRowOf is one live entry of the budget as a row, its agent and task
// read as the reader (row-level security: another owner's reads as nothing).
func (s *Server) chiefSlotRowOf(ctx context.Context, la plugins.ChiefLiveAgent) chiefSlotRow {
	r := chiefSlotRow{task: la.Task}
	switch {
	case la.HostDispatch > 0:
		r.name = "Window " + firstNonBlank(la.Window, "(not named yet)")
		if la.Host != "" {
			r.name += " on " + la.Host
		}
		r.note = chiefSlotsHostWindow
	case la.ID == nil:
		r.name, r.note = "A start in flight", chiefSlotsStarting
	default:
		ag, err := s.ext.Agents.Get(ctx, *la.ID)
		if err != nil {
			r.name, r.note = "Agent "+strconv.FormatInt(*la.ID, 10), "It could not be read now."
			break
		}
		r.agentID, r.name, r.href, r.activity = ag.ID, s.agentLabel(ctx, ag), ui.AgentSessionHref(ag.Name, 0), ag.ActivityAt
		if !agentLive(ag.Status) {
			// Stopped (from this card or anywhere else): listed, no button.
			r.stopped, r.asleep = true, ag.Asleep()
			break
		}
		r.working, r.stoppable = s.agentTurnInFlight(ctx, ag), true
		if r.task == 0 && ag.NoteID != nil {
			r.task = *ag.NoteID
		}
	}
	if r.task > 0 && s.ext.Notes != nil {
		if n, err := s.ext.Notes.Get(ctx, r.task); err == nil && n.OwnerID == requestOwner(ctx) {
			r.taskTitle, r.taskState = taskLabelPlain(n), ui.TaskStatusLabel(n.Status)
		}
	}
	return r
}

// chiefSlotsCardHTML is a slots card's body, drawn IN PLACE of its stored text
// wherever the item is a card (the Asks feed, the ask's page, the queue's
// card): the live count, then one row per slot. Every string is escaped here.
func chiefSlotsCardHTML(v *chiefSlotsView) string {
	now := v.now
	esc := html.EscapeString
	var b strings.Builder
	if v.unread {
		b.WriteString(`<p class="text-sm text-fg2" data-attention-text data-chief-slots-unread>` + chiefSlotsUnreadable + "</p>\n")
		return b.String()
	}
	head := chiefSlotsTitle0
	if v.full {
		head = chiefSlotsFullTitle
	}
	b.WriteString(`<div class="whitespace-pre-wrap break-words text-base font-semibold leading-snug text-fg" data-attention-text data-chief-slots-headline>` +
		esc(head) + `: ` + strconv.Itoa(v.live) + ` of ` + strconv.Itoa(v.cap) + ` working</div>` + "\n")
	b.WriteString(`<p class="text-sm text-fg2" data-chief-slots-ask>` + esc(chiefSlotsAsk) + "</p>\n")
	if len(v.waiting) > 0 {
		ret := v.chat
		if v.back == chiefSlotsBackPage {
			ret = askPagePath(v.ask)
		}
		_ = ui.WaitingStarts(v.waiting, ret).Render(&b)
	}
	b.WriteString(`<ul class="flex min-w-0 flex-col gap-2" data-chief-slots data-asks-controls>`)
	action := func(agent int64) string {
		return strings.NewReplacer("{ask}", strconv.FormatInt(v.ask, 10), "{id}", strconv.FormatInt(agent, 10)).Replace(chiefSlotsStopPath)
	}
	for _, r := range v.rows {
		b.WriteString(`<li class="flex min-w-0 flex-col gap-1 rounded-lg p-2 ring-1 ring-inset ring-edge" data-chief-slot`)
		if r.agentID > 0 {
			b.WriteString(` data-agent-id="` + strconv.FormatInt(r.agentID, 10) + `"`)
		}
		if r.stopped {
			b.WriteString(` data-stopped`)
		}
		b.WriteString(`>`)
		name := esc(r.name)
		if r.href != "" {
			name = `<a href="` + esc(r.href) + `" class="font-semibold text-fg underline" data-chief-slot-name>` + name + `</a>`
		} else {
			name = `<span class="font-semibold text-fg" data-chief-slot-name>` + name + `</span>`
		}
		b.WriteString(`<div class="flex min-w-0 flex-wrap items-center gap-x-2">` + name)
		switch {
		case r.working:
			b.WriteString(ui.AsksKindBadge("waiting", chiefSlotsWorking))
		case r.asleep:
			b.WriteString(`<span class="text-sm font-semibold text-fg2" data-chief-slot-asleep>` + chiefSlotsAsleep + `</span>`)
		case r.stopped:
			b.WriteString(`<span class="text-sm font-semibold text-fg2" data-chief-slot-stopped>` + chiefSlotsStopped + `</span>`)
		}
		b.WriteString(`</div>`)
		var facts []string
		if r.task > 0 {
			t := `<a href="` + esc(canonicalTaskPath(r.task)) + `" class="underline" data-chief-slot-task>Task #` + strconv.FormatInt(r.task, 10) + `</a>`
			if r.taskState != "" {
				t += ` · <span data-chief-slot-task-status>` + esc(r.taskState) + `</span>`
			}
			if r.taskTitle != "" {
				t += ` · <span class="break-words">` + esc(r.taskTitle) + `</span>`
			}
			facts = append(facts, t)
		}
		if r.activity != nil && !r.activity.IsZero() {
			facts = append(facts, `<span data-chief-slot-activity>Active <time datetime="`+r.activity.UTC().Format(time.RFC3339)+`">`+
				esc(attentionAge(now.Sub(*r.activity)))+`</time></span>`)
		} else if r.stoppable {
			facts = append(facts, `<span data-chief-slot-activity>No activity seen</span>`)
		}
		if r.note != "" {
			facts = append(facts, `<span data-chief-slot-note>`+esc(r.note)+`</span>`)
		}
		if len(facts) > 0 {
			b.WriteString(`<div class="break-words text-sm text-fg2">` + strings.Join(facts, " · ") + `</div>`)
		}
		if r.stoppable {
			ret := ""
			if v.back == chiefSlotsBackChat && v.chat != "" {
				ret = `<input type="hidden" name="return" value="` + esc(v.chat) + `">`
			}
			form := func(button string) string {
				return `<form method="POST" action="` + esc(action(r.agentID)) + `" hx-boost="false" class="contents"><input type="hidden" name="back" value="` +
					esc(v.back) + `">` + ret + button + `</form>`
			}
			if r.working {
				// A turn in flight: one more step before it is cut off.
				b.WriteString(`<details class="min-w-0 text-sm" data-chief-slot-confirm><summary class="` + ui.AsksSecondaryButtonClass +
					` cursor-pointer select-none list-none" data-chief-slot-stop>` + chiefSlotsStopLabel + `</summary>` +
					`<p class="py-1 text-fg2">` + esc(chiefSlotsConfirmText) + `</p>` +
					form(`<button type="submit" class="`+pageQuietButton+`" data-chief-slot-stop-confirm>`+chiefSlotsConfirmStop+`</button>`) + `</details>`)
			} else {
				b.WriteString(`<div class="flex">` + form(`<button type="submit" class="`+ui.AsksSecondaryButtonClass+`" data-chief-slot-stop>`+
					chiefSlotsStopLabel+`</button>`) + `</div>`)
			}
		}
		b.WriteString("</li>")
	}
	b.WriteString("</ul>\n")
	return b.String()
}

// --- the Stop -------------------------------------------------------------------

// handleChiefSlotsStop is POST /asks/chief-slots/{ask}/agents/{id}/stop:
// a row's Stop. See the file's header for who may. Lands back where it was
// tapped (back): the ask's page, or the Asks feed at the card (still open,
// the row now Stopped) — settled there once no agent it lists runs.
func (s *Server) handleChiefSlotsStop(w http.ResponseWriter, r *http.Request) {
	// The provisioner is the route's own wrapper's (requireLifecycleProvisioner).
	if !s.chiefSlotsOn() {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	askID, err := strconv.ParseInt(r.PathValue("ask"), 10, 64)
	if err != nil || askID <= 0 {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such card.")
		return
	}
	agentID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || agentID <= 0 {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such agent.")
		return
	}
	// 🔴 THE READER'S OWN OPEN SLOTS CARD, read under their row-level
	// security: another owner's card is not found, a team's they only watch
	// is not theirs.
	card, err := s.ext.Attention.Get(ctx, askID)
	if err != nil || !card.ChiefSlots || card.Owner != requestOwner(ctx) || card.Status != attention.Open {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such card.")
		return
	}
	// 🔴 AN AGENT THE CARD LISTS, HOLDING A SLOT NOW: one the card was raised
	// or refreshed with, and one of the slots of the reader's own chief
	// budget, read as the reader. Never an agent named only by the request.
	if !slices.Contains(card.ChiefSlotsAgents, agentID) || !s.chiefSlotsHolds(ctx, agentID) {
		s.renderAttentionPage(w, r, http.StatusConflict, "That agent no longer holds one of your chief's slots.")
		return
	}
	// The browser Stop's own door: a team agent's manager acts as the team.
	actor := r
	r, team, ag, ok := s.teamLifecycle(w, r)
	if !ok {
		return
	}
	ctx = r.Context()
	if ag.ID == 0 {
		got, err := s.ext.Agents.Get(ctx, agentID)
		if err != nil {
			s.renderAttentionPage(w, r, http.StatusNotFound, "No such agent.")
			return
		}
		ag = got
	}
	s.clearAgentWork(ag.ID)
	if err := s.lifecycleNow(actorOf(actor), context.WithoutCancel(actor.Context()), ctx, team, ag, lifecycleStop); err != nil {
		s.renderAttentionPage(w, r, http.StatusInternalServerError, "The agent could not be stopped. Try again, or stop it from its page.")
		return
	}
	s.agentChangedFor(ag.OwnerID, ag.Name)
	closed := s.chiefSlotsAfterStop(ctx, ag.ID, slotsByCard)
	switch {
	case r.PostFormValue("back") == chiefSlotsBackChat && chiefSlotsChatReturn(r.PostFormValue("return")) != "":
		// Tapped in the chief's chat (its pinned group): back to that chat.
		http.Redirect(w, r, chiefSlotsChatReturn(r.PostFormValue("return")), http.StatusSeeOther)
	case r.PostFormValue("back") == chiefSlotsBackPage, r.PostFormValue("back") == chiefSlotsBackChat:
		http.Redirect(w, r, askPagePath(askID), http.StatusSeeOther)
	case closed:
		http.Redirect(w, r, attentionPath+"?settled="+strconv.FormatInt(askID, 10)+"#"+attentionAskKey(askID), http.StatusSeeOther)
	default:
		http.Redirect(w, r, attentionPath+"#"+attentionAskKey(askID), http.StatusSeeOther)
	}
}

// chiefSlotsHolds reports whether agent id holds one of ctx's principal's
// chief slots now (a recorded agent of the budget's live_agents).
func (s *Server) chiefSlotsHolds(ctx context.Context, id int64) bool {
	b, err := s.ext.ChiefDispatch.ChiefDispatchBudget(ctx)
	if err != nil {
		s.logger.Printf("chief slots: read the budget: %v", err)
		return false
	}
	for _, la := range b.LiveAgents {
		if la.ID != nil && *la.ID == id {
			return true
		}
	}
	return false
}

// slotsHow is how a listed agent left its slot: the chief's note says it.
type slotsHow int

const (
	slotsByCard      slotsHow = iota // the card's own Stop
	slotsByPage                      // the agent page's Stop
	slotsByTask                      // its task became complete (task_complete_stop.go)
	slotsByAutostart                 // the auto-start's Stop ask (plugin_autostart.go)
	slotsByDestroy                   // destroyed (destroyAgent)
)

// chiefSlotsAfterStop settles ctx's principal's open slots card after agent
// id was stopped (how), when the card lists it: closed once no agent it lists
// is still running, redrawn otherwise (the row now Stopped); and the chief is
// told, each time. It reports whether the card closed. A no-op when no open
// card lists id. ctx must act as the card's owner.
func (s *Server) chiefSlotsAfterStop(ctx context.Context, id int64, how slotsHow) bool {
	return s.settleSlots(ctx, agents.Agent{ID: id}, how)
}

// chiefSlotsAfterDestroy is chiefSlotsAfterStop for agent a, destroyed: its
// row is gone, so the note names it from a as it was.
func (s *Server) chiefSlotsAfterDestroy(ctx context.Context, a agents.Agent) {
	if a.ID > 0 {
		s.settleSlots(ctx, a, slotsByDestroy)
	}
}

// settleSlots is chiefSlotsAfterStop's body; known is the agent as last read
// (only its ID, when the caller had nothing more).
func (s *Server) settleSlots(ctx context.Context, known agents.Agent, how slotsHow) bool {
	id := known.ID
	if !s.chiefSlotsOn() || id <= 0 {
		return false
	}
	card, open := s.openChiefSlotsCard(ctx)
	if !open || !slices.Contains(card.ChiefSlotsAgents, id) {
		return false
	}
	running := s.listedRunning(ctx, card)
	closed := false
	if running == 0 {
		if _, err := s.cancelAsk(ctx, card.ID); err == nil {
			closed = true
		} else if !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("chief slots: close card %d: %v", card.ID, err)
		}
	}
	if !closed {
		s.attentionChanged(card.Owner, attentionAskKey(card.ID))
	}
	s.noteSlotFreedToChief(ctx, known, s.chiefBudgetNow(ctx), how, closed)
	return closed
}

// listedRunning is how many agents card lists that still run (a read that
// fails counts as running: the card stays open rather than close on an
// error).
func (s *Server) listedRunning(ctx context.Context, card attention.Ask) int {
	n := 0
	for _, id := range card.ChiefSlotsAgents {
		ag, err := s.ext.Agents.Get(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // deleted: it runs no more
		}
		if err != nil || agentLive(ag.Status) {
			n++
		}
	}
	return n
}

// noteSlotFreedToChief tells the chief that started agent id that it was
// stopped, with the budget now (nil: unread): THE note a stop on the card
// writes (writeChiefNote: a row in its default session, no turn).
func (s *Server) noteSlotFreedToChief(ctx context.Context, known agents.Agent, b *plugins.ChiefBudget, how slotsHow, closed bool) {
	a, err := s.ext.Agents.Get(ctx, known.ID)
	if err != nil {
		// Destroyed: the row is gone; name it as it was.
		if known.Name == "" || known.OwnerID <= 0 {
			return
		}
		a, err = known, nil
	}
	// The chief that started it (recorded with the outcome store), else the
	// owner's own chief: the slots are that chief's either way.
	var chief agents.Agent
	if a.DispatchedBy != nil && *a.DispatchedBy != a.ID {
		chief, err = s.ext.Agents.Get(ctx, *a.DispatchedBy)
	} else {
		chief, err = s.resolveOwnChief(ctx)
	}
	if err != nil || chief.ID == a.ID || chief.OwnerID != a.OwnerID {
		return
	}
	if err := s.writeChiefNote(ctx, chief, chiefSlotFreedNote(a, s.agentLabel(ctx, a), b, how, closed)); err != nil {
		s.logger.Printf("chief slots: agent %d: note to the chief: %v", a.ID, err)
	}
}

// chiefSlotFreedNote is the note's text.
func chiefSlotFreedNote(a agents.Agent, label string, b *plugins.ChiefBudget, how slotsHow, closed bool) string {
	who := "agent " + a.Name + " (\"" + label + "\", id " + strconv.FormatInt(a.ID, 10) + ")"
	kept := " It is stopped, not deleted: it keeps its chat and task, and can be started again."
	var line string
	switch how {
	case slotsByCard:
		line = "[muster] Your owner stopped " + who + " from the slots card." + kept
	case slotsByTask:
		line = "[muster] muster stopped " + who + " because its task was completed." + kept
	case slotsByAutostart:
		line = "[muster] Your owner stopped " + who + " from its auto-start ask." + kept
	case slotsByDestroy:
		line = "[muster] " + strings.ToUpper(who[:1]) + who[1:] + " was deleted: it holds no slot."
	default:
		line = "[muster] Your owner stopped " + who + " from its page." + kept
	}
	switch {
	case b == nil:
		line += " Read your budget before you start another (agent_dispatch's answer carries it)."
	case b.LiveFull():
		line += " Your live agents: " + strconv.Itoa(b.Live) + " of " + strconv.Itoa(b.LiveCap) + " — still full."
	default:
		line += " Your live agents: " + strconv.Itoa(b.Live) + " of " + strconv.Itoa(b.LiveCap) +
			" — a slot is free: agent_dispatch can start an agent again."
	}
	if closed {
		return line + " The slots card is closed: none of the agents it listed is running."
	}
	return line + " The slots card stays open for your owner."
}

// chiefSlotsItem is slots card a as an attention item: a notice titled by its
// label, pushed under its own title (its question's first line), its tap its
// own page.
func chiefSlotsItem(a attention.Ask) attentionItem {
	key := attentionAskKey(a.ID)
	title, rest, _ := strings.Cut(a.Question, "\n")
	if i := strings.Index(title, ":"); i > 0 {
		title = title[:i]
	}
	text := a.Question
	if a.Status != attention.Open {
		// Closed, its stored count is stale: say what it was for.
		text = chiefSlotsClosedText
	}
	return attentionItem{Key: key, Kind: attentionKindNotice, Source: firstNonBlank(shownAskLabel(a), chiefSlotsLabel), Text: text,
		Since: a.CreatedAt, Link: attentionPath + "#" + key, AskID: a.ID, systemAsk: true, owner: a.Owner,
		pushTitle: title, pushText: rest, pushURL: askPagePath(a.ID), chiefSlotsCard: true}
}

// closedQuestionText is what a closed card shows as its question: its stored
// question, except the chief's slots card, whose stored count went stale once
// it closed (chiefSlotsItem's Text says what it was for).
func closedQuestionText(a attention.Ask, it attentionItem) string {
	if it.chiefSlotsCard {
		return it.Text
	}
	return a.Question
}
