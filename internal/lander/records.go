package lander

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// WHAT THE OWNER SAID, AND WHAT IT REACHES. The whole rule is in this file.
//
//  1. A hold or a refusal is a RECORD of its own (lander_records), made about
//     one pull request, its origin. It stays open until the owner clears it.
//     A review that blocked a change is a record too, only counted.
//  2. A record reaches its origin, and every pull request with the same work:
//     one of its requests shares a commit, the whole diff or the branch name
//     with a request of a pull request the record already reaches so. And, as
//     something for the owner to look at, one that changes mostly the same
//     files ("files"): that one is reached, and carries the record no further.
//  3. 🔴 REACHED IS REMEMBERED (lander_matches), per record and pull request.
//     No push, no new request and no closing takes it back.
//  4. 🔴 A PULL REQUEST IS BLOCKED WHILE ANY OPEN HOLD OR REFUSAL REACHES IT.
//     Nothing stores "held" anywhere else: blockedSQL is asked each time.
//  5. 🔴 NOTHING IS CLEARED BY INFERENCE. The owner releases one record for one
//     pull request. For the origin that clears the record, and the owner must
//     have been shown every other pull request that goes free with it. For any
//     other it frees that one alone, and the record stays.
//  6. Freed is freed for the work the owner saw. A later push that brings in
//     more of the record's work is reached again.
//
// It can hold too much (work built on held work, a branch name used again, an
// unrelated change to the same few files), which costs the owner a tap. What it
// cannot see is held work rewritten in other files.

// Record kinds, and who made one.
const (
	RecordHold    = "hold"
	RecordRefusal = "refusal"
	RecordReview  = "review"

	ByOwner     = "owner"
	ByToken     = "token"
	ByComment   = "comment"
	ByDeleted   = "deleted"
	ByReviewers = "reviewers"
)

// How a record reaches a pull request.
const (
	HowOrigin = "origin"
	HowFiles  = "files"
)

// Record is an open hold or refusal and what it reaches.
type Record struct {
	ID          int64
	Kind        string
	PR          int // its origin
	Title       string
	By          string
	CommentGone bool
	At          time.Time
	Reaches     []Reach
}

// Reach is one pull request a record reaches.
type Reach struct {
	PR    int
	Title string
	How   string
	Only  bool // no other open record reaches it
	Live  bool // it waits, or is being tested
}

// Reach is how r reaches pull request pr.
func (r Record) Reach(pr int) (Reach, bool) {
	for _, x := range r.Reaches {
		if x.PR == pr {
			return x, true
		}
	}
	return Reach{}, false
}

// Frees is what goes free besides its origin when r is cleared.
func (r Record) Frees() []Reach {
	var out []Reach
	for _, x := range r.Reaches {
		if x.PR != r.PR && x.Only {
			out = append(out, x)
		}
	}
	return out
}

// FreesPRs is Frees by number, as Release wants it said back.
func (r Record) FreesPRs() []int {
	out := []int{}
	for _, x := range r.Frees() {
		out = append(out, x.PR)
	}
	return out
}

// Why says in plain words why pull request pr is blocked by r.
func (r Record) Why(pr int) string {
	t := "“" + clean(r.Title, 120) + "”"
	what := map[string]string{
		ByOwner:   "You held " + t + ".",
		ByToken:   "Someone with an access key held " + t + ".",
		ByComment: "A comment on GitHub held " + t + ".",
		ByDeleted: "A comment on " + t + " was deleted on GitHub before the Lander could read it. It may have been a hold.",
	}[r.By]
	if r.Kind == RecordRefusal {
		what = "You turned " + t + " down."
	}
	if r.CommentGone && r.By == ByComment {
		what += " That comment is gone now; the hold is not."
	}
	x, ok := r.Reach(pr)
	switch {
	case !ok || x.How == HowOrigin:
	case x.How == HowFiles:
		what += " This one changes mostly the same files: look whether it is the same work."
	default:
		what += " This one has the same work in it."
	}
	return what
}

// Mark is a comment on GitHub that holds a pull request, or the deletion of one
// nobody read.
type Mark struct {
	Key string
	By  string // ByComment or ByDeleted
}

// Comments is what GitHub shows of a pull request's comments.
type Comments struct {
	Marks []Mark
	Keys  []string // every comment there is, holding or not
}

// blockedSQL is rule 4 about the lander_changes row called t. 🔴 THE ONE PLACE
// that says whether a change may go on.
func blockedSQL(t string) string {
	return `EXISTS (SELECT 1 FROM lander_matches hm JOIN lander_records hr ON hr.owner_id = hm.owner_id AND hr.id = hm.record_id
		WHERE hm.owner_id = ` + t + `.owner_id AND hm.pr = ` + t + `.pr AND hm.freed_at IS NULL AND hr.cleared_at IS NULL AND hr.kind IN ('hold', 'refusal'))`
}

