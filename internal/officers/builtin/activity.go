package builtin

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// WHAT AN OFFICER'S PAGE READS FOR "RECENT ACTIVITY" AND "HOW IT RUNS"
// (migration 0194's indexes): its items as events — finished, being worked
// on — a page at a time, newest first; its type's charter edits; and where
// its items came from over a window.
//
// 🔴 WHICH ITEMS A SCHEDULE QUEUED IS RECORDED, NEVER INFERRED:
// officer_items.schedule_name, written by FireDue alone. An item that merely
// carries a schedule's kind and subject (a plugin's, an owner's, anything
// else's) is not a schedule run, and a deleted schedule's fires still are.
// An item queued before 0194 has none and counts as NOT a schedule's: it is
// not guessed at.
//
// Every read is bounded (a LIMIT, or a window and a cap on groups) and keyed
// (owner_id, officer, <time>), which 0194 indexes.
// ---------------------------------------------------------------------------

// The item events ActivityItems reads.
const (
	// EventFinished is an item finished (done or escalated), at its last update.
	EventFinished = "finished"
	// EventWorking is an item an instance holds or waits on, at its claim.
	EventWorking = "working"
)

// ActivityItem is one item event on an officer's page.
type ActivityItem struct {
	Event string
	At    time.Time
	ID    int64
	Kind  string
	// SubjectKey, Status, Outcome, Summary and ClaimedBy are the item's.
	SubjectKey, Status, Outcome, Summary, ClaimedBy string
	// Origin is who queued it (officers.OriginOwner or "").
	Origin string
	// Schedule names the schedule whose fire queued it (schedule_name), ""
	// for an item no schedule queued.
	Schedule string
	// Headline and the four sections are the officer's report on it
	// (officers.ItemReport, migration 0234), "" where it wrote none — every
	// item finished before 0234 and every one muster finished itself.
	Headline, Checked, Did, Proposes, NeedsYou string
}

// clearItemReport is THE SQL that drops an item's report (its headline and
// sections, 0234) — set in every UPDATE that moves a finished item to another
// state without its officer: an answered escalation re-opened, dropped, or
// settled by its draft, and a draft's end finishing or escalating its item.
// The report is the officer's account of how the item ENDED; once it ends
// otherwise (or is open again) that account is stale, and the row falls back
// to its schedule's or kind's words under its new outcome. Only Complete
// writes a report. Two ends keep it, because nothing came of the item and the
// account still stands: one that expired held back (ExpireHeldBack) and one
// its owner closed after it was handed back (CloseHandedBack).
const clearItemReport = `headline = NULL, report_checked = NULL, report_did = NULL, report_proposes = NULL, report_needs_you = NULL`

// The outcome filters of ActivityItemsWhere: which item events a page of an
// officer's activity keeps, by how each ended (or waits).
const (
	// ActivityAll keeps every event asked for.
	ActivityAll = ""
	// ActivityNeedsYou keeps the items that wait on the owner: finished
	// escalated, or held waiting on an answer.
	ActivityNeedsYou = "needs_you"
	// ActivityDid keeps the items finished with outcome done.
	ActivityDid = "did"
	// ActivityNothing keeps the items finished with outcome no_action.
	ActivityNothing = "nothing"
)

// activityOutcomeSQL is THE predicate of each outcome filter, per event: the
// finished part's and the working part's (false: that part reads nothing).
// ActivityOutcomes asks the same predicates whether any item matches.
var activityOutcomeSQL = map[string]struct{ finished, working string }{
	ActivityNeedsYou: {`i.status = 'escalated'`, `i.status = 'waiting'`},
	ActivityDid:      {`i.status = 'done' AND i.outcome = 'done'`, `false`},
	ActivityNothing:  {`i.status = 'done' AND i.outcome = 'no_action'`, `false`},
}

