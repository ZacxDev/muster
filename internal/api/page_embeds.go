package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/idna"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/imagecost"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pagethumb"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/uploads"
)

// ---------------------------------------------------------------------------
// WHAT AN EMBED OF ANOTHER PAGE MAY SHOW, AND TO WHOM (docs/pages.md "Linking
// another page"; the drawing is internal/pages embed.go). embedView.decide is
// the whole of it, one function for both views, so the owner's note ("People
// with the link can't see this") cannot disagree with what the link shows.
//
// 🔴 THROUGH A SHARE LINK (shared). The other page is drawn only while it has
// a live share link of its own that can be opened, and it opens through that
// link. Every other case — private, deleted, never there, revoked, another
// person's, shared only by a link whose address muster does not keep, a read
// that failed — is the ONE private box, and takes the same reads: all the
// pages are asked for in one query, and nothing more is read of one that will
// not be drawn. It is decided on every request, so a revoke holds from the
// next one.
//
// 🔴 AND ONLY WHERE THE PAGE'S OWN AUTHOR COULD HAVE READ IT (mayRead). An
// agent holds its page's share link, so it can fetch what a stranger is
// served: without this it could list ids it does not own in a page, share it,
// and read back the titles, summaries, pictures and share links of its
// owner's other agents' pages. A link the author wrote as /s/<token> is
// different: they hold that link already.
//
// 🔴 A PAGE WITH AN html BLOCK (script) runs its author's code beside its
// embeds, in whoever's view: there, a page its author may not read stays the
// link as it was written, with nothing of the page — not even that it exists.
//
// mayRead is page_get's rule (page_tools.go): the same creator
// (pages.SameCreator), or the owner's acting chief. A chief that runs in a
// window of a machine is NOT recognised here: its pages are the machine's, and
// any other session there may write to them.
// ---------------------------------------------------------------------------

// 🔴 WHAT A LARGE EMBED SHOWS IS DECIDED TWICE, BY THE SAME decide: the other
// page as above, and every page ITS content names again, for the same reader,
// as that page's own view would (inside). So a shared page that links a
// private one shows the private box here as it does through its own link.

// embedView is one view of one page.
type embedView struct {
	parent pages.Page
	// shared: through a share link. member: a team member reading their
	// team's page. script: the version has an html block. chief: the page's
	// creator is its owner's acting chief. linked: the page has a live share
	// link (the owner's view only).
	shared, member, script, chief, linked bool
}

// mayRead reports whether the page's author may read t, a page the view's
// reader (own) can.
func (w embedView) mayRead(t pages.EmbedTarget, own bool) bool {
	if !own {
		return false
	}
	if pages.SameCreator(w.parent, t.Page) {
		return true
	}
	// The chief reads what its OWNER can, who is the reader (pageMadeByChief).
	return w.chief
}

// linkTo is where a stranger opens t from the page's share link, "" when they
// may not.
func (w embedView) linkTo(t pages.EmbedTarget) string {
	if t.ShareToken == "" || t.OwnerID != w.parent.OwnerID || !w.mayRead(t, true) {
		return ""
	}
	return pages.LinkPath(t.ShareToken)
}

// decide is what reference ref draws as. t is the page it names, nil when
// there is none for this view: for an id, none its reader can see; for a
// token, no live link. own: the reader sees t themselves, not only through
// that token.
func (w embedView) decide(ref pages.PageRef, t *pages.EmbedTarget, own bool) pages.Embed {
	full := func(href string) pages.Embed {
		return pages.Embed{Kind: pages.EmbedFull, Href: href, Title: t.Title, Summary: t.Summary, Updated: t.Published}
	}
	switch {
	case t == nil && w.shared:
		return pages.Embed{Kind: pages.EmbedPrivate}
	case t == nil && ref.Token != "":
		return pages.Embed{}
	case t == nil && w.script:
		// 🔴 AS FOR A PAGE THE AUTHOR MAY NOT READ, below: a script told "no
		// longer available" from "Open page" would learn that a page it may
		// not read was deleted.
		return pages.Embed{}
	case t == nil && w.member:
		return pages.Embed{Kind: pages.EmbedPrivate}
	case t == nil:
		return pages.Embed{Kind: pages.EmbedGone} // a link stays as written
	case t.ID == w.parent.ID:
		return pages.Embed{}
	case ref.Token != "":
		if w.script && !w.mayRead(*t, own) {
			return pages.Embed{}
		}
		if own && t.OwnerID != w.parent.OwnerID {
			// A team's page and a person's: the reader sees both, and the one
			// page's link opens nothing for someone who holds the other's.
			e := full(pageViewPath(t.ID))
			e.NotShared = w.linked
			return e
		}
		return full(pages.LinkPath(ref.Token))
	case w.shared:
		if to := w.linkTo(*t); to != "" {
			return full(to)
		}
		return pages.Embed{Kind: pages.EmbedPrivate}
	case w.script && !w.mayRead(*t, own):
		return pages.Embed{}
	}
	e := full(pageViewPath(t.ID))
	e.NotShared = w.linked && w.linkTo(*t) == ""
	return e
}

