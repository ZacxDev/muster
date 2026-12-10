package ui

// preview_chat.go — THE CHAT FRAME A PREVIEW EMBEDS (the UI kit's
// <muster-chat>, docs/ui-kit.md; internal/api preview_chat.go serves it).
//
// A muster-origin page the preview page frames. It draws the conversation
// with muster's own chat pieces — the chat bubble (chatBubbleOf), the message
// body and its markdown renderer (chatMessageBody: escape-first, safe as
// innerHTML), the tool row (toolChip) — and talks to two parties:
//
//   - muster's /embed/preview-chat/api/* routes, with the chat token the page
//     handed it in an Authorization header (never a cookie: a third-party
//     frame is sent none, and the token is held in this page's memory only);
//   - the preview page that frames it, by postMessage, to EXACTLY the one
//     origin the server validated and put in this page's frame-ancestors
//     (PreviewChatView.Origin): every message it sends names that origin as
//     its target, and every message it reads must come from that origin AND
//     from its own parent window. 🔴 THAT CHECK IS MUSTER'S SIDE OF THE
//     ORIGIN VALIDATION; the kit's element checks muster's origin on its side.
//
// The protocol (v1) is docs/ui-kit.md's "<muster-chat>" section.

import (
	"encoding/json"
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/web"
)

// PreviewChatNotSetUp is what the chat says on a server with no management
// key (MUSTER_OPENROUTER_PROVISIONING_KEY_FILE): it makes no call.
const PreviewChatNotSetUp = "Chat isn't set up on this server"

// PreviewChatView is the frame page's input.
type PreviewChatView struct {
	// Origin is the preview origin that may frame the page and that it
	// talks to (validated by the server).
	Origin string
	// SetUp: the server has a key for preview chats.
	SetUp bool
	// Brand is the instance's branding (its icons, in the head).
	Brand Brand
	// Models is MUSTER_PREVIEW_CHAT_MODELS, as muster's model picker draws
	// them (the first is a new chat's).
	Models []OpenRouterModelHit
}

// PreviewChatSpendHTML is today's spend of the preview against its daily cap,
// the chat header's line.
func PreviewChatSpendHTML(spent, capUSD float64) string {
	var b strings.Builder
	_ = Span(g.Attr("data-pc-spent", strconv.FormatFloat(spent, 'f', 4, 64)), g.Attr("data-pc-cap", strconv.FormatFloat(capUSD, 'f', 2, 64)),
		g.Text("Today $"+strconv.FormatFloat(spent, 'f', 4, 64)+" of $"+strconv.FormatFloat(capUSD, 'f', 2, 64))).Render(&b)
	return b.String()
}

// previewChatHeader is the frame's header: the chat's model (muster's model
// picker's buttons, the allowlist only) and today's spend.
func previewChatHeader(models []OpenRouterModelHit) g.Node {
	first := ""
	if len(models) > 0 {
		first = strings.TrimPrefix(models[0].ID, OpenRouterModelPrefix)
	}
	return Header(Class("flex flex-none items-center gap-2 border-b border-line px-3 py-1 text-xs text-muted"),
		Details(ID("pc-models"), Class("relative min-w-0"),
			Summary(Class("flex min-h-[44px] cursor-pointer select-none items-center gap-1 text-fg2 hover:text-fg"),
				Span(Class("sr-only"), g.Text("Model: ")), Span(ID("pc-model"), Class("truncate font-mono"), g.Text(first))),
			Div(Class("absolute left-0 top-full z-10 w-72 max-w-[85vw] rounded-xl bg-s1 p-1 shadow-lg ring-1 ring-line"),
				g.Attr("role", "listbox"), g.Attr("aria-label", "Models"),
				openRouterModelButtons(models)),
		),
		Span(ID("pc-spend"), Class("ml-auto shrink-0"), g.Attr("aria-live", "polite")),
	)
}

// PreviewChatLine is one row of the conversation as the frame draws it: a
// bubble (Role user or assistant, Text) or a tool row (ToolName set).
type PreviewChatLine struct {
	Role      string
	Text      string
	ToolID    string
	ToolName  string
	ToolInput string
	// ToolDone: the page answered; ToolOK and ToolResult are its answer.
	ToolDone   bool
	ToolOK     bool
	ToolResult string
}

// PreviewChatBubbleHTML is one message's whole bubble.
func PreviewChatBubbleHTML(role, text string) string {
	var b strings.Builder
	_ = chatBubbleOf(role, Div(g.Attr("data-pc-body", ""), chatMessageBody(role, text, nil, false))).Render(&b)
	return b.String()
}

