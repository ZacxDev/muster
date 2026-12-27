package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/askattach"
	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
)

// ---------------------------------------------------------------------------
// A PAGE'S AUTHOR ASSETS (internal/pages asset.go, migrations 0164 and 0260;
// docs/pages.md "Assets"): images, video, audio, 3D models, scripts,
// stylesheets, fonts, WebAssembly and data files the page's author or owner
// attaches, which its blocks show and its script uses.
//
//	POST /mirror/pages/{id}/assets        a mirror host sends a session's file (mirror token)
//	POST /api/pages/{id}/assets           the page's OWNER sends one (personal token; page_asset_api.go)
//	GET  /s/{token}/assets/{asset}        the link's shell reads one (the token)
//	GET  /pages/{id}/versions/{v}/assets/{asset}   the owner's shell reads one (session)
//
// Each GET answers a Range (206) as well as the whole file, and a video or
// audio asset can also be streamed to the frame (page_asset_stream.go).
//
// 🔴 ONLY THE PAGE'S AUTHOR, OR ITS OWNER, ADDS ONE. The mirror POST acts as
// a pages.Creator — the mirror token's HOST — and every store call is scoped
// to the pages that creator made (as the page tools are), under the owner's
// row-level security: another creator's page, the same owner's included,
// reads as missing. The API POST acts as the OWNER (pages.Creator AsOwner,
// their personal token): any page they own, and no one else's.
//
// 🔴 THE BYTES ARE CHECKED HERE, WHATEVER SENT THEM: the type SNIFFED from them
// (pages.SniffAsset) must be an asset type, and the type declared
// (Content-Type), when one is, one the bytes may be; at most pages.MaxAssetBytes (guard one, its
// own 413 code asset_too_large), and within the page's room under
// pages.MaxAssetBytesPerPage (guard two, page_assets_full) — both before a
// byte is read when the length is known, and held while it streams; and
// AddAsset counts the page's total again under the page row's lock.
//
// 🔴 READ BACK ONLY BY THE SHELL, AS THE VERSION'S: each GET serves an asset
// only when the version it names refers to it (Store.VersionAsset) — a
// link's, its page's CURRENT version; the owner's, version v — so a page
// reads no other page's asset and a revoked link reads none
// (requirePageLink). The bytes go out inert (pages.SetAssetHeaders: their
// own type, an attachment, nosniff, a sandbox CSP), same-origin only
// (Cross-Origin-Resource-Policy), and only to a fetch (pages.AssetFetchDestOK).
//
// CACHED, BECAUSE AN ID'S BYTES NEVER CHANGE: an asset is never rewritten (a
// new file is a new id), so each response may be kept by the browser for a
// year, immutable (pageAssetCacheControl) — private, never a shared cache's.
// A link's reads are also capped per link (pageAssetLimit), as its submits
// and uploads are.
// ---------------------------------------------------------------------------

// The two asset refusals a sender branches on, each its own guard's.
const (
	pageAssetTooLargeCode = "asset_too_large"
	pageAssetsFullCode    = "page_assets_full"
)

func (s *Server) registerPageAssetRoutes(mux Mux) {
	mux.HandleFunc("GET "+pages.SharePrefix+"{token}/assets/{asset}", s.requirePageLink(s.handlePageLinkAsset))
	mux.HandleFunc("GET "+pagesPath+"/{id}/versions/{v}/assets/{asset}", s.requireSession(s.handleOwnerPageAsset))
	mux.HandleFunc("POST /mirror/pages/{id}/assets", s.requireMirrorHostToken(s.handleMirrorPageAsset))
	mux.HandleFunc("POST "+pageAssetAPIPath, s.requirePersonalTokenToAttachAsset(s.handlePageAssetAPI))
	s.registerPageMediaRoutes(mux)
}

// pageAssetCacheControl is every asset response's Cache-Control: an id's bytes
// never change, so the browser keeps it; private, so no shared cache does.
const pageAssetCacheControl = "private, max-age=31536000, immutable"

// pageAssetThrottled is the answer to one viewer past their read cap on a
// link (pageAssetLimit, per link and client address).
const pageAssetThrottled = "Too many files read through this link for now. Try again in a minute."

