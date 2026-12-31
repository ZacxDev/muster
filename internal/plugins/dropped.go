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
// raises nothing about a backlog. A drop is not looked for past a day either; one found is
// kept until the chief or the owner has it (droppedMessage).

// ActionHandedBack is the audit_log action of handing a dropped message back to the
// chief (object MessageObject): at most one a message, ever.
const ActionHandedBack = "plugin.handed_back"

// ActionDropPushed is the audit_log action of telling the owner's devices that the chief
// dropped a message (object MessageObject): at most one a message, ever.
const ActionDropPushed = "plugin.drop_pushed"

// detailWatched is the plugin.delivered audit detail that marks a delivery as one a
// drop is looked for on.
const detailWatched = "watched"

// ActionDropOwed is the audit_log action of keeping a dropped message in the net past
// the day it is otherwise looked at for (KeepDropped).
const ActionDropOwed = "plugin.drop_owed"

// ActionDropTold is the audit_log action of putting a dropped message in front of its
// owner (object MessageObject): what DropPushesOwed reads.
const ActionDropTold = "plugin.drop_told"

// How long after its delivery a message is left alone: the turn's own records are
// written by then. An unconfirmed one's turn was cut off, and the chief may still be
// working on it. droppedAfterRoute is the same for a route that ended: its hand-back is
// a turn of the chief's, in which it may still deal with the message.
const (
	droppedAfter            = time.Minute
	droppedAfterUnconfirmed = 5 * time.Minute
	droppedAfterRoute       = 15 * time.Minute
)

// dropCutoffs is $1, $2 and $3 of droppedMessage as of asOf.
func dropCutoffs(asOf time.Time) []any {
	return []any{asOf.Add(-droppedAfter), asOf.Add(-droppedAfterUnconfirmed), asOf.Add(-droppedAfterRoute)}
}

// chiefTurnTaken is whether the chief took task event m, and its delivery ended, within
// the last day (unansweredTaskEvent). Whether the chief's turn is over as well is
// internal/api's to say (chiefTurnOver).
const chiefTurnTaken = `m.routed_to IS NULL AND m.agent_id IS NOT NULL AND m.status IN ('delivered', 'unconfirmed', 'refused')
	AND m.last_attempt_at > now() - interval '1 day'`

// keptActions are keptInNet's.
const keptActions = `'` + ActionHandedBack + `', '` + ActionDropOwed + `'`

// auditedOn is whether the trail says one of actions (SQL literals) of message m. The
// bound on at lets the read use audit_log's index instead of the whole trail.
func auditedOn(actions, more string) string {
	return `EXISTS (SELECT 1 FROM audit_log h WHERE h.user_id = m.owner_id AND h.at >= m.created_at
		AND h.action IN (` + actions + `) AND h.object = 'plugin_message:' || m.id` + more + `)`
}

var (
	// handedBack: m was handed back to the chief already.
	handedBack = auditedOn(`'`+ActionHandedBack+`'`, ``)
	// keptInNet: m was handed back, or is owed to its owner, and that was recorded within
	// a week. KeepDropped records it again each day, so it stays in the net however old it
	// gets.
	keptInNet = auditedOn(keptActions, ` AND h.at > now() - interval '7 days'`)
	// watchedDelivery: m was handed over by a server that has this net.
	watchedDelivery = auditedOn(`'plugin.delivered'`, ` AND h.detail->>'`+detailWatched+`' = 'true'`)
	// turnActed: the chief did something in m's turn that names no message (dropped_turn.go).
	turnActed = auditedOn(`'`+ActionTurnActed+`'`, ``)
)

