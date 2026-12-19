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
// sweep, at most 5 of one owner's a read) — only one that raised an ask to
// its owner, none of whose raised asks is unsettled, its 14 days counted
// from no earlier than the release (lapseDueWhere):
//
//   - the FIRST time, it goes back to its officer — re-opened, judgement
//     tier — with its question on its asks[] marked expired and lapsed, and
//     LapseNote saying what it may do: THE SAME CHANNEL an answer reaches it
//     on (an answered escalation re-opens its item with the answer on its
//     asks[]). The officer may ask it again ONCE (askedAgain): a fresh ask,
//     at the top of its Chat tab — officer_ask_person, an escalating
//     complete and attention_ask (AttentionAskRefusal) all hold to it. One
//     that cannot go back (its subject held, its 20 asks) is closed
//     (LapseClosedFirstSummary);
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

// LapseClosedFirstSummary is the summary of an item closed at its FIRST lapse
// because it could not go back to its officer: another live item holds its
// subject, or it already carries its 20 asks.
const LapseClosedFirstSummary = "Closed unanswered: nobody answered this question in 14 days, and it could not go back to its officer to be asked again."

// AskedAgainRefusal is the refusal of a second ask (or escalation) on an item
// whose question lapsed and was asked again without an answer (askedAgain).
const AskedAgainRefusal = "this item's question went unanswered for 14 days and you already asked it again once, without an answer: " +
	"do not ask it a third time — complete the item (done or no_action) with what you know"

// AskedAgainPendingRefusal is the refusal of another ask on such an item
// while its one re-ask is still waiting for an answer.
const AskedAgainPendingRefusal = "this item's question went unanswered for 14 days and you already asked it again once; that ask is still waiting for an answer: " +
	"do not ask it again — wait for that answer, or complete the item (done or no_action) with what you know"

// LapsedUseItemAskRefusal is attention_ask's refusal from a built-in officer
// holding an item whose question lapsed and was not yet asked again: its ONE
// re-ask goes through officer_ask_person on that item (or an escalating
// officer_complete), where it is counted — an attention_ask is not.
const LapsedUseItemAskRefusal = "an item you hold had its question go unanswered for 14 days: if it still matters, ask it again ONCE with " +
	officers.ToolAskPerson + " on that item (or complete it escalated), not attention_ask; otherwise complete the item (done or no_action)"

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

// lapseDueWhere is THE predicate of an item i due to lapse, cutoff the SQL
// parameter holding now - AskLapseAfter — LapseDue's page and Lapse's own
// conditional read both test it, so the two never disagree:
//
//   - still escalated;
//   - 🔴 IT RAISED AN ASK TO ITS OWNER: a notice to the owner carrying an
//     attention_id. An item the owner escalated BY HAND (ResolveItem) asked
//     nobody, so it never lapses;
//   - no raised notice is still unsettled: an answer that arrives at the
//     deadline is carried back by the attention sweep (SettleEscalation)
//     first, never raced by a lapse;
//   - unchanged for AskLapseAfter, counted from no earlier than the moment
//     the lapse was deployed (officer_lapse_epoch, migration 0253): an item
//     escalated before the release gets its 14 days from then, so the first
//     deploy does not re-ask a whole backlog at once.
func lapseDueWhere(cutoff string) string {
	return `i.status = 'escalated'
		AND EXISTS (SELECT 1 FROM jsonb_array_elements(i.notices) n
			WHERE (n->>'recipient')::bigint = i.owner_id AND n->'attention_id' <> 'null'::jsonb)
		AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(i.notices) n
			WHERE n->'attention_id' <> 'null'::jsonb AND n->'settled' = 'false'::jsonb)
		AND GREATEST(i.updated_at, coalesce((SELECT e.started_at FROM officer_lapse_epoch e), '-infinity'::timestamptz)) <= ` + cutoff
}

