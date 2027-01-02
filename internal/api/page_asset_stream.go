package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
)

// ---------------------------------------------------------------------------
// A PAGE'S VIDEO AND AUDIO, STREAMED (docs/pages.md "Assets";
// docs/design/pages.md "Streamed media").
//
// The page's frame has no network to muster, so the shell fetches each asset
// whole and hands it over as a Blob. A video then plays only once all of it
// has arrived. A STREAM is the one exception, and it is as narrow as a
// network grant can be:
//
//	GET /s/{token}/assets/{asset}/stream               the link's shell mints one (the token)
//	GET /pages/{id}/versions/{v}/assets/{asset}/stream  the owner's shell mints one (session)
//	GET /page-media/{cap}                               the frame's <video>/<audio> plays it
//
// The shell asks for a stream URL for a video or audio asset, and the SDK
// puts that URL in the element's src: the browser reads it in ranges (206),
// as it reads any video, and plays before the end has come.
//
// 🔴 THE CAP IS A CAPABILITY FOR ONE ASSET OF ONE PAGE, AND NOTHING ELSE. It
// names its kind (a link's or the owner's view), the user it acts as, the link
// (or the version), the page, the asset and its expiry, under an HMAC of the
// upload signing key in its own domain (pageMediaDomain), so it cannot be
// forged, widened or turned into any other credential. Each read checks it
// again AND re-reads what it names under that user's row-level security: the
// asset must still be one the version refers to (a link's: the page's
// CURRENT version), and a link's must still be LIVE — so revoking the link,
// deleting the page or publishing a version without the asset ends it at
// once, whatever its expiry. It reaches only video and audio.
//
// 🔴 IT CARRIES NO COOKIE'S AUTHORITY. The route reads no session, takes no
// write, and is served under the share link's own door (ViaPageLink): the
// cap's user's rows, for one read. Its bytes go out as every asset's do
// (servePageAsset: inert, its own type, an attachment under a sandbox CSP),
// and only to a media element or a fetch (AssetFetchDestOK).
//
// 🔴 THE FRAME'S POLICY DECIDES WHETHER IT IS USED. Until the content
// document's media-src names the stream's path (pages.MediaStreamAllowed),
// the shell asks for none, and all three routes answer 404: no cap is minted
// or served that the frame could not play (pageMediaStream).
//
// 🔴 A STREAM IS CORP cross-origin, every other asset response same-origin.
// Its reader is the <video> of a sandboxed frame whose origin is opaque, so
// same-origin would be refused by a browser enforcing CORP. The cap is the
// credential: cross-origin lets whoever holds the cap read that one asset,
// which a link's holder can already read through the link.
// ---------------------------------------------------------------------------

// pageMediaDomain separates a stream cap's HMAC from every other use of the
// upload signing key.
const pageMediaDomain = "muster-page-media-v1"

// pageMediaTTL is how long a stream cap holds: an evening's video, and no
// longer. A link's is also ended by the link's revocation (above).
const pageMediaTTL = 4 * time.Hour

// The cap's two kinds.
const (
	pageMediaLink  = "l"
	pageMediaOwner = "o"
)

// pageMediaCap is a stream cap's fields.
type pageMediaCap struct {
	Kind    string // pageMediaLink or pageMediaOwner
	User    int64  // whose rows it reads: the link's owner, or the viewer
	Ref     int64  // the link's id (a link's), 0 (the owner's)
	Page    int64
	Version int // the owner's view's version; 0 (current) for a link's
	Asset   string
	Exp     int64
}

// message is what the cap's HMAC covers: every field, dot-joined (no field
// holds a dot: numbers, a kind letter and an asset id's alphabet).
func (c pageMediaCap) message() string {
	return strings.Join([]string{c.Kind, strconv.FormatInt(c.User, 10), strconv.FormatInt(c.Ref, 10), strconv.FormatInt(c.Page, 10),
		strconv.Itoa(c.Version), c.Asset, strconv.FormatInt(c.Exp, 10)}, ".")
}

