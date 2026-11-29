package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// ---------------------------------------------------------------------------
// GET /api/pages/{id}/responses?after_id=N[&limit=M] — a page's responses for
// a SCRIPT of its owner's (docs/pages.md "Reading responses over the API"):
// the same items page_responses hands an agent, as plain JSON, with the same
// cursor. A scheduled host job's page, for instance, is made by its host, so
// no agent and no live session can read what its viewers send; the job's own
// script, holding its owner's personal token, can.
//
// 🔴 THE OWNER'S OWN CREDENTIAL ONLY: a personal API token (mst_…) or a
// signed-in session. The shared hook token acts as user 1 and is held by every
// hook script on every host, so it is REFUSED here (403), and so is every
// other bearer credential (agent, officer, mirror host, plugin): none of them
// is a person reading their own page. A page that is not the caller's own —
// another person's, or a team's — answers 404, so its existence does not
// show.
// ---------------------------------------------------------------------------

// pageResponsesAPIPath is the route.
const pageResponsesAPIPath = "/api/pages/{id}/responses"

// PageResponsesNeedPersonalToken is the 403 body for any credential but the
// page owner's own personal token or session.
const PageResponsesNeedPersonalToken = "reading a page's responses over the API takes its owner's own personal API token (mst_…, minted at " +
	accountTokensPath + ") or a signed-in session; the shared hook token and agent, officer, mirror and plugin credentials are refused"

// pageResponsesNotFound is the one 404 body: no such page, or not yours.
const pageResponsesNotFound = "no such page"

// requirePageOwnerCredential admits a personal API token or a browser session
// and nothing else: a plugin- or device-shaped bearer gets its usual 401
// shape refusal, and any other bearer that is not a personal token is refused
// 403 before any lookup, whatever its value (so the refusal says nothing about
// whether it was a right one).
func (s *Server) requirePageOwnerCredential(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tok, ok := s.personalTokenFor(r); ok {
			s.admitAPIToken(w, r, next, tok)
			return
		}
		// A plugin- or device-shaped credential gets the one shape refusal
		// every other door gives it (401), as it would from admit.
		if s.refusePluginTokenElsewhere(w, r, authz.ViaSession) || s.refuseDeviceTokenElsewhere(w, r, authz.ViaSession) {
			return
		}
		// hookTokenFromRequest is read ONLY to refuse: any other bearer (the
		// shared hook token above all) never authenticates here.
		if hookTokenFromRequest(r) != "" {
			s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PageResponsesNeedPersonalToken})
			return
		}
		s.requireSession(next)(w, r)
	}
}

// handlePageResponsesAPI answers {page_id, count, responses, next_after_id,
// more?}: at most limit (1 to pageResponsesMax, default pageResponsesMax)
// responses with an id above after_id, oldest first, cut at one read's byte
// bound as page_responses is.
func (s *Server) handlePageResponsesAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, ok := authz.From(ctx)
	if !ok || p.Team || p.UserID <= 0 || (p.Via != authz.ViaToken && p.Via != authz.ViaSession) {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PageResponsesNeedPersonalToken})
		return
	}
	if !s.pagesOn() {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "shareable pages are off on this server"})
		return
	}
	id, ok := pageIDParam(r)
	if !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		return
	}
	q := r.URL.Query()
	after := int64(0)
	if v := q.Get("after_id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "after_id is a whole number, 0 or more"})
			return
		}
		after = n
	}
	limit := pageResponsesMax
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > pageResponsesMax {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "limit is 1 to " + strconv.Itoa(pageResponsesMax)})
			return
		}
		limit = n
	}
	pg, err := s.ext.Pages.Page(ctx, id)
	if err != nil || pg.OwnerID != p.UserID {
		if err != nil && !errors.Is(err, pages.ErrNotFound) {
			s.logger.Printf("pages: responses api: page %d: %v", id, err)
		}
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		return
	}
	resps, err := s.ext.Pages.Responses(ctx, pg.ID, after, limit)
	if err != nil {
		s.logger.Printf("pages: responses api: responses of %d: %v", pg.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the responses could not be read"})
		return
	}
	items, next, cut := cutPageResponses(resps, after, func(x pages.Response) string { return s.pageResponseJSON(ctx, x) })
	raw := make([]json.RawMessage, 0, len(items))
	for _, it := range items {
		raw = append(raw, json.RawMessage(it))
	}
	out := map[string]any{"page_id": pg.ID, "count": len(raw), "responses": raw, "next_after_id": next}
	if cut {
		out["more"] = true
	}
	s.writeJSON(w, http.StatusOK, out)
}