// messageHandled is THE ONE rule for whether something came of message m:
//
//   - everything that dispositions it (unrouted.go: settled with a reason, a live draft or
//     route, a gated task citing it);
//   - a draft that ended: its owner decided it, or was shown that it failed;
//   - 🔴 a route that ended, ONLY while the chief still has it to deal with: its hand-back
//     is owed, or was less than droppedAfterRoute ($3) ago. A failed or timed-out route
//     answered nobody, and a relayed heads-up still awaits its reply (liveRoute). A
//     one-way route of a message nobody can answer ends the matter once relayed;
//   - an ask of muster's about it, in any state;
//   - a question the chief asked its owner NAMING it. One that names no message is not
//     about this one as far as muster can tell;
//   - a gated task filed in its turn, when muster knows it was that turn.
var messageHandled = `(` + dispositioned + `
	OR EXISTS (SELECT 1 FROM plugin_reply_drafts d WHERE d.message_id = m.id)
	OR EXISTS (SELECT 1 FROM session_routes r WHERE r.plugin_message_id = m.id AND (r.handback IS NOT NULL OR r.finished_at > $3::timestamptz))
	OR EXISTS (SELECT 1 FROM attention_asks a WHERE a.plugin_message_id = m.id)
	OR ` + auditedOn(`'`+ActionAskedAbout+`'`, ``) + `
	OR ` + auditedOn(`'`+ActionTurnActed+`'`, ` AND h.detail->>'tool' = '`+gatedTaskTool+`' AND h.detail->>'sure' = 'true'`) + `)`

// droppedMessage is whether message m was dropped as of dropCutoffs ($1, $2, $3): the
// chief took it and nothing came of it, or it was handed back and waits for the chief.
//
// 🔴 NOT THROUGH agent_id: it is NULL once the chief's row is deleted, and a message a
// replaced chief dropped is dropped all the same.
//
// 🔴 THE DAY'S LIMIT IS FOR FINDING A DROP, NEVER FOR FORGETTING ONE. It runs from the
// end of the delivery, or of a route; a message handed back or owed to its owner
// (keptInNet) has none.
var droppedMessage = `m.task_id IS NULL AND m.routed_to IS NULL AND m.settle_reason IS NULL
	AND ((m.status IN ('delivered', 'unconfirmed', 'refused')
			AND m.delivered_at <= CASE m.status WHEN 'unconfirmed' THEN $2::timestamptz ELSE $1::timestamptz END)
		OR (m.status = 'queued' AND ` + keptInNet + `))
	AND (m.delivered_at > now() - interval '1 day'
		OR m.id IN (SELECT r.plugin_message_id FROM session_routes r WHERE r.finished_at > now() - interval '1 day' AND r.plugin_message_id IS NOT NULL)
		OR ` + keptInNet + `)
	AND NOT ` + revokedPlugin + ` AND NOT ` + resumeHolds + ` AND NOT ` + messageHandled + `
	AND (` + watchedDelivery + ` OR ` + keptInNet + `)`

// DroppedMessage is a message the chief's turn dropped.
type DroppedMessage struct {
	Message
	// HandedBack: it was handed back to the chief already. Still queued, it waits for
	// the chief to take it.
	HandedBack bool
	// Acted: in its turn the chief did something that names no message, so another turn
	// could do it twice.
	Acted bool
}

// DroppedMessages is every owner's dropped messages as of asOf, oldest first, at most
// limit of EACH owner, so that one with many never keeps another's from being read. Under
// the system scope (internal/authz's ledger names it): each is then dealt with as its owner.
//
// 🔴 THE TRAIL IS READ ONCE A PASS, NOT ONCE A MESSAGE: it has no index by message, and
// asking it about each of a large backlog took longer than a statement may. So the rule's
// audit_log is, here, the few rows of the last eight days that it can be about (keptInNet's
// week and a day), and only the messages that may be dropped are asked about (maybe). What
// it answers of each is read from the whole trail.
func (s *PGStore) DroppedMessages(ctx context.Context, asOf time.Time, limit int) ([]DroppedMessage, error) {
	rows, err := s.pool.Query(authz.System(ctx), `WITH due AS MATERIALIZED (
		WITH audit_log AS MATERIALIZED (SELECT user_id, at, action, object, detail FROM public.audit_log
				WHERE at > now() - interval '8 days' AND action IN ('plugin.delivered', '`+ActionTurnActed+`', '`+ActionAskedAbout+`', '`+ActionGatedTask+`', `+keptActions+`)),
			maybe AS MATERIALIZED (SELECT * FROM plugin_messages m WHERE m.task_id IS NULL AND m.routed_to IS NULL AND m.settle_reason IS NULL
				AND (m.delivered_at > now() - interval '1 day'
					OR m.id IN (SELECT r.plugin_message_id FROM session_routes r WHERE r.finished_at > now() - interval '1 day' AND r.plugin_message_id IS NOT NULL)
					OR 'plugin_message:' || m.id IN (SELECT object FROM audit_log WHERE action IN (`+keptActions+`))))
		SELECT m.*, row_number() OVER (PARTITION BY m.owner_id ORDER BY m.id) AS nth FROM maybe m WHERE `+droppedMessage+`)
		SELECT `+prefixed("m", messageCols)+`, `+handedBack+`, `+turnActed+` FROM due m WHERE m.nth <= $4 ORDER BY m.id`, append(dropCutoffs(asOf), limit)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (DroppedMessage, error) {
		var d DroppedMessage
		var st string
		err := row.Scan(append(messageDest(&d.Message, &st), &d.HandedBack, &d.Acted)...)
		d.Status = Status(st)
		return d, err
	})
}

