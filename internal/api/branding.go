package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/branding"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// INSTANCE BRANDING — THE SERVER'S LOGO AND DISPLAY NAME (internal/branding,
// instance_branding, migration 0105; docs/branding.md).
//
// An admin uploads a logo and sets a name on Account → Server appearance
// (appearance.go). muster draws them in the header and on the sign-in page,
// uses the logo's icons for the favicon, the installed app and Web Push, and
// publishes both at GET /api/instance for the apps' server switcher.
//
// 🔴 THE READS ARE PUBLIC, BY DESIGN, AND HOLD NOTHING PER-USER.
// GET /api/instance and GET /brand/* are served with no session: the sign-in
// page draws the logo before anyone signs in, and an app reads the name and
// icon of a server it has not signed in to yet. What they serve is the one
// server-wide row an admin chose to publish.
//
// 🔴 THE WRITES ARE AN ADMIN'S, CHECKED TWICE. PUT /api/instance/branding,
// DELETE /api/instance/branding/logo and DELETE /api/instance/branding/app-icon
// are requireAdminRole (a browser session whose principal is an admin, from
// muster's own pages), and the store refuses any caller that is not an admin
// before it acts as the system (branding.PG.Apply). No write route takes a
// machine credential.
// ---------------------------------------------------------------------------

// The routes.
const (
	InstancePath      = "/api/instance"
	BrandingPath      = "/api/instance/branding"
	BrandingLogoPath  = "/api/instance/branding/logo"
	BrandingIconPath  = "/api/instance/branding/app-icon"
	BrandLogoPath     = ui.BrandLogoPath
	BrandIcon192Path  = ui.BrandIcon192Path
	BrandIcon512Path  = ui.BrandIcon512Path
	brandingAccountID = "branding"
)

// brandingBodyLimit is the most a PUT body may be: two 1 MiB files (the logo
// and the app icon) plus room for the multipart framing and the other fields.
// A larger body is refused while it is read (http.MaxBytesReader), before it
// is parsed or buffered; each file's own cap (branding.MaxUploadBytes) is
// checked on the bytes read.
const brandingBodyLimit = 2*branding.MaxUploadBytes + 64<<10

// errBodyTooLarge is the refusal of a body over brandingBodyLimit — distinct
// from branding.ErrTooLarge, the file's own cap, so a client (and a test) can
// tell which guard answered.
var errBodyTooLarge = &branding.Error{Code: "body_too_large", Msg: "the upload is larger than 2 MiB"}

// The cache lifetimes. Every link muster publishes to /brand/* — the pages,
// the manifest, Web Push and the instance document — carries ?v=<etag>
// (ui.Brand.Versioned), so a new logo is a new URL.
//
// 🔴 ONLY THAT URL IS LONG-CACHED. A request whose v is the current ETag names
// these exact bytes forever, so it is immutable for 30 days. A request with no
// v, or a stale one, is answered with the current image under no-cache: a CDN
// (which caches .png by default) or a browser must revalidate it, so a logo
// changed or reset at the origin is never served old from an edge for a day.
// The ETag still answers that revalidation with a 304. A 404 is no-cache too.
// The instance document is short so a renamed server shows within minutes.
const (
	// brandImageVersioned is 30 days, not the year static assets get: a logo is
	// admin content that may be withdrawn, and a reset does not reach a copy a
	// CDN or browser already holds, so the window a withdrawn logo stays
	// reachable at its old ?v= URL is bounded by this.
	brandImageVersioned   = "public, max-age=2592000, immutable"
	brandImageUnversioned = "no-cache"
	instanceMaxAge        = "public, max-age=300"
	// brandCacheTTL is how long a server reuses the row it read. A write on
	// this server refreshes it at once; another replica sees it within this.
	brandCacheTTL = 30 * time.Second
	// brandLoadTimeout bounds one read of the row.
	brandLoadTimeout = time.Second
)

