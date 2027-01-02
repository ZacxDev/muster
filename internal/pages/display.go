package pages

import (
	"html"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// THE DISPLAY BLOCKS (docs/pages.md "Showing information"): read-only blocks
// that show information in a shape a reader scans, rather than as prose.
//
//   - callout: a tinted box with an icon per tone (info, success, warning,
//     danger), an optional one-line title and markdown text. The tone is
//     never colour alone: the icon differs per tone and a visually-hidden
//     word ("Warning:") is read before the rest.
//   - stats: 1 to MaxStatsItems tiles, each a big value, a small label and
//     an optional change line (its tone good or bad tints it and draws an
//     arrow up or down, never colour alone; neutral neither),
//     drawn as a <dl>. layout "list" draws them as key/value rows instead.
//   - sections: collapsible sections, each a native <details>: its title the
//     <summary> (a keyboard control of its own), its text markdown. Closed
//     unless open.
//
// They take no id and send nothing, so they are neither components nor
// script: a version of them alone is script-free (HasHTML false). Every
// title, label, value and change is plain text, escaped; only a callout's and
// a section's text is markdown, through the same renderer as a markdown block
// (markdownWithAssets), so an asset or data: image draws there as it does in
// a markdown block, and a link is the renderer's own.
// ---------------------------------------------------------------------------

// A callout's tones (Block.Tone).
const (
	CalloutInfo    = "info"
	CalloutSuccess = "success"
	CalloutWarning = "warning"
	CalloutDanger  = "danger"
)

// calloutTones is every tone, in the order an error names them.
var calloutTones = []string{CalloutInfo, CalloutSuccess, CalloutWarning, CalloutDanger}

// A stats tile's change tones (GalleryItem.Tone).
const (
	StatGood    = "good"
	StatBad     = "bad"
	StatNeutral = "neutral"
)

// A stats block's layouts (Block.Layout): tiles (the default) or key/value
// rows.
const (
	StatsGrid = "grid"
	StatsList = "list"
)

// displayItemField is the first field of it that only a stats or sections
// item reads, or "" when it sets none: a gallery's and a review's item refuse
// it.
func displayItemField(it GalleryItem) string {
	switch {
	case it.Value != "":
		return "value"
	case it.Label != "":
		return "label"
	case it.Change != "":
		return "change"
	case it.Tone != "":
		return "tone"
	case it.Text != "":
		return "text"
	case it.Open:
		return "open"
	}
	return ""
}

// itemFields is the names of the fields it sets, in a fixed order.
func itemFields(it GalleryItem) []string {
	var out []string
	add := func(name string, set bool) {
		if set {
			out = append(out, name)
		}
	}
	add("asset", it.Asset != "")
	add("caption", it.Caption != "")
	add("group", it.Group != "")
	add("id", it.ID != "")
	add("title", it.Title != "")
	add("body", it.Body != nil)
	add("meta", it.Meta != "")
	add("value", it.Value != "")
	add("label", it.Label != "")
	add("change", it.Change != "")
	add("tone", it.Tone != "")
	add("text", it.Text != "")
	add("open", it.Open)
	add("start", it.Start != nil)
	return out
}

// onlyItemFields refuses an item of a typ block that sets a field outside
// takes (named "value, label, change and tone" in the error).
func onlyItemFields(typ string, i int, it GalleryItem, takes []string, said string) error {
	for _, f := range itemFields(it) {
		if !contains(takes, f) {
			return invalid("item %d: a %s item takes %s, not %s", i+1, typ, said, f)
		}
	}
	return nil
}

// plainText checks one plain-text line of a display block: trimmed, at most
// max characters, no control or text-direction character. what names it in
// an error ("the title", "item 2: the value").
func plainText(s *string, max int, what string) error {
	*s = strings.TrimSpace(*s)
	switch {
	case utf8.RuneCountInString(*s) > max:
		return invalid("%s is longer than %d characters", what, max)
	case !plainLine(*s):
		return invalid("%s holds a control or text-direction character (it is one line of plain text)", what)
	}
	return nil
}

func validateCallout(b *Block) error {
	switch {
	case b.Tone == "":
		return invalid("a callout needs a tone: info, success, warning or danger")
	case !contains(calloutTones, b.Tone):
		return invalid("tone %q is not info, success, warning or danger", b.Tone)
	}
	if err := plainText(&b.Title, MaxDisplayTitleRunes, "the title"); err != nil {
		return err
	}
	if strings.TrimSpace(b.Text) == "" {
		return invalid("a callout needs text (markdown)")
	}
	if len(b.Text) > MaxCalloutBytes {
		return invalid("a callout's text holds at most %d KiB (put long detail in a sections block)", MaxCalloutBytes>>10)
	}
	return nil
}

func validateStats(b *Block) error {
	switch {
	case len(b.Items) == 0:
		return invalid("a stats block needs items: 1 to %d tiles of {value, label}", MaxStatsItems)
	case len(b.Items) > MaxStatsItems:
		return invalid("a stats block has at most %d items (split them into two stats blocks, or use a table)", MaxStatsItems)
	}
	if err := plainText(&b.Label, MaxDisplayTitleRunes, "the label"); err != nil {
		return err
	}
	switch b.Layout {
	case "", StatsGrid, StatsList:
	default:
		return invalid("layout %q is not grid or list", b.Layout)
	}
	for i := range b.Items {
		it := &b.Items[i]
		if err := onlyItemFields("stats", i, *it, []string{"value", "label", "change", "tone"}, "value, label, change and tone"); err != nil {
			return err
		}
		at := func(what string) string { return "item " + strconv.Itoa(i+1) + ": " + what }
		if err := plainText(&it.Value, MaxStatValueRunes, at("the value")); err != nil {
			return err
		}
		if err := plainText(&it.Label, MaxStatLabelRunes, at("the label")); err != nil {
			return err
		}
		if err := plainText(&it.Change, MaxStatChangeRunes, at("the change")); err != nil {
			return err
		}
		switch {
		case it.Value == "":
			return invalid("item %d needs a value (e.g. \"42\", \"$1.2k\", \"98%%\")", i+1)
		case it.Label == "":
			return invalid("item %d needs a label (what the value counts)", i+1)
		case it.Tone != "" && it.Tone != StatGood && it.Tone != StatBad && it.Tone != StatNeutral:
			return invalid("item %d: tone %q is not good, bad or neutral", i+1, it.Tone)
		case it.Tone != "" && it.Change == "":
			return invalid("item %d: tone colours the change line, and it has none: give change too", i+1)
		}
	}
	return nil
}

func validateSections(b *Block) error {
	switch {
	case len(b.Items) == 0:
		return invalid("a sections block needs items: 1 to %d sections of {title, text}", MaxSectionItems)
	case len(b.Items) > MaxSectionItems:
		return invalid("a sections block has at most %d items", MaxSectionItems)
	}
	for i := range b.Items {
		it := &b.Items[i]
		if err := onlyItemFields("sections", i, *it, []string{"title", "text", "open"}, "title, text and open"); err != nil {
			return err
		}
		if err := plainText(&it.Title, MaxDisplayTitleRunes, "item "+strconv.Itoa(i+1)+": the title"); err != nil {
			return err
		}
		switch {
		case it.Title == "":
			return invalid("item %d needs a title (the line a reader taps to open it)", i+1)
		case strings.TrimSpace(it.Text) == "":
			return invalid("item %d needs text (markdown)", i+1)
		case len(it.Text) > MaxMarkdownBytes:
			return invalid("item %d: its text holds at most %d KiB", i+1, MaxMarkdownBytes>>10)
		}
	}
	return nil
}

// HasDisplay reports whether blocks hold a display block (so the content
// document carries displayCSS).
func HasDisplay(blocks []Block) bool {
	for _, b := range blocks {
		switch b.Type {
		case BlockCallout, BlockStats, BlockSections:
			return true
		}
	}
	return false
}

// displayMarkdown is a display block's markdown, drawn as a markdown block's
// is (markdownWithAssets; the source as text without a renderer), inside an
// .mp-markdown so the renderer's classes have their rules.
func displayMarkdown(text string, o RenderOptions) string {
	if o.Markdown == nil {
		return `<div class="mp-markdown"><pre>` + html.EscapeString(text) + `</pre></div>`
	}
	return `<div class="mp-markdown">` + markdownWithAssets(text, o) + `</div>`
}

// calloutWords is each tone's word for a screen reader, read before the
// callout's title and text.
var calloutWords = map[string]string{CalloutInfo: "Note", CalloutSuccess: "Success", CalloutWarning: "Warning", CalloutDanger: "Danger"}

// calloutIcons is each tone's icon: a different shape per tone, so the tone
// is not told by colour alone. Decorative (aria-hidden): the word says it.
var calloutIcons = map[string]string{
	CalloutInfo:    `<circle cx="8" cy="8" r="6.5"/><path d="M8 7.5v4M8 4.9v.2"/>`,
	CalloutSuccess: `<circle cx="8" cy="8" r="6.5"/><path d="m5.3 8.2 1.9 1.9 3.6-3.9"/>`,
	CalloutWarning: `<path d="M8 1.9 14.9 13.8H1.1z"/><path d="M8 6.4v3.4M8 11.6v.2"/>`,
	CalloutDanger:  `<path d="M5.3 1.5h5.4l3.8 3.8v5.4l-3.8 3.8H5.3l-3.8-3.8V5.3z"/><path d="m5.9 5.9 4.2 4.2m0-4.2-4.2 4.2"/>`,
}

// renderCallout is a callout: role="note", its icon, the tone's word (hidden
// but for a screen reader), the title and the markdown.
func renderCallout(b Block, o RenderOptions) string {
	esc := html.EscapeString
	word := `<span class="mp-sr">` + calloutWords[b.Tone] + `:</span>`
	head := `<p class="mp-sr">` + calloutWords[b.Tone] + `:</p>`
	if b.Title != "" {
		head = `<p class="mp-callout-title">` + word + ` ` + esc(b.Title) + `</p>`
	}
	return `<section class="mp-block mp-callout mp-tone-` + b.Tone + `" role="note">` +
		`<svg class="mp-callout-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
		calloutIcons[b.Tone] + `</svg><div class="mp-callout-body">` + head + displayMarkdown(b.Text, o) + `</div></section>`
}

// statWords is a change tone's word for a screen reader, after the change.
var statWords = map[string]string{StatGood: "good", StatBad: "bad"}

// statArrows is a change tone's mark for a sighted reader, before the change:
// an arrow up for good, down for bad (neutral has none), so the tone is not
// told by colour alone. Decorative: statWords says it to a screen reader.
var statArrows = map[string]string{
	StatGood: `<svg class="mp-stat-arrow" viewBox="0 0 12 12" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M6 10V2M2.5 5.5 6 2l3.5 3.5"/></svg>`,
	StatBad:  `<svg class="mp-stat-arrow" viewBox="0 0 12 12" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M6 2v8M2.5 6.5 6 10l3.5-3.5"/></svg>`,
}

// renderStats is a stats block: its label, then one <dl> of tiles, each a
// <div> of its label (<dt>) and its value and change (<dd>s). The tile draws
// the value first and big (CSS order); the document order keeps a screen
// reader's "label, value".
func renderStats(b Block) string {
	esc := html.EscapeString
	layout := b.Layout
	if layout == "" {
		layout = StatsGrid
	}
	var out strings.Builder
	out.WriteString(`<section class="mp-block mp-stats mp-stats-` + layout + `">`)
	if b.Label != "" {
		out.WriteString(`<p class="mp-label">` + esc(b.Label) + `</p>`)
	}
	out.WriteString(`<dl class="mp-stats-tiles">`)
	for _, it := range b.Items {
		out.WriteString(`<div class="mp-stat"><dt>` + esc(it.Label) + `</dt><dd class="mp-stat-value">` + esc(it.Value) + `</dd>`)
		if it.Change != "" {
			tone, arrow, sr := "", "", ""
			if it.Tone == StatGood || it.Tone == StatBad {
				tone = ` mp-stat-` + it.Tone
				arrow = statArrows[it.Tone]
				sr = ` <span class="mp-sr">(` + statWords[it.Tone] + `)</span>`
			}
			out.WriteString(`<dd class="mp-stat-change` + tone + `">` + arrow + esc(it.Change) + sr + `</dd>`)
		}
		out.WriteString(`</div>`)
	}
	out.WriteString(`</dl></section>`)
	return out.String()
}

// renderSections is a sections block: one native <details> per section, its
// title the <summary> (focusable, Enter and Space toggle it, with the page's
// focus ring), open only when the section says so.
func renderSections(b Block, o RenderOptions) string {
	esc := html.EscapeString
	var out strings.Builder
	out.WriteString(`<section class="mp-block mp-sections">`)
	for _, it := range b.Items {
		open := ""
		if it.Open {
			open = " open"
		}
		out.WriteString(`<details class="mp-section"` + open + `><summary>` + esc(it.Title) + `</summary><div class="mp-section-body">` +
			displayMarkdown(it.Text, o) + `</div></details>`)
	}
	out.WriteString(`</section>`)
	return out.String()
}

// displayCSS is the display blocks' styles, in the theme's tokens only
// (contentCSS's short names over the palette's --mu-* roles), so the
// instance's theme and the light palette recolour them as every block.
// A callout's tones are the palette's status roles (info the accent).
const displayCSS = `.mp-sr{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}
.mp-callout{display:flex;align-items:flex-start;gap:10px;padding:12px 14px;border:1px solid var(--mp-tone);border-left-width:4px;border-radius:12px;background:var(--mp-tone-bg);color:var(--fg)}
.mp-tone-info{--mp-tone:var(--accent);--mp-tone-bg:var(--s1)}
.mp-tone-success{--mp-tone:rgb(var(--mu-st-complete-fg));--mp-tone-bg:rgb(var(--mu-st-complete-bg))}
.mp-tone-warning{--mp-tone:rgb(var(--mu-st-warning-fg));--mp-tone-bg:rgb(var(--mu-st-warning-bg))}
.mp-tone-danger{--mp-tone:rgb(var(--mu-st-error-fg));--mp-tone-bg:rgb(var(--mu-st-error-bg))}
.mp-callout-icon{flex:none;width:20px;height:20px;margin-top:2px;color:var(--mp-tone)}
.mp-callout-body{flex:1;min-width:0}.mp-callout-title{margin:0 0 4px;font-weight:600}
.mp-stats .mp-label{margin:0 0 10px}
.mp-stats-tiles{margin:0;display:grid;grid-template-columns:repeat(auto-fit,minmax(8.5rem,1fr));gap:12px}
.mp-stat{display:flex;flex-direction:column;gap:2px;min-width:0;padding:12px 14px;border:1px solid var(--line);border-radius:12px;background:var(--s1)}
.mp-stat dt{order:2;font-size:14px;color:var(--fg2);overflow-wrap:anywhere}.mp-stat dd{margin:0}
.mp-stat-value{order:1;font-size:1.75em;font-weight:700;line-height:1.15;overflow-wrap:anywhere}
.mp-stat-change{order:3;font-size:14px;color:var(--fg2)}.mp-stat-good{color:var(--good)}.mp-stat-bad{color:var(--bad)}
.mp-stat-arrow{width:.9em;height:.9em;margin-right:3px;vertical-align:-.1em}
.mp-stats-list .mp-stats-tiles{grid-template-columns:1fr;gap:0;border:1px solid var(--line);border-radius:12px;background:var(--s1)}
.mp-stats-list .mp-stat{flex-direction:row;flex-wrap:wrap;align-items:baseline;gap:2px 12px;border:0;border-radius:0;background:none}
.mp-stats-list .mp-stat+.mp-stat{border-top:1px solid var(--line)}
.mp-stats-list .mp-stat dt{order:1;flex:1 1 8rem;font-size:inherit;color:var(--fg)}.mp-stats-list .mp-stat-value{order:2;font-size:inherit;font-weight:600}
.mp-sections{border:1px solid var(--line);border-radius:12px}
.mp-section+.mp-section{border-top:1px solid var(--line)}
.mp-section>summary{display:flex;align-items:center;gap:10px;min-height:44px;padding:8px 14px;font-weight:600;cursor:pointer;list-style:none;border-radius:11px}
.mp-section>summary::-webkit-details-marker{display:none}
.mp-section>summary::before{content:"";flex:none;width:.45em;height:.45em;margin:0 .1em;border:solid var(--fg2);border-width:0 2px 2px 0;transform:rotate(-45deg);transition:transform .15s}
.mp-section[open]>summary::before{transform:rotate(45deg)}
.mp-section>summary:hover{background:var(--s1)}.mp-section>summary:focus-visible{outline:2px solid var(--accent);outline-offset:-2px}
.mp-section-body{padding:4px 14px 14px}`