// LapseDue is one PAGE of every owner's items due to lapse at now
// (lapseDueWhere), id above after, oldest first, at most limit. ctx must act
// for every owner (the system scope).
func (s *Store) LapseDue(ctx context.Context, now time.Time, after int64, limit int) ([]LapseCandidate, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.owner_id, i.id, i.officer, coalesce((SELECT (n->>'attention_id')::bigint
			FROM jsonb_array_elements(i.notices) WITH ORDINALITY t(n, ord)
			WHERE (n->>'recipient')::bigint = i.owner_id AND n->'attention_id' <> 'null'::jsonb ORDER BY ord DESC LIMIT 1), 0)
		FROM officer_items i WHERE `+lapseDueWhere("$1")+` AND i.id > $2 ORDER BY i.id LIMIT $3`,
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
		WHERE i.owner_id = $1 AND i.id = $2 AND `+lapseDueWhere("$3")+` FOR UPDATE OF i`,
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
	// what a closed item says: asked again already, or it could not go back
	summary := LapseClosedSummary
	if !lapsedBefore(asks) {
		summary = LapseClosedFirstSummary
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
		owner, item, summary, add, now); err != nil {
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
// question lapsed, and since then an ask was filed that is not answered
// (still open, withdrawn, expired). THE one rule of "ask it again once" — a
// new ask (CreateAsk), an escalating complete and a built-in officer's
// attention_ask (AttentionAskRefusal) all read it. An answered re-ask
// re-opens the matter: a follow-up after it is not refused.
func askedAgain(asks []askEntry) bool { return askedAgainText(asks) != "" }

// askedAgainText is askedAgain's refusal in words, "" for none: the re-ask
// still waiting for its answer (AskedAgainPendingRefusal) is told so, not
// that it went unanswered (AskedAgainRefusal).
func askedAgainText(asks []askEntry) string {
	last := lastLapse(asks)
	if last < 0 {
		return ""
	}
	out := ""
	for _, e := range asks[last+1:] {
		switch e.Status {
		case AskAnswered:
		case AskOpen:
			if out == "" {
				out = AskedAgainPendingRefusal
			}
		default:
			return AskedAgainRefusal
		}
	}
	return out
}

// lastLapse is the index of asks' last lapsed question, -1 for none.
func lastLapse(asks []askEntry) int {
	last := -1
	for i, e := range asks {
		if e.Lapsed {
			last = i
		}
	}
	return last
}

// askedAgainRefusal is askedAgain's refusal (409, AskedAgainCode), nil when
// the item may be asked.
func askedAgainRefusal(asks []askEntry) error {
	if text := askedAgainText(asks); text != "" {
		return refuse(http.StatusConflict, AskedAgainCode, text, nil)
	}
	return nil
}

// attentionAskText is what attention_ask from a built-in officer holding an
// item with asks is refused with ("" for nothing): askedAgain's refusal, and
// — the item's question lapsed and not yet asked again — the one re-ask is
// sent through the item (LapsedUseItemAskRefusal), where it is counted.
func attentionAskText(asks []askEntry) string {
	if text := askedAgainText(asks); text != "" {
		return text
	}
	if last := lastLapse(asks); last >= 0 && last == len(asks)-1 {
		return LapsedUseItemAskRefusal
	}
	return ""
}

// AttentionAskRefusal is the refusal of attention_ask from owner's built-in
// officer's instance (instance "" for any of its instances: a host's
// mirrored session, which names none) while it holds a live claim on an item
// whose question lapsed (attentionAskText): "" for none. 🔴 THE SAME RULE AS
// officer_ask_person's and an escalating complete's — an attention_ask is
// not recorded on the item, so without this an officer could ask a lapsed
// question again through it however often. ctx must act for owner.
func (s *Store) AttentionAskRefusal(ctx context.Context, owner int64, officer, instance string, now time.Time) (string, error) {
	rows, err := s.pool.Query(ctx, `SELECT asks FROM officer_items WHERE owner_id = $1 AND officer = $2 AND status = 'claimed'
		AND lease_expires_at > $3 AND ($4 = '' OR claimed_by = $4) AND asks @> '[{"lapsed": true}]'::jsonb ORDER BY id`, owner, officer, now, instance)
	if err != nil {
		return "", err
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return "", err
	}
	for _, raw := range all {
		var asks []askEntry
		_ = json.Unmarshal(raw, &asks)
		if text := attentionAskText(asks); text != "" {
			return text, nil
		}
	}
	return "", nil
}