func (s *Server) registerBrandingRoutes(mux Mux) {
	mux.HandleFunc("GET "+InstancePath, s.handleInstance)
	mux.HandleFunc("GET "+BrandLogoPath, s.handleBrandLogo)
	mux.HandleFunc("GET "+BrandIcon192Path, s.handleBrandIcon192)
	mux.HandleFunc("GET "+BrandIcon512Path, s.handleBrandIcon512)
	mux.HandleFunc("PUT "+BrandingPath, s.requireAdminRole(s.handleBrandingPut))
	mux.HandleFunc("DELETE "+BrandingLogoPath, s.requireAdminRole(s.handleBrandingLogoDelete))
	mux.HandleFunc("DELETE "+BrandingIconPath, s.requireAdminRole(s.handleBrandingIconDelete))
}

// brandCache is the last row read, shared by every render on this server.
type brandCache struct {
	mu  sync.Mutex
	val branding.Branding
	at  time.Time
	ok  bool
}

// instanceBranding is the server's branding: the cached row when it is fresh,
// else the store's. No store, or a failed first read, is "nothing set" (the
// built-in mark), and a failed read keeps the last row read for a TTL.
func (s *Server) instanceBranding(ctx context.Context) branding.Branding {
	if s.ext.Branding == nil {
		return branding.Branding{}
	}
	c := &s.brand
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok && s.now().Sub(c.at) < brandCacheTTL {
		return c.val
	}
	// Bounded: the sign-in page draws the brand, and it is the one page that
	// must render while the rest of the app is refusing (login.go) — a
	// database that does not answer costs it a second, then the built-in mark.
	lctx, cancel := context.WithTimeout(ctx, brandLoadTimeout)
	defer cancel()
	b, err := s.ext.Branding.Load(lctx)
	if err != nil {
		// Kept for a TTL too, so a database that is down costs one bounded
		// read per brandCacheTTL, not one per page.
		s.logger.Printf("branding: load: %v (keeping the last row read)", err)
		c.at, c.ok = s.now(), true
		return c.val
	}
	c.val, c.at, c.ok = b, s.now(), true
	return b
}

// brandingStored records b, just written, as the cached row.
func (s *Server) brandingStored(b branding.Branding) {
	c := &s.brand
	c.mu.Lock()
	c.val, c.at, c.ok = b, s.now(), true
	c.mu.Unlock()
}

// uiBrand is the branding as the pages draw it.
func (s *Server) uiBrand(ctx context.Context) ui.Brand {
	b := s.instanceBranding(ctx)
	return ui.Brand{Name: b.Name, ETag: b.ETag, LogoShowsName: b.LogoShowsName, ThemeETag: s.themeETag(ctx)}
}

// --- GET /api/instance ----------------------------------------------------------

// InstanceDoc is GET /api/instance: the server's display name and logo, for
// the apps' server switcher (docs/branding.md#the-instance-document). The
// field names are a contract with the Android app.
type InstanceDoc struct {
	Name *string       `json:"name"`
	Logo *InstanceLogo `json:"logo"`
	// Theme is the server's theme (docs/ui-kit.md#the-theme): always present,
	// the default preset when none was chosen. Added after the Android
	// contract's two fields, which it does not change.
	Theme *InstanceTheme `json:"theme"`
}

// InstanceLogo is the logo's three images (paths on this server, each with
// ?v=<etag> exactly as the pages link them) and the ETag that changes
// whenever any of them does.
type InstanceLogo struct {
	URL     string `json:"url"`
	Icon192 string `json:"icon192"`
	Icon512 string `json:"icon512"`
	ETag    string `json:"etag"`
}

func instanceDoc(b branding.Branding) InstanceDoc {
	var d InstanceDoc
	if b.Name != "" {
		name := b.Name
		d.Name = &name
	}
	if b.HasLogo() {
		ub := ui.Brand{ETag: b.ETag}
		d.Logo = &InstanceLogo{URL: ub.Versioned(BrandLogoPath), Icon192: ub.Versioned(BrandIcon192Path), Icon512: ub.Versioned(BrandIcon512Path), ETag: b.ETag}
	}
	return d
}

