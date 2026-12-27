package api

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/color"
	"net/http"
	"net/url"
	"strconv"
	"sync"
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
//	GET /s/{token}/card.png   the card muster draws (internal/linkcard)
//
// 🔴 A LIVE LINK ONLY, BY THE SAME DOOR AS THE SHELL. Both are behind
// requirePageLink, so a pending, revoked, declined or unknown token gets the
// one 404 on either, and nothing says a preview would have been there. The
// owner's own view has no preview.
//
// 🔴 NOTHING OF THE PAGE'S CONTENT. The words are the title, the summary its
// author wrote for this, and the instance's name; the picture is drawn from
// the title and the branding. Chat apps keep what they fetch, so whatever is
// here outlives a revoke.
//
// 🔴 THE CARD IS DRAWN ON A STRANGER'S REQUEST. Its cost is bounded four
// ways: linkcard's own fixed sizes; the pictures kept (pageCards, keyed by
// what is drawn, so a link asked for a thousand times is drawn once);
// pageCardRenders at a time on the server; and the link's own read and byte
// limits, shared with its assets.
// ---------------------------------------------------------------------------

const (
	// pageCardRenders is how many cards are drawn at once.
	pageCardRenders = 2
	// pageCardsKept and pageCardsKeptBytes bound the pictures kept in memory.
	pageCardsKept      = 64
	pageCardsKeptBytes = 8 << 20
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
	mu    sync.Mutex
	items map[string]*list.Element // of pageCardKept
	order list.List                // most recently used first
	bytes int
	once  sync.Once
	slots chan struct{}
}

type pageCardKept struct {
	key string
	png []byte
}

func (c *pageCards) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(e)
	return e.Value.(pageCardKept).png, true
}

func (c *pageCards) keep(key string, png []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[key]; ok || len(png) > pageCardsKeptBytes {
		return
	}
	if c.items == nil {
		c.items = map[string]*list.Element{}
	}
	c.items[key] = c.order.PushFront(pageCardKept{key, png})
	c.bytes += len(png)
	for len(c.items) > pageCardsKept || c.bytes > pageCardsKeptBytes {
		old := c.order.Remove(c.order.Back()).(pageCardKept)
		delete(c.items, old.key)
		c.bytes -= len(old.png)
	}
}

// png is card's picture: the one kept, or draw's, at most pageCardRenders at
// a time. A request that waited looks again first, so a crowd asking for one
// new card draws it at most pageCardRenders times.
func (c *pageCards) png(ctx context.Context, card linkcard.Card, draw func(linkcard.Card) ([]byte, error)) ([]byte, error) {
	key := card.Key()
	if b, ok := c.get(key); ok {
		return b, nil
	}
	c.once.Do(func() { c.slots = make(chan struct{}, pageCardRenders) })
	wait := time.NewTimer(pageCardWait)
	defer wait.Stop()
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-wait.C:
		return nil, errPageCardBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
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
// they are now. The theme's text roles are held to a contrast on its ground
// (theme.Pairs), so the card is readable in any of them.
func (s *Server) pageCard(ctx context.Context, v pages.Version) linkcard.Card {
	b := s.instanceBranding(ctx)
	_, t := s.serverTheme(ctx)
	col := func(name string) color.RGBA {
		c := t[name]
		return color.RGBA{R: c.R, G: c.G, B: c.B, A: 0xff}
	}
	return linkcard.Card{Title: v.Title, Name: b.Name, Logo: b.Logo, LogoID: b.ETag, LogoShowsName: b.LogoShowsName,
		Colours: linkcard.Colours{Ground: col("bg"), Text: col("text"), Name: col("text2"), Accent: col("accent")}}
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
		p.Image = link + pages.LinkCardPath + "?v=" + pageCardVersion(v, s.pageCard(ctx, v))
		p.ImageWidth, p.ImageHeight = linkcard.Width, linkcard.Height
	}
	return p
}

// handlePageLinkCard is GET /s/{token}/card.png: the picture of the link's
// page's current version.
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
	card := s.pageCard(r.Context(), v)
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	etag := `"` + card.Key() + `"`
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		h.Set("Cache-Control", pageCardCache)
		h.Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		metrics.PageLinkRequests.WithLabelValues("card", "served").Inc()
		return
	}
	png, err := s.pageState.cards.png(r.Context(), card, linkcard.Draw)
	if err != nil {
		s.logger.Printf("pages: link %d: draw its preview: %v", l.ID, err)
		h.Set("Retry-After", "60")
		http.Error(w, "The preview could not be drawn. Try again in a minute.", http.StatusServiceUnavailable)
		return
	}
	if !s.spendLinkBytes(l, int64(len(png))) {
		throttlePageLink(w, "card", pageCardThrottled)
		return
	}
	h.Set("Cache-Control", pageCardCache)
	h.Set("ETag", etag)
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(png)))
	_, _ = w.Write(png)
	metrics.PageLinkRequests.WithLabelValues("card", "served").Inc()
}
