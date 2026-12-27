package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/color"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/linkcard"
	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/pages"
)

// ---------------------------------------------------------------------------
// LINK PREVIEWS (docs/pages.md "Link previews"): what a chat app draws of a
// page's share link. The link's shell carries the tags (pages.LinkPreview);
// this file fills them in and serves the picture they name:
//
//	GET /s/{token}/card.png      the card muster draws (internal/linkcard)
//	GET /s/{token}/card.jpg      the same, as a card with a picture is named
//	GET /s/{token}/preview.mp4   the video its author picked (page_preview.go)
//	GET /pages/{id}/link-picture   the card, for the page's own screen (session)
//
// 🔴 A LIVE LINK ONLY, BY THE SAME DOOR AS THE SHELL. Both are behind
// requirePageLink, so a pending, revoked, declined or unknown token gets the
// one 404 on either, and nothing says a preview would have been there. The
// owner's own view has no preview.
//
// 🔴 WHAT IT TELLS IS THE TITLE, THE SUMMARY, THE INSTANCE'S NAME AND A PICTURE
// FROM THE PAGE (page_preview.go: its cover, or the first image it shows),
// none of its words. The picture goes out by itself; its author's `preview:
// "title"` stops it, and the card is then drawn from the title and the
// branding alone. Chat apps keep what they fetch, so whatever is here
// outlives a revoke.
//
// 🔴 THE CARD IS DRAWN ON A STRANGER'S REQUEST. Its cost is bounded five
// ways: linkcard's own fixed sizes; what decoding a picture may take, one at a
// time (previewPicture); the cards kept (pageCards, keyed by what is drawn, so
// a link asked for a thousand times is drawn once, and a picture that cannot
// be is tried once); pageCardRenders at a time on the server; and the link's
// own read and byte limits, shared with its assets.
// ---------------------------------------------------------------------------

const (
	// pageCardRenders is how many cards are drawn at once.
	pageCardRenders = 2
	// pageCardsKept and pageCardsKeptBytes bound the pictures kept in memory.
	pageCardsKept      = 64
	pageCardsKeptBytes = 16 << 20
	// pageCardCache lets a cache keep the picture only if it asks muster
	// again before each use, which a revoked link then refuses. 🔴 NEVER A
	// max-age, or public: a proxy in front of muster would go on serving a
	// revoked link's picture from muster's own address. The chat apps' own
	// copies are out of muster's hands either way.
	pageCardCache = "private, no-cache"
	// pageCardThrottled is the answer past the link's read limit.
	pageCardThrottled = "Too many requests for this page's preview. Try again in a minute."
)

// pageCardWait is how long a request waits for its turn to draw, then 503. A
// var so a test can shorten it.
var pageCardWait = 5 * time.Second

// errPageCardBusy is a card not drawn: every turn was taken for pageCardWait.
var errPageCardBusy = errors.New("pages: too many preview cards are being drawn")

// pageCards is the cards drawn lately, the least recently used dropped first.
// The zero value is ready.
type pageCards struct {
	keptCache[[]byte]
	turns drawTurns
}

func (c *pageCards) keep(key string, file []byte) {
	c.put(key, file, len(file), pageCardsKept, pageCardsKeptBytes)
}

// draw is card's file: the one kept, or draw's, at most pageCardRenders at
// a time. A request that waited looks again first, so a crowd asking for one
// new card draws it at most pageCardRenders times.
func (c *pageCards) draw(ctx context.Context, card linkcard.Card, draw func(linkcard.Card) ([]byte, error)) ([]byte, error) {
	key := card.Key()
	if b, ok := c.get(key); ok {
		return b, nil
	}
	leave, ok := c.turns.take(ctx, pageCardRenders, pageCardWait)
	if !ok {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errPageCardBusy
	}
	defer leave()
	if b, ok := c.get(key); ok {
		return b, nil
	}
	b, err := draw(card)
	if err == nil {
		c.keep(key, b)
	}
	return b, err
}

// pageCard is the card of version v, in the instance's branding and theme as
// they are now, and what it shows of the page: PictureID is "" for the title
// card. The theme's text roles are held to a contrast on its ground
// (theme.Pairs), so the title card is readable in any of them. A page whose
// choice cannot be read has the title card (logged).
func (s *Server) pageCard(ctx context.Context, v pages.Version) (linkcard.Card, pagePreview) {
	p, err := s.pagePreviewOf(ctx, v)
	if err != nil {
		s.logger.Printf("pages: page %d: what its preview shows: %v", v.PageID, err)
	}
	b := s.instanceBranding(ctx)
	_, t := s.serverTheme(ctx)
	col := func(name string) color.RGBA {
		c := t[name]
		return color.RGBA{R: c.R, G: c.G, B: c.B, A: 0xff}
	}
	return linkcard.Card{Title: v.Title, Name: b.Name, Logo: b.Logo, LogoID: b.ETag, LogoShowsName: b.LogoShowsName, PictureID: p.pictureID(),
		Colours: linkcard.Colours{Ground: col("bg"), Text: col("text"), Name: col("text2"), Accent: col("accent")}}, p
}

