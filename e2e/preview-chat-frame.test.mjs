// The preview chat frame's message guard (internal/ui preview_chat.go
// previewChatJS; the rendered script is e2e/testdata/preview-chat-frame.js,
// kept current by internal/ui TestThePreviewChatFrameScriptFixtureIsCurrent),
// run against a stub window, document and fetch.
//
// The frame acts on a message ONLY when it comes from the validated preview
// origin AND from the window that framed it: a message from a foreign origin
// (even out of the parent window) or from another window of the preview's own
// origin (a popup, a sibling frame) starts nothing — no chat is opened, no
// question asked, no token taken. The same messages from the parent are the
// control.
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
    listeners: {},
    addEventListener(type, f) { this.listeners[type] = f; },
    appendChild() {}, focus() {}, querySelector() { return null; }, setAttribute() {},
  };
}

// frame runs the script once and answers its handles.
function frame() {
  const els = {};
  for (const id of ['pc-log', 'pc-status', 'pc-form', 'pc-input', 'pc-send', 'pc-models', 'pc-model', 'pc-spend']) els[id] = el(id);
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
  const document = {
    getElementById: (id) => els[id] ?? null,
    createElement: () => ({ innerHTML: '', firstChild: null }),
  };
  const ctx = vm.createContext({
    window, document, console, JSON, Promise, Array, String, Object, setTimeout: () => 0, TextDecoder,
    // A fetch that never answers: what matters is whether one was sent.
    fetch: (url, init) => { fetches.push({ url, body: JSON.parse(init.body), auth: init.headers.Authorization }); return new Promise(() => {}); },
  });
  vm.runInContext(src, ctx);
  assert.ok(onMessage, 'CONTROL: the frame listens for messages');
  return { parent, fetches, posted, send: (data, origin, source) => onMessage({ data, origin, source }) };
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