// PreviewChatStreamHTML is a streaming reply's body so far.
func PreviewChatStreamHTML(text string) string { return ChatStreamHTML("assistant", text, nil) }

// PreviewChatToolHTML is one tool row: pending until done.
func PreviewChatToolHTML(l PreviewChatLine) string {
	var b strings.Builder
	call := ChatLine{Role: "assistant", Kind: "tool_call", ToolID: l.ToolID, ToolName: l.ToolName, Content: l.ToolInput}
	var res *ChatLine
	if l.ToolDone {
		res = &ChatLine{Role: "user", Kind: "tool_result", ToolID: l.ToolID, ToolName: l.ToolName, ToolOK: l.ToolOK, Content: l.ToolResult}
	}
	_ = toolChip(call, res, "pc-tool-"+l.ToolID, false).Render(&b)
	return b.String()
}

// PreviewChatHistoryHTML is the whole conversation.
func PreviewChatHistoryHTML(lines []PreviewChatLine) string {
	var b strings.Builder
	for _, l := range lines {
		if l.ToolName != "" {
			b.WriteString(PreviewChatToolHTML(l))
			continue
		}
		if strings.TrimSpace(l.Text) == "" {
			continue
		}
		b.WriteString(PreviewChatBubbleHTML(l.Role, l.Text))
	}
	return b.String()
}

// PreviewChatPage is the frame page.
func PreviewChatPage(v PreviewChatView) g.Node {
	cfg, _ := json.Marshal(map[string]any{"origin": v.Origin, "setUp": v.SetUp, "notSetUp": PreviewChatNotSetUp})
	return Doctype(HTML(Class("dark"), Lang("en"),
		Head(
			Meta(Charset("utf-8")),
			Meta(Name("viewport"), Content("width=device-width, initial-scale=1")),
			Meta(Name("color-scheme"), Content("dark light")),
			Meta(Name("referrer"), Content("no-referrer")),
			ThemeHead(),
			docHead(v.Brand),
			TitleEl(g.Text("Chat")),
			Link(Rel("stylesheet"), Href(web.Asset("/static/app.css"))),
			// A link in an answer opens in a new tab, never in this frame.
			g.El("base", g.Attr("target", "_blank")),
		),
		Body(
			Class("flex h-dvh flex-col overflow-hidden bg-bg text-fg antialiased"),
			g.Attr("data-preview-chat", ""),
			H1(Class("sr-only"), g.Text("Chat")),
			g.If(v.SetUp, previewChatHeader(v.Models)),
			Div(ID("pc-log"), g.Attr("aria-live", "polite"), Class("flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-3 py-3"),
				g.If(!v.SetUp, P(ID("pc-not-set-up"), Class("m-auto text-center text-sm text-muted"), g.Text(PreviewChatNotSetUp))),
			),
			P(ID("pc-status"), Class("min-h-[1.25rem] px-3 text-xs text-muted"), g.Attr("role", "status")),
			g.If(v.SetUp, Form(ID("pc-form"), Class("flex items-end gap-2 border-t border-line px-3 py-2"),
				Label(For("pc-input"), Class("sr-only"), g.Text("Ask about the documents")),
				Textarea(ID("pc-input"), Name("message"), Rows("1"), Disabled(), MaxLength("8000"),
					Placeholder("Ask about the documents"),
					Class("min-h-[44px] flex-1 resize-none rounded-md bg-bg px-3 py-2 text-base ring-1 ring-inset ring-edge")),
				Button(ID("pc-send"), Type("submit"), Disabled(),
					Class("min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent disabled:opacity-50"),
					g.Text("Send")),
			)),
			Script(Type("application/json"), ID("pc-config"), g.Raw(strings.ReplaceAll(string(cfg), "</", `<\/`))),
			Script(g.Raw(previewChatJS)),
		),
	))
}

