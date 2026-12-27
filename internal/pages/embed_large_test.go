package pages_test

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// LARGE EMBEDS, AS THEY ARE DRAWN (reading.go, embed.go drawLarge). Who may
// see what in one is internal/api's (page_embeds_large_pg_test.go). Every
// title and word is invented.

var picA, picB = strings.Repeat("a", 22), strings.Repeat("b", 22)

func namesPage(a string) bool { return strings.HasPrefix(a, "/pages/") }

func reading(assets []pages.Asset, blocks ...pages.Block) *pages.Reading {
	return pages.MakeReading(blocks, assets, ui.MarkdownHTML, namesPage)
}

// largePlan is plan() with content r, whose own links answer from known.
func largePlan(r *pages.Reading, shared bool, known map[int64]pages.Embed) pages.Embed {
	e := plan()
	e.Large = &pages.LargeEmbed{Reading: r, Inside: embedsOf(shared, known)}
	return e
}

func largeBlock() pages.Block {
	return pages.Block{Type: pages.BlockPage, Page: 12, Size: "large"}
}

const (
	largeHead = `<section class="mp-block mp-read" aria-label="Plan" data-muster-large><div class="mp-read-head">` +
		`<h2 class="mp-read-title"><a href="/pages/12/view" target="_blank" rel="noopener" dir="auto">Plan</a></h2>` +
		`<p class="mp-embed-meta">Updated 5 min ago</p></div><div class="mp-read-body" data-muster-large-body>`
	largeFoot = `</div><div class="mp-read-foot"><button type="button" class="mp-secondary" data-muster-large-more aria-expanded="false" hidden>` +
		`<span>Show more</span><span class="mp-embed-sr"> Plan</span></button>` +
		`<a class="mp-read-open" href="/pages/12/view" target="_blank" rel="noopener">Open page<span class="mp-embed-sr"> Plan</span></a></div></section>` + "\n"
)

// TestALargeEmbedIsTheOtherPageToRead pins one whole: a named region, a
// heading that opens the page, its content, and a button that is hidden until
// it is needed.
func TestALargeEmbedIsTheOtherPageToRead(t *testing.T) {
	e := largePlan(reading(nil, md("# Goals\n\nShip **it**.")), false, nil)
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), largeBlock())
	want := largeHead + `<div class="mp-block mp-markdown"><h3>Goals</h3><p class="my-1">Ship <strong>it</strong>.</p></div>` + "\n" + largeFoot
	if got != want {
		t.Errorf("\n got  %s\n want %s", got, want)
	}
	e.NotShared = true
	if got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), largeBlock()); !strings.Contains(got, `</p><p class="mp-embed-meta mp-embed-note">`+lock+`<span>People with the link can’t see this</span></p></div><div class="mp-read-body"`) {
		t.Errorf("the owner is not told people with the link cannot see it: %s", got)
	}
}

// TestALargeEmbedThatCannotBeIsTheMediumOne, byte for byte: private, gone,
// withheld, with no content in time, with nobody to answer for its links, and
// the fourth of a page.
func TestALargeEmbedThatCannotBeIsTheMediumOne(t *testing.T) {
	unanswered := largePlan(reading(nil, md("Marigold")), false, nil)
	unanswered.Large.Inside = nil
	for name, c := range map[string]struct {
		shared bool
		e      pages.Embed
	}{"private": {true, pages.Embed{Kind: pages.EmbedPrivate}}, "gone": {false, pages.Embed{Kind: pages.EmbedGone}}, "withheld": {false, pages.Embed{}},
		"no content": {false, plan()}, "nobody answers inside": {false, unanswered}} {
		known := embedsOf(c.shared, map[int64]pages.Embed{12: c.e})
		got, want := drawEmbeds(t, known, largeBlock()), drawEmbeds(t, known, pages.Block{Type: pages.BlockPage, Page: 12, Size: "medium"})
		if got != want {
			t.Errorf("%s:\n got  %s\n want %s", name, got, want)
		}
	}
	e := largePlan(reading(nil, md("Marigold")), false, nil)
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), largeBlock(), largeBlock(), largeBlock(), largeBlock())
	if strings.Count(got, "Marigold") != 3 || strings.Count(got, `class="mp-block mp-embed mp-embed-medium"`) != 1 || strings.LastIndex(got, "Marigold") > strings.Index(got, "mp-embed-medium") {
		t.Errorf("4 large blocks: want the first 3 large and the last medium: %s", got)
	}
	// A link is never large.
	if got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), md("[a](/pages/12/view)")); strings.Contains(got, "Marigold") {
		t.Errorf("a link drew the page's content: %s", got)
	}
}

