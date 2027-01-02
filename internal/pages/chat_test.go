package pages

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"testing"
)

// chatBlocks is a page of a markdown block and one chat: a header, three
// messages (one from us, one a voice note with no text, one with a time and
// an EN variant), a draft in EN and ES, and custom labels for two of its
// three decisions.
const chatBlocks = `[
 {"type":"markdown","text":"# Replies\nDecide each one."},
 {"type":"chat","id":"maria","label":"María (WhatsApp)","header":"**Wants** a page for her salon.","variants":["EN","ES"],
  "messages":[
   {"from":"them","text":"Hola, ¿cómo funciona?\r\nGracias","time":"14:30","variants":{"EN":"Hi, how does it work?\nThanks"}},
   {"from":"them","media":"audio","time":"14:31"},
   {"from":"us","text":"  We build it for you.  "}],
  "draft":{"text":"Te escribo mañana.","variants":{"EN":"I'll write tomorrow.","ES":"Te escribo mañana."}},
  "decision_labels":{"approve":"Approve & send","dont_reply":"Don't reply"},"submit_label":"Send feedback"}
]`

func mustChat(t *testing.T) []Block {
	t.Helper()
	b, _, err := Parse([]byte(chatBlocks))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return b
}

// TestParseAcceptsAChat: a chat parses, with all three decisions when it
// names none (in button order whatever order it is given), its labels, a
// message's "\r\n" read as "\n" and its text trimmed; what is stored parses
// again.
func TestParseAcceptsAChat(t *testing.T) {
	blocks := mustChat(t)
	c := blocks[1]
	if c.Type != BlockChat || len(c.Messages) != 3 || c.Draft == nil || strings.Join(c.Variants, ",") != "EN,ES" || c.Header != "**Wants** a page for her salon." {
		t.Fatalf("parsed %+v", c)
	}
	if got := strings.Join(c.ChatDecisions(), ","); got != "approve,feedback,dont_reply" {
		t.Errorf("a chat without decisions offers %q, want all three", got)
	}
	for d, want := range map[string]string{DecisionApprove: "Approve & send", DecisionFeedback: "Feedback", DecisionDontReply: "Don't reply"} {
		if got := c.ChatDecisionLabel(d); got != want {
			t.Errorf("the %s button reads %q, want %q", d, got, want)
		}
	}
	if m := c.Messages[0]; m.Text != "Hola, ¿cómo funciona?\nGracias" || m.Variants["EN"] != "Hi, how does it work?\nThanks" || m.Time != "14:30" {
		t.Errorf("message 1 is %+v", m)
	}
	if m := c.Messages[1]; m.Text != "" || m.Media != "audio" {
		t.Errorf("message 2 (a voice note) is %+v", m)
	}
	if m := c.Messages[2]; m.Text != "We build it for you." || m.From != ChatUs {
		t.Errorf("message 3 is %+v", m)
	}
	again, err := json.Marshal(blocks)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Parse(again); err != nil {
		t.Fatalf("the stored blocks do not parse again: %v", err)
	}
	b, _, err := Parse([]byte(`[{"type":"chat","id":"c","decisions":["dont_reply","approve"],"draft":{"text":"x"}}]`))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(b[0].ChatDecisions(), ","); got != "approve,dont_reply" {
		t.Errorf("decisions [dont_reply, approve] offers %q", got)
	}
	// A chat may hold messages only (no draft), or a draft only.
	if _, _, err := Parse([]byte(`[{"type":"chat","id":"c","messages":[{"from":"them","text":"hi"}]}]`)); err != nil {
		t.Errorf("a chat of messages only: %v", err)
	}
}