// carrying is the requests whose work a record is recognised by: those of its
// origin and of every pull request it reaches for the same work (rule 2).
const carrying = `carrying AS (
	SELECT m.record_id, r.kind, w.pr, w.tokens, w.paths
	FROM lander_records r JOIN lander_matches m ON m.owner_id = r.owner_id AND m.record_id = r.id
		JOIN lander_changes w ON w.owner_id = m.owner_id AND w.pr = m.pr
	WHERE r.cleared_at IS NULL AND m.freed_at IS NULL AND m.how <> 'files')`

// mostly is "changes mostly the same files": more than half of either's.
const mostly = `2 * (SELECT count(*) FROM unnest(c.paths) p WHERE p = ANY(k.paths)) > least(cardinality(c.paths), cardinality(k.paths))`

// reach writes down everything rule 2 reaches now, until nothing is added, and
// tells the owner of each live change reached that is not the one they named.
// asked is a request just made, 0 for none: rule 6 is about it.
func reach(ctx context.Context, tx pgx.Tx, asked int64, now time.Time) error {
	for {
		tag, err := tx.Exec(ctx, `WITH `+carrying+`
			INSERT INTO lander_matches AS x (record_id, pr, how, at)
			SELECT DISTINCT ON (k.record_id, c.pr) k.record_id, c.pr, CASE left(t, 1) WHEN 'c' THEN 'commit' WHEN 'd' THEN 'diff' ELSE 'branch' END, $1
			FROM carrying k JOIN lander_changes c ON c.tokens && k.tokens CROSS JOIN LATERAL unnest(c.tokens) t
			WHERE t = ANY(k.tokens) AND NOT EXISTS (SELECT 1 FROM lander_changes l WHERE l.owner_id = c.owner_id AND l.pr = c.pr AND l.state = 'landed')
			ORDER BY k.record_id, c.pr, position(left(t, 1) IN 'cdb')
			ON CONFLICT (owner_id, record_id, pr) DO UPDATE SET how = EXCLUDED.how WHERE x.how = 'files' AND x.freed_at IS NULL`, now)
		if err != nil {
			return err
		}
		n := tag.RowsAffected()
		if asked != 0 {
			tag, err = tx.Exec(ctx, `WITH `+carrying+`
				UPDATE lander_matches x SET freed_at = NULL, how = 'commit', at = $2
				FROM lander_changes c
				WHERE c.id = $1 AND x.pr = c.pr AND x.freed_at IS NOT NULL AND EXISTS (SELECT 1 FROM carrying k, unnest(c.tokens) t
					WHERE k.record_id = x.record_id AND k.kind <> 'review' AND t = ANY(k.tokens) AND NOT EXISTS (
						SELECT 1 FROM lander_changes o WHERE o.pr = c.pr AND o.id <= x.freed_upto AND t = ANY(o.tokens)))`, asked, now)
			if err != nil {
				return err
			}
			n += tag.RowsAffected()
		}
		if n == 0 {
			break
		}
	}
	if _, err := tx.Exec(ctx, `WITH `+carrying+`
		INSERT INTO lander_matches (record_id, pr, how, at)
		SELECT DISTINCT k.record_id, c.pr, 'files', $1::timestamptz
		FROM carrying k JOIN lander_changes c ON c.paths && k.paths AND c.state IN ('waiting', 'in_batch', 'needs_owner')
		WHERE k.kind <> 'review' AND `+mostly+`
		ON CONFLICT (owner_id, record_id, pr) DO NOTHING`, now); err != nil {
		return err
	}
	if asked != 0 {
		if _, err := tx.Exec(ctx, `WITH `+carrying+`
			UPDATE lander_matches x SET freed_at = NULL, how = 'files', at = $2
			FROM lander_changes c
			WHERE c.id = $1 AND x.pr = c.pr AND x.freed_at IS NOT NULL AND EXISTS (SELECT 1 FROM carrying k
				WHERE k.record_id = x.record_id AND k.kind <> 'review' AND `+mostly+` AND EXISTS (SELECT 1 FROM unnest(c.paths) p
					WHERE p = ANY(k.paths) AND NOT EXISTS (SELECT 1 FROM lander_changes o WHERE o.pr = c.pr AND o.id <= x.freed_upto AND p = ANY(o.paths))))`,
			asked, now); err != nil {
			return err
		}
	}
	rs, err := records(ctx, tx)
	if err != nil {
		return err
	}
	for _, r := range rs {
		for _, x := range r.Reaches {
			if x.How == HowOrigin || !x.Live {
				continue
			}
			if err := addEvent(ctx, tx, Event{Kind: EventHold, Key: fmt.Sprintf("%s:%d:%d", EventHold, r.ID, x.PR), Tell: true, At: now, Count: 1,
				Text: "“" + clean(x.Title, 120) + "” waits for you. " + r.Why(x.PR)}); err != nil {
				return err
			}
		}
	}
	return nil
}

