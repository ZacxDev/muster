package pages

import (
	"net/http"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------------------
// HOW AN ASSET GOES OUT (docs/pages.md "Assets"; internal/api page_assets.go
// and page_asset_stream.go serve it).
//
// 🔴 AN ASSET RESPONSE IS NEVER A PAGE. Whatever the type — SVG and
// JavaScript included — every asset response is:
//   - its own type (AssetContentType), never text/html, with nosniff, so no
//     browser reads it as anything else;
//   - an ATTACHMENT, so opening its address in a tab downloads it and never
//     renders it;
//   - under AssetCSP, a sandbox with nothing allowed: were it rendered as a
//     document anyway (an SVG opened directly), it has an opaque origin and
//     runs no script;
//   - refused outright when the browser says it is fetched as anything but
//     what reads it (AssetFetchDestOK): a <script>, a <link rel=stylesheet>,
//     a frame, a navigation of muster's own origin cannot load it, so a page's
//     JavaScript asset is never a script of muster's origin.
// The shell (muster's document) is the only reader of the fetch routes, and
// a <video> or <audio> of the page's frame the only reader of the stream
// route (asset_stream.go).
// ---------------------------------------------------------------------------

// AssetCSP is the Content-Security-Policy on every asset response.
const AssetCSP = "default-src 'none'; frame-ancestors 'none'; sandbox"

// AssetContentType is the Content-Type an asset of type ct is served with:
// its own, with charset=utf-8 for a text one.
func AssetContentType(ct string) string {
	switch AssetKindOf(ct) {
	case KindScript, KindStyle, KindText, KindData:
		return ct + "; charset=utf-8"
	case KindModel:
		if ct == "model/gltf+json" || ct == "model/obj" || ct == "model/mtl" {
			return ct + "; charset=utf-8"
		}
	case KindImage:
		if ct == "image/svg+xml" {
			return ct + "; charset=utf-8"
		}
	}
	return ct
}

// SetAssetHeaders sets every header an asset response carries but its length
// and range (the route's), for asset a. It overwrites (Set) whatever an
// earlier middleware put there.
//
// Cross-Origin-Resource-Policy is same-origin, but for a STREAM (stream): its
// reader is a <video> in the page's sandboxed frame, whose origin is opaque —
// never muster's — so a browser enforcing CORP would refuse it same-origin.
// The stream's cap is its credential (internal/api page_asset_stream.go):
// cross-origin lets the frame play what the cap names, and nothing else is
// served under it.
func SetAssetHeaders(h http.Header, a Asset, disposition string, stream bool) {
	h.Set("Content-Type", AssetContentType(a.ContentType))
	h.Set("Content-Disposition", disposition)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", AssetCSP)
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if stream {
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	}
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Accept-Ranges", "bytes")
}

// AssetFetchDestOK reports whether a request whose Sec-Fetch-Dest is dest may
// read an asset: "" (a browser that does not say, or no browser) or "empty"
// (the shell's fetch) on the fetch routes; on the stream route also "video"
// and "audio" (the frame's media element) — never "script", "style",
// "document", "iframe" or anything else.
func AssetFetchDestOK(dest string, stream bool) bool {
	switch strings.ToLower(strings.TrimSpace(dest)) {
	case "", "empty":
		return true
	case "video", "audio":
		return stream
	}
	return false
}

// AssetRangeChunk is the most bytes one OPEN-ENDED range read (bytes=N-, a
// media element's) is answered with: the element asks again for the rest, so
// a seek or a pause costs at most this, and a link's byte budget counts what
// is served, not the file's whole size each time.
const AssetRangeChunk int64 = 8 << 20

// AssetRange is how a request's Range header reads an asset of size bytes:
//   - ok false and full true: no Range (or one this does not serve: several
//     ranges, another unit, a malformed one, which RFC 9110 lets a server
//     ignore) — the whole asset, 200;
//   - ok false and full false: no byte of it can be served — 416;
//   - ok true: bytes off to off+n-1, 206. An open-ended range (bytes=N-) is
//     cut to AssetRangeChunk; a suffix (bytes=-N) is the last N.
func AssetRange(header string, size int64) (off, n int64, ok, full bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, 0, false, true
	}
	spec, found := strings.CutPrefix(header, "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false, true
	}
	first, last, found := strings.Cut(strings.TrimSpace(spec), "-")
	if !found {
		return 0, 0, false, true
	}
	if first == "" {
		// A suffix: the last N bytes.
		k, err := strconv.ParseInt(last, 10, 64)
		if err != nil || k < 0 {
			return 0, 0, false, true
		}
		if k == 0 || size == 0 {
			return 0, 0, false, false
		}
		k = min(k, size)
		return size - k, k, true, false
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false, true
	}
	if start >= size {
		return 0, 0, false, false
	}
	end := size - 1
	if last == "" {
		end = min(end, start+AssetRangeChunk-1)
	} else {
		e, err := strconv.ParseInt(last, 10, 64)
		if err != nil || e < start {
			return 0, 0, false, true
		}
		end = min(end, e)
	}
	return start, end - start + 1, true, false
}

// MediaStreamPath begins a stream's URL: GET /page-media/{cap}, a video or
// audio asset the page's frame plays in ranges (internal/api
// page_asset_stream.go). The shell mints the cap; the frame's <video> or
// <audio> reads it.
const MediaStreamPath = "/page-media/"

// MediaStreamSource is the content policy's media-src source that lets a
// frame on origin (scheme://host[:port], the content document's own) play
// streams, and nothing else of muster's: the path is the stream route's
// prefix only.
func MediaStreamSource(origin string) string {
	return strings.TrimRight(origin, "/") + MediaStreamPath
}

// MediaStreamAllowed reports whether a content document under csp may play a
// stream: its media-src (or, without one, default-src) has a source that
// names MediaStreamPath, or 'self'. Without it the shell mints no stream and
// the SDK hands each video over whole (as a blob:), as before.
//
// 🔴 THE POLICY IS NOT WIDENED HERE. The content policy is its own owner's
// (render.go ContentCSP, and the per-page capabilities built from it);
// this only reads it, so the shell offers streams exactly when the frame
// may play them.
func MediaStreamAllowed(csp string) bool {
	var media, def []string
	for _, d := range strings.Split(csp, ";") {
		f := strings.Fields(d)
		if len(f) == 0 {
			continue
		}
		switch strings.ToLower(f[0]) {
		case "media-src":
			media = append([]string{"media-src"}, f[1:]...)
		case "default-src":
			def = append([]string{"default-src"}, f[1:]...)
		}
	}
	src := media
	if src == nil {
		src = def
	}
	for _, t := range src[min(1, len(src)):] {
		if t == "'self'" || strings.HasSuffix(t, MediaStreamPath) {
			return true
		}
	}
	return false
}
