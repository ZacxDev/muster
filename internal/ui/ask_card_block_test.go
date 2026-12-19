package ui

import (
	"strings"
	"testing"
)

// TestABlockCardDrawsItsBodyAsTextAndFoldsItsMachineParts: a card drawn as a
// row of its own (Block: an officer's Chat tab) draws its body through THE
// ask-text renderer — a quote is a <blockquote>, markup is escaped — and its
// machine parts verbatim, folded under "ⓘ Details". The same card NOT drawn
// as a block (it may sit inside a sentence) keeps its plain phrasing body and
// draws no machine parts at all. Markup pinned literally.
// RED at main: AskCard has no Block or Machine (the body was drawn raw).
func TestABlockCardDrawsItsBodyAsTextAndFoldsItsMachineParts(t *testing.T) {
	c := AskCard{ID: 9, Title: "It handed you a reply to one of your posts", Status: AskCardAnswered, Answer: "Reply warmly",
		Body: "The sender asks about <b>queued</b> messages.\n\n> Thanks for the update!", Machine: "Item 13 · plugin.reply\ntarget {\"kind\":\"reply\"}",
		Asked: askCardNow, Now: askCardNow}
	c.Block = true
	html, _ := AskCardHTML(c)
	for _, want := range []string{
		`<div data-ask-card-body="" class="whitespace-pre-wrap break-words text-fg2">The sender asks about &lt;b&gt;queued&lt;/b&gt; messages.`,
		`<blockquote class="my-1 border-l-2 border-accent/60 bg-s2 py-1 pl-3 text-fg2">Thanks for the update!`,
		`<details data-ask-card-machine="" class="min-w-0 text-xs text-fg2"><summary class="cursor-pointer select-none text-muted hover:text-fg">ⓘ Details</summary>`,
		`Item 13 · plugin.reply` + "\n" + `target {&#34;kind&#34;:&#34;reply&#34;}</div></details>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the block card lacks %q\n%s", want, html)
		}
	}
	if strings.Contains(html, "<b>") {
		t.Errorf("the block card draws the asker's markup raw\n%s", html)
	}
	c.Block = false
	inline, _ := AskCardHTML(c)
	if strings.Contains(inline, "data-ask-card-machine") || strings.Contains(inline, "target {") || strings.Contains(inline, "<blockquote") || strings.Contains(inline, "<div") {
		t.Errorf("a card that may sit in a sentence draws block markup or its machine parts\n%s", inline)
	}
}
