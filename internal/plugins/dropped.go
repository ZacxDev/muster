package plugins

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
)

// A MESSAGE THE CHIEF'S TURN DROPPED (docs/plugins.md
// #a-message-the-chiefs-turn-ended-without). The chief was handed the message, its
// turn ended, and nothing came of it: no route, no draft, nothing filed or asked, and
// no word that it needs nothing. Whoever wrote was never answered and the owner never
// knew. internal/api (dropped_messages.go) hands such a message back to the chief once,
// and tells the owner when that turn drops it too.
//
// Any plugin's message, unlike the "not acted on" ask (unrouted.go), which is about
// CapThreads plugins, waits 15 minutes and asks the owner at once. A message this
// handles has an ask or a settle by then, which that ask leaves alone.
//
// 🔴 ONLY MESSAGES HANDED OVER BY A SERVER THAT HAS THIS. RecordDelivery marks the
// delivery's audit row (detailWatched): a message from before has no mark, so a deploy
// raises nothing about a backlog. Nothing older than a day is looked at either
// (chiefTurnTaken).

// ActionHandedBack is the audit_log action of handing a dropped message back to the
// chief (object MessageObject): at most one a message, ever.
const ActionHandedBack = "plugin.handed_back"

// ActionDropPushed is the audit_log action of telling the owner's devices that the chief
// dropped a message (object MessageObject): at most one a message, ever.
const ActionDropPushed = "plugin.drop_pushed"

// detailWatched is the plugin.delivered audit detail that marks a delivery as one a
// drop is looked for on.
const detailWatched = "watched"

// How long after its delivery a message is left alone: the turn's own records are
// written by then. An unconfirmed one's turn was cut off, and the chief may still be
// working on it.
const (
	droppedAfter            = time.Minute
	droppedAfterUnconfirmed = 5 * time.Minute
)

// chiefTurnTaken is whether the chief took message or task event m, and its delivery
// ended, within the last day. THE ONE rule for that, a task's (unansweredTaskEvent)
// and a message's: a day, so that nothing long past is dug up. Whether the chief's
// turn is over as well is internal/api's to say (chiefTurnOver).
const chiefTurnTaken = `m.routed_to IS NULL AND m.agent_id IS NOT NULL AND m.status IN ('delivered', 'unconfirmed', 'refused')
	AND m.last_attempt_at > now() - interval '1 day'`

// askedInTurn: the chief itself asked its owner something in the turn that brought it
// m, in the chat its deliveries go to. A question names no message, so the turn is what
// ties them. For a chief in a container the turn is the delivery; for one on a machine
// the delivery is only the paste, and the turn runs until the next one.
const askedInTurn = `EXISTS (SELECT 1 FROM attention_asks a WHERE a.agent_id = m.agent_id AND a.owner_id = m.owner_id
		AND a.created_at >= m.last_attempt_at
		AND a.created_at <= CASE WHEN EXISTS (SELECT 1 FROM agents g WHERE g.id = m.agent_id AND g.runs_on_host <> '')
			THEN coalesce((SELECT min(n.last_attempt_at) FROM plugin_messages n WHERE n.agent_id = m.agent_id AND n.last_attempt_at > m.last_attempt_at), now())
			ELSE m.delivered_at END
		AND (a.asked_session IS NULL OR a.asked_session = (SELECT c.session_key FROM plugins p JOIN chat_sessions c ON c.id = p.chief_session_id WHERE p.id = m.plugin_id)))`

// messageHandled is THE ONE rule for whether something came of message m: everything
// that dispositions it (unrouted.go: settled with a reason, a live draft or route, a
// gated task citing it), and also a draft or a route that ENDED, since the chief did
// deal with the message and what became of that has its own way back to the chief or
// the owner; an ask about it, in any state; and a question the chief asked in its turn.
var messageHandled = `(` + dispositioned + `
	OR EXISTS (SELECT 1 FROM plugin_reply_drafts d WHERE d.message_id = m.id)
	OR EXISTS (SELECT 1 FROM session_routes r WHERE r.plugin_message_id = m.id)
	OR EXISTS (SELECT 1 FROM attention_asks a WHERE a.plugin_message_id = m.id)
	OR ` + askedInTurn + `)`

// handedBack: m was handed back to the chief already. The bound on at lets the read
// use audit_log's index instead of the whole trail.
const handedBack = `EXISTS (SELECT 1 FROM audit_log h WHERE h.user_id = m.owner_id AND h.at >= m.created_at
	AND h.action = '` + ActionHandedBack + `' AND h.object = 'plugin_message:' || m.id)`