// pageAssetBytesPerLinkMinute is the floor of how many bytes of assets one
// link may serve in a minute, all its viewers together: what bounds the
// bandwidth a link holder can draw (pageAssetLimit alone allows 600 reads).
const pageAssetBytesPerLinkMinute = 2 << 30

// pageAssetBudgetViews is how many whole cold views of a page at its asset
// cap (pages.MaxAssetBytesPerPage) a link's minute holds at least.
const pageAssetBudgetViews = 4

// pageAssetByteBudget, when set (> 0, a test's), is the per-link byte budget
// in force in place of pageAssetBudget's.
var pageAssetByteBudget int

// pageAssetBudget is the per-link byte budget in force: the floor, or
// pageAssetBudgetViews whole views of a full page, whichever is more — and
// never less than one whole asset at its cap, so every asset can be served
// whole (a read over the budget is refused outright, bounded_window.spend).
// It scales with the caps (MUSTER_PAGES_ASSET_MAX_BYTES and
// MUSTER_PAGES_ASSETS_MAX_BYTES).
func pageAssetBudget() int {
	if pageAssetByteBudget > 0 {
		return pageAssetByteBudget
	}
	return int(max(pageAssetBytesPerLinkMinute, pageAssetBudgetViews*pages.MaxAssetBytesPerPage, pages.MaxAssetBytes))
}

// pageAssetOverBudget is the answer to a link past its byte budget.
const pageAssetOverBudget = "This page's files have been downloaded a lot through this link in the last minute. Try again in a minute."

// takeLinkRead counts one read of link l's files (an asset, or its preview's
// picture) by r's address; false past pageAssetLimit.
func (s *Server) takeLinkRead(l pages.Link, r *http.Request) bool {
	return s.pageState.assets.take(strconv.FormatInt(l.ID, 10)+"|"+clientIP(r), s.now(), pageLimitWindow, pageAssetLimit)
}

// spendLinkBytes counts n bytes of link l's files about to be served, every
// viewer's together; false past pageAssetBudget.
func (s *Server) spendLinkBytes(l pages.Link, n int64) bool {
	return s.pageState.assetBytes.spend(strconv.FormatInt(l.ID, 10), s.now(), pageLimitWindow, int(n), pageAssetBudget())
}

// throttlePageLink is the answer to a read past one of those two limits.
func throttlePageLink(w http.ResponseWriter, route, msg string) {
	metrics.PageLinkRequests.WithLabelValues(route, "throttled").Inc()
	w.Header().Set("Retry-After", "60")
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, msg, http.StatusTooManyRequests)
}

// handlePageLinkAsset is GET /s/{token}/assets/{asset}: an asset the link's
// page's CURRENT version refers to (a Range of it too).
func (s *Server) handlePageLinkAsset(w http.ResponseWriter, r *http.Request) {
	l, _ := pageLinkOf(r.Context())
	s.serveLinkAsset(w, r, l, r.PathValue("asset"), false)
}

// serveLinkAsset serves asset publicID of link l's page's current version,
// under the link's two limits: the fetch route's, and (stream) the media
// stream's (page_asset_stream.go).
func (s *Server) serveLinkAsset(w http.ResponseWriter, r *http.Request, l pages.Link, publicID string, stream bool) {
	// Guard one, the reads: per link AND client address, so one viewer's
	// reads never throttle another's (a cold view of a page reads each of its
	// assets once; a played video reads one AssetRangeChunk at a time).
	if !s.takeLinkRead(l, r) {
		throttlePageLink(w, "asset", pageAssetThrottled)
		return
	}
	a, err := s.ext.Pages.VersionAsset(r.Context(), l.PageID, 0, publicID)
	if err != nil || s.ext.Uploads == nil || (stream && !pages.IsMedia(a.ContentType)) {
		if err != nil && !errors.Is(err, pages.ErrNotFound) {
			s.logger.Printf("pages: link %d: read an asset: %v", l.ID, err)
		}
		refusePageLink(w, "asset")
		return
	}
	// Guard two, the bytes: per link, every viewer together, counted before
	// the bytes are served — the RANGE's length for a ranged read, the whole
	// size otherwise — so a link cannot draw more than pageAssetByteBudget a
	// minute however many addresses read it, and a played video spends what
	// it plays, not its whole size at every seek.
	if s.servePageAsset(w, r, a, stream, pageAssetCacheControl, s.spendAsset(w, l, "asset")) {
		countPageLink("asset")
	}
}

