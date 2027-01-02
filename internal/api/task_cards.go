package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// AN ASSIGNED TASK'S CARD STAYS UNTIL THE TASK IS DEALT WITH
// (docs/attention.md "A task's card stays").
//
// The "Task #N needs you" card used to expire after a day, and nothing looked at the
// task again: unansweredTaskEvent skips any task that had a card. Now the card of a
// task a plugin handed over as ASSIGNED, with nobody on it, has no deadline
// (attention.New.StaysOpen), and the attention sweep:
//
//   - closes it once the task is with somebody, finished, dismissed or no longer the
//     owner's (closeDoneTaskCards);
//   - opens again, WITHOUT A NOTIFICATION, a card that expired and left its task with
//     nothing (reopenLapsedTaskCards): the cards filed before this, and one filed while
//     somebody had the task who has since gone.
//
// 🔴 ONE STAYING CARD PER TASK. A question asked while one is open, and a card about a
// task somebody already has, keep the ordinary day.
// ---------------------------------------------------------------------------

// taskCardStore reads the tasks whose card stays or comes back (plugins.PGStore).
type taskCardStore interface {
	TaskAssigned(ctx context.Context, taskID int64) (bool, error)
	LapsedTaskCards(ctx context.Context, limit int) ([]plugins.LapsedTaskCard, error)
	LapsedTaskStarts(ctx context.Context, limit int) ([]plugins.LapsedTaskCard, error)
	LapsedStartReturns(ctx context.Context, askID, taskID int64) (bool, error)
}

// lapsedTaskCardBatch is how many one sweep reads.
const lapsedTaskCardBatch = 200

// taskPlaced reports whether somebody has task n now: a claim, an open route to a
// session, or an agent on it (starting, running or asleep) other than chiefID. ctx acts
// as n's owner.
func (s *Server) taskPlaced(ctx context.Context, n notes.Note, chiefID int64) (bool, error) {
	if len(notes.Claims(s.releaseEndedClaimsOf(ctx, n))) > 0 {
		return true, nil
	}
	if open, err := s.taskRouteOpen(ctx, n.ID); err != nil || open {
		return open, err
	}
	on, err := s.liveOnTask(ctx, n.OwnerID, n.ID)
	if err != nil {
		return false, err
	}
	for _, a := range on {
		if a.ID != chiefID && (agentLive(a.Status) || a.Asleep()) {
			return true, nil
		}
	}
	if st := s.hostDispatches(); st != nil {
		rows, err := st.RunningHostDispatchesForTask(ctx, n.ID)
		return len(rows) > 0, err
	}
	return false, nil
}

// openTaskCard is task taskID's open staying card, ok false for none.
func (s *Server) openTaskCard(ctx context.Context, taskID int64) (attention.Ask, bool, error) {
	open, err := s.ext.Attention.OpenForTask(ctx, taskID)
	for _, a := range open {
		if a.StaysOpen() {
			return a, true, nil
		}
	}
	return attention.Ask{}, false, err
}

// taskCardStays reports whether a card raised about n now has no deadline. A read that
// fails says no: the card then lasts a day, and the sweep brings it back.
func (s *Server) taskCardStays(ctx context.Context, n notes.Note, chiefID int64) bool {
	st, ok := s.ext.Plugins.(taskCardStore)
	if !ok {
		return false
	}
	assigned, err := st.TaskAssigned(ctx, n.ID)
	if err == nil && !assigned {
		return false
	}
	placed, carded := false, false
	if err == nil {
		placed, err = s.taskPlaced(ctx, n, chiefID)
	}
	if err == nil {
		_, carded, err = s.openTaskCard(ctx, n.ID)
	}
	if err != nil {
		s.logger.Printf("task cards: task %d: whether its card stays: %v", n.ID, err)
		return false
	}
	return !placed && !carded
}

// taskCardOver is why card a's task no longer needs its owner, "" while it does. ctx
// acts as the owner.
func (s *Server) taskCardOver(ctx context.Context, a attention.Ask) (string, error) {
	if a.TaskID <= 0 {
		return "deleted", nil
	}
	n, err := s.ext.Notes.Get(ctx, a.TaskID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "dismissed", nil
	case err != nil:
		return "", err
	case n.OwnerID != a.Owner:
		return "no longer the owner's", nil
	case n.Status == notes.StatusComplete:
		return "finished", nil
	}
	if placed, err := s.taskPlaced(ctx, n, a.Asker.AgentID); err != nil || !placed {
		return "", err
	}
	return "with somebody", nil
}

// closeTaskCardIfOver withdraws card a once its task no longer needs its owner.
func (s *Server) closeTaskCardIfOver(ctx context.Context, a attention.Ask) {
	why, err := s.taskCardOver(ctx, a)
	if err == nil && why != "" {
		_, err = s.cancelAsk(attention.WithCancelActor(ctx, attention.CancelledBySystem), a.ID)
		if errors.Is(err, attention.ErrNotOpen) {
			return // answered or dismissed meanwhile
		}
		if err == nil {
			s.logger.Printf("task cards: ask %d closed: task %d is %s", a.ID, a.TaskID, why)
		}
	}
	if err != nil {
		s.logger.Printf("task cards: ask %d about task %d: %v", a.ID, a.TaskID, err)
	}
}

// closeDoneTaskCards closes every staying card whose task no longer needs its owner.
func (s *Server) closeDoneTaskCards(ctx context.Context) {
	if s.ext.Attention == nil || s.ext.Notes == nil || s.ext.Agents == nil {
		return
	}
	cards, err := s.ext.Attention.StayingCards(ctx)
	if err != nil {
		s.logger.Printf("task cards: the open ones: %v", err)
		return
	}
	for _, a := range cards {
		s.closeTaskCardIfOver(s.attentionPrincipal(ctx, a.Owner), a)
	}
}

