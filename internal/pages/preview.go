package pages

import (
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
)

// The addresses of a preview's files, after a link's own (LinkPath). Both
// card paths serve the link's current card, whichever kind it is: LinkCardPath
// is the title card's, and what chat apps hold of links posted before a card
// could be a picture.
const (
	LinkCardPath    = "/card.png"
	LinkPicturePath = "/card.jpg"
	LinkVideoPath   = "/preview.mp4"
)

// PreviewTitle, as a version's Preview, is the plain title card: nothing from
// the page is in its link's preview, whatever images it holds, and no video.
const PreviewTitle = "title"

// MaxPreviewVideoBytes is the largest video a preview offers. Discord fetches
// and measures a preview's files within 10 seconds, and Apple asks for at most
// 10 MB of icon, image and video together.
const MaxPreviewVideoBytes int64 = 8 << 20

// PreviewVideo is the video a version's author picked for its link's preview:
// one of the page's own MP4 assets (ID, "" for none) and its size as shown.
type PreviewVideo struct {
	ID            string
	Width, Height int
}

// ShownVideo is the video v's link preview offers: the one picked, unless the
// preview is the title card. (PGStore.PreviewVideo is the same rule, for the
// request that serves it.)
func (v Version) ShownVideo() PreviewVideo {
	if v.Preview == PreviewTitle {
		return PreviewVideo{}
	}
	return v.PreviewVideo
}

// PreviewImage is the picture v's link preview is made of, as EmbedImage names
// one: its cover, or without one the first image it shows. Both "" for none,
// and for the title card. types is the version's image assets' types.
//
// 🔴 OF THIS PAGE ONLY: another page it embeds is not looked at, and neither
// is another host.
func (v Version) PreviewImage(types map[string]string) (asset, data string) {
	switch {
	case v.Preview == PreviewTitle:
		return "", ""
	case v.Cover != "":
		return v.Cover, ""
	}
	return EmbedImage(v.Blocks, types)
}

// CleanPreview reads a version's preview as its author writes it: "title" for
// the plain title card, "" for the automatic one.
func CleanPreview(s string) (string, error) {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "", PreviewTitle:
		return s, nil
	}
	return "", invalid(`preview is "title" (a plain card with the title, nothing from the page) or "" (a picture from the page)`)
}

// CleanPreviewVideo reads a preview's video as CleanCover reads a cover.
func CleanPreviewVideo(s string) (string, error) {
	return cleanAssetRef("preview_video", "MP4 videos", s)
}

// CheckPreviewVideo refuses an asset that cannot be a preview's video by its
// type and size; what is in the file is ReadMP4's.
func CheckPreviewVideo(a Asset) error {
	if a.ContentType != "video/mp4" {
		return invalid("the preview video %s is not an MP4: chat apps play an MP4 (H.264)", a.Ref())
	}
	if a.Size > MaxPreviewVideoBytes {
		return invalid("the preview video is %.1f MiB, and one is at most %s, since chat apps drop a larger one: attach a shorter or smaller MP4",
			math.Ceil(float64(a.Size)/(1<<20)*10)/10, CapWords(MaxPreviewVideoBytes))
	}
	return nil
}

// NotThisPagesAsset is the refusal of an asset a version may not name:
// another page's, deleted, or never there, in one sentence for all.
func NotThisPagesAsset(id string) error {
	return fmt.Errorf("%w: %s%s is not an asset of this page: attach the file to this page with page_asset_upload first, and use the ref it returns", ErrInvalid, AssetScheme, id)
}

// LinkPreview is what a chat app shows of a share link (docs/pages.md "Link
// previews"): the Open Graph and Twitter tags of the link's shell.
//
// 🔴 EVERYTHING HERE IS PUBLIC AND IS COPIED: the app that reads it keeps it,
// after a revoke too. That is the title, the summary the page's author wrote
// for this, the instance's name, the link's own address, a picture FROM THE
// PAGE (its cover, or the first image it shows) unless its author asked for
// the plain title card, and a video only its author can pick.
type LinkPreview struct {
	Title       string
	Description string
	// SiteName is the instance's name, "" for none (the tag is left out).
	SiteName string
	// URL and Image are the link's and the picture's ABSOLUTE addresses, both
	// "" on a server that has not been told its own address: a relative one
	// is no use to a reader elsewhere, so their tags are left out.
	URL, Image string
	// ImageType, ImageWidth and ImageHeight are the picture's.
	ImageType               string
	ImageWidth, ImageHeight int
	// Video is the video's absolute address, "" for none, and VideoWidth and
	// VideoHeight its size. An app that plays it shows Image until then.
	Video                   string
	VideoWidth, VideoHeight int
}

// tags is the preview as <meta> elements. Every value is someone's words (an
// agent's title and summary, an admin's name), so every one is escaped here.
func (p LinkPreview) tags() string {
	var b strings.Builder
	tag := func(attr, key, value string) {
		if value != "" {
			b.WriteString(`<meta ` + attr + `="` + key + `" content="` + html.EscapeString(value) + "\">\n")
		}
	}
	kind := "website"
	if p.Video != "" {
		kind = "video.other" // Discord plays the video of a video type only
	}
	tag("property", "og:type", kind)
	tag("property", "og:title", p.Title)
	tag("property", "og:description", p.Description)
	tag("property", "og:site_name", p.SiteName)
	tag("property", "og:url", p.URL)
	card := "summary"
	if p.Image != "" {
		card = "summary_large_image"
		tag("property", "og:image", p.Image)
		tag("property", "og:image:type", p.ImageType)
		tag("property", "og:image:width", strconv.Itoa(p.ImageWidth))
		tag("property", "og:image:height", strconv.Itoa(p.ImageHeight))
		tag("property", "og:image:alt", p.Title)
	}
	if p.Video != "" {
		tag("property", "og:video", p.Video)
		if strings.HasPrefix(p.Video, "https://") {
			tag("property", "og:video:secure_url", p.Video)
		}
		tag("property", "og:video:type", "video/mp4")
		tag("property", "og:video:width", strconv.Itoa(p.VideoWidth))
		tag("property", "og:video:height", strconv.Itoa(p.VideoHeight))
	}
	tag("name", "twitter:card", card)
	tag("name", "twitter:title", p.Title)
	tag("name", "twitter:description", p.Description)
	tag("name", "twitter:image", p.Image)
	return b.String()
}