// inside is the view of page t's own content, large in w's page and drawn there
// as e: what t names is decided from t's side. script: t has an html block.
//
// 🔴 A SCRIPT BESIDE THE LARGE EMBED READS WHAT IS IN IT, so w's html block
// counts here as t's own would (t's does not run in w's page; it is counted so
// that no page shows more through another than in its own view). Whoever made
// w's page may read all that t's maker may: decide let the script have t only
// because they are the same, or w's is the owner's chief.
func (s *Server) inside(ctx context.Context, w embedView, t pages.EmbedTarget, e pages.Embed, script bool) embedView {
	return embedView{parent: t.Page, shared: w.shared, member: !w.shared && memberOnTeamPage(ctx, t.Page), script: w.script || script,
		chief: s.pageMadeByChief(ctx, t.Page), linked: w.linked && !e.NotShared}
}

// pageEmbeds is how version v's links to other pages are drawn: for a share
// link's viewer (shared), or for the signed-in reader of ctx.
func (s *Server) pageEmbeds(ctx context.Context, v pages.Version, shared bool) *pages.Embeds {
	return &pages.Embeds{Shared: shared, Ref: s.embedRef(v.PageID, shared),
		Resolve: func(asks []pages.EmbedAsk) map[pages.PageRef]pages.Embed {
			w, err := s.embedViewOf(ctx, v, shared)
			if err != nil {
				// Nothing answered: private through a share link, else plain links.
				s.logger.Printf("pages: page %d: embeds: %v", v.PageID, err)
				return nil
			}
			return s.resolveEmbeds(ctx, w, asks, time.Now().Add(pageEmbedWait))
		}}
}

// embedRef reads the links of page id's content (pages.Embeds.Ref).
func (s *Server) embedRef(id int64, shared bool) func(addr string) (pages.PageRef, bool) {
	return func(addr string) (pages.PageRef, bool) {
		r, exact, ok := s.pageRef(addr)
		// An address with more to it (?v=3, #part) asks for something an
		// embed does not show, so a signed-in reader keeps the link; a
		// stranger's is still held to the sharing rule.
		return r, ok && (exact || shared) && r.ID != id
	}
}

// embedViewOf is the view of version v: a share link's, or ctx's reader's.
func (s *Server) embedViewOf(ctx context.Context, v pages.Version, shared bool) (embedView, error) {
	parent, err := s.ext.Pages.Page(ctx, v.PageID)
	if err != nil {
		return embedView{}, fmt.Errorf("read the page: %w", err)
	}
	w := embedView{parent: parent, shared: shared, member: !shared && memberOnTeamPage(ctx, parent), script: pages.HasHTML(v.Blocks),
		chief: s.pageMadeByChief(ctx, parent)}
	if !shared {
		sum, err := s.ext.Pages.Summary(ctx, v.PageID)
		if err != nil {
			return embedView{}, fmt.Errorf("read its links: %w", err)
		}
		w.linked = sum.LiveLinks > 0
	}
	return w, nil
}

var (
	pageAddress  = regexp.MustCompile(`^/pages/[1-9][0-9]{0,17}(?:/view|/preview)?$`)
	shareAddress = regexp.MustCompile(`^` + pages.SharePrefix + `[A-Za-z0-9_-]{43}$`)
	pageNumber   = regexp.MustCompile(`^(\+?[0-9]+)(?:$|[/>"'])`)
	shareToken   = regexp.MustCompile(`^([A-Za-z0-9_-]{43})(?:$|[^A-Za-z0-9_-])`)
)

