package lander

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// PG is the Lander's tables (migration 0273). It implements Store for the
// engine; the methods after it are the owner's, the askers' and the
// reviewers'. 🔴 EVERY METHOD RUNS UNDER THE CALLER'S PRINCIPAL: row-level
// security confines it to that owner's rows.
type PG struct{ pool *pgxpool.Pool }

// NewPG returns a store on pool.
func NewPG(pool *pgxpool.Pool) *PG { return &PG{pool: pool} }

var _ Store = (*PG)(nil)

// tx runs f in one transaction.
func (s *PG) tx(ctx context.Context, f func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, f)
}

// led runs f in one transaction that holds the state row and only while l
// still leads. The row's lock orders it against a takeover and against every
// owner's action (locked).
func (s *PG) led(ctx context.Context, l Lead, f func(tx pgx.Tx) error) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT holder = $1 AND epoch = $2 FROM lander_state FOR UPDATE`, l.Holder, l.Epoch).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !ok) {
			return ErrFenced
		}
		if err != nil {
			return err
		}
		return f(tx)
	})
}

// locked runs f in one transaction that holds the state row, made if it is
// not there: an owner's or an asker's action, in order with the engine's.
func (s *PG) locked(ctx context.Context, f func(tx pgx.Tx) error) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO lander_state DEFAULT VALUES ON CONFLICT (owner_id) DO NOTHING`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM lander_state FOR UPDATE`); err != nil {
			return err
		}
		return f(tx)
	})
}

func at(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func orNull(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

const stateCols = `epoch, lease_until, mode, first_on_at, main_sha, watched_at, rule_pin, rule_now, rule_why, rule_hidden, rule_since, rule_read_at, coalesce(page_id, 0), week_done, publish_now`

func scanState(row pgx.Row) (State, error) {
	var st State
	var lease, on, watched, since, read, week *time.Time
	err := row.Scan(&st.Epoch, &lease, &st.OwnerMode, &on, &st.MainSHA, &watched, &st.RulePin, &st.RuleNow, &st.RuleWhy, &st.RuleHidden, &since, &read, &st.PageID, &week, &st.PublishNow)
	st.LeaseUntil, st.FirstOnAt, st.WatchedAt, st.RuleSince, st.RuleReadAt, st.WeekDone = at(lease), at(on), at(watched), at(since), at(read), at(week)
	return st, err
}

// State is the Lander's row, zero when it has none yet.
func (s *PG) State(ctx context.Context) (State, error) {
	st, err := scanState(s.pool.QueryRow(ctx, `SELECT `+stateCols+` FROM lander_state`))
	if errors.Is(err, pgx.ErrNoRows) {
		return State{}, nil
	}
	return st, err
}

// Lead implements Store. The lease is kept on the database's clock; what the
// caller is told runs from its own clock read BEFORE the call, so it never
// believes it has longer than it does.
func (s *PG) Lead(ctx context.Context, holder string, now time.Time, ttl time.Duration) (State, Lead, bool, error) {
	var st State
	ok := false
	err := s.locked(ctx, func(tx pgx.Tx) error {
		var err error
		st, err = scanState(tx.QueryRow(ctx, `UPDATE lander_state SET
				epoch = epoch + CASE WHEN holder = $1 THEN 0 ELSE 1 END,
				holder = $1, lease_until = clock_timestamp() + make_interval(secs => $2)
			WHERE holder = $1 OR lease_until IS NULL OR lease_until < clock_timestamp()
			RETURNING `+stateCols, holder, ttl.Seconds()))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		ok = err == nil
		return err
	})
	return st, Lead{Holder: holder, Epoch: st.Epoch, Until: now.Add(ttl)}, ok, err
}

const changeCols = `id, pr, head_sha, title, asked_by, ask_host, ask_session, state, kind, reason, check_name, check_url, waiting_on,
	held, core, gate_files, gate_allowed, has_tests, files, blocked, round, owner_allowed, unclear, coalesce(batch_id, 0), pos, half_of, merge_sha, reverts_prs, reverts_shas,
	told, asked_at, ended_at,
	coalesce((SELECT s.hold_seen FROM lander_standing s WHERE s.owner_id = lander_changes.owner_id AND s.pr = lander_changes.pr), '{}'),
	coalesce((SELECT s.hold_lifted FROM lander_standing s WHERE s.owner_id = lander_changes.owner_id AND s.pr = lander_changes.pr), '{}')`

func scanChange(row pgx.CollectableRow) (Change, error) {
	var c Change
	var ended *time.Time
	err := row.Scan(&c.ID, &c.PR, &c.HeadSHA, &c.Title, &c.AskedBy, &c.AskHost, &c.AskSession, &c.State, &c.Kind, &c.Reason, &c.CheckName, &c.CheckURL,
		&c.WaitingOn, &c.Held, &c.Core, &c.GateFiles, &c.GateAllowed, &c.HasTests, &c.Files, &c.Blocked, &c.Round, &c.OwnerAllowed, &c.Unclear, &c.BatchID, &c.Pos, &c.Group, &c.MergeSHA,
		&c.RevertsPRs, &c.RevertsSHAs, &c.Told, &c.AskedAt, &ended, &c.HoldSeen, &c.HoldLifted)
	c.EndedAt = at(ended)
	return c, err
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func changes(ctx context.Context, q querier, where string, args ...any) ([]Change, error) {
	rows, err := q.Query(ctx, `SELECT `+changeCols+` FROM lander_changes WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanChange)
}