// drawPageCard is card, version v's, as a file, and the card it is: the title
// card when no picture can be drawn from what the page holds, for good (which
// is remembered) or for now.
func (s *Server) drawPageCard(ctx context.Context, v pages.Version, card linkcard.Card, p pagePreview) ([]byte, linkcard.Card, error) {
	if card.PictureID != "" {
		b, err := s.pageState.cards.draw(ctx, card, func(c linkcard.Card) ([]byte, error) {
			pic, err := s.previewPicture(ctx, v, p)
			if err != nil {
				return nil, err
			}
			return linkcard.DrawPicture(c, pic)
		})
		if err == nil || ctx.Err() != nil || errors.Is(err, errPageCardBusy) {
			return b, card, err
		}
		if errors.Is(err, errNoPicture) {
			s.pageState.noPictures.put(card.PictureID, true, 1, noPicturesKept, noPicturesKept)
		} else {
			s.logger.Printf("pages: page %d: the picture of its preview: %v (the title card, for now)", v.PageID, err)
		}
		card.PictureID = ""
	}
	b, err := s.pageState.cards.draw(ctx, card, linkcard.Draw)
	return b, card, err
}

// pageCardVersion is the ?v= of a card's address. Chat apps cache a picture by
// its address, so it changes with the page's version and with anything drawn
// (the branding, the theme). The route ignores it: it serves the card as it is
// now.
func pageCardVersion(v pages.Version, card linkcard.Card) string {
	sum := sha256.Sum256([]byte(strconv.Itoa(v.Version) + "|" + card.Key()))
	return hex.EncodeToString(sum[:])[:16]
}

// pageLinkPreview is the preview of live link l, whose page shows version v.
// It draws nothing, so no failure to draw can reach the shell.
//
// 🔴 A PICTURE THAT TURNS OUT NOT TO BE DRAWABLE is found when the card is
// asked for: until then the tags say JPEG and the answer is the title card's
// PNG, by its own Content-Type. The tags are right from the next open.
func (s *Server) pageLinkPreview(ctx context.Context, l pages.Link, v pages.Version) *pages.LinkPreview {
	p := &pages.LinkPreview{Title: v.Title, Description: v.Summary, SiteName: s.instanceBranding(ctx).Name}
	if p.Description == "" {
		p.Description = "A shared page"
		if p.SiteName != "" {
			p.Description = "Shared from " + p.SiteName
		}
	}
	// 🔴 THE CONFIGURED ADDRESS, NEVER THE REQUEST'S Host: a stranger chooses
	// that. pageLinkURL is a bare path when none is configured.
	link := s.pageLinkURL(l)
	if u, err := url.Parse(link); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		p.URL = link
		card, shows := s.pageCard(ctx, v)
		p.Image, p.ImageType = link+pages.LinkCardPath, "image/png"
		if card.PictureID != "" {
			p.Image, p.ImageType = link+pages.LinkPicturePath, "image/jpeg"
		}
		p.Image += "?v=" + pageCardVersion(v, card)
		p.ImageWidth, p.ImageHeight = linkcard.Width, linkcard.Height
		if x := shows.video; x.ID != "" && s.ext.Uploads != nil {
			p.Video, p.VideoWidth, p.VideoHeight = link+pages.LinkVideoPath+"?v="+previewVideoTag(x.ID), x.Width, x.Height
		}
	}
	return p
}

// handlePageLinkCard is GET /s/{token}/card.png and card.jpg: the card of the
// link's page's current version, whichever kind it is now. An app that holds
// the address of an older one gets this one.
func (s *Server) handlePageLinkCard(w http.ResponseWriter, r *http.Request) {
	l, _ := pageLinkOf(r.Context())
	if !s.takeLinkRead(l, r) {
		throttlePageLink(w, "card", pageCardThrottled)
		return
	}
	v, err := s.ext.Pages.Version(r.Context(), l.PageID, 0)
	if err != nil {
		s.logger.Printf("pages: link %d: read its page for its preview: %v", l.ID, err)
		refusePageLink(w, "card")
		return
	}
	if s.servePageCard(w, r, v, func(n int64) bool {
		if s.spendLinkBytes(l, n) {
			return true
		}
		throttlePageLink(w, "card", pageCardThrottled)
		return false
	}) {
		countPageLink("card")
	}
}

// handleOwnerPageCard is GET /pages/{id}/link-picture: the same card, for the
// page's own screen, which shows whoever may share the page what a chat will.
func (s *Server) handleOwnerPageCard(w http.ResponseWriter, r *http.Request) {
	id, ok := pageIDParam(r)
	if !ok || !s.pagesOn() {
		http.NotFound(w, r)
		return
	}
	v, err := s.ext.Pages.Version(r.Context(), id, 0)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.servePageCard(w, r, v, func(int64) bool { return true })
}

// countPageLink counts one share-link request served.
func countPageLink(route string) { metrics.PageLinkRequests.WithLabelValues(route, "served").Inc() }

// servePageCard answers with v's card, once spend has allowed its bytes (it
// answers a refusal itself); true when it was served.
func (s *Server) servePageCard(w http.ResponseWriter, r *http.Request, v pages.Version, spend func(int64) bool) bool {
	card, shows := s.pageCard(r.Context(), v)
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	etag := func(c linkcard.Card) string { return `"` + c.Key() + `"` }
	if etagMatches(r.Header.Get("If-None-Match"), etag(card)) {
		h.Set("Cache-Control", pageCardCache)
		h.Set("ETag", etag(card))
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	file, card, err := s.drawPageCard(r.Context(), v, card, shows)
	if err != nil {
		s.logger.Printf("pages: page %d: draw its preview: %v", v.PageID, err)
		h.Set("Retry-After", "60")
		http.Error(w, "The preview could not be drawn. Try again in a minute.", http.StatusServiceUnavailable)
		return false
	}
	if !spend(int64(len(file))) {
		return false
	}
	h.Set("Cache-Control", pageCardCache)
	h.Set("ETag", etag(card))
	h.Set("Content-Type", "image/png")
	if card.PictureID != "" {
		h.Set("Content-Type", "image/jpeg")
	}
	h.Set("Content-Length", strconv.Itoa(len(file)))
	_, _ = w.Write(file)
	return true
}
