// The preview chat frame's transport, tool hook and message guard (internal/ui
// preview_chat.go previewChatJS; the rendered script is
// e2e/testdata/preview-chat-frame.js, kept current by internal/ui
// TestThePreviewChatFrameScriptFixtureIsCurrent), run against a stub window,
// document and fetch. muster's chat client opens the transport (open()) as
// it starts; here the test opens it in the client's place.
//
// The frame acts on a message ONLY when it comes from the validated preview
// origin AND from the window that framed it: a message from a foreign origin
// (even out of the parent window) or from another window of the preview's own
// origin (a popup, a sibling frame) starts nothing — no chat is opened, no
// question asked, no token taken, no tool answered. The same messages from the
// parent are the control. And an expired token (401) asks the page for a
// fresh one once, while a refusal (403) never does.
//
//   node --test e2e/preview-chat-frame.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, 'testdata', 'preview-chat-frame.js'), 'utf8');

const ORIGIN = 'https://p-aaaaaaaaaaaaaaaaaaaaaaaaaa.preview.example.net';

function el(id) {
  return {
    id, textContent: '', innerHTML: '', value: '', disabled: false, scrollTop: 0, scrollHeight: 0, open: false,
    listeners: {}, children: [], parentNode: null,
    addEventListener(type, f) { this.listeners[type] = f; },
    appendChild() {}, insertBefore() {}, focus() {}, querySelector() { return null; }, setAttribute() {},
  };
}

const tick = () => new Promise((r) => setImmediate(r));

// a response the stub fetch answers: status, a JSON body, or an event stream.
function response(status, body, events) {
  const enc = new TextEncoder();
  let sent = false;
  return {
    status, ok: status >= 200 && status < 300,
    json: async () => body ?? {},
    body: { getReader: () => ({ read: async () => (sent || !events ? { done: true } : ((sent = true), { done: false, value: enc.encode(events) })) }) },
  };
}

// frame runs the script once and answers its handles. answer(url, body)
// decides each fetch's response (none: a fetch that never answers).
function frame(answer) {
  const els = {};
  for (const id of ['pc-status', 'chat-input', 'chat-send', 'chat-log', 'chat-working', 'pc-models', 'pc-model', 'pc-spend']) els[id] = el(id);
  els['pc-config'] = el('pc-config');
  els['pc-config'].textContent = JSON.stringify({ setUp: true, origin: ORIGIN });
  const posted = [];
  const parent = { postMessage(m, o) { posted.push({ m, o }); } };
  const fetches = [];
  let onMessage = null;
  const window = {
    parent,
    addEventListener(type, f) { if (type === 'message') onMessage = f; },
  };
  const docListeners = {};
  const document = {
    hidden: false,
    getElementById: (id) => els[id] ?? null,
    createElement: () => ({ innerHTML: '', content: {} }),
    addEventListener(type, f) { (docListeners[type] ||= []).push(f); },
  };
  const ctx = vm.createContext({
    window, document, console, JSON, Promise, Array, String, Object, TextDecoder, setTimeout: () => 0,
    fetch: (url, init) => {
      const body = JSON.parse(init.body);
      fetches.push({ url, body, auth: init.headers.Authorization, credentials: init.credentials });
      const r = answer && answer(url, body, init.headers.Authorization);
      return r ? (r instanceof Error ? Promise.reject(r) : Promise.resolve(r)) : new Promise(() => {});
    },
  });
  vm.runInContext(src, ctx);
  assert.ok(onMessage, 'CONTROL: the frame listens for messages');
  // The client opens the transport, and reads what it is told. Like muster's
  // chat client, it enables Send again when a turn ends or fails, and it
  // notes a close (its own retry is not modelled: a hidden page's never runs).
  const told = [];
  const closes = [];
  const sock = window.__musterChatTransport.open();
  sock.onmessage = (e) => {
    const m = JSON.parse(e.data);
    told.push(m);
    if (m.type === 'done' || m.type === 'error') els['chat-send'].disabled = false;
  };
  sock.onclose = (e) => closes.push(e);
  return {
    parent, fetches, posted, told, sock, els, document, closes,
    send: (data, origin, source) => onMessage({ data, origin, source }),
    show: () => { document.hidden = false; (docListeners.visibilitychange || []).forEach((f) => f()); },
  };
}

const init = (token) => ({ type: 'muster-chat:init', v: 1, token, chat: '', context: { instructions: '', documents: [] }, tools: [] });

test('a message from a foreign origin, even out of the parent window, opens no chat', () => {
  const f = frame();
  f.send(init('mpc_FORGED'), 'https://attacker.example.org', f.parent);
  f.send(init('mpc_FORGED'), 'https://p-bbbbbbbbbbbbbbbbbbbbbbbbbb.preview.example.net', f.parent);
  f.send(init('mpc_FORGED'), 'null', f.parent);
  assert.deepEqual(f.fetches, [], 'a foreign origin made the frame call muster');
  // CONTROL: the same message from the parent, at the preview's origin.
  f.send(init('mpc_REAL'), ORIGIN, f.parent);
  assert.equal(f.fetches.length, 1);
  assert.equal(f.fetches[0].url, '/embed/preview-chat/api/open');
  assert.equal(f.fetches[0].auth, 'Bearer mpc_REAL');
  assert.equal(f.fetches[0].credentials, 'omit', 'the door is sent the token, never a cookie');
});