func (s *Server) handleInstance(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", instanceMaxAge)
	d := instanceDoc(s.instanceBranding(r.Context()))
	d.Theme = s.instanceTheme(r.Context())
	s.writeJSON(w, http.StatusOK, d)
}

// --- GET /brand/* ---------------------------------------------------------------

func (s *Server) handleBrandLogo(w http.ResponseWriter, r *http.Request) {
	s.serveBrandImage(w, r, func(b branding.Branding) []byte { return b.Logo })
}

func (s *Server) handleBrandIcon192(w http.ResponseWriter, r *http.Request) {
	s.serveBrandImage(w, r, func(b branding.Branding) []byte { return b.Icon192 })
}

func (s *Server) handleBrandIcon512(w http.ResponseWriter, r *http.Request) {
	s.serveBrandImage(w, r, func(b branding.Branding) []byte { return b.Icon512 })
}

// serveBrandImage writes one of the logo's PNGs, or 404 when no logo is set
// (the pages then draw the built-in mark and never link here).
//
// 🔴 THE HEADERS ARE THE IMAGE'S OWN, SET HERE, NOT LEFT TO THE DEFAULTS. The
// bytes are muster's re-encoded PNG, never the upload, but the response still
// says so three ways: Content-Type image/png, nosniff (no browser may read it
// as anything else) and a CSP of default-src 'none' (opened directly, it runs
// and loads nothing).
func (s *Server) serveBrandImage(w http.ResponseWriter, r *http.Request, pick func(branding.Branding) []byte) {
	b := s.instanceBranding(r.Context())
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	if !b.HasLogo() {
		// Not cached: a logo uploaded a moment later must show.
		h.Set("Cache-Control", "no-cache")
		http.NotFound(w, r)
		return
	}
	etag := `"` + b.ETag + `"`
	h.Set("ETag", etag)
	// A stale v is not redirected: it is the current image, revalidated.
	if r.URL.Query().Get("v") == b.ETag {
		h.Set("Cache-Control", brandImageVersioned)
	} else {
		h.Set("Cache-Control", brandImageUnversioned)
	}
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "image/png")
	_, _ = w.Write(pick(b))
}

// etagMatches reports whether an If-None-Match header names etag: "*", or a
// comma-separated list holding it, weak (W/) or strong — If-None-Match uses
// the weak comparison (RFC 9110 13.1.2).
func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == etag {
			return true
		}
	}
	return false
}

// --- PUT /api/instance/branding, DELETE /api/instance/branding/logo -------------

