package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S MODEL, CHANGED ON ITS PAGE (its head card's Change model).
//
//	POST /officers/{officer}/model {model} | {clear=1}
//
// 🔴 WHERE THE MODEL COMES FROM. An officer this server's own settings
// declare (MUSTER_OFFICERS) has its declared `model`; what is chosen here is
// stored on its def (officer_defs.model_set, 0256) and takes precedence over
// it until Go back clears it. A database-declared officer's model is its
// declaration's own (officer_defs.model, the column its edit form writes):
// chosen here, that is what is written. The type (`muster officer type put`)
// holds a charter, a name and a policy — never a model — so a type managed
// in git does not hold the model either.
//
// 🔴 THE CHANGE IS REDEPLOYED AT ONCE. The save reloads the roster (an env
// officer's chosen model reaches it through officers.Officer.WithModelSet,
// the rule this page reads too), then restarts every running copy the way
// Save and refresh does (refreshOfficer): each is stopped and started again,
// and a start re-applies its pod's spec (agentprovision startLocked), whose
// model is the roster's (OfficerClaudeCodeSession). A copy that is not
// running starts on the new model next time.
//
// 🔴 WHO: exactly who may change its daily limit (dailyLimitAllowed): its
// owner, or a manager of its team, signed in through their own browser — every
// agent and officer credential is refused before the handler
// (requireOperatorWrite) and again here. No fresh sign-in is asked: a model
// lets it spend no more than its daily limit, which is what the step-up
// guards (dailyLimitRaises), and its edit form, which also sets it, asks none.
// A team's change is in its audit log (auditTeam); a person's, in audit_log
// in the same transaction as the change (builtin.Store.SetModel).
// ---------------------------------------------------------------------------

// The form's fields.
const (
	officerModelField = "model"
	officerModelClear = "clear"
)

// modelNotices are the model's notice codes (officerPageNotice reads them).
var modelNotices = map[string]string{
	"model-saved":      "Saved. It is restarting on the new model, in a new conversation.",
	"model-saved-idle": "Saved. It is not running now: it starts on the new model next time.",
	"model-unchanged":  "Nothing changed: it already uses that model.",
}

// OfficerModelEditorsOnly is the refusal of anyone who may not change it.
const OfficerModelEditorsOnly = "Only its owner, or a manager of its team, changes its model."

// officerModelUnknown refuses a model that is not one of the page's choices.
const officerModelUnknown = "Choose one of the models in the list."

// modelChangeAllowed reports whether ctx's principal may change the model of
// an officer in scope sc: THE daily limit's rule (dailyLimitAllowed), so the
// page's two settings have one owner.
func modelChangeAllowed(ctx context.Context, sc officerScope) bool {
	return dailyLimitAllowed(ctx, sc)
}

// modelFixedReason is why v's model cannot be chosen on its page, in plain
// words; "" when it can.
func modelFixedReason(v declaredOfficerView) string {
	switch {
	case v.Backend != officers.BackendBuiltin:
		return "Its model is set in this server's own settings."
	case officerOnHost(v):
		return "It runs on one of your machines, which uses its own model."
	case v.ManagedBy != officers.ManagedByEnv && v.ManagedBy != officers.ManagedByDB:
		return "It has nowhere to run yet, so it has no model to change."
	case v.ManagedBy == officers.ManagedByEnv && v.noRecord:
		return "Its model is set in this server's own settings: muster keeps no record of it to change it here."
	case !v.ModelSettable:
		return "It uses a different model for each kind of work, set in this server's own settings."
	}
	return ""
}

// officerModelEditable reports whether v's page draws Change model for ctx's
// principal.
func officerModelEditable(ctx context.Context, sc officerScope, v declaredOfficerView) bool {
	return modelChangeAllowed(ctx, sc) && modelFixedReason(v) == ""
}

// viewOnCodex reports whether v runs in Codex on muster's servers.
func viewOnCodex(v declaredOfficerView) bool {
	return !officerOnHost(v) && v.AgentCLI == mirror.SpawnRuntimeCodex
}

// modelChoicesOf is every model v's page offers (officerModelChoices: the
// account's default, then the models muster names), its current one and, for
// an env officer, its declared one too — so neither is ever lost by a save.
func modelChoicesOf(v declaredOfficerView) []string {
	out := officerModelChoices(v.Model, viewOnCodex(v))
	if viewOnCodex(v) {
		return out
	}
	if v.ManagedBy == officers.ManagedByEnv && !slices.Contains(out, v.DeclaredModel) {
		out = append(out, v.DeclaredModel)
	}
	return out
}

// handleOfficerModel is POST /officers/{officer}/model.
func (s *Server) handleOfficerModel(w http.ResponseWriter, r *http.Request) {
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
	case !modelChangeAllowed(ctx, sc):
		s.renderNotice(w, r, http.StatusForbidden, "Only its owner changes its model", OfficerModelEditorsOnly)
		return
	}
	if why := modelFixedReason(v); why != "" {
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, why)
		return
	}
	var model *string
	if r.FormValue(officerModelClear) == "1" {
		// Go back to the server's own setting: an env officer's chosen model
		// cleared. A database-declared one has no other setting to go back to.
		if v.ManagedBy != officers.ManagedByEnv {
			s.renderOfficerDetail(w, r, sc, id, http.StatusBadRequest, officerModelUnknown)
			return
		}
		if !v.ModelChosen {
			s.officerActionDone(w, r, sc, id, "model-unchanged", nil)
			return
		}
	} else {
		m := strings.TrimSpace(r.FormValue(officerModelField))
		if !slices.Contains(modelChoicesOf(v), m) {
			s.renderOfficerDetail(w, r, sc, id, http.StatusBadRequest, officerModelUnknown)
			return
		}
		switch {
		case v.ManagedBy == officers.ManagedByEnv && m == v.DeclaredModel:
			// The model this server's settings declare: no choice of the
			// page's is kept over it (Go back), so a later edit of those
			// settings is what runs.
			if !v.ModelChosen {
				s.officerActionDone(w, r, sc, id, "model-unchanged", nil)
				return
			}
		case m == v.Model:
			s.officerActionDone(w, r, sc, id, "model-unchanged", nil)
			return
		default:
			model = &m
		}
	}
	p := authz.MustFrom(ctx)
	res, err := s.officerStore.SetModel(ctx, sc.Owner, id, model, string(p.Via), !sc.Team)
	if err != nil {
		code, msg := http.StatusInternalServerError, "The model could not be saved. Try again in a moment."
		switch {
		case errors.Is(err, builtin.ErrNotFound):
			s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
			return
		case errors.Is(err, builtin.ErrInvalid):
			code, msg = http.StatusBadRequest, officerModelUnknown
		default:
			s.logger.Printf("officers: user %d setting %s's model (owner %d): %v", p.UserID, id, sc.Owner, err)
		}
		s.renderOfficerDetail(w, r, sc, id, code, msg)
		return
	}
	if !res.Changed {
		s.officerActionDone(w, r, sc, id, "model-unchanged", nil)
		return
	}
	detail := map[string]any{"model": nil, "declared_in_database": res.Declared}
	if model != nil {
		detail["model"] = *model
	}
	s.logger.Printf("officers: user %d set officer %s's model (owner %d): %v", p.UserID, id, sc.Owner, detail["model"])
	if sc.Team {
		s.auditTeam(ctx, actorOf(r), sc.Owner, builtin.ModelAuditAction, "officer_def:"+id, detail)
	}
	notice, problem := s.redeployOfficerModel(ctx, sc.Owner, id)
	if problem != "" {
		// Saved, but not every running copy restarted: exactly what did not
		// happen, in Save and refresh's words (refreshProblem).
		s.renderOfficerDetail(w, r, sc, id, http.StatusInternalServerError, problem)
		return
	}
	s.officerActionDone(w, r, sc, id, notice, nil)
}

