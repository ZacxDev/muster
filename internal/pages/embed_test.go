package pages_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// EMBEDS OF OTHER PAGES, AS THEY ARE DRAWN (embed.go), through the renderer
// the server wires in. Who may see what is internal/api's (page_embeds.go).
// Every title is invented.

const (
	embedPixel = "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"
	anchorTail = `" target="_blank" rel="noopener" class="text-accent underline decoration-accent/40 underline-offset-2 hover:text-fg">`
	lock       = `<svg class="mp-embed-lock" viewBox="0 0 16 16" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="7" width="10" height="6.5" rx="1.5"/><path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2"/></svg>`
	// planChip and planCard are page 12, "Plan", small in a line and medium.
	planChip = `<a class="mp-embed-chip" href="/pages/12/view" target="_blank" rel="noopener"><img src="` + embedPixel + `" alt="" width="20" height="20"><span class="mp-embed-title" dir="auto">Plan</span></a>`
	planBody = `<div class="mp-embed-body"><a class="mp-embed-link" href="/pages/12/view" target="_blank" rel="noopener"><span class="mp-embed-title" dir="auto">Plan</span></a><p class="mp-embed-sum" dir="auto">What we ship</p>`
	planCard = `<div class="mp-embed mp-embed-medium"><img class="mp-embed-img" src="` + embedPixel + `" alt="" width="160" height="120">` + planBody + `<p class="mp-embed-meta">Updated 5 min ago</p></div></div>`
)

var testPageAddr = regexp.MustCompile(`^/pages/(\d+)/view$`)

// embedsOf answers for the pages in known; every other id is missing.
func embedsOf(shared bool, known map[int64]pages.Embed) *pages.Embeds {
	return &pages.Embeds{Shared: shared,
		Ref: func(a string) (pages.PageRef, bool) {
			m := testPageAddr.FindStringSubmatch(a)
			if m == nil || m[1] == "1" { // page 1 is the one drawn
				return pages.PageRef{}, false
			}
			id, _ := strconv.ParseInt(m[1], 10, 64)
			return pages.PageRef{ID: id}, true
		},
		Resolve: func(asks []pages.EmbedAsk) map[pages.PageRef]pages.Embed {
			out := map[pages.PageRef]pages.Embed{}
			for _, a := range asks {
				if e, ok := known[a.Ref.ID]; ok {
					out[a.Ref] = e
				}
			}
			return out
		}}
}

func plan() pages.Embed {
	return pages.Embed{Kind: pages.EmbedFull, Href: "/pages/12/view", Title: "Plan", Summary: "What we ship", Updated: time.Unix(1, 0), Card: embedPixel, Icon: embedPixel}
}

func drawEmbeds(t *testing.T, e *pages.Embeds, blocks ...pages.Block) string {
	t.Helper()
	return blocksOf(t, pages.Content(pages.Version{Title: "x", Blocks: blocks},
		pages.RenderOptions{Markdown: ui.MarkdownHTML, Embeds: e, When: func(time.Time) string { return "5 min ago" }}))
}

func md(text string) pages.Block { return pages.Block{Type: pages.BlockMarkdown, Text: text} }

