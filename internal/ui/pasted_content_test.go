package ui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
)

// Claude Code's paste wrapper (`<pasted_content id="…">…</pasted_content
// id="…">`) as the rendered view draws it (attach.go promptBody), and an
// attachment in a message that is not in the transcript yet.

// numbered is n lines, "line 1" to "line n".
func numbered(n int) string {
	ls := make([]string, n)
	for i := range ls {
		ls[i] = "line " + strconv.Itoa(i+1)
	}
	return strings.Join(ls, "\n")
}

// wrapped is body in the CLI's paste wrapper, as it records it.
func wrapped(id, body string) string {
	return "<pasted_content id=\"" + id + "\">\n" + body + "\n</pasted_content id=\"" + id + "\">"
}

// foldHTML is the fold pastedBlock draws for an n-line paste whose body
// renders as bodyHTML.
func foldHTML(n int, bodyHTML string) string {
	return `<details data-pasted-content="" class="group/paste my-1 rounded-xl bg-bg/40 ring-1 ring-inset ring-line">` +
		`<summary data-pasted-summary="" class="press flex min-h-[32px] cursor-pointer list-none items-center gap-1.5 px-2 text-xs text-fg2 [&amp;::-webkit-details-marker]:hidden">` +
		`<svg class="h-3.5 w-3.5 shrink-0 transition-transform group-open/paste:rotate-90" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 5l5 5-5 5"/></svg>` +
		`Pasted text · ` + strconv.Itoa(n) + ` lines</summary>` +
		`<div data-pasted-body="" class="border-t border-line px-2 py-1">` + bodyHTML + `</div></details>`
}

// numberedHTML is numbered(n) as markdown draws it: one paragraph, <br>s.
func numberedHTML(n int) string {
	return `<p class="my-1">` + strings.ReplaceAll(numbered(n), "\n", "<br>") + `</p>`
}

// TestAWholeMessageWrapIsDrawnInline: a wrapper around the whole message (the
// CLI's record of every long message muster sends) is drawn exactly as the
// unwrapped message — no fold, no tags — so the pending bubble and its row
// show the same thing.
func TestAWholeMessageWrapIsDrawnInline(t *testing.T) {
	msg := "a **long** message\n" + numbered(40)
	got := renderString(t, promptBody("\n\n"+wrapped("fb3a", msg)+"\n"))
	want := `<p class="my-1">a <strong>long</strong> message<br>` + strings.ReplaceAll(numbered(40), "\n", "<br>") + `</p>`
	if got != want {
		t.Errorf("promptBody(whole wrap)\n got %s\nwant %s", got, want)
	}
	if plain := renderString(t, promptBody(msg)); got != plain {
		t.Errorf("the whole wrap draws differently from the message it wraps:\n%s\n%s", got, plain)
	}
}

// TestAnEmbeddedPasteFoldsOnlyWhenLong: inside a larger message a block of
// 16 lines is folded; 15 (the bound) and 5 are drawn inline, tags stripped.
func TestAnEmbeddedPasteFoldsOnlyWhenLong(t *testing.T) {
	for _, c := range []struct {
		lines int
		want  string
	}{
		{16, `<p class="my-1">please review</p>` + foldHTML(16, numberedHTML(16)) + `<p class="my-1">thanks</p>`},
		{15, `<p class="my-1">please review</p>` + numberedHTML(15) + `<p class="my-1">thanks</p>`},
		{5, `<p class="my-1">please review</p>` + numberedHTML(5) + `<p class="my-1">thanks</p>`},
	} {
		got := renderString(t, promptBody("please review\n\n"+wrapped("a1", numbered(c.lines))+"\nthanks"))
		if got != c.want {
			t.Errorf("an embedded %d-line paste\n got %s\nwant %s", c.lines, got, c.want)
		}
	}
}

// TestMalformedPasteTagsStayText: mismatched, unclosed and stray tags are
// shown as the escaped text they are; two short blocks are each inline.
func TestMalformedPasteTagsStayText(t *testing.T) {
	two := renderString(t, promptBody(wrapped("a", "x")+" and "+wrapped("b", "y\nz")))
	if want := `<p class="my-1">x</p><p class="my-1"> and </p><p class="my-1">y<br>z</p>`; two != want {
		t.Errorf("two short blocks\n got %s\nwant %s", two, want)
	}
	for in, want := range map[string]string{
		"<pasted_content id=\"a\">\nbody\n</pasted_content id=\"b\">": `<p class="my-1">&lt;pasted_content id=&quot;a&quot;&gt;<br>body<br>&lt;/pasted_content id=&quot;b&quot;&gt;</p>`,
		"<pasted_content id=\"a\">\nnever closed":                     `<p class="my-1">&lt;pasted_content id=&quot;a&quot;&gt;<br>never closed</p>`,
		"stray </pasted_content id=\"a\">":                            `<p class="my-1">stray &lt;/pasted_content id=&quot;a&quot;&gt;</p>`,
	} {
		if got := renderString(t, promptBody(in)); got != want {
			t.Errorf("promptBody(%q)\n got %s\nwant %s", in, got, want)
		}
	}
}