// spendAsset is servePageAsset's spend for link l: its byte budget, answering
// the refusal itself, counted as route's.
func (s *Server) spendAsset(w http.ResponseWriter, l pages.Link, route string) func(int64) bool {
	return func(n int64) bool {
		if s.spendLinkBytes(l, n) {
			return true
		}
		throttlePageLink(w, route, pageAssetOverBudget)
		return false
	}
}

// handleOwnerPageAsset is GET /pages/{id}/versions/{v}/assets/{asset}: an
// asset version v of the caller's page refers to (a Range of it too).
func (s *Server) handleOwnerPageAsset(w http.ResponseWriter, r *http.Request) {
	a, ok := s.ownerVersionAsset(w, r)
	if !ok {
		return
	}
	s.servePageAsset(w, r, a, false, pageAssetCacheControl, nil)
}

// ownerVersionAsset reads the asset /pages/{id}/versions/{v}/assets/{asset}
// names, answering 404 itself when it cannot.
func (s *Server) ownerVersionAsset(w http.ResponseWriter, r *http.Request) (pages.Asset, bool) {
	id, ok := pageIDParam(r)
	n, err := strconv.Atoi(r.PathValue("v"))
	if !s.pagesOn() || s.ext.Uploads == nil || !ok || err != nil || n <= 0 {
		http.NotFound(w, r)
		return pages.Asset{}, false
	}
	a, err := s.ext.Pages.VersionAsset(r.Context(), id, n, r.PathValue("asset"))
	if err != nil {
		if !errors.Is(err, pages.ErrNotFound) {
			s.logger.Printf("pages: page %d: read an asset of version %d: %v", id, n, err)
		}
		http.NotFound(w, r)
		return pages.Asset{}, false
	}
	return a, true
}

// pageAssetBytesPerSecond is the slowest a viewer may read an asset before the
// response's write deadline cuts it off (servePageAsset): a 200 MiB file has
// about 27 minutes.
const pageAssetBytesPerSecond = 128 << 10

