package plugins

import (
	"bytes"
	"image"
	_ "image/jpeg" // image.DecodeConfig of a JPEG (CheckVenueMedia's dimensions)
	_ "image/png"  // and of a PNG
	"regexp"
	"strings"
	"unicode/utf16"
)

// THE VENUE RULES OF AN OUTBOUND DRAFT (docs/plugins.md "Venue rules"): the
// shape a body and its media must have for the venue to take them, checked
// when the officer FILES the draft (FileOutbound), so a draft the venue cannot
// take is refused in the officer's own turn — with the part, its length and
// the limit — instead of reaching the plugin, being refused there, and coming
// back a round trip later as a draft.refused item.
//
// 🔴 THIS IS THE ONE PLACE THESE RULES LIVE. A venue this table does not name
// gets no check here: muster does not invent limits for a venue it does not
// know (the plugin's own check still applies to every draft).
//
// The rules are the venue's, not a plugin's: a plugin may refuse more (its
// check is the final word), never less.

// Venue names with rules (as a plugin names them on its messages and drafts).
const (
	VenueX         = "x"
	VenueReddit    = "reddit"
	VenueInstagram = "instagram"
	VenueFacebook  = "facebook"
)

// MaxMediaRefsWidest is the most media any venue takes on one draft (an
// instagram or a facebook post: MaxMediaRefsFor). It is the officer tool's
// maxItems and the schema's bound (migration 0195); the venue's own bound,
// MaxMediaRefsFor, is what a filing is held to.
const MaxMediaRefsWidest = 10

// MaxMediaRefsFor is the most media an outbound draft to venue may carry:
// MaxMediaRefsWidest on instagram and facebook (a carousel, or a post's
// attached photos), MaxMediaRefs everywhere else.
func MaxMediaRefsFor(venue string) int {
	switch venue {
	case VenueInstagram, VenueFacebook:
		return MaxMediaRefsWidest
	}
	return MaxMediaRefs
}

const (
	// InstagramMaxCaption is the longest caption (or comment) instagram
	// takes, counted by CaptionLength.
	InstagramMaxCaption = 2200
	// InstagramMaxHashtags is the most hashtags one instagram caption may
	// carry (HashtagCount).
	InstagramMaxHashtags = 30
	// InstagramMaxImageBytes is the largest image instagram takes. muster's
	// own cap on an uploaded image (MaxImageBytes) is lower today, so this
	// only bites if that cap is ever raised.
	InstagramMaxImageBytes = 8_000_000
	// FacebookMaxPost is the longest text a facebook post takes
	// (CaptionLength).
	FacebookMaxPost = 63206
)

// instagramAspectMin and instagramAspectMax bound an instagram image's
// width:height, as integer fractions: 4:5 (portrait) to 1.91:1 (landscape).
var (
	instagramAspectMin = [2]int{4, 5}
	instagramAspectMax = [2]int{191, 100}
)

// CaptionLength is text's length in UTF-16 code units, the unit instagram
// and facebook count a caption in: a code point outside the Basic
// Multilingual Plane (most emoji) counts 2. It errs LONG against a count of
// characters, never short.
func CaptionLength(text string) int {
	return len(utf16.Encode([]rune(text)))
}

// hashtagRE is one hashtag as HashtagCount counts it: '#' followed by a
// letter, a digit or '_'.
var hashtagRE = regexp.MustCompile(`#[\p{L}\p{N}_]`)

// HashtagCount is the number of hashtags in text: every '#' followed by a
// letter, a digit or '_'. It errs LONG: "#a#b" counts 2.
func HashtagCount(text string) int {
	return len(hashtagRE.FindAllStringIndex(text, -1))
}

const (
	// XMaxWeight is the most a post on X may weigh (XWeightedLength).
	XMaxWeight = 280
	// XMaxThreadParts bounds an X thread: X's composer takes at most 25
	// posts in one thread.
	XMaxThreadParts = 25
	// XURLWeight is what X counts for every link, whatever its length (X
	// wraps each one in a t.co link of this length).
	XURLWeight = 23
	// XThreadSeparator splits an X post's body into a thread: a line that is
	// exactly this (trailing whitespace ignored). In a reply it is not a
	// split: a reply is one part.
	XThreadSeparator = "---8<---"
)

