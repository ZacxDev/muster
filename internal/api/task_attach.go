package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/askattach"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// ADDING A FILE TO A TASK THAT EXISTS (docs/tasks.md "Files on a task").
//
// Until this, only the create form wrote a task's files, so a task an officer
// filed for "four terminal captures" could never carry them. Two doors now
// add one, both into the task's own attachments (note_attachments, stored as
// the create form stores them) through ONE writer (addTaskFiles):
//
//	POST /tasks/{id}/attachments   the owner's "Add file" on the task's page
//	   (a signed-in session, same-origin, the task's operator: the create
//	   form's caps — maxAttachmentBytes a file)
//	POST /api/tasks/{id}/attachments   the SAME door for the owner's own
//	   personal API token (mst_…; `muster task attach`), so a session doing
//	   the work of an officer's task can deliver its files with no browser:
//	   the same body reader and checks (readTaskFiles) and the same writer,
//	   answered in JSON. Only the token's owner's own task (a personal
//	   token carries no team memberships, authz teamVias, so a team's task
//	   is not found to it); every other credential — the shared hook token, an agent's,
//	   a plugin's, a device's — is refused (requirePersonalTokenOnlySaying).
//	task_attach{id, attachment_ids? | attachments?}   an agent, on the ONE task
//	   it was started for (taskAttachScope): a dispatched agent's NoteID, or a
//	   host-dispatched session's running dispatch's task — never the chief's
//	   board, an officer's tasks or a session's own created ones.
//
// HOW AN AGENT'S BYTES TRAVEL. muster cannot read an agent's disk, so the
// file goes into muster's ONE upload store first, exactly as an ask's file
// does (ask_media.go): a pod runs `ccd ask-attach <path>` (POST
// /agent/ask-attachments) and passes the printed id in attachment_ids; a
// mirrored session names paths in `attachments` and its host uploads them
// and forwards the ids (internal/mirrorhost mcpproxy_attach.go). task_attach
// then reads each upload under the caller's principal (its owner's, by
// row-level security), checks it as an ask's file is checked (not revoked,
// askattach.Allowed, askattach.MaxBytes = 10 MiB), and copies its bytes onto
// the task. At most askattach.MaxCount a call, and maxTaskAttachments on a
// task, counted under the task row's lock (addTaskFiles). The owner's door is
// not capped (addTaskFiles says why). Every agent attach is audited
// (task.attach).
// ---------------------------------------------------------------------------

const taskAttachTool = "task_attach"

// maxTaskAttachments bounds the files on one task an agent may add to.
const maxTaskAttachments = 20

// taskAttachAuditAction is the audit_log action of an agent's attach.
const taskAttachAuditAction = "task.attach"

// taskFile is one file to add to a task.
type taskFile struct {
	Name, ContentType string
	Data              []byte
}

// addTaskFiles is THE writer of a task's added files: each onto task id, as
// ctx's principal, in order; the task changed broadcast once. It answers the
// stored attachments. max > 0 caps the task's files (an agent's door): each
// insert counts and adds under the task row's lock
// (notes.Store.AddAttachmentCapped), so concurrent calls cannot race past it
// (notes.ErrTooManyAttachments). 0 is the owner's door, uncapped as the
// create form is: the owner adds to their own board, and nothing removes a
// file, so a cap there would lock them out of their own task.
func (s *Server) addTaskFiles(ctx context.Context, id int64, files []taskFile, max int) ([]notes.Attachment, error) {
	var out []notes.Attachment
	for _, f := range files {
		in := notes.Attachment{Filename: f.Name, ContentType: f.ContentType, SizeBytes: int64(len(f.Data)), Data: f.Data}
		var a notes.Attachment
		var err error
		if max > 0 {
			a, err = s.ext.Notes.AddAttachmentCapped(ctx, id, in, max)
		} else {
			a, err = s.ext.Notes.AddAttachment(ctx, id, in)
		}
		if err != nil {
			return out, err
		}
		out = append(out, a)
	}
	if len(out) > 0 {
		s.broadcast(ctx, EventTaskChanged, strconv.FormatInt(id, 10))
	}
	return out, nil
}

