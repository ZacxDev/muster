package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// DELETING A RETIRED OFFICER WITH ITS HISTORY (builtin.DeleteDefWithHistory).
//
// A retired officer — switched off, no runtime declared in the database, not
// named by MUSTER_OFFICERS (managedByDef) — has items, and a plain delete
// refuses an officer with items, so it stayed in its owner's list for good.
// Its page's Delete now offers "Delete, including its history": the def and
// every row that is only its (builtin's officerOwnRows says which tables, and
// which are kept), in one transaction.
//
// 🔴 IRREVERSIBLE, SO ONLY ITS OWNER (or a manager of its team), IN THEIR OWN
// BROWSER, ON A FRESH SIGN-IN: the page's form (POST /officers/{officer}/
// delete with with_history=1) passes requireOperatorWrite (a session, same
// origin), is checked again here by Via, and needs stepup.Admit — the same
// "Confirm it's you" as raising a daily limit. An access key, an agent's or
// an officer's token and the shared hook token never reach it: the admin
// API's DELETE …/defs/{officer}?with_history=true answers them 403 naming the
// page (a token is never a fresh sign-in, internal/stepup).
//
// It refuses, writing nothing: an officer MUSTER_OFFICERS names (remove it
// there first), one declared in the database (its own Delete takes its
// history), one still switched on, and one with an open, claimed or waiting
// item. A personal officer's delete is in audit_log in the same transaction;
// a team's, in its audit log (auditTeam).
// ---------------------------------------------------------------------------

// The form's fields: the marker that picks this delete, and the opt-in to
// delete its type (its instructions) too.
const (
	officerDeleteHistoryField = "with_history"
	officerDeleteTypeField    = "with_type"
)

// The refusals, named so the tests pin them whole.
const (
	OfficerHistoryDeleteStepUp = "Deleting an officer with its history needs a recent sign-in. Confirm it's you, then delete it again."
	OfficerHistoryDeleteEnv    = "This server's own settings (MUSTER_OFFICERS) still name this officer. Remove it from that setting and restart, then delete it here."
	OfficerHistoryDeleteOn     = "It is still switched on. Switch it off first, then delete it with its history."
	OfficerHistoryDeleteRuns   = "It is set up to run here, so its own Delete removes it with its history."
	OfficerHistoryDeleteOwner  = "Only its owner, or a manager of its team, deletes it."
	// OfficerHistoryDeleteOffPage is the admin API's answer to a token: the
	// delete needs a person's fresh sign-in, which a token never is.
	OfficerHistoryDeleteOffPage = "Deleting an officer with its history cannot be undone, so it needs you, recently signed in, in your browser: " +
		"open the officer's page in muster and use \"Delete, including its history\". An access key or a machine token cannot do it."
)

// OfficerHistoryDeleteStepUpWhy is the confirm dialog's sentence for it.
func OfficerHistoryDeleteStepUpWhy() string {
	return "Deleting an officer with its history needs a sign-in from the last " + stepup.WindowText() + "."
}

// officerHistoryDeleteLive is the refusal of an officer with n unfinished
// items.
func officerHistoryDeleteLive(n int) string {
	return "It still has " + countWords(n, "unfinished item", "unfinished items") + ", so it can't be deleted yet: finish or resolve them first."
}

