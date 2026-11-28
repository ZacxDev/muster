package plugins

import (
	"errors"
	"strings"
	"testing"
)

// TestMaxMediaRefsFor pins each venue's media bound with literal values: 10
// on instagram and facebook (a carousel, a post's photos), 4 elsewhere — and
// the widest bound, which the schema and the tool's maxItems carry.
func TestMaxMediaRefsFor(t *testing.T) {
	for venue, want := range map[string]int{"instagram": 10, "facebook": 10, "x": 4, "reddit": 4, "example.forum": 4, "Instagram": 4} {
		if got := MaxMediaRefsFor(venue); got != want {
			t.Errorf("MaxMediaRefsFor(%q) = %d; want %d", venue, got, want)
		}
	}
	if MaxMediaRefsWidest != 10 {
		t.Errorf("MaxMediaRefsWidest = %d; want 10", MaxMediaRefsWidest)
	}
}

func TestCaptionLengthAndHashtagCount(t *testing.T) {
	for _, c := range []struct {
		in       string
		length   int
		hashtags int
	}{
		{"hola", 4, 0},
		{"ñandú", 5, 0}, // in the basic plane: 1 each
		{"ok 🙂", 5, 0},  // outside it: 2
		{"#uno #dos #tres", 15, 3},
		{"#a#b", 4, 2},     // errs long
		{"# spaced", 8, 0}, // '#' then a space is no hashtag
		{"#café #42 #_x", 13, 3},
		{"precio: 5# no", 13, 0},
	} {
		if got := CaptionLength(c.in); got != c.length {
			t.Errorf("CaptionLength(%q) = %d; want %d", c.in, got, c.length)
		}
		if got := HashtagCount(c.in); got != c.hashtags {
			t.Errorf("HashtagCount(%q) = %d; want %d", c.in, got, c.hashtags)
		}
	}
}

func TestCheckVenueRulesInstagramAndFacebook(t *testing.T) {
	tags := func(n int) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(" #t")
			b.WriteByte(byte('a' + i%26))
		}
		return b.String()
	}
	for _, c := range []struct {
		name, venue, kind, body string
		media                   int
		want                    string
	}{
		{"instagram post at 2200", VenueInstagram, TargetPost, strings.Repeat("a", 2200), 1, ""},
		{"instagram post at 2201", VenueInstagram, TargetPost, strings.Repeat("a", 2201), 1,
			"plugins: invalid: an instagram caption is at most 2200 characters (an emoji outside the basic plane counts 2); this one is 2201: shorten it"},
		{"instagram post: an emoji counts 2", VenueInstagram, TargetPost, strings.Repeat("🙂", 1101), 1,
			"plugins: invalid: an instagram caption is at most 2200 characters (an emoji outside the basic plane counts 2); this one is 2202: shorten it"},
		{"instagram post: 30 hashtags", VenueInstagram, TargetPost, "a caption" + tags(30), 1, ""},
		{"instagram post: 31 hashtags", VenueInstagram, TargetPost, "a caption" + tags(31), 1,
			"plugins: invalid: an instagram caption carries at most 30 hashtags; this one has 31"},
		{"instagram post: no media", VenueInstagram, TargetPost, "a caption", 0,
			"plugins: invalid: an instagram post carries 1 to 10 images: name its media"},
		{"instagram post: 10 media", VenueInstagram, TargetPost, "a caption", 10, ""},
		{"instagram reply: no media", VenueInstagram, TargetReply, "gracias", 0, ""},
		{"instagram reply: a medium", VenueInstagram, TargetReply, "gracias", 1,
			"plugins: invalid: an instagram reply carries no media: leave media out"},
		{"instagram reply at 2201", VenueInstagram, TargetReply, strings.Repeat("a", 2201), 0,
			"plugins: invalid: an instagram comment is at most 2200 characters (an emoji outside the basic plane counts 2); this one is 2201: shorten it"},
		{"facebook post at 63206", VenueFacebook, TargetPost, strings.Repeat("a", 63206), 0, ""},
		{"facebook post at 63207", VenueFacebook, TargetPost, strings.Repeat("a", 63207), 0,
			"plugins: invalid: a facebook post is at most 63206 characters; this one is 63207: shorten it"},
		{"facebook post: 10 media, 40 hashtags", VenueFacebook, TargetPost, "a post" + tags(40), 10, ""},
		{"facebook reply: one medium", VenueFacebook, TargetReply, "gracias", 1, ""},
		{"facebook reply: two media", VenueFacebook, TargetReply, "gracias", 2,
			"plugins: invalid: a facebook reply carries at most 1 medium; this one names 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := venueErr(t, c.venue, c.kind, c.body, c.media); got != c.want {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

// TestCheckVenueMedia pins the per-medium rules with literal sizes: on
// instagram a JPEG only, at most 8,000,000 bytes, between 4:5 and 1.91:1
// (each bound at exactly the ratio and one pixel past it); on facebook a JPEG
// or a PNG; anywhere else nothing.
func TestCheckVenueMedia(t *testing.T) {
	const jpg, png = "image/jpeg", "image/png"
	for _, c := range []struct {
		name, venue, ct string
		size            int64
		w, h            int
		want            string
	}{
		{"instagram 1080x1350 (4:5)", VenueInstagram, jpg, 300_000, 1080, 1350, ""},
		{"instagram 1080x1351", VenueInstagram, jpg, 300_000, 1080, 1351,
			"plugins: invalid: an instagram image is at most as tall as 4:5 (width:height); this one is 1080x1351: crop it"},
		{"instagram 1910x1000 (1.91:1)", VenueInstagram, jpg, 300_000, 1910, 1000, ""},
		{"instagram 1911x1000", VenueInstagram, jpg, 300_000, 1911, 1000,
			"plugins: invalid: an instagram image is at most as wide as 1.91:1 (width:height); this one is 1911x1000: crop it"},
		{"instagram square", VenueInstagram, jpg, 300_000, 1080, 1080, ""},
		{"instagram a PNG", VenueInstagram, png, 300_000, 1080, 1080,
			"plugins: invalid: instagram takes a JPEG only, not image/png: convert it"},
		{"instagram a video", VenueInstagram, "video/mp4", 300_000, 0, 0,
			"plugins: invalid: instagram takes a JPEG only, not video/mp4: convert it"},
		{"instagram 8,000,000 bytes", VenueInstagram, jpg, 8_000_000, 1080, 1080, ""},
		{"instagram 8,000,001 bytes", VenueInstagram, jpg, 8_000_001, 1080, 1080,
			"plugins: invalid: an instagram image is at most 8000000 bytes; this one is 8000001"},
		{"instagram unreadable size", VenueInstagram, jpg, 300_000, 0, 0,
			"plugins: invalid: the image's width and height could not be read, so instagram's aspect ratio cannot be checked"},
		{"facebook a JPEG", VenueFacebook, jpg, 300_000, 3000, 500, ""},
		{"facebook a PNG", VenueFacebook, png, 300_000, 0, 0, ""},
		{"facebook a WebP", VenueFacebook, "image/webp", 300_000, 0, 0,
			"plugins: invalid: facebook takes a JPEG or a PNG here, not image/webp"},
		{"x a WebP", VenueX, "image/webp", 300_000, 0, 0, ""},
		{"elsewhere a tall PNG", "example.forum", png, 300_000, 10, 1000, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ""
			if err := CheckVenueMedia(c.venue, c.ct, c.size, c.w, c.h); err != nil {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("%v; want ErrInvalid", err)
				}
				got = err.Error()
			}
			if got != c.want {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}