func (s *Server) handleBrandingPut(w http.ResponseWriter, r *http.Request) {
	if s.ext.Branding == nil {
		s.brandingRefuse(w, r, http.StatusServiceUnavailable, "no_store", "this server has no database to keep the branding in")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, brandingBodyLimit)
	// Every part is held in memory (the body is already capped), so nothing
	// spills to a temporary file.
	if err := r.ParseMultipartForm(brandingBodyLimit); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.brandingRefuseErr(w, r, errBodyTooLarge)
			return
		}
		s.brandingRefuse(w, r, http.StatusBadRequest, "bad_form", "send multipart/form-data with a logo file, an app_icon file and/or a name")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	var c branding.Change
	if vals, ok := r.MultipartForm.Value["name"]; ok {
		raw := strings.Join(vals, "")
		name, err := branding.NormalizeName(raw)
		if err != nil {
			// 🔴 A NAME STORED BEFORE THE RULE IS KEPT, NOT RE-JUDGED. The
			// Account form sends the stored name back on every save, so a name
			// the rule now refuses (say, with a direction mark, allowed before
			// #660) would otherwise block saving the logo, the app icon and the
			// checkbox for good. A name byte-identical to the stored one is kept
			// as it is; any change to it is checked in full.
			stored, lerr := s.ext.Branding.Load(r.Context())
			if lerr != nil || stored.Name == "" || raw != stored.Name {
				s.brandingRefuseErr(w, r, err)
				return
			}
			name = stored.Name
		}
		c.Name = &name
	}
	if vals, ok := r.MultipartForm.Value[logoShowsNameField]; ok {
		v, err := parseLogoShowsName(vals)
		if err != nil {
			s.brandingRefuseErr(w, r, err)
			return
		}
		c.LogoShowsName = &v
	}
	if fh := filePart(r.MultipartForm, "logo"); fh != nil {
		data, err := readPart(fh)
		if err != nil {
			s.brandingRefuse(w, r, http.StatusBadRequest, "bad_form", "the logo could not be read")
			return
		}
		img, err := branding.Process(data)
		if err != nil {
			s.brandingRefuseErr(w, r, err)
			return
		}
		c.Logo = &img
	}
	// The app icon goes through the logo's own pipeline (ProcessIcon), so it
	// is refused with the same codes.
	if fh := filePart(r.MultipartForm, appIconField); fh != nil {
		data, err := readPart(fh)
		if err != nil {
			s.brandingRefuse(w, r, http.StatusBadRequest, "bad_form", "the app icon could not be read")
			return
		}
		icon, err := branding.ProcessIcon(data)
		if err != nil {
			s.brandingRefuseErr(w, r, err)
			return
		}
		c.AppIcon = &icon
	}
	if c.Name == nil && c.Logo == nil && c.AppIcon == nil && c.LogoShowsName == nil {
		s.brandingRefuse(w, r, http.StatusBadRequest, "empty", "send a logo file, an app_icon file, a name, or logo_shows_name")
		return
	}
	s.brandingApply(w, r, c, "saved")
}

func (s *Server) handleBrandingLogoDelete(w http.ResponseWriter, r *http.Request) {
	if s.ext.Branding == nil {
		s.brandingRefuse(w, r, http.StatusServiceUnavailable, "no_store", "this server has no database to keep the branding in")
		return
	}
	s.brandingApply(w, r, branding.Change{ClearLogo: true}, "reset")
}

func (s *Server) handleBrandingIconDelete(w http.ResponseWriter, r *http.Request) {
	if s.ext.Branding == nil {
		s.brandingRefuse(w, r, http.StatusServiceUnavailable, "no_store", "this server has no database to keep the branding in")
		return
	}
	s.brandingApply(w, r, branding.Change{ClearAppIcon: true}, "icon_removed")
}

// brandingApply writes c and answers with the instance document (or, for the
// Server appearance page's htmx form, a redirect back to it).
func (s *Server) brandingApply(w http.ResponseWriter, r *http.Request, c branding.Change, done string) {
	b, err := s.ext.Branding.Apply(r.Context(), c)
	if errors.Is(err, branding.ErrNotAdmin) {
		// requireAdminRole already refused every non-admin; reaching this is a
		// wiring defect, answered as the refusal it would have been.
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": AdminOnlyRefusal})
		return
	}
	var refusal *branding.Error
	if errors.As(err, &refusal) {
		// A refusal the store makes on what is stored (an app icon with no
		// logo), with its own code.
		s.brandingRefuseErr(w, r, err)
		return
	}
	if err != nil {
		s.logger.Printf("branding: save: %v", err)
		s.brandingRefuse(w, r, http.StatusInternalServerError, "save_failed", "the branding could not be saved")
		return
	}
	s.brandingStored(b)
	p := authz.MustFrom(r.Context())
	s.logger.Printf("branding: %s by user %d (logo %s, app icon %t)", done, p.UserID, map[bool]string{true: b.ETag, false: "none"}[b.HasLogo()], b.HasAppIcon)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", appearancePath+"?branding="+done+"#"+brandingAccountID)
	}
	d := instanceDoc(b)
	d.Theme = s.instanceTheme(r.Context())
	s.writeJSON(w, http.StatusOK, d)
}

// logoShowsNameField is the PUT's form field for Branding.LogoShowsName.
const logoShowsNameField = "logo_shows_name"

// errLogoShowsName refuses a logo_shows_name that is not "true" or "false".
var errLogoShowsName = &branding.Error{Code: "logo_shows_name_invalid", Msg: `logo_shows_name must be "true" or "false"`}