// TestALinkIsSmallInASentenceAndMediumOnItsOwnLine pins each placement whole,
// through the real renderer: so it also holds that a link is found in the
// HTML ui.MarkdownHTML writes.
func TestALinkIsSmallInASentenceAndMediumOnItsOwnLine(t *testing.T) {
	const link = "[the plan](/pages/12/view)"
	plain := func(id, words string) string { return `<a href="/pages/` + id + `/view` + anchorTail + words + `</a>` }
	for name, c := range map[string]struct{ in, want string }{
		"in a sentence":            {"See " + link + ", it is short.", `<p class="my-1">See ` + planChip + `, it is short.</p>`},
		"alone":                    {link, planCard},
		"alone, bold":              {"**" + link + "**", planCard},
		"a line of a paragraph":    {"Before\n" + link + "\nafter", `<p class="my-1">Before</p>` + planCard + `<p class="my-1">after</p>`},
		"two lines":                {link + "\n" + link, planCard + planCard},
		"with a full stop":         {link + ".", `<p class="my-1">` + planChip + `.</p>`},
		"inside emphasis of lines": {"**a\n" + link + "\nb**", `<p class="my-1"><strong>a<br>` + planChip + `<br>b</strong></p>`},
		"a list item":              {"- " + link, `<ul class="my-1 list-disc space-y-0.5 pl-5"><li>` + planChip + `</li></ul>`},
		"a heading":                {"## " + link, `<h2>` + planChip + `</h2>`},
		"itself":                   {"[me](/pages/1/view)", `<p class="my-1">` + plain("1", "me") + `</p>`},
		"missing":                  {"a\n[gone](/pages/99/view)\nb", `<p class="my-1">a<br>` + plain("99", "gone") + `<br>b</p>`},
		"another site":             {"[x](https://example.com/pages/12/view)", `<p class="my-1"><a href="https://example.com/pages/12/view` + anchorTail + `x</a></p>`},
		"inline code":              {"`" + link + "`", `<p class="my-1"><code class="rounded bg-bg/60 px-1 py-0.5 font-mono text-[0.85em]">` + link + `</code></p>`},
	} {
		got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: plan()}), md(c.in))
		if want := `<section class="mp-block mp-markdown">` + c.want + "</section>\n"; got != want {
			t.Errorf("%s:\n got  %s\n want %s", name, got, want)
		}
	}
	if got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: plan()}), md("```\n"+link+"\n```")); strings.Contains(got, "mp-embed") || !strings.Contains(got, link) {
		t.Errorf("a fenced link: %s", got)
	}
	// Every other kind of markdown a page has is drawn the same way.
	for name, b := range map[string]pages.Block{
		"callout":  {Type: pages.BlockCallout, Tone: "info", Text: link},
		"sections": {Type: pages.BlockSections, Items: []pages.GalleryItem{{Title: "T", Text: link}}},
		"review":   {Type: pages.BlockReview, ID: "r", Items: []pages.GalleryItem{{ID: "a", Title: "A", Body: &pages.ReviewBody{Text: link}}}},
		"chat":     {Type: pages.BlockChat, ID: "c", Header: link, Messages: []pages.ChatMessage{{From: "us", Text: "hi"}}},
	} {
		if got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: plan()}), b); !strings.Contains(got, planCard) {
			t.Errorf("a %s's link is not a card: %s", name, got)
		}
	}
}

// TestThePageBlock: each size, each answer; the id is in none of a share
// link's boxes.
func TestThePageBlock(t *testing.T) {
	block := func(size string) pages.Block { return pages.Block{Type: pages.BlockPage, Page: 12, Size: size} }
	row := `<section class="mp-block mp-embed mp-embed-small"><img class="mp-embed-img" src="` + embedPixel + `" alt="" width="44" height="44">` + planBody + `</div></section>` + "\n"
	medium := `<section class="mp-block ` + strings.TrimSuffix(strings.TrimPrefix(planCard, `<div class="`), "</div>") + "</section>\n"
	off := func(size, inner string) string {
		return `<section class="mp-block mp-embed mp-embed-` + size + ` mp-embed-off">` + inner + "</section>\n"
	}
	open := `<p class="mp-block mp-embed-open"><a href="/pages/12/view" target="_blank" rel="noopener">Open page</a></p>` + "\n"
	for name, c := range map[string]struct {
		shared bool
		size   string
		e      pages.Embed
		want   string
	}{
		"medium by default":    {false, "", plan(), medium},
		"small":                {false, "small", plan(), row},
		"private":              {true, "small", pages.Embed{Kind: pages.EmbedPrivate}, off("small", lock+"<span>Private page</span>")},
		"gone":                 {false, "", pages.Embed{Kind: pages.EmbedGone}, off("medium", "<span>This page is no longer available</span>")},
		"withheld":             {false, "", pages.Embed{}, open},
		"withheld, share link": {true, "", pages.Embed{}, off("medium", lock+"<span>Private page</span>")},
	} {
		if got := drawEmbeds(t, embedsOf(c.shared, map[int64]pages.Embed{12: c.e}), block(c.size)); got != c.want {
			t.Errorf("%s:\n got  %s\n want %s", name, got, c.want)
		}
	}
	// Nobody to answer (no Embeds): nothing of the page, id included.
	if got := drawEmbeds(t, nil, block("")); strings.Contains(got, "12") || !strings.Contains(got, "Private page") {
		t.Errorf("without answers: %s", got)
	}
}

