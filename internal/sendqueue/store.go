// Package sendqueue is the SERVER-SIDE SEND QUEUE (migration 0019): messages a
// user queued for a mirrored Claude Code window, which the server sends ONE AT
// A TIME, each only once that window's Claude Code session has been idle for a
// while (Dispatcher). The queue is per user and stored, so it survives
// the page that queued it closing, and every device of the owner sees (and can
// cancel) the same queue.
//
// 🔴 THE STORE HAS TWO HALVES AND THEY RUN UNDER DIFFERENT PRINCIPALS.
// Enqueue, List, Get, Cancel, Retry, Delete and NotePaste run under the CALLER's principal:
// send_queue is under FORCE row-level security, so a request sees, queues into
// and cancels only its own user's rows, and the owner of a new row is the
// principal's user (owner_id's default), never a parameter. Recover, Heads,
// Claim, Renew, Finish, Prune and CancelOwner run under the system scope
// (sys): they read and move every owner's rows, and hand each row to the
// delivery, which acts as that row's owner.
//
// 🔴 A MESSAGE IS CLAIMED ONCE AND NEVER RETRIED AFTER ANYTHING REACHED THE
// HOST — BUT ONE IT REACHED THAT CLAUDE CODE PROVABLY REJECTED. Claim moves a
// row from queued to sending in one conditional UPDATE: a send that fails is
// failed, and a process that dies mid-send leaves a row that Recover marks
// failed (may have been delivered) once its claim's lease has expired. The ONE
// way back to queued is a send the hub refused as superseded
// (Outcome.Superseded: another paste got into the window between the decision
// and the paste), which by construction wrote nothing to the host. A message is
// never pasted twice by the queue on its own: a failed row stays failed — a
// SENT row a usage limit bounced is failed too (Reject; limit.go), never
// re-sent automatically — and a person's Retry (PGStore.Retry) queues its text
// again as a NEW row — its own id, so its own delivery nonce — once per failed
// row.
//
// 🔴 A CLAIM IS A LEASE, HELD BY ONE INSTANCE. Claim records the claiming
// dispatcher (claimed_by) and lease_until, Renew extends it while the send
// runs, Recover fails only a row whose lease has expired, and Finish records an
// outcome only for the row's own claimant. Two muster pods overlap during a
// rolling update, and neither may fail or finish the other's live send.
package sendqueue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/users"
)

// State is where a queued message is.
type State string

const (
	Queued    State = "queued"
	Sending   State = "sending"
	Sent      State = "sent"
	Failed    State = "failed"
	Cancelled State = "cancelled"
)

// Open reports whether a message in state s is still to be sent (or being sent).
func (s State) Open() bool { return s == Queued || s == Sending }

// finishedStates are the states a message ends in: nothing more happens to
// it. It is the ONE list Finished and Delete's SQL both read.
var finishedStates = []State{Sent, Failed, Cancelled}

// Finished reports whether a message in state s has ended — sent, failed (an
// expired message included: it is failed, saying so) or cancelled — and so
// whether its owner may delete it (Delete). Named states only: a state this
// list does not know is not finished, so a new open state added to the
// schema is never deletable by default.
func (s State) Finished() bool {
	for _, f := range finishedStates {
		if s == f {
			return true
		}
	}
	return false
}

// HoldsTurn reports whether it is a message the NEXT message of its target
// waits behind: one that was pasted (sent), or may have been (failed, may
// have been delivered). It is heads' TurnAfter predicate, in Go.
func (it Item) HoldsTurn() bool {
	return it.State == Sent || (it.State == Failed && it.MayHaveDelivered)
}

// Target addresses what messages are queued for: a mirrored window by (host,
// session, tmux window id) — "" being a per-session host's session. It is the
// queue's identity: messages for one target are sent in the order they were
// queued, one at a time. A queued message always lands in the window's Claude
// Code pane (mirror.PasteClaude), never whatever else is active there.
type Target struct {
	Host    string
	Session string
	Window  string
	// Owner is WHOSE queue a caller's call addresses (team sharing 2b.4): 0 is
	// the caller's own (muster.uid), a team's id is that team's (row-level
	// security then decides whether the caller may: read at viewer, write at
	// operator). 🔴 EVERY TARGET-SCOPED QUERY PINS IT (targetWhere): since
	// 0127 a member's principal reads their teams' rows too, and a team's
	// build-01 shares its host NAME with the member's own, so a query by
	// address alone mixed the two queues. A scanned row's owner is
	// Item.Owner; a scan leaves this 0.
	Owner int64
}

// Valid reports whether t is a target the table can hold.
func (t Target) Valid() error {
	if err := mirror.ValidHost(t.Host); err != nil {
		return err
	}
	if err := mirror.ValidSession(t.Session); err != nil {
		return err
	}
	if t.Window != "" {
		return mirror.ValidWindowID(t.Window)
	}
	return nil
}

// String is t for a log line: ids and names, never anything sent to it.
func (t Target) String() string {
	return fmt.Sprintf("mirror %s/%s%s", t.Host, t.Session, t.Window)
}

