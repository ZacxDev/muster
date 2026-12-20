package api

import (
	"context"
	"errors"
	"html"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S DAILY SPENDING LIMIT, EDITED ON ITS PAGE (its Budget card).
//
//	POST /officers/{officer}/daily-limit {daily_usd} | {clear=1}
//
// The limit is stored on its def (an officer_defs column, migration 0205) and
// takes precedence over the declared daily_budget_usd (MUSTER_OFFICERS);
// Clear goes back to the declared one. Every reader of a budget — the wake
// loop, the claim, a raise, this page — reads it through
// officers.Officer.DailyBudget, so what is saved here is what holds it.
//
// 🔴 WHO: its owner, or a manager of its team (sc.Manage), signed in through
// their own browser (authz.ViaSession) — every agent and officer credential is
// refused before the handler (requireOperatorWrite: a session and the same
// origin, CSRF) and again here by Via, exactly as Raise for today. A team's
// change is in its audit log (auditTeam); a person's, in audit_log in the same
// transaction as the change (builtin.Store.SetDailyLimit).
//
// 🔴 A RAISE, OR NO LIMIT, NEEDS A FRESH SIGN-IN (dailyLimitRaises): the
// step-up every approval needs (stepup.Fresh; the page's "Confirm it's you"
// dialog, stepUpFormsHTML). Lowering it does not.
//
// 🔴 NOT ON A HOST OFFICER: its spend is not booked (no pod), so a limit
// would never be reached, and the declaration refuses daily_budget_usd there
// for the same reason (officers.parseBudget). Refused here in plain words.
// ---------------------------------------------------------------------------

// The form's fields and the notice a save lands with.
const (
	dailyLimitField = "daily_usd"
	dailyLimitClear = "clear"
)

// dailyLimitNotices are the limit's notice codes (officerPageNotice reads them).
var dailyLimitNotices = map[string]string{
	"limit-saved":   "Saved. Its daily limit applies from its next check, within a minute.",
	"limit-cleared": "Cleared. Its declared daily limit applies again.",
}

// DailyLimitHostRefusal is why a host officer has no daily limit to set.
const DailyLimitHostRefusal = "It runs on one of your machines, where its spending is not counted, so a daily limit would never be reached."

// DailyLimitEditorsOnly is the refusal of anyone who may not change it.
const DailyLimitEditorsOnly = "Only its owner, or a manager of its team, changes its daily limit."

// DailyLimitStepUp refuses, on a stale sign-in, a change that lets an officer
// spend more (dailyLimitRaises), and DailyLimitStepUpWhy is the confirm
// dialog's sentence.
const DailyLimitStepUp = "Raising its daily limit, or removing it, needs a recent sign-in. Confirm it's you, then save it again."

func DailyLimitStepUpWhy() string {
	return "Raising an officer's daily limit, or removing it, needs a sign-in from the last " + stepup.WindowText() + "."
}

// dailyLimitAllowed reports whether ctx's principal may change the daily limit
// of an officer in scope sc: its owner, or a manager of its team, signed in
// through their own browser.
func dailyLimitAllowed(ctx context.Context, sc officerScope) bool {
	p, ok := authz.From(ctx)
	return ok && sc.Manage && p.Via == authz.ViaSession
}

// officerOnHost reports whether v runs, or is declared to run, on one of its
// owner's machines (where a budget does not apply).
func officerOnHost(v declaredOfficerView) bool {
	return v.RunsOn == officers.RuntimeHost || v.RunsOn == "" && v.Runtime == officers.RuntimeHost
}

// parseDailyLimit is the form's amount: a number of dollars in [0,
// MaxLLMDailyBudgetUSD]; ok false with the words for anything else.
func parseDailyLimit(raw string) (float64, string, bool) {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "$"))
	v, err := strconv.ParseFloat(raw, 64)
	if raw == "" || err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, "Type an amount in dollars, like 5 or 12.50.", false
	}
	if v < 0 || v > officers.MaxLLMDailyBudgetUSD {
		return 0, "A daily limit is between $0 and " + navUSDWords(officers.MaxLLMDailyBudgetUSD) + " (0 is no limit).", false
	}
	return math.Round(v*100) / 100, "", true
}

// dailyLimitRaises reports whether setting the page's limit to next (nil:
// clear it, back to the declared one) lets the officer spend more than bud,
// what holds it now: its standing limit (without today's raise) goes up, or
// becomes none (0) — a raise of the standing limit is the only way the
// effective one (officers.Officer.DailyBudget, today's raise over it) can go
// up. 0 needs it even when there is no limit already (nothing changes; the
// simple rule). An unreadable stored limit is a raise (fail closed: the
// limit it would replace is not known).
func dailyLimitRaises(bud officerBudget, next *float64) bool {
	if bud.unreadable {
		return true
	}
	after := bud.declared
	if next != nil {
		after = *next
	}
	return after == 0 || (bud.limit > 0 && after > bud.limit)
}