const liveStates = `state IN ('waiting', 'in_batch', 'needs_owner')`

// Changes implements Store.
func (s *PG) Changes(ctx context.Context) ([]Change, error) {
	return changes(ctx, s.pool, liveStates+` ORDER BY asked_at, id`)
}

// Untold implements Store.
func (s *PG) Untold(ctx context.Context) ([]Change, error) {
	return changes(ctx, s.pool, `state NOT IN ('waiting', 'in_batch') AND told = '' ORDER BY id LIMIT 100`)
}

// saveChange writes c's engine-owned fields if it is still in state from.
// 🔴 held, owner_allowed and what the asker said are never the engine's.
//
// A block counts against the pull request (lander_standing.rounds), once per
// change, so asking again cannot start the count over.
func saveChange(ctx context.Context, tx pgx.Tx, from ChangeState, batch int64, c Change) (bool, error) {
	if c.Blocked {
		if _, err := tx.Exec(ctx, `UPDATE lander_standing s SET rounds = rounds + 1 FROM lander_changes c
			WHERE c.id = $1 AND c.state = $2 AND NOT c.blocked AND s.pr = c.pr AND s.owner_id = c.owner_id`, c.ID, from); err != nil {
			return false, err
		}
	}
	if c.State == Landed { // both reviewers approved it: the count is over
		if _, err := tx.Exec(ctx, `UPDATE lander_standing SET rounds = 0 WHERE pr = $1`, c.PR); err != nil {
			return false, err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE lander_changes SET state = $3, kind = $4, reason = $5, check_name = $6, check_url = $7, waiting_on = $8,
			blocked = $9, unclear = $10, half_of = $11, merge_sha = $12, ended_at = $13,
			told = CASE WHEN state = $3 THEN told ELSE '' END
		WHERE id = $1 AND state = $2 AND ($14::bigint = 0 OR batch_id = $14)`,
		c.ID, from, c.State, c.Kind, c.Reason, c.CheckName, c.CheckURL, c.WaitingOn, c.Blocked, c.Unclear, c.Group, c.MergeSHA, orNull(c.EndedAt), batch)
	return err == nil && tag.RowsAffected() == 1, err
}

// SaveChange implements Store.
func (s *PG) SaveChange(ctx context.Context, l Lead, from ChangeState, c Change) (ok bool, err error) {
	err = s.led(ctx, l, func(tx pgx.Tx) error {
		ok, err = saveChange(ctx, tx, from, 0, c)
		return err
	})
	return ok, err
}

// SetTold implements Store.
func (s *PG) SetTold(ctx context.Context, l Lead, id int64, outcome string) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE lander_changes SET told = $2 WHERE id = $1`, id, outcome)
		return err
	})
}

const batchCols = `id, state, mode, base_sha, head_sha, size, half_of, run_id, run_url, rerun_at, rerun_asked, suspects, flaky, detail, cleaned, created_at, testing_at, move_sent_at, ended_at`

func scanBatch(row pgx.CollectableRow) (Batch, error) {
	var b Batch
	var rerun, testing, sent, ended *time.Time
	err := row.Scan(&b.ID, &b.State, &b.Mode, &b.BaseSHA, &b.HeadSHA, &b.Size, &b.Group, &b.RunID, &b.RunURL, &rerun, &b.RerunAsked, &b.Suspects, &b.Flaky, &b.Detail,
		&b.Cleaned, &b.CreatedAt, &testing, &sent, &ended)
	b.RerunAt, b.TestingAt, b.MoveSentAt, b.EndedAt = at(rerun), at(testing), at(sent), at(ended)
	return b, err
}

