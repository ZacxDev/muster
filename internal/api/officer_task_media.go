package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/uploads"
)

// ---------------------------------------------------------------------------
// A TASK'S FILES AS AN OFFICER'S POST MEDIA (internal/plugins task_media.go;
// docs/plugins.md "A task's images as media", docs/officers-builtin.md).
//
//	officer_post_draft{media: ["task-<task>/<attachment>"]}   an image or
//	   video attached to a task THIS officer filed (officer_task_create) —
//	   checked here before the draft is filed (officerTaskMediaRefusal)
//	GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}  its bytes, for
//	   the DRAFT'S OWN plugin to upload at the draft's check, as it uploads
//	   any medium (handlePluginTaskMedia)
//
// 🔴 ONE RULE, BOTH DOORS (officerTaskMedium): the task is the officer's — its
// owner's, marked as the officer's (notes.CreatedByOfficer), live — the
// attachment is that task's, and its bytes SNIFF as an allowed medium type
// (plugins.MediaTypes) within that type's cap. Another officer's task, the
// owner's own, another owner's, a dismissed task, a deleted attachment and a
// file that is not an image or a video are all refused.
//
// 🔴 NOTHING ABOUT APPROVAL CHANGES. The bytes reach the draft only through
// the plugin's ordinary upload at its check (UploadDraftMedia: hashed, typed,
// checked against the venue), and the owner approves the draft — body and
// every medium's SHA-256 — exactly as for any other.
// ---------------------------------------------------------------------------

// officerTaskMedium is attachment att of task task when it may be a medium of
// officer's drafts for owner (ctx reads as owner): the task is owner's, filed
// by officer and live; the attachment is that task's; its bytes sniff as an
// allowed medium type within its cap. why says what is wrong otherwise ("" on
// success); err is a store failure.
func (s *Server) officerTaskMedium(ctx context.Context, owner int64, officer string, task, att int64) (notes.Attachment, string, error) {
	ref := plugins.TaskMediaRef(task, att)
	notMine := "media " + ref + " is not a file on a task you filed (task-<task id>/<attachment id>, of a task that is still on the board)"
	n, err := s.ext.Notes.Get(ctx, task)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return notes.Attachment{}, notMine, nil
	case err != nil:
		return notes.Attachment{}, "", err
	case n.OwnerID != owner || notes.OfficerOf(n.CreatedBy) != officer:
		return notes.Attachment{}, notMine, nil
	}
	a, err := s.ext.Notes.GetAttachment(ctx, att)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return notes.Attachment{}, notMine, nil
	case err != nil:
		return notes.Attachment{}, "", err
	case a.NoteID != task:
		return notes.Attachment{}, notMine, nil
	}
	ctype := uploads.Sniff(a.Data)
	max, ok := plugins.MediaTypes[ctype]
	switch {
	case !ok:
		return notes.Attachment{}, "media " + ref + " is not an image or a video (PNG, JPEG, WebP or MP4); it is " + ctype, nil
	case int64(len(a.Data)) == 0 || int64(len(a.Data)) > max:
		return notes.Attachment{}, "media " + ref + " is over its type's size cap (" + strconv.FormatInt(max>>20, 10) + " MiB)", nil
	}
	a.ContentType, a.SizeBytes = ctype, int64(len(a.Data))
	return a, "", nil
}

// officerTaskMediaRefusal is why officer o may not name refs' task media refs
// in a draft, or "": every ref in a task media ref's angle
// (plugins.IsTaskMediaRef) must be well-formed and officerTaskMedium's. Any
// other ref is the plugin's to resolve, as before.
func (s *Server) officerTaskMediaRefusal(ctx context.Context, o officers.Officer, refs []string) string {
	for _, ref := range refs {
		if !plugins.IsTaskMediaRef(ref) {
			continue
		}
		task, att, ok := plugins.ParseTaskMediaRef(ref)
		if !ok || s.ext.Notes == nil {
			return "media " + ref + " is not a file on a task you filed (task-<task id>/<attachment id>)"
		}
		_, why, err := s.officerTaskMedium(ctx, o.Owner, o.ID, task, att)
		if err != nil {
			s.logger.Printf("officers: %s: task media %s: %v", o.ID, ref, err)
			return "media " + ref + " could not be checked just now: try again"
		}
		if why != "" {
			return why
		}
	}
	return ""
}

