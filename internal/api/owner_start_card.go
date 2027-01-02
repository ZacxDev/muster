package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// OWNER START CARDS: A TASK THAT WOULD WAIT FOR A CHIEF THAT IS OFF.
//
// A plugin's "assigned" task notice (handTaskToChief), its auto-start's
// fallback (autostartSkipped) and an officer's hand-off (officerTaskHandoff)
// each put the task to the owner's CHIEF. With the chief turned off (or
// absent) nothing ever took them: the event sat queued and /asks showed a
// "Task to route" row with only Open task. Now, when the owner's chief is not
// on (chiefOffFor), muster itself raises ONE ask about the task (its own
// asker, attention.Asker.System) with real actions:
//
//	Start agent   starts an agent on the task through THE ONE start path
//	              (startTaskAgentThrough: a held start, the reservation under
//	              the owner's lock, the ledger, the caps), as the owner's own
//	              tap (ownerCardDispatchDoor). On an officer's hand-off it
//	              starts on the hand-off's target and repository, and it is an
//	              owner's card, so an officer's task may start from it.
//	Dismiss       closes the ask; the task stays on the board.
//
// 🔴 THE CARD IS IDENTIFIED BY STRUCTURE, NEVER BY ITS WORDS: muster's own
// asker, a task link, the tapped answer one of its stored options, and an
// audit row of the owner's (plugins.ActionOwnerStartCard) naming this ask and
// this task. Start agent is taken only from the owner's own doors (a
// signed-in browser on a FRESH sign-in, the step-up of every start; the paired
// phone), never from a mirrored session's attention_answer. A start that does
// not happen leaves the ask open with why, in plain words.
//
// With the chief ON nothing here runs: every caller asks chiefOffFor first.
// ---------------------------------------------------------------------------

// The card's options and its words.
const (
	ownerStartAgentOption = "Start agent"
	ownerStartDismiss     = "Dismiss"
	// ownerStartRoutedTool is what the card records as the task's routing
	// (recordTaskRouted): it takes the task off "Task to route".
	ownerStartRoutedTool = "owner_start_card"
	// OwnerStartCardStepUp is a stale browser sign-in's refusal of Start agent.
	OwnerStartCardStepUp = "Starting an agent needs a recent sign-in. Confirm it's you, then tap Start agent again."
	// ownerStartFromSession refuses a mirrored session's answer of Start agent.
	ownerStartFromSession = "Not started: start the agent from the card in muster or on your phone, not from a session."
	// ownerStartNoTarget: nowhere to start one now.
	ownerStartNoTarget = "Not started: this server can't start an agent right now."
	// ownerStartFromPhone refuses the paired phone (its notification and its
	// app): the card's target and the task's text are shown in muster.
	ownerStartFromPhone = "Not started: open this card in muster to start the agent: a phone can't show what would start."
	// ownerStartTaskChanged refuses a start on a task edited since the card.
	ownerStartTaskChanged = "Not started: the task changed since this card was raised. Dismiss it and start one from the task's page."
	// ownerStartDismissed is what the officer is told when its hand-off card
	// is dismissed.
	ownerStartDismissed = "your owner dismissed the card about it: nothing was started"
)

// OwnerStartCardStepUpWhy is the confirm dialog's sentence for the card.
func OwnerStartCardStepUpWhy() string { return AgentStartStepUpWhy() }

// ownerStartStore is the ledger's owner start card rows (plugins.PGStore).
type ownerStartStore interface {
	RecordOwnerStartCard(ctx context.Context, card plugins.OwnerStartCard) error
	OwnerStartCardByAsk(ctx context.Context, askID int64) (plugins.OwnerStartCard, bool, error)
	SettleTaskEventAsMuster(ctx context.Context, messageID int64, reason, via string) (bool, error)
}

// ownerStartCards is the card store, nil without the task-routing ledger.
func (s *Server) ownerStartCards() ownerStartStore {
	st, _ := s.ext.ChiefDispatch.(ownerStartStore)
	return st
}

