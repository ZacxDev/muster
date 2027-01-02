package pages

import (
	"encoding/json"
	"html"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// THE CHAT BLOCK (docs/pages.md#chat): one conversation to read and decide
// on — a WhatsApp thread with the reply an agent drafted — drawn as chat
// bubbles (theirs on the left, ours on the right in the accent, the draft a
// dashed bubble on our side), with an optional folded markdown header ("what
// we know") and the decision buttons under it.
//
// Approve and Don't reply are ONE press each: a submit button of the chat's
// form, sent through the SDK's own submit path like an approval's. Feedback
// unfolds a note with its own Send. The response is {decision, feedback?}.
//
// Every message is the agent's TEXT, escaped here and drawn with its line
// breaks; nothing in a message is markdown. The header is the page's
// markdown, as a markdown block's.
//
// With variants (two languages), each message and the draft may carry one
// text per variant; the page draws ONE language switch above its blocks
// (chatLangSwitch) that flips every chat at once, and only one language is
// ever shown. The choice is kept under ReviewVariantKey, the page's one key
// for it, so a review on the same page follows it too.
//
// It is muster's own markup and script, NOT an html block: a version of
// built-in blocks only (a chat among them) is still script-free (HasHTML),
// so the owner's view sends at once, without the "Send as you?" bar.
// ---------------------------------------------------------------------------

// Who a chat message is from (ChatMessage.From): the other person, or us
// (the side the owner and their agent write from).
const (
	ChatThem = "them"
	ChatUs   = "us"
)

// chatMediaKinds is every kind a message's media chip may name, in the order
// a refusal lists them; chatMediaWords is what each chip reads.
var (
	chatMediaKinds = []string{"audio", "image", "video", "document", "sticker"}
	chatMediaWords = map[string]string{"audio": "Audio", "image": "Image", "video": "Video", "document": "Document", "sticker": "Sticker"}
)

// ChatMessage is one message of a chat (Block.Messages): who sent it, its
// text (with its line breaks), an optional time as the agent writes it
// ("14:32", "Mon 9:14"), an optional media chip (what was attached: the
// attachment itself is not drawn) and, in a chat with variants, its text per
// variant. A message with media may have no text.
type ChatMessage struct {
	From     string            `json:"from"`
	Text     string            `json:"text,omitempty"`
	Time     string            `json:"time,omitempty"`
	Media    string            `json:"media,omitempty"`
	Variants map[string]string `json:"variants,omitempty"`
}

// ChatDraft is a chat's reply waiting for the decision (Block.Draft): its
// text and, in a chat with variants, its text per variant.
type ChatDraft struct {
	Text     string            `json:"text"`
	Variants map[string]string `json:"variants,omitempty"`
}

// chatButton is each decision's button as drawn when the chat names no label
// of its own (Block.DecisionLabels).
var chatButton = map[string]string{DecisionApprove: "Approve", DecisionFeedback: "Feedback", DecisionDontReply: "Don't reply"}

// ChatDecisions is what b's viewer may decide of the conversation, in button
// order: its Decisions, or all three.
func (b Block) ChatDecisions() []string {
	if len(b.Decisions) == 0 {
		return chatDecisions
	}
	out := make([]string, 0, len(b.Decisions))
	for _, d := range chatDecisions {
		if contains(b.Decisions, d) {
			out = append(out, d)
		}
	}
	return out
}

// ChatDecisionLabel is decision d's words in chat b: its own label, or the
// decision's default (d itself for a decision no chat offers).
func (b Block) ChatDecisionLabel(d string) string {
	if l := b.DecisionLabels[d]; l != "" {
		return l
	}
	if l := chatButton[d]; l != "" {
		return l
	}
	return d
}

// HasChat reports whether blocks hold a chat (so the content document
// carries its styles and script).
func HasChat(blocks []Block) bool {
	for _, b := range blocks {
		if b.Type == BlockChat {
			return true
		}
	}
	return false
}

// ChatVariants is every variant of every chat of blocks, in the order they
// are first named: the page's one language switch (chatLangSwitch). None when
// no chat has variants.
func ChatVariants(blocks []Block) []string {
	var out []string
	for _, b := range blocks {
		if b.Type != BlockChat {
			continue
		}
		for _, v := range b.Variants {
			if !contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// isBidiControl reports whether r is a text-direction embedding, override or
// isolate (U+202A–U+202E, U+2066–U+2069): it could make a message read
// otherwise than it was written, so a chat refuses it. Letters of a
// right-to-left script are not controls and are drawn as written.
func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// chatText checks and cleans one text of a chat (a message's, the draft's or
// a variant of either): "\r\n" read as "\n", trimmed, at most
// MaxChatTextRunes, no control character but a line break or a tab, no
// text-direction control, and no asset reference — "asset:" and a run of
// assetIDLen or more of an id's letters (the SDK swaps the page's references
// in the markup: a message is words); "asset:abc" is text. where names it in
// a refusal.
func chatText(where, s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if n := utf8.RuneCountInString(s); n > MaxChatTextRunes {
		return "", invalid("%s is %d characters; a message holds at most %d", where, n, MaxChatTextRunes)
	}
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			return "", invalid("%s holds a control character (U+%04X); a message keeps its line breaks and tabs only", where, r)
		case isBidiControl(r):
			return "", invalid("%s holds a text-direction control (U+%04X); remove it", where, r)
		}
	}
	for _, m := range assetRefPattern.FindAllStringSubmatch(s, -1) {
		if len(m[1]) >= assetIDLen {
			return "", invalid("%s holds an asset reference (%s); a message is words — put an image in the header", where, cutRunes(m[0], 40))
		}
	}
	return s, nil
}

// assetIDLen is an upload's public id's length: "asset:" and a run of it is a
// reference (assetRefPattern). chatText refuses a run of at least that many,
// not exactly that many: the SDK swaps "asset:"+id for every id the page
// refers to wherever it occurs in the markup, so a longer run whose first 22
// are a referenced id would be swapped too. "asset:abc" is words.
const assetIDLen = 22

// chatTextVariants checks and cleans a message's or the draft's variants
// against b's: none, or an object whose keys are variants of the chat's,
// each a text chatText takes and not empty. A variant left out shows the
// message's own text.
func chatTextVariants(b *Block, where string, vs map[string]string) error {
	if len(vs) == 0 {
		return nil
	}
	if len(b.Variants) == 0 {
		return invalid("%s has variants, but the chat has none (give the chat variants, e.g. [\"EN\",\"ES\"], or leave the message's out)", where)
	}
	keys := make([]string, 0, len(vs))
	for k := range vs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !contains(b.Variants, k) {
			return invalid("%s has variant %q, which is not one of the chat's variants (%s)", where, cutRunes(k, 40), strings.Join(b.Variants, ", "))
		}
		t, err := chatText(where+" ("+k+")", vs[k])
		if err != nil {
			return err
		}
		if t == "" {
			return invalid("%s: variant %q is empty", where, k)
		}
		vs[k] = t
	}
	return nil
}

// validateChat checks a chat: messages (at most MaxChatMessages), a draft or
// both; each message from "them" or "us", with text or media (a media kind of
// chatMediaKinds), a one-line time of at most maxChatTimeRunes and variants of
// the chat's; the draft's text; the header (markdown, at most
// MaxMarkdownBytes); the variants (validateVariants); the decisions, a
// subset of approve, feedback and dont_reply, each once; and the decision
// labels, one line of at most maxSubmitLabel for a decision the chat offers.
func validateChat(b *Block) error {
	b.Header = strings.TrimSpace(b.Header)
	switch {
	case len(b.Messages) == 0 && b.Draft == nil:
		return invalid("a chat needs messages, a draft or both")
	case len(b.Messages) > MaxChatMessages:
		return invalid("a chat has at most %d messages (this one has %d)", MaxChatMessages, len(b.Messages))
	case len(b.Header) > MaxMarkdownBytes:
		return invalid("a chat's header holds at most %d KiB", MaxMarkdownBytes>>10)
	}
	if err := validateVariants(b); err != nil {
		return err
	}
	if len(b.Decisions) > 0 {
		seen := map[string]bool{}
		for _, d := range b.Decisions {
			switch {
			case !contains(chatDecisions, d):
				return invalid("decision %q is not approve, feedback or dont_reply", cutRunes(d, 40))
			case seen[d]:
				return invalid("decision %q is listed twice", d)
			}
			seen[d] = true
		}
	}
	if len(b.DecisionLabels) > 0 {
		offered := b.ChatDecisions()
		keys := make([]string, 0, len(b.DecisionLabels))
		for k := range b.DecisionLabels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			l := strings.TrimSpace(b.DecisionLabels[k])
			b.DecisionLabels[k] = l
			switch {
			case !contains(offered, k):
				return invalid("decision_labels names %q, which is not one of this chat's decisions (%s)", cutRunes(k, 40), strings.Join(offered, ", "))
			case l == "":
				return invalid("decision_labels: the label of %s is empty", k)
			case utf8.RuneCountInString(l) > maxSubmitLabel:
				return invalid("decision_labels: the label of %s is longer than %d characters", k, maxSubmitLabel)
			case !plainLine(l):
				return invalid("decision_labels: the label of %s holds a control or text-direction character", k)
			}
		}
	}
	for i := range b.Messages {
		m := &b.Messages[i]
		where := "message " + strconv.Itoa(i+1)
		m.Time = strings.TrimSpace(m.Time)
		switch {
		case m.From != ChatThem && m.From != ChatUs:
			return invalid("%s: from is \"them\" or \"us\", not %q", where, cutRunes(m.From, 40))
		case m.Media != "" && chatMediaWords[m.Media] == "":
			return invalid("%s: media %q is not %s", where, cutRunes(m.Media, 40), orWords(chatMediaKinds))
		case utf8.RuneCountInString(m.Time) > maxChatTimeRunes:
			return invalid("%s: the time is longer than %d characters", where, maxChatTimeRunes)
		case !plainLine(m.Time):
			return invalid("%s: the time is one line, with no control or text-direction character", where)
		}
		t, err := chatText(where, m.Text)
		if err != nil {
			return err
		}
		m.Text = t
		if m.Text == "" && m.Media == "" {
			return invalid("%s needs text (or media, for an attachment with no caption)", where)
		}
		if err := chatTextVariants(b, where, m.Variants); err != nil {
			return err
		}
	}
	if d := b.Draft; d != nil {
		t, err := chatText("the draft", d.Text)
		if err != nil {
			return err
		}
		if t == "" {
			return invalid("the draft needs text")
		}
		d.Text = t
		if err := chatTextVariants(b, "the draft", d.Variants); err != nil {
			return err
		}
	}
	return nil
}