// Item is one queued message.
type Item struct {
	ID    int64
	Owner int64
	// QueuedBy is the person who queued it (send_queue.queued_by, 0127: the
	// acting principal's muster.uid, forced by its trigger): the owner on a
	// person's own row, the member on a team's, the team itself on a row the
	// team queued as itself. 0 for a row the system scope wrote, or one
	// written before 0127 — read as the owner's own (Queuer).
	QueuedBy int64
	Target   Target
	Body     string
	// AgentSession is the agent session the message was queued for (migration
	// 0106): the one the page showed for an opencode pane, or the Claude Code
	// session a Claude window held when it was queued (internal/api's
	// queuedForSession). It is delivered only while the window still holds
	// that session (mirror.ShownSession, Window.ShownSessionRefusal). "" for
	// none (an older row, a host that reports no session): delivered as before.
	AgentSession string
	// StepUpAt is the sign-in time of the session that queued the message (the
	// step-up decision, recorded). It was inside the step-up window when the
	// message was queued (the queue route's gate); the delivery checks that
	// again against CreatedAt, and the account's cutoffs against it, and then
	// sends for up to AuthorizedFor after CreatedAt (internal/api sendQueueSend).
	StepUpAt         time.Time
	State            State
	Detail           string
	MayHaveDelivered bool
	CreatedAt        time.Time
	ClaimedAt        time.Time
	FinishedAt       time.Time
	// AfterSince is the window's Claude Code status time, Unix ms ON THE
	// HOST'S CLOCK, held at the latest paste into the window this row knows of
	// (0: none): the next message waits for a newer one (Decide).
	AfterSince int64
	// ClaimedBy and LeaseUntil are the claim: the dispatcher instance sending
	// the row, and until when its claim holds unless renewed (on Postgres's
	// clock).
	ClaimedBy  string
	LeaseUntil time.Time
	// ClaimSince is the status time (host clock) the claim was decided on:
	// folded into AfterSince when the row finishes (or is recovered), dropped
	// when the send was superseded and the row goes back to queued.
	ClaimSince int64
	// RouteID marks a ROUTED message (session routing, internal/plugins'
	// session_routes): "" for a person's. Its delivery is gated on the route,
	// not on a sign-in (internal/api's sendQueueSend).
	RouteID string
	// ChiefNudgeID marks a message the CHIEF NUDGE sweep queued — a labelled
	// nudge or the owner's relayed answer (migration 0064, internal/chiefnudge):
	// 0 for any other. Like RouteID it is gated on its origin, not on a sign-in
	// (internal/api's sendQueueNudgeGate), and is never edited or retried. A row
	// never carries both (0064's send_queue_one_origin).
	ChiefNudgeID int64
	// ChiefForwardDispatch marks a CHIEF FORWARD into a host-spawned window
	// (migration 0093; internal/api's toolTaskForward, its only writer): the
	// host dispatch it is for, 0 for any other row. Gated on that dispatch at
	// delivery (sendQueueChiefForwardGate), pasted with mirror.ForDispatch so the
	// host checks the window's own tag, and never edited or retried.
	ChiefForwardDispatch int64
	// ChiefForwardRequestMessage marks a chief forward that carries the
	// OWNER'S OWN REQUEST (migration 0245; internal/api's
	// forwardRequestToHostDispatch, its only writer): route_to_session's text
	// into a window an agent the chief dispatched runs. It is the owner's chat
	// message that passed the owner_asked check; 0 on every other row. Only
	// with ChiefForwardDispatch (0245's CHECK). Its gate waits as long as a
	// request route would, where a task forward is stale after 10 minutes;
	// and one owner message has at most one queued, sending or sent forward
	// per dispatch (0245's index: ErrRequestForwarded).
	ChiefForwardRequestMessage int64
	// SessionWakeID marks a message a SESSION WAKE became (migration 0177;
	// internal/api's session_wake.go, its only writer): muster's line telling
	// a mirrored session what its owner decided — an ask answered or
	// dismissed, a draft decided or sent, a page responded to. 0 for any
	// other row. Gated on that wake at delivery (sendQueueWakeGate: still
	// delivering on THIS row), with a server-stamped StepUpAt, and never
	// edited or retried here (the owner's Retry is the wake's own).
	SessionWakeID int64
	// ManagedRoundID marks the prompt an owner saved for a session they asked
	// their chief to keep going (migration 0272; internal/api's
	// managed_sessions.go, its only writer). 0 for any other row. Gated on that
	// round at delivery (sendQueueManagedGate), never edited or retried, and at
	// most one row per round (0272's index: ErrRoundQueued). Its StepUpAt is the
	// sign-in the prompt was saved under.
	ManagedRoundID int64
	// RetriedAs is, on a failed row that was retried, the row its Retry queued
	// (0: not retried). A row is retried at most once (Retry).
	RetriedAs int64
	// HeldUntil is the end of the row's edit hold (Hold), on Postgres's clock;
	// zero for none. Once it has passed, the dispatcher's next pass (or a
	// claim) takes it off the row (ClearLapsedHolds).
	HeldUntil time.Time
	// Held: an edit hold that has not run out yet (held_until > now(), read on
	// Postgres's clock). The dispatcher never claims a held row.
	Held bool
	// HoldLapsed: the row had an edit hold that ran out before it was saved or
	// cancelled, so the row is queued again with its original text — whether
	// or not the dispatcher has cleared the lapsed hold yet (hold_lapsed_at).
	HoldLapsed bool
	// HoldToken names the live hold: what a Save or a release must present.
	HoldToken string
	// EditedAt and EditStepUpAt are the latest saved edit: when, and the
	// sign-in time of the request that saved it (zero: never edited). The
	// delivery checks EditStepUpAt as it checks StepUpAt.
	EditedAt     time.Time
	EditStepUpAt time.Time
}

// requestForwardIndex is the unique index that refuses a second forward of
// one owner request to one dispatch (migration 0245).
const requestForwardIndex = "send_queue_one_request_forward"

// managedRoundIndex is the unique index that refuses a second message for one
// managed round (migration 0272): a prompt is queued once whatever restarts.
const managedRoundIndex = "send_queue_one_per_managed_round"

// AuthorizedFor is how long a person's queued message stays authorized by the
// sign-in that queued it, counted from when it was QUEUED (CreatedAt): the
// operator's decision. A message authorized when it was queued stays so until
// it is sent, for at most this long; a delivery past it fails as expired, and
// the owner can Retry it under a sign-in of their own. Routed messages are
// gated by their route instead.
const AuthorizedFor = 7 * 24 * time.Hour

// MaxOpenPerTarget bounds the messages one target may have queued (or being
// sent) at once. A target that is never idle — a host that stopped reporting,
// a session that is always busy — would otherwise collect without limit.
const MaxOpenPerTarget = 20

// MaxDetail bounds an outcome's detail (0019's send_queue_detail_cap).
const MaxDetail = 1024

// FailedShown bounds the failed messages List returns beside the open ones:
// the FailedShown most recent of a person's own failures not yet retried,
// newest first. A sent or cancelled message is never listed — it has been
// handled — nor a routed message or a chief nudge that failed (its outcome
// goes back to the chief, which is its handling). A person's own failure is
// listed until they Retry or Delete it, or Prune deletes it Retention after it
// failed, and only the newest FailedShown of them; an older one beyond that is
// not shown. The bound is the open bound's size (TestFailedShownCoversAWholeQueue),
// so a whole queue that failed is shown whole.
const FailedShown = MaxOpenPerTarget

