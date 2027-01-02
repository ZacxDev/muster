package ui

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/siteroutes"
)

// The route set a site-relative link may name. In the server it is derived
// from the route registration (internal/api site_routes.go,
// TestTheLinkableRoutesAreTheServersOwn); this package cannot load that, so
// its tests install a fixed set.
func init() { siteroutes.Set([]string{"agents", "attention", "pages", "s", "tasks"}) }

// relAnchor is mdAnchor's markup for href and label, spelled out literally
// (not by calling mdAnchor), so a change to the anchor's shape is a red test
// here rather than an expectation that follows the implementation.
func relAnchor(href, label string) string {
	return `<a href="` + href + `" target="_blank" rel="noopener" class="text-accent underline decoration-accent/40 underline-offset-2 hover:text-fg">` +
		label + `</a>`
}

// TestASiteRelativeLinkIsAnAnchor: `[text](/path)` — a path on this server,
// such as another page's /pages/N/view — is drawn as a link, in every render
// the one renderer serves (a page's document, chat, an ask), and its href is
// the path exactly as written (escaped).
func TestASiteRelativeLinkIsAnAnchor(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"a page's view", "[the plan](/pages/71/view)", relAnchor("/pages/71/view", "the plan")},
		{"a query", "[open](/tasks?x=1)", relAnchor("/tasks?x=1", "open")},
		{"a fragment", "[jump](/tasks#b)", relAnchor("/tasks#b", "jump")},
		{"a route alone", "[all](/pages)", relAnchor("/pages", "all")},
		{"& and # escaped in the href", "[q](/tasks?a=1&b=2#c)", relAnchor("/tasks?a=1&amp;b=2#c", "q")},
		{"the label keeps its emphasis", "[*see* it](/pages/3/view)", relAnchor("/pages/3/view", "<em>see</em> it")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out := markdownHTML(c.in); !strings.Contains(out, c.want) {
				t.Errorf("site-relative link %q is not the anchor\n want %s\n got  %s", c.in, c.want, out)
			}
		})
	}
}

// TestTwoSiteRelativeLinksOnOneLine is the line that reported the bug: two
// relative links joined by a middle dot are two anchors, labels intact (the
// arrow included), the separator between them as text.
func TestTwoSiteRelativeLinksOnOneLine(t *testing.T) {
	in := "[Altas y conversaciones →](/pages/71/view) · [Panel con imágenes →](/pages/76/view)"
	want := relAnchor("/pages/71/view", "Altas y conversaciones →") + " · " + relAnchor("/pages/76/view", "Panel con imágenes →")
	for name, out := range map[string]string{"markdown": markdownHTML(in), "document": MarkdownHTML(in)} {
		if !strings.Contains(out, want) {
			t.Errorf("%s: the two links are not two anchors\n want %s\n got  %s", name, want, out)
		}
		if n := strings.Count(out, "<a "); n != 2 {
			t.Errorf("%s: %d anchors, want 2: %s", name, n, out)
		}
	}
}

