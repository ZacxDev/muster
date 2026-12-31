package plugins

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
)

// WHAT THE CHIEF DID IN A MESSAGE'S TURN, for the net that finds a dropped one
// (dropped.go). internal/api (chief_turn_acts.go) says when; the records are here.

// ActionTurnActed is the audit_log action of a tool the chief ran in a message's turn that
// changes something and names no message (object MessageObject, detail {tool, sure}). sure:
// muster runs that turn itself and it is the only one the call can be from.
const ActionTurnActed = "plugin.turn_acted"

// ActionAskedAbout is the audit_log action of a question the chief asked its owner naming
// the message (object MessageObject, detail {ask_id}, 0 for one asked in the chat only).
const ActionAskedAbout = "plugin.asked_about"

// ActionLateCall is the audit_log action of the chief acting on a message after it was
// handed back and before it was given again (TakeBackLate).
const ActionLateCall = "plugin.late_call"

// gatedTaskTool is task_create_gated, as ActionTurnActed names it.
const gatedTaskTool = "task_create_gated"

// RecordTurnActed records that the principal's chief ran tool in message id's turn: once a
// message, tool and certainty.
func (s *PGStore) RecordTurnActed(ctx context.Context, id int64, tool string, sure bool) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var known bool
		if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT `+auditedOn(`'`+ActionTurnActed+`'`, ` AND h.detail->>'tool' = $2 AND h.detail->>'sure' = $3`)+`
			FROM plugin_messages m WHERE m.id = $1), true)`, id, tool, strconv.FormatBool(sure)).Scan(&known); err != nil || known {
			return err
		}
		return audit(ctx, tx, ActionTurnActed, MessageObject(id), map[string]any{"tool": tool, "sure": sure})
	})
}

// RecordAskedAbout records that the principal's chief asked its owner about message id, in
// ask askID (0: in the chat only).
func (s *PGStore) RecordAskedAbout(ctx context.Context, id, askID int64) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return audit(ctx, tx, ActionAskedAbout, MessageObject(id), map[string]any{"ask_id": askID})
	})
}

// MessageOfTurn is the message agent agentID may be dealing with now, 0 for none: the one
// being delivered to it or, for a chief on a machine (onHost), whose delivery is only the
// paste, the last one delivered within the last half hour. Not a task event, whose turn it
// then is, and not one that went straight to a session (straightOnly).
func (s *PGStore) MessageOfTurn(ctx context.Context, agentID int64, onHost bool) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT CASE WHEN task_id IS NULL THEN id ELSE 0 END FROM plugin_messages m
		WHERE agent_id = $1 AND (status = 'delivering' OR ($2 AND last_attempt_at > now() - interval '30 minutes')) AND NOT `+straightOnly+`
		ORDER BY last_attempt_at DESC LIMIT 1`, agentID, onHost).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// TakeBackLate makes the principal's message id agent agentID's again, as delivered, when
// it was handed back from that agent and not given again yet: a turn muster took for over
// was not, and its call about the message is as good as before. It reports whether it did.
// The message is not given again then; it stays in the net, handed back.
func (s *PGStore) TakeBackLate(ctx context.Context, agentID, id int64) (bool, error) {
	took := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE plugin_messages m SET status = 'delivered', agent_id = $2, delivered_at = now()
			WHERE m.id = $1 AND m.status = 'queued' AND `+auditedOn(`'`+ActionHandedBack+`'`, ` AND h.detail->>'agent_id' = $2::bigint::text`), id, agentID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		took = true
		return audit(ctx, tx, ActionLateCall, MessageObject(id), map[string]any{"agent_id": agentID})
	})
	return took && err == nil, err
}

// maxDeliveryTurn is the longest a delivery holds its chief's session claim, whatever the
// chief's kind (Deliverer.Deliver): past it, no delivery begun is still running.
const maxDeliveryTurn = agents.ClaudeCodeTurnTimeout + kindSlack + claimMargin

// abandonedDelivery is whether message m was being delivered by a server that is gone: it
// began longer ago than maxDeliveryTurn ($1), and nothing holds its chief's session claim.
// Nothing begun more than a day ago, as for any drop.
const abandonedDelivery = `m.status = 'delivering' AND m.last_attempt_at <= $1::timestamptz AND m.last_attempt_at > now() - interval '1 day'
	AND NOT EXISTS (SELECT 1 FROM agents g WHERE g.id = m.agent_id AND g.kickoff_claim_expires_at > now())`

// AbandonedDeliveries is every owner's messages left mid-delivery as of asOf
// (abandonedDelivery). Under the system scope (internal/authz's ledger names it): each is
// then settled as its owner (RecoverAbandoned).
func (s *PGStore) AbandonedDeliveries(ctx context.Context, asOf time.Time, limit int) ([]Message, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT `+prefixed("m", messageCols)+` FROM plugin_messages m
		WHERE `+abandonedDelivery+` ORDER BY m.id LIMIT $2`, asOf.Add(-maxDeliveryTurn), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Message, error) { return scanMessage(row) })
}

// RecoverAbandoned settles the principal's message id as unconfirmed when it is still
// abandoned (abandonedDelivery), as RecoverDeliveries does for the next delivery to the
// same chief: that one may never come, and finds nothing once the chief's row is deleted.
func (s *PGStore) RecoverAbandoned(ctx context.Context, id int64, asOf time.Time) (bool, error) {
	done := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var plugin int64
		var agent *int64
		err := tx.QueryRow(ctx, `UPDATE plugin_messages m SET status = 'unconfirmed', delivered_at = now()
			WHERE m.id = $2 AND `+abandonedDelivery+` RETURNING m.plugin_id, m.agent_id`, asOf.Add(-maxDeliveryTurn), id).Scan(&plugin, &agent)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		done = true
		return audit(ctx, tx, "plugin.delivered", MessageObject(id), map[string]any{
			"plugin_id": plugin, "agent_id": agent, "outcome": string(StatusUnconfirmed), "recovered": true, detailWatched: true})
	})
	return done && err == nil, err
}