// countWords is "1 thing" / "n things".
func countWords(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// historyDeleteAllowed reports whether ctx's principal may delete an officer
// of scope sc with its history: its owner, or a manager of its team, signed
// in through their own browser.
func historyDeleteAllowed(ctx context.Context, sc officerScope) bool {
	p, ok := authz.From(ctx)
	return ok && sc.Manage && p.Via == authz.ViaSession
}

// historyDeletable reports whether v is an officer the history delete is for:
// a def nothing runs (managedByDef) that is switched off.
func historyDeletable(v declaredOfficerView) bool {
	return v.ManagedBy == managedByDef && v.Paused != nil && *v.Paused
}

// officerHistoryDeleteHTML is the officer page's "Delete, including its
// history" for a retired officer (historyDeletable) its reader may delete,
// "" otherwise: what is erased, in plain words and with its count of past
// items, the name to type, the opt-in for its instructions, and a form marked
// data-step-up-form (the page draws the dialog). An officer with unfinished
// items says so instead of offering the form.
func (s *Server) officerHistoryDeleteHTML(ctx context.Context, sc officerScope, v declaredOfficerView, problem string) string {
	if s.officerStore == nil || !historyDeletable(v) || !historyDeleteAllowed(ctx, sc) {
		return ""
	}
	esc := html.EscapeString
	h, err := s.officerStore.HistoryOf(ctx, sc.Owner, v.ID)
	if err != nil {
		s.logger.Printf("officers: read %s's history to offer its delete: %v", v.ID, err)
		return ""
	}
	open := ""
	if problem == officerDeleteRefused || problem == OfficerHistoryDeleteStepUp {
		open = " open"
	}
	var b strings.Builder
	b.WriteString(`<details class="` + adminCard + `" id="officer-delete-history"` + open + `><summary class="min-h-[44px] cursor-pointer py-2 text-base font-semibold text-fg">Delete, including its history</summary>`)
	past := "It has no past items."
	if h.Items > 0 {
		past = "That includes its " + countWords(h.Items, "past item", "past items") + "."
	}
	b.WriteString(`<p class="text-sm text-fg2" data-history-delete-what>It is switched off and nothing runs it. Deleting it erases it for good, together with everything it did here: ` +
		`its past work, its schedules and the people it kept notes on. <strong data-history-items="` + strconv.Itoa(h.Items) + `">` + esc(past) + `</strong> ` +
		`Posts it already sent stay where they were sent, and its drafts and what it spent stay on record. This cannot be undone.</p>`)
	if h.Live > 0 {
		b.WriteString(`<p class="text-sm text-st-error-fg" data-history-delete-live="` + strconv.Itoa(h.Live) + `">` + esc(officerHistoryDeleteLive(h.Live)) + `</p></details>`)
		return b.String()
	}
	b.WriteString(`<form method="POST" action="` + esc(officersPagePath+"/"+url.PathEscape(v.ID)+"/delete") + `" class="flex flex-col gap-2" data-history-delete-form data-step-up-form data-step-up-why="` +
		esc(OfficerHistoryDeleteStepUpWhy()) + `">` + sc.ownerField() +
		`<input type="hidden" name="` + officerDeleteHistoryField + `" value="1">` +
		`<label class="flex items-center gap-2 text-sm text-fg"><input type="checkbox" name="` + officerDeleteTypeField + `" value="1"> Also delete its instructions, if no other officer uses them</label>` +
		`<label for="officer-delete-history-confirm" class="text-sm text-fg">To confirm, type its name: <strong data-delete-name>` + esc(officerDeleteName(v.Name, v.ID)) + `</strong></label>` +
		`<input id="officer-delete-history-confirm" name="confirm" autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" class="` + adminInput + `">` +
		`<button type="submit" class="` + ui.QuietDangerButtonClass + ` self-start">Delete with its history</button></form></details>`)
	return b.String()
}

// handleOfficerDeleteWithHistory is POST /officers/{officer}/delete with
// with_history=1 (handleOfficerDeletePage hands it here).
func (s *Server) handleOfficerDeleteWithHistory(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scopeFor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	id := r.PathValue("officer")
	if s.officerStore == nil {
		s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
		return
	}
	v, found, err := s.officerView(ctx, sc.Owner, id)
	switch {
	case err != nil:
		s.logger.Printf("officers: read officer %s of %d: %v", id, sc.Owner, err)
		s.renderNotice(w, r, http.StatusInternalServerError, "Could not load the officer", "Try again in a moment.")
		return
	case !found:
		s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
		return
	case !historyDeleteAllowed(ctx, sc):
		s.renderNotice(w, r, http.StatusForbidden, "Only its owner deletes it", OfficerHistoryDeleteOwner)
		return
	}
	if _, env := s.officerRT.envOfficer(sc.Owner, id); env {
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, OfficerHistoryDeleteEnv)
		return
	}
	switch {
	case v.ManagedBy != managedByDef:
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, OfficerHistoryDeleteRuns)
		return
	case !historyDeletable(v):
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, OfficerHistoryDeleteOn)
		return
	}
	// Unfinished work refuses before the confirm is asked for: no point
	// proving it is you for a delete that cannot happen. The store checks
	// again, under the def's lock.
	if h, err := s.officerStore.HistoryOf(ctx, sc.Owner, id); err == nil && h.Live > 0 {
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, officerHistoryDeleteLive(h.Live))
		return
	}
	if !officerDeleteConfirmed(r.FormValue("confirm"), v.Name, v.ID) {
		s.renderOfficerDetail(w, r, sc, id, http.StatusBadRequest, officerDeleteRefused)
		return
	}
	if !stepup.Admit(ctx, s.stepUpNow()) {
		if isDocumentNavigation(r) {
			w.Header().Set("X-Muster-Step-Up", "required")
			s.renderOfficerDetail(w, r, sc, id, http.StatusForbidden, OfficerHistoryDeleteStepUp)
			return
		}
		refuseStale(w)
		return
	}
	p := authz.MustFrom(ctx)
	// 🔴 A TEAM'S OFFICER IS DELETED AS THE TEAM (officerPrincipal: the team
	// acting principal, never scope all), once its manager is admitted above:
	// its cap raises, restart counts and hand-offs admit a write only by
	// their owner, and its session counts no team write at all (0127), so the
	// manager's own principal would leave them, silently. A person's officer
	// is deleted as the person, whose door (session) its audit row names.
	dctx := ctx
	if sc.Team {
		dctx = s.officerPrincipal(ctx, sc.Owner)
	}
	res, err := s.officerStore.DeleteDefWithHistory(dctx, sc.Owner, id, r.FormValue(officerDeleteTypeField) == "1", string(p.Via), !sc.Team)
	if err != nil {
		code, msg := http.StatusInternalServerError, "It could not be deleted. Try again in a moment."
		switch {
		case errors.Is(err, builtin.ErrNotFound):
			s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
			return
		case errors.Is(err, builtin.ErrLiveItems):
			h, _ := s.officerStore.HistoryOf(ctx, sc.Owner, id)
			code, msg = http.StatusConflict, officerHistoryDeleteLive(max(h.Live, 1))
		case errors.Is(err, builtin.ErrSwitchedOn):
			code, msg = http.StatusConflict, OfficerHistoryDeleteOn
		case errors.Is(err, builtin.ErrHasRuntime):
			code, msg = http.StatusConflict, OfficerHistoryDeleteRuns
		default:
			s.logger.Printf("officers: user %d deleting %s with its history (owner %d): %v", p.UserID, id, sc.Owner, err)
		}
		s.renderOfficerDetail(w, r, sc, id, code, msg)
		return
	}
	s.logger.Printf("officers: user %d deleted officer %s of owner %d with its history: %v (type deleted %v)", p.UserID, id, sc.Owner, res.Removed, res.TypeDeleted)
	if sc.Team {
		s.auditTeam(ctx, actorOf(r), sc.Owner, builtin.HistoryDeleteAuditAction, "officer_def:"+id, map[string]any{"removed": res.Removed, "type_deleted": res.TypeDeleted})
	}
	http.Redirect(w, r, officersPagePath+"?notice=deleted", http.StatusSeeOther)
}

// refuseHistoryDeleteOffPage answers the admin API's DELETE
// …/defs/{officer}?with_history=true: every caller of that API is a token,
// and a token is never a fresh sign-in, so it names the page instead.
func (s *Server) refuseHistoryDeleteOffPage(w http.ResponseWriter, id string) {
	s.writeJSON(w, http.StatusForbidden, map[string]any{"error": OfficerHistoryDeleteOffPage, "step_up": true,
		"page": officersPagePath + "/" + url.PathEscape(id)})
}