// everyBlock is a page with one block of each type but page.
func everyBlock() []pages.Block {
	yes := true
	return []pages.Block{
		md("Prose words"),
		{Type: pages.BlockCallout, Tone: "warning", Title: "Mind this", Text: "Callout words"},
		{Type: pages.BlockStats, Items: []pages.GalleryItem{{Value: "42", Label: "stat words"}}},
		{Type: pages.BlockSections, Items: []pages.GalleryItem{{Title: "Section title", Text: "Section words"}}},
		{Type: pages.BlockSession, Session: &pages.SessionCard{Name: "Session name", State: "busy", LastActive: "2026-01-02T03:04:05Z", URL: "/agents/3"}},
		{Type: pages.BlockFleet, Sessions: []pages.SessionCard{{Name: "Fleet name", State: "idle", URL: "/pages/7/view"}}},
		{Type: pages.BlockOfficers, Officers: []pages.OfficerCard{{Name: "Officer name", Mode: "live", Running: &yes, URL: "/pages/7/view"}}},
		{Type: pages.BlockQuestion, ID: "q1", Label: "Question words", Required: true},
		{Type: pages.BlockChoice, ID: "c1", Label: "Choice words", Options: []string{"Option one", "Option two"}},
		{Type: pages.BlockForm, ID: "f1", Label: "Form words", Fields: []pages.Field{{Name: "seats", Label: "Field words", Type: "number"}, {Name: "bare_name", Type: "text"}}},
		{Type: pages.BlockUpload, ID: "u1", Label: "Upload words"},
		{Type: pages.BlockApproval, ID: "a1", Label: "Approval words", Comment: true},
		{Type: pages.BlockGallery, ID: "g1", Label: "Gallery words", Items: []pages.GalleryItem{{Asset: "asset:" + picA, Caption: "Caption words", Group: "Group words"}}, Pick: &pages.GalleryPick{}},
		{Type: pages.BlockReview, ID: "r1", Label: "Review words", Variants: []string{"EN", "ES"}, Items: []pages.GalleryItem{{ID: "i1", Group: "Review group", Title: "Item title",
			Body: &pages.ReviewBody{Variants: map[string]string{"EN": "English body", "ES": "Cuerpo"}}, Meta: "Meta words"}}},
		{Type: pages.BlockChat, ID: "h1", Label: "Chat words", Header: "Header words", Variants: []string{"EN", "ES"},
			Messages: []pages.ChatMessage{{From: "them", Text: "Hola", Variants: map[string]string{"EN": "Hello there"}, Media: "image"}}, Draft: &pages.ChatDraft{Text: "Draft words"}},
		{Type: pages.BlockHTML, HTML: `<h1>Html title</h1><p onclick="x()">Html <b>words</b></p><script>window.SCRIPTED=1</script><button>Press</button>`},
	}
}

