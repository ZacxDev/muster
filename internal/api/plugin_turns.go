package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// DELIVERING A TURN INTO AN AGENT — the `turns` capability (migration 0195;
// internal/plugins turns.go; docs/plugins.md "Delivering a turn to an agent").
//
// Plugins pull and muster never calls out (docs/decisions.md), so a feature
// that must TELL an agent something — a scope memo, a notice — had no way to
// live outside muster. This is that seam, and nothing more:
//
//   - GET /plugin/v1/agents: the owner's agents that can take a turn now, each
//     with the keys this plugin already delivered to it;
//   - POST /plugin/v1/agents/{id}/turns {text, keys}: one turn into one of
//     them.
//
// 🔴 WHO MAY, AND WHERE. The token must carry `turns`, which only its owner
// turns on — signed in, behind a fresh sign-in (handlePluginTurnsToggle, and
// the mint form's box) — and which no pairing, team or server app can hold.
// The target is one of the OWNER'S OWN agents (pluginTurnRefusal, re-checked
// in plugins.PGStore.ReserveTurn's insert and again under the agent's session
// claim): another person's or a team's agent is 404, exactly as one that does
// not exist. Only a running claude-code agent the provisioner owns, of this
// deployment, past its first turn, is a target: claude-code is the one runtime
// known to refuse a turn that arrives during another before pasting anything
// (the memo relay's reason, agentgateway.Unsent).
//
// 🔴 WHAT THE AGENT SEES. Not the plugin's text as its owner's words: muster's
// preface naming the plugin and the turn, then the text fenced as untrusted
// data (plugins.RenderTurn). It lands in the agent's transcript like any turn
// muster sends (TypedBy 0: nobody typed it), and the plugin never sees the
// reply — the seam is write-only.
//
// 🔴 HOW MUCH. 16 KiB of text and 20 keys per turn; per plugin per hour, 60
// turns that may have reached an agent, 12 of them to one agent, and 600
// attempts in all (an unsent turn counts only toward the last). Every turn is
// an audit row (plugin.turn) and a plugin_turns row with its outcome.
// ---------------------------------------------------------------------------

// pluginTurnStore is the plugin store's turns half (plugins.PGStore). Not on
// plugins.Store, so the many fakes of it need nothing: a store without it
// serves no turn (404) and draws no control.
type pluginTurnStore interface {
	ReserveTurn(ctx context.Context, pluginID, agentID int64, in plugins.TurnIn) (int64, error)
	SettleTurn(ctx context.Context, id int64, state, reason string) error
	TurnKeys(ctx context.Context, pluginID int64, agentIDs []int64) (map[int64][]string, error)
	TurnsInWindow(ctx context.Context, pluginID int64) (int, error)
	SetTurns(ctx context.Context, id int64, on bool) (plugins.Plugin, bool, error)
}

func (s *Server) pluginTurns() pluginTurnStore {
	ts, _ := s.ext.Plugins.(pluginTurnStore)
	return ts
}

// registerPluginTurnRoutes registers the turns routes. The patterns are
// LITERAL so the provisioner seam's derivation can name the turn route
// (provisioner_seam_test.go).
func (s *Server) registerPluginTurnRoutes(mux Mux) {
	mux.HandleFunc("GET /plugin/v1/agents", s.requirePluginToken(s.handlePluginAgents, plugins.CapTurns))
	// The turn reaches s.ext.Gateway, which cmd/muster-server may leave nil
	// (doc_seams.go entry 1): behind requireGatewayProvisioner, auth outside.
	mux.HandleFunc("POST /plugin/v1/agents/{id}/turns", s.requirePluginToken(s.requireGatewayProvisioner(s.handlePluginTurn), plugins.CapTurns))
	// The owner's switch on the plugin's card: a fresh sign-in to turn it on,
	// checked in the handler; off needs none.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/turns", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginTurnsToggle)))
}