// taskMediaUploadRefusal is why plugin pluginID may not upload bytes whose
// SHA-256 is sum for media ref ref of its draft id, or "": "" for any ref
// that is not a task media ref (the plugin's own, unchanged); for one, the
// draft must be this plugin's outbound draft naming it, the file must still
// be officerTaskMedium's for the draft's officer and owner, and sum must be
// that file's own SHA-256.
func (s *Server) taskMediaUploadRefusal(ctx context.Context, pluginID, id int64, ref, sum string) string {
	if !plugins.IsTaskMediaRef(ref) {
		return ""
	}
	task, att, ok := plugins.ParseTaskMediaRef(ref)
	const not = "ref %s is not a file muster serves for this draft"
	if !ok || s.ext.Notes == nil {
		return fmt.Sprintf(not, ref)
	}
	d, err := s.ext.Plugins.Draft(ctx, id)
	if err != nil || d.PluginID == nil || *d.PluginID != pluginID || d.Officer == nil || !slices.Contains(d.MediaRefs, ref) {
		return fmt.Sprintf(not, ref)
	}
	a, why, err := s.officerTaskMedium(ctx, d.OwnerID, *d.Officer, task, att)
	if err != nil || why != "" {
		return fmt.Sprintf(not, ref)
	}
	have := sha256.Sum256(a.Data)
	if hex.EncodeToString(have[:]) != sum {
		return "the bytes for " + ref + " are not the task's file (its SHA-256 is " + hex.EncodeToString(have[:]) + "): upload exactly what " +
			plugins.TaskMediaPath(id, task, att) + " serves"
	}
	return ""
}

// withTaskMediaPaths keeps a checks listing's `path` only on a task media ref
// that is, NOW, a file officerTaskMedium serves for that draft's officer and
// owner — the rule the filing checked — and drops it on any other ref that
// merely parses as task-<n>/<m> (an older draft's ref of the plugin's own, or
// a file since removed): the plugin then resolves that ref as it always did.
func (s *Server) withTaskMediaPaths(ctx context.Context, list []plugins.AwaitingCheck) {
	for i := range list {
		var d *plugins.Draft
		for j := range list[i].Media {
			m := &list[i].Media[j]
			if m.Path == "" {
				continue
			}
			task, att, ok := plugins.ParseTaskMediaRef(m.Ref)
			if ok && d == nil && s.ext.Notes != nil {
				if got, err := s.ext.Plugins.Draft(ctx, list[i].DraftID); err == nil {
					d = &got
				}
			}
			keep := false
			if ok && d != nil && d.Officer != nil {
				_, why, err := s.officerTaskMedium(ctx, d.OwnerID, *d.Officer, task, att)
				keep = err == nil && why == ""
			}
			if !keep {
				m.Path = ""
			}
		}
	}
}

// taskMediaNotServed is the route's one 404 sentence: a draft of another
// plugin's, one that does not name the ref, and a file that may not be its
// medium all read the same.
const taskMediaNotServed = "no such task medium of a draft of this plugin's"

// handlePluginTaskMedia is GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}
// (CapDraftChecks): the bytes of task media ref task-<task>/<attachment> of
// outbound draft id, for the DRAFT'S OWN plugin to upload at its check
// (POST /plugin/v1/drafts/{id}/media, where muster hashes and types them
// again). READ-ONLY. Served only while the draft is pending or approved,
// names that ref among its media, and the file is still officerTaskMedium's
// for the draft's officer and owner; another plugin's draft, a draft that
// does not name the ref, and a file that no longer qualifies are 404; a
// draft that is neither pending nor approved is 409. Any other credential
// never reaches it (requirePluginToken).
func (s *Server) handlePluginTaskMedia(w http.ResponseWriter, r *http.Request) {
	id, err1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
	task, err2 := strconv.ParseInt(r.PathValue("task"), 10, 64)
	att, err3 := strconv.ParseInt(r.PathValue("attachment"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || id <= 0 || task <= 0 || att <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": taskMediaNotServed})
		return
	}
	if s.ext.Notes == nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "this server cannot serve task media"})
		return
	}
	ctx := r.Context()
	p := pluginFromContext(ctx)
	d, err := s.ext.Plugins.Draft(ctx, id)
	switch {
	case errors.Is(err, plugins.ErrNotFound) || errors.Is(err, pgx.ErrNoRows):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": taskMediaNotServed})
		return
	case err != nil:
		s.logger.Printf("plugins: plugin %d draft %d task medium: %v", p.ID, id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the medium could not be read"})
		return
	}
	ref := plugins.TaskMediaRef(task, att)
	if d.PluginID == nil || *d.PluginID != p.ID || !d.IsOutbound() || d.Officer == nil || !slices.Contains(d.MediaRefs, ref) {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": taskMediaNotServed})
		return
	}
	if d.Status != plugins.DraftPending && d.Status != plugins.DraftApproved {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "the medium is not served: the draft is " + string(d.Status)})
		return
	}
	a, why, err := s.officerTaskMedium(ctx, d.OwnerID, *d.Officer, task, att)
	switch {
	case err != nil:
		s.logger.Printf("plugins: draft %d task medium %s: %v", id, ref, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the medium could not be read"})
		return
	case why != "":
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": taskMediaNotServed})
		return
	}
	sum := sha256.Sum256(a.Data)
	w.Header().Set("Content-Type", a.ContentType)
	w.Header().Set(MediaSHA256Header, hex.EncodeToString(sum[:]))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(a.Data)
}