// mintPageMedia is c's cap, signed.
func mintPageMedia(sig uploads.Signer, c pageMediaCap) string {
	m := c.message()
	return m + "." + sig.Tag(pageMediaDomain, m)
}

// parsePageMedia reads and verifies a cap against now: ok only for a cap whose
// HMAC matches (checked FIRST, in constant time: nothing in it is believed
// before) and which has not expired.
func parsePageMedia(sig uploads.Signer, raw string, now time.Time) (pageMediaCap, bool) {
	i := strings.LastIndexByte(raw, '.')
	if i < 0 || len(raw) > 256 {
		return pageMediaCap{}, false
	}
	msg, tag := raw[:i], raw[i+1:]
	if !sig.TagOK(pageMediaDomain, msg, tag) {
		return pageMediaCap{}, false
	}
	f := strings.Split(msg, ".")
	if len(f) != 7 {
		return pageMediaCap{}, false
	}
	var c pageMediaCap
	var err error
	num := func(s string) int64 {
		n, e := strconv.ParseInt(s, 10, 64)
		if e != nil && err == nil {
			err = e
		}
		return n
	}
	c.Kind, c.User, c.Ref, c.Page, c.Version, c.Asset, c.Exp = f[0], num(f[1]), num(f[2]), num(f[3]), int(num(f[4])), f[5], num(f[6])
	switch {
	case err != nil, c.User <= 0, c.Page <= 0, !uploads.ValidPublicID(c.Asset), now.Unix() >= c.Exp:
		return pageMediaCap{}, false
	case c.Kind == pageMediaLink && c.Ref > 0 && c.Version == 0:
	case c.Kind == pageMediaOwner && c.Ref == 0 && c.Version > 0:
	default:
		return pageMediaCap{}, false
	}
	return c, true
}

// pageMediaStream reports whether a view under pol (the page's own policy,
// pages.PolicyFor of its granted capabilities: Server.pagePolicy) offers
// streams: the server can mint them (an upload store, whose key signs them)
// and THAT page's content policy lets its media elements play them
// (pages.MediaStreamAllowed). 🔴 THE POLICY IS READ, NEVER WIDENED, HERE.
// No capability names pages.MediaStreamSource yet — PolicyFor builds the CSP
// without knowing which origin the content is served on (muster's own, or
// the public pages listener's), and the stream source must name it — so
// every page's policy reads false today and each asset is handed over whole;
// a capability that adds the source turns it on for its page here.
func (s *Server) pageMediaStream(pol pages.Policy) bool {
	return s.ext.Uploads != nil && pages.MediaStreamAllowed(pageContentPolicy(pol))
}

// pageContentPolicy is the content policy the stream decision reads, of a
// view's policy (a var: a test names one that plays streams).
var pageContentPolicy = func(pol pages.Policy) string { return pol.CSP }

func (s *Server) registerPageMediaRoutes(mux Mux) {
	mux.HandleFunc("GET "+pages.SharePrefix+"{token}/assets/{asset}/stream", s.requirePageLink(s.handlePageLinkMediaMint))
	mux.HandleFunc("GET "+pagesPath+"/{id}/versions/{v}/assets/{asset}/stream", s.requireSession(s.handleOwnerPageMediaMint))
	mux.HandleFunc("GET "+pages.MediaStreamPath+"{cap}", s.requirePageMediaCap(s.handlePageMedia))
}

// writeMediaMint answers a mint: the stream's URL (a path: the frame resolves
// it against its own document, on this origin) and when it ends.
func (s *Server) writeMediaMint(w http.ResponseWriter, c pageMediaCap) {
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, map[string]any{"url": pages.MediaStreamPath + mintPageMedia(s.ext.Uploads.Signer, c), "expires": c.Exp})
}