// parseLogoShowsName is the field's value: the LAST one sent, each "true" or
// "false". The Server appearance page's form sends a hidden "false" before the checkbox,
// so an unticked box (which a browser does not send) still says false, and a
// ticked one sends "false" then "true". A client that omits the field leaves
// the setting as it is.
func parseLogoShowsName(vals []string) (bool, error) {
	v := false
	for _, s := range vals {
		switch s {
		case "true":
			v = true
		case "false":
			v = false
		default:
			return false, errLogoShowsName
		}
	}
	return v, nil
}

// appIconField is the PUT's form field for the app icon file.
const appIconField = "app_icon"

// filePart is the request's file in field, or nil. An empty file input — a
// browser sends it as a part with no filename and no bytes — is no file.
func filePart(f *multipart.Form, field string) *multipart.FileHeader {
	fhs := f.File[field]
	if len(fhs) == 0 || (fhs[0].Filename == "" && fhs[0].Size == 0) {
		return nil
	}
	return fhs[0]
}

// readPart reads at most one byte more than branding.MaxUploadBytes, so an
// oversized file reaches Process's own cap (and its error) rather than being
// cut to an acceptable size.
func readPart(fh *multipart.FileHeader) ([]byte, error) {
	f, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, branding.MaxUploadBytes+1))
}

// brandingRefuseErr answers a branding.Error with its own code and the status
// its guard means: 413 for a size cap, 415 for a refused format, 400 for the
// rest.
func (s *Server) brandingRefuseErr(w http.ResponseWriter, r *http.Request, err error) {
	var e *branding.Error
	if !errors.As(err, &e) {
		s.brandingRefuse(w, r, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	code := http.StatusBadRequest
	switch {
	case errors.Is(e, branding.ErrTooLarge), errors.Is(e, errBodyTooLarge):
		code = http.StatusRequestEntityTooLarge
	case errors.Is(e, branding.ErrSVG), errors.Is(e, branding.ErrUnsupported):
		code = http.StatusUnsupportedMediaType
	}
	msg := e.Msg
	var ce *branding.NameCharError
	if errors.As(err, &ce) {
		// Which character: it may draw as nothing at all.
		msg = ce.Error()
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("HX-Redirect", appearancePath+"?branding_error="+url.QueryEscape(e.Code)+
				"&"+brandingCharParam+"="+strconv.FormatInt(int64(ce.Rune), 16)+"#"+brandingAccountID)
		}
		s.writeJSON(w, code, map[string]any{"error": msg, "code": e.Code})
		return
	}
	s.brandingRefuse(w, r, code, e.Code, msg)
}

// brandingCharParam names, on the Server appearance page's redirect after a name_control
// refusal, the refused character as hex digits. ⚠ DISPLAY-ONLY like the code:
// the page draws it only as "U+XXXX", and only for a character the rule
// refuses (brandingCharNote), never as text from the query.
const brandingCharParam = "branding_char"

// brandingCharNote is " (U+XXXX)" for hex, when hex names a character
// branding.CheckNameText refuses, and "" for anything else.
func brandingCharNote(hex string) string {
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil || v > utf8.MaxRune {
		return ""
	}
	var ce *branding.NameCharError
	if !errors.As(branding.CheckNameText(string(rune(v))), &ce) || ce.Rune != rune(v) {
		return ""
	}
	return fmt.Sprintf(" (U+%04X)", v)
}

// brandingRefuse is a refusal: {"error": msg, "code": code}. The Account
// page's htmx form is sent back to the page with the code, whose message the
// page draws (brandingErrorText).
func (s *Server) brandingRefuse(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", appearancePath+"?branding_error="+url.QueryEscape(code)+"#"+brandingAccountID)
	}
	s.writeJSON(w, status, map[string]any{"error": msg, "code": code})
}

