package pages_test

import (
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestAPagesMarkdownDrawsASiteRelativeLinkAsAnAnchor: a markdown block that
// links another page by its path ([…](/pages/71/view)) is drawn in the page's
// document as an anchor with that href — through the renderer the API wires
// in (ui.MarkdownHTML), not a stub — where it used to be the raw markdown.
// The whole block is pinned.
func TestAPagesMarkdownDrawsASiteRelativeLinkAsAnAnchor(t *testing.T) {
	const a = `" target="_blank" rel="noopener" class="text-accent underline decoration-accent/40 underline-offset-2 hover:text-fg">`
	md := "[Altas →](/pages/71/view) · [Panel →](/pages/76/view)"
	want := `<section class="mp-block mp-markdown"><p class="my-1">` +
		`<a href="/pages/71/view` + a + `Altas →</a> · <a href="/pages/76/view` + a + `Panel →</a>` +
		`</p></section>` + "\n"
	doc := pages.Content(pages.Version{Title: "x", Blocks: []pages.Block{{Type: pages.BlockMarkdown, Text: md}}},
		pages.RenderOptions{Markdown: ui.MarkdownHTML})
	if got := blocksOf(t, doc); got != want {
		t.Errorf("the markdown block\n got  %q\n want %q", got, want)
	}
}