// TestTheOwnersNoteIsInWords: an embed people with the link cannot see says so.
func TestTheOwnersNoteIsInWords(t *testing.T) {
	e := plan()
	e.NotShared = true
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), md("[a](/pages/12/view)\n\nin [a](/pages/12/view) line"))
	if n := strings.Count(got, `>People with the link can’t see this</span>`); n != 2 {
		t.Errorf("the note is drawn %d times, want on the card and in the line: %s", n, got)
	}
}

// TestAShareLinksUnansweredLinkIsPrivate: through a share link, a page nobody
// answered for — and one past the limits — leaves neither its author's words
// nor its address, whatever the words are.
func TestAShareLinksUnansweredLinkIsPrivate(t *testing.T) {
	var b strings.Builder
	for i := range 300 {
		fmt.Fprintf(&b, "- the [zanzibar %d](/pages/%d/view) deal\n", i, 7000+i)
	}
	got := drawEmbeds(t, embedsOf(true, nil), md("[zanzibar](/pages/7000/view)\n\n"+b.String()))
	if strings.Contains(got, "zanzibar") || strings.Contains(got, "/pages/") {
		t.Errorf("a private page's words or address are served: %.600s", got)
	}
	if n := strings.Count(got, "Private page"); n != 301 {
		t.Errorf("%d private boxes, want 301", n)
	}
	// Control: the same page, signed in, has them.
	if got := drawEmbeds(t, embedsOf(false, nil), md(b.String())); strings.Count(got, "zanzibar") != 300 || strings.Contains(got, "mp-embed") {
		t.Errorf("CONTROL: signed in: %.600s", got)
	}
}

// TestOnlyTheFirstTwentyAreEmbeds: past MaxEmbeds a link stays a link — as
// written, or through a share link opening where the viewer may go, under
// words that do not spell the page's own address.
func TestOnlyTheFirstTwentyAreEmbeds(t *testing.T) {
	e := plan()
	text := strings.Repeat("a [plan](/pages/12/view) b\n\n", 21)
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), md(text))
	if n := strings.Count(got, planChip); n != 20 || strings.Count(got, `<a href="/pages/12/view`+anchorTail+`plan</a>`) != 1 {
		t.Errorf("signed in: %d embeds, want 20 and one link: %s", n, got)
	}
	e.Href = "/s/tok"
	got = drawEmbeds(t, embedsOf(true, map[int64]pages.Embed{12: e}), md(text+"[/pages/12/view](/pages/12/view)"))
	if strings.Count(got, `class="mp-embed-chip"`) != 20 || strings.Contains(got, "/pages/12") ||
		!strings.Contains(got, `<a href="/s/tok`+anchorTail+`plan</a>`) || !strings.Contains(got, `<a href="/s/tok`+anchorTail+`Open page</a>`) {
		t.Errorf("through a share link: %s", got)
	}
	var many []string
	for range 21 {
		many = append(many, `{"type":"page","page":3}`)
	}
	if _, _, err := pages.Parse([]byte("[" + strings.Join(many, ",") + "]")); err == nil || !strings.Contains(err.Error(), "at most 20 other pages") {
		t.Errorf("21 page blocks: %v", err)
	}
	if _, _, err := pages.Parse([]byte("[" + strings.Join(many[:20], ",") + "]")); err != nil {
		t.Errorf("CONTROL: 20 page blocks: %v", err)
	}
}

