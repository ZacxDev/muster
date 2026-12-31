package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// ---------------------------------------------------------------------------
// THE CHIEF TOOK A MESSAGE AND DROPPED IT
// (docs/plugins.md#a-message-the-chiefs-turn-ended-without). A task has had this net
// since task_turn_ended.go. This is the message's, for every plugin: what counts as
// dropped is the store's one rule (plugins.DroppedMessages), and when the chief's turn
// is over is the task net's (chiefTurnOver).
//
//   - The first time, the message goes back to the chief, once ever, in a turn that says
//     its earlier one ended without dealing with it. That turn is the only model call
//     this costs.
//   - 🔴 NOT WHEN ITS TURN CHANGED SOMETHING that names no message (a comment, a page, a
//     request to a session: chief_turn_acts.go). Another turn could do that twice, so the
//     owner is told instead. This holds for a turn that was cut off as well.
//   - The second time its owner is told: muster's own ask about the message, listed on
//     the Asks page like one it could not route. One a message, by the store's rule (an
//     ask about it is an end) and the database's index. Like those it is not pushed,
//     unless a PERSON wrote to the owner directly (pushDropped).
//   - A message nobody can reply to, or that its plugin calls a status, is never brought
//     to the owner: the second time muster settles it, saying why.
//
// 🔴 NOTHING FOUND IS FORGOTTEN. A message handed back stays queued until the chief takes
// it: each pass tries again. One its owner cannot be asked about yet (their asks are at
// the cap) is kept (KeepDropped) and tried again, however old it gets.
//
// 🔴 A CHIEF THAT CANNOT SAY "NOTHING NEEDED" IS LEFT ALONE. The Docker Compose chief
// has no plugin_message_settle, so for it every message that needs nothing would look
// dropped, and each would cost a turn and an ask.
//
// Safe to run in several servers and across a restart: nothing is kept in memory, and
// each step reads the rule again under the message's row lock.
// ---------------------------------------------------------------------------

// droppedStore is the store's half (plugins.PGStore); a store without it, a test's,
// has no net.
type droppedStore interface {
	DroppedMessages(ctx context.Context, asOf time.Time, limit int) ([]plugins.DroppedMessage, error)
	HandBackDropped(ctx context.Context, id int64, asOf time.Time) (bool, error)
	TellDropped(ctx context.Context, id int64, asOf time.Time, file func() error) (bool, error)
	StillDropped(ctx context.Context, id int64, asOf time.Time) (bool, error)
	KeepDropped(ctx context.Context, id int64, asOf time.Time) error
	DropPushesOwed(ctx context.Context) ([]int64, error)
	ClaimDropPushes(ctx context.Context, asOf time.Time, window time.Duration) ([]int64, error)
	LastDropPush(ctx context.Context, id int64) (bool, error)
	AbandonedDeliveries(ctx context.Context, asOf time.Time, limit int) ([]plugins.Message, error)
	RecoverAbandoned(ctx context.Context, id int64, asOf time.Time) (bool, error)
}

const (
	// droppedBatch is how many of each owner's one sweep reads.
	droppedBatch = 50
	// dropPushWindow is how long after telling an owner's devices of dropped messages the
	// next ones wait, to be told of together.
	dropPushWindow = 30 * time.Minute
	// hostTurnStuck is how long a chief's window on a machine may be at work before its
	// owner is told of a message it was given, which is not handed back meanwhile.
	hostTurnStuck = 12 * time.Hour
)

