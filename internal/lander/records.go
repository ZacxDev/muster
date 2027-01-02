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
//     one pull request, its origin. It stays open until the owner ends it. A
//     review that blocked a change is a record too, only counted.
//  2. A record reaches its origin, and every pull request with the same work:
//     one of its requests shares a commit, the whole diff or the branch name
//     with a request of a pull request the record already reaches so. And, as
//     something for the owner to look at, a look-alike: one that changes mostly
//     the same files, or mostly the same text wherever it is. That one is
//     reached, and carries the record no further.
//  3. 🔴 REACHED IS REMEMBERED (lander_matches), per record and pull request.
//     No push, no new request, no closing and no release takes it back.
//  4. 🔴 A REQUEST IS BLOCKED WHILE ANY OPEN HOLD OR REFUSAL REACHES ITS PULL
//     REQUEST, unless the owner let exactly that request go from it. Nothing
//     stores "held" anywhere else: blockedSQL is asked each time.
//  5. 🔴 A RELEASE FREES ONE REQUEST: that commit with that diff, from every
//     record that stops it, which the owner was shown. The next push is blocked
//     as if there had been no release.
//  6. Ending a record is another button, for when the owner is done with it. It
//     names every request that goes free, and takes nothing else than that list.
//
// It can hold too much (work built on held work, a branch name used again, an
// unrelated change to the same few files), which costs the owner a tap. What it
// cannot see is held work written anew in other files.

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
	HowText   = "text"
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
	PR      int
	Title   string
	How     string
	Request int64 // its newest request
	Blocks  bool  // that request may not go on because of this record
	Let     bool  // that request was let go from it
	Only    bool  // nor because of any other
	Live    bool  // it waits, or is being tested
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

// Blocks reports whether r keeps pull request pr's newest request from going
// on.
func (r Record) Blocks(pr int) bool {
	x, ok := r.Reach(pr)
	return ok && x.Blocks
}

// Stops is the ids of the records of rs that stop pull request pr's newest
// request, as Release wants them said back.
func Stops(rs []Record, pr int) []int64 {
	var out []int64
	for _, r := range rs {
		if r.Blocks(pr) {
			out = append(out, r.ID)
		}
	}
	slices.Sort(out)
	return out
}

// LetGo is how many newest requests were let go from r one by one.
func (r Record) LetGo() (n int) {
	for _, x := range r.Reaches {
		if x.Let {
			n++
		}
	}
	return n
}

// Frees is what goes free when r is ended.
func (r Record) Frees() []Reach {
	var out []Reach
	for _, x := range r.Reaches {
		if x.Blocks && x.Only {
			out = append(out, x)
		}
	}
	return out
}

// FreesRequests is Frees by request, as End wants it said back.
func (r Record) FreesRequests() []int64 {
	out := []int64{}
	for _, x := range r.Frees() {
		out = append(out, x.Request)
	}
	slices.Sort(out)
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
	case x.How == HowText:
		what += " This one holds much of the same text: look whether it is the same work."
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
	// Was: it held in an earlier version of its text, and does not any more.
	Was bool
}

// Comments is what GitHub shows of a pull request's comments.
type Comments struct {
	Marks []Mark
	Keys  []string // every comment there is, holding or not
}

// blockedSQL is rule 4 about the lander_changes row called t. 🔴 THE ONE PLACE
// that says whether a request may go on.
func blockedSQL(t string) string {
	return `EXISTS (SELECT 1 FROM lander_matches hm JOIN lander_records hr ON hr.owner_id = hm.owner_id AND hr.id = hm.record_id
		WHERE hm.owner_id = ` + t + `.owner_id AND hm.pr = ` + t + `.pr AND hr.cleared_at IS NULL AND hr.kind <> 'review' AND ` + stopsSQL("hm", t) + `)`
}

// stopsSQL is rule 5: match m stops request t, being not the one let go.
func stopsSQL(m, t string) string {
	return `NOT (` + m + `.freed_at IS NOT NULL AND ` + m + `.freed_head = ` + t + `.head_sha AND ` + m + `.freed_diff = ` + t + `.diff)`
}

