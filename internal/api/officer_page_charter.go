package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE OFFICER PAGE'S "INSTRUCTIONS" SECTION (operator: "a way to
// see the officer charter and also be able to edit it and refresh the
// officer").
//
// It shows a builtin officer's charter (its type's: builtin.Charter), its
// version and the version the officer last read — so a stale officer is
// visible ("It is still working from version 2") — and, for a person who may
// change the officer, an editor with two buttons:
//
//   - Save: the charter is written (builtin.Store.SetCharter); its version
//     goes up only when the text changed. A running instance reads it the
//     next time it claims or completes work: officer_claim and
//     officer_complete refuse an instance briefed on an older version until
//     it calls officer_brief (builtin.Backend.CharterCurrent).
//   - Save and refresh (operator decision: "Restart, fresh conversation"):
//     the same write, then every up instance is stopped and started again in
//     a NEW conversation (officers.Reconciler.Refresh, OfficerTurnContext's
//     unbriefedFirstTurn), whose first turn loads the new charter and brief.
//
// 🔴 THE CHARTER IS THE TYPE'S. When other officers share the type, the
// section says how many, beside the editor: a change reaches all of them.
// ---------------------------------------------------------------------------

// officerCharterID is the section's id.
const officerCharterID = "officer-charter"

// charterRead is what an officer's instances last read of its charter: the
// lowest version any of them read (the one a stale instance works from), and
// whether any has read one at all.
type charterRead struct {
	min int
	any bool
}

// charterReadOf is what instances (an officer's instance names; none: every
// name recorded) last read, from c.Briefed.
func charterReadOf(c builtin.Charter, instances []string) charterRead {
	var r charterRead
	consider := func(v int) {
		if !r.any || v < r.min {
			r.min = v
		}
		r.any = true
	}
	if len(instances) == 0 {
		for _, v := range c.Briefed {
			consider(v)
		}
		return r
	}
	for _, n := range instances {
		if v, ok := c.Briefed[n]; ok {
			consider(v)
		}
	}
	return r
}

// charterDraft is a Save the server refused or could not make: the text the
// person SUBMITTED and why, redrawn in the editor (never the stored charter,
// which would throw their edit away).
type charterDraft struct {
	text, problem string
}

type charterDraftKey struct{}

// withCharterDraft is ctx carrying d for the page drawn as the answer to it.
func withCharterDraft(ctx context.Context, d charterDraft) context.Context {
	return context.WithValue(ctx, charterDraftKey{}, d)
}

// charterDraftFrom is ctx's refused Save, ok false for none.
func charterDraftFrom(ctx context.Context) (charterDraft, bool) {
	d, ok := ctx.Value(charterDraftKey{}).(charterDraft)
	return d, ok
}

// charterPreviewLines and charterPreviewRunes bound the instructions'
// preview on the head card: its first lines, also clamped by CSS
// (ui.OfficerPreviewClass), so a long first line cannot fill the card.
const (
	charterPreviewLines = 4
	charterPreviewRunes = 360
)

// charterPreview is text's first charterPreviewLines lines, at most
// charterPreviewRunes runes, with an ellipsis when cut.
func charterPreview(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	cut := len(lines) > charterPreviewLines
	if cut {
		lines = lines[:charterPreviewLines]
	}
	out := strings.Join(lines, "\n")
	if r := []rune(out); len(r) > charterPreviewRunes {
		return string(r[:charterPreviewRunes]) + "…"
	}
	if cut {
		return out + "…"
	}
	return out
}

