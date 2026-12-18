package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// --- deleting a RETIRED officer with its history ------------------------------
//
// DeleteDef refuses an officer that still has items (officer_items_def_fkey):
// they are its history, and a plain delete never takes them with it. An
// officer that was RETIRED — switched off (`def put --enabled=false`), with no
// runtime declared in the database and nothing in MUSTER_OFFICERS naming it —
// could then never leave its owner's list. DeleteDefWithHistory is the
// owner's explicit way out: the def and every row that is only its, in ONE
// transaction, once nothing of it is still in flight.
//
// 🔴 WHAT IT REMOVES AND WHAT IT KEEPS, TABLE BY TABLE (the rule lives in
// officerOwnRows; DeleteDeclared takes only its items, schedules, contacts
// and def):
//
//   removed — the officer's own state and history inside muster:
//     officer_items              its queue and every past item (the history)
//     officer_schedules          its schedules (a foreign key to the def)
//     officer_contacts           the people it kept notes on (a foreign key;
//                                officer_contact_events cascade with them)
//     officer_judgement_sessions its per-day session counts
//     officer_cap_raises         its "raise for today" rows
//     officer_auto_restarts      its per-day instance restart counts
//     officer_connector_blocks   items it had blocked on a pending grant
//     officer_task_handoffs      the tasks it handed to the chief (the tasks
//                                themselves are notes, and stay)
//     officer_defs               the def itself, last
//     officer_types              only with withType, and only when no other
//                                officer of the owner names the type
//
//   kept, the officer's id left in them as plain text (no foreign key):
//     plugin_reply_drafts        its drafts — a SENT one is the record of what
//                                went out under the owner's name
//     plugin_readbacks           its read-backs of posts that went out
//     plugin_post_metrics        the engagement reads of its sent posts (they
//                                go with the drafts, not with the def)
//     officer_kpi_baselines      its frozen KPI baselines (0251, insert-only;
//                                computed from the drafts it keeps)
//     plugin_content_sets        the content sets the owner approved for it
//     officer_llm_usage          what it spent: the owner's money, a ledger
//     officer_pr_loops,          the pull requests and branches it made in
//     officer_pr_queue,          repositories outside muster
//     officer_public_branches
//     officer_host_spawns        the sessions its instances ran as (they go
//                                with the agent rows, not with the def)
//     pages (officer_id)         the page it published: a page of the owner's,
//                                possibly shared by link; deleted on its own
//     api_tokens (relay_*)       an officer-relay key bound to it (0232: a
//                                deleted officer must not delete or rewrite a
//                                key; its routes then find no officer)
//     officer_seen,              keyed by the PERSON who looked or chatted,
//     officer_chat_cards         under that person's row-level security; inert
//                                once the officer is gone
//     plugin_messages,           an officer_item_id with no foreign key: it
//     session_wakes              names an item that no longer exists
//
// 🔴 NOTHING IN FLIGHT: it refuses (ErrLiveItems) while the officer has an
// open, claimed or waiting item — that work is not history yet — and it
// locks the def row first, so an enqueue racing it (whose foreign key needs
// that row) waits for the delete and then fails rather than landing an item
// on a def that is gone.

// ErrSwitchedOn is an officer that is still switched on: retire it (switch it
// off) before deleting it with its history.
var ErrSwitchedOn = errors.New("builtin: switched on")

// ErrHasRuntime is an officer with a runtime declared in the database: it is
// deleted through its own declared delete (DeleteDeclared), never here.
var ErrHasRuntime = errors.New("builtin: declared in the database")

// ErrLiveItems is an officer that still has open, claimed or waiting items.
var ErrLiveItems = errors.New("builtin: has unfinished items")

// HistoryDeleteAuditAction is the audit_log action of a delete with history.
const HistoryDeleteAuditAction = "officer.delete.history"

// officerOwnRows is every statement that removes the rows that are only
// owner's officer's ($1, $2), children before the def. ONE LIST, read by
// DeleteDefWithHistory (every row) and DeleteDeclared (only the rows marked
// declared), so which delete takes what is decided here, per table.
//
// 🔴 THE DECLARED DELETE KEEPS THE PER-DAY BOOKKEEPING (declared false): it
// sits behind the hook token with no step-up, and a delete then a re-create
// of the same id must not reset today's judgement-session cap (0082, 0127:
// "a restart resets nothing"), a cap raise, the auto-restart hold or a
// hand-off not yet put. Only the owner's delete WITH HISTORY — a fresh
// sign-in, an officer already retired — clears them.
var officerOwnRows = []struct {
	table, sql string
	declared   bool
}{
	{"officer_schedules", `DELETE FROM officer_schedules WHERE owner_id = $1 AND officer = $2`, true},
	{"officer_items", `DELETE FROM officer_items WHERE owner_id = $1 AND officer = $2`, true},
	{"officer_contacts", `DELETE FROM officer_contacts WHERE owner_id = $1 AND officer = $2`, true},
	{"officer_judgement_sessions", `DELETE FROM officer_judgement_sessions WHERE owner_id = $1 AND officer = $2`, false},
	{"officer_cap_raises", `DELETE FROM officer_cap_raises WHERE owner_id = $1 AND officer = $2`, false},
	{"officer_auto_restarts", `DELETE FROM officer_auto_restarts WHERE owner_id = $1 AND officer = $2`, false},
	{"officer_connector_blocks", `DELETE FROM officer_connector_blocks WHERE owner_id = $1 AND officer = $2`, false},
	{"officer_task_handoffs", `DELETE FROM officer_task_handoffs WHERE owner_id = $1 AND officer = $2`, false},
	{"officer_defs", `DELETE FROM officer_defs WHERE owner_id = $1 AND officer = $2`, true},
}

