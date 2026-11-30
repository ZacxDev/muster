package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestTheOpenButtonCountsPreviewsPlusPages: the one count is the window's
// previews (offers + open) PLUS the session's pages — pairwise distinct
// inputs, so a count of any one of them, or of two, cannot pass — its name
// says each, and its box is one fixed width whatever the count (so a new count
// moves nothing). Nothing to open: no button.
func TestTheOpenButtonCountsPreviewsPlusPages(t *testing.T) {
	b := renderString(t, OpenButton(OpenCounts{Previews: mirror.WindowPreviews{Offered: 2, Open: 1}, Pages: 4}))
	for _, want := range []string{
		`data-preview-count="7"`, `data-open-previews="3"`, `data-open-pages="4"`,
		`aria-label="Open: 1 preview open, 2 servers to preview, 4 pages"`,
		`>7</span>`,
		` w-11 `, ` sm:w-[5.5rem]`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("the button lacks %s:\n%s", want, b)
		}
	}
	// Pages alone, no previews: drawn (no viewer plugin needed).
	if b := renderString(t, OpenButton(OpenCounts{Pages: 5})); !strings.Contains(b, `data-preview-count="5"`) || !strings.Contains(b, `aria-label="Open: 5 pages"`) {
		t.Errorf("pages alone: %s", b)
	}
	// A count past the cap is drawn capped, in the same box.
	big := renderString(t, OpenButton(OpenCounts{Previews: mirror.WindowPreviews{Offered: mirror.MaxPreviewCount}, Pages: 6}))
	if !strings.Contains(big, `>`+previewCount(mirror.MaxPreviewCount+6)+`</span>`) || !strings.Contains(big, ` w-11 `) {
		t.Errorf("past the cap: %s", big)
	}
	if OpenButton(OpenCounts{}) != nil {
		t.Error("a button with nothing to open")
	}
}

// TestThePanelHasPreviewsAndPagesTabsWithoutAPlugin: with pages on and no
// viewer plugin, the slot polls and the panel is drawn — its Previews tab
// saying there is nothing to preview and minting nothing (no mint data), its
// Pages tab reading the session's list — the tabs stored per viewer, in the
// shared swipe's area.
func TestThePanelHasPreviewsAndPagesTabsWithoutAPlugin(t *testing.T) {
	c := &PluginChips{Host: "ws", Session: "main", Window: "@1", PagesOn: true, Pages: 2, Viewer: 9}
	page := renderString(t, MirrorViewPage(MirrorViewView{Host: "ws", Session: "main", Window: "@1", Plugins: c}))
	for _, want := range []string{
		`id="preview-slot"`, `hx-get="` + PreviewButtonPath + `?host=ws&amp;session=main&amp;window=%401"`,
		`id="preview-toggle"`, `data-preview-count="2"`,
		`id="preview-panel"`, `data-pages-src="` + SessionPagesPath + `?host=ws&amp;session=main&amp;window=%401"`,
		`data-tabs-key="session-open:9"`, `data-open-empty="previews"`, NothingToPreview,
		`data-tab="previews"`, `data-tab="pages"`, `data-open-count="pages"`,
		TabSwipeAttr + `="open-tabs"`, `data-page-frame=""`, `sandbox="` + SessionPageSandbox + `"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	for _, not := range []string{`data-mint=`, `data-preview-frame=""`, `data-preview-newtab=""`} {
		if strings.Contains(page, not) {
			t.Errorf("with no viewer plugin the panel draws %s", not)
		}
	}
	// CONTROL: with a viewer plugin the same page draws them.
	c.Chips = []PluginChip{{ID: 4, Label: "Example"}}
	withPlugin := renderString(t, MirrorViewPage(MirrorViewView{Host: "ws", Session: "main", Window: "@1", Plugins: c}))
	for _, want := range []string{`data-mint=`, `data-preview-frame=""`, `data-preview-newtab=""`} {
		if !strings.Contains(withPlugin, want) {
			t.Errorf("CONTROL: with a viewer plugin the panel lacks %s", want)
		}
	}
	// No pages feature and no plugin: nothing at all.
	if page := renderString(t, MirrorViewPage(MirrorViewView{Host: "ws", Session: "main", Window: "@1", Plugins: nil})); strings.Contains(page, `id="preview-slot"`) || strings.Contains(page, `id="preview-panel"`) {
		t.Error("a page with neither draws the slot or the panel")
	}
}

// TestAPanelRowIsThePagesRowWithItsEmbedAttrsOnly: a session's Pages tab
// draws the Pages screen's row (PageRow) — Embed adds exactly
// PageRowEmbedAttrs to its open link, with these literal values, and nothing
// else: stripped of them it is the screen's row byte for byte. The screen's
// row carries none of them. The title is plained and escaped once, by the
// row (the old panel template did it by hand).
func TestAPanelRowIsThePagesRowWithItsEmbedAttrsOnly(t *testing.T) {
	v := PageRowView{ID: 31, Title: "**Launch** <plan>", Maker: "Fern", Versions: 3, Current: 2, Live: true, Replies: 1}
	screen := renderString(t, PageRow(v))
	v.Embed = true
	panel := renderString(t, PageRow(v))
	if want := `data-page-row-open="" data-session-page="31" data-page-embed="/pages/31/view?embed=1" data-page-version="v2" class=`; !strings.Contains(panel, want) {
		t.Errorf("the panel's row lacks %s:\n%s", want, panel)
	}
	for _, a := range PageRowEmbedAttrs {
		if strings.Contains(screen, a+"=") {
			t.Errorf("the screen's row carries the panel's %s:\n%s", a, screen)
		}
		if n := strings.Count(panel, " "+a+"="); n != 1 {
			t.Errorf("the panel's row carries %s %d times, want once", a, n)
		}
	}
	if got := stripEmbedAttrs(panel); got != screen {
		t.Errorf("the panel's row, stripped of PageRowEmbedAttrs, is not the screen's:\n got %s\nwant %s", got, screen)
	}
	if strings.Contains(panel, "<plan>") || strings.Contains(panel, "**") {
		t.Errorf("a title's markup or markdown reached the row:\n%s", panel)
	}
}

// stripEmbedAttrs is markup without any PageRowEmbedAttrs attribute.
func stripEmbedAttrs(markup string) string {
	for _, a := range PageRowEmbedAttrs {
		markup = regexp.MustCompile(` `+regexp.QuoteMeta(a)+`="[^"]*"`).ReplaceAllString(markup, "")
	}
	return markup
}

