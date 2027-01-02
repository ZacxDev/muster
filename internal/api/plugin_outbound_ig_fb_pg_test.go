package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

// encodedImage is a real w x h image's bytes (JPEG or PNG), so the upload
// route reads its dimensions from the bytes as it would from a plugin's.
func encodedImage(t *testing.T, ct string, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var b bytes.Buffer
	var err error
	if ct == "image/png" {
		err = png.Encode(&b, img)
	} else {
		err = jpeg.Encode(&b, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// mediaRefs is n media refs, img/1 … img/n.
func mediaRefs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("img/%d", i+1)
	}
	return out
}

// TestAnInstagramPostTakesTenMediaAndXStaysAtFour (officer_post_draft, end
// to end through the store and the schema): an instagram and a facebook post
// file with 10 media (refused before: at most 4, in Go and in the CHECK); 11
// are refused naming the venue's bound; an x post with 5 is still refused,
// naming 4; an instagram post with none is refused. Nothing refused is filed.
func TestAnInstagramPostTakesTenMediaAndXStaysAtFour(t *testing.T) {
	w := newOutboundWorld(t, true)
	post := func(venue string, n int) (int64, string) {
		b, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": venue,
			"target": map[string]string{"kind": "post"}, "body": "A carousel of the week's modules.", "media": mediaRefs(n)})
		return w.postDraft(string(b))
	}
	for _, venue := range []string{"instagram", "facebook"} {
		id, out := post(venue, 10)
		if id == 0 {
			t.Fatalf("a %s post with 10 media: %s; want filed", venue, out)
		}
		if d := w.draft(id); len(d.MediaRefs) != 10 || d.VenueText() != venue {
			t.Fatalf("the filed %s draft: %d media refs, venue %q", venue, len(d.MediaRefs), d.VenueText())
		}
		if id, out := post(venue, 11); id != 0 || !strings.Contains(out, "at most 10 media on venue "+venue) {
			t.Fatalf("a %s post with 11 media: %s; want refused naming 10", venue, out)
		}
	}
	if id, out := post("x", 5); id != 0 || !strings.Contains(out, "at most 4 media on venue x") {
		t.Fatalf("an x post with 5 media: %s; want refused naming 4", out)
	}
	if id, out := post("x", 4); id == 0 {
		t.Fatalf("control: an x post with 4 media: %s; want filed", out)
	}
	if id, out := post("instagram", 0); id != 0 || !strings.Contains(out, "an instagram post carries 1 to 10 images") {
		t.Fatalf("an instagram post with no media: %s; want refused", out)
	}
}

// TestTheInstagramUploadChecksTypeAndAspect (the upload route, real bytes):
// muster reads each image's width and height from the bytes the plugin
// uploads, and an instagram draft refuses a PNG, a JPEG taller than 4:5 and
// one wider than 1.91:1, and takes a 4:5 JPEG; a facebook draft refuses a
// WebP and takes a PNG; a draft on a venue with no media rules takes the tall
// PNG instagram refused. A refused upload stores nothing.
func TestTheInstagramUploadChecksTypeAndAspect(t *testing.T) {
	w := newOutboundWorld(t, true)
	file := func(venue string, n int) int64 {
		b, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": venue,
			"target": map[string]string{"kind": "post"}, "body": "This week's modules.", "media": mediaRefs(n)})
		id, out := w.postDraft(string(b))
		if id == 0 {
			t.Fatalf("file a %s post: %s", venue, out)
		}
		return id
	}
	ig := file("instagram", 4)
	tallPNG := encodedImage(t, "image/png", 40, 100)
	for _, c := range []struct {
		name, ref, ct string
		body          []byte
		code          int
		want          string
	}{
		{"a PNG", "img/1", "image/png", encodedImage(t, "image/png", 40, 50), http.StatusBadRequest, "instagram takes a JPEG, or an MP4 as a reel, not image/png"},
		{"a JPEG taller than 4:5", "img/1", "image/jpeg", encodedImage(t, "image/jpeg", 40, 51), http.StatusBadRequest, "at most as tall as 4:5"},
		{"a JPEG wider than 1.91:1", "img/2", "image/jpeg", encodedImage(t, "image/jpeg", 200, 100), http.StatusBadRequest, "at most as wide as 1.91:1"},
		{"a 4:5 JPEG", "img/1", "image/jpeg", encodedImage(t, "image/jpeg", 40, 50), http.StatusCreated, `"ref":"img/1"`},
		{"a square JPEG", "img/2", "image/jpeg", encodedImage(t, "image/jpeg", 64, 64), http.StatusCreated, `"ref":"img/2"`},
	} {
		if rec := w.upload(w.tok, ig, c.ref, c.ct, c.body, sumHex(c.body)); rec.Code != c.code || !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("instagram, %s: %d %s; want %d containing %q", c.name, rec.Code, rec.Body.String(), c.code, c.want)
		}
	}
	if d := w.draft(ig); len(d.Media) != 2 {
		t.Fatalf("the instagram draft's stored media: %+v; want the two accepted uploads only", d.Media)
	}

	fb := file("facebook", 2)
	if rec := w.upload(w.tok, fb, "img/1", "image/webp", outWebPBytes, sumHex(outWebPBytes)); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "facebook takes a JPEG or a PNG here, or an MP4 as a reel, not image/webp") {
		t.Errorf("facebook, a WebP: %d %s; want refused", rec.Code, rec.Body.String())
	}
	if rec := w.upload(w.tok, fb, "img/1", "image/png", tallPNG, sumHex(tallPNG)); rec.Code != http.StatusCreated {
		t.Errorf("facebook, a PNG: %d %s; want 201", rec.Code, rec.Body.String())
	}

	other := file("example.forum", 1)
	if rec := w.upload(w.tok, other, "img/1", "image/png", tallPNG, sumHex(tallPNG)); rec.Code != http.StatusCreated {
		t.Errorf("a venue with no media rules, a tall PNG: %d %s; want 201", rec.Code, rec.Body.String())
	}
}

// TestPostDraftToolMediaBoundIsTheWidestVenues: officer_post_draft's media
// maxItems is 10 (instagram's and facebook's bound), so a client that
// enforces the schema never refuses a carousel muster would take.
func TestPostDraftToolMediaBoundIsTheWidestVenues(t *testing.T) {
	props, _ := postDraftToolDef().Parameters["properties"].(map[string]any)
	media, _ := props["media"].(map[string]any)
	if media["maxItems"] != 10 {
		t.Fatalf("officer_post_draft media maxItems = %v; want 10", media["maxItems"])
	}
	if d, _ := media["description"].(string); !strings.Contains(d, "At most 4 (10 on venues instagram and facebook)") {
		t.Fatalf("officer_post_draft media description: %q", d)
	}
}
