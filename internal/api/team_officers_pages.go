package api

import (
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// --- /teams/{id}/officers: a team's officers (docs/design/team-sharing.md,
// phase 3) -------------------------------------------------------------------
//
// A TEAM OFFICER is a builtin officer whose MUSTER_OFFICERS owner is the team:
// its type (name, charter) and its definition (enabled, mode, escalate_to)
// are officer_types / officer_defs rows the team owns. Every member reads
// them here (the managed class reads at viewer); only a MANAGER changes them.
//
// 🔴 MANAGER-ONLY TWICE: the handler refuses anyone below manager, and
// Postgres refuses them again — officer_types and officer_defs are MANAGED
// (0127: write at manager), so an operator's write through the same store
// call is 42501 (TestAnOperatorCannotEditATeamCharter pins both).
//
// 🔴 WHY A PAGE AND NOT THE JSON ADMIN API. /api/officers/* is the hook tier:
// a personal API token or the shared hook token. A personal token carries NO
// team access (team sharing 2a, operator decision), so those routes stay the
// caller's own officers and never name a team. A manager edits a team's
// charter here, signed in, where the person is present and their memberships
// reach the database (Principal.TeamScope).
//
// The writes are requireOperatorWrite (session tier, same-origin), with no
// step-up: a charter is configuration, as the JSON admin API's is.

func (s *Server) registerTeamOfficerPages(mux Mux) {
	mux.HandleFunc("GET /teams/{id}/officers", s.requireSession(s.handleTeamOfficersPage))
	mux.HandleFunc("POST /teams/{id}/officers/types/{key}", s.requireOperatorWrite(s.handleTeamOfficerTypePut))
	mux.HandleFunc("POST /teams/{id}/officers/defs/{officer}", s.requireOperatorWrite(s.handleTeamOfficerDefPut))
}

// teamOfficersServed reports whether a team's officers page opens at all: the
// officer store is on. THE ONE predicate: teamOfficerRole guards the route
// with it and the team page's tiles (teamSettingsServed) read it.
func (s *Server) teamOfficersServed() bool { return s.officerStore != nil }

// teamOfficerRole is the request principal's role in team {id}, read from the
// memberships its door carries (TeamScope: a person's own door). It answers
// the 404 a missing team gets to a non-member, and to everyone while the
// officer store is off (teamOfficersServed).
func (s *Server) teamOfficerRole(w http.ResponseWriter, r *http.Request) (int64, authz.TeamRole, bool) {
	team, ok := pathID(r)
	if ok && s.teamOfficersServed() {
		if role, in := authz.MustFrom(r.Context()).TeamScope().RoleIn(team); in {
			return team, role, true
		}
	}
	if isDocumentNavigation(r) {
		s.renderNotice(w, r, http.StatusNotFound, "No such team", noSuchTeamBody)
	} else {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such team"})
	}
	return 0, "", false
}

// TeamOfficerManagerOnly is what a member below manager is told on a write.
const TeamOfficerManagerOnly = "Only a manager of the team changes its officers."

func (s *Server) handleTeamOfficersPage(w http.ResponseWriter, r *http.Request) {
	team, role, ok := s.teamOfficerRole(w, r)
	if !ok {
		return
	}
	s.renderTeamOfficers(w, r, team, role, http.StatusOK, "")
}

// teamOfficersLeadHTML is the Team officers page's lead: who sees and
// changes them, in words, and the server setting that makes an officer the
// team's in an ⓘ — an admin's (the jargon audit's F117).
func teamOfficersLeadHTML(admin bool) string {
	return `<div class="flex items-center gap-1"><p class="text-sm text-fg2">Officers this team owns: every member sees them, a manager changes them.</p>` +
		ui.InfoSheetHTML(ui.SetupSheet("team-officers-setup", "How an officer runs as the team",
			"An officer runs as the team when its owner in this server setting is the team:", "MUSTER_OFFICERS", admin)) + `</div>`
}

func (s *Server) renderTeamOfficers(w http.ResponseWriter, r *http.Request, team int64, role authz.TeamRole, code int, problem string) {
	ctx := r.Context()
	types, err := s.officerStore.ListTypes(ctx, team)
	if err == nil {
		for i := range types {
			if full, gerr := s.officerStore.GetType(ctx, team, types[i].Key); gerr == nil {
				types[i].Charter, types[i].Policy = full.Charter, full.Policy
			}
		}
	}
	var defs []builtin.DefInfo
	if err == nil {
		defs, err = s.officerStore.ListDefs(ctx, team)
	}
	if err != nil {
		s.logger.Printf("teams: read team %d's officers: %v", team, err)
		s.renderNotice(w, r, http.StatusInternalServerError, "Could not load the team's officers", "Try again in a moment.")
		return
	}
	manager := role == authz.TeamManager
	id := strconv.FormatInt(team, 10)
	var b strings.Builder
	b.WriteString(problemNode(problem))
	b.WriteString(`<section class="` + adminCard + `"><h1 class="text-base font-semibold text-fg">Team officers</h1>
` + teamOfficersLeadHTML(authz.IsAdmin(r.Context())) + `
<ul class="flex flex-col gap-3" id="team-officer-types">`)
	for _, t := range types {
		b.WriteString(`<li class="flex flex-col gap-2" data-type-key="` + html.EscapeString(t.Key) + `" data-charter-version="` + strconv.Itoa(t.CharterVersion) + `">
<span class="text-sm text-fg">` + html.EscapeString(t.Name) + ` (` + html.EscapeString(t.Key) + `) · charter v` + strconv.Itoa(t.CharterVersion) + `</span>`)
		if manager {
			b.WriteString(s.teamTypeForm(id, t.Key, t.Name, t.Charter, builtin.StarterPrompts(t.Policy)))
		} else {
			b.WriteString(`<pre class="whitespace-pre-wrap text-xs text-fg2">` + html.EscapeString(t.Charter) + `</pre>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul></section><section class="` + adminCard + `"><h2 class="text-base font-semibold text-fg">Officers</h2><ul class="flex flex-col gap-3" id="team-officer-defs">`)
	for _, d := range defs {
		esc := make([]string, 0, len(d.EscalateTo))
		for _, u := range d.EscalateTo {
			esc = append(esc, strconv.FormatInt(u, 10))
		}
		b.WriteString(`<li class="flex flex-col gap-2" data-officer="` + html.EscapeString(d.Officer) + `"><span class="text-sm text-fg">` +
			html.EscapeString(d.Officer) + ` · ` + html.EscapeString(officerModeWord(d.Mode)) + ` · enabled ` + strconv.FormatBool(d.Enabled) + `</span>`)
		if manager {
			checked := ""
			if d.Enabled {
				checked = " checked"
			}
			b.WriteString(`<form method="POST" action="/teams/` + id + `/officers/defs/` + html.EscapeString(d.Officer) + `" class="flex flex-wrap items-center gap-2">
<label class="text-sm text-fg"><input type="checkbox" name="enabled" value="1"` + checked + `> Enabled</label>
<label class="sr-only" for="mode-` + html.EscapeString(d.Officer) + `">Mode</label><select id="mode-` + html.EscapeString(d.Officer) + `" name="mode" class="` + adminInput + `">`)
			for _, m := range []string{"live", "shadow"} {
				sel := ""
				if m == d.Mode {
					sel = " selected"
				}
				b.WriteString(`<option value="` + m + `"` + sel + `>` + officerModeWord(m) + `</option>`)
			}
			b.WriteString(`</select><label class="sr-only" for="esc-` + html.EscapeString(d.Officer) + `">Escalate to (user or team ids)</label>
<input id="esc-` + html.EscapeString(d.Officer) + `" name="escalate_to" value="` + strings.Join(esc, ",") + `" class="` + adminInput + `" placeholder="escalate to: ids, comma-separated">
<button type="submit" class="` + adminQuiet + `">Save</button></form>`)
		} else if len(esc) > 0 {
			b.WriteString(`<span class="text-xs text-fg2">escalates to ` + strings.Join(esc, ", ") + `</span>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul></section>`)
	if manager {
		b.WriteString(`<section class="` + adminCard + `"><h2 class="text-base font-semibold text-fg">New officer type</h2>` +
			s.teamTypeForm(id, "", "", "", nil) + `</section>`)
	}
	s.writeNavDocument(w, r, code, "Team officers", ui.NavAccount, false, navCards(b.String(), ""))
}

// teamTypeForm is a manager's form for type key ("" for a new one), with its
// starter prompts (starters: the stored ones, nil for none).
func (s *Server) teamTypeForm(team, key, name, charter string, starters []string) string {
	action := `/teams/` + team + `/officers/types/` + html.EscapeString(key)
	keyField := ""
	if key == "" {
		action = `/teams/` + team + `/officers/types/new`
		keyField = `<label for="type-key-new" class="text-sm font-medium text-fg">Key</label><input id="type-key-new" name="key" required class="` + adminInput + `">`
	}
	sfx := key
	if sfx == "" {
		sfx = "new"
	}
	return `<form method="POST" action="` + action + `" class="flex flex-col gap-2">` + keyField +
		`<label for="type-name-` + html.EscapeString(sfx) + `" class="text-sm font-medium text-fg">Name</label><input id="type-name-` + html.EscapeString(sfx) +
		`" name="name" required value="` + html.EscapeString(name) + `" class="` + adminInput + `">` +
		`<label for="type-charter-` + html.EscapeString(sfx) + `" class="text-sm font-medium text-fg">Charter</label><textarea id="type-charter-` + html.EscapeString(sfx) +
		`" name="charter" required rows="6" class="` + adminInput + `">` + html.EscapeString(charter) + `</textarea>` +
		starterPromptsFieldHTML("type-starters-"+html.EscapeString(sfx), starters, "") +
		`<button type="submit" class="` + adminButton + `">Save charter</button></form>`
}

// teamOfficerWrite is a write's gate: team {id}, and the principal manages it.
func (s *Server) teamOfficerWrite(w http.ResponseWriter, r *http.Request) (int64, bool) {
	team, role, ok := s.teamOfficerRole(w, r)
	if !ok {
		return 0, false
	}
	if role != authz.TeamManager {
		s.renderTeamOfficers(w, r, team, role, http.StatusForbidden, TeamOfficerManagerOnly)
		return 0, false
	}
	return team, true
}

// teamOfficerDone answers a manager's write.
func (s *Server) teamOfficerDone(w http.ResponseWriter, r *http.Request, team int64, what string, err error) {
	if err == nil {
		http.Redirect(w, r, "/teams/"+strconv.FormatInt(team, 10)+"/officers", http.StatusSeeOther)
		return
	}
	// The raw error — the database's own words, its constraint, its values —
	// is the log's; the page says what to change (teamOfficerRefusal).
	s.logger.Printf("teams: %s: %v", what, err)
	code, msg := teamOfficerRefusal(err)
	s.renderTeamOfficers(w, r, team, authz.TeamManager, code, msg)
}

// teamOfficerRefusal is the status and the sentence a refused team officer
// write shows: for a constraint the write broke (teamOfficerConstraints), the
// sentence that says what to change; for any other refusal of the input, a
// plain one; for anything else, try again.
//
// 🔴 NO STORE ERROR'S TEXT IS EVER SHOWN. builtin.ErrInvalid's text is the
// Postgres message ("new row for relation … violates check constraint …"),
// which this page drew verbatim; it is read here only for WHICH constraint
// refused (the *pgconn.PgError the store's error unwraps to).
func teamOfficerRefusal(err error) (int, string) {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if msg, ok := teamOfficerConstraints[pg.ConstraintName]; ok {
			return http.StatusBadRequest, msg
		}
	}
	switch {
	case errors.Is(err, builtin.ErrNotFound):
		// The team exists (teamOfficerWrite found it); the form named a type
		// it does not have: a bad form, not a missing page.
		return http.StatusBadRequest, TeamOfficerDefineTypeFirst
	case errors.Is(err, builtin.ErrInvalid):
		return http.StatusBadRequest, TeamOfficerInvalid
	}
	return http.StatusInternalServerError, TeamOfficerSaveFailed
}

// What a refused team officer write says (teamOfficerRefusal).
const (
	TeamOfficerDefineTypeFirst = "Define that officer's type first."
	TeamOfficerInvalid         = "That change could not be saved. Check what you typed and try again."
	TeamOfficerSaveFailed      = "That change could not be made. Try again."
)

// teamOfficerConstraints are the constraints a team officer write can break
// (officer_types and officer_defs: migrations 0118 and 0136), each with the
// sentence that says what to change. A constraint not named here gets the
// plain TeamOfficerInvalid. Only constraints these routes can break are
// named: PutType and PutDef upsert ON CONFLICT on officer_types_one_key and
// officer_defs_one_officer, and derive type_key from the officer id
// (split_part), so neither unique key nor officer_defs_type_is_the_id ever
// refuses them. TestATeamOfficerRefusalShowsNoDatabaseText drives every
// entry through the handler against the real schema.
var teamOfficerConstraints = map[string]string{
	"officer_types_key_check":        "Use only lower-case letters, numbers and single dashes in the key, at most 54 characters.",
	"officer_types_name_check":       "Shorten the name to 200 characters or fewer.",
	"officer_types_charter_check":    "Shorten the charter to 32768 characters or fewer.",
	"officer_defs_officer_check":     "That officer's name cannot be saved: use lower-case letters, numbers and dashes.",
	"officer_defs_mode_check":        "Choose Live or Trial run.",
	"officer_defs_escalate_to_check": "Escalate to holds at most 20 people or teams.",
	"officer_defs_type_fkey":         TeamOfficerDefineTypeFirst,
}

func (s *Server) handleTeamOfficerTypePut(w http.ResponseWriter, r *http.Request) {
	team, ok := s.teamOfficerWrite(w, r)
	if !ok {
		return
	}
	key := r.PathValue("key")
	if key == "new" {
		key = strings.TrimSpace(r.FormValue("key"))
	}
	// Its starter prompts (required: builtin.CheckStarterPrompts), set into
	// the policy it has, every other key of which is kept.
	var base json.RawMessage
	if cur, gerr := s.officerStore.GetType(r.Context(), team, key); gerr == nil {
		base = cur.Policy
	} else if !errors.Is(gerr, builtin.ErrNotFound) {
		s.teamOfficerDone(w, r, team, "read team officer type", gerr)
		return
	}
	policy, err := builtin.PolicyWithStarterPrompts(base, starterPromptLines(r.FormValue(builtin.PolicyStarterPrompts)))
	if err == nil {
		err = builtin.CheckStarterPrompts(policy)
	}
	if err != nil {
		s.renderTeamOfficers(w, r, team, authz.TeamManager, http.StatusBadRequest, starterPromptsWords(err))
		return
	}
	t, err := s.officerStore.PutTypeReturning(r.Context(), team, builtin.Type{Key: key, Name: strings.TrimSpace(r.FormValue("name")), Charter: r.FormValue("charter"), Policy: policy})
	if err == nil {
		s.logger.Printf("teams: manager %d put team %d's officer type %s (charter version %d)", authz.MustFrom(r.Context()).UserID, team, t.Key, t.CharterVersion)
		s.auditTeam(r.Context(), actorOf(r), team, "officer.type.put", "officer_type:"+t.Key, map[string]any{"charter_version": t.CharterVersion})
		s.kickCharterSummaries()
	}
	s.teamOfficerDone(w, r, team, "put team officer type", err)
}

func (s *Server) handleTeamOfficerDefPut(w http.ResponseWriter, r *http.Request) {
	team, ok := s.teamOfficerWrite(w, r)
	if !ok {
		return
	}
	// 🔴 THE ONE ESCALATION RULE (escalationRefusal, Q1): a team officer's
	// escalations reach only people who can already see it — this team
	// itself (ONE ask the team owns, which any member answers: design §4) or
	// one of its members. Another team, even one the manager operates, is
	// refused: its members cannot see this officer. An id naming nobody gets
	// the same refusal as an out-of-reach one.
	var esc []int64
	for _, f := range strings.FieldsFunc(r.FormValue("escalate_to"), func(c rune) bool { return c == ',' || c == ' ' }) {
		u, err := strconv.ParseInt(f, 10, 64)
		if err != nil || u <= 0 {
			s.renderTeamOfficers(w, r, team, authz.TeamManager, http.StatusBadRequest, "Escalate to holds user or team ids (positive numbers).")
			return
		}
		esc = append(esc, u)
	}
	if err := s.escalationRefusal(r.Context(), team, true, esc); err != nil {
		var rf officerReadFailed
		if errors.As(err, &rf) {
			s.teamOfficerDone(w, r, team, "check team officer escalations", err)
			return
		}
		s.renderTeamOfficers(w, r, team, authz.TeamManager, http.StatusBadRequest, "Escalate to may name only this team or its members: people who can see its officers.")
		return
	}
	d, err := s.officerStore.PutDefReturning(r.Context(), team, builtin.Def{Officer: r.PathValue("officer"), Enabled: r.FormValue("enabled") != "",
		Mode: r.FormValue("mode"), EscalateTo: esc})
	if err == nil {
		s.logger.Printf("teams: manager %d put team %d's officer %s (enabled %v, mode %s)", authz.MustFrom(r.Context()).UserID, team, d.Officer, d.Enabled, d.Mode)
		s.auditTeam(r.Context(), actorOf(r), team, "officer.def.put", "officer_def:"+d.Officer,
			map[string]any{"enabled": d.Enabled, "mode": d.Mode, "escalate_to": d.EscalateTo})
	}
	s.teamOfficerDone(w, r, team, "put team officer", err)
}
