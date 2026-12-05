package builtin

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN OFFICER HANDS ITS TASK TO THE CHIEF (migration 0208; internal/api
// officer_task_handoff.go; docs/officers-builtin.md "Handing a task to the
// chief").
//
// A task an officer filed (tasks.go) may need an agent with a shell. The
// officer cannot start one, and must not: it asks its owner's CHIEF to, with
// officer_task_handoff. The hand-off is one row here, and muster puts it to
// the chief as a turn ONCE (MarkHandoffTurn), retrying while the chief is
// busy or stopped (HandoffsDue). The chief decides: its agent_dispatch raises
// the owner's approval card, and only the owner's tap starts anything.
//
// 🔴 BOUNDED, IN ONE PLACE (RecordHandoff, under one advisory lock per
// officer): only a task THIS officer filed, still open; a task at most once
// (UNIQUE (owner_id, task_id)); at most MaxHandoffsPerDay in 24 hours.
// ---------------------------------------------------------------------------

// MaxHandoffsPerDay bounds the tasks one officer hands to the chief in any 24
// hours (the officers package states it, for the kickoff that tells the
// officer).
const MaxHandoffsPerDay = officers.MaxHandoffsPerDay

// MaxHandoffWhyRunes bounds the officer's one line on why: short enough that
// a hand-off card's phone notification (internal/api officerCardSummary,
// within push.MaxNativeBody with the task, where and the repository) always
// shows it WHOLE — on the phone that line may be all the owner reads before
// approving.
const MaxHandoffWhyRunes = 100

// HandoffDueWithin is how long an undelivered hand-off stays due: past it, the
// sweep stops retrying it (the task is still on the board).
const HandoffDueWithin = 7 * 24 * time.Hour

// The hand-off refusals.
var (
	// ErrHandoffNotOurs: the task is not one this officer filed and that is
	// live (another officer's, the owner's own, another owner's, dismissed or
	// missing all read the same).
	ErrHandoffNotOurs = errors.New("builtin: not a task of this officer's")
	// ErrHandoffFinished: the task is complete.
	ErrHandoffFinished = errors.New("builtin: the task is complete")
	// ErrHandoffTaken: the task was already handed to the chief.
	ErrHandoffTaken = errors.New("builtin: the task was already handed to the chief")
	// ErrHandoffNeedsTarget: the chief put the task to its owner as a question
	// after an untargeted hand-off (ReleaseRoutedHandoff), so a new hand-off
	// of it must name its target.
	ErrHandoffNeedsTarget = errors.New("builtin: the task was routed to its owner; hand it off again only with a target")
	// ErrHandoffDailyCap: the officer handed off MaxHandoffsPerDay tasks in
	// the last 24 hours.
	ErrHandoffDailyCap = errors.New("builtin: the officer handed off the most tasks allowed in a day")
)

// Handoff is one task an officer handed to its owner's chief.
type Handoff struct {
	ID          int64
	Owner       int64
	Officer     string
	TaskID      int64
	Instance    string
	Why         string
	CreatedAt   time.Time
	ChiefTurnAt *time.Time
	// Targeted (RecordHandoff's input only): the officer named the target, so
	// muster files the owner's card itself and the hand-off is NEVER put to
	// the chief. Its row is written already stamped (chief_turn_at, meaning
	// "delivered — as a card to the owner") in the insert itself, so the
	// sweep (HandoffsDue) can never take it in between.
	Targeted bool
}

// HandoffWhyRefusal is why the officer's why may not be stored, or "": one
// line of 1 to MaxHandoffWhyRunes characters, UTF-8 without NUL.
func HandoffWhyRefusal(why string) string {
	w := strings.TrimSpace(why)
	switch {
	case w == "":
		return "why is required: one line on why the task needs an agent (a shell, a host)"
	case utf8.RuneCountInString(w) > MaxHandoffWhyRunes:
		return "why is at most " + strconv.Itoa(MaxHandoffWhyRunes) + " characters"
	case strings.ContainsAny(w, "\r\n"):
		return "why is one line"
	case !utf8.ValidString(w) || strings.ContainsRune(w, 0):
		return "why must be UTF-8 text without NUL"
	}
	return ""
}

const handoffCols = `id, owner_id, officer, task_id, instance, why, created_at, chief_turn_at`

func scanHandoff(row pgx.Row) (Handoff, error) {
	var h Handoff
	err := row.Scan(&h.ID, &h.Owner, &h.Officer, &h.TaskID, &h.Instance, &h.Why, &h.CreatedAt, &h.ChiefTurnAt)
	return h, err
}

// RecordHandoff records officer h.Officer's hand-off of task h.TaskID to its
// owner's chief, or refuses it (ErrHandoffNotOurs, ErrHandoffFinished,
// ErrHandoffTaken, ErrHandoffDailyCap) — every check and the insert under one
// advisory lock per officer, so neither the dedupe nor the cap can be raced
// past. Run as the officer's owner (h.Owner).
func (s *Store) RecordHandoff(ctx context.Context, h Handoff) (Handoff, error) {
	by := notes.CreatedByOfficer(h.Officer)
	if by == nil {
		return Handoff{}, ErrHandoffNotOurs
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Handoff{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"muster.officer_handoff:"+strconv.FormatInt(h.Owner, 10)+":"+h.Officer); err != nil {
		return Handoff{}, err
	}
	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM notes WHERE id = $1 AND owner_id = $2 AND created_by = $3 AND deleted_at IS NULL`,
		h.TaskID, h.Owner, *by).Scan(&status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Handoff{}, ErrHandoffNotOurs
	case err != nil:
		return Handoff{}, err
	case status == notes.StatusComplete:
		return Handoff{}, ErrHandoffFinished
	}
	// The day counts every hand-off of the officer's in it, a ROUTED one
	// (ReleaseRoutedHandoff) included: a routed release refunds nothing.
	var taken, routed bool
	var day int
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM officer_task_handoffs WHERE owner_id = $1 AND task_id = $2 AND routed_at IS NULL),
			EXISTS (SELECT 1 FROM officer_task_handoffs WHERE owner_id = $1 AND task_id = $2 AND routed_at IS NOT NULL),
			(SELECT count(*) FROM officer_task_handoffs WHERE owner_id = $1 AND officer = $3 AND created_at > now() - interval '24 hours')`,
		h.Owner, h.TaskID, h.Officer).Scan(&taken, &routed, &day); err != nil {
		return Handoff{}, err
	}
	switch {
	case taken:
		return Handoff{}, ErrHandoffTaken
	case routed && !h.Targeted:
		return Handoff{}, ErrHandoffNeedsTarget
	case day >= MaxHandoffsPerDay:
		return Handoff{}, ErrHandoffDailyCap
	}
	out, err := scanHandoff(tx.QueryRow(ctx, `INSERT INTO officer_task_handoffs (owner_id, officer, task_id, instance, why, chief_turn_at, targeted)
		VALUES ($1, $2, $3, $4, $5, CASE WHEN $6::boolean THEN now() END, $6::boolean) RETURNING `+handoffCols,
		h.Owner, h.Officer, h.TaskID, h.Instance, strings.TrimSpace(h.Why), h.Targeted))
	if err != nil {
		return Handoff{}, err
	}
	return out, tx.Commit(ctx)
}

// MaxDueHandoffsPerOwner bounds one owner's hand-offs in one sweep's page,
// so an owner whose chief cannot take a turn never starves another's.
const MaxDueHandoffsPerOwner = 3

// HandoffsDue is the sweep's retry page: first every undeliverable hand-off
// is RETIRED (retired_at; never put to the chief) — older than
// HandoffDueWithin, or whose task is no longer live and open (dismissed,
// complete, gone) — then the hand-offs not yet put to their chief, at most
// MaxDueHandoffsPerOwner per owner and limit in all, every owner's first
// before any owner's second (fair: one owner's stuck rows never fill the
// page). Every owner's rows, so it runs with the SYSTEM scope (authz.System,
// ledgered in internal/authz): each is then put as its own owner.
func (s *Store) HandoffsDue(ctx context.Context, limit int) ([]Handoff, error) {
	sys := authz.System(ctx)
	if _, err := s.pool.Exec(sys, `UPDATE officer_task_handoffs h SET retired_at = now()
		WHERE chief_turn_at IS NULL AND retired_at IS NULL
		  AND (created_at <= now() - make_interval(secs => $1)
		       OR NOT EXISTS (SELECT 1 FROM notes n WHERE n.id = h.task_id AND n.owner_id = h.owner_id
		                      AND n.deleted_at IS NULL AND n.status <> 'complete'))`, HandoffDueWithin.Seconds()); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(sys, `SELECT `+handoffCols+` FROM (
			SELECT `+handoffCols+`, row_number() OVER (PARTITION BY owner_id ORDER BY id) AS rn
			FROM officer_task_handoffs WHERE chief_turn_at IS NULL AND retired_at IS NULL) d
		WHERE rn <= $1 ORDER BY rn, id LIMIT $2`, MaxDueHandoffsPerOwner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Handoff
	for rows.Next() {
		h, err := scanHandoff(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// MarkHandoffTurn takes hand-off id's ONE turn: true when this call stamped
// chief_turn_at — it was not put before, is not retired, is within
// HandoffDueWithin, and its task is still live and open (re-checked here, as
// MarkQuestionTurn re-checks its ask) — false otherwise.
func (s *Store) MarkHandoffTurn(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE officer_task_handoffs h SET chief_turn_at = now()
		WHERE id = $1 AND chief_turn_at IS NULL AND retired_at IS NULL AND created_at > now() - make_interval(secs => $2)
		  AND EXISTS (SELECT 1 FROM notes n WHERE n.id = h.task_id AND n.owner_id = h.owner_id
		              AND n.deleted_at IS NULL AND n.status <> 'complete')`, id, HandoffDueWithin.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteHandoff removes hand-off id: a hand-off that named its target whose
// owner card muster could not file (internal/api officer_task_handoff.go) is
// undone, so the task may be handed off again and the day's count is not
// spent on a card nobody saw. Run as the officer's owner.
//
// A hand-off that names its target is never put to the chief: RecordHandoff
// writes its row with chief_turn_at already set (Handoff.Targeted), in the
// insert itself, so the sweep (HandoffsDue) never sees it unstamped, and that
// stamp then means "delivered — as a card to the owner", not a chief turn.
//
// It also releases a hand-off whose owner approved the card but whose start
// muster could not make (completeHandoffCard): the officer is told why and
// may hand the task off again.
func (s *Store) DeleteHandoff(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM officer_task_handoffs WHERE id = $1`, id)
	return err
}

// ReleaseRoutedHandoff releases task taskID's hand-off when the CHIEF, having
// been put it as a turn, answered by putting the task to the owner as a
// question (task_route_attention) instead of starting an agent: the row is
// stamped routed_at and KEPT, so the officer may hand the task off again —
// but only with a target, which files the owner's card directly
// (ErrHandoffNeedsTarget refuses an untargeted one) — and it still counts
// toward the officer's day: a routed release refunds nothing, so an officer
// cannot loop a task through chief turns and owner asks. Only a hand-off
// that was put to the chief (chief_turn_at set) and named no target
// (migration 0216): a targeted one's card is the owner's to answer, and one
// not yet put to the chief is still on its way. It returns the released row,
// and whether there was one. Run as the task's owner.
func (s *Store) ReleaseRoutedHandoff(ctx context.Context, taskID int64) (Handoff, bool, error) {
	h, err := scanHandoff(s.pool.QueryRow(ctx, `UPDATE officer_task_handoffs SET routed_at = now()
		WHERE task_id = $1 AND NOT targeted AND chief_turn_at IS NOT NULL AND retired_at IS NULL AND routed_at IS NULL
		RETURNING `+handoffCols, taskID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Handoff{}, false, nil
	case err != nil:
		return Handoff{}, false, err
	}
	return h, true, nil
}

// UnmarkHandoffTurn gives hand-off id's turn back to the sweep (the chief's
// runtime provably took nothing).
func (s *Store) UnmarkHandoffTurn(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE officer_task_handoffs SET chief_turn_at = NULL WHERE id = $1`, id)
	return err
}
