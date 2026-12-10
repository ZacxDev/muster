import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { binDir, dsn, repoRoot, sessionAsksInlineMirrorMCPPort, sessionAsksInlinePort, versionTerm } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { writeFileAtomic } from '../lib/atomic';
import { withMCPSession } from '../lib/localmcp';
import { clsInit, readCls } from '../lib/cls';

// A SESSION'S ASK IN ITS OWN CHAT (ui/ask_card.go, internal/api ask_cards.go;
// docs/attention.md "Asks in the chat"), the operator's click path, every
// muster hop real:
//
//   a Claude Code session in a mirrored window asks through its host's
//   loopback MCP endpoint (attention_ask); the CLI records the call and its
//   result in the transcript → the window's Rendered view draws the ask's card
//   under the call, in the conversation, while it also waits in the Asks
//   queue → the operator answers it THERE (an option, or words of their own)
//   and the queue shows it answered; one answered in the queue flips the
//   chat's card live.
//
// ⚠ WHAT IS PLAYED: tmux and Claude Code (the e2emirror build reads the window
// list from a file this spec writes; the spec appends the CLI's records of the
// call to the transcript, as the CLI would). The ask, the card, its answer
// route, the queue and the event stream are muster's own.

const origin = `http://localhost:${sessionAsksInlinePort}`;
const stamp = Date.now().toString(36);
const host = 'e2e-inline-' + stamp;
const sid = 'dddddddd-' + stamp;
const mirrorBin = path.join(binDir, 'muster-mirror-e2e');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'asks-inline-'));
const tr = path.join(dir, sid + '.jsonl');
const fakeTMUX = '/tmp/muster-e2e-fake-tmux/default,1,0';
const mcpSecretFile = path.join(dir, 'mcp-secret');
const localMCP = `http://127.0.0.1:${sessionAsksInlineMirrorMCPPort}/mcp`;
const pane = '%e2e-work-@1';
let server: Running | undefined;
let mirrorProc: ChildProcess | undefined;
let mirrorLog = '';

const rec = (o: object) => JSON.stringify(o) + '\n';

test.beforeAll(async () => {
  test.setTimeout(240_000);
  execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionTerm, sessionAsksInlinePort, {
    MUSTER_MIRROR: '1',
    MUSTER_FOCUS_INTERVAL: '0',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
  });
  const token = execFileSync(serverBinary(versionTerm), ['mirror', 'token', 'create', host], { env: { ...process.env, DATABASE_URL: dsn } })
    .toString()
    .trim();
  expect(token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
  fs.writeFileSync(tr, rec({ type: 'user', message: { role: 'user', content: 'tidy the release notes' } }));
  writeFileAtomic(tr + '.status', JSON.stringify({ status: 'busy', statusUpdatedAt: Date.now() }));
  const windows = path.join(dir, 'windows');
  writeFileAtomic(windows, `work|@1|0|1|claude|${Math.floor(Date.now() / 1000) - 60}|${tr}\n`);
  mirrorProc = spawn(mirrorBin, [], {
    env: {
      ...process.env,
      MUSTER_MIRROR_URL: origin,
      MUSTER_MIRROR_ALLOW_HTTP: '1',
      MUSTER_MIRROR_TOKEN: token,
      MUSTER_MIRROR_HOST: host,
      MUSTER_MIRROR_INTERACTIVE: '1',
      MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
      MUSTER_MIRROR_E2E_REFRESH: '250ms',
      MUSTER_MIRROR_MCP_LISTEN: `127.0.0.1:${sessionAsksInlineMirrorMCPPort}`,
      MUSTER_MIRROR_MCP_SECRET_FILE: mcpSecretFile,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  mirrorProc.stdout?.on('data', (d) => (mirrorLog += d));
  mirrorProc.stderr?.on('data', (d) => (mirrorLog += d));
});

test.afterAll(async () => {
  if (mirrorProc && mirrorProc.exitCode === null) {
    const done = new Promise((r) => mirrorProc!.once('exit', r));
    mirrorProc.kill('SIGTERM');
    await done;
  }
  await server?.stop();
  fs.rmSync(dir, { recursive: true, force: true });
});

// ask is the session's attention_ask through its host's loopback endpoint,
// then the CLI's records of the call — the call, its result (the tool's own
// text) and the session's next words — appended to the transcript. The ask's id.
async function ask(question: string, options: string[], next: string): Promise<number> {
  await expect.poll(() => fs.existsSync(mcpSecretFile), { message: 'the host wrote its MCP secret', timeout: 20_000 }).toBe(true);
  const secret = fs.readFileSync(mcpSecretFile, 'utf8').trim();
  const auth = { Authorization: 'Bearer ' + secret, 'X-Muster-Pane': pane, 'X-Muster-Tmux': fakeTMUX };
  const args = options.length ? { question, options } : { question };
  let text = '';
  await expect
    .poll(
      async () => {
        const r = await fetch(localMCP, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', ...(await withMCPSession(localMCP, auth)) },
          body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'attention_ask', arguments: args } }),
        });
        const j = (await r.json()) as { result?: { isError?: boolean; content: { text: string }[] } };
        if (!j.result || j.result.isError) return '';
        text = j.result.content[0].text;
        return text;
      },
      { message: `the session's attention_ask was taken (host log:\n${mirrorLog})`, timeout: 30_000 },
    )
    .not.toBe('');
  const id = (JSON.parse(text) as { id: number }).id;
  const call = 'toolu_inline_' + id;
  fs.appendFileSync(
    tr,
    rec({ type: 'assistant', message: { content: [{ type: 'tool_use', id: call, name: 'mcp__muster__attention_ask', input: args }] } }) +
      rec({ type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: call, content: [{ type: 'text', text }] }] } }) +
      rec({ type: 'assistant', message: { content: [{ type: 'text', text: next }] } }),
  );
  return id;
}