// droppedMessage is whether message m, delivered at or before the cutoffs $1 (an
// unconfirmed one: $2), was dropped: the chief took it and nothing came of it.
var droppedMessage = `m.task_id IS NULL AND ` + chiefTurnTaken + ` AND m.settle_reason IS NULL
	AND m.delivered_at <= CASE m.status WHEN 'unconfirmed' THEN $2::timestamptz ELSE $1::timestamptz END
	AND NOT ` + revokedPlugin + ` AND NOT ` + resumeHolds + ` AND NOT ` + messageHandled + `
	AND EXISTS (SELECT 1 FROM audit_log w WHERE w.user_id = m.owner_id AND w.at >= m.last_attempt_at
		AND w.action = 'plugin.delivered' AND w.object = 'plugin_message:' || m.id AND w.detail->>'` + detailWatched + `' = 'true')`

// DroppedMessage is a message the chief's turn dropped, and whether it is the turn
// after it was handed back.
type DroppedMessage struct {
	Message
	HandedBack bool
}

// DroppedMessages is every owner's dropped messages as of asOf, oldest first, at most
// limit. Under the system scope (internal/authz's ledger names it): each is then dealt
// with as its owner.
func (s *PGStore) DroppedMessages(ctx context.Context, asOf time.Time, limit int) ([]DroppedMessage, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT `+prefixed("m", messageCols)+`, `+handedBack+` FROM plugin_messages m
		WHERE `+droppedMessage+` ORDER BY m.id LIMIT $3`, asOf.Add(-droppedAfter), asOf.Add(-droppedAfterUnconfirmed), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (DroppedMessage, error) {
		var d DroppedMessage
		var st string
		err := row.Scan(append(messageDest(&d.Message, &st), &d.HandedBack)...)
		d.Status = Status(st)
		return d, err
	})
}

// HandBackDropped puts the principal's dropped message id back in the chief's queue,
// as Requeue does, and records it (ActionHandedBack): reports whether it did. false for
// one that is not dropped any more, or was handed back before.
//
// 🔴 ONCE, HELD HERE: the message's row is locked first and the rule read after it, so
// of two servers, or a server and the chief's own late action, one wins and the other
// sees what it wrote.
func (s *PGStore) HandBackDropped(ctx context.Context, id int64, asOf time.Time) (bool, error) {
	done := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM plugin_messages WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE plugin_messages m SET status = 'queued', agent_id = NULL, delivered_at = NULL
			WHERE m.id = $3 AND m.status <> 'refused' AND NOT `+handedBack+` AND `+droppedMessage,
			asOf.Add(-droppedAfter), asOf.Add(-droppedAfterUnconfirmed), id)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		done = true
		return audit(ctx, tx, ActionHandedBack, MessageObject(id), nil)
	})
	return done && err == nil, err
}

// ClaimDropPush reports whether the caller is the one to push that the principal's
// message id was dropped, and records it (ActionDropPushed). 🔴 UNDER THE MESSAGE'S ROW
// LOCK, BEFORE THE PUSH: a server that stops in between loses the push, and none is ever
// sent twice.
func (s *PGStore) ClaimDropPush(ctx context.Context, id int64) (bool, error) {
	won := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM plugin_messages WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		var pushed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_messages m JOIN audit_log p ON p.user_id = m.owner_id AND p.at >= m.created_at
			AND p.action = '`+ActionDropPushed+`' AND p.object = 'plugin_message:' || m.id WHERE m.id = $1)`, id).Scan(&pushed); err != nil || pushed {
			return err
		}
		won = true
		return audit(ctx, tx, ActionDropPushed, MessageObject(id), nil)
	})
	return won && err == nil, err
}

// WasHandedBack reports whether the principal's message id was handed back to the
// chief: its next turn says so (handedBackSentence).
func (s *PGStore) WasHandedBack(ctx context.Context, id int64) (bool, error) {
	var back bool
	err := s.pool.QueryRow(ctx, `SELECT coalesce((SELECT `+handedBack+` FROM plugin_messages m WHERE m.id = $1), false)`, id).Scan(&back)
	return back, err
}

// handedBackReader is WasHandedBack, which a store of the tests' may lack.
type handedBackReader interface {
	WasHandedBack(ctx context.Context, id int64) (bool, error)
}

// handedBackSentence is what the preface of m's turn says when muster handed m back:
// muster's own words, as retrySentence's.
func handedBackSentence(m Message, tools ChiefTools) string {
	id := strconv.FormatInt(m.ID, 10)
	s := " muster is giving you this message again, this one time: your earlier turn on it ended and nothing was recorded for it. " +
		"That turn may still have acted, so look before you act again. Then deal with it in this turn: "
	if tools.Has("route_to_session") {
		s += "route it, "
	}
	if tools.Has("reply_draft") && !m.NoReply {
		s += "draft a reply, "
	}
	if tools.Has("task_create_gated") {
		s += "file it, "
	}
	s += "or ask your owner."
	if tools.Has("plugin_message_settle") {
		s += " If it needs nothing, call plugin_message_settle with message_id " + id + " and why: saying so in your chat records nothing."
	}
	return s
}