// TestAPasteBlockIsUntrusted: a paste holding a script and a fake closing tag
// is drawn as escaped text — folded or inline — no element from it reaches
// the page, and the fake close does not end the block.
func TestAPasteBlockIsUntrusted(t *testing.T) {
	evil := "<script>alert(1)</script></pasted_content id=\"b\"><img src=x onerror=alert(2)>"
	for name, msg := range map[string]string{
		"folded": "see\n" + wrapped("a", evil+"\n"+numbered(20)),
		"inline": "see\n" + wrapped("a", evil),
		"whole":  wrapped("a", evil),
	} {
		got := renderString(t, promptBody(msg))
		if strings.Contains(got, "<script") || strings.Contains(got, "<img") || strings.Contains(got, "pasted_content id=&quot;a") {
			t.Errorf("%s: a pasted element or the wrapper reached the page: %s", name, got)
		}
		if !strings.Contains(got, "&lt;script&gt;alert(1)&lt;/script&gt;&lt;/pasted_content id=&quot;b&quot;&gt;&lt;img src=x onerror=alert(2)&gt;") {
			t.Errorf("%s: the paste is not its escaped text: %s", name, got)
		}
		if folded := strings.Contains(got, "<details"); folded != (name == "folded") {
			t.Errorf("%s: folded = %v: %s", name, folded, got)
		}
	}
}

// TestAWrappedMessageKeepsItsAttachmentInView: a long message muster sent is
// wrapped WHOLE by the CLI, its attachment line included; it is drawn inline
// with the chip in place, and the row's data-prompt (what the pending bubble
// is matched against) is the message without the wrapper, so the bubble
// settles on this row instead of lingering beside it.
func TestAWrappedMessageKeepsItsAttachmentInView(t *testing.T) {
	typed := "a long message\nwith two lines"
	msg := wrapped("c0de", typed+"\n"+signedLine(t, "shot.png", "image/png", 2048, imgID))
	var tr MirrorTranscript
	ops := tr.Ops([]cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: msg, Line: 4}})
	if len(ops) != 1 {
		t.Fatalf("ops = %+v", ops)
	}
	html := ops[0].HTML
	if !strings.Contains(html, `data-prompt="a long message`+"\n"+`with two lines`+"\n"+`"`) {
		t.Errorf("data-prompt is not the unwrapped message: %s", html)
	}
	for _, banned := range []string{"pasted_content", "c0de", "sig=", "curl", "<details"} {
		if strings.Contains(html, banned) {
			t.Errorf("the row carries %q: %s", banned, html)
		}
	}
	if !strings.Contains(html, `<p class="my-1">a long message<br>with two lines</p><div data-attachments=""`) {
		t.Errorf("the message and its chip are not drawn inline: %s", html)
	}
}

// TestTheIndexNeverNamesAPromptByItsTag: an older host names a long message's
// index entry by the wrapper's opening tag; the index says "Pasted text".
func TestTheIndexNeverNamesAPromptByItsTag(t *testing.T) {
	idx := NewMirrorIndex([]cctranscript.PromptRef{{Line: 1, Text: `<pasted_content id="fb3a">`}, {Line: 2, Text: "hello"}}, 0)
	if got := []string{idx.Items[0].Text, idx.Items[1].Text}; got[0] != "Pasted text" || got[1] != "hello" {
		t.Errorf("index texts = %q", got)
	}
}