// ChatAnswer is a chat's response as a submit sends it and as it is stored:
// the decision and, with feedback, its note.
type ChatAnswer struct {
	Decision string `json:"decision"`
	Feedback string `json:"feedback,omitempty"`
}

// checkChatDecision checks a chat's {decision, feedback?} — a decision the
// chat offers; feedback (trimmed, at most MaxChatFeedbackRunes) with a
// Feedback and with nothing else — and returns it as stored.
func checkChatDecision(b Block, dec *json.Decoder) (json.RawMessage, error) {
	var in ChatAnswer
	if err := dec.Decode(&in); err != nil {
		return nil, invalid("a chat sends {decision, feedback?}")
	}
	allowed := b.ChatDecisions()
	if !contains(allowed, in.Decision) {
		return nil, invalid("the decision is %s", orWords(allowed))
	}
	in.Feedback = strings.TrimSpace(in.Feedback)
	switch {
	case in.Decision == DecisionFeedback && in.Feedback == "":
		return nil, invalid("feedback needs a note: say what should change, or ask your question")
	case in.Decision != DecisionFeedback && in.Feedback != "":
		return nil, invalid("only feedback takes a note")
	case utf8.RuneCountInString(in.Feedback) > MaxChatFeedbackRunes:
		return nil, invalid("the feedback is longer than %d characters", MaxChatFeedbackRunes)
	}
	return json.Marshal(in)
}