// TestNothingInALargeEmbedRunsOrAnswers: every kind of block is there to read,
// with one plain line where it would have been used, and none of what the SDK,
// a form, a script or an id would need.
func TestNothingInALargeEmbedRunsOrAnswers(t *testing.T) {
	r := reading([]pages.Asset{{PublicID: picA, ContentType: "image/png", Size: 9}}, everyBlock()...)
	if len(r.Pictures) != 1 || !r.Pictures[0].Small || !r.Script || !r.Fleet || !r.Chat || r.Cut {
		t.Fatalf("the reading: %+v", r)
	}
	e := largePlan(r, false, nil)
	e.Large.Pictures = map[string]pages.EmbedPicture{picA: {URI: embedPixel, Width: 3, Height: 2}}
	doc := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), largeBlock())
	got := strings.TrimSuffix(strings.TrimPrefix(doc, largeHead), largeFoot)
	if len(got) != len(doc)-len(largeHead)-len(largeFoot) {
		t.Fatalf("the head or foot is not as pinned: %s", doc)
	}
	for _, w := range []string{"Prose words", "Mind this", "Callout words", "42", "stat words", "Section title", "Section words", "Session name", "Fleet name", "Officer name",
		"Question words", "Choice words", "<li>Option one</li><li>Option two</li>", "Form words", "Field words", "bare_name", "Upload words", "Approval words", "Gallery words",
		"Caption words", "Group words", `<img src="` + embedPixel + `" alt="Caption words" width="3" height="2">`, "Review words", "Review group", "Item title", "English body", "Meta words",
		"Chat words", "Header words", "Hello there", "Draft words", "Html title", "Html words", `<time datetime="2026-01-02T03:04:05Z">5 min ago</time>`, `href="/agents/3"`} {
		if !strings.Contains(got, w) {
			t.Errorf("not there to read: %s", w)
		}
	}
	for _, w := range []string{"<form", "<input", "<button", "<select", "<textarea", "<script", "SCRIPTED", "onclick", "data-muster", " id=", " for=", " name=", "aria-controls", "Press", "Cuerpo", "Hola", "/pages/7"} {
		if strings.Contains(got, w) {
			t.Errorf("the content holds %q: %s", w, got)
		}
	}
	// question, choice, form, upload, approval, the picks, the review, the chat.
	if n := strings.Count(got, `<p class="mp-read-note">Open the page to use this</p>`); n != 8 {
		t.Errorf("%d plain lines, want 8: %s", n, got)
	}
	if !strings.Contains(got, `<p class="mp-read-note">Open the page to see all of this part</p>`) {
		t.Errorf("the html block has no line: %s", got)
	}
	// Every block type is above: one added later must be decided here.
	if _, _, err := pages.Parse([]byte(`[{"type":"zz"}]`)); err == nil || strings.Count(err.Error(), ",") != len(everyBlock())-1 {
		t.Errorf("a block type is not in everyBlock: %v", err)
	}
}

// TestTheWordsOfAnHTMLBlock: what it shows, as paragraphs, headings and lists;
// not what it hides, nor the words of a link to another page.
func TestTheWordsOfAnHTMLBlock(t *testing.T) {
	const ul = `<ul class="my-1 list-disc space-y-0.5 pl-5">`
	const ol = `<ol class="my-1 list-decimal space-y-0.5 pl-5"`
	p := func(s string) string { return `<p class="my-1">` + s + `</p>` }
	for name, c := range map[string]struct{ in, want string }{
		"text":                      {"a <i>b</i>\n c", p("a b c")},
		"headings and lists":        {"<h2>A</h2><ul><li>b<li>c</ul>d", "<h2>A</h2>" + ul + "<li>b</li><li>c</li></ul>" + p("d")},
		"a list item's paragraph":   {"<ul><li><p>One</p></li><li><p>Two</p><p>b</p></li></ul>", ul + "<li>One</li><li>Two<br>b</li></ul>"},
		"a heading of two lines":    {"<h2>Head<br>two <div>three</div></h2>d", "<h2>Head two three</h2>" + p("d")},
		"numbers":                   {"<ol><li>a<ul><li>b</li></ul>c</li><li>d</ol><ol start='4'><li>e</li></ol>", ol + ">" + "<li>a" + ul + "<li>b</li></ul>c</li><li>d</li></ol>" + ol + ` start="4"><li>e</li></ol>`},
		"a heading in an item":      {"<ul><li><h3>T</h3>a</li></ul>", ul + "<li><h3>T</h3>a</li></ul>"},
		"items with no list":        {"<li>a</li><li>b</li><p>c</p>", ul + "<li>a</li><li>b</li></ul>" + p("c")},
		"a list with no items":      {"<ul></ul><ol><li></li></ol>a</ul>", p("a")},
		"a picture in an item":      {`<ol><li>a<img src="asset:` + picA + `">b</li><li>c</ol>`, ol + `><li>a` + p(`<img src="asset:`+picA+`" alt="">`) + "b</li><li>c</li></ol>"},
		"a relative link":           {`see <a href="../pages/7/view">Kumquat</a>, <a href="7/view">Kumquat</a>, <a href="?v=2">Kumquat</a>, <a href=" .\\7">Kumquat</a>, <a href="https:pages/7">Kumquat</a>`, p("see another page, another page, another page, another page, another page")},
		"a link that is not one":    {`<a href="#part">down</a> <a name="x">here</a> <a href="mailto:a@example.com">mail</a> <a href="/tasks/3">task</a> <a href="//example.com/x">docs</a>`, p("down here mail task docs")},
		"a table's rows":            {"<table><tr><th>a</th><th>b</th></tr><tr><td>c</td><td>d</td></tr></table>", p("a · b") + p("c · d")},
		"escaped":                   {"a &lt;script&gt; &amp; b", p("a &lt;script&gt; &amp; b")},
		"hidden":                    {"<div hidden>no</div><p style='display: none'>no</p><template>no</template>yes", p("yes")},
		"code, drawings, controls":  {"<style>no</style><svg><text>no</text></svg><select><option>no</select><iframe>no</iframe>yes", p("yes")},
		"another page's link":       {`see <a href="/pages/7/view">Kumquat</a> now`, p("see another page now")},
		"one left open":             {`<a href="/pages/7/view">Kumquat<p>Kumquat</p>`, p("another page")},
		"one around a picture":      {`<a href="/pages/7/view"><img src="asset:` + picA + `" alt="Kumquat"></a>`, p("another page")},
		"another site's link":       {`<a href="https://example.com/x">docs</a>`, p("docs")},
		"a picture":                 {`a<img src="asset:` + picA + `" alt="Map &quot;1&quot;">b`, p("a") + p(`<img src="asset:`+picA+`" alt="Map &#34;1&#34;">`) + p("b")},
		"no picture of another's":   {`<img src="https://example.com/x.png" alt="x"><img src="asset:` + picB + `">`, ""},
		"an event and an attribute": {`<p onclick="x()" title="no">a</p>`, p("a")},
	} {
		got := reading([]pages.Asset{{PublicID: picA, ContentType: "image/png"}}, pages.Block{Type: pages.BlockHTML, HTML: c.in}).HTML
		want := `<div class="mp-block mp-markdown">` + c.want + `</div><p class="mp-read-note">Open the page to see all of this part</p>` + "\n"
		if got != want {
			t.Errorf("%s:\n got  %s\n want %s", name, got, want)
		}
	}
}

