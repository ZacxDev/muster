package managed

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/users"
)

// Place is where a conversation is now.
type Place struct{ Host, TmuxSession, Window string }

// Verdict is one check's result, for Decide.
type Verdict struct {
	ID     int64
	Rev    int
	Streak string
	Answer Answer
	// Failed, when set, is why there is no answer: the call failed, or what it
	// returned could not be read. Answer is then ignored.
	Failed string
	Now    time.Time
}

// Decided is what Decide recorded.
type Decided struct {
	Session Session // as it is now
	Round   Round
	// Pause is the reason it was paused by this check, "" when it was not.
	Pause string
}

// Store is managed_sessions and managed_rounds, as the caller's principal.
type Store interface {
	// Owners is every enabled person with something for the sweep to do
	// (system scope): an active managed session, or a prompt on its way.
	Owners(ctx context.Context) ([]int64, error)
	// List is the caller's current managed sessions, newest first.
	List(ctx context.Context) ([]Session, error)
	Get(ctx context.Context, id int64) (Session, error)
	// Current is the caller's current managed session for conversation key.
	Current(ctx context.Context, key string) (Session, bool, error)
	// PromptAt is the prompt of the caller's newest managed session last seen in
	// window p, whatever conversation it was for, "" for none: what the form
	// offers after the conversation in a window was replaced.
	PromptAt(ctx context.Context, p Place) (Session, bool, error)
	// Save turns managing on for conversation key, or changes it, under the
	// sign-in authorized. okStreak is the idle stretch the owner saw.
	Save(ctx context.Context, key string, p Place, set Settings, authorized time.Time, okStreak string) (Session, error)
	// Resume makes a paused one active again, its count of rounds afresh.
	Resume(ctx context.Context, id int64, authorized time.Time, okStreak string) (Session, error)
	// Pause pauses an active one; false when it was not active.
	Pause(ctx context.Context, id int64, reason, line string) (bool, error)
	// End turns it off for good (its rounds are kept); false when it was off.
	End(ctx context.Context, id int64) (bool, error)
	// Seen records where the conversation is; Miss that a listing did not hold
	// it, and returns how many in a row have not.
	Seen(ctx context.Context, id int64, p Place) error
	Miss(ctx context.Context, id int64) (int, error)
	SetNotice(ctx context.Context, id, ask int64) error
	// ByNotices is the caller's managed sessions that raised any of asks.
	ByNotices(ctx context.Context, asks []int64) (map[int64]Session, error)

	Sends(ctx context.Context, m Session, now time.Time) (Sends, error)
	Rounds(ctx context.Context, id int64, limit int) ([]Round, error)
	Round(ctx context.Context, id int64) (Round, error)
	// QueuedRounds is the caller's prompts on their way.
	QueuedRounds(ctx context.Context) ([]Round, error)
	// Decide records one check. 🔴 It re-reads the session under its row's lock
	// and asks LimitHold again, so nothing that changed while the chief was
	// thinking is missed. recorded is false, and nothing was written, when the
	// session was paused, changed or already decided meanwhile.
	Decide(ctx context.Context, v Verdict) (d Decided, recorded bool, err error)
	// Settle moves a queued round to outcome at at. recorded is false when it was
	// not queued. 🔴 WHAT THE OUTCOME MEANS FOR THE SESSION IS THE SAME
	// TRANSACTION: a prompt its owner cancelled pauses it, and so does the
	// MaxFailed-th try in a row that came to nothing (d.Pause), so nothing that
	// stops in between can queue the same prompt again.
	Settle(ctx context.Context, round int64, outcome, detail string, at time.Time) (d Decided, recorded bool, err error)
	// Told records that the owner was told of key, the question or limit that
	// holds it now; false when they already were. "" clears it.
	Told(ctx context.Context, id int64, key string) (bool, error)
}

// ErrNotFound: no such managed session (or round) among the caller's.
var ErrNotFound = errors.New("managed: no such managed session")

// PG is Store on Postgres, under row-level security.
type PG struct{ pool *pgxpool.Pool }

// NewPG is Store over pool.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

// mine holds with row-level security rolled back too.
const mine = `owner_id = nullif(current_setting('muster.uid', true), '')::bigint`