var (
	// ErrRequestForwarded: a forward of the same owner message to the same
	// host dispatch is already queued, being sent or sent (0245's
	// send_queue_one_request_forward).
	ErrRequestForwarded = errors.New("sendqueue: that request is already forwarded to that agent")
	// ErrRoundQueued: the managed round already has its message.
	ErrRoundQueued = errors.New("sendqueue: that managed prompt is already queued")
	// ErrFull refuses a message past MaxOpenPerTarget.
	ErrFull = fmt.Errorf("sendqueue: at most %d messages can be queued for one target; wait for some to send, or cancel one", MaxOpenPerTarget)
	// ErrNotFound: no such message the caller can see (absent, or another
	// user's — the two answer identically).
	ErrNotFound = errors.New("sendqueue: no such queued message")
	// ErrNotCancellable: the message is no longer queued (it is being sent, or
	// already finished).
	ErrNotCancellable = errors.New("sendqueue: the message is no longer queued, so it cannot be cancelled")
	// ErrNotDeletable: the message is not finished — still queued (Cancel it
	// first) or being sent (a send in flight is never deleted from under its
	// claim).
	ErrNotDeletable = errors.New("sendqueue: only a finished message can be deleted: cancel a queued one first; one being sent cannot be deleted")
	// ErrEmpty refuses a message with no text.
	ErrEmpty = errors.New("sendqueue: nothing to queue: type a message first")
	// ErrNotRetryable: the message did not fail, or was already retried.
	ErrNotRetryable = errors.New("sendqueue: only a failed message can be retried, and only once")
	// ErrRoutedNotRetryable: the message was routed by the chief (RouteID).
	// Its failed route goes back to the chief; a Retry would requeue it as
	// the person's own, with no route and no session binding. It is an
	// ErrNotRetryable (errors.Is), so a caller that maps that one maps this.
	ErrRoutedNotRetryable = fmt.Errorf("%w: a message your chief routed is not retried here; its failed route goes back to the chief", ErrNotRetryable)
	// ErrNudgeNotRetryable: the message is a chief nudge or a relayed answer
	// (ChiefNudgeID). Requeued as the person's own it would lose the decision
	// its delivery is gated on. An ErrNotRetryable (errors.Is).
	ErrNudgeNotRetryable = fmt.Errorf("%w: a chief nudge is not retried here", ErrNotRetryable)
)

// PGStore is the queue on Postgres.
type PGStore struct {
	pool *pgxpool.Pool
	// afterCount, when set (a test), runs inside Enqueue's transaction after the
	// bound's count and before the commit: where two concurrent Enqueues race.
	afterCount func()
	// hold, when set (a test), replaces EditHold.
	hold time.Duration
}

// NewPG returns a store on pool.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// cols is every column an Item is read from, in scanItem's order.
const cols = `id, owner_id, mirror_host, mirror_session, mirror_window, body, stepup_at, state, detail,
	may_have_delivered, created_at, coalesce(claimed_at, 'epoch'::timestamptz), coalesce(finished_at, 'epoch'::timestamptz),
	after_since, coalesce(claimed_by, ''), coalesce(lease_until, 'epoch'::timestamptz), claim_since, coalesce(route_id, ''),
	coalesce(retried_as, 0), coalesce(held_until, 'epoch'::timestamptz), coalesce(held_until > now(), false),
	(hold_lapsed_at IS NOT NULL OR coalesce(held_until <= now(), false)), coalesce(hold_token, ''), coalesce(edited_at, 'epoch'::timestamptz),
	coalesce(edit_stepup_at, 'epoch'::timestamptz), coalesce(chief_nudge_id, 0), coalesce(chief_forward_dispatch, 0), coalesce(agent_session, ''),
	coalesce(queued_by, 0), coalesce(session_wake_id, 0), coalesce(chief_forward_request_message, 0), coalesce(managed_round_id, 0)`

// itemDests is where cols scan into it, with its state into state.
func itemDests(it *Item, state *string) []any {
	return []any{&it.ID, &it.Owner, &it.Target.Host, &it.Target.Session, &it.Target.Window,
		&it.Body, &it.StepUpAt, state, &it.Detail, &it.MayHaveDelivered, &it.CreatedAt, &it.ClaimedAt, &it.FinishedAt,
		&it.AfterSince, &it.ClaimedBy, &it.LeaseUntil, &it.ClaimSince, &it.RouteID, &it.RetriedAs,
		&it.HeldUntil, &it.Held, &it.HoldLapsed, &it.HoldToken, &it.EditedAt, &it.EditStepUpAt, &it.ChiefNudgeID, &it.ChiefForwardDispatch, &it.AgentSession,
		&it.QueuedBy, &it.SessionWakeID, &it.ChiefForwardRequestMessage, &it.ManagedRoundID}
}

// Queuer is who queued it: QueuedBy, or — a row the system scope wrote, or
// one from before 0127 — its owner.
func (it Item) Queuer() int64 {
	if it.QueuedBy > 0 {
		return it.QueuedBy
	}
	return it.Owner
}

// settle finishes a scanned item: its state, and the epoch placeholders back to
// zero times.
func settle(it *Item, state string, more ...*time.Time) {
	it.State = State(state)
	for _, t := range append([]*time.Time{&it.ClaimedAt, &it.FinishedAt, &it.LeaseUntil, &it.HeldUntil, &it.EditedAt, &it.EditStepUpAt}, more...) {
		if t.Unix() == 0 {
			*t = time.Time{}
		}
	}
}

func scanItem(row pgx.Row) (Item, error) {
	var it Item
	var state string
	err := row.Scan(itemDests(&it, &state)...)
	settle(&it, state)
	return it, err
}

// targetWhere is the SQL predicate "this row is target t's", with t's
// parameters numbered from n: its address AND its owner (Target.Owner; 0 the
// caller's own, muster.uid). Under the system scope muster.uid is unset, so a
// target with no Owner matches nothing there: name one.
func targetWhere(t Target, n int) (string, []any) {
	return fmt.Sprintf(`mirror_host = $%d AND mirror_session = $%d AND mirror_window = $%d AND owner_id = %s`, n, n+1, n+2, ownerSQL(n+3)),
		[]any{t.Host, t.Session, t.Window, t.Owner}
}

// ownerSQL is "the owner parameter $n names": that id, or for 0 the caller's
// own (muster.uid).
func ownerSQL(n int) string {
	return fmt.Sprintf(`coalesce(nullif($%d::bigint, 0), nullif(current_setting('muster.uid', true), '')::bigint)`, n)
}

// Enqueue queues it for its target, as the caller, and returns the stored row.
// Only its Target, Body, StepUpAt, AfterSince (the status time the window
// held at its latest paste, as the hub knows it; 0 for none), RouteID (a
// routed message's route, "" for a person's) and ChiefNudgeID (a chief
// nudge's decision, 0 for none) are read.
//
// The per-target bound is checked AFTER the insert, in the same transaction,
// serialised per owner by an advisory lock, so two concurrent messages cannot
// both pass it (internal/pins' shape; TestTwoConcurrentEnqueuesCannotBothPassTheBound).
func (s *PGStore) Enqueue(ctx context.Context, it Item) (Item, error) {
	var out Item
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, err = s.enqueueTx(ctx, tx, it)
		return err
	})
	if err != nil {
		return Item{}, err
	}
	return out, nil
}

