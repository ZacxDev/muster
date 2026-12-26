package api

import (
	"net/http"

	"github.com/ZacxDev/muster/internal/pages"
)

// ---------------------------------------------------------------------------
// POST /api/pages/{id}/assets?filename=<name> — the page OWNER attaches a file
// to one of their pages over the API (docs/pages.md "Assets"): a script, or a
// dispatched agent handed the owner's token, that has the file where it
// runs. `muster page asset add <id> <file>` is its client. The body is the
// file's bytes; Content-Type, when set, is its declared type.
//
// 🔴 THE PUBLISH API'S DOOR, EXACTLY (requirePersonalTokenOnly's): the owner's
// own personal API token only. The shared hook token and every other bearer
// are 403, a session or none 401, and a page that is not the caller's own —
// another person's, or a team's — is the 404 of no such page (ownPage, then
// the store's own owner scope under the page row's lock: pages.Creator
// AsOwner).
//
// The same checks as a session's file (storePageAsset): the bytes sniffed,
// the declared type matched, the asset's and the page's caps, the count.
// It answers 201 with the asset's record (askattach.PageAsset).
// ---------------------------------------------------------------------------

// pageAssetAPIPath is the route.
const pageAssetAPIPath = "/api/pages/{id}/assets"

// PageAssetNeedPersonalToken is the body for any credential but the page
// owner's own personal token.
const PageAssetNeedPersonalToken = "attaching a file to a page over the API takes its owner's own personal API token (mst_…, minted at " +
	accountTokensPath + "); the shared hook token, a session and agent, officer, mirror and plugin credentials are refused"

// requirePersonalTokenToAttachAsset is requirePersonalTokenOnly's door, refusing
// in this route's own words.
func (s *Server) requirePersonalTokenToAttachAsset(next http.HandlerFunc) http.HandlerFunc {
	return s.requirePersonalTokenOnlySaying(PageAssetNeedPersonalToken, next)
}

// handlePageAssetAPI stores the body as one asset of the caller's page {id}.
func (s *Server) handlePageAssetAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, ok := personalTokenPrincipal(ctx)
	if !ok {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PageAssetNeedPersonalToken})
		return
	}
	if !s.pagesOn() {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "shareable pages are off on this server", "code": "pages_off"})
		return
	}
	id, ok := pageIDParam(r)
	if !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound, "code": "not_found"})
		return
	}
	// Not the caller's own page: the 404 of no such page, before a byte of
	// the body is read. The store's owner scope, under the row lock, decides.
	if _, ok := s.ownPage(ctx, p, id); !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound, "code": "not_found"})
		return
	}
	tok, _ := apiTokenFromContext(ctx)
	s.storePageAsset(w, r, pages.Creator{AsOwner: p.UserID, Label: pagePublishLabel(tok.Name)})
}