// carrying is the requests whose work a record is recognised by: those of its
// origin and of every pull request it reaches for the same work (rule 2).
const carrying = `carrying AS (
	SELECT m.record_id, r.kind, w.id, w.pr, w.tokens
	FROM lander_records r JOIN lander_matches m ON m.owner_id = r.owner_id AND m.record_id = r.id
		JOIN lander_changes w ON w.owner_id = m.owner_id AND w.pr = m.pr
	WHERE r.cleared_at IS NULL AND m.how NOT IN ('files', 'text'))`

// reached is a match just written down.
type reached struct {
	Record int64
	PR     int
}

// reach writes down everything rule 2 reaches now, until nothing is added, and
// tells the owner of each live request stopped that is not of the pull request
// they named. asked is a request just made, 0 for none; fresh are matches just
// written.
func reach(ctx context.Context, tx pgx.Tx, asked int64, fresh []reached, now time.Time) error {
	for {
		rows, err := tx.Query(ctx, `WITH `+carrying+`
			INSERT INTO lander_matches AS x (record_id, pr, how, at)
			SELECT DISTINCT ON (k.record_id, c.pr) k.record_id, c.pr, CASE left(t, 1) WHEN 'c' THEN 'commit' WHEN 'd' THEN 'diff' ELSE 'branch' END, $1
			FROM carrying k JOIN lander_changes c ON c.tokens && k.tokens CROSS JOIN LATERAL unnest(c.tokens) t
			WHERE t = ANY(k.tokens) AND NOT EXISTS (SELECT 1 FROM lander_changes l WHERE l.owner_id = c.owner_id AND l.pr = c.pr AND l.state = 'landed')
			ORDER BY k.record_id, c.pr, position(left(t, 1) IN 'cdb')
			ON CONFLICT (owner_id, record_id, pr) DO UPDATE SET how = EXCLUDED.how WHERE x.how IN ('files', 'text')
			RETURNING record_id, pr`, now)
		if err != nil {
			return err
		}
		more, err := pgx.CollectRows(rows, pgx.RowToStructByPos[reached])
		if err != nil {
			return err
		}
		if len(more) == 0 {
			break
		}
		fresh = append(fresh, more...)
	}
	if err := lookAlikes(ctx, tx, asked, fresh, now); err != nil {
		return err
	}
	rs, err := records(ctx, tx)
	if err != nil {
		return err
	}
	for _, r := range rs {
		for _, x := range r.Reaches {
			if x.PR == r.PR || !x.Live || !x.Blocks {
				continue
			}
			if err := addEvent(ctx, tx, Event{Kind: EventHold, Key: fmt.Sprintf("%s:%d:%d:%d", EventHold, r.ID, x.Request, r.At.Unix()), Tell: true, At: now, Count: 1,
				Text: "“" + clean(x.Title, 120) + "” waits for you. " + r.Why(x.PR)}); err != nil {
				return err
			}
		}
	}
	return nil
}