// The reasons an agent is not a turn's target (pluginTurnRefusal), as the
// turn route's 409 names them. Absent from the listing for the same reasons.
const (
	turnTargetHostRow         = "host_row"         // a host officer instance's row: its window, not a pod
	turnTargetForeign         = "foreign"          // a row this deployment's namespace prefix did not produce
	turnTargetNotRunning      = "not_running"      // any status but running
	turnTargetKindUnsupported = "kind_unsupported" // not claude-code (see the file header)
	turnTargetKickoffOwed     = "kickoff_owed"     // its first turn has not been handed over
)

// errTurnTargetNotOwned is pluginTurnRefusal's answer for an agent that is
// not the plugin owner's: the route says 404, as for no agent at all.
const errTurnTargetNotOwned = "not_owned"

// pluginTurnRefusal is THE ONE "may plugin p hand agent a a turn" predicate:
// "" when it may, else why not. The listing, the turn route and the delivery
// (re-read under the session claim) all ask it.
func (s *Server) pluginTurnRefusal(p plugins.Plugin, a agents.Agent) string {
	owner, ok := p.PersonalOwner()
	switch {
	case !ok || p.OwnerTeam || a.OwnerID != owner:
		return errTurnTargetNotOwned
	case !a.Provisioned():
		return turnTargetHostRow
	case a.Namespace != agents.NamespaceFor(s.ext.AgentNamespacePrefix, a.Name):
		return turnTargetForeign
	case a.Status != agents.StatusRunning:
		return turnTargetNotRunning
	case agents.ResolveKind(a.Kind) != agents.KindClaudeCode:
		return turnTargetKindUnsupported
	case agents.KickoffOwed(a):
		return turnTargetKickoffOwed
	}
	return ""
}

// pluginTurnServed reports whether this server can deliver a turn at all: a
// store with the turns half, an agents store and an agent gateway.
func (s *Server) pluginTurnServed() bool {
	return s.pluginTurns() != nil && s.ext.Agents != nil && s.ext.Gateway != nil
}

// pluginTurnUnserved is the 404 body on a server that cannot deliver turns.
const pluginTurnUnserved = "this server delivers no turns: it has no agent gateway"

// pluginAgent is one row of GET /plugin/v1/agents.
type pluginAgent struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	// Repo is the repository the agent was dispatched for; TaskRepo the one
	// its task names. Either may be "".
	Repo     string `json:"repo"`
	TaskRepo string `json:"task_repo"`
	// Keys are this plugin's keys already reserved for the agent (delivering,
	// delivered or unconfirmed), sorted: what it must not send again.
	Keys []string `json:"keys"`
}