// TestParseRefusesABadChat: each refusal names its mistake.
func TestParseRefusesABadChat(t *testing.T) {
	msg := func(m string) string { return `[{"type":"chat","id":"c","messages":[` + m + `]}]` }
	langs := func(m string) string {
		return `[{"type":"chat","id":"c","variants":["EN","ES"],"messages":[` + m + `]}]`
	}
	many := make([]string, MaxChatMessages+1)
	for i := range many {
		many[i] = `{"from":"them","text":"m` + fmt.Sprint(i) + `"}`
	}
	for _, c := range []struct{ name, blocks, want string }{
		{"no id", `[{"type":"chat","draft":{"text":"x"}}]`, "a chat needs an id"},
		{"nothing to show", `[{"type":"chat","id":"c"}]`, "a chat needs messages, a draft or both"},
		{"too many messages", msg(strings.Join(many, ",")), "at most 200 messages (this one has 201)"},
		{"no from", msg(`{"text":"hi"}`), `message 1: from is "them" or "us", not ""`},
		{"a bad from", msg(`{"from":"me","text":"hi"}`), `message 1: from is "them" or "us", not "me"`},
		{"no text and no media", msg(`{"from":"them","text":"   "}`), "message 1 needs text (or media"},
		{"an unknown media", msg(`{"from":"them","media":"gif"}`), `media "gif" is not audio, image, video, document or sticker`},
		{"a text too long", msg(`{"from":"them","text":"` + strings.Repeat("a", MaxChatTextRunes+1) + `"}`), "message 1 is 4001 characters; a message holds at most 4000"},
		{"a control character", msg(`{"from":"them","text":"a\u0007b"}`), "message 1 holds a control character (U+0007)"},
		{"a direction override", msg(`{"from":"them","text":"a‮b"}`), "message 1 holds a text-direction control (U+202E)"},
		{"an asset reference", msg(`{"from":"them","text":"see ` + galRef(7) + `"}`), "message 1 holds an asset reference (" + galRef(7) + ")"},
		{"a run longer than an id", msg(`{"from":"them","text":"see ` + galRef(7) + `xyz"}`), "message 1 holds an asset reference"},
		{"a reference in a variant", langs(`{"from":"them","text":"hi","variants":{"ES":"` + galRef(7) + `"}}`), "message 1 (ES) holds an asset reference"},
		{"a two-line time", msg(`{"from":"them","text":"hi","time":"14:30\n15:00"}`), "message 1: the time is one line"},
		{"a time too long", msg(`{"from":"them","text":"hi","time":"` + strings.Repeat("t", 41) + `"}`), "message 1: the time is longer than 40 characters"},
		{"variants without the chat's", msg(`{"from":"them","text":"hi","variants":{"EN":"hi"}}`), "message 1 has variants, but the chat has none"},
		{"an unknown variant", langs(`{"from":"them","text":"hi","variants":{"FR":"salut"}}`), `message 1 has variant "FR", which is not one of the chat's variants (EN, ES)`},
		{"an empty variant", langs(`{"from":"them","text":"hi","variants":{"ES":"  "}}`), `message 1: variant "ES" is empty`},
		{"a bad variant text", langs(`{"from":"them","text":"hi","variants":{"ES":"a‮b"}}`), "message 1 (ES) holds a text-direction control"},
		{"one variant", `[{"type":"chat","id":"c","variants":["EN"],"draft":{"text":"x"}}]`, "a chat has 2 to 6 variants"},
		{"an empty draft", `[{"type":"chat","id":"c","draft":{"text":" "}}]`, "the draft needs text"},
		{"a draft with an unknown field", `[{"type":"chat","id":"c","draft":{"text":"x","media":"audio"}}]`, `unknown field "media"`},
		{"an unknown decision", `[{"type":"chat","id":"c","draft":{"text":"x"},"decisions":["approve","change"]}]`, `decision "change" is not approve, feedback or dont_reply`},
		{"a duplicate decision", `[{"type":"chat","id":"c","draft":{"text":"x"},"decisions":["approve","approve"]}]`, `decision "approve" is listed twice`},
		{"a label of a decision not offered", `[{"type":"chat","id":"c","draft":{"text":"x"},"decisions":["approve"],"decision_labels":{"feedback":"Ask"}}]`,
			`decision_labels names "feedback", which is not one of this chat's decisions (approve)`},
		{"an empty label", `[{"type":"chat","id":"c","draft":{"text":"x"},"decision_labels":{"approve":" "}}]`, "the label of approve is empty"},
		{"a label too long", `[{"type":"chat","id":"c","draft":{"text":"x"},"decision_labels":{"approve":"` + strings.Repeat("a", 61) + `"}}]`, "the label of approve is longer than 60 characters"},
		{"a header too long", `[{"type":"chat","id":"c","draft":{"text":"x"},"header":"` + strings.Repeat("h", MaxMarkdownBytes+1) + `"}]`, "a chat's header holds at most 64 KiB"},
		{"a field the chat does not take", `[{"type":"chat","id":"c","draft":{"text":"x"},"items":[{"id":"a","title":"T","body":"x"}]}]`, "does not take items"},
		{"chat fields on another block", `[{"type":"approval","id":"a","label":"x","messages":[{"from":"them","text":"hi"}]}]`, "does not take messages"},
		{"a review's decision on a chat's field", `[{"type":"review","id":"r","decision_labels":{"approve":"Yes"},"items":[{"id":"a","title":"T","body":"x"}]}]`, "does not take decision_labels"},
		{"a chat decision on a review", `[{"type":"review","id":"r","decisions":["feedback"],"items":[{"id":"a","title":"T","body":"x"}]}]`, `decision "feedback" is not approve, change or drop`},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Parse([]byte(c.blocks))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse = %v, want ErrInvalid containing %q", err, c.want)
			}
		})
	}
}