func (s *PG) batches(ctx context.Context, where string, args ...any) ([]Batch, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+batchCols+` FROM lander_batches WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanBatch)
}

func first(bs []Batch, err error) (*Batch, error) {
	if err != nil || len(bs) == 0 {
		return nil, err
	}
	return &bs[0], nil
}

// ActiveBatch implements Store.
func (s *PG) ActiveBatch(ctx context.Context) (*Batch, error) {
	return first(s.batches(ctx, `state IN ('building', 'testing', 'landing')`))
}

// BatchByHead implements Store.
func (s *PG) BatchByHead(ctx context.Context, sha string) (*Batch, error) {
	return first(s.batches(ctx, `head_sha = $1 AND move_sent_at IS NOT NULL ORDER BY id DESC LIMIT 1`, sha))
}

// Uncleaned implements Store.
func (s *PG) Uncleaned(ctx context.Context) ([]Batch, error) {
	return s.batches(ctx, `NOT cleaned AND ended_at IS NOT NULL ORDER BY id LIMIT 20`)
}

// NewBatch implements Store.
func (s *PG) NewBatch(ctx context.Context, l Lead, b Batch) (Batch, error) {
	err := s.led(ctx, l, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO lander_batches (state, mode, base_sha, half_of, created_at) VALUES ('building', $1, $2, $3, $4) RETURNING id`,
			b.Mode, b.BaseSHA, b.Group, b.CreatedAt).Scan(&b.ID)
	})
	b.State = BatchBuilding
	return b, err
}

func saveBatch(ctx context.Context, tx pgx.Tx, b Batch) error {
	if b.Suspects == nil {
		b.Suspects = []string{}
	}
	if b.Flaky == nil {
		b.Flaky = []string{}
	}
	tag, err := tx.Exec(ctx, `UPDATE lander_batches SET state = $2, head_sha = $3, size = $4, run_id = $5, run_url = $6, rerun_at = $7, suspects = $8,
			flaky = $9, detail = left($10, 2000), cleaned = $11, testing_at = $12, ended_at = $13, rerun_asked = $14
		WHERE id = $1`, b.ID, b.State, b.HeadSHA, b.Size, b.RunID, b.RunURL, orNull(b.RerunAt), b.Suspects, b.Flaky, b.Detail, b.Cleaned,
		orNull(b.TestingAt), orNull(b.EndedAt), b.RerunAsked)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return err
}

// SaveBatch implements Store.
func (s *PG) SaveBatch(ctx context.Context, l Lead, b Batch) error {
	return s.led(ctx, l, func(tx pgx.Tx) error { return saveBatch(ctx, tx, b) })
}

// errNo rolls a transaction back for a condition that did not hold.
var errNo = errors.New("no")

// BeginTesting implements Store.
func (s *PG) BeginTesting(ctx context.Context, l Lead, b Batch, members []Change) (bool, error) {
	err := s.led(ctx, l, func(tx pgx.Tx) error {
		if err := saveBatch(ctx, tx, b); err != nil {
			return err
		}
		for i, c := range members {
			tag, err := tx.Exec(ctx, `UPDATE lander_changes SET state = 'in_batch', batch_id = $2, pos = $3, merge_sha = $4, waiting_on = ''
				WHERE id = $1 AND state = 'waiting' AND NOT held`, c.ID, b.ID, i+1, c.MergeSHA)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return errNo
			}
		}
		return nil
	})
	if errors.Is(err, errNo) {
		return false, nil
	}
	return err == nil, err
}

// Members implements Store.
func (s *PG) Members(ctx context.Context, b Batch) ([]Change, error) {
	return changes(ctx, s.pool, `batch_id = $1 AND state = 'in_batch' ORDER BY pos`, b.ID)
}

// BeginLanding implements Store. 🔴 A HOLD OR A STOP WINS OR IS TOO LATE: both
// take the same row's lock.
func (s *PG) BeginLanding(ctx context.Context, l Lead, b Batch, configured Mode) (bool, error) {
	err := s.led(ctx, l, func(tx pgx.Tx) error {
		var mode Mode
		if err := tx.QueryRow(ctx, `SELECT mode FROM lander_state`).Scan(&mode); err != nil {
			return err
		}
		if (State{OwnerMode: mode}).Mode(configured) != ModeOn {
			return errNo
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM lander_changes WHERE batch_id = $1 AND state = 'in_batch' AND NOT held`, b.ID).Scan(&n); err != nil {
			return err
		}
		if n == 0 || n != b.Size {
			return errNo
		}
		tag, err := tx.Exec(ctx, `UPDATE lander_batches SET state = 'landing', move_sent_at = coalesce(move_sent_at, clock_timestamp())
			WHERE id = $1 AND state = 'testing' AND mode = 'on'`, b.ID)
		if err == nil && tag.RowsAffected() != 1 {
			return errNo
		}
		return err
	})
	if errors.Is(err, errNo) {
		return false, nil
	}
	return err == nil, err
}

// EndBatch implements Store.
func (s *PG) EndBatch(ctx context.Context, l Lead, b Batch, members []Change, main string) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		if err := saveBatch(ctx, tx, b); err != nil {
			return err
		}
		for _, c := range members {
			// One its asker or owner ended meanwhile stays as they left it.
			if _, err := saveChange(ctx, tx, InBatch, b.ID, c); err != nil {
				return err
			}
		}
		if main == "" {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE lander_state SET main_sha = $1`, main)
		return err
	})
}

const reviewCols = `id, change_id, vendor, head_sha, state, attempts, retry_at, lease_until, summary, findings, error, queued_at, done_at`

