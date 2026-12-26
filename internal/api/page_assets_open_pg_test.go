package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
)

// A PAGE'S ASSETS FOR REAL APPS through the real server against a real
// Postgres (page_assets.go, page_asset_api.go, page_asset_stream.go): ranged
// reads, an asset that is never a page, the owner's API, and a video's
// stream. Every name and byte is invented.

// patterned is head followed by n-len(head) bytes that count up, so any
// range of it is its own.
func patterned(head []byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	copy(b, head)
	return b
}

// publishBlocks publishes the next version of page id with the html block
// markup (the assets it names must be the page's).
func (w *assetWorld) publishBlocks(t *testing.T, id int64, markup string) int {
	t.Helper()
	blocks, _ := json.Marshal([]map[string]any{{"type": "html", "html": markup}})
	up := w.tool(t, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage(blocks)})
	if up["error"] != nil {
		t.Fatalf("page_update: %v", up)
	}
	return int(pnum(up["version"]))
}

// attach uploads data as name, declared ct, and returns its asset id.
func (w *assetWorld) attach(t *testing.T, id int64, name, ct string, data []byte) string {
	t.Helper()
	code, out, _ := w.post(t, w.ws, id, name, ct, data, false)
	if code != http.StatusCreated {
		t.Fatalf("attach %s: %d %v", name, code, out)
	}
	return out["asset_id"].(string)
}

// TestAnAssetIsReadInRanges: through a link and through the owner's view, a
// Range is answered 206 with exactly its bytes and its Content-Range; a
// suffix too; a range past the end is 416 naming the size; no Range is the
// whole file, 200; an open range of a large file is one chunk.
func TestAnAssetIsReadInRanges(t *testing.T) {
	w := newAssetWorld(t)
	id := w.page(t, wsCreator, "Ranges")
	data := patterned(assetMP4, 3000)
	vid := w.attach(t, id, "clip.mp4", "video/mp4", data)
	big := patterned(assetMP4, int(pages.AssetRangeChunk)+4096)
	long := w.attach(t, id, "long.mp4", "video/mp4", big)
	v := w.publishBlocks(t, id, `<video src="asset:`+vid+`"></video><video src="asset:`+long+`"></video>`)
	l := w.liveLink(t, id)
	sess := map[string]string{"Cookie": sessionCookieFor(w.srv)}
	for _, base := range []struct {
		name string
		path string
		hdr  map[string]string
	}{
		{"link", pages.LinkPath(l.Token) + "/assets/", nil},
		{"owner", "/pages/" + strconv.FormatInt(id, 10) + "/versions/" + strconv.Itoa(v) + "/assets/", sess},
	} {
		for _, c := range []struct {
			rng     string
			status  int
			body    []byte
			content string
		}{
			{"bytes=100-199", http.StatusPartialContent, data[100:200], "bytes 100-199/3000"},
			{"bytes=-10", http.StatusPartialContent, data[2990:], "bytes 2990-2999/3000"},
			{"bytes=2995-", http.StatusPartialContent, data[2995:], "bytes 2995-2999/3000"},
			{"bytes=3000-", http.StatusRequestedRangeNotSatisfiable, nil, "bytes */3000"},
			{"", http.StatusOK, data, ""},
		} {
			r := w.get(t, base.path+vid, merge(base.hdr, map[string]string{"Range": c.rng}))
			if r.Code != c.status || r.Header().Get("Content-Range") != c.content || (c.body != nil && !bytes.Equal(r.Body.Bytes(), c.body)) {
				t.Errorf("%s, Range %q: %d %q (%d bytes), want %d %q", base.name, c.rng, r.Code, r.Header().Get("Content-Range"), r.Body.Len(), c.status, c.content)
			}
			if c.body != nil && (r.Header().Get("Accept-Ranges") != "bytes" || r.Header().Get("Content-Length") != strconv.Itoa(len(c.body))) {
				t.Errorf("%s, Range %q: Accept-Ranges %q, Content-Length %q", base.name, c.rng, r.Header().Get("Accept-Ranges"), r.Header().Get("Content-Length"))
			}
		}
		r := w.get(t, base.path+long, merge(base.hdr, map[string]string{"Range": "bytes=10-"}))
		if want := "bytes 10-" + strconv.FormatInt(10+pages.AssetRangeChunk-1, 10) + "/" + strconv.Itoa(len(big)); r.Code != http.StatusPartialContent ||
			r.Header().Get("Content-Range") != want || !bytes.Equal(r.Body.Bytes(), big[10:10+pages.AssetRangeChunk]) {
			t.Errorf("%s, an open range of a large file: %d %q, want one chunk %q", base.name, r.Code, r.Header().Get("Content-Range"), want)
		}
	}
}

