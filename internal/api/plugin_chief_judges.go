package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/ZacxDev/muster/internal/plugins"
)

// MAY THE CHIEF CHOOSE THE SESSION FOR A PLUGIN'S MESSAGES
// (docs/plugins.md#when-the-chief-judges): the owner's switch on the plugin's
// /plugins card, off until they turn it on (plugins.PGStore.SetChiefJudges). What
// it lets the chief do is task_judged_route.go.

// The switch's words: plain, for an owner who has never read a tool's name.
const (
	chiefJudgesOnWords = "Your chief may pass these messages to the session already working on what they are about. " +
		"Replies still wait for you to approve them."
	chiefJudgesOffWords = "Your chief passes a message to a session only when it names that session's work exactly. " +
		"Turned on, your chief may also choose the session itself; replies still wait for you to approve them."
)

// handlePluginChiefJudges is POST /plugins/{id}/chief-judges {on: "1" turns it
// on, anything else off}. Gated as draft-checks is: a signed-in session and a
// same-origin form, no fresh sign-in, since what it allows sends nothing outside
// and grants a session nothing. The store takes it from no other door. 404 as
// revoke's.
func (s *Server) handlePluginChiefJudges(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	st := s.chiefJudgesSwitch()
	if err != nil || id <= 0 || st == nil {
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	}
	on := r.PostFormValue("on") == "1"
	changed, err := st.SetChiefJudges(r.Context(), id, on)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	case errors.Is(err, plugins.ErrChiefJudgesDoor):
		s.renderPluginsPage(w, r, http.StatusForbidden, "", "Only you, signed in, can change this.")
		return
	default:
		s.logger.Printf("plugins: chief judges %v for plugin %d: %v", on, id, err)
		s.renderPluginsPage(w, r, http.StatusInternalServerError, "", "That could not be changed.")
		return
	}
	if changed {
		s.logger.Printf("plugins: plugin %d: its owner turned the chief choosing sessions for its messages to %v", id, on)
	}
	http.Redirect(w, r, pluginsPath, http.StatusSeeOther)
}

// pluginChiefJudgesHTML is a live messages plugin's switch on its /plugins card:
// what holds now, and one form posting the other state. "" where it would decide
// nothing: session routing off, or a plugin without messages.
func (s *Server) pluginChiefJudgesHTML(r *http.Request, p plugins.Plugin) string {
	st := s.chiefJudgesSwitch()
	if st == nil || !routesOn(s.ext) || !p.Has(plugins.CapMessages) {
		return ""
	}
	since, err := st.ChiefJudgesSince(r.Context(), p.ID)
	if err != nil {
		s.logger.Printf("plugins: page chief judges %d: %v", p.ID, err)
		return problemNode("Whether your chief may choose sessions for this plugin could not be read.")
	}
	state, words, to, label := "off", chiefJudgesOffWords, "1", "Let my chief choose the session"
	if !since.IsZero() {
		state, words, to, label = "on", chiefJudgesOnWords, "0", "Stop letting my chief choose the session"
	}
	return `<form method="POST" action="` + pluginsPath + `/` + strconv.FormatInt(p.ID, 10) + `/chief-judges" class="flex flex-col gap-1" data-plugin-chief-judges="` + state + `">
<span class="text-xs text-fg2">` + words + `</span>
<input type="hidden" name="on" value="` + to + `"><button type="submit" class="` + flowsQuietButton + `">` + label + `</button></form>
`
}
