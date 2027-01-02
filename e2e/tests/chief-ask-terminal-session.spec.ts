import http from 'node:http';
import crypto from 'node:crypto';
import { Locator, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { createFakeRuntime } from '../lib/fakeruntime';
import { signIn } from '../lib/signin';
import { chiefAskTermConnectPort, chiefAskTermFakePort, chiefAskTermPort, versionTerm } from '../lib/env';
import { mkchat } from '../lib/mirrorhost';
import { startServer, Running } from '../lib/server';
import { openSessions, sessionsTab } from '../lib/chief-sessions';

// THE OPERATOR'S REPORT, as it happened:
//
//   "in the Chief chat, in my most recent session, it tried to ask me a
//    question, but the question UI didn't work properly in the rendered view.
//    Then, when I went to the terminal view, it wasn't there. It was looking at
//    the wrong session within Chief."
//
// The chief had several chats; the newest was an OPENCODE session (an
// OpenRouter model). Its ask_owner call reached muster spelled the opencode way,
// `muster_ask_owner`, with an EMPTY result — so the chat drew a plain tool row,
// no buttons. And the Terminal took no session at all: it attached the chief
// pod's ORIGINAL CLI, a different conversation.
//
// Here: a chief with two chats; the NEWER one is picked in the sessions dropdown; it
// asks the real question's shape; the owner answers it in the Rendered view
// (the answer must reach THAT chat's runtime, by its own session header); then
// the Terminal is opened from the ⋯ menu and must be the same chat — an
// opencode chat attaches ITS lane's TUI (`oc-<lane>`, which muster first asks
// ccd to start), a claude-code chat ITS lane (the e2e fake terminal prints the
// lane the attach command named), never the pod's original CLI
// ("lane=primary"). And a turn typed into an opencode chat's TUI reaches its
// Rendered view, marked as typed in the Terminal.
//
// ⚠ WHAT IS PLAYED: ccd. A fake runtime answers the chief's turns on the two
// paths muster routes them to (/v1/responses for a claude-code lane, carrying
// X-Muster-CC-Session; /v1/opencode/responses for an opencode one, carrying
// X-Muster-OC-Session) in ccd's own wire format (internal/podagent
// WriteResponseUsage: the tool call is a native_tool_call item). The chief's pod is a
// fixture row; the terminal is the e2eterm build's fake.

const origin = `http://localhost:${chiefAskTermPort}`;
const stamp = Date.now().toString(36);
const chief = 'e2e-ask-term-chief-' + stamp;
const OC_MODEL = 'deepseek/deepseek-v4.1-flash';

let server: Running | undefined;
let runtime: http.Server | undefined;

// What the runtime was asked: the path, the session header, the body.
type Req = { path: string; session: string; body: string };
const requests: Req[] = [];
// The opencode Terminal's two ccd routes: each open (session and model
// headers), each read of the turns typed in a TUI (session), and the turns
// the played TUI holds, by session key.
const terminalOpens: { session: string; model: string }[] = [];
const turnReads: string[] = [];
type TypedTurn = { id: string; text: string; done: boolean; parts: { kind: string; text: string }[] };
const typedTurns = new Map<string, TypedTurn[]>();

// The real question's shape (attention ask 1212's call, private details
// replaced): four options, each with a description.
const OPTIONS = [
  { label: 'Fix the relay', description: "Check the relay's sign-in so two asks can be filed again." },
  { label: 'Decide the backfill', description: 'Pick the path for the backfill PR.' },
  { label: 'Approve the profile', description: 'Green-light the five-line profile in the open PR.' },
  { label: 'Answer the officer question', description: 'Tell the session whether that server runs officers.' },
];
const QUESTION = 'Six things are waiting on you. Which do you want to clear first?';

const sse = (type: string, data: Record<string, unknown>) => `event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`;

// reply answers one turn as ccd does: tool items first (native_tool_call,
// never in response.completed's output), then the text.
function reply(res: http.ServerResponse, id: string, text: string, tool?: { name: string; args: unknown }) {
  res.setHeader('Content-Type', 'text/event-stream');
  res.write(sse('response.created', { response: { id: 'resp_' + id, object: 'response', status: 'in_progress', output: [] } }));
  if (tool) {
    res.write(
      sse('response.output_item.done', {
        output_index: 1,
        // The live row: status completed, NO output (ccd's ocTurnOutcome passes none).
        item: { type: 'native_tool_call', id: 'ntc_call_' + id, call_id: 'call_' + id, name: tool.name, arguments: JSON.stringify(tool.args), status: 'completed' },
      }),
    );
  }
  const msg = { type: 'message', id: `msg_${id}_0`, role: 'assistant', status: 'completed', content: [{ type: 'output_text', text }] };
  res.write(sse('response.output_text.delta', { item_id: msg.id, output_index: 0, content_index: 0, delta: text }));
  res.end(sse('response.completed', { response: { id: 'resp_' + id, object: 'response', status: 'completed', output: [msg] } }));
}

test.beforeAll(async () => {
  test.setTimeout(180_000);
  runtime = createFakeRuntime((req, res) => {
    let body = '';
    req.on('data', (d) => (body += d));
    req.on('end', () => {
      const url = req.url || '';
      // The OpenRouter catalogue the opencode session's model is checked against.
      if (req.method === 'GET' && url === '/models') {
        res.setHeader('Content-Type', 'application/json');
        return res.end(JSON.stringify({ data: [{ id: OC_MODEL, name: 'DeepSeek V4.1 Flash', context_length: 128000, pricing: { prompt: '0.00000015', completion: '0.0000006' } }] }));
      }
      if (req.method === 'POST' && url === '/v1/opencode/terminal') {
        const session = String(req.headers['x-muster-oc-session'] ?? '');
        terminalOpens.push({ session, model: String(req.headers['x-muster-oc-model'] ?? '') });
        res.setHeader('Content-Type', 'application/json');
        return res.end(JSON.stringify({ version: 1, tmux: 'oc-' + lane(session), started: true }));
      }
      if (req.method === 'GET' && url.startsWith('/v1/opencode/turns')) {
        const session = String(req.headers['x-muster-oc-session'] ?? '');
        turnReads.push(session);
        const after = new URL(url, 'http://x').searchParams.get('after') ?? '';
        const turns = (typedTurns.get(session) ?? []).filter((t) => t.id > after);
        res.setHeader('Content-Type', 'application/json');
        return res.end(JSON.stringify({ version: 1, lane: true, running: false, turns }));
      }
      const oc = url.endsWith('/v1/opencode/responses');
      if (req.method !== 'POST' || !(oc || url.endsWith('/v1/responses'))) {
        res.statusCode = 404;
        return res.end();
      }
      const session = String(req.headers[oc ? 'x-muster-oc-session' : 'x-muster-cc-session'] ?? '');
      requests.push({ path: oc ? 'opencode' : 'claude', session, body });
      const id = String(requests.length);
      const ask = /ASK-ME-(\w+)/.exec(body);
      if (ask) {
        // muster's tool, as THIS runtime spells it: opencode's <server>_<tool>,
        // Claude Code's mcp__<server>__<tool>.
        const name = oc ? 'muster_ask_owner' : 'mcp__muster__ask_owner';
        return reply(res, id, "I've put the choice on your screen — pick one and I'll take it from there.", { name, args: { question: QUESTION, options: OPTIONS } });
      }
      const picked = OPTIONS.find((o) => body.includes(o.label));
      reply(res, id, picked ? 'ON IT: ' + picked.label : 'ok');
    });
  });
  await new Promise<void>((r) => runtime!.listen(chiefAskTermFakePort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, chiefAskTermPort, {
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    // The agent gateway (chief-ux.spec.ts's wiring): without it no turn is sent.
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_KINDS: 'gateway,claude-code',
    MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
    MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
    MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-ask-term',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x71).toString('base64'),
    MUSTER_CONNECT_PORT: String(chiefAskTermConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${chiefAskTermConnectPort}`,
    MUSTER_CHIEF_SESSION_RUNTIMES: 'claude-code,opencode',
    MUSTER_CHIEF_SESSIONS_OPENROUTER: '1',
    MUSTER_CHIEF_SESSIONS_OPENROUTER_KEY: 'sk-or-v1-FAKE-e2e-ask-term-sessions-key',
    MUSTER_E2E_OPENROUTER_MODELS: `http://127.0.0.1:${chiefAskTermFakePort}/models`,
    MUSTER_E2E_AGENT_ENDPOINT: `http://127.0.0.1:${chiefAskTermFakePort}`,
  });
  mkchat(chief, null);
  mkchat(chief, [{ title: 'the original', hoursAgo: 2, messages: [{ role: 'user', content: 'hello chief' }] }], {
    MUSTER_E2E_DISPLAY_NAME: 'chief',
    MUSTER_E2E_THREADS: '1',
    MUSTER_E2E_KIND: 'claude-code',
    MUSTER_E2E_CC_ACCOUNT: 'alpha',
    // Its turns' gateway credential is derived from it (no token: no turn).
    MUSTER_E2E_HOOKS_TOKEN: 'e2e-ask-term-hooks-token-not-a-real-one-' + stamp,
  });
});

test.afterAll(async () => {
  try {
    mkchat(chief, null);
  } finally {
    await server?.stop();
    await new Promise<void>((r) => (runtime ? runtime.close(() => r()) : r()));
  }
});

test.afterEach(async ({ page }, info) => {
  if (info.status === info.expectedStatus) return;
  console.log('runtime requests:', JSON.stringify(requests.slice(-6).map((r) => ({ ...r, body: r.body.slice(0, 300) })), null, 1));
  console.log('chat log:', (await page.locator('#chat-log').innerText({ timeout: 2000 }).catch(() => '(none)')).slice(-1500));
  console.log('server log (tail):', (server?.log() ?? '').split('\n').slice(-40).join('\n'));
});

// chips is the chief's chats as the panel lists them: [id, kind].
async function chips(page: Page): Promise<{ ids: string[]; primary: string; create: string }> {
  const html = await (await page.request.get(origin + '/ui/chief/panel')).text();
  const ids = [...html.matchAll(/<li data-chief-chip="(\d+)"/g)].map((m) => m[1]);
  const primary = /data-chief-chip="(\d+)" data-chief-chip-kind="primary"/.exec(html)?.[1] ?? '';
  const create = /hx-post="(\/agents\/\d+\/sessions)\/side\?surface=chief-panel"/.exec(html)?.[1] ?? '';
  return { ids, primary, create };
}

// newChat starts a chat of the chief's on runtime/model (the sessions dropdown's
// "+ New session" form's POST) and returns its id: the one chat not there before.
async function newChat(page: Page, runtime: string, model: string): Promise<string> {
  const before = await chips(page);
  expect(before.create, 'the panel names the session-create route').not.toBe('');
  const r = await page.request.post(origin + before.create, { form: { runtime, model }, headers: { Origin: origin }, maxRedirects: 0 });
  expect(r.status(), await r.text()).toBeLessThan(400);
  const after = await chips(page);
  const made = after.ids.filter((id) => !before.ids.includes(id));
  expect(made, 'one new chat').toHaveLength(1);
  return made[0];
}

const lane = (key: string) => crypto.createHash('sha256').update('ccd-lane:' + key).digest('hex').slice(0, 12);

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });
    const tap = (l: Locator) => (vp.use.hasTouch ? l.tap() : l.click());

    // pickAndAsk opens the chief page on the primary, picks chat `id` in the
    // sessions dropdown, has it ask the question, and returns its card and the
    // session header the asking turn carried.
    async function pickAndAsk(page: Page, primary: string, id: string, key: string) {
      await page.goto(`${origin}/agents/${chief}?session=${primary}`);
      const tab = sessionsTab(page, 'page');
      await openSessions(tab, vp.use.hasTouch);
      await tap(tab.locator(`[data-chief-chat-row="${id}"]`));
      await page.waitForURL((u) => u.searchParams.get('session') === id);
      const n = requests.length;
      const input = page.locator('#chat-input');
      await input.fill(`Fleet report ASK-ME-${key}`);
      // Send, the way each device does: a phone's Enter is a new line.
      await tap(page.locator('#chat-send'));
      await expect.poll(() => requests.length, { timeout: 20_000 }).toBeGreaterThan(n);
      const asked = requests[requests.length - 1];
      const card = page.locator('#chat-log [data-owner-ask]').last();
      await expect(card, 'the question is drawn as a card').toHaveAttribute('data-owner-ask-state', 'waiting', { timeout: 20_000 });
      await expect(card.locator('[data-owner-ask-pick]')).toHaveCount(OPTIONS.length);
      await expect(card).toContainText(OPTIONS[1].description);
      // The ask is not ALSO a plain tool row.
      await expect(page.locator('#chat-log [data-tool-row]').filter({ hasText: 'Asked you a question' })).toHaveCount(0);
      return { card, asked };
    }

    // answer taps an option and checks it reached the chat that asked.
    async function answer(page: Page, card: Locator, asked: Req) {
      const n = requests.length;
      await tap(card.locator(`[data-owner-ask-pick="${OPTIONS[0].label}"]`));
      await expect.poll(() => requests.slice(n).find((r) => r.body.includes(OPTIONS[0].label)), { timeout: 20_000 }).toBeTruthy();
      const got = requests.slice(n).find((r) => r.body.includes(OPTIONS[0].label))!;
      expect(got.path, 'the answer went to the runtime of the chat that asked').toBe(asked.path);
      expect(got.session, 'the answer is a turn of the chat that asked').toBe(asked.session);
      await expect(card).toHaveAttribute('data-owner-ask-state', 'answered');
      await expect(card.locator('[data-owner-ask-answer]')).toContainText(OPTIONS[0].label);
      await expect(page.locator('#chat-log')).toContainText('ON IT: ' + OPTIONS[0].label, { timeout: 20_000 });
    }

    // openTerminal opens the Terminal from the ⋯ menu (the view swap's frame)
    // and returns the frame; its link names the chat on screen.
    async function openTerminal(page: Page, id: string) {
      await tap(page.locator('#agent-actions-open'));
      const term = page.locator('#agent-actions #view-terminal');
      await expect(term).toHaveAttribute('href', `/agents/${chief}/terminal?session=${id}`);
      await tap(term);
      await page.waitForURL((u) => u.pathname === `/agents/${chief}/terminal` && u.searchParams.get('session') === id);
      return page.frameLocator('iframe[data-muster-view]');
    }

    test('an opencode chat\'s question is answered in the Rendered view, its Terminal is that chat\'s TUI, and what is typed there reaches the chat', async ({ page }) => {
      test.setTimeout(120_000);
      await signIn(page, origin);
      const { primary } = await chips(page);
      const id = await newChat(page, 'opencode', OC_MODEL);
      expect(id).not.toBe(primary);
      const { card, asked } = await pickAndAsk(page, primary, id, 'oc' + vp.name);
      expect(asked.path, 'the opencode chat\'s turn went to the opencode path').toBe('opencode');
      expect(asked.session).not.toBe('');
      await answer(page, card, asked);

      // The played TUI holds a turn the operator typed into it.
      const typed = `TYPED-IN-THE-TUI-${vp.name}-${stamp}`;
      const answered = `ANSWERED-IN-THE-TUI-${vp.name}-${stamp}`;
      typedTurns.set(asked.session, [{ id: 'msg_e2e_' + vp.name, text: typed, done: true, parts: [{ kind: 'text', text: answered }] }]);

      const opens = terminalOpens.length;
      const sock = page.waitForEvent('websocket', (w) => new URL(w.url()).pathname === `/agents/${chief}/terminal/ws`);
      const frame = await openTerminal(page, id);
      expect(new URL((await sock).url()).searchParams.get('session'), 'the terminal socket names the chat').toBe(id);
      const rows = frame.locator('#term .xterm-rows');
      await expect(rows).toContainText('FAKE-TUI', { timeout: 15_000 });
      // THE CHAT'S OWN TUI (ccd's oc-<lane>), started for it first — never the
      // pod's original CLI, never a claude lane.
      await expect(rows).toContainText('lane=oc-' + lane(asked.session));
      await expect(rows).not.toContainText('lane=primary');
      const open = terminalOpens.slice(opens).find((o) => o.session === asked.session);
      expect(open, 'muster asked ccd to start THIS chat\'s TUI before attaching').toBeTruthy();
      expect(open!.model).toContain(OC_MODEL);
      await expect(frame.locator('#term[data-unavailable]')).toHaveCount(0);
      await expect(frame.locator('#view-rendered')).toHaveAttribute('href', `/agents/${chief}?session=${id}`);

      // While it is open, the turns typed in it are read...
      await expect.poll(() => turnReads.filter((s) => s === asked.session).length, { timeout: 20_000 }).toBeGreaterThan(0);
      // ...and the Rendered view shows them, the user line marked as typed in
      // the Terminal.
      await page.goto(`${origin}/agents/${chief}?session=${id}`);
      const log = page.locator('#chat-log');
      await expect(log).toContainText(typed, { timeout: 20_000 });
      await expect(log).toContainText(answered);
      const marked = log.locator('[data-typed-in-terminal]');
      await expect(marked).toHaveCount(1);
      await expect(marked).toContainText('Typed in the Terminal');
    });

    test('a claude-code chat\'s question is answered in the Rendered view, and its Terminal attaches that chat\'s CLI', async ({ page }) => {
      test.setTimeout(120_000);
      await signIn(page, origin);
      const { primary } = await chips(page);
      const id = await newChat(page, 'claude-code', 'haiku');
      expect(id).not.toBe(primary);
      const { card, asked } = await pickAndAsk(page, primary, id, 'cc' + vp.name);
      expect(asked.path).toBe('claude');
      expect(asked.session, 'the claude-code chat\'s turn named its session').not.toBe('');
      await answer(page, card, asked);

      // The socket names the chat itself (the page's data-session): never a
      // bare socket the server must guess for.
      const sock = page.waitForEvent('websocket', (w) => new URL(w.url()).pathname === `/agents/${chief}/terminal/ws`);
      const frame = await openTerminal(page, id);
      expect(new URL((await sock).url()).searchParams.get('session'), 'the terminal socket names the chat').toBe(id);
      const rows = frame.locator('#term .xterm-rows');
      await expect(rows).toContainText('FAKE-TUI', { timeout: 15_000 });
      // The lane of THE CHAT THAT ASKED (ccd's cc-<lane>), never the original CLI.
      await expect(rows).toContainText('lane=' + lane(asked.session));
      await expect(rows).not.toContainText('lane=primary');
      await expect(frame.locator('#view-rendered')).toHaveAttribute('href', `/agents/${chief}?session=${id}`);
    });
  });
}