test('a message from another window of the preview origin opens no chat', () => {
  const f = frame();
  const popup = { postMessage() {} };
  f.send(init('mpc_FORGED'), ORIGIN, popup);
  f.send(init('mpc_FORGED'), ORIGIN, null);
  assert.deepEqual(f.fetches, [], 'a window other than the parent made the frame call muster');
  f.send(init('mpc_REAL'), ORIGIN, f.parent);
  assert.equal(f.fetches.length, 1, 'CONTROL: the parent opens the chat');
  assert.equal(f.fetches[0].auth, 'Bearer mpc_REAL');
});

test('once open, a forged token or question from elsewhere changes nothing', () => {
  const f = frame();
  f.send(init('mpc_REAL'), ORIGIN, f.parent);
  assert.equal(f.fetches.length, 1, 'CONTROL: the chat opened');
  const popup = { postMessage() {} };
  f.send({ type: 'muster-chat:token', v: 1, token: 'mpc_FORGED' }, ORIGIN, popup);
  f.send({ type: 'muster-chat:token', v: 1, token: 'mpc_FORGED' }, 'https://attacker.example.org', f.parent);
  f.send({ type: 'muster-chat:read-image', v: 1, id: 'x', media_type: 'image/png', data: 'AAAA' }, 'https://attacker.example.org', f.parent);
  f.send({ type: 'muster-chat:read-image', v: 1, id: 'x', media_type: 'image/png', data: 'AAAA' }, ORIGIN, popup);
  assert.equal(f.fetches.length, 1, 'a forged message made the frame call muster');
  // CONTROL: the parent's read-image goes out, on the REAL token.
  f.send({ type: 'muster-chat:read-image', v: 1, id: 'x', media_type: 'image/png', data: 'AAAA' }, ORIGIN, f.parent);
  assert.equal(f.fetches.length, 2, 'CONTROL: the parent\'s read-image is sent');
  assert.equal(f.fetches[1].auth, 'Bearer mpc_REAL');
});

const opened = () => response(200, { chat: 'c'.repeat(26), html: '', model: 'example/model', spend: '' });
const needToken = (f) => f.posted.filter((p) => p.m.type === 'muster-chat:need-token').length;

test('an expired token asks the page for a fresh one once; a refusal (403) never does', async () => {
  // 401 at the door: ONE need-token, then the request again.
  const f = frame((url, body, auth) => (auth === 'Bearer mpc_OLD' ? response(401, { error: 'token_expired' }) : opened()));
  f.send(init('mpc_OLD'), ORIGIN, f.parent);
  await tick();
  assert.equal(needToken(f), 1, 'an expired token asks for a fresh one');
  f.send({ type: 'muster-chat:token', v: 1, token: 'mpc_NEW' }, ORIGIN, f.parent);
  await tick();
  await tick();
  assert.deepEqual(f.fetches.map((x) => x.auth), ['Bearer mpc_OLD', 'Bearer mpc_NEW'], 'the open is sent again on the fresh token');
  assert.equal(f.sock.readyState, 1, 'CONTROL: the chat opened on the fresh token');

  // 403 at the door: the chat ends, and NO token is asked for.
  const g = frame(() => response(403, { error: 'wrong_origin' }));
  g.send(init('mpc_OTHER'), ORIGIN, g.parent);
  for (let i = 0; i < 4; i++) await tick();
  assert.equal(needToken(g), 0, 'a 403 asked the page for a new token');
  assert.equal(g.fetches.length, 1, 'a 403 was sent again');
  assert.ok(g.posted.some((p) => p.m.type === 'muster-chat:state' && p.m.state === 'error'), 'CONTROL: the 403 ended the chat');
});

test('a 401 re-mints ONCE: a fresh token that is refused too ends the chat, with no second ask', async () => {
  // Both tokens answered 401: one need-token, two opens, then the chat ends.
  const f = frame(() => response(401, { error: 'token_expired' }));
  f.send(init('mpc_OLD'), ORIGIN, f.parent);
  await tick();
  assert.equal(needToken(f), 1, 'CONTROL: the expired token asks for a fresh one');
  f.send({ type: 'muster-chat:token', v: 1, token: 'mpc_NEW' }, ORIGIN, f.parent);
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(needToken(f), 1, 'the fresh token\'s 401 asked the page again');
  assert.deepEqual(f.fetches.map((x) => x.auth), ['Bearer mpc_OLD', 'Bearer mpc_NEW'], 'exactly two opens');
  assert.ok(f.posted.some((p) => p.m.type === 'muster-chat:state' && p.m.state === 'error'), 'the chat ended');
});

