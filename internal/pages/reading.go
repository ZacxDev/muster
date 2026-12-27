package pages

import (
	"crypto/sha256"
	"encoding/base64"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// WHAT A LARGE EMBED SHOWS OF THE OTHER PAGE (docs/pages.md "A large one").
// A Reading is a version's blocks as words and pictures to read: made once a
// version (MakeReading), kept by the server, and drawn into each document
// (embedPass.drawReading), where the links to other pages in it are decided
// for whoever is looking.
//
// 🔴 IT HOLDS NOTHING THAT RUNS OR ANSWERS. No script, form, control or
// data-muster-* attribute of the page's: the SDK of the page around it finds
// its components by those, so an embedded question can be sent by nobody. An
// html block gives its words and pictures (htmlWords), never its markup.
//
// 🔴 IT IS THE SAME FOR EVERY VIEWER, so nothing in it is decided: a link to
// another page is still the renderer's anchor, a page block a pageMark, and
// both are answered when it is drawn. What cannot be answered there — a
// card's address, the words of a link inside an html block — is left out
// here when it names a page.
//
// 🔴 IT IS CUT AS HTML, NEVER AS MARKDOWN (cutHTML): half of
// [words](/pages/7/view) is not a link, and its words would be shown to
// someone the whole link hides them from.
// ---------------------------------------------------------------------------

const (
	// MaxReadingBytes bounds a Reading's HTML, its pictures aside.
	MaxReadingBytes = 128 << 10
	// MaxReadingPictures is how many of its pictures are drawn.
	MaxReadingPictures = 8
)

// Reading is one version, to be read inside another page.
type Reading struct {
	// HTML is muster's own markup, every author character escaped. In it a
	// picture is <img src="asset:<id>" alt="…"> and a page block a pageMark.
	HTML string
	// Pictures are the ones to draw, in order.
	Pictures []ReadingPicture
	// Cut: there is more of the page than HTML holds.
	Cut bool
	// Script: the version has an html block. Fleet, Chat: HTML uses those
	// blocks' styles.
	Script, Fleet, Chat bool
}

// ReadingPicture is one picture of a Reading: an asset of its page, or one
// written inline, whose ID is made from its bytes.
type ReadingPicture struct {
	ID, ContentType string
	Size            int64
	// Small: it is drawn in a gallery's grid.
	Small bool
	// Inline: it is not an asset. Data is its base64, held only until the
	// picture is made (Reading.Forget).
	Inline bool
	Data   string
}

// Forget lets go of the inline pictures' bytes.
func (r *Reading) Forget() {
	for i := range r.Pictures {
		r.Pictures[i].Data = ""
	}
}

// EmbedPicture is a picture made for a large embed: a data: URI and its size
// in pixels (0 when not known).
type EmbedPicture struct {
	URI           string
	Width, Height int
}

const (
	readUse   = "Open the page to use this"
	readSee   = "Open the page to see all of this part"
	readPlay  = "Open the page to play this"
	readImage = "Open the page to see this picture"
	readRest  = "This is the first part. Open the page to read the rest."
)

func readNote(words string) string { return `<p class="mp-read-note">` + words + `</p>` }

// readPlace stands for a picture or a video that is not drawn, with the words
// its author gave it (alt, escaped already).
func readPlace(alt, words string) string {
	if alt != "" {
		alt = `<span>` + alt + `</span> `
	}
	return `<span class="mp-read-off">` + alt + `<span>` + words + `</span></span>`
}

func pageMark(id int64) string {
	return `<mp-page data-id="` + strconv.FormatInt(id, 10) + `"></mp-page>`
}

// These read muster's own markup, in which every "<" and quote is the
// renderer's: no author can write one.
var (
	pageMarkAt   = regexp.MustCompile(`<mp-page data-id="([0-9]+)"></mp-page>`)
	readImageAt  = regexp.MustCompile(`<img src="asset:([A-Za-z0-9_-]{22})" alt="([^"]*)">`)
	readMediaAt  = regexp.MustCompile(`<(?:video|audio) src="asset:[^"]*"[^>]* aria-label="([^"]*)"></(?:video|audio)>`)
	readTimeAt   = regexp.MustCompile(`<time datetime="([^"]*)">[^<]*</time>`)
	readHeading  = regexp.MustCompile(`<(/?)h([1-6])([ >])`)
	anyHeadingAt = regexp.MustCompile(`(?i)<h([1-6])[\s>]`)
)

// reader makes a Reading.
type reader struct {
	o      RenderOptions
	isPage func(string) bool
	types  map[string]string
	inline map[string]string
	small  map[string]bool
	drawn  int // pictures written so far
	spent  int // bytes of markdown rendered so far
	cut    bool
}

// MakeReading is blocks to be read. types is each of the version's assets'
// type, sizes its size; render the markdown renderer (ui.MarkdownHTML);
// isPage reports whether an address names a page of this server.
func MakeReading(blocks []Block, assets []Asset, render func(string) string, isPage func(string) bool) *Reading {
	r := &reader{isPage: isPage, types: map[string]string{}, inline: map[string]string{}, small: map[string]bool{}}
	sizes := map[string]int64{}
	for _, a := range assets {
		r.types[a.PublicID], sizes[a.PublicID] = a.ContentType, a.Size
	}
	r.o.Assets = append(r.o.Assets, assets...)
	r.o.Markdown = func(s string) string {
		// Past the limit nothing is rendered: what is over is cut anyway.
		if r.spent > MaxReadingBytes {
			r.cut = true
			return ""
		}
		out := render(s)
		r.spent += len(out)
		return out
	}
	out := &Reading{Script: HasHTML(blocks)}
	langs := ChatVariants(blocks)
	var b strings.Builder
	for _, blk := range blocks {
		if b.Len() > MaxReadingBytes {
			r.cut = true
			break
		}
		s := r.block(blk, langs)
		r.drawn += strings.Count(s, `<img src="`+AssetScheme)
		b.WriteString(s + "\n")
		out.Fleet = out.Fleet || HasFleet([]Block{blk})
		out.Chat = out.Chat || blk.Type == BlockChat
	}
	var over bool
	out.HTML, over = cutHTML(b.String(), MaxReadingBytes)
	out.Cut = r.cut || over
	seen := map[string]bool{}
	for _, m := range readImageAt.FindAllStringSubmatch(out.HTML, -1) {
		id := m[1]
		if seen[id] || len(out.Pictures) >= MaxReadingPictures {
			continue
		}
		seen[id] = true
		p := ReadingPicture{ID: id, ContentType: r.types[id], Size: sizes[id], Small: r.small[id]}
		if d, ok := r.inline[id]; ok {
			p.Inline, p.Data = true, strings.Clone(d)
		}
		out.Pictures = append(out.Pictures, p)
	}
	return out
}

// inlined is the id an inline picture (its data: address and that one's
// base64) has here: the shape of an asset's, made of its bytes.
func (r *reader) inlined(uri, b64 string) string {
	contentType, _, _ := strings.Cut(strings.ToLower(uri[len("data:"):min(len(uri), 40)]), ";")
	sum := sha256.Sum256([]byte(b64))
	id := base64.RawURLEncoding.EncodeToString(sum[:])[:assetIDLen]
	if _, ok := r.inline[id]; !ok {
		r.inline[id], r.types[id] = b64, contentType
		r.o.Assets = append(r.o.Assets, Asset{PublicID: id, ContentType: contentType})
	}
	return id
}

// byReference is markdown with each inline picture named as an asset is.
func (r *reader) byReference(text string) string {
	return markdownDataImage.ReplaceAllStringFunc(text, func(m string) string {
		sub := markdownDataImage.FindStringSubmatch(m)
		if !dataImageDecodes(sub[3]) {
			return m
		}
		return `![` + sub[1] + `](` + AssetScheme + r.inlined(sub[2], sub[3]) + `)`
	})
}

// markdown is text as the page draws it, its pictures by reference and its
// video a place.
func (r *reader) markdown(text string) string {
	text = r.byReference(text)
	return r.media(markdownWithAssets(text, r.o))
}

func (r *reader) media(out string) string {
	return readMediaAt.ReplaceAllStringFunc(out, func(m string) string {
		return readPlace(readMediaAt.FindStringSubmatch(m)[1], readPlay)
	})
}

func (r *reader) prose(text string) string {
	return `<div class="mp-markdown">` + r.markdown(text) + `</div>`
}

func label(s string) string {
	if s == "" {
		return ""
	}
	return `<p class="mp-label">` + html.EscapeString(s) + `</p>`
}

// ask is a block a viewer answers: its words, what it offers, and the line.
func ask(name string, offers []string) string {
	var b strings.Builder
	b.WriteString(`<div class="mp-block mp-read-ask">` + label(name))
	if len(offers) > 0 {
		b.WriteString(`<ul>`)
		for _, s := range offers {
			b.WriteString(`<li>` + html.EscapeString(s) + `</li>`)
		}
		b.WriteString(`</ul>`)
	}
	b.WriteString(readNote(readUse) + `</div>`)
	return b.String()
}

func (r *reader) card(c SessionCard) SessionCard {
	if c.URL != "" && r.isPage(c.URL) {
		c.URL = ""
	}
	return c
}

func (r *reader) block(b Block, langs []string) string {
	switch b.Type {
	case BlockMarkdown:
		return `<div class="mp-block mp-markdown">` + r.markdown(b.Text) + `</div>`
	case BlockCallout:
		b.Text = r.byReference(b.Text)
		return r.media(renderCallout(b, r.o))
	case BlockSections:
		items := make([]GalleryItem, len(b.Items))
		for i, it := range b.Items {
			it.Text = r.byReference(it.Text)
			items[i] = it
		}
		b.Items = items
		return r.media(renderSections(b, r.o))
	case BlockStats:
		return renderStats(b)
	case BlockSession:
		c := r.card(*b.Session)
		b.Session = &c
		return renderSessionBlock(b, r.o)
	case BlockFleet:
		cards := make([]SessionCard, len(b.Sessions))
		for i, c := range b.Sessions {
			cards[i] = r.card(c)
		}
		b.Sessions = cards
		return renderFleet(b, r.o)
	case BlockOfficers:
		cards := append([]OfficerCard(nil), b.Officers...)
		for i := range cards {
			if cards[i].URL != "" && r.isPage(cards[i].URL) {
				cards[i].URL = ""
			}
		}
		b.Officers = cards
		return renderOfficers(b)
	case BlockPage:
		return pageMark(b.Page)
	case BlockQuestion, BlockUpload, BlockApproval:
		return ask(b.Label, nil)
	case BlockChoice:
		return ask(b.Label, b.Options)
	case BlockForm:
		names := make([]string, len(b.Fields))
		for i, f := range b.Fields {
			names[i] = f.Label
			if names[i] == "" {
				names[i] = f.Name
			}
		}
		return ask(b.Label, names)
	case BlockGallery:
		return r.gallery(b)
	case BlockReview:
		return r.review(b)
	case BlockChat:
		return r.chat(b, langs)
	case BlockHTML:
		return `<div class="mp-block mp-markdown">` + r.htmlWords(b.HTML) + `</div>` + readNote(readSee)
	}
	return readNote(readSee)
}

// gallery is a gallery's pictures and their captions, as many as there is room
// for.
func (r *reader) gallery(b Block) string {
	esc := html.EscapeString
	n := min(len(b.Items), max(0, MaxReadingPictures-r.drawn))
	var out strings.Builder
	out.WriteString(`<div class="mp-block mp-read-gallery">` + label(b.Label))
	group, open := "", false
	for i, it := range b.Items[:n] {
		if !open || it.Group != group {
			if open {
				out.WriteString(`</ul>`)
			}
			if it.Group != "" {
				out.WriteString(`<h3 class="mp-gallery-group">` + esc(it.Group) + `</h3>`)
			}
			out.WriteString(`<ul class="mp-read-pics" role="list">`)
			group, open = it.Group, true
		}
		id, alt := strings.TrimPrefix(it.Asset, AssetScheme), it.Caption
		if alt == "" {
			alt = "Image " + strconv.Itoa(i+1) + " of " + strconv.Itoa(len(b.Items))
		}
		r.small[id] = true
		out.WriteString(`<li><img src="` + AssetScheme + esc(id) + `" alt="` + esc(alt) + `">`)
		if it.Caption != "" {
			out.WriteString(`<p class="mp-gallery-cap">` + esc(it.Caption) + `</p>`)
		}
		out.WriteString(`</li>`)
	}
	if open {
		out.WriteString(`</ul>`)
	}
	if n < len(b.Items) {
		out.WriteString(readNote("Open the page to see all " + strconv.Itoa(len(b.Items)) + " pictures"))
	}
	if b.Pick != nil {
		out.WriteString(readNote(readUse))
	}
	out.WriteString(`</div>`)
	return out.String()
}

// review is a review's items, each folded under its title as a section is, in
// the first of its variants (the one the page itself opens with).
func (r *reader) review(b Block) string {
	esc := html.EscapeString
	var out strings.Builder
	out.WriteString(`<div class="mp-block">` + label(b.Label))
	group, open := "", false
	for _, it := range b.Items {
		if !open || it.Group != group {
			if open {
				out.WriteString(`</div>`)
			}
			if it.Group != "" {
				out.WriteString(`<h3 class="mp-gallery-group">` + esc(it.Group) + `</h3>`)
			}
			out.WriteString(`<div class="mp-sections">`)
			group, open = it.Group, true
		}
		out.WriteString(`<details class="mp-section"><summary>` + esc(it.Title) + `</summary><div class="mp-section-body">`)
		if it.Body != nil {
			text := it.Body.Text
			if it.Body.Variants != nil && len(b.Variants) > 0 {
				text = it.Body.For(b.Variants[0])
			}
			out.WriteString(r.prose(text))
		}
		if it.Meta != "" {
			out.WriteString(r.prose(it.Meta))
		}
		out.WriteString(`</div></details>`)
	}
	if open {
		out.WriteString(`</div>`)
	}
	out.WriteString(readNote(readUse) + `</div>`)
	return out.String()
}

// chat is a conversation, in the language the page itself opens with.
func (r *reader) chat(b Block, langs []string) string {
	in := func(text string, variants map[string]string) string {
		if len(langs) > 0 && variants[langs[0]] != "" {
			return variants[langs[0]]
		}
		return text
	}
	var out strings.Builder
	out.WriteString(`<div class="mp-block mp-chat">` + label(b.Label))
	if b.Header != "" {
		out.WriteString(`<details class="mp-chat-header"><summary>What we know</summary>` + r.prose(b.Header) + `</details>`)
	}
	msgs := make([]ChatMessage, len(b.Messages))
	for i, m := range b.Messages {
		m.Text, m.Variants = in(m.Text, m.Variants), nil
		msgs[i] = m
	}
	b.Messages = msgs
	if d := b.Draft; d != nil {
		b.Draft = &ChatDraft{Text: in(d.Text, d.Variants)}
	}
	out.WriteString(chatLog(b, nil, false) + readNote(readUse) + `</div>`)
	return out.String()
}

// htmlSilent is the elements of an html block whose words are not the page's:
// code, drawings, controls and what is loaded from elsewhere.
var htmlSilent = map[string]bool{"script": true, "style": true, "textarea": true, "title": true, "svg": true, "math": true, "button": true,
	"select": true, "datalist": true, "iframe": true, "object": true, "canvas": true, "video": true, "audio": true, "noembed": true, "noframes": true,
	"dialog": true, "xmp": true}

// htmlInline is the elements that do not end a line.
var htmlInline = map[string]bool{"a": true, "abbr": true, "b": true, "bdi": true, "bdo": true, "cite": true, "code": true, "data": true, "del": true,
	"dfn": true, "em": true, "font": true, "i": true, "ins": true, "kbd": true, "label": true, "mark": true, "q": true, "s": true, "samp": true, "small": true,
	"span": true, "strong": true, "sub": true, "sup": true, "time": true, "u": true, "var": true, "wbr": true}

// htmlWords is the words and pictures an html block shows (walkShown: what it
// hides by its own markup is not), as paragraphs, headings and lists of
// muster's own (wordsWriter).
//
// 🔴 THE WORDS OF A LINK TO ANOTHER PAGE ARE "another page": the page itself
// shows them, but whether this reader may see them is not decided here. A link
// left open withholds everything up to the next one. So are those of any
// relative address, which may be a page's (relativeAddress).
func (r *reader) htmlWords(block string) string {
	var w wordsWriter
	withheld := false
	walkShown(block, htmlSilent, func(t shownPart) bool {
		heading := len(t.name) == 2 && t.name[0] == 'h' && t.name[1] >= '1' && t.name[1] <= '6'
		switch {
		case t.name == "":
			if !withheld {
				w.line.WriteString(t.text)
			}
		case t.name == "a":
			withheld = !t.end && (relativeAddress(t.href) || r.isPage(t.href))
			if withheld {
				w.line.WriteString("another page")
			}
		case t.name == "td" || t.name == "th":
			if t.end {
				w.line.WriteString(" · ")
			}
		case t.name == "img":
			id := ""
			if galleryAssetPattern.MatchString(t.src) && IsImage(r.types[strings.TrimPrefix(t.src, AssetScheme)]) {
				id = strings.TrimPrefix(t.src, AssetScheme)
			} else if m := htmlInlineImage.FindStringSubmatch(t.src); m != nil && dataImageDecodes(m[1]) {
				id = r.inlined(t.src, m[1])
			}
			if id != "" && !withheld {
				w.flush()
				w.put(paraOpen+`<img src="`+AssetScheme+id+`" alt="`+html.EscapeString(cutRunes(t.alt, 200))+`"></p>`, false)
			}
		case htmlInline[t.name]:
		case heading:
			w.flush()
			w.heading = ""
			if !t.end {
				w.heading = t.name
			}
		case w.heading != "":
			w.line.WriteString(" ") // a heading is one line until its own end
		case t.name == "ul" || t.name == "ol":
			w.flush()
			if t.end {
				w.endList(t.name)
			} else {
				w.startList(t.name, t.start)
			}
		case t.name == "li":
			w.flush()
			w.endItem()
			if !t.end {
				w.startItem()
			}
		default:
			w.flush()
		}
		return w.out.Len()+w.line.Len() <= MaxReadingBytes
	})
	w.flush()
	for len(w.lists) > 0 {
		w.endList(w.lists[len(w.lists)-1].tag)
	}
	return w.out.String()
}

// relativeAddress reports whether a browser would read href as relative to the
// page it is in, which muster cannot: neither a whole address, nor a path from
// this server's root, nor a #part. "" is no address.
func relativeAddress(href string) bool {
	h := strings.Map(func(c rune) rune {
		switch {
		case c <= ' ':
			return -1
		case c == '\\':
			return '/'
		}
		return c
	}, href)
	if h == "" || h[0] == '#' || h[0] == '/' {
		return false
	}
	scheme, rest, ok := strings.Cut(h, ":")
	if !ok || strings.ContainsAny(scheme, "/?#") {
		return true
	}
	if scheme = strings.ToLower(scheme); scheme == "http" || scheme == "https" {
		return !strings.HasPrefix(rest, "//") // https:a/b is relative too
	}
	return false
}

// maxWordsLists is how deep lists are kept in one another.
const maxWordsLists = 16

// wordsWriter writes an html block's words a line at a time.
type wordsWriter struct {
	out, line strings.Builder
	// heading is the open heading's element, "" for none.
	heading string
	lists   []wordsList
	deeper  int // lists open past maxWordsLists, drawn as part of the last
}

// wordsList is an open list. Its tag, and its item's, are written with the
// first thing in them.
type wordsList struct {
	tag, start                   string
	item                         bool // an item is open
	implied                      bool // its items stand in no list
	written, itemWritten, inText bool // inText: the item ends in a line of text
}

// flush writes the line read so far.
func (w *wordsWriter) flush() {
	words := html.EscapeString(strings.Trim(strings.Join(strings.Fields(w.line.String()), " "), " ·"))
	w.line.Reset()
	switch {
	case words == "":
	case w.heading != "":
		w.put(`<`+w.heading+`>`+words+`</`+w.heading+`>`, false)
	default:
		w.put(words, true)
	}
}

// put writes s, a line of text or an element, in the open item if there is
// one.
func (w *wordsWriter) put(s string, text bool) {
	if n := len(w.lists); n > 0 && !w.lists[n-1].item && w.lists[n-1].implied {
		w.endList(w.lists[n-1].tag)
	}
	if len(w.lists) == 0 {
		if text {
			s = paraOpen + s + `</p>`
		}
		w.out.WriteString(s)
		return
	}
	for i := range w.lists {
		l := &w.lists[i]
		if !l.written {
			class := "list-disc"
			if l.tag == "ol" {
				class = "list-decimal"
			}
			w.out.WriteString(`<` + l.tag + ` class="my-1 ` + class + ` space-y-0.5 pl-5"` + l.start + `>`)
			l.written = true
		}
		if !l.itemWritten {
			w.out.WriteString(`<li>`)
			l.item, l.itemWritten = true, true
		}
		if i < len(w.lists)-1 {
			l.inText = false
			continue
		}
		if text && l.inText {
			w.out.WriteString(`<br>`)
		}
		l.inText = text
	}
	w.out.WriteString(s)
}

func (w *wordsWriter) startList(tag, start string) {
	if len(w.lists) >= maxWordsLists {
		w.deeper++
		return
	}
	l := wordsList{tag: tag}
	if n, err := strconv.Atoi(start); err == nil && tag == "ol" && n >= 0 && n < 1e6 {
		l.start = ` start="` + strconv.Itoa(n) + `"`
	}
	w.lists = append(w.lists, l)
}

// endList ends the innermost list named tag and those left open in it; none
// when there is no such list.
func (w *wordsWriter) endList(tag string) {
	if w.deeper > 0 {
		w.deeper--
		return
	}
	at := len(w.lists) - 1
	for at >= 0 && w.lists[at].tag != tag {
		at--
	}
	for at >= 0 && len(w.lists) > at {
		w.endItem()
		if w.lists[len(w.lists)-1].written {
			w.out.WriteString(`</` + w.lists[len(w.lists)-1].tag + `>`)
		}
		w.lists = w.lists[:len(w.lists)-1]
	}
}

func (w *wordsWriter) startItem() {
	if len(w.lists) == 0 {
		w.lists = append(w.lists, wordsList{tag: "ul", implied: true})
	}
	w.lists[len(w.lists)-1].item = true
}

func (w *wordsWriter) endItem() {
	if len(w.lists) == 0 {
		return
	}
	l := &w.lists[len(w.lists)-1]
	if l.itemWritten {
		w.out.WriteString(`</li>`)
	}
	l.item, l.itemWritten, l.inText = false, false, false
}

// cutAfter is the elements a Reading may be cut after.
var cutAfter = map[string]bool{"p": true, "li": true, "ul": true, "ol": true, "tr": true, "table": true, "section": true, "details": true, "div": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "pre": true, "blockquote": true, "article": true, "dl": true, "mp-page": true}

// cutHTML is s, muster's own markup, cut to at most limit bytes after a whole
// element or line (a line of code included), what is open there closed; and
// whether it was cut. Where that would leave less than half of what fits — one
// paragraph longer than the limit — it is cut at a space instead, never one in
// a link. "" when there is not even that.
func cutHTML(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	type tag struct {
		name string
		up   int // the closing tags of it and all it is in, in bytes
	}
	type place struct {
		at   int
		open []tag
	}
	var open []tag
	var whole, space place
	cut := func(p *place, at int) { p.at, p.open = at, append(p.open[:0], open...) }
	up := func() int {
		if len(open) == 0 {
			return 0
		}
		return open[len(open)-1].up
	}
	within := func(name string) bool {
		return slices.ContainsFunc(open, func(t tag) bool { return t.name == name })
	}
	for i := 0; i < limit; {
		k := strings.IndexByte(s[i:], '<')
		if k < 0 {
			k = len(s) - i
		}
		if room := min(i+k, limit-up()); room > i {
			if at := strings.LastIndexByte(s[i:room], '\n'); at > 0 && within("pre") {
				cut(&whole, i+at)
			}
			if at := strings.LastIndexByte(s[i:room], ' '); at > 0 && !within("a") {
				cut(&space, i+at)
			}
		}
		if i += k + 1; i > len(s) {
			break
		}
		end := strings.IndexByte(s[i:], '>')
		if end < 0 {
			break
		}
		t := s[i : i+end]
		i += end + 1
		name, _, _ := strings.Cut(t, " ")
		if !strings.HasPrefix(t, "/") {
			if name == "br" && len(open) > 0 && i+up() <= limit {
				cut(&whole, i-len("<br>")) // between two lines
			}
			if !strings.HasSuffix(t, "/") && !htmlVoid[name] {
				open = append(open, tag{name, up() + len(name) + 3})
			}
			continue
		}
		if len(open) > 0 {
			open = open[:len(open)-1]
		}
		if cutAfter[name[1:]] && i+up() <= limit {
			cut(&whole, i)
		}
	}
	p := whole
	if p.at < limit/2 && space.at > p.at {
		p = space
	}
	var b strings.Builder
	b.WriteString(s[:p.at])
	for k := len(p.open) - 1; k >= 0; k-- {
		b.WriteString(`</` + p.open[k].name + `>`)
	}
	return b.String(), true
}

// readingTimes is out with each time told as when does.
func readingTimes(out string, when func(time.Time) string) string {
	if when == nil {
		return out
	}
	return readTimeAt.ReplaceAllStringFunc(out, func(m string) string {
		s := readTimeAt.FindStringSubmatch(m)[1]
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return m
		}
		return `<time datetime="` + s + `">` + html.EscapeString(when(t)) + `</time>`
	})
}

// headingsUnder is out with its headings moved to stand under one of level
// base: the highest of them just below it, the rest as far apart as they were
// (h6 at most).
func headingsUnder(out string, base int) string {
	top := 7
	for _, m := range readHeading.FindAllStringSubmatch(out, -1) {
		top = min(top, int(m[2][0]-'0'))
	}
	return readHeading.ReplaceAllStringFunc(out, func(m string) string {
		s := readHeading.FindStringSubmatch(m)
		return `<` + s[1] + `h` + strconv.Itoa(min(6, base+1+int(s[2][0]-'0')-top)) + s[3]
	})
}

// headingBefore is the level of the last heading in out, or before.
func headingBefore(out string, before int) int {
	if m := anyHeadingAt.FindAllStringSubmatch(out, -1); len(m) > 0 {
		return int(m[len(m)-1][1][0] - '0')
	}
	return before
}
