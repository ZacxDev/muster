package plugins

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
)

// DroppedSettleReason is why muster settles a message the chief dropped twice and that asks
// for no reply (internal/api endDroppedMessage).
const DroppedSettleReason = SettledByMuster + "your chief had it and recorded nothing for it, and it asks for no reply"

// MessageOutcomes is what came of the principal's inbound messages (task events and an
// officer's not counted): each is in exactly one.
type MessageOutcomes struct {
	// Straight: it went to the session whose conversation it continues, and stayed there.
	Straight int64
	// Placed: a rule of its owner's, or another of muster's own paths, dealt with it: a reply
	// on a thread a session started, a review of a pull request (one that a review of
	// a newer head replaced included, when nobody else dealt with it: the newer one carries it).
	Placed int64
	// Chief: the chief routed it, drafted a reply, filed it or asked about it.
	Chief int64
	// Settled: it needed nothing more, and why is recorded.
	Settled int64
	// Unhandled: nothing came of it but a question of muster's to its owner, or muster
	// settled it as asking for no reply.
	Unhandled int64
	// Waiting: it is not dealt with yet.
	Waiting int64
}

// outcomeGrace is how long a delivered message with nothing recorded counts as waiting: the
// net for a dropped one (dropped.go) has dealt with it by then.
const outcomeGrace = time.Hour

// MessageOutcomes counts what came of the principal's messages stored since.
//
// 🔴 THE HANDLER SAYS WHO HAD IT FIRST, not who has it now: the chief may move a straight
// message, or get one whose route failed. So the newest route that stands decides before it
// does (one whose answer went to the owner to decide stands whatever they decided, until the
// chief writes a reply of its own):
// one by conversation is straight's, the message's first is its handler's, a later one the
// chief's, unless it only hands the message back to the same session to write its refused
// answer again (redraft). What counts as the chief's act is messageHandled's (dropped.go),
// less what muster does by itself: an ask of its own is a question to the owner, not the
// chief's work, and an answer a session wrote on a route the chief did not make is not its
// either. Whoever acts after the owner was told of a dropped message dealt with it.
func (s *PGStore) MessageOutcomes(ctx context.Context, since time.Time) (MessageOutcomes, error) {
	var o MessageOutcomes
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return o, errors.New("plugins: message outcomes need a user principal")
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// 🔴 NOT COMPILED: its plan looks costly enough for Postgres to compile (jit), which took
		// 10 seconds, a request's whole limit, for a count that runs in a quarter of one.
		if _, err := tx.Exec(ctx, `SET LOCAL jit = off`); err != nil {
			return err
		}
		return countOutcomes(ctx, tx, p.UserID, since, &o)
	})
	return o, err
}