// describeChat is a chat's response as its owner reads it: the decision in
// the chat's own words, then the feedback.
func describeChat(b Block, data []byte) Answer {
	var in ChatAnswer
	_ = json.Unmarshal(data, &in)
	lines := []AnswerLine{{Label: "Decision", Value: orEmpty(b.ChatDecisionLabel(in.Decision))}}
	if in.Feedback != "" {
		lines = append(lines, AnswerLine{Label: "Feedback", Value: in.Feedback})
	}
	return Answer{Heading: orHeading(b.Label, "A chat"), Lines: lines}
}

// chatLangSwitch is the page's one language switch, drawn above its blocks
// when a chat has variants (langs: ChatVariants): a button per variant, the
// first pressed. chatJS flips every chat with it.
func chatLangSwitch(langs []string) string {
	var out strings.Builder
	out.WriteString(`<div class="mp-chat-langs" role="group" aria-label="Language" data-muster-chat-langs>`)
	for i, l := range langs {
		pressed := "false"
		if i == 0 {
			pressed = "true"
		}
		out.WriteString(`<button type="button" class="mp-secondary" data-muster-chat-lang-btn="` + html.EscapeString(l) + `" aria-pressed="` + pressed + `">` + html.EscapeString(l) + `</button>`)
	}
	out.WriteString(`</div>`)
	return out.String()
}