// balanced fails unless every tag of s is closed in order.
func balanced(t *testing.T, name, s string) {
	t.Helper()
	void := map[string]bool{"img": true, "br": true, "hr": true}
	var open []string
	z := html.NewTokenizer(strings.NewReader(s))
	for {
		switch z.Next() {
		case html.ErrorToken:
			if len(open) > 0 {
				t.Fatalf("%s: left open: %v in …%.200s", name, open, s[max(0, len(s)-200):])
			}
			return
		case html.StartTagToken:
			if n, _ := z.TagName(); !void[string(n)] {
				open = append(open, string(n))
			}
		case html.EndTagToken:
			n, _ := z.TagName()
			if len(open) == 0 || open[len(open)-1] != string(n) {
				t.Fatalf("%s: </%s> closes %v", name, n, open)
			}
			open = open[:len(open)-1]
		}
	}
}

// TestAnHTMLBlocksWordsAreAlwaysWhole: however its tags are nested, crossed or
// left open, and wherever it is cut, what is drawn of it is well formed.
func TestAnHTMLBlocksWordsAreAlwaysWhole(t *testing.T) {
	rnd := rand.New(rand.NewPCG(7, 7))
	tags := []string{"ul", "ol", "li", "li", "h2", "h3", "p", "div", "br", "td", "tr", "a href='7'", "b", "pre", "div hidden"}
	for n := range 400 {
		size := 60
		if n%40 == 0 {
			size = 60000
		}
		var b strings.Builder
		for range size {
			tag := tags[rnd.IntN(len(tags))]
			switch rnd.IntN(5) {
			case 0, 1:
				b.WriteString("<" + tag + ">")
			case 2, 3:
				b.WriteString("</" + strings.Fields(tag)[0] + ">")
			default:
				b.WriteString("word ")
			}
		}
		r := reading(nil, pages.Block{Type: pages.BlockHTML, HTML: b.String()})
		if len(r.HTML) > 131072 {
			t.Fatalf("%d bytes", len(r.HTML))
		}
		balanced(t, "random "+strconv.Itoa(n), r.HTML)
	}
}

