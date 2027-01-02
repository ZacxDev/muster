package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/branding"
	"github.com/ZacxDev/muster/internal/imagecost"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pages/mp4test"
)

// WHAT A SHARED PAGE'S PREVIEW SHOWS OF THE PAGE, END TO END (page_preview.go;
// docs/pages.md "Link previews"). Every name and title is invented, and every
// picture and video is made by the test.

// previewWorld is a public page fixture whose agent's page the owner's token
// attaches files to.
type previewWorld struct {
	*publicPageFixture
	tok map[string]string
}

func newPreviewWorld(t *testing.T) *previewWorld {
	t.Helper()
	f := newPublicPageFixture(t)
	f.keyed(t)
	withPersonalTokens(f.pageFixture)
	f.srv.ext.Uploads.MaxBytes = 16 << 20
	f.brand(branding.Branding{Name: "Example Studio"})
	return &previewWorld{publicPageFixture: f, tok: pageBearer(mintPersonalToken(t, f.connFixture, f.owner))}
}

// flatPNG is a w×h picture of one colour.
func flatPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{c})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	green = color.RGBA{20, 180, 60, 255}
	blue  = color.RGBA{20, 60, 200, 255}
)

func (w *previewWorld) attach(t *testing.T, id int64, ct string, data []byte) string {
	t.Helper()
	code, out := w.attachOverAPI(t, id, ct, data, w.tok)
	if code != http.StatusCreated {
		t.Fatalf("attach a %s: %d %v", ct, code, out)
	}
	return out["ref"].(string)
}

// update is page_update as the page's agent.
func (w *previewWorld) update(t *testing.T, id int64, in map[string]any) map[string]any {
	t.Helper()
	return w.tool(t, w.agent, pageUpdateTool, merged(in, map[string]any{"page_id": id}))
}

func merged(a, b map[string]any) map[string]any {
	out := maps.Clone(b)
	maps.Copy(out, a)
	return out
}

// taken fails on a tool's refusal.
func taken(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	if out["error"] != nil {
		t.Fatalf("refused: %v", out["error"])
	}
	return out
}

// seen is what a stranger's app gets of link l on the public listener: the
// tags, and the picture they name.
func (w *previewWorld) seen(t *testing.T, l pages.Link) (tags map[string]string, card *httptest.ResponseRecorder) {
	t.Helper()
	shell := w.pub(http.MethodGet, pages.LinkPath(l.Token), nil, nil)
	if shell.Code != http.StatusOK {
		t.Fatalf("the link: %d", shell.Code)
	}
	tags = previewOf(shell.Body.String())
	return tags, w.pub(http.MethodGet, strings.TrimPrefix(tags["og:image"], pagesPublicBase), nil, nil)
}

// topIs reports whether the upper part of a drawn card is c.
func topIs(t *testing.T, card *httptest.ResponseRecorder, c color.RGBA) bool {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(card.Body.Bytes()))
	if err != nil || img.Bounds().Dx() != 1200 || img.Bounds().Dy() != 630 {
		t.Fatalf("the card: %d %v", card.Code, err)
	}
	got := color.RGBAModel.Convert(img.At(600, 100)).(color.RGBA)
	d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
	return d(got.R, c.R)+d(got.G, c.G)+d(got.B, c.B) < 24
}

func imageBlocks(ref string) json.RawMessage {
	return json.RawMessage(`[{"type":"markdown","text":"# Marigold\n\n![x](` + ref + `)"}]`)
}