// chatTextHTML is one text of a chat as drawn: escaped, its line breaks kept
// (CSS). With variants and the page's languages (langs), one paragraph per
// language — the variant's text, or the text itself for a language it has
// none of — all but the first hidden, so exactly one is shown.
func chatTextHTML(text string, variants map[string]string, langs []string) string {
	esc := html.EscapeString
	if len(variants) == 0 || len(langs) == 0 {
		if text == "" {
			return ""
		}
		return `<p class="mp-chat-text">` + esc(text) + `</p>`
	}
	var out strings.Builder
	for i, l := range langs {
		t, ok := variants[l]
		if !ok {
			t = text
		}
		hide := ""
		if i > 0 {
			hide = " hidden"
		}
		out.WriteString(`<p class="mp-chat-text" data-muster-chat-lang="` + esc(l) + `"` + hide + `>` + esc(t) + `</p>`)
	}
	return out.String()
}

// chatLog is a chat's messages, oldest first, then its draft, each text once
// per language of langs. live marks each for the SDK; a large embed's
// (reading.go) is only read.
func chatLog(b Block, langs []string, live bool) string {
	esc := html.EscapeString
	var out strings.Builder
	out.WriteString(`<ol class="mp-chat-log" role="list">`)
	for i, m := range b.Messages {
		who, side := "They wrote", "them"
		if m.From == ChatUs {
			who, side = "We wrote", "us"
		}
		mark, media := "", ""
		if live {
			mark = ` data-muster-message="` + strconv.Itoa(i) + `" data-muster-from="` + side + `"`
			media = ` data-muster-media="` + m.Media + `"`
		}
		out.WriteString(`<li class="mp-chat-msg mp-chat-` + side + `"` + mark + `>` +
			`<div class="mp-chat-bubble" dir="auto"><span class="mp-sr">` + who + `: </span>`)
		if m.Media != "" {
			out.WriteString(`<span class="mp-chat-media"` + media + `>` + chatMediaWords[m.Media] + `</span>`)
		}
		out.WriteString(chatTextHTML(m.Text, m.Variants, langs))
		if m.Time != "" {
			out.WriteString(`<span class="mp-chat-time">` + esc(m.Time) + `</span>`)
		}
		out.WriteString(`</div></li>`)
	}
	if d := b.Draft; d != nil {
		mark := ""
		if live {
			mark = ` data-muster-draft`
		}
		out.WriteString(`<li class="mp-chat-msg mp-chat-us mp-chat-draft"` + mark + `>` +
			`<div class="mp-chat-bubble" dir="auto"><span class="mp-chat-tag">Draft reply</span>` + chatTextHTML(d.Text, d.Variants, langs) + `</div></li>`)
	}
	out.WriteString(`</ol>`)
	return out.String()
}