func chatSubmit(blocks []Block, data string) (string, error) {
	out, err := CheckSubmit(blocks, "maria", json.RawMessage(data))
	return string(out), err
}

// TestCheckSubmitStoresAChatsDecision: each decision as stored (feedback
// trimmed), and how its owner reads it, in the chat's own words.
func TestCheckSubmitStoresAChatsDecision(t *testing.T) {
	blocks := mustChat(t)
	for _, c := range []struct{ data, stored, label, feedback string }{
		{`{"decision":"approve"}`, `{"decision":"approve"}`, "Approve & send", ""},
		{`{"decision":"dont_reply"}`, `{"decision":"dont_reply"}`, "Don't reply", ""},
		{`{"decision":"feedback","feedback":"  Say the price first.  "}`, `{"decision":"feedback","feedback":"Say the price first."}`, "Feedback", "Say the price first."},
	} {
		got, err := chatSubmit(blocks, c.data)
		if err != nil {
			t.Fatalf("%s: %v", c.data, err)
		}
		if got != c.stored {
			t.Errorf("%s stored %s, want %s", c.data, got, c.stored)
		}
		a := DescribeAnswer(blocks, "maria", []byte(got))
		want := []AnswerLine{{Label: "Decision", Value: c.label}}
		if c.feedback != "" {
			want = append(want, AnswerLine{Label: "Feedback", Value: c.feedback})
		}
		if a.Heading != "María (WhatsApp)" || fmt.Sprint(a.Lines) != fmt.Sprint(want) {
			t.Errorf("%s is described as %+v, want %+v", c.data, a, want)
		}
	}
	// A chat with no label is "A chat".
	b, _, _ := Parse([]byte(`[{"type":"chat","id":"maria","draft":{"text":"x"}}]`))
	if a := DescribeAnswer(b, "maria", []byte(`{"decision":"approve"}`)); a.Heading != "A chat" || a.Lines[0].Value != "Approve" {
		t.Errorf("an unlabelled chat's response: %+v", a)
	}
}