// handleOfficerDailyLimit is POST /officers/{officer}/daily-limit.
func (s *Server) handleOfficerDailyLimit(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scopeFor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	id := r.PathValue("officer")
	v, found, err := s.officerView(ctx, sc.Owner, id)
	switch {
	case err != nil:
		s.logger.Printf("officers: read officer %s of %d: %v", id, sc.Owner, err)
		s.renderNotice(w, r, http.StatusInternalServerError, "Could not load the officer", "Try again in a moment.")
		return
	case !found:
		s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
		return
	case !dailyLimitAllowed(ctx, sc):
		s.renderNotice(w, r, http.StatusForbidden, "Only its owner changes its limit", DailyLimitEditorsOnly)
		return
	case v.Backend != officers.BackendBuiltin:
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, "Its spending is kept in its HQ, so its daily limit is set there.")
		return
	case officerOnHost(v):
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, DailyLimitHostRefusal)
		return
	}
	var usd *float64
	notice := "limit-cleared"
	if r.FormValue(dailyLimitClear) != "1" {
		val, problem, ok := parseDailyLimit(r.FormValue(dailyLimitField))
		if !ok {
			s.renderOfficerDetail(w, r, sc, id, http.StatusBadRequest, problem)
			return
		}
		usd, notice = &val, "limit-saved"
	}
	// 🔴 A CHANGE THAT LETS IT SPEND MORE NEEDS A FRESH SIGN-IN (the same
	// step-up as a draft's Approve: stepup.Fresh, 403 + X-Muster-Step-Up, the
	// page's "Confirm it's you" dialog); lowering it does not.
	if dailyLimitRaises(s.officerBudgetOf(ctx, sc.Owner, id, s.officerNow()), usd) && !stepup.Admit(ctx, s.stepUpNow()) {
		if isDocumentNavigation(r) {
			w.Header().Set("X-Muster-Step-Up", "required")
			s.renderOfficerDetail(w, r, sc, id, http.StatusForbidden, DailyLimitStepUp)
			return
		}
		refuseStale(w)
		return
	}
	p := authz.MustFrom(ctx)
	if err := s.officerStore.SetDailyLimit(ctx, sc.Owner, id, usd, string(p.Via), !sc.Team); err != nil {
		code, msg := http.StatusInternalServerError, "The limit could not be saved. Try again in a moment."
		switch {
		case errors.Is(err, builtin.ErrNotFound):
			s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
			return
		case errors.Is(err, builtin.ErrInvalid):
			code, msg = http.StatusBadRequest, strings.TrimPrefix(err.Error(), builtin.ErrInvalid.Error()+": ")
		default:
			s.logger.Printf("officers: user %d setting %s's daily limit (owner %d): %v", p.UserID, id, sc.Owner, err)
		}
		s.renderOfficerDetail(w, r, sc, id, code, msg)
		return
	}
	detail := map[string]any{"limit_usd": nil}
	if usd != nil {
		detail["limit_usd"] = *usd
	}
	s.logger.Printf("officers: user %d set officer %s's daily limit (owner %d): %v", p.UserID, id, sc.Owner, detail["limit_usd"])
	if sc.Team {
		s.auditTeam(ctx, actorOf(r), sc.Owner, builtin.DailyLimitAuditAction, "officer_def:"+id, detail)
	}
	// Its next pass reads the new limit now: a held officer a higher limit
	// frees is woken, as a raise wakes it.
	if s.officerRT != nil && s.officerRT.rec != nil {
		if o, ok := s.runningOfficer(sc.Owner, id); ok {
			s.officerRT.rec.Due(o.Key())
		}
	}
	s.officerActionDone(w, r, sc, id, notice, nil)
}