// TestALongPageIsCutAtAWholeElement: at most 128 KiB, every tag closed, no
// half of a link whose words would then be shown as they are, and a line that
// says there is more. Each kind of long page, by what it is long in.
func TestALongPageIsCutAtAWholeElement(t *testing.T) {
	var links, table, items, msgs strings.Builder
	links.WriteString("start\n\n")
	table.WriteString("| a | b |\n|---|---|\n")
	for i := range 800 {
		fmt.Fprintf(&links, "see [Kumquat\nnumber %d](/pages/%d/view) now, **bold\n\n", i, 7000+i)
		fmt.Fprintf(&table, "| [Kumquat %d](/pages/%d/view) | x |\n", i, 7000+i)
	}
	fleet := pages.Block{Type: pages.BlockFleet}
	for range 200 {
		fleet.Sessions = append(fleet.Sessions, pages.SessionCard{Name: "n", State: "idle", Messages: []pages.SessionMessage{{Text: strings.Repeat("w ", 900), At: "2026-01-02T03:04:05Z"}}})
	}
	sections := pages.Block{Type: pages.BlockSections}
	for range 30 {
		sections.Items = append(sections.Items, pages.GalleryItem{Title: "T", Text: strings.Repeat("words ", 3000)})
	}
	items.WriteString(strings.Repeat("<li>Some words here", 8000))
	msgs.WriteString(strings.Repeat("quite long ", 5000))
	for name, blocks := range map[string][]pages.Block{
		"links":             {md(links.String()), md(links.String()), md(links.String())},
		"a table":           {md(table.String()), md(table.String()), md(table.String())},
		"sections":          {sections},
		"a fleet":           {fleet},
		"an html block":     {{Type: pages.BlockHTML, HTML: "<ul>" + items.String()}},
		"one of many lines": {md(strings.Repeat("some **words** & more\n", 2900)), md(strings.Repeat("some **words** & more\n", 2900))},
		"many paragraphs":   {md(msgs.String()), md(msgs.String()), md(msgs.String())},
		"nested quotation":  {md("words"), md(strings.Repeat(strings.Repeat("> ", 40)+"q\n\n", 600))},
	} {
		r := reading(nil, blocks...)
		if !r.Cut || len(r.HTML) > 131072 || len(r.HTML) < 1000 {
			t.Errorf("%s: cut %v at %d bytes", name, r.Cut, len(r.HTML))
		}
		balanced(t, name, r.HTML)
		got := drawEmbeds(t, embedsOf(true, map[int64]pages.Embed{12: largePlan(r, true, nil)}), largeBlock())
		balanced(t, name, got)
		if strings.Contains(got, "Kumquat") || strings.Contains(got, "/pages/7") {
			t.Errorf("%s: words of a page this reader may not see are left by the cut", name)
		}
		if strings.Count(got, `<p class="mp-read-note">This is the first part. Open the page to read the rest.</p></div><div class="mp-read-foot">`) != 1 {
			t.Errorf("%s: nothing says there is more", name)
		}
	}
	if r := reading(nil, md("short")); r.Cut {
		t.Error("CONTROL: a short page is cut")
	}
}

// TestHeadingsStandUnderTheEmbed: the embed's is one below the last heading
// before it, and the content's below that, as far apart as they were.
func TestHeadingsStandUnderTheEmbed(t *testing.T) {
	levels := func(s string) (out string) {
		for _, m := range regexp.MustCompile(`<h([1-6])`).FindAllStringSubmatch(s, -1) {
			out += m[1]
		}
		return out
	}
	known := func(text string) *pages.Embeds {
		return embedsOf(false, map[int64]pages.Embed{12: largePlan(reading(nil, md(text)), false, nil), 13: plan()})
	}
	for name, c := range map[string]struct {
		before []pages.Block
		in     string
		want   string
	}{
		"none before":              {nil, "# a\n\n## b\n\n# c", "2343"},
		"after a title":            {[]pages.Block{md("# t")}, "## a\n\n#### b", "1235"},
		"after a section":          {[]pages.Block{md("# t\n\n## s")}, "# a", "1234"},
		"after one with a link":    {[]pages.Block{md("## [x](/pages/13/view)")}, "# a", "234"},
		"after an html block's":    {[]pages.Block{{Type: pages.BlockHTML, HTML: "<H3 class=x>s</H3>"}}, "# a", "45"},
		"never past the last":      {[]pages.Block{md("###### t")}, "# a\n\n## b\n\n### c", "65666"},
		"no headings in it":        {nil, "words", "2"},
		"a heading said, not made": {[]pages.Block{md("`<h5>`")}, "`<h1>`", "2"},
	} {
		if got := levels(drawEmbeds(t, known(c.in), append(c.before, largeBlock())...)); got != c.want {
			t.Errorf("%s: levels %s, want %s", name, got, c.want)
		}
	}
	// The list "On this page" is of this page's own headings: the content is in
	// no section.mp-markdown, which is what the SDK lists.
	if got := drawEmbeds(t, known("## a\n\n## b\n\n## c"), largeBlock()); strings.Contains(got, `<section class="mp-block mp-markdown"`) {
		t.Errorf("the page lists another's headings as its own: %s", got)
	}
}