// servePageAsset streams asset a (or the Range the request names) from the
// upload store, inert (pages.SetAssetHeaders). spend, when set, is asked for
// the bytes first and answers the refusal itself when it says no. cache is its
// Cache-Control.
//
// 🔴 ONLY THE SHELL'S FETCH (or, on the stream route, the frame's media
// element) MAY READ IT: a request the browser says is a script, a style, a
// frame or a navigation is refused before anything is read
// (pages.AssetFetchDestOK), so a page's JavaScript asset can never run as a
// script of muster's origin, nor any asset render as a page there.
func (s *Server) servePageAsset(w http.ResponseWriter, r *http.Request, a pages.Asset, stream bool, cache string, spend func(int64) bool) bool {
	h := w.Header()
	// 🔴 THE ANSWER VARIES BY HOW THE BROWSER FETCHES IT. The shell's fetch
	// is served and kept a year (pageAssetCacheControl); without Vary the
	// browser's cache then hands that same response to a NAVIGATION of the
	// same URL (opened in a tab: a download) without asking — so the gate
	// below would never see it. Vary makes a navigation, a <script> or a
	// frame a different cache entry, which reaches this gate.
	h.Add("Vary", "Sec-Fetch-Dest")
	h.Add("Vary", "Sec-Fetch-Mode")
	if !pages.AssetFetchDestOK(r.Header.Get("Sec-Fetch-Dest"), stream) {
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		http.Error(w, pageAssetWrongDest, http.StatusForbidden)
		return false
	}
	off, n, ranged, full := pages.AssetRange(r.Header.Get("Range"), a.Size)
	if !ranged && !full {
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(a.Size, 10))
		h.Set("Cache-Control", "no-store")
		http.Error(w, "The range asked for is not in the file.", http.StatusRequestedRangeNotSatisfiable)
		return false
	}
	if !ranged {
		off, n = 0, a.Size
	}
	setHeaders := func() int {
		pages.SetAssetHeaders(h, a, uploads.Disposition(uploads.Serving{ContentType: a.ContentType}, a.Filename), stream)
		h.Set("Cache-Control", cache)
		h.Set("Content-Length", strconv.FormatInt(n, 10))
		if ranged {
			h.Set("Content-Range", "bytes "+strconv.FormatInt(off, 10)+"-"+strconv.FormatInt(off+n-1, 10)+"/"+strconv.FormatInt(a.Size, 10))
			return http.StatusPartialContent
		}
		return http.StatusOK
	}
	// A HEAD is answered from the row: no byte is served, so none is spent
	// and the store is not opened.
	if r.Method == http.MethodHead {
		w.WriteHeader(setHeaders())
		return true
	}
	if spend != nil && !spend(n) {
		return false
	}
	key := uploads.PageObjectKeyFor(a.PageID, a.PublicID)
	var body io.ReadCloser
	var err error
	if ranged {
		// 🔴 THE STORED OBJECT MUST BE THE ROW'S SIZE, for a range as for the
		// whole: a range computed from a row that disagrees with its object
		// would serve the wrong bytes, so a mismatch fails closed.
		var size int64
		if size, err = s.ext.Uploads.Objects.Stat(r.Context(), key); err == nil && size != a.Size {
			err = fmt.Errorf("the object is %d bytes, its row says %d", size, a.Size)
		}
		if err == nil {
			body, err = s.ext.Uploads.Objects.GetRange(r.Context(), key, off, n)
		}
	} else {
		var size int64
		body, size, err = s.ext.Uploads.Objects.Get(r.Context(), key)
		if err == nil && size != a.Size {
			body.Close()
			err = fmt.Errorf("the object is %d bytes, its row says %d", size, a.Size)
		}
	}
	if err != nil {
		s.logger.Printf("pages: page %d: open asset %s: %v", a.PageID, loggedID(a.PublicID), err)
		http.Error(w, "The file could not be read. Try again later.", http.StatusBadGateway)
		return false
	}
	defer body.Close()
	status := setHeaders()
	// A large file to a slow viewer outlasts a listener's write timeout (the
	// public pages listener's): this response's own deadline is its size at
	// pageAssetBytesPerSecond, and never shorter than a minute.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Minute + time.Duration(n/pageAssetBytesPerSecond)*time.Second))
	w.WriteHeader(status)
	_, _ = io.Copy(w, body)
	return true
}

// A page asset upload's minimum-rate rule (uploads.Progress): it has as long
// as it keeps arriving — at most pageAssetUploadIdle with no byte, and on
// average at least pageAssetUploadMinRate once pageAssetUploadGrace has
// passed — so a 200 MiB video on a slow line has the time it needs, and a
// sender that stalls or trickles is cut off (408 too_slow) within about a
// minute of falling behind, freeing its upload slot. Vars: a test shortens
// them.
var (
	pageAssetUploadIdle    = time.Minute
	pageAssetUploadGrace   = time.Minute
	pageAssetUploadMinRate = int64(64 << 10)
)

// pageAssetProgress is the rule for one upload on w, on the server's clock:
// each byte moves the connection's read deadline to pageAssetUploadIdle on.
func (s *Server) pageAssetProgress(w http.ResponseWriter) *uploads.Progress {
	rc := http.NewResponseController(w)
	return &uploads.Progress{Idle: pageAssetUploadIdle, Grace: pageAssetUploadGrace, MinRate: pageAssetUploadMinRate, Now: s.now,
		Extend: func(d time.Time) { _ = rc.SetReadDeadline(d) }}
}

// pageAssetWrongDest is the refusal of an asset read as anything but the
// shell's fetch or a media element's (pages.AssetFetchDestOK).
const pageAssetWrongDest = "This file is read by its page, not opened directly."

