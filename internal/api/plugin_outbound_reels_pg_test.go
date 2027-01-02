package api

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// Reels (venue_rules.go checkReel, CheckVenueVideoAlone) end to end: an
// instagram or facebook post whose one medium is an MP4 is a reel. The bytes'
// width, height and length are read from the MP4 the owner binds and the
// plugin uploads; a reel is one video alone; a JPEG carousel is unchanged.

// reelMP4 is an MP4 (sniffed as video/mp4) whose moov says w x h and secs
// seconds; salt makes distinct bytes.
func reelMP4(w, h int, secs float64, salt byte) []byte {
	box := func(typ string, payload ...[]byte) []byte {
		n := 8
		for _, p := range payload {
			n += len(p)
		}
		out := binary.BigEndian.AppendUint32(nil, uint32(n))
		out = append(out, typ...)
		for _, p := range payload {
			out = append(out, p...)
		}
		return out
	}
	mvhd := binary.BigEndian.AppendUint32(make([]byte, 12), 1000) // version 0, times; timescale
	mvhd = binary.BigEndian.AppendUint32(mvhd, uint32(secs*1000))
	mvhd = append(mvhd, make([]byte, 80)...)
	tkhd := make([]byte, 40) // version 0 … reserved, then the matrix
	for _, v := range []uint32{0x10000, 0, 0, 0, 0x10000, 0, 0, 0, 0x40000000, uint32(w) << 16, uint32(h) << 16} {
		tkhd = binary.BigEndian.AppendUint32(tkhd, v)
	}
	ftyp := box("ftyp", []byte("isom\x00\x00\x02\x00isomiso2avc1mp41"))
	moov := box("moov", box("mvhd", mvhd), box("trak", box("tkhd", tkhd)))
	return append(append(ftyp, moov...), box("mdat", []byte{'f', 'r', salt})...)
}

// bindRaw is POST /api/content-entries/{id}/media with files, as the owner;
// the status and body (the caller decides what is expected).
func (w *outboundWorld) bindRaw(t *testing.T, entryID int64, files ...[]byte) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for i, f := range files {
		part, _ := mw.CreateFormFile("media", "m"+strconv.Itoa(i))
		_, _ = part.Write(f)
	}
	_ = mw.Close()
	data, ct := buf.String(), mw.FormDataContentType()
	rec := w.do("POST", "/api/content-entries/"+strconv.FormatInt(entryID, 10)+"/media", data, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+w.ownerToken(t))
		r.Header.Set("Content-Type", ct)
	})
	return rec.Code, rec.Body.String()
}

// TestAReelUploadIsCheckedAsAReel (the plugin's upload route, real bytes): an
// instagram or facebook draft with ONE medium takes a 9:16 MP4 of 30 s and
// refuses a square one and one of 120 s; a draft with two media refuses an
// MP4 for either ref (two videos, or a video and an image), while a JPEG
// carousel's images still upload; a refused upload stores nothing.
func TestAReelUploadIsCheckedAsAReel(t *testing.T) {
	w := newOutboundWorld(t, true)
	file := func(venue string, n int) int64 {
		b, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": venue,
			"target": map[string]string{"kind": "post"}, "body": "Today's reel.", "media": mediaRefs(n)})
		id, out := w.postDraft(string(b))
		if id == 0 {
			t.Fatalf("file a %s post with %d media: %s", venue, n, out)
		}
		return id
	}
	up := func(id int64, ref, ct string, body []byte) (int, string) {
		rec := w.upload(w.tok, id, ref, ct, body, sumHex(body))
		return rec.Code, rec.Body.String()
	}
	for _, venue := range []string{"instagram", "facebook"} {
		one := file(venue, 1)
		if code, out := up(one, "img/1", "video/mp4", reelMP4(1080, 1080, 30, 1)); code != http.StatusBadRequest || !strings.Contains(out, "a reel on "+venue+" is 9:16") {
			t.Errorf("%s, a square MP4: %d %s; want refused 9:16", venue, code, out)
		}
		if code, out := up(one, "img/1", "video/mp4", reelMP4(1080, 1920, 120, 2)); code != http.StatusBadRequest || !strings.Contains(out, "3 to 90 seconds long; this one is 120.0 s") {
			t.Errorf("%s, a 120 s MP4: %d %s; want refused", venue, code, out)
		}
		if code, out := up(one, "img/1", "video/mp4", reelMP4(1080, 1920, 30, 3)); code != http.StatusCreated {
			t.Errorf("%s, a 9:16 MP4 of 30 s: %d %s; want 201", venue, code, out)
		}
		if d := w.draft(one); len(d.Media) != 1 || d.Media[0].ContentType != "video/mp4" {
			t.Errorf("%s: the one-medium draft's stored media: %+v; want the accepted video only", venue, d.Media)
		}

		two := file(venue, 2)
		jpg := encodedImage(t, "image/jpeg", 40, 50)
		if code, out := up(two, "img/1", "image/jpeg", jpg); code != http.StatusCreated {
			t.Fatalf("%s, a JPEG for a two-media draft: %d %s; want 201 (a carousel is unchanged)", venue, code, out)
		}
		// a video beside an image
		if code, out := up(two, "img/2", "video/mp4", reelMP4(1080, 1920, 30, 4)); code != http.StatusBadRequest || !strings.Contains(out, "a reel on "+venue+" is one video alone; this post has 2 media") {
			t.Errorf("%s, an MP4 beside a JPEG: %d %s; want refused", venue, code, out)
		}
		if d := w.draft(two); len(d.Media) != 1 {
			t.Errorf("%s: the two-media draft's stored media: %+v; want the JPEG only", venue, d.Media)
		}
		// two videos: the first is already refused
		vids := file(venue, 2)
		if code, out := up(vids, "img/1", "video/mp4", reelMP4(1080, 1920, 30, 5)); code != http.StatusBadRequest || !strings.Contains(out, "a reel on "+venue+" is one video alone; this post has 2 media") {
			t.Errorf("%s, the first of two MP4s: %d %s; want refused", venue, code, out)
		}
		if d := w.draft(vids); len(d.Media) != 0 {
			t.Errorf("%s: the two-video draft's stored media: %+v; want none", venue, d.Media)
		}
	}
	// a venue with no reel rule keeps its videos as before: two of them, any shape
	other := file("example.forum", 2)
	for i, ref := range []string{"img/1", "img/2"} {
		if code, out := up(other, ref, "video/mp4", reelMP4(640, 480, 300, byte(10+i))); code != http.StatusCreated {
			t.Errorf("example.forum, a video for %s: %d %s; want 201", ref, code, out)
		}
	}
}

