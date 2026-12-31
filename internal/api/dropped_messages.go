package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/plugins"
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
//   - The second time its owner is told: muster's own ask about the message, listed on
//     the Asks page like one it could not route. One a message, by the store's rule (an
//     ask about it is an end) and the database's index. Like those it is not pushed,
//     unless a PERSON wrote to the owner directly (pushDropped).
//   - A message nobody can reply to, or that its plugin calls a status, is never brought
//     to the owner: the second time muster settles it, saying why.
//
// 🔴 A CHIEF THAT CANNOT SAY "NOTHING NEEDED" IS LEFT ALONE. The Docker Compose chief
// has no plugin_message_settle, so for it every message that needs nothing would look
// dropped, and each would cost a turn and an ask.
//
// Safe to run in several servers and across a restart: nothing is kept in memory, and
// each step is taken under the message's row lock or an index.
// ---------------------------------------------------------------------------

// droppedStore is the store's half (plugins.PGStore); a store without it, a test's,
// has no net.
type droppedStore interface {
	DroppedMessages(ctx context.Context, asOf time.Time, limit int) ([]plugins.DroppedMessage, error)
	HandBackDropped(ctx context.Context, id int64, asOf time.Time) (bool, error)
	ClaimDropPush(ctx context.Context, id int64) (bool, error)
}

// droppedBatch is how many one sweep reads.
const droppedBatch = 50

// sweepDroppedMessages is one pass of the net, for every owner.
func (s *Server) sweepDroppedMessages(ctx context.Context) {
	st, ok := s.ext.Plugins.(droppedStore)
	if !ok || s.ext.Attention == nil || s.ext.Agents == nil || s.pluginDeliverer == nil {
		return
	}
	asOf := s.unroutedNowTime()
	ctx = withPRReadBudget(ctx, prReadsPerPass) // settleClosedPRMessage's GitHub reads, this pass
	due, err := st.DroppedMessages(ctx, asOf, droppedBatch)
	if err != nil {
		s.logger.Printf("plugins: the messages nothing came of: %v", err)
		return
	}
	redeliver := map[int64]bool{} // owners
	for _, d := range due {
		octx := s.attentionPrincipal(ctx, d.OwnerID)
		if !s.chiefTurnOver(octx, d.Message) || s.confirmingRoute(octx, d.OwnerID, "message_id", d.ID) ||
			s.settleClosedPRMessage(octx, d.Message, closedPRViaAsk) {
			continue
		}
		chief, cerr := s.turnChief(octx)
		switch {
		case cerr != nil && !errors.Is(cerr, ErrNoChief) && !errors.Is(cerr, ErrChiefOff):
			s.logger.Printf("plugins: message %d: resolve the chief: %v", d.ID, cerr)
			continue // the next pass
		case cerr == nil && !s.ChiefTurnTools(octx, chief).Has(pluginMessageSettleToolName):
			continue
		}
		if cerr == nil && !d.HandedBack && d.Status != plugins.StatusRefused {
			back, err := st.HandBackDropped(octx, d.ID, asOf)
			if err != nil {
				s.logger.Printf("plugins: message %d: hand it back to the chief: %v", d.ID, err)
			} else if back {
				s.logger.Printf("plugins: message %d: the chief's turn ended with nothing recorded for it; handed back, once", d.ID)
				redeliver[d.OwnerID] = true
			}
			continue
		}
		s.endDroppedMessage(octx, d)
	}
	for owner := range redeliver {
		// Its queue, oldest first, one turn at a time.
		s.retryQueuedForOwner(s.attentionPrincipal(ctx, owner), owner)
	}
}

// endDroppedMessage is what becomes of a message the chief will not be handed again.
// octx acts as its owner.
func (s *Server) endDroppedMessage(octx context.Context, d plugins.DroppedMessage) {
	if d.NoReply || messageNeedsNoAnswer(d.Message) {
		settler, ok := s.ext.Plugins.(plugins.PRReviewSettler)
		if !ok {
			return
		}
		reason := plugins.SettledByMuster + "your chief had it and recorded nothing for it, and it asks for no reply"
		if err := settler.SettleAsMuster(octx, d.ID, reason, "dropped"); err != nil {
			s.logger.Printf("plugins: message %d: settle it: %v", d.ID, err)
		}
		return
	}
	question, headline := s.droppedQuestion(octx, d)
	ask, err := s.fileMessageAsk(octx, d.Message, question, headline)
	switch {
	case errors.Is(err, attention.ErrTooMany): // the next pass, once there is room
	case err != nil:
		s.logger.Printf("plugins: message %d: tell its owner it was dropped: %v", d.ID, err)
	default:
		s.logger.Printf("plugins: message %d: the chief did not deal with it; its owner is told", d.ID)
		if ask.ID > 0 && d.HumanConversation {
			s.pushDropped(octx, d.ID, ask)
		}
	}
}

// pushDropped tells the owner's devices of ask, about a person's dropped message.
//
// 🔴 THE ONE EXCEPTION TO push_quiet.go. An ask about a message nothing routed is not
// pushed: the chief looked at it. Here nobody did, twice, and a person who wrote to the
// owner directly may be waiting. What says a person did is the plugin's own
// human_conversation; a verified sender does not, being a bot or a channel as often.
//
// Once a message, ever (plugins.PGStore.ClaimDropPush): not from another server, after a
// restart, or for a second ask. Its suggested replies send no update either (repushAsk).
func (s *Server) pushDropped(octx context.Context, messageID int64, ask attention.Ask) {
	st, ok := s.ext.Plugins.(droppedStore)
	if !ok {
		return
	}
	won, err := st.ClaimDropPush(octx, messageID)
	if err != nil {
		s.logger.Printf("plugins: message %d: its owner's devices are not told: %v", messageID, err)
	}
	if won {
		s.attentionNotify(ask.Owner, s.askPushItem(octx, ask))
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