// noPage is the reference of an address that is a page's and names none that
// can be told: nothing answers for it, so a stranger gets the private box.
var noPage = pages.PageRef{ID: -1}

// pageRef is the page a link's address names on THIS server: /pages/12/view
// (or /pages/12), a share link's /s/<token>, or either under one of the
// server's own configured addresses — never the request's Host, which a
// stranger chooses.
//
// 🔴 IT READS AN ADDRESS AS A BROWSER WOULD, NOT AS ONE IS WELL WRITTEN: ok is
// true for ANY address of this server under /pages/ or /s/, however spelled
// (/pages/007, /pages//7/view, a user name before the host, what follows the
// page, a > the renderer took for part of a bare address), since a share
// link's viewer must not be served one (Embeds.Shared). exact is the plain
// form alone, with nothing before, after or beside it: what is an embed to a
// signed-in reader. A host muster was never told is its own cannot be known
// here (docs/pages.md says so).
func (s *Server) pageRef(addr string) (ref pages.PageRef, exact, ok bool) {
	host, path, more := readAddress(addr)
	if host != "" {
		if path, ok = s.ownPath(host, path); !ok {
			return ref, false, false
		}
	}
	exact = !more && (pageAddress.MatchString(path) || shareAddress.MatchString(path))
	path = cleanPath(path)
	if rest, ok := cutPrefixFold(path, "/pages/"); ok {
		if m := pageNumber.FindStringSubmatch(rest); m != nil {
			if id, err := strconv.ParseInt(m[1], 10, 64); err == nil && id > 0 {
				return pages.PageRef{ID: id}, exact, true
			}
		}
		return noPage, false, true
	}
	if rest, ok := cutPrefixFold(path, pages.SharePrefix); ok {
		if m := shareToken.FindStringSubmatch(rest); m != nil {
			return pages.PageRef{Token: m[1]}, exact, true
		}
		return noPage, false, true
	}
	return ref, false, false
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// cleanPath is path as the server would come to route it: decoded, with no
// empty, "." or ".." segment.
func cleanPath(p string) string { return path.Clean("/" + unescaped(p)) }

// unescaped is s with its %XX decoded, one that is not hexadecimal left as it
// is: url.PathUnescape refuses the whole of it.
func unescaped(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if c, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(c))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// readAddress splits a link's address as a browser does: its host ("" for a
// path on this server), as a browser would look it up, and its path as
// written. more: it holds anything else (a query, a fragment, a user name) or
// was not written plainly.
func readAddress(addr string) (host, path string, more bool) {
	a := strings.Map(func(r rune) rune {
		switch {
		case r <= ' ' || r == 0x7f:
			return -1
		case r == '\\':
			return '/'
		}
		return r
	}, addr)
	more = a != addr
	if i := strings.IndexAny(a, "?#"); i >= 0 {
		a, more = a[:i], true
	}
	scheme := strings.ToLower(a[:min(len(a), 6)])
	switch {
	case strings.HasPrefix(a, "//"):
		more = true // this page's own scheme
	case strings.HasPrefix(a, "/"):
		return "", a, more
	case strings.HasPrefix(scheme, "https:"):
		a = a[6:]
	case strings.HasPrefix(scheme, "http:"):
		a = a[5:]
	default:
		return "", "", more
	}
	more = more || !strings.HasPrefix(a, "//") || strings.HasPrefix(a, "///")
	a = strings.TrimLeft(a, "/")
	host, path, _ = strings.Cut(a, "/")
	path = "/" + path
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host, more = host[i+1:], true
	}
	return browserHost(host), path, more
}

// browserHost is a host and port as a browser compares it: decoded, in lower
// case, without a trailing dot or the scheme's own port, and what is drawn
// from what follows a bare address in text (">", a quote) left off.
func browserHost(h string) string {
	h = strings.TrimRight(unescaped(h), `>"'`)
	name, port, _ := strings.Cut(h, ":")
	if ascii, err := idna.Lookup.ToASCII(strings.TrimRight(name, ".")); err == nil {
		name = ascii
	}
	name = strings.ToLower(strings.TrimRight(name, "."))
	if port = strings.TrimLeft(port, "0"); port != "" && port != "443" && port != "80" {
		return name + ":" + port
	}
	return name
}