// sweepDroppedMessages is one pass of the net, for every owner.
func (s *Server) sweepDroppedMessages(ctx context.Context) {
	st, ok := s.ext.Plugins.(droppedStore)
	if !ok || s.ext.Attention == nil || s.ext.Agents == nil || s.pluginDeliverer == nil {
		return
	}
	asOf := s.unroutedNowTime()
	s.recoverAbandonedDeliveries(ctx, st, asOf)
	ctx = withPRReadBudget(ctx, prReadsPerPass) // settleClosedPRMessage's GitHub reads, this pass
	due, err := st.DroppedMessages(ctx, asOf, droppedBatch)
	if err != nil {
		s.logger.Printf("plugins: the messages nothing came of: %v", err)
	}
	redeliver := map[int64]bool{} // owners
	capped := map[int64]int{}     // owners whose asks are at the cap, and their messages that wait
	for _, d := range due {
		octx := s.attentionPrincipal(ctx, d.OwnerID)
		over, stuck := s.messageTurnOver(octx, d.Message)
		if !over && !stuck || s.confirmingRoute(octx, d.OwnerID, "message_id", d.ID) ||
			s.settleClosedPRMessage(octx, d.Message, closedPRViaAsk) {
			continue
		}
		chief, cerr := s.turnChief(octx)
		switch {
		case cerr != nil && !errors.Is(cerr, ErrNoChief): // turned off is an ErrNoChief too
			s.logger.Printf("plugins: message %d: resolve the chief: %v", d.ID, cerr)
			continue // the next pass
		case cerr == nil && d.Status == plugins.StatusQueued:
			redeliver[d.OwnerID] = true // handed back, and the chief has not taken it yet
			s.keepDropped(octx, st, d.ID, asOf)
			continue
		case cerr == nil && !d.HandedBack && !s.ChiefTurnTools(octx, chief).Has(pluginMessageSettleToolName):
			continue
		}
		if cerr == nil && over && !d.HandedBack && !d.Acted && d.Status != plugins.StatusRefused {
			back, err := st.HandBackDropped(octx, d.ID, asOf)
			if err != nil {
				s.logger.Printf("plugins: message %d: hand it back to the chief: %v", d.ID, err)
			} else if back {
				s.logger.Printf("plugins: message %d: the chief's turn ended with nothing recorded for it; handed back, once", d.ID)
				redeliver[d.OwnerID] = true
			}
			continue
		}
		if capped[d.OwnerID] > 0 && !settledNotAsked(d.Message) || errors.Is(s.endDroppedMessage(octx, d), attention.ErrTooMany) {
			capped[d.OwnerID]++
			s.keepDropped(octx, st, d.ID, asOf)
		}
	}
	for owner, n := range capped {
		// One line an owner and pass, not one a message.
		s.logger.Printf("plugins: owner %d: %d message(s) the chief did not deal with wait for an ask: the owner's open asks are at the cap (%d)",
			owner, n, attention.MaxOpenPerOwner)
	}
	s.pushDropped(ctx, st, asOf)
	for owner := range redeliver {
		// Its queue, oldest first, one turn at a time.
		s.retryQueuedForOwner(s.attentionPrincipal(ctx, owner), owner)
	}
}

// keepDropped keeps message id in the net (plugins.PGStore.KeepDropped).
func (s *Server) keepDropped(octx context.Context, st droppedStore, id int64, asOf time.Time) {
	if err := st.KeepDropped(octx, id, asOf); err != nil {
		s.logger.Printf("plugins: message %d: keep it for the next pass: %v", id, err)
	}
}

// recoverAbandonedDeliveries settles, as unconfirmed, what a server that died was
// delivering (plugins.PGStore.AbandonedDeliveries), so the net sees it.
func (s *Server) recoverAbandonedDeliveries(ctx context.Context, st droppedStore, asOf time.Time) {
	left, err := st.AbandonedDeliveries(ctx, asOf, droppedBatch)
	if err != nil {
		s.logger.Printf("plugins: the deliveries a dead process left: %v", err)
	}
	for _, m := range left {
		if ok, err := st.RecoverAbandoned(s.attentionPrincipal(ctx, m.OwnerID), m.ID, asOf); err != nil {
			s.logger.Printf("plugins: message %d: settle the delivery a dead process left: %v", m.ID, err)
		} else if ok {
			s.logger.Printf("plugins: message %d: left mid-turn by a dead process; settled unconfirmed", m.ID)
		}
	}
}