test('a chat whose open failed while the frame was hidden opens again when it is shown', async () => {
  // The first open fails (the network); the frame is hidden, so muster's chat
  // client's own retry waits for a wake this frame never gets: the transport
  // opens again itself once the frame is visible.
  let first = true;
  const f = frame((url) => {
    if (url.endsWith('/open') && first) { first = false; return new Error('offline'); }
    return url.endsWith('/open') ? opened() : undefined;
  });
  f.document.hidden = true;
  f.send(init('mpc_REAL'), ORIGIN, f.parent);
  for (let i = 0; i < 4; i++) await tick();
  assert.equal(f.fetches.length, 1, 'CONTROL: the first open was sent');
  assert.equal(f.sock.readyState, 0, 'the hidden frame\'s chat waits to open');
  f.show();
  for (let i = 0; i < 4; i++) await tick();
  assert.equal(f.fetches.length, 2, 'shown, the frame opened the chat again');
  assert.equal(f.sock.readyState, 1, 'and it is open');
  // CONTROL: shown, a failure is the client's to retry (it is closed).
  const g = frame(() => new Error('offline'));
  g.send(init('mpc_REAL'), ORIGIN, g.parent);
  for (let i = 0; i < 4; i++) await tick();
  assert.equal(g.closes.length, 1, 'CONTROL: a visible frame closes for the client to retry');
});

test('once the chat has ended, Send stays disabled with the box', async () => {
  const f = frame((url) => (url.endsWith('/open') ? opened() : response(403, { error: 'wrong_origin' })));
  f.send(init('mpc_REAL'), ORIGIN, f.parent);
  for (let i = 0; i < 3; i++) await tick();
  assert.equal(f.sock.readyState, 1, 'CONTROL: the chat opened');
  assert.equal(f.els['chat-send'].disabled, false, 'CONTROL: Send is enabled while the chat is open');
  f.sock.send(JSON.stringify({ type: 'message', text: 'hello' }));
  for (let i = 0; i < 6; i++) await tick();
  assert.ok(f.told.some((m) => m.type === 'error'), 'CONTROL: the client was told the turn failed');
  assert.equal(f.els['chat-input'].disabled, true, 'the box is disabled');
  assert.equal(f.els['chat-send'].disabled, true, 'Send was enabled again after the chat ended');
});

test('a tool call goes to the page, and only the page\'s own answer is sent back', async () => {
  const toolCalls = 'event: tool_calls\ndata: ' + JSON.stringify({ calls: [{ id: 'toolu_1', name: 'search_documents', input: { query: 'total' } }] }) + '\n\n';
  const f = frame((url, body) => {
    if (url.endsWith('/open')) return opened();
    if (body.message) return response(200, null, 'event: user\ndata: {"html":"<p>q</p>"}\n\n' + toolCalls);
    return undefined; // the tool results' request: left unanswered
  });
  f.send(init('mpc_REAL'), ORIGIN, f.parent);
  await tick();
  await tick();
  assert.equal(f.sock.readyState, 1, 'CONTROL: the chat opened');
  f.sock.send(JSON.stringify({ type: 'message', text: 'What is the total?' }));
  for (let i = 0; i < 6; i++) await tick();
  const call = f.posted.find((p) => p.m.type === 'muster-chat:tool-call');
  assert.ok(call, 'the tool call was handed to the page');
  assert.equal(call.o, ORIGIN, 'to the preview origin only');
  assert.deepEqual(f.told.map((m) => m.type), ['sent', 'tool_call'], 'the client was told of the echo and the call');
  // A forged answer, from elsewhere: nothing is sent.
  const popup = { postMessage() {} };
  f.send({ type: 'muster-chat:tool-result', v: 1, id: 'toolu_1', ok: true, content: 'forged' }, ORIGIN, popup);
  f.send({ type: 'muster-chat:tool-result', v: 1, id: 'toolu_1', ok: true, content: 'forged' }, 'https://attacker.example.org', f.parent);
  for (let i = 0; i < 4; i++) await tick();
  assert.equal(f.fetches.length, 2, 'a forged tool answer was sent to muster');
  // CONTROL: the page's own answer is.
  f.send({ type: 'muster-chat:tool-result', v: 1, id: 'toolu_1', ok: true, content: 'p.1: TOTAL 412.50' }, ORIGIN, f.parent);
  for (let i = 0; i < 4; i++) await tick();
  assert.equal(f.fetches.length, 3, 'CONTROL: the page\'s answer is sent');
  assert.deepEqual(JSON.parse(JSON.stringify(f.fetches[2].body.tool_results)), [{ id: 'toolu_1', ok: true, content: 'p.1: TOTAL 412.50' }]);
  assert.deepEqual(f.told.map((m) => m.type), ['sent', 'tool_call', 'tool_result']);
});