// enqueueTx is Enqueue inside tx: the owner's lock, the insert, and the bound.
func (s *PGStore) enqueueTx(ctx context.Context, tx pgx.Tx, it Item) (Item, error) {
	if err := it.Target.Valid(); err != nil {
		return Item{}, err
	}
	if strings.TrimSpace(it.Body) == "" {
		return Item{}, ErrEmpty
	}
	text, err := mirror.SanitizePaste(it.Body)
	if err != nil {
		return Item{}, err
	}
	if it.StepUpAt.IsZero() {
		// The step-up decision has to have been made: a message without the
		// sign-in time that admitted it could never be sent.
		return Item{}, errors.New("sendqueue: a queued message needs the sign-in time of the session that queued it")
	}
	// Serialised per OWNER of the queue (a team's members queue into one).
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('sendqueue.enqueue'),
		coalesce(`+ownerSQL(1)+`, 0)::int)`, it.Target.Owner); err != nil {
		return Item{}, fmt.Errorf("sendqueue: lock: %w", err)
	}
	var nudge, forward, wake, request, round any
	if it.ManagedRoundID > 0 {
		round = it.ManagedRoundID
	}
	if it.ChiefForwardRequestMessage > 0 {
		request = it.ChiefForwardRequestMessage
	}
	if it.SessionWakeID > 0 {
		wake = it.SessionWakeID
	}
	if it.ChiefNudgeID > 0 {
		nudge = it.ChiefNudgeID
	}
	if it.ChiefForwardDispatch > 0 {
		forward = it.ChiefForwardDispatch
	}
	if it.MusterOrigins() > 1 {
		return Item{}, errors.New("sendqueue: a row has at most one origin (a route, a chief nudge, a chief forward, a session wake or a managed prompt)")
	}
	if it.AgentSession != "" && !mirror.ValidAgentSession(it.AgentSession) {
		return Item{}, errors.New("sendqueue: not an agent session id")
	}
	// owner_id: the target's owner (a team the caller operates: row-level
	// security's insert arm refuses any other), else the caller's own.
	// queued_by is the caller whatever this writes (0127's actor trigger).
	out, err := scanItem(tx.QueryRow(ctx, `INSERT INTO send_queue (owner_id, mirror_host, mirror_session, mirror_window, body, stepup_at, after_since, route_id, chief_nudge_id, chief_forward_dispatch, agent_session, session_wake_id, chief_forward_request_message, managed_round_id)
		VALUES (`+ownerSQL(11)+`, $1, $2, $3, $4, $5, $6, nullif($7, ''), $8, $9, nullif($10, ''), $12, $13, $14) RETURNING `+cols,
		it.Target.Host, it.Target.Session, it.Target.Window, text, it.StepUpAt, max(it.AfterSince, 0), it.RouteID, nudge, forward, it.AgentSession, it.Target.Owner, wake,
		request, round))
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == requestForwardIndex {
		return Item{}, ErrRequestForwarded
	}
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == managedRoundIndex {
		return Item{}, ErrRoundQueued
	}
	if err != nil {
		return Item{}, fmt.Errorf("sendqueue: enqueue: %w", err)
	}
	if it.ManagedRoundID > 0 {
		// 🔴 IN THE INSERT'S OWN TRANSACTION: a round that names no message never
		// had one, so a message that is gone (cancelled and deleted, pruned) can
		// never be mistaken for one never written, and queued again.
		if _, err := tx.Exec(ctx, `UPDATE managed_rounds SET send_queue_id = $2 WHERE id = $1`, it.ManagedRoundID, out.ID); err != nil {
			return Item{}, fmt.Errorf("sendqueue: record the round's message: %w", err)
		}
	}
	where, wargs := targetWhere(it.Target, 1)
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM send_queue WHERE state IN ('queued', 'sending') AND `+where, wargs...).Scan(&n); err != nil {
		return Item{}, fmt.Errorf("sendqueue: count: %w", err)
	}
	if s.afterCount != nil {
		s.afterCount()
	}
	if n > MaxOpenPerTarget {
		return Item{}, ErrFull
	}
	return out, nil
}