const sessionCols = `id, owner_id, session_key, mirror_host, mirror_session, mirror_window, prompt, gap_minutes, daily_limit, time_zone,
	authorized_at, rev, run, status, pause_reason, pause_line, progress_due, no_progress, wait_until, wait_streak, failed_checks, retry_at,
	ok_streak, missed_passes, coalesce(notice_ask_id, 0), told_key, created_at, updated_at, ended_at`

func scanSession(row pgx.Row) (Session, error) {
	var m Session
	var gap int
	var wait, retry, ended *time.Time
	err := row.Scan(&m.ID, &m.Owner, &m.Key, &m.Host, &m.TmuxSession, &m.Window, &m.Prompt, &gap, &m.Daily, &m.Zone,
		&m.AuthorizedAt, &m.Rev, &m.Run, &m.Status, &m.PauseReason, &m.PauseLine, &m.ProgressDue, &m.NoProgress, &wait, &m.WaitStreak,
		&m.FailedChecks, &retry, &m.OKStreak, &m.Missed, &m.NoticeAsk, &m.ToldKey, &m.CreatedAt, &m.UpdatedAt, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	m.Gap = time.Duration(gap) * time.Minute
	m.WaitUntil, m.RetryAt, m.EndedAt = timeOf(wait), timeOf(retry), timeOf(ended)
	return m, err
}

const roundCols = `id, owner_id, managed_id, rev, run, streak_key, decision, progress, line, wait_until, outcome, detail,
	coalesce(send_queue_id, 0), decided_at, sent_at`

func scanRound(row pgx.Row) (Round, error) {
	var r Round
	var wait, sent *time.Time
	err := row.Scan(&r.ID, &r.Owner, &r.ManagedID, &r.Rev, &r.Run, &r.Streak, &r.Decision, &r.Progress, &r.Line, &wait, &r.Outcome,
		&r.Detail, &r.SendQueueID, &r.DecidedAt, &sent)
	if errors.Is(err, pgx.ErrNoRows) {
		return Round{}, ErrNotFound
	}
	r.WaitUntil, r.SentAt = timeOf(wait), timeOf(sent)
	return r, err
}

func timeOf(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

// sys is the store's one system-scope helper (internal/authz's ledger names
// it): the owners the sweep visits. Everything else runs as its owner.
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

// Owners implements Store.
func (p *PG) Owners(ctx context.Context) ([]int64, error) {
	rows, err := p.pool.Query(sys(ctx), `SELECT id FROM users WHERE id IN (`+users.EnabledPersonIDs+`)
		AND (EXISTS (SELECT 1 FROM managed_sessions m WHERE m.owner_id = users.id AND m.ended_at IS NULL AND m.status = 'active')
			OR EXISTS (SELECT 1 FROM managed_rounds r WHERE r.owner_id = users.id AND r.outcome = 'queued')) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// List implements Store.
func (p *PG) List(ctx context.Context) ([]Session, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+sessionCols+` FROM managed_sessions WHERE `+mine+` AND ended_at IS NULL ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) { return scanSession(r) })
}

// Get implements Store.
func (p *PG) Get(ctx context.Context, id int64) (Session, error) {
	return scanSession(p.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM managed_sessions WHERE id = $1 AND `+mine, id))
}

func found(m Session, err error) (Session, bool, error) {
	if errors.Is(err, ErrNotFound) {
		return Session{}, false, nil
	}
	return m, err == nil, err
}

// Current implements Store.
func (p *PG) Current(ctx context.Context, key string) (Session, bool, error) {
	return found(scanSession(p.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM managed_sessions
		WHERE session_key = $1 AND ended_at IS NULL AND `+mine, key)))
}