// TestAReelContentEntryIsBoundCheckedAndApprovedWithNoClick: an instagram
// entry binds ONE 9:16 MP4, and its officer's draft is approved with no click
// at its plugin's check, as a carousel's is; binding two videos, a video with
// a JPEG, or a square video is refused when the owner binds it (not first on
// its day); a JPEG carousel entry binds as before, and an entry on a venue
// with no reel rule binds two videos as before.
func TestAReelContentEntryIsBoundCheckedAndApprovedWithNoClick(t *testing.T) {
	w := newContentWorld(t)
	const body = "Thirty seconds of the morning routine."
	reel := entry("r-001", body)
	reel.Venue = plugins.VenueInstagram
	carousel := entry("c-001", "Three steps, three slides.")
	carousel.Venue = plugins.VenueInstagram
	other := entry("o-001", "Two clips.")
	cs := w.createSet(t, 24, 3, reel, carousel, other)
	var e, c, o plugins.ContentEntry
	for _, x := range cs.Entries {
		switch x.Key {
		case "r-001":
			e = x
		case "c-001":
			c = x
		case "o-001":
			o = x
		}
	}

	video := reelMP4(1080, 1920, 30, 1)
	jpg := encodedImage(t, "image/jpeg", 1080, 1350)
	for _, bad := range []struct {
		name  string
		files [][]byte
		want  string
	}{
		{"two videos", [][]byte{video, reelMP4(1080, 1920, 20, 2)}, "a reel on instagram is one video alone; this post has 2 media"},
		{"a video and a JPEG", [][]byte{video, jpg}, "a reel on instagram is one video alone; this post has 2 media"},
		{"a JPEG and a video", [][]byte{jpg, video}, "a reel on instagram is one video alone; this post has 2 media"},
		{"a square video", [][]byte{reelMP4(1080, 1080, 30, 3)}, "a reel on instagram is 9:16 (width:height, portrait); this one is 1080x1080"},
	} {
		if code, out := w.bindRaw(t, e.ID, bad.files...); code != http.StatusBadRequest || !strings.Contains(out, bad.want) {
			t.Errorf("binding %s to the reel entry: %d %s; want 400 %q", bad.name, code, out, bad.want)
		}
	}
	if got, _, _ := w.ps.ContentEntry(w.ctx, e.ID); got.MediaBoundAt != nil {
		t.Fatalf("a refused binding reached the entry: %+v", got.Media)
	}
	w.bindMedia(t, e.ID, 25*time.Hour, video)
	w.bindMedia(t, c.ID, 25*time.Hour, jpg, encodedImage(t, "image/jpeg", 1080, 1080), encodedImage(t, "image/jpeg", 1080, 1349))
	w.bindMedia(t, o.ID, 25*time.Hour, reelMP4(640, 480, 300, 4), reelMP4(640, 480, 300, 5))
	w.approveSet(t, cs.ID)

	id, out := w.fileEntry(e, body, 1)
	if id == 0 {
		t.Fatalf("file the reel entry: %s", out)
	}
	if rec := w.upload(w.tok, id, "img/1", "video/mp4", video, sumHex(video)); rec.Code != http.StatusCreated {
		t.Fatalf("the plugin's upload of the reel: %d %s", rec.Code, rec.Body.String())
	}
	rec := w.check(w.tok, id, true, "")
	var got struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusOK || got.Status != "approved" {
		t.Fatalf("the reel entry's draft, checked: %d %s; want approved", rec.Code, rec.Body.String())
	}
	d := w.draft(id)
	if len(d.ApprovedMediaSHA256) != 1 || d.ApprovedMediaSHA256[0] != sumHex(video) {
		t.Fatalf("the approval's media: %v; want the video", d.ApprovedMediaSHA256)
	}
}