// taskFileType is the type Add file stores for a file the browser labelled
// label: the uploader's label, as given (the create form's rule) — it never
// decides how the bytes are served (handleNoteAttachment sniffs). But a
// browser that does not know a file's type labels it octet-stream (or not at
// all), and the task card decides from this stored type whether a file is an
// image or a PDF the viewer draws (ui noteAttachments); so a generic label is
// replaced by the sniffed type when the bytes are a raster image or a PDF —
// the types muster serves as exactly that — and stays octet-stream otherwise.
func taskFileType(label string, data []byte) string {
	if t := uploads.MediaType(label); t != "" && t != "application/octet-stream" {
		return label
	}
	if t := uploads.Sniff(data); uploads.InlineImage(t) || uploads.PDF(t) {
		return t
	}
	return "application/octet-stream"
}

// handleTaskAttachmentAdd is POST /tasks/{id}/attachments: the owner's "Add
// file" on a task's page (multipart, one or more `file` parts). The create
// form's caps: a file over maxAttachmentBytes refuses the WHOLE request in
// plain text before anything is stored (the create form's rule, so nothing
// is silently dropped). A task the caller cannot see is 404 (requireTaskRole
// passes it through). Answers the task's card, refreshed.
func (s *Server) handleTaskAttachmentAdd(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	// The task first: one the caller cannot see is 404 before a byte of the
	// body is read.
	ctx := r.Context()
	if _, err := s.ext.Notes.Get(ctx, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("notes: attach to %d: read the task: %v", id, err)
		http.Error(w, "could not load the task", http.StatusInternalServerError)
		return
	}
	files, status, why := readTaskFiles(w, r)
	if why != "" {
		http.Error(w, why, status)
		return
	}
	if _, err := s.addTaskFiles(ctx, id, files, 0); err != nil {
		s.logger.Printf("notes: attach to %d: %v", id, err)
		http.Error(w, "the file could not be added", http.StatusInternalServerError)
		return
	}
	n, err := s.ext.Notes.Get(ctx, id)
	if err != nil {
		http.Error(w, "could not load the task", http.StatusInternalServerError)
		return
	}
	s.renderNoteCard(w, r, n)
}

// taskAttachToolDef is task_attach's definition.
func taskAttachToolDef(files bool) agents.ToolDef {
	props := map[string]any{
		"id": intProp("The id of the task you were started for.", 1, 1<<53),
		"attachment_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": askattach.MaxCount,
			"description": "Ids of files you uploaded, when your instructions say how to upload one (`ccd ask-attach <path>` prints the id)."},
		"attachments": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": askattach.MaxCount,
			"description": "Paths of files in your working directory, when your instructions say your host uploads them."},
	}
	if !files {
		delete(props, "attachment_ids")
		delete(props, "attachments")
	}
	return agents.ToolDef{Type: "function", Name: taskAttachTool,
		Description: "Add files — a screenshot, a terminal capture, a log, a PDF — to the task you were started for, where your owner (and whoever filed it) " +
			"sees them. Only that task. At most " + strconv.Itoa(askattach.MaxCount) + " a call, " + strconv.FormatInt(askattach.MaxBytes>>20, 10) +
			" MiB each: PNG, JPEG, GIF, WebP, PDF, text, XML/SVG or ZIP.",
		Parameters: objSchema(props, "id")}
}

// taskAttachScope is the ONE task caller c may add files to: a dispatched
// agent's own task (its NoteID), or a host-dispatched session's running
// dispatch's task; 0 for every other caller (the chief, an officer, a
// session's own created tasks).
func (s *Server) taskAttachScope(ctx context.Context, c toolCaller) int64 {
	if c.agent != nil {
		if c.agent.NoteID != nil {
			return *c.agent.NoteID
		}
		return 0
	}
	if c.asker.MirrorSession == "" {
		return 0
	}
	// A host dispatch records its session's bare id (mirror.SessionIDOf), as
	// taskScopeOf reads it.
	h, err := s.callerHostDispatch(ctx, c.asker.MirrorHost, mirror.SessionIDOf(c.asker.MirrorSession), c.mirrorWindow)
	if err != nil || h.Status != plugins.HostDispatchRunning || h.TaskID <= 0 {
		return 0
	}
	return h.TaskID
}