// lookAlikes is the second half of rule 2. 🔴 IT COMPARES ONLY WHAT IS NEW: the
// request just asked for with what every record carries, and what a record has
// just begun to carry with the live requests. Everything else was compared when
// it was new. It holds the state row's lock, so it reads fingerprints (at most 32
// KiB each), never texts.
func lookAlikes(ctx context.Context, tx pgx.Tx, asked int64, fresh []reached, now time.Time) error {
	recs, prs := []int64{}, []int{}
	for _, f := range fresh {
		recs, prs = append(recs, f.Record), append(prs, f.PR)
	}
	rows, err := tx.Query(ctx, `WITH `+carrying+`, fresh AS (SELECT * FROM unnest($2::bigint[], $3::int[]) f (record_id, pr))
		SELECT k.record_id, c.pr, c.id, k.id
		FROM carrying k JOIN lander_changes c ON c.state IN ('waiting', 'in_batch', 'needs_owner')
		WHERE k.kind <> 'review' AND (c.id = $1 OR k.id = $1 OR EXISTS (SELECT 1 FROM fresh f WHERE f.record_id = k.record_id AND f.pr = k.pr))
			AND NOT EXISTS (SELECT 1 FROM lander_matches m WHERE m.record_id = k.record_id AND m.pr = c.pr)
		ORDER BY k.record_id, c.pr, k.id DESC`, asked, recs, prs)
	if err != nil {
		return err
	}
	type pair struct {
		Record     int64
		PR         int
		Live, Held int64
	}
	ps, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pair])
	if err != nil {
		return err
	}
	type work struct {
		paths []string
		print []byte
	}
	seen := map[int64]work{}
	load := func(id int64) (work, error) {
		x, ok := seen[id]
		if ok {
			return x, nil
		}
		err := tx.QueryRow(ctx, `SELECT paths, content FROM lander_changes WHERE id = $1`, id).Scan(&x.paths, &x.print)
		seen[id] = x
		return x, err
	}
	done := map[reached]bool{}
	for _, p := range ps {
		at := reached{p.Record, p.PR}
		if done[at] {
			continue
		}
		a, err := load(p.Live)
		if err != nil {
			return err
		}
		b, err := load(p.Held)
		if err != nil {
			return err
		}
		how := ""
		if mostlySame(a.paths, b.paths) {
			how = HowFiles
		} else if alike(a.print, b.print) {
			how = HowText
		}
		if how == "" {
			continue
		}
		done[at] = true
		if _, err := tx.Exec(ctx, `INSERT INTO lander_matches (record_id, pr, how, at) VALUES ($1, $2, $3, $4) ON CONFLICT (owner_id, record_id, pr) DO NOTHING`, p.Record, p.PR, how, now); err != nil {
			return err
		}
	}
	return nil
}

// mostlySame is more than half of either's files.
func mostlySame(a, b []string) bool {
	n := 0
	for _, x := range a {
		if slices.Contains(b, x) {
			n++
		}
	}
	return 2*n > min(len(a), len(b))
}

