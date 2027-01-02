package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S OWN TASKS (internal/api officer_task_create.go; docs/
// officers-builtin.md "When it needs a person or a shell").
//
// A builtin officer has no shell, no host and no browser. When its work
// needs something only a person — or a machine with a shell — can do, it
// files a TASK on its owner's board with officer_task_create, instead of
// escalating "I can't" every day. The task is an ordinary task of the owner's
// (notes), marked as the officer's by its created_by (notes.CreatedByOfficer):
// that, with the task's owner — always the officer's owner — is the ONE
// record of which officer filed it. The officer's task scope (the tasks it
// may list, read and comment on) is exactly those tasks; and when one of
// them is finished, muster queues the officer a task.done item
// (TaskDoneKind) so it picks the blocked work back up — once per finish, so a
// task re-opened and finished again wakes it again.
//
// 🔴 BOUNDED, IN ONE PLACE. OfficerTaskLedger is the create's ledger
// (notes.Store FileOnceByLedger): under one advisory lock per officer it
// answers an identical OPEN task the officer already filed (the dedupe), and
// otherwise refuses a create past MaxOfficerTasksPerDay filed in the last 24
// hours or MaxOpenOfficerTasks still open. Two concurrent creates of one
// officer are serialised on the lock, so neither cap can be raced past.
// ---------------------------------------------------------------------------

// The officer-task bounds.
const (
	// MaxOfficerTasksPerDay and MaxOpenOfficerTasks are the caps (the
	// officers package states them, for the kickoff that tells the officer).
	MaxOfficerTasksPerDay = officers.MaxOfficerTasksPerDay
	MaxOpenOfficerTasks   = officers.MaxOpenOfficerTasks
	// MaxOfficerTaskTitleRunes and MaxOfficerTaskBodyBytes bound what the
	// officer writes.
	MaxOfficerTaskTitleRunes = 120
	MaxOfficerTaskBodyBytes  = 8192
	// OfficerTaskTag is the tag every officer-filed task carries (the
	// ledger's key: notes.TaskLedger TaskKey), so the board can filter them.
	OfficerTaskTag = "officer"
	// TaskDoneKind is the item muster queues an officer when a task it filed
	// is finished (EnqueueTaskDone): its subject is the task (TaskDoneSubject).
	TaskDoneKind = officers.TaskDoneKind
)

// The task.done item's outcomes: how the task finished.
const (
	// TaskOutcomeComplete: the owner marked it complete.
	TaskOutcomeComplete = "complete"
	// TaskOutcomeDismissed: it was dismissed from the board (closed without
	// being done).
	TaskOutcomeDismissed = "dismissed"
	// TaskOutcomeMerged: a merge into another task retired it (the work goes
	// on there).
	TaskOutcomeMerged = "merged"
)

// The ledger's refusals.
var (
	// ErrOfficerTaskDailyCap: the officer filed MaxOfficerTasksPerDay tasks
	// in the last 24 hours.
	ErrOfficerTaskDailyCap = errors.New("builtin: the officer filed the most tasks allowed in a day")
	// ErrOfficerTaskOpenCap: MaxOpenOfficerTasks of the officer's tasks are
	// still open.
	ErrOfficerTaskOpenCap = errors.New("builtin: the officer has the most open tasks allowed")
	// ErrOfficerTaskDismissed: the owner dismissed an identical task this
	// officer filed (same title and words): they do not want it.
	ErrOfficerTaskDismissed = errors.New("builtin: the owner dismissed this same task")
)

// OfficerTaskRefusal is why an officer's task text may not be filed, or "":
// a title of 1 to MaxOfficerTaskTitleRunes characters on one line, a body of
// at most MaxOfficerTaskBodyBytes, both UTF-8 text without NUL.
func OfficerTaskRefusal(title, body string) string {
	t := strings.TrimSpace(title)
	switch {
	case t == "":
		return "title is required: a short plain-language title (what you need done)"
	case utf8.RuneCountInString(t) > MaxOfficerTaskTitleRunes:
		return "title is at most " + strconv.Itoa(MaxOfficerTaskTitleRunes) + " characters"
	case strings.ContainsAny(t, "\r\n"):
		return "title is one line"
	case strings.TrimSpace(body) == "":
		return "body is required: say in plain words what you need done and why"
	case len(body) > MaxOfficerTaskBodyBytes:
		return "body is at most " + strconv.Itoa(MaxOfficerTaskBodyBytes) + " bytes"
	case !utf8.ValidString(t) || !utf8.ValidString(body) || strings.ContainsRune(t, 0) || strings.ContainsRune(body, 0):
		return "title and body must be UTF-8 text without NUL"
	}
	return ""
}

// OfficerTaskLedger is one officer's task create, as notes.Store
// FileOnceByLedger takes it. It is read and written under the officer's
// OWNER's principal (row-level security keeps every read to their tasks).
type OfficerTaskLedger struct {
	Owner   int64
	Officer string
	// Title is the new task's title; Lead is its body up to the server's
	// footer: an open task of this officer with the same title whose body
	// starts with Lead is the same request (the dedupe).
	Title, Lead string
}

// LockKey serialises every create of one officer, so its caps hold.
func (l OfficerTaskLedger) LockKey() string {
	return "muster.officer_task:" + strconv.FormatInt(l.Owner, 10) + ":" + l.Officer
}

// TaskKey is the tag a new task carries.
func (l OfficerTaskLedger) TaskKey() string { return OfficerTaskTag }

// Find is the officer's OPEN task with the same title and lead, if any; with
// none, the caps: ErrOfficerTaskDailyCap or ErrOfficerTaskOpenCap when a new
// task would pass one.
func (l OfficerTaskLedger) Find(ctx context.Context, tx pgx.Tx) (int64, bool, error) {
	by := notes.CreatedByOfficer(l.Officer)
	if by == nil {
		return 0, false, errors.New("builtin: an officer task names its officer")
	}
	var id int64
	err := tx.QueryRow(ctx, `SELECT id FROM notes WHERE owner_id = $1 AND created_by = $2 AND deleted_at IS NULL AND status <> 'complete'
		AND title = $3 AND left(body, length($4)) = $4 ORDER BY id LIMIT 1`, l.Owner, *by, l.Title, l.Lead).Scan(&id)
	switch {
	case err == nil:
		return id, true, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return 0, false, err
	}
	// The same task, dismissed by its owner: refused, never filed again.
	var dismissed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notes WHERE owner_id = $1 AND created_by = $2 AND deleted_at IS NOT NULL
		AND title = $3 AND left(body, length($4)) = $4)`, l.Owner, *by, l.Title, l.Lead).Scan(&dismissed); err != nil {
		return 0, false, err
	}
	if dismissed {
		return 0, false, ErrOfficerTaskDismissed
	}
	var day, open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE created_at > now() - interval '24 hours'),
			count(*) FILTER (WHERE deleted_at IS NULL AND status <> 'complete')
		FROM notes WHERE owner_id = $1 AND created_by = $2`, l.Owner, *by).Scan(&day, &open); err != nil {
		return 0, false, err
	}
	switch {
	case day >= MaxOfficerTasksPerDay:
		return 0, false, ErrOfficerTaskDailyCap
	case open >= MaxOpenOfficerTasks:
		return 0, false, ErrOfficerTaskOpenCap
	}
	return 0, false, nil
}