// TestASharedPagesPreviewIsItsOwnPicture: a page with an image it shows is
// previewed with it, as a JPEG with the right tags; a cover comes first; each
// change gives the picture a new address; and the address chat apps held
// before, card.png, serves the same card.
func TestASharedPagesPreviewIsItsOwnPicture(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	l := w.liveLink(t, w.owner, id)
	tags, card := w.seen(t, l)
	if tags["og:image:type"] != "image/png" || card.Header().Get("Content-Type") != "image/png" || !strings.Contains(tags["og:image"], "/card.png?v=") {
		t.Fatalf("control: a page with no image has %v, %s", tags, card.Header().Get("Content-Type"))
	}
	addresses := []string{tags["og:image"]}

	first, cover := w.attach(t, id, "image/png", flatPNG(t, 1600, 900, green)), w.attach(t, id, "image/png", flatPNG(t, 900, 700, blue))
	for _, step := range []struct {
		name string
		in   map[string]any
		want color.RGBA
	}{
		{"the first image it shows", map[string]any{"blocks": imageBlocks(first)}, green},
		{"its cover", map[string]any{"cover": cover}, blue},
		{"a new title", map[string]any{"title": "Launch day", "summary": "Pick a date."}, blue},
		{"the cover removed", map[string]any{"cover": ""}, green},
		// Of two uploads of one name, the one the current version shows, not
		// the older one an earlier version did.
		{"another upload shown", map[string]any{"blocks": imageBlocks(cover)}, blue},
	} {
		taken(t, w.update(t, id, step.in))
		tags, card := w.seen(t, l)
		h := card.Header()
		if card.Code != http.StatusOK || tags["og:image:type"] != "image/jpeg" || h.Get("Content-Type") != "image/jpeg" || !strings.Contains(tags["og:image"], "/card.jpg?v=") ||
			tags["og:image:width"] != "1200" || tags["og:image:height"] != "630" || tags["og:type"] != "website" || tags["twitter:card"] != "summary_large_image" {
			t.Errorf("%s: %d %v %v", step.name, card.Code, tags, h)
		}
		if h.Get("Cache-Control") != "private, no-cache" || h.Get("X-Content-Type-Options") != "nosniff" || len(h.Values("Set-Cookie")) != 0 || h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: its headers: %v", step.name, h)
		}
		if !topIs(t, card, step.want) {
			t.Errorf("%s: the card shows another picture", step.name)
		}
		if n := card.Body.Len(); n > 300<<10 {
			t.Errorf("%s: %d KiB", step.name, n>>10)
		}
		if slices.Contains(addresses, tags["og:image"]) {
			t.Errorf("%s: the picture's address did not change", step.name)
		}
		addresses = append(addresses, tags["og:image"])
		old := w.pub(http.MethodGet, strings.TrimPrefix(addresses[0], pagesPublicBase), nil, nil)
		if old.Code != http.StatusOK || old.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(old.Body.Bytes(), card.Body.Bytes()) {
			t.Errorf("%s: the address held before: %d %s", step.name, old.Code, old.Header().Get("Content-Type"))
		}
	}
}