// reopenLapsedTaskCards opens again every card that expired and left its assigned task
// with nothing (plugins.LapsedTaskCards). 🔴 NEVER askFiled: no notification; the
// owner's open pages redraw, and that is all.
func (s *Server) reopenLapsedTaskCards(ctx context.Context) {
	st, ok := s.ext.Plugins.(taskCardStore)
	if !ok || s.ext.Attention == nil || s.ext.Notes == nil || s.ext.Agents == nil {
		return
	}
	lapsed, err := st.LapsedTaskCards(ctx, lapsedTaskCardBatch)
	if err != nil {
		s.logger.Printf("task cards: the expired ones: %v", err)
		return
	}
	for _, c := range lapsed {
		octx := s.attentionPrincipal(ctx, c.Owner)
		reopened, err := s.reopenTaskCard(octx, c.AskID)
		if err != nil {
			s.logger.Printf("task cards: ask %d about task %d: open it again: %v", c.AskID, c.TaskID, err)
		} else if reopened {
			s.logger.Printf("task cards: ask %d opened again: task %d was left with nothing", c.AskID, c.TaskID)
			s.attentionChanged(c.Owner, attentionAskKey(c.AskID))
		}
	}
}

// reopenTaskCard opens expired card id again while its task still needs its owner.
func (s *Server) reopenTaskCard(ctx context.Context, id int64) (bool, error) {
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if over, err := s.taskCardOver(ctx, a); err != nil || over != "" {
		return false, err
	}
	_, ok, err := s.ext.Attention.ReopenTaskCard(ctx, id)
	return ok, err
}

// The refusals of a button on a task's card that can no longer be carried out. Nothing
// is recorded and the card stays open.
const (
	taskCardTaskOver    = "Nothing was done: this task is finished, or somebody already has it. This card will close by itself."
	taskCardUnavailable = "Nothing was done: your chief can't do that now"
	taskCardPickAgain   = "Choose something else, write your own answer, or try again later."
	taskCardUnreadable  = "Nothing was done: muster could not check whether that is still possible. Try again."
)

// taskCardChoiceRefusal refuses a BUTTON of a staying card whose action the chief could
// not take now: the card can be answered days after it offered it. It asks the offer's
// own predicate (chiefTaskActions). nil for words the owner wrote, for every other ask,
// and for a card with no chief to act on it.
func (s *Server) taskCardChoiceRefusal(ctx context.Context, id int64, answer string) error {
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Status != attention.Open || !a.StaysOpen() || a.Asker.AgentID <= 0 {
		return nil // the store's Answer says what is wrong with the ask itself
	}
	want, tapped := sameWords(answer), false
	for _, o := range a.Options {
		tapped = tapped || sameWords(o) == want
	}
	if !tapped {
		return nil
	}
	unreadable := func(err error) error {
		s.logger.Printf("task cards: ask %d: whether its button still works: %v", id, err)
		return errReleaseRefused(taskCardUnreadable)
	}
	// As the card's owner, whoever answers: a team member's answer is judged by the
	// team's chief and its allowance, never the member's own.
	ctx = s.attentionPrincipal(ctx, a.Owner)
	over, err := s.taskCardOver(ctx, a)
	if err != nil {
		return unreadable(err)
	}
	if over != "" {
		return errReleaseRefused(taskCardTaskOver)
	}
	n, err := s.ext.Notes.Get(ctx, a.TaskID)
	if err != nil {
		return unreadable(err)
	}
	chief, err := s.ext.Agents.Get(ctx, a.Asker.AgentID)
	if err != nil {
		return unreadable(err)
	}
	acts, _, withheld, err := s.chiefTaskActions(ctx, chief, n)
	if err != nil {
		return unreadable(err)
	}
	// Compared by what it binds, so a button worded by an older release still matches.
	picked, bound := choiceOf(want)
	for _, x := range acts {
		if c, ok := choiceOf(x.Label); sameWords(x.Label) == want || (ok && bound && c == picked) {
			return nil
		}
	}
	msg := taskCardUnavailable
	if withheld != "" {
		msg += " (" + withheld + ")"
	}
	return errReleaseRefused(msg + ". " + taskCardPickAgain)
}

// taskCardLateAfter is how long after it was asked an answer to a task's card is handed
// over with lateTaskAnswerLine.
const taskCardLateAfter = 24 * time.Hour

// lateTaskAnswerLine tells the chief that answer a came long after its card, "" for any
// other answer.
func lateTaskAnswerLine(a attention.Ask) string {
	late := a.ResolvedAt.Sub(a.CreatedAt)
	if !a.StaysOpen() || late < taskCardLateAfter {
		return ""
	}
	return " You asked this " + strings.TrimSuffix(attentionAge(late), " ago") + " before the answer came, so read the task again first. " +
		"If what the answer picks is no longer possible, do nothing in its place: call task_route_attention again, saying what changed."
}

// What attention_wait says of a card that stays (askView).
const (
	stayingCardWaitNote = "This card has no deadline: it stays open until your owner answers or the task is dealt with, which can take days. " +
		"Stop waiting and end your turn; the answer will be delivered to you as a new message."
	stayingCardClosedNote = "Nobody answered this card: your owner dismissed it, or the task was finished, dismissed or taken by somebody. " +
		"Do nothing more about it."
)