// previewChatJS is the frame's script. See the file header.
const previewChatJS = `(function(){
'use strict';
var cfg = JSON.parse(document.getElementById('pc-config').textContent);
var ORIGIN = cfg.origin, parentWin = window.parent;
var log = document.getElementById('pc-log'), statusEl = document.getElementById('pc-status');
var form = document.getElementById('pc-form'), input = document.getElementById('pc-input'), send = document.getElementById('pc-send');
function post(m){ m.v = 1; try { parentWin.postMessage(m, ORIGIN); } catch (e) {} }
function say(t){ statusEl.textContent = t || ''; }
if (!cfg.setUp) { post({type: 'muster-chat:state', state: 'not_set_up', message: cfg.notSetUp}); return; }
var token = '', chat = '', ctx = {instructions: '', documents: []}, tools = [], busy = false, dead = false;
var tokenWaiters = [], toolWaiters = {}, queued = [];
function setCtx(c){ if (c && typeof c === 'object') ctx = {instructions: String(c.instructions || ''), documents: Array.isArray(c.documents) ? c.documents : []}; }
function setTools(t){ tools = Array.isArray(t) ? t : []; }
function enable(on){ input.disabled = !on || dead; send.disabled = !on || dead; }
function scrollEnd(){ log.scrollTop = log.scrollHeight; }
function append(html){ var d = document.createElement('div'); d.innerHTML = html; var n = []; while (d.firstChild) { n.push(d.firstChild); log.appendChild(d.firstChild); } scrollEnd(); return n[0]; }
function end(state, msg){ dead = true; enable(false); say(msg); post({type: 'muster-chat:state', state: state, message: msg}); }
// 🔴 MUSTER'S SIDE OF THE ORIGIN CHECK: only the validated preview origin,
// and only from the window that framed this page.
window.addEventListener('message', function(e){
  if (e.origin !== ORIGIN || e.source !== parentWin) return;
  var m = e.data;
  if (!m || typeof m !== 'object' || typeof m.type !== 'string') return;
  switch (m.type) {
  case 'muster-chat:init':
    if (token) return;
    token = String(m.token || ''); chat = String(m.chat || ''); setCtx(m.context); setTools(m.tools); open(); break;
  case 'muster-chat:token':
    token = String(m.token || ''); var w = tokenWaiters; tokenWaiters = []; w.forEach(function(f){ f(); }); break;
  case 'muster-chat:context': setCtx(m.context); break;
  case 'muster-chat:tools': setTools(m.tools); break;
  case 'muster-chat:ask': ask(String(m.text || '')); break;
  case 'muster-chat:read-image': readImage(m); break;
  case 'muster-chat:tool-result':
    var f = toolWaiters[m.id]; if (f) { delete toolWaiters[m.id]; f({id: String(m.id), ok: !!m.ok, content: String(m.content == null ? '' : m.content)}); }
    break;
  }
});
function freshToken(){ return new Promise(function(res){ tokenWaiters.push(res); post({type: 'muster-chat:need-token'}); setTimeout(res, 10000); }); }
function api(path, body, retried){
  body.origin = ORIGIN; body.chat = chat;
  return fetch(path, {method: 'POST', credentials: 'omit', cache: 'no-store',
    headers: {'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'}, body: JSON.stringify(body)})
  .then(function(r){
    if (r.status === 401 && !retried) return freshToken().then(function(){ return api(path, body, true); });
    return r;
  });
}
function refusal(r){
  return r.json().catch(function(){ return {}; }).then(function(j){
    var code = j && j.error || '';
    if (r.status === 410) { end('closed', 'This preview has closed, so its chat has ended.'); return; }
    if (r.status === 401) { end('error', 'This chat has expired: open the preview again.'); return; }
    if (r.status === 429) { say('Too many questions at once: wait a minute.'); return; }
    if (r.status === 403) { end('error', 'This chat belongs to another preview.'); return; }
    say((j && j.message) || ('The chat refused that (' + (code || r.status) + ').'));
  });
}
function open(){
  say('Opening the chat…');
  api('/embed/preview-chat/api/open', {}).then(function(r){
    if (!r.ok) return refusal(r);
    return r.json().then(function(j){
      chat = j.chat; log.innerHTML = j.html || ''; scrollEnd(); say('');
      showModel(j.model); showSpend(j.spend);
      post({type: 'muster-chat:chat', chat: chat});
      post({type: 'muster-chat:state', state: 'ready'});
      enable(true);
      var q = queued; queued = []; q.forEach(ask);
    });
  }).catch(function(){ say('The chat could not be opened.'); });
}
function ask(text){
  text = text.trim();
  if (!text) return;
  if (!chat || busy) { if (!dead) queued.push(text); return; }
  turn({message: text});
}
function readEvents(r, on){
  var reader = r.body.getReader(), dec = new TextDecoder(), buf = '';
  function pump(){
    return reader.read().then(function(x){
      if (x.done) return;
      buf += dec.decode(x.value, {stream: true});
      var i;
      while ((i = buf.indexOf('\n\n')) >= 0) {
        var block = buf.slice(0, i); buf = buf.slice(i + 2);
        var ev = 'message', data = '';
        block.split('\n').forEach(function(l){ if (l.indexOf('event: ') === 0) ev = l.slice(7); else if (l.indexOf('data: ') === 0) data += l.slice(6); });
        var j = {}; try { j = JSON.parse(data || '{}'); } catch (e) {}
        on(ev, j);
      }
      return pump();
    });
  }
  return pump();
}
function turn(body){
  busy = true; enable(false); say('Thinking…');
  body.context = ctx; body.tools = tools;
  var live = null, calls = null, failed = false;
  api('/embed/preview-chat/api/turn', body).then(function(r){
    if (!r.ok) { failed = true; return refusal(r); }
    return readEvents(r, function(ev, d){
      switch (ev) {
      case 'user': append(d.html); input.value = ''; break;
      case 'delta':
        if (!live) live = append(d.bubble);
        var b = live.querySelector('[data-pc-body]'); if (b) b.innerHTML = d.html; scrollEnd(); break;
      case 'message':
        if (live) live.remove();
        live = null;
        if (d.bubble) append(d.bubble);
        break;
      case 'tool_calls': calls = d.calls || []; break;
      case 'error': failed = true; say(d.message || 'The chat failed.'); break;
      case 'done': say(''); break;
      case 'spend': showSpend(d.html); break;
      }
    });
  }).catch(function(){ failed = true; say('The chat was cut off.'); })
  .then(function(){
    busy = false;
    if (calls && calls.length && !failed) return runTools(calls);
    enable(true); if (!dead) input.focus();
    var q = queued; queued = []; q.forEach(ask);
  });
}
function runTools(calls){
  say('Working…');
  var rows = {};
  calls.forEach(function(c){ rows[c.id] = append(c.html); });
  return Promise.all(calls.map(function(c){
    return new Promise(function(res){
      toolWaiters[c.id] = res;
      post({type: 'muster-chat:tool-call', id: c.id, name: c.name, input: c.input});
      setTimeout(function(){ if (toolWaiters[c.id]) { delete toolWaiters[c.id]; res({id: c.id, ok: false, content: 'the app did not answer'}); } }, 30000);
    }).then(function(r){
      var row = rows[c.id];
      if (row) { row.setAttribute('data-tool-status', r.ok ? 'ok' : 'error'); var s = row.querySelector('[aria-label^="status"]'); if (s) s.textContent = r.ok ? '✓' : '✗'; }
      return r;
    });
  })).then(function(results){ turn({tool_results: results}); });
}
function showModel(m){ if (m) document.getElementById('pc-model').textContent = m; }
// The spend line is the server's own HTML (ui.PreviewChatSpendHTML).
function showSpend(html){ if (html) document.getElementById('pc-spend').innerHTML = html; }
// A pick in muster's model picker (its buttons carry the model id).
document.getElementById('pc-models').addEventListener('click', function(e){
  var b = e.target.closest && e.target.closest('button[data-openrouter-model-pick]');
  if (!b || !chat) return;
  var id = b.getAttribute('data-openrouter-model-pick');
  api('/embed/preview-chat/api/model', {model: id}).then(function(r){
    if (!r.ok) return refusal(r);
    showModel(id); document.getElementById('pc-models').open = false; say('');
  });
});
// An image the page asks muster to read (the kit's readImage): sent once,
// on this chat's token; only the fields come back.
function readImage(m){
  var reply = function(ok, v){ post({type: 'muster-chat:read-image-result', id: String(m.id), ok: ok, fields: ok ? v : null, error: ok ? '' : v}); };
  if (!token) { reply(false, 'the chat is not open'); return; }
  api('/embed/preview-chat/api/read-image', {media_type: String(m.media_type || ''), data: String(m.data || '')}).then(function(r){
    return r.json().catch(function(){ return {}; }).then(function(j){
      if (!r.ok) { reply(false, j.message || j.error || ('HTTP ' + r.status)); return; }
      showSpend(j.spend); reply(true, {vendor: j.fields.vendor, date: j.fields.date, total: j.fields.total, currency: j.fields.currency, model: j.model});
    });
  }).catch(function(){ reply(false, 'muster did not answer'); });
}
form.addEventListener('submit', function(e){ e.preventDefault(); ask(input.value); });
input.addEventListener('keydown', function(e){ if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); ask(input.value); } });
post({type: 'muster-chat:ready'});
})();`