// TestAnyPictureAPageShowsIsDrawn: an inline image, and an animated GIF's
// first frame.
func TestAnyPictureAPageShowsIsDrawn(t *testing.T) {
	w := newPreviewWorld(t)
	inline := w.create(t, w.agent, "Inline", string(imageBlocks("data:image/png;base64,"+base64.StdEncoding.EncodeToString(flatPNG(t, 800, 500, green)))))
	if _, card := w.seen(t, w.liveLink(t, w.owner, inline)); !topIs(t, card, green) {
		t.Error("an inline image is not the card's")
	}
	g := &gif.GIF{}
	for _, c := range []color.RGBA{green, blue} {
		g.Image, g.Delay = append(g.Image, image.NewPaletted(image.Rect(0, 0, 800, 500), color.Palette{c})), append(g.Delay, 10)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	moving := w.create(t, w.agent, "Moving", summaryBlocks)
	taken(t, w.update(t, moving, map[string]any{"cover": w.attach(t, moving, "image/gif", b.Bytes())}))
	if _, card := w.seen(t, w.liveLink(t, w.owner, moving)); !topIs(t, card, green) {
		t.Error("an animated cover is not its first frame")
	}
}

// TestThePlainCardHoldsNothingOfThePage: `preview: "title"` on a page with a
// cover, an image and a video gives the title card of a page with none of
// them, at both addresses, no video tag, and a 404 for the video it had — and
// "" brings them back.
func TestThePlainCardHoldsNothingOfThePage(t *testing.T) {
	w := newPreviewWorld(t)
	id, bare := w.create(t, w.agent, "Launch plan", summaryBlocks), w.create(t, w.agent, "Launch plan", summaryBlocks)
	l := w.liveLink(t, w.owner, id)
	img, vid := w.attach(t, id, "image/png", flatPNG(t, 1600, 900, green)), w.attach(t, id, "video/mp4", mp4test.Video{Frames: 5000}.File())
	taken(t, w.update(t, id, map[string]any{"blocks": imageBlocks(img), "cover": img, "preview_video": vid}))
	on, _ := w.seen(t, l)
	video := strings.TrimPrefix(on["og:video"], pagesPublicBase)
	if got := w.pub(http.MethodGet, video, nil, nil); got.Code != http.StatusOK || on["og:image:type"] != "image/jpeg" {
		t.Fatalf("control: with the preview on, %d %v", got.Code, on)
	}

	out := taken(t, w.update(t, id, map[string]any{"preview": "title"}))
	if out["preview"] != "title" || out["preview_video"] != vid || !strings.Contains(pageToolText(out), "the video is not in the preview") {
		t.Errorf("page_update: %v", out)
	}
	tags, card := w.seen(t, l)
	_, plain := w.seen(t, w.liveLink(t, w.owner, bare))
	if tags["og:image:type"] != "image/png" || tags["og:video"] != "" || tags["og:type"] != "website" || !bytes.Equal(card.Body.Bytes(), plain.Body.Bytes()) {
		t.Errorf("the tags are %v; the same card as a page with no image: %v", tags, bytes.Equal(card.Body.Bytes(), plain.Body.Bytes()))
	}
	for _, p := range []string{pages.LinkPicturePath, pages.LinkCardPath, strings.TrimPrefix(strings.TrimPrefix(on["og:image"], pagesPublicBase), pages.LinkPath(l.Token))} {
		if got := w.pub(http.MethodGet, pages.LinkPath(l.Token)+p, nil, nil); !bytes.Equal(got.Body.Bytes(), plain.Body.Bytes()) {
			t.Errorf("%s still serves another card: %d %s", p, got.Code, got.Header().Get("Content-Type"))
		}
	}
	for _, p := range []string{video, pages.LinkPath(l.Token) + pages.LinkVideoPath} {
		if got := w.pub(http.MethodGet, p, nil, nil); got.Code != http.StatusNotFound {
			t.Errorf("the video, switched off: %d", got.Code)
		}
	}
	// A new version with an image keeps the choice.
	if out := taken(t, w.update(t, id, map[string]any{"blocks": imageBlocks(img)})); out["preview"] != "title" {
		t.Errorf("left out, it is not kept: %v", out)
	}
	taken(t, w.update(t, id, map[string]any{"preview": ""}))
	if back, _ := w.seen(t, l); back["og:image:type"] != "image/jpeg" || back["og:video"] != on["og:video"] {
		t.Errorf("switched on again: %v", back)
	}
}

// TestAPreviewsVideoIsThatOneFile: the tags name it, and the public listener
// serves it whole, in ranges and to a HEAD, inert, with no cookie and no CORS
// header. No other file is reachable there, its author's name for it is not
// told, and replacing it, removing it or revoking the link ends the address at
// the next request, a range included.
func TestAPreviewsVideoIsThatOneFile(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	l := w.liveLink(t, w.owner, id)
	one, two := mp4test.Video{Frames: 5000}.File(), mp4test.Video{Frames: 6000, Width: 640, Height: 360}.File()
	first, second := w.attach(t, id, "video/mp4", one), w.attach(t, id, "video/mp4", two)
	picture := w.attach(t, id, "image/png", flatPNG(t, 800, 500, green))
	base := pages.LinkPath(l.Token) + pages.LinkVideoPath
	tag := func(ref string) string { return base + "?v=" + previewVideoTag(strings.TrimPrefix(ref, "asset:")) }

	taken(t, w.update(t, id, map[string]any{"blocks": json.RawMessage(`[{"type":"markdown","text":"![x](` + second + `) ![y](` + picture + `)"}]`)}))
	if tags, _ := w.seen(t, l); tags["og:video"] != "" || w.pub(http.MethodGet, base, nil, nil).Code != http.StatusNotFound {
		t.Fatalf("a video the page only shows is in its preview: %v", tags)
	}
	taken(t, w.update(t, id, map[string]any{"preview_video": first}))
	tags, _ := w.seen(t, l)
	want := map[string]string{"og:type": "video.other", "og:video": pagesPublicBase + tag(first), "og:video:secure_url": pagesPublicBase + tag(first), "og:video:type": "video/mp4",
		"og:video:width": "1280", "og:video:height": "720", "twitter:card": "summary_large_image", "og:image:type": "image/jpeg"}
	for k, v := range want {
		if tags[k] != v {
			t.Errorf("%s = %q, want %q", k, tags[k], v)
		}
	}
	if strings.Contains(tags["og:video"], strings.TrimPrefix(first, "asset:")) {
		t.Error("the video's address holds its asset's id")
	}

	size := strconv.Itoa(len(one))
	for name, c := range map[string]struct {
		method, rng string
		code        int
		body        []byte
		crange      string
	}{
		"whole":        {http.MethodGet, "", 200, one, ""},
		"open range":   {http.MethodGet, "bytes=0-", 206, one, "bytes 0-" + strconv.Itoa(len(one)-1) + "/" + size},
		"middle":       {http.MethodGet, "bytes=100-199", 206, one[100:200], "bytes 100-199/" + size},
		"suffix":       {http.MethodGet, "bytes=-10", 206, one[len(one)-10:], "bytes " + strconv.Itoa(len(one)-10) + "-" + strconv.Itoa(len(one)-1) + "/" + size},
		"past the end": {http.MethodGet, "bytes=" + size + "-", 416, nil, "bytes */" + size},
		"HEAD":         {http.MethodHead, "", 200, nil, ""},
	} {
		h := map[string]string{"Origin": "https://chat.example"}
		if c.rng != "" {
			h["Range"] = c.rng
		}
		got := w.pub(c.method, tag(first), nil, h)
		g := got.Header()
		if got.Code != c.code || (c.body != nil && !bytes.Equal(got.Body.Bytes(), c.body)) || g.Get("Content-Range") != c.crange {
			t.Errorf("%s: %d, %d bytes, %q", name, got.Code, got.Body.Len(), g.Get("Content-Range"))
		}
		if len(g.Values("Set-Cookie")) != 0 || g.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: a cookie or CORS header: %v", name, g)
		}
		if c.code == 416 {
			continue
		}
		if g.Get("Content-Type") != "video/mp4" || g.Get("Accept-Ranges") != "bytes" || g.Get("Cache-Control") != "private, no-cache" || g.Get("X-Content-Type-Options") != "nosniff" ||
			g.Get("Content-Security-Policy") != pages.AssetCSP || !strings.Contains(g.Get("Content-Disposition"), previewVideoName) {
			t.Errorf("%s: its headers: %v", name, g)
		}
	}
	if got := w.pub(http.MethodHead, tag(first), nil, nil); got.Header().Get("Content-Length") != size || got.Body.Len() != 0 {
		t.Errorf("HEAD: %v", got.Header())
	}
	for name, p := range map[string]string{"another video": tag(second), "its picture": tag(picture), "an id": base + "?v=" + strings.TrimPrefix(second, "asset:")} {
		if got := w.pub(http.MethodGet, p, nil, nil); got.Code != http.StatusNotFound || got.Body.String() != pageLinkGone {
			t.Errorf("%s is served: %d", name, got.Code)
		}
	}

	rng := map[string]string{"Range": "bytes=100-199"}
	gone := func(what, p string) {
		t.Helper()
		if got := w.pub(http.MethodGet, p, nil, rng); got.Code != http.StatusNotFound || got.Body.String() != pageLinkGone {
			t.Errorf("%s: a range of the old address is %d", what, got.Code)
		}
	}
	taken(t, w.update(t, id, map[string]any{"preview_video": second}))
	gone("replaced", tag(first))
	if got := w.pub(http.MethodGet, tag(second), nil, nil); got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), two) {
		t.Errorf("the new one: %d", got.Code)
	}
	taken(t, w.update(t, id, map[string]any{"preview_video": ""}))
	gone("removed", tag(second))
	taken(t, w.update(t, id, map[string]any{"preview_video": first}))
	if got := w.pub(http.MethodGet, tag(first), nil, rng); got.Code != http.StatusPartialContent {
		t.Fatalf("control: picked again: %d", got.Code)
	}
	if _, err := w.pages.RevokeLink(w.as(w.owner, authz.ViaSession), id, l.ID); err != nil {
		t.Fatal(err)
	}
	gone("revoked", tag(first))
}