func scanReview(row pgx.CollectableRow) (Review, error) {
	var r Review
	var retry, lease, done *time.Time
	var findings []byte
	err := row.Scan(&r.ID, &r.ChangeID, &r.Vendor, &r.HeadSHA, &r.State, &r.Attempts, &retry, &lease, &r.Verdict.Summary, &findings, &r.Error, &r.QueuedAt, &done)
	if err != nil {
		return r, err
	}
	r.RetryAt, r.LeaseUntil, r.DoneAt = at(retry), at(lease), at(done)
	if r.Decided() {
		r.Verdict.Verdict = string(r.State)
	}
	return r, json.Unmarshal(findings, &r.Verdict.Findings)
}

// Reviews implements Store.
func (s *PG) Reviews(ctx context.Context, ids []int64) ([]Review, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+reviewCols+` FROM lander_reviews WHERE change_id = ANY($1) ORDER BY change_id, vendor`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanReview)
}

// EnsureReviews implements Store.
func (s *PG) EnsureReviews(ctx context.Context, l Lead, c Change, now time.Time) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO lander_reviews (change_id, vendor, head_sha, queued_at)
			SELECT $1, v, $2, $4 FROM unnest($3::text[]) v ON CONFLICT (owner_id, change_id, vendor) DO NOTHING`, c.ID, c.HeadSHA, Vendors, now)
		return err
	})
}

// SetMain implements Store.
func (s *PG) SetMain(ctx context.Context, l Lead, sha string, now time.Time) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE lander_state SET main_sha = $1, watched_at = coalesce(watched_at, $2)`, sha, now)
		return err
	})
}

// SetRule implements Store.
func (s *PG) SetRule(ctx context.Context, l Lead, r RuleSeen) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE lander_state SET rule_now = $1, rule_why = $2, rule_since = $3, rule_read_at = coalesce($4, rule_read_at),
			rule_hidden = $5`, r.Fingerprint, r.Why, orNull(r.Since), orNull(r.ReadAt), r.Hidden)
		return err
	})
}

func addEvent(ctx context.Context, tx pgx.Tx, e Event) error {
	if e.Reverts == nil {
		e.Reverts = []string{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO lander_events (kind, key, text, count, reverts, detail, tell, at)
		VALUES ($1, $2, left($3, 2000), $4, $5, left($6, 2000), $7, $8) ON CONFLICT (owner_id, key) DO NOTHING`,
		e.Kind, e.Key, e.Text, e.Count, e.Reverts, e.Detail, e.Tell, e.At)
	return err
}

// AddEvent implements Store.
func (s *PG) AddEvent(ctx context.Context, l Lead, e Event) error {
	return s.led(ctx, l, func(tx pgx.Tx) error { return addEvent(ctx, tx, e) })
}

func (s *PG) events(ctx context.Context, where string, args ...any) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, kind, key, text, count, reverts, detail, tell, at FROM lander_events WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Event, error) {
		var e Event
		return e, row.Scan(&e.ID, &e.Kind, &e.Key, &e.Text, &e.Count, &e.Reverts, &e.Detail, &e.Tell, &e.At)
	})
}

// UntoldEvents implements Store.
func (s *PG) UntoldEvents(ctx context.Context) ([]Event, error) {
	return s.events(ctx, `tell AND told_at IS NULL ORDER BY id LIMIT 50`)
}

// SetEventTold implements Store.
func (s *PG) SetEventTold(ctx context.Context, l Lead, id int64, now time.Time) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE lander_events SET told_at = $2 WHERE id = $1`, id, now)
		return err
	})
}

// SetPublished implements Store.
func (s *PG) SetPublished(ctx context.Context, l Lead, page int64, week time.Time) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE lander_state SET page_id = nullif($1::bigint, 0), week_done = $2, publish_now = false`, page, orNull(week))
		return err
	})
}

// --- the askers ---------------------------------------------------------------