// ActivityItems is owner's officer's item events of the kinds in events
// (EventFinished, EventWorking) strictly before before, newest first, at most
// limit; scheduledOnly keeps only the items a schedule queued.
func (s *Store) ActivityItems(ctx context.Context, owner int64, officer string, events []string, scheduledOnly bool, before time.Time, limit int) ([]ActivityItem, error) {
	return s.ActivityItemsWhere(ctx, owner, officer, events, scheduledOnly, ActivityAll, before, limit)
}

// ActivityItemsWhere is ActivityItems keeping only the events outcome (one of
// the Activity* filters; an unknown one is ActivityAll) selects — in the
// query, so a page of a filter is as full as the filter allows.
func (s *Store) ActivityItemsWhere(ctx context.Context, owner int64, officer string, events []string, scheduledOnly bool, outcome string, before time.Time, limit int) ([]ActivityItem, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	want := map[string]bool{}
	for _, e := range events {
		want[e] = true
	}
	cols := activityItemCols
	only := ""
	if scheduledOnly {
		only = ` AND i.schedule_name IS NOT NULL`
	}
	onlyFinished, onlyWorking := only, only
	if p, ok := activityOutcomeSQL[outcome]; ok {
		onlyFinished += ` AND ` + p.finished
		onlyWorking += ` AND ` + p.working
	}
	var parts []string
	if want[EventFinished] {
		parts = append(parts, `(SELECT 'finished' AS ev, i.updated_at AS at, `+cols+` FROM officer_items i
			WHERE i.owner_id = $1 AND i.officer = $2 AND i.status IN ('done', 'escalated') AND i.updated_at < $3`+onlyFinished+`
			ORDER BY i.updated_at DESC, i.id DESC LIMIT $4)`)
	}
	if want[EventWorking] {
		parts = append(parts, `(SELECT 'working' AS ev, coalesce(i.claimed_at, i.updated_at) AS at, `+cols+` FROM officer_items i
			WHERE i.owner_id = $1 AND i.officer = $2 AND i.status IN ('claimed', 'waiting') AND coalesce(i.claimed_at, i.updated_at) < $3`+onlyWorking+`
			ORDER BY 2 DESC, i.id DESC LIMIT $4)`)
	}
	if len(parts) == 0 {
		return []ActivityItem{}, nil
	}
	q := `SELECT * FROM (` + strings.Join(parts, " UNION ALL ") + `) x ORDER BY at DESC, id DESC LIMIT $4`
	rows, err := s.pool.Query(ctx, q, owner, officer, before, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ActivityItem, error) {
		var a ActivityItem
		err := r.Scan(&a.Event, &a.At, &a.ID, &a.Kind, &a.SubjectKey, &a.Status, &a.Outcome, &a.Summary, &a.ClaimedBy, &a.Origin, &a.Schedule,
			&a.Headline, &a.Checked, &a.Did, &a.Proposes, &a.NeedsYou)
		return a, err
	})
	if out == nil {
		out = []ActivityItem{}
	}
	return out, err
}

// activityItemCols are the item columns an ActivityItem is read from, after
// its event and time, in its Scan order.
const activityItemCols = `i.id, i.kind, i.subject_key, i.status, coalesce(i.outcome, ''), coalesce(i.summary, ''), coalesce(i.claimed_by, ''), i.origin, coalesce(i.schedule_name, ''),
		coalesce(i.headline, ''), coalesce(i.report_checked, ''), coalesce(i.report_did, ''), coalesce(i.report_proposes, ''), coalesce(i.report_needs_you, '')`

