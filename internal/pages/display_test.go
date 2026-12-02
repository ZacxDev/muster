package pages_test

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// The display blocks (display.go): callout, stats and sections. Every
// expected value below is a literal written from the block's contract, never
// read back from the renderer.

// parseErr is Parse's refusal of raw as a tool is told it ("" when it parses).
func parseErr(raw string) string {
	_, _, err := pages.Parse([]byte(raw))
	if err == nil {
		return ""
	}
	return strings.ReplaceAll(err.Error(), pages.ErrInvalid.Error()+": ", "")
}

func TestTheDisplayBlocksValidate(t *testing.T) {
	r120, r121 := strings.Repeat("t", 120), strings.Repeat("t", 121)
	big := strings.Repeat("x", pages.MaxCalloutBytes+1)
	stat := `{"value":"1","label":"L"}`
	section := `{"title":"T","text":"x"}`
	cases := []struct{ name, raw, want string }{
		// Callout.
		{"a callout", `[{"type":"callout","tone":"warning","title":"Heads up","text":"Read **this**."}]`, ""},
		{"a callout of 120-character title", `[{"type":"callout","tone":"info","title":"` + r120 + `","text":"x"}]`, ""},
		{"every tone", `[{"type":"callout","tone":"info","text":"x"},{"type":"callout","tone":"success","text":"x"},{"type":"callout","tone":"warning","text":"x"},{"type":"callout","tone":"danger","text":"x"}]`, ""},
		{"no tone", `[{"type":"callout","text":"x"}]`, "block 1 (callout): a callout needs a tone: info, success, warning or danger"},
		{"a bad tone", `[{"type":"callout","tone":"notice","text":"x"}]`, `block 1 (callout): tone "notice" is not info, success, warning or danger`},
		{"no text", `[{"type":"callout","tone":"info","title":"T","text":"  "}]`, "block 1 (callout): a callout needs text (markdown)"},
		{"an oversize title", `[{"type":"callout","tone":"info","title":"` + r121 + `","text":"x"}]`, "block 1 (callout): the title is longer than 120 characters"},
		{"a two-line title", `[{"type":"callout","tone":"info","title":"a\nb","text":"x"}]`, "block 1 (callout): the title holds a control or text-direction character (it is one line of plain text)"},
		{"oversize text", `[{"type":"callout","tone":"info","text":"` + big + `"}]`, "block 1 (callout): a callout's text holds at most 8 KiB (put long detail in a sections block)"},
		{"a callout with an id", `[{"type":"callout","id":"c1","tone":"info","text":"x"}]`, "block 1 (callout): a callout block takes no id"},
		{"a callout with items", `[{"type":"callout","tone":"info","text":"x","items":[` + stat + `]}]`, "block 1 (callout): a callout block does not take items"},
		// Stats.
		{"stats", `[{"type":"stats","label":"This week","items":[{"value":"1,284","label":"Signups","change":"+12%","tone":"good"},{"value":"3.1%","label":"Churn","change":"+0.4","tone":"bad"},{"value":"42","label":"Open","change":"0","tone":"neutral"}]}]`, ""},
		{"six stats as a list", `[{"type":"stats","layout":"list","items":[` + strings.Repeat(stat+",", 5) + stat + `]}]`, ""},
		{"seven stats", `[{"type":"stats","items":[` + strings.Repeat(stat+",", 6) + stat + `]}]`, "block 1 (stats): a stats block has at most 6 items (split them into two stats blocks, or use a table)"},
		{"no stats", `[{"type":"stats","label":"x"}]`, "block 1 (stats): a stats block needs items: 1 to 6 tiles of {value, label}"},
		{"a stat without a value", `[{"type":"stats","items":[{"label":"L"}]}]`, "block 1 (stats): item 1 needs a value (e.g. \"42\", \"$1.2k\", \"98%\")"},
		{"a stat without a label", `[{"type":"stats","items":[` + stat + `,{"value":"2"}]}]`, "block 1 (stats): item 2 needs a label (what the value counts)"},
		{"a bad stat tone", `[{"type":"stats","items":[{"value":"1","label":"L","change":"+1","tone":"up"}]}]`, `block 1 (stats): item 1: tone "up" is not good, bad or neutral`},
		{"a stat tone with no change", `[{"type":"stats","items":[{"value":"1","label":"L","tone":"good"}]}]`, "block 1 (stats): item 1: tone colours the change line, and it has none: give change too"},
		{"an oversize value", `[{"type":"stats","items":[{"value":"` + strings.Repeat("9", 25) + `","label":"L"}]}]`, "block 1 (stats): item 1: the value is longer than 24 characters"},
		{"a stat with text", `[{"type":"stats","items":[{"value":"1","label":"L","text":"x"}]}]`, "block 1 (stats): item 1: a stats item takes value, label, change and tone, not text"},
		{"a stats layout of rows", `[{"type":"stats","layout":"rows","items":[` + stat + `]}]`, `block 1 (stats): layout "rows" is not grid or list`},
		{"an oversize stats label", `[{"type":"stats","label":"` + r121 + `","items":[` + stat + `]}]`, "block 1 (stats): the label is longer than 120 characters"},
		// Sections.
		{"sections", `[{"type":"sections","items":[{"title":"What changed","text":"- a","open":true},` + section + `]}]`, ""},
		{"thirty sections", `[{"type":"sections","items":[` + strings.Repeat(section+",", 29) + section + `]}]`, ""},
		{"empty sections", `[{"type":"sections","items":[]}]`, "block 1 (sections): a sections block needs items: 1 to 30 sections of {title, text}"},
		{"thirty-one sections", `[{"type":"sections","items":[` + strings.Repeat(section+",", 30) + section + `]}]`, "block 1 (sections): a sections block has at most 30 items"},
		{"a section without a title", `[{"type":"sections","items":[{"text":"x"}]}]`, "block 1 (sections): item 1 needs a title (the line a reader taps to open it)"},
		{"a section without text", `[{"type":"sections","items":[{"title":"T"}]}]`, "block 1 (sections): item 1 needs text (markdown)"},
		{"an oversize section title", `[{"type":"markdown","text":"x"},{"type":"sections","items":[{"title":"` + r121 + `","text":"x"}]}]`, "block 2 (sections): item 1: the title is longer than 120 characters"},
		{"a section with a value", `[{"type":"sections","items":[{"title":"T","text":"x","value":"1"}]}]`, "block 1 (sections): item 1: a sections item takes title, text and open, not value"},
		{"sections with a label", `[{"type":"sections","label":"L","items":[` + section + `]}]`, "block 1 (sections): a sections block does not take label"},
		// The other items refuse the display items' fields.
		{"a gallery item with a value", `[{"type":"gallery","id":"g","items":[{"asset":"asset:AAAAAAAAAAAAAAAAAAAAAA","value":"1"}]}]`,
			"block 1 (gallery): item 1: a gallery's item takes asset, caption and group only (value is a stats or sections item's)"},
		{"a review item with text", `[{"type":"review","id":"r","items":[{"id":"a","title":"A","body":"b","text":"x"}]}]`,
			"block 1 (review): item 1: a review's item takes id, group, title, body and meta (text is a stats or sections item's)"},
		{"a markdown block with a tone", `[{"type":"markdown","text":"x","tone":"info"}]`, "block 1 (markdown): a markdown block does not take tone"},
	}
	for _, c := range cases {
		if got := parseErr(c.raw); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
}

// display renders blocks through the real renderer the server wires in
// (ui.MarkdownHTML) and returns the blocks' markup.
func display(t *testing.T, raw string) string {
	t.Helper()
	blocks, _, err := pages.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return blocksOf(t, pages.Content(pages.Version{Title: "x", Blocks: blocks}, pages.RenderOptions{Markdown: ui.MarkdownHTML}))
}

const warnIcon = `<svg class="mp-callout-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
	`<path d="M8 1.9 14.9 13.8H1.1z"/><path d="M8 6.4v3.4M8 11.6v.2"/></svg>`

func TestACalloutIsANoteWithItsToneInWords(t *testing.T) {
	got := display(t, `[{"type":"callout","tone":"warning","title":"<script>alert(1)</script> & co","text":"Plain words. [x](javascript:alert(1))"}]`)
	want := `<section class="mp-block mp-callout mp-tone-warning" role="note">` + warnIcon +
		`<div class="mp-callout-body"><p class="mp-callout-title"><span class="mp-sr">Warning:</span> &lt;script&gt;alert(1)&lt;/script&gt; &amp; co</p>` +
		`<div class="mp-markdown"><p class="my-1">Plain words. [x](javascript:alert(1))</p></div></div></section>` + "\n"
	if got != want {
		t.Errorf("the callout\n got  %q\n want %q", got, want)
	}
	if strings.Contains(got, `href="javascript`) || strings.Contains(got, "<script") {
		t.Errorf("the callout let markup through: %q", got)
	}
	// Without a title the tone's word is still read first.
	got = display(t, `[{"type":"callout","tone":"danger","text":"Gone."}]`)
	if want := `<div class="mp-callout-body"><p class="mp-sr">Danger:</p><div class="mp-markdown"><p class="my-1">Gone.</p></div></div>`; !strings.Contains(got, want) {
		t.Errorf("an untitled danger callout\n got  %q\n want it to hold %q", got, want)
	}
	// Each tone is its own word and its own icon shape.
	words := map[string]string{"info": "Note:", "success": "Success:", "warning": "Warning:", "danger": "Danger:"}
	icons := map[string]bool{}
	for tone, word := range words {
		got := display(t, `[{"type":"callout","tone":"`+tone+`","text":"x"}]`)
		if !strings.Contains(got, `<p class="mp-sr">`+word+`</p>`) || !strings.Contains(got, ` mp-tone-`+tone+`"`) {
			t.Errorf("a %s callout does not say %q: %q", tone, word, got)
		}
		icons[got[strings.Index(got, "<svg"):strings.Index(got, "</svg>")]] = true
	}
	if len(icons) != 4 {
		t.Errorf("the four tones draw %d different icons, want 4", len(icons))
	}
}

