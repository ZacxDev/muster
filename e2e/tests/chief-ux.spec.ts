import http from 'node:http';
import { execFileSync } from 'node:child_process';
import { Page, Request } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { createFakeRuntime } from '../lib/fakeruntime';
import { signIn } from '../lib/signin';
import { chiefUxConnectPort, chiefUxFakePort, chiefUxPort, dsn, hookToken, repoRoot, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';
import { clsInit, readCls, settle } from '../lib/cls';
import { bar, openSessions, sessionsTab, trigger, triggerVisible } from '../lib/chief-sessions';
import path from 'node:path';

// THE CHIEF'S CHAT, AS AN OPERATOR REPORTED IT (the four complaints, one each):
//
//   1. "we reloaded the page, and Chief's working indicator disappeared. It did
//      respond." — the page draws "working…" from the server's own mark, so a
//      reload mid-turn shows it, and it goes when the reply is stored. The turn
//      is never cancelled by the reload.
//   2. "it asked me if I wanted to use gateway or Claude Code, which is
//      confusing" — a dispatch with no model is refused with the choices in the
//      owner's words, and the chief asks with them.
//   3. "it should use the Ask User Question tool so that I can just tap an
//      option" — ask_owner draws a question card; a tap (or an Other answer) is
//      sent as the owner's next message, and the card shows it answered, after
//      a reload too.
//   4. "when it dispatches an agent, there should be an enriched card … so I can
//      tap on that card to view the agent" — the start is drawn as the agent's
//      card, its state follows the agent, and a tap opens the agent's page.
//
// ⚠ WHAT IS PLAYED: the model. A FAKE /v1/responses runtime (the e2eterm build's
// MUSTER_E2E_AGENT_ENDPOINT points every agent's endpoint at it) answers each
// turn by a script keyed on the owner's words, and calls muster's tools exactly
// as a gateway chief would — ask_owner, agent_dispatch — so every tool, every
// refusal, the stored transcript, the cards, the socket and the started agent's
// first turn are muster's own. The chief's pod is a fixture row.

const origin = `http://localhost:${chiefUxPort}`;
const connectURL = `http://127.0.0.1:${chiefUxConnectPort}`;
const stamp = Date.now().toString(36);
const chiefName = 'e2e-ux-chief-' + stamp;
const chiefToken = 'e2e-ux-chief-token-not-a-real-one-' + stamp;
const KICKOFF = 'E2E-KICKOFF-' + stamp;

let server: Running | undefined;
let runtime: http.Server | undefined;
let chiefMade = false;
const tasksMade: number[] = [];
const agentsMade = new Set<string>();

// --- the fake runtime ----------------------------------------------------------

// A gate the test opens: a held turn waits on it.
class Gate {
  private waiters: (() => void)[] = [];
  private open = false;
  entered = 0;
  wait(): Promise<void> {
    this.entered++;
    if (this.open) return Promise.resolve();
    return new Promise((r) => this.waiters.push(r));
  }
  release() {
    this.open = true;
    for (const w of this.waiters.splice(0)) w();
  }
}
const gates = new Map<string, Gate>();
const gate = (k: string) => {
  if (!gates.has(k)) gates.set(k, new Gate());
  return gates.get(k)!;
};
// What the runtime was asked and what it answered, for the assertions.
const requests: { first: string; outputs: { call_id: string; output: string }[]; toolChoice?: unknown }[] = [];

const sse = (type: string, data: Record<string, unknown>) => `event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`;

type Out = {
  text?: string;
  call?: { id: string; name: string; args: Record<string, unknown> };
  // The turn's tokens, in ccd's (Anthropic) split: what the chief chat's
  // context chip reads back from the turn's usage row.
  usage?: { input_tokens: number; output_tokens: number; cache_read_input_tokens: number; cache_creation_input_tokens: number };
};

function answer(res: http.ServerResponse, out: Out) {
  res.setHeader('Content-Type', 'text/event-stream');
  const output: unknown[] = [];
  if (out.text) {
    res.write(sse('response.output_text.delta', { delta: out.text, output_index: 0 }));
    output.push({ type: 'message', role: 'assistant', content: [{ type: 'output_text', text: out.text }] });
  }
  if (out.call) {
    output.push({ type: 'function_call', call_id: out.call.id, name: out.call.name, arguments: JSON.stringify(out.call.args) });
  }
  res.end(sse('response.completed', { response: { status: 'completed', output, ...(out.usage ? { usage: out.usage } : {}) } }));
}

// The OpenRouter models the fake chief offers beside Claude.
const MODELS = ['deepseek/deepseek-v3', 'qwen/qwen3-coder'];

async function script(body: { input?: { type?: string; content?: string; call_id?: string; output?: string }[]; tool_choice?: unknown }): Promise<Out> {
  const input = body.input ?? [];
  const first = input.find((i) => i.type === 'message')?.content ?? '';
  const outputs = input.filter((i) => i.type === 'function_call_output').map((i) => ({ call_id: i.call_id ?? '', output: i.output ?? '' }));
  requests.push({ first, outputs, toolChoice: body.tool_choice });

  // A round of tool outputs coming back.
  if (outputs.length) {
    const o = outputs[0];
    if (o.call_id.startsWith('call_ask')) {
      // ask_owner ended the turn and its output came back. This runtime tries to
      // GO ON with another tool: muster must not run it (the loop's own gate).
      return { call: { id: 'call_after_ask', name: 'agent_dispatch', args: { target: 'pod/gateway', prompt: 'went on', request_key: 'k-after-' + requests.length, owner_asked: true } } };
    }
    if (o.call_id === 'call_nomodel') {
      // The refusal of a dispatch with no target: ask the owner, offering its
      // choices in their words — Claude, or an OpenRouter model.
      let r: { error?: string; targets?: { choices?: { target: string; label: string }[] } } = {};
      try {
        r = JSON.parse(o.output);
      } catch {}
      const choices = r.targets?.choices ?? [];
      if (!r.error || !choices.length) return { text: 'NO-CHOICES: ' + o.output.slice(0, 200) };
      const options: { label: string; description: string }[] = [];
      for (const c of choices) {
        if (c.target === 'pod/claude-code') options.push({ label: 'Claude', description: c.label });
        if (c.target === 'pod/gateway') for (const m of MODELS) options.push({ label: m, description: c.label.replace('<model>', m) });
      }
      return { call: { id: 'call_ask_target', name: 'ask_owner', args: { question: 'Where should I run it: Claude, or an OpenRouter model?', options } } };
    }
    if (o.call_id.startsWith('call_dispatch')) return { text: o.output.includes('"agent_id"') ? 'Started it.' : 'It was refused.' };
    // The chief's own attention_ask came back with its ask: it says so and
    // ends the turn (the answer is delivered to it later).
    if (o.call_id.startsWith('call_attn')) return { text: o.output.includes('"id"') ? 'ATTN-ASKED: it waits on you.' : 'ATTN-REFUSED: ' + o.output.slice(0, 200) };
    return { text: 'ok' };
  }

  // A new turn, by the owner's words.
  const kick = new RegExp(KICKOFF + ' run-(\\w+)').exec(first);
  if (kick) {
    // The started agent's first turn: held until the test lets it finish (one
    // gate per run, so a repeated run never finds an earlier run's gate open).
    await gate('kickoff-' + kick[1]).wait();
    return { text: 'Kickoff done: looked at the task.' };
  }
  // A reply naming one of the owner's sessions by the marker the chief's tools
  // teach it: muster draws it as a session card (ui/session_card.go).
  // A reply naming one of the owner's ASKS by its marker: muster draws it as
  // an ask card (ui/ask_mention_card.go).
  // The chief asking its owner itself, through attention_ask (the Asks queue's
  // tool): its question and two options, from the owner's words.
  const attn = /ATTN-ASK-ME (\S+)/.exec(first);
  if (attn) {
    return {
      call: { id: 'call_attn_' + requests.length, name: 'attention_ask', args: { question: `Which week should the launch be (${attn[1]})?`, headline: 'Launch week', options: ['This week', 'Next week'] } },
    };
  }
  const askNamed = /ASKCARD-ME (\d+)/.exec(first);
  if (askNamed) return { text: `Please answer [[ask:${askNamed[1]}]] when you can.` };
  const named = /CARD-ME agent:(\d+)/.exec(first);
  if (named) return { text: `Ask [[session:agent:${named[1]}]] about the retry logging.` };
  if (first.includes('SIDE-USAGE')) {
    // 330,000 + 30,000 + 2,345 = 362,345 in context (output is not counted):
    // the count the header's context chip shows (this fake model's window is
    // not known, so no share).
    return {
      text: 'GOT: ' + first.slice(-200),
      usage: { input_tokens: 330_000, output_tokens: 777, cache_read_input_tokens: 30_000, cache_creation_input_tokens: 2_345 },
    };
  }
  // A turn whose context is the number it names (CTX-FILL-<tokens>), all of
  // it input: the header's chip of THAT chat reads it back.
  const fill = /CTX-FILL-(\d+)/.exec(first);
  if (fill) {
    return {
      text: 'GOT: ' + first.slice(-200),
      usage: { input_tokens: Number(fill[1]), output_tokens: 555, cache_read_input_tokens: 0, cache_creation_input_tokens: 0 },
    };
  }
  const hold = /HOLD-ME-(\w+)/.exec(first);
  if (hold) {
    await gate(hold[1]).wait();
    return { text: 'HELD-REPLY-' + hold[1] };
  }
  // muster's note of an answer given on the ask's route, delivered as a turn
  // in the chat the question was asked in (attention_delivery.go).
  const delivered = /your owner answered attention #(\d+)/.exec(first);
  if (delivered) return { text: `DELIVERED-${delivered[1]}` };
  const ocard = /OWNERCARD-ME (\S+)/.exec(first);
  if (ocard) {
    return {
      call: {
        id: 'call_ask_oc_' + requests.length,
        name: 'ask_owner',
        args: { question: `Which build should ship (${ocard[1]})?`, options: [{ label: 'Stable' }, { label: 'Beta' }, { label: 'Hold it' }] },
      },
    };
  }
  if (first.includes('ASK-ME')) {
    return {
      call: {
        id: 'call_ask_' + requests.length,
        name: 'ask_owner',
        args: { question: 'Which flavour of report do you want?', options: [{ label: 'Short summary', description: 'A paragraph' }, { label: 'Full report' }] },
      },
    };
  }
  if (first.includes('dispatch something')) return { call: { id: 'call_nomodel', name: 'agent_dispatch', args: {} } };
  const disp = /DISPATCH-TASK-(\d+)/.exec(first);
  if (disp) {
    // Its own id per call, as a runtime's are: cards are drawn by call id.
    return { call: { id: 'call_dispatch_ok_' + requests.length, name: 'agent_dispatch', args: { target: 'pod/gateway', model: 'openrouter/' + MODELS[0], task_id: Number(disp[1]) } } };
  }
  if (first.includes('MIRRORED-PLEASE')) {
    return { call: { id: 'call_dispatch_mirrored', name: 'agent_dispatch', args: { target: 'mirrored', prompt: 'do it', request_key: 'k-' + stamp, owner_asked: true } } };
  }
  return { text: 'GOT: ' + first.slice(-200) };
}

// --- fixtures --------------------------------------------------------------------

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

async function api(method: string, path: string, body?: unknown) {
  const r = await fetch(origin + path, {
    method,
    headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  return r;
}

test.beforeAll(async () => {
  test.setTimeout(180_000);
  runtime = createFakeRuntime((req, res) => {
    let body = '';
    req.on('data', (d) => (body += d));
    req.on('end', async () => {
      // The model catalogue every model is checked against (internal/api
      // model_validate.go): the spec's own models, never the real OpenRouter.
      if (req.method === 'GET' && (req.url || '') === '/models') {
        res.setHeader('Content-Type', 'application/json');
        return res.end(JSON.stringify({ data: MODELS.map((id) => ({ id, name: id })) }));
      }
      if (req.method !== 'POST' || !(req.url || '').endsWith('/v1/responses')) {
        res.statusCode = 404;
        return res.end();
      }
      try {
        answer(res, await script(JSON.parse(body)));
      } catch (e) {
        res.statusCode = 500;
        res.end(String(e));
      }
    });
  });
  await new Promise<void>((r) => runtime!.listen(chiefUxFakePort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, chiefUxPort, {
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_PLUGINS: '1',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x5a).toString('base64'),
    MUSTER_CONNECT_PORT: String(chiefUxConnectPort),
    MUSTER_AGENT_CONNECT_URL: connectURL,
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-alpha',
    MUSTER_AGENT_OPENROUTER_KEY: 'sk-or-v1-FAKE-e2e-not-a-real-key',
    MUSTER_TASK_ROUTING: '1',
    MUSTER_CHIEF_DISPATCH_OWNERS: '1',
    MUSTER_E2E_AGENT_ENDPOINT: `http://127.0.0.1:${chiefUxFakePort}`,
    MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${chiefUxFakePort}/models`,
  });
  fix('chief', '1', chiefName, chiefToken);
  chiefMade = true;
});

test.afterAll(async () => {
  try {
    for (const name of agentsMade) fix('rmagent', '1', name);
    for (const id of tasksMade) await api('DELETE', `/api/tasks/${id}`);
    if (chiefMade) fix('rmagent', '1', chiefName);
  } finally {
    await server?.stop();
    await new Promise<void>((r) => (runtime ? runtime.close(() => r()) : r()));
  }
});

// --- helpers -----------------------------------------------------------------------

// On a failure: what the fake runtime was asked last, and what the chat shows —
// the two sides a broken turn could be on.
test.afterEach(async ({ page }, info) => {
  if (info.status === info.expectedStatus) return;
  console.log('runtime requests (last 6):', JSON.stringify(requests.slice(-6), null, 1).slice(0, 4000));
  // Short timeouts: on a page with no panel (the chief page) these would wait
  // out the whole test's budget and hide the failure behind a hook timeout.
  console.log('form session:', await page.locator('#chief-panel #chat-form').getAttribute('data-session', { timeout: 2000 }).catch(() => '?'),
    'log src:', await page.locator('#chief-panel #chat-log').getAttribute('hx-get', { timeout: 2000 }).catch(() => '?'));
  console.log('chat log:', (await page.locator('#chief-panel #chat-log').innerText({ timeout: 2000 }).catch(() => '(none)')).slice(-2000));
  console.log('server log (tail):', (server?.log() ?? '').split('\n').slice(-40).join('\n'));
});

async function openChiefPanel(page: Page) {
  // The panel remembers it was open (its localStorage): a reloaded page restores
  // it, and a toggle then would CLOSE it.
  await page.waitForLoadState('load');
  if ((await page.locator('#chief-panel').getAttribute('data-chief-panel-open')) === '1') {
    await expect(page.locator('#chief-panel #chat-form')).toBeVisible();
    return;
  }
  await page.evaluate(() => {
    const b = document.createElement('button');
    b.setAttribute('data-chief-panel-toggle', '');
    b.style.cssText = 'position:fixed;left:-9999px;top:0';
    document.body.appendChild(b);
    b.click();
  });
  await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
  await expect(page.locator('#chief-panel #chat-form')).toBeVisible();
}

const panel = (page: Page) => page.locator('#chief-panel');
const log = (page: Page) => panel(page).locator('#chat-log');
const working = (page: Page) => panel(page).locator('#chat-working');

// send types text into the chief's composer and sends it (the socket's path).
async function send(page: Page, text: string) {
  const input = panel(page).locator('#chat-input');
  await input.fill(text);
  await input.press('Enter');
}

// onPrimary makes the chief's PRIMARY the chat viewed last — the panel body's
// GET of a chat is a view — so the chief page and the panel, which open on the
// chat viewed last (server-side, whichever browser), start these tests on it
// whatever an earlier test left them on.
async function onPrimary(page: Page) {
  const html = await (await page.request.get(origin + '/ui/chief/panel')).text();
  const id = /data-chief-chip="(\d+)" data-chief-chip-kind="primary"/.exec(html)?.[1];
  expect(id, 'the panel names the primary').toBeTruthy();
  expect((await page.request.get(origin + '/ui/chief/panel?session=' + id)).status()).toBe(200);
}

async function openChief(page: Page) {
  await signIn(page, origin);
  await onPrimary(page);
  await page.goto(origin + '/tasks');
  await openChiefPanel(page);
}

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    test('"working…" survives a reload mid-turn and goes when the reply lands', async ({ page }) => {
      test.setTimeout(90_000);
      const key = vp.name + stamp;
      await openChief(page);
      await send(page, `How is the fleet? HOLD-ME-${key}`);
      await expect(working(page)).toBeVisible();
      await expect.poll(() => gate(key).entered, { timeout: 15_000 }).toBe(1);

      // The operator's reload, mid-turn: the page is drawn fresh, its socket gone.
      await page.reload();
      await openChiefPanel(page);
      await expect(working(page), 'the reloaded panel shows the turn still running').toBeVisible();
      await expect(working(page)).toHaveAttribute('data-turn-in-flight', '');
      await expect(log(page)).not.toContainText(`HELD-REPLY-${key}`);

      // The turn finishes (it was never cancelled): the reply lands and "working…" goes.
      gate(key).release();
      await expect(log(page)).toContainText(`HELD-REPLY-${key}`, { timeout: 20_000 });
      await expect(working(page)).toBeHidden();
      // And a reload now draws neither the indicator nor a lost reply.
      await page.reload();
      await openChiefPanel(page);
      await expect(log(page)).toContainText(`HELD-REPLY-${key}`);
      await expect(working(page)).toBeHidden();
    });

    test('an ask_owner card: tap an option, it is sent as the next message, answered after a reload', async ({ page }) => {
      test.setTimeout(90_000);
      await openChief(page);
      // The thread is shared across this file's tests: count what is there.
      const cardsBefore = await log(page).locator('[data-dispatch-card]').count();
      await send(page, `Write me a report ASK-ME (${vp.name})`);
      const card = log(page).locator('[data-owner-ask]').last();
      await expect(card).toHaveAttribute('data-owner-ask-state', 'waiting', { timeout: 20_000 });
      // A region named by its question, with a real button per option.
      await expect(log(page).getByRole('region', { name: 'Which flavour of report do you want?' }).last()).toBeVisible();
      await expect(card.getByRole('button', { name: /Short summary/ })).toBeVisible();
      await expect(card.getByRole('button', { name: /Full report/ })).toBeVisible();
      await expect(card.getByLabel('Other')).toBeVisible();
      // The turn ENDED at the question: the tool the runtime asked for after it
      // was never run, so no output for it ever came back to the runtime.
      expect(requests.some((r) => r.outputs.some((o) => o.call_id === 'call_after_ask'))).toBe(false);
      await expect(log(page).locator('[data-dispatch-card]')).toHaveCount(cardsBefore);
      const before = requests.length;

      if (vp.name === 'desktop') {
        // Keyboard: focus the option and press Enter.
        await card.getByRole('button', { name: /Full report/ }).focus();
        await page.keyboard.press('Enter');
      } else {
        await card.getByRole('button', { name: /Full report/ }).tap();
      }
      // Sent as the owner's next message: the runtime got it as a new turn…
      await expect.poll(() => requests.slice(before).some((r) => r.first === 'Full report'), { timeout: 15_000 }).toBe(true);
      await expect(log(page)).toContainText('GOT: Full report', { timeout: 20_000 });
      // …and the card shows it answered.
      await expect(card).toHaveAttribute('data-owner-ask-state', 'answered');
      await expect(card.locator('[data-owner-ask-answer]')).toHaveText('Your answer: Full report');
      await expect(card.getByRole('button', { name: /Short summary/ })).toHaveCount(0);

      await page.reload();
      await openChiefPanel(page);
      const again = log(page).locator('[data-owner-ask]').last();
      await expect(again).toHaveAttribute('data-owner-ask-state', 'answered');
      await expect(again.locator('[data-owner-ask-chosen]')).toContainText('Full report');
    });

    test('an ask_owner card takes a free "Other" answer, and a waiting card survives a reload', async ({ page }) => {
      test.setTimeout(90_000);
      await openChief(page);
      await send(page, `Another report ASK-ME (${vp.name}, other)`);
      const card = log(page).locator('[data-owner-ask]').last();
      await expect(card).toHaveAttribute('data-owner-ask-state', 'waiting', { timeout: 20_000 });
      // Pending across a reload: the card is drawn from the stored transcript.
      await page.reload();
      await openChiefPanel(page);
      const waiting = log(page).locator('[data-owner-ask]').last();
      await expect(waiting).toHaveAttribute('data-owner-ask-state', 'waiting');
      const answer = `Just the failing tests, please (${vp.name})`;
      await waiting.getByLabel('Other').fill(answer);
      await waiting.getByRole('button', { name: 'Send' }).click();
      await expect(log(page)).toContainText('GOT: ' + answer, { timeout: 20_000 });
      await expect(waiting).toHaveAttribute('data-owner-ask-state', 'answered');
      await expect(waiting.locator('[data-owner-ask-answer]')).toHaveText('Your answer: ' + answer);
    });

    // 🔴 REGRESSION: a reload with the panel restored open fetched its body
    // TWICE (restore() asked again on every settle until the first swap), and
    // each body starts the chat script: the second closed the first one's
    // socket and opened its own, and a tap in between was lost (the "Other"
    // answer above, red once on CI at a phone). Red at e74716c: 2 body fetches
    // and 2 sockets. The count is read once the body is filled and no fetch of
    // it is in flight: past that point restore() can no longer ask.
    test('a reload with the panel open loads its body once and opens one chat socket', async ({ page }) => {
      await openChief(page);
      const bodies: string[] = [];
      let inFlight = 0;
      const sockets: string[] = [];
      const isBody = (u: string) => /\/ui\/chief\/panel(\?|$)/.test(u);
      page.on('request', (r) => {
        if (isBody(r.url())) { bodies.push(r.url()); inFlight++; }
      });
      const done = (r: { url(): string }) => { if (isBody(r.url())) inFlight--; };
      page.on('requestfinished', done);
      page.on('requestfailed', done);
      page.on('websocket', (ws) => { if (/\/ws\?/.test(ws.url())) sockets.push(ws.url()); });
      await page.reload();
      await openChiefPanel(page);
      await expect(page.locator('#chief-panel-body')).toHaveAttribute('data-chief-panel-loaded', '');
      await expect.poll(() => inFlight).toBe(0);
      await expect.poll(() => sockets.length).toBeGreaterThan(0);
      expect(bodies).toHaveLength(1);
      expect(sockets).toHaveLength(1);
    });

    // The body's restore fetch when it is left, or fails: the panel still
    // loads. With the service worker blocked, so page.route sees the fetch.
    test.describe('the panel body when its fetch is left or fails', () => {
      test.use({ serviceWorkers: 'block' });
      const BODY = /\/ui\/chief\/panel(\?.*)?$/;

      // 🔴 REGRESSION (audit of #1449, F1): a client-set "requested" mark on
      // the body went into htmx's history snapshot when a boosted link left
      // the page mid-fetch; Back restored the body marked, on "Loading…", and
      // nothing asked again. Red at 729184a.
      test('left mid-fetch by a boosted link, Back draws the chat', async ({ page }) => {
        test.setTimeout(60_000);
        await openChief(page);
        let held = 0;
        await page.route(BODY, async (route) => {
          if (++held === 1) await new Promise((r) => setTimeout(r, 4000));
          await route.continue().catch(() => {});
        });
        await page.reload();
        await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
        await expect.poll(() => held).toBeGreaterThan(0);
        // A boosted link away, while the body's fetch is held.
        await page.evaluate(() => {
          const a = document.createElement('a');
          a.href = '/tasks?audit=1';
          a.setAttribute('hx-boost', 'true');
          a.id = 'e2e-boosted-away';
          a.textContent = 'away';
          document.body.appendChild(a);
          (window as any).htmx.process(a);
          a.click();
        });
        await expect(page).toHaveURL(/audit=1/);
        await page.goBack();
        await expect(page).not.toHaveURL(/audit=1/);
        await expect(page.locator('#chief-panel-body')).toHaveAttribute('data-chief-panel-loaded', '', { timeout: 15_000 });
        await expect(page.locator('#chief-panel #chat-form')).toBeVisible();
      });

      // (F2) A first fetch that fails leaves nothing that stops the next
      // restore (the next settle anywhere) from asking: the panel loads. The
      // test waits for the failed fetch to end, then makes one settle itself
      // (an htmx swap into a div of its own), so the ask cannot be a settle
      // that merely happened to come before the failure ended.
      for (const how of ['aborted', 'a 500'] as const) {
        test(`a first body fetch that is ${how} is asked again on the next settle, and the panel loads`, async ({ page }) => {
          test.setTimeout(60_000);
          await openChief(page);
          await page.addInitScript(() => {
            document.addEventListener('htmx:afterRequest', (e) => {
              if ((e.target as Element | null)?.id === 'chief-panel-body') (window as any).__bodyEnded = ((window as any).__bodyEnded || 0) + 1;
            });
          });
          let n = 0;
          await page.route(BODY, async (route) => {
            if (++n === 1) {
              if (how === 'aborted') await route.abort('failed');
              else await route.fulfill({ status: 500, body: 'e2e: a failed body fetch' });
              return;
            }
            await route.continue();
          });
          await page.reload();
          await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
          await expect.poll(() => page.evaluate(() => (window as any).__bodyEnded || 0)).toBeGreaterThan(0);
          await page.evaluate(() => {
            const d = document.createElement('div');
            d.id = 'e2e-settle';
            d.hidden = true;
            document.body.appendChild(d);
            (window as any).htmx.ajax('GET', '/ui/nav/waiting', { target: '#e2e-settle', swap: 'innerHTML' });
          });
          await expect(page.locator('#chief-panel-body')).toHaveAttribute('data-chief-panel-loaded', '', { timeout: 15_000 });
          await expect(page.locator('#chief-panel #chat-form')).toBeVisible();
          expect(n).toBeGreaterThanOrEqual(2);
        });
      }
    });

    test('tapping an option keeps a half-typed draft in the composer', async ({ page }) => {
      test.setTimeout(90_000);
      await openChief(page);
      await send(page, `Draft check ASK-ME (${vp.name})`);
      const card = log(page).locator('[data-owner-ask]').last();
      await expect(card).toHaveAttribute('data-owner-ask-state', 'waiting', { timeout: 20_000 });
      const draft = `half-typed, not sent yet (${vp.name})`;
      const input = panel(page).locator('#chat-input');
      await input.fill(draft);
      await card.getByRole('button', { name: /Short summary/ }).click();
      await expect(log(page)).toContainText('GOT: Short summary', { timeout: 20_000 });
      await expect(card).toHaveAttribute('data-owner-ask-state', 'answered');
      // The answer went; the draft did not.
      await expect(input).toHaveValue(draft);
      expect(requests.some((r) => r.first.includes(draft))).toBe(false);
      // And it is still the saved draft: a reload brings it back.
      await page.reload();
      await openChiefPanel(page);
      await expect(panel(page).locator('#chat-input')).toHaveValue(draft);
    });

    test('"dispatch" with no model asks with a card offering Claude and OpenRouter models', async ({ page }) => {
      test.setTimeout(90_000);
      await openChief(page);
      await send(page, `Please dispatch something to fix the flaky test (${vp.name})`);
      const card = log(page).locator('[data-owner-ask]').last();
      await expect(card).toHaveAttribute('data-owner-ask-state', 'waiting', { timeout: 20_000 });
      await expect(card.locator('[data-owner-ask-question]')).toHaveText('Where should I run it: Claude, or an OpenRouter model?');
      // One button per choice the refusal listed, in the owner's words (the
      // deployment's order of kinds): Claude, and each OpenRouter model offered.
      await expect(card.locator('[data-owner-ask-pick]')).toHaveCount(3);
      const pick = (label: string) => card.locator(`[data-owner-ask-pick="${label}"]`);
      await expect(pick('Claude')).toContainText('Claude Code');
      await expect(pick(MODELS[0])).toContainText('OpenRouter');
      await expect(pick(MODELS[1])).toContainText('OpenRouter');
      // No agent was started without the owner's choice.
      await expect(log(page).locator('[data-dispatch-card][data-dispatch-agent]')).toHaveCount(0);
      await expect(log(page)).not.toContainText('NO-CHOICES');
    });

    test('a refused dispatch is one compact line saying why', async ({ page }) => {
      test.setTimeout(90_000);
      await openChief(page);
      await send(page, `Start it MIRRORED-PLEASE (${vp.name})`);
      const refused = log(page).locator('[data-dispatch-card][data-dispatch-state="refused"]').last();
      await expect(refused).toBeVisible({ timeout: 20_000 });
      // No host here runs -agent-spawn, so a mirrored start is refused before
      // anything is asked (agentDispatchNoHost); no cluster agent stands in.
      await expect(refused.locator('[data-dispatch-refused]')).toContainText('no host can start agents now');
      await expect(refused.locator('[data-dispatch-refused]')).toContainText('nothing was asked or queued');
      await expect(refused.locator('a')).toHaveCount(0);
      // Stored, so a reload draws it the same.
      await expect(log(page)).toContainText('It was refused.', { timeout: 20_000 });
      await page.reload();
      await openChiefPanel(page);
      await expect(log(page).locator('[data-dispatch-card][data-dispatch-state="refused"]').last()).toBeVisible();
    });
  });
}

// The started agent's card, at a phone's width. Each run removes the agent and
// the task it made, so the chief's live budget is spent once per run, not once
// per file (the daily cap still bounds a --repeat-each to its size).
test.describe('a dispatched agent', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

  test('is a live card: its state follows the agent, and a tap opens its page', async ({ page }) => {
    test.setTimeout(150_000);
    const run = Date.now().toString(36);
    const made = await api('POST', '/api/tasks', { body: `${KICKOFF} run-${run}: make the export test stop flaking` });
    expect(made.status, await made.clone().text()).toBeLessThan(300);
    const task = (await made.json()) as { id: number };
    tasksMade.push(task.id);

    await openChief(page);
    await send(page, `Go ahead DISPATCH-TASK-${task.id}`);
    // THIS run's card, by its task link — never .last(): the thread is shared
    // with the file's other tests (and with earlier runs of this one).
    const card = log(page).locator('[data-dispatch-card][data-dispatch-agent]').filter({ has: page.locator(`[data-dispatch-task="${task.id}"]`) });
    // The live stream draws the card as soon as the result arrives.
    await expect(card).toBeVisible({ timeout: 20_000 });
    const open = card.locator('[data-dispatch-open]');
    const href = (await open.getAttribute('href'))!;
    const name = /\/agents\/([^?]+)/.exec(href)![1];
    agentsMade.add(name);
    await expect(card.locator('[data-dispatch-runtime]')).toHaveText(`Gateway · openrouter/${MODELS[0]}`);
    await expect(card.locator(`[data-dispatch-task="${task.id}"]`)).toHaveAttribute('href', `/tasks/${task.id}`);

    // Its first turn runs (the runtime holds it): the card says working, live.
    await expect.poll(() => gate('kickoff-' + run).entered, { timeout: 60_000 }).toBe(1);
    await expect(card).toHaveAttribute('data-dispatch-state', 'working', { timeout: 30_000 });
    // The turn ends: the card says it waits for its owner — no reload.
    gate('kickoff-' + run).release();
    await expect(card).toHaveAttribute('data-dispatch-state', 'waiting', { timeout: 30_000 });
    // 🔴 TWO OF ITS AGENT'S EVENTS BACK TO BACK: the LATER one decides the card.
    // CI caught the card stuck on "Starting" while the agent worked: the
    // status promoter's agent.changed and the first turn's stamp land in the
    // same moment, the second while the card's refresh for the first is still
    // in flight. The refresh replaced the card (outerHTML), so a request htmx
    // queued behind it fired from the REMOVED card and drew nothing (now the
    // card is refreshed by a wrapper that stays: ui.liveCard). Played
    // deterministically here: the first refresh is held and answers a stale
    // "starting"; the second answers the real state; the card must end on it.
    // No wait for the chief's note that re-renders this log just before: a card
    // that log redraws must hear the first event however close it lands (it is
    // listening in the swap's own task — #chat-log's settle:0ms, agents_detail.go).
    let calls = 0;
    await page.route('**/ui/dispatch-card?agent=*', async (route) => {
      const n = ++calls;
      const res = await route.fetch();
      let body = await res.text();
      if (n === 1) {
        await new Promise((r) => setTimeout(r, 1500));
        body = body.replace(/data-dispatch-state="[a-z]+"/, 'data-dispatch-state="starting"');
      }
      await route.fulfill({ response: res, body });
    });
    await page.evaluate((agent) => {
      const fire = () => document.body.dispatchEvent(new CustomEvent('sse:agent.changed', { detail: { data: JSON.stringify({ id: agent }) } }));
      fire();
      setTimeout(fire, 300);
    }, name);
    await expect.poll(() => calls, { timeout: 10_000 }).toBeGreaterThanOrEqual(1);
    await page.waitForTimeout(2500); // past the held first answer
    await expect(card).toHaveAttribute('data-dispatch-state', 'waiting');
    await page.unroute('**/ui/dispatch-card?agent=*');
    // 🔴 A STALE RESPONSE THAT ARRIVES AFTER A NEWER RENDER IS DISCARDED (the
    // card's version guard, ui.dispatchCardGuardJS). Two refreshes into the same
    // card from two DIFFERENT elements (htmx serializes requests per source, so
    // one source would queue the second behind the first and never race): the
    // first is held and answers a stale "starting" — with the version the server
    // gave it, older because it was rendered first — and lands AFTER the second.
    // The card keeps the newer state. (Without the guard: "starting".)
    let fetched = 0;
    await page.route('**/ui/dispatch-card?agent=*', async (route) => {
      const n = ++fetched;
      const res = await route.fetch();
      let body = await res.text();
      if (n === 1) {
        await new Promise((r) => setTimeout(r, 1200));
        body = body.replace(/data-dispatch-state="[a-z]+"/, 'data-dispatch-state="starting"');
      }
      await route.fulfill({ response: res, body });
    });
    const agentId = await card.getAttribute('data-dispatch-agent');
    await page.evaluate((id) => {
      const w = document.querySelector(`[data-dispatch-live="${id}"]`)!;
      const go = () => {
        const src = document.body.appendChild(document.createElement('div'));
        (window as any).htmx.ajax('GET', '/ui/dispatch-card?agent=' + id, { source: src, target: w, swap: 'innerHTML', select: '[data-dispatch-card]' });
      };
      go();
      setTimeout(go, 200);
    }, agentId);
    await expect.poll(() => fetched, { timeout: 10_000 }).toBe(2);
    await page.waitForTimeout(2000); // past the held stale answer
    await expect(card).toHaveAttribute('data-dispatch-state', 'waiting');
    await page.unroute('**/ui/dispatch-card?agent=*');
    // The card's link is the agent's page (its list link: its latest session).
    await expect(card.locator('[data-dispatch-open]')).toHaveAttribute('href', new RegExp(`^/agents/${name}\\?session=\\d+&from=list$`));
    await card.locator('[data-dispatch-open]').tap();
    await page.waitForURL((u) => u.pathname === '/agents/' + name);
    await expect(page.locator('#chat-form')).toBeVisible();
    // This run's agent and task go, so the next run starts from the same budget.
    fix('rmagent', '1', name);
    agentsMade.delete(name);
    expect((await api('DELETE', `/api/tasks/${task.id}`)).status).toBeLessThan(300);
    tasksMade.splice(tasksMade.indexOf(task.id), 1);
  });
});

// A LIVE CARD DRAWN FROM BEFORE ITS EVENT (ui/live_catch_up.go). An event is
// sent once, to what is on the page then: a card whose answer from the server
// was already on its way, rendered before the agent moved, is put on the page
// after the event has gone by, and nothing is left to correct it. CI caught a
// card on "Starting" for as long as its agent worked.
//
// 🔴 THE ORDER IS HELD, NOT HOPED FOR: the answer is fetched from the server
// (so it is rendered then) and given to the page only once the page has heard
// the event it is too old for. Every other #chat-log refetch is answered 204,
// htmx's "nothing new": one more redraw would correct the card by itself.
test.describe('a live card drawn from before an event the page has heard', () => {
  // No service worker. These tests hold answers with page.route, set just as the
  // page's first worker takes control of it; set within milliseconds of that,
  // the route can miss every GET the page makes from then on. They then go
  // straight to the server, and the card is drawn with nothing held.
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] }, serviceWorkers: 'block' });

  // hears counts the page's events of one kind (an agent's by its name).
  async function hears(page: Page, kind: string, agent = '') {
    await page.evaluate(([kind, agent]) => {
      const w = window as any;
      w.__heard = 0;
      document.addEventListener('sse:' + kind, (e: any) => {
        if (!agent || JSON.parse(e.detail.data).id === agent) w.__heard++;
      });
    }, [kind, agent]);
    return () => page.evaluate(() => (window as any).__heard as number);
  }

  // holdLog answers every #chat-log refetch 204, but for the one asked for by
  // refetch: rendered by the server at once, given to the page on release.
  async function holdLog(page: Page) {
    let want = false;
    let release = () => {};
    let rendered = '';
    await page.route(`**/ui/agents/${chiefName}/chat-log?**`, async (route) => {
      if (route.request().url().includes('part=')) return route.continue();
      if (!want) return route.fulfill({ status: 204 });
      want = false;
      const res = await route.fetch();
      const body = await res.text();
      const released = new Promise<void>((r) => (release = r));
      rendered = body;
      await released;
      await route.fulfill({ response: res, body });
    });
    return {
      refetch: async () => {
        rendered = '';
        want = true;
        await page.evaluate(() => (window as any).htmx.trigger(document.getElementById('chat-log'), 'muster:chat-refetch'));
        await expect.poll(() => rendered, { timeout: 20_000, message: 'the server has rendered the log' }).not.toBe('');
        return rendered;
      },
      release: () => release(),
    };
  }

  test('a dispatched agent: its streamed card, and its card in the redrawn log, end on the state it is in', async ({ page }) => {
    test.setTimeout(150_000);
    const run = Date.now().toString(36);
    const made = await api('POST', '/api/tasks', { body: `${KICKOFF} run-${run}: name the export columns` });
    expect(made.status, await made.clone().text()).toBeLessThan(300);
    const task = (await made.json()) as { id: number };
    tasksMade.push(task.id);
    const states = (html: string) => html.match(/data-dispatch-state="[a-z]+"/g) ?? [];

    await openChief(page);
    const held = await holdLog(page);
    const card = log(page).locator('[data-dispatch-card][data-dispatch-agent]').filter({ has: page.locator(`[data-dispatch-task="${task.id}"]`) });

    // 1. THE STREAMED CARD: rendered while the agent starts, held until its
    // first turn runs and the page has heard so.
    let streamed = '';
    let give = () => {};
    const given = new Promise<void>((r) => (give = r));
    await page.route('**/ui/dispatch-card?agent=*', async (route) => {
      if (streamed) return route.continue();
      const res = await route.fetch();
      streamed = await res.text();
      await given;
      await route.fulfill({ response: res, body: streamed });
    });
    await send(page, `Go ahead DISPATCH-TASK-${task.id}`);
    await expect.poll(() => streamed, { timeout: 20_000 }).not.toBe('');
    expect(states(streamed), 'rendered while the agent starts').toEqual(['data-dispatch-state="starting"']);
    const name = /\/agents\/([^?"]+)/.exec(streamed)![1];
    agentsMade.add(name);
    const heard = await hears(page, 'agent.changed', name);
    await expect.poll(() => gate('kickoff-' + run).entered, { timeout: 60_000 }).toBe(1);
    await expect.poll(heard, { timeout: 20_000, message: "the page heard the agent's first turn begin" }).toBeGreaterThan(0);
    await expect(card, 'no card was on the page to hear it').toHaveCount(0);
    give();
    await expect(card).toHaveAttribute('data-dispatch-state', 'working', { timeout: 20_000 });

    // 2. THE LOG: rendered while the agent works, held until its turn has
    // ended and the card on the page says so.
    const drawn = await held.refetch();
    expect(states(drawn).pop(), 'rendered while the agent works').toBe('data-dispatch-state="working"');
    gate('kickoff-' + run).release();
    await expect(card).toHaveAttribute('data-dispatch-state', 'waiting', { timeout: 30_000 });
    await card.evaluate((el) => el.setAttribute('data-e2e-old', ''));
    held.release();
    await expect(log(page).locator('[data-e2e-old]'), 'the log was redrawn').toHaveCount(0);
    await expect(card).toHaveAttribute('data-dispatch-state', 'waiting', { timeout: 20_000 });

    await page.unrouteAll({ behavior: 'ignoreErrors' });
    fix('rmagent', '1', name);
    agentsMade.delete(name);
    expect((await api('DELETE', `/api/tasks/${task.id}`)).status).toBeLessThan(300);
    tasksMade.splice(tasksMade.indexOf(task.id), 1);
  });

  test("the chief's ask: its card in the redrawn log ends answered, and the running turn's asks are read again", async ({ page }) => {
    test.setTimeout(120_000);
    const tag = `catchup-${stamp}`;
    await openChiefPage(page);
    await sendOnPage(page, `ATTN-ASK-ME ${tag}`);
    const row = pageLog(page).locator('[data-ask-card-row]').filter({ hasText: `Which week should the launch be (${tag})?` });
    // At its call: the turn is stored, and no refetch of its own is owed.
    await expect(row).toHaveCount(1, { timeout: 20_000 });
    await expect(pageLog(page).locator('[data-chat-local]')).toHaveCount(0, { timeout: 20_000 });
    await expect(pageLog(page).locator('[data-turn-asks] [data-ask-card-row]').filter({ hasText: tag })).toHaveCount(0, { timeout: 20_000 });
    const card = row.locator('[data-ask-card-id]');
    await expect(card).toHaveAttribute('data-ask-card', 'open');
    const id = (await card.getAttribute('data-ask-card-id'))!;

    const held = await holdLog(page);
    // With no version to send, the refetch is answered whole, not "unchanged".
    await page.evaluate(() => document.getElementById('chat-log')!.removeAttribute('data-chat-version'));
    expect(await held.refetch(), 'rendered while the ask is open').toContain(`data-ask-card="open" data-ask-card-id="${id}"`);
    const r = await page.request.post(`${origin}/asks/asks/${id}/answer`, {
      form: { option: 'Next week' },
      headers: { Origin: origin, 'HX-Request': 'true', 'X-Muster-Asks-Card': '1' },
    });
    expect(r.status(), 'answered away from this chat').toBeLessThan(300);
    await expect(card, 'the card on the page hears it').toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });

    // From here the page hears of no other change to the asks (the answer's
    // delivery to the chief is one): the redraw is all that can correct the card.
    await page.evaluate(() => {
      for (const kind of ['sse:attention_queue.changed', 'asks:changed']) window.addEventListener(kind, (e) => e.stopImmediatePropagation(), true);
    });
    let slotReads = 0;
    page.on('request', (q) => { if (q.url().includes('part=turn-asks')) slotReads++; });
    await card.evaluate((el) => el.setAttribute('data-e2e-old', ''));
    held.release();
    await expect(pageLog(page).locator('[data-e2e-old]'), 'the log was redrawn').toHaveCount(0);
    await expect(card).toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });
    await expect.poll(() => slotReads, { timeout: 20_000, message: "the slot at the chat's end is read again" }).toBeGreaterThan(0);
    await page.unrouteAll({ behavior: 'ignoreErrors' });
  });
});

// --- the chief's PAGE: "working…" that holds, and primary + side chats ---------
//
// THE OPERATOR'S REPORT: in a fresh chief chat, "ping" drew "working…", and a
// #chat-log refetch moments later re-rendered the log with the row HIDDEN while
// the chief was still working; the reply came later out of nowhere. Two halves:
// the server's count of the turn (internal/api countSessionTurn — now counted
// from the moment the socket reads the message) and the page's own (the row is
// no longer hidden when its socket drops mid-turn; a reconnect redraws it from
// the server; a turn started anywhere else tells every open chat).

const pageLog = (page: Page) => page.locator('#chat-log');
const pageWorking = (page: Page) => page.locator('#chat-working');
// The chief page's chats: the sessions dropdown on the bar over the transcript
// (internal/ui chief_chats.go chiefCurrentChat, chiefSessionsPanel) — every
// chat's row, New session, the search and the chips — which names the chat the
// page is on (data-chief-chat-kind). In the panel the same dropdown is on the
// panel's own bar. Its trigger names the chat on screen (lib/chief-sessions
// trigger).
const chats = (page: Page) => sessionsTab(page, 'page');
const panelChats = (page: Page) => sessionsTab(page, 'panel');
const sessionOf = (u: string) => new URL(u).searchParams.get('session');

// shot saves a screenshot when MUSTER_E2E_CHIEF_SHOTS names a directory (the
// before/after images a reviewer looks at); a generator, never an assertion.
async function shot(page: Page, name: string) {
  const dir = process.env.MUSTER_E2E_CHIEF_SHOTS;
  if (dir) await page.screenshot({ path: path.join(dir, name) });
}

// stripIds is the chat ids of a tab's rows, in order (hidden ones too).
const stripIds = (strip: ReturnType<Page['locator']>) =>
  strip.locator('[data-chief-chip]').evaluateAll((els) => els.map((e) => e.getAttribute('data-chief-chip') ?? ''));
// currentId is the chat id of a tab's current row.
const currentId = async (strip: ReturnType<Page['locator']>) => {
  await expect(strip.locator('[aria-current="true"]')).toHaveCount(1);
  return (await strip.locator('[aria-current="true"]').getAttribute('data-chief-chat-row'))!;
};

// noSheet: nothing modal is involved but the chief's sheet — no open
// <dialog>, no other visible role="dialog", no open popover.
async function noSheet(page: Page, scope = 'page') {
  await expect(page.locator('dialog[open]'), `${scope}: no open dialog`).toHaveCount(0);
  if (scope === 'page') await expect(page.locator('[role="dialog"]:visible:not([data-chat-index-sheet])'), `${scope}: no visible role=dialog`).toHaveCount(0);
  expect(await page.evaluate(() => document.querySelectorAll(':popover-open').length), `${scope}: no open popover`).toBe(0);
}

// stripLayout: the bar naming the chat on screen is ONE row under the header
// (no overlap with the header), its trigger a 44px target;
// with the dropdown open, every row's targets are 44px, inside the screen; and
// the page does not scroll sideways.
async function stripLayout(page: Page, strip: ReturnType<Page['locator']>, label: string, under?: ReturnType<Page['locator']>) {
  const surface = (await strip.evaluate((el) => el.closest('[data-chief-sessions-picker]')?.id)) === 'chief-panel-sessions-picker' ? 'panel' : 'page';
  const sb = (await bar(page, surface).boundingBox())!;
  expect.soft(sb.height, `${label}: the bar is one 44px row`).toBeLessThanOrEqual(44.5);
  if (under) {
    const hb = (await under.boundingBox())!;
    expect.soft(sb.y, `${label}: the bar starts below the header`).toBeGreaterThanOrEqual(hb.y + hb.height - 0.5);
  }
  // What of it can be seen and tapped: nothing clipped, nothing over it.
  const tv = await triggerVisible(page, surface);
  expect.soft(tv.h, `${label}: the trigger is a 44px target, unclipped`).toBeGreaterThanOrEqual(44);
  expect.soft(tv.topOwn && tv.bottomOwn, `${label}: nothing is laid over the trigger's edges`).toBe(true);
  if (await strip.isVisible()) {
    const vw = page.viewportSize()!.width;
    const boxes = await strip
      // A row's children that can be tapped: not its ⋯'s popover, nor its
      // rename form while it is hidden.
      .locator('[data-chief-chip]:not([hidden]) > *:not([popover]):not([hidden]), button[data-chief-side-chat], button[data-chief-archived]:visible')
      .evaluateAll((els) => els.map((e) => { const r = e.getBoundingClientRect(); return { left: r.left, right: r.right, h: r.height, w: r.width, what: e.outerHTML.slice(0, 60) }; }));
    expect(boxes.length, `${label}: the sessions dropdown has targets`).toBeGreaterThan(2);
    for (const b of boxes) {
      expect.soft(b.h, `${label}: ${b.what} is a 44px target`).toBeGreaterThanOrEqual(44);
      expect.soft(b.w, `${label}: ${b.what} is a 44px target`).toBeGreaterThanOrEqual(44);
      expect.soft(b.left, `${label}: ${b.what} is on screen`).toBeGreaterThanOrEqual(-0.5);
      expect.soft(b.right, `${label}: ${b.what} is on screen`).toBeLessThanOrEqual(vw + 0.5);
    }
  }
  const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
  expect.soft(sw, `${label}: the page does not scroll sideways`).toBeLessThanOrEqual(cw);
}

async function openChiefPage(page: Page) {
  await signIn(page, origin);
  await onPrimary(page);
  await page.goto(origin + '/agents/' + chiefName);
  await expect(page.locator('#chat-form')).toBeVisible();
  // The chat's socket is open: a send goes over it, not the form's fallback.
  await expect.poll(() => page.evaluate(() => (window as any).__cgChat?.ws?.readyState ?? -1), { timeout: 15_000 }).toBe(1);
}

async function sendOnPage(page: Page, text: string) {
  const input = page.locator('#chat-input');
  await input.fill(text);
  await input.press('Enter');
}

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`the chief page on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    test('"working…" holds across a socket drop mid-turn, and goes when the reply lands', async ({ page }) => {
      test.setTimeout(90_000);
      const key = 'drop' + vp.name + stamp;
      await openChiefPage(page);
      await expect(chats(page)).toHaveAttribute('data-chief-chat-kind', 'primary');
      await sendOnPage(page, `ping HOLD-ME-${key}`);
      await expect(pageWorking(page)).toBeVisible();
      await expect.poll(() => gate(key).entered, { timeout: 15_000 }).toBe(1);
      // The socket drops mid-turn (a network blip, a sleeping phone): the turn
      // runs on, detached, on the server.
      await page.evaluate(() => {
        (window as any).__droppedWS = (window as any).__cgChat.ws;
        (window as any).__cgChat.ws.close();
      });
      // A new socket opens…
      await expect
        .poll(() => page.evaluate(() => {
          const c = (window as any).__cgChat;
          return !!c && !!c.ws && c.ws !== (window as any).__droppedWS && c.ws.readyState === 1;
        }), { timeout: 15_000 })
        .toBe(true);
      // …and the row is the SERVER's: drawn showing, from its count of the turn.
      await expect(pageWorking(page), 'the row is redrawn from the server while the turn runs').toHaveAttribute('data-turn-in-flight', '', { timeout: 10_000 });
      await expect(pageWorking(page)).toBeVisible();
      await expect(pageLog(page)).not.toContainText(`HELD-REPLY-${key}`);
      gate(key).release();
      await expect(pageLog(page)).toContainText(`HELD-REPLY-${key}`, { timeout: 20_000 });
      await expect(pageWorking(page)).toBeHidden();
    });

    test('a turn started elsewhere — `muster chief ask` — shows "working…" on the open chat', async ({ page }) => {
      test.setTimeout(90_000);
      const key = 'ask' + vp.name + stamp;
      await openChiefPage(page);
      await expect(chats(page)).toHaveAttribute('data-chief-chat-kind', 'primary');
      await expect(pageWorking(page)).toBeHidden();
      // The CLI's door, not this page: the turn runs in the primary chat.
      const asked = api('POST', `/api/agents/${chiefName}/messages`, { message: `from the CLI HOLD-ME-${key}` });
      await expect.poll(() => gate(key).entered, { timeout: 15_000 }).toBe(1);
      await expect(pageWorking(page), 'the open chat shows the turn it did not start').toBeVisible({ timeout: 10_000 });
      gate(key).release();
      expect((await asked).status).toBe(200);
      await expect(pageLog(page)).toContainText(`HELD-REPLY-${key}`, { timeout: 20_000 });
      await expect(pageWorking(page)).toBeHidden();
    });

    test('a session the chief names is a card: its name, a status dot, no raw id; a tap opens it', async ({ page }) => {
      test.setTimeout(90_000);
      const name = `e2e-ux-card-${vp.name.replace(/\W+/g, '-')}-${stamp}`;
      const id = fix('agent', '1', name, `e2e-ux-card-token-${stamp}-${vp.name.length}`);
      agentsMade.add(name);
      await openChiefPage(page);
      await expect.poll(() => page.evaluate(() => (window as any).__cgChat?.ws?.readyState ?? -1), { timeout: 15_000 }).toBe(1);
      await sendOnPage(page, `who has it? CARD-ME agent:${id}`);
      const reply = pageLog(page).locator('[data-bubble="assistant"]').filter({ hasText: 'about the retry logging' }).last();
      await expect(reply).toBeVisible({ timeout: 20_000 });
      const card = reply.locator('[data-session-card]');
      await expect(card).toHaveCount(1);
      // Named inside a sentence: the pill form (a marker on its own line or in
      // a list item is the block card; the Go tests pin which is which).
      await expect(card).toHaveAttribute('data-session-card-form', 'inline');
      await expect(card.locator('[data-session-card-title]')).toHaveText(name);
      await expect(card.locator('[data-session-status]')).toHaveCount(1);
      // The status in words, not colour alone: drawn beside the dot (on a
      // phone too) and in the link's accessible name. The fixture is an agent
      // with no turn running, so its status is Idle — the words for exactly
      // that, not any of the three.
      await expect(card.locator('[data-session-card-status]')).toHaveText('Idle');
      await expect(card.locator('[data-session-card-open]')).toHaveAttribute('aria-label', `Open ${name}, Idle`);
      // The whole pill is one tap target at least 44px tall, as drawn.
      const box = await card.locator('[data-session-card-open]').boundingBox();
      expect(box?.height ?? 0, 'the card\'s tap target is at least 44px tall').toBeGreaterThanOrEqual(44);
      await expect(reply).not.toContainText('[[session:');
      await expect(reply).not.toContainText(`agent:${id}`);
      await card.locator('[data-session-card-open]').click();
      await page.waitForURL((u) => u.pathname === '/agents/' + name);
      await expect(page.locator('#chat-form')).toBeVisible();
      fix('rmagent', '1', name);
      agentsMade.delete(name);
    });

    // + LANDS WHERE YOU CAN TYPE (the operator: "the chief new side chat button
    // doesn't work" — the server opened the chat and the page moved to it, but
    // nothing on screen said so). Red before the strip: no current chip, and
    // the composer was not focused. Driven through the sessions dropdown that
    // replaced the strip, the drawer and the sheet's tab (chief-sessions-tab.spec.ts
    // drives the dropdown itself).
    test('the sessions dropdown: + lands in the message box, an empty chat is reused, a used one is not, a row switches', async ({ page }) => {
      test.setTimeout(150_000);
      const tap = (l: ReturnType<Page['locator']>) => (vp.use.hasTouch ? l.tap() : l.click());
      await page.addInitScript(clsInit);
      await openChiefPage(page);
      await expect(chats(page)).toHaveAttribute('data-chief-chat-kind', 'primary');
      const primary = await currentId(chats(page));
      // The header keeps the one list icon, whose sheet is Your messages and
      // What it worked on; the chats are the bar's dropdown.
      await expect(page.locator('header #chat-index-open')).toBeVisible();
      await expect(page.locator('#chat-index [role="tab"]')).toHaveCount(2);
      await expect(page.locator('#chat-index [role="tab"][data-tab="sessions"]')).toHaveCount(0);
      await expect(page.locator('[data-chief-chat-bar]')).toHaveCount(0);
      await expect(chats(page).locator(`[data-chief-chip="${primary}"]`)).toHaveAttribute('data-chief-chip-kind', 'primary');
      await expect(chats(page).locator(`[data-chief-chat-row="${primary}"]`)).toContainText('★Primary');
      const before = await stripIds(chats(page));
      await shot(page, `after-page-primary-${vp.name}.png`);

      // 1. + from the primary: a NEW chat, its chip current, the cursor in its box.
      const plus = chats(page).locator('button[data-chief-side-chat]');
      await openSessions(chats(page), vp.use.hasTouch);
      await expect(plus).toHaveAccessibleName('New chat');
      const url0 = page.url();
      await tap(plus);
      await page.waitForURL((u) => u.toString() !== url0);
      const s1 = sessionOf(page.url())!;
      expect(before, '+ opened a NEW chat').not.toContain(s1);
      await expect(chats(page).locator(`[data-chief-chat-row="${s1}"]`)).toHaveAttribute('aria-current', 'true');
      await expect(chats(page).locator(`[data-chief-chat-row="${s1}"]`)).toHaveText('New chat');
      await expect(chats(page)).toHaveAttribute('data-chief-chat-kind', 'side');
      await expect(page.locator('#chat-input'), 'the cursor is in the new chat\'s message box').toBeFocused();
      expect(await stripIds(chats(page)), 'the new chip is the newest side chat, right after the primary').toEqual([before[0], s1, ...before.slice(1)]);
      await noSheet(page);
      // No layout shift landing on it (the strip is drawn with the page).
      await settle(page);
      const landed = await readCls(page);
      expect(landed.unsupported).toBeUndefined();
      expect(landed.total, `layout shift landing on a new chat: ${JSON.stringify(landed.shifts)}`).toBeLessThan(0.01);
      await shot(page, `after-page-plus-${vp.name}.png`);
      // Only "+"'s answer asks for the focus: the address it landed on no
      // longer carries the ask, so a reload — or a plain load of ?session= —
      // leaves the cursor alone.
      expect(new URL(page.url()).searchParams.has('focus'), 'the focus ask is dropped from the address').toBe(false);
      const quiet = async (label: string) => {
        await expect(page.locator('#chat-form')).toBeVisible();
        await page.waitForLoadState('load');
        await page.waitForTimeout(500);
        await expect(page.locator('#chat-input'), label).not.toBeFocused();
      };
      await page.reload();
      await quiet('a reload does not take the focus');
      await page.goto(origin + '/agents/' + chiefName + '?session=' + s1);
      await quiet('a plain load of ?session=N does not take the focus');

      // 2. + again while that chat is empty: the SAME chat, no second chip,
      // still current, the cursor in its box (HX-Redirect to this very page).
      const ids1 = await stripIds(chats(page));
      await page.locator('#chat-input').blur();
      await openSessions(chats(page), vp.use.hasTouch);
      const reloaded = page.waitForEvent('load');
      await tap(plus);
      await reloaded;
      expect(sessionOf(page.url()), 'the empty chat is reused').toBe(s1);
      expect(await stripIds(chats(page)), 'no second chip').toEqual(ids1);
      await expect(chats(page).locator(`[data-chief-chat-row="${s1}"]`)).toHaveAttribute('aria-current', 'true');
      await expect(page.locator('#chat-input'), 'a reused chat lands in its message box too').toBeFocused();
      await noSheet(page);

      // 3. Once it has a line, + makes a NEW chat. The turn reports its tokens:
      // the header's context chip shows them when it ends, no reload.
      await expect.poll(() => page.evaluate(() => (window as any).__cgChat?.ws?.readyState ?? -1), { timeout: 15_000 }).toBe(1);
      // The chip's slot is the header's; none on the sessions bar, and no
      // memory line in the ⋯ menu.
      await expect(page.locator('header #chief-context')).toHaveCount(1);
      await expect(trigger(page, 'page').locator('[data-chief-context-slot]'), 'no readout on the sessions bar').toHaveCount(0);
      await expect(page.locator('[data-chief-memory]')).toHaveCount(0);
      const chip = page.locator('header #chief-context-chip');
      await expect(chip, 'no chip before a turn reported its tokens').toHaveCount(0);
      // A turn in the side chat that reports 362,345 tokens of context: the
      // header's chip shows it when the turn ends, no reload. This chief's
      // model has no window muster knows (a fake gateway model), so it is the
      // absolute count, never a guessed share.
      await sendOnPage(page, `side question SIDE-USAGE (${vp.name})`);
      await expect(pageLog(page)).toContainText(`GOT: side question SIDE-USAGE (${vp.name})`, { timeout: 20_000 });
      await expect(chip).toHaveCount(1, { timeout: 10_000 });
      await expect(chip).toBeVisible();
      await expect(chip.locator('[data-ctx-count]')).toHaveText('362k');
      await expect(chip).not.toHaveAttribute('data-level', /./);
      await expect(page.locator('#chief-context-detail [data-ctx-detail]')).toContainText('362,345 tokens');
      await expect(page.locator('[data-chief-memory]')).toHaveCount(0);
      await openSessions(chats(page), vp.use.hasTouch);
      await tap(plus);
      await page.waitForURL((u) => sessionOf(u.toString()) !== s1);
      const s2 = sessionOf(page.url())!;
      expect(ids1, 'a used chat is not reused').not.toContain(s2);
      await expect(chats(page).locator(`[data-chief-chat-row="${s2}"]`)).toHaveAttribute('aria-current', 'true');
      await expect(page.locator('#chat-input')).toBeFocused();
      const ids2 = await stripIds(chats(page));
      expect(ids2.slice(0, 3), 'primary, the new chat, then the used one').toEqual([primary, s2, s1]);
      await stripLayout(page, chats(page), `${vp.name} on a new chat`, page.locator('header'));
      await shot(page, `after-page-second-plus-${vp.name}.png`);

      // 4. A row switches: the transcript and the current marker move.
      await openSessions(chats(page), vp.use.hasTouch);
      await tap(chats(page).locator(`[data-chief-chat-row="${s1}"]`));
      await page.waitForURL((u) => sessionOf(u.toString()) === s1);
      await expect(pageLog(page)).toContainText(`side question SIDE-USAGE (${vp.name})`);
      await expect(chats(page).locator(`[data-chief-chat-row="${s1}"]`)).toHaveAttribute('aria-current', 'true');
      await expect(chats(page).locator('[data-chief-chat-row][aria-current="true"]')).toHaveCount(1);
      await expect(trigger(page, 'page'), 'the list shut on the pick').toHaveAttribute('aria-expanded', 'false');
      // The list open on the third chat: every row a 44px target on screen.
      await openSessions(chats(page), vp.use.hasTouch);
      await stripLayout(page, chats(page), `${vp.name} on the third chat`, page.locator('header'));
      await shot(page, `after-page-switched-${vp.name}.png`);

      // 8. The unread dot: a turn held in s1, the operator leaves for the
      // primary, the reply lands in s1 — its chip carries the dot.
      const key = 'unread' + vp.name + stamp;
      await expect.poll(() => page.evaluate(() => (window as any).__cgChat?.ws?.readyState ?? -1), { timeout: 15_000 }).toBe(1);
      await page.keyboard.press('Escape');
      await sendOnPage(page, `while you are away HOLD-ME-${key}`);
      await expect.poll(() => gate(key).entered, { timeout: 15_000 }).toBe(1);
      await openSessions(chats(page), vp.use.hasTouch);
      await tap(chats(page).locator(`[data-chief-chat-row="${primary}"]`));
      await page.waitForURL((u) => sessionOf(u.toString()) === primary);
      // (A side chat an earlier run left unread keeps its own dot: count them.)
      await expect(chats(page).locator(`[data-chief-chip="${s1}"] [data-chief-unread]`)).toHaveCount(0);
      const dotsBefore = await chats(page).locator('[data-chief-unread]').count();
      gate(key).release();
      await expect
        .poll(async () => {
          await page.reload();
          return chats(page).locator(`[data-chief-chip="${s1}"] [data-chief-unread]`).count();
        }, { timeout: 20_000, message: 'the side chat\'s chip shows an unread dot' })
        .toBe(1);
      await expect(chats(page).locator('[data-chief-unread]'), 'one more dot: that chip\'s').toHaveCount(dotsBefore + 1);
      await expect(chats(page).locator(`[data-chief-chip="${primary}"] [data-chief-unread]`), 'none on the chat you are on').toHaveCount(0);
      // The dropdown's trigger says another chat has a reply.
      await expect(trigger(page, 'page').locator('[data-chief-sessions-count]')).toHaveCount(1);

      // The instrument: a shift nobody asked for (a block above the strip,
      // no input) reads above the bar, so the zero above is a measurement.
      await settle(page);
      await page.evaluate(() => {
        const d = document.createElement('div');
        d.style.height = '160px';
        const row = document.querySelector('[data-chief-strip-row]')!;
        row.parentElement!.insertBefore(d, row);
      });
      await settle(page, 500);
      const control = await readCls(page);
      expect(control.total, 'positive control: an injected shift above the strip is measured').toBeGreaterThan(0.01);
    });

    // 5. The open chip's ⋯ by keyboard (every row has one; this drives the
    // open chat's). Red at main: no chips.
    test('the open chip\'s ⋯ menu by keyboard: archive (inline Archived), unarchive, make primary, fresh primary\'s inline confirm, Escape', async ({ page }) => {
      test.setTimeout(120_000);
      await openChiefPage(page);
      const primary = await currentId(chats(page));
      // The empty side chat the test above left (its chip is still "New chat").
      const side = (await chats(page).locator('[data-chief-chip-kind="side"]').filter({ hasText: 'New chat' }).first().getAttribute('data-chief-chip'))!;
      expect(side).toBeTruthy();
      const menuOf = (sid: string) => chats(page).locator(`[data-chief-chip="${sid}"] button[aria-haspopup="menu"]`);
      const menu = (sid: string) => page.locator(`#chief-chat-menu-${sid}`);
      // openByKeyboard: the sessions dropdown open, focus the row's ⋯, Enter, and the
      // menu is open.
      const openByKeyboard = async (sid: string) => {
        await openSessions(chats(page));
        await menuOf(sid).focus();
        await expect(menuOf(sid)).toBeFocused();
        await page.keyboard.press('Enter');
        await expect(menu(sid)).toBeVisible();
        await expect(menuOf(sid)).toHaveAttribute('aria-expanded', 'true');
      };
      // openChat: the sessions dropdown open, the archived rows shown if
      // need be, and a pick of chat sid.
      const openChat = async (sid: string) => {
        await openSessions(chats(page));
        const row = chats(page).locator(`[data-chief-chat-row="${sid}"]`);
        const tg = chats(page).locator('button[data-chief-archived]');
        if (!(await row.isVisible()) && (await tg.count())) await tg.click();
        await row.click();
        await page.waitForURL((u) => sessionOf(u.toString()) === sid);
      };
      await openChat(side);
      // Every row has its own ⋯ (the primary's included), not the open row's
      // alone.
      await openSessions(chats(page));
      await expect(chats(page).locator('[data-chief-chip]:visible button[aria-haspopup="menu"]')).toHaveCount(
        await chats(page).locator('[data-chief-chip]:visible').count());
      await expect(menuOf(primary)).toHaveCount(1);
      await page.keyboard.press('Escape');

      // Archive the open chat: you land on the primary, and it is behind
      // "Archived (n)", which expands inline.
      const toggle = chats(page).locator('button[data-chief-archived]');
      const archivedBefore = (await toggle.count()) ? Number(/\((\d+)\)/.exec((await toggle.textContent())!)![1]) : 0;
      await openByKeyboard(side);
      await page.keyboard.press('Tab');
      await expect(menu(side).getByRole('menuitem', { name: 'Make primary' })).toBeFocused();
      await page.keyboard.press('Tab');
      await expect(menu(side).getByRole('menuitem', { name: 'Archive' })).toBeFocused();
      const toPrimary = page.waitForURL((u) => sessionOf(u.toString()) === primary);
      await page.keyboard.press('Enter');
      await toPrimary;
      await expect(chats(page)).toHaveAttribute('data-chief-chat-kind', 'primary');
      await expect(toggle).toHaveText(`Archived (${archivedBefore + 1})`);
      await expect(chats(page).locator('[data-chief-archived-chip]')).toHaveCount(archivedBefore + 1);
      const archivedChip = chats(page).locator(`[data-chief-chip="${side}"]`);
      await expect(archivedChip).toHaveAttribute('data-chief-chip-kind', 'archived');
      await expect(archivedChip).toBeHidden();
      await toggle.focus();
      await page.keyboard.press('Enter');
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
      await expect(archivedChip, 'Archived expands inline').toBeVisible();
      await noSheet(page);
      await stripLayout(page, chats(page), `${vp.name} with Archived open`, page.locator('header'));
      await shot(page, `after-page-archived-open-${vp.name}.png`);

      // Unarchive it from its ⋯ (opened first): it is back among the side
      // chats, and the page stays on it.
      await openChat(side);
      await openByKeyboard(side);
      await page.keyboard.press('Tab');
      await expect(menu(side).getByRole('menuitem', { name: 'Unarchive' })).toBeFocused();
      let reloaded = page.waitForEvent('load');
      await page.keyboard.press('Enter');
      await reloaded;
      expect(sessionOf(page.url())).toBe(side);
      await expect(chats(page).locator(`[data-chief-chip="${side}"]`)).toHaveAttribute('data-chief-chip-kind', 'side');
      await expect(chats(page).locator(`[data-chief-chip="${side}"]`)).toBeVisible();

      // Make primary moves the ★ (and the chip to the front); the page stays.
      await openByKeyboard(side);
      await page.keyboard.press('Tab');
      await expect(menu(side).getByRole('menuitem', { name: 'Make primary' })).toBeFocused();
      reloaded = page.waitForEvent('load');
      await page.keyboard.press('Enter');
      await reloaded;
      await expect(chats(page).locator(`[data-chief-chip="${side}"]`)).toHaveAttribute('data-chief-chip-kind', 'primary');
      await expect(chats(page).locator(`[data-chief-chat-row="${side}"]`)).toContainText('★');
      await expect(chats(page).locator(`[data-chief-chip="${primary}"]`)).toHaveAttribute('data-chief-chip-kind', 'side');
      expect((await stripIds(chats(page)))[0], 'the primary is first').toBe(side);
      // And back (the old primary opened first: its row has the ⋯ then).
      await openChat(primary);
      await openByKeyboard(primary);
      await page.keyboard.press('Tab');
      await expect(menu(primary).getByRole('menuitem', { name: 'Make primary' })).toBeFocused();
      reloaded = page.waitForEvent('load');
      await page.keyboard.press('Enter');
      await reloaded;
      await expect(chats(page).locator(`[data-chief-chip="${primary}"]`)).toHaveAttribute('data-chief-chip-kind', 'primary');

      // Fresh primary, on the primary's ⋯, opens its confirm INSIDE the menu
      // (no native dialog): the explanation, Start fresh primary and Cancel,
      // by keyboard; Cancel closes the step and posts nothing; Escape then
      // closes the menu.
      const here = page.url();
      const asked: string[] = [];
      const onDialog = (d: { type(): string; message(): string; dismiss(): Promise<void> }) => { asked.push(d.type() + ':' + d.message()); void d.dismiss(); };
      page.on('dialog', onDialog);
      let posted = 0;
      const onRequest = (r: { method(): string; url(): string }) => { if (r.method() === 'POST' && r.url().includes('/sessions/fresh-primary')) posted++; };
      page.on('request', onRequest);
      await openByKeyboard(primary);
      await page.keyboard.press('Tab');
      await expect(menu(primary).getByRole('menuitem', { name: 'Fresh primary' })).toBeFocused();
      await page.keyboard.press('Enter');
      const go = menu(primary).getByRole('button', { name: 'Start fresh primary' });
      await expect(go).toBeVisible();
      await expect(menu(primary)).toContainText('Start a fresh primary chat? This one is archived');
      // The step takes the item's place, the focus on its send button.
      await expect(go).toBeFocused();
      await page.keyboard.press('Tab');
      await expect(menu(primary).getByRole('button', { name: 'Cancel' })).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(go).toBeHidden();
      await expect(menu(primary).getByRole('menuitem', { name: 'Fresh primary' })).toBeFocused();
      await page.waitForTimeout(300);
      expect(asked, 'no native dialog').toEqual([]);
      expect(posted, 'Cancel posts nothing').toBe(0);
      expect(page.url(), 'Cancel leaves the page where it was').toBe(here);
      page.off('dialog', onDialog);
      page.off('request', onRequest);
      await page.keyboard.press('Escape');
      await expect(menu(primary)).toBeHidden();
      await expect(menuOf(primary)).toHaveAttribute('aria-expanded', 'false');

      // Put the empty side chat away again, so a later + opens a new one.
      await openChat(side);
      await openSessions(chats(page));
      await menuOf(side).click();
      await menu(side).getByRole('menuitem', { name: 'Archive' }).click();
      await expect(chats(page).locator(`[data-chief-chip="${side}"]`)).toHaveAttribute('data-chief-chip-kind', 'archived');
    });

    // The chief PANEL: the same sessions dropdown, on the panel's own bar, every
    // answer into the panel body, the URL the grid's.
    test('the panel draws the same sessions dropdown: +, a row and archive stay in the grid', async ({ page }) => {
      test.setTimeout(90_000);
      const tap = (l: ReturnType<Page['locator']>) => (vp.use.hasTouch ? l.tap() : l.click());
      await openChief(page);
      const strip = panelChats(page);
      await expect(bar(page, 'panel')).toBeVisible();
      await expect(panel(page).locator('[data-chief-chat-bar]')).toHaveCount(0);
      const grid = page.url();
      const start = await currentId(strip);
      const primary = (await strip.locator('[data-chief-chip-kind="primary"]').getAttribute('data-chief-chip'))!;
      const before = await stripIds(strip);
      const active = panel(page).locator('[data-chief-active-session]');
      await shot(page, `after-panel-${vp.name}.png`);

      await openSessions(strip, vp.use.hasTouch);
      await tap(strip.locator('button[data-chief-side-chat]'));
      await expect(active).not.toHaveAttribute('data-chief-active-session', start);
      const p1 = (await active.getAttribute('data-chief-active-session'))!;
      expect(before, '+ in the panel opened a NEW chat').not.toContain(p1);
      await expect(strip.locator(`[data-chief-chat-row="${p1}"]`)).toHaveAttribute('aria-current', 'true');
      await expect(panel(page).locator('#chat-input'), 'the cursor is in the panel\'s message box').toBeFocused();
      expect(page.url(), 'the grid stays').toBe(grid);
      await noSheet(page, 'panel');
      await stripLayout(page, strip, `${vp.name} panel`);
      await shot(page, `after-panel-plus-${vp.name}.png`);

      // Escape on a row's ⋯ closes the MENU only: the list and the panel
      // stay open, on the same chat (the panel's Escape used to shut the whole
      // panel).
      await openSessions(strip, vp.use.hasTouch);
      const p1Menu = strip.locator(`[data-chief-chip="${p1}"] button[aria-haspopup="menu"]`);
      await expect(p1Menu).toHaveAccessibleName('Actions for New chat');
      await p1Menu.focus();
      await expect(p1Menu).toBeFocused();
      await page.keyboard.press('Enter');
      await expect(page.locator(`#chief-panel-chat-menu-${p1}`)).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(page.locator(`#chief-panel-chat-menu-${p1}`)).toBeHidden();
      await page.waitForTimeout(300);
      await expect(panel(page), 'Escape on the menu leaves the panel open').toHaveAttribute('data-chief-panel-open', '1');
      await expect(strip, 'and the list').toBeVisible();
      await expect(active).toHaveAttribute('data-chief-active-session', p1);
      await expect(panel(page).locator('#chat-form')).toBeVisible();

      // A row switches the panel's chat.
      await tap(strip.locator(`[data-chief-chat-row="${primary}"]`));
      await expect(active).toHaveAttribute('data-chief-active-session', primary);
      await expect(strip.locator(`[data-chief-chat-row="${primary}"]`)).toHaveAttribute('aria-current', 'true');
      expect(page.url()).toBe(grid);

      // On the primary, p1's row has its own ⋯ too. Back on p1, archive it
      // from its own ⋯: the panel lands on the primary, the list open again
      // on the answer, p1 behind Archived (n), which expands inline.
      await openSessions(strip, vp.use.hasTouch);
      await expect(strip.locator(`[data-chief-chip="${p1}"] button[aria-haspopup="menu"]`)).toHaveCount(1);
      await tap(strip.locator(`[data-chief-chat-row="${p1}"]`));
      await expect(active).toHaveAttribute('data-chief-active-session', p1);
      await openSessions(strip, vp.use.hasTouch);
      await tap(strip.locator(`[data-chief-chip="${p1}"] button[aria-haspopup="menu"]`));
      const m = page.locator(`#chief-panel-chat-menu-${p1}`);
      await expect(m).toBeVisible();
      await m.getByRole('menuitem', { name: 'Archive' }).click();
      await expect(strip.locator(`[data-chief-chip="${p1}"]`)).toHaveAttribute('data-chief-chip-kind', 'archived');
      await expect(active).toHaveAttribute('data-chief-active-session', primary);
      await expect(strip, 'the list is open again').toBeVisible();
      await expect(strip.locator(`[data-chief-chip="${p1}"]`)).toBeHidden();
      await tap(strip.locator('button[data-chief-archived]'));
      await expect(strip.locator(`[data-chief-chip="${p1}"]`)).toBeVisible();
      expect(page.url(), 'the grid stays').toBe(grid);
      const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
      expect(sw).toBeLessThanOrEqual(cw);
    });
  });
}

// The header's context chip on the chief page, after the page's other tests:
// it leaves a reading on the PRIMARY, and the panel's sessions trigger carries
// the panel's chip, so the panel test's tap on the trigger's centre would land
// on that chip if this ran before it.
for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`the chief page's header chip on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    // The header's context chip is the OPEN chat's: a chat with no reading
    // shows none (never the primary's), and switching chats moves the chip to
    // the chat switched to, live. Each chat's fill is its own number (no fake
    // model window is known, so the chip shows the count and its popover the
    // exact tokens). An invariant guard (green where it was written); red when
    // the chip's partial reads the primary's row for every chat.
    test('the header\'s context chip follows the chat on screen: none before its first reading, its own after', async ({ page }) => {
      test.setTimeout(120_000);
      const tap = (l: ReturnType<Page['locator']>) => (vp.use.hasTouch ? l.tap() : l.click());
      const chip = page.locator('header #chief-context-chip');
      const detail = page.locator('#chief-context-detail [data-ctx-detail]');
      const socket = () => expect.poll(() => page.evaluate(() => (window as any).__cgChat?.ws?.readyState ?? -1), { timeout: 15_000 }).toBe(1);
      const open = async (sid: string) => {
        await openSessions(chats(page), vp.use.hasTouch);
        await tap(chats(page).locator(`[data-chief-chat-row="${sid}"]`));
        await page.waitForURL((u) => sessionOf(u.toString()) === sid);
        await expect(chats(page).locator(`[data-chief-chat-row="${sid}"]`)).toHaveAttribute('aria-current', 'true');
      };
      await openChiefPage(page);
      const primary = await currentId(chats(page));
      // The primary's reading: 271,828 tokens.
      await sendOnPage(page, `primary fill CTX-FILL-271828 (${vp.name})`);
      await expect(pageLog(page)).toContainText(`GOT: primary fill CTX-FILL-271828 (${vp.name})`, { timeout: 20_000 });
      await expect(chip.locator('[data-ctx-count]')).toHaveText('272k', { timeout: 10_000 });
      await expect(detail).toContainText('271,828 tokens');

      // + opens a chat with no reading yet: NO chip — not the primary's.
      await openSessions(chats(page), vp.use.hasTouch);
      const url0 = page.url();
      // The new chat's own context answer: the chip is judged after it came.
      const answered = page.waitForResponse((r) => r.url().includes('/chat-context?') && !r.url().includes('session=' + primary + '&') && !r.url().endsWith('session=' + primary));
      await tap(chats(page).locator('button[data-chief-side-chat]'));
      await page.waitForURL((u) => u.toString() !== url0);
      const side = sessionOf(page.url())!;
      expect(side).not.toBe(primary);
      expect((await answered).url(), 'the slot asked for the open chat').toContain('session=' + side);
      await expect(page.locator('header #chief-context')).toHaveAttribute('data-chief-context-slot', side);
      await expect(chip, 'a chat with no reading shows no chip').toHaveCount(0);

      // Its own reading: 141,421 tokens.
      await socket();
      await sendOnPage(page, `side fill CTX-FILL-141421 (${vp.name})`);
      await expect(pageLog(page)).toContainText(`GOT: side fill CTX-FILL-141421 (${vp.name})`, { timeout: 20_000 });
      await expect(chip.locator('[data-ctx-count]')).toHaveText('141k', { timeout: 10_000 });
      await expect(detail).toContainText('141,421 tokens');

      // A turn of the PRIMARY while the side chat is on screen (the CLI's
      // door, which answers in the primary): its end refreshes the chip, and
      // the refresh is still the side chat's.
      const slot = page.locator('header #chief-context');
      await expect(slot).toHaveAttribute('hx-get', new RegExp(`[?&]session=${side}(&|$)`));
      const refreshed = page.waitForResponse((r) => r.url().includes('/chat-context?'), { timeout: 20_000 });
      const asked = await api('POST', `/api/agents/${chiefName}/messages`, { message: `primary again CTX-FILL-333777 (${vp.name})` });
      expect(asked.status).toBe(200);
      expect((await refreshed).url(), 'the refresh asks for the side chat').toContain('session=' + side);
      await expect(chip.locator('[data-ctx-count]')).toHaveText('141k');
      await expect(detail).toContainText('141,421 tokens');

      // A direct load of the side chat's URL, and a reload: its own.
      await page.goto(origin + '/agents/' + chiefName + '?session=' + side);
      await expect(chip.locator('[data-ctx-count]')).toHaveText('141k', { timeout: 10_000 });
      await page.reload();
      await expect(chip.locator('[data-ctx-count]')).toHaveText('141k', { timeout: 10_000 });
      await expect(detail).toContainText('141,421 tokens');

      // Back to the primary: its chip (its newest reading), then the side
      // chat's again.
      await open(primary);
      await expect(chip.locator('[data-ctx-count]')).toHaveText('334k', { timeout: 10_000 });
      await expect(detail).toContainText('333,777 tokens');
      await open(side);
      await expect(chip.locator('[data-ctx-count]')).toHaveText('141k', { timeout: 10_000 });
      await expect(detail).toContainText('141,421 tokens');
      await expect(chip).toBeVisible();
      // The browser's Back (the history the switch pushed): the primary's again.
      await page.goBack();
      await page.waitForURL((u) => sessionOf(u.toString()) === primary);
      await expect(chip.locator('[data-ctx-count]')).toHaveText('334k', { timeout: 10_000 });
      await expect(detail).toContainText('333,777 tokens');
    });
  });
}

// AN ASK THE CHIEF NAMES IS A CARD (ui/ask_mention_card.go, internal/api
// ask_mention_cards.go), at a narrow phone's width: an agent asks with options
// over the real /mcp door; the chief's reply names it as [[ask:<id>]]; the
// chat draws the ask's card — its question, who asked, its state in words, no
// raw marker — a tap on it opens the ask on the Attention view, and an option
// pressed on the card answers it ONCE through the Attention view's own route:
// the asker reads that one answer, the card says answered and offers nothing
// more, and a second post of the same route is refused.
test.describe('an ask the chief names, at 360px', () => {
  test.use({ viewport: { width: 360, height: 780 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });
  const askerName = 'e2e-ux-asker-' + stamp;
  const askerToken = 'e2e-ux-asker-token-not-a-real-one-' + stamp;

  test.beforeAll(() => {
    fix('agent', '1', askerName, askerToken);
    agentsMade.add(askerName);
  });

  async function mcp(name: string, args: Record<string, unknown>): Promise<string> {
    const r = await fetch(connectURL + '/mcp', {
      method: 'POST',
      headers: { 'X-Muster-Token': askerToken, 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream' },
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
    });
    expect(r.status, 'the /mcp door answered').toBe(200);
    const j = (await r.json()) as { result: { content: { text: string }[]; isError?: boolean } };
    expect(j.result.isError, j.result.content[0].text).toBeFalsy();
    return j.result.content[0].text;
  }
  const askWith = async (question: string, options: string[]) => (JSON.parse(await mcp('attention_ask', { question, options })) as { id: number }).id;

  // The chief's reply naming ask id, and its card.
  async function cardFor(page: Page, id: number) {
    await openChiefPage(page);
    await sendOnPage(page, `which one? ASKCARD-ME ${id}`);
    const reply = pageLog(page).locator('[data-bubble="assistant"]').filter({ hasText: 'when you can' }).last();
    await expect(reply).toBeVisible({ timeout: 20_000 });
    await expect(reply).not.toContainText('[[ask:');
    const card = reply.locator(`[data-ask-card-id="${id}"]`);
    await expect(card).toHaveCount(1);
    return card;
  }

  async function noSideScroll(page: Page) {
    const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
    expect(sw, 'the page does not scroll sideways').toBeLessThanOrEqual(cw);
  }

  test('a tap on the card opens the ask on the Attention view', async ({ page }) => {
    test.setTimeout(90_000);
    const question = `Ship the retry fix tonight? (${stamp}-open)`;
    const id = await askWith(question, ['Ship it', 'Hold']);
    const card = await cardFor(page, id);
    await expect(card).toHaveAttribute('data-ask-card', 'open');
    await expect(card.locator('[data-ask-card-title]')).toHaveText(question);
    await expect(card.locator('[data-ask-card-source]')).toContainText(askerName);
    await expect(card.locator('[data-ask-card-state]')).toHaveText('open');
    const open = card.locator('[data-ask-card-open]');
    expect((await open.boundingBox())!.height, 'the card is a 44px tap target').toBeGreaterThanOrEqual(44);
    await noSideScroll(page);
    await open.tap();
    await page.waitForURL((u) => u.pathname === `/asks/asks/${id}`);
    await expect(page.getByText(question).first()).toBeVisible();
  });

  test('a plain ask is answered once from its card, and the asker gets that one answer', async ({ page }) => {
    test.setTimeout(90_000);
    const question = `Which region for the replica? (${stamp}-answer)`;
    const id = await askWith(question, ['east', 'west']);
    const card = await cardFor(page, id);
    const east = card.locator('[data-ask-card-option]', { hasText: 'east' });
    await expect(card.locator('[data-ask-card-option]')).toHaveCount(2);
    expect((await east.boundingBox())!.height, 'an option is a 44px tap target').toBeGreaterThanOrEqual(44);
    await noSideScroll(page);
    // The card's form posts to the Attention view's own answer route.
    const formId = await card.getAttribute('data-ask-card-form-ref');
    await expect(page.locator(`form#${formId}`)).toHaveAttribute('action', `/asks/asks/${id}/answer`);

    await east.tap();
    await expect(card).toHaveAttribute('data-ask-card', 'answered');
    await expect(card.locator('[data-ask-card-state]')).toHaveText('answered');
    await expect(card.locator('[data-ask-card-option]'), 'nothing more to press').toHaveCount(0);

    // The asker gets the one answer.
    const waited = JSON.parse(await mcp('attention_wait', { id, wait_seconds: 0 })) as { status: string; answer: string };
    expect(waited).toMatchObject({ status: 'answered', answer: 'east' });
    // A second post of the same route is refused, and the answer stands.
    const again = await page.request.post(origin + `/asks/asks/${id}/answer`, {
      form: { option: 'west' },
      headers: { Origin: origin, 'HX-Request': 'true', 'X-Muster-Asks-Card': '1' },
    });
    expect(again.status(), 'a second answer is refused').toBe(409);
    const after = JSON.parse(await mcp('attention_wait', { id, wait_seconds: 0 })) as { status: string; answer: string };
    expect(after).toMatchObject({ status: 'answered', answer: 'east' });

    // Drawn again from the server: still answered, still no control.
    await page.reload();
    const redrawn = pageLog(page).locator(`[data-ask-card-id="${id}"]`).last();
    await expect(redrawn).toHaveAttribute('data-ask-card', 'answered');
    await expect(redrawn.locator('[data-ask-card-option]')).toHaveCount(0);
  });
});

