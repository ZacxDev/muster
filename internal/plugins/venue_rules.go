package plugins

import (
	"bytes"
	"image"
	_ "image/jpeg" // image.DecodeConfig of a JPEG (CheckVenueMedia's dimensions)
	_ "image/png"  // and of a PNG
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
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
	// VenueWhatsApp carries DMs only, to a person's JID (the officer's
	// contacts normalise its handles: builtin.NormalizeVenueHandle).
	VenueWhatsApp = "whatsapp"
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
	// InstagramMaxCaption is the longest caption instagram takes, counted by
	// CaptionLength.
	InstagramMaxCaption = 2200
	// InstagramMaxHashtags is the most hashtags one instagram caption may
	// carry (HashtagCount).
	InstagramMaxHashtags = 30
)

// instagramAspectMin and instagramAspectMax bound an instagram image's
// width:height, as integer fractions: 4:5 (portrait) to 1.91:1 (landscape).
var (
	instagramAspectMin = [2]int{4, 5}
	instagramAspectMax = [2]int{191, 100}
)

// A REEL is an instagram or facebook post whose one medium is an MP4
// (CheckVenueVideoAlone). Its video is held to the narrower of the two
// venues' rules (Meta's Reels specifications: facebook takes 3 to 90
// seconds, 9:16, at least 540x960; instagram 3 seconds to 15 minutes, any
// shape from 0.01:1 to 10:1, 9:16 recommended), so one video posts on both.
const (
	ReelMinDuration = 3 * time.Second
	ReelMaxDuration = 90 * time.Second
	ReelMinWidth    = 540
	ReelMinHeight   = 960
	// reelAspectSlackPct is how far (percent) a reel's width:height may stray
	// from 9:16: an encoder's rounding (1080x1918) is not a different shape.
	reelAspectSlackPct = 1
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
//
// The media count's upper bound is validate's (MaxMediaRefsFor); the bytes
// of each medium are checked when they are uploaded (CheckVenueMedia). A
// facebook post's text needs no rule here: facebook takes far more than an
// outbound body's own cap (MaxDraftBytes). Instagram and facebook replies
// (comments) have no rule yet: muster files none for them today.
//
// Any other venue or target kind: nil (no rule is known).
// WhatsAppMaxBody is the longest WhatsApp DM muster files, in characters
// (Unicode code points): the WhatsApp sender's own cap on a draft, so a DM
// it would refuse is refused at the filing instead.
const WhatsAppMaxBody = 300

func CheckVenueRules(venue, targetKind, body string, media int) error {
	switch {
	case venue == VenueWhatsApp && targetKind != TargetDM:
		return invalid("whatsapp carries DMs only: a %s is refused (no posts, replies, follows or likes)", targetKind)
	case venue == VenueWhatsApp && media > 0:
		return invalid("a whatsapp DM carries no media")
	case venue == VenueWhatsApp && utf8.RuneCountInString(body) > WhatsAppMaxBody:
		return invalid("a whatsapp DM is at most %d characters; this one is %d: shorten it", WhatsAppMaxBody, utf8.RuneCountInString(body))
	case venue == VenueInstagram && targetKind == TargetPost:
		const what = "an instagram caption"
		if n := CaptionLength(body); n > InstagramMaxCaption {
			return invalid("%s is at most %d characters (an emoji outside the basic plane counts 2); this one is %d: shorten it",
				what, InstagramMaxCaption, n)
		}
		if n := HashtagCount(body); n > InstagramMaxHashtags {
			return invalid("%s carries at most %d hashtags; this one has %d", what, InstagramMaxHashtags, n)
		}
		if media == 0 {
			return invalid("an instagram post carries 1 to %d images: name its media", MaxMediaRefsWidest)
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
//
// 🔴 THE SIZE AS SHOWN, NOT AS STORED: a JPEG whose EXIF orientation is 5 to
// 8 (a phone photo taken sideways) is stored rotated by a quarter turn and
// shown upright, so its width and height are swapped — or a portrait photo
// would be judged landscape, and the other way round (jpegOrientation).
func ImageSize(b []byte) (width, height int, ok bool) {
	c, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || c.Width <= 0 || c.Height <= 0 {
		return 0, 0, false
	}
	if format == "jpeg" {
		if o := jpegOrientation(b); o >= 5 && o <= 8 {
			return c.Height, c.Width, true
		}
	}
	return c.Width, c.Height, true
}

// jpegOrientation is a JPEG's EXIF orientation (1-8), or 0 when it carries
// none or its EXIF cannot be read: the first APP1 "Exif" segment before the
// image data, its TIFF header and IFD0's tag 0x0112 (a SHORT).
func jpegOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 0
	}
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xFF {
			return 0
		}
		m := b[i+1]
		if m == 0xD8 || m == 0x01 || (m >= 0xD0 && m <= 0xD7) {
			i += 2
			continue
		}
		if m == 0xDA || m == 0xD9 { // the image data, or its end: no EXIF before it
			return 0
		}
		n := int(b[i+2])<<8 | int(b[i+3])
		if n < 2 || i+2+n > len(b) {
			return 0
		}
		seg := b[i+4 : i+2+n]
		if m == 0xE1 && len(seg) >= 6 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 0
}

// tiffOrientation is a TIFF block's IFD0 orientation tag (0 for none).
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 0
	}
	var u16 func([]byte) int
	var u32 func([]byte) int
	switch string(t[:2]) {
	case "II":
		u16 = func(p []byte) int { return int(p[0]) | int(p[1])<<8 }
		u32 = func(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 | int(p[3])<<24 }
	case "MM":
		u16 = func(p []byte) int { return int(p[0])<<8 | int(p[1]) }
		u32 = func(p []byte) int { return int(p[0])<<24 | int(p[1])<<16 | int(p[2])<<8 | int(p[3]) }
	default:
		return 0
	}
	if u16(t[2:4]) != 42 {
		return 0
	}
	off := u32(t[4:8])
	if off < 8 || off+2 > len(t) {
		return 0
	}
	count := u16(t[off : off+2])
	for k := 0; k < count; k++ {
		e := off + 2 + 12*k
		if e+12 > len(t) {
			return 0
		}
		if u16(t[e:e+2]) == 0x0112 && u16(t[e+2:e+4]) == 3 {
			if v := u16(t[e+8 : e+10]); v >= 1 && v <= 8 {
				return v
			}
			return 0
		}
	}
	return 0
}

