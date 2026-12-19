package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/askimage"
	"github.com/ZacxDev/muster/internal/itemorigin"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/users"
)

// --- asks: officer_ask_person on a builtin officer ----------------------------
//
// HQ's asks semantics, delivered by muster (docs/design/officers-first-class.md
// "Day-1 scope of the built-in backend"):
//
//   - the instance holding an item under a live lease asks a question;
//     muster raises it as an Attention ask to the OFFICER'S OWNER (the
//     Attention view and their phone), through an Asker — `to` is not a
//     routing input here: there is no HQ member directory, only the owner;
//   - asking ENDS the lease: the item is `waiting` with no holder, the ask
//     recorded on it (officer_items.asks, migration 0120);
//   - once no ask on it is open — each answered or withdrawn — the item is
//     re-opened with the answers on it, and the wake loop wakes an instance
//     for it; an ask that EXPIRES unanswered escalates the item to its owner
//     (Store.ResolveAsk, driven by internal/api's sweep).

// MaxAsksPerItem bounds the asks one item may carry (0120's CHECK is 20).
const MaxAsksPerItem = 20

// Asker raises, as the officer's owner, the Attention ask an instance's
// officer_ask_person becomes, about the item about (what muster shows beside
// the question: internal/api officerItemContext), and withdraws one whose
// item could not then be set waiting. internal/api implements it over its attention store. Raise's
// refusals are the contract's decisions (*officers.HQError: 400 for a bound
// the question breaks, 409 when the owner's open asks are at their cap);
// anything else is an outage.
type Asker interface {
	// headline is the instance's one-line headline ("" for none); contract
	// the ask's contract when it met it (internal/officers ask_contract.go),
	// nil for none.
	Raise(ctx context.Context, o officers.Officer, about AskAbout, question, headline string, options []string, multi bool, timeout time.Duration,
		contract *officers.AskContract) (askID int64, err error)
	Withdraw(ctx context.Context, o officers.Officer, askID int64)
}

// AskAbout is the item an ask or escalation notice is raised about, as the
// store holds it: muster's own record, never the officer's words. Payload is
// the item's payload (a plugin message's item carries the message's ids,
// venue and thread: internal/plugins routeToOfficer).
type AskAbout struct {
	ItemID           int64
	Kind, SubjectKey string
	Payload          json.RawMessage
}

// about is it as an AskAbout.
func (it itemRow) about() AskAbout {
	return AskAbout{ItemID: it.ID, Kind: it.Kind, SubjectKey: it.SubjectKey, Payload: it.Payload}
}

// WithAsker sets the Asker b raises asks through, and returns b.
func (b *Backend) WithAsker(a Asker) *Backend { b.asker = a; return b }

var _ officers.AsksBackend = (*Backend)(nil)