// xURLRE is what XWeightedLength counts as a link: an optional http(s)
// scheme, a host of dot-separated labels ending in a letters-only label of
// two or more, and an optional path up to the next space. Wider than X's own
// detection (which also wants a known top-level domain), so a word it takes
// for a link that X does not is counted 23 — longer than its own length only
// when it is shorter than 23, which errs long.
var xURLRE = regexp.MustCompile(`(?i)(?:https?://)?(?:[a-z0-9-]+\.)+[a-z]{2,}(?:/[^\s\p{Z}]*)?`)

// xLight reports whether code point r weighs 1 on X: twitter-text v3's
// weight-100 ranges (U+0000-U+10FF, U+2000-U+200D, U+2010-U+201F,
// U+2032-U+2037). Every other code point (CJK, emoji, …) weighs 2.
func xLight(r rune) bool {
	return r <= 0x10FF || (r >= 0x2000 && r <= 0x200D) || (r >= 0x2010 && r <= 0x201F) || (r >= 0x2032 && r <= 0x2037)
}

// XWeightedLength is text's length as X counts it against XMaxWeight
// (twitter-text v3's weighting): every link XURLWeight; every other code
// point 1 in xLight's ranges and 2 outside them.
//
// ⚠ It errs LONG, never short, against X's own count: twitter-text counts a
// whole emoji sequence (a ZWJ family, a flag, a skin tone) as 2, and this
// counts each code point of it. So a part this passes, X takes.
func XWeightedLength(text string) int {
	n := 0
	rest := xURLRE.ReplaceAllStringFunc(text, func(string) string {
		n += XURLWeight
		return "" // the spaces around it stay, and are counted below
	})
	for _, r := range rest {
		if xLight(r) {
			n++
		} else {
			n += 2
		}
	}
	return n
}