// LatestActivity is what each officer in refs last finished and whether one
// of its items is being worked on now — the Officers list's rows, in ONE
// query (UnreadCounts' style) instead of an ActivityItems read per officer:
// per officer, its newest finished item (done or escalated, at its last
// update: EventFinished's own rule) and its newest held one (claimed or
// waiting: EventWorking's), each through the (owner_id, officer, <time>)
// index with LIMIT 1. An officer with neither is absent from the map. Read
// under ctx's principal (row-level security).
func (s *Store) LatestActivity(ctx context.Context, refs []OfficerRef) (map[OfficerRef]LatestRun, error) {
	out := map[OfficerRef]LatestRun{}
	if len(refs) == 0 {
		return out, nil
	}
	owners := make([]int64, len(refs))
	ids := make([]string, len(refs))
	for i, r := range refs {
		owners[i], ids[i] = r.Owner, r.Officer
	}
	rows, err := s.pool.Query(ctx, `SELECT r.owner_id, r.officer, x.* FROM unnest($1::bigint[], $2::text[]) AS r(owner_id, officer)
		CROSS JOIN LATERAL (
			(SELECT 'finished' AS ev, i.updated_at AS at, `+activityItemCols+` FROM officer_items i
				WHERE i.owner_id = r.owner_id AND i.officer = r.officer AND i.status IN ('done', 'escalated')
				ORDER BY i.updated_at DESC, i.id DESC LIMIT 1)
			UNION ALL
			(SELECT 'working' AS ev, coalesce(i.claimed_at, i.updated_at) AS at, `+activityItemCols+` FROM officer_items i
				WHERE i.owner_id = r.owner_id AND i.officer = r.officer AND i.status IN ('claimed', 'waiting')
				ORDER BY 2 DESC, i.id DESC LIMIT 1)
		) x`, owners, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref OfficerRef
		var a ActivityItem
		if err := rows.Scan(&ref.Owner, &ref.Officer, &a.Event, &a.At, &a.ID, &a.Kind, &a.SubjectKey, &a.Status, &a.Outcome, &a.Summary, &a.ClaimedBy, &a.Origin, &a.Schedule,
			&a.Headline, &a.Checked, &a.Did, &a.Proposes, &a.NeedsYou); err != nil {
			return nil, err
		}
		l := out[ref]
		if a.Event == EventWorking {
			l.Working = true
		} else {
			item := a
			l.Finished = &item
		}
		out[ref] = l
	}
	return out, rows.Err()
}

// LatestRun is one officer's LatestActivity: its newest finished item (nil
// for none) and whether an item of it is held now.
type LatestRun struct {
	Finished *ActivityItem
	Working  bool
}

// ActivityOutcomes is which of the outcome filters (ActivityNeedsYou,
// ActivityDid, ActivityNothing) select any of owner's officer's items, at
// any time: the Activity tab hides a filter that would show nothing. Each is
// one EXISTS over the filter's own predicates (activityOutcomeSQL).
func (s *Store) ActivityOutcomes(ctx context.Context, owner int64, officer string) (map[string]bool, error) {
	keys := []string{ActivityNeedsYou, ActivityDid, ActivityNothing}
	var parts []string
	for _, k := range keys {
		p := activityOutcomeSQL[k]
		parts = append(parts, `EXISTS (SELECT 1 FROM officer_items i WHERE i.owner_id = $1 AND i.officer = $2 AND ((i.status IN ('done', 'escalated') AND `+p.finished+
			`) OR (i.status IN ('claimed', 'waiting') AND `+p.working+`)))`)
	}
	got := make([]bool, len(keys))
	dest := make([]any, len(keys))
	for i := range got {
		dest[i] = &got[i]
	}
	if err := s.pool.QueryRow(ctx, `SELECT `+strings.Join(parts, ", "), owner, officer).Scan(dest...); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for i, k := range keys {
		out[k] = got[i]
	}
	return out, nil
}

// ItemTrigger is what an officer's item records about what CREATED it — the
// Activity tab's "why it ran" (its trigger) is read from these alone: its
// kind, its subject (a Run now's says whose), who queued it (origin), the
// schedule whose fire queued it (schedule_name: recorded at the fire, never
// inferred), the instance that holds or held it, and when it was queued.
type ItemTrigger struct {
	ID                                         int64
	Kind, SubjectKey, Origin, Schedule, Holder string
	// Requested: one of the owner's own sessions queued it
	// (officer_item_enqueue records its requester, 0178).
	Requested bool
	CreatedAt time.Time
}