// TestEveryPageInsideIsSmall: a link alone on its line and a block of any size
// are small ones, a large one's own content never drawn; a private one is the
// private box; and they count toward the page's 20.
func TestEveryPageInsideIsSmall(t *testing.T) {
	deep := largePlan(reading(nil, md("Marigold")), false, nil)
	deep.Title = "Deep"
	r := reading(nil, md("[Kumquat](/pages/13/view)"), pages.Block{Type: pages.BlockPage, Page: 13, Size: "large"}, pages.Block{Type: pages.BlockPage, Page: 14})
	private := pages.Embed{Kind: pages.EmbedPrivate}
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: largePlan(r, false, map[int64]pages.Embed{13: deep, 14: private}), 13: private}), largeBlock())
	if strings.Contains(got, "Marigold") || strings.Contains(got, "mp-embed-medium") || strings.Contains(got, "mp-page") ||
		strings.Count(got, `class="mp-embed-chip"`) != 1 || strings.Count(got, `class="mp-block mp-embed mp-embed-small"`) != 1 ||
		strings.Count(got, `class="mp-block mp-embed mp-embed-small mp-embed-off"`) != 1 {
		t.Errorf("inside a large embed: %s", got)
	}
	many := reading(nil, md(strings.Repeat("a [Kumquat](/pages/13/view) b\n\n", 30)))
	got = drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: largePlan(many, false, map[int64]pages.Embed{13: plan()}), 13: plan()}),
		md(strings.Repeat("a [x](/pages/13/view) b\n\n", 5)), largeBlock())
	if n := strings.Count(got, `class="mp-embed-chip"`); n != 19 || strings.Count(got, ">Kumquat</a>") != 16 {
		t.Errorf("5 links, the block and 30 links inside: %d embeds beside the block, want 19 and 16 links", n)
	}
	// Through a share link, those past the 20 are held to the rule too.
	got = drawEmbeds(t, embedsOf(true, map[int64]pages.Embed{12: largePlan(many, true, nil)}), largeBlock())
	if strings.Contains(got, "Kumquat") || strings.Contains(got, "/pages/13") || strings.Count(got, "Private page") != 30 {
		t.Errorf("through a share link: %s", got)
	}
}