async function openView(page: Page) {
  await signIn(page, origin);
  await page.goto(origin + `/mirror/view?host=${encodeURIComponent(host)}&session=work&window=%401`);
  await expect(page.locator('#mv-status'), `the rendered view is live (log:\n${mirrorLog})`).toHaveText('Live', { timeout: 20_000 });
}

// card is ask id's card in the conversation.
const card = (page: Page, id: number) => page.locator(`#mv-log [data-ask-card-id="${id}"]`);

// placedAfterItsCall: the card sits after the bubble before the call and
// before the session's next words — in the conversation, where it was asked.
async function placedAfterItsCall(page: Page, id: number, before: string, next: string) {
  const order = await page.evaluate(
    ([id, before, next]) => {
      const log = document.getElementById('mv-log')!;
      const c = log.querySelector(`[data-ask-card-id="${id}"]`);
      const bubbles = Array.from(log.querySelectorAll('[data-bubble]'));
      const b = bubbles.find((x) => (x.textContent || '').includes(before as string));
      const n = bubbles.find((x) => (x.textContent || '').includes(next as string));
      if (!c || !b || !n) return 'missing: ' + [!!c, !!b, !!n].join(',');
      const after = !!(b.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING);
      const beforeNext = !!(c.compareDocumentPosition(n) & Node.DOCUMENT_POSITION_FOLLOWING);
      return after && beforeNext ? 'ok' : `after=${after} beforeNext=${beforeNext}`;
    },
    [String(id), before, next],
  );
  expect(order, 'the card is where it was asked').toBe('ok');
}