// charterSectionHTML is the Instructions block of officer v's head card,
// whose charter is c: its heading and version, a PREVIEW (its first lines,
// RENDERED as markdown — ui.OfficerMarkdownHTML, the app's own escape-first
// renderer, so no HTML the charter holds is ever live — and clamped), then
// "Read or change them", which opens — in place, so a long text has the whole
// column — to the whole of it rendered: which version it read and who shares
// them, and for a person who may change them (editable) the editor with Save
// and Save and refresh. The preview hides while it is open
// (ui.OfficerPreviewClass), so the text is never drawn twice on screen.
// draft, when set, is a refused Save: its text in the editor, its problem
// beside it, and the block open. A stale officer opens it too (the line that
// says so is inside). st, when set, is its type's versions, proposal and
// source (officer_instructions.go): the heading's "changed … · Revert", the
// officer's proposed change as a card, and the line saying the text now
// differs from its source — each drawn above the fold, never inside it.
func charterSectionHTML(sc officerScope, v declaredOfficerView, c builtin.Charter, editable bool, draft *charterDraft, st *builtin.TypeCharterState, now time.Time) string {
	esc := html.EscapeString
	read := charterReadOf(c, v.Instances)
	stale := read.any && read.min < c.Version
	var b strings.Builder
	b.WriteString(`<section class="` + ui.OfficerCharterSectionClass + `" id="` + officerCharterID + `" data-charter-version="` + strconv.Itoa(c.Version) +
		`" data-charter-read="` + strconv.Itoa(read.min) + `" data-charter-stale="` + strconv.FormatBool(stale) + `">
`)
	open := ""
	text, problem := c.Text, ""
	if stale {
		open = " open"
	}
	if draft != nil && editable {
		open, text, problem = " open", draft.text, draft.problem
	}
	cue := "Read or change them"
	if !editable {
		cue = "Read them"
	}
	b.WriteString(`<div class="flex flex-wrap items-center gap-2"><span class="min-w-0 flex-1 text-xs font-medium text-fg2">Instructions</span>` +
		instructionsVersionHTML(sc, v, c.Version, st, editable, now) + `</div>` +
		`<div class="` + ui.OfficerPreviewClass + `" data-charter-preview>` + ui.OfficerMarkdownHTML(charterPreview(c.Text)) + `</div>`)
	if st != nil {
		b.WriteString(proposalCardHTML(sc, v, *st, c.SharedBy, editable, now) + sourceDriftHTML(st, now))
	}
	b.WriteString(`<details class="group flex min-w-0 flex-col gap-3" data-charter-body` + open + `><summary class="` + ui.OfficerCharterSummaryClass + `" data-charter-open>` +
		`<span class="` + ui.OfficerOpenHiddenClass + `">` + cue + `</span>` +
		`<span class="` + ui.OfficerOpenShownClass + `">Close</span></summary>
`)
	b.WriteString(`<div class="flex items-start gap-1"><div class="flex min-w-0 flex-1 flex-col gap-2">`)
	switch {
	case stale:
		b.WriteString(`<p class="` + ui.OfficerStaleClass + `" data-charter-stale-line>It is still working from version ` + strconv.Itoa(read.min) +
			`. Save and refresh restarts it on version ` + strconv.Itoa(c.Version) + `.</p>`)
	case read.any:
		b.WriteString(`<p class="text-sm text-fg2" data-charter-read-line>It has read this version.</p>`)
	default:
		b.WriteString(`<p class="text-sm text-fg2" data-charter-read-line>It has not read them yet: it does when it next starts.</p>`)
	}
	if c.SharedBy > 1 {
		b.WriteString(`<p class="text-sm text-fg2" data-charter-shared="` + strconv.Itoa(c.SharedBy) + `">` +
			esc(fmt.Sprintf("%d officers share these instructions: a change here changes them for all %d.", c.SharedBy, c.SharedBy)) + `</p>`)
	} else {
		b.WriteString(`<p class="text-sm text-fg2" data-charter-shared="1">Every copy of this officer works from these instructions.</p>`)
	}
	b.WriteString(`</div>` + ui.InfoSheetHTML(charterSheet(v, c)) + `</div>`)
	// The whole of them, rendered (the stored text, never a refused draft).
	b.WriteString(`<div class="` + ui.OfficerCharterTextClass + `" data-charter-text>` + ui.OfficerMarkdownHTML(c.Text) + `</div>`)
	if !editable {
		b.WriteString(`</details></section>`)
		return b.String()
	}
	b.WriteString(`<form method="POST" action="` + esc(officersPagePath+"/"+url.PathEscape(v.ID)+"/charter") + `" class="flex flex-col gap-3" data-charter-form>` + sc.ownerField() + `
<label for="officer-charter-text" class="text-sm font-medium text-fg">Change them (markdown)</label>` + charterProblemHTML(problem) + `
<textarea id="officer-charter-text" name="charter" rows="16" required maxlength="` + strconv.Itoa(builtin.MaxCharterRunes) + `" class="` + ui.OfficerCharterEditorClass + `" data-charter-input>` + esc(text) + `</textarea>
<div class="` + ui.OfficerButtonRowClass + `">` +
		`<button type="submit" name="refresh" value="1" class="` + adminButton + ` ` + ui.OfficerRowButtonClass + `" data-charter-save-refresh>Save and refresh</button>` +
		`<button type="submit" class="` + adminQuiet + ` ` + ui.OfficerRowButtonClass + `" data-charter-save>Save</button></div>
<p class="text-xs text-fg2">Save and refresh restarts it in a new conversation that starts from these instructions. Save alone: it switches to them the next time it picks up or finishes work.</p>
</form></details></section>`)
	return b.String()
}