func TestStatsAreADescriptionListOfTiles(t *testing.T) {
	got := display(t, `[{"type":"stats","label":"<b>Week</b>","items":[`+
		`{"value":"<script>x</script>","label":"Sign<ups>","change":"+12%","tone":"good"},`+
		`{"value":"3.1%","label":"Churn","change":"+0.4","tone":"bad"},`+
		`{"value":"7","label":"Flat","change":"0","tone":"neutral"},`+
		`{"value":"42","label":"Open"}]}]`)
	const svg = `<svg class="mp-stat-arrow" viewBox="0 0 12 12" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">`
	up, down := svg+`<path d="M6 10V2M2.5 5.5 6 2l3.5 3.5"/></svg>`, svg+`<path d="M6 2v8M2.5 6.5 6 10l3.5-3.5"/></svg>`
	want := `<section class="mp-block mp-stats mp-stats-grid"><p class="mp-label">&lt;b&gt;Week&lt;/b&gt;</p><dl class="mp-stats-tiles">` +
		`<div class="mp-stat"><dt>Sign&lt;ups&gt;</dt><dd class="mp-stat-value">&lt;script&gt;x&lt;/script&gt;</dd><dd class="mp-stat-change mp-stat-good">` + up + `+12% <span class="mp-sr">(good)</span></dd></div>` +
		`<div class="mp-stat"><dt>Churn</dt><dd class="mp-stat-value">3.1%</dd><dd class="mp-stat-change mp-stat-bad">` + down + `+0.4 <span class="mp-sr">(bad)</span></dd></div>` +
		`<div class="mp-stat"><dt>Flat</dt><dd class="mp-stat-value">7</dd><dd class="mp-stat-change">0</dd></div>` +
		`<div class="mp-stat"><dt>Open</dt><dd class="mp-stat-value">42</dd></div>` +
		`</dl></section>` + "\n"
	if got != want {
		t.Errorf("the stats\n got  %q\n want %q", got, want)
	}
	if got := display(t, `[{"type":"stats","layout":"list","items":[{"value":"1","label":"L"}]}]`); !strings.HasPrefix(got, `<section class="mp-block mp-stats mp-stats-list"><dl class="mp-stats-tiles">`) {
		t.Errorf("a list layout: %q", got)
	}
}