// Retry queues the caller's FAILED message id again, as a new row with the
// same target and body, under stepUpAt — the sign-in time of the request that
// retried it, which the caller has checked is fresh — waiting behind
// afterSince as Enqueue's does. The failed row stays failed and records the new
// row (RetriedAs), in the same transaction and under the row's lock, so it is
// retried at most once
// (ErrNotRetryable after). A ROUTED message is never retried
// (ErrRoutedNotRetryable): requeued as the person's own it would carry no route
// and no session binding, so nothing would check the route its delivery is
// gated on (internal/api sendQueueRoutedGate); its failed route goes back to
// the chief instead. Another user's message is not found; the per-target bound
// applies (ErrFull). Whether a message that may already have been delivered
// may be retried is the caller's decision.
func (s *PGStore) Retry(ctx context.Context, id int64, stepUpAt time.Time, afterSince int64) (Item, error) {
	var out Item
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		old, err := scanItem(tx.QueryRow(ctx, `SELECT `+cols+` FROM send_queue WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("sendqueue: retry: %w", err)
		}
		if old.State != Failed || old.RetriedAs != 0 {
			return ErrNotRetryable
		}
		if old.RouteID != "" {
			return ErrRoutedNotRetryable
		}
		if old.ChiefNudgeID != 0 || old.ChiefForwardDispatch != 0 || old.ManagedRoundID != 0 {
			return ErrNudgeNotRetryable
		}
		// The same queue it failed in: a team's row is retried into the
		// team's queue, never the retrier's own window of the same name.
		t := old.Target
		t.Owner = old.Owner
		out, err = s.enqueueTx(ctx, tx, Item{Target: t, Body: old.Body, StepUpAt: stepUpAt, AfterSince: afterSince, AgentSession: old.AgentSession})
		if err != nil {
			return err
		}
		// The row is locked (FOR UPDATE) since it was read, so the check above
		// still holds: a concurrent Retry waits for this one and then sees
		// retried_as set.
		if _, err := tx.Exec(ctx, `UPDATE send_queue SET retried_as = $2 WHERE id = $1`, id, out.ID); err != nil {
			return fmt.Errorf("sendqueue: retry: %w", err)
		}
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return out, nil
}

// List is the caller's messages for t that still need something: every open
// one (queued or being sent), oldest first, then the FailedShown most recently
// failed of the person's own (no route, no chief nudge) that were not
// retried, newest first. A sent or cancelled message is not listed, nor a
// failed one already retried (its retry row, a new message of its own, carries
// it), nor a failed routed message or chief nudge (handed back to the chief).
func (s *PGStore) List(ctx context.Context, t Target) ([]Item, error) {
	if err := t.Valid(); err != nil {
		return nil, err
	}
	where, args := targetWhere(t, 1)
	rows, err := s.pool.Query(ctx, `(SELECT `+cols+`, 0 AS part FROM send_queue WHERE state IN ('queued', 'sending') AND `+where+`)
		UNION ALL
		(SELECT `+cols+`, 1 AS part FROM send_queue WHERE state = 'failed' AND retried_as IS NULL
			AND NOT `+musterOriginSQL+` AND `+where+`
			ORDER BY finished_at DESC, id DESC LIMIT `+fmt.Sprint(FailedShown)+`)
		ORDER BY part, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("sendqueue: list: %w", err)
	}
	defer rows.Close()
	var open, done []Item
	for rows.Next() {
		var it Item
		var part int
		var state string
		if err := rows.Scan(append(itemDests(&it, &state), &part)...); err != nil {
			return nil, fmt.Errorf("sendqueue: list: %w", err)
		}
		settle(&it, state)
		if part == 0 {
			open = append(open, it)
		} else {
			done = append(done, it)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sendqueue: list: %w", err)
	}
	// The finished part is drawn newest first.
	for i, j := 0, len(done)-1; i < j; i, j = i+1, j-1 {
		done[i], done[j] = done[j], done[i]
	}
	return append(open, done...), nil
}

// OpenTargets is every window of the caller's OWN with a message still to be
// sent or being sent (State.Open), in one read: for a caller that asks about
// many windows and would otherwise List each.
func (s *PGStore) OpenTargets(ctx context.Context) (map[Target]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT mirror_host, mirror_session, mirror_window FROM send_queue
		WHERE state IN ('queued', 'sending') AND owner_id = nullif(current_setting('muster.uid', true), '')::bigint`)
	if err != nil {
		return nil, fmt.Errorf("sendqueue: open targets: %w", err)
	}
	defer rows.Close()
	out := map[Target]bool{}
	for rows.Next() {
		var t Target
		if err := rows.Scan(&t.Host, &t.Session, &t.Window); err != nil {
			return nil, fmt.Errorf("sendqueue: open targets: %w", err)
		}
		out[t] = true
	}
	return out, rows.Err()
}

// Get is the caller's message id.
func (s *PGStore) Get(ctx context.Context, id int64) (Item, error) {
	it, err := scanItem(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM send_queue WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, fmt.Errorf("sendqueue: get: %w", err)
	}
	return it, nil
}

// Cancel cancels the caller's message id, which must still be queued: one
// being sent is past cancelling (ErrNotCancellable), and another user's is not
// found.
func (s *PGStore) Cancel(ctx context.Context, id int64, now time.Time) (Item, error) {
	it, err := scanItem(s.pool.QueryRow(ctx, `UPDATE send_queue SET state = 'cancelled', finished_at = $2,
		detail = 'cancelled', `+clearHold+` WHERE id = $1 AND state = 'queued' RETURNING `+cols, id, now))
	if err == nil {
		return it, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Item{}, fmt.Errorf("sendqueue: cancel: %w", err)
	}
	if _, gerr := s.Get(ctx, id); gerr != nil {
		return Item{}, gerr
	}
	return Item{}, ErrNotCancellable
}

// Delete deletes the caller's FINISHED message id (State.Finished): a queued
// one is refused (ErrNotDeletable; Cancel it first), and so is one being sent
// — its claimant still holds a lease on the row and will Finish it, so the
// row must outlive the send. Another user's message is not found (row-level
// security: the two answer identically).
//
// 🔴 A DELETED MESSAGE'S TURN IS NOT FORGOTTEN. A sent message (or one that
// may have been delivered) is what the target's next message waits behind:
// heads reads its after_since as TurnAfter. Deleting the row would drop that
// turn and could release the next message into the turn the deleted one
// started. So, in the same transaction and under the row's lock, its
// after_since is first carried onto the target's open rows (as NotePaste
// does). ⚠ With no open row to carry it to, it goes with the row — as Prune's
// deletes do — and a message queued afterwards waits on the hub's in-memory
// record of the paste alone, which a restart forgets.
//
// A ROUTED message is deleted like a person's: its route (session_routes)
// names the row by send_queue_id with no foreign key, and the one thing that
// reads it back — the route sweep's Cancel on a timeout — finds nothing and
// still hands the route back to the chief.
func (s *PGStore) Delete(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		it, err := scanItem(tx.QueryRow(ctx, `SELECT `+cols+` FROM send_queue WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("sendqueue: delete: %w", err)
		}
		if !it.State.Finished() {
			return ErrNotDeletable
		}
		if it.HoldsTurn() && it.AfterSince > 0 {
			t := it.Target
			t.Owner = it.Owner
			where, args := targetWhere(t, 2)
			if _, err := tx.Exec(ctx, `UPDATE send_queue SET after_since = $1
				WHERE state IN ('queued', 'sending') AND after_since < $1 AND `+where,
				append([]any{it.AfterSince}, args...)...); err != nil {
				return fmt.Errorf("sendqueue: delete: carry the turn: %w", err)
			}
		}
		states := make([]string, len(finishedStates))
		for i, f := range finishedStates {
			states[i] = string(f)
		}
		// The state is checked again here, not only above: the row is locked
		// (FOR UPDATE), so it holds, and the statement says so on its own.
		tag, err := tx.Exec(ctx, `DELETE FROM send_queue WHERE id = $1 AND state = ANY($2)`, id, states)
		if err != nil {
			return fmt.Errorf("sendqueue: delete: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return ErrNotDeletable
		}
		return nil
	})
}

// NotePaste records, as the caller, that something was pasted into target t
// while the window held status time since (host clock, Unix ms): every open
// row of t then waits for a newer one. It is what keeps a person's Send
// across a restart — the hub's own record of it is in memory.
func (s *PGStore) NotePaste(ctx context.Context, t Target, since int64) error {
	if since <= 0 {
		return nil
	}
	if err := t.Valid(); err != nil {
		return err
	}
	where, args := targetWhere(t, 2)
	if _, err := s.pool.Exec(ctx, `UPDATE send_queue SET after_since = $1
		WHERE state IN ('queued', 'sending') AND after_since < $1 AND `+where, append([]any{since}, args...)...); err != nil {
		return fmt.Errorf("sendqueue: note paste: %w", err)
	}
	return nil
}

// SentBody is one message muster pasted into a window (SentBodies): its text
// and its origin — a routed message (RouteID), a chief nudge or relayed answer
// (ChiefNudgeID), or neither: the person's own, from their send queue.
type SentBody struct {
	Body         string
	RouteID      string
	ChiefNudgeID int64
	// ChiefForwardDispatch is the host dispatch a chief forward was for.
	ChiefForwardDispatch int64
	// SessionWakeID is the session wake it carried (muster's line telling
	// the session what its owner decided).
	SessionWakeID int64
	// ManagedRoundID is the managed round whose saved prompt it was.
	ManagedRoundID int64
}