// askEntry is one element of officer_items.asks.
type askEntry struct {
	AskID    int64    `json:"ask_id"`
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Multi    bool     `json:"multi,omitempty"`
	// Contract is the ask's contract when it met it (nil before the contract
	// and for a warn-mode ask that broke it): what its expiry reads
	// (officers.PlanAskExpiry), so a re-ask carries every field.
	Contract *officers.AskContract `json:"contract,omitempty"`
	// Defaulted: the ask expired and was settled with its no-answer default
	// (Answer, its on_expiry option) — nobody answered it.
	Defaulted bool `json:"defaulted,omitempty"`
	// Lapsed: the item was escalated with this question and nobody answered
	// it for AskLapseAfter (Store.Lapse); Note is what the officer may do
	// about it (LapseNote). The item re-opened with it is told by it.
	Lapsed     bool       `json:"lapsed,omitempty"`
	Note       string     `json:"note,omitempty"`
	AskedBy    string     `json:"asked_by"`
	AskedAt    time.Time  `json:"asked_at"`
	Status     string     `json:"status"`
	Answer     string     `json:"answer,omitempty"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// The statuses of an askEntry.
const (
	AskOpen      = "open"
	AskAnswered  = "answered"
	AskWithdrawn = "withdrawn"
	AskExpired   = "expired"
)

// askDeadline is the ask's timeout from the instance's deadline_seconds
// (absent: 0, the Attention default).
func askDeadline(raw json.RawMessage) (time.Duration, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || n <= 0 {
		return 0, refuse(http.StatusBadRequest, "invalid", "deadline_seconds must be a positive whole number of seconds", nil)
	}
	return time.Duration(n) * time.Second, nil
}

// CreateAsk implements officers.AsksBackend: the holder of a live lease on
// item asks the officer's owner a.Question (with a.Options). The ask is raised
// while the item is locked, then the item is set waiting with no holder in
// the same transaction; a commit that fails after the raise withdraws the ask.
func (b *Backend) CreateAsk(ctx context.Context, item officers.ItemID, instance string, a officers.Ask) ([]byte, error) {
	q := strings.TrimSpace(a.Question)
	switch {
	case q == "":
		return nil, refuse(http.StatusBadRequest, "invalid", "a question is required", nil)
	case len(a.Images) > 0:
		return nil, refuse(http.StatusBadRequest, "invalid", "images are not served by the built-in backend: describe what the owner must look at in the question", nil)
	}
	timeout, err := askDeadline(a.DeadlineSeconds)
	if err != nil {
		return nil, err
	}
	if b.asker == nil {
		return nil, outage("ask", errors.New("no Attention store to raise the ask in"))
	}
	var raised int64
	out, err := b.tx(ctx, "ask", func(tx pgx.Tx) ([]byte, error) {
		it, err := b.lockItem(ctx, tx, item)
		if err != nil {
			return nil, err
		}
		now := b.now()
		if !it.live(now) || it.ClaimedBy != instance {
			return nil, leaseLost()
		}
		var asks []askEntry
		_ = json.Unmarshal(it.Asks, &asks)
		if len(asks) >= MaxAsksPerItem {
			return nil, refuse(http.StatusConflict, "too_many_asks", fmt.Sprintf("the item already carries %d asks", MaxAsksPerItem), nil)
		}
		// its question lapsed and was asked again unanswered (lapse.go)
		if err := askedAgainRefusal(asks); err != nil {
			return nil, err
		}
		text := askQuestion(q)
		raised, err = b.asker.Raise(ctx, b.officer, it.about(), text, a.Headline, a.Options, a.Multi, timeout, a.Contract)
		if err != nil {
			raised = 0
			return nil, err
		}
		entry, _ := json.Marshal([]askEntry{{AskID: raised, Question: q, Options: a.Options, Multi: a.Multi, Contract: a.Contract, AskedBy: instance, AskedAt: now, Status: AskOpen}})
		it, err = scanItem(tx.QueryRow(ctx, `UPDATE officer_items SET status = 'waiting', claimed_by = NULL, lease_expires_at = NULL,
			asks = asks || $2::jsonb, updated_at = $3 WHERE id = $1 RETURNING `+itemCols, it.ID, entry, now))
		if err != nil {
			return nil, err
		}
		return answer(map[string]any{"ask": map[string]any{"id": raised, "to": "the officer's owner", "delivery": "attention", "status": AskOpen}, "item": it})
	})
	if err != nil && raised != 0 {
		b.asker.Withdraw(context.WithoutCancel(ctx), b.officer, raised)
	}
	return out, err
}

// askQuestion is the Attention ask's text: the instance's question as it gave
// it (bounded by Attention's own limit). 🔴 NO PREAMBLE: which officer asks
// is the card's "who" (its asker), and the item's id, kind and subject are
// the ask's context (internal/api officerItemContext), shown behind its ⓘ —
// the question is the card's headline and the phone's notification text.
func askQuestion(q string) string {
	const max = 4000
	if utf8.RuneCountInString(q) > max {
		q = string([]rune(q)[:max-1]) + "…"
	}
	return q
}

// UploadAskImage implements officers.AsksBackend: the built-in backend keeps
// no images (refused, never stored).
func (b *Backend) UploadAskImage(context.Context, string, string, []byte) (askimage.Record, error) {
	return askimage.Record{}, refuse(http.StatusBadRequest, "invalid", "images are not served by the built-in backend", nil)
}

// OpenAsk is one open ask on a waiting item (Store.OpenAsks).
type OpenAsk struct {
	Owner   int64
	Item    int64
	Officer string
	AskID   int64
}

// OpenAsks is every owner's open asks on waiting items: one PAGE of at most
// limit items with an id above after, oldest first (every open ask of each).
// The caller pages on with the last item's id, so asks still awaiting an
// answer can never crowd settled ones out of a sweep. ctx must act for every
// owner (the system scope): it is the sweep that settles them.
//
// 🔴 ONLY ITEMS WITH AN OPEN ASK FILL THE PAGE. An item can be waiting with
// no ask at all (on the outbound draft filed for it, outbound.go); counted
// in the page it returns no row, and the caller, reading a short page as the
// last one, stopped before the items behind it.
func (s *Store) OpenAsks(ctx context.Context, after int64, limit int) ([]OpenAsk, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.owner_id, i.id, i.officer, (e->>'ask_id')::bigint
		FROM officer_items i, jsonb_array_elements(i.asks) e
		WHERE i.id IN (SELECT id FROM officer_items WHERE status = 'waiting' AND asks @> '[{"status": "open"}]'
		                AND id > $2 ORDER BY id LIMIT $1)
			AND e->>'status' = 'open' ORDER BY i.id`, limit, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (OpenAsk, error) {
		var a OpenAsk
		err := r.Scan(&a.Owner, &a.Item, &a.Officer, &a.AskID)
		return a, err
	})
}