// TestThePagesFormDrawsTheSessionChipAndThePanelsWayOut: with a session
// filter the form draws its chip in plain words — the session's name, or
// "this session" — whose ✕ is the address given, and carries the filter as
// hidden fields; in the panel, Enter is a live request (submit in the
// trigger) and "See in Pages" links the screen. Without either, none of it.
func TestThePagesFormDrawsTheSessionChipAndThePanelsWayOut(t *testing.T) {
	plain := PagesFilterFormHTML("/pages", PagesFilterView{})
	for _, not := range []string{"data-pages-scope", `type="hidden"`, "data-pages-see-all", ", submit"} {
		if strings.Contains(plain, not) {
			t.Errorf("the plain form carries %s:\n%s", not, plain)
		}
	}
	got := PagesFilterFormHTML("/ui/mirror/session-pages", PagesFilterView{Scope: PagesScopeLabel("Vendor invoice triage"), ScopeClear: "/pages?q=plan",
		ScopeFields: [][2]string{{"host", "ws"}, {"session", "main"}, {"window", "@3"}}, Panel: true, See: "/pages?host=ws&q=plan"})
	for _, want := range []string{
		`hx-trigger="input delay:` + PagesSearchDebounce + `, submit"`,
		`<input type="hidden" name="host" value="ws"><input type="hidden" name="session" value="main"><input type="hidden" name="window" value="@3">`,
		`<a href="/pages?q=plan" hx-boost="false" class="` + PagesScopeClass + `" data-pages-scope aria-label="From Vendor invoice triage: show every page" title="Show every page"><span class="truncate">From Vendor invoice triage</span><span aria-hidden="true">✕</span></a>`,
		`href="/pages?host=ws&amp;q=plan" hx-boost="false" class="` + AsksSearchClearClass + ` self-start" data-pages-see-all>See in Pages</a>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the panel's form lacks %s:\n%s", want, got)
		}
	}
	if l := PagesScopeLabel(""); l != "From this session" {
		t.Errorf("an unnamed session's chip = %q", l)
	}
}
