package ui

// preview_chat.go — THE CHAT FRAME A PREVIEW EMBEDS (the UI kit's
// <muster-chat>, docs/ui-kit.md; internal/api preview_chat.go serves it).
//
// A muster-origin page the preview page frames. 🔴 ITS CHAT IS MUSTER'S OWN
// CHAT CLIENT, the agent chat's script in its preview mode
// (previewChatClientScript, agents_detail.go): the transcript, the streamed
// reply drawn by the server's renderer, the tool rows, the "working…" row,
// following the end and "New messages", the reconnect. This page adds only
// what a preview's chat has that an agent's does not, in previewChatJS:
//
//   - THE TRANSPORT (ChatTransportVar), in the agent socket's place: the
//     preview door's routes, /embed/preview-chat/api/*, with the chat token the
//     page handed it in an Authorization header (never a cookie: a
//     third-party frame is sent none, and the token is held in this page's
//     memory only). A 401 asks the page for a fresh token once; a 403 never
//     does.
//   - THE TOOL HOOK: a tool call the model makes is the PAGE's tool, so the
//     transport hands it to the page (postMessage) and sends its answer back
//     as the next request; the client draws the call and its answer as the
//     agent chat draws any tool's.
//   - THE BRIDGE to the preview page that frames it, by postMessage, to
//     EXACTLY the one origin the server validated and put in this page's
//     frame-ancestors (PreviewChatView.Origin): every message it sends names
//     that origin as its target, and every message it reads must come from
//     that origin AND from its own parent window. 🔴 THAT CHECK IS MUSTER'S
//     SIDE OF THE ORIGIN VALIDATION; the kit's element checks muster's origin
//     on its side.
//   - the header: the model picker (muster's, the allowlist only) and today's
//     spend; and the page's readImage.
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

// PreviewChatLine is one row of a stored conversation as the frame draws it:
// a bubble (Role user or assistant, Text) or a tool row (ToolName set).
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

// PreviewChatEchoHTML is a sent message's echo (the client's "sent"): its
// body, as the agent chat echoes one.
func PreviewChatEchoHTML(text string) string { return ChatMessageHTML("user", text) }

// PreviewChatStreamHTML is a streaming reply's body so far (the client's
// "delta").
func PreviewChatStreamHTML(text string) string { return ChatStreamHTML("assistant", text, nil) }

// PreviewChatEndHTML is a streamed reply's body once it has ended.
func PreviewChatEndHTML(text string) string { return ChatStreamEndHTML("assistant", text, nil) }

// previewChatToolHTML is one stored tool row: the agent chat's (toolChip),
// pending until done, under namingNeverMuster: a page's tool is never drawn as
// one of muster's, even when the page spells it like one (mcp__muster__…).
// The live row is the client's, which in preview mode draws no tool as
// muster's either (chatClientJS's toolChip).
func previewChatToolHTML(l PreviewChatLine) string {
	var b strings.Builder
	call := ChatLine{Role: "assistant", Kind: "tool_call", ToolID: l.ToolID, ToolName: l.ToolName, Content: l.ToolInput}
	var res *ChatLine
	if l.ToolDone {
		res = &ChatLine{Role: "user", Kind: "tool_result", ToolID: l.ToolID, ToolName: l.ToolName, ToolOK: l.ToolOK, Content: l.ToolResult}
	}
	_ = toolChipIn(call, res, "pc-tool-"+l.ToolID, namingNeverMuster).Render(&b)
	return b.String()
}

