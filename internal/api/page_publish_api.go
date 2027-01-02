package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/pages"
)

// ---------------------------------------------------------------------------
// POST /api/pages/{id}/versions — a SCRIPT of the page owner's publishes the
// page's next version (docs/pages.md "Publishing a version over the API"): a
// cron job that keeps a dashboard current, holding the owner's personal
// token. The same checks and caps as page_update (pageVersionInput), the
// same answer (pageSizeLine, withPageNotes).
//
// 🔴 THE RESPONSES API'S DOOR, EXACTLY (requirePersonalTokenOnly's): the
// owner's own personal API token only. The shared hook token and every other
// bearer are 403, a session or none 401, and a page that is not the caller's
// own — another person's, or a team's — is the 404 of no such page.
//
// 🔴 QUIET BY DEFAULT, AND ALWAYS ROLLING. A scheduled refresh does not buzz
// the owner ("notify": true sends page_update's push, under its toggle and
// a bucket of this token's own); and it never fills the page: every API
// publish makes the page rolling (Store.AddVersionAsOwner), with no opt-out.
// ---------------------------------------------------------------------------

// pagePublishAPIPath is the route.
const pagePublishAPIPath = "/api/pages/{id}/versions"

// PagePublishNeedPersonalToken is the body for any credential but the page
// owner's own personal token: 403 for another bearer, 401 for none.
const PagePublishNeedPersonalToken = "publishing a page's version over the API takes its owner's own personal API token (mst_…, minted at " +
	accountTokensPath + "); the shared hook token, a session and agent, officer, mirror and plugin credentials are refused"

// requirePersonalTokenToPublish is requirePersonalTokenOnly's door, refusing
// in this route's own words.
func (s *Server) requirePersonalTokenToPublish(next http.HandlerFunc) http.HandlerFunc {
	return s.requirePersonalTokenOnlySaying(PagePublishNeedPersonalToken, next)
}

// The two 409s' error_code, so a script tells them apart: a stale
// if_version (re-read the page and try again) and a rolling page none of
// whose older versions may be dropped (a retry does not help).
const (
	pagePublishStale = "stale_version"
	pagePublishFull  = "page_full"
)

// pagePublishMaxBody bounds the request: page_update's own bound (the blocks
// as sent, up to pages.MaxBlocksInputBytes, and room for the rest), so a
// version one door takes the other takes too. Past it: 413.
const pagePublishMaxBody = mirror.MaxMCPRequestBytes

// pagePublishBody is the request.
type pagePublishBody struct {
	Title *string `json:"title"`
	pageExtrasInput
	Blocks    json.RawMessage `json:"blocks"`
	Notify    bool            `json:"notify"`
	IfVersion *int            `json:"if_version"`
	// Capabilities, when present, ASKS the owner for them after the version is
	// published (page_caps.go requestPageCaps): never a grant.
	Capabilities *pageCapsInput `json:"capabilities"`
}

