package api

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pagethumb"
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
	// The chief reads what its OWNER can. A team member's own pages, which
	// they see beside the team's, are not that.
	return w.chief && (!w.member || t.OwnerID == w.parent.OwnerID)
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
	case t == nil && w.member && !w.script:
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

// pageEmbeds is how version v's links to other pages are drawn: for a share
// link's viewer (shared), or for the signed-in reader of ctx.
func (s *Server) pageEmbeds(ctx context.Context, v pages.Version, shared bool) *pages.Embeds {
	return &pages.Embeds{Shared: shared,
		Ref: func(addr string) (pages.PageRef, bool) {
			r, exact, ok := s.pageRef(addr)
			// An address with more to it (?v=3, #part) asks for something an
			// embed does not show, so a signed-in reader keeps the link; a
			// stranger's is still held to the sharing rule.
			return r, ok && (exact || shared) && r.ID != v.PageID
		},
		Resolve: func(asks []pages.EmbedAsk) map[pages.PageRef]pages.Embed {
			return s.resolveEmbeds(ctx, v, shared, asks)
		}}
}

var (
	pageAddress  = regexp.MustCompile(`^/pages/([1-9][0-9]{0,17})(?:/view|/preview)?/?$`)
	shareAddress = regexp.MustCompile(`^` + pages.SharePrefix + `([A-Za-z0-9_-]{43})/?$`)
)

// pageRef is the page a link's address names on THIS server: /pages/12/view
// (or /pages/12), a share link's /s/<token>, or either under one of the
// server's own configured addresses — never the request's Host, which a
// stranger chooses. exact: it has no query and no fragment.
func (s *Server) pageRef(addr string) (ref pages.PageRef, exact, ok bool) {
	u, err := url.Parse(addr)
	if err != nil || u.User != nil || u.Opaque != "" {
		return ref, false, false
	}
	path := u.Path
	if u.Host != "" || u.Scheme != "" {
		if path, ok = s.ownPath(u); !ok {
			return ref, false, false
		}
	}
	exact = u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
	if m := pageAddress.FindStringSubmatch(path); m != nil {
		id, err := strconv.ParseInt(m[1], 10, 64)
		return pages.PageRef{ID: id}, exact, err == nil
	}
	if m := shareAddress.FindStringSubmatch(path); m != nil {
		return pages.PageRef{Token: m[1]}, exact, true
	}
	return ref, false, false
}

// ownPath is u's path under one of the server's configured addresses.
func (s *Server) ownPath(u *url.URL) (string, bool) {
	host := func(u *url.URL) string {
		h := strings.ToLower(u.Host)
		return strings.TrimSuffix(strings.TrimSuffix(h, ":443"), ":80")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", false
	}
	for _, base := range []string{s.ext.PublicURL, s.ext.PagesPublicURL} {
		b, err := url.Parse(base)
		if err != nil || b.Host == "" || host(b) != host(u) {
			continue
		}
		if p, ok := strings.CutPrefix(u.Path, strings.TrimRight(b.Path, "/")); ok {
			return p, true
		}
	}
	return "", false
}