// THE CHIEF'S OWN ASK, IN ITS CHAT (ui/ask_card.go): the chief asks its owner
// through attention_ask, the Asks queue's tool, and the question is drawn in
// the chief's chat under the call that raised it — answerable there, through
// the ask's own answer route — and stays in the Asks queue, where it then
// reads answered.
for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`the chief's own ask on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    test('is in its chat where it was asked, answered there, and the queue shows it answered', async ({ page }) => {
      test.setTimeout(120_000);
      const tag = `${vp.name}-${stamp}`;
      const question = `Which week should the launch be (${tag})?`;
      await openChiefPage(page);
      await sendOnPage(page, `ATTN-ASK-ME ${tag}`);
      const reply = pageLog(page).locator('[data-bubble="assistant"]').filter({ hasText: 'ATTN-ASKED' }).last();
      await expect(reply).toBeVisible({ timeout: 20_000 });
      const card = pageLog(page).locator('[data-ask-card-row] [data-ask-card-id]').filter({ hasText: question });
      await expect(card, 'the ask is drawn in the chat').toHaveAttribute('data-ask-card', 'open', { timeout: 20_000 });
      const id = Number(await card.getAttribute('data-ask-card-id'));
      // Where it was asked: at its call, before the chief's reply that followed
      // it. That is the STORED turn's drawing: while the turn runs the card
      // waits in the slot at the chat's end, below what the turn has streamed
      // (ui/turn_asks.go), and between the two it can be in neither place. So
      // the final order itself is what is waited for.
      const order = () => page.evaluate(([id]) => {
        const log = document.getElementById('chat-log');
        const c = log?.querySelector(`[data-ask-card-row="${id}"]`);
        if (!log || !c) return 'the card is not drawn';
        if (c.closest('[data-turn-asks]')) return "the card is in the slot at the chat's end";
        const said = Array.from(log.querySelectorAll('[data-bubble="assistant"]'))
          .filter((b) => (b.textContent || '').includes('ATTN-ASKED'))
          .pop();
        if (!said) return 'the reply is not drawn';
        return c.compareDocumentPosition(said) & Node.DOCUMENT_POSITION_FOLLOWING ? 'card, then reply' : 'reply, then card';
      }, [String(id)]);
      await expect.poll(order, { timeout: 20_000, message: 'the card comes before the reply that followed the call' }).toBe('card, then reply');

      const option = card.locator('[data-ask-card-option]', { hasText: 'Next week' });
      expect((await option.boundingBox())!.height, 'an option is a 44px tap target').toBeGreaterThanOrEqual(44);
      if (vp.use.hasTouch) await option.tap();
      else await option.click();
      const settled = pageLog(page).locator(`[data-ask-card-id="${id}"]`).first();
      await expect(settled).toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });
      await expect(settled.locator('[data-ask-card-answer-text]')).toHaveText('Next week');

      await page.goto(origin + '/asks?tab=done');
      await expect(page.locator(`#answered-${id}`)).toContainText('Next week');
    });

    // CHIEF: NEVER CLOSE (internal/api askerAddressedCard): a line the owner
    // types to the chief about something else is not an answer — the chief's
    // open ask stays in the queue and in its chat; answering it on its card is
    // what takes it out.
    test('a line typed to the chief leaves its ask open, in the queue and in its chat; its card answers it', async ({ page }) => {
      test.setTimeout(120_000);
      const tag = `${vp.name}-keep-${stamp}`;
      const question = `Which week should the launch be (${tag})?`;
      await openChiefPage(page);
      await sendOnPage(page, `ATTN-ASK-ME ${tag}`);
      await expect(pageLog(page).locator('[data-bubble="assistant"]').filter({ hasText: 'ATTN-ASKED' }).last()).toBeVisible({ timeout: 20_000 });
      const card = () => pageLog(page).locator('[data-ask-card-row] [data-ask-card-id]').filter({ hasText: question });
      await expect(card()).toHaveAttribute('data-ask-card', 'open', { timeout: 20_000 });
      const id = Number(await card().getAttribute('data-ask-card-id'));

      // Something unrelated, typed to the chief.
      const unrelated = `Unrelated: what is on my plate today? (${tag})`;
      await sendOnPage(page, unrelated);
      await expect(pageLog(page).locator('[data-bubble="assistant"]').filter({ hasText: `GOT: ${unrelated}` }).last()).toBeVisible({ timeout: 20_000 });

      // Read again from the server: still open in its chat, and in the queue.
      await page.reload();
      await expect(card(), 'still open in the chief\'s chat').toHaveAttribute('data-ask-card', 'open', { timeout: 20_000 });
      const queue = await page.context().newPage();
      await queue.goto(origin + '/asks');
      await expect(queue.locator(`#ask-${id}`), 'still in the Asks queue').toBeVisible();

      // Answered on its card: out of the queue.
      const option = card().locator('[data-ask-card-option]', { hasText: 'This week' });
      if (vp.use.hasTouch) await option.tap();
      else await option.click();
      await expect(pageLog(page).locator(`[data-ask-card-id="${id}"]`).first()).toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });
      await queue.reload();
      await expect(queue.locator(`#ask-${id}`), 'answered, it leaves the queue').toHaveCount(0);
      await queue.close();
    });
  });
}