// TestThePicturesOfALargeEmbed: at most 8, each by a data: URI the server made
// and never by its asset; a line in the place of one that is not there, of a
// video, and of each past a page's 1.5 MiB of them.
func TestThePicturesOfALargeEmbed(t *testing.T) {
	vid := strings.Repeat("v", 22)
	assets := []pages.Asset{{PublicID: picA, ContentType: "image/png", Size: 5}, {PublicID: picB, ContentType: "image/jpeg", Size: 6}, {PublicID: vid, ContentType: "video/mp4", Size: 7}}
	inline := strings.Replace(embedPixel, "image/gif", "image/png", 1)
	r := reading(assets, md("![A \"one\"](asset:"+picA+")\n\n![B](asset:"+picB+")\n\n![Tour](asset:"+vid+")\n\n![C]("+inline+")\n\n![C2]("+inline+")\n\n`![no](asset:"+picA+")`"))
	if len(r.Pictures) != 3 || r.Pictures[0].ID != picA || r.Pictures[1].ID != picB || !r.Pictures[2].Inline || r.Pictures[2].ContentType != "image/png" ||
		"data:image/png;base64,"+r.Pictures[2].Data != inline || strings.Contains(r.HTML, "base64") {
		t.Fatalf("the pictures: %+v\n%s", r.Pictures, r.HTML)
	}
	r.Forget()
	if r.Pictures[2].Data != "" {
		t.Error("an inline picture's bytes are kept")
	}
	draw := func(r *pages.Reading, pics map[string]pages.EmbedPicture, blocks ...pages.Block) string {
		e := largePlan(r, false, nil)
		e.Large.Pictures = pics
		return drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), blocks...)
	}
	place := func(alt, words string) string {
		return `<span class="mp-read-off"><span>` + alt + `</span> <span>` + words + `</span></span>`
	}
	got := draw(r, map[string]pages.EmbedPicture{picA: {URI: embedPixel, Width: 10, Height: 5}, r.Pictures[2].ID: {URI: embedPixel}}, largeBlock())
	for _, w := range []string{`<img src="` + embedPixel + `" alt="A &#34;one&#34;" width="10" height="5">`, place("B", "Open the page to see this picture"),
		place("Tour", "Open the page to play this"), `<img src="` + embedPixel + `" alt="C">`, `<img src="` + embedPixel + `" alt="C2">`} {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %s: %s", w, got)
		}
	}
	if strings.Contains(got, "asset:") || strings.Contains(got, "<video") {
		t.Errorf("a reference this page's frame would fill in, or a video: %s", got)
	}

	var text strings.Builder
	var twelve []pages.Asset
	g := pages.Block{Type: pages.BlockGallery, ID: "g"}
	for i := range 12 {
		id := strings.Repeat(string(rune('a'+i)), 22)
		twelve = append(twelve, pages.Asset{PublicID: id, ContentType: "image/png"})
		fmt.Fprintf(&text, "![p](asset:%s)\n\n", id)
		g.Items = append(g.Items, pages.GalleryItem{Asset: "asset:" + id})
	}
	if r := reading(twelve, md(text.String())); len(r.Pictures) != 8 {
		t.Errorf("%d pictures of 12, want 8", len(r.Pictures))
	}
	r = reading(twelve, md("![p](asset:"+picA+")"), g)
	if len(r.Pictures) != 7 && len(r.Pictures) != 8 || strings.Count(r.HTML, "<img ") != 8 || !strings.Contains(r.HTML, `<p class="mp-read-note">Open the page to see all 12 pictures</p>`) {
		t.Errorf("a gallery of 12 after a picture: %d, %s", len(r.Pictures), r.HTML)
	}

	big := map[string]pages.EmbedPicture{picA: {URI: "data:image/png;base64," + strings.Repeat("A", 700<<10)}}
	got = draw(reading(assets, md("![p](asset:"+picA+")")), big, largeBlock(), largeBlock(), largeBlock())
	if strings.Count(got, "<img ") != 2 || strings.Count(got, "Open the page to see this picture") != 1 {
		t.Errorf("3 pictures of 700 KiB: %d drawn, want 2 and a line", strings.Count(got, "<img "))
	}
}

// TestAnEmbeddedPagesWordsNameNoAssetOfThisPage: the SDK puts this page's
// assets wherever its markup holds "asset:" and their id, so another page's
// words never hold it — and still read as they were written.
func TestAnEmbeddedPagesWordsNameNoAssetOfThisPage(t *testing.T) {
	e := largePlan(reading(nil, md("the ref asset:"+picA+" is old")), false, nil)
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: e}), largeBlock())
	if strings.Contains(got, "asset:") || !strings.Contains(html.UnescapeString(got), "the ref asset:"+picA+" is old") {
		t.Errorf("%s", got)
	}
}

// TestALargeEmbedBringsItsStyles, and a page without one is as it was.
func TestALargeEmbedBringsItsStyles(t *testing.T) {
	doc := func(e pages.Embed, b pages.Block) string {
		return pages.Content(pages.Version{Title: "x", Blocks: []pages.Block{b}}, pages.RenderOptions{Markdown: ui.MarkdownHTML, Embeds: embedsOf(false, map[int64]pages.Embed{12: e}),
			When: func(time.Time) string { return "now" }})
	}
	styles := []string{".mp-read-cut{", ".mp-callout{", ".mp-card{", ".mp-chat-log{"}
	large := doc(largePlan(reading(nil, everyBlock()...), false, nil), largeBlock())
	medium := doc(plan(), pages.Block{Type: pages.BlockPage, Page: 12})
	for _, s := range styles {
		if !strings.Contains(large, s) || strings.Contains(medium, s) {
			t.Errorf("%s: in the large embed's document %v, in a medium one's %v", s, strings.Contains(large, s), strings.Contains(medium, s))
		}
	}
	if !strings.Contains(medium, "function large(){}") || !strings.Contains(large, `querySelectorAll("section[data-muster-large]")`) {
		t.Error("the button's script is on the wrong document")
	}
}

