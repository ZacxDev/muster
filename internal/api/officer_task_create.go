package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// A BUILTIN OFFICER'S OWN TASKS (internal/officers/builtin tasks.go; docs/
// officers-builtin.md "When it needs a person or a shell").
//
//	officer_task_create{item_id, title, body}   file a task on the officer's
//	                                            owner's board
//	tasks_list / task_get / task_comment         the officer's OWN tasks: the
//	                                            ones it filed (taskScopeOf)
//
// An officer has no shell, host or browser. When its work needs something
// only a person, or a machine with a shell, can do, it files a task instead
// of escalating that it cannot, every day, to the same owner.
//
// 🔴 THE OFFICER IS THE ONE dispatchOfficerTool BOUND THE CALLER TO, never an
// argument (naming another officer is refused there). The task is filed AS
// THE OFFICER'S OWNER (officerPrincipal), on their board, marked as the
// officer's (notes.CreatedByOfficer): that mark, with the task's owner, is
// the ONE record of which officer filed it, and the officer's task scope —
// what tasks_list, task_get, task_comment and task_set_status let it touch —
// is exactly the tasks that carry it (officerTaskScope). No officer reads or
// comments on a task it did not file, and none sets a task complete
// (agentStatusRefusal, unchanged).
//
// 🔴 BOUNDED BY THE LEDGER (builtin.OfficerTaskLedger): per officer, at most
// officers.MaxOfficerTasksPerDay filed in 24 hours and
// officers.MaxOpenOfficerTasks open, and an identical open task is answered
// instead of a second one — all under one advisory lock per officer.
//
// 🔴 WOKEN WHEN IT IS FINISHED (officerTaskFinished): the task's status
// moving to complete (setNoteStatus, every writer) or its dismissal
// (dismissTask: the board's Dismiss and the API's DELETE) queues the
// officer ONE task.done item per finish (builtin.EnqueueTaskDone, keyed on the
// moment it finished): re-opened and finished again, it wakes the officer
// again; the same finish seen twice never queues two. Dismissing a task that
// is already complete is no new finish. A merge's loser, retired to complete
// by the merge (writerTaskMerge), finishes as outcome "merged", not
// "complete": the work goes on in the task it was merged into.
// Not ready_for_review: that is an agent saying its work is done, which its
// owner may still send back; a task the owner has not finished is not done.
// ---------------------------------------------------------------------------

// officerTaskCreateToolDef is officer_task_create's definition.
func officerTaskCreateToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: officers.ToolTaskCreate,
		Description: "File a TASK on your owner's board in muster: something your work needs that you cannot do yourself — something only a person can do, " +
			"or only a machine with a shell (a terminal capture, a command run on a host, a screenshot). Use it INSTEAD of escalating that you cannot do something. " +
			"The task is marked as yours, links the item you are working, and your owner is told. You can then list, read and comment on your own tasks " +
			"(tasks_list, task_get, task_comment) — never anyone else's — and only your owner marks one complete. Each time one is completed or dismissed, muster " +
			"queues you a " + officers.TaskDoneKind + " item with the task's id, how it finished and its files. An identical task you filed that is still open is " +
			"answered instead of a second one. At most " + strconv.Itoa(officers.MaxOfficerTasksPerDay) + " a day and " +
			strconv.Itoa(officers.MaxOpenOfficerTasks) + " open.",
		Parameters: objSchema(map[string]any{
			"item_id": strProp("The id of the item you are working that needs this, as officer_items or officer_brief returned it."),
			"title": map[string]any{"type": "string", "maxLength": builtin.MaxOfficerTaskTitleRunes,
				"description": "What you need done, in a few plain words, on one line (\"Take four terminal captures of the recall command\")."},
			"body": map[string]any{"type": "string",
				"description": "For a person who has not read your item: exactly what to do, step by step, and why it unblocks your work. Plain words, at most " +
					strconv.Itoa(builtin.MaxOfficerTaskBodyBytes) + " bytes."},
		}, "item_id", "title", "body")}
}

