package api

import (
	"net/http"

	"github.com/ZacxDev/muster/internal/apitokens"
)

// ---------------------------------------------------------------------------
// THE OFFICER-ITEMS-READ KEY (scope officer-items-read, migration 0250;
// docs/auth.md "Token scopes").
//
// A scheduled job that only REPORTS one officer's latest work (a daily status
// page showing the officer's newest summary) needs to read that officer's
// items and nothing else. Before this the narrowest key that could was an
// officer-relay key, which also reads contacts and templates and can QUEUE
// items for a second officer.
//
//	GET /api/token-officer-items?status=&limit=   the bound officer's items (GET …/defs/{officer}/items'
//	                                              JSON; limit clamped to relayListMax)
//
// 🔴 THE KEY IS BOUND TO ONE OFFICER, AND THE ROUTE NAMES NONE. The officer
// is stored on the token row when the owner approves the request
// (api_tokens.relay_read_officer, 0232's column; relay_queue_officer is
// always NULL for this scope, api_tokens_relay_officers); the handler takes
// it from the AUTHENTICATED key, so there is no officer id in a path or query
// to forge.
//
// 🔴 ONE ROUTE, READ ONLY, EVEN AGAINST A FULL KEY (explicitScopeRoutes),
// and this key reaches nothing else (tokenScopeRoutes): no contacts, no
// templates, no queue, no answer, resolve or pause. The door
// (requirePersonalTokenOnlySaying) refuses the hook token, sessions, agents,
// mirrors, plugins and devices before that.
// ---------------------------------------------------------------------------

// tokenOfficerItemsPath is the scope's one route.
const tokenOfficerItemsPath = "/api/token-officer-items"

// tokenOfficerItemsRoutesText is the scope's route, as its words name it.
const tokenOfficerItemsRoutesText = "GET " + tokenOfficerItemsPath

// TokenOfficerItemsNeedKey is the door's refusal: 403 for another bearer, 401 for none.
const TokenOfficerItemsNeedKey = "this route takes an officer-items-read access key (mst_…, requested with " +
	"`muster token request --scope officer-items-read --read-officer …`); " +
	"a full-access key, the shared hook token, a session and agent, officer, mirror and plugin credentials are refused"

func (s *Server) registerTokenOfficerItemsRoutes(mux Mux) {
	mux.HandleFunc("GET "+tokenOfficerItemsPath, s.requireOfficerItemsKey(s.handleTokenOfficerItems))
}

// requireOfficerItemsKey is the scope's door: a personal token only (the
// scope check runs in admitAPIToken), anything else refused in the scope's
// words.
func (s *Server) requireOfficerItemsKey(next http.HandlerFunc) http.HandlerFunc {
	return s.requirePersonalTokenOnlySaying(TokenOfficerItemsNeedKey, next)
}

// handleTokenOfficerItems answers the bound officer's items exactly as GET
// …/defs/{officer}/items answers them (writeOfficerItems, the ONE reader),
// at most relayListMax.
func (s *Server) handleTokenOfficerItems(w http.ResponseWriter, r *http.Request) {
	p, ok := personalTokenPrincipal(r.Context())
	tok, has := apiTokenFromContext(r.Context())
	// The handler's own check, behind admitAPIToken's scope check: an
	// officer-items-read key of this owner, bound to one officer and no
	// queue officer.
	if !ok || !has || tok.ID <= 0 || tok.Scope != apitokens.ScopeOfficerItemsRead ||
		tok.UserID != p.UserID || apitokens.ItemsReadOfficerRefusal(tok.RelayReadOfficer, tok.RelayQueueOfficer) != nil {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": TokenOfficerItemsNeedKey})
		return
	}
	if s.officerStore == nil {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "the built-in officer store is off: it needs a database (DATABASE_URL)"})
		return
	}
	s.writeOfficerItems(w, r, p.UserID, tok.RelayReadOfficer, 0, relayListMax)
}