// ItemTriggers is ItemTrigger of each of owner's officer's items ids, by id;
// an id that is not one of its items is left out.
func (s *Store) ItemTriggers(ctx context.Context, owner int64, officer string, ids []int64) (map[int64]ItemTrigger, error) {
	out := map[int64]ItemTrigger{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, kind, subject_key, origin, coalesce(schedule_name, ''), coalesce(claimed_by, ''), requested_session <> '', created_at
		FROM officer_items WHERE owner_id = $1 AND officer = $2 AND id = ANY($3)`, owner, officer, ids)
	if err != nil {
		return nil, err
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ItemTrigger, error) {
		var t ItemTrigger
		err := r.Scan(&t.ID, &t.Kind, &t.SubjectKey, &t.Origin, &t.Schedule, &t.Holder, &t.Requested, &t.CreatedAt)
		return t, err
	})
	for _, t := range got {
		out[t.ID] = t
	}
	return out, err
}

// ScheduleOf is the name of the schedule whose fire queued owner's officer's
// item id ("" for none).
func (s *Store) ScheduleOf(ctx context.Context, owner int64, officer string, id int64) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, `SELECT coalesce(schedule_name, '') FROM officer_items WHERE owner_id = $1 AND officer = $2 AND id = $3`, owner, officer, id).Scan(&name)
	return name, err
}

// CharterEdit is one change of a type's charter (officer_types.charter_edits,
// written by 0194's trigger): the version it made, and when.
type CharterEdit struct {
	Version int       `json:"version"`
	At      time.Time `json:"at"`
}

// CharterEditsOf is owner's officer's type's charter edits strictly before
// before, newest first, at most limit. The type keeps its newest 50.
func (s *Store) CharterEditsOf(ctx context.Context, owner int64, officer string, before time.Time, limit int) ([]CharterEdit, error) {
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT coalesce(jsonb_agg(e ORDER BY (e->>'at')::timestamptz DESC), '[]'::jsonb) FROM (
			SELECT e FROM officer_defs d JOIN officer_types t ON t.owner_id = d.owner_id AND t.key = d.type_key,
				jsonb_array_elements(t.charter_edits) e
			WHERE d.owner_id = $1 AND d.officer = $2 AND (e->>'at')::timestamptz < $3
			ORDER BY (e->>'at')::timestamptz DESC LIMIT $4) x`, owner, officer, before, limit).Scan(&raw)
	if err != nil {
		return nil, err
	}
	out := []CharterEdit{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// TriggerGroup is how many of an officer's items, created in a window, share
// one origin: their kind, who queued them, whether a schedule did (its
// schedule_name: recorded, never inferred), and — for
// a Run now (manual.run) — the subject, which says whose Run now it was.
type TriggerGroup struct {
	Kind, Origin string
	Scheduled    bool
	// RunSubject is the subject of a "manual.run" item, "" for every other kind.
	RunSubject string
	N          int
}

// maxTriggerGroups bounds TriggerGroups.
const maxTriggerGroups = 200

// TriggerGroups is owner's officer's items created at or after since,
// counted by TriggerGroup, largest first (at most 200 groups).
func (s *Store) TriggerGroups(ctx context.Context, owner int64, officer string, since time.Time) ([]TriggerGroup, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.kind, i.origin, i.schedule_name IS NOT NULL AS scheduled,
			CASE WHEN i.kind = 'manual.run' THEN i.subject_key ELSE '' END AS run_subject, count(*)
		FROM officer_items i WHERE i.owner_id = $1 AND i.officer = $2 AND i.created_at >= $3
		GROUP BY 1, 2, 3, 4 ORDER BY 5 DESC, 1 LIMIT $4`, owner, officer, since, maxTriggerGroups)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TriggerGroup, error) {
		var g TriggerGroup
		err := r.Scan(&g.Kind, &g.Origin, &g.Scheduled, &g.RunSubject, &g.N)
		return g, err
	})
	if out == nil {
		out = []TriggerGroup{}
	}
	return out, err
}