// Ask queues change c (Prepare made it). A request already there for the same
// commit is answered as it is, created false; one for an earlier commit of the
// same pull request ends as moved. ErrTooLate while that one is being landed.
//
// 🔴 WHAT THE OWNER SAID HOLDS FOR THE WORK, NOT FOR ONE REQUEST: a hold, a
// refusal and the count of blocked reviews are carried in from this pull
// request's standing and from every other one that is the same work (linked).
// Only the owner's page clears them, so pushing, asking again and opening the
// same commits under another number change nothing.
func (s *PG) Ask(ctx context.Context, c Change) (out Change, created bool, err error) {
	err = s.locked(ctx, func(tx pgx.Tx) error {
		cur, err := changes(ctx, tx, `pr = $1 AND `+liveStates, c.PR)
		if err != nil {
			return err
		}
		if len(cur) > 0 {
			if cur[0].HeadSHA == c.HeadSHA {
				out = cur[0]
				return nil
			}
			if err := notLanding(ctx, tx, cur[0]); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE lander_changes SET state = 'moved', ended_at = $2, waiting_on = '', told = 'moved' WHERE id = $1`, cur[0].ID, c.AskedAt); err != nil {
				return err
			}
		}
		if len(c.Commits) == 0 {
			c.Commits = []string{c.HeadSHA}
		}
		var refused bool
		var rounds int
		if err := tx.QueryRow(ctx, `WITH mine AS (
				SELECT coalesce(bool_or(held), false) AS held, coalesce(bool_or(refused), false) AS refused, coalesce(max(rounds), 0) AS rounds
				FROM lander_standing WHERE pr = $1 OR commits && $2::text[] OR ($3::text <> '' AND $3 = ANY(diffs)) OR ($4::text <> '' AND branch = $4))
			INSERT INTO lander_standing AS s (pr, commits, diffs, branch, held, refused, rounds)
			SELECT $1, $2::text[], CASE WHEN $3 = '' THEN '{}'::text[] ELSE ARRAY[$3] END, $4, held, refused, rounds FROM mine
			ON CONFLICT (owner_id, pr) DO UPDATE SET held = EXCLUDED.held, refused = EXCLUDED.refused, rounds = EXCLUDED.rounds, branch = EXCLUDED.branch,
				commits = ARRAY(SELECT DISTINCT unnest(s.commits || EXCLUDED.commits)), diffs = ARRAY(SELECT DISTINCT unnest(s.diffs || EXCLUDED.diffs))
			RETURNING s.held, s.refused, s.rounds`, c.PR, c.Commits, c.Diff, c.Branch).Scan(&c.Held, &refused, &rounds); err != nil {
			return err
		}
		c.Round, c.State = rounds+1, Waiting
		switch {
		case refused:
			c.State, c.Kind, c.WaitingOn = NeedsOwner, KindOwner, ""
			c.Reason = "You turned this down before, and it was asked for again."
		case rounds >= MaxRounds:
			c.State, c.Kind, c.WaitingOn = NeedsOwner, KindReview, ""
			c.Reason = "Reviewers found problems in it twice already, so it is not reviewed again on its own."
		case c.Held:
			c.WaitingOn = heldWords
		}
		if c.GateFiles == nil {
			c.GateFiles = []string{}
		}
		if c.RevertsPRs == nil {
			c.RevertsPRs = []int{}
		}
		if c.RevertsSHAs == nil {
			c.RevertsSHAs = []string{}
		}
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO lander_changes (pr, head_sha, title, asked_by, ask_host, ask_session, state, kind, reason, waiting_on, core,
				has_tests, files, round, reverts_prs, reverts_shas, asked_at, held, gate_files)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19) RETURNING id`,
			c.PR, c.HeadSHA, c.Title, c.AskedBy, c.AskHost, c.AskSession, c.State, c.Kind, c.Reason, c.WaitingOn, c.Core, c.HasTests, c.Files, c.Round,
			c.RevertsPRs, c.RevertsSHAs, c.AskedAt, c.Held, c.GateFiles).Scan(&id); err != nil {
			return err
		}
		c.ID, out, created = id, c, true
		return nil
	})
	return out, created, err
}

// heldWords is what a held change waits for.
const heldWords = "It is on hold until you let it go."

// linked is every pull request that is the same work as pr: it shares a
// commit, a whole diff or a branch name with it. pr itself is one.
func linked(ctx context.Context, tx pgx.Tx, pr int) ([]int, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT o.pr FROM lander_standing o, lander_standing m
		WHERE m.pr = $1 AND (o.pr = m.pr OR o.commits && m.commits OR o.diffs && m.diffs OR (m.branch <> '' AND o.branch = m.branch))`, pr)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int])
}

// hold holds pull request pr and the same work under other numbers. One of
// those that is being landed at this moment is marked too: it lands, or, when
// GitHub refuses the move, is held.
func hold(ctx context.Context, tx pgx.Tx, pr int) error {
	if _, err := tx.Exec(ctx, `UPDATE lander_standing SET held = true WHERE pr = $1`, pr); err != nil {
		return err
	}
	prs, err := linked(ctx, tx, pr)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE lander_changes SET held = true, waiting_on = CASE WHEN state = 'waiting' THEN $2 ELSE waiting_on END
		WHERE pr = ANY($1) AND `+liveStates, prs, heldWords)
	return err
}