// ownPath is path under one of the server's configured addresses, when host
// is that address's.
func (s *Server) ownPath(host, path string) (string, bool) {
	for _, base := range []string{s.ext.PublicURL, s.ext.PagesPublicURL} {
		h, under, _ := readAddress(base)
		if h == "" || h != host {
			continue
		}
		under = strings.TrimRight(under, "/")
		if p, ok := strings.CutPrefix(path, under); ok {
			return p, true
		}
		if p, ok := strings.CutPrefix(cleanPath(path), under+"/"); ok {
			return "/" + p, true
		}
	}
	return "", false
}

// resolveEmbeds answers, in view w, for every page a document refers to. It
// reads the tokens' links (one query), the pages (one query, and one more for
// each OTHER person whose share link is linked), then the words and pictures of
// the ones drawn (the same again) — however many references there are — and the
// content of the large ones, each of which asks once more for the pages it
// names (inside). No picture is begun after until, which is the whole
// document's.
func (s *Server) resolveEmbeds(ctx context.Context, w embedView, asks []pages.EmbedAsk, until time.Time) map[pages.PageRef]pages.Embed {
	page := w.parent.ID
	fail := func(what string, err error) map[pages.PageRef]pages.Embed {
		// Nothing answered: private through a share link, else plain links.
		s.logger.Printf("pages: page %d: embeds: %s: %v", page, what, err)
		return nil
	}
	var ids []int64
	var tokens []string
	for _, a := range asks {
		if a.Ref.Token != "" {
			tokens = append(tokens, a.Ref.Token)
		} else if a.Ref.ID > 0 {
			ids = append(ids, a.Ref.ID)
		}
	}
	links, err := s.ext.Pages.LinksByTokens(ctx, tokens)
	if err != nil {
		return fail("read the links", err)
	}
	for _, l := range links {
		ids = append(ids, l.PageID)
	}
	own, err := s.ext.Pages.EmbedTargets(ctx, ids)
	if err != nil {
		return fail("read the pages", err)
	}
	// A share link of someone else's page (or, for a person's page, a team's):
	// read as anyone holding that link reads it, as its owner through the
	// page-link door — and used for that link alone, never for an id.
	theirs := map[int64]pages.EmbedTarget{}
	others := map[int64][]int64{}
	for _, l := range links {
		if _, ok := own[l.PageID]; !ok && l.OwnerID > 0 {
			others[l.OwnerID] = append(others[l.OwnerID], l.PageID)
		}
	}
	for owner, list := range others {
		octx, ok := s.linkedPageContext(ctx, owner)
		if !ok {
			delete(others, owner)
			continue
		}
		got, err := s.ext.Pages.EmbedTargets(octx, list)
		if err != nil {
			s.logger.Printf("pages: page %d: embeds: read a linked page: %v", page, err)
		}
		for id, t := range got {
			theirs[id] = t
		}
	}
	out := make(map[pages.PageRef]pages.Embed, len(asks))
	drawn := map[int64]bool{}
	for _, a := range asks {
		id := a.Ref.ID
		if a.Ref.Token != "" {
			id = links[a.Ref.Token].PageID // 0, no page, when the link is not live
		}
		var at *pages.EmbedTarget
		t, mine := own[id]
		if !mine && a.Ref.Token != "" {
			t = theirs[id]
		}
		if t.ID > 0 {
			at = &t
		}
		e := w.decide(a.Ref, at, mine)
		if a.Large && mine && e.Kind == pages.EmbedFull {
			e.Large = s.largeEmbed(ctx, w, t, e, until)
		}
		out[a.Ref] = e
		if a.Draw && e.Kind == pages.EmbedFull {
			drawn[id] = true
		}
	}
	art := map[int64]pageEmbedArt{}
	take := func(ctx context.Context, from map[int64]pages.EmbedTarget) {
		var list []pages.EmbedTarget
		for id, t := range from {
			if drawn[id] {
				list = append(list, t)
			}
		}
		s.embedArt(ctx, list, art, until)
	}
	take(ctx, own)
	for owner := range others {
		mine := map[int64]pages.EmbedTarget{}
		for id, t := range theirs {
			if t.OwnerID == owner {
				mine[id] = t
			}
		}
		if octx, ok := s.linkedPageContext(ctx, owner); ok {
			take(octx, mine)
		}
	}
	for _, a := range asks {
		e, id := out[a.Ref], a.Ref.ID
		if a.Ref.Token != "" {
			id = links[a.Ref.Token].PageID
		}
		if x, ok := art[id]; ok && a.Draw && e.Kind == pages.EmbedFull {
			e.Card, e.Icon = x.thumb.Card, x.thumb.Icon
			if e.Summary == "" {
				e.Summary = x.line
			}
			out[a.Ref] = e
		}
	}
	return out
}