// whileDropped locks the principal's message id, reads the rule again, and runs fn in the
// lock's transaction while the message is still dropped; it reports whether it did.
//
// 🔴 A SWEEP ACTS ON A LIST IT READ EARLIER, so every step re-reads here: what the chief,
// the owner or another server did since wins. The lock lets a row that refers to the
// message be written (an ask does, on its own connection).
func (s *PGStore) whileDropped(ctx context.Context, id int64, asOf time.Time, fn func(pgx.Tx) error) (bool, error) {
	done := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM plugin_messages WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		var still bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_messages m WHERE m.id = $4 AND `+droppedMessage+`)`,
			append(dropCutoffs(asOf), id)...).Scan(&still); err != nil || !still {
			return err
		}
		done = true
		return fn(tx)
	})
	return done && err == nil, err
}

// HandBackDropped puts the principal's dropped message id back in the chief's queue,
// as Requeue does, and records it (ActionHandedBack): reports whether it did. false for
// one that is not dropped any more, was handed back before, or whose turn acted.
//
// 🔴 ONCE, HELD HERE, under the message's row lock (whileDropped). The record names the
// agent that had it: its own late call is still accepted (TakeBackLate).
func (s *PGStore) HandBackDropped(ctx context.Context, id int64, asOf time.Time) (bool, error) {
	back := false
	done, err := s.whileDropped(ctx, id, asOf, func(tx pgx.Tx) error {
		var agent *int64
		err := tx.QueryRow(ctx, `UPDATE plugin_messages m SET status = 'queued', agent_id = NULL, delivered_at = NULL
			FROM (SELECT id, agent_id FROM plugin_messages WHERE id = $1) was
			WHERE m.id = was.id AND m.status IN ('delivered', 'unconfirmed') AND NOT `+handedBack+` AND NOT `+turnActed+`
			RETURNING was.agent_id`, id).Scan(&agent)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		back = true
		return audit(ctx, tx, ActionHandedBack, MessageObject(id), map[string]any{"agent_id": agent})
	})
	return done && back, err
}

// TellDropped runs file, which puts the principal's message id in front of its owner,
// while the message is still dropped, and records it (ActionDropTold). It reports whether
// file ran and did not fail.
func (s *PGStore) TellDropped(ctx context.Context, id int64, asOf time.Time, file func() error) (bool, error) {
	return s.whileDropped(ctx, id, asOf, func(tx pgx.Tx) error {
		if err := file(); err != nil {
			return err
		}
		return audit(ctx, tx, ActionDropTold, MessageObject(id), nil)
	})
}

// StillDropped is whether the principal's message id is dropped as of asOf, read now.
func (s *PGStore) StillDropped(ctx context.Context, id int64, asOf time.Time) (bool, error) {
	return s.whileDropped(ctx, id, asOf, func(pgx.Tx) error { return nil })
}

// KeepDropped keeps the principal's dropped message id, which could not be put in front of
// its owner or the chief yet, in the net for as long as that takes (keptInNet): recorded
// again once the last record is a day old.
func (s *PGStore) KeepDropped(ctx context.Context, id int64, asOf time.Time) error {
	_, err := s.whileDropped(ctx, id, asOf, func(tx pgx.Tx) error {
		var fresh bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_messages m WHERE m.id = $1 AND `+
			auditedOn(keptActions, ` AND h.at > now() - interval '1 day'`)+`)`, id).Scan(&fresh); err != nil || fresh {
			return err
		}
		return audit(ctx, tx, ActionDropOwed, MessageObject(id), nil)
	})
	return err
}