// HoldComments implements Store.
func (s *PG) HoldComments(ctx context.Context, l Lead, pr int, seen []string, fresh bool) error {
	if seen == nil {
		seen = []string{}
	}
	return s.led(ctx, l, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE lander_standing SET hold_seen = $2 WHERE pr = $1`, pr, seen); err != nil || !fresh {
			return err
		}
		return hold(ctx, tx, pr)
	})
}

// notLanding refuses an action on a change whose batch is being landed. The
// state row's lock is held, so it cannot begin meanwhile.
func notLanding(ctx context.Context, tx pgx.Tx, c Change) error {
	if c.State != InBatch {
		return nil
	}
	var landing bool
	if err := tx.QueryRow(ctx, `SELECT state = 'landing' FROM lander_batches WHERE id = $1`, c.BatchID).Scan(&landing); err != nil {
		return err
	}
	if landing {
		return ErrTooLate
	}
	return nil
}

// Latest is the newest request for pull request pr.
func (s *PG) Latest(ctx context.Context, pr int) (Change, error) {
	cs, err := changes(ctx, s.pool, `pr = $1 ORDER BY id DESC LIMIT 1`, pr)
	if err != nil {
		return Change{}, err
	}
	if len(cs) == 0 {
		return Change{}, ErrNotFound
	}
	return cs[0], nil
}

// Ended is the changes that ended last, newest first.
func (s *PG) Ended(ctx context.Context, limit int) ([]Change, error) {
	return changes(ctx, s.pool, `ended_at IS NOT NULL AND state <> 'moved' ORDER BY ended_at DESC, id DESC LIMIT $1`, limit)
}

// --- the owner ----------------------------------------------------------------

// one is live change id, locked.
func one(ctx context.Context, tx pgx.Tx, id int64) (Change, error) {
	cs, err := changes(ctx, tx, `id = $1 AND `+liveStates+` FOR UPDATE`, id)
	if err != nil {
		return Change{}, err
	}
	if len(cs) == 0 {
		return Change{}, ErrNotFound
	}
	return cs[0], nil
}

// Hold puts change id on hold, or lifts it, for the pull request and the same
// work under other numbers. ErrTooLate while it is being landed. A lift also
// answers the /hold comments seen so far: they do not hold it again.
func (s *PG) Hold(ctx context.Context, id int64, held bool) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		c, err := one(ctx, tx, id)
		if err != nil {
			return err
		}
		if held {
			if err := notLanding(ctx, tx, c); err != nil {
				return err
			}
			return hold(ctx, tx, c.PR)
		}
		prs, err := linked(ctx, tx, c.PR)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE lander_standing SET held = false, hold_seen = '{}',
			hold_lifted = ARRAY(SELECT DISTINCT unnest(hold_lifted || hold_seen)) WHERE pr = ANY($1)`, prs); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE lander_changes SET held = false,
			waiting_on = CASE WHEN state = 'waiting' THEN 'The Lander has not looked at it since you let it go.' ELSE waiting_on END
			WHERE pr = ANY($1) AND `+liveStates, prs)
		return err
	})
}

// Withdraw ends change id without landing it: its owner or asker took it back.
func (s *PG) Withdraw(ctx context.Context, id int64, now time.Time) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		c, err := one(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := notLanding(ctx, tx, c); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE lander_changes SET state = 'gone', ended_at = $2, waiting_on = '' WHERE id = $1`, id, now)
		return err
	})
}

