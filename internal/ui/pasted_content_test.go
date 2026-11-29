package ui

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// Claude Code's paste wrapper (`<pasted_content id="…">…</pasted_content
// id="…">`) as the rendered view draws it (attach.go pastedBlock), and an
// attachment in a message that is not in the transcript yet.

// TestAPasteBlockIsDrawnCollapsedNeverAsItsTags: a sent prompt holding a paste
// block draws it as a closed <details> whose summary counts its lines and
// whose body is the paste as markdown; the tags and their id are nowhere.
func TestAPasteBlockIsDrawnCollapsedNeverAsItsTags(t *testing.T) {
	msg := "please review\n\n<pasted_content id=\"fb3a\">\nline **one**\nline two\nline three\n</pasted_content id=\"fb3a\">\nthanks"
	got := renderString(t, promptBody(msg))
	want := `<p class="my-1">please review</p>` +
		`<details data-pasted-content="" class="group/paste my-1 rounded-xl bg-bg/40 ring-1 ring-inset ring-line">` +
		`<summary data-pasted-summary="" class="press flex min-h-[32px] cursor-pointer list-none items-center gap-1.5 px-2 text-xs text-fg2 [&amp;::-webkit-details-marker]:hidden">` +
		`<svg class="h-3.5 w-3.5 shrink-0 transition-transform group-open/paste:rotate-90" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 5l5 5-5 5"/></svg>` +
		`Pasted text · 3 lines</summary>` +
		`<div data-pasted-body="" class="border-t border-line px-2 py-1"><p class="my-1">line <strong>one</strong><br>line two<br>line three</p></div>` +
		`</details>` +
		`<p class="my-1">thanks</p>`
	if got != want {
		t.Errorf("promptBody\n got %s\nwant %s", got, want)
	}
}

// TestPasteBlocksRenderEachAndLeaveMalformedTagsAsText: several blocks are
// each a fold; a one-line block says "1 line"; mismatched, unclosed and
// stray tags are shown as the escaped text they are.
func TestPasteBlocksRenderEachAndLeaveMalformedTagsAsText(t *testing.T) {
	got := renderString(t, promptBody("<pasted_content id=\"a\">\nx\n</pasted_content id=\"a\"> and <pasted_content id=\"b\">\ny\nz\n</pasted_content>"))
	if n := strings.Count(got, "<details data-pasted-content"); n != 2 {
		t.Errorf("%d folds; want 2: %s", n, got)
	}
	for _, want := range []string{"Pasted text · 1 line</summary>", "Pasted text · 2 lines</summary>", `<p class="my-1"> and </p>`} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q: %s", want, got)
		}
	}
	for in, want := range map[string]string{
		"<pasted_content id=\"a\">\nbody\n</pasted_content id=\"b\">": "&lt;pasted_content id=&quot;a&quot;&gt;",
		"<pasted_content id=\"a\">\nnever closed":                     "&lt;pasted_content id=&quot;a&quot;&gt;",
		"stray </pasted_content id=\"a\">":                            "stray &lt;/pasted_content id=&quot;a&quot;&gt;",
	} {
		got := renderString(t, promptBody(in))
		if strings.Contains(got, "<details") || !strings.Contains(got, want) {
			t.Errorf("promptBody(%q) = %s; want plain text holding %q", in, got, want)
		}
	}
}

// TestAPasteBlockIsUntrusted: a paste holding a script and a fake closing tag
// is drawn as escaped text inside its fold — no element from it reaches the
// page, and the fake close does not end the block.
func TestAPasteBlockIsUntrusted(t *testing.T) {
	got := renderString(t, promptBody("<pasted_content id=\"a\">\n<script>alert(1)</script></pasted_content id=\"b\"><img src=x onerror=alert(2)>\n</pasted_content id=\"a\">"))
	if strings.Contains(got, "<script") || strings.Contains(got, "<img") {
		t.Fatalf("a pasted element reached the page: %s", got)
	}
	if n := strings.Count(got, "<details data-pasted-content"); n != 1 {
		t.Errorf("%d folds; want 1: %s", n, got)
	}
	for _, want := range []string{"&lt;script&gt;alert(1)&lt;/script&gt;", "&lt;/pasted_content id=&quot;b&quot;&gt;", "&lt;img src=x onerror=alert(2)&gt;"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks the escaped %q: %s", want, got)
		}
	}
}

// TestAWrappedMessageKeepsItsAttachmentInView: a long message muster sent is
// wrapped WHOLE by the CLI, its attachment line included; the chip is drawn
// below the fold, and the row's data-prompt (what the pending bubble is
// matched against) is the message without the wrapper, so the bubble settles
// on this row instead of lingering beside it.
func TestAWrappedMessageKeepsItsAttachmentInView(t *testing.T) {
	typed := "a long message\nwith two lines"
	msg := "<pasted_content id=\"c0de\">\n" + typed + "\n" + signedLine(t, "shot.png", "image/png", 2048, imgID) + "\n</pasted_content id=\"c0de\">"
	var tr MirrorTranscript
	ops := tr.Ops([]cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: msg, Line: 4}})
	if len(ops) != 1 {
		t.Fatalf("ops = %+v", ops)
	}
	html := ops[0].HTML
	if !strings.Contains(html, `data-prompt="a long message`+"\n"+`with two lines`+"\n"+`"`) {
		t.Errorf("data-prompt is not the unwrapped message: %s", html)
	}
	fold := strings.Index(html, "</details>")
	chip := strings.Index(html, "data-attachment-chip")
	if fold < 0 || chip < fold {
		t.Errorf("the chip is not drawn below the fold: %s", html)
	}
	for _, banned := range []string{"pasted_content", "c0de", "sig=", "curl"} {
		if strings.Contains(html, banned) {
			t.Errorf("the row carries %q: %s", banned, html)
		}
	}
	if !strings.Contains(html, "Pasted text · 2 lines") {
		t.Errorf("the fold does not count the paste's own lines: %s", html)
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

// TestThePendingBubbleDrawsTheServersChip: the composer's pending bubble
// draws an attachment from the server's chip markup (the upload reply's
// "chip"), the text typed above it — not the raw line. The behaviour is the
// e2e chat-queued-preview spec's; this pins the wiring (a spelled guard, not
// regression coverage on its own).
func TestThePendingBubbleDrawsTheServersChip(t *testing.T) {
	js := renderString(t, mirrorComposerScript())
	for _, want := range []string{
		"var chips = att && att.chips ? att.chips() : null;",
		"body.textContent = chips ? (p.typed || '').replace(/\\s+$/, '') : p.text;",
		"row.innerHTML = chips.join('');",
		"chips: o.chips || null",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the composer script lacks %q", want)
		}
	}
	att := renderString(t, attachScript(UploadPath))
	if !strings.Contains(att, "composed[i].reply.chip") {
		t.Error("musterAttach.chips does not read the upload reply's chip")
	}
}