for (const vp of [
  { name: 'phone', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop', use: { viewport: { width: 1440, height: 900 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(`on a ${vp.name}`, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    test('an ask the session raised shows in its chat, an option answers it there, and the Asks queue shows it answered', async ({ page }) => {
      test.setTimeout(120_000);
      const question = `Publish the release notes now (${vp.name}-${stamp})?`;
      const lead = `Checking the notes first (${vp.name}-opt).`;
      const next = `Asked; I will wait for you (${vp.name}-opt).`;
      fs.appendFileSync(tr, rec({ type: 'assistant', message: { content: [{ type: 'text', text: lead }] } }));
      const id = await ask(question, ['Publish now', 'Hold them'], next);
      await openView(page);
      const c = card(page, id);
      await expect(c, `the ask's card is in the chat (log:\n${mirrorLog})`).toHaveAttribute('data-ask-card', 'open', { timeout: 20_000 });
      await expect(c.locator('[data-ask-card-title]')).toHaveText(question);
      await placedAfterItsCall(page, id, lead, next);
      // Still in the Asks queue, waiting.
      const queue = await page.context().newPage();
      await queue.goto(origin + '/attention');
      await expect(queue.locator(`#ask-${id} [data-attention-text]`)).toHaveText(question);
      await queue.close();

      const publish = c.locator('[data-ask-card-option]', { hasText: 'Publish now' });
      expect((await publish.boundingBox())!.height, 'an option is a 44px tap target').toBeGreaterThanOrEqual(44);
      if (vp.use.hasTouch) await publish.tap();
      else await publish.click();
      await expect(card(page, id)).toHaveAttribute('data-ask-card', 'answered');
      await expect(card(page, id).locator('[data-ask-card-answer-text]')).toHaveText('Publish now');
      await expect(card(page, id).locator('[data-ask-card-option]'), 'nothing more to press').toHaveCount(0);

      // The Asks queue: no longer open; its Done tab lists it answered.
      await page.goto(origin + '/attention');
      await expect(page.locator(`#ask-${id}`)).toHaveCount(0);
      await page.getByRole('tab', { name: 'Done', exact: true }).click();
      await expect(page.locator(`#answered-${id}`)).toContainText('Publish now');
    });

    test('an ask answered in the Asks queue flips its card in the chat, live', async ({ page }) => {
      test.setTimeout(120_000);
      const question = `Rename the changelog section (${vp.name}-${stamp})?`;
      const id = await ask(question, ['Rename it', 'Leave it'], `Asked about the section (${vp.name}).`);
      await openView(page);
      const c = card(page, id);
      await expect(c).toHaveAttribute('data-ask-card', 'open', { timeout: 20_000 });
      const queue = await page.context().newPage();
      await queue.goto(origin + '/attention');
      const item = queue.locator(`#ask-${id}`);
      await expect(item.locator('[data-attention-text]')).toHaveText(question);
      await item.getByRole('button', { name: 'Leave it' }).click();
      await expect(queue.locator(`#ask-${id}`)).toHaveAttribute('data-asks-settled', '');
      // No reload: the chat's card hears the queue change and reads answered.
      await expect(c, 'the chat card flips live').toHaveAttribute('data-ask-card', 'answered', { timeout: 20_000 });
      await expect(c.locator('[data-ask-card-answer-text]')).toHaveText('Leave it');
      await queue.close();
    });

    test('an answer in words of one\'s own is sent from the card', async ({ page }) => {
      test.setTimeout(120_000);
      const question = `What should the release be called (${vp.name}-${stamp})?`;
      const words = `Spring cleaning, ${vp.name}`;
      const id = await ask(question, [], `Asked for a name (${vp.name}).`);
      await openView(page);
      const c = card(page, id);
      await expect(c).toHaveAttribute('data-ask-card', 'open', { timeout: 20_000 });
      await expect(c.locator('[data-ask-card-option]')).toHaveCount(0);
      // Pressing Send with nothing typed sends nothing.
      await c.locator('[data-ask-card-send]').click();
      await expect(c.locator('[data-ask-card-error]')).toHaveText('Pick an option or type an answer.');
      await expect(c).toHaveAttribute('data-ask-card', 'open');
      await c.locator('[data-ask-card-text]').fill(words);
      await c.locator('[data-ask-card-send]').click();
      await expect(card(page, id)).toHaveAttribute('data-ask-card', 'answered');
      await expect(card(page, id).locator('[data-ask-card-answer-text]')).toHaveText(words);
      // The ask page says the same.
      await page.goto(origin + `/attention/asks/${id}`);
      await expect(page.getByText(words).first()).toBeVisible();
    });

    test('a card that appears in the chat moves nothing already on screen', async ({ page }) => {
      test.setTimeout(120_000);
      await page.addInitScript(clsInit);
      // A conversation taller than the screen, as a working session's is: the
      // view follows its end, so what arrives there scrolls into view rather
      // than pushing a half-empty log's bubbles up (which any new message does).
      let filler = '';
      for (let i = 0; i < 30; i++) filler += rec({ type: 'assistant', message: { content: [{ type: 'text', text: `Step ${i} of the release checklist is done (${vp.name}).` }] } });
      fs.appendFileSync(tr, filler);
      await openView(page);
      // Let the view's own load settle, then measure only what the card does.
      await page.waitForTimeout(1500);
      await page.evaluate(() => {
        const S = (window as any).__cls;
        S.total = 0;
        S.shifts = [];
      });
      const id = await ask(`Tag the release now (${vp.name}-${stamp})?`, ['Tag it', 'Not yet'], `Asked about the tag (${vp.name}).`);
      await expect(card(page, id), 'the card arrives on the open view').toHaveAttribute('data-ask-card', 'open', { timeout: 20_000 });
      await page.waitForTimeout(800);
      const cls = await readCls(page);
      expect(cls.total, `layout shift as the card appeared: ${JSON.stringify(cls.shifts)}`).toBeLessThan(0.01);
      // The instrument's positive control: a block pushed in at the top of the
      // page by script DOES read as a shift here (inside the conversation the
      // browser's scroll anchoring would hide it, so the page's own top).
      await page.evaluate(() => {
        const d = document.createElement('div');
        d.style.height = '200px';
        document.body.prepend(d);
      });
      await expect.poll(async () => (await readCls(page)).total, { message: 'an unprovoked shift is measured' }).toBeGreaterThan(0);
    });
  });
}