// SentBodies is every message the caller's send queue SENT into window t (or
// into its session's active window, a row with no window) since since, newest
// first, at most limit. The ask log reads it to say what muster can prove of a
// reply in a transcript: a body muster pasted, and for whom (internal/api
// askLogProvenance).
func (s *PGStore) SentBodies(ctx context.Context, t Target, since time.Time, limit int) ([]SentBody, error) {
	if err := t.Valid(); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT body, coalesce(route_id, ''), coalesce(chief_nudge_id, 0), coalesce(chief_forward_dispatch, 0), coalesce(session_wake_id, 0), coalesce(managed_round_id, 0) FROM send_queue
		WHERE state = 'sent' AND mirror_host = $1 AND mirror_session = $2 AND (mirror_window = $3 OR mirror_window = '')
		AND created_at >= $4 AND owner_id = `+ownerSQL(6)+` ORDER BY id DESC LIMIT $5`, t.Host, t.Session, t.Window, since, limit, t.Owner)
	if err != nil {
		return nil, fmt.Errorf("sendqueue: sent bodies: %w", err)
	}
	defer rows.Close()
	var out []SentBody
	for rows.Next() {
		var b SentBody
		if err := rows.Scan(&b.Body, &b.RouteID, &b.ChiefNudgeID, &b.ChiefForwardDispatch, &b.SessionWakeID, &b.ManagedRoundID); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// InjectedBodies is the text of every message muster itself queued for the
// caller's windows since since — a routed message (RouteID), a chief nudge
// or relayed answer (ChiefNudgeID), or a chief forward into a host-spawned
// window (ChiefForwardDispatch), whatever became of it — newest first, at
// most limit. A queued message lands in Claude Code's transcript as an
// ordinary user prompt; the chief nudge sweep reads this to tell those apart
// from the owner's own words.
func (s *PGStore) InjectedBodies(ctx context.Context, since time.Time, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT body FROM send_queue WHERE `+musterOriginSQL+`
		AND created_at >= $1 ORDER BY id DESC LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("sendqueue: injected bodies: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// CancelOwner cancels every message user owner still has queued, saying why
// (detail): the account was disabled, or signed out everywhere. A message
// already being sent is past cancelling; its delivery re-checks the account.
// Under the system scope: an admin disables another user.
func (s *PGStore) CancelOwner(ctx context.Context, owner int64, now time.Time, detail string) (int, error) {
	tag, err := s.pool.Exec(sys(ctx), `UPDATE send_queue SET state = 'cancelled', finished_at = $2, detail = $3, `+clearHold+`
		WHERE owner_id = $1 AND state = 'queued'`, owner, now, clampDetail(detail))
	if err != nil {
		return 0, fmt.Errorf("sendqueue: cancel owner: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// CancelQueuedBy cancels every message user QUEUED into a team's queue that
// is still queued — team's only, or (team 0) every team's — saying why
// (detail): the sibling of CancelOwner for the rows a person queued but does
// not own (team sharing 2b.4). A disable and a sign-out everywhere call it
// with team 0, as they call CancelOwner; a removal from a team or a drop to
// viewer cancels that team's in its own transaction (internal/users,
// CancelQueuedByTx: the one statement). Under the system scope.
func (s *PGStore) CancelQueuedBy(ctx context.Context, team, user int64, now time.Time, detail string) (int, error) {
	var n int64
	err := pgx.BeginFunc(sys(ctx), s.pool, func(tx pgx.Tx) error {
		var err error
		n, err = users.CancelQueuedByTx(sys(ctx), tx, team, user, now, clampDetail(detail))
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("sendqueue: cancel queued by: %w", err)
	}
	return int(n), nil
}

// CancelUser cancels everything user still has queued, saying why (detail):
// their own rows (CancelOwner) and what they queued into every team's windows
// (CancelQueuedBy, team 0). THE one call a disable and a sign-out everywhere
// make — the server's and the CLI's — so no path cancels half. Under the
// system scope.
func (s *PGStore) CancelUser(ctx context.Context, user int64, now time.Time, detail string) (int, error) {
	n, err := s.CancelOwner(ctx, user, now, detail)
	if err != nil {
		return 0, err
	}
	m, err := s.CancelQueuedBy(ctx, 0, user, now, detail)
	return n + m, err
}

// clampDetail is detail cut to MaxDetail on a character boundary.
func clampDetail(detail string) string {
	if len(detail) > MaxDetail {
		return strings.ToValidUTF8(detail[:MaxDetail], "")
	}
	return detail
}

// ---------------------------------------------------------------------------
// The dispatcher's half: every owner's rows, under the system scope.
// ---------------------------------------------------------------------------

// sys is ctx under the system principal: the dispatcher's own reads and
// state transitions, which span every owner's queue. It is internal/authz's
// System ledger entry for this package, and nothing read through it is handed
// to a request.
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

// RecoveredDetail is the outcome of a message whose sender stopped in the
// middle of sending it (Recover).
const RecoveredDetail = "muster stopped while sending this message, so it may or may not have been delivered; it was not sent again"

// Recover marks every message left 'sending' whose claim's lease has expired
// — its sender stopped mid-send and stopped renewing — as failed, may have been
// delivered, finished at now. It never returns a message to queued, and it
// leaves a row whose lease is live alone: another instance is sending it.
//
// 🔴 THE LEASE IS ON POSTGRES'S CLOCK, BOTH SIDES. Claim and Renew write
// lease_until as now() plus the lease and Recover compares it with now(), so
// two pods whose own clocks disagree (a rolling update across nodes) can
// neither fail the other's live send nor keep a dead one's row
// (TestALeaseIsOnTheDatabasesClockNotThePods). now only stamps finished_at.
func (s *PGStore) Recover(ctx context.Context, now time.Time) (int, error) {
	tag, err := s.pool.Exec(sys(ctx), `UPDATE send_queue SET state = 'failed', may_have_delivered = true,
		detail = $1, finished_at = $2, after_since = greatest(after_since, claim_since)
		WHERE state = 'sending' AND lease_until < now()`, RecoveredDetail, now)
	if err != nil {
		return 0, fmt.Errorf("sendqueue: recover: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// ExpiredDetail is the outcome of a person's message that was not sent within
// AuthorizedFor of being queued: the delivery's refusal (internal/api
// sendQueueAuthorization) and Expire's, the same words either way.
var ExpiredDetail = "Not sent: it was queued more than " + authorizedText + " ago, and a queued message is sent only within " +
	authorizedText + " of being queued. Retry it to queue it again."

// authorizedText is AuthorizedFor as a person reads it.
var authorizedText = fmt.Sprintf("%d days", int(AuthorizedFor/(24*time.Hour)))

// Expire fails, at now, every PERSON's message still queued that was queued
// more than AuthorizedFor before now — as expired (ExpiredDetail), never
// delivered, so it offers Retry — and returns how many. The delivery refuses
// such a row anyway, but only once its window goes idle: a window that never
// does would show it "queued" past the bound and keep holding one of its
// MaxOpenPerTarget slots. A routed message is gated by its route, not by this
// bound, and is left alone; so is one being sent (its claimant finishes it).
// now is muster's clock, as the delivery's check is (created_at is
// Postgres's; a skew of seconds is immaterial at a bound of days). The row's
// claimed_at is stamped now too, unclaimed (claimed_by NULL): a failed row
// carries one (0019's send_queue_claimed_check), and this sweep is what
// processed it.
func (s *PGStore) Expire(ctx context.Context, now time.Time) (int, error) {
	tag, err := s.pool.Exec(sys(ctx), `UPDATE send_queue SET state = 'failed', detail = $1, finished_at = $2,
		claimed_at = $2, may_have_delivered = false, `+clearHold+`
		WHERE state = 'queued' AND route_id IS NULL AND created_at < $3`, clampDetail(ExpiredDetail), now, now.Add(-AuthorizedFor))
	if err != nil {
		return 0, fmt.Errorf("sendqueue: expire: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// Head is one target's next message (its oldest open row), with what the
// dispatcher decides on.
type Head struct {
	Item
	// TurnAfter is the newest status time (host clock, Unix ms) the target held
	// at a paste this table knows of: the head's own AfterSince, or that of a
	// message of the target that was sent or may have been delivered. 0 when
	// there is none. The next message waits for the host to report a status
	// time strictly newer than it (Decide).
	TurnAfter int64
}

// Heads is every target's next message, across every owner: a target's row
// being sent if it has one, else its oldest queued row.
func (s *PGStore) Heads(ctx context.Context) ([]Head, error) {
	return s.heads(sys(ctx), "")
}

// HeadOf is the caller's head for target t (false when t has nothing open):
// what a composer's queue shows the dispatcher deciding on. Under the CALLER's
// principal.
func (s *PGStore) HeadOf(ctx context.Context, t Target) (Head, bool, error) {
	if err := t.Valid(); err != nil {
		return Head{}, false, err
	}
	where, args := targetWhere(t, 1)
	hs, err := s.heads(ctx, " AND "+where, args...)
	if err != nil || len(hs) == 0 {
		return Head{}, false, err
	}
	return hs[0], true, nil
}

func (s *PGStore) heads(ctx context.Context, where string, args ...any) ([]Head, error) {
	rows, err := s.pool.Query(ctx, `WITH h AS (
			SELECT DISTINCT ON (owner_id, mirror_host, mirror_session, mirror_window)
				*
			FROM send_queue WHERE state IN ('queued', 'sending')`+where+`
			ORDER BY owner_id, mirror_host, mirror_session, mirror_window, (state = 'sending') DESC, id
		)
		SELECT `+cols+`, greatest(h.after_since, coalesce((SELECT max(p.after_since) FROM send_queue p
			WHERE p.owner_id = h.owner_id AND p.mirror_host = h.mirror_host
				AND p.mirror_session = h.mirror_session AND p.mirror_window = h.mirror_window
				AND (p.state = 'sent' OR (p.state = 'failed' AND p.may_have_delivered))), 0))
		FROM h ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("sendqueue: heads: %w", err)
	}
	defer rows.Close()
	var out []Head
	for rows.Next() {
		var h Head
		var state string
		if err := rows.Scan(append(itemDests(&h.Item, &state), &h.TurnAfter)...); err != nil {
			return nil, fmt.Errorf("sendqueue: heads: %w", err)
		}
		settle(&h.Item, state)
		out = append(out, h)
	}
	return out, rows.Err()
}