// TestCheckSubmitRefusesWhatAChatDoesNotSend: each refusal named, then the
// controls (a note at its bound is taken).
func TestCheckSubmitRefusesWhatAChatDoesNotSend(t *testing.T) {
	blocks := mustChat(t)
	narrow, _, err := Parse([]byte(`[{"type":"chat","id":"maria","decisions":["approve","feedback"],"draft":{"text":"x"}}]`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		blocks []Block
		data   string
		want   string
	}{
		{"an unknown decision", blocks, `{"decision":"maybe"}`, "the decision is approve, feedback or dont_reply"},
		{"a decision the chat does not offer", narrow, `{"decision":"dont_reply"}`, "the decision is approve or feedback"},
		{"feedback without a note", blocks, `{"decision":"feedback"}`, "feedback needs a note"},
		{"feedback with a blank note", blocks, `{"decision":"feedback","feedback":"   "}`, "feedback needs a note"},
		{"a note on an approval", blocks, `{"decision":"approve","feedback":"nice"}`, "only feedback takes a note"},
		{"a note too long", blocks, `{"decision":"feedback","feedback":"` + strings.Repeat("n", MaxChatFeedbackRunes+1) + `"}`, "longer than 2000 characters"},
		{"an unknown field", blocks, `{"decision":"approve","variant":"EN"}`, "a chat sends {decision, feedback?}"},
		{"not the shape", blocks, `{"decisions":[]}`, "a chat sends {decision, feedback?}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := chatSubmit(c.blocks, c.data)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("CheckSubmit = %v, want ErrInvalid containing %q", err, c.want)
			}
		})
	}
	if _, err := chatSubmit(blocks, `{"decision":"feedback","feedback":"`+strings.Repeat("é", MaxChatFeedbackRunes)+`"}`); err != nil {
		t.Errorf("control: a note of %d letters was refused: %v", MaxChatFeedbackRunes, err)
	}
}