// handlePageLinkMediaMint is GET /s/{token}/assets/{asset}/stream: a stream
// cap for a video or audio asset the link's page's current version refers to.
func (s *Server) handlePageLinkMediaMint(w http.ResponseWriter, r *http.Request) {
	l, _ := pageLinkOf(r.Context())
	// Off unless the frame may play a stream: no cap is minted that nothing
	// could use.
	if !s.pageMediaStream(s.pagePolicy(r.Context(), l.PageID, false)) {
		refusePageLink(w, "asset")
		return
	}
	a, err := s.ext.Pages.VersionAsset(r.Context(), l.PageID, 0, r.PathValue("asset"))
	if err != nil || !pages.IsMedia(a.ContentType) {
		refusePageLink(w, "asset")
		return
	}
	s.writeMediaMint(w, pageMediaCap{Kind: pageMediaLink, User: l.OwnerID, Ref: l.ID, Page: l.PageID, Asset: a.PublicID,
		Exp: s.now().Add(pageMediaTTL).Unix()})
}

// handleOwnerPageMediaMint is GET /pages/{id}/versions/{v}/assets/{asset}/stream:
// a stream cap for a video or audio asset version v of the caller's page
// refers to, acting as the caller.
func (s *Server) handleOwnerPageMediaMint(w http.ResponseWriter, r *http.Request) {
	if s.ext.Uploads == nil {
		http.NotFound(w, r)
		return
	}
	a, ok := s.ownerVersionAsset(w, r)
	if !ok {
		return
	}
	if !s.pageMediaStream(s.pagePolicy(r.Context(), a.PageID, true)) {
		http.NotFound(w, r)
		return
	}
	p, _ := authz.From(r.Context())
	v, _ := strconv.Atoi(r.PathValue("v"))
	if !pages.IsMedia(a.ContentType) || p.UserID <= 0 {
		http.NotFound(w, r)
		return
	}
	s.writeMediaMint(w, pageMediaCap{Kind: pageMediaOwner, User: p.UserID, Page: a.PageID, Version: v, Asset: a.PublicID,
		Exp: s.now().Add(pageMediaTTL).Unix()})
}

// pageMediaCapKey carries a verified stream cap to handlePageMedia.
type pageMediaCapKey struct{}

// requirePageMediaCap is the stream route's door: an AUTH WRAPPER like
// requirePageLink, whose credential is the cap in the path. It answers 404
// unless streams are on and the cap verifies (its HMAC, then its expiry; an
// owner's cap is never served on the public pages listener), and only then
// admits the cap's user through the share link's own door (ViaPageLink) for
// the handler's one read, with the cap on the context.
func (s *Server) requirePageMediaCap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.pagesOn() || s.ext.Uploads == nil {
			http.NotFound(w, r)
			return
		}
		c, ok := parsePageMedia(s.ext.Uploads.Signer, r.PathValue("cap"), s.now())
		if !ok || (c.Kind == pageMediaOwner && viaPagesPublic(r)) {
			http.NotFound(w, r)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), pageMediaCapKey{}, c))
		s.admit(w, r, next, s.principalFor(r.Context(), c.User, authz.ViaPageLink))
	}
}

// handlePageMedia is GET /page-media/{cap}: the stream a cap names, ranged.
func (s *Server) handlePageMedia(w http.ResponseWriter, r *http.Request) {
	c, ok := r.Context().Value(pageMediaCapKey{}).(pageMediaCap)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	// Streams are the page's to play: its own policy, read now (a cap minted
	// while they were on reads nothing once they are off).
	if !s.pageMediaStream(s.pagePolicy(ctx, c.Page, c.Kind == pageMediaOwner)) {
		http.NotFound(w, r)
		return
	}
	if c.Kind == pageMediaLink {
		l, err := s.ext.Pages.Link(ctx, c.Page, c.Ref)
		if err != nil || l.State != pages.LinkLive || l.OwnerID != c.User {
			refusePageLink(w, "asset")
			return
		}
		s.serveLinkAsset(w, r, l, c.Asset, true)
		return
	}
	a, err := s.ext.Pages.VersionAsset(ctx, c.Page, c.Version, c.Asset)
	if err != nil || !pages.IsMedia(a.ContentType) {
		http.NotFound(w, r)
		return
	}
	s.servePageAsset(w, r, a, true, pageAssetCacheControl, nil)
}