// TestAnEmbedEscapesWhatItShows: a hostile title, summary and address, and
// hostile link words, are text; a long title and a right-to-left one are
// whole, each in an element with its own direction.
func TestAnEmbedEscapesWhatItShows(t *testing.T) {
	bad := `"><script>x()</script><img src=x onerror=y>`
	e := pages.Embed{Kind: pages.EmbedFull, Href: `/s/"onmouseover="z`, Title: bad, Summary: bad, Card: embedPixel, Icon: embedPixel}
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), md("[a](/pages/12/view)\n\nx ["+bad+"](/pages/12/view) y\n\n["+bad+"](/pages/99/view)"),
		pages.Block{Type: pages.BlockPage, Page: 12, Size: "small"})
	for _, s := range []string{"<script", "<img src=x", `"onmouseover`} {
		if strings.Contains(got, s) {
			t.Errorf("%q got through: %s", s, got)
		}
	}
	if n := strings.Count(got, "&lt;script&gt;x()&lt;/script&gt;"); n < 5 {
		t.Errorf("CONTROL: the escaped words are drawn %d times, want each title and summary: %s", n, got)
	}
	e = pages.Embed{Kind: pages.EmbedFull, Href: "/s/x", Title: strings.Repeat("ארוך ", 40)}
	if got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), md("[a](/pages/12/view)")); !strings.Contains(got, `dir="auto">`+e.Title+`</span>`) || strings.Contains(got, "<img") {
		t.Errorf("a long right-to-left title, with no picture: %s", got)
	}
}

// TestAPictureThatLinksAPage: signed in it stays the author's picture;
// through a share link it opens the shared page, or is not drawn at all.
func TestAPictureThatLinksAPage(t *testing.T) {
	text := md("[![map](" + strings.Replace(embedPixel, "image/gif", "image/png", 1) + ")](/pages/12/view)")
	if got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: plan()}), text); !strings.Contains(got, `<a href="/pages/12/view`+anchorTail+`<img `) {
		t.Errorf("signed in: %s", got)
	}
	e := plan()
	e.Href = "/s/tok"
	if got := drawEmbeds(t, embedsOf(true, map[int64]pages.Embed{12: e}), text); !strings.Contains(got, `<a href="/s/tok`+anchorTail+`<img `) || strings.Contains(got, "/pages/12") {
		t.Errorf("shared: %s", got)
	}
	if got := drawEmbeds(t, embedsOf(true, nil), text); strings.Contains(got, "<img") || !strings.Contains(got, "Private page") {
		t.Errorf("private: %s", got)
	}
}

// TestAPageCannotForgeAnEmbed: an html block's own markup is verbatim, an
// anchor like the renderer's included, and is never read for embeds.
func TestAPageCannotForgeAnEmbed(t *testing.T) {
	raw := `<p class="my-1"><a href="/pages/12/view` + anchorTail + `x</a></p>`
	if got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: plan()}), pages.Block{Type: pages.BlockHTML, HTML: raw}); !strings.Contains(got, raw) {
		t.Errorf("the html block changed: %s", got)
	}
}

// TestThePageBlocksRefusals pins each sentence.
func TestThePageBlocksRefusals(t *testing.T) {
	for raw, want := range map[string]string{
		`{"type":"page"}`:                            "block 1 (page): a page block needs page: the page_id of another page",
		`{"type":"page","page":-3}`:                  "block 1 (page): a page block needs page: the page_id of another page",
		`{"type":"page","page":3,"size":"large"}`:    "block 1 (page): size large is not available yet: use small or medium",
		`{"type":"page","page":3,"size":"huge"}`:     `block 1 (page): size "huge" is not small or medium`,
		`{"type":"page","page":3,"text":"x"}`:        "block 1 (page): a page block does not take text",
		`{"type":"page","page":3,"id":"p"}`:          "block 1 (page): a page block takes no id",
		`{"type":"markdown","text":"x","page":3}`:    "block 1 (markdown): a markdown block does not take page",
		`{"type":"markdown","text":"x","size":"x"}`:  "block 1 (markdown): a markdown block does not take size",
		`{"type":"page","page":3,"size":"small"}`:    "",
		`{"type":"page","page":3,"size":" medium "}`: "",
	} {
		_, _, err := pages.Parse([]byte("[" + raw + "]"))
		got := ""
		if err != nil {
			got = strings.ReplaceAll(err.Error(), pages.ErrInvalid.Error()+": ", "")
		}
		if got != want {
			t.Errorf("%s:\n got  %q\n want %q", raw, got, want)
		}
	}
}