// normPart is one part's text as it is posted: line endings LF, trailing
// whitespace off every line, leading and trailing blank lines dropped.
func normPart(s string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimRight(ln, " \t\f\v ")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// XParts is body split into the posts it becomes on X: for a post, the
// thread parts between XThreadSeparator lines (one part when it has none);
// for a reply, the whole body as one part. Each part is normPart'd.
func XParts(body, targetKind string) []string {
	if targetKind != TargetPost {
		return []string{normPart(body)}
	}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n"), "\n")
	var parts []string
	var cur []string
	for _, ln := range lines {
		if strings.TrimRight(ln, " \t\f\v ") == XThreadSeparator {
			parts = append(parts, normPart(strings.Join(cur, "\n")))
			cur = nil
			continue
		}
		cur = append(cur, ln)
	}
	return append(parts, normPart(strings.Join(cur, "\n")))
}

// CheckVenueRules refuses (ErrInvalid) an outbound draft of targetKind on
// venue whose body (as screened) or media count the venue cannot take:
//
//   - x, a post or a reply: every part (XParts) weighs at most XMaxWeight
//     (XWeightedLength) and none is empty; a thread has at most
//     XMaxThreadParts parts, and media[i] goes on part i+1, so a thread has
//     no more media than parts. A single post or a reply carries up to
//     MaxMediaRefs media (validate's bound).
//   - reddit, a reply: no media.
//   - instagram, a post: a caption of at most InstagramMaxCaption
//     (CaptionLength) with at most InstagramMaxHashtags hashtags, and 1 to
//     MaxMediaRefsWidest media (instagram has no post without an image).
//   - instagram, a reply (a comment): at most InstagramMaxCaption, no media.
//   - facebook, a post: at most FacebookMaxPost (CaptionLength).
//   - facebook, a reply (a comment): at most 1 medium.
//
// The media count's upper bound is validate's (MaxMediaRefsFor); the bytes
// of each medium are checked when they are uploaded (CheckVenueMedia).
//
// Any other venue or target kind: nil (no rule is known).
func CheckVenueRules(venue, targetKind, body string, media int) error {
	switch {
	case venue == VenueInstagram && (targetKind == TargetPost || targetKind == TargetReply):
		what := "an instagram caption"
		if targetKind == TargetReply {
			what = "an instagram comment"
		}
		if n := CaptionLength(body); n > InstagramMaxCaption {
			return invalid("%s is at most %d characters (an emoji outside the basic plane counts 2); this one is %d: shorten it",
				what, InstagramMaxCaption, n)
		}
		if n := HashtagCount(body); n > InstagramMaxHashtags {
			return invalid("%s carries at most %d hashtags; this one has %d", what, InstagramMaxHashtags, n)
		}
		if targetKind == TargetReply && media > 0 {
			return invalid("an instagram reply carries no media: leave media out")
		}
		if targetKind == TargetPost && media == 0 {
			return invalid("an instagram post carries 1 to %d images: name its media", MaxMediaRefsWidest)
		}
	case venue == VenueFacebook && targetKind == TargetPost:
		if n := CaptionLength(body); n > FacebookMaxPost {
			return invalid("a facebook post is at most %d characters; this one is %d: shorten it", FacebookMaxPost, n)
		}
	case venue == VenueFacebook && targetKind == TargetReply:
		if media > 1 {
			return invalid("a facebook reply carries at most 1 medium; this one names %d", media)
		}
	case venue == VenueReddit && targetKind == TargetReply:
		if media > 0 {
			return invalid("a reddit reply carries no media: leave media out")
		}
	case venue == VenueX && (targetKind == TargetPost || targetKind == TargetReply):
		parts := XParts(body, targetKind)
		if len(parts) > XMaxThreadParts {
			return invalid("an x thread has at most %d parts; this one has %d", XMaxThreadParts, len(parts))
		}
		for i, p := range parts {
			if p == "" {
				return invalid("x part %d of %d is empty: a thread part needs text (parts are separated by a line that is exactly %s)",
					i+1, len(parts), XThreadSeparator)
			}
			if w := XWeightedLength(p); w > XMaxWeight {
				return invalid("x part %d of %d is %d characters as X counts them; the limit is %d (a link counts %d, CJK and emoji 2): shorten it%s",
					i+1, len(parts), w, XMaxWeight, XURLWeight, xSplitHint(targetKind))
			}
		}
		if len(parts) > 1 && media > len(parts) {
			return invalid("an x thread puts media[i] on part i+1: %d media for %d parts", media, len(parts))
		}
	}
	return nil
}

// ImageSize is the width and height of an image's bytes (a JPEG or a PNG),
// or ok false when they do not decode as one.
func ImageSize(b []byte) (width, height int, ok bool) {
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || c.Width <= 0 || c.Height <= 0 {
		return 0, 0, false
	}
	return c.Width, c.Height, true
}

// CheckVenueMedia refuses (ErrInvalid) one uploaded medium of an outbound
// draft to venue that the venue cannot take: its type, its size and, for an
// image, its width and height (0 when they could not be read):
//
//   - instagram: a JPEG only, of at most InstagramMaxImageBytes, whose
//     width:height is between 4:5 and 1.91:1.
//   - facebook: a JPEG or a PNG only (no WebP, no video).
//
// Any other venue: nil (no rule is known; muster's own caps, MediaTypes,
// still apply).
func CheckVenueMedia(venue, contentType string, size int64, width, height int) error {
	switch venue {
	case VenueInstagram:
		switch {
		case contentType != "image/jpeg":
			return invalid("instagram takes a JPEG only, not %s: convert it", contentType)
		case size > InstagramMaxImageBytes:
			return invalid("an instagram image is at most %d bytes; this one is %d", InstagramMaxImageBytes, size)
		case width <= 0 || height <= 0:
			return invalid("the image's width and height could not be read, so instagram's aspect ratio cannot be checked")
		// width/height >= 4/5 and <= 191/100, in integers
		case width*instagramAspectMin[1] < height*instagramAspectMin[0]:
			return invalid("an instagram image is at most as tall as 4:5 (width:height); this one is %dx%d: crop it", width, height)
		case width*instagramAspectMax[1] > height*instagramAspectMax[0]:
			return invalid("an instagram image is at most as wide as 1.91:1 (width:height); this one is %dx%d: crop it", width, height)
		}
	case VenueFacebook:
		if contentType != "image/jpeg" && contentType != "image/png" {
			return invalid("facebook takes a JPEG or a PNG here, not %s", contentType)
		}
	}
	return nil
}

// xSplitHint is how an over-long X body could be split, by target kind.
func xSplitHint(targetKind string) string {
	if targetKind == TargetPost {
		return ", or split the post into a thread with a line that is exactly " + XThreadSeparator
	}
	return " (a reply is one part: " + XThreadSeparator + " in a reply is not a split)"
}