// linkedPageContext is ctx acting as owner through authz.ViaPageLink: how the
// page of a live share link is read for an embed, the principal
// requirePageLink admits a holder of that link as. Its one caller is
// resolveEmbeds, handed the owner of a link row LinksByTokens just found by
// its token. ok false for a TEAM's page: that door refuses a team
// (authz.teamActingVias), so its share link opens for nobody and neither does
// an embed of it (WithPrincipal would panic).
func (s *Server) linkedPageContext(ctx context.Context, owner int64) (_ context.Context, ok bool) {
	p := s.principalFor(ctx, owner, authz.ViaPageLink)
	if p.Team {
		return nil, false
	}
	return authz.WithPrincipal(ctx, p), true
}

// pageMadeByChief reports whether p was made by its owner's chief, acting now
// (chiefActing): page_get's own test (pageReadsOwners), of the agent the page
// records. Only for that owner's own request, or their share link's: a member
// reading a team's page can read neither whether the team's chief is on nor
// all that it can, so the page is any agent's to them.
func (s *Server) pageMadeByChief(ctx context.Context, p pages.Page) bool {
	if p.Creator.AgentID <= 0 || s.ext.Agents == nil || p.OwnerID != requestOwner(ctx) {
		return false
	}
	a, err := s.ext.Agents.Get(ctx, p.Creator.AgentID)
	return err == nil && a.OwnerID == p.OwnerID && s.chiefActing(ctx, a)
}

// --- the words and the picture -------------------------------------------------

const (
	// pageEmbedsKept and pageEmbedsKeptBytes bound what is kept in memory.
	pageEmbedsKept = 512
	// pageEmbedTurns is how many documents read other pages' content at once.
	pageEmbedTurns      = 1
	pageEmbedsKeptBytes = 24 << 20
	// pageEmbedRetry is how long a picture that could not be read is taken for
	// none before it is tried again.
	pageEmbedRetry = time.Minute
)

// pageEmbedWait is how long one document waits for its embeds' pictures, all
// of them together, its turn to make them included; one not made by then is
// left out, and is there the next time. A picture begun before then is
// finished, and what one may cost is pagethumb's to say; no other is begun. A
// var so a test can shorten it.
var pageEmbedWait = 4 * time.Second

// pageEmbedArt is what an embed takes from a version's blocks: its picture,
// and the words used when it has no summary.
type pageEmbedArt struct {
	thumb pagethumb.Thumb
	line  string
	// until, when set, is when a picture that could not be read is tried
	// again.
	until time.Time
}

// pageEmbedArts keeps them by page and version: a version never changes. It
// is only ever read for a page already decided to be drawn.
//
// 🔴 ONE DOCUMENT AT A TIME MAKES THEM (turns), and that is what bounds a
// stranger's request: a version's blocks are read, and its picture decoded,
// only by whoever has the turn, who looks here again first. So a crowd at one
// link reads each page once, and holds one page's blocks in memory, not one
// each.
type pageEmbedArts struct {
	keptCache[pageEmbedArt]
	turns drawTurns
}

func embedArtKey(page int64, version int) string {
	return strconv.FormatInt(page, 10) + "." + strconv.Itoa(version)
}