// deleteOfficerOwnRows runs officerOwnRows in tx — only the rows marked
// declared when declaredOnly — answering how many rows each table lost.
//
// 🔴 ctx MUST ACT AS THE OFFICER'S OWNER (its own user, or a team's acting
// principal): several of these tables admit a write only by the owner itself
// (owner_isolation; 0127 gives officer_judgement_sessions no team write), so
// a team MANAGER's principal would silently delete 0 rows of them.
func deleteOfficerOwnRows(ctx context.Context, tx pgx.Tx, owner int64, officer string, declaredOnly bool) (map[string]int64, error) {
	out := make(map[string]int64, len(officerOwnRows))
	for _, q := range officerOwnRows {
		if declaredOnly && !q.declared {
			continue
		}
		tag, err := tx.Exec(ctx, q.sql, owner, officer)
		if err != nil {
			return nil, classify(err)
		}
		out[q.table] = tag.RowsAffected()
	}
	return out, nil
}

// OfficerHistory is how much history owner's officer has: its items, and how
// many of them are unfinished (open, claimed or waiting).
type OfficerHistory struct {
	Items int `json:"items"`
	Live  int `json:"live"`
}

// HistoryOf is owner's officer's OfficerHistory (zero for an officer with no
// items, or none at all).
func (s *Store) HistoryOf(ctx context.Context, owner int64, officer string) (OfficerHistory, error) {
	var h OfficerHistory
	err := s.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status IN ('open', 'claimed', 'waiting'))
		FROM officer_items WHERE owner_id = $1 AND officer = $2`, owner, officer).Scan(&h.Items, &h.Live)
	return h, err
}

// HistoryDeleted is what DeleteDefWithHistory removed.
type HistoryDeleted struct {
	Officer string `json:"deleted"`
	// Removed is how many rows each table lost (officerOwnRows' tables).
	Removed map[string]int64 `json:"removed"`
	// TypeDeleted: its type went too (withType, and no other officer names it).
	TypeDeleted bool `json:"type_deleted"`
}

// DeleteDefWithHistory deletes owner's RETIRED officer — switched off, no
// runtime declared in the database — with every row that is only its
// (officerOwnRows), and, with withType, its type when no other officer of
// owner's names it, in one transaction, as ctx's principal. For a personal
// officer (audit) it appends the audit_log row naming via in the same
// transaction. It refuses ErrNotFound (no such def the principal may write),
// ErrHasRuntime, ErrSwitchedOn, and ErrLiveItems (wrapped with the count)
// while any item is open, claimed or waiting; a refusal writes nothing.
func (s *Store) DeleteDefWithHistory(ctx context.Context, owner int64, officer string, withType bool, via string, audit bool) (HistoryDeleted, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return HistoryDeleted{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var enabled, declared bool
	var typeKey string
	if err := tx.QueryRow(ctx, `SELECT enabled, runtime IS NOT NULL, type_key FROM officer_defs WHERE owner_id = $1 AND officer = $2 FOR UPDATE`,
		owner, officer).Scan(&enabled, &declared, &typeKey); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return HistoryDeleted{}, ErrNotFound
		}
		return HistoryDeleted{}, classify(err)
	}
	switch {
	case declared:
		return HistoryDeleted{}, ErrHasRuntime
	case enabled:
		return HistoryDeleted{}, ErrSwitchedOn
	}
	var live int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM officer_items WHERE owner_id = $1 AND officer = $2
		AND status IN ('open', 'claimed', 'waiting')`, owner, officer).Scan(&live); err != nil {
		return HistoryDeleted{}, err
	}
	if live > 0 {
		return HistoryDeleted{}, fmt.Errorf("%w: %d", ErrLiveItems, live)
	}
	removed, err := deleteOfficerOwnRows(ctx, tx, owner, officer, false)
	if err != nil {
		return HistoryDeleted{}, err
	}
	if removed["officer_defs"] != 1 {
		return HistoryDeleted{}, ErrNotFound // locked but not deletable by this principal
	}
	out := HistoryDeleted{Officer: officer, Removed: removed}
	if withType {
		tag, err := tx.Exec(ctx, `DELETE FROM officer_types t WHERE t.owner_id = $1 AND t.key = $2
			AND NOT EXISTS (SELECT 1 FROM officer_defs d WHERE d.owner_id = t.owner_id AND d.type_key = t.key)`, owner, typeKey)
		if err != nil {
			return HistoryDeleted{}, classify(err)
		}
		out.TypeDeleted = tag.RowsAffected() > 0
	}
	if audit {
		detail, _ := json.Marshal(map[string]any{"officer": officer, "officer_owner": owner, "removed": removed, "type_deleted": out.TypeDeleted})
		if _, err := tx.Exec(ctx, `INSERT INTO audit_log (user_id, via, action, object, detail) VALUES ($1, $2, $3, $4, $5::jsonb)`,
			owner, via, HistoryDeleteAuditAction, "officer_def:"+officer, detail); err != nil {
			return HistoryDeleted{}, err
		}
	}
	return out, tx.Commit(ctx)
}