// Record checks that task id, just filed, is the officer's (its owner's and
// marked with its created_by): the officer's tasks are found through the
// task row itself, so there is nothing else to write.
func (l OfficerTaskLedger) Record(ctx context.Context, tx pgx.Tx, id int64) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notes WHERE id = $1 AND owner_id = $2 AND created_by = $3)`,
		id, l.Owner, notes.CreatedByOfficerPrefix+l.Officer).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("builtin: an officer task must be its officer's owner's, marked as the officer's")
	}
	return nil
}

// OfficerTaskIDs is the officer's own tasks — every live (not dismissed)
// task of owner's that officer filed — newest first: THE officer task scope
// (internal/api taskScopeOf). Read under ctx's principal.
func (s *Store) OfficerTaskIDs(ctx context.Context, owner int64, officer string) ([]int64, error) {
	by := notes.CreatedByOfficer(officer)
	if by == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM notes WHERE owner_id = $1 AND created_by = $2 AND deleted_at IS NULL ORDER BY id DESC`, owner, *by)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DismissedTask is one of an officer's own tasks that its owner dismissed:
// what task_get still reads of it (read only).
type DismissedTask struct {
	ID                  int64
	Title, Body, Status string
}

// OfficerDismissedTask is task id when it is one officer filed for owner and
// owner dismissed it (ok false otherwise: a live task, another's, a missing
// one). Read under ctx's principal.
func (s *Store) OfficerDismissedTask(ctx context.Context, owner int64, officer string, id int64) (DismissedTask, bool, error) {
	by := notes.CreatedByOfficer(officer)
	if by == nil {
		return DismissedTask{}, false, nil
	}
	var d DismissedTask
	err := s.pool.QueryRow(ctx, `SELECT id, title, body, status FROM notes WHERE id = $1 AND owner_id = $2 AND created_by = $3 AND deleted_at IS NOT NULL`,
		id, owner, *by).Scan(&d.ID, &d.Title, &d.Body, &d.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return DismissedTask{}, false, nil
	}
	if err != nil {
		return DismissedTask{}, false, err
	}
	return d, true, nil
}