// handlePluginAgents is GET /plugin/v1/agents: the owner's agents a turn may
// be delivered to now (pluginTurnRefusal), each with the plugin's keys for
// it. Another person's or a team's agent is never listed.
func (s *Server) handlePluginAgents(w http.ResponseWriter, r *http.Request) {
	if !s.pluginTurnServed() {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pluginTurnUnserved})
		return
	}
	ctx := r.Context()
	p := pluginFromContext(ctx)
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		s.logger.Printf("plugins: plugin %d: list agents for turns: %v", p.ID, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not list the agents"})
		return
	}
	out := []pluginAgent{}
	var ids []int64
	// A host officer's row is its window, never a target (pluginTurnRefusal
	// says host_row too; the agents package's hostRowConsumers ledger).
	for _, a := range agents.ProvisionedOnly(list) {
		if s.pluginTurnRefusal(p, a) != "" {
			continue
		}
		pa := pluginAgent{ID: a.ID, Name: a.Name, DisplayName: a.DisplayName, Repo: a.Repo, Keys: []string{}}
		if a.NoteID != nil && s.ext.Notes != nil {
			n, err := s.ext.Notes.Get(ctx, *a.NoteID)
			switch {
			case err == nil:
				pa.TaskRepo = n.Repo
			case !errors.Is(err, pgx.ErrNoRows):
				s.logger.Printf("plugins: plugin %d: read task %d of agent %d: %v", p.ID, *a.NoteID, a.ID, err)
				s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not read an agent's task"})
				return
			}
		}
		out = append(out, pa)
		ids = append(ids, a.ID)
	}
	keys, err := s.pluginTurns().TurnKeys(ctx, p.ID, ids)
	if err != nil {
		// 🔴 AN UNREADABLE LEDGER LISTS NOTHING: "could not read what was
		// delivered" is not "nothing was delivered".
		s.logger.Printf("plugins: plugin %d: read turn keys: %v", p.ID, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not read the keys already delivered"})
		return
	}
	for i := range out {
		if k := keys[out[i].ID]; k != nil {
			out[i].Keys = k
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

// pluginTurnKindSlack is how much longer than a kind's per-request budget a
// delivered turn may run end to end; pluginTurnClaimMargin how much longer
// than the turn the agent's session claim lives (the memo relay's numbers).
const (
	pluginTurnDefault     = 15 * time.Minute
	pluginTurnKindSlack   = 2 * time.Minute
	pluginTurnClaimMargin = 2 * time.Minute
	pluginTurnBookkeeping = 15 * time.Second
)

// pluginTurnBudget is how long a turn to a may run.
func pluginTurnBudget(a agents.Agent) time.Duration {
	turn := pluginTurnDefault
	if k := agents.KindTurnTimeout(a.Kind); k > 0 && k+pluginTurnKindSlack > turn {
		turn = k + pluginTurnKindSlack
	}
	return turn
}

// handlePluginTurn is POST /plugin/v1/agents/{id}/turns {text, keys}: reserve
// the turn (plugins.PGStore.ReserveTurn: the plugin still live with `turns`,
// the agent the owner's, the limits, the keys), take the agent's session
// claim, and deliver it in the background: 202 {id, state:"delivering"}. A
// claim another delivery holds is 409 {id, state:"unsent", reason}; the keys
// are given back, so the plugin sends them again later.
func (s *Server) handlePluginTurn(w http.ResponseWriter, r *http.Request) {
	if !s.pluginTurnServed() {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pluginTurnUnserved})
		return
	}
	agentID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || agentID <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such agent"})
		return
	}
	var in plugins.TurnIn
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, plugins.MaxTurnRequestBytes))
	if err := dec.Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the body is {\"text\", \"keys\": [\"…\"]}"})
		return
	}
	if err := in.Validate(); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")})
		return
	}
	ctx := r.Context()
	p := pluginFromContext(ctx)
	a, err := s.ext.Agents.Get(ctx, agentID)
	switch {
	case err == nil:
	case errors.Is(err, pgx.ErrNoRows):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such agent"})
		return
	default:
		s.logger.Printf("plugins: plugin %d: read agent %d for a turn: %v", p.ID, agentID, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not read the agent"})
		return
	}
	switch why := s.pluginTurnRefusal(p, a); why {
	case "":
	case errTurnTargetNotOwned:
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such agent"})
		return
	default:
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "that agent cannot take a turn now", "reason": why})
		return
	}
	ts := s.pluginTurns()
	id, err := ts.ReserveTurn(ctx, p.ID, a.ID, in)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")})
		return
	case errors.Is(err, plugins.ErrNotFound):
		// The agent is not the owner's, or the plugin lost `turns` or was
		// revoked after the door: nothing was reserved.
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such agent, or this plugin may no longer deliver turns"})
		return
	case errors.Is(err, plugins.ErrTurnKeyTaken):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "a key this turn carries was already delivered to that agent", "reason": "key_taken"})
		return
	case errors.Is(err, plugins.ErrTurnLimited):
		w.Header().Set("Retry-After", "60")
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": strings.TrimPrefix(err.Error(), "plugins: ")})
		return
	default:
		s.logger.Printf("plugins: plugin %d: reserve a turn for agent %d: %v", p.ID, a.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the turn could not be recorded"})
		return
	}
	// Detached from the request (the turn can take minutes) but keeping its
	// principal, as a plugin message's delivery is.
	parent := context.WithoutCancel(ctx)
	turn := pluginTurnBudget(a)
	owner := pluginTurnClaimOwner(id)
	won, err := s.ext.Agents.ClaimKickoffForDelivery(ctx, a.ID, owner, turn+pluginTurnClaimMargin)
	if err != nil || !won {
		reason := "session_claimed"
		if err != nil {
			reason = "claim_failed"
			s.logger.Printf("plugins: plugin %d turn %d: the session claim of agent %d could not be taken: %v", p.ID, id, a.ID, err)
		}
		s.settlePluginTurn(parent, p, id, plugins.TurnUnsent, reason)
		s.writeJSON(w, http.StatusConflict, map[string]any{"id": id, "state": plugins.TurnUnsent, "reason": reason})
		return
	}
	dctx, cancel := s.streamContext(parent)
	s.pluginInFlight.Add(1)
	safeGoDone(s.logger, "plugin turn", &s.pluginInFlight, func() {
		defer cancel()
		s.deliverPluginTurn(dctx, parent, p, a, id, in.Text, owner, turn)
	})
	s.writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "state": plugins.TurnDelivering})
}

