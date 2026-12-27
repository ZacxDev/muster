package api

import (
	"bytes"
	"encoding/json"
	"image/png"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/branding"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/theme"
)

// LINK PREVIEWS, END TO END (page_link_card.go; docs/pages.md "Link
// previews"). Every name, title and address is invented.

var previewTagRe = regexp.MustCompile(`<meta (?:property|name)="((?:og|twitter):[a-z:_]+)" content="([^"]*)">`)

// previewOf is the preview tags of a shell document, as written.
func previewOf(doc string) map[string]string {
	out := map[string]string{}
	for _, m := range previewTagRe.FindAllStringSubmatch(doc, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// brand sets the instance's branding.
func (f *pageFixture) brand(b branding.Branding) {
	f.srv.WaitForPushes()
	f.srv.ext.Branding = &scriptedBranding{script: []scriptedLoad{{b: b}}}
	f.srv.brandingStored(b)
}

// summaryBlocks is a page whose words no preview may hold.
const summaryBlocks = `[{"type":"markdown","text":"# Marigold\n\nThe budget is zanzibar."}]`

// TestALiveLinkIsPreviewedOnThePublicListener: a stranger with no cookie gets
// the tags in the link's shell and, at the address they name, a 1200x630 PNG
// — on the public listener — under the configured pages address whatever Host
// they send. Nothing of the page's content is in the tags.
func TestALiveLinkIsPreviewedOnThePublicListener(t *testing.T) {
	f := newPublicPageFixture(t)
	f.brand(branding.Branding{Name: "Example Studio"})
	id := f.create(t, f.agent, "Launch plan", summaryBlocks)
	l := f.liveLink(t, f.owner, id)

	r := httptest.NewRequest(http.MethodGet, pages.LinkPath(l.Token), nil)
	r.Host = "elsewhere.example"
	w := httptest.NewRecorder()
	f.public.ServeHTTP(w, r)
	got := previewOf(w.Body.String())
	link := pagesPublicBase + pages.LinkPath(l.Token)
	for k, want := range map[string]string{"og:title": "Launch plan", "og:description": "Shared from Example Studio", "og:site_name": "Example Studio",
		"og:url": link, "og:image:width": "1200", "og:image:height": "630", "twitter:card": "summary_large_image", "twitter:image": got["og:image"]} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	if s := strings.ToLower(strings.Join(previewTagRe.FindAllString(w.Body.String(), -1), "")); strings.Contains(s, "marigold") || strings.Contains(s, "zanzibar") || strings.Contains(s, "elsewhere") {
		t.Errorf("the preview holds the page's content or the request's host: %s", s)
	}
	if !strings.HasPrefix(got["og:image"], link+"/card.png?v=") {
		t.Fatalf("og:image = %q", got["og:image"])
	}
	path := strings.TrimPrefix(got["og:image"], pagesPublicBase)
	img := f.pub(http.MethodGet, path, nil, nil)
	cfg, err := png.DecodeConfig(img.Body)
	if img.Code != http.StatusOK || err != nil || cfg.Width != 1200 || cfg.Height != 630 {
		t.Fatalf("the picture: %d %+v %v", img.Code, cfg, err)
	}
	h := img.Header()
	if h.Get("Content-Type") != "image/png" || h.Get("Cache-Control") != "private, no-cache" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("X-Robots-Tag") != "noindex, nofollow" || h.Get("Referrer-Policy") != "no-referrer" || len(h.Values("Set-Cookie")) != 0 || h.Get("ETag") == "" {
		t.Errorf("its headers: %v", h)
	}
	if w := f.pub(http.MethodGet, path, nil, map[string]string{"If-None-Match": h.Get("ETag")}); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Errorf("a revalidation: %d, %d bytes", w.Code, w.Body.Len())
	}
	// The owner's session adds nothing and is not needed.
	if w := f.pub(http.MethodGet, path, nil, f.ownerHdr()); w.Code != http.StatusOK {
		t.Errorf("with a cookie: %d", w.Code)
	}
}

// TestOnlyALiveLinkIsPreviewed: on both listeners, the shell and the picture
// of a pending, declined, revoked or unknown token are one 404: same status,
// body and headers, no preview tag, and no title — a revoked link's even to a
// cache asking again with the picture's own ETag. The live link, before its
// revoke, is the control.
func TestOnlyALiveLinkIsPreviewed(t *testing.T) {
	f := newPublicPageFixture(t)
	id := f.create(t, f.agent, "Launch plan", summaryBlocks)
	owner := f.as(f.owner, authz.ViaSession)
	pending, err := f.pages.CreateLink(owner, id, pages.LinkPending, "worker", true)
	if err != nil {
		t.Fatal(err)
	}
	denied, err := f.pages.CreateLink(owner, id, pages.LinkPending, "worker", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pages.DecideLink(owner, denied.ID, false); err != nil {
		t.Fatal(err)
	}
	revoked := f.liveLink(t, f.owner, id)
	base := pages.LinkPath(revoked.Token)
	if len(previewOf(f.get(t, base, nil).Body.String())) == 0 {
		t.Fatal("control: the link has no preview while it is live")
	}
	live := f.get(t, base+pages.LinkCardPath, nil)
	if live.Code != http.StatusOK {
		t.Fatalf("control: its picture while it is live: %d", live.Code)
	}
	if _, err := f.pages.RevokeLink(owner, id, revoked.ID); err != nil {
		t.Fatal(err)
	}
	unknown, err := pages.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	refusal := func(w *httptest.ResponseRecorder) string {
		h, _ := json.Marshal(w.Header())
		return strconv.Itoa(w.Code) + "\n" + string(h) + "\n" + w.Body.String()
	}
	for door, get := range map[string]func(string, map[string]string) *httptest.ResponseRecorder{
		"private": func(p string, h map[string]string) *httptest.ResponseRecorder { return f.get(t, p, h) },
		"public": func(p string, h map[string]string) *httptest.ResponseRecorder {
			return f.pub(http.MethodGet, p, nil, h)
		},
	} {
		want := refusal(get(pages.LinkPath(unknown), nil))
		if !strings.HasPrefix(want, "404\n") || !strings.HasSuffix(want, pageLinkGone) {
			t.Fatalf("%s: an unknown link: %s", door, want)
		}
		for name, tok := range map[string]string{"unknown": unknown, "malformed": "nope", "pending": pending.Token, "declined": denied.Token, "revoked": revoked.Token} {
			for _, suffix := range []string{"", pages.LinkCardPath, pages.LinkCardPath + "?v=1"} {
				if got := refusal(get(pages.LinkPath(tok)+suffix, map[string]string{"If-None-Match": live.Header().Get("ETag")})); got != want {
					t.Errorf("%s: %s link, %q:\n%s\nwant\n%s", door, name, suffix, got, want)
				}
			}
		}
	}
}

// TestTheOwnersOwnViewIsNotPreviewed: the owner's view and its embedded form
// carry no preview tag; the link's shell is the control.
func TestTheOwnersOwnViewIsNotPreviewed(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Launch plan", summaryBlocks)
	l := f.liveLink(t, f.owner, id)
	view := "/pages/" + strconv.FormatInt(id, 10) + "/view"
	for _, p := range []string{view, view + "?embed=1", view + "?v=1"} {
		w := f.get(t, p, f.ownerHdr())
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "og:") || strings.Contains(w.Body.String(), "twitter:") {
			t.Errorf("%s: %d, tags %v", p, w.Code, previewOf(w.Body.String()))
		}
	}
	if len(previewOf(f.get(t, pages.LinkPath(l.Token), nil).Body.String())) == 0 {
		t.Fatal("control: the link's shell has no preview")
	}
}

// TestAPreviewWithoutAPublicAddress: with neither address configured the
// tags that need one are left out, never built from the request's Host; on an
// unnamed instance the description names nobody.
func TestAPreviewWithoutAPublicAddress(t *testing.T) {
	f := newPageFixture(t)
	f.brand(branding.Branding{})
	id := f.create(t, f.agent, "Launch plan", summaryBlocks)
	l := f.liveLink(t, f.owner, id)
	f.srv.ext.PublicURL = ""
	got := previewOf(f.get(t, pages.LinkPath(l.Token), nil).Body.String())
	want := map[string]string{"og:type": "website", "og:title": "Launch plan", "og:description": "A shared page",
		"twitter:card": "summary", "twitter:title": "Launch plan", "twitter:description": "A shared page"}
	if !maps.Equal(got, want) {
		t.Fatalf("the tags:\n%v\nwant\n%v", got, want)
	}
}

// TestThePicturesAddressChangesWithWhatItShows: a new version, a new name, a
// new logo and a new theme each give the picture a new address, and nothing
// else does.
func TestThePicturesAddressChangesWithWhatItShows(t *testing.T) {
	f := newPageFixture(t)
	b := branding.Branding{Name: "Example Studio"}
	f.brand(b)
	id := f.create(t, f.agent, "Launch plan", summaryBlocks)
	l := f.liveLink(t, f.owner, id)
	image := func() string {
		s := previewOf(f.get(t, pages.LinkPath(l.Token), nil).Body.String())["og:image"]
		if s == "" {
			t.Fatal("no og:image")
		}
		return s
	}
	first := image()
	if again := image(); again != first {
		t.Fatalf("unchanged, yet %s then %s", first, again)
	}
	seen := map[string]string{first: "the first"}
	check := func(what string) {
		t.Helper()
		got := image()
		if prev, dup := seen[got]; dup {
			t.Errorf("%s: the address is still that of %s", what, prev)
		}
		seen[got] = what
		if w := f.get(t, strings.TrimPrefix(got, pagesPublicURL), nil); w.Code != http.StatusOK {
			t.Errorf("%s: the picture answers %d", what, w.Code)
		}
	}
	// The same title: only the version differs.
	f.tool(t, f.agent, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage(summaryBlocks)})
	check("a new version")
	b.Name = "Example Works"
	f.brand(b)
	check("a new name")
	b.ETag = "e1" // a logo whose bytes cannot be read is left out, and breaks nothing
	f.brand(b)
	check("a new logo")
	b.Theme = theme.Choice{Preset: "harbor"}
	f.brand(b)
	check("a new theme")
}