// TaskDoneSubject is the subject of the task.done item of ONE finish of task
// id: the task, and the moment it moved into its finished state (its
// updated_at as the completing write left it, or its deleted_at). One finish
// is one subject, so a repeat of the same finish queues nothing more, and a
// later finish — the task re-opened and finished again — is a new one.
func TaskDoneSubject(id int64, finishedAt time.Time) string {
	return "task:" + strconv.FormatInt(id, 10) + "@" + strconv.FormatInt(finishedAt.UTC().UnixMicro(), 10)
}

// TaskDismissedAt is when task id of owner's was dismissed (its deleted_at),
// ok false while it is not: the moment its dismissal finished it. Read under
// ctx's principal.
func (s *Store) TaskDismissedAt(ctx context.Context, owner, id int64) (time.Time, bool, error) {
	var at *time.Time
	err := s.pool.QueryRow(ctx, `SELECT deleted_at FROM notes WHERE id = $1 AND owner_id = $2`, id, owner).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && at == nil) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return *at, true, nil
}

// TaskDoneAttachment is one file on a finished task, as the task.done item
// names it (its bytes are the task's: officer_post_draft takes an image's id).
type TaskDoneAttachment struct {
	ID          int64  `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

// TaskDone is the task.done item's payload: which task, how it finished, the
// item it was filed for (0: not known) and its files. No task text: the
// officer reads the task with task_get.
type TaskDone struct {
	TaskID      int64                `json:"task_id"`
	Outcome     string               `json:"outcome"`
	FromItem    int64                `json:"from_item,omitempty"`
	Attachments []TaskDoneAttachment `json:"attachments"`
}

// EnqueueTaskDone queues officer the task.done item of ONE finish of its task
// d.TaskID — its move into a finished state at finishedAt — once per finish
// (EnqueueOnce on TaskDoneSubject): the same finish seen twice queues one
// item; the task re-opened and finished again queues another. created false
// when that finish already queued one, or the officer is not defined
// (deleted).
func (s *Store) EnqueueTaskDone(ctx context.Context, owner int64, officer string, d TaskDone, finishedAt, now time.Time) (int64, bool, error) {
	if d.Attachments == nil {
		d.Attachments = []TaskDoneAttachment{}
	}
	payload, err := json.Marshal(d)
	if err != nil {
		return 0, false, err
	}
	return s.EnqueueOnce(ctx, owner, NewItem{Officer: officer, Kind: TaskDoneKind, SubjectKey: TaskDoneSubject(d.TaskID, finishedAt), Payload: payload}, now)
}