// Settlement is what Store.ResolveAsk did to the item.
type Settlement string

const (
	// Settled: the ask is recorded and others on the item are still open.
	Settled Settlement = "settled"
	// Reopened: no ask is open any more; the item is open again.
	Reopened Settlement = "reopened"
	// Escalated: the ask expired unanswered; the item is escalated to its
	// owner (with its notices).
	Escalated Settlement = "escalated"
	// Stale: the ask was already settled, or the item is no longer waiting.
	Stale Settlement = "stale"
)

// ResolveAsk records the settled Attention ask askID of owner's waiting item
// — status AskAnswered (with answer), AskWithdrawn or AskExpired — and moves
// the item: re-opened once no ask on it is open; on EXPIRY, what the ask's
// contract and its own no-answer snapshot say (officers.PlanAskExpiry,
// officers.ApplyAtExpiry: the snapshot taken when it was filed, which the
// override now can only turn off): escalated to the owner (an ask from before
// the contract, an info ask, or a decision whose snapshot does not apply —
// carrying every contract field), re-opened without an answer (an opinion:
// never re-asked), or settled with its on_expiry option (a decision whose
// snapshot applies).
// One transaction, each statement conditional on the item still waiting and
// the ask still open, so two replicas settle it once.
func (s *Store) ResolveAsk(ctx context.Context, owner, item, askID int64, status, answerText string, now time.Time) (Settlement, error) {
	switch status {
	case AskAnswered, AskWithdrawn, AskExpired:
	default:
		return "", fmt.Errorf("builtin: ask status %q is not a settlement", status)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var plan officers.AskExpiry
	extra := []byte(`{}`)
	if status == AskExpired {
		var raw []byte
		var override *bool
		err := tx.QueryRow(ctx, `SELECT e, d.apply_no_answer_default
			FROM officer_items i CROSS JOIN LATERAL jsonb_array_elements(i.asks) e
			LEFT JOIN officer_defs d ON d.owner_id = i.owner_id AND d.officer = i.officer
			WHERE i.owner_id = $1 AND i.id = $2 AND i.status = 'waiting' AND (e->>'ask_id')::bigint = $3 AND e->>'status' = 'open'`, owner, item, askID).Scan(&raw, &override)
		if errors.Is(err, pgx.ErrNoRows) {
			return Stale, nil
		}
		if err != nil {
			return "", err
		}
		var e askEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			return "", fmt.Errorf("builtin: item %d: ask %d does not read: %w", item, askID, err)
		}
		// 🔴 THE ASK'S OWN SNAPSHOT DECIDES (officers.ApplyAtExpiry): what its
		// card showed when it was filed; the override now can only turn it off
		snapshot := e.Contract != nil && e.Contract.DefaultApplies
		plan = officers.PlanAskExpiry(e.Contract, e.Question, e.Options, e.Multi, officers.ApplyAtExpiry(snapshot, override), now)
		if plan.Action == officers.AskExpiryApply {
			// settled with its no-answer default, as an answer the item
			// re-opens with — marked as the default, never as a person's
			status, answerText, extra = AskAnswered, plan.Answer, []byte(`{"defaulted": true}`)
		}
	}
	var officer string
	err = tx.QueryRow(ctx, `UPDATE officer_items SET updated_at = $6, asks = (
			SELECT jsonb_agg(CASE WHEN (e->>'ask_id')::bigint = $3 AND e->>'status' = 'open'
				THEN e || jsonb_build_object('status', $4::text, 'answer', $5::text, 'resolved_at', $6::timestamptz) || $7::jsonb ELSE e END ORDER BY ord)
			FROM jsonb_array_elements(asks) WITH ORDINALITY t(e, ord))
		WHERE owner_id = $1 AND id = $2 AND status = 'waiting'
			AND asks @> jsonb_build_array(jsonb_build_object('ask_id', $3::bigint, 'status', 'open'))
		RETURNING officer`, owner, item, askID, status, answerText, now, extra).Scan(&officer)
	if errors.Is(err, pgx.ErrNoRows) {
		return Stale, nil
	}
	if err != nil {
		return "", err
	}
	out := Settled
	switch {
	case plan.Action == officers.AskExpiryEscalate:
		notices, err := noticesFor(ctx, tx, owner, officer, 0)
		if err != nil {
			return "", err
		}
		// 🔴 THE EXPIRED ASK HEADS ITS ESCALATION (officers.EscalationAsk):
		// its own question and options — and, for an ask that met the
		// contract, every contract field (officers.PlanAskExpiry) — so the
		// escalation's card asks what the owner left unanswered, never a
		// summary of muster's, and a multi-select ask stays multi-select.
		esc, err := json.Marshal(plan.Escalation)
		if err != nil {
			return "", err
		}
		if _, err := tx.Exec(ctx, `UPDATE officer_items SET status = 'escalated', outcome = 'escalated', notices = $3,
			summary = 'An ask to the officer''s owner expired unanswered, so the item is escalated to them.', updated_at = $4,
			escalation = $5::jsonb
			WHERE owner_id = $1 AND id = $2`, owner, item, notices, now, esc); err != nil {
			return "", err
		}
		out = Escalated
	default:
		tag, err := tx.Exec(ctx, `UPDATE officer_items SET status = 'open', updated_at = $3
			WHERE owner_id = $1 AND id = $2 AND status = 'waiting' AND NOT asks @> '[{"status": "open"}]'`, owner, item, now)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 1 {
			out = Reopened
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return out, nil
}

// ExpiredAskWhy is the why of an escalation an expired ask from before the
// ask contract raised (officers.ExpiredAskWhy).
const ExpiredAskWhy = officers.ExpiredAskWhy

// --- escalation notices ------------------------------------------------------

// noticeEntry is one element of officer_items.notices: one recipient of an
// escalation. AttentionID is the Attention ask muster raised for it (null
// until raised); Settled is false until that ask is answered, dismissed or
// expired (or withdrawn because another recipient's answer re-opened the
// item).
type noticeEntry struct {
	Recipient   int64  `json:"recipient"`
	Suppressed  bool   `json:"suppressed"`
	AttentionID *int64 `json:"attention_id"`
	Settled     bool   `json:"settled"`
	// Draft is the outbound draft whose unconfirmed end raised this
	// escalation (DraftEndedTx), 0 for any other: what lets that draft's
	// late result recognise the escalation as its own (escalatedByDraft).
	Draft int64 `json:"draft,omitempty"`
	// Origin* is where the escalating call was made (migration 0185: the
	// officer instance, its session, the moment): the context's
	// itemorigin, recorded ONLY on the owner's own notice — an escalate_to
	// recipient is another person, who is never linked to the owner's
	// officer session. Raised, it becomes the ask's origin_* columns.
	OriginAgent   int64 `json:"origin_agent,omitempty"`
	OriginSession int64 `json:"origin_session,omitempty"`
	OriginMessage int64 `json:"origin_message,omitempty"`
}

// noticesFor is who an escalation of officer's item notifies: its owner and
// its escalate_to, once each, suppressed (recorded, never delivered) when the
// officer is in shadow mode. Read inside the escalating transaction. draft
// names the outbound draft the escalation is about (DraftEndedTx), 0 for none.
func noticesFor(ctx context.Context, tx pgx.Tx, owner int64, officer string, draft int64) (json.RawMessage, error) {
	var mode string
	var esc []int64
	err := tx.QueryRow(ctx, `SELECT mode, escalate_to FROM officer_defs WHERE owner_id = $1 AND officer = $2`, owner, officer).Scan(&mode, &esc)
	if errors.Is(err, pgx.ErrNoRows) {
		mode, esc = "live", nil
	} else if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	var out []noticeEntry
	origin, hasOrigin := itemorigin.Resolve(ctx)
	for _, r := range append([]int64{owner}, esc...) {
		if r <= 0 || seen[r] {
			continue
		}
		seen[r] = true
		e := noticeEntry{Recipient: r, Suppressed: mode == "shadow", Settled: mode == "shadow", Draft: draft}
		if hasOrigin && r == owner {
			e.OriginAgent, e.OriginSession, e.OriginMessage = origin.AgentID, origin.SessionID, origin.MessageID
		}
		out = append(out, e)
	}
	return json.Marshal(out)
}

// DueNotice is one escalation notice muster has not raised yet.
type DueNotice struct {
	Owner, Item, Recipient             int64
	Officer, Kind, SubjectKey, Summary string
	// Payload is the item's payload (AskAbout.Payload).
	Payload json.RawMessage
	// Origin is where the escalating call was made, on the owner's own
	// notice only (noticeEntry.Origin*); zero for none.
	Origin itemorigin.Origin
	// Escalation is the question, why, options and refs the escalation asks
	// (officer_items.escalation, migration 0206); nil for an item escalated
	// before it, whose ask falls back to its summary.
	Escalation *officers.EscalationAsk
}

// About is n's item as an AskAbout.
func (n DueNotice) About() AskAbout {
	return AskAbout{ItemID: n.Item, Kind: n.Kind, SubjectKey: n.SubjectKey, Payload: n.Payload}
}

// DueNotices is every owner's escalation notices not yet raised (and not
// suppressed) on items still escalated: one page of at most limit items with
// an id above after, oldest first (OpenAsks' paging). ctx must act for every
// owner (the system scope).
func (s *Store) DueNotices(ctx context.Context, after int64, limit int) ([]DueNotice, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.owner_id, i.id, (n->>'recipient')::bigint, i.officer, i.kind, i.subject_key, coalesce(i.summary, ''), i.payload,
			coalesce((n->>'origin_agent')::bigint, 0), coalesce((n->>'origin_session')::bigint, 0), coalesce((n->>'origin_message')::bigint, 0),
			i.escalation
		FROM officer_items i, jsonb_array_elements(i.notices) n
		WHERE i.id IN (SELECT id FROM officer_items WHERE notices @> '[{"attention_id": null, "suppressed": false}]' AND status = 'escalated'
				AND id > $2 ORDER BY id LIMIT $1)
			AND n->'attention_id' = 'null'::jsonb AND n->'suppressed' = 'false'::jsonb
		ORDER BY i.id`, limit, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (DueNotice, error) {
		var d DueNotice
		var esc []byte
		err := r.Scan(&d.Owner, &d.Item, &d.Recipient, &d.Officer, &d.Kind, &d.SubjectKey, &d.Summary, &d.Payload,
			&d.Origin.AgentID, &d.Origin.SessionID, &d.Origin.MessageID, &esc)
		if err == nil && len(esc) > 0 {
			var e officers.EscalationAsk
			// A stored escalation that does not read is dropped: its ask
			// falls back to the summary rather than holding the queue.
			if json.Unmarshal(esc, &e) == nil && strings.TrimSpace(e.Question) != "" {
				d.Escalation = &e
			}
		}
		return d, err
	})
}

// NoticeRaised records that recipient's notice of owner's item was raised as
// Attention ask attentionID — ONLY while it is still unraised, so of two
// replicas raising one notice exactly one records it (won); the loser
// withdraws its duplicate. ctx must act for every owner (the recipient need
// not be the item's owner).
func (s *Store) NoticeRaised(ctx context.Context, owner, item, recipient, attentionID int64) (won bool, err error) {
	tag, err := s.pool.Exec(ctx, `UPDATE officer_items SET notices = (
			SELECT jsonb_agg(CASE WHEN (n->>'recipient')::bigint = $3 AND n->'attention_id' = 'null'::jsonb AND n->'settled' = 'false'::jsonb
				THEN n || jsonb_build_object('attention_id', $4::bigint) ELSE n END ORDER BY ord)
			FROM jsonb_array_elements(notices) WITH ORDINALITY t(n, ord))
		WHERE owner_id = $1 AND id = $2 AND notices @> jsonb_build_array(jsonb_build_object('recipient', $3::bigint, 'attention_id', null, 'settled', false))`,
		owner, item, recipient, attentionID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// --- an escalation's answer flows back to the officer -------------------------
//
// An escalation is raised as an Attention ASK to each recipient (the owner and
// escalate_to): the officer is asking a human to act. A recipient who ANSWERS
// sends the item back to the officer — re-opened as a judgement item with the
// answer on its asks[] — and the other recipients' asks are withdrawn. A
// dismissed or expired escalation leaves the item escalated: nobody sent it
// back.

// OpenEscalation is one raised escalation ask not yet settled.
type OpenEscalation struct {
	Owner, Item, Recipient, AttentionID int64
	Officer                             string
}

// OpenEscalations is every owner's raised, unsettled escalation asks: one
// page of at most limit items with an id above after, oldest first (OpenAsks'
// paging). ctx must act for every owner (the system scope).
func (s *Store) OpenEscalations(ctx context.Context, after int64, limit int) ([]OpenEscalation, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.owner_id, i.id, (n->>'recipient')::bigint, (n->>'attention_id')::bigint, i.officer
		FROM officer_items i, jsonb_array_elements(i.notices) n
		WHERE i.id IN (SELECT id FROM officer_items WHERE notices @> '[{"settled": false}]' AND id > $2
				AND EXISTS (SELECT 1 FROM jsonb_array_elements(notices) x WHERE x->'settled' = 'false'::jsonb AND x->'attention_id' <> 'null'::jsonb)
				ORDER BY id LIMIT $1)
			AND n->'settled' = 'false'::jsonb AND n->'attention_id' <> 'null'::jsonb
		ORDER BY i.id`, limit, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (OpenEscalation, error) {
		var e OpenEscalation
		err := r.Scan(&e.Owner, &e.Item, &e.Recipient, &e.AttentionID, &e.Officer)
		return e, err
	})
}

// EscalationSettled is what SettleEscalation did with an escalation's
// answer.
type EscalationSettled string

const (
	// EscalationRecorded: the recipient is marked settled and the item left
	// as it is (a dismissal, an expiry, a late answer, or a re-open that
	// could not land).
	EscalationRecorded EscalationSettled = ""
	// EscalationReopened: the answer sent the item back to the officer.
	EscalationReopened EscalationSettled = "reopened"
	// EscalationDropped: the answer was one of the escalation's DropOn
	// options, so the item is finished with nothing done.
	EscalationDropped EscalationSettled = "dropped"
)

// SettleEscalation records how recipient's escalation ask attentionID of
// owner's item settled. answered (with answerText) re-opens the item for the
// officer — status open, judgement tier, no outcome, the answer appended to
// its asks[] UNDER THE ESCALATION'S OWN QUESTION (officer_items.escalation:
// the officer's, or muster's own — an expired ask's, an unconfirmed draft's,
// the wall-time cap's; FallbackEscalationQuestion for an item escalated
// without one), so the officer reads what was asked beside the answer — ONLY
// while it is still escalated and no other live item holds its subject. An
// answer that is one of the escalation's DropOn options instead FINISHES the
// item (done, no_action), deterministically: matched to the option's label,
// never read from free text. Either way withdraw then names the other
// recipients' still-open asks to withdraw. Any other settlement (dismissed,
// expired) only marks the recipient settled. One transaction, conditional on
// the entry being unsettled, so two replicas settle it once. ctx must act for
// every owner (the recipient need not be the owner).
//
// expiredDefault is, for an escalation ask that EXPIRED, the no-answer
// default its own snapshot said would apply (attention.Contract.OnExpiry with
// DefaultApplies; "" for none): it is applied as the answer — marked
// defaulted, never as a person's — unless the officer's override is off now
// (officers.ApplyAtExpiry).
func (s *Store) SettleEscalation(ctx context.Context, owner, item, recipient, attentionID int64, answered bool, answerText, expiredDefault string, now time.Time) (out EscalationSettled, withdraw []OpenEscalation, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var officer, status string
	var escRaw []byte
	err = tx.QueryRow(ctx, `UPDATE officer_items SET notices = (
			SELECT jsonb_agg(CASE WHEN (n->>'recipient')::bigint = $3 AND (n->>'attention_id')::bigint = $4
				THEN n || '{"settled": true}'::jsonb ELSE n END ORDER BY ord)
			FROM jsonb_array_elements(notices) WITH ORDINALITY t(n, ord))
		WHERE owner_id = $1 AND id = $2
			AND notices @> jsonb_build_array(jsonb_build_object('recipient', $3::bigint, 'attention_id', $4::bigint, 'settled', false))
		RETURNING officer, status, escalation`, owner, item, recipient, attentionID).Scan(&officer, &status, &escRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	defaulted := false
	if !answered && expiredDefault != "" && status == officers.StatusEscalated {
		var override *bool
		if err := tx.QueryRow(ctx, `SELECT apply_no_answer_default FROM officer_defs WHERE owner_id = $1 AND officer = $2`, owner, officer).Scan(&override); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", nil, err
		}
		if officers.ApplyAtExpiry(true, override) {
			answered, answerText, defaulted = true, expiredDefault, true
		}
	}
	if answered && status == officers.StatusEscalated {
		var esc *officers.EscalationAsk
		if len(escRaw) > 0 {
			var e officers.EscalationAsk
			if json.Unmarshal(escRaw, &e) == nil {
				esc = &e
			}
		}
		if out, err = sendEscalationBack(ctx, tx, owner, item, attentionID, esc, fmt.Sprintf("user %d", recipient), answerText, defaulted, now); err != nil {
			return "", nil, err
		}
		if out != EscalationRecorded {
			if withdraw, err = settleAllNotices(ctx, tx, owner, item, officer); err != nil {
				return "", nil, err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", nil, err
	}
	return out, withdraw, nil
}

// settleAllNotices marks every escalation notice on owner's item settled in
// tx and returns the raised ones that were still open: the Attention asks
// the caller withdraws (nobody needs to answer them any more).
func settleAllNotices(ctx context.Context, tx pgx.Tx, owner, item int64, officer string) ([]OpenEscalation, error) {
	rows, err := tx.Query(ctx, `SELECT (n->>'recipient')::bigint, (n->>'attention_id')::bigint FROM officer_items i, jsonb_array_elements(i.notices) n
		WHERE i.owner_id = $1 AND i.id = $2 AND n->'settled' = 'false'::jsonb AND n->'attention_id' <> 'null'::jsonb`, owner, item)
	if err != nil {
		return nil, err
	}
	withdraw, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (OpenEscalation, error) {
		e := OpenEscalation{Owner: owner, Item: item, Officer: officer}
		err := r.Scan(&e.Recipient, &e.AttentionID)
		return e, err
	})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE officer_items SET notices = (SELECT jsonb_agg(n || '{"settled": true}'::jsonb ORDER BY ord)
		FROM jsonb_array_elements(notices) WITH ORDINALITY t(n, ord)) WHERE owner_id = $1 AND id = $2 AND notices <> '[]'::jsonb`, owner, item); err != nil {
		return nil, err
	}
	return withdraw, nil
}

// sendEscalationBack carries answer (defaulted: the escalation's no-answer
// default, nobody's choice) to owner's ESCALATED item in tx: one of the
// escalation's DropOn options FINISHES it (done, no_action); any other
// answer re-opens it for the officer — open, judgement tier, no outcome, the
// answer on its asks[] UNDER THE ESCALATION'S OWN QUESTION (by: who
// answered), every unraised notice settled. A re-open that cannot land
// (another live item holds the subject: 23505; the item carries its 20
// asks: 23514) is rolled back to a savepoint and reported as
// EscalationRecorded, so the caller's own writes still commit. THE ONE
// answer path of an escalation: SettleEscalation's and an unanswered item's
// lapse (Lapse) both send it back through here.
func sendEscalationBack(ctx context.Context, tx pgx.Tx, owner, item, attentionID int64, esc *officers.EscalationAsk, by, answerText string, defaulted bool,
	now time.Time) (EscalationSettled, error) {
	// A savepoint: re-opening fails on the live-subject index when another
	// live item now holds this subject, and that must not undo the caller's
	// own writes.
	if _, err := tx.Exec(ctx, `SAVEPOINT reopen`); err != nil {
		return "", err
	}
	out := EscalationRecorded
	var rerr error
	if esc.Drops(answerText) {
		_, rerr = tx.Exec(ctx, `UPDATE officer_items SET status = 'done', outcome = 'no_action', claimed_by = NULL, lease_expires_at = NULL,
			summary = $3, updated_at = $4, `+clearItemReport+` WHERE owner_id = $1 AND id = $2 AND status = 'escalated'`,
			owner, item, fmt.Sprintf("Closed with nothing done: %q was the answer to %q.", strings.TrimSpace(answerText), esc.QuestionOrFallback()), now)
		if rerr == nil {
			out = EscalationDropped
		}
	} else {
		var opts []string
		var multi bool
		if esc != nil {
			opts, multi = esc.Options, esc.Multi
		}
		entry, _ := json.Marshal([]askEntry{{AskID: attentionID, Question: esc.QuestionOrFallback(), Options: opts, Multi: multi, Defaulted: defaulted,
			AskedBy: by, AskedAt: now, Status: AskAnswered, Answer: answerText, ResolvedAt: &now}})
		_, rerr = tx.Exec(ctx, `UPDATE officer_items SET status = 'open', outcome = NULL, tier = 'judgement', asks = asks || $3::jsonb,
			notices = (SELECT jsonb_agg(CASE WHEN n->'settled' = 'false'::jsonb AND n->'attention_id' = 'null'::jsonb
				THEN n || '{"settled": true}'::jsonb ELSE n END ORDER BY ord) FROM jsonb_array_elements(notices) WITH ORDINALITY t(n, ord)),
			updated_at = $4, `+clearItemReport+` WHERE owner_id = $1 AND id = $2`, owner, item, entry, now)
		if rerr == nil {
			out = EscalationReopened
		}
	}
	var pg *pgconn.PgError
	switch {
	case rerr == nil:
	case errors.As(rerr, &pg) && (pg.Code == "23505" || pg.Code == "23514"):
		// 23505: another live item now holds the subject; 23514: the item
		// already carries its 20 asks. Either way the re-open cannot land,
		// and the caller's own writes must still commit.
		if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT reopen`); err != nil {
			return "", err
		}
	default:
		return "", rerr
	}
	return out, nil
}