// dailyLimitHTML is the run strip's Edit limit (officerRunHTML): a button
// beside Run now and Pause that opens, in place, what the limit is and where
// it comes from, when a raised limit goes back, the last 7 days' usage (week,
// "" for none) and the form that changes it — "" for someone who may not
// change it (the spend line already says the limit). A host officer, which has
// no limit, gets one muted line saying why instead.
func dailyLimitHTML(ctx context.Context, sc officerScope, v declaredOfficerView, bud officerBudget, sp officerSpend, week string) string {
	esc := html.EscapeString
	if officerOnHost(v) {
		return `<p class="text-xs text-fg2" id="officer-daily-limit" data-daily-limit="host">` + esc(DailyLimitHostRefusal) + `</p>`
	}
	if !dailyLimitAllowed(ctx, sc) {
		return ""
	}
	limit := bud.limit
	words := "No daily limit."
	if limit > 0 {
		words = "Daily limit: " + navUSDWords(limit) + "."
	}
	var lines []string
	switch {
	case bud.set != nil && bud.declared > 0 && *bud.set != bud.declared:
		lines = append(lines, "You set it here; it was declared as "+navUSDWords(bud.declared)+".")
	case bud.set != nil:
		lines = append(lines, "You set it here.")
	}
	if sp.budget > 0 && sp.raised {
		lines = append(lines, "Today it is "+navUSDWords(sp.budget)+": you raised it, and it goes back at "+sp.reset+".")
	}
	if week != "" {
		lines = append(lines, week)
	}
	action := esc(officersPagePath + "/" + url.PathEscape(v.ID) + "/daily-limit")
	value := ""
	if limit > 0 {
		value = strconv.FormatFloat(limit, 'f', -1, 64)
	}
	var b strings.Builder
	b.WriteString(`<details class="` + ui.OfficerLimitEditClass + `" id="officer-daily-limit" data-daily-limit="` + strconv.FormatFloat(limit, 'f', -1, 64) + `" data-daily-limit-edit>` +
		`<summary class="` + adminQuiet + ` ` + ui.OfficerRunIconButtonClass + ` ` + ui.OfficerLimitSummaryClass + `" aria-label="Edit limit" title="Edit limit">` +
		ui.OfficerRunIcon(ui.OfficerIconEditLimit) + `</summary><div class="` + ui.OfficerLimitPanelClass + `">`)
	b.WriteString(`<p class="text-sm font-medium text-fg" data-daily-limit-words>` + esc(words) + `</p>`)
	for _, l := range lines {
		b.WriteString(`<p class="text-xs text-fg2" data-daily-limit-from>` + esc(l) + `</p>`)
	}
	// A raise, or no limit, asks "Confirm it's you" on a stale sign-in
	// (dailyLimitRaises): the amount form is marked a step-up form only when
	// the typed amount is one (dailyLimitScript); Clear is, when going back
	// to the declared limit is.
	why := ` data-step-up-why="` + esc(DailyLimitStepUpWhy()) + `"`
	clearGate := ""
	if dailyLimitRaises(bud, nil) {
		clearGate = ` data-step-up-form` + why
	}
	b.WriteString(`<form method="POST" action="` + action + `" class="flex flex-col gap-2" data-daily-limit-form data-daily-limit-now="` +
		strconv.FormatFloat(limit, 'f', -1, 64) + `"` + why + `>` + sc.ownerField() +
		`<label for="officer-daily-limit-input" class="text-sm text-fg">Most it may spend in a day, in dollars <span class="text-fg2">(0 is no limit)</span></label>` +
		`<div class="flex flex-wrap items-center gap-2"><input id="officer-daily-limit-input" name="` + dailyLimitField + `" type="number" inputmode="decimal" min="0" max="` +
		strconv.FormatFloat(officers.MaxLLMDailyBudgetUSD, 'f', -1, 64) + `" step="0.01" required value="` + esc(value) + `" class="` + ui.OfficerLimitInputClass + `">` +
		`<button type="submit" class="` + adminButton + `" data-daily-limit-save>Save</button></div>` +
		`<p class="text-xs text-fg2">It applies from its next check, within a minute.</p></form>`)
	if bud.set != nil {
		label := "Remove the limit you set"
		if bud.declared > 0 {
			label = "Go back to the declared " + navUSDWords(bud.declared)
		}
		b.WriteString(`<form method="POST" action="` + action + `" data-daily-limit-clear` + clearGate + `>` + sc.ownerField() +
			`<input type="hidden" name="` + dailyLimitClear + `" value="1"><button type="submit" class="` + adminQuiet + ` ` + ui.OfficerRowButtonClass + `">` + esc(label) + `</button></form>`)
	}
	b.WriteString(`</div></details>` + dailyLimitScript)
	return b.String()
}

// dailyLimitEditable reports whether v's page draws the daily limit's Edit
// for ctx's principal (dailyLimitHTML), and so its "Confirm it's you" dialog.
func dailyLimitEditable(ctx context.Context, sc officerScope, v declaredOfficerView) bool {
	return v.Backend == officers.BackendBuiltin && !officerOnHost(v) && dailyLimitAllowed(ctx, sc)
}

// dailyLimitScript marks the amount form a step-up form (ui.StepUpFormScript
// asks "Confirm it's you" before it submits on a stale sign-in) only while the
// typed amount is a raise over today's standing limit (data-daily-limit-now)
// or 0 — dailyLimitRaises' rule, which the server checks either way. It runs
// on the form's own submit, before the document's listener reads the mark.
const dailyLimitScript = `<script>
(function () {
  var f = document.querySelector('form[data-daily-limit-form]');
  if (!f || f.musterLimitGate) return;
  f.musterLimitGate = true;
  function mark() {
    var now = parseFloat(f.getAttribute('data-daily-limit-now'));
    var v = parseFloat(String(f.elements['` + dailyLimitField + `'].value).replace('$', ''));
    var up = !isNaN(v) && (v === 0 || (now > 0 && v > now));
    if (up) f.setAttribute('data-step-up-form', ''); else f.removeAttribute('data-step-up-form');
  }
  f.addEventListener('input', mark);
  f.addEventListener('submit', mark);
  mark();
})();
</script>`
