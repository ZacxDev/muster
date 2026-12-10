package ui

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// renderChiefChip renders RenderChiefContextChip on surface and parses it.
func renderChiefChip(t *testing.T, surface ChatSurface, tokens, window int64, model string) (string, *html.Node) {
	t.Helper()
	var b bytes.Buffer
	if err := RenderChiefContextChip(&b, surface, tokens, window, model); err != nil {
		t.Fatal(err)
	}
	return b.String(), parseFragment(t, b.String())
}

// TestTheChiefContextChipShowsTheModelAndTheShare: the context answer is the
// mirror view's chip, filled: the model's name (its provider prefix dropped)
// and the share of a known window — the count when none is known — tinted
// warn from 70% and danger from 90%; and, out of band into the popover drawn
// with the page, the exact readout NAMING THE MODEL (its whole id) with the
// tokens and the window. On the page it also fills the ⓘ's "Latest turn" row
// with the model; with no model known, the chip has no name and the row is
// not sent. The panel's answer is its own ids, and no ⓘ row. Every figure is
// fixture data, pairwise distinct, none on a threshold. RED at the base: no
// such renderer (the bar's meter showed a share and never the model).
func TestTheChiefContextChipShowsTheModelAndTheShare(t *testing.T) {
	for _, c := range []struct {
		name                 string
		tokens, window       int64
		model                string
		chipName, count, lvl string
		detail               string
	}{
		{"a known window", 76_400, 200_000, "claude-fixture-sonnet-7", "claude-fixture-sonnet-7", "38%", "", "claude-fixture-sonnet-7 — 76,400 of 200,000 tokens (38%)"},
		{"past the warning share", 151_234, 200_000, "claude-fixture-sonnet-7", "claude-fixture-sonnet-7", "76%", ContextLevelWarn, "claude-fixture-sonnet-7 — 151,234 of 200,000 tokens (76%)"},
		{"past the danger share", 187_654, 200_000, "claude-fixture-sonnet-7", "claude-fixture-sonnet-7", "94%", ContextLevelDanger, "claude-fixture-sonnet-7 — 187,654 of 200,000 tokens (94%)"},
		{"a provider prefix", 41_234, 128_000, "openrouter/vendor-z/m-1", "m-1", "32%", "", "openrouter/vendor-z/m-1 — 41,234 of 128,000 tokens (32%)"},
		{"no window known", 76_400, 0, "claude-fixture-sonnet-7", "claude-fixture-sonnet-7", "76k", "", "claude-fixture-sonnet-7 — 76,400 tokens"},
		{"no model known", 371_600, 1_000_000, "", "", "37%", "", "371,600 of 1,000,000 tokens (37%)"},
	} {
		markup, doc := renderChiefChip(t, ChatSurfacePage, c.tokens, c.window, c.model)
		chip := byID(doc, "chief-context-chip")
		if chip == nil || chip.Data != "button" || attrOf(chip, "type") != "button" || attrOf(chip, "popovertarget") != "chief-context-detail" {
			t.Errorf("%s: no chip button opening the popover: %s", c.name, markup)
			continue
		}
		if _, hidden := nodeAttr(chip, "hidden"); hidden {
			t.Errorf("%s: the chip is drawn hidden", c.name)
		}
		if got := attrOf(chip, "data-level"); got != c.lvl {
			t.Errorf("%s: level %q, want %q", c.name, got, c.lvl)
		}
		nameEl, sep := findAttr(chip, "data-ctx-name"), findAttr(chip, "data-ctx-sep")
		_, nameHidden := nodeAttr(nameEl, "hidden")
		_, sepHidden := nodeAttr(sep, "hidden")
		if nodeText(nameEl) != c.chipName || nameHidden != (c.chipName == "") || sepHidden != (c.chipName == "") {
			t.Errorf("%s: name %q (hidden %v, sep hidden %v), want %q", c.name, nodeText(nameEl), nameHidden, sepHidden, c.chipName)
		}
		if got := nodeText(findAttr(chip, "data-ctx-count")); got != c.count {
			t.Errorf("%s: count %q, want %q", c.name, got, c.count)
		}
		if got := attrOf(chip, "title"); got != c.detail {
			t.Errorf("%s: tooltip %q, want %q", c.name, got, c.detail)
		}
		pop := byID(doc, "chief-context-detail")
		if pop == nil || attrOf(pop, "hx-swap-oob") != "innerHTML" {
			t.Errorf("%s: the popover's content is not sent out of band: %s", c.name, markup)
			continue
		}
		if got := nodeText(findAttr(pop, "data-ctx-detail")); got != c.detail {
			t.Errorf("%s: the popover reads %q, want %q", c.name, got, c.detail)
		}
		if got := nodeText(findAttr(pop, "data-ctx-how")); got != ChiefContextTitle {
			t.Errorf("%s: the popover's how %q", c.name, got)
		}
		ran := byID(doc, "chief-chat-info-ran")
		if c.model == "" {
			if ran != nil {
				t.Errorf("%s: the ⓘ's latest-turn row is sent with no model", c.name)
			}
			continue
		}
		if ran == nil || attrOf(ran, "hx-swap-oob") != "true" || attrOf(findAttr(ran, "data-chief-info-ran"), "data-chief-info-ran") != c.model {
			t.Errorf("%s: the ⓘ's latest-turn row does not name %q", c.name, c.model)
		} else if _, hidden := nodeAttr(ran, "hidden"); hidden {
			t.Errorf("%s: the ⓘ's latest-turn row is sent hidden", c.name)
		}
	}
	// The panel: its own ids, no ⓘ row.
	markup, doc := renderChiefChip(t, ChatSurfaceChiefPanel, 76_400, 200_000, "claude-fixture-sonnet-7")
	if chip := byID(doc, "chief-panel-context-chip"); chip == nil || attrOf(chip, "popovertarget") != "chief-panel-context-detail" ||
		byID(doc, "chief-panel-context-detail") == nil || byID(doc, "chief-context-chip") != nil || byID(doc, "chief-chat-info-ran") != nil {
		t.Errorf("the panel's chip: %s", markup)
	}
}