// handleMirrorPageAsset is POST /mirror/pages/{id}/assets?filename=<name>: a
// mirror host's muster-mirror sends one file of the calling session's
// (X-Muster-Claude-Session, which this host must list running now) as one of
// page id's assets — a page made from this HOST.
func (s *Server) handleMirrorPageAsset(w http.ResponseWriter, r *http.Request) {
	t, _ := r.Context().Value(mirrorHostCtxKey{}).(mirror.Token)
	if _, ok := s.mirrorSessionOf(r.Context(), t.Host, strings.TrimSpace(r.Header.Get(mirrorSessionHeader))); !ok {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": "name the calling session (" + mirrorSessionHeader + "): one this host lists running now"})
		return
	}
	// The label is only the asset row's created_by (scoping is the host's):
	// the host's name, never a session's display name (no name rule here).
	s.storePageAsset(w, r, pages.Creator{MirrorHost: t.Host, Label: "a session on " + t.Host})
}

// pageAssetFull is the page cap's refusal in words: room bytes left.
func pageAssetFull(room int64) string {
	if room <= 0 {
		return "this page's assets are limited to " + askattach.CapSize(pages.MaxAssetBytesPerPage) + " in all, and it has no room left; delete one it no longer uses (page_asset_delete)"
	}
	return "this page's assets are limited to " + askattach.CapSize(pages.MaxAssetBytesPerPage) + " in all; it has room for " +
		uploads.HumanSize(room) + " more"
}

// storePageAsset stores the request body as one asset of c's page {id} and
// answers askattach.PageAsset with 201.
func (s *Server) storePageAsset(w http.ResponseWriter, r *http.Request, c pages.Creator) {
	refuse := func(status int, code, msg string) {
		s.writeJSON(w, status, map[string]any{"error": msg, "code": code})
	}
	if !s.pagesOn() {
		refuse(http.StatusNotFound, "pages_off", "shareable pages are not on for this server (MUSTER_PAGES)")
		return
	}
	if why := s.askUploadsOff(); why != "" {
		refuse(http.StatusNotFound, "uploads_off", "file uploads are off on this muster (its upload store is not configured), so a page cannot carry files")
		return
	}
	id, ok := pageIDParam(r)
	if !ok {
		refuse(http.StatusNotFound, "not_found", "no such page")
		return
	}
	svc := s.ext.Uploads
	limit := pages.MaxAssetBytes
	tooLarge := askattach.AssetTooLarge(limit)
	// Guard one: the asset's own cap, before a byte is read when its length
	// is known (and held while it streams, below).
	if r.ContentLength > limit {
		refuse(http.StatusRequestEntityTooLarge, pageAssetTooLargeCode, tooLarge)
		return
	}
	declared := pages.NormalizeAssetType(r.Header.Get("Content-Type"))
	if declared != "" && !pages.AssetTypeAllowed(declared) {
		refuse(http.StatusUnsupportedMediaType, "unsupported_media_type", "the file was sent as "+declared+"; a page asset is "+pages.AssetTypesSentence)
		return
	}
	ctx := r.Context()
	room, err := s.ext.Pages.AssetRoom(ctx, c, id)
	if err != nil {
		s.pageAssetStoreRefusal(w, id, err)
		return
	}
	// Guard two: the page's room under its cap.
	if room <= 0 || r.ContentLength > room {
		refuse(http.StatusRequestEntityTooLarge, pageAssetsFullCode, pageAssetFull(room))
		return
	}
	owner := requestOwner(ctx)
	leave, err := s.uploadLimits.enter(owner)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		refuse(http.StatusTooManyRequests, "busy", UploadBusy)
		return
	}
	defer leave()
	// No fixed deadline: the body is held to a minimum rate instead
	// (pageAssetProgress), which also bounds the store write it feeds.
	max := min(limit, room)
	st, err := svc.PutPageAsset(ctx, http.MaxBytesReader(w, r.Body, limit+1), r.URL.Query().Get("filename"), id, max,
		func(head []byte) (string, error) { return pages.SniffAsset(head, declared) }, s.pageAssetProgress(w))
	if err != nil {
		var refused *uploads.RefusedTypeError
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &refused):
			msg := strings.TrimPrefix(refused.Reason, pages.ErrAssetType.Error()+": ")
			refuse(http.StatusUnsupportedMediaType, "unsupported_media_type", msg)
		case errors.Is(err, uploads.ErrTooLarge) && room < limit:
			refuse(http.StatusRequestEntityTooLarge, pageAssetsFullCode, pageAssetFull(room))
		case errors.Is(err, uploads.ErrTooLarge), errors.As(err, &tooBig):
			refuse(http.StatusRequestEntityTooLarge, pageAssetTooLargeCode, tooLarge)
		case errors.Is(err, uploads.ErrEmpty):
			refuse(http.StatusBadRequest, "empty", UploadEmpty)
		case isTimeout(err):
			refuse(http.StatusRequestTimeout, "too_slow", UploadTooSlow)
		default:
			s.logger.Printf("pages: page %d: store an asset: %v", id, err)
			refuse(http.StatusBadGateway, "store_failed", UploadStoreFailed)
		}
		return
	}
	a, err := s.ext.Pages.AddAsset(ctx, c, id, pages.Asset{PublicID: st.PublicID, Filename: st.Filename, ContentType: st.ContentType, Size: st.Size})
	if err != nil {
		// Stored but not recorded: take it back, so no object outlives its row
		// (the page's own deletion lists its prefix, so a failure here is
		// still removed with it).
		if objErr, rerr := svc.Revoke(context.WithoutCancel(ctx), st.PublicID); rerr != nil || objErr != nil {
			metrics.PageUploadRollbackFailures.Inc()
			s.logger.Printf("pages: page %d: an unrecorded asset %s could not be taken back (row: %v; object: %v); it is removed with its page",
				id, loggedID(st.PublicID), rerr, objErr)
		}
		s.pageAssetStoreRefusal(w, id, err)
		return
	}
	s.logger.Printf("pages: page %d: %s attached asset %s type=%s bytes=%d", id, c.Label, loggedID(a.PublicID), a.ContentType, a.Size)
	s.writeJSON(w, http.StatusCreated, pageAssetRecord(a))
}