// renderChat is a chat's markup: its label; the header, folded, as the
// page's markdown; the messages, oldest first, then the draft; and the form
// of its decisions — Approve and Don't reply submit buttons (one press each),
// Feedback a toggle of the note and its own Send. Every author string is
// escaped. Nothing here runs: the SDK's submit path and chatJS do.
func renderChat(b Block, o RenderOptions) string {
	esc := html.EscapeString
	id := esc(b.ID)
	decs := b.ChatDecisions()
	var out strings.Builder
	out.WriteString(`<section class="mp-block mp-chat" data-muster-component="` + id + `" data-muster-kind="chat" data-muster-decisions="` + strings.Join(decs, " ") + `"`)
	if b.Label != "" {
		out.WriteString(` aria-labelledby="` + id + `-l"><p class="mp-label" id="` + id + `-l">` + esc(b.Label) + `</p>`)
	} else {
		out.WriteString(` aria-label="Conversation">`)
	}
	if b.Header != "" {
		md := `<pre>` + esc(b.Header) + `</pre>`
		if o.Markdown != nil {
			md = markdownWithAssets(b.Header, o)
		}
		out.WriteString(`<details class="mp-chat-header"><summary>What we know</summary><div class="mp-markdown">` + md + `</div></details>`)
	}
	out.WriteString(chatLog(b, o.chatLangs, true) + `<form data-muster-form class="mp-chat-decide"><div class="mp-buttons" role="group" aria-label="Decide">`)
	for i, d := range decs {
		cls := ""
		if i > 0 {
			cls = ` class="mp-secondary"`
		}
		label := esc(b.ChatDecisionLabel(d))
		if d == DecisionFeedback {
			out.WriteString(`<button type="button"` + cls + ` data-muster-chat-feedback aria-expanded="false" aria-controls="` + id + `-f">` + label + `</button>`)
			continue
		}
		out.WriteString(`<button type="submit"` + cls + ` name="decision" value="` + d + `">` + label + `</button>`)
	}
	out.WriteString(`</div>`)
	if contains(decs, DecisionFeedback) {
		out.WriteString(`<div class="mp-chat-feedback" id="` + id + `-f" hidden><label for="` + id + `-t">Your feedback or question</label>` +
			`<textarea id="` + id + `-t" name="feedback" rows="3" maxlength="` + strconv.Itoa(MaxChatFeedbackRunes) + `"></textarea>` +
			`<div class="mp-send"><button type="submit" name="decision" value="` + DecisionFeedback + `" aria-keyshortcuts="Control+Enter Meta+Enter">` +
			esc(submitLabel(b, "Send")) + `</button>` + keysHint + `</div></div>`)
	}
	out.WriteString(`<p class="mp-status" role="status" data-muster-status></p>` + changeButton + `</form></section>`)
	return out.String()
}

// chatJS is the SDK's chat part for version v, inside the SDK's own function
// (it uses send and the saved D, W, R, ST). A version with no chat gets a
// chat and a chatSent that do nothing.
//
// 🔴 IT USES NO PROMISE AND NO .then (the SDK's rule: a page's script may
// have replaced them) and builds every message to the shell through send.
//
//   - The page's language switch (chatLangSwitch) shows one language in
//     every chat at once, keeps the choice under ReviewVariantKey and shows
//     it in the page's reviews too; on load the kept choice is shown.
//   - Feedback unfolds (and folds) the chat's note and gives it the
//     keyboard. Approve, Don't reply and the note's Send are the form's
//     submit buttons: the SDK's submit path sends them (collect), one press,
//     one response.
//   - chatWord names the decision sent in the chat's own words, and
//     chatSent folds the note after a feedback is sent; the SDK's decided
//     (render.go) then settles the chat: "Sent: …", its buttons hidden and
//     held, a Change button in their place, so a repeat tap records nothing.
func chatJS(v Version) string {
	if !HasChat(v.Blocks) {
		return `function chat(){}function chatSent(){}function chatWord(){return "";}`
	}
	return `// THE CHAT (chat.go).
function chat(){
 var bs=D.querySelectorAll("[data-muster-chat-lang-btn]"),i;
 for(i=0;i<bs.length;i++)(function(b){b.addEventListener("click",function(){chatShow(b.getAttribute("data-muster-chat-lang-btn"),true);});})(bs[i]);
 var fs=D.querySelectorAll('section[data-muster-kind="chat"] [data-muster-chat-feedback]');
 for(i=0;i<fs.length;i++)(function(b){b.addEventListener("click",function(){chatNote(b,null);});})(fs[i]);
 if(bs.length)send("recall",` + jsString(ReviewVariantKey) + `,null,function(ok,x){if(ok&&typeof x==="string")chatShow(x,false);});
}
// chatShow shows language x in every chat (a language no button names is
// ignored); keep, when the viewer chose it, remembers it for the page and
// shows it in the page's reviews.
function chatShow(x,keep){
 var bs=D.querySelectorAll("[data-muster-chat-lang-btn]"),j,ok=false;
 for(j=0;j<bs.length;j++)if(bs[j].getAttribute("data-muster-chat-lang-btn")===x)ok=true;
 if(!ok)return;
 for(j=0;j<bs.length;j++)bs[j].setAttribute("aria-pressed",bs[j].getAttribute("data-muster-chat-lang-btn")===x?"true":"false");
 var ps=D.querySelectorAll("[data-muster-chat-lang]");for(j=0;j<ps.length;j++)ps[j].hidden=ps[j].getAttribute("data-muster-chat-lang")!==x;
 if(keep){send("keep",` + jsString(ReviewVariantKey) + `,x,function(){});if(typeof revShow==="function")revShow(x,false);}
}
// chatNote unfolds (on true), folds (false) or toggles (null) the note of
// the chat whose Feedback is b; unfolded, the note takes the keyboard.
function chatNote(b,on){
 var sec=b.closest("section"),p=sec&&sec.querySelector(".mp-chat-feedback");if(!p)return;
 if(on===null)on=p.hidden;p.hidden=!on;b.setAttribute("aria-expanded",on?"true":"false");
 if(on){var ta=p.querySelector("textarea");if(ta)ta.focus();}
}
// chatWord is the decision sub sent, in the chat's own words: Feedback's
// button's label for the note's Send.
function chatWord(sec,sub){
 var d=sub&&sub.value||"",fb=sec.querySelector("[data-muster-chat-feedback]");
 return d==="feedback"?(fb?fb.textContent:"Feedback"):(sub?sub.textContent:"");
}
function chatSent(sec,sub){
 var fb=sec.querySelector("[data-muster-chat-feedback]");
 if(fb&&sub&&sub.value==="feedback")chatNote(fb,false);
}`
}

