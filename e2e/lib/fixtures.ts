// The suite's shared test object: signed in, phone-sized, with a machine API
// helper. Every spec imports `test` and `expect` from here.
import { test as base, expect, APIRequestContext, Page, request as pwRequest } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { authState, baseURL, dsn, hookToken, repoRoot, stateDir } from './env';
import { expectSignInBudget } from './server';

export { expect };

export interface Task {
  id: number;
  title: string;
  body: string;
  status: string;
}

export class Api {
  constructor(private readonly ctx: APIRequestContext) {}
  async tasks(): Promise<Task[]> {
    const r = await this.ctx.get('/api/tasks');
    expect(r.status(), await r.text()).toBe(200);
    return (await r.json()) as Task[];
  }
  async createTask(title: string, body = ''): Promise<Task> {
    const r = await this.ctx.post('/api/tasks', { data: { title, body } });
    expect(r.status(), await r.text()).toBeLessThan(300);
    return (await r.json()) as Task;
  }
  async setStatus(id: number, status: string): Promise<void> {
    const r = await this.ctx.patch(`/api/tasks/${id}/status`, { data: { status } });
    expect(r.status(), await r.text()).toBeLessThan(300);
  }
}

export const test = base.extend<{ api: Api; requireServer: void; signInBudget: void }, { signInBudgetAtWorkerEnd: void; pluginsLeftBehind: void }>({
  storageState: authState,
  baseURL,
  api: async ({}, use) => {
    const ctx = await pwRequest.newContext({ baseURL, extraHTTPHeaders: { Authorization: `Bearer ${hookToken}` } });
    await use(new Api(ctx));
    await ctx.dispose();
  },
  // 🔴 A SUITE WITH NO DATABASE SKIPS — AND SAYS SO. global-setup writes this
  // file when MUSTER_E2E_DATABASE_URL is unset (and refuses outright when
  // MUSTER_E2E_REQUIRE_FULL=1). The verdict step caps skips, so a CI run cannot
  // go green on a suite that executed nothing.
  requireServer: [
    async ({}, use, testInfo) => {
      testInfo.skip(fs.existsSync(`${stateDir}/skip`), 'no e2e database (MUSTER_E2E_DATABASE_URL unset)');
      await use();
    },
    { auto: true },
  ],
  // 🔴 NO SPEC'S SERVER MAY JUDGE MORE PASSWORD SIGN-INS THAN THE BUDGET
  // (lib/server.ts signInBudget, which says why). Checked after every test, so
  // the test that crossed it is the one that fails (a beforeAll's sign-ins
  // land on the file's first test); and again when the worker ends, for an
  // afterAll's and for the counter's positive control, which needs the servers
  // stopped. The shared server lives in global-setup's process, which checks it.
  signInBudget: [
    async ({}, use) => {
      await use();
      expectSignInBudget();
    },
    { auto: true },
  ],
  signInBudgetAtWorkerEnd: [
    async ({}, use) => {
      await use();
      expectSignInBudget();
    },
    { auto: true, scope: 'worker' },
  ],
  // 🔴 A SPEC REMOVES THE PLUGINS IT MADE, and a leg that ends with one fails here
  // and names it. The specs of a leg share one database and its first user, so
  // what one leaves is on the pages of every later one, and which spec is later
  // changes with e2e/legs.json: a plugin nobody removed broke plugins.spec.ts only
  // once the legs were dealt anew. Asked when the worker ends, after every
  // afterAll, so it fails whatever the order. (Each spec's plugin has its own
  // name, which starts with the spec's.)
  pluginsLeftBehind: [
    async ({}, use, info) => {
      await use();
      if (info.project.name !== 'chromium' || !dsn) return;
      const left = execFileSync('go', ['run', './e2e/pluginfix', 'plugins', '1'], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();
      expect(left, 'plugins a spec left behind: remove them in its afterAll (pluginfix rmplugin)').toBe('');
    },
    { auto: true, scope: 'worker' },
  ],
});

// effectiveThemeColor is the colour the browser would tint the status bar
// with: the FIRST theme-color meta whose media matches.
export const effectiveThemeColorJS = `(() => {
  for (const m of document.querySelectorAll('meta[name="theme-color"]')) {
    const q = m.getAttribute('media');
    if (!q || window.matchMedia(q).matches) return m.getAttribute('content');
  }
  return null;
})()`;

// navTabKey is the localStorage key appScript saves the last tab under.
export const navTabKey = 'muster.nav.tab';

// shellStateJS reads what the shell is SHOWING, by geometry rather than by
// presence: which tabpanels and which FABs have a box, what the heading says,
// and which sidebar link claims to be the current page.
//
// It reads boxes because the defect it exists for was a shell whose panels and
// FABs were all in the DOM and all `hidden`: every text and count assertion on
// that document passes, and the page is blank.
const shellStateJS = `(() => {
  const boxed = (e) => e.getClientRects().length > 0 && getComputedStyle(e).visibility !== 'hidden';
  return {
    panels: [...document.querySelectorAll('[role="tabpanel"][id^="panel-"]')].filter(boxed).map((e) => e.id.slice(6)),
    drawn: document.querySelectorAll('[role="tabpanel"][id^="panel-"]').length,
    fabs: [...document.querySelectorAll('[data-fab]')].filter(boxed).map((e) => e.getAttribute('data-fab')),
    heading: (document.getElementById('page-heading') || {}).textContent || '',
    current: [...document.querySelectorAll('.sidebar-tab[aria-current="page"]')].map((e) => e.getAttribute('data-tab')),
  };
})()`;

// expectShellShows asserts the shell is showing exactly ONE tab, and that the
// panel, the FAB, the heading and aria-current all name the same one. (The
// Agents tab, which drew no FAB, is retired: the shell's tabs are Tasks and —
// with a connector store — Connectors.)
const tabsWithoutFAB = ['connectors'];
export async function expectShellShows(page: Page, tab: string, heading: string, why: string): Promise<void> {
  await expect
    .poll(() => page.evaluate(shellStateJS), { message: why })
    .toMatchObject({ panels: [tab], fabs: tabsWithoutFAB.includes(tab) ? [] : [tab], heading, current: [tab] });
  const drawn = ((await page.evaluate(shellStateJS)) as { drawn: number }).drawn;
  // ≥1, not >1: a server with no connector store draws the Tasks panel alone.
  expect(drawn, `${why}: CONTROL — the shell drew no panel at all`).toBeGreaterThanOrEqual(1);
}

// expectAgentsDestroyed waits for every agent in `ids` to leave GET /api/agents.
//
// 🔴 DELETE /agents/{id} ANSWERS ITS EMPTY 200 BEFORE THE AGENT IS GONE.
// handleAgentDelete starts the destroy in a background goroutine and answers at
// once (htmx removes the card from that 200); the row is deleted only when the
// provisioner's Destroy returns. A read straight after the 200 races that
// goroutine: measured locally, the row was still listed (status "running") 3-6
// ms after the 200 and gone by ~110 ms, and CI lost the race intermittently.
// So the deletion is waited for, not assumed. A destroy that FAILS keeps the row
// and marks it "error" (agentprovision.Adapter.Destroy); that row never leaves,
// so the poll fails on it, and its status is in the failure.
export async function expectAgentsDestroyed(
  rows: () => Promise<{ id: number; name: string; status: string }[]>,
  ids: number[],
  message: string,
): Promise<void> {
  await expect
    .poll(async () => (await rows()).filter((a) => ids.includes(a.id)).map((a) => ({ id: a.id, name: a.name, status: a.status })), {
      message,
      timeout: 10_000,
    })
    .toEqual([]);
}