// officerTasksOn reports whether officers can file tasks here: muster's
// tasks store and the built-in officer store.
func (s *Server) officerTasksOn() bool { return s.ext.Notes != nil && s.officerStore != nil }

// isOfficerTaskTool reports whether name is one of the officer tools that
// need officerTasksOn: officer_task_create and officer_task_handoff.
func isOfficerTaskTool(name string) bool {
	return name == officers.ToolTaskCreate || name == officers.ToolTaskHandoff
}

// officerTaskFooterLead begins the line muster appends to an officer task's
// body (officerTaskBody): what the dedupe compares the body up to.
const officerTaskFooterLead = "\n\n---\nFiled by "

// officerTaskItemRE reads the item an officer task was filed for back out of
// the footer muster wrote (officerTaskBody).
var officerTaskItemRE = regexp.MustCompile(`for its item (\d+)\b`)

// officerTaskBody is the task body officer o files for item: its own words,
// then muster's footer naming the officer in words, the item and a link to
// the officer's page.
func officerTaskBody(o officers.Officer, team bool, body string, item int64, kind string) string {
	page := officersPagePath + "/" + url.PathEscape(o.ID)
	if team {
		page += "?owner=" + strconv.FormatInt(o.Owner, 10)
	}
	what := strings.ToLower(officers.ItemKindWords(kind))
	return body + officerTaskFooterLead + fmt.Sprintf("%s for its item %d (%s). [Open the officer](%s)", ui.OfficerSourceName(o.ID), item, what, page)
}

// officerTaskItem is the item an officer task names in muster's footer, or 0
// (a body edited since, or not an officer's).
func officerTaskItem(body string) int64 {
	i := strings.LastIndex(body, officerTaskFooterLead)
	if i < 0 {
		return 0
	}
	m := officerTaskItemRE.FindStringSubmatch(body[i:])
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	return n
}

// officerTaskAuditAction is the audit_log action of an officer's filed task.
const officerTaskAuditAction = "officer.task.filed"