// charterProblemHTML is a refused Save's problem beside the editor ("" for
// none).
func charterProblemHTML(problem string) string {
	if problem == "" {
		return ""
	}
	return `<p class="` + ui.OfficerStaleClass + `" role="alert" data-charter-error>` + html.EscapeString(problem) + `</p>`
}

// charterSheet is the section's ⓘ: the type and what each instance read.
func charterSheet(v declaredOfficerView, c builtin.Charter) ui.InfoSheet {
	names := make([]string, 0, len(c.Briefed))
	for n := range c.Briefed {
		names = append(names, n)
	}
	sort.Strings(names)
	read := make([]string, 0, len(names))
	for _, n := range names {
		read = append(read, fmt.Sprintf("%s=v%d", n, c.Briefed[n]))
	}
	code := fmt.Sprintf("type %s · charter_version %d · officers on this type %d", c.TypeKey, c.Version, c.SharedBy)
	if len(read) > 0 {
		code += " · read: " + strings.Join(read, ", ")
	}
	return ui.InfoSheet{ID: "officer-charter-info", Label: "Details of its instructions", Heading: "Details",
		Lead: "Its instructions belong to its type; each running copy records the version it last read.", Code: code}
}

// officerCharterOf is officer v's charter for its page, ok false for an
// officer whose charter muster does not keep (an HQ officer) or cannot read
// just now (logged; the rest of the page is drawn).
func (s *Server) officerCharterOf(ctx context.Context, sc officerScope, v declaredOfficerView) (builtin.Charter, bool) {
	if v.Backend != officers.BackendBuiltin || s.officerStore == nil {
		return builtin.Charter{}, false
	}
	c, err := s.officerStore.CharterOf(ctx, sc.Owner, v.ID)
	if err != nil {
		if !errors.Is(err, builtin.ErrNotFound) {
			s.logger.Printf("officers: read %s's charter for its page: %v", v.ID, err)
		}
		return builtin.Charter{}, false
	}
	return c, true
}

// charterHeadHTML is what the page's head says of the officer's charter:
// its summary (charterSummaryState), "" for nothing.
func charterHeadHTML(c builtin.Charter, show charterSummaryShow) string {
	esc := html.EscapeString
	const label = `<p class="text-xs font-medium text-fg2">What it does</p>`
	summary := func(state string) string {
		return `<p class="break-words text-sm text-fg" data-charter-summary="` + state + `">` + esc(c.Summary) + `</p>`
	}
	var b strings.Builder
	switch show {
	case summaryCurrent:
		b.WriteString(label + summary("current"))
	case summaryEarlier:
		b.WriteString(label + summary("earlier") + `<p class="text-xs text-fg2" data-charter-summary-note>Written for an earlier version of its instructions.</p>`)
	case summaryPending:
		if c.Summary != "" {
			b.WriteString(label + summary("updating") + `<p class="text-xs text-fg2" data-charter-summary-note>Updating it for the latest instructions…</p>`)
		} else {
			b.WriteString(label + `<p class="text-sm text-fg2" data-charter-summary="pending">Summary is being written…</p>`)
		}
	default:
		return ""
	}
	return `<div class="flex flex-col gap-1" id="officer-summary">` + b.String() + `</div>`
}