// TestAChatIsDrawnEscaped: every author string escaped (a <script> and
// quotes inert, in text and in attributes); theirs on the left, ours on the
// right, the draft a bubble of its own; a voice note's chip; the header the
// page's markdown, folded; exactly one language shown of each text; the
// decisions as one-press submit buttons, Feedback a toggle of its note.
func TestAChatIsDrawnEscaped(t *testing.T) {
	evil := `<script>alert("x")</script>'"`
	esc := `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;&#39;&#34;`
	md := func(s string) string { return "<p>" + html.EscapeString(s) + "</p>" }
	v := Version{Title: "x", Version: 2, Blocks: []Block{{Type: BlockChat, ID: "c1", Label: "L " + evil, Header: "H " + evil, Variants: []string{"EN", "E" + evil},
		Messages: []ChatMessage{
			{From: ChatThem, Text: "hola " + evil, Time: "9:1" + evil, Variants: map[string]string{"EN": "hello " + evil}},
			{From: ChatThem, Media: "audio"},
			{From: ChatUs, Text: "two\nlines"},
		},
		Draft:          &ChatDraft{Text: "draft " + evil},
		DecisionLabels: map[string]string{DecisionApprove: "OK " + evil},
		SubmitLabel:    "S " + evil,
	}}}
	blocks := contentBlocks(t, Content(v, RenderOptions{Markdown: md}))
	if n := strings.Count(blocks, "<script"); n != 0 {
		t.Errorf("an agent's <script> came through unescaped %d time(s):\n%s", n, blocks)
	}
	for _, want := range []string{
		// The page's one switch, before the chat.
		`<div class="mp-chat-langs" role="group" aria-label="Language" data-muster-chat-langs><button type="button" class="mp-secondary" data-muster-chat-lang-btn="EN" aria-pressed="true">EN</button>` +
			`<button type="button" class="mp-secondary" data-muster-chat-lang-btn="E` + esc + `" aria-pressed="false">E` + esc + `</button></div>` + "\n" +
			`<section class="mp-block mp-chat" data-muster-component="c1" data-muster-kind="chat" data-muster-decisions="approve feedback dont_reply" aria-labelledby="c1-l"><p class="mp-label" id="c1-l">L ` + esc + `</p>`,
		`<details class="mp-chat-header"><summary>What we know</summary><div class="mp-markdown"><p>H ` + esc + `</p></div></details>`,
		// Theirs: EN shown, the other variant (its text, as it has no variant
		// of that name) hidden.
		`<li class="mp-chat-msg mp-chat-them" data-muster-message="0" data-muster-from="them"><div class="mp-chat-bubble" dir="auto"><span class="mp-sr">They wrote: </span>` +
			`<p class="mp-chat-text" data-muster-chat-lang="EN">hello ` + esc + `</p><p class="mp-chat-text" data-muster-chat-lang="E` + esc + `" hidden>hola ` + esc + `</p>` +
			`<span class="mp-chat-time">9:1` + esc + `</span></div></li>`,
		`<li class="mp-chat-msg mp-chat-them" data-muster-message="1" data-muster-from="them"><div class="mp-chat-bubble" dir="auto"><span class="mp-sr">They wrote: </span>` +
			`<span class="mp-chat-media" data-muster-media="audio">Audio</span></div></li>`,
		// Ours, with no variants: one text, shown in every language.
		`<li class="mp-chat-msg mp-chat-us" data-muster-message="2" data-muster-from="us"><div class="mp-chat-bubble" dir="auto"><span class="mp-sr">We wrote: </span>` +
			`<p class="mp-chat-text">two` + "\n" + `lines</p></div></li>`,
		`<li class="mp-chat-msg mp-chat-us mp-chat-draft" data-muster-draft><div class="mp-chat-bubble" dir="auto"><span class="mp-chat-tag">Draft reply</span><p class="mp-chat-text">draft ` + esc + `</p></div></li></ol>`,
		`<form data-muster-form class="mp-chat-decide"><div class="mp-buttons" role="group" aria-label="Decide"><button type="submit" name="decision" value="approve">OK ` + esc + `</button>` +
			`<button type="button" class="mp-secondary" data-muster-chat-feedback aria-expanded="false" aria-controls="c1-f">Feedback</button>` +
			`<button type="submit" class="mp-secondary" name="decision" value="dont_reply">Don&#39;t reply</button></div>`,
		`<div class="mp-chat-feedback" id="c1-f" hidden><label for="c1-t">Your feedback or question</label><textarea id="c1-t" name="feedback" rows="3" maxlength="2000"></textarea>` +
			`<div class="mp-send"><button type="submit" name="decision" value="feedback" aria-keyshortcuts="Control+Enter Meta+Enter">S ` + esc + `</button>` + keysHint + `</div></div>`,
	} {
		if !strings.Contains(blocks, want) {
			t.Errorf("the chat lacks\n%s\n---- in ----\n%s", want, blocks)
		}
	}
	// Exactly one language of the message is shown: of its two
	// language paragraphs, one is not hidden, and it is the first language's.
	langs := regexp.MustCompile(`<p class="mp-chat-text" data-muster-chat-lang="([^"]*)"( hidden)?>`).FindAllStringSubmatch(blocks, -1)
	var shown []string
	for _, m := range langs {
		if m[2] == "" {
			shown = append(shown, m[1])
		}
	}
	if len(langs) != 2 || strings.Join(shown, ",") != "EN" {
		t.Errorf("%d language paragraphs, shown %v; want 2, only EN shown", len(langs), shown)
	}
	// A chat without feedback has no note; one without variants no switch.
	narrow := contentBlocks(t, Content(Version{Title: "x", Version: 1, Blocks: []Block{{Type: BlockChat, ID: "c", Decisions: []string{DecisionApprove}, Draft: &ChatDraft{Text: "x"}}}}, RenderOptions{}))
	if strings.Contains(narrow, "data-muster-chat-feedback") || strings.Contains(narrow, "<textarea") || strings.Contains(narrow, "data-muster-chat-langs") || strings.Contains(narrow, "mp-chat-header") {
		t.Errorf("an approve-only chat with no variants or header draws a note, a switch or a header: %s", narrow)
	}
}