// record opens a record about pull request pr. The same word about it said twice
// is one record, and so is one comment.
func record(ctx context.Context, tx pgx.Tx, kind string, pr int, title, by, comment string, now time.Time) error {
	if comment == "" && kind != RecordReview {
		// Said again after a release, it is a new word about the same work: 🔴
		// EVERY RELEASE FROM THE RECORD IS TAKEN BACK, whatever pull request it was
		// of. Said again with nothing released, it is nothing new, and nobody is
		// told anything.
		var id int64
		err := tx.QueryRow(ctx, `SELECT id FROM lander_records WHERE kind = $1 AND pr = $2 AND comment = '' AND cleared_at IS NULL`, kind, pr).Scan(&id)
		if err == nil {
			tag, err := tx.Exec(ctx, `UPDATE lander_matches SET freed_at = NULL, freed_head = '', freed_diff = '' WHERE record_id = $1 AND freed_at IS NOT NULL`, id)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE lander_records SET at = $2 WHERE id = $1`, id, now); err != nil {
				return err
			}
			return reach(ctx, tx, 0, nil, now)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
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
	return reach(ctx, tx, 0, []reached{{id, pr}}, now)
}

// records is every open hold and refusal with what it reaches, oldest first.
func records(ctx context.Context, q querier) ([]Record, error) {
	rows, err := q.Query(ctx, `SELECT r.id, r.kind, r.pr, r.title, r.made_by, r.comment_gone, r.at, m.pr, m.how, c.title, c.id,
			c.state <> 'landed' AND `+stopsSQL("m", "c")+`, c.state <> 'landed' AND NOT `+stopsSQL("m", "c")+`,
			NOT EXISTS (SELECT 1 FROM lander_matches n JOIN lander_records o ON o.owner_id = n.owner_id AND o.id = n.record_id
				WHERE n.owner_id = m.owner_id AND n.pr = m.pr AND o.cleared_at IS NULL AND o.kind <> 'review' AND o.id <> r.id AND `+stopsSQL("n", "c")+`),
			c.state IN ('waiting', 'in_batch', 'needs_owner')
		FROM lander_records r JOIN lander_matches m ON m.owner_id = r.owner_id AND m.record_id = r.id
			CROSS JOIN LATERAL (SELECT * FROM lander_changes l WHERE l.owner_id = m.owner_id AND l.pr = m.pr ORDER BY l.id DESC LIMIT 1) c
		WHERE r.cleared_at IS NULL AND r.kind <> 'review' ORDER BY r.id, m.pr`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var r Record
		var x Reach
		if err := rows.Scan(&r.ID, &r.Kind, &r.PR, &r.Title, &r.By, &r.CommentGone, &r.At, &x.PR, &x.How, &x.Title, &x.Request, &x.Blocks, &x.Let, &x.Only, &x.Live); err != nil {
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

// theRecord is open record id.
func theRecord(ctx context.Context, tx pgx.Tx, id int64) (Record, error) {
	rs, err := records(ctx, tx)
	if err != nil {
		return Record{}, err
	}
	i := slices.IndexFunc(rs, func(r Record) bool { return r.ID == id })
	if i < 0 {
		return Record{}, ErrDecision
	}
	return rs[i], nil
}

// Release is rule 5: exactly the request the owner was shown goes on, free of
// exactly the records they were shown. ErrDecision when it is not its pull
// request's newest any more, or anything else stops it by now.
func (s *PG) Release(ctx context.Context, request int64, shown []int64, now time.Time) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		rs, err := records(ctx, tx)
		if err != nil {
			return err
		}
		var stops []int64
		var why []string
		title := ""
		for _, r := range rs {
			for _, x := range r.Reaches {
				if x.Request == request && x.Live && x.Blocks {
					stops, why, title = append(stops, r.ID), append(why, r.Why(x.PR)), x.Title
				}
			}
		}
		if shown = slices.Clone(shown); len(stops) == 0 || !slices.Equal(slices.Sorted(slices.Values(shown)), stops) {
			return ErrDecision
		}
		if _, err := tx.Exec(ctx, `UPDATE lander_matches m SET freed_at = $3, freed_head = c.head_sha, freed_diff = c.diff FROM lander_changes c
			WHERE m.record_id = ANY($1) AND c.id = $2 AND m.pr = c.pr`, stops, request, now); err != nil {
			return err
		}
		return let(ctx, tx, fmt.Sprintf("%d", request), "“"+clean(title, 120)+"” was let go on, as it is now. It waited because of this: "+strings.Join(why, " "), now)
	})
}

// End is rule 6: record id is over. frees must be exactly what
// Record.FreesRequests says now: ErrDecision when the owner was shown anything
// else.
func (s *PG) End(ctx context.Context, id int64, frees []int64, now time.Time) error {
	return s.locked(ctx, func(tx pgx.Tx) error {
		r, err := theRecord(ctx, tx, id)
		if err != nil {
			return err
		}
		if frees = slices.Clone(frees); !slices.Equal(slices.Sorted(slices.Values(frees)), r.FreesRequests()) {
			return ErrDecision
		}
		if _, err := tx.Exec(ctx, `UPDATE lander_records SET cleared_at = $2 WHERE id = $1`, id, now); err != nil {
			return err
		}
		what := "The hold on “"
		if r.Kind == RecordRefusal {
			what = "Your refusal of “"
		}
		what += clean(r.Title, 120) + "” was ended."
		var free []string
		for _, x := range r.Frees() {
			free = append(free, "“"+clean(x.Title, 80)+"”")
		}
		if len(free) > 0 {
			what += " Free now: " + strings.Join(free, ", ") + "."
		}
		return let(ctx, tx, fmt.Sprintf("%d:end", id), what, now)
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
			if !m.Was {
				holding = append(holding, m.Key)
			}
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