// TestARangedReadSpendsItsLengthOfALinksBudget: with a link's byte budget
// lowered to 250 bytes, a 3000-byte video is still read in 100-byte ranges —
// twice — and the third range is refused by the budget's own words: a ranged
// read spends what it serves, not the file's whole size. Control: the whole
// file, unranged, is over the budget at once.
func TestARangedReadSpendsItsLengthOfALinksBudget(t *testing.T) {
	w := newAssetWorld(t)
	defer func(n int) { pageAssetByteBudget = n }(pageAssetByteBudget)
	pageAssetByteBudget = 250
	id := w.page(t, wsCreator, "Budget")
	vid := w.attach(t, id, "clip.mp4", "video/mp4", patterned(assetMP4, 3000))
	w.publishBlocks(t, id, `<video src="asset:`+vid+`"></video>`)
	l := w.liveLink(t, id)
	path := pages.LinkPath(l.Token) + "/assets/" + vid
	for i := 0; i < 2; i++ {
		if r := w.get(t, path, map[string]string{"Range": "bytes=0-99"}); r.Code != http.StatusPartialContent {
			t.Fatalf("ranged read %d within the budget: %d %s", i+1, r.Code, r.Body.String())
		}
	}
	if r := w.get(t, path, map[string]string{"Range": "bytes=0-99"}); !throttled(r, pageAssetOverBudget) {
		t.Fatalf("the third 100 bytes past a 250-byte budget: %d %q", r.Code, r.Body.String())
	}
	l2 := w.liveLink(t, id)
	if r := w.get(t, pages.LinkPath(l2.Token)+"/assets/"+vid, nil); !throttled(r, pageAssetOverBudget) {
		t.Fatalf("control: the whole 3000 bytes through a fresh link: %d", r.Code)
	}
}