// PreviewChatHistoryHTML is the whole stored conversation, drawn by the agent
// chat's own pieces (chatBubble, toolChip).
func PreviewChatHistoryHTML(lines []PreviewChatLine) string {
	var b strings.Builder
	for _, l := range lines {
		if l.ToolName != "" {
			b.WriteString(previewChatToolHTML(l))
			continue
		}
		if strings.TrimSpace(l.Text) == "" {
			continue
		}
		_ = chatBubble(l.Role, l.Text, 0, nil).Render(&b)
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
			g.If(!v.SetUp, P(ID("pc-not-set-up"), Class("m-auto text-center text-sm text-muted"), g.Text(PreviewChatNotSetUp))),
			g.If(v.SetUp, g.Group{
				previewChatHeader(v.Models),
				// The agent chat's pane, its parts by their ids (agentChatPane):
				// the transcript, "New messages", the composer.
				Div(ID("chat-log"), Class("flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-3 py-3"),
					chatWorkingRow(false)),
				chatNewMessages(),
				P(ID("pc-status"), Class("min-h-[1.25rem] px-3 text-xs text-muted"), g.Attr("role", "status")),
				Form(ID("chat-form"), Class("flex-none px-3 pb-2"),
					Div(Class("flex w-full items-end gap-2"),
						Label(For("chat-input"), Class("sr-only"), g.Text("Ask about the documents")),
						// Disabled until the transport has opened the chat.
						Textarea(ID("chat-input"), Name("text"), Rows("1"), Disabled(), MaxLength("8000"),
							g.Attr("enterkeyhint", "send"), Placeholder("Ask about the documents"), Class(composerInputClass)),
						Button(Type("submit"), ID("chat-send"), Disabled(), g.Attr("aria-label", "Send"), g.Attr("title", "Send"),
							Class(composerSendIconClass), sendIcon()),
					),
				),
				composerFitScript(),
			}),
			Script(Type("application/json"), ID("pc-config"), g.Raw(strings.ReplaceAll(string(cfg), "</", `<\/`))),
			// The transport first: the client opens it as it starts.
			Script(g.Raw(previewChatJS)),
			g.If(v.SetUp, previewChatClientScript()),
		),
	))
}

// The preview door's routes (internal/api preview_chat.go), the only requests
// this page makes.
const (
	PreviewChatOpenPath  = "/embed/preview-chat/api/open"
	PreviewChatTurnPath  = "/embed/preview-chat/api/turn"
	PreviewChatModelPath = "/embed/preview-chat/api/model"
	PreviewChatImagePath = "/embed/preview-chat/api/read-image"
)