// TestNoDeadLinksPreviewIsServed: a pending, declined, revoked or unknown
// link's cards and video are the 404 of a link that never was, in status,
// headers and body, on both listeners. The live link is the control.
func TestNoDeadLinksPreviewIsServed(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	img, vid := w.attach(t, id, "image/png", flatPNG(t, 800, 500, green)), w.attach(t, id, "video/mp4", mp4test.Video{Frames: 50}.File())
	taken(t, w.update(t, id, map[string]any{"cover": img, "preview_video": vid}))
	owner := w.as(w.owner, authz.ViaSession)
	link := func(state pages.LinkState) pages.Link {
		l, err := w.pages.CreateLink(owner, id, state, "worker", true)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	pending, declined, revoked := link(pages.LinkPending), link(pages.LinkPending), link(pages.LinkLive)
	paths := []string{pages.LinkCardPath, pages.LinkPicturePath, pages.LinkVideoPath, pages.LinkVideoPath + "?v=" + previewVideoTag(strings.TrimPrefix(vid, "asset:"))}
	for _, p := range paths {
		if got := w.pub(http.MethodGet, pages.LinkPath(revoked.Token)+p, nil, nil); got.Code != http.StatusOK {
			t.Fatalf("control: a live link's %s: %d", p, got.Code)
		}
	}
	if _, err := w.pages.DecideLink(owner, declined.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pages.RevokeLink(owner, id, revoked.ID); err != nil {
		t.Fatal(err)
	}
	unknown, err := pages.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	for door, h := range map[string]http.Handler{"private": w.h, "public": w.public} {
		answer := func(p string) string {
			r := httptest.NewRequest(http.MethodGet, p, nil)
			r.Header.Set("Range", "bytes=0-9")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			head, _ := json.Marshal(rec.Header())
			return strconv.Itoa(rec.Code) + string(head) + rec.Body.String()
		}
		want := answer(pages.LinkPath(unknown))
		if !strings.HasPrefix(want, "404") {
			t.Fatalf("%s: an unknown link: %s", door, want)
		}
		for name, tok := range map[string]string{"unknown": unknown, "pending": pending.Token, "declined": declined.Token, "revoked": revoked.Token} {
			for _, p := range paths {
				if got := answer(pages.LinkPath(tok) + p); got != want {
					t.Errorf("%s: %s link, %s:\n%s\nwant\n%s", door, name, p, got, want)
				}
			}
		}
	}
}

// TestAVideoAChatCannotPlayIsRefused when it is named, by page_update and the
// publish API in the same sentence, and nothing is written; one that plays
// badly is taken with a note.
func TestAVideoAChatCannotPlayIsRefused(t *testing.T) {
	w := newPreviewWorld(t)
	id, elsewhere := w.create(t, w.agent, "Launch plan", summaryBlocks), w.create(t, w.agent, "Elsewhere", summaryBlocks)
	total := func() any { return w.tool(t, w.agent, pageGetTool, map[string]any{"page_id": id})["versions_total"] }
	file := func(v mp4test.Video) string { return w.attach(t, id, "video/mp4", v.File()) }
	foreign := w.attach(t, elsewhere, "video/mp4", mp4test.Video{}.File())
	before := total()
	for name, c := range map[string]struct{ ref, says string }{
		"another page's":  {foreign, foreign + " is not an asset of this page"},
		"never there":     {"asset:AAAAAAAAAAAAAAAAAAAAAA", "is not an asset of this page"},
		"not a ref":       {"https://example.com/x.mp4", "is not an asset reference"},
		"an image":        {w.attach(t, id, "image/png", flatPNG(t, 80, 80, green)), "is not an MP4"},
		"over the limit":  {file(mp4test.Video{Frames: 8 << 20}), "is at most 8 MiB"},
		"HEVC":            {file(mp4test.Video{Codec: "hvc1"}), "must be H.264"},
		"only sound":      {file(mp4test.Video{SoundOnly: true}), "cannot be read as an MP4 with a video in it"},
		"a plain setting": {"title", "is not an asset reference"},
	} {
		up := w.update(t, id, map[string]any{"preview_video": c.ref})
		msg, _ := up["error"].(string)
		rec, api := w.publish(t, id, `{"preview_video":"`+c.ref+`"}`, w.tok)
		if !strings.Contains(msg, c.says) || rec.Code != http.StatusBadRequest || api.Error != msg {
			t.Errorf("%s: page_update %q; the API %d %q; want %q", name, msg, rec.Code, api.Error, c.says)
		}
	}
	if after := total(); after != before {
		t.Errorf("a refused video wrote a version: %v then %v", before, after)
	}
	if out := w.tool(t, w.agent, pageCreateTool, map[string]any{"title": "New", "preview_video": foreign, "blocks": json.RawMessage(summaryBlocks)}); out["error"] != pageAssetsOnCreate {
		t.Errorf("on a new page: %v", out)
	}
	for name, c := range map[string]struct {
		v    mp4test.Video
		says string
	}{"index last": {mp4test.Video{IndexLast: true}, "+faststart"}, "4:4:4": {mp4test.Video{Profile: 244}, "yuv420p"}, "good": {mp4test.Video{}, ""}} {
		notes, _ := taken(t, w.update(t, id, map[string]any{"preview_video": file(c.v)}))["preview_notes"].([]any)
		if (c.says == "") != (len(notes) == 0) || (c.says != "" && !strings.Contains(notes[0].(string), c.says)) {
			t.Errorf("%s: notes %v, want one with %q", name, notes, c.says)
		}
	}
}

// TestAPreviewIsSetWithoutItsBlocks: page_update and the publish API change
// the summary, cover, preview and preview video of a page whose blocks are
// left out: a new version with the same blocks, the assets they use and the
// ones only the preview names, which are then kept. Each one left out stays;
// with nothing to change, blocks is required.
func TestAPreviewIsSetWithoutItsBlocks(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	shown, cover := w.attach(t, id, "image/png", flatPNG(t, 800, 500, green)), w.attach(t, id, "image/png", flatPNG(t, 800, 500, blue))
	vid := w.attach(t, id, "video/mp4", mp4test.Video{}.File())
	taken(t, w.update(t, id, map[string]any{"blocks": imageBlocks(shown), "summary": "One."}))
	owner := w.as(w.owner, authz.ViaSession)
	current := func() pages.Version {
		v, err := w.pages.Version(owner, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	was := current()
	ref := func(s string) string { return strings.TrimPrefix(s, "asset:") }

	out := taken(t, w.update(t, id, map[string]any{"cover": cover, "preview_video": vid}))
	v := current()
	if v.Version != was.Version+1 || pnum(out["version"]) != int64(v.Version) || out["size"] != "1 KiB of 512 KiB" || v.Title != "Launch plan" || v.Summary != "One." ||
		v.Cover != ref(cover) || v.PreviewVideo != (pages.PreviewVideo{ID: ref(vid), Width: 1280, Height: 720}) || v.SizeBytes != was.SizeBytes {
		t.Fatalf("page_update: %+v; answered %v", v, out)
	}
	if a, _ := json.Marshal(v.Blocks); string(a) != string(must2(json.Marshal(was.Blocks))) {
		t.Errorf("the blocks changed: %s", a)
	}
	assets, err := w.pages.VersionAssets(owner, id, 0)
	if err != nil || len(assets) != 3 {
		t.Errorf("the version holds %d assets, want its image, its cover and its video (%v)", len(assets), err)
	}
	rec, _ := w.publish(t, id, `{"summary":"Two."}`, w.tok)
	if v = current(); rec.Code != http.StatusCreated || v.Summary != "Two." || v.Cover != ref(cover) || v.PreviewVideo.ID != ref(vid) || len(v.Blocks) != 1 {
		t.Errorf("the publish API: %d %+v", rec.Code, v)
	}
	if rec, _ = w.publish(t, id, `{"cover":"","preview_video":"","preview":"title"}`, w.tok); rec.Code != http.StatusCreated {
		t.Fatalf("removed over the API: %d %s", rec.Code, rec.Body)
	}
	got := w.tool(t, w.agent, pageGetTool, map[string]any{"page_id": id})
	if got["summary"] != "Two." || got["cover"] != "" || got["preview_video"] != "" || got["preview"] != "title" {
		t.Errorf("page_get after: %v %v %v %v", got["summary"], got["cover"], got["preview_video"], got["preview"])
	}
	// Named by a version, it is kept; the current one need not show it.
	if _, err := w.pages.DeleteAsset(owner, pages.Creator{AgentID: w.agent.ID}, id, ref(vid)); err == nil {
		t.Error("a video an older version picked was deleted")
	}
	for _, body := range []string{`{}`, `{"notify":true}`, `{"blocks":null}`} {
		if rec, a := w.publish(t, id, body, w.tok); rec.Code != http.StatusBadRequest || !strings.HasPrefix(a.Error, "blocks is required") {
			t.Errorf("%s: %d %s", body, rec.Code, a.Error)
		}
	}
	if out := w.update(t, id, nil); !strings.HasPrefix(pageToolText(out), `{"error":"blocks is required`) {
		t.Errorf("page_update with nothing: %v", out)
	}
	if out := w.update(t, id, map[string]any{"preview": "picture"}); !strings.Contains(pageToolText(out), "preview is ") {
		t.Errorf("an unknown preview: %v", out)
	}
}

func must2(b []byte, _ error) []byte { return b }

// TestAnEmbeddedPagesPictureIsNotInThePreview: a shared page that embeds a
// private page with a cover is previewed with its own title card, and nothing
// of the other page, whether it is linked or a block.
func TestAnEmbeddedPagesPictureIsNotInThePreview(t *testing.T) {
	w := newPreviewWorld(t)
	secret := w.create(t, w.agent, "Zanzibar plan", summaryBlocks)
	taken(t, w.update(t, secret, map[string]any{"cover": w.attach(t, secret, "image/png", flatPNG(t, 800, 500, green))}))
	index := w.create(t, w.agent, "Index", summaryBlocks)
	w.write(t, w.agent, index, "[the plan]("+pageViewPath(secret)+")\n\nmore", pageBlock(secret))
	if doc := w.ownerDoc(t, index); !strings.Contains(doc, "Zanzibar") {
		t.Fatal("control: the page does not embed the other")
	}
	l := w.liveLink(t, w.owner, index)
	tags, card := w.seen(t, l)
	shell := w.pub(http.MethodGet, pages.LinkPath(l.Token), nil, nil).Body.String()
	if tags["og:image:type"] != "image/png" || card.Header().Get("Content-Type") != "image/png" || strings.Contains(shell, "Zanzibar") {
		t.Errorf("the preview: %v", tags)
	}
}

// TestAPictureThatCannotBeDrawnIsTheTitleCard, never an error: a damaged file,
// one of too many pixels, a tiny one, an SVG. It is read once, however often it
// is asked for, and the tags then say what is served.
func TestAPictureThatCannotBeDrawnIsTheTitleCard(t *testing.T) {
	w := newPreviewWorld(t)
	whole := flatPNG(t, 800, 500, green)
	huge := bytes.Clone(whole)
	copy(huge[16:24], []byte{0, 0, 0x80, 0, 0, 0, 0x80, 0}) // 32768 by 32768, says its header
	for name, c := range map[string]struct {
		ct    string
		data  []byte
		reads int
	}{
		"damaged": {"image/png", whole[:len(whole)-30], 1}, "too many pixels": {"image/png", huge, 1}, "tiny": {"image/png", flatPNG(t, 20, 20, green), 1},
		"SVG": {"image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="800" height="500"/>`), 0},
	} {
		id := w.create(t, w.agent, "Launch "+name, summaryBlocks)
		out := taken(t, w.update(t, id, map[string]any{"cover": w.attach(t, id, c.ct, c.data)}))
		if told := strings.Contains(pageToolText(out), "SVG or AVIF"); told != (name == "SVG") {
			t.Errorf("%s: told of it when it was set: %v", name, told)
		}
		l := w.liveLink(t, w.owner, id)
		before := w.objects.Gets
		for i := range 4 {
			_, card := w.seen(t, l)
			if card.Code != http.StatusOK || card.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("%s, ask %d: %d %s", name, i+1, card.Code, card.Header().Get("Content-Type"))
			}
		}
		if n := w.objects.Gets - before; n != c.reads {
			t.Errorf("%s: its file was read %d times, want %d", name, n, c.reads)
		}
		if tags, _ := w.seen(t, l); tags["og:image:type"] != "image/png" {
			t.Errorf("%s: the tags still say %s", name, tags["og:image:type"])
		}
	}
}

// TestAStrangerCannotMakeTheServerDrawMore: a card asked for again, by any ?v=
// and at both addresses, reads and decodes its picture once; and one that
// cannot have the server's one decode soon is the title card for now, which is
// not remembered.
func TestAStrangerCannotMakeTheServerDrawMore(t *testing.T) {
	was := pagePictureWait
	pagePictureWait = 10 * time.Millisecond
	t.Cleanup(func() { pagePictureWait = was })
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	taken(t, w.update(t, id, map[string]any{"cover": w.attach(t, id, "image/png", flatPNG(t, 800, 500, green))}))
	l := w.liveLink(t, w.owner, id)

	imagecost.Turn.Lock()
	_, busy := w.seen(t, l)
	imagecost.Turn.Unlock()
	if busy.Code != http.StatusOK || busy.Header().Get("Content-Type") != "image/png" {
		t.Errorf("while another image is decoded: %d %s", busy.Code, busy.Header().Get("Content-Type"))
	}
	before := w.objects.Gets
	for i := range 6 {
		p := []string{pages.LinkCardPath, pages.LinkPicturePath}[i%2] + "?v=" + strconv.Itoa(i)
		got := w.pub(http.MethodGet, pages.LinkPath(l.Token)+p, nil, nil)
		if _, err := jpeg.DecodeConfig(got.Body); got.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %v", p, got.Code, err)
		}
	}
	if n := w.objects.Gets - before; n != 1 {
		t.Errorf("the picture was read %d times for one card", n)
	}
}

// TestAPreviewsVideoSpendsTheLinksBytes: it is counted with the link's assets,
// so a crowd cannot draw more than the link's minute; at the real limit that
// is hundreds of whole plays.
func TestAPreviewsVideoSpendsTheLinksBytes(t *testing.T) {
	if plays := int64(pageAssetBudget()) / pages.MaxPreviewVideoBytes; plays < 256 {
		t.Errorf("a link's minute holds %d plays of the largest video", plays)
	}
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	file := mp4test.Video{Frames: 5000}.File()
	taken(t, w.update(t, id, map[string]any{"preview_video": w.attach(t, id, "video/mp4", file)}))
	p := pages.LinkPath(w.liveLink(t, w.owner, id).Token) + pages.LinkVideoPath
	was := pageAssetByteBudget
	pageAssetByteBudget = 2*len(file) + 100
	t.Cleanup(func() { pageAssetByteBudget = was })
	for i, want := range []int{200, 200, 429} {
		if got := w.pub(http.MethodGet, p, nil, nil); got.Code != want {
			t.Errorf("play %d: %d, want %d", i+1, got.Code, want)
		}
	}
	if got := w.pub(http.MethodGet, p, nil, map[string]string{"Range": "bytes=0-99"}); got.Code != http.StatusPartialContent {
		t.Errorf("control: what is left of it: %d", got.Code)
	}
}

// TestWhoeverSharesIsToldWhatAChatWillShow, in plain words and before it is
// public: on the page's screen with the picture itself, in the view's Share,
// on the chat's page card, in the owner's approval card and in the agent's
// results. The picture there is the page's reader's only.
func TestWhoeverSharesIsToldWhatAChatWillShow(t *testing.T) {
	w := newPreviewWorld(t)
	id := w.create(t, w.agent, "Launch plan", summaryBlocks)
	n := strconv.FormatInt(id, 10)
	told := func(step, words string) {
		t.Helper()
		for where, p := range map[string]string{"the page's screen": "/pages/" + n, "its view": "/pages/" + n + "/view", "the chat's card": "/pages/" + n + "/card?tool=page_create"} {
			if got := w.get(t, p, w.ownerHdr()); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), strings.ReplaceAll(words, "'", "&#39;")) {
				t.Errorf("%s: %s does not say %q (%d)", step, where, words, got.Code)
			}
		}
		if got := w.tool(t, w.agent, pageGetTool, map[string]any{"page_id": id}); !strings.Contains(pageToolText(got), words) {
			t.Errorf("%s: page_get does not say %q: %v", step, words, got["preview_shows"])
		}
	}
	told("no image", "Posted in a chat, the link shows the page's title on a plain card.")
	taken(t, w.update(t, id, map[string]any{"cover": w.attach(t, id, "image/png", flatPNG(t, 800, 500, green)), "preview_video": w.attach(t, id, "video/mp4", mp4test.Video{}.File())}))
	const words = "Posted in a chat, the link shows this page's cover picture, its title and a short video."
	told("a cover and a video", words)

	if !strings.Contains(w.get(t, "/pages/"+n, w.ownerHdr()).Body.String(), `src="/pages/`+n+`/link-picture"`) {
		t.Error("the page's screen does not show the picture")
	}
	if got := w.get(t, "/pages/"+n+"/link-picture", w.ownerHdr()); got.Code != http.StatusOK || !topIs(t, got, green) {
		t.Errorf("that picture: %d", got.Code)
	}
	w.session = w.other
	if got := w.get(t, "/pages/"+n+"/link-picture", w.ownerHdr()); got.Code != http.StatusNotFound {
		t.Errorf("another person's page's picture: %d", got.Code)
	}
	w.session = w.owner

	live := w.tool(t, w.agent, pageShareRequestTool, map[string]any{"page_id": id})
	if live["status"] != "live" || !strings.Contains(pageToolText(live), words) {
		t.Errorf("a share that goes live: %v", live)
	}
	w.askFlow(t)
	asked := w.tool(t, w.agent, pageShareRequestTool, map[string]any{"page_id": id})
	if asked["status"] != "pending" || !strings.Contains(pageToolText(asked), words) {
		t.Errorf("a share that asks: %v", asked)
	}
	a, err := w.srv.ext.Attention.Get(w.as(w.owner, authz.ViaSession), pnum(asked["ask_id"]))
	if err != nil || !strings.Contains(a.Question, words) {
		t.Errorf("the owner's card: %q %v", a.Question, err)
	}
}