// messageTurnOver reports whether the chief's turn on message m is over: always for a chief
// in a container, whose delivery holds the turn, and for one that is gone. For one on a
// machine, once its window is idle again.
//
// 🔴 NEVER WHILE THE WINDOW IS SEEN AT WORK, however long: a second turn would do its work
// twice. stuck is that, for hostTurnStuck. When the window cannot be seen the turn is taken
// for over after hostTaskTurnMax; if it was not, its late call is still accepted
// (takeBackLateCall).
func (s *Server) messageTurnOver(ctx context.Context, m plugins.Message) (over, stuck bool) {
	if m.AgentID == nil || m.Status == plugins.StatusRefused || m.LastAttemptAt == nil {
		return true, false
	}
	chief, err := s.ext.Agents.Get(ctx, *m.AgentID)
	if err != nil {
		return false, false // the next pass: its row, or m without it
	}
	if chief.RunsOnHost == "" {
		return true, false
	}
	since := s.unroutedNowTime().Sub(*m.LastAttemptAt)
	if since < hostTaskTurnGrace {
		return false, false
	}
	if s.ext.ChiefHost != nil && s.ext.Mirror != nil {
		rec, err := s.ext.ChiefHost.HostChief(ctx, m.OwnerID)
		if err != nil {
			return false, false
		}
		if rec.Window != "" {
			as := s.ext.Mirror.AgentState(ctx, rec.Host, mirror.AgentSpawnSession, rec.Window)
			if hostChiefIdleRefusal(rec, as) == nil {
				return true, false
			}
			if _, idle := as.IdleSince(); !idle && as.Unknown == nil && as.Status != "" && as.Shows(rec.Session) {
				return false, since >= hostTurnStuck
			}
		}
	}
	return since >= hostTaskTurnMax, false
}

// settledNotAsked is whether muster settles message m itself rather than ask its owner.
func settledNotAsked(m plugins.Message) bool { return m.NoReply || messageNeedsNoAnswer(m) }

// endDroppedMessage is what becomes of a message the chief will not be handed again.
// octx acts as its owner. ErrTooMany: the owner has no room for the ask now.
func (s *Server) endDroppedMessage(octx context.Context, d plugins.DroppedMessage) error {
	st, ok := s.ext.Plugins.(droppedStore)
	if !ok {
		return nil
	}
	asOf := s.unroutedNowTime()
	if settledNotAsked(d.Message) {
		settler, ok := s.ext.Plugins.(plugins.PRReviewSettler)
		if !ok {
			return nil
		}
		// Not under the lock: the settle takes it itself, and keeps an earlier reason.
		still, err := st.StillDropped(octx, d.ID, asOf)
		if still && err == nil {
			err = settler.SettleAsMuster(octx, d.ID, plugins.SettledByMuster+"your chief had it and recorded nothing for it, and it asks for no reply", "dropped")
		}
		if err != nil {
			s.logger.Printf("plugins: message %d: settle it: %v", d.ID, err)
		}
		return err
	}
	question, headline := s.droppedQuestion(octx, d)
	told, err := st.TellDropped(octx, d.ID, asOf, func() error { return s.raiseMessageAsk(octx, d.Message, question, headline) })
	switch {
	case errors.Is(err, attention.ErrTooMany): // the sweep keeps it, and says so
	case err != nil:
		s.logger.Printf("plugins: message %d: tell its owner it was dropped: %v", d.ID, err)
	case told:
		s.logger.Printf("plugins: message %d: the chief did not deal with it; its owner is told", d.ID)
	}
	return err
}

// pushDropped tells each owner's devices of the asks about persons' dropped messages.
//
// 🔴 THE ONE EXCEPTION TO push_quiet.go. An ask about a message nothing routed is not
// pushed: the chief looked at it. Here nobody dealt with it, and a person who wrote to the
// owner directly may be waiting. What says a person did is the plugin's own
// human_conversation; a verified sender does not, being a bot or a channel as often.
//
// Once a message, ever, and one notification for all that are dropped within
// dropPushWindow (plugins.PGStore.ClaimDropPushes): not from another server, after a
// restart, or for a second ask, and an outage is not a notification a message. Their
// suggested replies send no update either (repushAsk).
func (s *Server) pushDropped(ctx context.Context, st droppedStore, asOf time.Time) {
	owners, err := st.DropPushesOwed(ctx)
	if err != nil {
		s.logger.Printf("plugins: whose devices to tell of a dropped message: %v", err)
	}
	for _, owner := range owners {
		octx := s.attentionPrincipal(ctx, owner)
		asks, err := st.ClaimDropPushes(octx, asOf, dropPushWindow)
		if err != nil {
			s.logger.Printf("plugins: owner %d: their devices are not told of a dropped message: %v", owner, err)
		}
		switch len(asks) {
		case 0:
		case 1:
			ask, err := s.ext.Attention.Get(octx, asks[0])
			if err != nil {
				s.logger.Printf("plugins: ask %d: its owner's devices are not told: %v", asks[0], err)
				continue
			}
			s.attentionNotify(owner, s.askPushItem(octx, ask))
		default:
			s.goNotify(owner, push.EventAttention, droppedPush(len(asks)), nil)
		}
	}
}