// redeployOfficerModel puts owner's officer id on its saved model: the
// roster reloaded (so a start builds its pod on it), then every running copy
// restarted (refreshOfficer, Save and refresh's restart). It answers the
// notice when every running copy restarted (modelRedeployOutcome), else the
// problem saying exactly what did not. 🔴 DETACHED FROM THE REQUEST, as Save
// and refresh is: a browser that goes away must not leave copies stopped.
func (s *Server) redeployOfficerModel(ctx context.Context, owner int64, id string) (notice, problem string) {
	if s.officerRT == nil {
		// No officer runs on this server: its next start, wherever that is,
		// reads the saved model.
		return "model-saved-idle", ""
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshBudget)
	defer cancel()
	if err := s.reloadDeclaredOfficers(rctx); err != nil {
		s.logger.Printf("officers: reload after %s's model changed (owner %d): %v", id, owner, err)
		return modelRedeployOutcome(officers.RefreshResult{}, err)
	}
	key := ""
	if s.officerRT.reg != nil {
		if o, ok := s.officerRT.reg.ForOwner(owner, id); ok {
			key = o.Key()
		}
	}
	res, err := s.refreshOfficer(rctx, owner, id, key)
	notice, problem = modelRedeployOutcome(res, err)
	if problem != "" {
		s.logger.Printf("officers: restart after %s's model changed (owner %d): %+v, %v", id, owner, res, err)
	}
	return notice, problem
}