// THE CHIEF'S OWN QUESTION CARD, ANSWERED IN THE CHAT (an operator report: a
// question of the chief's came up in its chat as a card they had to open, and
// they answered it on the ask page). The chief asks with ask_owner — three
// options — and in a later reply names that card ([[ask:<id>]], the ask card
// every chat draws). On the chief page and in the chief panel, at 390px and
// 1280px, as the reply lands and after a reload, the named card carries the
// options in place; a tap answers THAT ask in the chat — sent as the owner's
// next message naming the card, what the question card's own buttons send —
// so it settles in session (answered_in_session, with no answered_via: never
// the ask page's "browser" door). The card flips to answered live, the
// question card it names does too, the Asks queue drops it, and the page never
// navigates. RED at origin/main: the named card drew Open only.
const askState = (id: string) => fix('askstate', '1', id);

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`the chief's question card in its chat on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    for (const surface of ['page', 'panel'] as const) {
      for (const mode of ['live', 'after a reload', 'typed'] as const) {
        if (mode === 'typed' && surface === 'page') continue; // one free-text case per viewport
        test(`on the chief ${surface}, ${mode}: the named card is answered in place, in the chat`, async ({ page }) => {
          test.setTimeout(120_000);
          const tag = `${vp.name}-${surface}-${mode.replace(/\W+/g, '-')}-${stamp}`;
          const question = `Which build should ship (${tag})?`;
          const chat = surface === 'page' ? pageLog(page) : log(page);
          const busy = surface === 'page' ? pageWorking(page) : working(page);
          const say = (t: string) => (surface === 'page' ? sendOnPage(page, t) : send(page, t));
          if (surface === 'page') await openChiefPage(page);
          else await openChief(page);

          await say(`OWNERCARD-ME ${tag}`);
          const asked = chat.locator('[data-owner-ask]').filter({ hasText: question });
          await expect(asked).toHaveAttribute('data-owner-ask-state', 'waiting', { timeout: 20_000 });
          // A refetch landing while the turn's rows are being stored can draw
          // the call before its result (a card naming no ask yet); the next
          // one names it.
          await expect(asked, 'the question card names its stored ask').toHaveAttribute('data-owner-ask-id', /^\d+$/, { timeout: 20_000 });
          const id = (await asked.getAttribute('data-owner-ask-id')) ?? '';
          await say(`which one? ASKCARD-ME ${id}`);
          await expect(chat.locator('[data-bubble="assistant"]').filter({ hasText: 'when you can' }).last()).toBeVisible({ timeout: 20_000 });
          await expect(busy).toBeHidden({ timeout: 20_000 });
          if (mode === 'after a reload') {
            await page.reload();
            if (surface === 'panel') await openChiefPanel(page);
            else await expect.poll(() => page.evaluate(() => (window as any).__cgChat?.ws?.readyState ?? -1), { timeout: 15_000 }).toBe(1);
          }
          const card = () => chat.locator(`[data-bubble="assistant"] [data-ask-card-id="${id}"]`).last();
          await expect(card()).toHaveAttribute('data-ask-card', 'open');
          await expect(card().locator('[data-ask-card-option]'), 'the options, in place').toHaveText(['Stable', 'Beta', 'Hold it']);
          await expect(card().locator('[data-ask-card-open-link]'), 'not Open alone').toHaveCount(0);
          expect(askState(id), 'open before the tap').toBe('open||');
          // The positive control of the queue check below: in the queue now.
          const queue = await page.context().newPage();
          await queue.goto(origin + '/asks');
          await expect(queue.locator(`#ask-${id}`), 'in the Asks queue').toBeVisible();

          const url = page.url();
          const navs: string[] = [];
          page.on('framenavigated', (f) => {
            if (f === page.mainFrame()) navs.push(f.url());
          });
          const before = requests.length;
          let answer = 'Beta';
          if (mode === 'typed') {
            answer = `Ship the beta to half the fleet (${tag})`;
            await card().locator('[data-ask-card-text]').fill(answer);
            await card().locator('[data-ask-card-send]').click();
          } else {
            const beta = card().locator('[data-ask-card-option]', { hasText: 'Beta' });
            // Polled: a live refresh can redraw the card, and a box read off
            // the replaced node is null.
            await expect.poll(async () => (await beta.boundingBox())?.height ?? -1,
              { message: 'an option is a 44px tap target' }).toBeGreaterThanOrEqual(44);
            if (vp.use.hasTouch) await beta.tap();
            else await beta.click();
          }
          // Sent as the owner's next message: the chief's runtime got it as a turn.
          await expect.poll(() => requests.slice(before).some((r) => r.first === answer), { timeout: 15_000 }).toBe(true);
          await expect(card(), 'the card flips to answered').toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });
          await expect(card().locator('[data-ask-card-answer-text]')).toHaveText(answer);
          await expect(asked, 'the question card it names is answered too').toHaveAttribute('data-owner-ask-state', 'answered', { timeout: 20_000 });
          // Settled in the chat, not through the ask page's door.
          await expect.poll(() => askState(id), { timeout: 10_000 }).toBe(`answered_in_session||${answer}`);
          await queue.reload();
          await expect(queue.locator(`#ask-${id}`), 'answered, it leaves the queue').toHaveCount(0);
          await queue.close();
          expect(page.url(), 'the page never left the chat').toBe(url);
          expect(navs, 'no navigation').toEqual([]);
        });
      }
    }
  });
}