// pageAssetStoreRefusal answers a store refusal of an asset write.
func (s *Server) pageAssetStoreRefusal(w http.ResponseWriter, id int64, err error) {
	switch {
	case errors.Is(err, pages.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such page: " + strconv.FormatInt(id, 10) + " (attach files only to a page you made)", "code": "not_found"})
	case errors.Is(err, pages.ErrClosing):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "page " + strconv.FormatInt(id, 10) + " is being deleted", "code": "not_found"})
	case errors.Is(err, pages.ErrTooMany):
		s.writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": strings.TrimPrefix(err.Error(), pages.ErrTooMany.Error()+": "), "code": pageAssetsFullCode})
	case errors.Is(err, pages.ErrAssetType):
		s.writeJSON(w, http.StatusUnsupportedMediaType, map[string]any{"error": strings.TrimPrefix(err.Error(), pages.ErrAssetType.Error()+": "), "code": "unsupported_media_type"})
	default:
		s.logger.Printf("pages: page %d: record an asset: %v", id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the asset could not be recorded; try again", "code": "error"})
	}
}

// pageAssetRecord is an asset as its sender and the tools are told of it.
func pageAssetRecord(a pages.Asset) askattach.PageAsset {
	return askattach.PageAsset{ID: a.PublicID, Ref: a.Ref(), Name: a.Filename, Type: a.ContentType, Size: a.Size}
}

// pageAssetUse is how a block shows asset a.
func pageAssetUse(a pages.Asset) string {
	r := a.Ref()
	switch pages.AssetKindOf(a.ContentType) {
	case pages.KindVideo:
		return `markdown: ![what it shows](` + r + `) — html: <video src="` + r + `" controls playsinline></video>`
	case pages.KindAudio:
		return `markdown: ![what it is](` + r + `) — html: <audio src="` + r + `" controls></audio>`
	case pages.KindScript:
		return `html: <script src="` + r + `"></script> (it runs in its place, in order with the page's own scripts)`
	case pages.KindStyle:
		return `html: <link rel="stylesheet" href="` + r + `">`
	case pages.KindFont:
		return `html: <style>@font-face{font-family:F;src:url(` + r + `)}</style>`
	case pages.KindImage:
		return `markdown: ![what it shows](` + r + `) — html: <img src="` + r + `" alt="what it shows">`
	}
	return `script: const bytes = await muster.assetBytes("` + r + `") (an ArrayBuffer), or const {url} = await muster.asset("` + r + `") — name it by its whole ref, which is what makes it the version's`
}