// TestAPagesSummaryIsItsPreviewsDescription: page_create and page_update set
// it, an update that gives none keeps it, "" removes it, page_get returns it,
// and the publish API does the same; markup in it stays words.
func TestAPagesSummaryIsItsPreviewsDescription(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	f.brand(branding.Branding{Name: "Example Studio"})
	blocks := json.RawMessage(summaryBlocks)
	out := f.tool(t, f.agent, pageCreateTool, map[string]any{"title": "Launch plan", "summary": "  Pick a date.  ", "blocks": blocks})
	id := pnum(out["page_id"])
	if id <= 0 || out["summary"] != "Pick a date." {
		t.Fatalf("page_create: %v", out)
	}
	l := f.liveLink(t, f.owner, id)
	check := func(step, summary, description string) {
		t.Helper()
		if got := f.tool(t, f.agent, pageGetTool, map[string]any{"page_id": id}); got["summary"] != summary {
			t.Errorf("%s: page_get's summary = %q, want %q", step, got["summary"], summary)
		}
		doc := f.get(t, pages.LinkPath(l.Token), nil).Body.String()
		if got := previewOf(doc); got["og:description"] != description || got["twitter:description"] != description {
			t.Errorf("%s: described as %q, want %q", step, got["og:description"], description)
		}
		if strings.Contains(doc, "<b>bold") {
			t.Errorf("%s: a summary's markup is in the document as markup", step)
		}
	}
	update := func(in map[string]any) map[string]any {
		in["page_id"], in["blocks"] = id, blocks
		return f.tool(t, f.agent, pageUpdateTool, in)
	}
	check("created", "Pick a date.", "Pick a date.")
	if out := update(map[string]any{}); out["summary"] != "Pick a date." {
		t.Errorf("an update with none: %v", out)
	}
	check("kept", "Pick a date.", "Pick a date.")
	update(map[string]any{"summary": `A "<b>bold</b>" one`})
	check("markup", `A "<b>bold</b>" one`, "A &#34;&lt;b&gt;bold&lt;/b&gt;&#34; one")
	update(map[string]any{"summary": ""})
	check("removed", "", "Shared from Example Studio")

	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	if w, _ := f.publish(t, id, mdBody("x", `,"summary":"From a script."`), tok); w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"summary":"From a script."`) {
		t.Fatalf("the publish API: %d %s", w.Code, w.Body.String())
	}
	check("published", "From a script.", "From a script.")
	if w, _ := f.publish(t, id, mdBody("x", ""), tok); w.Code != http.StatusCreated {
		t.Fatalf("the publish API, no summary: %d %s", w.Code, w.Body.String())
	}
	check("published with none", "From a script.", "From a script.")

	// Refused alike by both, and nothing is written.
	before := f.tool(t, f.agent, pageGetTool, map[string]any{"page_id": id})["versions_total"]
	for _, bad := range []string{strings.Repeat("a", 201), "two\nlines"} {
		up := update(map[string]any{"summary": bad})
		raw, _ := json.Marshal(bad)
		w, a := f.publish(t, id, mdBody("x", `,"summary":`+string(raw)), tok)
		msg, _ := up["error"].(string)
		if !strings.HasPrefix(msg, "the summary ") || w.Code != http.StatusBadRequest || a.Error != msg {
			t.Errorf("%.10q: page_update %v; the API %d %q", bad, up, w.Code, a.Error)
		}
	}
	if after := f.tool(t, f.agent, pageGetTool, map[string]any{"page_id": id})["versions_total"]; after != before {
		t.Errorf("a refused summary wrote a version: %v then %v", before, after)
	}
}

// TestAPreviewsTokenIsNeverLogged: the picture's requests, served, refused
// and failing, are logged with the token redacted.
func TestAPreviewsTokenIsNeverLogged(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Launch plan", summaryBlocks)
	l := f.liveLink(t, f.owner, id)
	f.srv.WaitForPushes()
	var buf bytes.Buffer
	was := f.srv.logger
	f.srv.logger = log.New(&buf, "", 0)
	defer func() { f.srv.logger = was }()
	path := pages.LinkPath(l.Token) + pages.LinkCardPath
	if w := f.get(t, path+"?v=1", nil); w.Code != http.StatusOK {
		t.Fatalf("control: the picture: %d", w.Code)
	}
	if _, err := f.pages.RevokeLink(f.as(f.owner, authz.ViaSession), id, l.ID); err != nil {
		t.Fatal(err)
	}
	f.get(t, path, nil)
	out := buf.String()
	for _, want := range []string{"GET /s/[redacted] 200", "GET /s/[redacted] 404"} {
		if !strings.Contains(out, want) {
			t.Errorf("control: no %q line:\n%s", want, out)
		}
	}
	if strings.Contains(out, l.Token) {
		t.Errorf("the token is in the log:\n%s", out)
	}
}

// TestThePictureIsHeldToTheLinksReadLimit: past it, 429 with nothing cached.
func TestThePictureIsHeldToTheLinksReadLimit(t *testing.T) {
	was := pageAssetLimit
	pageAssetLimit = 2
	t.Cleanup(func() { pageAssetLimit = was })
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Launch plan", summaryBlocks)
	path := pages.LinkPath(f.liveLink(t, f.owner, id).Token) + pages.LinkCardPath
	for i, want := range []int{200, 200, 429} {
		w := f.get(t, path, nil)
		if w.Code != want {
			t.Fatalf("read %d: %d, want %d", i+1, w.Code, want)
		}
		if want == 429 && (w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Retry-After") == "") {
			t.Errorf("the refusal's headers: %v", w.Header())
		}
	}
}