// TestAnAssetIsNeverAPage: an SVG carrying a script and a JavaScript file
// are served as their own types, attachments, nosniff, under the asset
// sandbox (no script runs were either rendered); and read as a document, a
// frame, a script, a style or an image of muster's origin they are refused
// (403) before a byte — only the shell's fetch reads them.
func TestAnAssetIsNeverAPage(t *testing.T) {
	w := newAssetWorld(t)
	id := w.page(t, wsCreator, "Inert")
	svgData := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><script>alert(2)</script></svg>`)
	svg := w.attach(t, id, "logo.svg", "image/svg+xml", svgData)
	js := w.attach(t, id, "app.js", "text/javascript", []byte("document.title = 'x';\n"))
	w.publishBlocks(t, id, `<img src="asset:`+svg+`"><script src="asset:`+js+`"></script>`)
	l := w.liveLink(t, id)
	for _, c := range []struct{ id, ct, name string }{{svg, "image/svg+xml; charset=utf-8", "logo.svg"}, {js, "text/javascript; charset=utf-8", "app.js"}} {
		path := pages.LinkPath(l.Token) + "/assets/" + c.id
		r := w.get(t, path, map[string]string{"Sec-Fetch-Dest": "empty"})
		if r.Code != http.StatusOK || r.Header().Get("Content-Type") != c.ct || r.Header().Get("Content-Disposition") != `attachment; filename="`+c.name+`"` ||
			r.Header().Get("Content-Security-Policy") != pages.AssetCSP || r.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s fetched by the shell: %d %v", c.name, r.Code, r.Header())
		}
		for _, dest := range []string{"document", "iframe", "script", "style", "image", "object", "worker"} {
			r := w.get(t, path, map[string]string{"Sec-Fetch-Dest": dest})
			if r.Code != http.StatusForbidden || strings.TrimSpace(r.Body.String()) != pageAssetWrongDest || r.Header().Get("Content-Type") == c.ct {
				t.Errorf("%s read as a %s: %d %q %v", c.name, dest, r.Code, r.Body.String(), r.Header())
			}
		}
	}
}

// TestAVideoStreamsThroughItsCapAndNothingElse: a link's shell mints a stream
// cap for its page's video; the stream serves the video in ranges to a media
// element and to nothing else, under the link's limits. A cap minted for an
// image is refused; a tampered, expired or forged cap reads nothing; the
// link's revocation ends the stream at once. The owner's view mints one too,
// which the public pages listener refuses while it serves a link's.
func TestAVideoStreamsThroughItsCapAndNothingElse(t *testing.T) {
	// A frame policy that plays streams (the per-page capability's).
	defer func(f func(pages.Policy) string) { pageContentPolicy = f }(pageContentPolicy)
	pageContentPolicy = func(pages.Policy) string {
		return "default-src 'none'; media-src data: blob: " + pages.MediaStreamSource("http://example.com")
	}
	w := newAssetWorld(t)
	id := w.page(t, wsCreator, "Stream")
	data := patterned(assetMP4, 5000)
	vid := w.attach(t, id, "clip.mp4", "video/mp4", data)
	img := w.attach(t, id, "shot.png", "image/png", askMediaPNG)
	v := w.publishBlocks(t, id, `<video src="asset:`+vid+`"></video><img src="asset:`+img+`">`)
	l := w.liveLink(t, id)
	mint := func(path string, hdr map[string]string) (int, string) {
		r := w.get(t, path, hdr)
		var out struct{ URL string }
		_ = json.Unmarshal(r.Body.Bytes(), &out)
		if r.Code == http.StatusOK && r.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("a stream's cap is cacheable: %v", r.Header())
		}
		return r.Code, out.URL
	}
	code, url := mint(pages.LinkPath(l.Token)+"/assets/"+vid+"/stream", nil)
	if code != http.StatusOK || !strings.HasPrefix(url, pages.MediaStreamPath) {
		t.Fatalf("the link's mint: %d %q", code, url)
	}
	video := map[string]string{"Sec-Fetch-Dest": "video", "Range": "bytes=1000-1099"}
	if r := w.get(t, url, video); r.Code != http.StatusPartialContent || !bytes.Equal(r.Body.Bytes(), data[1000:1100]) ||
		r.Header().Get("Content-Type") != "video/mp4" || r.Header().Get("Content-Security-Policy") != pages.AssetCSP ||
		r.Header().Get("Cross-Origin-Resource-Policy") != "cross-origin" {
		t.Fatalf("the stream to a video element: %d %v", r.Code, r.Header())
	}
	if r := w.get(t, url, map[string]string{"Sec-Fetch-Dest": "document"}); r.Code != http.StatusForbidden {
		t.Errorf("the stream opened as a page: %d", r.Code)
	}
	// Through the public pages listener, a link's stream is served.
	public := PagesPublicSurface(w.h, "")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Range", "bytes=0-9")
	public.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), data[:10]) {
		t.Errorf("a link's stream through the public listener: %d", rec.Code)
	}

	// An image has no stream.
	if code, _ := mint(pages.LinkPath(l.Token)+"/assets/"+img+"/stream", nil); code != http.StatusNotFound {
		t.Errorf("an image's stream was minted: %d", code)
	}
	// Tampered: its signature, or any field under it.
	sig := url[strings.LastIndexByte(url, '.')+1:]
	flipped := strings.TrimSuffix(url, sig) + string(rune('A'+(sig[0]-'A'+1)%26)) + sig[1:]
	other := strings.Replace(url, "."+vid+".", "."+img+".", 1)
	for name, u := range map[string]string{"the signature": flipped, "the asset": other, "no signature": strings.TrimSuffix(url, "."+sig),
		"garbage": pages.MediaStreamPath + "x.y.z"} {
		if r := w.get(t, u, video); r.Code != http.StatusNotFound || r.Body.Len() > 100 && bytes.Contains(r.Body.Bytes(), data[1000:1100]) {
			t.Errorf("a cap with %s changed: %d", name, r.Code)
		}
	}
	// Expired, though signed.
	c, _ := parsePageMedia(w.srv.ext.Uploads.Signer, strings.TrimPrefix(url, pages.MediaStreamPath), time.Now())
	c.Exp = time.Now().Add(-time.Second).Unix()
	if r := w.get(t, pages.MediaStreamPath+mintPageMedia(w.srv.ext.Uploads.Signer, c), video); r.Code != http.StatusNotFound {
		t.Errorf("an expired cap: %d", r.Code)
	}
	// Signed by another key.
	c.Exp = time.Now().Add(time.Hour).Unix()
	otherKey, _ := uploads.NewSigner("another-muster-signing-key-0123456789abcdef")
	if r := w.get(t, pages.MediaStreamPath+mintPageMedia(otherKey, c), video); r.Code != http.StatusNotFound {
		t.Errorf("a cap of another key: %d", r.Code)
	}

	// The owner's view mints one; the public listener refuses it.
	sess := map[string]string{"Cookie": sessionCookieFor(w.srv)}
	code, ownerURL := mint("/pages/"+strconv.FormatInt(id, 10)+"/versions/"+strconv.Itoa(v)+"/assets/"+vid+"/stream", sess)
	if code != http.StatusOK {
		t.Fatalf("the owner's mint: %d", code)
	}
	if r := w.get(t, ownerURL, video); r.Code != http.StatusPartialContent || !bytes.Equal(r.Body.Bytes(), data[1000:1100]) {
		t.Errorf("the owner's stream: %d", r.Code)
	}
	rec = httptest.NewRecorder()
	public.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ownerURL, nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("the owner's stream through the public listener: %d", rec.Code)
	}

	// Revoked: the link's stream ends at once, whatever its expiry.
	if _, err := w.store.RevokeLink(asUser(1), id, l.ID); err != nil {
		t.Fatal(err)
	}
	if r := w.get(t, url, video); r.Code != http.StatusNotFound {
		t.Errorf("a revoked link's stream: %d", r.Code)
	}
}

// TestNoStreamIsMintedOrServedThatTheFrameCannotPlay: under today's content
// policy (media-src data: blob:) both mint routes and the stream route answer
// 404, and a cap minted while streams were on reads nothing once they are
// off; the asset itself still reads whole, same-origin. Control: with a
// policy that plays streams, the same link mints one.
func TestNoStreamIsMintedOrServedThatTheFrameCannotPlay(t *testing.T) {
	w := newAssetWorld(t)
	id := w.page(t, wsCreator, "No stream")
	vid := w.attach(t, id, "clip.mp4", "video/mp4", patterned(assetMP4, 2000))
	v := w.publishBlocks(t, id, `<video src="asset:`+vid+`"></video>`)
	l := w.liveLink(t, id)
	sess := map[string]string{"Cookie": sessionCookieFor(w.srv)}
	linkMint := pages.LinkPath(l.Token) + "/assets/" + vid + "/stream"
	ownerMint := "/pages/" + strconv.FormatInt(id, 10) + "/versions/" + strconv.Itoa(v) + "/assets/" + vid + "/stream"
	if w.srv.pageMediaStream(pages.NoCaps()) || w.srv.pageMediaStream(pages.PolicyFor(pages.Caps{Set: pages.AllCapabilities, Origins: []string{"https://cdn.example.net"}}, true)) {
		t.Fatal("a page's content policy, nothing or everything granted, is read as playing streams")
	}
	defer func(f func(pages.Policy) string) { pageContentPolicy = f }(pageContentPolicy)
	pageContentPolicy = func(pages.Policy) string { return "media-src 'self'" }
	r := w.get(t, linkMint, nil)
	var out struct{ URL string }
	_ = json.Unmarshal(r.Body.Bytes(), &out)
	if r.Code != http.StatusOK || out.URL == "" {
		t.Fatalf("control: a policy that plays streams mints one: %d", r.Code)
	}
	pageContentPolicy = func(pol pages.Policy) string { return pol.CSP }
	for name, c := range map[string]struct {
		path string
		hdr  map[string]string
	}{"the link's mint": {linkMint, nil}, "the owner's mint": {ownerMint, sess}, "a minted cap": {out.URL, map[string]string{"Range": "bytes=0-9"}}} {
		if r := w.get(t, c.path, c.hdr); r.Code != http.StatusNotFound {
			t.Errorf("%s with streams off: %d", name, r.Code)
		}
	}
	if r := w.get(t, pages.LinkPath(l.Token)+"/assets/"+vid, nil); r.Code != http.StatusOK || r.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Errorf("the asset read whole: %d %q", r.Code, r.Header().Get("Cross-Origin-Resource-Policy"))
	}
}

// TestAHeadSpendsNothingAndAMismatchedObjectFailsClosed: a HEAD of an asset
// is answered from its row (its length, its type) without opening the store
// or spending the link's byte budget; a ranged read of an asset whose stored
// object is not the row's size is refused (502) rather than served.
func TestAHeadSpendsNothingAndAMismatchedObjectFailsClosed(t *testing.T) {
	w := newAssetWorld(t)
	defer func(n int) { pageAssetByteBudget = n }(pageAssetByteBudget)
	pageAssetByteBudget = 150
	id := w.page(t, wsCreator, "Head")
	data := patterned(assetMP4, 3000)
	vid := w.attach(t, id, "clip.mp4", "video/mp4", data)
	w.publishBlocks(t, id, `<video src="asset:`+vid+`"></video>`)
	l := w.liveLink(t, id)
	path := pages.LinkPath(l.Token) + "/assets/" + vid
	gets := w.objects.Gets
	for i := 0; i < 3; i++ {
		r := w.call(t, http.MethodHead, path, nil, nil)
		if r.Code != http.StatusOK || r.Header().Get("Content-Length") != "3000" || r.Header().Get("Content-Type") != "video/mp4" || r.Body.Len() != 0 {
			t.Fatalf("HEAD %d: %d %v", i+1, r.Code, r.Header())
		}
	}
	if w.objects.Gets != gets {
		t.Errorf("a HEAD opened the store %d time(s)", w.objects.Gets-gets)
	}
	if r := w.get(t, path, map[string]string{"Range": "bytes=0-99"}); r.Code != http.StatusPartialContent {
		t.Fatalf("a 100-byte range after three HEADs of 3000 bytes, budget 150: %d (a HEAD spent the budget)", r.Code)
	}
	if err := w.objects.Put(context.Background(), uploads.PageObjectKeyFor(id, vid), bytes.NewReader(data[:2000]), 2000, "video/mp4"); err != nil {
		t.Fatal(err)
	}
	pageAssetByteBudget = 1 << 20
	if r := w.get(t, path, map[string]string{"Range": "bytes=100-149"}); r.Code != http.StatusBadGateway || bytes.Contains(r.Body.Bytes(), data[100:150]) {
		t.Errorf("a range of an object shorter than its row: %d", r.Code)
	}
}

// trickle is an MP4 body of n bytes sent 1 KiB per Read, each Read moving
// the server's clock on a second: 1 KiB a second.
type trickle struct {
	data  []byte
	clock *time.Time
}

func (t *trickle) Read(b []byte) (int, error) {
	if len(t.data) == 0 {
		return 0, io.EOF
	}
	n := copy(b[:min(len(b), 1024)], t.data)
	t.data = t.data[n:]
	*t.clock = t.clock.Add(time.Second)
	return n, nil
}
func (t *trickle) Close() error { return nil }

// TestATrickledAssetIsCutOffAndFreesItsSlot: an asset sent at 1 KiB a second
// — below the minimum rate — is refused 408 too_slow once the grace has
// passed (in about a minute of the server's clock, not the length's worth),
// nothing is stored, and its upload slot is free again. Control: the same
// file at full speed is taken.
func TestATrickledAssetIsCutOffAndFreesItsSlot(t *testing.T) {
	w := newAssetWorld(t)
	clock := time.Unix(1_800_000_000, 0)
	w.srv.now = func() time.Time { return clock }
	id := w.page(t, wsCreator, "Trickle")
	data := patterned(assetMP4, 8<<20)
	start := clock
	r := httptest.NewRequest(http.MethodPost, "/mirror/pages/"+strconv.FormatInt(id, 10)+"/assets?filename=slow.mp4", nil)
	r.Body = &trickle{data: data, clock: &clock}
	r.ContentLength = int64(len(data))
	for k, v := range mirrorAs(w.ws, focusSID) {
		r.Header.Set(k, v)
	}
	r.Header.Set("Content-Type", "video/mp4")
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusRequestTimeout || out["code"] != "too_slow" {
		t.Fatalf("a trickle: %d %v", rec.Code, out)
	}
	if took := clock.Sub(start); took > 70*time.Second {
		t.Errorf("the trickle held its slot for %s of the server's clock", took)
	}
	w.srv.uploadLimits.mu.Lock()
	total := w.srv.uploadLimits.total
	w.srv.uploadLimits.mu.Unlock()
	if total != 0 || w.assetRows(t, id) != 0 || w.objectsUnder(id) != 0 {
		t.Fatalf("after the trickle: %d slot(s) held, %d row(s), %d object(s)", total, w.assetRows(t, id), w.objectsUnder(id))
	}
	if code, out, _ := w.post(t, w.ws, id, "fast.mp4", "video/mp4", data, false); code != http.StatusCreated {
		t.Fatalf("control: the same file at full speed: %d %v", code, out)
	}
}

// TestTheOwnersAssetRouteRefusesANavigation: the owner's view's asset route
// answers a top-level navigation (Sec-Fetch-Dest: document, Sec-Fetch-Mode:
// navigate) and a <script> of it with 403, before a byte, as the link's
// route does — and the shell's fetch, which it serves and the browser keeps
// a year, varies by Sec-Fetch-Dest and Sec-Fetch-Mode, so the browser's cache
// never hands that kept copy to a navigation of the same URL (the e2e
// "Download is starting": the gate was right, the cache answered first).
func TestTheOwnersAssetRouteRefusesANavigation(t *testing.T) {
	w := newAssetWorld(t)
	id := w.page(t, wsCreator, "Navigate")
	js := w.attach(t, id, "app.js", "text/javascript", []byte("document.title = 'x';\n"))
	v := w.publishBlocks(t, id, `<script src="asset:`+js+`"></script>`)
	sess := map[string]string{"Cookie": sessionCookieFor(w.srv)}
	path := "/pages/" + strconv.FormatInt(id, 10) + "/versions/" + strconv.Itoa(v) + "/assets/" + js
	l := w.liveLink(t, id)
	for _, p := range []struct {
		name, path string
		hdr        map[string]string
	}{{"owner", path, sess}, {"link", pages.LinkPath(l.Token) + "/assets/" + js, nil}} {
		for _, nav := range []map[string]string{
			{"Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-User": "?1"},
			{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Mode": "navigate"},
			{"Sec-Fetch-Dest": "script", "Sec-Fetch-Mode": "no-cors"},
		} {
			r := w.get(t, p.path, merge(p.hdr, nav))
			if r.Code != http.StatusForbidden || strings.Contains(r.Body.String(), "document.title") {
				t.Errorf("%s route, %v: %d %q", p.name, nav, r.Code, r.Body.String())
			}
		}
		r := w.get(t, p.path, merge(p.hdr, map[string]string{"Sec-Fetch-Dest": "empty", "Sec-Fetch-Mode": "cors"}))
		vary := strings.Join(r.Header().Values("Vary"), ",")
		if r.Code != http.StatusOK || !strings.Contains(vary, "Sec-Fetch-Dest") || !strings.Contains(vary, "Sec-Fetch-Mode") {
			t.Errorf("%s route, the shell's fetch: %d, Vary %q (a kept copy would answer a navigation)", p.name, r.Code, vary)
		}
	}
}
