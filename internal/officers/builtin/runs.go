package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// A RUN, AS ITS PAGE OPENS IT (internal/api officer_run_chat.go;
// docs/officers-builtin.md "A run as a chat"). A run is one of an officer's
// items: what queued it (its schedule, its kind, who), what it was sent (its
// payload, and the prompt in it: SchedulePrompt), which of its copies ran it
// (ran_by, 0256: kept after it finished, where claimed_by is cleared) and
// when, and how it ended (its outcome, headline, report and summary).
// ---------------------------------------------------------------------------

// Run is one of an officer's items as a run.
type Run struct {
	ID                                 int64
	Kind, SubjectKey, Origin, Schedule string
	// Requested: one of the owner's own sessions queued it (0178).
	Requested bool
	Payload   json.RawMessage
	// Status and Outcome are the item's ("open", "claimed", "waiting",
	// "done", "escalated"; "done", "no_action", "escalated" or "").
	Status, Outcome string
	// Headline and the report's sections, as the officer wrote them on
	// officer_complete (0234); Summary its full report.
	Headline, Checked, Did, Proposes, NeedsYou, Summary string
	// RanBy is the instance that last claimed it ("" for none, or claimed
	// before 0256); ClaimedAt when (nil: never claimed).
	RanBy     string
	ClaimedAt *time.Time
	// CreatedAt is when it was queued; UpdatedAt when it last changed (its
	// finish, for a finished run).
	CreatedAt, UpdatedAt time.Time
}

// Finished reports whether r is over (done or escalated): its last change is
// its end.
func (r Run) Finished() bool { return r.Status == "done" || r.Status == "escalated" }

// runCols are Run's columns, in Scan order (scanRun).
const runCols = `id, kind, subject_key, origin, coalesce(schedule_name, ''), requested_session <> '', payload, status, coalesce(outcome, ''),
	coalesce(headline, ''), coalesce(report_checked, ''), coalesce(report_did, ''), coalesce(report_proposes, ''), coalesce(report_needs_you, ''),
	coalesce(summary, ''), coalesce(ran_by, ''), claimed_at, created_at, updated_at`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	var payload []byte
	err := row.Scan(&r.ID, &r.Kind, &r.SubjectKey, &r.Origin, &r.Schedule, &r.Requested, &payload, &r.Status, &r.Outcome,
		&r.Headline, &r.Checked, &r.Did, &r.Proposes, &r.NeedsYou, &r.Summary, &r.RanBy, &r.ClaimedAt, &r.CreatedAt, &r.UpdatedAt)
	r.Payload = payload
	return r, err
}

// RunOf is owner's officer's item id as a run. ErrNotFound when it is not one
// of that officer's items (row-level security hides every other owner's: the
// caller reads it as the person, never as the officer).
func (s *Store) RunOf(ctx context.Context, owner int64, officer string, id int64) (Run, error) {
	r, err := scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM officer_items WHERE owner_id = $1 AND officer = $2 AND id = $3`, owner, officer, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	return r, err
}

// ScheduleRuns is owner's officer's newest runs queued by each of its
// schedules names, at most perName each, newest first, by schedule name. A
// schedule that queued none has no entry.
func (s *Store) ScheduleRuns(ctx context.Context, owner int64, officer string, names []string, perName int) (map[string][]Run, error) {
	out := map[string][]Run{}
	if len(names) == 0 || perName <= 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+runCols+` FROM (
			SELECT *, row_number() OVER (PARTITION BY schedule_name ORDER BY created_at DESC, id DESC) AS n
			FROM officer_items WHERE owner_id = $1 AND officer = $2 AND schedule_name = ANY($3)) i
		WHERE n <= $4 ORDER BY schedule_name, created_at DESC, id DESC`, owner, officer, names, perName)
	if err != nil {
		return nil, err
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Run, error) { return scanRun(r) })
	for _, r := range got {
		out[r.Schedule] = append(out[r.Schedule], r)
	}
	return out, err
}

// PromptFields are the payload fields read as the prompt a schedule (or any
// item) sends its officer, in the order they are looked for: the first that
// holds text is its prompt (SchedulePrompt).
var PromptFields = []string{"prompt", "message", "instructions", "text", "note"}

// SchedulePrompt is THE reading of the prompt an item's payload carries to its
// officer: the first of PromptFields that is a string with text, trimmed; ""
// when it carries none (an empty payload, one with other fields only, or not
// an object). A schedule's fire copies its payload into the item it queues,
// so a schedule's prompt and its runs' are the same reading.
func SchedulePrompt(payload json.RawMessage) string {
	if len(payload) == 0 {
		return ""
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return ""
	}
	for _, k := range PromptFields {
		var text string
		if raw, ok := fields[k]; ok && json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}