func countOutcomes(ctx context.Context, tx pgx.Tx, owner int64, since time.Time, o *MessageOutcomes) error {
	// The trail is read once, not once a message (DroppedMessages says why).
	return tx.QueryRow(ctx, `WITH trail AS MATERIALIZED (
			SELECT action, object, detail->>'message_id' AS cited FROM audit_log
			 WHERE user_id = $1 AND at >= $2 AND (action IN ('`+ActionDropTold+`', '`+ActionAskedAbout+`', '`+ActionGatedTask+`')
			    OR (action = '`+ActionTurnActed+`' AND detail->>'tool' = '`+gatedTaskTool+`' AND detail->>'sure' = 'true'))),
		routes AS (SELECT r.plugin_message_id AS id, r.route_id, r.id AS seq, r.draft_id, r.state = 'fallback' AS owner_decides,
			(r.state IN ('routed', 'answered', 'owner_answered') OR (r.state = 'relayed' AND NOT r.heads_up)) AS stands,
			(r.by_conversation OR EXISTS (SELECT 1 FROM session_routes e
				WHERE e.plugin_message_id = r.plugin_message_id AND e.id < r.id AND e.by_conversation AND e.redraft AND e.target_key = r.target_key)) AS straight,
			EXISTS (SELECT 1 FROM session_routes e WHERE e.plugin_message_id = r.plugin_message_id AND e.id < r.id
				AND NOT (e.redraft AND e.target_key = r.target_key)) AS later
			FROM session_routes r WHERE r.plugin_message_id IS NOT NULL),
		drafted AS (SELECT d.message_id AS id, max(d.id) FILTER (WHERE r.id IS NULL) AS own, bool_or(r.id IS NULL OR r.later) AS by_chief,
			bool_or(NOT r.straight AND NOT r.later) AS by_first
			FROM plugin_reply_drafts d LEFT JOIN routes r ON r.route_id = d.route_id WHERE d.message_id IS NOT NULL AND d.retry_of IS NULL GROUP BY 1),
		standing AS (SELECT DISTINCT ON (r.id) r.id, r.straight, r.later FROM routes r LEFT JOIN drafted d ON d.id = r.id
			WHERE r.stands OR (r.owner_decides AND (d.own IS NULL OR d.own < r.draft_id)) ORDER BY r.id, r.seq DESC),
		had AS (SELECT m.status, m.settle_reason, m.delivered_at, coalesce(h.handler, 'chief') NOT IN ('chief', 'conversation') AS muster_path,
			coalesce(m.settle_reason = $3, false) AS dropped, `+supersededByNewerHead+` AS replaced,
			coalesce(st.straight, false) AS straight,
			coalesce(NOT st.straight AND NOT st.later, false) AS first_route,
			coalesce(NOT st.straight AND st.later, false) AS later_route,
			(coalesce(d.by_chief, false) OR (coalesce(d.by_first, false) AND coalesce(h.handler, 'chief') = 'chief')
			 OR EXISTS (SELECT 1 FROM attention_asks q WHERE q.plugin_message_id = m.id AND NOT q.system_asker)
			 OR 'plugin_message:' || m.id IN (SELECT object FROM trail WHERE action IN ('`+ActionAskedAbout+`', '`+ActionTurnActed+`'))
			 OR m.id::text IN (SELECT cited FROM trail WHERE action = '`+ActionGatedTask+`' AND cited IS NOT NULL)) AS acted,
			(EXISTS (SELECT 1 FROM attention_asks q WHERE q.plugin_message_id = m.id AND q.system_asker)
			 OR 'plugin_message:' || m.id IN (SELECT object FROM trail WHERE action = '`+ActionDropTold+`')) AS owner_asked
			FROM plugin_messages m LEFT JOIN plugin_message_handling h ON h.owner_id = m.owner_id AND h.plugin_message_id = m.id
				LEFT JOIN standing st ON st.id = m.id LEFT JOIN drafted d ON d.id = m.id
			WHERE m.owner_id = $1 AND m.created_at >= $2 AND m.task_id IS NULL AND m.routed_to IS NULL),
		placed AS (SELECT CASE
			WHEN status IN ('queued', 'delivering') THEN 'waiting'
			WHEN straight THEN 'straight'
			WHEN later_route THEN 'chief'
			WHEN muster_path AND (first_route OR (NOT dropped AND starts_with(settle_reason, '`+SettledByMuster+`'))) THEN 'placed'
			WHEN first_route OR acted THEN 'chief'
			WHEN muster_path AND replaced THEN 'placed'
			WHEN dropped OR owner_asked THEN 'unhandled'
			WHEN settle_reason IS NOT NULL THEN 'settled'
			WHEN delivered_at > now() - make_interval(secs => $4) THEN 'waiting'
			ELSE 'unhandled' END AS o FROM had)
		SELECT count(*) FILTER (WHERE o = 'straight'), count(*) FILTER (WHERE o = 'placed'), count(*) FILTER (WHERE o = 'chief'), count(*) FILTER (WHERE o = 'settled'),
			count(*) FILTER (WHERE o = 'unhandled'), count(*) FILTER (WHERE o = 'waiting') FROM placed`,
		owner, since, DroppedSettleReason, outcomeGrace.Seconds()).Scan(&o.Straight, &o.Placed, &o.Chief, &o.Settled, &o.Unhandled, &o.Waiting)
}