// TestTheQueuedRowsDrawTheAttachmentChip: a message Claude Code holds in its
// queue is drawn with its attachment as the transcript's chip, never the raw
// line — including a line the host's bound cut short — and without the paste
// wrapper's tags.
func TestTheQueuedRowsDrawTheAttachmentChip(t *testing.T) {
	line := signedLine(t, "shot.png", "image/png", 2048, imgID)
	cut := "a message " + line[:60] + "…"
	html := renderString(t, CCQueued([]string{"look at this " + line, cut, "<pasted_content id=\"a\"> pasted words </pasted_content id=\"a\">"}))
	if n := strings.Count(html, "data-attachment-chip"); n != 1 {
		t.Errorf("%d chips; want 1: %s", n, html)
	}
	for _, want := range []string{">look at this</p>", ">a message …</p>", ">pasted words</p>", `<img src="/uploads/` + imgID + `/file"`} {
		if !strings.Contains(html, want) {
			t.Errorf("lacks %q: %s", want, html)
		}
	}
	for _, banned := range []string{"[attached:", "sig=", "curl", "pasted_content"} {
		if strings.Contains(html, banned) {
			t.Errorf("a queued row carries %q: %s", banned, html)
		}
	}
}

// TestTheSendQueueDrawsTheChipAndTheFold: muster's own send queue (the Queue
// button) draws a queued message's attachment as the transcript's chip — in
// the row and in the whole-message popover — and a paste block as the bubble
// will (here short: inline), never
// the raw `[attached: …]` line or the wrapper's tags. The raw text is kept,
// hidden, for Copy message. A preview the server cut through an attachment
// line drops the broken part.
func TestTheSendQueueDrawsTheChipAndTheFold(t *testing.T) {
	line := signedLine(t, "shot.png", "image/png", 2048, imgID)
	body := "look at this\n" + line + "\n<pasted_content id=\"a\">\nfirst\nsecond\n</pasted_content id=\"a\">"
	preview := body[:40] + "…" // through the attachment line
	html := renderString(t, SendQueueList(SendQueueListView{Items: []SendQueueItem{{ID: 5, State: "queued", Preview: preview, Body: body, Cancellable: true}}}))
	// The raw text survives only in the hidden copy source.
	raw := `<p data-queue-full-text="" hidden="">`
	at := strings.Index(html, raw)
	if at < 0 {
		t.Fatalf("no hidden raw text for Copy message: %s", html)
	}
	shown := html[:at] + html[at+strings.Index(html[at:], "</p>"):]
	for _, banned := range []string{"[attached:", "sig=", "curl", "pasted_content"} {
		if strings.Contains(shown, banned) {
			t.Errorf("the queue shows %q: %s", banned, shown)
		}
	}
	if n := strings.Count(shown, "data-attachment-chip"); n != 2 {
		t.Errorf("%d chips; want 2 (the row, the popover): %s", n, shown)
	}
	for _, want := range []string{
		`aria-label="` + SendQueueFullLabel + `: look at this …"`,
		`<span class="` + sendQueuePreviewClass + `">look at this …</span>`,
		`<p class="my-1">first<br>second</p>`,
		`<img src="/uploads/` + imgID + `/file"`,
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("lacks %q: %s", want, shown)
		}
	}
	// No whole text (an older reply): the preview alone, still with no raw line.
	short := renderString(t, SendQueueList(SendQueueListView{Items: []SendQueueItem{{ID: 6, State: "failed", Preview: "see " + line}}}))
	if strings.Contains(short, "[attached:") || !strings.Contains(short, "data-attachment-chip") || !strings.Contains(short, ">see</p>") {
		t.Errorf("a preview-only row: %s", short)
	}
}

// TestAWrappedQueuedMessageCutByTheHostStartsWithItsText: the host bounds a
// queued message to mirror.MaxQueuedText runes, and the CLI wraps a paste
// from ~960 characters — so a wrapped queued message always arrives without
// its close. Its row begins with the message itself, not the opening tag or
// its id (the pending bubble's match reads this text too).
func TestAWrappedQueuedMessageCutByTheHostStartsWithItsText(t *testing.T) {
	msg := "\n\n" + wrapped("fb3a", "the real start of it\n"+strings.Repeat("more words here ", 80)) + "\n"
	cut := mirror.NormalizeQueued([]string{msg})
	if len(cut) != 1 || !strings.HasSuffix(cut[0], "…") || !strings.HasPrefix(cut[0], `<pasted_content id="fb3a">`) {
		t.Fatalf("the host's cut is not the fixture's premise: %q", cut)
	}
	html := renderString(t, CCQueued(cut))
	if !strings.Contains(html, `<p class="line-clamp-2 text-xs [overflow-wrap:anywhere]">the real start of it more words here`) {
		t.Errorf("the row does not begin with the message: %s", html)
	}
	if strings.Contains(html, "pasted_content") || strings.Contains(html, "fb3a") {
		t.Errorf("the row shows the wrapper: %s", html)
	}
}