// record opens a record about pull request pr, and says whether it did: the
// same person's same word about it is one record, and so is one comment.
func record(ctx context.Context, tx pgx.Tx, kind string, pr int, title, by, comment string, now time.Time) error {
	if comment == "" && kind != RecordReview {
		var there bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM lander_records WHERE kind = $1 AND pr = $2 AND comment = '' AND cleared_at IS NULL)`, kind, pr).Scan(&there); err != nil || there {
			return err
		}
	}
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO lander_records (kind, pr, title, made_by, comment, at) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (owner_id, comment) WHERE comment <> '' DO NOTHING RETURNING id`, kind, pr, title, by, comment, now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO lander_matches (record_id, pr, how, at) VALUES ($1, $2, 'origin', $3)`, id, pr, now); err != nil {
		return err
	}
	return reach(ctx, tx, 0, now)
}

// records is every open hold and refusal with what it reaches, oldest first.
func records(ctx context.Context, q querier) ([]Record, error) {
	rows, err := q.Query(ctx, `SELECT r.id, r.kind, r.pr, r.title, r.made_by, r.comment_gone, r.at, m.pr, m.how,
			coalesce((SELECT c.title FROM lander_changes c WHERE c.owner_id = m.owner_id AND c.pr = m.pr ORDER BY c.id DESC LIMIT 1), 'Change ' || m.pr),
			NOT EXISTS (SELECT 1 FROM lander_matches n JOIN lander_records o ON o.owner_id = n.owner_id AND o.id = n.record_id
				WHERE n.owner_id = m.owner_id AND n.pr = m.pr AND n.freed_at IS NULL AND o.cleared_at IS NULL AND o.kind <> 'review' AND o.id <> r.id),
			EXISTS (SELECT 1 FROM lander_changes c WHERE c.owner_id = m.owner_id AND c.pr = m.pr AND c.state IN ('waiting', 'in_batch', 'needs_owner'))
		FROM lander_records r JOIN lander_matches m ON m.owner_id = r.owner_id AND m.record_id = r.id
		WHERE r.cleared_at IS NULL AND r.kind <> 'review' AND m.freed_at IS NULL ORDER BY r.id, m.pr`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var r Record
		var x Reach
		if err := rows.Scan(&r.ID, &r.Kind, &r.PR, &r.Title, &r.By, &r.CommentGone, &r.At, &x.PR, &x.How, &x.Title, &x.Only, &x.Live); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].ID != r.ID {
			out = append(out, r)
		}
		out[len(out)-1].Reaches = append(out[len(out)-1].Reaches, x)
	}
	return out, rows.Err()
}

// Records is every open hold and refusal, oldest first.
func (s *PG) Records(ctx context.Context) ([]Record, error) { return records(ctx, s.pool) }

// Hold holds change id. by is ByOwner or ByToken. ErrTooLate while it is being
// landed. (Another pull request the hold reaches may be landing at this very
// moment: it lands, or is blocked from then on.)
func (s *PG) Hold(ctx context.Context, id int64, by string, now time.Time) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		c, err := one(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := notLanding(ctx, tx, c); err != nil {
			return err
		}
		return record(ctx, tx, RecordHold, c.PR, c.Title, by, "", now)
	})
}

// Release is rule 5: pull request pr goes free of record id. For its origin the
// record is cleared, and frees must be exactly what Record.FreesPRs says now:
// ErrDecision when the owner was shown anything else.
func (s *PG) Release(ctx context.Context, id int64, pr int, frees []int, now time.Time) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		rs, err := records(ctx, tx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rs, func(r Record) bool { return r.ID == id })
		if i < 0 {
			return ErrDecision
		}
		r := rs[i]
		if _, ok := r.Reach(pr); !ok {
			return ErrDecision
		}
		if pr != r.PR {
			if _, err := tx.Exec(ctx, `UPDATE lander_matches SET freed_at = $3, freed_upto = (SELECT coalesce(max(id), 0) FROM lander_changes WHERE pr = $2)
				WHERE record_id = $1 AND pr = $2`, id, pr, now); err != nil {
				return err
			}
			x, _ := r.Reach(pr)
			return let(ctx, tx, fmt.Sprintf("%d:%d", id, pr), "“"+clean(x.Title, 120)+"” was let go on. It waited because of this: "+r.Why(pr), now)
		}
		if frees = slices.Clone(frees); !slices.Equal(slices.Sorted(slices.Values(frees)), r.FreesPRs()) {
			return ErrDecision
		}
		if _, err := tx.Exec(ctx, `UPDATE lander_records SET cleared_at = $2 WHERE id = $1`, id, now); err != nil {
			return err
		}
		what := "The hold on “"
		if r.Kind == RecordRefusal {
			what = "Your refusal of “"
		}
		what += clean(r.Title, 120) + "” was taken back."
		var also []string
		for _, x := range r.Frees() {
			also = append(also, "“"+clean(x.Title, 80)+"”")
		}
		if len(also) > 0 {
			what += " This also let go: " + strings.Join(also, ", ") + "."
		}
		return let(ctx, tx, fmt.Sprintf("%d:%d", id, pr), what, now)
	})
}

// comments writes down what GitHub shows of a pull request's comments. 🔴 A
// COMMENT SEEN ONCE HOLDS, whatever becomes of it: whoever can write one can
// delete it. A person's comment deleted before it was read may have been a hold,
// so that holds too; the deletion of one that was read is not counted twice.
func comments(ctx context.Context, tx pgx.Tx, pr int, title string, cs Comments, now time.Time) error {
	var holding []string
	for _, m := range cs.Marks {
		if m.By == ByComment {
			holding = append(holding, m.Key)
			if err := record(ctx, tx, RecordHold, pr, title, ByComment, m.Key, now); err != nil {
				return err
			}
		}
	}
	rows, err := tx.Query(ctx, `UPDATE lander_records SET comment_gone = true
		WHERE pr = $1 AND made_by = 'comment' AND NOT comment_gone AND NOT comment = ANY($2::text[]) RETURNING id, cleared_at IS NULL`, pr, append([]string{}, holding...))
	if err != nil {
		return err
	}
	type gone struct {
		ID   int64
		Open bool
	}
	gs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[gone])
	if err != nil {
		return err
	}
	for _, g := range gs {
		if !g.Open {
			continue
		}
		if err := addEvent(ctx, tx, Event{Kind: EventHold, Key: fmt.Sprintf("%s:%d:gone", EventHold, g.ID), Tell: true, At: now, Count: 1,
			Text: "The comment on GitHub that held “" + clean(title, 120) + "” was taken away. It stays on hold: only you let it go, on the Lander's page."}); err != nil {
			return err
		}
	}
	for _, m := range cs.Marks {
		if m.By != ByDeleted {
			continue
		}
		// Known: one that was read, and is not among the comments any more.
		var known bool
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM lander_records WHERE pr = $1 AND made_by = 'comment' AND NOT comment = ANY($2::text[]))
			> (SELECT count(*) FROM lander_records WHERE pr = $1 AND made_by = 'deleted' AND comment_gone)
			AND NOT EXISTS (SELECT 1 FROM lander_records WHERE comment = $3)`, pr, append([]string{}, cs.Keys...), m.Key).Scan(&known); err != nil {
			return err
		}
		if known {
			if _, err := tx.Exec(ctx, `INSERT INTO lander_records (kind, pr, title, made_by, comment, comment_gone, at, cleared_at) VALUES ('hold', $1, $2, 'deleted', $3, true, $4, $4)`,
				pr, title, m.Key, now); err != nil {
				return err
			}
			continue
		}
		if err := record(ctx, tx, RecordHold, pr, title, ByDeleted, m.Key, now); err != nil {
			return err
		}
	}
	return nil
}