// modelRedeployOutcome is Save and refresh's rule (refreshOutcome) for a
// model's save: a notice when every running copy restarted (model-saved;
// model-saved-idle when none was running), else the exact counts of what did
// not happen (refreshProblem), retried with Change model's Save.
func modelRedeployOutcome(res officers.RefreshResult, err error) (notice, problem string) {
	n, _ := refreshOutcome(res, err)
	if err != nil || len(res.NotStopped) > 0 || len(res.NotStarted) > 0 {
		return "", refreshProblem(res, err, "Save")
	}
	if n == "refreshed-idle" {
		return "model-saved-idle", ""
	}
	return "model-saved", ""
}

// officerModelEditHTML is the head card's Change model (beside what it
// uses): a button that opens, in place, the models it may run and the save,
// which restarts it on the one chosen — and, for an officer this server's
// settings declare whose model was chosen here, where its own setting is and
// Go back to it. "" for a viewer who may not change it, or an officer whose
// model is not its page's to choose (modelFixedReason).
func officerModelEditHTML(ctx context.Context, sc officerScope, v declaredOfficerView) string {
	if !officerModelEditable(ctx, sc, v) {
		return ""
	}
	esc := html.EscapeString
	action := esc(officersPagePath + "/" + url.PathEscape(v.ID) + "/model")
	var b strings.Builder
	b.WriteString(`<details class="` + ui.OfficerLimitEditClass + `" id="officer-model-edit" data-officer-model-edit>` +
		`<summary class="` + adminQuiet + ` ` + ui.OfficerRunButtonClass + ` ` + ui.OfficerLimitSummaryClass + `">Change model</summary><div class="` + ui.OfficerLimitPanelClass + `">`)
	b.WriteString(`<form method="POST" action="` + action + `" class="flex flex-col gap-2" data-officer-model-form>` + sc.ownerField() +
		`<label for="officer-model-choice" class="text-sm text-fg">The model it runs</label>` +
		`<div class="flex flex-wrap items-center gap-2"><select id="officer-model-choice" name="` + officerModelField + `" class="` + adminInput + `">`)
	for _, m := range modelChoicesOf(v) {
		sel := ""
		if m == v.Model {
			sel = " selected"
		}
		b.WriteString(`<option value="` + esc(m) + `"` + sel + `>` + esc(modelWords(m)) + `</option>`)
	}
	b.WriteString(`</select><button type="submit" class="` + adminButton + `" data-officer-model-save>Save</button></div>` +
		`<p class="text-xs text-fg2">Saving restarts it on the new model, in a new conversation.</p></form>`)
	if v.ManagedBy == officers.ManagedByEnv && v.ModelChosen {
		b.WriteString(`<p class="text-xs text-fg2" data-officer-model-from>` + esc("You chose it here. This server's own setting is "+lowerFirst(modelWords(v.DeclaredModel))+".") + `</p>` +
			`<form method="POST" action="` + action + `" data-officer-model-clear>` + sc.ownerField() +
			`<input type="hidden" name="` + officerModelClear + `" value="1"><button type="submit" class="` + adminQuiet + ` ` + ui.OfficerRowButtonClass + `">` +
			esc("Go back to "+lowerFirst(modelWords(v.DeclaredModel))) + `</button></form>`)
	}
	b.WriteString(`</div></details>`)
	return b.String()
}

// lowerFirst is s with its first letter lower-cased, for a model's words
// inside a sentence ("your account's default", "sonnet" stays a name: Sonnet).
func lowerFirst(s string) string {
	if strings.HasPrefix(s, "Your ") || strings.HasPrefix(s, "A ") {
		return strings.ToLower(s[:1]) + s[1:]
	}
	return s
}

// envReadOnlyWords is the head's line for an officer this server's own
// settings declare: what is changed there, and what still works here — its
// model too, when its page may choose it (modelFixedReason). It names no
// setting: the top layer is plain words.
func envReadOnlyWords(v declaredOfficerView) string {
	if modelFixedReason(v) == "" {
		return "Its other settings come from this server's own settings, so they are changed there, not here. Its model, what needs you, Run now and Pause work here."
	}
	return "Its setup comes from this server's own settings, so it is changed there, not here. What needs you, Run now and Pause still work here."
}