// --- the tools ----------------------------------------------------------------

const (
	pageAssetUploadTool = askattach.PageAssetTool
	pageAssetDeleteTool = "page_asset_delete"
)

// pageAssetToolDefs are the asset tools.
func pageAssetToolDefs() []agents.ToolDef {
	id := intProp("The page's id, as page_create returned it.", 1, 1<<53)
	one, all := askattach.CapSize(pages.MaxAssetBytes), askattach.CapSize(pages.MaxAssetBytesPerPage)
	return []agents.ToolDef{
		{Type: "function", Name: pageAssetUploadTool,
			Description: "Attach a file from your working directory to one of your pages: an image (PNG, JPEG, WebP, GIF, AVIF, SVG), video (MP4, WebM), " +
				"audio (MP3, Ogg, WAV, AAC/M4A, FLAC), 3D model (.glb, .gltf, OBJ/MTL, STL, USDZ), JavaScript, CSS, WebAssembly, JSON, CSV, text or font, " +
				"at most " + one + " each and " + all + " per page. Returns its ref (asset:<id>) and how to use it: ![what it shows](asset:<id>) in " +
				"markdown (an image, video or audio), or in an html block <img src=\"asset:<id>\">, <video src=\"asset:<id>\" controls>, " +
				"<script src=\"asset:<id>\">, <link rel=\"stylesheet\" href=\"asset:<id>\">, or muster.asset(id) / muster.assetBytes(id) from the " +
				"page's script; then publish a version that uses it with page_update. It is served with the page, to whoever can " +
				"open it, and kept while any version of the page uses it. Attach after page_create: a new page has no assets yet.",
			Parameters: objSchema(map[string]any{
				"page_id":      id,
				"path":         strProp("The file, relative to your working directory (or absolute inside it)."),
				"content_type": strProp("Its type (e.g. image/png, video/mp4, audio/mpeg, model/gltf-binary, text/javascript, text/css); from the file's extension when omitted. It must be a type the file's bytes may be."),
				"asset_id":     strProp("Set by muster-mirror once it has sent the file; leave it out."),
			}, "page_id")},
		{Type: "function", Name: pageAssetDeleteTool,
			Description: "Delete one of a page's assets that no version of the page uses any more (an asset a version uses is kept with it). Frees its room under the page's " + all + ".",
			Parameters: objSchema(map[string]any{
				"page_id":  id,
				"asset_id": strProp("The asset's id (the part of its ref after asset:)."),
			}, "page_id", "asset_id")},
	}
}

