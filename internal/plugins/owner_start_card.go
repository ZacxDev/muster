package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
)

// ActionOwnerStartCard is the audit_log action of an OWNER START CARD: an ask
// muster itself raised about a task when the owner's chief is not on to take
// it (internal/api owner_start_card.go), and what its Start agent starts. The
// row IS the card's structural link: its answer path acts only on an ask a
// row of the owner's names (OwnerStartCardByAsk), never on an ask's words.
const ActionOwnerStartCard = "task.owner_start_card"

// OwnerStartCard is one owner start card's record.
type OwnerStartCard struct {
	AskID  int64  `json:"ask_id"`
	TaskID int64  `json:"task_id"`
	Source string `json:"source"`
	// Target and Repo, when set, are the start the card makes (an officer's
	// hand-off names its own); "" lets muster pick its first target.
	Target string `json:"target,omitempty"`
	Repo   string `json:"repo,omitempty"`
	// Handoff is the officer hand-off the card was raised for (0 for none);
	// an officer's task starts only from such a card.
	Handoff int64  `json:"handoff,omitempty"`
	Officer string `json:"officer,omitempty"`
	// TaskHash binds the card to the task's title and text as they were when
	// it was raised: a task edited since refuses the start.
	TaskHash string `json:"task_hash,omitempty"`
	// Why is an officer hand-off's why: its brief for the started agent.
	Why string `json:"why,omitempty"`
}

// SettleTaskEventAsMuster settles queued task event messageID as muster
// placed it itself (an owner start card, a forward, a claimed task) while the
// owner's chief is off: delivered, to no agent, with reason, in one
// transaction — so it never waits in the queue for a chief turned on later.
// It reports whether it moved the message (false: not queued any more).
func (s *PGStore) SettleTaskEventAsMuster(ctx context.Context, messageID int64, reason, via string) (bool, error) {
	moved := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var pluginID int64
		err := tx.QueryRow(ctx, `UPDATE plugin_messages SET status = 'delivered', delivered_at = now(), agent_id = NULL
			 WHERE id = $1 AND status = 'queued' RETURNING plugin_id`, messageID).Scan(&pluginID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		moved = true
		if err := audit(ctx, tx, "plugin.delivered", MessageObject(messageID), map[string]any{
			"plugin_id": pluginID, "agent_id": 0, "outcome": string(StatusDelivered), "by": "muster"}); err != nil {
			return err
		}
		return settleByMusterTx(ctx, tx, messageID, reason, map[string]any{"via": via})
	})
	return moved, err
}

// RecordOwnerStartCard writes card's row, as ctx's principal (the task's owner).
func (s *PGStore) RecordOwnerStartCard(ctx context.Context, card OwnerStartCard) error {
	raw, err := json.Marshal(card)
	if err != nil {
		return err
	}
	var detail map[string]any
	if err := json.Unmarshal(raw, &detail); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error { return audit(ctx, tx, ActionOwnerStartCard, NoteObject(card.TaskID), detail) })
}

// OwnerStartCardByAsk is the principal's owner start card for ask askID, and
// whether there is one. 🔴 THE OWNER IS IN THE WHERE on top of row-level
// security, as every ledger read is: another owner's card reads as none.
func (s *PGStore) OwnerStartCardByAsk(ctx context.Context, askID int64) (OwnerStartCard, bool, error) {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return OwnerStartCard{}, false, errors.New("plugins: reading an owner start card needs a user principal")
	}
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT detail FROM audit_log WHERE action = $1 AND user_id = $2 AND detail->>'ask_id' = $3
		 ORDER BY id DESC LIMIT 1`, ActionOwnerStartCard, p.UserID, strconv.FormatInt(askID, 10)).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return OwnerStartCard{}, false, nil
	}
	if err != nil {
		return OwnerStartCard{}, false, err
	}
	var c OwnerStartCard
	if err := json.Unmarshal(raw, &c); err != nil {
		return OwnerStartCard{}, false, err
	}
	return c, c.AskID == askID && c.TaskID > 0, nil
}
