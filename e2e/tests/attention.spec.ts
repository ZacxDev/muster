import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import type { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { attentionConnectPort, attentionMirrorMCPPort, attentionPort, binDir, dsn, repoRoot, versionTerm } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { writeFileAtomic } from '../lib/atomic';
import { revealBox } from '../lib/composer';
import { withMCPSession } from '../lib/localmcp';

// THE ATTENTION QUEUE, the operator's click path, every hop real:
//
//   an agent asks over the real /mcp door (attention_ask, with options) and
//   blocks in attention_wait → the shell's Attention badge counts it beside a
//   mirrored Claude Code window that is waiting at a prompt (a real
//   muster-mirror over the tunnel, -tags e2emirror) → /attention lists both →
//   the operator taps an option → the agent's wait returns that answer, the
//   item leaves the list and the badge drops. A second ask raised while the
//   page is open appears without a reload (the queue's SSE event), and Dismiss
//   withdraws it.
//
//   The waiting window shows WHAT it waits on — its pending tool call and the
//   last thing Claude said, read by the real muster-mirror from the session's
//   transcript (mirror.Pending) — and the queue is newest first. A message the
//   operator sends into a session that asked answers its ask in the session:
//   the item leaves the open queue live and the session's wait returns it.
//
// A password-mode server: the operator (user 1) owns the agent and the host.

const origin = `http://localhost:${attentionPort}`;
const connectURL = `http://127.0.0.1:${attentionConnectPort}`;
const stamp = Date.now().toString(36);
const host = 'e2e-attn-' + stamp;
const sid = 'aaaaaaaa-' + stamp;
const agentName = 'e2e-attn-agent-' + stamp;
const agentToken = 'e2e-attn-agent-token-not-a-real-one-' + stamp;
const mirrorBin = path.join(binDir, 'muster-mirror-e2e');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'attention-'));
const tr = path.join(dir, sid + '.jsonl');
// A second Claude Code session in the SAME window's other pane (a split).
const splitSid = 'bbbbbbbb-' + stamp;
const trSplit = path.join(dir, splitSid + '.jsonl');
// The fake host's tmux server (internal/cmd/host/e2emirror.go's E2ETmuxSocket),
// as $TMUX names it inside one of its panes.
const fakeTMUX = '/tmp/muster-e2e-fake-tmux/default,1,0';
const mcpSecretFile = path.join(dir, 'mcp-secret');
const localMCP = `http://127.0.0.1:${attentionMirrorMCPPort}/mcp`;
let server: Running | undefined;
let mirrorProc: ChildProcess | undefined;
let mirrorLog = '';
let agentMade = false;

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(240_000);
  execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionTerm, attentionPort, {
    MUSTER_MIRROR: '1',
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x3d).toString('base64'),
    MUSTER_CONNECT_PORT: String(attentionConnectPort),
    MUSTER_AGENT_CONNECT_URL: connectURL,
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
  });
  fix('agent', '1', agentName, agentToken);
  agentMade = true;
  const token = execFileSync(serverBinary(versionTerm), ['mirror', 'token', 'create', host], { env: { ...process.env, DATABASE_URL: dsn } })
    .toString()
    .trim();
  expect(token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
  // The session's transcript: a prompt, Claude's words, and a tool call it is
  // waiting on the person to allow (no result yet) — what the host reads as
  // the window's pending action.
  fs.writeFileSync(
    tr,
    [
      { type: 'user', message: { role: 'user', content: 'deploying the importer' } },
      { type: 'assistant', message: { role: 'assistant', content: [{ type: 'text', text: 'Tests pass.\n\nPublishing   the importer now.' }] } },
      {
        type: 'assistant',
        message: { role: 'assistant', content: [{ type: 'tool_use', id: 'toolu_e2e_pub', name: 'Bash', input: { command: 'npm publish --tag next\nnpm dist-tag ls' } }] },
      },
    ]
      .map((r) => JSON.stringify(r))
      .join('\n') + '\n',
  );
  // Claude Code waiting on the person, as its sessions file says it.
  writeFileAtomic(tr + '.status', JSON.stringify({ status: 'waiting', statusUpdatedAt: Date.now() - 30_000 }));
  const windows = path.join(dir, 'windows');
  fs.writeFileSync(trSplit, JSON.stringify({ type: 'user', message: { role: 'user', content: 'in the split' } }) + '\n');
  writeFileAtomic(windows, `work|@1|0|1|claude|${Math.floor(Date.now() / 1000) - 60}|${tr}|${trSplit}\n`);
  mirrorProc = spawn(mirrorBin, [], {
    env: {
      ...process.env,
      MUSTER_MIRROR_URL: origin,
      MUSTER_MIRROR_ALLOW_HTTP: '1',
      MUSTER_MIRROR_TOKEN: token,
      MUSTER_MIRROR_HOST: host,
      MUSTER_MIRROR_INTERACTIVE: '1',
      MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
      // The host's loopback MCP endpoint for its own Claude Code sessions.
      MUSTER_MIRROR_MCP_LISTEN: `127.0.0.1:${attentionMirrorMCPPort}`,
      MUSTER_MIRROR_MCP_SECRET_FILE: mcpSecretFile,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  mirrorProc.stdout?.on('data', (d) => (mirrorLog += d));
  mirrorProc.stderr?.on('data', (d) => (mirrorLog += d));
});

test.afterAll(async () => {
  try {
    if (agentMade) fix('cleanup', '1', agentName);
  } finally {
    if (mirrorProc && mirrorProc.exitCode === null) {
      const done = new Promise((r) => mirrorProc!.once('exit', r));
      mirrorProc.kill('SIGTERM');
      await done;
    }
    await server?.stop();
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

async function mcpCall(name: string, args: Record<string, unknown>): Promise<{ text: string; isError: boolean }> {
  const r = await fetch(connectURL + '/mcp', {
    method: 'POST',
    headers: { 'X-Muster-Token': agentToken, 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
  });
  expect(r.status, 'the /mcp door answered').toBe(200);
  const j = (await r.json()) as { result?: { content: { text: string }[]; isError?: boolean }; error?: unknown };
  expect(j.error, JSON.stringify(j.error)).toBeUndefined();
  return { text: j.result!.content[0].text, isError: !!j.result!.isError };
}

// clearOf: the two elements' boxes are at least gap px apart (the space
// between their rectangles, on whichever axis separates them), each a 44px
// target where it is a button.
async function clearOf(a: ReturnType<Page['locator']>, b: ReturnType<Page['locator']>, gap: number) {
  const ra = (await a.boundingBox())!;
  const rb = (await b.boundingBox())!;
  const dx = Math.max(rb.x - (ra.x + ra.width), ra.x - (rb.x + rb.width), 0);
  const dy = Math.max(rb.y - (ra.y + ra.height), ra.y - (rb.y + rb.height), 0);
  expect(Math.max(dx, dy), `the chevron and the Dismiss button are ${Math.max(dx, dy)}px apart`).toBeGreaterThanOrEqual(gap);
  expect(rb.height, 'Dismiss is a 44px target').toBeGreaterThanOrEqual(44);
  expect(rb.width, 'Dismiss is a 44px target').toBeGreaterThanOrEqual(44);
}

async function ask(question: string, options: string[]): Promise<number> {
  const { text, isError } = await mcpCall('attention_ask', { question, options });
  expect(isError, text).toBe(false);
  const id = (JSON.parse(text) as { id: number }).id;
  expect(id).toBeGreaterThan(0);
  return id;
}

test('an agent asks over MCP, the operator answers in the Attention view, and the waiting agent gets the answer', async ({ page }) => {
  test.setTimeout(180_000);
  await signIn(page, origin);

  const id = await ask('Deploy the importer to production now?', ['deploy now', 'wait until Monday']);
  // The agent blocks on the answer — a real long poll through the connect door.
  const waited = mcpCall('attention_wait', { id, wait_seconds: 120 });

  // The shell's badge counts the ask and the waiting window (the host's
  // status reaches muster on its own schedule, so poll).
  // The badge refreshes on its triggers only — never by re-triggering itself
  // (a fragment with its own `load` trigger once polled every ~25ms).
  let badgeFetches = 0;
  page.on('request', (r) => {
    if (new URL(r.url()).pathname === '/attention/badge') badgeFetches++;
  });
  await page.goto(origin + '/tasks');
  const badge = page.locator('#attention-badge');
  await expect(badge, mirrorLog).toHaveAttribute('data-count', '2', { timeout: 30_000 });
  const settled = badgeFetches;
  await page.waitForTimeout(1500); // a bounded observation window: a loop would add ~60 here
  expect(badgeFetches - settled, 'badge requests while nothing changed').toBeLessThanOrEqual(1);

  // The queue is called "Asks" (operator decision "Rename to Asks"), at the
  // same /attention, so every existing /attention#<key> link still lands. In
  // the sidebar it is a tab, Asks, whose "All asks" link is the page
  // (internal/ui/nav_tabs.go). This server serves no plugins and no ask log,
  // so there is no Drafts tab and no Log tab: the page's tabs are Open and
  // Answered — read inside the page, since the sidebar's own tabs are tabs too.
  await expect(page.locator('#sidebar-tabs-tab-asks')).toContainText('Asks');
  await expect(page.locator('#sidebar-attention')).toContainText('All asks');
  await expect(page.locator('#sidebar-attention')).toHaveAttribute('href', '/attention');
  await page.goto(origin + '/attention');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Asks');
  await expect(page).toHaveTitle('Asks · muster');
  await expect(page.locator('main').getByRole('tab'), 'no plugins, no ask log: Open and Done only').toHaveText(['Open', 'Done']);
  const askItem = page.locator(`#ask-${id}`);
  await expect(askItem).toBeVisible();
  await expect(askItem.locator('[data-attention-text]')).toHaveText('Deploy the importer to production now?');
  // The card's sender line: its push's own title (internal/api ask_headline.go).
  await expect(askItem.locator('[data-ask-sender]')).toHaveText(`${agentName} asks`);
  const session = page.locator('[data-attention-item][data-kind="session"]');
  await expect(session).toHaveCount(1);
  await expect(session.locator('[data-attention-source]')).toContainText(host);
  // What it waits on — not a generic line: the pending command (its first
  // line only) and Claude's last words, whitespace-collapsed.
  await expect(session.locator('[data-attention-text]')).toHaveText('Bash: npm publish --tag next');
  await expect(session.locator('[data-attention-detail]')).toHaveText('Tests pass. Publishing the importer now.');
  // Newest first: the ask (just now) above the window (waiting since 30 s ago).
  await expect(page.locator('[data-attention-item]').first()).toHaveAttribute('id', `ask-${id}`);
  await expect(page.locator('[data-attention-item]').nth(1)).toHaveAttribute('data-kind', 'session');
  // The waiting window's card (the card feed): its one line is what it waits
  // on, and its footer's View in session is the way to its rendered view.
  const open = session.locator('a[data-asks-view-session]');
  await expect(open).toHaveAttribute('href', /^\/mirror\/view\?host=e2e-attn-/);
  await expect(open).toHaveText('View in session');
  await expect(session.getByText('Open the session')).toHaveCount(0);
  // The flat page: no intro, no "Back to muster"; a card that is not a
  // question its kind badge (a question, the default card, none), the
  // heading the open count.
  await expect(page.getByText('Everything waiting on you')).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Back to muster' })).toHaveCount(0);
  await expect(askItem.locator('[data-asks-badge]')).toHaveCount(0);
  await expect(session.locator('[data-asks-badge]')).toHaveText('Waiting');
  await expect(page.locator('[data-asks-open-count]')).toHaveText('2 open');
  // The answer box is on the card, under its options, a 44px target.
  const box = askItem.locator('textarea');
  await expect(box).toBeVisible();
  expect((await box.boundingBox())!.height, 'a 44px target').toBeGreaterThanOrEqual(44);
  // Dismiss is a small icon button, named for a screen reader, in the card's
  // footer — never in its head, beside the expand chevron (Round 0 of #620).
  const dismissBtn = askItem.getByRole('button', { name: 'Dismiss without answering' });
  await expect(dismissBtn).toHaveAttribute('title', 'Dismiss without answering');
  // Measured against the card's TOP ROW (its head — the link to its page —
  // and the chevron, a button of its own beside it): a card with nothing more
  // to show draws no chevron (data-asks-nomore), so the row, which is always
  // drawn, is what Dismiss must stay clear of. Dismiss is never in it.
  const topRow = askItem.locator(':scope > [data-asks-top]');
  await expect(topRow.locator(':scope > [data-asks-card-link]')).toHaveCount(1);
  await expect(topRow.locator(':scope > button[data-asks-toggle]')).toHaveCount(1);
  await expect(topRow.locator('[data-attention-dismiss]')).toHaveCount(0);
  await clearOf(topRow, dismissBtn, 16);

  // The operator taps an option chip: that is the answer.
  await Promise.all([page.waitForURL(origin + '/attention'), askItem.getByRole('button', { name: 'wait until Monday' }).click()]);
  const answer = await waited;
  expect(JSON.parse(answer.text)).toMatchObject({ id, status: 'answered', answer: 'wait until Monday' });
  // The card settles in place (internal/api asks_done.go).
  await expect(page.locator(`#ask-${id}`)).toHaveAttribute('data-asks-settled', '');
  await expect(page.locator('[data-attention-item][data-kind="session"]')).toHaveCount(1);

  // A second ask while the page is open arrives live, without a reload.
  const id2 = await ask('Rotate the staging key too?', []);
  const second = page.locator(`#ask-${id2}`);
  await expect(second).toBeVisible({ timeout: 15_000 });
  await expect(second.locator('[data-attention-option]')).toHaveCount(0);
  // Free text, then Dismiss on a third: both leave the list.
  await second.locator('textarea').fill('yes, rotate it');
  await Promise.all([page.waitForURL(origin + '/attention'), second.getByRole('button', { name: 'Answer', exact: true }).click()]);
  // The page is already on /attention, so waitForURL can settle before the
  // answer's post lands: poll for it, as for the dismiss below.
  await expect
    .poll(async () => JSON.parse((await mcpCall('attention_wait', { id: id2, wait_seconds: 0 })).text), { timeout: 15_000 })
    .toMatchObject({ status: 'answered', answer: 'yes, rotate it' });
  const id3 = await ask('Ignore me?', []);
  await page.reload();
  await page.locator(`#ask-${id3}`).getByRole('button', { name: 'Dismiss without answering' }).click();
  // Dismiss is sent at once (the card's htmx post).
  await expect
    .poll(async () => JSON.parse((await mcpCall('attention_wait', { id: id3, wait_seconds: 0 })).text).status, { timeout: 15_000 })
    .toBe('cancelled');
  await expect(page.locator('[data-attention-item][data-kind="ask"]')).toHaveCount(0);

  // The waiting window's View in session opens its session.
  await Promise.all([page.waitForURL(/\/mirror\/view\?host=e2e-attn-/), page.locator('[data-attention-item][data-kind="session"] a[data-asks-view-session]').tap()]);

  // The badge is back to the waiting window alone.
  await page.goto(origin + '/tasks');
  await expect(page.locator('#attention-badge')).toHaveAttribute('data-count', '1', { timeout: 15_000 });
});

// THE MIRRORED SESSION'S half: a Claude Code session in the mirrored window
// calls its host's LOOPBACK MCP endpoint (muster-mirror -mcp-listen) with the
// host's local secret and its tmux pane (what ${TMUX_PANE} expands to in the
// MCP config); the host forwards it to muster's /mirror/mcp with the host's
// mirror token and the pane's Claude session id. The ask shows on /attention
// as that window's, and the operator's answer reaches the session's wait.
// It initializes an MCP session first, as Claude Code does (withMCPSession).
async function localCall(name: string, args: Record<string, unknown>, headers: Record<string, string> = {}): Promise<Response> {
  return fetch(localMCP, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(await withMCPSession(localMCP, headers)) },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
  });
}

test('a mirrored Claude Code session asks through its host and gets the operator\'s answer', async ({ page }) => {
  test.setTimeout(120_000);
  const secret = fs.readFileSync(mcpSecretFile, 'utf8').trim();
  expect((fs.statSync(mcpSecretFile).mode & 0o777).toString(8), 'the secret file is private').toBe('600');
  const pane = '%e2e-work-@1';
  const auth = { Authorization: 'Bearer ' + secret, 'X-Muster-Pane': pane, 'X-Muster-Tmux': fakeTMUX };
  // Without the secret the endpoint refuses, and nothing is asked. A pane of
  // another tmux server sees a healthy server with no tools (multi-tenant
  // phase 2): its call is a JSON-RPC error, HTTP 200, and nothing is asked.
  expect((await localCall('attention_ask', { question: 'no secret?' }, { 'X-Muster-Pane': pane, 'X-Muster-Tmux': fakeTMUX })).status).toBe(401);
  const outsider = await localCall('attention_ask', { question: 'other server?' }, { ...auth, 'X-Muster-Tmux': '/tmp/tmux-1/other,9,0' });
  expect(outsider.status).toBe(200);
  expect(((await outsider.json()) as { error?: { code: number } }).error?.code).toBe(-32602);
  // A chief tool is not on this surface.
  const chief = (await (await localCall('attention_list', {}, auth)).json()) as { error?: { code: number } };
  expect(chief.error?.code).toBe(-32602);
  // A session that has no Claude session to show yet — Claude Code connecting
  // as it starts — still connects: initialize and tools/list reach muster. Its
  // CALL is a tool error naming the pane, not a failed connection.
  const fresh = { ...auth, 'X-Muster-Pane': '%e2e-not-claude-yet' };
  const init = await fetch(localMCP, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...fresh },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2025-06-18' } }),
  });
  expect(init.status).toBe(200);
  expect(((await init.json()) as { result: { instructions: string } }).result.instructions).toContain('attention_ask');
  const unbound = (await (await localCall('attention_ask', { question: 'too early?' }, fresh)).json()) as {
    result: { isError: boolean; content: { text: string }[] };
  };
  expect(unbound.result.isError).toBe(true);
  expect(unbound.result.content[0].text).toContain('no Claude Code session runs in pane');

  const asked = (await (await localCall('attention_ask', { question: 'Merge the schema change?', options: ['merge', 'hold'] }, auth)).json()) as {
    result: { content: { text: string }[] };
  };
  const id = (JSON.parse(asked.result.content[0].text) as { id: number }).id;
  expect(id).toBeGreaterThan(0);

  await signIn(page, origin);
  await page.goto(origin + '/attention');
  const item = page.locator(`#ask-${id}`);
  await expect(item.locator('[data-attention-text]')).toHaveText('Merge the schema change?');
  await expect(item.locator('[data-attention-source]')).toContainText('on ' + host);
  // The other tmux server's call was never forwarded: no item carries its text.
  await expect(page.locator('[data-attention-text]', { hasText: 'other server?' })).toHaveCount(0);
  const waited = localCall('attention_wait', { id, wait_seconds: 60 }, auth).then((r) => r.json());
  await Promise.all([page.waitForURL(origin + '/attention'), item.getByRole('button', { name: 'hold' }).click()]);
  const got = (await waited) as { result: { content: { text: string }[] } };
  expect(JSON.parse(got.result.content[0].text)).toMatchObject({ id, status: 'answered', answer: 'hold' });

  // The session in the window's OTHER pane asks too: it is this host's own.
  const split = (await (await localCall('attention_ask', { question: 'From the split pane?' }, { ...auth, 'X-Muster-Pane': pane + '-split' })).json()) as {
    result: { content: { text: string }[] };
  };
  const splitId = (JSON.parse(split.result.content[0].text) as { id: number }).id;
  expect(splitId).toBeGreaterThan(0);
  await page.reload();
  await expect(page.locator(`#ask-${splitId} [data-attention-source]`)).toContainText('on ' + host);
});

// ANSWERED IN THE SESSION: the mirrored session asks and waits; the operator,
// with the queue open, writes to that session from its rendered view instead
// of answering in the queue. The ask leaves the open queue without a reload,
// and the session's wait returns answered_in_session with the message.
test('a message sent to the asking session answers its ask, live', async ({ page }) => {
  test.setTimeout(120_000);
  const secret = fs.readFileSync(mcpSecretFile, 'utf8').trim();
  const auth = { Authorization: 'Bearer ' + secret, 'X-Muster-Pane': '%e2e-work-@1', 'X-Muster-Tmux': fakeTMUX };
  const asked = (await (await localCall('attention_ask', { question: 'Tag the release latest too?' }, auth)).json()) as {
    result: { content: { text: string }[] };
  };
  const id = (JSON.parse(asked.result.content[0].text) as { id: number }).id;
  expect(id).toBeGreaterThan(0);
  const waited = localCall('attention_wait', { id, wait_seconds: 90 }, auth).then((r) => r.json());

  await signIn(page, origin);
  await page.goto(origin + '/attention');
  const item = page.locator(`#ask-${id}`);
  await expect(item.locator('[data-attention-text]')).toHaveText('Tag the release latest too?');
  // Newest first: this ask heads the list.
  await expect(page.locator('[data-attention-item]').first()).toHaveAttribute('id', `ask-${id}`);

  // The operator answers in the session: its rendered view, in another tab.
  // 🔴 The session is BUSY while it asks — a turn is running attention_wait —
  // as a real one is. A window WAITING on the person (a permission prompt, a
  // question) takes no Send at all: Enter there would answer the prompt (the
  // Claude prompt guard), so the fixture's waiting status is lifted first and
  // put back for the session check below.
  writeFileAtomic(tr + '.status', JSON.stringify({ status: 'busy', statusUpdatedAt: Date.now() }));
  await expect(page.locator('[data-attention-item][data-kind="session"]'), 'muster saw it busy').toHaveCount(0, { timeout: 15_000 });
  const view = await page.context().newPage();
  await view.goto(origin + `/mirror/view?host=${encodeURIComponent(host)}&session=work&window=%401`);
  await expect(view.locator('#mv-input'), mirrorLog).toBeEnabled({ timeout: 20_000 });
  // Collapsed on a touch screen behind "Type a message" (lib/composer.ts).
  await revealBox(view);
  await view.locator('#mv-input').fill('only next for now');
  await view.locator('#mv-send').click();
  await expect(view.locator('#mv-input')).toHaveValue('');

  // The queue tab, untouched: the ask leaves it live.
  await expect(item).toHaveCount(0, { timeout: 15_000 });
  const got = (await waited) as { result: { content: { text: string }[] } };
  expect(JSON.parse(got.result.content[0].text)).toMatchObject({ id, status: 'answered_in_session', answer: 'only next for now' });
  await view.close();

  // A waiting SESSION clears itself the same way, through its status: when
  // Claude Code stops waiting, the host's next report (its refresh, ~5 s)
  // takes the item out of the open queue — measured, not assumed.
  const session = page.locator('[data-attention-item][data-kind="session"]');
  writeFileAtomic(tr + '.status', JSON.stringify({ status: 'waiting', statusUpdatedAt: Date.now() - 30_000 }));
  await expect(session).toHaveCount(1, { timeout: 15_000 });
  writeFileAtomic(tr + '.status', JSON.stringify({ status: 'busy', statusUpdatedAt: Date.now() }));
  const flipped = Date.now();
  await expect(session).toHaveCount(0, { timeout: 15_000 });
  const took = Date.now() - flipped;
  console.log(`attention: a session that stopped waiting left the open queue in ${took} ms`);
  expect(took, 'the waiting window left within one host refresh and the queue nudge').toBeLessThan(12_000);
});

// A QUEUED message answers the ask too — when it is queued (a session blocked
// on the answer is busy, and a queued message waits for idle). The queue row
// says so, and cancelling it warns that the answer cannot be un-sent.
test('a queued message answers the ask, and its Cancel says the answer stays', async ({ page }) => {
  test.setTimeout(120_000);
  const secret = fs.readFileSync(mcpSecretFile, 'utf8').trim();
  const auth = { Authorization: 'Bearer ' + secret, 'X-Muster-Pane': '%e2e-work-@1', 'X-Muster-Tmux': fakeTMUX };
  const asked = (await (await localCall('attention_ask', { question: 'Bump the minor version?' }, auth)).json()) as {
    result: { content: { text: string }[] };
  };
  const id = (JSON.parse(asked.result.content[0].text) as { id: number }).id;
  const waited = localCall('attention_wait', { id, wait_seconds: 90 }, auth).then((r) => r.json());

  await signIn(page, origin);
  await page.goto(origin + `/mirror/view?host=${encodeURIComponent(host)}&session=work&window=%401`);
  await expect(page.locator('#mv-input'), mirrorLog).toBeEnabled({ timeout: 20_000 });
  await revealBox(page);
  await page.locator('#mv-input').fill('yes, a minor bump');
  await page.locator('#mv-send-more').click();
  await page.locator('#mv-queue-send').click();
  await expect(page.locator('#mv-note')).toHaveText('Queued.');

  const got = (await waited) as { result: { content: { text: string }[] } };
  expect(JSON.parse(got.result.content[0].text)).toMatchObject({ id, status: 'answered_in_session', answer: 'yes, a minor bump' });
  const row = page.locator('#mv-queue [data-queue-id]', { hasText: 'yes, a minor bump' });
  await expect(row.locator('[data-queue-answered]')).toHaveText(/^Already answered .+'s question\.$/, { timeout: 20_000 });
  // Cancel is in the row's ⋯ menu.
  await row.getByRole('button', { name: 'More actions for this queued message' }).click();
  await row.getByRole('menuitem', { name: 'Cancel this queued message' }).click();
  await expect(page.locator('#mv-note')).toHaveText(/^Cancelled — but this message had already answered .+'s question, and that answer was delivered: it can't be un-sent\.$/);
  await expect(row, 'cancelled: it leaves the list').toHaveCount(0);
});

// clearOpenAsks dismisses every ask open in the queue (the spec shares it: an
// earlier test may leave one open), so a count below is exact.
async function clearOpenAsks(page: Page) {
  const html = await (await page.request.get(origin + '/attention')).text();
  for (const m of html.matchAll(/<li id="ask-(\d+)"/g)) {
    const r = await page.request.post(origin + `/attention/asks/${m[1]}/cancel`, { headers: { Origin: origin }, maxRedirects: 0 });
    expect([303, 409], `dismissing ask ${m[1]}`).toContain(r.status());
  }
  expect(await (await page.request.get(origin + '/attention')).text(), 'no ask left open').not.toMatch(/<li id="ask-\d+"/);
}

// THE ASKING SESSION'S VIEW COUNTS ITS ASKS (attention_asker.go): a mirrored
// session's rendered view draws no asks block — its header counts the
// session's open asks, live — so the conversation and the composer keep the
// room they have with none waiting. The count's tap opens the Asks page
// filtered to that session: exactly its asks, not the agent's open one (two
// sessions, two counts). There the operator answers by an option and by free
// text, and the session's wait returns each answer.
// 🔴 RED at origin/main: the view drew the asks block above the composer, and
// its header had no count.
for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use(vp.use);
    test('a mirrored session\'s asks are a count in its view\'s header that opens Asks filtered to them', async ({ page }) => {
      test.setTimeout(120_000);
      // The host writes its local secret once it is up (a fresh worker may run
      // this test first).
      await expect.poll(() => fs.existsSync(mcpSecretFile), { timeout: 30_000 }).toBe(true);
      const secret = fs.readFileSync(mcpSecretFile, 'utf8').trim();
      const auth = { Authorization: 'Bearer ' + secret, 'X-Muster-Pane': '%e2e-work-@1', 'X-Muster-Tmux': fakeTMUX };
      const askLocal = async (question: string, options: string[] = []) => {
        const r = (await (await localCall('attention_ask', { question, options }, auth)).json()) as { result: { content: { text: string }[] } };
        return (JSON.parse(r.result.content[0].text) as { id: number }).id;
      };

      await signIn(page, origin);
      await clearOpenAsks(page);
      const view = origin + `/mirror/view?host=${encodeURIComponent(host)}&session=work&window=%401`;
      await page.goto(view);
      await expect(page.locator('#mv-input'), mirrorLog).toBeEnabled({ timeout: 20_000 });
      const count = page.locator('header [data-asker-asks-link]');
      await expect(count, 'none open: no count').toHaveCount(0);
      const layout = async () => {
        const c = (await page.locator('#mv-compose').boundingBox())!;
        const l = (await page.locator('#mv-log').boundingBox())!;
        return { composeY: c.y, composeH: c.height, logY: l.y, logH: l.height };
      };
      const none = await layout();

      // Two asks from this session and one from the agent, arriving live.
      const id = await askLocal(`Merge on the ${vp.name}?`, ['merge', 'hold']);
      const agentAsk = await ask(`The agent's own question on the ${vp.name}?`, ['yes', 'no']);
      await expect(count).toHaveAttribute('data-count', '1', { timeout: 15_000 });
      const id2 = await askLocal(`And the changelog on the ${vp.name}?`);
      await expect(count).toHaveAttribute('data-count', '2', { timeout: 15_000 });
      await expect(count).toHaveAccessibleName('Open the 2 questions waiting on your answer');
      expect((await count.boundingBox())!.height, 'a 44px target').toBeGreaterThanOrEqual(44);

      // No block: nothing of the asks between the conversation and the
      // composer, and both keep the room they had with none waiting.
      await expect(page.locator('#asker-asks, #asker-asks-chip, [data-asker-asks-hide]'), 'no asks block').toHaveCount(0);
      await expect(page.locator(`#ask-${id}, #ask-${id2}`), 'no ask card on the view').toHaveCount(0);
      const now = await layout();
      for (const k of ['composeY', 'composeH', 'logY', 'logH'] as const) {
        expect.soft(Math.abs(now[k] - none[k]), `${k} is ${now[k]}, ${none[k]} with none waiting`).toBeLessThanOrEqual(1);
      }
      const size = page.viewportSize()!;
      expect(now.composeY + now.composeH, 'the composer is on screen').toBeLessThanOrEqual(size.height + 1);

      // The tap: the Asks page, filtered to this session — its two asks, not the agent's.
      await Promise.all([
        page.waitForURL((u) => u.pathname === '/attention' && u.searchParams.get('from') === `window:${host}:@1:work`),
        vp.use.hasTouch ? count.tap() : count.click(),
      ]);
      await expect(page.locator('[data-testid="asks-filter"]')).toBeVisible();
      const listed = page.locator('#attention-items [data-attention-item]');
      await expect(listed).toHaveCount(2);
      await expect(page.locator(`#attention-items #ask-${id}`)).toHaveCount(1);
      await expect(page.locator(`#attention-items #ask-${id2}`)).toHaveCount(1);
      await expect(page.locator(`#ask-${agentAsk}`), 'not the agent\'s ask').toHaveCount(0);
      await expect(page.locator('[data-asks-open-count]')).toHaveText('2 open');

      // Answer by an option, from the filtered page: the session's wait gets it, the card settles in place.
      const item = page.locator(`#attention-items #ask-${id}`);
      const waited = localCall('attention_wait', { id, wait_seconds: 60 }, auth).then((r) => r.json());
      await item.getByRole('button', { name: 'hold', exact: true }).click();
      const got = (await waited) as { result: { content: { text: string }[] } };
      expect(JSON.parse(got.result.content[0].text)).toMatchObject({ id, status: 'answered', answer: 'hold' });
      await expect(page.locator(`#ask-${id}`)).toHaveAttribute('data-asks-settled', '', { timeout: 15_000 });

      // Free text on the second: it settles too.
      const second = page.locator(`#attention-items #ask-${id2}`);
      await second.locator('textarea[name="answer"]').fill('yes, add it');
      await second.getByRole('button', { name: 'Answer', exact: true }).click();
      await expect(page.locator(`#ask-${id2}`)).toHaveAttribute('data-asks-settled', '', { timeout: 15_000 });
      const w2 = (await (await localCall('attention_wait', { id: id2, wait_seconds: 0 }, auth)).json()) as { result: { content: { text: string }[] } };
      expect(JSON.parse(w2.result.content[0].text)).toMatchObject({ status: 'answered', answer: 'yes, add it' });

      // Back on the view, nothing of this session's is open: no count.
      await page.goto(view);
      await expect(page.locator('#mv-input'), mirrorLog).toBeEnabled({ timeout: 20_000 });
      await expect(count).toHaveCount(0);
      await clearOpenAsks(page);
    });
  });
}