func TestSectionsAreDetailsClosedUnlessOpen(t *testing.T) {
	got := display(t, `[{"type":"sections","items":[`+
		`{"title":"<i>What</i> changed","text":"- one\n- two","open":true},`+
		`{"title":"Log","text":"See [it](javascript:alert(1))."}]}]`)
	want := `<section class="mp-block mp-sections">` +
		`<details class="mp-section" open><summary>&lt;i&gt;What&lt;/i&gt; changed</summary><div class="mp-section-body"><div class="mp-markdown">` +
		`<ul class="my-1 list-disc space-y-0.5 pl-5"><li>one</li><li>two</li></ul></div></div></details>` +
		`<details class="mp-section"><summary>Log</summary><div class="mp-section-body"><div class="mp-markdown">` +
		`<p class="my-1">See [it](javascript:alert(1)).</p></div></div></details>` +
		`</section>` + "\n"
	if got != want {
		t.Errorf("the sections\n got  %q\n want %q", got, want)
	}
}

// TestTheDisplayBlocksAreScriptFree: a version of display blocks (and
// markdown) holds no html block, so its owner's view is script-free; one html
// block beside them still makes it not.
func TestTheDisplayBlocksAreScriptFree(t *testing.T) {
	blocks, _, err := pages.Parse([]byte(`[{"type":"markdown","text":"x"},{"type":"callout","tone":"info","text":"x"},` +
		`{"type":"stats","items":[{"value":"1","label":"L"}]},{"type":"sections","items":[{"title":"T","text":"x"}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	if pages.HasHTML(blocks) {
		t.Error("display blocks count as html")
	}
	if pages.UploadTarget(blocks, pages.CustomComponent) {
		t.Error("display blocks take a custom upload")
	}
	if !pages.HasHTML(append(blocks, pages.Block{Type: pages.BlockHTML, HTML: "<p>x</p>"})) {
		t.Error("an html block beside them is not html (the control)")
	}
	if keys := pages.KeepKeys(pages.Version{Version: 1, Blocks: blocks}); len(keys) != 0 {
		t.Errorf("display blocks keep %q", keys)
	}
	if notes := pages.ThemeNotes(blocks); notes != nil {
		t.Errorf("display blocks have theme notes: %q", notes)
	}
	doc := pages.Content(pages.Version{Title: "x", Blocks: blocks}, pages.RenderOptions{Markdown: ui.MarkdownHTML})
	if !strings.Contains(doc, ".mp-callout{") {
		t.Error("a page of display blocks carries no display styles")
	}
	if plain := pages.Content(pages.Version{Title: "x", Blocks: blocks[:1]}, pages.RenderOptions{Markdown: ui.MarkdownHTML}); strings.Contains(plain, ".mp-callout{") {
		t.Error("a markdown-only page carries the display styles")
	}
}

// TestADisplayBlocksMarkdownRefersToAssets: an asset in a callout's or a
// section's markdown is one the version refers to (AssetRefs), so it is
// served and drawn as in a markdown block; a stats block's words refer to
// none.
func TestADisplayBlocksMarkdownRefersToAssets(t *testing.T) {
	a, b, c := strings.Repeat("A", 22), strings.Repeat("B", 22), strings.Repeat("C", 22)
	blocks := []pages.Block{
		{Type: pages.BlockCallout, Tone: "info", Text: "![a](asset:" + a + ")"},
		{Type: pages.BlockSections, Items: []pages.GalleryItem{{Title: "T", Text: "x"}, {Title: "U", Text: "![b](asset:" + b + ")"}}},
		{Type: pages.BlockStats, Items: []pages.GalleryItem{{Value: "asset:" + c, Label: "L"}}},
	}
	got := pages.AssetRefs(blocks)
	if strings.Join(got, ",") != a+","+b {
		t.Errorf("AssetRefs: %q, want [%s %s]", got, a, b)
	}
}