// PromptAt implements Store.
func (p *PG) PromptAt(ctx context.Context, at Place) (Session, bool, error) {
	return found(scanSession(p.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM managed_sessions
		WHERE mirror_host = $1 AND mirror_session = $2 AND mirror_window = $3 AND `+mine+` ORDER BY id DESC LIMIT 1`,
		at.Host, at.TmuxSession, at.Window)))
}

// Object is the audit_log object naming managed session id.
func Object(id int64) string { return "managed_session:" + strconv.FormatInt(id, 10) }

// audit writes one audit_log row about m in tx. 🔴 Never the prompt, the
// chief's line or any session text: only the settings and what happened.
func audit(ctx context.Context, tx pgx.Tx, action string, m Session, more map[string]any) error {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return errors.New("managed: an audited write needs a user principal")
	}
	d := map[string]any{"session_key": m.Key, "host": m.Host, "gap_minutes": int(m.Gap / time.Minute), "daily": m.Daily, "rev": m.Rev}
	for k, v := range more {
		d[k] = v
	}
	return users.AuditTx(ctx, tx, users.Actor{UserID: p.UserID, Via: p.Via}, action, Object(m.ID), d)
}

// reactivate is the SET list that makes a paused session active afresh.
const reactivate = `status = 'active', pause_reason = '', pause_line = '', run = run + 1, no_progress = 0, progress_due = false,
	wait_until = NULL, wait_streak = '', failed_checks = 0, retry_at = NULL, missed_passes = 0, told_key = ''`

// Save implements Store.
func (p *PG) Save(ctx context.Context, key string, at Place, set Settings, authorized time.Time, okStreak string) (Session, error) {
	if authorized.IsZero() {
		return Session{}, errors.New("managed: turning it on needs the sign-in it was confirmed under")
	}
	var out Session
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		old, had, err := found(scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM managed_sessions
			WHERE session_key = $1 AND ended_at IS NULL AND `+mine+` FOR UPDATE`, key)))
		if err != nil {
			return err
		}
		action := "managed_session.on"
		if had {
			action = "managed_session.changed"
			wake := "retry_at = NULL, failed_checks = 0"
			if old.Status == Paused {
				wake = reactivate
			}
			out, err = scanSession(tx.QueryRow(ctx, `UPDATE managed_sessions SET mirror_host = $2, mirror_session = $3, mirror_window = $4,
				prompt = $5, gap_minutes = $6, daily_limit = $7, time_zone = $8, authorized_at = $9, ok_streak = $10, rev = rev + 1,
				updated_at = now(), `+wake+` WHERE id = $1 RETURNING `+sessionCols,
				old.ID, at.Host, at.TmuxSession, at.Window, set.Prompt, int(set.Gap/time.Minute), set.Daily, set.Zone, authorized, okStreak))
		} else {
			out, err = scanSession(tx.QueryRow(ctx, `INSERT INTO managed_sessions (session_key, mirror_host, mirror_session, mirror_window,
				prompt, gap_minutes, daily_limit, time_zone, authorized_at, ok_streak)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+sessionCols,
				key, at.Host, at.TmuxSession, at.Window, set.Prompt, int(set.Gap/time.Minute), set.Daily, set.Zone, authorized, okStreak))
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, action, out, nil)
	})
	return out, err
}

// Resume implements Store.
func (p *PG) Resume(ctx context.Context, id int64, authorized time.Time, okStreak string) (Session, error) {
	if authorized.IsZero() {
		return Session{}, errors.New("managed: resuming needs the sign-in it was confirmed under")
	}
	var out Session
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var err error
		out, err = scanSession(tx.QueryRow(ctx, `UPDATE managed_sessions SET `+reactivate+`, rev = rev + 1, authorized_at = $2, ok_streak = $3,
			updated_at = now() WHERE id = $1 AND status = 'paused' AND ended_at IS NULL AND `+mine+` RETURNING `+sessionCols, id, authorized, okStreak))
		if err != nil {
			return err
		}
		return audit(ctx, tx, "managed_session.resumed", out, nil)
	})
	return out, err
}

func pauseTx(ctx context.Context, tx pgx.Tx, id int64, reason, line string) (Session, bool, error) {
	m, ok, err := found(scanSession(tx.QueryRow(ctx, `UPDATE managed_sessions SET status = 'paused', pause_reason = $2, pause_line = $3,
		rev = rev + 1, updated_at = now() WHERE id = $1 AND status = 'active' AND ended_at IS NULL AND `+mine+` RETURNING `+sessionCols,
		id, reason, fence.Cut(line, maxLineRunes))))
	if err != nil || !ok {
		return m, false, err
	}
	return m, true, audit(ctx, tx, "managed_session.paused", m, map[string]any{"reason": reason})
}

// Pause implements Store.
func (p *PG) Pause(ctx context.Context, id int64, reason, line string) (paused bool, err error) {
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		_, paused, err = pauseTx(ctx, tx, id, reason, line)
		return err
	})
	return paused, err
}

// End implements Store.
func (p *PG) End(ctx context.Context, id int64) (ended bool, err error) {
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		m, ok, err := found(scanSession(tx.QueryRow(ctx, `UPDATE managed_sessions SET ended_at = now(), updated_at = now(), rev = rev + 1
			WHERE id = $1 AND ended_at IS NULL AND `+mine+` RETURNING `+sessionCols, id)))
		if err != nil || !ok {
			return err
		}
		ended = true
		return audit(ctx, tx, "managed_session.off", m, nil)
	})
	return ended, err
}

// Seen implements Store.
func (p *PG) Seen(ctx context.Context, id int64, at Place) error {
	_, err := p.pool.Exec(ctx, `UPDATE managed_sessions SET mirror_host = $2, mirror_session = $3, mirror_window = $4, missed_passes = 0
		WHERE id = $1 AND `+mine+` AND (missed_passes <> 0 OR (mirror_host, mirror_session, mirror_window) IS DISTINCT FROM ($2, $3, $4))`,
		id, at.Host, at.TmuxSession, at.Window)
	return err
}

// Miss implements Store.
func (p *PG) Miss(ctx context.Context, id int64) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `UPDATE managed_sessions SET missed_passes = missed_passes + 1 WHERE id = $1 AND `+mine+` RETURNING missed_passes`, id).Scan(&n)
	return n, err
}

// SetNotice implements Store.
func (p *PG) SetNotice(ctx context.Context, id, ask int64) error {
	_, err := p.pool.Exec(ctx, `UPDATE managed_sessions SET notice_ask_id = nullif($2::bigint, 0) WHERE id = $1 AND `+mine, id, ask)
	return err
}

// ByNotices implements Store.
func (p *PG) ByNotices(ctx context.Context, asks []int64) (map[int64]Session, error) {
	out := map[int64]Session{}
	if len(asks) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, `SELECT `+sessionCols+` FROM managed_sessions WHERE notice_ask_id = ANY($1) AND `+mine, asks)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) { return scanSession(r) })
	for _, m := range list {
		out[m.NoticeAsk] = m
	}
	return out, err
}

// querier is the pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// sendsOf is what was sent for m already (Sends). 🔴 COUNTED FOR THE
// CONVERSATION, NOT THE ROW: turning it off and on again starts a new row, and
// neither the gap nor the day's limit afresh. A day counts what was sent in
// it, or decided in it and still on its way: a prompt queued before midnight
// and typed after it is the new day's, once.
func sendsOf(ctx context.Context, q querier, m Session, now time.Time) (Sends, error) {
	var s Sends
	var last *time.Time
	var streak *string
	err := q.QueryRow(ctx, `SELECT max(coalesce(sent_at, decided_at)) FILTER (WHERE outcome IN ('queued', 'sent', 'not_sent')),
			count(*) FILTER (WHERE outcome IN ('queued', 'sent') AND coalesce(sent_at, decided_at) >= $2),
			coalesce(bool_or(outcome = 'queued'), false),
			(array_agg(streak_key ORDER BY id DESC) FILTER (WHERE outcome IN ('queued', 'sent') AND managed_id = $1 AND run = $3))[1]
		FROM managed_rounds WHERE managed_id IN (SELECT id FROM managed_sessions WHERE session_key = $4 AND `+mine+`) AND `+mine,
		m.ID, DayStart(now, m.Zone), m.Run, m.Key).Scan(&last, &s.Today, &s.InFlight, &streak)
	s.LastAt = timeOf(last)
	if streak != nil {
		s.LastStreak = *streak
	}
	return s, err
}

// Sends implements Store.
func (p *PG) Sends(ctx context.Context, m Session, now time.Time) (Sends, error) {
	return sendsOf(ctx, p.pool, m, now)
}

// Rounds implements Store.
func (p *PG) Rounds(ctx context.Context, id int64, limit int) ([]Round, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+roundCols+` FROM managed_rounds WHERE managed_id = $1 AND `+mine+` ORDER BY id DESC LIMIT $2`, id, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Round, error) { return scanRound(r) })
}

// Round implements Store.
func (p *PG) Round(ctx context.Context, id int64) (Round, error) {
	return scanRound(p.pool.QueryRow(ctx, `SELECT `+roundCols+` FROM managed_rounds WHERE id = $1 AND `+mine, id))
}

// QueuedRounds implements Store.
func (p *PG) QueuedRounds(ctx context.Context) ([]Round, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+roundCols+` FROM managed_rounds WHERE outcome = 'queued' AND `+mine+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Round, error) { return scanRound(r) })
}

// insertRound writes r for m; ok false when this idle stretch already has a
// prompt on its way or sent (managed_rounds_one_send).
func insertRound(ctx context.Context, tx pgx.Tx, m Session, r Round, now time.Time) (Round, bool, error) {
	out, err := scanRound(tx.QueryRow(ctx, `INSERT INTO managed_rounds (managed_id, rev, run, streak_key, decision, progress, line, wait_until,
			outcome, detail, decided_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT DO NOTHING RETURNING `+roundCols,
		m.ID, m.Rev, m.Run, r.Streak, r.Decision, r.Progress, r.Line, nullTime(r.WaitUntil), r.Outcome, fence.Cut(r.Detail, maxDetailRunes-1), now))
	if errors.Is(err, ErrNotFound) {
		return Round{}, false, nil
	}
	return out, err == nil, err
}

// Decide implements Store.
func (p *PG) Decide(ctx context.Context, v Verdict) (d Decided, recorded bool, err error) {
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		m, ok, err := found(scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM managed_sessions
			WHERE id = $1 AND ended_at IS NULL AND `+mine+` FOR UPDATE`, v.ID)))
		if err != nil || !ok || m.Status != Active || m.Rev != v.Rev {
			return err
		}
		sends, err := sendsOf(ctx, tx, m, v.Now)
		if err != nil {
			return err
		}
		if hold, _ := LimitHold(m, sends, v.Now); hold != Due {
			return nil
		}
		if hold, _ := checkedHold(m, v.Streak, v.Now); hold != Due {
			return nil
		}
		r := Round{Streak: v.Streak, Decision: v.Answer.Decision, Line: v.Answer.Line}
		pause := ""
		if v.Failed != "" {
			r = Round{Streak: v.Streak, Decision: Invalid, Outcome: OutFailed, Detail: v.Failed}
			if m.FailedChecks++; m.FailedChecks >= MaxFailed {
				pause = PauseFailing
			}
			m.RetryAt = v.Now.Add(RetryAfter(m.FailedChecks))
		} else {
			m.RetryAt = time.Time{}
			if v.Answer.Decision != Send {
				// A send is not a try that worked until it is typed (Settle).
				m.FailedChecks = 0
			}
			switch v.Answer.Decision {
			case Wait:
				r.Outcome = OutWaited
				until, err := waitUntil(ctx, tx, m, v)
				if err != nil {
					return err
				}
				if until.IsZero() {
					pause = PauseWaited
				} else {
					r.WaitUntil, m.WaitUntil, m.WaitStreak = until, until, v.Streak
				}
			case Stop, Send:
				// What the prompt before this one brought is judged here, once.
				if m.ProgressDue && v.Answer.Progress != nil {
					r.Progress, m.ProgressDue = v.Answer.Progress, false
					if m.NoProgress++; *v.Answer.Progress {
						m.NoProgress = 0
					}
				}
				r.Outcome = OutQueued
				m.WaitUntil, m.WaitStreak = time.Time{}, ""
				switch {
				case v.Answer.Decision == Stop:
					pause = PauseStopped
				case m.NoProgress >= MaxNoProgress:
					pause = PauseNoProgress
				}
				if pause != "" {
					r.Decision, r.Outcome = Stop, OutStopped
				}
			default:
				return ErrAnswer
			}
		}
		if d.Round, ok, err = insertRound(ctx, tx, m, r, v.Now); err != nil || !ok {
			return err
		}
		if m, err = scanSession(tx.QueryRow(ctx, `UPDATE managed_sessions SET progress_due = $2, no_progress = $3, wait_until = $4, wait_streak = $5,
				failed_checks = $6, retry_at = $7, updated_at = now() WHERE id = $1 RETURNING `+sessionCols,
			m.ID, m.ProgressDue, m.NoProgress, nullTime(m.WaitUntil), m.WaitStreak, m.FailedChecks, nullTime(m.RetryAt))); err != nil {
			return err
		}
		if err := audit(ctx, tx, "managed_session.checked", m, map[string]any{"round": d.Round.ID, "decision": d.Round.Decision,
			"outcome": d.Round.Outcome}); err != nil {
			return err
		}
		if pause != "" {
			if m, ok, err = pauseTx(ctx, tx, m.ID, pause, d.Round.Line+d.Round.Detail); err != nil {
				return err
			}
		}
		d.Session, d.Pause, recorded = m, pause, true
		return nil
	})
	if err != nil {
		return Decided{}, false, err
	}
	return d, recorded, nil
}

