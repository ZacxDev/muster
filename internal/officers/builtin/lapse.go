package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN ASK NOBODY ANSWERS EXPIRES, AND MAY BE ASKED AGAIN ONCE (operator
// decision; docs/officers-builtin.md "Asks nobody answers")
//
// An Attention ask lives at most a week (an escalation's, a day), but the
// ITEM it was about stayed escalated for ever once its asks had lapsed: still
// handed to the owner, still holding its subject, its card still there a
// month on. Now an item escalated to its owner that nobody has answered for
// AskLapseAfter (14 days) LAPSES (Store.Lapse, driven by internal/api's
// sweep):
//
//   - the FIRST time, it goes back to its officer — re-opened, judgement
//     tier — with its question on its asks[] marked expired and lapsed, and
//     LapseNote saying what it may do: THE SAME CHANNEL an answer reaches it
//     on (an answered escalation re-opens its item with the answer on its
//     asks[]). The officer may ask it again ONCE (askedAgain): a fresh ask,
//     at the top of its Chat tab;
//   - the SECOND time — the item already carries a lapsed question — it is
//     closed for good (done, no_action, LapseClosedSummary), never re-opened.
//
// 🔴 THE ASK CONTRACT'S NO-ANSWER DEFAULT WINS (officers.ApplyAtExpiry): an
// escalation whose own snapshot applies its on_expiry option is settled with
// it at its deadline (SettleEscalation), long before 14 days; one still
// escalated at 14 days whose snapshot says its default applies (its re-open
// could not land then) is settled by its default here too — re-opened with
// the default as its answer, marked defaulted — never lapsed. The override
// switched off turns that off, as it does at the deadline.
//
// 🔴 AN ANSWERED ASK IS NEVER TOUCHED: an answer re-opens the item, so only
// an item still escalated is due.
// ---------------------------------------------------------------------------

// AskLapseAfter is how long an item may stay escalated to its owner with
// nobody answering before it lapses.
const AskLapseAfter = 14 * 24 * time.Hour

// LapseNote is what a lapsed question tells its officer (askEntry.Note).
const LapseNote = "Nobody answered this for 14 days, so it expired. If it still matters, ask it again — once: " +
	"if that goes unanswered too, the item is closed for good. If it no longer matters, complete the item."

// LapseClosedSummary is the summary of an item closed for good: its question
// went unanswered again after it was asked again.
const LapseClosedSummary = "Closed unanswered: nobody answered this question in 14 days, after it had already been asked again once."

// AskedAgainRefusal is the refusal of a second ask (or escalation) on an item
// whose question lapsed and was asked again without an answer (askedAgain).
const AskedAgainRefusal = "this item's question went unanswered for 14 days and you already asked it again once, without an answer: " +
	"do not ask it a third time — complete the item (done or no_action) with what you know"

// AskedAgainCode is AskedAgainRefusal's code.
const AskedAgainCode = "asked_again"

// Lapsed is what Store.Lapse did to the item.
type Lapsed string

const (
	// LapseStale: the item is no longer due (answered, finished, or not yet
	// 14 days unanswered).
	LapseStale Lapsed = ""
	// LapseReopened: back to its officer, which may ask again once.
	LapseReopened Lapsed = "reopened"
	// LapseClosed: closed for good, unanswered.
	LapseClosed Lapsed = "closed"
	// LapseDefaulted: settled by its no-answer default (re-opened with it).
	LapseDefaulted Lapsed = "defaulted"
)

// LapseCandidate is one item due to lapse (Store.LapseDue).
type LapseCandidate struct {
	Owner, Item int64
	Officer     string
	// OwnerAsk is the owner's own escalation ask (the newest raised), 0 for
	// none: what its no-answer default is read from.
	OwnerAsk int64
}

// LapseDue is one PAGE of every owner's items due to lapse at now: still
// escalated, unchanged for AskLapseAfter, id above after, oldest first, at
// most limit. ctx must act for every owner (the system scope).
func (s *Store) LapseDue(ctx context.Context, now time.Time, after int64, limit int) ([]LapseCandidate, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.owner_id, i.id, i.officer, coalesce((SELECT (n->>'attention_id')::bigint
			FROM jsonb_array_elements(i.notices) WITH ORDINALITY t(n, ord)
			WHERE (n->>'recipient')::bigint = i.owner_id AND n->'attention_id' <> 'null'::jsonb ORDER BY ord DESC LIMIT 1), 0)
		FROM officer_items i WHERE i.status = 'escalated' AND i.updated_at <= $1 AND i.id > $2 ORDER BY i.id LIMIT $3`,
		now.Add(-AskLapseAfter), after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LapseCandidate, error) {
		var c LapseCandidate
		err := r.Scan(&c.Owner, &c.Item, &c.Officer, &c.OwnerAsk)
		return c, err
	})
}

// Lapse lapses owner's item at now when it is still due (see above):
// re-opened for its officer the first time, closed for good the second, or —
// defaultAnswer set (its own snapshot applies its no-answer default) and the
// officer's override not off — settled by that default. withdraw names the
// escalation asks still open, for the caller to withdraw. One transaction,
// conditional on the item still being due, so two replicas lapse it once.
// ctx must act for every owner.
func (s *Store) Lapse(ctx context.Context, owner, item, ownerAsk int64, defaultAnswer string, now time.Time) (out Lapsed, withdraw []OpenEscalation, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return LapseStale, nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var officer string
	var asksRaw, escRaw []byte
	var escalatedAt time.Time
	var override *bool
	err = tx.QueryRow(ctx, `SELECT i.officer, i.asks, i.escalation, i.updated_at, d.apply_no_answer_default
		FROM officer_items i LEFT JOIN officer_defs d ON d.owner_id = i.owner_id AND d.officer = i.officer
		WHERE i.owner_id = $1 AND i.id = $2 AND i.status = 'escalated' AND i.updated_at <= $3 FOR UPDATE OF i`,
		owner, item, now.Add(-AskLapseAfter)).Scan(&officer, &asksRaw, &escRaw, &escalatedAt, &override)
	if errors.Is(err, pgx.ErrNoRows) {
		return LapseStale, nil, nil
	}
	if err != nil {
		return LapseStale, nil, err
	}
	var esc *officers.EscalationAsk
	if len(escRaw) > 0 {
		var e officers.EscalationAsk
		if json.Unmarshal(escRaw, &e) == nil {
			esc = &e
		}
	}
	if withdraw, err = settleAllNotices(ctx, tx, owner, item, officer); err != nil {
		return LapseStale, nil, err
	}
	if defaultAnswer != "" && officers.ApplyAtExpiry(true, override) {
		got, err := sendEscalationBack(ctx, tx, owner, item, ownerAsk, esc, "muster", defaultAnswer, true, now)
		if err != nil {
			return LapseStale, nil, err
		}
		if got != EscalationRecorded {
			if err := tx.Commit(ctx); err != nil {
				return LapseStale, nil, err
			}
			return LapseDefaulted, withdraw, nil
		}
		// its default could not be carried back (another live item holds the
		// subject): it lapses like any other
	}
	var asks []askEntry
	_ = json.Unmarshal(asksRaw, &asks)
	var opts []string
	var multi bool
	if esc != nil {
		opts, multi = esc.Options, esc.Multi
	}
	entry := askEntry{AskID: ownerAsk, Question: esc.QuestionOrFallback(), Options: opts, Multi: multi, AskedBy: "muster", AskedAt: escalatedAt,
		Status: AskExpired, Lapsed: true, Note: LapseNote, ResolvedAt: &now}
	room := len(asks) < MaxAsksPerItem
	add := []byte(`[]`)
	if room {
		add, _ = json.Marshal([]askEntry{entry})
	}
	if !lapsedBefore(asks) && room {
		if _, err := tx.Exec(ctx, `SAVEPOINT lapse`); err != nil {
			return LapseStale, nil, err
		}
		_, rerr := tx.Exec(ctx, `UPDATE officer_items SET status = 'open', outcome = NULL, tier = 'judgement', claimed_by = NULL, lease_expires_at = NULL,
			asks = asks || $3::jsonb, updated_at = $4, `+clearItemReport+` WHERE owner_id = $1 AND id = $2`, owner, item, add, now)
		var pg *pgconn.PgError
		switch {
		case rerr == nil:
			if err := tx.Commit(ctx); err != nil {
				return LapseStale, nil, err
			}
			return LapseReopened, withdraw, nil
		case errors.As(rerr, &pg) && (pg.Code == "23505" || pg.Code == "23514"):
			// another live item holds the subject: nothing to send back to,
			// so it is closed below
			if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT lapse`); err != nil {
				return LapseStale, nil, err
			}
		default:
			return LapseStale, nil, rerr
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE officer_items SET status = 'done', outcome = 'no_action', claimed_by = NULL, lease_expires_at = NULL,
		summary = $3, asks = asks || $4::jsonb, updated_at = $5, `+clearItemReport+` WHERE owner_id = $1 AND id = $2`,
		owner, item, LapseClosedSummary, add, now); err != nil {
		return LapseStale, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return LapseStale, nil, err
	}
	return LapseClosed, withdraw, nil
}

// lapsedBefore reports whether asks hold a lapsed question: the item was
// already sent back once after 14 days unanswered.
func lapsedBefore(asks []askEntry) bool {
	for _, e := range asks {
		if e.Lapsed {
			return true
		}
	}
	return false
}

// askedAgain reports whether an item with asks may NOT be asked again: its
// question lapsed, and since then an ask was filed that nobody answered
// (withdrawn, expired). THE one rule of "ask it again once" — a new ask
// (CreateAsk) and an escalating complete both read it. An answered re-ask
// re-opens the matter: a follow-up after it is not refused.
func askedAgain(asks []askEntry) bool {
	last := -1
	for i, e := range asks {
		if e.Lapsed {
			last = i
		}
	}
	if last < 0 {
		return false
	}
	for _, e := range asks[last+1:] {
		if e.Status != AskAnswered {
			return true
		}
	}
	return false
}

// askedAgainRefusal is askedAgain's refusal (409, AskedAgainCode).
func askedAgainRefusal() error {
	return refuse(http.StatusConflict, AskedAgainCode, AskedAgainRefusal, nil)
}