// TestOneLanguageSwitchFlipsEveryChat: two chats with variants share ONE
// switch (their variants in the order first named), each chat's texts drawn
// once per page language — a language a chat has no variant of shows the
// message's own text.
func TestOneLanguageSwitchFlipsEveryChat(t *testing.T) {
	blocks, _, err := Parse([]byte(`[
	 {"type":"chat","id":"a","variants":["EN","ES"],"messages":[{"from":"them","text":"uno","variants":{"EN":"one"}}]},
	 {"type":"markdown","text":"between"},
	 {"type":"chat","id":"b","variants":["ES","FR"],"messages":[{"from":"them","text":"dos","variants":{"FR":"deux"}}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ChatVariants(blocks), ","); got != "EN,ES,FR" {
		t.Errorf("ChatVariants = %s", got)
	}
	doc := contentBlocks(t, Content(Version{Title: "x", Version: 1, Blocks: blocks}, RenderOptions{}))
	if n := strings.Count(doc, "data-muster-chat-langs"); n != 1 {
		t.Errorf("%d switches, want one for the page", n)
	}
	for _, want := range []string{
		`<p class="mp-chat-text" data-muster-chat-lang="EN">one</p><p class="mp-chat-text" data-muster-chat-lang="ES" hidden>uno</p><p class="mp-chat-text" data-muster-chat-lang="FR" hidden>uno</p>`,
		`<p class="mp-chat-text" data-muster-chat-lang="EN">dos</p><p class="mp-chat-text" data-muster-chat-lang="ES" hidden>dos</p><p class="mp-chat-text" data-muster-chat-lang="FR" hidden>deux</p>`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("the page lacks %s\n%s", want, doc)
		}
	}
}

// TestAChatAndMarkdownVersionIsScriptFree: a chat is muster's own component,
// not an html block — so a version of a chat and markdown runs no script of
// the page's, and its owner's view gets no "Send as you?" bar: Approve
// records on one press.
func TestAChatAndMarkdownVersionIsScriptFree(t *testing.T) {
	blocks := mustChat(t)
	if HasHTML(blocks) {
		t.Fatal("a version of a chat and markdown counts as having an html block")
	}
	markup := contentBlocks(t, Content(Version{Title: "x", Version: 1, Blocks: blocks}, RenderOptions{Markdown: func(s string) string { return "<p>" + s + "</p>" }}))
	if strings.Contains(strings.ToLower(markup), "<script") {
		t.Errorf("the chat's markup carries a script of its own: %s", markup)
	}
	bar := func(blocks []Block) (bool, bool) {
		shell := Shell(ShellView{Title: "x", FrameSrc: "/c", Base: "/pages/7/versions/1", Nonce: "N", Owner: &OwnerChrome{Version: 1, ScriptFree: !HasHTML(blocks)}})
		i := strings.Index(shell, "<script nonce=")
		return strings.Contains(shell[:i], "data-send-confirm"), strings.Contains(shell[i:], ",CONFIRM=true,")
	}
	if drawn, waits := bar(blocks); drawn || waits {
		t.Errorf("the owner's view of a chat and markdown: bar drawn %v, relay waits %v; want neither", drawn, waits)
	}
	with := append(append([]Block(nil), blocks...), Block{Type: BlockHTML, HTML: "<p>x</p>"})
	if drawn, waits := bar(with); !drawn || !waits {
		t.Errorf("control: a chat beside an html block: bar drawn %v, relay waits %v; want both", drawn, waits)
	}
}

// TestAChatsSDKAndKeys: the chat's language is kept under ReviewVariantKey
// only when a chat has variants (a chat keeps nothing else: each decision is
// sent at once); the SDK carries the chat's script and styles only with a
// chat; its submit path sends a chat's decision and feedback, and Ctrl+Enter
// in a chat never falls back to its first submit (Approve).
func TestAChatsSDKAndKeys(t *testing.T) {
	v := Version{Title: "x", Version: 3, Blocks: mustChat(t)}
	if got := strings.Join(KeepKeys(v), ","); got != "variant" {
		t.Errorf("KeepKeys = %q, want the variant key only", got)
	}
	plainChat, _, err := Parse([]byte(`[{"type":"chat","id":"c","draft":{"text":"x"}}]`))
	if err != nil {
		t.Fatal(err)
	}
	if got := KeepKeys(Version{Version: 1, Blocks: plainChat}); len(got) != 0 {
		t.Errorf("KeepKeys of a chat with no variants = %v, want none", got)
	}
	doc := Content(v, RenderOptions{})
	for _, want := range []string{
		"function chatShow(x,keep){", "function chatSent(sec,sub){", ".mp-chat-draft .mp-chat-bubble{background:transparent;color:var(--fg);border:2px dashed var(--accent)}",
		` gal();rev();chat();large();toc();keyHints();`,
		`if(kind==="chat"){var cd={decision:submitter&&submitter.value||""};if(cd.decision==="feedback")cd.feedback=form.elements.feedback?form.elements.feedback.value:"";return cd;}`,
		`if(!sub&&kind==="chat"&&t.getAttribute("name")==="feedback")sub=form.querySelector('button[name="decision"][value="feedback"]');`,
		`if(ok){say("Sent. Thank you.");form.reset();if(decides(kind))decided(sec,sub,kind);next(sec);}`,
		`function decides(kind){return kind==="chat"||kind==="approval";}`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("the content lacks %q", want)
		}
	}
	plain := Content(Version{Title: "x", Version: 1, Blocks: []Block{{Type: BlockMarkdown, Text: "x"}}}, RenderOptions{})
	if strings.Contains(plain, "function chatShow(") || strings.Contains(plain, ".mp-chat-bubble") || !strings.Contains(plain, "function chat(){}function chatSent(){}") {
		t.Error("a version with no chat carries the chat's script or styles")
	}
}

// TestAChatsHeaderRefersToThePagesAssets: an image in a chat's header is one
// the version refers to.
func TestAChatsHeaderRefersToThePagesAssets(t *testing.T) {
	b := []Block{{Type: BlockChat, ID: "c", Header: "![logo](" + galRef(5) + ")", Draft: &ChatDraft{Text: "x"}}}
	if got := strings.Join(AssetRefs(b), ","); got != assetID(5) {
		t.Errorf("AssetRefs = %s, want %s", got, assetID(5))
	}
}

// TestAChatTakesWordsThatAreNotAnAssetReference: only "asset:" and a run of
// an upload id's length (22) or more is a reference; "asset:abc", a word
// like "asset:logo" and a run one short of an id are text, kept as written.
func TestAChatTakesWordsThatAreNotAnAssetReference(t *testing.T) {
	short := "asset:" + strings.Repeat("a", 21)
	for _, text := range []string{"see asset:abc", "the asset:logo file", short, "asset: and more"} {
		b, _, err := Parse([]byte(`[{"type":"chat","id":"c","messages":[{"from":"them","text":"` + text + `"}],"draft":{"text":"` + text + `"}}]`))
		if err != nil {
			t.Errorf("%q was refused: %v", text, err)
			continue
		}
		if got := b[0].Messages[0].Text; got != text {
			t.Errorf("%q was kept as %q", text, got)
		}
	}
	// Control: a run of exactly 22 is refused, in the draft too.
	if _, _, err := Parse([]byte(`[{"type":"chat","id":"c","draft":{"text":"` + "asset:" + strings.Repeat("a", 22) + `"}}]`)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "the draft holds an asset reference") {
		t.Errorf("control: a 22-letter reference in the draft: %v", err)
	}
}

// chatsWithVariants is a page of one chat per variant list, each a message
// with a text per variant.
func chatsWithVariants(lists ...[]string) string {
	var bs []string
	for i, vs := range lists {
		q := make([]string, len(vs))
		tv := make([]string, len(vs))
		for j, v := range vs {
			q[j] = `"` + v + `"`
			tv[j] = `"` + v + `":"t ` + v + `"`
		}
		bs = append(bs, fmt.Sprintf(`{"type":"chat","id":"c%d","variants":[%s],"messages":[{"from":"them","text":"t","variants":{%s}}]}`, i, strings.Join(q, ","), strings.Join(tv, ",")))
	}
	return "[" + strings.Join(bs, ",") + "]"
}

// TestAPageBoundsItsChatLanguages: every chat draws each text with variants
// once per PAGE language, so the union of the page's chat (and review)
// variants is at most MaxReviewVariants. Two chats of four disjoint variants
// are refused, naming the count; two of four sharing two (six in all) are
// taken; a review's variants count with the chats'.
func TestAPageBoundsItsChatLanguages(t *testing.T) {
	_, _, err := Parse([]byte(chatsWithVariants([]string{"A", "B", "C", "D"}, []string{"E", "F", "G", "H"})))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "the page's chats and reviews name 8 different variants (A, B, C, D, E, F, G, …); a page with a chat has at most 6") {
		t.Errorf("two chats of four disjoint variants: %v", err)
	}
	b, _, err := Parse([]byte(chatsWithVariants([]string{"A", "B", "C", "D"}, []string{"C", "D", "E", "F"})))
	if err != nil {
		t.Fatalf("two chats of four sharing two (six in all) were refused: %v", err)
	}
	if got := strings.Join(ChatVariants(b), ","); got != "A,B,C,D,E,F" {
		t.Errorf("ChatVariants = %s", got)
	}
	review := `{"type":"review","id":"r","variants":["X","Y"],"items":[{"id":"a","title":"T","body":"x"}]}`
	withReview := strings.TrimSuffix(chatsWithVariants([]string{"A", "B", "C", "D"}, []string{"C", "D", "E", "F"}), "]") + "," + review + "]"
	if _, _, err := Parse([]byte(withReview)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "name 8 different variants") {
		t.Errorf("six chat variants and a review's two more: %v", err)
	}
	// A page whose chats have no variants keeps each review's own bound:
	// two reviews of different languages beside a plain chat are taken.
	plain := `[{"type":"chat","id":"c","draft":{"text":"x"}},` + review + `,{"type":"review","id":"r2","variants":["P","Q","S","U","V"],"items":[{"id":"a","title":"T","body":"x"}]}]`
	if _, _, err := Parse([]byte(plain)); err != nil {
		t.Errorf("reviews of seven languages beside a chat with none were refused: %v", err)
	}
}

// TestAChatPageRendersWithinABoundOfItsSize: whatever a version a page takes,
// its content is at most chatRenderFactor times its stored blocks (plus the
// page's fixed styles and script). Two cases: the largest page the bound
// allows (100 chats of the same six languages, each of many short messages
// with one variant: every text drawn six times, the worst ratio), which must
// be taken; and 40 chats of six DIFFERENT languages each, which must be
// refused or bounded (before the page bound it drew each text 240 times).
func TestAChatPageRendersWithinABoundOfItsSize(t *testing.T) {
	const chatRenderFactor = 20
	base := len(Content(Version{Title: "x", Version: 1, Blocks: []Block{{Type: BlockChat, ID: "c", Draft: &ChatDraft{Text: "x"}}}}, RenderOptions{}))
	page := func(chats, msgs int, langs func(i int) []string) []Block {
		out := make([]Block, chats)
		for i := range out {
			vs := langs(i)
			ms := make([]ChatMessage, msgs)
			for j := range ms {
				ms[j] = ChatMessage{From: ChatThem, Text: "m", Variants: map[string]string{vs[0]: "v"}}
			}
			out[i] = Block{Type: BlockChat, ID: fmt.Sprintf("c%d", i), Variants: vs, Messages: ms}
		}
		return out
	}
	same := func(int) []string { return []string{"A", "B", "C", "D", "E", "F"} }
	distinct := func(i int) []string {
		vs := make([]string, 6)
		for j := range vs {
			vs[j] = fmt.Sprintf("L%d", i*6+j)
		}
		return vs
	}
	for _, c := range []struct {
		name     string
		blocks   []Block
		mustTake bool
	}{
		{"100 chats of the same six languages", page(MaxBlocks, 100, same), true},
		{"40 chats of six different languages each", page(40, 10, distinct), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			blocks, size, err := Validate(c.blocks)
			if err != nil {
				if c.mustTake {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			got := len(Content(Version{Title: "x", Version: 1, Blocks: blocks}, RenderOptions{}))
			if got-base > chatRenderFactor*size {
				t.Errorf("%d bytes stored render as %d (%.0fx); the bound is %dx", size, got-base, float64(got-base)/float64(size), chatRenderFactor)
			}
			if c.mustTake && size < 256<<10 {
				t.Errorf("control: the page is only %d KiB stored; it should be a large one", size>>10)
			}
		})
	}
}