// waitUntil is when a wait on v's message ends, zero when it has waited on that
// message for MaxWaitTotal already.
func waitUntil(ctx context.Context, tx pgx.Tx, m Session, v Verdict) (time.Time, error) {
	var first *time.Time
	if err := tx.QueryRow(ctx, `SELECT min(decided_at) FROM managed_rounds WHERE managed_id = $1 AND run = $2 AND streak_key = $3
		AND outcome = 'waited' AND `+mine, m.ID, m.Run, v.Streak).Scan(&first); err != nil {
		return time.Time{}, err
	}
	until := v.Now.Add(WaitFor(v.Answer.WaitMinutes, m.Gap))
	if first != nil {
		end := first.Add(MaxWaitTotal)
		if !v.Now.Before(end) {
			return time.Time{}, nil
		}
		if until.After(end) {
			until = end
		}
	}
	return until, nil
}

// Settle implements Store.
func (p *PG) Settle(ctx context.Context, round int64, outcome, detail string, at time.Time) (d Decided, recorded bool, err error) {
	var sent any
	if outcome == OutSent {
		sent = at
	}
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		r, err := scanRound(tx.QueryRow(ctx, `UPDATE managed_rounds SET outcome = $2, detail = $3, sent_at = $4
			WHERE id = $1 AND outcome = 'queued' AND `+mine+` RETURNING `+roundCols, round, outcome, fence.Cut(detail, maxDetailRunes-1), sent))
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// Only a prompt that was sent has something to judge at the next check,
		// and ends a row of tries that came to nothing.
		m, err := scanSession(tx.QueryRow(ctx, `UPDATE managed_sessions SET progress_due = progress_due OR ($2 AND run = $3),
				failed_checks = CASE WHEN $2 THEN 0 WHEN $4 THEN failed_checks + 1 ELSE failed_checks END, updated_at = now()
			WHERE id = $1 RETURNING `+sessionCols, r.ManagedID, outcome == OutSent, r.Run, outcome == OutNotSent))
		if err != nil {
			return err
		}
		if err := audit(ctx, tx, "managed_session.settled", m, map[string]any{"round": r.ID, "outcome": outcome}); err != nil {
			return err
		}
		pause, line := "", ""
		switch {
		case m.Rev != r.Rev: // paused, changed or turned off since: nothing to add
		case outcome == OutCancelled:
			pause = PauseCancelled
		case outcome == OutNotSent && m.FailedChecks >= MaxFailed:
			pause, line = PauseFailing, detail
		}
		if pause != "" {
			var ok bool
			if m, ok, err = pauseTx(ctx, tx, m.ID, pause, line); err != nil {
				return err
			}
			if !ok {
				pause = ""
			}
		}
		d, recorded = Decided{Session: m, Round: r, Pause: pause}, true
		return nil
	})
	if err != nil {
		return Decided{}, false, err
	}
	return d, recorded, nil
}

// Told implements Store.
func (p *PG) Told(ctx context.Context, id int64, key string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE managed_sessions SET told_key = $2 WHERE id = $1 AND told_key <> $2 AND `+mine, id, key)
	return err == nil && tag.RowsAffected() == 1, err
}