// chiefOffFor reports whether owner's chief is NOT on (turned off, or none):
// the one case an owner start card is raised instead of the chief's turn. A
// switch that cannot be read is false — today's path, the chief's.
func (s *Server) chiefOffFor(ctx context.Context, owner int64) bool {
	on, err := s.chiefOnFor(ctx, owner)
	if err != nil {
		s.logger.Printf("owner start card: owner %d: read the chief switch: %v (today's path)", owner, err)
		return false
	}
	return !on
}

// raiseOwnerStartCard raises the owner's start card about task n (card names
// its purpose; its AskID and TaskID are filled here), with addendum as the
// ask's second paragraph (muster's words), records it, and takes the task off
// "Task to route". ctx acts as n's owner.
//
// A task whose card stays (task_cards.go) already has the one it gets: that card is
// returned, and nothing is raised.
func (s *Server) raiseOwnerStartCard(ctx context.Context, n notes.Note, card plugins.OwnerStartCard, addendum string) (attention.Ask, error) {
	return s.raiseOwnerStartCardAs(ctx, n, card, false, addendum)
}

// raiseOwnerStartCardAs is raiseOwnerStartCard; quiet sends no notification.
func (s *Server) raiseOwnerStartCardAs(ctx context.Context, n notes.Note, card plugins.OwnerStartCard, quiet bool, addendum string) (attention.Ask, error) {
	st := s.ownerStartCards()
	if st == nil || s.ext.Attention == nil {
		return attention.Ask{}, errors.New("owner start cards need the task-routing ledger and the attention store")
	}
	if card.Handoff == 0 {
		if a, ok, err := s.openTaskCard(ctx, n.ID); err != nil {
			return attention.Ask{}, err
		} else if ok {
			s.recordTaskRouted(ctx, n, ownerStartRoutedTool)
			return a, nil
		}
	}
	// 🔴 THE TARGET IS FIXED NOW, never defaulted at the tap (a target is
	// never defaulted: podKindOf), and the card says where it runs.
	if card.Target == "" {
		if targets := s.taskStartTargets(ctx); len(targets) > 0 {
			card.Target = targets[0].Value
		}
	}
	if card.Repo == "" {
		card.Repo = n.Repo
	}
	card.TaskHash = handoffTaskHash(n)
	options := []string{ownerStartAgentOption, ownerStartDismiss}
	if card.Handoff == 0 && !s.ownerMayStart(ctx, n.OwnerID) {
		// An owner Start agent is not offered to (taskStartAllowed): a card
		// that only says so, with Dismiss — never a Start agent that could not
		// start, nor a pointer to a button they do not have.
		addendum = ownerNoStartAddendum(addendum)
		options = []string{ownerStartDismiss}
	} else {
		addendum += " " + ownerStartWhere(card)
	}
	a, err := s.askOwnerAboutTask(ctx, attention.Asker{System: true, Label: attention.SystemAskerLabel}, n,
		taskCard{stays: card.Handoff == 0 && s.taskCardStays(ctx, n, 0), quiet: quiet}, addendum, options...)
	if err != nil {
		return attention.Ask{}, err
	}
	card.AskID, card.TaskID = a.ID, n.ID
	if err := st.RecordOwnerStartCard(ctx, card); err != nil {
		// Without its row the card's Start agent could start nothing: never
		// leave such a card open. It is withdrawn and the caller told.
		s.logger.Printf("ERROR owner start card: task %d ask %d: record: %v; withdrawn", n.ID, a.ID, err)
		if _, cerr := s.cancelAsk(attention.WithCancelActor(context.WithoutCancel(ctx), attention.CancelledByAsker), a.ID); cerr != nil {
			s.logger.Printf("ERROR owner start card: ask %d: withdraw: %v", a.ID, cerr)
		}
		return attention.Ask{}, err
	}
	s.recordTaskRouted(ctx, n, ownerStartRoutedTool)
	s.logger.Printf("owner start card: task %d: ask %d raised (%s)", n.ID, a.ID, card.Source)
	return a, nil
}