// resolveEmbeds answers for every page a document refers to. It reads the
// page itself, its creator's standing, the tokens' links (one query), the
// pages (one query, and one more for each OTHER person whose share link is
// linked), then the words and pictures of the ones drawn (the same again) —
// however many references there are.
func (s *Server) resolveEmbeds(ctx context.Context, v pages.Version, shared bool, asks []pages.EmbedAsk) map[pages.PageRef]pages.Embed {
	fail := func(what string, err error) map[pages.PageRef]pages.Embed {
		// Nothing answered: private through a share link, else plain links.
		s.logger.Printf("pages: page %d: embeds: %s: %v", v.PageID, what, err)
		return nil
	}
	parent, err := s.ext.Pages.Page(ctx, v.PageID)
	if err != nil {
		return fail("read the page", err)
	}
	w := embedView{parent: parent, shared: shared, member: !shared && memberOnTeamPage(ctx, parent), script: pages.HasHTML(v.Blocks),
		chief: s.pageMadeByChief(ctx, parent)}
	if !shared {
		sum, err := s.ext.Pages.Summary(ctx, v.PageID)
		if err != nil {
			return fail("read its links", err)
		}
		w.linked = sum.LiveLinks > 0
	}
	var ids []int64
	var tokens []string
	for _, a := range asks {
		if a.Ref.Token != "" {
			tokens = append(tokens, a.Ref.Token)
		} else {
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
			s.logger.Printf("pages: page %d: embeds: read a linked page: %v", v.PageID, err)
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
		s.embedArt(ctx, list, art)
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
// records.
func (s *Server) pageMadeByChief(ctx context.Context, p pages.Page) bool {
	if p.Creator.AgentID <= 0 || s.ext.Agents == nil {
		return false
	}
	a, err := s.ext.Agents.Get(ctx, p.Creator.AgentID)
	return err == nil && a.OwnerID == p.OwnerID && s.chiefActing(ctx, a)
}

// --- the words and the picture -------------------------------------------------

const (
	// pageEmbedDraws is how many pictures are made at once.
	pageEmbedDraws = 2
	// pageEmbedsKept and pageEmbedsKeptBytes bound what is kept in memory.
	pageEmbedsKept      = 512
	pageEmbedsKeptBytes = 24 << 20
)

// pageEmbedWait is how long one document waits for its embeds' pictures, all
// of them together; one not made by then is left out, and is there the next
// time. A var so a test can shorten it.
var pageEmbedWait = 4 * time.Second

// pageEmbedArt is what an embed takes from a version's blocks: its picture,
// and the words used when it has no summary.
type pageEmbedArt struct {
	thumb pagethumb.Thumb
	line  string
}

// pageEmbedArts keeps them by page and version: a version never changes. It
// is only ever read for a page already decided to be drawn.
type pageEmbedArts struct {
	keptCache[pageEmbedArt]
	turns drawTurns
}

func embedArtKey(page int64, version int) string {
	return strconv.FormatInt(page, 10) + "." + strconv.Itoa(version)
}

// embedArt puts the art of each of targets, which ctx may read, in art.
func (s *Server) embedArt(ctx context.Context, targets []pages.EmbedTarget, art map[int64]pageEmbedArt) {
	var need []int64
	for _, t := range targets {
		if x, ok := s.pageState.embeds.get(embedArtKey(t.ID, t.CurrentVersion)); ok {
			art[t.ID] = x
		} else {
			need = append(need, t.ID)
		}
	}
	if len(need) == 0 {
		return
	}
	sources, err := s.ext.Pages.EmbedSources(ctx, need)
	if err != nil {
		s.logger.Printf("pages: embeds: read what they show: %v", err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, pageEmbedWait)
	defer cancel()
	for _, x := range sources {
		a := pageEmbedArt{line: pages.EmbedLine(x.Blocks, func(addr string) bool { _, _, ok := s.pageRef(addr); return ok })}
		var err error
		a.thumb, err = s.embedThumb(ctx, x)
		art[x.PageID] = a
		if err != nil {
			s.logger.Printf("pages: page %d: its picture for an embed: %v", x.PageID, err)
			continue // not kept: the next view tries again
		}
		s.pageState.embeds.put(embedArtKey(x.PageID, x.Version), a, len(a.thumb.Card)+len(a.thumb.Icon)+len(a.line), pageEmbedsKept, pageEmbedsKeptBytes)
	}
}

// embedThumb is x's picture: its cover, or the first image it shows. None,
// and no error, when it has none or none can be made of it.
func (s *Server) embedThumb(ctx context.Context, x pages.EmbedSource) (pagethumb.Thumb, error) {
	types, sizes := map[string]string{}, map[string]int64{}
	for _, a := range x.Images {
		types[a.PublicID], sizes[a.PublicID] = a.ContentType, a.Size
	}
	id, data := x.Cover, ""
	if id == "" {
		id, data = pages.EmbedImage(x.Blocks, types)
	}
	if (id == "" && data == "") || (id != "" && (s.ext.Uploads == nil || sizes[id] <= 0 || sizes[id] > pagethumb.MaxSource)) {
		return pagethumb.Thumb{}, nil
	}
	leave, ok := s.pageState.embeds.turns.take(ctx, pageEmbedDraws, pageEmbedWait)
	if !ok {
		return pagethumb.Thumb{}, errors.New("too many are being made")
	}
	defer leave()
	var src []byte
	var err error
	if data != "" {
		src, err = base64.StdEncoding.DecodeString(data)
	} else {
		src, err = s.readPageAsset(ctx, x.PageID, id, sizes[id])
	}
	if err != nil {
		return pagethumb.Thumb{}, err
	}
	t, err := pagethumb.Make(src, types[id])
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
	return io.ReadAll(io.LimitReader(body, size))
}

// --- writing a version ---------------------------------------------------------

// pageVersionOptions is what a tool's new version carries beside its blocks.
// A page block may name a page its writer made (the store's check); the
// owner's chief may name any it can read, as page_get reads it.
func (s *Server) pageVersionOptions(ctx context.Context, c toolCaller, summary, cover *string, blocks []pages.Block) []pages.VersionOption {
	opts := []pages.VersionOption{pages.WithSummary(summary), pages.WithCover(cover)}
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

// pageCoverInput is THE check of a version's cover, as pageSummaryInput is of
// its summary: nil keeps the page's, "" removes it.
func pageCoverInput(raw *string) (*string, string) {
	if raw == nil {
		return nil, ""
	}
	id, err := pages.CleanCover(*raw)
	if err != nil {
		return nil, strings.TrimPrefix(err.Error(), pages.ErrInvalid.Error()+": ")
	}
	return &id, ""
}

// pageCoverOnCreate is the refusal of a cover on a page not made yet: it has
// no assets to name.
const pageCoverOnCreate = "a new page has no assets yet, so it cannot have a cover: create it, attach the image with page_asset_upload, " +
	"then name it with page_update{page_id, cover, blocks}"
