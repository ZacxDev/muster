package pages

import (
	"crypto/rand"
	"encoding/hex"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// PAGE EMBEDS (docs/pages.md "Linking another page"). A page that links
// another page of this server draws the link as an embed: SMALL (its title
// and a tiny image, in the line) inside a sentence, MEDIUM (a card) when the
// link is alone on its line, or as a `page` block says, which alone may ask
// for LARGE: the other page's content, to read in place (reading.go). It is
// drawn when the document is, so a page written before embeds has them too,
// and an embed always shows the other page as it is now.
//
// It is the PAGE's markdown only: the renderer (ui.MarkdownHTML's package)
// knows nothing of it, and chat, tasks and asks draw a link as before.
//
// 🔴 WHAT AN EMBED SHOWS DEPENDS ON WHO IS LOOKING, so a link's document and
// the owner's are no longer the same one. WHAT each reference draws as is
// decided by the caller (Embeds.Resolve: internal/api page_embeds.go, where
// the sharing and cross-agent rules are); this file finds the references and
// draws the answers.
//
// 🔴 IT FAILS CLOSED. Through a share link (Embeds.Shared) a reference nobody
// answered for draws the private box, never the link its author wrote: the
// address holds the page's id and the words are usually its title.
//
// 🔴 THE FRAME IS NOT WIDENED. An embed's image is a small data: URI in the
// document itself, which the content policy already allows, so there is no
// image address to guess, probe or keep after a revoke.
// ---------------------------------------------------------------------------

// The sizes of a page block (Block.Size).
const (
	EmbedSmall  = "small"
	EmbedMedium = "medium"
	EmbedLarge  = "large"
)

const (
	// MaxEmbeds is how many of a page's references to other pages are drawn
	// as embeds, in document order. The rest stay links.
	MaxEmbeds = 20
	// maxEmbedAsks bounds the different pages one document asks about, the
	// links past MaxEmbeds included (through a share link, and in a large embed,
	// each of those is still answered for: private, or a link the viewer may
	// open).
	maxEmbedAsks = 200
	// MaxLargeEmbeds is how many page blocks of a page are drawn large, in
	// document order; the rest are medium.
	MaxLargeEmbeds = 3
	// maxPictureBytes bounds the pictures of a document's large embeds
	// together, as data: URIs; each past it is a line that says so.
	maxPictureBytes = 1536 << 10
)

// PageRef names another page of this server, as a link does: by its id
// (/pages/12/view), or by a share link's token (/s/<token>). One is set.
type PageRef struct {
	ID    int64
	Token string
}

// EmbedAsk is one page a document refers to. Draw is false when every
// reference to it is past MaxEmbeds, so its image and text are not needed.
type EmbedAsk struct {
	Ref  PageRef
	Draw bool
	// Large: a page block asks to read it in place.
	Large bool
}

// EmbedKind is what a reference draws as.
type EmbedKind int

const (
	// EmbedPlain: the link its author wrote, opening Href instead when that
	// is set. A page block draws "Open page".
	EmbedPlain EmbedKind = iota
	// EmbedFull: the embed, opening Href.
	EmbedFull
	// EmbedPrivate: the neutral box, the same for every reason.
	EmbedPrivate
	// EmbedGone: a page block's page is no more. A link never draws it.
	EmbedGone
)

// Embed is one reference's answer.
type Embed struct {
	Kind    EmbedKind
	Href    string
	Title   string
	Summary string
	// Updated is when the version shown was published.
	Updated time.Time
	// Card and Icon are its image as data: URIs, for a medium embed and a
	// small one; "" for none.
	Card, Icon string
	// NotShared: people with this page's share link see the private box
	// instead (the owner's own view only).
	NotShared bool
	// Large is what a large embed draws, nil for none: it is a medium one then.
	Large *LargeEmbed
}

// LargeEmbed is the other page's content.
type LargeEmbed struct {
	Reading *Reading
	// Pictures are the ones of Reading.Pictures there are, by ID.
	Pictures map[string]EmbedPicture
	// Inside answers for the pages the content refers to, from ITS side: a
	// second decision, for the same viewer. Without it nothing is drawn large.
	Inside *Embeds
}

// Embeds is how one view of a page draws its references (RenderOptions).
type Embeds struct {
	// Ref reads a link's address: the page it names, and false for any other
	// address and for the page being drawn.
	Ref func(addr string) (PageRef, bool)
	// Resolve answers for every page the document refers to, called at most
	// once. A page left out is EmbedPlain, or EmbedPrivate when Shared.
	Resolve func([]EmbedAsk) map[PageRef]Embed
	// Shared: the view is a share link's.
	Shared bool
}

// embedPass draws one document's embeds. The blocks are rendered first, each
// piece of markdown that names a page held back behind a token (a random
// mark, so no author can write one); then every page is asked about at once,
// and the pieces are drawn (finish).
type embedPass struct {
	e     *Embeds
	when  func(time.Time) string
	mark  string
	held  []heldEmbeds
	asks  []EmbedAsk
	at    map[PageRef]int
	count int
	got   map[PageRef]Embed
	// inside: this is the content of a large embed, where every embed is
	// small.
	inside bool
	// larges is how many page blocks asked to be large; room what is left of
	// maxPictureBytes; drew the content of each one drawn.
	larges, room int
	drew         []*Reading
}

// heldEmbeds is one piece held back: a page block, or rendered markdown.
type heldEmbeds struct {
	block *Block
	html  string
	// first is the number of its first reference, counted over the document.
	first int
	large bool
}

func newEmbedPass(o RenderOptions) *embedPass {
	return passOver(o.Embeds, o.When)
}

func passOver(e *Embeds, when func(time.Time) string) *embedPass {
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	if e == nil {
		// No answers at all (a renderer with no server behind it): links stay
		// as written, and a page block says nothing.
		e = &Embeds{Shared: true}
	}
	return &embedPass{e: e, when: when, mark: "MUSTEREMBED" + strings.ToUpper(hex.EncodeToString(b)), at: map[PageRef]int{}, room: maxPictureBytes}
}

// note counts one reference and asks about its page: always for a page block
// (its box says when the page is gone), which a version has few of.
func (p *embedPass) note(r PageRef, block bool) {
	draw := p.count < MaxEmbeds
	p.count++
	if i, ok := p.at[r]; ok {
		p.asks[i].Draw = p.asks[i].Draw || draw
		return
	}
	if !draw && !block && (!p.decided() || len(p.asks) >= maxEmbedAsks) {
		return // left as written; where all are decided, private
	}
	p.at[r] = len(p.asks)
	p.asks = append(p.asks, EmbedAsk{Ref: r, Draw: draw})
}

// decided reports whether every reference is answered for, those past
// MaxEmbeds too, and one that is not is private: through a share link, and in
// a large embed for anyone. There, whoever reads this page may not be someone
// who may read all that the other one links, whose own view says so.
func (p *embedPass) decided() bool { return p.e.Shared || p.inside }

func (p *embedPass) hold(h heldEmbeds) string {
	p.held = append(p.held, h)
	return p.mark + "N" + strconv.Itoa(len(p.held)-1) + "X"
}

// markdown is out, the renderer's HTML of one piece of a page's markdown, or
// the token that stands for it when it links another page.
func (p *embedPass) markdown(out string) string {
	if p == nil || p.e.Ref == nil || !strings.Contains(out, "<a href=") {
		return out
	}
	first, any := p.count, false
	for _, m := range pageAnchor.FindAllStringSubmatch(out, -1) {
		if r, ok := p.e.Ref(html.UnescapeString(m[1])); ok {
			p.note(r, false)
			any = true
		}
	}
	if !any {
		return out
	}
	return p.hold(heldEmbeds{html: out, first: first})
}

// block is a page block's token.
func (p *embedPass) block(b Block) string {
	first, r := p.count, PageRef{ID: b.Page}
	p.note(r, true)
	large := b.Size == EmbedLarge && !p.inside && first < MaxEmbeds && p.larges < MaxLargeEmbeds
	if large {
		p.larges++
		p.asks[p.at[r]].Large = true
	}
	return p.hold(heldEmbeds{block: &b, first: first, large: large})
}

// finish draws every piece held back in out.
func (p *embedPass) finish(out string) string {
	if len(p.held) == 0 {
		return out
	}
	if p.e.Resolve != nil {
		p.got = p.e.Resolve(p.asks)
	}
	// The pieces stand in out in the order they were held, so the last heading
	// before a large embed is known when it is drawn under it.
	var b strings.Builder
	rest, level := out, 0
	for i, h := range p.held {
		before, after, ok := strings.Cut(rest, p.mark+"N"+strconv.Itoa(i)+"X")
		if !ok {
			continue // a piece its block did not use
		}
		b.WriteString(before)
		rest = after
		if p.larges > 0 {
			level = headingBefore(before, level)
		}
		switch {
		case h.block == nil:
			b.WriteString(p.drawMarkdown(h.html, h.first))
			if p.larges > 0 {
				level = headingBefore(h.html, level)
			}
		default:
			b.WriteString(p.drawBlock(*h.block, h.first, h.large, level))
		}
	}
	b.WriteString(rest)
	return b.String()
}

// answer is what reference number n, to r, draws as: past MaxEmbeds a full
// embed is only a link — as written, or through a share link the address the
// viewer may open.
func (p *embedPass) answer(r PageRef, n int) Embed {
	a, ok := p.got[r]
	if !ok {
		if p.decided() {
			return Embed{Kind: EmbedPrivate}
		}
		return Embed{}
	}
	if n >= MaxEmbeds && a.Kind == EmbedFull {
		return p.linkOnly(a)
	}
	return a
}

// linkOnly is a full embed drawn as a link.
func (p *embedPass) linkOnly(a Embed) Embed {
	if !p.e.Shared {
		return Embed{}
	}
	return Embed{Kind: EmbedPlain, Href: a.Href}
}

// pageAnchor is a link as the markdown renderer writes one (ui.mdAnchor,
// every author character of it escaped; TestALinkIsSmallInASentenceAndMediumOnItsOwnLine
// holds the two together).
var pageAnchor = regexp.MustCompile(`(?s)<a href="([^"]*)" target="_blank" rel="noopener" class="[^"]*">(.*?)</a>`)

// paraOpen begins the renderer's paragraph; its lines are joined by <br>.
const paraOpen = `<p class="my-1">`

// drawMarkdown draws the references of one piece of rendered markdown, whose
// first is number n.
func (p *embedPass) drawMarkdown(out string, n int) string {
	var b strings.Builder
	last, split := 0, false
	for _, m := range pageAnchor.FindAllStringSubmatchIndex(out, -1) {
		href, label := out[m[2]:m[3]], out[m[4]:m[5]]
		r, ok := p.e.Ref(html.UnescapeString(href))
		if !ok {
			continue
		}
		a, from, to := p.answer(r, n), m[0], m[1]
		from0, to0, alone := 0, 0, false
		if n < MaxEmbeds && !p.inside {
			from0, to0, alone = aloneOnLine(out, from, to)
		}
		n++
		if a.Kind == EmbedFull && holdsMedia(label) {
			a = p.linkOnly(a) // a picture that links a page stays the author's picture
		}
		drawn := ""
		switch {
		case a.Kind == EmbedPlain, a.Kind == EmbedGone:
			if a.Href == "" {
				continue
			}
			drawn = plainAnchor(out[from:to], href, label, a.Href)
		case alone:
			drawn, from, to, split = `</p>`+p.box(a, EmbedMedium, "div")+paraOpen, from0, to0, true
		default:
			drawn = p.chip(a)
		}
		b.WriteString(out[last:from] + drawn)
		last = to
	}
	b.WriteString(out[last:])
	s := b.String()
	if split {
		// The paragraph around a card is two, without the line breaks that
		// joined them, or none.
		s = strings.ReplaceAll(s, "<br></p>", "</p>")
		s = strings.ReplaceAll(s, paraOpen+"<br>", paraOpen)
		s = strings.ReplaceAll(s, paraOpen+"</p>", "")
	}
	return s
}

// holdsMedia reports whether a link's words are, or hold, an image, video or
// audio of the page's (markdownWithAssets).
func holdsMedia(label string) bool {
	return strings.Contains(label, "<img ") || strings.Contains(label, "<video ") || strings.Contains(label, "<audio ")
}

// plainAnchor is the link anchor opening to instead of href. Words that spell
// the old address (a bare URL's) would still name the page, so they go too.
func plainAnchor(anchor, href, label, to string) string {
	if strings.Contains(label, href) || strings.Contains(label, "/pages/") || strings.Contains(label, SharePrefix) {
		anchor = strings.Replace(anchor, ">"+label+"</a>", ">Open page</a>", 1)
	}
	return strings.Replace(anchor, `<a href="`+href+`"`, `<a href="`+html.EscapeString(to)+`"`, 1)
}

// aloneOnLine reports whether the link out[from:to] is all there is on a line
// of a paragraph, bold or italic aside, and where that line is. A line inside
// emphasis that began on another is not one: it cannot be taken out.
func aloneOnLine(out string, from, to int) (int, int, bool) {
	open := strings.LastIndex(out[:from], paraOpen)
	end := strings.Index(out[to:], "</p>")
	if open < 0 || end < 0 || strings.Contains(out[open:from], "</p>") {
		return 0, 0, false
	}
	open, end = open+len(paraOpen), to+end
	start := open
	if i := strings.LastIndex(out[open:from], "<br>"); i >= 0 {
		start = open + i + len("<br>")
	}
	stop := end
	if i := strings.Index(out[to:end], "<br>"); i >= 0 {
		stop = to + i
	}
	before, after := strings.TrimSpace(out[start:from]), strings.TrimSpace(out[to:stop])
	for _, tag := range []string{"em", "strong", "em"} {
		if strings.HasSuffix(before, "<"+tag+">") && strings.HasPrefix(after, "</"+tag+">") {
			before = strings.TrimSpace(strings.TrimSuffix(before, "<"+tag+">"))
			after = strings.TrimSpace(strings.TrimPrefix(after, "</"+tag+">"))
		}
	}
	if before != "" || after != "" {
		return 0, 0, false
	}
	for _, tag := range []string{"em", "strong"} {
		if strings.Count(out[open:start], "<"+tag+">") != strings.Count(out[open:start], "</"+tag+">") {
			return 0, 0, false
		}
	}
	return start, stop, true
}

// drawBlock is a page block, reference number n, under a heading of level (0:
// none before it).
func (p *embedPass) drawBlock(b Block, n int, large bool, level int) string {
	a := p.answer(PageRef{ID: b.Page}, n)
	switch {
	case a.Kind == EmbedPlain && a.Href == "" && p.e.Shared:
		a.Kind = EmbedPrivate // never the id in a stranger's document
	case a.Kind == EmbedPlain && a.Href == "":
		a.Href = "/pages/" + strconv.FormatInt(b.Page, 10) + "/view"
	}
	if a.Kind == EmbedPlain {
		return `<p class="mp-block mp-embed-open"><a href="` + html.EscapeString(a.Href) + `" target="_blank" rel="noopener">Open page</a></p>`
	}
	if large && a.Kind == EmbedFull && a.Large != nil && a.Large.Inside != nil && a.Large.Reading.HTML != "" {
		return p.drawLarge(a, level)
	}
	size := b.Size
	switch {
	case p.inside:
		size = EmbedSmall
	case size != EmbedSmall:
		// A large one that is private, gone, or past what a page may hold is
		// the medium one, byte for byte.
		size = EmbedMedium
	}
	return p.box(a, size, "section")
}

// drawLarge is another page to read in place: a region named by its title, a
// heading that opens it, its content, and a button the SDK shows when that is
// taller than the box (largeJS).
//
// Nothing in it has an id, so nothing in it can be another's; and nothing in
// its content runs or answers (Reading).
func (p *embedPass) drawLarge(a Embed, level int) string {
	esc := html.EscapeString
	h := 2
	if level > 0 {
		h = min(level+1, 5)
	}
	tag := "h" + strconv.Itoa(h)
	open := `href="` + esc(a.Href) + `" target="_blank" rel="noopener"`
	var b strings.Builder
	b.WriteString(`<section class="mp-block mp-read" aria-label="` + esc(a.Title) + `" data-muster-large><div class="mp-read-head"><` + tag +
		` class="mp-read-title"><a ` + open + ` dir="auto">` + esc(a.Title) + `</a></` + tag + `>`)
	if !a.Updated.IsZero() {
		b.WriteString(`<p class="mp-embed-meta">Updated ` + esc(p.words(a.Updated)) + `</p>`)
	}
	if a.NotShared {
		b.WriteString(notSharedNote)
	}
	b.WriteString(`</div><div class="mp-read-body" data-muster-large-body>` + p.drawReading(a.Large, h))
	if a.Large.Reading.Cut {
		b.WriteString(readNote(readRest))
	}
	of := `<span class="mp-embed-sr"> ` + esc(a.Title) + `</span>`
	b.WriteString(`</div><div class="mp-read-foot"><button type="button" class="mp-secondary" data-muster-large-more aria-expanded="false" hidden><span>Show more</span>` + of +
		`</button><a class="mp-read-open" ` + open + `>Open page` + of + `</a></div></section>`)
	return b.String()
}

// drawReading is l's content under a heading of level h: its links to other
// pages decided and drawn small (they count toward this document's
// MaxEmbeds), then its headings, times and pictures.
func (p *embedPass) drawReading(l *LargeEmbed, h int) string {
	p.drew = append(p.drew, l.Reading)
	in := passOver(l.Inside, p.when)
	in.inside, in.count = true, p.count
	var b strings.Builder
	src, at := l.Reading.HTML, 0
	for _, m := range pageMarkAt.FindAllStringSubmatchIndex(src, -1) {
		b.WriteString(in.markdown(src[at:m[0]]))
		id, _ := strconv.ParseInt(src[m[2]:m[3]], 10, 64)
		b.WriteString(in.block(Block{Type: BlockPage, Page: id}))
		at = m[1]
	}
	b.WriteString(in.markdown(src[at:]))
	out := in.finish(b.String())
	p.count = in.count

	out = readingTimes(headingsUnder(out, h), p.when)
	// The SDK puts THIS page's assets where its markup names them: the words
	// of another page never do.
	words := func(s string) string { return strings.ReplaceAll(s, AssetScheme, "asset&#58;") }
	b.Reset()
	at = 0
	for _, m := range readImageAt.FindAllStringSubmatchIndex(out, -1) {
		b.WriteString(words(out[at:m[0]]))
		at = m[1]
		pic, alt := l.Pictures[out[m[2]:m[3]]], out[m[4]:m[5]]
		if pic.URI == "" || len(pic.URI) > p.room {
			b.WriteString(readPlace(words(alt), readImage))
			continue
		}
		p.room -= len(pic.URI)
		b.WriteString(`<img src="` + html.EscapeString(pic.URI) + `" alt="` + words(alt) + `"`)
		if pic.Width > 0 && pic.Height > 0 {
			b.WriteString(` width="` + strconv.Itoa(pic.Width) + `" height="` + strconv.Itoa(pic.Height) + `"`)
		}
		b.WriteString(`>`)
	}
	b.WriteString(words(out[at:]))
	return b.String()
}

const notSharedNote = `<p class="mp-embed-meta mp-embed-note">` + embedLock + `<span>` + embedNoteWords + `</span></p>`

const (
	// embedPrivateWords and embedGoneWords are what is drawn in an embed's
	// place, whatever the reason.
	embedPrivateWords = "Private page"
	embedGoneWords    = "This page is no longer available"
	embedNoteWords    = "People with the link can’t see this"
	// embedLock is the private box's padlock (decorative: the words say it).
	embedLock = `<svg class="mp-embed-lock" viewBox="0 0 16 16" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="7" width="10" height="6.5" rx="1.5"/><path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2"/></svg>`
)

// box is an embed that stands on its own: a medium one's card, or a small
// one's row (a page block's). Its one link is the title, stretched over the
// box, so a screen reader's list of links has the title alone.
func (p *embedPass) box(a Embed, size, tag string) string {
	esc := html.EscapeString
	class := "mp-embed mp-embed-" + size
	if tag == "section" {
		class = "mp-block " + class
	}
	switch a.Kind {
	case EmbedPrivate:
		return `<` + tag + ` class="` + class + ` mp-embed-off">` + embedLock + `<span>` + embedPrivateWords + `</span></` + tag + `>`
	case EmbedGone:
		return `<` + tag + ` class="` + class + ` mp-embed-off"><span>` + embedGoneWords + `</span></` + tag + `>`
	}
	var b strings.Builder
	b.WriteString(`<` + tag + ` class="` + class + `">`)
	img, w, h := a.Card, "160", "120"
	if size == EmbedSmall {
		img, w, h = a.Icon, "44", "44"
	}
	if img != "" {
		b.WriteString(`<img class="mp-embed-img" src="` + esc(img) + `" alt="" width="` + w + `" height="` + h + `">`)
	}
	b.WriteString(`<div class="mp-embed-body"><a class="mp-embed-link" href="` + esc(a.Href) + `" target="_blank" rel="noopener"><span class="mp-embed-title" dir="auto">` + esc(a.Title) + `</span></a>`)
	if a.Summary != "" {
		b.WriteString(`<p class="mp-embed-sum" dir="auto">` + esc(a.Summary) + `</p>`)
	}
	if size == EmbedMedium && !a.Updated.IsZero() {
		b.WriteString(`<p class="mp-embed-meta">Updated ` + esc(p.words(a.Updated)) + `</p>`)
	}
	if a.NotShared {
		b.WriteString(notSharedNote)
	}
	b.WriteString(`</div></` + tag + `>`)
	return b.String()
}

// words is t as the page tells a time (RenderOptions.When).
func (p *embedPass) words(t time.Time) string {
	if p.when != nil {
		return p.when(t)
	}
	return "on " + t.UTC().Format("Jan 2, 2006")
}

// chip is a small embed inside a sentence.
func (p *embedPass) chip(a Embed) string {
	esc := html.EscapeString
	if a.Kind == EmbedPrivate {
		return `<span class="mp-embed-chip mp-embed-off">` + embedLock + `<span>` + embedPrivateWords + `</span></span>`
	}
	img, note := "", ""
	if a.Icon != "" {
		img = `<img src="` + esc(a.Icon) + `" alt="" width="20" height="20">`
	}
	if a.NotShared {
		note = ` <span class="mp-embed-note" title="` + embedNoteWords + `">` + embedLock + `<span class="mp-embed-sr">` + embedNoteWords + `</span></span>`
	}
	return `<a class="mp-embed-chip" href="` + esc(a.Href) + `" target="_blank" rel="noopener">` + img +
		`<span class="mp-embed-title" dir="auto">` + esc(a.Title) + `</span></a>` + note
}

// embedCSS is the embeds' styles, in the theme's tokens only. An image has
// its box before it has its bytes (which are in the document anyway), so
// nothing moves. A chip and a box are at least 32 and 44px tall to a finger.
const embedCSS = `.mp-embed-sr{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
.mp-embed{position:relative;display:flex;gap:14px;align-items:center;min-height:44px;padding:12px;border:1px solid var(--line);border-radius:12px;background:var(--s1);color:var(--fg);max-width:44rem}
.mp-markdown .mp-embed{margin:12px 0;border-width:1px}
.mp-embed-small{padding:8px 12px;gap:12px}
.mp-embed .mp-embed-img{flex:none;width:160px;height:120px;object-fit:cover;border-radius:8px;background:var(--s2)}
.mp-embed-small .mp-embed-img{width:44px;height:44px;border-radius:6px}
.mp-embed-body{flex:1;min-width:0;display:flex;flex-direction:column;gap:4px}.mp-embed-body p{margin:0}
.mp-embed .mp-embed-link{color:var(--fg);font-weight:600;text-decoration:none;min-width:0}
.mp-embed .mp-embed-link::after{content:"";position:absolute;inset:0;border-radius:12px}
.mp-embed .mp-embed-link:focus-visible{outline:none}.mp-embed .mp-embed-link:focus-visible::after{outline:2px solid var(--accent);outline-offset:2px}
.mp-embed:hover{border-color:var(--edge)}.mp-embed:hover .mp-embed-title{text-decoration:underline}
.mp-embed .mp-embed-title,.mp-embed-sum{display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;overflow-wrap:anywhere}
.mp-embed-small .mp-embed-title,.mp-embed-small .mp-embed-sum{-webkit-line-clamp:1}
.mp-embed-sum{font-size:14px;color:var(--fg2)}.mp-embed-medium .mp-embed-sum{-webkit-line-clamp:3}
.mp-embed-meta{font-size:13px;color:var(--fg2)}
.mp-embed-note{color:var(--fg2)}.mp-embed-meta.mp-embed-note{display:flex;align-items:center;gap:6px}
.mp-embed-lock{flex:none;width:16px;height:16px;vertical-align:-.15em}
.mp-embed-off,.mp-embed-off:hover{border-style:dashed;border-color:var(--line);background:none;color:var(--fg2);gap:8px}
.mp-embed-chip{display:inline-flex;align-items:center;gap:6px;max-width:min(100%,22rem);min-height:32px;margin:2px 0;padding:2px 9px;vertical-align:middle;border:1px solid var(--line);border-radius:8px;background:var(--s1);color:var(--fg);font-size:.95em;font-weight:500;line-height:1.3;text-decoration:none}
.mp-markdown .mp-embed-chip{border-width:1px}
.mp-embed-chip img{flex:none;width:20px;height:20px;object-fit:cover;border-radius:4px}
.mp-embed-chip .mp-embed-title{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
a.mp-embed-chip:hover{border-color:var(--edge);text-decoration:underline}
.mp-embed-chip.mp-embed-off{border-style:dashed}
.mp-embed-open a{display:inline-flex;align-items:center;min-height:44px}
@media (max-width:640px){.mp-embed-medium .mp-embed-img{width:96px;height:72px}}`

// readCutRem is how tall a large embed's content is while it is cut, in rem.
const readCutRem = "28"

// readCSS is a large embed's styles. Its content is not cut until the SDK says
// so (mp-read-cut), and never on paper.
const readCSS = `.mp-read{min-width:0;border:1px solid var(--line);border-radius:12px;background:var(--bg);color:var(--fg)}
.mp-read-head{display:flex;flex-direction:column;gap:4px;padding:12px 16px;border-bottom:1px solid var(--line);background:var(--s1);border-radius:11px 11px 0 0}
.mp-read-head p{margin:0}.mp-read-title{margin:0;font-size:1.15em;line-height:1.3;font-weight:600;overflow-wrap:anywhere}
.mp-read-title a{display:inline-flex;align-items:center;min-height:32px;color:var(--fg);text-decoration:none}.mp-read-title a:hover{text-decoration:underline}
.mp-read-body{position:relative;min-width:0;padding:16px 16px 0}.mp-read-body>:last-child{margin-bottom:0}
.mp-read-cut{max-height:` + readCutRem + `rem;overflow:hidden;-webkit-mask-image:linear-gradient(#000 calc(100% - 4rem),transparent);mask-image:linear-gradient(#000 calc(100% - 4rem),transparent)}
.mp-read-body img{border-radius:8px}.mp-read-body .mp-markdown :is(h3,h4,h5,h6){font-size:1.08em;color:var(--fg)}
.mp-read-foot{display:flex;flex-wrap:wrap;align-items:center;gap:6px 16px;padding:12px 16px}
.mp-read-foot button{align-self:auto}.mp-read-foot [hidden]{display:none}
.mp-read-open{display:inline-flex;align-items:center;min-height:44px;font-weight:600}
.mp-read-note{margin:8px 0 12px;font-size:14px;color:var(--fg2)}
.mp-read-off{display:inline-flex;flex-wrap:wrap;gap:2px 8px;max-width:100%;padding:8px 12px;border:1px dashed var(--line);border-radius:8px;font-size:14px;color:var(--fg2);overflow-wrap:anywhere}
.mp-read-off>span:first-child:not(:last-child){color:var(--fg)}
.mp-read-ask{padding:12px 14px 0;border:1px solid var(--line);border-radius:12px}.mp-read-ask ul{margin:4px 0;padding-left:1.4em}
.mp-read-pics{list-style:none;margin:0 0 12px;padding:0;display:grid;grid-template-columns:repeat(auto-fill,minmax(min(100%,140px),1fr));gap:12px}
.mp-read-pics li{min-width:0}.mp-read-pics img{display:block;width:100%;aspect-ratio:1/1;height:auto;object-fit:cover}
.mp-read-gallery .mp-gallery-cap{margin:4px 0 0;font-size:14px;color:var(--fg2);overflow-wrap:anywhere}
.mp-read .mp-gallery-group{margin:18px 0 8px;font-size:1em;font-weight:600;color:var(--fg2)}
@media print{.mp-read-cut{max-height:none;-webkit-mask-image:none;mask-image:none}}`

// largeJS is the SDK's part for large embeds, inside the SDK's own function: a
// box whose content is more than a little taller than it is cut, and its
// button shows the rest and hides it again. A document with none gets a large
// that does nothing.
//
//   - It hides nothing from anyone: all the reader may read is in the
//     document, and stays there for a screen reader.
//   - The keyboard or a search that reaches what is cut off shows the rest, so
//     nothing out of sight is ever focused; what was reached stays where it is
//     on the screen, the page scrolling by what the box had.
//   - It is measured again only when the window's WIDTH changes (a phone's
//     address bar changes its height as the reader scrolls), without folding
//     anything to measure it, and never once the reader has pressed the button
//     or opened or closed a section in it. A section the page has open says
//     "toggle" as it is drawn, which is nobody's doing.
//   - The button keeps the keyboard, and is brought back into view when the
//     content folds above it. Nothing is animated.
func largeJS(blocks string) string {
	if !strings.Contains(blocks, "data-muster-large-more") {
		return `function large(){}`
	}
	return `function large(){
 var l=D.querySelectorAll("section[data-muster-large]");
 for(var i=0;i<l.length;i++)(function(sec){
  var body=sec.querySelector("[data-muster-large-body]"),btn=sec.querySelector("[data-muster-large-more]"),said=btn&&btn.firstElementChild,cut=false,chosen=false,wide=W.innerWidth,drawn=body?body.querySelectorAll("details[open]"):[];
  if(!body||!said)return;
  function set(on){cut=on;body.classList.toggle("mp-read-cut",on);btn.setAttribute("aria-expanded",on?"false":"true");said.textContent=on?"Show more":"Show less";}
  function fit(){
   if(chosen)return;
   var tall=body.scrollHeight>` + readCutRem + `*parseFloat(W.getComputedStyle(D.documentElement).fontSize)+96;
   btn.hidden=!tall;if(tall!==cut)set(tall);
  }
  function reveal(){var y=body.scrollTop;chosen=true;set(false);body.scrollTop=0;if(y>0)SE.scrollTop+=y;}
  btn.addEventListener("click",function(){
   chosen=true;set(!cut);body.scrollTop=0;
   if(cut)try{btn.scrollIntoView({block:"nearest"});}catch(e){}
  });
  body.addEventListener("focusin",function(ev){
   if(!cut||ev.target.getBoundingClientRect().bottom<=body.getBoundingClientRect().bottom-48)return;
   reveal();try{ev.target.scrollIntoView({block:"nearest"});}catch(e){}
  });
  body.addEventListener("scroll",function(){if(cut&&body.scrollTop>0)reveal();});
  body.addEventListener("toggle",function(ev){
   var d=ev.target;for(var j=0;j<drawn.length;j++)if(d.open&&drawn[j]===d)return;
   chosen=true;
  },true);
  R(AEL,W,["resize",function(){if(W.innerWidth!==wide){wide=W.innerWidth;fit();}}]);
  fit();
 })(l[i]);
}`
}

// --- what an embed takes from the page it shows --------------------------------

// MaxEmbedLineRunes bounds EmbedLine.
const MaxEmbedLineRunes = 160

var (
	mdCode = regexp.MustCompile("(?s)```.*?(?:```|$)|`[^`\n]+`")
	// renderedWords are the renderer's paragraphs and list items, whole.
	renderedWords = regexp.MustCompile(`(?s)<p class="my-1">(.*?)</p>|<li>(.*?)</li>`)
	renderedTag   = regexp.MustCompile(`<[^>]*>`)
)

// EmbedLine is what an embed says of a page with no summary: the first
// paragraph or list item of its markdown and callouts — not a heading, a
// table, a quote, a picture or code — as one line, "" for none. An embed's
// only: a link preview shows a picture of a page's and never its words
// (LinkPreview).
//
// 🔴 WORDS THAT LINK ANOTHER PAGE ARE SKIPPED (isPage: the address names a
// page of this server). Through a share link that link is itself drawn by the
// sharing rule, its words withheld when that page is private; an embed of
// this page must not say them instead. What is a paragraph, and what is a
// link in it, is read off the RENDERER's own HTML (render: ui.MarkdownHTML),
// so words are here only where that page itself shows them unlinked.
func EmbedLine(blocks []Block, render func(string) string, isPage func(addr string) bool) string {
	for _, b := range blocks {
		switch b.Type {
		case BlockCallout:
			if b.Title != "" {
				return embedCut(b.Title)
			}
		case BlockMarkdown:
		default:
			continue
		}
		if s := firstWords(b.Text, render, isPage); s != "" {
			return s
		}
	}
	return ""
}

func firstWords(text string, render func(string) string, isPage func(string) bool) string {
	// The images a page draws are not words (markdownWithAssets).
	text = markdownAssetImage.ReplaceAllString(text, "")
	text = markdownDataImage.ReplaceAllString(text, "")
next:
	for _, m := range renderedWords.FindAllStringSubmatch(render(text), -1) {
		words := m[1] + m[2]
		for _, a := range pageAnchor.FindAllStringSubmatch(words, -1) {
			if isPage(html.UnescapeString(a[1])) {
				continue next
			}
		}
		words = renderedTag.ReplaceAllString(strings.ReplaceAll(words, "<br>", " "), "")
		if words = embedCut(html.UnescapeString(words)); words != "" && !strings.HasPrefix(words, "![") {
			return words
		}
	}
	return ""
}

func embedCut(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > MaxEmbedLineRunes {
		s = strings.TrimSpace(string(r[:MaxEmbedLineRunes-1])) + "…"
	}
	return s
}

// EmbedImage is the first picture a page shows — in markdown, a callout, a
// section, a gallery or an <img> an html block does not hide (shownImages) —
// as one of its assets (types is each one's type; a video is no picture) or as
// the base64 of one inline. An embed's picture and a link preview's are both
// this.
// Both "" for none: a picture on another host is never fetched.
func EmbedImage(blocks []Block, types map[string]string) (asset, data string) {
	inText := func(s string) bool {
		s = mdCode.ReplaceAllString(s, "")
		at := len(s) + 1
		for _, m := range markdownAssetImage.FindAllStringSubmatchIndex(s, -1) {
			if id := s[m[4]:m[5]]; IsImage(types[id]) {
				at, asset = m[0], id
				break
			}
		}
		for _, m := range markdownDataImage.FindAllStringSubmatchIndex(s, -1) {
			if m[0] > at {
				break
			}
			if b64 := s[m[6]:m[7]]; dataImageDecodes(b64) {
				asset, data = "", b64
				break
			}
		}
		return asset != "" || data != ""
	}
	for _, b := range blocks {
		switch b.Type {
		case BlockMarkdown, BlockCallout:
			if inText(b.Text) {
				return asset, data
			}
		case BlockSections:
			for _, it := range b.Items {
				if inText(it.Text) {
					return asset, data
				}
			}
		case BlockGallery:
			for _, it := range b.Items {
				if id := strings.TrimPrefix(it.Asset, AssetScheme); IsImage(types[id]) {
					return id, ""
				}
			}
		case BlockHTML:
			shownImages(b.HTML, func(src string) bool {
				if galleryAssetPattern.MatchString(src) && IsImage(types[strings.TrimPrefix(src, AssetScheme)]) {
					asset = strings.TrimPrefix(src, AssetScheme)
				} else if m := htmlInlineImage.FindStringSubmatch(src); m != nil && dataImageDecodes(m[1]) {
					data = m[1]
				}
				return asset == "" && data == ""
			})
			if asset != "" || data != "" {
				return asset, data
			}
		}
	}
	return "", ""
}

// PageRefs is every page the blocks' page blocks name, each once.
func PageRefs(blocks []Block) []int64 {
	var out []int64
	seen := map[int64]bool{}
	for _, b := range blocks {
		if b.Type == BlockPage && !seen[b.Page] {
			seen[b.Page] = true
			out = append(out, b.Page)
		}
	}
	return out
}

func validatePageBlock(b *Block) error {
	b.Size = strings.TrimSpace(b.Size)
	if b.Page <= 0 {
		return invalid("a page block needs page: the page_id of another page")
	}
	switch b.Size {
	case "", EmbedSmall, EmbedMedium, EmbedLarge:
	default:
		return invalid("size %q is not small, medium or large", b.Size)
	}
	return nil
}