// brandingErrorText is what the Server appearance page says for each refusal code a
// redirect names. ⚠ DISPLAY-ONLY, like ResetDoneNote: the query is not a fact
// the server checks, so only these fixed sentences can be drawn — an unknown
// code draws a generic line, never the query's text.
var brandingErrorText = map[string]string{
	branding.ErrEmpty.Code:            branding.ErrEmpty.Msg,
	branding.ErrTooLarge.Code:         branding.ErrTooLarge.Msg,
	errBodyTooLarge.Code:              errBodyTooLarge.Msg,
	branding.ErrSVG.Code:              branding.ErrSVG.Msg,
	branding.ErrUnsupported.Code:      branding.ErrUnsupported.Msg,
	branding.ErrCorrupt.Code:          branding.ErrCorrupt.Msg,
	branding.ErrDimensions.Code:       branding.ErrDimensions.Msg,
	branding.ErrPixels.Code:           branding.ErrPixels.Msg,
	branding.ErrNameInvalid.Code:      branding.ErrNameInvalid.Msg,
	branding.ErrNameTooLong.Code:      branding.ErrNameTooLong.Msg,
	branding.ErrNameControl.Code:      branding.ErrNameControl.Msg,
	errLogoShowsName.Code:             errLogoShowsName.Msg,
	branding.ErrAppIconNeedsLogo.Code: branding.ErrAppIconNeedsLogo.Msg,
	"empty":                           "Choose a logo file or enter a name.",
}

// --- the Server appearance page's section -------------------------------------------------

// BrandingSectionHeading is the Server appearance page section's heading.
const BrandingSectionHeading = "Server name and logo"

// The logo and app icon fields' labels, in words (the jargon audit's F089):
// no file formats, MiB or pixel counts — the upload's own refusal says
// those, when a file breaks one.
const (
	BrandingLogoLabel    = "Logo (an image up to 1 MB)"
	BrandingAppIconLabel = "App icon (optional)"
	// BrandingAppIconHelp is the line under the app icon field.
	BrandingAppIconHelp = "A square image for the app's icon and notifications. Without one, it is made from the logo."
)

// LogoShowsNameLabel is the label of the section's logo_shows_name checkbox.
const LogoShowsNameLabel = "The logo already shows the name (hide the name text next to it)"