// pluginTurnClaimOwner names one turn's delivery in the agent's session claim.
func pluginTurnClaimOwner(turnID int64) string {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	return "plugin-turn/" + strconv.FormatInt(turnID, 10) + "/" + hex.EncodeToString(buf)
}

// settlePluginTurn records turn id's outcome on a fresh budget that keeps
// parent's principal, and counts it.
func (s *Server) settlePluginTurn(parent context.Context, p plugins.Plugin, id int64, state, reason string) {
	bctx, cancel := context.WithTimeout(context.WithoutCancel(parent), pluginTurnBookkeeping)
	defer cancel()
	if err := s.pluginTurns().SettleTurn(bctx, id, state, reason); err != nil {
		s.logger.Printf("plugins: plugin %d turn %d: record %s (%s): %v", p.ID, id, state, reason, err)
	}
	result := state
	if state == plugins.TurnUnsent {
		result = reason
	}
	metrics.PluginTurns.WithLabelValues(result).Inc()
}

// deliverPluginTurn runs turn id into agent a under the session claim owner
// already holds, records how it ended, and releases the claim.
//
// The order is the memo relay's: everything that can fail without contacting
// the agent's runtime happens first and settles TurnUnsent (the keys go back
// to the plugin). A send that provably pasted nothing (agentgateway.Unsent)
// is unsent too. Anything else — success, or a failure after the text may
// have been pasted — keeps the keys, and the turn is never sent again.
func (s *Server) deliverPluginTurn(ctx, parent context.Context, p plugins.Plugin, a agents.Agent, id int64, text, owner string, turn time.Duration) {
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(parent), pluginTurnBookkeeping)
		defer cancel()
		if err := s.ext.Agents.ReleaseKickoffClaim(rctx, a.ID, owner); err != nil {
			s.logger.Printf("plugins: plugin %d turn %d: release the session claim of agent %d: %v", p.ID, id, a.ID, err)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, turn)
	defer cancel()
	// 🔴 RE-READ UNDER THE CLAIM: the agent may have stopped, or changed
	// hands, between the route's read and the claim.
	fresh, err := s.ext.Agents.Get(ctx, a.ID)
	if err != nil {
		s.settlePluginTurn(parent, p, id, plugins.TurnUnsent, agentgateway.UnsentUnresolved)
		return
	}
	if s.pluginTurnRefusal(p, fresh) != "" {
		s.settlePluginTurn(parent, p, id, plugins.TurnUnsent, "moved")
		return
	}
	// The chief's primary chat for the chief, else the agent's latest, sent on
	// that chat's route (DeliveryRoute: the memo relay's reason).
	sctx, sess, err := s.DeliveryRoute(ctx, fresh)
	if err != nil {
		s.settlePluginTurn(parent, p, id, plugins.TurnUnsent, "no_session")
		return
	}
	message := plugins.RenderTurn(p.Label, id, text)
	reply, err := s.sendPluginTurn(sctx, fresh, sess.SessionKey, message)
	if why := agentgateway.Unsent(err); why != "" {
		s.settlePluginTurn(parent, p, id, plugins.TurnUnsent, why)
		return
	}
	state, reason := plugins.TurnDelivered, ""
	if err != nil {
		state, reason = plugins.TurnUnconfirmed, pluginTurnFailure(err)
	}
	s.settlePluginTurn(parent, p, id, state, reason)
	bctx, bcancel := context.WithTimeout(context.WithoutCancel(parent), pluginTurnBookkeeping)
	defer bcancel()
	_, _ = s.ext.Agents.AddChatMessage(bctx, agents.ChatMessage{AgentID: fresh.ID, SessionID: sess.ID, Role: "user", Content: message})
	if reply != "" {
		_, _ = s.ext.Agents.AddChatMessage(bctx, agents.ChatMessage{AgentID: fresh.ID, SessionID: sess.ID, Role: "assistant", Content: reply})
	}
	s.logger.Printf("plugins: plugin %d turn %d to agent %d: %s%s", p.ID, id, fresh.ID, state, reasonNote(reason))
}

