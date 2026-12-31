package plugins

import (
	"context"
	"errors"
	"time"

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
	// on a thread a session started, a review of a pull request.
	Placed int64
	// Chief: the chief routed it, drafted a reply, filed it or asked about it.
	Chief int64
	// Settled: it needed nothing more, and why is recorded.
	Settled int64
	// Unhandled: the chief had it and nothing came of it; its owner was asked, or muster
	// settled it as asking for no reply.
	Unhandled int64
	// Waiting: it is not dealt with yet.
	Waiting int64
}

// outcomeGrace is how long a delivered message with nothing recorded counts as waiting: the
// net for a dropped one (dropped.go) has dealt with it by then.
const outcomeGrace = time.Hour

// MessageOutcomes counts what came of the principal's messages stored since.
func (s *PGStore) MessageOutcomes(ctx context.Context, since time.Time) (MessageOutcomes, error) {
	var o MessageOutcomes
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return o, errors.New("plugins: message outcomes need a user principal")
	}
	// The trail is read once, not once a message (DroppedMessages says why).
	err := s.pool.QueryRow(ctx, `WITH trail AS MATERIALIZED (
			SELECT action, object, detail->>'message_id' AS cited FROM audit_log
			 WHERE user_id = $1 AND at >= $2 AND action IN ('`+ActionDropTold+`', '`+ActionAskedAbout+`', '`+ActionGatedTask+`')),
		had AS (SELECT m.status, m.settle_reason, m.delivered_at, coalesce(h.handler, 'chief') AS handler,
			(m.settle_reason = $3 OR 'plugin_message:' || m.id IN (SELECT object FROM trail WHERE action = '`+ActionDropTold+`')) AS dropped,
			(`+liveRoute+`
			 OR EXISTS (SELECT 1 FROM plugin_reply_drafts d WHERE d.message_id = m.id)
			 OR EXISTS (SELECT 1 FROM attention_asks q WHERE q.plugin_message_id = m.id)
			 OR 'plugin_message:' || m.id IN (SELECT object FROM trail WHERE action = '`+ActionAskedAbout+`')
			 OR m.id::text IN (SELECT cited FROM trail WHERE cited IS NOT NULL)) AS acted
			FROM plugin_messages m LEFT JOIN plugin_message_handling h ON h.owner_id = m.owner_id AND h.plugin_message_id = m.id
			WHERE m.owner_id = $1 AND m.created_at >= $2 AND m.task_id IS NULL AND m.routed_to IS NULL),
		placed AS (SELECT CASE
			WHEN dropped THEN 'unhandled'
			WHEN status IN ('queued', 'delivering') THEN 'waiting'
			WHEN acted AND handler = 'conversation' THEN 'straight'
			WHEN acted AND handler <> 'chief' THEN 'placed'
			WHEN acted THEN 'chief'
			WHEN settle_reason IS NOT NULL THEN 'settled'
			WHEN delivered_at > now() - make_interval(secs => $4) THEN 'waiting'
			ELSE 'unhandled' END AS o FROM had)
		SELECT count(*) FILTER (WHERE o = 'straight'), count(*) FILTER (WHERE o = 'placed'), count(*) FILTER (WHERE o = 'chief'), count(*) FILTER (WHERE o = 'settled'),
			count(*) FILTER (WHERE o = 'unhandled'), count(*) FILTER (WHERE o = 'waiting') FROM placed`,
		p.UserID, since, DroppedSettleReason, outcomeGrace.Seconds()).Scan(&o.Straight, &o.Placed, &o.Chief, &o.Settled, &o.Unhandled, &o.Waiting)
	return o, err
}
