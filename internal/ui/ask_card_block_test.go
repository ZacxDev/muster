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

// TestABlockCardDrawsItsSessionMarkersAsSessions: a Block card's body (an
// officer's Chat tab) draws each [[session:…]] marker as the session's card,
// as a phrasing body does — the one its viewer's index holds as a link to the
// session, one it does not as "a session" with no id — inside the ask text's
// markdown (the quote stays a quote, the marker inside it a card), and never
// the raw marker. An [[ask:…]] marker stays as written. Markup pinned
// literally.
// RED at 84197d5a3: the Block body drew every marker raw.
func TestABlockCardDrawsItsSessionMarkersAsSessions(t *testing.T) {
	c := AskCard{ID: 9, Title: "Resume the author session?", Status: AskCardOpen, Block: true, Asked: askCardNow, Now: askCardNow,
		Body: "It is [[session:mirror:k-1]]; the other was [[session:mirror:gone]].\n\n> Quoted: [[session:mirror:k-1]] and [[ask:12]]",
		Sessions: map[string]SessionCard{"mirror:k-1": {Title: "Fix the flaky loader", Computer: "box-a",
			Status: SessionCardBusy, Href: "/sessions/view?k=k-1", Address: "tmux w:1 @ box-a"}}}
	html, _ := AskCardHTML(c)
	if strings.Contains(html, "[[session:") || strings.Contains(html, "askcardsession") {
		t.Fatalf("a raw marker (or its stand-in) is drawn:\n%s", html)
	}
	if n := strings.Count(html, `data-ask-card-session="mirror:k-1"`); n != 2 {
		t.Errorf("%d resolved markers drawn, want 2 (the body's line and its quote):\n%s", n, html)
	}
	if n := strings.Count(html, `href="/sessions/view?k=k-1"`); n != 2 {
		t.Errorf("%d links to the session, want 2:\n%s", n, html)
	}
	for _, want := range []string{
		`<div data-ask-card-body="" class="whitespace-pre-wrap break-words text-fg2">It is <span data-ask-card-session="mirror:k-1">`,
		`; the other was <span data-ask-card-session-unknown="">a session</span>.`,
		`<blockquote class="my-1 border-l-2 border-accent/60 bg-s2 py-1 pl-3 text-fg2">Quoted: <span data-ask-card-session="mirror:k-1">`,
		`[[ask:12]]`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the block card lacks %q\n%s", want, html)
		}
	}
	if strings.Contains(html, "gone") {
		t.Errorf("an unresolved marker's id is drawn:\n%s", html)
	}
}