// pageAssetIn reads page_asset_upload's or page_asset_delete's arguments.
func pageAssetIn(arguments string) (id int64, assetID, path string, bad string) {
	var in struct {
		PageID  int64  `json:"page_id"`
		AssetID string `json:"asset_id"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil || in.PageID <= 0 {
		return 0, "", "", toolErr("page_id is required: the id page_create returned")
	}
	return in.PageID, strings.TrimPrefix(strings.TrimSpace(in.AssetID), pages.AssetScheme), strings.TrimSpace(in.Path), ""
}

// pageAssetsMirrorOnly is a dispatched agent's answer from either asset tool.
const pageAssetsMirrorOnly = "attaching files to a page with this tool is available from mirrored sessions only; with your owner's personal API token, " +
	"`muster page asset add <page-id> <file>` attaches one from where you run (an image can also be inline, as a data: URI)"

// toolPageAssetUpload is page_asset_upload as it reaches muster: with
// asset_id, the file muster-mirror already sent (POST
// /mirror/pages/{id}/assets) — reported, once it is checked to be an asset of
// a page this caller made. With only a path, nothing here can read the file:
// the session's muster-mirror is older than page assets.
//
// A dispatched agent is not offered the asset tools (mirrorTools offers them,
// agentTools does not); one that calls them anyway is told
// pageAssetsMirrorOnly.
func (s *Server) toolPageAssetUpload(ctx context.Context, caller toolCaller, c pages.Creator, arguments string) string {
	id, assetID, path, bad := pageAssetIn(arguments)
	if bad != "" {
		return bad
	}
	if assetID == "" {
		if path == "" {
			return toolErr("path is required: the file to attach, in your working directory")
		}
		if why := s.askUploadsOff(); why != "" {
			return toolErr("file uploads are off on this muster (its upload store is not configured), so a page cannot carry files; use data: URIs")
		}
		return toolErr("this host's muster-mirror did not send the file (it is older than page assets): update muster-mirror on this host")
	}
	a, err := s.ext.Pages.AssetFor(ctx, c, id, assetID)
	if err != nil {
		if errors.Is(err, pages.ErrNotFound) {
			if _, perr := s.ext.Pages.PageFor(ctx, c, id); perr != nil {
				return pageToolRefusal("read", id, perr)
			}
			return toolErr("no such asset on page %d: %s", id, assetID)
		}
		s.logger.Printf("pages: page %d: read asset %s: %v", id, loggedID(assetID), err)
		return toolErr("the asset could not be read")
	}
	out := map[string]any{"page_id": id, "asset_id": a.PublicID, "ref": a.Ref(), "name": a.Filename, "type": a.ContentType, "size": a.Size,
		"use":  pageAssetUse(a),
		"next": "Publish a version that uses " + a.Ref() + " with page_update{page_id: " + strconv.FormatInt(id, 10) + ", blocks}; until a version uses it, no one sees it."}
	return toolJSON(out)
}

// toolPageAssetDelete deletes an asset no version uses, and its bytes.
func (s *Server) toolPageAssetDelete(ctx context.Context, c pages.Creator, arguments string) string {
	id, assetID, _, bad := pageAssetIn(arguments)
	if bad != "" {
		return bad
	}
	if assetID == "" {
		return toolErr("asset_id is required")
	}
	a, err := s.ext.Pages.DeleteAsset(ctx, c, id, assetID)
	switch {
	case errors.Is(err, pages.ErrAssetInUse):
		return toolErr("%s", strings.TrimPrefix(err.Error(), pages.ErrAssetInUse.Error()+": "))
	case errors.Is(err, pages.ErrNotFound):
		if _, perr := s.ext.Pages.PageFor(ctx, c, id); perr != nil {
			return pageToolRefusal("read", id, perr)
		}
		return toolErr("no such asset on page %d: %s", id, assetID)
	case err != nil:
		s.logger.Printf("pages: page %d: delete asset %s: %v", id, loggedID(assetID), err)
		return toolErr("the asset could not be deleted")
	}
	if svc := s.ext.Uploads; svc != nil {
		if objErr, rerr := svc.Revoke(ctx, a.PublicID); rerr != nil || objErr != nil {
			// The asset's row is gone, so nothing serves it. Its upload row
			// (if the revoke failed) and its bytes go with the page: its delete
			// revokes every live upload under the page's prefix (Store.Files)
			// and sweeps the prefix.
			s.logger.Printf("pages: page %d: asset %s deleted, its bytes not (row: %v; object: %v)", id, loggedID(a.PublicID), rerr, objErr)
		}
	}
	return toolJSON(map[string]any{"page_id": id, "asset_id": a.PublicID, "deleted": true})
}

// pageAssetsView is page_get's view of a page's assets.
func pageAssetsView(list []pages.Asset) ([]map[string]any, int64) {
	out := make([]map[string]any, 0, len(list))
	var total int64
	for _, a := range list {
		total += a.Size
		out = append(out, map[string]any{"asset_id": a.PublicID, "ref": a.Ref(), "name": a.Filename, "type": a.ContentType, "size": a.Size})
	}
	return out, total
}