// officerTaskCreate is officer_task_create for instance a of builtin officer
// o (dispatchOfficerTool has bound a to o).
func (s *Server) officerTaskCreate(ctx context.Context, a agents.Agent, o officers.Officer, arguments string) string {
	if !o.IsBuiltin() || !s.officerTasksOn() {
		return toolErr("%s is not one of officer %s's tools: it needs muster's tasks and built-in officer stores", officers.ToolTaskCreate, o.ID)
	}
	var in struct {
		ItemID officers.ItemID `json:"item_id"`
		Title  string          `json:"title"`
		Body   string          `json:"body"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil {
		return toolErr("arguments are {item_id, title, body}")
	}
	title, body := strings.TrimSpace(in.Title), strings.TrimSpace(in.Body)
	if why := builtin.OfficerTaskRefusal(title, body); why != "" {
		return toolErr("%s", why)
	}
	octx := s.officerPrincipal(ctx, o.Owner)
	// 🔴 THE ITEM IS ONE OF THIS OFFICER'S: another officer's, another
	// owner's and a missing one read the same.
	item, err := strconv.ParseInt(strings.TrimSpace(string(in.ItemID)), 10, 64)
	var line builtin.ItemLine
	if err == nil && item > 0 {
		line, err = s.officerStore.ItemLineOf(octx, o.Owner, item)
	}
	if err != nil || item <= 0 || line.Officer != o.ID {
		return toolErr("item_id %s is not one of your items: give the id of the item you are working", strings.TrimSpace(string(in.ItemID)))
	}
	task := taskCreateInput{Title: title, Body: officerTaskBody(o, s.officerOwnerIsTeam(octx, o.Owner), body, item, line.Kind), Source: "api",
		CreatedBy: notes.CreatedByOfficer(o.ID)}
	want, err := s.taskWant(octx, task)
	if err != nil {
		s.logger.Printf("officers: %s %s: %v", a.Name, officers.ToolTaskCreate, err)
		return toolErr("the task could not be filed")
	}
	ledger := builtin.OfficerTaskLedger{Owner: o.Owner, Officer: o.ID, Title: want.Title, Lead: body + officerTaskFooterLead}
	n, created, _, err := s.fileTask(octx, task, want, nil, func(want notes.Note) (notes.Note, bool, bool, error) {
		n, _, created, commented, err := s.ext.Notes.FileOnceByLedger(octx, ledger, &want, nil)
		return n, created, commented, err
	})
	switch {
	case err == nil:
	case errors.Is(err, builtin.ErrOfficerTaskDailyCap):
		return toolErr("you have filed %d tasks in the last 24 hours, the most allowed: escalate the item instead, or wait", officers.MaxOfficerTasksPerDay)
	case errors.Is(err, builtin.ErrOfficerTaskDismissed):
		return toolErr("your owner dismissed this same task: they do not want it done. Do not file it again")
	case errors.Is(err, builtin.ErrOfficerTaskOpenCap):
		return toolErr("you have %d tasks still open, the most allowed: wait for your owner to finish one (tasks_list shows them)", officers.MaxOpenOfficerTasks)
	default:
		s.logger.Printf("officers: %s %s: %v", a.Name, officers.ToolTaskCreate, err)
		return toolErr("the task could not be filed")
	}
	if !created {
		return toolJSON(map[string]any{"task_id": n.ID, "created": false, "status": n.Status,
			"note": "you already filed this task and it is still open: this is that task. Do not file it again; comment on it with task_comment if you have more to say."})
	}
	s.auditOfficerTask(octx, a, o, n, item)
	s.logger.Printf("officers: %s filed task %d for item %d", a.Name, n.ID, item)
	return toolJSON(map[string]any{"task_id": n.ID, "created": true, "status": n.Status,
		"note": "filed on your owner's board, marked as yours; your owner is told. Only they mark it complete. When it is complete or dismissed, muster queues you a " +
			officers.TaskDoneKind + " item for it: until then, do not file it again."})
}

// auditOfficerTask writes the audit_log row of officer o's instance a filing
// task n for item: the owner's row (as officerPrincipal acts), naming the
// officer and the instance. A failed write is logged at ERROR, never silent.
func (s *Server) auditOfficerTask(ctx context.Context, a agents.Agent, o officers.Officer, n notes.Note, item int64) {
	au, ok := s.ext.Users.(personalAuditor)
	p, signed := authz.From(ctx)
	if !ok || !signed {
		s.logger.Printf("ERROR audit: %s task:%d of officer %s: no audit store", officerTaskAuditAction, n.ID, o.ID)
		return
	}
	detail := map[string]any{"officer": o.ID, "instance": a.Name, "item": item, "title": n.Title}
	if err := au.Audit(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, officerTaskAuditAction, "task:"+strconv.FormatInt(n.ID, 10), detail); err != nil {
		s.logger.Printf("ERROR audit: %s task:%d of officer %s: %v", officerTaskAuditAction, n.ID, o.ID, err)
	}
}

// officerTaskScope is officer o's OWN tasks: the tasks of its owner's that
// it filed (builtin.Store OfficerTaskIDs) — THE officer task scope
// taskScopeOf answers an officer instance. Read as o's owner.
func (s *Server) officerTaskScope(ctx context.Context, o officers.Officer) (taskScope, error) {
	sc := taskScope{ids: map[int64]bool{}}
	if !o.IsBuiltin() || !s.officerTasksOn() {
		return sc, nil
	}
	ids, err := s.officerStore.OfficerTaskIDs(s.officerPrincipal(ctx, o.Owner), o.Owner, o.ID)
	if err != nil {
		return sc, err
	}
	for _, id := range ids {
		sc.ids[id] = true
	}
	return sc, nil
}

// safeContentLabel is a stored content-type label (the uploader's, stored as
// given) as an officer's item carries it: a media type's own characters
// ([a-z0-9.+/-], lower-cased), at most 100, "application/octet-stream" when
// nothing is left.
func safeContentLabel(ct string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(ct) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || strings.ContainsRune(".+/-", r) {
			b.WriteRune(r)
		}
		if b.Len() >= 100 {
			break
		}
	}
	if b.Len() == 0 {
		return "application/octet-stream"
	}
	return b.String()
}

// officerDismissedTaskNote leads task_get's answer for an officer's own
// dismissed task.
const officerDismissedTaskNote = "Your owner DISMISSED this task (read only): they do not want it done. Do not file it again.\n"

// officerDismissedTaskRead is task_get's answer for caller c's officer's OWN
// task id that its owner dismissed — read only, the task's own words through
// the one read rule (taskToolText) — or ok false (not an officer, not its
// task, not dismissed). Read as the officer's owner.
func (s *Server) officerDismissedTaskRead(ctx context.Context, c toolCaller, id int64) (string, bool) {
	if c.agent == nil || s.officerStore == nil || id <= 0 {
		return "", false
	}
	o, _, ok := s.officerOf(*c.agent)
	if !ok || !o.IsBuiltin() {
		return "", false
	}
	d, ok, err := s.officerStore.OfficerDismissedTask(s.officerPrincipal(ctx, o.Owner), o.Owner, o.ID, id)
	if err != nil {
		s.logger.Printf("officers: %s: read its dismissed task %d: %v", o.ID, id, err)
		return "", false
	}
	if !ok {
		return "", false
	}
	n := notes.Note{ID: d.ID, Title: d.Title, Body: d.Body, Status: d.Status, CreatedBy: notes.CreatedByOfficer(o.ID)}
	return officerDismissedTaskNote + taskToolText(n), true
}

// officerTaskFinished queues the officer that filed task n (notes.OfficerOf)
// its task.done item, when n was filed by one: outcome is how it finished
// (builtin.TaskOutcomeComplete, TaskOutcomeDismissed), finishedAt the moment
// it did (the completing write's updated_at, the dismissal's deleted_at).
// Once per finish (builtin.EnqueueTaskDone); nothing for any other task. Read and written as
// the task's owner — the officer's — whoever finished it. Best-effort: a
// failure is logged, and never fails the status write or the dismissal.
func (s *Server) officerTaskFinished(ctx context.Context, n notes.Note, outcome string, finishedAt time.Time) {
	officer := notes.OfficerOf(n.CreatedBy)
	if officer == "" || s.officerStore == nil || s.ext.Notes == nil || n.OwnerID <= 0 {
		return
	}
	octx := s.officerPrincipal(context.WithoutCancel(ctx), n.OwnerID)
	// 🔴 NO TASK TEXT IN THE ITEM: ids, the outcome and file metadata only;
	// the officer reads the task itself with task_get, through the fence
	// (task_kickoff.go).
	d := builtin.TaskDone{TaskID: n.ID, Outcome: outcome, FromItem: officerTaskItem(n.Body)}
	if atts, err := s.ext.Notes.ListAttachments(octx, n.ID); err != nil {
		s.logger.Printf("officers: %s: task %d finished (%s): its files could not be read: %v", officer, n.ID, outcome, err)
	} else {
		for _, at := range atts {
			// 🔴 A FILE NAME IS SOMEONE'S TEXT reaching the officer: reduced to
			// SafeName's characters and length (a name from the create form,
			// or one stored before Add file cleaned it, included).
			d.Attachments = append(d.Attachments, builtin.TaskDoneAttachment{ID: at.ID, Filename: uploads.SafeName(at.Filename),
				ContentType: safeContentLabel(at.ContentType), Size: at.SizeBytes})
		}
	}
	id, created, err := s.officerStore.EnqueueTaskDone(octx, n.OwnerID, officer, d, finishedAt, s.officerNow())
	switch {
	case err != nil:
		s.logger.Printf("officers: %s: task %d finished (%s): queue its %s item: %v", officer, n.ID, outcome, officers.TaskDoneKind, err)
	case created:
		s.logger.Printf("officers: %s: task %d finished (%s): queued item %d", officer, n.ID, outcome, id)
	}
}