// ownerStartCardOf is ask id's owner start card when it is one — open, muster's
// own asker, a task link, and the owner's card row naming this ask and task —
// and whether it is.
func (s *Server) ownerStartCardOf(ctx context.Context, id int64) (attention.Ask, plugins.OwnerStartCard, bool) {
	st := s.ownerStartCards()
	if st == nil || s.ext.Attention == nil {
		return attention.Ask{}, plugins.OwnerStartCard{}, false
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Status != attention.Open || !a.Asker.System || a.TaskID <= 0 {
		return attention.Ask{}, plugins.OwnerStartCard{}, false
	}
	card, ok, err := st.OwnerStartCardByAsk(ctx, id)
	if err != nil {
		s.logger.Printf("owner start card: ask %d: read its row: %v", id, err)
		return attention.Ask{}, plugins.OwnerStartCard{}, false
	}
	if !ok || card.TaskID != a.TaskID {
		return attention.Ask{}, plugins.OwnerStartCard{}, false
	}
	return a, card, true
}

// ownerStartForAnswer starts the agent an owner start card's Start agent asks
// for, BEFORE the answer is recorded, so a start that did not happen leaves
// the card open with its sentence. nil for every other answer and ask (the
// ordinary answer path, untouched), and for the card's Dismiss.
func (s *Server) ownerStartForAnswer(ctx context.Context, id int64, answer string, src attention.AnswerSource) error {
	if sameWords(answer) == ownerStartDismiss {
		// A hand-off card dismissed: the owner's no. Its officer is told
		// nothing started, and the hand-off stays SPENT (the chief-on rule:
		// "Don't start" releases nothing), so it cannot offer the task again.
		if a, card, ok := s.ownerStartCardOf(ctx, id); ok && card.Handoff > 0 && slices.ContainsFunc(a.Options, func(o string) bool {
			return sameWords(o) == ownerStartDismiss
		}) && s.officerStore != nil {
			s.tellHandoffNotStarted(s.officerPrincipal(context.WithoutCancel(ctx), a.Owner), a.Owner, card.Officer, card.Handoff, card.TaskID, a.ID,
				ownerStartDismissed, false)
		}
		return nil
	}
	if sameWords(answer) != ownerStartAgentOption {
		return nil
	}
	a, card, ok := s.ownerStartCardOf(ctx, id)
	if !ok {
		return nil
	}
	offered := false
	for _, o := range a.Options {
		offered = offered || sameWords(o) == ownerStartAgentOption
	}
	if !offered {
		return nil
	}
	if src.ViaSession() {
		return errReleaseRefused(ownerStartFromSession)
	}
	// 🔴 NEVER FROM THE PHONE: the card's notification and the phone app show
	// neither where it runs nor the task in full (approvalSurfaceRefusal's rule
	// for a chief's approval card).
	if p, ok := authz.From(ctx); !ok || p.Via == authz.ViaDevice {
		return errReleaseRefused(ownerStartFromPhone)
	}
	if why := s.ownerStartSurfaceRefusal(ctx); why != nil {
		return why
	}
	// A plugin's or an auto-start's card is a start the chief's opt-in would
	// gate: offered to an admin and a listed owner only (taskStartAllowed). An
	// officer's hand-off needs no opt-in, as with the chief on.
	if card.Handoff == 0 && !s.taskStartAllowed(ctx, a.Owner) {
		return errReleaseRefused("Not started: " + taskStartNotAllowed)
	}
	n, err := s.ext.Notes.Get(ctx, a.TaskID)
	if err != nil || n.OwnerID != a.Owner {
		return s.ownerStartFailed(ctx, a, card, "the task is gone")
	}
	if card.Target == "" || card.TaskHash == "" {
		return s.ownerStartFailed(ctx, a, card, "this server can't start an agent right now")
	}
	// 🔴 THE TASK THE CARD WAS RAISED FOR: its hash rides with the start and is
	// checked ONCE, under the reservation's lock (heldTaskChanged), on the
	// read the agent's first message is built from.
	in := dispatchRequestIn{Target: card.Target, Repo: card.Repo, TaskID: n.ID, TaskHash: card.TaskHash}
	if card.Handoff > 0 {
		// The officer's brief, relayed as the brief the owner approved
		// (dispatchDoor.relay), as the chief-on hand-off card does.
		in.Prompt = handoffBrief(card.Officer, card.Why, n.ID)
	}
	problem, _, agent := s.startTaskAgentThrough(ctx, ownerCardDispatchDoor(card.Handoff > 0), a.Owner, n, in)
	if problem != "" && agent == "" {
		if problem == taskStartTaskChanged {
			return s.ownerStartFailed(ctx, a, card, "the task changed since this card was raised")
		}
		if card.Handoff > 0 {
			return s.ownerStartFailed(ctx, a, card, strings.TrimSuffix(cardWords(problem), "."))
		}
		return errReleaseRefused("Not started: " + cardWords(problem))
	}
	s.logger.Printf("owner start card: ask %d: started %s on task %d (%s)", id, agent, n.ID, in.Target)
	return nil
}

// ownerStartFailed is a card's start that did not happen for a reason that is
// not the owner's no (the task gone or changed, a target gone, a full lane):
// for an officer's hand-off the hand-off is RELEASED and its officer told it
// may hand the task off again, and the card is withdrawn — so the officer's
// next hand-off is the one card about the task. A plugin's card stays open
// for the owner to try again (or to dismiss), except for a changed or gone
// task, which it can never start: withdrawn too. A card that stays is replaced by
// one for the task as it is now, with no notification: its task is never left with
// nothing. why is plain words.
func (s *Server) ownerStartFailed(ctx context.Context, a attention.Ask, card plugins.OwnerStartCard, why string) error {
	dead := card.Handoff > 0 || why == "the task is gone" || why == "the task changed since this card was raised"
	if card.Handoff > 0 {
		s.handoffNotStarted(ctx, a, handoffCard{ID: card.Handoff, Officer: card.Officer, TaskID: card.TaskID}, why)
	}
	if dead {
		if _, err := s.cancelAsk(attention.WithCancelActor(context.WithoutCancel(ctx), attention.CancelledByAsker), a.ID); err != nil {
			s.logger.Printf("owner start card: ask %d: withdraw after a start that did not happen: %v", a.ID, err)
		}
	}
	msg := "Not started: " + why + "."
	if dead && a.StaysOpen() && s.replaceOwnerStartCard(ctx, a, card) {
		return errReleaseRefused(msg + " A new card shows the task as it is now.")
	}
	if dead {
		msg += " This card is closed."
		if card.Handoff > 0 {
			msg += " Its officer was told, and may hand the task off again."
		}
	}
	return errReleaseRefused(msg)
}

// replaceOwnerStartCard raises, quietly, the card that takes the place of a, just
// withdrawn because its task changed; false when the task needs none or it could not.
func (s *Server) replaceOwnerStartCard(ctx context.Context, a attention.Ask, card plugins.OwnerStartCard) bool {
	ctx = context.WithoutCancel(ctx)
	if over, err := s.taskCardOver(ctx, a); err != nil || over != "" {
		return false
	}
	n, err := s.ext.Notes.Get(ctx, a.TaskID)
	if err != nil {
		return false
	}
	if _, err := s.raiseOwnerStartCardAs(ctx, n, plugins.OwnerStartCard{Source: card.Source}, true,
		ownerStartAddendumOf("This task changed since you were first asked.", s.chiefOffFor(ctx, n.OwnerID))); err != nil {
		s.logger.Printf("owner start card: task %d: replace ask %d: %v", n.ID, a.ID, err)
		return false
	}
	return true
}

// cardWords is a start's plain-words problem as a card says it: never the task
// page's "pick another one" (a card has nothing to pick).
func cardWords(problem string) string {
	if problem == taskStartRepoMissing {
		return "That GitHub project isn't connected to muster. Connect it, then tap Start agent again."
	}
	return problem
}

// ownerStartSurfaceRefusal refuses a signed-in browser whose sign-in is stale:
// starting an agent needs a fresh one (the step-up of every start; the Asks
// list draws the card's form data-step-up-form, ownerStartStepUpWhy, so a
// stale sign-in is asked to confirm first). The paired phone (ViaDevice) is
// the owner's own door and needs none.
func (s *Server) ownerStartSurfaceRefusal(ctx context.Context) error {
	p, ok := authz.From(ctx)
	if ok && p.Via == authz.ViaSession && !stepup.Admit(ctx, s.stepUpNow()) {
		return errStepUpRefused(OwnerStartCardStepUp)
	}
	return nil
}

// ownerStartStepUpWhy is OwnerStartCardStepUpWhy when the viewer's own owner
// start card a is shown on a sign-in that is stale NOW, "" otherwise.
func (s *Server) ownerStartStepUpWhy(ctx context.Context, a attention.Ask) string {
	if !a.Asker.System || a.TaskID <= 0 || a.Owner != requestOwner(ctx) || !s.staleBrowserSignIn(ctx) {
		return ""
	}
	if _, _, ok := s.ownerStartCardOf(ctx, a.ID); !ok {
		return ""
	}
	return OwnerStartCardStepUpWhy()
}

// ownerMayStart is taskStartAllowed for owner read with no request: an admin
// (users.role) or an owner listed in MUSTER_CHIEF_DISPATCH_OWNERS.
func (s *Server) ownerMayStart(ctx context.Context, owner int64) bool {
	return owner > 0 && (chiefMayDispatch(s.ext, owner) || s.roleOf(ctx, owner) == authz.RoleAdmin)
}

// ownerNoStartAddendum is a card's text for an owner who may not start an
// agent from muster: the task stays on the board, for one of their sessions.
func ownerNoStartAddendum(addendum string) string {
	lead := ownerCardChiefOff
	for _, l := range []string{ownerCardChiefOff, ownerCardChiefOn} {
		if i := strings.Index(addendum, l); i >= 0 {
			addendum, lead = addendum[:i], l
			break
		}
	}
	return addendum + lead + "it stays on your board, where one of your own sessions can pick it up. Dismiss closes this card."
}

// ownerStartWhere is where the card's Start agent starts one, in plain words.
func ownerStartWhere(card plugins.OwnerStartCard) string {
	if card.Target == "" {
		return "No agent can be started from here right now."
	}
	where := "Start agent starts one: " + ownerStartTargetLabel(card.Target)
	if card.Repo != "" {
		where += ", in " + card.Repo
	}
	return where + "."
}

// ownerStartTargetLabel is target in plain words (taskStartTargets' labels).
func ownerStartTargetLabel(target string) string {
	if t, ok := parseHostTarget(target); ok {
		return "Claude Code on " + t.Host
	}
	switch target {
	case "pod/claude-code":
		return "Claude Code (in the cloud)"
	case "pod/gateway":
		return "another AI model (in the cloud)"
	}
	return target
}

// Why the card is muster's own and not the chief's.
const (
	ownerCardChiefOff = " Your chief is off, so nothing will route it: "
	ownerCardChiefOn  = " Your chief is not handling this one: "
)

// ownerStartAddendum is the card's second paragraph for an owner whose chief is off
// (muster's words): what, then what the buttons do.
func ownerStartAddendum(what string) string { return ownerStartAddendumOf(what, true) }

// ownerStartAddendumOf is ownerStartAddendum, off saying whether the owner's chief is off:
// a card raised while it is on never says it is not.
func ownerStartAddendumOf(what string, off bool) string {
	lead := ownerCardChiefOn
	if off {
		lead = ownerCardChiefOff
	}
	return what + lead + "Start agent starts one on it now, or Dismiss leaves it on the board."
}

// itoa64s is id in decimal.
func itoa64s(id int64) string { return strconv.FormatInt(id, 10) }

// forwardByNotice: whose words a forwarded upstream change carries when muster
// forwards it itself (taskWithoutChief).
const forwardByNotice = "the upstream notice about the change (outside text)"

// taskWithoutChief places new task event m (notice event on task n, through
// plugin p) for an owner whose chief is off — the triage the chief's turn
// would have made, by muster: a claimed task is left alone; an agent working
// the task that a forward can reach is told of the change; anything else is
// the owner's start card. ctx acts as the owner, without the request's
// cancellation.
func (s *Server) taskWithoutChief(ctx context.Context, p plugins.Plugin, n notes.Note, m plugins.Message, on []agents.Agent, event string, notice taskNoticeEvent) {
	if claims := notes.Claims(n); len(claims) > 0 {
		s.recordTaskRouted(ctx, n, triageClaimedTool)
		s.settleTaskEventByMuster(ctx, m, "left it alone: it is already claimed")
		s.recordHandling(ctx, p, m, chiefusage.HandlerTaskClaimed, 0, 0)
		return
	}
	for i := range on { // newest first
		if !forwardReachable(on[i]) {
			continue
		}
		if _, err := s.forwardToTaskAgent(ctx, on[i], renderTaskForward(n, notice.Change, forwardByNotice)); err != nil && !errors.Is(err, errForwardOverLimit) {
			s.logger.Printf("owner start card: task %d: forward to %s: %v", n.ID, on[i].Name, err)
			break // the owner decides instead
		}
		s.recordTaskRouted(ctx, n, ownerStartRoutedTool)
		s.settleTaskEventByMuster(ctx, m, "forwarded it to the agent working the task")
		s.recordHandling(ctx, p, m, chiefusage.HandlerTaskForward, 0, 0)
		return
	}
	what := "A plugin (" + p.Name + ") gave you this task."
	if event != noticeAssigned {
		what = "A plugin (" + p.Name + ") says this task changed."
	}
	if _, err := s.raiseOwnerStartCard(ctx, n, plugins.OwnerStartCard{Source: "plugin:" + itoa64s(p.ID)}, ownerStartAddendum(what)); err != nil {
		s.logger.Printf("owner start card: task %d: %v", n.ID, err)
		return
	}
	s.settleTaskEventByMuster(ctx, m, "put it to you on a card (Start agent, or Dismiss)")
	s.recordHandling(ctx, p, m, chiefusage.HandlerTaskBoard, 0, 0)
}

// settleTaskEventByMuster settles task event m as placed by muster with the
// chief off (SettleTaskEventAsMuster): out of the queue, so a chief turned on
// later is never handed it again (task triage's settle, without a chief).
func (s *Server) settleTaskEventByMuster(ctx context.Context, m plugins.Message, did string) {
	st := s.ownerStartCards()
	if st == nil {
		return
	}
	if _, err := st.SettleTaskEventAsMuster(ctx, m.ID, plugins.SettledByMuster+"your chief is off — "+did, "owner-start-card"); err != nil {
		s.logger.Printf("owner start card: settle task event %d: %v", m.ID, err)
	}
}

// retryTaskEventWithoutChief is a retry of plugin task event id for an owner
// whose chief is off: the event is requeued (its own retry rules) and the
// task placed as a new one is (taskWithoutChief). ok is false for any message
// that is not a task event of a live task: the caller refuses it as before.
func (s *Server) retryTaskEventWithoutChief(ctx context.Context, id int64) (int, plugins.Message, string, bool) {
	if s.ownerStartCards() == nil || s.ext.Notes == nil {
		return 0, plugins.Message{}, "", false
	}
	cur, err := s.ext.Plugins.Message(ctx, id)
	if err != nil || !plugins.IsTaskEvent(cur) || cur.TaskID == nil {
		return 0, plugins.Message{}, "", false
	}
	n, err := s.ext.Notes.Get(ctx, *cur.TaskID)
	if err != nil || !s.chiefOffFor(ctx, n.OwnerID) {
		return 0, plugins.Message{}, "", false
	}
	m, err := s.ext.Plugins.Requeue(ctx, id)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		return http.StatusNotFound, plugins.Message{}, "No such message.", true
	case errors.Is(err, plugins.ErrNotRetryable):
		return http.StatusConflict, plugins.Message{}, "That message cannot be retried: " +
			strings.TrimPrefix(err.Error(), plugins.ErrNotRetryable.Error()+": ") + ".", true
	default:
		s.logger.Printf("plugins: retry %d: %v", id, err)
		return http.StatusInternalServerError, plugins.Message{}, "The retry could not be recorded.", true
	}
	p, err := s.ext.Plugins.Plugin(ctx, m.PluginID)
	if err != nil {
		s.logger.Printf("plugins: retry %d: read plugin %d: %v", id, m.PluginID, err)
		return http.StatusInternalServerError, plugins.Message{}, "The retry could not be recorded.", true
	}
	on, err := s.liveOnTask(ctx, n.OwnerID, n.ID)
	if err != nil {
		s.logger.Printf("plugins: retry %d: agents on task %d: %v", id, n.ID, err)
	}
	s.taskWithoutChief(context.WithoutCancel(ctx), p, n, m, on, noticeAssigned, taskNoticeEvent{})
	s.attentionChanged(n.OwnerID, unroutedTaskKey(m.ID))
	s.logger.Printf("plugins: message %d requeued by its owner; the chief is off, so muster placed task %d", m.ID, n.ID)
	return http.StatusAccepted, m, "", true
}