// handlePagePublishAPI answers 201 {page_id, version, title, size,
// summary?, cover?, preview?, preview_video?, preview_shows, preview_notes?,
// theme_notes?, phone_notes?, layout_notes?} (withPageExtras, withPagePreview,
// withPageNotes). A request with no blocks publishes the current ones again.
func (s *Server) handlePagePublishAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, ok := personalTokenPrincipal(ctx)
	if !ok {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PagePublishNeedPersonalToken})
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
	// Not the caller's own page: the 404 of no such page, before the body
	// is read. The store's own owner check, under the row lock, decides.
	if _, ok := s.ownPage(ctx, p, id); !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		return
	}
	in, bad, code := readPagePublishBody(w, r)
	if bad != "" {
		s.writeJSON(w, code, map[string]any{"error": bad})
		return
	}
	title, blocks, size, refusal := pageVersionInput(in.Title, false, in.Blocks, &in.pageExtrasInput)
	if refusal != "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": refusal})
		return
	}
	video, notes, err := s.pagePreviewVideo(ctx, pages.Creator{AsOwner: p.UserID}, id, in.PreviewVideo)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errPreviewVideoUnread) {
			code = http.StatusBadGateway
		} else if errors.Is(err, errPreviewVideoBusy) {
			code = http.StatusServiceUnavailable
		}
		s.writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	// A capability request is checked BEFORE anything is published, so a bad
	// allowlist publishes nothing.
	if in.Capabilities != nil {
		if _, err := pages.ParseCaps(in.Capabilities.Capabilities, in.Capabilities.Origins, s.pageSelfHosts()); err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "capabilities: " + strings.TrimPrefix(err.Error(), pages.ErrCaps.Error()+": ")})
			return
		}
	}
	tok, _ := apiTokenFromContext(ctx)
	pg, v, err := s.ext.Pages.AddVersionAsOwner(ctx, id, title, blocks, size, pages.OwnerPublish{
		By: pagePublishLabel(tok.Name), IfVersion: in.IfVersion, Summary: in.Summary, Cover: in.Cover, Preview: in.Preview, PreviewVideo: video,
		CurrentBlocks: blocks == nil})
	if err != nil {
		var stale *pages.StaleVersionError
		switch {
		case errors.As(err, &stale):
			s.writeJSON(w, http.StatusConflict, map[string]any{"error": "if_version is " + strconv.Itoa(*in.IfVersion) +
				", and the page's current version is " + strconv.Itoa(stale.Current) + ": nothing was published",
				"error_code": pagePublishStale, "current_version": stale.Current})
		case errors.Is(err, pages.ErrNotFound):
			s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		case errors.Is(err, pages.ErrTooMany):
			s.writeJSON(w, http.StatusConflict, map[string]any{"error": strings.TrimPrefix(err.Error(), pages.ErrTooMany.Error()+": "),
				"error_code": pagePublishFull})
		case errors.Is(err, pages.ErrInvalid):
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), pages.ErrInvalid.Error()+": ")})
		default:
			s.logger.Printf("pages: publish api: page %d: %v", id, err)
			s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the version could not be published"})
		}
		return
	}
	s.pageLiveWake(pg.ID)
	s.phonePagesChanged(pg.OwnerID)
	if in.Notify {
		s.pageUpdated(pagePublishSender(p.UserID, tok.ID), pageUpdatedRef{id: pg.ID, owner: pg.OwnerID, version: v.Version, title: pg.Title,
			creator: pg.Creator, from: pagePublishFrom(tok.Name)})
	}
	out := s.withPagePreview(ctx, withPageExtras(withPageNotes(map[string]any{"page_id": pg.ID, "version": v.Version, "title": pg.Title,
		"size": pageSizeLine(v.SizeBytes)}, blocks), v), v, notes)
	if in.Capabilities != nil {
		// The owner is ASKED (a card, or the page's screen); the answer's
		// "capabilities" says what is pending and what the page has.
		by := pagePublishLabel(tok.Name)
		req, bad := s.requestPageCaps(ctx, attention.Asker{System: true, Label: by}, toolCaller{}, pg, by, *in.Capabilities)
		if bad != "" {
			req = map[string]any{"error": bad}
		}
		delete(req, "next")
		delete(req, "page_id")
		out["capabilities"] = req
	}
	s.writeJSON(w, http.StatusCreated, out)
}

// readPagePublishBody reads the request under pagePublishMaxBody (413 past
// it) as one JSON object of pagePublishBody's fields; any other field is
// refused (400), so a misspelt if_version can never publish unguarded.
func readPagePublishBody(w http.ResponseWriter, r *http.Request) (pagePublishBody, string, int) {
	var in pagePublishBody
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, pagePublishMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return in, "the request is larger than " + strconv.Itoa(pagePublishMaxBody>>10) + " KiB: a version's blocks are at most " +
				strconv.Itoa(pages.MaxVersionBytes>>10) + " KiB", http.StatusRequestEntityTooLarge
		}
		return in, "the request could not be read", http.StatusBadRequest
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, "the body is one JSON object {title?, summary?, cover?, preview?, preview_video?, blocks?, notify?, if_version?, capabilities?}: " + err.Error(), http.StatusBadRequest
	}
	if dec.More() {
		return in, "the body is one JSON object, and something follows it", http.StatusBadRequest
	}
	return in, "", 0
}

// pagePublishLabel is an API version's created_by: "API", with the token's
// name when it has one.
func pagePublishLabel(token string) string {
	if token = strings.TrimSpace(token); token != "" {
		return "API (token " + token + ")"
	}
	return "API"
}

// pagePublishFrom is who an API version's push names.
func pagePublishFrom(token string) string {
	if token = strings.TrimSpace(token); token != "" {
		return "your API token " + truncate(pushLine(token), notifySenderMax)
	}
	return "the API"
}

// pagePublishSender is an API publish's page_updated bucket: its personal
// token's own (the owner's, for a token not on the request), never an
// agent's or a session's.
func pagePublishSender(owner, token int64) string {
	if token > 0 {
		return "api-token:" + strconv.FormatInt(token, 10)
	}
	return "api-owner:" + strconv.FormatInt(owner, 10)
}