// TestALinkThatLeavesThisHostOrIsNotWebStaysText: every URL that is neither
// http(s) nor a path on this host is left as the literal markdown — no anchor,
// no href. Each case names why it is refused, so a mutant that lets one shape
// through fails on THAT shape's message.
func TestALinkThatLeavesThisHostOrIsNotWebStaysText(t *testing.T) {
	for _, c := range []struct{ why, in, literal string }{
		{"protocol-relative (//host) opens another host", "[x](//evil.example/x)", "[x](//evil.example/x)"},
		{"a browser reads /\\ as // for http(s): another host", `[x](/\evil.example)`, `[x](/\evil.example)`},
		{"\\\\host is not a path", `[x](\\evil.example)`, `[x](\\evil.example)`},
		{"javascript: is a script", "[x](javascript:alert(1))", "[x](javascript:alert(1))"},
		{"a mixed-case javascript: is a script", "[x](JaVaScRiPt:alert(1))", "[x](JaVaScRiPt:alert(1))"},
		{"data: is a document", "[x](data:text/html,PGI+)", "[x](data:text/html,PGI+)"},
		{"vbscript: is a script", "[x](vbscript:msgbox)", "[x](vbscript:msgbox)"},
		{"mailto: was never allowed", "[x](mailto:a@example.invalid)", "[x](mailto:a@example.invalid)"},
		{"a bare / is not a link", "[x](/)", "[x](/)"},
		// Not \x01: that is ask text's token separator, which mdLinkify refuses
		// on its own, so it could not show this check working.
		{"a control character is refused", "[x](/pages/a\x02b)", "[x](/pages/a\x02b)"},
		{"DEL is refused", "[x](/pages/a\x7fb)", "[x](/pages/a\x7fb)"},
		{"a path muster serves no route for (a file path)", "[f](/usr/src/x/render.go)", "[f](/usr/src/x/render.go)"},
		{"a path muster serves no route for (another site's)", "[pr](/owner/repo/pull/3)", "[pr](/owner/repo/pull/3)"},
		// A percent-encoded slash never reaches another host (the URL parser
		// never decodes %2F), and its first segment is no route.
		{"an encoded first segment is no route", "[p](/%2F%2Fevil.example)", "[p](/%2F%2Fevil.example)"},
		{"a route's name inside a segment is not the route", "[p](/pagesx/1)", "[p](/pagesx/1)"},
		{"a relative path is not a path", "[x](pages/71/view)", "[x](pages/71/view)"},
	} {
		out := markdownHTML(c.in)
		if strings.Contains(out, "<a ") || strings.Contains(out, "href=") {
			t.Errorf("%s: %q became an anchor\n%s", c.why, c.in, out)
		}
		if !strings.Contains(out, c.literal) {
			t.Errorf("%s: %q is not left as its literal text\n%s", c.why, c.in, out)
		}
	}
}

// TestAnHTTPSLinkIsUnchanged (regression): an absolute https link is the
// anchor it always was, and a bare /path in prose is never autolinked.
func TestAnHTTPSLinkIsUnchanged(t *testing.T) {
	if out := markdownHTML("[docs](https://example.com/a?b=1&c=2)"); !strings.Contains(out, relAnchor("https://example.com/a?b=1&amp;c=2", "docs")) {
		t.Errorf("an https link is not the anchor it was: %s", out)
	}
	if out := markdownHTML("open /pages/71/view to see it"); strings.Contains(out, "<a ") {
		t.Errorf("a bare /path was autolinked: %s", out)
	}
}

// TestASiteRelativeLinkInChatAndInAnAsk: the chat bubble and an ask's text
// are the same renderer, so each draws the anchor; an ask names no "real
// host" after it (linkHost), since the link opens this server itself.
func TestASiteRelativeLinkInChatAndInAnAsk(t *testing.T) {
	want := relAnchor("/pages/71/view", "the plan")
	if out := ChatMessageHTML("assistant", "see [the plan](/pages/71/view)"); !strings.Contains(out, want) {
		t.Errorf("chat: no anchor\n%s", out)
	}
	out := AskTextHTML("see [the plan](/pages/71/view)")
	if !strings.Contains(out, want) {
		t.Errorf("ask: no anchor\n%s", out)
	}
	if strings.Contains(out, "data-ask-link-host") {
		t.Errorf("ask: a relative link drew a host after it\n%s", out)
	}
}

// TestALinkToAPageAloneOnItsLineIsOnlyALinkHere: a page draws such a link as
// a card (internal/pages embed.go), and nothing else does: a chat message, a
// task's body, an ask and the renderer itself draw the one anchor. An INVARIANT
// GUARD: it held before embeds, whose code is not in this package.
func TestALinkToAPageAloneOnItsLineIsOnlyALinkHere(t *testing.T) {
	const src = "[the plan](/pages/71/view)"
	want := `<p class="my-1">` + relAnchor("/pages/71/view", "the plan") + `</p>`
	for name, got := range map[string]string{"task": markdownHTML(src), "document": MarkdownHTML(src)} {
		if got != want {
			t.Errorf("%s:\n got  %s\n want %s", name, got, want)
		}
	}
	for name, got := range map[string]string{"chat": ChatMessageHTML("assistant", src), "ask": AskTextHTML(src)} {
		if !strings.Contains(got, relAnchor("/pages/71/view", "the plan")) || strings.Contains(got, "mp-embed") {
			t.Errorf("%s: %s", name, got)
		}
	}
}
