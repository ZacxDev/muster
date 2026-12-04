package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// READ-BACKS (internal/plugins readbacks.go; docs/plugins.md "Read-backs: is
// a post live?").
//
//	officer_post_readback{plugin, venue, draft_id? | post_ref? | text?, …}
//	    the officer asks its bound plugin whether a post is live and which
//	    account the plugin is signed in to; NOTHING IS SENT
//	POST /plugin/v1/readbacks/claim {limit}       the plugin collects them
//	POST /plugin/v1/readbacks/{id}/answer {…}     and answers each: the
//	    answer becomes one plugin.readback item in the officer's queue
//
// 🔴 ONLY THE OWNER'S OFFICER (dispatchOfficerTool binds the caller; the type's
// outbound_drafts grant, as officer_post_draft) AND THE OWNER'S PLUGIN BOUND
// TO IT (plugins.FileReadback); the plugin routes see only the presenting
// plugin's rows (CapMessages, as the draft routes).
// ---------------------------------------------------------------------------

// postReadbackToolDef is officer_post_readback's definition.
func postReadbackToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: officers.ToolPostReadback,
		Description: "Ask the plugin bound to your officer to READ BACK whether a post is live upstream, and which account its venue session is signed in to. " +
			"NOTHING IS SENT, retried or re-filed by this call: the plugin only reads. Name what to look for: draft_id (a draft you filed — muster hands the plugin its exact text, " +
			"target and any reference it was posted as), post_ref (a post's upstream id), or text (the exact text), and optionally the account you expect it on. " +
			"The answer arrives later as a " + plugins.ReadbackItemKind + " item in your queue: status found (with post_ref and url), absent (the plugin read both places it " +
			"checks and it is not there), or unknown (it could not tell), plus account_seen — the account the plugin's session is on — and account_matches when you named one. " +
			"If the plugin never answers, muster answers unknown itself (after " + strconv.Itoa(plugins.MaxReadbackAttempts) + " unanswered hand-outs, or " +
			plugins.ReadbackTTL.String() + " with no claim from the plugin). " +
			"Use it BEFORE asking your owner whether something was posted or which account is in use; escalate only when it answers unknown or contradicts what you expected. " +
			"At most " + strconv.Itoa(plugins.MaxReadbacksPerDay) + " a day and " + strconv.Itoa(plugins.MaxOpenReadbacks) + " unanswered.",
		Parameters: objSchema(map[string]any{
			"plugin":   strProp("The name of the plugin bound to your officer."),
			"venue":    strProp("Where the post is, as the plugin names it (\"x\"): 1-64 lower-case letters, digits, '.', '_' and '-'."),
			"draft_id": strProp("Optional: the id of a draft you filed (officer_post_draft's draft_id) whose post to look for."),
			"post_ref": strProp("Optional: the post's upstream reference. Send an X id as a JSON string (\"post_ref\": \"2122495152350453825\")."),
			"text": strProp("Optional: the exact text to look for, at most " + strconv.Itoa(plugins.MaxReadbackTextBytes) +
				" bytes (for a thread, its first part)."),
			"parent_ref": strProp("Optional: for a reply, the upstream reference of what it answers (the plugin reads that thread first)."),
			"account":    strProp("Optional: the account handle the post should be on (\"@example\"); the answer says whether the session is on it."),
			"project":    strProp("Optional: the project, as officer_post_draft names it."),
		}, "plugin", "venue")}
}