// previewChatJS is the frame's transport, tool hook and bridge. See the file
// header.
const previewChatJS = `(function(){
'use strict';
var cfg = JSON.parse(document.getElementById('pc-config').textContent);
var ORIGIN = cfg.origin, parentWin = window.parent;
var statusEl = document.getElementById('pc-status');
var input = document.getElementById('chat-input'), sendBtn = document.getElementById('chat-send');
function post(m){ m.v = 1; try { parentWin.postMessage(m, ORIGIN); } catch (e) {} }
function say(t){ if (statusEl) statusEl.textContent = t || ''; }
if (!cfg.setUp) { post({type: 'muster-chat:state', state: 'not_set_up', message: cfg.notSetUp}); return; }
var token = '', chat = '', ctx = {instructions: '', documents: []}, tools = [], dead = false;
var tokenWaiters = [], toolWaiters = {}, waiting = [], turns = [], running = false, sock = null;
function setCtx(c){ if (c && typeof c === 'object') ctx = {instructions: String(c.instructions || ''), documents: Array.isArray(c.documents) ? c.documents : []}; }
function setTools(t){ tools = Array.isArray(t) ? t : []; }
function enable(on){ input.disabled = !on || dead; sendBtn.disabled = !on || dead; }
function end(state, msg){ dead = true; enable(false); say(msg); post({type: 'muster-chat:state', state: state, message: msg}); }
function client(){ return window.__cgChat; }
// 🔴 MUSTER'S SIDE OF THE ORIGIN CHECK: only the validated preview origin,
// and only from the window that framed this page.
window.addEventListener('message', function(e){
  if (e.origin !== ORIGIN || e.source !== parentWin) return;
  var m = e.data;
  if (!m || typeof m !== 'object' || typeof m.type !== 'string') return;
  switch (m.type) {
  case 'muster-chat:init':
    if (token) return;
    token = String(m.token || ''); chat = String(m.chat || ''); setCtx(m.context); setTools(m.tools);
    if (sock && sock.readyState === 0) openChat(sock);
    break;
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
// api posts to the preview door with the chat token. A 401 (expired) asks
// the page for a fresh token ONCE; nothing else, a 403 above all, does.
function api(path, body, retried){
  body.origin = ORIGIN; body.chat = chat;
  return fetch(path, {method: 'POST', credentials: 'omit', cache: 'no-store',
    headers: {'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'}, body: JSON.stringify(body)})
  .then(function(r){
    if (r.status === 401 && !retried) return freshToken().then(function(){ return api(path, body, true); });
    return r;
  });
}
// refusal says why the door refused, ending the chat when it cannot go on.
function refusal(r){
  return r.json().catch(function(){ return {}; }).then(function(j){
    var code = j && j.error || '';
    if (r.status === 410) { end('closed', 'This preview has closed, so its chat has ended.'); return 'This preview has closed, so its chat has ended.'; }
    if (r.status === 401) { end('error', 'This chat has expired: open the preview again.'); return 'This chat has expired: open the preview again.'; }
    if (r.status === 403) { end('error', 'This chat belongs to another preview.'); return 'This chat belongs to another preview.'; }
    if (r.status === 429) return 'Too many questions at once: wait a minute.';
    return (j && j.message) || ('The chat refused that (' + (code || r.status) + ').');
  });
}
// --- the transport: muster's chat client opens it in its socket's place ---
// (ui.ChatTransportVar). Its messages to the client are the agent socket's
// own: sent, delta, tool_call, tool_result, error, done.
// The client enables Send at a turn's end; once the chat has ended, both
// stay off.
function emit(m){ if (sock && sock.onmessage) sock.onmessage({data: JSON.stringify(m)}); if (dead) enable(false); }
// closeSock hands a failed open to the client, which retries it with its
// backoff. 🔴 NOT WHILE THE FRAME IS HIDDEN: the client's retry waits for a
// shown page's wake, which this frame never gets (it has no restore
// handler), so a hidden frame's chat waits here, still opening, and is
// opened again when the frame is shown.
function closeSock(s){
  enable(false);
  if (document.hidden && !dead) { s.readyState = 0; s.waitShown = true; return; }
  s.readyState = 3;
  if (sock === s && s.onclose) s.onclose({code: 1006});
}
document.addEventListener('visibilitychange', function(){
  if (document.hidden || dead || !token || !sock || !sock.waitShown || sock.readyState !== 0) return;
  sock.waitShown = false;
  openChat(sock);
});
window.` + ChatTransportVar + ` = {
  open: function(){
    var s = {readyState: 0, onopen: null, onmessage: null, onclose: null,
      send: function(data){ var m; try { m = JSON.parse(data); } catch (e) { return; } if (m && m.type === 'message') queue(String(m.text || '')); },
      close: function(){ s.readyState = 3; }};
    sock = s;
    if (token && !dead) openChat(s);
    return s;
  },
  // later holds a message sent before the chat is open (the client's
  // nativeSend): it is sent once it is.
  later: function(t){ if (dead) return false; waiting.push(t); return true; }
};
function drawHistory(html){
  var log = document.getElementById('chat-log'), w = document.getElementById('chat-working');
  Array.prototype.slice.call(log.children).forEach(function(n){ if (n !== w) n.remove(); });
  var t = document.createElement('template'); t.innerHTML = html || '';
  log.insertBefore(t.content, w && w.parentNode === log ? w : null);
}
function openChat(s){
  say('Opening the chat…');
  api('` + PreviewChatOpenPath + `', {}).then(function(r){
    if (sock !== s) return;
    if (!r.ok) return refusal(r).then(function(msg){ say(msg); if (!dead) closeSock(s); });
    return r.json().then(function(j){
      chat = j.chat; drawHistory(j.html); say('');
      showModel(j.model); showSpend(j.spend);
      s.readyState = 1; enable(true);
      post({type: 'muster-chat:chat', chat: chat});
      post({type: 'muster-chat:state', state: 'ready'});
      if (s.onopen) s.onopen();
      var q = waiting; waiting = []; q.forEach(ask);
    });
  }).catch(function(){ if (sock === s) { say('The chat could not be opened.'); closeSock(s); } });
}
function ask(text){
  text = text.trim();
  if (!text) return;
  var c = client();
  if (dead || !c || !c.sendText || !sock || sock.readyState !== 1) { if (!dead) waiting.push(text); return; }
  c.sendText(text);
}
// queue runs one question at a time, in the order they were sent. Nothing is
// re-read when a question ends: the client already shows what was stored —
// the reply's final html (the server's end render, the stored bubble's) and
// each tool row with the page's answer — so the agent chat's redraw after a
// reply would only fetch the same thing again.
function queue(text){ turns.push({message: text}); pump(); }
function pump(){
  if (running || !turns.length) return;
  running = true;
  turn(turns.shift()).then(function(){ running = false; pump(); });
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
// turn is one request of a question: its message, or the page's answers to
// the tools it called; it resolves once the question is over.
function turn(body){
  if (dead) { emit({type: 'sent'}); emit({type: 'error', content: 'The chat has ended.'}); return Promise.resolve(); }
  body.context = ctx; body.tools = tools;
  var calls = null, failed = false, echoed = !body.message;
  function fail(msg){ failed = true; if (!echoed) { echoed = true; emit({type: 'sent'}); } emit({type: 'error', content: msg}); }
  return api('` + PreviewChatTurnPath + `', body).then(function(r){
    if (!r.ok) return refusal(r).then(fail);
    return readEvents(r, function(ev, d){
      switch (ev) {
      case 'user': echoed = true; emit({type: 'sent', html: d.html}); break;
      case 'delta': emit({type: 'delta', html: d.html}); break;
      case 'message': if (d.html) emit({type: 'delta', html: d.html}); break;
      case 'tool_calls': calls = d.calls || []; break;
      case 'error': fail(d.message || 'The chat failed.'); break;
      case 'spend': showSpend(d.html); break;
      }
    });
  }).catch(function(){ if (!failed) fail('The chat was cut off.'); })
  .then(function(){
    if (failed) return;
    if (calls && calls.length) return runTools(calls);
    emit({type: 'done'});
  });
}
// --- the tool hook: the page's tools run in the page --------------------------
// Each call is drawn by the client as a tool row, handed to the page, and
// its answer drawn and sent back as the question's next request.
function pageTool(c){
  return new Promise(function(res){
    toolWaiters[c.id] = res;
    post({type: 'muster-chat:tool-call', id: c.id, name: c.name, input: c.input});
    setTimeout(function(){ if (toolWaiters[c.id]) { delete toolWaiters[c.id]; res({id: c.id, ok: false, content: 'the app did not answer'}); } }, 30000);
  });
}
function runTools(calls){
  calls.forEach(function(c){ emit({type: 'tool_call', id: c.id, name: c.name, args: JSON.stringify(c.input || {})}); });
  return Promise.all(calls.map(function(c){
    return pageTool(c).then(function(r){ emit({type: 'tool_result', id: c.id, name: c.name, ok: r.ok, output: r.content}); return r; });
  })).then(function(results){ return turn({tool_results: results}); });
}
// --- the header and readImage ---------------------------------------------------
function showModel(m){ if (m) document.getElementById('pc-model').textContent = m; }
// The spend line is the server's own HTML (ui.PreviewChatSpendHTML).
function showSpend(html){ if (html) document.getElementById('pc-spend').innerHTML = html; }
// A pick in muster's model picker (its buttons carry the model id).
document.getElementById('pc-models').addEventListener('click', function(e){
  var b = e.target.closest && e.target.closest('button[data-openrouter-model-pick]');
  if (!b || !chat) return;
  var id = b.getAttribute('data-openrouter-model-pick');
  api('` + PreviewChatModelPath + `', {model: id}).then(function(r){
    if (!r.ok) return refusal(r).then(say);
    showModel(id); document.getElementById('pc-models').open = false; say('');
  });
});
// An image the page asks muster to read (the kit's readImage): sent once,
// on this chat's token; only the fields come back.
function readImage(m){
  var reply = function(ok, v){ post({type: 'muster-chat:read-image-result', id: String(m.id), ok: ok, fields: ok ? v : null, error: ok ? '' : v}); };
  if (!token) { reply(false, 'the chat is not open'); return; }
  api('` + PreviewChatImagePath + `', {media_type: String(m.media_type || ''), data: String(m.data || '')}).then(function(r){
    return r.json().catch(function(){ return {}; }).then(function(j){
      if (!r.ok) { reply(false, j.message || j.error || ('HTTP ' + r.status)); return; }
      showSpend(j.spend); reply(true, {vendor: j.fields.vendor, date: j.fields.date, total: j.fields.total, currency: j.fields.currency, model: j.model});
    });
  }).catch(function(){ reply(false, 'muster did not answer'); });
}
post({type: 'muster-chat:ready'});
})();`