// keptArt puts the art kept of each of targets in art, and returns the rest.
func (s *Server) keptArt(targets []pages.EmbedTarget, art map[int64]pageEmbedArt) (need []pages.EmbedTarget) {
	for _, t := range targets {
		key := embedArtKey(t.ID, t.CurrentVersion)
		x, ok := s.pageState.embeds.get(key)
		if ok && !x.until.IsZero() && !s.now().Before(x.until) {
			s.pageState.embeds.drop(key)
			ok = false
		}
		if ok {
			art[t.ID] = x
		} else {
			need = append(need, t)
		}
	}
	return need
}

// embedArt puts the art of each of targets, which ctx may read, in art.
func (s *Server) embedArt(ctx context.Context, targets []pages.EmbedTarget, art map[int64]pageEmbedArt, until time.Time) {
	need := s.keptArt(targets, art)
	if len(need) == 0 {
		return
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	leave, ok := s.pageState.embeds.turns.take(ctx, pageEmbedTurns, pageEmbedWait)
	if !ok {
		return
	}
	defer leave()
	var ids []int64
	for _, t := range s.keptArt(need, art) {
		ids = append(ids, t.ID)
	}
	if len(ids) == 0 {
		return
	}
	type picture struct {
		page        int64
		version     int
		asset, data string // one of them, or neither: no picture
		contentType string
		size        int64
		line        string
	}
	var made []picture
	err := s.ext.Pages.EmbedSources(ctx, ids, func(x pages.EmbedSource) {
		p := picture{page: x.PageID, version: x.Version, asset: x.Cover,
			line: pages.EmbedLine(x.Blocks, ui.MarkdownHTML, func(addr string) bool { _, _, ok := s.pageRef(addr); return ok })}
		types := map[string]string{}
		for _, a := range x.Media {
			types[a.PublicID] = a.ContentType
		}
		if p.asset == "" {
			p.asset, p.data = pages.EmbedImage(x.Blocks, types)
			p.data = strings.Clone(p.data) // not the whole block with it
		}
		for _, a := range x.Media {
			if a.PublicID == p.asset {
				p.contentType, p.size = a.ContentType, a.Size
			}
		}
		made = append(made, p)
	})
	if err != nil {
		s.logger.Printf("pages: embeds: read what they show: %v", err)
	}
	for _, p := range made {
		a := pageEmbedArt{line: p.line}
		if ctx.Err() == nil {
			var err error
			if a.thumb, err = s.embedThumb(ctx, p.page, p.asset, p.contentType, p.size, p.data); err != nil {
				s.logger.Printf("pages: page %d: its picture for an embed: %v", p.page, err)
				a.until = s.now().Add(pageEmbedRetry)
			}
			s.pageState.embeds.put(embedArtKey(p.page, p.version), a, len(a.thumb.Card)+len(a.thumb.Icon)+len(a.line), pageEmbedsKept, pageEmbedsKeptBytes)
		}
		art[p.page] = a
	}
}

// largeEmbed is what a large embed of t, decided to be e in view w, draws: nil
// when its content could not be read in time, which draws a medium one.
func (s *Server) largeEmbed(ctx context.Context, w embedView, t pages.EmbedTarget, e pages.Embed, until time.Time) *pages.LargeEmbed {
	r, pictures := s.embedReading(ctx, t, until)
	if r == nil {
		return nil
	}
	return &pages.LargeEmbed{Reading: r, Pictures: pictures, Inside: &pages.Embeds{Shared: w.shared, Ref: s.embedRef(t.ID, w.shared),
		Resolve: func(asks []pages.EmbedAsk) map[pages.PageRef]pages.Embed {
			return s.resolveEmbeds(ctx, s.inside(ctx, w, t, e, r.Script), asks, until)
		}}}
}

const (
	// pageReadingsKept bounds the pages' content kept in memory for large
	// embeds, and pageReadPicturesKept its pictures.
	pageReadingsKept          = 64
	pageReadingsKeptBytes     = 8 << 20
	pageReadPicturesKept      = 256
	pageReadPicturesKeptBytes = 16 << 20
	// A picture of a large embed fits readWidth by readHeight and is at most
	// readPictureBytes of file; one in a gallery's grid, readSmallSide square
	// and readSmallBytes.
	readWidth, readHeight = 960, 1200
	readPictureBytes      = 96 << 10
	readSmallSide         = 480
	readSmallBytes        = 40 << 10
)

// readPicture is a picture made for a large embed, no URI when there is none.
// until, when set, is when one that could not be read is tried again.
type readPicture struct {
	pages.EmbedPicture
	until time.Time
}

// readPictureKey names a picture of a page: an asset's bytes never change, and
// an inline one's id is made of them.
func readPictureKey(page int64, p pages.ReadingPicture) string {
	size := "l"
	if p.Small {
		size = "s"
	}
	if p.Inline {
		return "inline." + size + "." + p.ID
	}
	return strconv.FormatInt(page, 10) + "." + size + "." + p.ID
}

// keptReadPictures is the pictures of r that are kept, and whether that is all
// of them.
func (s *Server) keptReadPictures(page int64, r *pages.Reading) (got map[string]pages.EmbedPicture, all bool) {
	got, all = map[string]pages.EmbedPicture{}, true
	for _, p := range r.Pictures {
		key := readPictureKey(page, p)
		x, ok := s.pageState.readPictures.get(key)
		if ok && !x.until.IsZero() && !s.now().Before(x.until) {
			s.pageState.readPictures.drop(key)
			ok = false
		}
		if ok {
			got[p.ID] = x.EmbedPicture
		}
		all = all && ok
	}
	return got, all
}

// embedReading is t's content to be read, and its pictures by id. Each version
// is read and made ready once, and each picture made once, by the one document
// that has the turn (pageEmbedArts), which holds one page's blocks at a time;
// a picture not begun by until is left for a later document.
func (s *Server) embedReading(ctx context.Context, t pages.EmbedTarget, until time.Time) (*pages.Reading, map[string]pages.EmbedPicture) {
	kept := func() (*pages.Reading, map[string]pages.EmbedPicture, bool) {
		r, ok := s.pageState.readings.get(embedArtKey(t.ID, t.CurrentVersion))
		if !ok {
			return nil, nil, false
		}
		got, all := s.keptReadPictures(t.ID, r)
		return r, got, all
	}
	r, got, all := kept()
	if all {
		return r, got
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	leave, ok := s.pageState.embeds.turns.take(ctx, pageEmbedTurns, pageEmbedWait)
	if !ok {
		return r, got
	}
	defer leave()
	if r, got, all = kept(); all {
		return r, got
	}
	var made *pages.Reading
	version := 0
	err := s.ext.Pages.EmbedSources(ctx, []int64{t.ID}, func(x pages.EmbedSource) {
		version = x.Version
		made = pages.MakeReading(x.Blocks, x.Media, ui.MarkdownHTML, func(addr string) bool { _, _, ok := s.pageRef(addr); return ok })
	})
	if err != nil || made == nil {
		s.logger.Printf("pages: page %d: its content for an embed: %v", t.ID, err)
		return r, got
	}
	got, _ = s.keptReadPictures(t.ID, made)
	for _, p := range made.Pictures {
		if _, ok := got[p.ID]; ok || ctx.Err() != nil {
			continue
		}
		var x readPicture
		if x.EmbedPicture, err = s.embedPicture(ctx, t.ID, p); err != nil {
			s.logger.Printf("pages: page %d: a picture for an embed: %v", t.ID, err)
			if ctx.Err() != nil {
				continue // out of time, which says nothing of the picture
			}
			x.until = s.now().Add(pageEmbedRetry)
		}
		got[p.ID] = x.EmbedPicture
		s.pageState.readPictures.put(readPictureKey(t.ID, p), x, len(x.URI)+64, pageReadPicturesKept, pageReadPicturesKeptBytes)
	}
	made.Forget()
	s.pageState.readings.put(embedArtKey(t.ID, version), made, len(made.HTML)+1024, pageReadingsKept, pageReadingsKeptBytes)
	return made, got
}

// embedPicture is one picture of a large embed; none, and no error, when none
// can be made of it.
func (s *Server) embedPicture(ctx context.Context, page int64, p pages.ReadingPicture) (pages.EmbedPicture, error) {
	src, err := s.pictureSource(ctx, page, p.ID, p.Size, p.Data)
	if err != nil || src == nil {
		return pages.EmbedPicture{}, err
	}
	if !imagecost.Turn.LockWithin(ctx, pageEmbedWait) {
		return pages.EmbedPicture{}, errDecodeBusy
	}
	defer imagecost.Turn.Unlock()
	w, h, limit := readWidth, readHeight, readPictureBytes
	if p.Small {
		w, h, limit = readSmallSide, readSmallSide, readSmallBytes
	}
	x, err := pagethumb.Fit(src, p.ContentType, w, h, limit)
	if errors.Is(err, pagethumb.ErrNoThumb) {
		return pages.EmbedPicture{}, nil
	}
	return pages.EmbedPicture{URI: x.URI, Width: x.Width, Height: x.Height}, err
}

var errDecodeBusy = errors.New("another image is being decoded")

// pictureSource is the file of a page's picture: its image asset id, size
// bytes, or the base64 data. nil, and no error, when it has neither or it is
// too large.
func (s *Server) pictureSource(ctx context.Context, page int64, id string, size int64, data string) ([]byte, error) {
	switch {
	case data != "":
		return base64.StdEncoding.DecodeString(data)
	case id == "" || s.ext.Uploads == nil || size <= 0 || size > pagethumb.MaxSource:
		return nil, nil
	}
	return s.readPageAsset(ctx, page, id, size)
}

// embedThumb is a page's picture: its image asset id, size bytes of
// contentType, or the base64 data. None, and no error, when it has neither or
// none can be made of it.
func (s *Server) embedThumb(ctx context.Context, page int64, id, contentType string, size int64, data string) (pagethumb.Thumb, error) {
	src, err := s.pictureSource(ctx, page, id, size, data)
	if err != nil || src == nil {
		return pagethumb.Thumb{}, err
	}
	if !imagecost.Turn.LockWithin(ctx, pageEmbedWait) {
		return pagethumb.Thumb{}, errDecodeBusy
	}
	defer imagecost.Turn.Unlock()
	t, err := pagethumb.Make(src, contentType)
	if errors.Is(err, pagethumb.ErrNoThumb) {
		return pagethumb.Thumb{}, nil
	}
	return t, err
}

// readPageAsset is the bytes of page's asset id, size of them.
func (s *Server) readPageAsset(ctx context.Context, page int64, id string, size int64) ([]byte, error) {
	body, _, err := s.ext.Uploads.Objects.Get(ctx, uploads.PageObjectKeyFor(page, id))
	if err != nil {
		return nil, err
	}
	defer body.Close()
	b := make([]byte, size)
	_, err = io.ReadFull(body, b)
	return b, err
}

// --- writing a version ---------------------------------------------------------

// pageVersionOptions is what a tool's new version carries beside its blocks;
// with none, it is the current version's blocks again.
// A page block may name a page its writer made (the store's check); the
// owner's chief may name any it can read, as page_get reads it.
func (s *Server) pageVersionOptions(ctx context.Context, c toolCaller, x pageExtrasInput, video *pages.PreviewVideo, blocks []pages.Block) []pages.VersionOption {
	opts := []pages.VersionOption{pages.WithSummary(x.Summary), pages.WithCover(x.Cover), pages.WithPreview(x.Preview), pages.WithPreviewVideo(video)}
	if blocks == nil {
		opts = append(opts, pages.WithCurrentBlocks())
	}
	if refs := pages.PageRefs(blocks); len(refs) > 0 && s.pageReadsOwners(ctx, c) {
		opts = append(opts, pages.WithEmbeddable(s.chiefEmbeddable(ctx, refs)))
	}
	return opts
}

// chiefEmbeddable is which of pages ids the chief may embed: the ones its
// page_get reads (chiefPageReadContext). A failed read is none.
func (s *Server) chiefEmbeddable(ctx context.Context, ids []int64) []int64 {
	got, err := s.ext.Pages.EmbedTargets(chiefPageReadContext(ctx), ids)
	if err != nil {
		s.logger.Printf("pages: which pages the chief may embed: %v", err)
	}
	out := make([]int64, 0, len(got))
	for id := range got {
		out = append(out, id)
	}
	return out
}

// pageAssetsOnCreate is the refusal of a cover or a preview video on a page
// not made yet: it has no assets to name.
const pageAssetsOnCreate = "a new page has no assets yet, so it cannot have a cover or a preview video: create it, attach the file with page_asset_upload, " +
	"then name it with page_update{page_id, cover, preview_video}"