// CheckVenueMedia refuses (ErrInvalid) one uploaded medium of an outbound
// draft to venue that the venue cannot take: its type, its size and, for an
// image or a video, its width and height (and a video's duration; 0 when
// they could not be read):
//
//   - instagram: a JPEG whose width:height is between 4:5 and 1.91:1 (its
//     size is bound by muster's own image cap, MaxImageBytes, which is under
//     instagram's), or an MP4 reel (checkReel).
//   - facebook: a JPEG or a PNG (no WebP), or an MP4 reel (checkReel).
//
// Any other venue: a video of at most MaxOtherVideoBytes (muster's cap before
// reels); no other rule is known (muster's own caps, MediaTypes, still
// apply).
func CheckVenueMedia(venue, contentType string, size int64, width, height int, duration time.Duration) error {
	switch venue {
	case VenueInstagram:
		switch {
		case contentType == "video/mp4":
			return checkReel(venue, size, width, height, duration)
		case contentType != "image/jpeg":
			return invalid("instagram takes a JPEG, or an MP4 as a reel, not %s: convert it", contentType)
		case width <= 0 || height <= 0:
			return invalid("the image's width and height could not be read, so instagram's aspect ratio cannot be checked")
		// width/height >= 4/5 and <= 191/100, in integers
		case width*instagramAspectMin[1] < height*instagramAspectMin[0]:
			return invalid("an instagram image is at most as tall as 4:5 (width:height); this one is %dx%d: crop it", width, height)
		case width*instagramAspectMax[1] > height*instagramAspectMax[0]:
			return invalid("an instagram image is at most as wide as 1.91:1 (width:height); this one is %dx%d: crop it", width, height)
		}
	case VenueFacebook:
		if contentType == "video/mp4" {
			return checkReel(venue, size, width, height, duration)
		}
		if contentType != "image/jpeg" && contentType != "image/png" {
			return invalid("facebook takes a JPEG or a PNG here, or an MP4 as a reel, not %s", contentType)
		}
	default:
		if strings.HasPrefix(contentType, "video/") && size > MaxOtherVideoBytes {
			return invalid("a video on %s is at most %d MiB; this one is %d bytes", venue, MaxOtherVideoBytes>>20, size)
		}
	}
	return nil
}

// checkReel refuses a reel's video on venue that is over MaxVideoBytes, whose
// width, height or duration could not be read, that is shorter than
// ReelMinDuration or longer than ReelMaxDuration, smaller than
// ReelMinWidth x ReelMinHeight, or not 9:16 (within reelAspectSlackPct).
func checkReel(venue string, size int64, width, height int, duration time.Duration) error {
	switch {
	case size > MaxVideoBytes:
		return invalid("a reel on %s is at most %d MiB; this one is %d bytes", venue, MaxVideoBytes>>20, size)
	case width <= 0 || height <= 0 || duration <= 0:
		return invalid("the video's width, height and length could not be read (an MP4 with its video track's header), so it cannot be checked as a reel on %s", venue)
	case duration < ReelMinDuration || duration > ReelMaxDuration:
		return invalid("a reel on %s is %d to %d seconds long; this one is %.1f s", venue,
			int(ReelMinDuration/time.Second), int(ReelMaxDuration/time.Second), duration.Seconds())
	// width:height within reelAspectSlackPct of 9:16, in integers
	case int64(width)*16*100 < int64(height)*9*(100-reelAspectSlackPct) || int64(width)*16*100 > int64(height)*9*(100+reelAspectSlackPct):
		return invalid("a reel on %s is 9:16 (width:height, portrait); this one is %dx%d: crop it", venue, width, height)
	case width < ReelMinWidth || height < ReelMinHeight:
		return invalid("a reel on %s is at least %dx%d; this one is %dx%d", venue, ReelMinWidth, ReelMinHeight, width, height)
	}
	return nil
}

// CheckVenueVideoAlone refuses (ErrInvalid) a video among media media on
// instagram or facebook: a reel is ONE video, never with another video or an
// image (a carousel and a post's photos are images only). Any other venue:
// nil.
func CheckVenueVideoAlone(venue, contentType string, media int) error {
	if (venue == VenueInstagram || venue == VenueFacebook) && strings.HasPrefix(contentType, "video/") && media > 1 {
		return invalid("a reel on %s is one video alone; this post has %d media: post the video by itself, and the images as their own post", venue, media)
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