// chatCSS is the chat's styles, carried by a version with a chat (Content):
// the palette's roles, as contentCSS names them. Phone first: a bubble is at
// most 85% of the column, so the sides read at 390 px.
const chatCSS = `.mp-chat .mp-label{margin:0 0 10px}
.mp-chat-langs{display:flex;gap:6px;flex-wrap:wrap;margin:0 0 14px}
.mp-chat-langs button{min-width:3.5rem}
.mp-chat-langs button[aria-pressed=true]{background:var(--accent);color:var(--on-accent);border-color:var(--accent)}
.mp-chat-header{margin:0 0 12px;border:1px solid var(--line);border-radius:12px;padding:0 14px}
.mp-chat-header summary{min-height:44px;display:flex;align-items:center;font-weight:600;cursor:pointer}
.mp-chat-header[open] summary{border-bottom:1px solid var(--line);margin-bottom:10px}.mp-chat-header .mp-markdown{padding:0 0 12px}
.mp-chat-log{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:6px}
.mp-chat-msg{display:flex;min-width:0}.mp-chat-them{justify-content:flex-start}.mp-chat-us{justify-content:flex-end}
.mp-chat-bubble{max-width:85%;min-width:0;padding:7px 12px 5px;border-radius:16px;background:var(--s1);color:var(--fg);border:1px solid var(--line);unicode-bidi:isolate;overflow-wrap:anywhere}
.mp-chat-them .mp-chat-bubble{border-bottom-left-radius:4px}
.mp-chat-us .mp-chat-bubble{background:var(--accent);color:var(--on-accent);border-color:var(--accent);border-bottom-right-radius:4px}
.mp-chat-draft{margin-top:6px}.mp-chat-draft .mp-chat-bubble{background:transparent;color:var(--fg);border:2px dashed var(--accent)}
.mp-chat-text{margin:0;white-space:pre-wrap}.mp-chat-text[hidden],.mp-chat-feedback[hidden]{display:none}
.mp-chat-time{display:block;margin-top:2px;font-size:12px;opacity:.75;text-align:end}
.mp-chat-media{display:inline-block;margin:0 0 4px;padding:0 8px;border-radius:999px;border:1px solid currentColor;font-size:12px;font-weight:600;opacity:.85}
.mp-chat-tag{display:block;margin:0 0 2px;font-size:12px;font-weight:700;color:var(--accent);text-transform:uppercase;letter-spacing:.04em}
.mp-chat-decide{margin-top:14px}
.mp-chat-decide [data-muster-chat-feedback][aria-expanded=true]{border-color:var(--accent)}
.mp-chat-feedback{display:flex;flex-direction:column;gap:6px}
.mp-sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}`