// TestALinkInsidePastTheTwentyIsStillDecided: a signed-in reader's link in a
// large embed is asked about however many the page has, so one to a page they
// may not read is private; one nobody was asked about, past the limit on
// that, is private too; and one they may read is the link as it was written.
func TestALinkInsidePastTheTwentyIsStillDecided(t *testing.T) {
	outer := md(strings.Repeat("a [x](/pages/13/view) b\n\n", 20))
	inner := reading(nil, md("in [Kumquat](/pages/7/view) x\n\nin [Durian](/pages/13/view) y"))
	known := map[int64]pages.Embed{7: {Kind: pages.EmbedPrivate}, 13: plan()}
	got := drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: largePlan(inner, false, known), 13: plan()}), largeBlock(), outer)
	if strings.Contains(got, "Kumquat") || strings.Contains(got, "/pages/7/") || strings.Count(got, "Private page") != 1 || strings.Count(got, ">Durian</a>") != 1 {
		t.Errorf("past the 20: %s", got)
	}

	var many strings.Builder
	all := map[int64]pages.Embed{}
	for i := range 250 {
		fmt.Fprintf(&many, "- [Kumquat %d](/pages/%d/view) x\n", i, 7000+i)
		all[int64(7000+i)] = plan()
	}
	got = drawEmbeds(t, embedsOf(false, map[int64]pages.Embed{12: largePlan(reading(nil, md(many.String())), false, all), 13: plan()}), largeBlock(), outer)
	if n, private := strings.Count(got, ">Kumquat "), strings.Count(got, "Private page"); n != 200 || private != 50 {
		t.Errorf("250 pages inside: %d links and %d private boxes, want 200 and 50", n, private)
	}
}

// TestOneBlockLongerThanTheLimitStillShowsItsStart: code is cut at a line, one
// long paragraph at a space, never inside a link; what cannot be cut at all is
// a medium embed, not an empty box.
func TestOneBlockLongerThanTheLimitStillShowsItsStart(t *testing.T) {
	r := reading(nil, md("```\n"+strings.Repeat("&&&&&&&\n", 7000)+"```"))
	if !r.Cut || len(r.HTML) < 100000 || len(r.HTML) > 131072 || !strings.HasSuffix(r.HTML, "&amp;&amp;&amp;&amp;&amp;&amp;&amp;</code></pre></details></div>") {
		t.Errorf("code: %d bytes, …%s", len(r.HTML), r.HTML[max(0, len(r.HTML)-120):])
	}
	balanced(t, "code", r.HTML)
	r = reading(nil, md("# Short\n\n"+strings.Repeat("&&&&&&& ", 7000)))
	if !r.Cut || len(r.HTML) < 100000 || len(r.HTML) > 131072 || !strings.HasSuffix(r.HTML, " &amp;&amp;&amp;&amp;&amp;&amp;&amp;</p></div>") {
		t.Errorf("a paragraph: %d bytes, …%s", len(r.HTML), r.HTML[max(0, len(r.HTML)-120):])
	}
	balanced(t, "a paragraph", r.HTML)
	r = reading(nil, md("start here [Kumquat "+strings.Repeat("&&&&&&& ", 7000)+"](/pages/7/view)"))
	if want := `<div class="mp-block mp-markdown"><p class="my-1">start here</p></div>`; r.HTML != want {
		t.Errorf("a link longer than the limit: %.300s, want %s", r.HTML, want)
	}
	r = reading(nil, md(strings.Repeat("&", 60000)))
	known := embedsOf(false, map[int64]pages.Embed{12: largePlan(r, false, nil)})
	got, want := drawEmbeds(t, known, largeBlock()), drawEmbeds(t, known, pages.Block{Type: pages.BlockPage, Page: 12, Size: "medium"})
	if got != want {
		t.Errorf("nothing that can be cut: %.600s, want the medium embed", got)
	}
}