// Claim is a dispatcher's claim on a message: who claims it, how long the
// claim holds unless renewed (from Postgres's now()), and the status time
// (host clock) the target held when the dispatcher decided to send it.
type Claim struct {
	By    string
	Lease time.Duration
	Since int64
}

// leaseMicros is d in whole microseconds, for `now() + $n * interval '1 microsecond'`.
func leaseMicros(d time.Duration) int64 { return d.Microseconds() }

// Claim moves message id from queued to sending at now under claim c, and
// returns it — or false when it is no longer queued (cancelled, or claimed by
// another dispatcher), it is HELD for an edit (Hold; notHeld, in the same
// conditional UPDATE, so a hold and a claim cannot both win), or its target
// already has a message being sent. A lapsed hold is cleared by the claim. c.Since
// is recorded as the row's ClaimSince, which becomes its AfterSince when the
// row finishes or is recovered — so a sender that dies mid-paste still leaves
// the next message waiting for a newer status — and is dropped if the send is
// superseded (nothing was pasted).
func (s *PGStore) Claim(ctx context.Context, id int64, now time.Time, c Claim) (Item, bool, error) {
	if c.By == "" || c.Lease < time.Millisecond {
		return Item{}, false, errors.New("sendqueue: a claim needs its instance and a lease")
	}
	it, err := scanItem(s.pool.QueryRow(sys(ctx), `UPDATE send_queue SET state = 'sending', claimed_at = $2,
		claimed_by = $3, lease_until = now() + $4 * interval '1 microsecond', claim_since = $5, `+clearHold+`
		WHERE id = $1 AND state = 'queued' AND `+notHeld+` RETURNING `+cols, id, now, c.By, leaseMicros(c.Lease), max(c.Since, 0)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, false, nil
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		// The target's one-sending index: another row of it is being sent.
		return Item{}, false, nil
	}
	if err != nil {
		return Item{}, false, fmt.Errorf("sendqueue: claim: %w", err)
	}
	return it, true, nil
}

// Outcome is how a send ended.
type Outcome struct {
	// Sent: the target accepted the message.
	Sent bool
	// MayHaveDelivered: the message may have reached the target even though
	// the send did not succeed (the host never confirmed). Always true when
	// Sent.
	MayHaveDelivered bool
	// Detail is the outcome in words, shown to the owner: why it failed, or
	// how it was delivered. Never the message.
	Detail string
	// Superseded: the hub refused the paste because another paste got into
	// the window (or its status moved) after the decision (mirror.ErrSuperseded).
	// NOTHING reached the host, so the row goes back to queued — the one way
	// back — waiting behind AfterSince (the window's Pasted at the refusal).
	// internal/api's chief-nudge gate uses the same way back, with AfterSince
	// 0, for a row whose session state could not be read (SendQueueNudgeWait).
	Superseded bool
	AfterSince int64
	// KeepQueued: with Superseded, the row goes back to queued even from a
	// person's Send now (Dispatcher.SendNow), which otherwise never requeues.
	// For a delivery gate that pasted nothing and will be asked again on a
	// later pass (internal/api's call-invite HQ check while HQ cannot be
	// reached), so the row is not spent on one tap.
	KeepQueued bool
	// Pasted: the text was pasted into the agent's input box and Enter
	// withheld (the Claude prompt guard): not submitted, and not to be resent
	// blindly.
	Pasted bool
}

// Renew extends instance by's claim on message id to lease from Postgres's
// now(). False when the row is no longer by's to send (it was finished, or
// recovered after the lease lapsed).
func (s *PGStore) Renew(ctx context.Context, id int64, by string, lease time.Duration) (bool, error) {
	tag, err := s.pool.Exec(sys(ctx), `UPDATE send_queue SET lease_until = greatest(lease_until, now() + $3 * interval '1 microsecond')
		WHERE id = $1 AND state = 'sending' AND claimed_by = $2`, id, by, leaseMicros(lease))
	if err != nil {
		return false, fmt.Errorf("sendqueue: renew: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// Finish records how instance by's send of message id ended, at now. Only a
// message being sent, and only by its claimant, is finished: a slow sender
// whose row was recovered meanwhile does not rewrite the recorded outcome.
// A Superseded outcome puts the row back to queued instead, unclaimed, its
// AfterSince raised to o.AfterSince and its ClaimSince dropped.
func (s *PGStore) Finish(ctx context.Context, id int64, by string, o Outcome, now time.Time) error {
	if o.Superseded && !o.Sent && !o.MayHaveDelivered {
		if _, err := s.pool.Exec(sys(ctx), `UPDATE send_queue SET state = 'queued', detail = '', claimed_at = NULL,
			claimed_by = NULL, lease_until = NULL, claim_since = 0, after_since = greatest(after_since, $2)
			WHERE id = $1 AND state = 'sending' AND claimed_by = $3`, id, max(o.AfterSince, 0), by); err != nil {
			return fmt.Errorf("sendqueue: requeue: %w", err)
		}
		return nil
	}
	state := Failed
	if o.Sent {
		state, o.MayHaveDelivered = Sent, true
	}
	if _, err := s.pool.Exec(sys(ctx), `UPDATE send_queue SET state = $2, detail = $3, may_have_delivered = $4,
		finished_at = $5, after_since = greatest(after_since, claim_since)
		WHERE id = $1 AND state = 'sending' AND claimed_by = $6`,
		id, string(state), clampDetail(o.Detail), o.MayHaveDelivered, now, by); err != nil {
		return fmt.Errorf("sendqueue: finish: %w", err)
	}
	return nil
}

// RecentSent is, for every target of every owner whose most recently CLAIMED
// message was claimed after `after`, that message — when it is sent. What
// the dispatcher checks for a usage limit's bounce (rejectBounced): only a
// target's latest send can be the one its latest turn answered, and it has to
// be found whether or not anything else is still queued for the target (a
// Heads pass sees only targets with an open row).
func (s *PGStore) RecentSent(ctx context.Context, after time.Time) ([]Item, error) {
	rows, err := s.pool.Query(sys(ctx), `SELECT `+cols+` FROM (
			SELECT DISTINCT ON (owner_id, mirror_host, mirror_session, mirror_window) *
			FROM send_queue WHERE claimed_at > $1
			ORDER BY owner_id, mirror_host, mirror_session, mirror_window, claimed_at DESC, id DESC
		) latest WHERE state = 'sent' ORDER BY id`, after)
	if err != nil {
		return nil, fmt.Errorf("sendqueue: recent sent: %w", err)
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var it Item
		var state string
		if err := rows.Scan(itemDests(&it, &state)...); err != nil {
			return nil, fmt.Errorf("sendqueue: recent sent: %w", err)
		}
		settle(&it, state)
		out = append(out, it)
	}
	return out, rows.Err()
}

// Reject marks SENT message id failed because a usage limit bounced it before
// Claude Code worked on it (limit.go): not delivered, detail saying why. It is
// then an ordinary failed row — its Retry (PGStore.Retry) queues the text again
// as a new row, by hand; nothing re-sends it on its own. Its after_since (the
// status time it was pasted on) is kept, so the next message still waits for a
// newer one. false when the row is no longer sent: one Reject per send,
// whoever else tries.
func (s *PGStore) Reject(ctx context.Context, id int64, detail string) (bool, error) {
	tag, err := s.pool.Exec(sys(ctx), `UPDATE send_queue SET state = 'failed', detail = $2, may_have_delivered = false
		WHERE id = $1 AND state = 'sent'`, id, clampDetail(detail))
	if err != nil {
		return false, fmt.Errorf("sendqueue: reject: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ForManagedRound is the caller's message that carries managed round id
// (migration 0272), ok false when none was queued: how a round interrupted
// between its record and its message is told from one whose message exists.
func (s *PGStore) ForManagedRound(ctx context.Context, id int64) (Item, bool, error) {
	it, err := scanItem(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM send_queue WHERE managed_round_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, false, nil
	}
	return it, err == nil, err
}

// Retention is how long a finished message is kept (a person's own failure is
// listed under the composer, List) before Prune deletes it.
const Retention = 7 * 24 * time.Hour

// Prune deletes every message that finished before before.
func (s *PGStore) Prune(ctx context.Context, before time.Time) (int, error) {
	tag, err := s.pool.Exec(sys(ctx), `DELETE FROM send_queue WHERE state NOT IN ('queued', 'sending') AND finished_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("sendqueue: prune: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// musterOriginSQL is MusterOrigin in SQL: a row of muster's own (a route, a
// chief nudge, a chief forward). THE one SQL statement of it, for every query
// that tells muster's messages from a person's.
const musterOriginSQL = `(route_id IS NOT NULL OR chief_nudge_id IS NOT NULL OR chief_forward_dispatch IS NOT NULL OR session_wake_id IS NOT NULL OR managed_round_id IS NOT NULL)`

// MusterOrigins is how many of muster's own origins it carries (a route, a
// chief nudge, a chief forward): 0 for a person's message. THE predicate every
// "a person's own message" check reads (MusterOrigin), so a new origin cannot
// be missed at one of them.
func (it Item) MusterOrigins() int {
	n := 0
	if it.ManagedRoundID != 0 {
		n++
	}
	if it.RouteID != "" {
		n++
	}
	if it.ChiefNudgeID != 0 {
		n++
	}
	if it.ChiefForwardDispatch != 0 {
		n++
	}
	if it.SessionWakeID != 0 {
		n++
	}
	return n
}

// MusterOrigin reports whether it is muster's own message (routed, a nudge, a
// forward), never the person's: never edited and never retried.
func (it Item) MusterOrigin() bool { return it.MusterOrigins() > 0 }
