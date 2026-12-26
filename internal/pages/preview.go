package pages

import (
	"html"
	"strconv"
	"strings"
)

// LinkCardPath is the preview picture's path after a link's own (LinkPath).
const LinkCardPath = "/card.png"

// LinkPreview is what a chat app shows of a share link (docs/pages.md "Link
// previews"): the Open Graph and Twitter tags of the link's shell.
//
// 🔴 EVERYTHING HERE IS PUBLIC AND IS COPIED: the app that reads it keeps it,
// after a revoke too. It holds the title, the summary the page's author wrote
// for this, the instance's name and the link's own address, and never a word
// of the page's content.
type LinkPreview struct {
	Title       string
	Description string
	// SiteName is the instance's name, "" for none (the tag is left out).
	SiteName string
	// URL and Image are the link's and the picture's ABSOLUTE addresses, both
	// "" on a server that has not been told its own address: a relative one
	// is no use to a reader elsewhere, so their tags are left out.
	URL, Image string
	// ImageWidth and ImageHeight are the picture's size.
	ImageWidth, ImageHeight int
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
	tag("property", "og:type", "website")
	tag("property", "og:title", p.Title)
	tag("property", "og:description", p.Description)
	tag("property", "og:site_name", p.SiteName)
	tag("property", "og:url", p.URL)
	card := "summary"
	if p.Image != "" {
		card = "summary_large_image"
		tag("property", "og:image", p.Image)
		tag("property", "og:image:type", "image/png")
		tag("property", "og:image:width", strconv.Itoa(p.ImageWidth))
		tag("property", "og:image:height", strconv.Itoa(p.ImageHeight))
		tag("property", "og:image:alt", p.Title)
	}
	tag("name", "twitter:card", card)
	tag("name", "twitter:title", p.Title)
	tag("name", "twitter:description", p.Description)
	tag("name", "twitter:image", p.Image)
	return b.String()
}