// NoteComments implements Store.
func (s *PG) NoteComments(ctx context.Context, l Lead, c Change, cs Comments, now time.Time) (blocked bool, err error) {
	err = s.led(ctx, l, func(tx pgx.Tx) error {
		if err := comments(ctx, tx, c.PR, c.Title, cs, now); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT `+blockedSQL("lander_changes")+` FROM lander_changes WHERE id = $1`, c.ID).Scan(&blocked)
		return err
	})
	return blocked, err
}

// rounds is how many blocked reviews of this work its owner has not answered.
func rounds(ctx context.Context, tx pgx.Tx, pr int) (n int, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*) FROM lander_matches m JOIN lander_records r ON r.owner_id = m.owner_id AND r.id = m.record_id
		WHERE m.pr = $1 AND m.freed_at IS NULL AND r.cleared_at IS NULL AND r.kind = 'review'`, pr).Scan(&n)
	return n, err
}

// tokensOf is what work is recognised by.
func tokensOf(commits []string, diff, branch string) []string {
	var out []string
	for _, c := range commits {
		out = append(out, "c:"+c)
	}
	if diff != "" {
		out = append(out, "d:"+diff)
	}
	if branch = strings.TrimSpace(branch); branch != "" {
		out = append(out, "b:"+branch)
	}
	return out
}