// officerCharterHTML is the Instructions section for officer v on its page,
// whose charter is c ("" when !ok: officerCharterOf).
func (s *Server) officerCharterHTML(ctx context.Context, sc officerScope, v declaredOfficerView, c builtin.Charter, ok bool) string {
	if !ok {
		return ""
	}
	var draft *charterDraft
	if d, ok := charterDraftFrom(ctx); ok {
		draft = &d
	}
	var st *builtin.TypeCharterState
	if t, ok := s.instructionsState(ctx, sc, c); ok {
		st = &t
	}
	return charterSectionHTML(sc, v, c, sc.Manage, draft, st, time.Now()) + s.scheduleMessagesOf(ctx, sc, v)
}

// scheduleMessagesOf is what muster sends officer v at the start of each of
// its schedules' runs, under its Instructions (scheduleMessagesHTML); "" when
// its schedules cannot be read, or it is not running here (the message is
// its running declaration's).
func (s *Server) scheduleMessagesOf(ctx context.Context, sc officerScope, v declaredOfficerView) string {
	o, ok := s.runningOfficer(sc.Owner, v.ID)
	if !ok || !o.IsBuiltin() {
		return ""
	}
	list, err := s.officerStore.ListSchedules(ctx, sc.Owner, v.ID)
	if err != nil {
		s.logger.Printf("officers: read %s's schedules for its instructions: %v", v.ID, err)
		return ""
	}
	return scheduleMessagesHTML(o, list)
}

// scheduleMessagesHTML is, under an officer's Instructions, the ACTUAL text
// muster sends it at the start of each of its schedules' runs (operator: "if
// we have any injected prompts that were running on the scheduled workflow,
// I think they should show up here"; then "show muster's per-run message"):
// the wake loop's turn to an idle copy (officers.RepromptText, for the pool
// that schedule's tier runs in — the same call the wake loop makes, for its
// first copy), drawn as written and folded, under the schedules it starts in
// plain words; each schedule's item data (its payload) under it, when there is
// any. Schedules whose runs get the same text share it. "" with no schedules.
func scheduleMessagesHTML(o officers.Officer, list []builtin.Schedule) string {
	if len(list) == 0 {
		return ""
	}
	esc := html.EscapeString
	var texts []string
	by := map[string][]builtin.Schedule{}
	for _, sch := range list {
		t := officers.RepromptText(o.Pool(sch.Tier), 1)
		if _, seen := by[t]; !seen {
			texts = append(texts, t)
		}
		by[t] = append(by[t], sch)
	}
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-2" id="officer-schedule-messages" data-schedule-messages="` + strconv.Itoa(len(list)) + `">` +
		`<p class="text-xs font-medium text-fg2">What muster sends it at the start of each run</p>`)
	for _, t := range texts {
		group := by[t]
		labels := make([]string, 0, len(group))
		for i, sch := range group {
			l := scheduleRunLabel(sch)
			if i > 0 {
				l = strings.ToLower(l[:1]) + l[1:]
			}
			labels = append(labels, l)
		}
		verb := " starts with this message:"
		if len(labels) > 1 {
			verb = " start with this message:"
		}
		b.WriteString(`<div class="flex min-w-0 flex-col gap-1" data-schedule-message><p class="text-xs text-fg2">` + esc(joinWords(labels)+verb) + `</p>` + promptFoldHTML(t))
		for _, sch := range group {
			b.WriteString(payloadDataHTML(sch.Payload, scheduleRunLabel(sch)+" also hands it this data:"))
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`<p class="text-xs text-fg2" data-schedule-messages-note>The message names the copy it goes to. When none of its copies is running, the copy started for the run gets its start-up message instead.</p></div>`)
	return b.String()
}