// dropPushOwed is whether open ask a tells its owner of person's message m, and their
// devices were not told of m yet. An ask whose message was dealt with since is not.
var dropPushOwed = `a.status = 'open' AND a.expires_at > now() AND a.created_at > now() - interval '1 day'
	AND m.human_conversation AND NOT ` + dispositioned + `
	AND ` + auditedOn(`'`+ActionDropTold+`'`, ``) + ` AND NOT ` + auditedOn(`'`+ActionDropPushed+`'`, ``)

// DropPushesOwed is the owners whose devices are owed word of a dropped message
// (dropPushOwed). Under the system scope (internal/authz's ledger names it): each is then
// told as that owner.
func (s *PGStore) DropPushesOwed(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT DISTINCT m.owner_id FROM attention_asks a
		JOIN plugin_messages m ON m.id = a.plugin_message_id WHERE `+dropPushOwed+` ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// ClaimDropPushes is the asks one notification to the principal's devices is about, now
// the caller's to send: every one owed (dropPushOwed). None within window of the last.
//
// 🔴 ONE NOTIFICATION AN OUTAGE, AND EACH MESSAGE IN AT MOST ONE, EVER: claims of one owner
// take turns, and each message is recorded BEFORE the notification (ActionDropPushed), its
// row locked and the rule read under it. A server that stops in between loses the
// notification, and none is ever sent twice.
func (s *PGStore) ClaimDropPushes(ctx context.Context, asOf time.Time, window time.Duration) ([]int64, error) {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return nil, errors.New("plugins: claiming a notification needs a user principal")
	}
	var asks []int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('plugins.drop_push:' || $1::bigint, 0))`, p.UserID); err != nil {
			return err
		}
		var recent bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_log WHERE user_id = $1 AND at > $2 AND action = '`+ActionDropPushed+`')`,
			p.UserID, asOf.Add(-window)).Scan(&recent); err != nil || recent {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT a.id, m.id FROM attention_asks a JOIN plugin_messages m ON m.id = a.plugin_message_id
			WHERE m.owner_id = $1 AND `+dropPushOwed+` ORDER BY a.id FOR NO KEY UPDATE OF m`, p.UserID)
		if err != nil {
			return err
		}
		type owed struct{ Ask, Message int64 }
		all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[owed])
		if err != nil {
			return err
		}
		for _, o := range all {
			if err := audit(ctx, tx, ActionDropPushed, MessageObject(o.Message), nil); err != nil {
				return err
			}
			asks = append(asks, o.Ask)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return asks, nil
}

// LastDropPush reports whether the principal's devices were told of dropped message id,
// and no message they were told of has an open ask any more.
func (s *PGStore) LastDropPush(ctx context.Context, id int64) (bool, error) {
	pushed := auditedOn(`'`+ActionDropPushed+`'`, ``)
	var last bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_messages m WHERE m.id = $1 AND `+pushed+`)
		AND NOT EXISTS (SELECT 1 FROM attention_asks a JOIN plugin_messages m ON m.id = a.plugin_message_id
			WHERE a.status = 'open' AND a.expires_at > now() AND `+pushed+`)`, id).Scan(&last)
	return last, err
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
	s := " muster is giving you this message again, this one time: the turn it was first given in ended and nothing was recorded for it. " +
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
	s += "or ask your owner, passing message_id " + id + " with the question."
	if tools.Has("plugin_message_settle") {
		s += " If it needs nothing, or you did already deal with it, call plugin_message_settle with message_id " + id + " and why: saying so in your chat records nothing."
	}
	return s
}