// sendPluginTurn is one plugin turn to a, held for its duration (OutcomeHold:
// the agent is working, never "silent", and the reply is judged as nothing).
// Toolless: a claude-code agent's tools come over MCP (pluginTurnRefusal
// admits no other kind).
func (s *Server) sendPluginTurn(ctx context.Context, a agents.Agent, key, message string) (string, error) {
	defer s.OutcomeHold(a)()
	return s.ext.Gateway.Chat(ctx, a, key, message, nil)
}

// pluginTurnFailure names a send failure for the turn's row WITHOUT quoting
// it: a runtime's error can carry a snippet of its response.
func pluginTurnFailure(err error) string {
	var rt *agents.RuntimeError
	switch {
	case errors.As(err, &rt):
		return "the runtime answered HTTP " + strconv.Itoa(rt.Status)
	case errors.Is(err, context.DeadlineExceeded) || agents.IsClientTimeout(err):
		return "the turn outlived its budget"
	case errors.Is(err, context.Canceled):
		return "the turn was cut off"
	default:
		return "the send failed"
	}
}

func reasonNote(reason string) string {
	if reason == "" {
		return ""
	}
	return " (" + reason + ")"
}

// --- the owner's side ---------------------------------------------------------

// TurnsStepUpWhy is the step-up dialog's sentence for Delivers turns.
func TurnsStepUpWhy() string {
	return "Letting a plugin deliver turns lets an outside process type into your agents, so it needs a sign-in from the last " +
		stepup.WindowText() + "."
}

// turnsStepUpRefused answers a request that would turn `turns` on without a
// fresh sign-in, reporting whether it did. The card's toggle and the mint
// form both ask it.
func (s *Server) turnsStepUpRefused(w http.ResponseWriter, r *http.Request) bool {
	if stepup.Fresh(r.Context(), s.stepUpNow()) {
		return false
	}
	if isDocumentNavigation(r) {
		w.Header().Set("X-Muster-Step-Up", "required")
		s.renderPluginsPage(w, r, http.StatusForbidden, "", "Letting a plugin deliver turns needs a recent sign-in. Confirm it's you, then try again.")
		return true
	}
	refuseStale(w)
	return true
}