// scheduleRunLabel is a schedule's runs in words: "Its daily run", "Its
// regular run" (the wizard's pass), "Its run that posts to Instagram".
func scheduleRunLabel(sch builtin.Schedule) string {
	if v := scheduleVenue(sch); v != "" {
		return "Its run that posts to " + venueWords(v)
	}
	if sch.Name == "pass" {
		return "Its regular run"
	}
	return scheduleDoesWords(sch)
}

// joinWords is words joined as a sentence lists them: "a", "a and b",
// "a, b and c".
func joinWords(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// charterNotices are the section's notice codes (officerNotices holds them).
var charterNotices = map[string]string{
	"charter-saved":     "Saved. It switches to these instructions the next time it picks up or finishes work.",
	"charter-unchanged": "Nothing changed: those are already its instructions.",
	"refreshed":         "Saved. It is restarting in a new conversation that starts from these instructions.",
	"refreshed-idle":    "Saved. It is not running now: its next start is a new conversation that starts from these instructions.",
	// Every copy restarted; only work one was holding could not be handed
	// back at once (officers.RefreshResult.Unreleased).
	"refreshed-unreleased": "Saved. It is restarting in a new conversation; some work it was holding goes back to its queue in a few minutes.",
}

// refreshBudget bounds Save and refresh's restart, which runs detached from
// the request (handleOfficerCharter): stopping and starting each instance.
const refreshBudget = 2 * time.Minute

// handleOfficerCharter is POST /officers/{officer}/charter {charter,
// refresh?}: the charter written, and with refresh=1 the officer restarted in
// a new conversation. The officer is one the person may change
// (controlTarget: a builtin officer, theirs or a team's they manage).
func (s *Server) handleOfficerCharter(w http.ResponseWriter, r *http.Request) {
	sc, id, key, _, ok := s.controlTarget(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	// A browser submits a textarea's line breaks as CRLF: stored as typed,
	// every Save of unchanged text would read as a change (a new version).
	text := strings.ReplaceAll(r.FormValue("charter"), "\r\n", "\n")
	// A refused or failed Save redraws the editor with what was SUBMITTED,
	// and why (charterDraft) — never the stored charter.
	refused := func(code int, problem string) {
		r = r.WithContext(withCharterDraft(ctx, charterDraft{text: text, problem: problem}))
		s.renderOfficerDetail(w, r, sc, id, code, problem)
	}
	version, changed, err := s.officerStore.SetCharter(ctx, sc.Owner, id, text)
	if err != nil {
		switch {
		case errors.Is(err, builtin.ErrInvalid):
			refused(http.StatusBadRequest, strings.TrimPrefix(err.Error(), builtin.ErrInvalid.Error()+": "))
		case errors.Is(err, builtin.ErrNotFound):
			s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
		default:
			s.logger.Printf("officers: user %d saving %s's charter (owner %d): %v", authz.MustFrom(ctx).UserID, id, sc.Owner, err)
			refused(http.StatusInternalServerError, "The instructions could not be saved. Try again in a moment.")
		}
		return
	}
	if changed {
		// A new version: its summary is written in the background
		// (charter_summary.go), never in this request.
		s.kickCharterSummaries()
	}
	refresh := r.FormValue("refresh") == "1"
	s.logger.Printf("officers: user %d saved officer %s's charter (owner %d): version %d, changed %v, refresh %v", authz.MustFrom(ctx).UserID, id, sc.Owner, version, changed, refresh)
	if sc.Team {
		s.auditTeam(ctx, actorOf(r), sc.Owner, "officer.charter.put", "officer_def:"+id, map[string]any{"charter_version": version, "changed": changed, "refresh": refresh})
	}
	if !refresh {
		notice := "charter-saved"
		if !changed {
			notice = "charter-unchanged"
		}
		s.officerActionDone(w, r, sc, id, notice, nil)
		return
	}
	// 🔴 DETACHED FROM THE REQUEST (the pattern of accounts.go's refresh and
	// chief_restart_tool.go's release): a browser that goes away mid-refresh
	// must not cancel it half way — instances stopped and never started, or
	// started without their briefs forgotten. Bounded by refreshBudget.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshBudget)
	res, err := s.refreshOfficer(rctx, sc.Owner, id, key)
	cancel()
	notice, problem := refreshOutcome(res, err)
	if problem != "" {
		s.logger.Printf("officers: user %d refreshing %s (owner %d): %+v, %v", authz.MustFrom(ctx).UserID, id, sc.Owner, res, err)
		s.renderOfficerDetail(w, r, sc, id, http.StatusInternalServerError, problem)
		return
	}
	s.officerActionDone(w, r, sc, id, notice, nil)
}

// refreshOutcome is THE rule for what a Save and refresh tells the person:
// a notice when every running copy restarted (refreshed; refreshed-idle when
// none was running; refreshed-unreleased when work one held could not be
// handed back at once — the restart itself succeeded, so it is NOT "could
// not be restarted"), else a problem saying exactly what did not happen
// (refreshProblem).
func refreshOutcome(res officers.RefreshResult, err error) (notice, problem string) {
	if err != nil || len(res.NotStopped) > 0 || len(res.NotStarted) > 0 {
		return "", refreshProblem(res, err, "Save and refresh")
	}
	switch {
	case len(res.Restarted) == 0:
		return "refreshed-idle", ""
	case len(res.Unreleased) > 0:
		return "refreshed-unreleased", ""
	}
	return "refreshed", ""
}

// refreshProblem says exactly what of a Save and refresh did not happen (the
// instructions are saved either way), in plain words: how many of its copies
// restarted, which could not be stopped (they keep their old conversation),
// and which were stopped and not started again (they start with their next
// work). err is a failure before any of that: nothing was restarted.
//
// again is the action that retries it, in the page's words ("Save and
// refresh"; Change model's "Save").
func refreshProblem(res officers.RefreshResult, err error, again string) string {
	parts := []string{"Saved."}
	total := len(res.Restarted) + len(res.NotStopped) + len(res.NotStarted)
	if err != nil && len(res.NotStarted) == 0 && len(res.NotStopped) == 0 {
		return "Saved, but it could not be restarted just now: try " + again + " again in a moment."
	}
	parts = append(parts, fmt.Sprintf("%d of its %d running copies restarted in a new conversation.", len(res.Restarted), total))
	if n := len(res.NotStopped); n > 0 {
		parts = append(parts, fmt.Sprintf("%d could not be stopped and keep their old conversation.", n))
	}
	if n := len(res.NotStarted); n > 0 {
		parts = append(parts, fmt.Sprintf("%d stopped and did not start again; they start with their next work.", n))
	}
	if n := len(res.Unreleased); n > 0 {
		parts = append(parts, fmt.Sprintf("%d piece(s) of work they held go back to the queue in a few minutes.", n))
	}
	parts = append(parts, "Try "+again+" again to restart the rest.")
	return strings.Join(parts, " ")
}

// refreshOfficer is "Save and refresh"'s restart of owner's officer id,
// whose wake-loop key is key ("" when it does not run here): every up
// instance stopped, every instance's brief forgotten, the stopped ones
// started again (officers.Reconciler.Refresh) — so each starts a NEW
// conversation (OfficerTurnContext). An officer with no wake loop here has
// its briefs forgotten only: its next start is new. Answers exactly what it
// did (officers.RefreshResult).
func (s *Server) refreshOfficer(ctx context.Context, owner int64, id, key string) (officers.RefreshResult, error) {
	forget := func(ctx context.Context) error { return s.officerStore.ForgetBriefs(ctx, owner, id) }
	if key == "" || s.officerRT == nil || s.officerRT.rec == nil {
		return officers.RefreshResult{}, forget(ctx)
	}
	return s.officerRT.rec.Refresh(ctx, key, forget)
}