// TestAnEmbedsLine: the words an embed uses for a page with no summary.
func TestAnEmbedsLine(t *testing.T) {
	isPage := func(a string) bool {
		return strings.HasPrefix(a, "/pages/") || strings.HasPrefix(a, "https://muster.example.test/pages/")
	}
	for name, c := range map[string]struct{ in, want string }{
		"after its heading":            {"# Launch\n\nWe ship **Monday**.\n\nMore.", "We ship Monday."},
		"a wrapped paragraph":          {"We ship\nMonday.\n# x", "We ship Monday."},
		"not a table":                  {"| a | b |\n|---|---|\n| c | d |\n\nwords", "words"},
		"not code or a picture":        {"```\ncode\n```\n![x](asset:AAAAAAAAAAAAAAAAAAAAAA)\n\nwords", "words"},
		"a list's first item":          {"- one\n- two", "one"},
		"not one linking a page":       {"See [Q3 layoffs](/pages/9/view).\n\nwords", "words"},
		"nor by its whole address":     {"See [Q3\nlayoffs](https://muster.example.test/pages/9/view)\n\nwords", "words"},
		"nor a bare one":               {"at https://muster.example.test/pages/9/view.\n\nwords", "words"},
		"nor across lines like a list": {"see [SECRET\n-plan](/pages/7/view)\n\nwords", "words"},
		"nor across lines like a rule": {"see [SECRET\n**plan](/pages/7/view)\n\nwords", "words"},
		"another site's link":          {"See [docs](https://example.com/x).", "See docs."},
		"only a heading":               {"# Launch", ""},
		"cut":                          {strings.Repeat("word ", 60), strings.TrimSpace(strings.Repeat("word ", 32)[:159]) + "…"},
	} {
		if got := pages.EmbedLine([]pages.Block{{Type: pages.BlockHTML, HTML: "<p>no</p>"}, md(c.in)}, ui.MarkdownHTML, isPage); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// TestAPictureThePageNeverShowsIsNotItsPicture: an <img> in an html block that
// no reader sees is passed over for the next one that they do: commented out,
// in a template or a script, hidden, or inside something hidden, however its
// tags are nested or left open. A shape that hides nothing is the control.
func TestAPictureThePageNeverShowsIsNotItsPicture(t *testing.T) {
	a, b := strings.Repeat("a", 22), strings.Repeat("b", 22)
	types := map[string]string{a: "image/png", b: "image/png"}
	img := `<img src="asset:` + a + `">`
	for name, c := range map[string]struct {
		html string
		seen bool
	}{
		"a comment":                     {`<!-- ` + img + ` -->`, false},
		"a template":                    {`<template><p>` + img + `</p></template>`, false},
		"a script":                      {`<script>var s = '` + img + `';</script>`, false},
		"a style":                       {`<style>/* ` + img + ` */</style>`, false},
		"a noscript":                    {`<noscript>` + img + `</noscript>`, false},
		"a text box":                    {`<textarea>` + img + `</textarea>`, false},
		"hidden":                        {`<img hidden src="asset:` + a + `">`, false},
		"display:none":                  {`<img style="width:1px; Display : NONE !important" src="asset:` + a + `">`, false},
		"inside hidden":                 {`<div hidden><p><b>` + img + `</b></p></div>`, false},
		"inside display:none":           {`<section style="display:none"><div><br><img src="x"></div>` + img + `</section>`, false},
		"inside, the same tag nested":   {`<div hidden><div></div>` + img + `</div>`, false},
		"inside, a stray end tag":       {`<div hidden></span></p>` + img + `</div>`, false},
		"inside a span a div is in":     {`<span hidden><div></span>` + img + `</div></span>`, false},
		"inside, an open paragraph":     {`<div hidden><p>a<p>b` + img + `</div>`, false},
		"inside a drawing":              {`<div hidden><svg><path d="M0 0"/><title>t</title></svg>` + img + `</div>`, false},
		"never closed":                  {`<div hidden>` + img, false},
		"after a comment":               {`<!-- x -->` + img, true},
		"after a hidden one":            {`<div hidden><p>x</div>` + img, true},
		"after a hidden button's icon":  {`<button hidden><svg><path d="M0 0"/></svg></button>` + img, true},
		"after a hidden paragraph":      {`<p hidden>x<p>` + img, true},
		"after a hidden field":          {`<input type="text" hidden>` + img, true},
		"after a template":              {`<template><li>x</template>` + img, true},
		"display:block":                 {`<div style="display:block">` + img + `</div>`, true},
		"no quotes":                     {`<IMG SRC=asset:` + a + `>`, true},
		"a > in an attribute":           {`<img alt="x > y" src="asset:` + a + `">`, true},
		"a word that says hidden":       {`<div class="hidden-xs" data-hidden="1">` + img + `</div>`, true},
		"an address in another element": {`<a href="asset:` + a + `">x</a>`, false},
	} {
		want := b
		if c.seen {
			want = a
		}
		blocks := []pages.Block{{Type: pages.BlockHTML, HTML: c.html}, {Type: pages.BlockHTML, HTML: `<p><img src="asset:` + b + `"></p>`}}
		if got, data := pages.EmbedImage(blocks, types); got != want || data != "" {
			t.Errorf("%s: %q, want %q\n%s", name, got, want, c.html)
		}
	}
}

// TestAnEmbedsImage: the first picture a page shows, never one on another
// host, a video, or one written as code.
func TestAnEmbedsImage(t *testing.T) {
	id := func(c string) string { return strings.Repeat(c, 22) }
	types := map[string]string{id("a"): "image/png", id("b"): "image/jpeg", id("v"): "video/mp4"}
	const png = "iVBORw0KGgo="
	html := func(s string) pages.Block { return pages.Block{Type: pages.BlockHTML, HTML: s} }
	for name, c := range map[string]struct {
		blocks      []pages.Block
		asset, data string
	}{
		"markdown":         {[]pages.Block{md("x ![a](asset:" + id("a") + ") ![b](asset:" + id("b") + ")")}, id("a"), ""},
		"inline":           {[]pages.Block{md("![a](data:image/png;base64," + png + ") ![b](asset:" + id("b") + ")")}, "", png},
		"asset, then data": {[]pages.Block{md("![b](asset:" + id("b") + ") ![a](data:image/png;base64," + png + ")")}, id("b"), ""},
		"a video is none":  {[]pages.Block{md("![v](asset:" + id("v") + ")"), md("![b](asset:" + id("b") + ")")}, id("b"), ""},
		"code is none":     {[]pages.Block{md("`![a](asset:" + id("a") + ")`\n```\n![a](asset:" + id("a") + ")\n```")}, "", ""},
		"elsewhere":        {[]pages.Block{md("![x](https://example.com/x.png)"), html(`<img src="https://example.com/x.png">`)}, "", ""},
		"gallery":          {[]pages.Block{{Type: pages.BlockGallery, ID: "g", Items: []pages.GalleryItem{{Asset: "asset:" + id("b")}}}}, id("b"), ""},
		"html":             {[]pages.Block{html(`<img class="x" src='asset:` + id("a") + `'>`)}, id("a"), ""},
		"html, inline":     {[]pages.Block{html(`<img src="data:image/png;base64,` + png + `">`)}, "", png},
	} {
		if asset, data := pages.EmbedImage(c.blocks, types); asset != c.asset || data != c.data {
			t.Errorf("%s: %q %q, want %q %q", name, asset, data, c.asset, c.data)
		}
	}
}