// droppedPushTag is the notification about several dropped messages.
var droppedPushTag = attentionTag("dropped")

// droppedPush is the one notification about n persons' dropped messages: how many. A tap
// opens the Asks page, where each is.
func droppedPush(n int) RouterNotification {
	return RouterNotification{Type: attentionNotificationType, ID: droppedPushTag, Tag: droppedPushTag,
		Title: strconv.Itoa(n) + " messages from people were not dealt with",
		Body:  "They wrote to you directly and your chief did not deal with them. Each one is on your Asks page.",
		Data:  map[string]string{"url": attentionPath}}
}

// clearDroppedPush withdraws the one notification about several dropped messages once
// ask a, just settled, was the last open one its owner's devices were told of.
func (s *Server) clearDroppedPush(a attention.Ask) {
	st, ok := s.ext.Plugins.(droppedStore)
	if !ok || !mustersRoutingAsk(a) {
		return
	}
	last, err := st.LastDropPush(s.attentionPrincipal(context.Background(), a.Owner), a.PluginMessageID)
	if err != nil {
		s.logger.Printf("plugins: message %d: whether to withdraw its notification: %v", a.PluginMessageID, err)
	}
	if last {
		s.goNotify(a.Owner, push.EventResolved, RouterNotification{Type: push.TypeResolved, ID: droppedPushTag, Tag: droppedPushTag, unmuted: true}, nil)
	}
}

// droppedQuestion is the owner's ask about dropped message d, and its headline: who
// wrote and about what first, as every ask about a message (messageHeadline).
func (s *Server) droppedQuestion(ctx context.Context, d plugins.DroppedMessage) (question, headline string) {
	head := messageHeadline(s.pluginLabel(ctx, d.Message), d.Message)
	why := "Your chief got this message and did not deal with it: it was not sent to a session, no reply was drafted, nothing was filed, " +
		"and it was not marked as needing nothing."
	switch {
	case d.Status == plugins.StatusRefused:
		why = "This message could not be put in front of your chief, so nobody has dealt with it."
	case d.Status == plugins.StatusQueued:
		why += " It waits to be given to your chief again, which takes no messages now."
	case d.Acted && !d.HandedBack:
		why += " Your chief did do something else in that turn, which may have been about it, so muster did not give it the message again."
	case d.HandedBack:
		why += " muster gave it to your chief a second time, with the same result."
	}
	return fence.Cut(head+"\n\n"+why+"\n\n"+messageAskBody(d.Message), attention.MaxQuestionRunes), head
}

// confirmingRoute reports whether a confirmation the owner has not given yet would hand
// owner's item, named by argument arg (task_id, message_id), to a session or an agent (a
// chief that asks before it acts): it is an answer in front of them already.
func (s *Server) confirmingRoute(ctx context.Context, owner int64, arg string, id int64) bool {
	for _, card := range s.hostDecisions.routing(owner, arg, id) {
		if a, err := s.ext.Attention.Get(ctx, card); err == nil && a.Status == attention.Open {
			return true
		}
	}
	return false
}

// routing is the confirmation cards whose pending decision hands owner's item, the one
// argument arg names, to a session or an agent. A card may have ended since: its own
// state says.
func (h *hostDecisions) routing(owner int64, arg string, id int64) []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []int64
	for card, d := range h.pending {
		if d.owner != owner || (d.tool != routeToSessionToolName && d.tool != taskForwardTool) {
			continue
		}
		var in map[string]json.RawMessage
		if json.Unmarshal([]byte(orEmptyJSON(d.args)), &in) == nil && string(in[arg]) == strconv.FormatInt(id, 10) {
			out = append(out, card)
		}
	}
	return out
}