// handlePluginTurnsToggle is POST /plugins/{id}/turns {on: "1" turns it on,
// anything else off}: Delivers turns on or off for one of the owner's LIVE
// plugins, keeping its token. ON needs a fresh sign-in (turnsStepUpRefused)
// and the owner's own browser (plugins.ErrTurnsDoor); OFF needs neither.
// Another owner's plugin, a revoked one or none is 404. Audited
// plugin.capability.changed.
func (s *Server) handlePluginTurnsToggle(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ts := s.pluginTurns()
	if err != nil || id <= 0 || ts == nil {
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	}
	on := r.PostFormValue("on") == "1"
	if on && s.turnsStepUpRefused(w, r) {
		return
	}
	_, changed, err := ts.SetTurns(r.Context(), id, on)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	case errors.Is(err, plugins.ErrTurnsDoor):
		s.renderPluginsPage(w, r, http.StatusForbidden, "", "Only you, signed in, can let a plugin deliver turns.")
		return
	case errors.Is(err, plugins.ErrInvalid):
		s.renderPluginsPage(w, r, http.StatusBadRequest, "", strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
		return
	default:
		s.logger.Printf("plugins: turns %v for plugin %d: %v", on, id, err)
		s.renderPluginsPage(w, r, http.StatusInternalServerError, "", "Delivers turns could not be changed.")
		return
	}
	if changed {
		s.logger.Printf("plugins: plugin %d: turns turned %v by its owner", id, on)
	}
	http.Redirect(w, r, pluginsPath, http.StatusSeeOther)
}

// pluginTurnsToggleHTML is a live personal plugin's Delivers turns control on
// its /plugins card, and whether it is step-up gated (the Turn on form). No
// Turn off for a plugin whose ONLY capability is turns: revoke it instead.
func (s *Server) pluginTurnsToggleHTML(r *http.Request, p plugins.Plugin) (string, bool) {
	ts := s.pluginTurns()
	if ts == nil || p.IsServer() || p.OwnerTeam {
		return "", false
	}
	action := pluginsPath + "/" + strconv.FormatInt(p.ID, 10) + "/turns"
	if !p.Has(plugins.CapTurns) {
		return `<form method="POST" action="` + action + `" data-step-up-form data-plugin-turns="off">
<input type="hidden" name="on" value="1"><button type="submit" class="` + flowsQuietButton + `">Let it deliver turns to your agents</button></form>`, true
	}
	used := ""
	if n, err := ts.TurnsInWindow(r.Context(), p.ID); err == nil {
		used = `<span class="text-xs text-fg2" data-plugin-turns-used="` + strconv.Itoa(n) + `">` + strconv.Itoa(n) + ` of ` +
			strconv.Itoa(plugins.MaxTurnsPerHour) + ` turns in the last hour</span>`
	}
	if len(p.Capabilities) == 1 {
		return `<div class="flex flex-col gap-1" data-plugin-turns="on">` + used + `</div>`, false
	}
	return `<div class="flex flex-col gap-1" data-plugin-turns="on">` + used + `<form method="POST" action="` + action + `">
<input type="hidden" name="on" value="0"><button type="submit" class="` + flowsQuietButton + `">Stop it delivering turns</button></form></div>`, false
}

// pluginTurnsFieldHTML is the create form's turns box, drawn only on a server
// that can deliver a turn (pluginTurnServed).
func (s *Server) pluginTurnsFieldHTML() string {
	if !s.pluginTurnServed() {
		return ""
	}
	return pluginTurnsField
}

// pluginTurnsField is the create form's turns choice (plugins.CapTurns).
// Ticked with no other capability chosen, the token delivers turns ONLY (its
// data scope stored as none). Minting with it needs a fresh sign-in, as the
// card's Turn on does.
const pluginTurnsField = `<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg" data-testid="plugin-turns"><input type="checkbox" name="turns" value="1"> Delivers turns: the plugin may send a turn to your running agents, shown to them as data from it (needs a recent sign-in)</label>
`