// NoticeAbandoned gives up recipient's unraised escalation entry on owner's
// item: muster could not raise it (the recipient is not a user it can ask), so
// it is marked suppressed and settled and never retried — one recipient that
// cannot be asked must not hold the others' escalations, or this one's
// retries, forever. ctx must act for every owner.
func (s *Store) NoticeAbandoned(ctx context.Context, owner, item, recipient int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE officer_items SET notices = (
			SELECT jsonb_agg(CASE WHEN (n->>'recipient')::bigint = $3 AND n->'attention_id' = 'null'::jsonb
				THEN n || '{"suppressed": true, "settled": true}'::jsonb ELSE n END ORDER BY ord)
			FROM jsonb_array_elements(notices) WITH ORDINALITY t(n, ord))
		WHERE owner_id = $1 AND id = $2 AND notices @> jsonb_build_array(jsonb_build_object('recipient', $3::bigint, 'attention_id', null))`,
		owner, item, recipient)
	return err
}

// UsersExist reports the ids among ids that are not muster PERSONS (none:
// nil). A team id is reported missing: escalating to a team arrives with phase
// 3 of docs/design/team-sharing.md, and until then an ask raised for a team
// would be one no person can see.
// ctx must read every user (the system scope): users is self-read under
// row-level security.
func (s *Store) UsersExist(ctx context.Context, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT x FROM unnest($1::bigint[]) x WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id = x AND u.id IN (`+users.PersonIDs+`))`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