// TestAModelsShortLabelDropsItsPrefixesAndSuffixes: the chip's phone label
// (contextModelShort) is the model without its vendor prefix, a bracketed
// window suffix, a date suffix and "claude-" — pinned on literal ids, each
// shape once, and a name that has none of them kept whole.
func TestAModelsShortLabelDropsItsPrefixesAndSuffixes(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"claude-opus-5-5", "opus-5-5"},
		{"claude-sonnet-5-5-20261001", "sonnet-5-5"},
		{"claude-opus-5-5[1m]", "opus-5-5"},
		{"claude-haiku-4-5-20251001", "haiku-4-5"},
		{"anthropic/claude-sonnet-5-5", "sonnet-5-5"},
		{"openrouter/deepseek/deepseek-v4.1-flash", "deepseek-v4.1-flash"},
		{"vertex/claude-opus-5-5@20261001", "opus-5-5"},
		{"sonnet", "sonnet"},
		{"fixture-model-v4.1-flash", "fixture-model-v4.1-flash"},
		// Not a date: seven digits, or letters.
		{"model-1234567", "model-1234567"},
		{"model-2026100x", "model-2026100x"},
		// "claude" alone is a name, not a prefix.
		{"claude", "claude"},
		{"", ""},
	} {
		if got := contextModelShort(c.in); got != c.want {
			t.Errorf("contextModelShort(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestTheChipShowsTheShortLabelOnAPhone: a model with a shorter label draws
// it below `sm` and the name from `sm` up (one element per width); the
// popover and the tooltip keep the whole id. A model that is its own short
// label draws the one name part.
func TestTheChipShowsTheShortLabelOnAPhone(t *testing.T) {
	markup, doc := renderChiefChip(t, ChatSurfacePage, 76_400, 200_000, "claude-sonnet-5-5-20261001")
	chip := byID(doc, "chief-context-chip")
	short, name := findAttr(chip, "data-ctx-short"), findAttr(chip, "data-ctx-name")
	if short == nil || nodeText(short) != "sonnet-5-5" || !nodeHasClass(short, "sm:hidden") {
		t.Errorf("no phone label: %s", markup)
	}
	if name == nil || nodeText(name) != "claude-sonnet-5-5-20261001" || !nodeHasClass(name, "max-sm:hidden") {
		t.Errorf("no desktop name: %s", markup)
	}
	if got := nodeText(findAttr(byID(doc, "chief-context-detail"), "data-ctx-detail")); !strings.HasPrefix(got, "claude-sonnet-5-5-20261001 — ") {
		t.Errorf("the popover does not keep the whole id: %q", got)
	}
	_, doc = renderChiefChip(t, ChatSurfacePage, 76_400, 200_000, "sonnet")
	chip = byID(doc, "chief-context-chip")
	if findAttr(chip, "data-ctx-short") != nil || nodeText(findAttr(chip, "data-ctx-name")) != "sonnet" || nodeHasClass(findAttr(chip, "data-ctx-name"), "max-sm:hidden") {
		t.Errorf("a model that is its own short label is drawn twice")
	}
}

// TestTheChiefChipIsTheMirrorViewsChip:one chip, two fillers — the chief's
// button carries exactly the mirror view's classes but for its width cap, and
// its popover exactly the mirror view's (contextChipButton/Popover). A second
// drawing of the chip would drift from it here.
func TestTheChiefChipIsTheMirrorViewsChip(t *testing.T) {
	mirror := parseFragment(t, renderString(t, mirrorContextChip()))
	_, chief := renderChiefChip(t, ChatSurfacePage, 76_400, 200_000, "claude-fixture-sonnet-7")
	page := parseFragment(t, renderString(t, chiefContextPopover(ChatSurfacePage)))
	classes := func(n *html.Node, drop string) string {
		var out []string
		for _, c := range strings.Fields(attrOf(n, "class")) {
			if !strings.Contains(c, drop) {
				out = append(out, c)
			}
		}
		return strings.Join(out, " ")
	}
	m, c := byID(mirror, mirrorContextChipID), byID(chief, "chief-context-chip")
	if m == nil || c == nil || classes(m, "max-w-") != classes(c, "max-w-") || classes(m, "max-w-") == "" {
		t.Errorf("the chief's chip is not the mirror view's:\n%s\n%s", attrOf(m, "class"), attrOf(c, "class"))
	}
	if !nodeHasClass(c, "max-w-[7rem]") || !nodeHasClass(c, "sm:max-w-[16rem]") {
		t.Errorf("the chief's chip is not capped for a phone's header: %s", attrOf(c, "class"))
	}
	mp, cp := byID(mirror, mirrorContextPopoverID), byID(page, "chief-context-detail")
	if mp == nil || cp == nil || attrOf(mp, "class") != attrOf(cp, "class") || attrOf(cp, "data-floating-menu") != "" {
		t.Errorf("the chief's popover is not the mirror view's")
	}
}

// TestTheChiefInfoSheetNamesTheModelRuntimeAndChat: the ⓘ's sheet, headed by
// the chat's name as the bar names it, says the chat's model — the session's
// own, a gateway chief's own, or the runtime's default — its runtime, its kind
// and its ids; and draws the "Latest turn" row empty and hidden for the
// context answer to fill. Asserted by the rows' marks and values.
func TestTheChiefInfoSheetNamesTheModelRuntimeAndChat(t *testing.T) {
	for _, c := range []struct {
		name, kind, agentModel string
		bar                    ChiefChatBar
		model, shown, runtime  string
		heading, chat          string
	}{
		{"a claude-code primary on its default", "claude-code", "",
			ChiefChatBar{SessionID: 5, Primary: true, Open: SessionView{ID: 5, IsDefault: true}},
			"", "Claude Code's default", "Claude Code", "Primary chat", "Primary chat"},
		{"a claude-code side chat on a picked model", "claude-code", "",
			ChiefChatBar{SessionID: 6, Open: SessionView{ID: 6, Title: "Billing review", Model: "sonnet"}},
			"sonnet", "sonnet", "Claude Code", "Billing review", "Side chat"},
		{"an OpenRouter side chat", "claude-code", "",
			ChiefChatBar{SessionID: 8, Open: SessionView{ID: 8, Title: "Cheap pass", Runtime: "opencode", RuntimeLabel: "OpenRouter", Model: "openrouter/vendor-x/fixture-9b"}},
			"openrouter/vendor-x/fixture-9b", "vendor-x/fixture-9b", "OpenRouter", "Cheap pass", "Side chat"},
		{"a gateway chief on its own model", "gateway", "openrouter/vendor-y/gw-model",
			ChiefChatBar{SessionID: 7, Archived: true, Open: SessionView{ID: 7}},
			"openrouter/vendor-y/gw-model", "vendor-y/gw-model", "Agent gateway", ChiefNewChatLabel, "Archived chat"},
	} {
		v := chiefChatView(ChatSurfacePage, c.bar, nil)
		v.Kind, v.Model = c.kind, c.agentModel
		doc := parseFragment(t, renderString(t, chiefChatInfoSheet(v).Node()))
		sheet := byID(doc, "chief-chat-info")
		if sheet == nil {
			t.Fatalf("%s: no sheet", c.name)
		}
		if got := nodeText(byID(sheet, "chief-chat-info-title")); got != c.heading {
			t.Errorf("%s: heading %q, want %q", c.name, got, c.heading)
		}
		for _, r := range []struct{ attr, val, text string }{
			{"data-chief-info-model", c.model, c.shown},
			{"data-chief-info-runtime", c.runtime, c.runtime},
			{"data-chief-info-kind", c.chat, c.chat},
			{"data-chief-info-agent", "chiefy", "chiefy"},
		} {
			n := findAttr(sheet, r.attr)
			if n == nil || attrOf(n, r.attr) != r.val || nodeText(n) != r.text {
				t.Errorf("%s: %s is %q (%q), want %q (%q)", c.name, r.attr, attrOf(n, r.attr), nodeText(n), r.val, r.text)
			}
		}
		sid := strconv.FormatInt(c.bar.SessionID, 10)
		if n := findAttr(sheet, "data-chief-info-session"); n == nil || attrOf(n, "data-chief-info-session") != sid || nodeText(n) != sid {
			t.Errorf("%s: no session row naming %s", c.name, sid)
		}
		ran := byID(sheet, "chief-chat-info-ran")
		if _, hidden := nodeAttr(ran, "hidden"); ran == nil || !hidden || attrOf(findAttr(ran, "data-chief-info-ran"), "data-chief-info-ran") != "" {
			t.Errorf("%s: the latest-turn row is not drawn empty and hidden", c.name)
		}
	}
}