test.describe("the chief's question card answered elsewhere", () => {
  test.use({ viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false, storageState: { cookies: [], origins: [] } });

  // askAndName has the chief ask with ask_owner in the chat on screen, then
  // name the card in its reply; the card's ask id.
  async function askAndName(page: Page, tag: string): Promise<string> {
    await sendOnPage(page, `OWNERCARD-ME ${tag}`);
    const asked = pageLog(page).locator('[data-owner-ask]').filter({ hasText: `Which build should ship (${tag})?` });
    await expect(asked).toHaveAttribute('data-owner-ask-state', 'waiting', { timeout: 20_000 });
    await expect(asked).toHaveAttribute('data-owner-ask-id', /^\d+$/, { timeout: 20_000 });
    return (await asked.getAttribute('data-owner-ask-id')) ?? '';
  }
  async function nameIt(page: Page, id: string) {
    await sendOnPage(page, `which one? ASKCARD-ME ${id}`);
    await expect(pageLog(page).locator('[data-bubble="assistant"]').filter({ hasText: 'when you can' }).last()).toBeVisible({ timeout: 20_000 });
    await expect(pageWorking(page)).toBeHidden({ timeout: 20_000 });
  }
  const namedCard = (page: Page, id: string) => pageLog(page).locator(`[data-bubble="assistant"] [data-ask-card-id="${id}"]`).last();
  const deliveries = (id: string) => requests.filter((r) => r.first.includes(`your owner answered attention #${id}`)).length;

  // ACROSS CHATS: the chief asked in chat A; its card is answered from chat B.
  // B is not where it asked, so the card posts to the ask's route — no message
  // is sent in B — and muster's note of the answer is delivered ONCE, as a
  // turn in A. An invariant guard (round 1 asked for it): f14e1d6 already
  // answered a card in another chat through the route.
  test('a card asked in one chat and answered in another reaches the chief in the chat it asked in, once', async ({ page }) => {
    test.setTimeout(150_000);
    const tag = `cross-${stamp}`;
    await openChiefPage(page);
    const a = await currentId(chats(page));
    const id = await askAndName(page, tag);
    // A second chat: the dropdown's +.
    await openSessions(chats(page), false);
    const url0 = page.url();
    await chats(page).locator('button[data-chief-side-chat]').click();
    await page.waitForURL((u) => u.toString() !== url0);
    const b = sessionOf(page.url())!;
    expect(b, 'a chat other than the one it asked in').not.toBe(a);
    await expect.poll(() => page.evaluate(() => (window as any).__cgChat?.ws?.readyState ?? -1), { timeout: 15_000 }).toBe(1);
    await nameIt(page, id);
    const card = () => namedCard(page, id);
    await expect(card().locator('[data-ask-card-option]')).toHaveText(['Stable', 'Beta', 'Hold it']);
    const before = requests.length;
    await card().locator('[data-ask-card-option]', { hasText: 'Beta' }).click();
    await expect(card(), 'the card flips to answered').toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });
    await expect.poll(() => askState(id), { timeout: 10_000 }).toBe('answered|browser|Beta');
    // Delivered once, as a turn in A.
    await expect.poll(() => deliveries(id), { timeout: 45_000 }).toBe(1);
    await page.waitForTimeout(8_000); // a second delivery would have landed by now (the sweep's grace is 6 s)
    expect(deliveries(id), 'delivered exactly once').toBe(1);
    expect(requests.slice(before).some((r) => r.first === 'Beta'), 'no message was sent for it').toBe(false);
    await expect(pageLog(page).locator('[data-bubble="user"]').filter({ hasText: /^\s*Beta\s*$/ }), 'nothing was said in B').toHaveCount(0);
    await expect(pageLog(page)).not.toContainText(`DELIVERED-${id}`);
    await page.goto(`${origin}/agents/${chiefName}?session=${a}`);
    await expect(pageLog(page), 'the note landed in A').toContainText(`DELIVERED-${id}`, { timeout: 20_000 });
  });

  // answerOnRoute answers ask id as the ask page does, away from this chat.
  async function answerOnRoute(page: Page, id: string, option: string) {
    const r = await page.request.post(`${origin}/asks/asks/${id}/answer`, {
      form: { option },
      headers: { Origin: origin, 'HX-Request': 'true', 'X-Muster-Asks-Card': '1' },
    });
    expect(r.status(), 'answered on its route').toBeLessThan(300);
  }

  // LIVE: answered elsewhere, the named card on screen flips to answered by
  // itself (#1343's live card: the queue's change re-reads it) — no reload, no
  // tap, the page never leaves the chat. The control the stale test below
  // blocks on purpose.
  test('a card answered elsewhere flips to answered live', async ({ page }) => {
    test.setTimeout(120_000);
    const tag = `live-${stamp}`;
    await openChiefPage(page);
    const id = await askAndName(page, tag);
    await nameIt(page, id);
    await expect(namedCard(page, id)).toHaveAttribute('data-ask-card', 'open');
    const url = page.url();
    await answerOnRoute(page, id, 'Stable');
    await expect(namedCard(page, id), 'the card flips live').toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });
    await expect(namedCard(page, id).locator('[data-ask-card-answer-text]')).toHaveText('Stable');
    await expect(namedCard(page, id).locator('[data-ask-card-option]'), 'nothing more to press').toHaveCount(0);
    expect(page.url(), 'no reload, no navigation').toBe(url);
  });

  // A STALE CARD SENDS NOTHING: the card on screen is open, but the ask was
  // answered meanwhile and the page heard no change. A tap then sends no
  // message and starts no turn: the card is redrawn as it stands and says so.
  // RED at f14e1d6: the tap sent its answer as a new turn.
  //
  // 🔴 DETERMINISTIC, NO SLEEPS. The page's two live paths that would flip the
  // card before the tap are blocked from just before the answer:
  //   - the cards' live read (askCardJS, GET /ui/ask-cards): every read is
  //     swallowed until the option is clicked — including one a change heard
  //     BEFORE the block had already scheduled (its 300 ms debounce), the race
  //     an earlier version of this test lost on CI. The swallowed reads are
  //     fetched from the server first, so the test waits until one of them
  //     WOULD have flipped the card (the page heard the answer, provably),
  //     not for a time;
  //   - the chat log's refetch (GET …/chat-log, which draws the card from the
  //     server), answered 204 — htmx's "nothing new": no swap — to the end.
  // The tap's own re-read is let through: a capturing click listener marks
  // the tap before the chat's handler fetches.
  //
  // 🔴 THE BLOCK HOLDS ONLY ONCE NOTHING LET THROUGH BEFORE IT IS STILL IN
  // FLIGHT. Each route decides at request time, so a chat-log refetch (or a
  // live read) let through just before the block can still be at the server
  // when the answer is posted: its response then draws the card answered, the
  // page's live reads stop asking about it (they read only OPEN cards), and
  // wouldFlip stays 0 — this test's flake on CI. So the block is set FIRST
  // (no new request gets through), then every request let through is waited
  // out to its last byte, and only then is the answer posted: whatever the
  // page draws from them was rendered while the ask was still open.
  test('a tap on a card whose ask is no longer open sends nothing', async ({ page }) => {
    test.setTimeout(120_000);
    const tag = `stale-${stamp}`;
    let id = '';
    let block = false;
    let wouldFlip = 0; // swallowed live reads that would have drawn the card answered
    // The chat-log refetches and live reads let through whose response has
    // not fully arrived (see above).
    const letThrough = new Set<Request>();
    const settled = (r: Request) => letThrough.delete(r);
    page.on('requestfinished', settled);
    page.on('requestfailed', settled);
    await page.route(`**/ui/agents/${chiefName}/chat-log**`, (route) => {
      if (block) return route.fulfill({ status: 204 });
      letThrough.add(route.request());
      return route.continue();
    });
    await page.route('**/ui/ask-cards?**', async (route) => {
      if (!block || (await page.evaluate(() => !!(window as any).__staleTapped).catch(() => false))) {
        letThrough.add(route.request());
        return route.continue();
      }
      const real = await route.fetch();
      if ((await real.text()).includes(`data-ask-card="answered" data-ask-card-id="${id}"`)) wouldFlip++;
      return route.fulfill({ status: 200, contentType: 'text/html', body: '' });
    });
    // Every frame the chat's socket sends, to show the tap sent none.
    const frames: string[] = [];
    page.on('websocket', (ws) => ws.on('framesent', (f) => frames.push(String(f.payload))));
    await openChiefPage(page);
    id = await askAndName(page, tag);
    await nameIt(page, id);
    await expect(namedCard(page, id)).toHaveAttribute('data-ask-card', 'open');
    await page.evaluate(() => {
      document.addEventListener('click', (e) => {
        if ((e.target as Element | null)?.closest?.('[data-ask-card-option]')) (window as any).__staleTapped = true;
      }, true);
    });

    block = true;
    await expect
      .poll(() => letThrough.size, { timeout: 20_000, message: 'every refetch and live read let through before the block has fully arrived' })
      .toBe(0);
    await answerOnRoute(page, id, 'Stable');
    await expect.poll(() => wouldFlip, { timeout: 20_000, message: 'the page heard the answer: a live read would have flipped the card' }).toBeGreaterThan(0);
    await expect(namedCard(page, id), 'the card on screen is stale').toHaveAttribute('data-ask-card', 'open');
    expect(askState(id), 'answered elsewhere').toBe('answered|browser|Stable');

    const before = requests.length;
    const sentBefore = frames.length;
    await namedCard(page, id).locator('[data-ask-card-option]', { hasText: 'Beta' }).click();
    await expect(namedCard(page, id).locator('[data-ask-card-error]')).toHaveText('This question is no longer open, so nothing was sent.');
    await expect(namedCard(page, id)).toHaveAttribute('data-ask-card', 'answered');
    // The sentence is drawn on the branch that sends nothing: whatever the
    // tap was going to send, it has been decided by now.
    expect(frames.slice(sentBefore).filter((f) => f.includes('Beta')), 'no message went over the socket').toEqual([]);
    expect(requests.slice(before).some((q) => q.first === 'Beta'), 'no turn was started').toBe(false);
    expect(askState(id), 'the answer stands').toBe('answered|browser|Stable');
  });
});