// Decide is the owner's answer about a change that needs them.
func (s *PG) Decide(ctx context.Context, id int64, decision string, now time.Time) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		c, err := one(ctx, tx, id)
		if err != nil {
			return err
		}
		if c.State != NeedsOwner || !slices.Contains(Decisions(c.Kind), decision) {
			return ErrDecision
		}
		prs, err := linked(ctx, tx, c.PR)
		if err != nil {
			return err
		}
		if decision == DecisionTurnDown {
			if _, err = tx.Exec(ctx, `UPDATE lander_changes SET state = 'rejected', kind = 'owner', reason = 'Its owner turned it down.', ended_at = $2,
				owner_decision = $3, told = '' WHERE id = $1`, id, now, decision); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE lander_standing SET refused = true WHERE pr = $1`, c.PR); err != nil {
				return err
			}
			// The same work, asked for under another number, is refused too; one
			// being landed at this moment is held, should the move be refused.
			if _, err = tx.Exec(ctx, `UPDATE lander_changes c SET held = true WHERE pr = ANY($1) AND c.state = 'in_batch'
				AND EXISTS (SELECT 1 FROM lander_batches b WHERE b.id = c.batch_id AND b.state = 'landing')`, prs); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE lander_changes c SET state = 'needs_owner', kind = 'owner', waiting_on = '', told = '',
					reason = 'You turned the same work down under another number.'
				WHERE pr = ANY($1) AND `+liveStates+` AND NOT EXISTS (SELECT 1 FROM lander_batches b WHERE b.id = c.batch_id AND c.state = 'in_batch' AND b.state = 'landing')`, prs)
			return err
		}
		// Its owner looked at it: the count of blocked reviews starts over, and
		// only "check it again" takes back a refusal.
		if _, err := tx.Exec(ctx, `UPDATE lander_standing SET rounds = CASE WHEN $2 = 'allow_gate' THEN rounds ELSE 0 END,
			refused = refused AND $2 <> 'again' WHERE pr = ANY($1)`, prs, decision); err != nil {
			return err
		}
		if decision == DecisionAgain && c.Kind != KindUnclear {
			// A new review from the start: the old verdicts are gone, and so is
			// any run still going (its lease no longer matches).
			if _, err := tx.Exec(ctx, `UPDATE lander_reviews SET state = 'queued', attempts = 0, retry_at = NULL, lease_sha256 = '', lease_until = NULL,
				summary = '', findings = '[]', error = '', queued_at = $2, done_at = NULL WHERE change_id = $1`, id, now); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE lander_changes SET state = 'waiting', kind = '', reason = '', blocked = false, unclear = 0, told = '',
			owner_allowed = owner_allowed OR $2 = 'allow', gate_allowed = gate_allowed OR $2 = 'allow_gate', owner_decision = $2, waiting_on = 'You decided. The Lander has not looked at it yet.' WHERE id = $1`, id, decision)
		return err
	})
}

// Decisions is what the owner may answer about a change that needs them for
// kind. 🔴 allow is only ever about the reviewers: no answer lands a change
// whose tests did not pass.
func Decisions(kind string) []string {
	switch kind {
	case KindReview, KindUnseen:
		return []string{DecisionAllow, DecisionAgain, DecisionTurnDown}
	case KindGate:
		return []string{DecisionAllowGate, DecisionTurnDown}
	}
	return []string{DecisionAgain, DecisionTurnDown}
}

// SetMode moves the switch. by is who did when it was not the owner on their
// page, "" for them: the owner is told of the rest. configured is the mode
// without a choice of theirs; moving the switch to where it is changes
// nothing.
func (s *PG) SetMode(ctx context.Context, m, configured Mode, by string, now time.Time) error {
	if !m.Valid() {
		return fmt.Errorf("lander: mode %q", m)
	}
	return s.locked(ctx, func(tx pgx.Tx) error {
		var was Mode
		if err := tx.QueryRow(ctx, `SELECT mode FROM lander_state`).Scan(&was); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE lander_state SET mode = $1, first_on_at = CASE WHEN $1 = 'on' THEN coalesce(first_on_at, $2) ELSE first_on_at END`, m, now); err != nil {
			return err
		}
		if (State{OwnerMode: was}).Mode(configured) == m {
			return nil
		}
		return addEvent(ctx, tx, modeEvent(m, by, now))
	})
}

// modeEvent is a move of the switch: told, unless its owner made it on their
// page (by is "").
func modeEvent(m Mode, by string, now time.Time) Event {
	did := map[Mode]string{ModeOff: "was stopped: nothing is tested and nothing lands", ModeShadow: "was set to practise only: nothing lands",
		ModeOn: "was started: changes that pass now land"}[m]
	return Event{Kind: EventMode, Key: fmt.Sprintf("%s:%s:%d", EventMode, m, now.UnixNano()), Detail: string(m), Count: 1, At: now, Tell: by != "",
		Text: "The Lander " + did + ". That was done " + by + ", not on your page. If it was not you, look at who can do that."}
}

// NoteMode records the mode the server runs in when it is not what the last
// mode event says: the first start, or a changed configuration. The scoreboard
// reads which part of a week was measured from these.
func (s *PG) NoteMode(ctx context.Context, l Lead, m Mode, now time.Time) error {
	return s.led(ctx, l, func(tx pgx.Tx) error {
		if m == ModeOn {
			if _, err := tx.Exec(ctx, `UPDATE lander_state SET first_on_at = coalesce(first_on_at, $1)`, now); err != nil {
				return err
			}
		}
		var last string
		err := tx.QueryRow(ctx, `SELECT detail FROM lander_events WHERE kind = 'mode' ORDER BY at DESC, id DESC LIMIT 1`).Scan(&last)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if last == string(m) {
			return nil
		}
		by := "in the server's configuration"
		if last == "" {
			by = "" // the first start
		}
		return addEvent(ctx, tx, modeEvent(m, by, now))
	})
}

// ConfirmRule makes the rule as it was last read the confirmed one, if it is
// still the one the owner was shown.
func (s *PG) ConfirmRule(ctx context.Context, shown string) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE lander_state SET rule_pin = rule_now, rule_why = '', rule_since = NULL WHERE rule_now = $1 AND rule_why = ANY($2)`, shown, []string{RuleEdited, RuleUnconfirmed})
		if err == nil && tag.RowsAffected() != 1 {
			return ErrDecision
		}
		return err
	})
}

// PublishNow asks for the scoreboard of the week so far.
func (s *PG) PublishNow(ctx context.Context) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE lander_state SET publish_now = true`)
		return err
	})
}

// Report is everything the scoreboard counts: the changes asked for or ended
// before to, and the events, oldest first.
func (s *PG) Report(ctx context.Context, to time.Time) ([]Change, []Event, []Batch, error) {
	cs, err := changes(ctx, s.pool, `asked_at < $1 ORDER BY id`, to)
	if err != nil {
		return nil, nil, nil, err
	}
	es, err := s.events(ctx, `at < $1 AND kind IN ('direct', 'mode') ORDER BY at, id`, to)
	if err != nil {
		return nil, nil, nil, err
	}
	bs, err := s.batches(ctx, `ended_at < $1 ORDER BY id`, to)
	return cs, es, bs, err
}

