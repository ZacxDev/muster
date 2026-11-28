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
// on, queued by one of its schedules — a page at a time, newest first; its
// type's charter edits; and where its items came from over a window.
//
// Every read is bounded (a LIMIT, or a window and a cap on groups) and keyed
// (owner_id, officer, <time>), which 0194 indexes.
// ---------------------------------------------------------------------------

// scheduledItemSQL is THE rule, over officer_items alias i, for an item one
// of its officer's schedules queued: FireDue writes no origin (an owner's
// enqueue does), and the item carries a schedule's kind and its subject —
// the subject itself, or (skip_if_live off) the subject plus "@<minute>". A
// `scheduled.pass` item (the page's and the chief's schedules' kind) counts
// even after its schedule was deleted. Both reads below spell it from here.
const scheduledItemSQL = `(i.origin = '' AND (i.kind = 'scheduled.pass' OR EXISTS (SELECT 1 FROM officer_schedules s
	WHERE s.owner_id = i.owner_id AND s.officer = i.officer AND s.kind = i.kind
	  AND (i.subject_key = s.subject_key OR starts_with(i.subject_key, s.subject_key || '@')))))`

// scheduleNameSQL is the name of the schedule that queued item i ("" when it
// is gone), by scheduledItemSQL's match.
const scheduleNameSQL = `coalesce((SELECT s.name FROM officer_schedules s
	WHERE s.owner_id = i.owner_id AND s.officer = i.officer AND s.kind = i.kind
	  AND (i.subject_key = s.subject_key OR starts_with(i.subject_key, s.subject_key || '@')) ORDER BY s.name LIMIT 1), '')`

// The item events ActivityItems reads.
const (
	// EventFinished is an item finished (done or escalated), at its last update.
	EventFinished = "finished"
	// EventWorking is an item an instance holds or waits on, at its claim.
	EventWorking = "working"
	// EventFired is an item a schedule queued, at its creation.
	EventFired = "fired"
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
	// Scheduled says one of its schedules queued it (scheduledItemSQL), and
	// Schedule names that schedule ("" when it is gone).
	Scheduled bool
	Schedule  string
}

// ActivityItems is owner's officer's item events of the kinds in events
// (EventFinished, EventWorking, EventFired) strictly before before, newest
// first, at most limit.
func (s *Store) ActivityItems(ctx context.Context, owner int64, officer string, events []string, before time.Time, limit int) ([]ActivityItem, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	want := map[string]bool{}
	for _, e := range events {
		want[e] = true
	}
	cols := `i.id, i.kind, i.subject_key, i.status, coalesce(i.outcome, ''), coalesce(i.summary, ''), coalesce(i.claimed_by, ''), i.origin, ` +
		scheduledItemSQL + `, ` + scheduleNameSQL
	var parts []string
	if want[EventFinished] {
		parts = append(parts, `(SELECT 'finished' AS ev, i.updated_at AS at, `+cols+` FROM officer_items i
			WHERE i.owner_id = $1 AND i.officer = $2 AND i.status IN ('done', 'escalated') AND i.updated_at < $3
			ORDER BY i.updated_at DESC, i.id DESC LIMIT $4)`)
	}
	if want[EventWorking] {
		parts = append(parts, `(SELECT 'working' AS ev, coalesce(i.claimed_at, i.updated_at) AS at, `+cols+` FROM officer_items i
			WHERE i.owner_id = $1 AND i.officer = $2 AND i.status IN ('claimed', 'waiting') AND coalesce(i.claimed_at, i.updated_at) < $3
			ORDER BY 2 DESC, i.id DESC LIMIT $4)`)
	}
	if want[EventFired] {
		parts = append(parts, `(SELECT 'fired' AS ev, i.created_at AS at, `+cols+` FROM officer_items i
			WHERE i.owner_id = $1 AND i.officer = $2 AND i.created_at < $3 AND `+scheduledItemSQL+`
			ORDER BY i.created_at DESC, i.id DESC LIMIT $4)`)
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
		err := r.Scan(&a.Event, &a.At, &a.ID, &a.Kind, &a.SubjectKey, &a.Status, &a.Outcome, &a.Summary, &a.ClaimedBy, &a.Origin, &a.Scheduled, &a.Schedule)
		return a, err
	})
	if out == nil {
		out = []ActivityItem{}
	}
	return out, err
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
// one origin: their kind, who queued them, whether a schedule did, and — for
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
	rows, err := s.pool.Query(ctx, `SELECT i.kind, i.origin, `+scheduledItemSQL+` AS scheduled,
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