// handoffWithoutChief is officer_task_handoff for an owner whose chief is off
// (or absent): the same checks and the same hand-off row and audit, then the
// owner's start card (raiseOwnerStartCard) in place of the chief — with the
// officer's target and repository when it named them, muster's first target
// otherwise. The row is stamped delivered (a targeted one in its insert, an
// untargeted one at once, MarkHandoffTurn), so the sweep never holds it for a
// chief that is off. A card muster could not raise undoes the row.
func (s *Server) handoffWithoutChief(octx context.Context, a agents.Agent, o officers.Officer, taskID int64, why, target, repo string) string {
	if target != "" {
		// The owner's targets now (handoffTargetRefusal reads the chief only for
		// a team's rule: the owner's own row stands in for it).
		if why := s.handoffTargetRefusal(octx, agents.Agent{OwnerID: o.Owner}, target, repo); why != "" {
			return toolErr("%s", why)
		}
	}
	h, err := s.officerStore.RecordHandoff(octx, builtin.Handoff{Owner: o.Owner, Officer: o.ID, TaskID: taskID, Instance: a.Name, Why: why,
		Targeted: target != ""})
	switch {
	case err == nil:
	case errors.Is(err, builtin.ErrHandoffNotOurs):
		return noSuchTask(taskID)
	case errors.Is(err, builtin.ErrHandoffFinished):
		return toolErr("task %d is complete: there is nothing to hand off", taskID)
	case errors.Is(err, builtin.ErrHandoffTaken):
		return toolErr("task %d was already handed off: do not hand it off again", taskID)
	case errors.Is(err, builtin.ErrHandoffNeedsTarget):
		return toolErr("task %d was handed off without a target before: hand it off again only with a target, or leave it on the board", taskID)
	case errors.Is(err, builtin.ErrHandoffDailyCap):
		return toolErr("you have handed %d tasks off in the last 24 hours, the most allowed: leave this one on the board", officers.MaxHandoffsPerDay)
	default:
		s.logger.Printf("officers: %s %s %d: %v", a.Name, officers.ToolTaskHandoff, taskID, err)
		return toolErr("the hand-off could not be recorded")
	}
	if target == "" {
		if _, err := s.officerStore.MarkHandoffTurn(octx, h.ID); err != nil {
			s.logger.Printf("officers: hand-off %d: stamp it delivered: %v", h.ID, err)
		}
	}
	n, err := s.ext.Notes.Get(octx, taskID)
	var ask attention.Ask
	if err == nil {
		what := ui.OfficerSourceName(o.ID) + " handed you this task: " + fence.Sanitize(fence.Cut(h.Why, 300))
		ask, err = s.raiseOwnerStartCard(octx, n, plugins.OwnerStartCard{Source: "officer:" + o.ID, Target: target, Repo: repo,
			Handoff: h.ID, Officer: o.ID, Why: h.Why}, ownerStartAddendum(what))
	}
	if err != nil {
		if derr := s.officerStore.DeleteHandoff(context.WithoutCancel(octx), h.ID); derr != nil {
			s.logger.Printf("ERROR officers: hand-off %d: undo after a refused card: %v", h.ID, derr)
		}
		s.logger.Printf("officers: %s hand-off of task %d: no card: %v", a.Name, taskID, err)
		return toolErr("muster could not put the task in front of your owner: nothing was handed off; leave it on the board")
	}
	s.auditOfficerHandoff(octx, a, o, h, map[string]any{"target": target, "repo": repo, "card": ask.ID, "chief": "off"})
	s.logger.Printf("officers: %s handed task %d to its owner's start card %d (hand-off %d, chief off)", a.Name, taskID, ask.ID, h.ID)
	return toolJSON(map[string]any{"handoff_id": h.ID, "task_id": taskID, "status": "card filed for your owner", "target": target,
		"note": "your owner's chief is off, so muster put the task to your owner on a card (Start agent, or Dismiss). Nothing has started: " +
			"do not say it has. When the task is finished muster queues you its " + officers.TaskDoneKind + " item; until then, do not hand it off again."})
}