// --- the reviewers ------------------------------------------------------------

func hashLease(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// ClaimReview hands out the oldest review due for vendor; ok is false for
// none. A run that vanished is claimed again once its lease ended, and counts
// as a run that gave no verdict.
func (s *PG) ClaimReview(ctx context.Context, vendor string, now time.Time) (c Claim, ok bool, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Claim{}, false, err
	}
	c = Claim{Lease: hex.EncodeToString(raw), Vendor: vendor}
	err = s.locked(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE lander_reviews r SET state = 'running', lease_sha256 = $2, lease_until = $3,
				attempts = attempts + CASE WHEN r.state = 'running' THEN 1 ELSE 0 END,
				error = CASE WHEN r.state = 'running' THEN 'its last run never answered' ELSE r.error END
			WHERE r.id = (SELECT v.id FROM lander_reviews v JOIN lander_changes c ON c.id = v.change_id AND c.owner_id = v.owner_id
				WHERE v.vendor = $1 AND c.state = 'waiting' AND c.head_sha = v.head_sha AND NOT c.owner_allowed AND NOT c.held
				AND ((v.state = 'queued' AND (v.retry_at IS NULL OR v.retry_at <= $4)) OR (v.state = 'running' AND v.lease_until <= $4))
				ORDER BY v.queued_at, v.id LIMIT 1)
			RETURNING r.id, r.head_sha`, vendor, hashLease(c.Lease), now.Add(ReviewLease), now).Scan(&c.ID, &c.HeadSHA)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		ok = err == nil
		return err
	})
	return c, ok && err == nil, err
}

// FinishReview records what the run holding lease says: a verdict; that nobody
// can review the change (Cannot), which ends its wait at once; or that it gave
// none and why. 🔴 NO VERDICT IS NEVER A PASS: the review is
// queued again for later. ErrStale when the lease is not the review's any more,
// or the change stopped waiting.
func (s *PG) FinishReview(ctx context.Context, id int64, lease string, a Answer, now time.Time) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		v := a.Verdict
		var attempts int
		var change int64
		err := tx.QueryRow(ctx, `SELECT v.attempts, v.change_id FROM lander_reviews v JOIN lander_changes c ON c.id = v.change_id AND c.owner_id = v.owner_id
			WHERE v.id = $1 AND v.state = 'running' AND v.lease_sha256 = $2 AND c.state = 'waiting'`, id, hashLease(lease)).Scan(&attempts, &change)
		if errors.Is(err, pgx.ErrNoRows) {
			if a.Cannot != nil { // the other reviewer's run said so first
				var kind string
				if tx.QueryRow(ctx, `SELECT c.kind FROM lander_reviews v JOIN lander_changes c ON c.id = v.change_id AND c.owner_id = v.owner_id
					WHERE v.id = $1`, id).Scan(&kind) == nil && kind == a.Cannot.Kind {
					return nil
				}
			}
			return ErrStale
		}
		if err != nil {
			return err
		}
		if v == nil && a.Cannot != nil && a.Cannot.Valid() {
			if _, err := tx.Exec(ctx, `UPDATE lander_reviews SET state = 'queued', lease_sha256 = '', lease_until = NULL, error = left($2, 1000) WHERE change_id = $1`,
				change, clean(a.Cannot.Error(), 900)); err != nil {
				return err
			}
			if a.Cannot.Kind == landverdict.TooLarge {
				_, err := tx.Exec(ctx, `UPDATE lander_changes SET state = 'rejected', kind = 'size', waiting_on = '', told = '', ended_at = $2,
					reason = 'It is too large to be reviewed. Split it into smaller changes.' WHERE id = $1`, change, now)
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE lander_changes SET state = 'needs_owner', kind = 'unseen', waiting_on = '', told = '',
				reason = left('The reviewers cannot be shown all of it: ' || $2, 900) WHERE id = $1`, change, clean(strings.Join(a.Cannot.Files, "; "), 800))
			return err
		}
		if v == nil {
			_, err = tx.Exec(ctx, `UPDATE lander_reviews SET state = 'queued', attempts = $2, retry_at = $3, lease_sha256 = '', lease_until = NULL, error = left($4, 1000)
				WHERE id = $1`, id, attempts+1, now.Add(retryAfter(attempts+1)), clean(a.Why, 900))
			return err
		}
		findings := v.Findings
		if findings == nil {
			findings = []Finding{}
		}
		b, err := json.Marshal(findings)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE lander_reviews SET state = $2, summary = $3, findings = $4, error = '', lease_sha256 = '', lease_until = NULL, done_at = $5
			WHERE id = $1`, id, v.Verdict, v.Summary, b, now)
		return err
	})
}