// accountBrandingSection is the Server appearance page's "Instance branding" section:
// an ADMIN's only (a member's page has none, and the routes refuse a member
// anyway), and only with a store to keep it in.
func (s *Server) accountBrandingSection(r *http.Request) string {
	if s.ext.Branding == nil || !authz.IsAdmin(r.Context()) {
		return ""
	}
	b := s.instanceBranding(r.Context())
	var sb strings.Builder
	sb.WriteString(`<section id="` + brandingAccountID + `" data-testid="branding" class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h2 class="text-base font-semibold text-fg">` + BrandingSectionHeading + `</h2>
<p class="text-sm text-fg2">The logo and name everyone sees on this server: the header, the sign-in page, the app icon and notifications.</p>
`)
	q := r.URL.Query()
	switch q.Get("branding") {
	case "saved":
		sb.WriteString(`<p role="status" class="text-sm font-semibold text-fg">Branding saved.</p>`)
	case "reset":
		sb.WriteString(`<p role="status" class="text-sm font-semibold text-fg">Logo reset to the muster mark.</p>`)
	case "icon_removed":
		sb.WriteString(`<p role="status" class="text-sm font-semibold text-fg">App icon removed: the icons are made from the logo again.</p>`)
	}
	if code := q.Get("branding_error"); code != "" {
		msg, ok := brandingErrorText[code]
		if !ok {
			msg = "The branding could not be saved."
		} else if code == branding.ErrNameControl.Code {
			msg += brandingCharNote(q.Get(brandingCharParam))
		}
		sb.WriteString(problemNode(msg))
	}
	if b.HasLogo() {
		ub := ui.Brand{ETag: b.ETag}
		sb.WriteString(`<div class="flex items-center gap-4" data-testid="branding-preview">
<img src="` + ub.Versioned(BrandLogoPath) + `" alt="Current logo" class="h-12 w-auto max-w-[10rem] rounded bg-bg object-contain p-1 ring-1 ring-inset ring-edge">
<img src="` + ub.Versioned(BrandIcon192Path) + `" alt="App icon" width="48" height="48" class="h-12 w-12 rounded-lg bg-bg ring-1 ring-inset ring-edge">
</div>`)
	} else {
		sb.WriteString(`<p class="text-sm text-fg2" data-testid="branding-default">No logo set: pages show the muster mark.</p>`)
	}
	sb.WriteString(`<form id="branding-form" hx-put="` + BrandingPath + `" hx-encoding="multipart/form-data" class="flex flex-col gap-3">
<label for="branding-name" class="text-sm font-medium text-fg">Display name (optional, up to 64 characters)</label>
<input id="branding-name" name="name" type="text" maxlength="64" autocomplete="off" value="` + html.EscapeString(b.Name) + `" class="min-h-[44px] rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus">
<label for="branding-logo" class="text-sm font-medium text-fg">` + BrandingLogoLabel + `</label>
<input id="branding-logo" name="logo" type="file" accept="image/png,image/jpeg,image/webp" class="` + ui.FileInputClass + `">
<label for="branding-app-icon" class="text-sm font-medium text-fg">` + BrandingAppIconLabel + `</label>
<input id="branding-app-icon" name="` + appIconField + `" type="file" accept="image/png,image/jpeg,image/webp" aria-describedby="branding-app-icon-help" class="` + ui.FileInputClass + `">
<p id="branding-app-icon-help" class="text-xs text-fg2">` + BrandingAppIconHelp + `</p>
<input type="hidden" name="` + logoShowsNameField + `" value="false">
<label for="branding-logo-shows-name" class="flex min-h-[44px] items-center gap-3 text-sm text-fg">
<input id="branding-logo-shows-name" name="` + logoShowsNameField + `" type="checkbox" value="true"` + map[bool]string{true: " checked", false: ""}[b.LogoShowsName] + ` class="h-5 w-5 shrink-0">
` + LogoShowsNameLabel + `
</label>
<button type="submit" id="branding-save" class="press min-h-[44px] w-full rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent transition hover:bg-accent/90">Save branding</button>
</form>`)
	if b.HasAppIcon {
		sb.WriteString(`<button type="button" id="branding-icon-remove" hx-delete="` + BrandingIconPath + `" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Remove app icon</button>`)
	}
	if b.HasLogo() {
		sb.WriteString(`<button type="button" id="branding-reset" hx-delete="` + BrandingLogoPath + `" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Reset logo to the muster mark</button>`)
	}
	sb.WriteString(`</section>`)
	return sb.String()
}

// loginBrandHTML is the sign-in page's brand: the logo and name when set —
// the logo alone, its alt the name, when it already shows the name
// (ui.Brand.DrawsName, the header's rule) — and muster's own lockup (the
// header's image, ui.LockupHTML) when neither is set. It is public — the
// sign-in page is — and it is the server's, not a user's. The sign-in pages
// and the admin claim (the first run) draw it.
func (s *Server) loginBrandHTML(ctx context.Context) string {
	b := s.uiBrand(ctx)
	if !b.HasLogo() && b.Name == "" {
		return `<div data-testid="login-mark" class="mb-4 flex justify-center">` + ui.LockupHTML() + `</div>`
	}
	var sb strings.Builder
	sb.WriteString(`<div data-testid="login-brand" class="mb-4 flex flex-col items-center gap-2">`)
	if b.HasLogo() {
		sb.WriteString(`<img data-brand-logo src="` + b.Versioned(BrandLogoPath) + `" alt="` + html.EscapeString(b.LogoAlt()) + `" class="h-16 w-auto max-w-[12rem] object-contain">`)
	}
	if b.DrawsName() {
		sb.WriteString(`<p data-brand-name class="text-center text-lg font-semibold text-fg">` + html.EscapeString(b.Name) + `</p>`)
	}
	sb.WriteString(`</div>`)
	return sb.String()
}