// toolTaskAttach is task_attach for caller c.
func (s *Server) toolTaskAttach(ctx context.Context, c toolCaller, arguments string) string {
	var in struct {
		ID            int64    `json:"id"`
		AttachmentIDs []string `json:"attachment_ids"`
		Attachments   []string `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil || in.ID <= 0 {
		return toolErr("arguments are {id, attachment_ids?}: id the task you were started for")
	}
	if own := s.taskAttachScope(ctx, c); own == 0 || own != in.ID {
		return noSuchTask(in.ID)
	}
	if len(in.Attachments) > 0 {
		// Paths reaching muster itself: it cannot read the caller's files.
		return toolErr("%s", s.askPathsRefusal(c))
	}
	if len(in.AttachmentIDs) == 0 {
		return toolErr("attachment_ids is required: upload each file first (your instructions say how) and pass the ids")
	}
	if why := s.askUploadsOff(); why != "" {
		return toolErr("%s", why)
	}
	if len(in.AttachmentIDs) > askattach.MaxCount {
		return toolErr("at most %d files a call", askattach.MaxCount)
	}
	have, err := s.ext.Notes.ListAttachments(ctx, in.ID)
	if err != nil {
		return s.taskErr(in.ID, err, "read")
	}
	if len(have)+len(in.AttachmentIDs) > maxTaskAttachments {
		return toolErr("task %d already has %d files; a task holds at most %d", in.ID, len(have), maxTaskAttachments)
	}
	var files []taskFile
	for _, id := range in.AttachmentIDs {
		id = strings.TrimSpace(id)
		u, err := s.ext.Uploads.Store.Get(ctx, id)
		switch {
		case errors.Is(err, uploads.ErrNotFound), err == nil && u.Revoked():
			return toolErr("no such upload to attach: %q (attach only files you uploaded)", id)
		case err != nil:
			s.logger.Printf("tasks tool: attach: read upload %s: %v", loggedID(id), err)
			return toolErr("the files could not be read; try again")
		case !askattach.Allowed(u.ContentType):
			return toolErr("%s", askattach.Refused(strconv.Quote(id), u.ContentType))
		case u.Size > askattach.MaxBytes || u.Size > maxAttachmentBytes:
			return toolErr("%s", askattach.ErrTooLarge.Error())
		}
		body, _, err := s.ext.Uploads.Objects.Get(ctx, u.ObjectKey)
		if err != nil {
			s.logger.Printf("tasks tool: attach: object %s: %v", loggedID(id), err)
			return toolErr("the files could not be read; try again")
		}
		data, err := io.ReadAll(io.LimitReader(body, maxAttachmentBytes+1))
		body.Close()
		if err != nil || int64(len(data)) != u.Size {
			return toolErr("the files could not be read; try again")
		}
		files = append(files, taskFile{Name: uploads.SafeName(u.Filename), ContentType: u.ContentType, Data: data})
	}
	got, err := s.addTaskFiles(ctx, in.ID, files, maxTaskAttachments)
	if errors.Is(err, notes.ErrTooManyAttachments) {
		// Raced past the early count by another call: what it added stays.
		if len(got) > 0 {
			s.auditTaskAttach(ctx, c, in.ID, got)
		}
		return toolErr("task %d holds %d files, the most a task takes from agents: %d of yours were added", in.ID, maxTaskAttachments, len(got))
	}
	if err != nil {
		return s.taskErr(in.ID, err, "attach to")
	}
	s.auditTaskAttach(ctx, c, in.ID, got)
	ids := make([]int64, 0, len(got))
	for _, a := range got {
		ids = append(ids, a.ID)
	}
	return toolJSON(map[string]any{"task_id": in.ID, "attachment_ids": ids, "note": "added to the task: your owner sees them there."})
}

// auditTaskAttach writes the audit_log row of caller c adding files to task
// id, as the caller's owner. A failed write is logged at ERROR, never silent.
func (s *Server) auditTaskAttach(ctx context.Context, c toolCaller, id int64, got []notes.Attachment) {
	au, ok := s.ext.Users.(personalAuditor)
	p, signed := authz.From(ctx)
	if !ok || !signed {
		s.logger.Printf("ERROR audit: %s task:%d: no audit store", taskAttachAuditAction, id)
		return
	}
	names := make([]string, 0, len(got))
	for _, a := range got {
		names = append(names, a.Filename)
	}
	detail := map[string]any{"by": c.author(), "files": names}
	if err := au.Audit(ctx, users.Actor{UserID: p.UserID, Via: p.Via}, taskAttachAuditAction, "task:"+strconv.FormatInt(id, 10), detail); err != nil {
		s.logger.Printf("ERROR audit: %s task:%d: %v", taskAttachAuditAction, id, err)
	}
}

// readTaskFiles is THE reader and check of a request adding files to a task
// (multipart, one or more `file` parts), shared by both owner doors (Add file
// in the browser, and the owner's token): the create form's caps — at most
// askattach.MaxCount files, none empty, none over maxAttachmentBytes, which
// refuses the WHOLE request before anything is stored — and each file's
// stored type and name (taskFileType, uploads.SafeName). It answers the files,
// or the status and plain words of a refusal (why non-empty).
func readTaskFiles(w http.ResponseWriter, r *http.Request) (files []taskFile, status int, why string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAttachmentBytes*int64(askattach.MaxCount)+1<<20)
	if err := r.ParseMultipartForm(maxAttachmentBytes); err != nil {
		return nil, http.StatusBadRequest, fmt.Sprintf("the file could not be read: each file is at most %d MiB, and at most %d at once", maxAttachmentBytes>>20, askattach.MaxCount)
	}
	heads := r.MultipartForm.File["file"]
	if len(heads) == 0 {
		return nil, http.StatusBadRequest, "choose a file to add"
	}
	if len(heads) > askattach.MaxCount {
		return nil, http.StatusBadRequest, fmt.Sprintf("add at most %d files at once", askattach.MaxCount)
	}
	for _, fh := range heads {
		if fh.Size == 0 {
			return nil, http.StatusBadRequest, fmt.Sprintf("%q is empty: nothing was added", fh.Filename)
		}
		if fh.Size > maxAttachmentBytes {
			return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("%q is %.1f MiB, over the %d MiB limit for a single file. Nothing was added.",
				fh.Filename, float64(fh.Size)/(1<<20), maxAttachmentBytes>>20)
		}
		f, err := fh.Open()
		if err != nil {
			return nil, http.StatusBadRequest, "the file could not be read"
		}
		data, err := io.ReadAll(io.LimitReader(f, maxAttachmentBytes))
		f.Close()
		if err != nil {
			return nil, http.StatusBadRequest, "the file could not be read"
		}
		ct := taskFileType(fh.Header.Get("Content-Type"), data)
		// The name as it is shown, reaches an officer's task.done item and an
		// agent's shell: SafeName's characters, at most 80 of them.
		files = append(files, taskFile{Name: uploads.SafeName(fh.Filename), ContentType: ct, Data: data})
	}
	return files, 0, ""
}

// TaskAttachNeedsPersonalToken is POST /api/tasks/{id}/attachments' refusal of
// any credential but a personal API token: 403 for another bearer, 401 for
// none (a session cookie included — the browser's door is POST
// /tasks/{id}/attachments).
const TaskAttachNeedsPersonalToken = "adding a file to a task over the API takes your own personal API token (mst_…, minted at " +
	accountTokensPath + "); the shared hook token and agent, plugin, device and session credentials are refused (an agent adds files " +
	"to its own task with task_attach)"

// requirePersonalTokenToAttach is requirePersonalTokenOnly's door, refusing
// in this route's own words.
func (s *Server) requirePersonalTokenToAttach(next http.HandlerFunc) http.HandlerFunc {
	return s.requirePersonalTokenOnlySaying(TaskAttachNeedsPersonalToken, next)
}

// handleAPITaskAttachmentAdd is POST /api/tasks/{id}/attachments: the owner's
// Add file for their own personal token (`muster task attach`). The browser
// door's reader and checks (readTaskFiles) and writer (addTaskFiles, uncapped
// as the owner's door is), answered in JSON: the task and each stored file
// with its media ref (task-<task>/<attachment>, usable in an officer's post
// draft). A task the token's owner cannot see is 404, as on the browser door.
func (s *Server) handleAPITaskAttachmentAdd(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad id"})
		return
	}
	ctx := r.Context()
	if _, err := s.ext.Notes.Get(ctx, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such task"})
			return
		}
		s.logger.Printf("notes: attach to %d over the API: read the task: %v", id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not load the task"})
		return
	}
	files, status, why := readTaskFiles(w, r)
	if why != "" {
		s.writeJSON(w, status, map[string]any{"error": why})
		return
	}
	stored, err := s.addTaskFiles(ctx, id, files, 0)
	if err != nil {
		s.logger.Printf("notes: attach to %d over the API: %v", id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the file could not be added"})
		return
	}
	out := make([]map[string]any, 0, len(stored))
	for _, a := range stored {
		out = append(out, map[string]any{"id": a.ID, "filename": a.Filename, "content_type": a.ContentType, "size_bytes": a.SizeBytes,
			"media_ref": plugins.TaskMediaRef(id, a.ID)})
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"task_id": id, "attachments": out})
}