// officerPostReadback is officer_post_readback for instance a of officer o.
func (s *Server) officerPostReadback(ctx context.Context, a agents.Agent, o officers.Officer, arguments string) string {
	if !s.officerOutboundGranted(ctx, o) {
		return toolErr("%s is not one of officer %s's tools: its type does not grant %s", officers.ToolPostReadback, o.ID, builtin.CapOutboundDrafts)
	}
	var in struct {
		Plugin    string          `json:"plugin"`
		Venue     string          `json:"venue"`
		DraftID   json.RawMessage `json:"draft_id"`
		PostRef   json.RawMessage `json:"post_ref"`
		Text      string          `json:"text"`
		ParentRef json.RawMessage `json:"parent_ref"`
		Account   string          `json:"account"`
		Project   string          `json:"project"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil {
		return toolErr("arguments are {plugin, venue, draft_id?, post_ref?, text?, parent_ref?, account?, project?}: %v", err)
	}
	var refs [3]string
	for i, f := range []struct {
		name string
		raw  json.RawMessage
	}{{"draft_id", in.DraftID}, {"post_ref", in.PostRef}, {"parent_ref", in.ParentRef}} {
		v, err := plugins.DecodeRef(f.name, f.raw)
		if err != nil {
			return toolErr("%v", err)
		}
		refs[i] = strings.TrimSpace(v)
	}
	var draftID int64
	if refs[0] != "" {
		n, err := strconv.ParseInt(refs[0], 10, 64)
		if err != nil || n <= 0 {
			return toolErr("draft_id is the id officer_post_draft returned for one of your drafts")
		}
		draftID = n
	}
	rb, err := s.ext.Plugins.FileReadback(s.officerPrincipal(ctx, o.Owner), o.Owner, plugins.NewReadback{
		Officer: o.ID, Instance: a.Name, Plugin: in.Plugin, Venue: in.Venue, Account: in.Account, Project: in.Project,
		PostRef: refs[1], Text: in.Text, ParentRef: refs[2], DraftID: draftID})
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		return toolErr("plugin %q is not a live plugin of your owner's bound to officer %s", in.Plugin, o.ID)
	case errors.Is(err, plugins.ErrReadbackDailyCap):
		return toolErr("you have filed %d read-backs in the last 24 hours, the most allowed: wait", plugins.MaxReadbacksPerDay)
	case errors.Is(err, plugins.ErrReadbackOpenCap):
		return toolErr("%d of your read-backs are still unanswered, the most allowed: wait for their %s items", plugins.MaxOpenReadbacks, plugins.ReadbackItemKind)
	case errors.Is(err, plugins.ErrInvalid):
		return toolErr("%s", strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
	default:
		s.logger.Printf("officers: %s %s: %v", a.Name, officers.ToolPostReadback, err)
		return toolErr("the read-back could not be filed")
	}
	s.logger.Printf("officers: %s filed read-back %d (%s on %s)", a.Name, rb.ID, in.Venue, in.Plugin)
	return toolJSON(map[string]any{"readback_id": rb.ID, "status": rb.State,
		"note": "filed: the plugin reads and answers; its answer arrives as a " + plugins.ReadbackItemKind + " item naming readback_id " +
			strconv.FormatInt(rb.ID, 10) + ". Nothing is posted. Until it arrives, do not tell your owner whether the post is live."})
}

// handlePluginReadbackClaim is POST /plugin/v1/readbacks/claim {limit}: 200
// {readbacks: [...]}, each leased to the plugin for plugins.ReadbackLease
// (empty when none is waiting). It never waits.
func (s *Server) handlePluginReadbackClaim(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Limit int `json:"limit"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err == nil && len(strings.TrimSpace(string(body))) > 0 {
		err = json.Unmarshal(body, &in)
	}
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"limit": 1-5}`})
		return
	}
	p := pluginFromContext(r.Context())
	cs, err := s.ext.Plugins.ClaimReadbacks(r.Context(), p.ID, in.Limit)
	if err != nil {
		s.logger.Printf("plugins: plugin %d read-back claim: %v", p.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the claim could not be made"})
		return
	}
	if cs == nil {
		cs = []plugins.ReadbackClaim{}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"readbacks": cs})
}

// handlePluginReadbackAnswer is POST /plugin/v1/readbacks/{id}/answer
// {status, post_ref?, url?, account_seen?, detail}: 200 {readback_id, status,
// item_id}; a repeat answers the stored answer; 404 a read-back that is not
// this plugin's; 409 one it has not claimed; 400 a bad field.
func (s *Server) handlePluginReadbackAnswer(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such read-back"})
		return
	}
	var in plugins.ReadbackAnswer
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": `the body is {"status": "found"|"absent"|"unknown", "post_ref"?, "url"?, "account_seen"?, "detail"}`})
		return
	}
	p := pluginFromContext(r.Context())
	rb, _, err := s.ext.Plugins.AnswerReadback(r.Context(), p, id, in)
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such read-back"})
		return
	case errors.Is(err, plugins.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")})
		return
	case errors.Is(err, plugins.ErrReadbackNotClaimed):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "this read-back is not claimed by this plugin: claim it first (POST /plugin/v1/readbacks/claim)"})
		return
	case errors.Is(err, plugins.ErrOfficerUnavailable), errors.Is(err, builtin.ErrNotFound):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "the officer this plugin is bound to is not defined for its owner: nothing was recorded"})
		return
	default:
		s.logger.Printf("plugins: plugin %d read-back %d answer: %v", p.ID, id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the answer could not be recorded"})
		return
	}
	status := ""
	if rb.Answer != nil {
		status = rb.Answer.Status
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"readback_id": rb.ID, "status": status, "item_id": rb.AnswerItemID})
}

// sweepReadbacks is the read-backs' give-up timer, one pass of
// SweepOfficerAttention: the owners with a due read-back are read under the
// system scope (sys; ids only), and each owner's are answered unknown acting
// AS that owner (officerPrincipal), so the audit row and the officer's item
// are written under the owner's row-level security. Without it a read-back
// would be given up only when a filing or a claim happened to run the sweep.
func (s *Server) sweepReadbacks(ctx, sys context.Context) {
	if s.ext.Plugins == nil {
		return
	}
	owners, err := s.ext.Plugins.DueReadbackOwners(sys)
	if err != nil {
		s.logger.Printf("plugins: the due read-backs could not be read: %v", err)
		return
	}
	for _, owner := range owners {
		if err := s.ext.Plugins.SweepReadbacks(s.officerPrincipal(ctx, owner)); err != nil {
			s.logger.Printf("plugins: owner %d's due read-backs: %v", owner, err)
		}
	}
}
