// UI ledger capture (docs/ui-ledger.md): every HTML view at desktop (1440×900)
// and mobile (390×844, isMobile, hasTouch), and each state the view really has.
// Its own Playwright project, `uiledger`, selected only by MUSTER_E2E_UILEDGER=1:
// never in CI, and never collected by `npm run capture` (the manifest shots).
//
//   cd e2e && MUSTER_E2E_DATABASE_URL=postgres://root@127.0.0.1:<port>/muster_e2e?sslmode=disable \
//     MUSTER_E2E_PORT=<base port> MUSTER_UI_LEDGER_RUN_DIR=<run dir> MUSTER_E2E_UILEDGER=1 \
//     nice -n19 ionice -c3 npx playwright test uiledger/ui-ledger.spec.ts --workers=1
//   python3 uiledger/verify.py <run dir>      # the verdicts the ledger records
//
// MUSTER_UI_LEDGER_WIDTHS=1 is the responsive pass instead: every view's DEFAULT
// state only, at four widths — 390 (phone, isMobile), 820 (tablet, touch), 1440
// (laptop) and 2560 (ultrawide) — written as <view>/default-<width>.png. The
// sidebar's rail views are shot at the two desktop widths and its drawer views
// at the two touch widths, the layout each exists in. verify.py reads only the
// two-viewport run; a widths run is checked by md5 and by eye.
//
// Its servers sit at MUSTER_E2E_PORT + 700..707 (lib/env.ts uiLedger*), so
// MUSTER_E2E_PORT must leave that range free.
//
// 🔴 THIS FILE SHOOTS; IT DOES NOT JUDGE. Each state is ATTEMPTED as the view's
// own state, and every attempt is written to <run dir>/findings.tsv (shot / n/a /
// gap, and why). Whether a shot proves its state is decided afterwards by
// uiledger/verify.py: a shot md5-identical to its view's default, or differing
// from it only outside the view's own content (the shell), is a gap whatever
// this file noted. How each state is attempted:
//   - error: the view's OWN failure: its lazy partial answering 500, a form
//     submitted with input the server rejects, a token page given a token the
//     server never issued, or the page rendered for a failed read;
//   - empty: the same route on a second server over a FRESH database
//     (e2e/emptydb), or, for the gotrue-mode admin pages, the page before the
//     first invite/team existed;
//   - loading: the view's own lazy partial (or its socket) held, shot before it
//     resolves;
//   - focus: the view's primary control (its `focus` selector) reached by
//     keyboard (focused, then Shift+Tab, Tab, so :focus-visible holds); a view
//     with no primary control of its own is n/a, never the shell's first stop;
//   - hover: the view's main row or primary action, desktop only (a touch
//     viewport has no hover); n/a when the view names none.
//
// Provenance: this file at the commit sha recorded in docs/ui-ledger.md.

import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { execFileSync } from 'node:child_process';
import { Browser, Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import {
  dsn, e2eRoot, gotrueSecret, hookToken, repoRoot, binDir, versionA, versionTerm,
  uiLedgerPort, uiLedgerConnectPort, uiLedgerEmptyPort, uiLedgerEmptyConnectPort,
  uiLedgerGMainPort, uiLedgerGBrowserPort, uiLedgerGConnectPort, uiLedgerGotruePort,
} from '../lib/env';
import { MirrorRig } from '../lib/mirrorhost';
import { serverBinary, startServer, Running } from '../lib/server';
import { signIn } from '../lib/signin';
import { landedHome, openSidebarTab } from '../lib/nav';

const runDir = process.env.MUSTER_UI_LEDGER_RUN_DIR;
if (!runDir) throw new Error('MUSTER_UI_LEDGER_RUN_DIR is required');

// --- constants ---------------------------------------------------------------

const PORT = uiLedgerPort; // the mirror rig's server (password mode): most views
const CONNECT = uiLedgerConnectPort;
const EMPTY_PORT = uiLedgerEmptyPort; // a server over a fresh, empty database: the empty states
const EMPTY_CONNECT = uiLedgerEmptyConnectPort;
const G_MAIN = uiLedgerGMainPort; // a gotrue-mode server: admin, team and token pages
const G_BROWSER = uiLedgerGBrowserPort;
const G_GOTRUE = uiLedgerGotruePort;
const G_CONNECT = uiLedgerGConnectPort;

const STAMP = Date.now().toString(36);
const KEY = Buffer.alloc(32, 0x4c).toString('base64');
const ZONE = 'https://*.viewer.example.net';
const EMPTY_STATE = { cookies: [], origins: [] };

const DT = { width: 1440, height: 900 };
const MB = { width: 390, height: 844 };
const DT_USE = { viewport: DT, isMobile: false, hasTouch: false };
const MB_USE = { viewport: MB, isMobile: true, hasTouch: true };
const TB_USE = { viewport: { width: 820, height: 1180 }, isMobile: false, hasTouch: true };
const UW_USE = { viewport: { width: 2560, height: 1440 }, isMobile: false, hasTouch: false };
const WIDTHS = process.env.MUSTER_UI_LEDGER_WIDTHS === '1';
type Vp = 'desktop' | 'mobile' | '390' | '820' | '1440' | '2560';
const USE: Record<Vp, typeof DT_USE> = {
  desktop: DT_USE, mobile: MB_USE, '390': MB_USE, '820': TB_USE, '1440': DT_USE, '2560': UW_USE,
};
const VPS: [Vp, typeof DT_USE][] = (WIDTHS ? ['390', '820', '1440', '2560'] as Vp[] : ['desktop', 'mobile'] as Vp[]).map((v) => [v, USE[v]]);
// touchVp: a viewport with no hover (a phone, a tablet).
const touchVp = (vp: Vp) => vp === 'mobile' || vp === '390' || vp === '820';

// Every optional subsystem a view needs, on the main and the empty server alike.
const FEATURES = {
  MUSTER_PAGES: '1',
  MUSTER_PLUGINS: '1',
  MUSTER_PLUGIN_ORIGINS: ZONE,
  MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
  MUSTER_MORNING_REPORT: '1',
  MUSTER_MORNING_REPORT_TZ: 'UTC',
  MUSTER_FOCUS_INTERVAL: '0',
};

// --- run-dir output ----------------------------------------------------------

function vdir(slug: string): string {
  const d = path.join(runDir!, slug);
  fs.mkdirSync(d, { recursive: true });
  return d;
}

type State = 'default' | 'focus' | 'hover' | 'disabled' | 'empty' | 'loading' | 'error';
type Outcome = 'shot' | 'n/a' | 'gap';

function note(slug: string, vp: Vp, st: State, out: Outcome, why = '') {
  fs.appendFileSync(path.join(runDir!, 'findings.tsv'), [slug, vp, st, out, why.replace(/\s+/g, ' ').slice(0, 300)].join('\t') + '\n');
}

const msg = (e: unknown) => (e instanceof Error ? e.message.split('\n')[0] : String(e));

const HIDE = '#push-status{display:none!important} *{caret-color:transparent!important}';
async function snap(page: Page, f: string) {
  await page.addStyleTag({ content: HIDE }).catch(() => {});
  await page.waitForTimeout(400);
  await page.screenshot({ path: f, fullPage: true, timeout: 30_000 });
}

function genv() {
  return { ...process.env, DATABASE_URL: dsn };
}
const gorun = (pkg: string, ...args: string[]) =>
  execFileSync('go', ['run', pkg, ...args], { cwd: repoRoot, env: genv() }).toString().trim();

// --- servers -----------------------------------------------------------------

const rig = new MirrorRig(PORT, 'e2e-ledger', {
  ...FEATURES,
  MUSTER_CONNECT_PORT: String(CONNECT),
  MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${CONNECT}`,
}, { decimalHost: true });
const P = rig.origin;
const E = `http://localhost:${EMPTY_PORT}`;
const G = `http://localhost:${G_BROWSER}`;
const G_GOTRUE_URL = `http://127.0.0.1:${G_GOTRUE}`;
let emptyServer: Running | undefined;

// --- dynamic ids -------------------------------------------------------------

let officerId = '';
let morningDate = '';
let askId = '';
let taskId = 0;
let pageId = 0;
let teamId = '';

function rt(tmpl: string): string {
  return tmpl
    .replace(/\{team\}/g, teamId)
    .replace(/\{officer\}/g, officerId)
    .replace(/\{task\}/g, String(taskId))
    .replace(/\{page\}/g, String(pageId))
    .replace(/\{ask\}/g, askId)
    .replace(/\{morning\}/g, morningDate)
    .replace(/\{host\}/g, encodeURIComponent(rig.host));
}

// --- the view model ----------------------------------------------------------

interface Ctx { page: Page; origin: string; vp: Vp }
// A state action leaves the page in that state and returns what it did; a
// thrown error is a gap. `NA:`/`GAP:` strings are not shot.
type Act = (c: Ctx) => Promise<string>;

interface View {
  slug: string;
  route: string;
  ready?: string; // what the view is FOR: waited for, and its absence noted
  pre?: string; // a route opened first (makes a redirecting route land deterministically)
  focus?: string; // the primary control; focus (and hover, without its own) is n/a when unset
  hover?: string; // the main row or primary action; the focus target when unset
  error?: Act | string;
  disabled?: Act | string;
  empty?: true | string; // true: the same route on the empty-database server
  ws?: RegExp; // the view's socket: held for the loading state
}

const NA = (why: string) => `NA:${why}`;
const GAP = (why: string) => `GAP:${why}`;

// --- navigation --------------------------------------------------------------

// /ui/tasks/review-count is the shell's review badge, fetched on every page:
// holding or failing it changes no view's own content (measured: 0 px).
const SHELL = /^\/(events|attention\/badge|ui\/nav\/|ui\/tasks\/review-count|static\/|sw\.js|health|manifest)/;

// open loads route on origin, fresh, and returns the GET partials the page
// fetched by itself (xhr/fetch, same origin, not the shell's).
//
// 🔴 IT WAITS FOR THE PAGE'S REQUESTS TO SETTLE, NOT A FIXED SECOND. A fixed
// 1 s window once caught agents-home's chat-log partial at desktop and missed
// it at mobile, where htmx fired it later: the mobile view was then labelled
// "no lazy partial" (loading n/a, error gap) for a partial it does load. So:
// until no xhr/fetch of the page's is in flight for QUIET ms (event streams
// excluded: they never finish), capped at SETTLE_CAP ms.
const QUIET = 750;
const SETTLE_CAP = 10_000;
async function open(c: Ctx, route: string, v?: View, origin = c.origin): Promise<string[]> {
  const page = c.page;
  await page.goto('about:blank');
  if (v?.pre && origin === c.origin) await page.goto(origin + v.pre, { waitUntil: 'load', timeout: 30_000 }).catch(() => {});
  const seen: string[] = [];
  const want = new URL(origin).origin;
  const inflight = new Set<import('@playwright/test').Request>();
  let last = Date.now();
  const mine = (r: import('@playwright/test').Request) => {
    if (!['xhr', 'fetch'].includes(r.resourceType())) return false;
    const u = new URL(r.url());
    return u.origin === want && u.pathname !== '/events';
  };
  const on = (r: import('@playwright/test').Request) => {
    if (!mine(r)) return;
    inflight.add(r);
    last = Date.now();
    const u = new URL(r.url());
    if (r.method() === 'GET' && !SHELL.test(u.pathname)) seen.push(u.pathname);
  };
  const done = (r: import('@playwright/test').Request) => {
    if (inflight.delete(r)) last = Date.now();
  };
  page.on('request', on);
  page.on('requestfinished', done);
  page.on('requestfailed', done);
  await page.goto(origin + route, { waitUntil: 'load', timeout: 30_000 }).catch(() => {});
  if (v?.ready) await page.locator(v.ready).first().waitFor({ state: 'visible', timeout: 10_000 }).catch(() => {});
  const cap = Date.now() + SETTLE_CAP;
  while (Date.now() < cap && (inflight.size > 0 || Date.now() - last < QUIET)) await page.waitForTimeout(100);
  page.off('request', on);
  page.off('requestfinished', done);
  page.off('requestfailed', done);
  return [...new Set(seen)];
}

// pick marks the element a focus/hover acts on: the first visible, enabled
// match of sel. There is NO fallback: a view that names no primary control is
// n/a for focus and hover, because "the first focusable in the content" was a
// guess (a back link, an info button) that the ledger then called the view's
// state.
async function pick(page: Page, sel: string): Promise<string | null> {
  return page.evaluate((sel) => {
    document.querySelectorAll('[data-ledger-pick]').forEach((e) => e.removeAttribute('data-ledger-pick'));
    const vis = (e: Element) => {
      const r = e.getBoundingClientRect();
      const s = getComputedStyle(e);
      return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none';
    };
    const el = [...document.querySelectorAll(sel)].find((e) => vis(e) && !(e as HTMLButtonElement).disabled);
    if (!el) return null;
    el.setAttribute('data-ledger-pick', '');
    const label = (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 40);
    return `${el.tagName.toLowerCase()}${el.id ? '#' + el.id : ''} "${label}"`;
  }, sel);
}

// disabledOnScreen names the disabled controls the default screen already shows.
async function disabledOnScreen(page: Page): Promise<string | null> {
  return page.evaluate(() => {
    const els = [...document.querySelectorAll('button:disabled, input:disabled, select:disabled, textarea:disabled, [aria-disabled="true"]')].filter((e) => {
      const r = e.getBoundingClientRect();
      return r.width > 0 && r.height > 0 && !e.closest('#sidebar, [popover], dialog, [hidden]');
    });
    return els.length ? els.slice(0, 3).map((e) => e.tagName.toLowerCase() + (e.id ? '#' + e.id : '')).join(', ') : null;
  });
}

// --- state actions -----------------------------------------------------------

// failedRead opens what the server renders for a read that fails.
const failedRead = (route: string): Act => async (c) => {
  await c.page.goto(c.origin + rt(route), { waitUntil: 'load', timeout: 30_000 }).catch(() => {});
  await c.page.waitForTimeout(800);
  return `failed read: ${route}`;
};

// badInput fills the view's form with input the server rejects and submits it.
const badInput = (fills: [string, string][], submit: string, why: string): Act => async (c) => {
  for (const [sel, val] of fills) await c.page.locator(sel).first().fill(val);
  await Promise.all([
    c.page.waitForLoadState('load').catch(() => {}),
    c.page.locator(submit).first().click({ timeout: 10_000 }),
  ]);
  await c.page.waitForTimeout(2000);
  return `bad input: ${why}`;
};

// mutationFails answers the view's own write (every same-origin non-GET) with
// a 500, then performs it: the page's own failure UI (htmx's toast, the
// chat's error) is what shows.
const mutationFails = (fills: [string, string][], click: string, why: string): Act => async (c) => {
  const want = new URL(c.origin).origin;
  await c.page.route((u) => u.origin === want, async (r) => {
    if (r.request().method() === 'GET') return r.continue().catch(() => {});
    await r.fulfill({ status: 500, contentType: 'text/plain', body: 'internal error' }).catch(() => {});
  });
  for (const [sel, val] of fills) await c.page.locator(sel).first().fill(val);
  await c.page.locator(click).first().click({ timeout: 10_000 });
  await c.page.waitForTimeout(1500);
  return `write answered 500: ${why}`;
};

// tasksRefreshFails: the board draws its first list inline, so its own
// failure is a REFRESH of #tasks-list (GET /ui/tasks) answering 500.
const tasksRefreshFails: Act = async (c) => {
  await c.page.route((u) => u.pathname === '/ui/tasks', (r) => r.fulfill({ status: 500, contentType: 'text/plain', body: 'internal error' }).catch(() => {}));
  await c.page.evaluate(() => (window as any).htmx.trigger(document.body, 'tasks:changed'));
  await c.page.waitForTimeout(2000);
  return 'board refresh (GET /ui/tasks) answered 500';
};

// bogusToken opens a token page with a token the server never issued, fills
// its form and submits it.
const bogusToken = (route: string, fills: [string, string][]): Act => async (c) => {
  await c.page.goto('about:blank');
  await c.page.goto(c.origin + route, { waitUntil: 'load', timeout: 30_000 }).catch(() => {});
  await c.page.waitForTimeout(1500);
  // The page may check the token before it draws its form: then what it shows
  // instead IS its answer to the bad token.
  if (!(await c.page.locator(fills[0][0]).first().isVisible().catch(() => false))) {
    return `opened with a token the server never issued; the page refused it before its form (${route.split('#')[0]})`;
  }
  for (const [sel, val] of fills) await c.page.locator(sel).first().fill(val, { timeout: 10_000 });
  await c.page.locator('form button[type=submit]:visible').first().click({ timeout: 10_000 });
  await c.page.waitForTimeout(3000);
  return `submitted with a token the server never issued (${route.split('#')[0]})`;
};

// --- capture one view ----------------------------------------------------------

async function attempt(c: Ctx, v: View, st: State, f: string, act: () => Promise<string>) {
  try {
    const r = await act();
    if (r.startsWith('NA:')) note(v.slug, c.vp, st, 'n/a', r.slice(3));
    else if (r.startsWith('GAP:')) note(v.slug, c.vp, st, 'gap', r.slice(4));
    else if (r.startsWith('SHOT:')) note(v.slug, c.vp, st, 'shot', r.slice(5)); // the act shot it itself
    else if ((await c.page.evaluate(() => document.body?.innerText.trim() ?? '').catch(() => '')) === 'internal error') {
      // The stubbed 500's own body became the document (a plain form POST
      // navigated to it): that is this file's text, not muster's error UI.
      note(v.slug, c.vp, st, 'gap', `the write is a plain form POST, so a stubbed 500 replaces the document instead of showing muster's error UI (${r})`);
    } else {
      await snap(c.page, f);
      note(v.slug, c.vp, st, 'shot', r);
    }
  } catch (e) {
    note(v.slug, c.vp, st, 'gap', `attempt failed: ${msg(e)}`);
  } finally {
    await c.page.unrouteAll({ behavior: 'ignoreErrors' }).catch(() => {});
  }
}

async function captureView(c: Ctx, raw: View) {
  // Bounded actions: a fill on a form that is not there waited out a 25-minute
  // test once (invite-page's error state); 15 s is far past any real wait here.
  c.page.setDefaultTimeout(15_000);
  const v: View = {
    ...raw,
    ready: raw.ready && rt(raw.ready),
    focus: raw.focus && rt(raw.focus),
    hover: raw.hover && rt(raw.hover),
  };
  const out = vdir(v.slug);
  const f = (st: State) => path.join(out, `${st}-${c.vp}.png`);
  const route = rt(v.route);

  // default
  let partials: string[] = [];
  try {
    partials = await open(c, route, v);
    const missing = v.ready && !(await c.page.locator(v.ready).first().isVisible().catch(() => false));
    // The widths pass also records what the audit reads: the page's sideways
    // overflow (scrollWidth past clientWidth) and its <main>'s width.
    const geo = WIDTHS ? await c.page.evaluate(() => {
      const d = document.documentElement;
      const m = document.querySelector('main');
      return `scrollW=${d.scrollWidth} clientW=${d.clientWidth} mainW=${m ? Math.round(m.getBoundingClientRect().width) : 0}; `;
    }).catch(() => '') : '';
    await snap(c.page, f('default'));
    note(v.slug, c.vp, 'default', 'shot', `${geo}${missing ? `READY MISSING (${v.ready}); ` : ''}url=${new URL(c.page.url()).pathname}; partials=${partials.join(',') || 'none'}`);
  } catch (e) {
    note(v.slug, c.vp, 'default', 'gap', `default failed: ${msg(e)}`);
    return;
  }
  if (WIDTHS) return; // the responsive pass shoots the default state only
  const dis = await disabledOnScreen(c.page).catch(() => null);

  // focus: the primary control, by keyboard
  await attempt(c, v, 'focus', f('focus'), async () => {
    if (!v.focus) return NA('the view names no primary control of its own');
    await open(c, route, v);
    const what = await pick(c.page, v.focus);
    if (!what) return GAP(`its primary control (${v.focus}) is not on screen`);
    const el = c.page.locator('[data-ledger-pick]').first();
    await el.scrollIntoViewIfNeeded().catch(() => {});
    await el.focus();
    await c.page.keyboard.press('Shift+Tab');
    await c.page.keyboard.press('Tab');
    let ok = await el.evaluate((e) => e === document.activeElement && e.matches(':focus-visible')).catch(() => false);
    if (!ok) {
      await el.focus();
      ok = await el.evaluate((e) => e === document.activeElement).catch(() => false);
      return `${what}; keyboard round-trip missed, focused by script${ok ? '' : ' (NOT active)'}`;
    }
    return `${what}; :focus-visible by keyboard`;
  });

  // hover: desktop only
  await attempt(c, v, 'hover', f('hover'), async () => {
    if (touchVp(c.vp)) return NA('touch viewport: no hover');
    const sel = v.hover ?? v.focus;
    if (!sel) return NA('the view names no main row or primary action of its own');
    await open(c, route, v);
    const what = await pick(c.page, sel);
    if (!what) return GAP(`its main row or primary action (${sel}) is not on screen`);
    await c.page.locator('[data-ledger-pick]').first().hover({ timeout: 10_000 });
    await c.page.waitForTimeout(300);
    return what;
  });

  // disabled
  await attempt(c, v, 'disabled', f('disabled'), async () => {
    if (typeof v.disabled === 'function') {
      await open(c, route, v);
      return v.disabled(c);
    }
    if (typeof v.disabled === 'string') return v.disabled;
    if (dis) return GAP(`the disabled control (${dis}) is already on the default screen; no separate state`);
    return NA('no control on this view is disabled by state');
  });

  // error
  await attempt(c, v, 'error', f('error'), async () => {
    if (typeof v.error === 'string') return v.error;
    if (v.error) {
      await open(c, route, v);
      return v.error(c);
    }
    if (partials.length) {
      const set = new Set(partials);
      await c.page.route((u) => set.has(u.pathname), (r) => r.fulfill({ status: 500, contentType: 'text/plain', body: 'internal error' }).catch(() => {}));
      await open(c, route, v);
      return `own partials answered 500: ${partials.join(',')}`;
    }
    return GAP('server-rendered in one response with no input to reject; a failed read here needs a database fault');
  });

  // empty ('pre': already shot before the view's data existed)
  if (v.empty !== 'pre') await attempt(c, v, 'empty', f('empty'), async () => {
    if (typeof v.empty === 'string') return v.empty;
    if (!v.empty) return NA('the view holds no per-user list');
    await signIn(c.page, E);
    await open(c, route, { ...v, pre: undefined }, E);
    return `fresh install (empty database), ${new URL(c.page.url()).pathname}`;
  });

  // loading: last, because a held socket cannot be released
  await attempt(c, v, 'loading', f('loading'), async () => {
    if (v.ws) {
      await c.page.routeWebSocket(v.ws, () => {
        /* accepted, never answered: the view waits for its first frame */
      });
      await c.page.goto('about:blank');
      await c.page.goto(c.origin + route, { waitUntil: 'load', timeout: 30_000 }).catch(() => {});
      await c.page.waitForTimeout(1500);
      return `socket held open with no frames (${v.ws.source})`;
    }
    if (!partials.length) return NA('server-rendered in one response; no lazy partial to hold');
    const set = new Set(partials);
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    await c.page.route((u) => set.has(u.pathname), async (r) => {
      await gate;
      await r.continue().catch(() => {});
    });
    await c.page.goto('about:blank');
    await c.page.goto(c.origin + route, { waitUntil: 'domcontentloaded', timeout: 30_000 }).catch(() => {});
    await c.page.waitForTimeout(800);
    await snap(c.page, f('loading')); // before the release: the partials are still held
    release();
    return `SHOT:own partials held: ${partials.join(',')}`;
  });
}

// --- views on the mirror rig (password mode) ---------------------------------

const PV: View[] = [
  { slug: 'login', route: '/login', ready: '#muster-password', focus: '#muster-password', hover: 'button[type=submit]',
    error: badInput([['#muster-password', 'not-the-password']], 'button[type=submit]', 'a wrong password'),
    empty: NA('signed out: no per-user data') },
  { slug: 'agents-home', route: '/agents', pre: '/agents/docs-sweeper', ready: '#chat-log', focus: '#chat-input',
    hover: '#chat-log [data-tool-group] > summary', empty: true },
  { slug: 'agents-docs-sweeper', route: '/agents/docs-sweeper', ready: '#chat-log', focus: '#chat-input',
    hover: '#chat-log [data-tool-group] > summary', error: failedRead('/agents/no-such-agent-ledger'),
    empty: NA('one agent\'s page; the install with no agents is agents-home\'s empty state') },
  { slug: 'tasks', route: '/tasks', ready: '#tasks-list article', focus: '#tasks-list article :is(a,button)',
    hover: '#tasks-list article', error: tasksRefreshFails, empty: true },
  { slug: 'task-detail', route: '/tasks/{task}', ready: '#task-{task}', focus: '#task-{task} :is(a,button,select,textarea)',
    error: failedRead('/tasks/999999'), empty: NA('one task\'s page') },
  { slug: 'account', route: '/account', ready: '#notifications', focus: '#notify-tmux-toggle', hover: '#notify-tmux-toggle',
    // Measured: a branding save answered 500 left no message on screen (the
    // shot differed only by the typed name and the scroll), so it is no error state.
    error: GAP('a failed save (branding, 500) shows no message on this page'),
    empty: NA('settings, not a per-user list') },
  { slug: 'account-credentials', route: '/account/credentials', empty: NA('settings, not a per-user list') },
  { slug: 'account-tokens', route: '/account/tokens', ready: '#token-name', focus: '#token-name',
    hover: 'form[action="/account/tokens"] button[type=submit]',
    // Measured: a 120-character name is cut to the field's limit and the key
    // is CREATED (the one-time key screen), so no input here is refused.
    error: GAP('every input the form takes is accepted (a name over the limit is cut, and the key created)'),
    empty: true },
  { slug: 'account-features', route: '/account/features', ready: 'section[data-feature]', empty: NA('the instance\'s features, not a per-user list') },
  { slug: 'account-hosts', route: '/account/hosts', ready: '#host-join-code', focus: '#host-join-code',
    hover: '#host-join-add button[type=submit], form[action="/account/hosts/add"] button[type=submit]',
    error: badInput([['#host-join-code', 'NOPE-0000']], 'form[action="/account/hosts/add"] button[type=submit]', 'a join code no machine is waiting with'),
    empty: true },
  { slug: 'account-apps', route: '/account/apps', ready: ':is(#account-apps li, #account-apps-none)', empty: true },
  { slug: 'attention', route: '/attention', ready: ':is([data-testid="attention-items"] li, [data-testid="attention-empty"])',
    focus: '[data-testid="attention-items"] li :is(a,button)', hover: '[data-testid="attention-items"] li', empty: true },
  { slug: 'attention-ask', route: '/attention/asks/{ask}', ready: '[data-ask-question]', focus: '#ask-input',
    hover: '#ask-answer button[name=option]', error: failedRead('/attention/asks/999999'), empty: NA('one ask\'s page') },
  { slug: 'answers', route: '/answers', ready: '[data-testid="answers-page"]', empty: true },
  { slug: 'pages', route: '/pages', empty: true },
  { slug: 'page-detail', route: '/pages/{page}', focus: '[data-page-share-box] button', error: failedRead('/pages/999999'),
    empty: NA('one page\'s screen') },
  { slug: 'flows', route: '/flows', focus: '#flow-name', hover: 'form[data-testid="flow-enqueue"] button[type=submit]',
    // #flow-host is cleared: the browser restores the last computer typed, and
    // with it the job is QUEUED (measured), not refused.
    error: badInput([['#flow-host', '']], 'form[data-testid="flow-enqueue"] button[type=submit]', 'Run task with no computer named'), empty: true },
  { slug: 'plugins', route: '/plugins', ready: 'h1', focus: '#plugin-name', hover: 'form[data-testid="plugin-create"] button[type=submit]',
    error: badInput([['#plugin-name', 'Bad Name!'], ['#plugin-label', 'Ledger']], 'form[data-testid="plugin-create"] button[type=submit]', 'a plugin name with capitals and punctuation'),
    empty: true },
  { slug: 'rules', route: '/rules', ready: 'h1', empty: true },
  { slug: 'usage', route: '/usage', ready: '[data-testid="usage-totals"]', focus: '[data-usage-window]', empty: true },
  { slug: 'officers', route: '/officers', ready: '#officer-new', focus: '#officer-new', hover: '#officer-new', empty: true },
  { slug: 'officers-new', route: '/officers/new', ready: '#officer-form', focus: '#officer-form input[name=template]',
    hover: '#officer-template-pick', empty: NA('a form') },
  { slug: 'officers-spawns', route: '/officers/spawns', empty: NA('the default is already the empty state (no host officer spawned)') },
  { slug: 'officer-detail', route: '/officers/{officer}', ready: '#officer-head h1', error: failedRead('/officers/no-such-officer:main'),
    empty: NA('one officer\'s page') },
  { slug: 'officer-edit', route: '/officers/{officer}/edit', ready: '#officer-form #officer-charter', focus: '#officer-charter',
    error: failedRead('/officers/no-such-officer:main/edit'), empty: NA('one officer\'s form') },
  { slug: 'morning', route: '/morning', ready: '[data-testid="morning-report"]', empty: true },
  { slug: 'morning-date', route: '/morning/{morning}', ready: '[data-testid="morning-report"]', error: failedRead('/morning/1999-01-01'),
    empty: NA('one day\'s report; a day with none is the error state') },
  { slug: 'share', route: '/share?title=Ledger%20share&text=https%3A%2F%2Fexample.com%2Fa', ready: '#task-modal textarea[name="body"]',
    focus: '#task-modal textarea[name="body"]', hover: '#task-modal button[type=submit]',
    error: mutationFails([], '#task-modal button[type=submit]', 'saving the shared task'), empty: NA('a share sheet, not a list') },
  { slug: 'connectors', route: '/connectors', ready: '#panel-connectors button', focus: '#panel-connectors button', empty: true },
  { slug: 'admin-apps', route: '/admin/apps', ready: '#admin-app-install', focus: '#name', hover: '#admin-app-install',
    error: badInput([['#name', 'ledger-app'], ['#app_label', 'Ledger'], ['#entry_url', 'https://outside.example.org/app']], '#admin-app-install', 'an entry URL outside the plugin origins'),
    empty: true },
  { slug: 'mirror-view', route: '/mirror/view?host={host}&session=main', ready: '#mv-log [data-tool-row]',
    hover: '#mv-log [data-tool-row]', error: failedRead('/mirror/view?host={host}&session=no-such-session'),
    empty: NA('one session\'s view'), ws: /\/mirror\/view\/ws/ },
  { slug: 'mirror-terminal', route: '/mirror/terminal?host={host}&session=scratch', ready: '#term',
    error: failedRead('/mirror/terminal?host={host}&session=no-such-session'), empty: NA('one session\'s terminal'),
    ws: /\/mirror\/terminal\/ws/ },
];

// --- the sidebar (shell) -------------------------------------------------------

interface SbView { slug: string; vp: Vp; tab?: 'agents' | 'officers' | 'asks'; drawer?: boolean; hover?: string; extras: boolean }
const SB: SbView[] = [
  { slug: 'sb-dt-agents', vp: 'desktop', tab: 'agents', hover: '#sidebar a[data-nav-agent]', extras: true },
  { slug: 'sb-dt-officers', vp: 'desktop', tab: 'officers', extras: true },
  { slug: 'sb-dt-asks', vp: 'desktop', tab: 'asks', extras: true },
  { slug: 'sb-mobile-drawer-open', vp: 'mobile', drawer: true, extras: true },
  { slug: 'sb-mobile-drawer-officers', vp: 'mobile', drawer: true, tab: 'officers', extras: false },
  { slug: 'sb-mobile-drawer-asks', vp: 'mobile', drawer: true, tab: 'asks', extras: false },
  { slug: 'sb-mobile-drawer-closed', vp: 'mobile', extras: false },
];
// The widths pass: each rail view at the desktop widths, each drawer view at the touch ones.
const SBS: SbView[] = WIDTHS
  ? SB.flatMap((s) => ((s.vp === 'desktop' ? ['1440', '2560'] : ['390', '820']) as Vp[]).map((vp) => ({ ...s, vp })))
  : SB;

async function sbPrep(page: Page, origin: string, s: SbView, wait = true) {
  await page.goto('about:blank');
  await page.goto(origin + '/tasks', { waitUntil: wait ? 'load' : 'domcontentloaded', timeout: 30_000 }).catch(() => {});
  if (wait) await page.locator('#sidebar-tabs').waitFor({ timeout: 8_000 }).catch(() => {});
  if (s.drawer) {
    const b = page.locator('#sidebar-open');
    if (await b.isVisible().catch(() => false)) {
      await b.click();
      await page.locator('#sidebar').waitFor({ state: 'visible', timeout: 3_000 }).catch(() => {});
    }
  }
  // Bounded: on the empty install a tab can be absent, and an unbounded click
  // waited out the whole test (measured: sb-dt-officers' empty state).
  if (s.tab) {
    const tab = page.locator(`#sidebar-tabs-tab-${s.tab}`);
    if (await tab.isVisible().catch(() => false)) await openSidebarTab(page, s.tab).catch(() => {});
  }
  await page.waitForTimeout(wait ? 900 : 500);
}

async function captureSidebar(page: Page, s: SbView) {
  page.setDefaultTimeout(15_000);
  const c: Ctx = { page, origin: P, vp: s.vp };
  const v: View = { slug: s.slug, route: '/tasks' };
  const f = (st: State) => path.join(vdir(s.slug), `${st}-${s.vp}.png`);
  await attempt(c, v, 'default', f('default'), async () => {
    await sbPrep(page, P, s);
    return `sidebar ${s.drawer ? 'drawer' : 'rail'}, tab ${s.tab ?? 'none'}`;
  });
  if (WIDTHS) return;
  note(s.slug, s.vp, 'focus', 'n/a', 'the shell, not a page: focus is captured on each page');
  await attempt(c, v, 'hover', f('hover'), async () => {
    if (!s.hover) return NA(s.vp === 'mobile' ? 'touch viewport: no hover' : 'captured on sb-dt-agents (the rows)');
    await sbPrep(page, P, s);
    await page.locator(s.hover).first().hover({ timeout: 10_000 });
    await page.waitForTimeout(300);
    return `hovered ${s.hover}`;
  });
  note(s.slug, s.vp, 'disabled', 'n/a', 'no control in the sidebar is disabled by state');
  if (!s.extras) {
    for (const st of ['error', 'empty', 'loading'] as State[]) note(s.slug, s.vp, st, 'n/a', `captured on ${s.vp === 'desktop' ? 'sb-dt-agents' : 'sb-mobile-drawer-open'} (the same lists)`);
    return;
  }
  const nav = (u: URL) => u.pathname.startsWith('/ui/nav/');
  await attempt(c, v, 'error', f('error'), async () => {
    await page.route(nav, (r) => r.fulfill({ status: 500, contentType: 'text/plain', body: 'internal error' }).catch(() => {}));
    await sbPrep(page, P, s);
    return 'the sidebar\'s own lists (GET /ui/nav/*) answered 500';
  });
  await attempt(c, v, 'empty', f('empty'), async () => {
    await signIn(page, E);
    await sbPrep(page, E, s);
    return 'fresh install (empty database)';
  });
  await attempt(c, v, 'loading', f('loading'), async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    await page.route(nav, async (r) => {
      await gate;
      await r.continue().catch(() => {});
    });
    await sbPrep(page, P, s, false);
    await snap(page, f('loading')); // before the release: the lists are still held
    release();
    return 'SHOT:the sidebar\'s own lists (GET /ui/nav/*) held';
  });
}

// --- gotrue-mode views -----------------------------------------------------------

const ADMIN_PW = 'e2e-ledger-password-not-a-real-one';
const adminEmail = `ledger-admin-${STAMP}@example.com`;
const memberEmail = `ledger-member-${STAMP}@example.com`;
const teamName = `Ledger team ${STAMP}`;

const G_ADMIN: View[] = [
  { slug: 'admin-users', route: '/admin/users', ready: '[data-user-email]', focus: '[data-user-email] button',
    hover: '[data-user-email]', error: GAP('every control acts on a real account; none takes input the server rejects without side effects'),
    empty: NA('always lists at least the signed-in admin') },
  { slug: 'admin-invites', route: '/admin/invites', ready: '#invite-ttl', focus: '#invite-ttl',
    hover: 'form:has(#invite-ttl) button[type=submit]',
    // #invite-ttl is a <select> of fixed lifetimes and the form has no other
    // field: nothing out of range can be submitted.
    error: NA('the form is one fixed list of lifetimes; no input it takes can be refused'),
    empty: 'pre' },
  { slug: 'admin-teams', route: '/admin/teams', ready: '#team-name', focus: '#team-name', hover: '#admin-teams [data-team-id]',
    error: badInput([['#team-name', teamName]], 'form[action="/admin/teams"] button[type=submit]', 'a team name already taken'),
    empty: 'pre' },
  { slug: 'account-teams', route: '/account/teams', ready: ':is(#account-teams li, #account-teams-none)', empty: 'pre' },
  { slug: 'account-passkeys', route: '/account/passkeys', ready: '#passkey-add', focus: '#passkey-add',
    error: GAP('adding a passkey needs a WebAuthn authenticator; no failure is reachable without one'),
    empty: NA('the default is already the empty state (no passkey added)') },
  { slug: 'team-detail', route: '/teams/{team}', ready: '#team-members', focus: '#member-email', hover: '#team-members [data-member-id]',
    error: badInput([['#member-email', 'nobody-ledger@example.com']], 'form:has(#member-email) button[type=submit]', 'adding an email with no account'),
    empty: NA('a team always has its manager') },
  { slug: 'team-chief', route: '/teams/{team}/chief', ready: '#team-chief-status', error: failedRead('/teams/999999/chief'),
    empty: NA('a status page') },
  { slug: 'team-connectors', route: '/teams/{team}/connectors', ready: '#team-connector-requests', error: failedRead('/teams/999999/connectors'),
    empty: NA('the default is already the empty state (a new team has no requests)') },
  { slug: 'team-hosts', route: '/teams/{team}/hosts', ready: ':is(#team-host-tokens-none, #team-host-tokens li, #team-hosts-off)',
    error: failedRead('/teams/999999/hosts'), empty: NA('the default is already the empty state (a new team has no host tokens)') },
  { slug: 'team-officers', route: '/teams/{team}/officers', ready: '#type-key-new', focus: '#type-key-new',
    error: badInput([['#type-key-new', 'Bad Key!'], ['#type-name-new', 'Ledger type'], ['#type-charter-new', 'Summarise the queue.']],
      'form:has(#type-key-new) button[type=submit]', 'a type key with capitals and punctuation'),
    empty: NA('the default is already the empty state (a new team has no officer types)') },
  { slug: 'team-plugins', route: '/teams/{team}/plugins', ready: ':is(#team-plugins-none, #team-plugins li, #team-plugins-off)',
    error: failedRead('/teams/999999/plugins'), empty: NA('the default is already the empty state (a new team has no plugins)') },
];

const PUBLIC_EMPTY = NA('signed out: no per-user data');

async function capturePublic(browser: Browser, v: View) {
  for (const [vp, use] of VPS) {
    const ctx = await browser.newContext({ ...use, storageState: EMPTY_STATE });
    try {
      await captureView({ page: await ctx.newPage(), origin: G, vp }, v);
    } finally {
      await ctx.close();
    }
  }
}

function linkRoute(link: string): string {
  const u = new URL(link);
  return u.pathname + u.hash;
}

// --- transcript for the fake host ----------------------------------------------

const rec = (o: object) => JSON.stringify(o) + '\n';
const pmt = (t: string) => rec({ type: 'user', promptId: 'p', origin: { kind: 'human' }, message: { role: 'user', content: t } });
const rpl = (t: string) => rec({ type: 'assistant', message: { content: [{ type: 'text', text: t }] } });
const tu = (id: string, name: string, cmd: string) =>
  rec({ type: 'assistant', message: { content: [{ type: 'tool_use', id, name, input: { command: cmd, description: 'Run' } }] } });
const tr = (id: string, out: string) =>
  rec({ type: 'user', promptId: 'p', message: { content: [{ type: 'tool_result', tool_use_id: id, content: out, is_error: false }] } });

let trDir = '';
function mkTranscript(): string {
  trDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ledger-tr-'));
  const p = path.join(trDir, `tr-${STAMP}.jsonl`);
  fs.writeFileSync(p,
    pmt('list the files') + rpl('One moment.') +
    tu('tu_ls', 'Bash', 'ls -la /srv') + tr('tu_ls', 'alpha\nbeta\ngamma') +
    rpl('Three files: alpha, beta, gamma.') +
    pmt('run the tests') + tu('tu_test', 'Bash', 'go test ./...'),
  );
  return p;
}

// --- the run -------------------------------------------------------------------

test.describe('ui-ledger capture', () => {
  test.beforeAll(async () => {
    test.setTimeout(300_000);
    // The same guard as capture/screenshots.spec.ts: every database name the
    // DSN carries (its path, ?dbname=, ?database=) must be an e2e one.
    const u = new URL(dsn);
    const names = [u.pathname.slice(1), ...u.searchParams.getAll('dbname'), ...u.searchParams.getAll('database')];
    for (const name of names) expect(name, 'the ledger runs only against an *_e2e database').toMatch(/_e2e$/);
    execFileSync('go', ['build', '-tags', 'e2emirror', '-o', path.join(binDir, 'muster-mirror-e2e'), './cmd/muster-mirror'], {
      cwd: repoRoot, stdio: 'inherit',
    });
    await rig.start();
    await rig.startHost({ MUSTER_MIRROR_E2E_SESSIONS: 'main,scratch', MUSTER_MIRROR_E2E_CLAUDE: 'main=' + mkTranscript() });

    // An officer bound to nothing it must reach: its page draws from the database.
    officerId = `e2e-ledger-o-${STAMP}:main`;
    const or = await fetch(`${P}/api/officers/declared`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ policy: { starter_prompts: ['What are you working on?', 'What is waiting on me?', 'What did you do today?'] }, id: officerId, name: 'Ledger Officer', charter: 'Summarise the queue. Never post.', runtime: 'auto', mode: 'shadow' }),
    });
    expect(or.status, `declare officer: ${(await or.text()).slice(0, 200)}`).toBe(201);
    morningDate = gorun('./e2e/morningfix', 'seed', '1');
    const tResp = await fetch(`${P}/api/tasks`, { headers: { Authorization: `Bearer ${hookToken}` } });
    const tasks = (tResp.ok ? await tResp.json() : []) as { id: number }[];
    taskId = tasks.length > 0 ? tasks[0].id : 1;
    const an = `ledger-ask-${STAMP}`;
    gorun('./e2e/pluginfix', 'agent', '1', an, `tok-${STAMP}`);
    askId = gorun('./e2e/pluginfix', 'ask', '1', an, 'Which version should we ship?', 'v1', 'v2');
    pageId = Number(gorun('./e2e/pagesfix', 'titled', '1', `LedgerPg-${STAMP}`));

    // The empty-state server: the same features over a fresh database.
    const emptyDSN = gorun('./e2e/emptydb');
    emptyServer = await startServer(versionTerm, EMPTY_PORT, {
      DATABASE_URL: emptyDSN,
      MUSTER_MIRROR: '1',
      ...FEATURES,
      MUSTER_CONNECT_PORT: String(EMPTY_CONNECT),
      MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${EMPTY_CONNECT}`,
    });
  });

  test.afterAll(async () => {
    try { gorun('./e2e/morningfix', 'clear', '1'); } catch {}
    if (trDir) fs.rmSync(trDir, { recursive: true, force: true });
    await emptyServer?.stop();
    await rig.stop();
  });

  for (const [vp, use] of VPS) {
    test.describe(`${vp} views`, () => {
      test.use({ ...use, storageState: EMPTY_STATE });
      for (const v of PV) {
        test(v.slug, async ({ page }) => {
          test.setTimeout(240_000);
          if (v.slug !== 'login') await signIn(page, P);
          if (v.slug.startsWith('mirror-')) await rig.waitListed(page, 'data-mirror-claude');
          await captureView({ page, origin: P, vp }, v);
        });
      }
    });
  }

  for (const s of SBS) {
    test.describe(`sidebar ${s.slug} ${s.vp}`, () => {
      test.use({ ...USE[s.vp], storageState: EMPTY_STATE });
      test(s.slug, async ({ page }) => {
        test.setTimeout(180_000);
        await signIn(page, P);
        await captureSidebar(page, s);
      });
    });
  }

  // 🔴 LAST: the claim binds user 1 to a GoTrue identity; afterAll unbinds it.
  test.describe('gotrue mode', () => {
    test.use({ storageState: EMPTY_STATE });
    const compose = path.join(e2eRoot, 'gotrue', 'compose.yml');
    const composeEnv = {
      ...process.env,
      MUSTER_E2E_GOTRUE_PROJECT: `muster-e2e-gotrue-${G_GOTRUE}`,
      MUSTER_E2E_GOTRUE_PORT: String(G_GOTRUE),
      MUSTER_E2E_GOTRUE_SITE: G,
      MUSTER_E2E_GOTRUE_PASSKEYS: 'true',
    };
    let gserver: Running | undefined;

    test.beforeAll(async () => {
      test.setTimeout(300_000);
      execFileSync('docker', ['compose', '-f', compose, 'up', '-d', '--wait'], { env: composeEnv, stdio: 'inherit' });
      execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: genv() });
      gserver = await startServer(versionA, G_MAIN, {
        MUSTER_AUTH_MODE: 'gotrue',
        MUSTER_DIRECT_CLIENTS: '1',
        MUSTER_GOTRUE_URL: G_GOTRUE_URL,
        MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
        MUSTER_BROWSER_PORT: String(G_BROWSER),
        MUSTER_PUBLIC_URL: G,
        MUSTER_PLUGINS: '1',
        MUSTER_PLUGIN_ORIGINS: ZONE,
        MUSTER_OFFICERS: '[]',
        MUSTER_MIRROR: '1',
        MUSTER_CONNECTOR_ENCRYPTION_KEY: KEY,
        MUSTER_CONNECT_PORT: String(G_CONNECT),
        MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${G_CONNECT}`,
      });
    });

    test.afterAll(async () => {
      await gserver?.stop();
      try { execFileSync('docker', ['compose', '-f', compose, 'down', '-v'], { env: composeEnv, stdio: 'inherit' }); } catch (e) { console.log(`[ledger] compose down: ${msg(e)}`); }
      try { execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: genv() }); } catch (e) { console.log(`[ledger] accounts reset: ${msg(e)}`); }
    });

    test('admin, team and token pages', async ({ browser }) => {
      test.setTimeout(1_500_000);
      const step = async (what: string, fn: () => Promise<void>) => {
        try { await fn(); } catch (e) { console.log(`[ledger] gotrue step "${what}" failed: ${msg(e)}`); fs.appendFileSync(path.join(runDir!, 'findings.tsv'), `#gotrue-step\t${what}\t${msg(e)}\n`); }
      };

      // 1. The claim page, with a real claim link, before it is used.
      const claim = execFileSync(serverBinary(versionA), ['invite', '--claim-admin'], {
        env: { ...genv(), MUSTER_PUBLIC_URL: G, MUSTER_GOTRUE_URL: G_GOTRUE_URL, MUSTER_GOTRUE_JWT_SECRET: gotrueSecret },
      }).toString().trim();
      await step('auth-claim', () => capturePublic(browser, {
        slug: 'auth-claim', route: linkRoute(claim), ready: '#claim-email', focus: '#claim-email', hover: 'form button[type=submit]',
        error: bogusToken('/auth/claim#ledger-not-a-real-token', [['#claim-email', 'someone@example.com'], ['#claim-password', ADMIN_PW], ['#claim-password2', ADMIN_PW]]),
        empty: PUBLIC_EMPTY,
      }));

      // 2. Claim it: the admin, signed in at each size.
      const dctx = await browser.newContext({ ...DT_USE, storageState: EMPTY_STATE });
      const mctx = await browser.newContext({ ...MB_USE, storageState: EMPTY_STATE });
      const dp = await dctx.newPage();
      const mp = await mctx.newPage();
      await dp.goto(claim);
      await dp.fill('#claim-email', adminEmail);
      await dp.fill('#claim-password', ADMIN_PW);
      await dp.fill('#claim-password2', ADMIN_PW);
      await Promise.all([dp.waitForURL(landedHome(G), { timeout: 30_000 }), dp.click('button[type=submit]')]);
      await mp.goto(G + '/login');
      await mp.fill('#muster-email', adminEmail);
      await mp.fill('#muster-password', ADMIN_PW);
      await Promise.all([mp.waitForURL(landedHome(G), { timeout: 30_000 }), mp.click('button[type=submit]')]);
      const admins: [Vp, Page][] = [['desktop', dp], ['mobile', mp]];
      const extra: import('@playwright/test').BrowserContext[] = [];
      if (WIDTHS) {
        // The widths pass: the same admin signed in at every width (dp is 1440, mp 390).
        admins.length = 0;
        admins.push(['390', mp], ['1440', dp]);
        for (const vp of ['820', '2560'] as Vp[]) {
          const ctx = await browser.newContext({ ...USE[vp], storageState: EMPTY_STATE });
          extra.push(ctx);
          const p = await ctx.newPage();
          await p.goto(G + '/login');
          await p.fill('#muster-email', adminEmail);
          await p.fill('#muster-password', ADMIN_PW);
          await Promise.all([p.waitForURL(landedHome(G), { timeout: 30_000 }), p.click('button[type=submit]')]);
          admins.push([vp, p]);
        }
      }

      // 3. The empty states: before the first invite or team exists.
      for (const [vp, page] of WIDTHS ? [] : admins) {
        for (const v of G_ADMIN.filter((x) => x.empty === 'pre')) {
          await attempt({ page, origin: G, vp }, v, 'empty', path.join(vdir(v.slug), `empty-${vp}.png`), async () => {
            await open({ page, origin: G, vp }, v.route, v);
            return 'before the first invite and team existed';
          });
        }
      }

      // 4. A team the admin manages (through the admin page's own form).
      await step('make team', async () => {
        await dp.goto(G + '/admin/teams');
        await dp.fill('#team-name', teamName);
        await dp.selectOption('#team-manager', { label: adminEmail });
        await Promise.all([dp.waitForURL(G + '/admin/teams'), dp.click('form[action="/admin/teams"] button[type=submit]')]);
        teamId = (await dp.locator('#admin-teams [data-team-id]', { has: dp.locator('[data-team-name]', { hasText: teamName }) }).getAttribute('data-team-id')) ?? '';
        expect(teamId).toMatch(/^\d+$/);
      });

      // 5. An invite link; its page; redeemed by a member.
      const mkInvite = async () => {
        await dp.goto(G + '/admin/invites');
        await dp.getByRole('button', { name: 'Create link' }).click();
        return dp.locator('#once-link').inputValue();
      };
      let invite = '';
      await step('make invite', async () => { invite = await mkInvite(); });
      if (invite) {
        await step('invite-page', () => capturePublic(browser, {
          slug: 'invite-page', route: linkRoute(invite), ready: '#invite-email', focus: '#invite-email', hover: 'form button[type=submit]',
          error: bogusToken('/invite#ledger-not-a-real-token', [['#invite-email', 'someone@example.com'], ['#invite-name', 'Someone'], ['#invite-password', ADMIN_PW], ['#invite-password2', ADMIN_PW]]),
          empty: PUBLIC_EMPTY,
        }));
        await step('redeem invite', async () => {
          const ctx = await browser.newContext({ ...DT_USE, storageState: EMPTY_STATE });
          const p = await ctx.newPage();
          await p.goto(invite);
          await p.fill('#invite-email', memberEmail);
          await p.fill('#invite-name', 'Ledger Member');
          await p.fill('#invite-password', ADMIN_PW);
          await p.fill('#invite-password2', ADMIN_PW);
          await Promise.all([p.waitForURL((u) => !u.pathname.startsWith('/invite'), { timeout: 30_000 }), p.click('button[type=submit]')]);
          await ctx.close();
        });
      }
      await step('second invite (left pending)', async () => { await mkInvite(); });

      // 6. A password-reset link for the member; its page.
      let reset = '';
      await step('make reset link', async () => {
        await dp.goto(G + '/admin/users');
        await dp.locator(`[data-user-email="${memberEmail}"]`).getByRole('button', { name: 'Reset link' }).click();
        reset = await dp.locator('#once-link').inputValue();
      });
      if (reset) {
        await step('auth-reset', () => capturePublic(browser, {
          slug: 'auth-reset', route: linkRoute(reset), ready: '#reset-password', focus: '#reset-password', hover: 'form button[type=submit]',
          error: bogusToken('/auth/reset#ledger-not-a-real-token', [['#reset-password', ADMIN_PW + '-new'], ['#reset-password2', ADMIN_PW + '-new']]),
          empty: PUBLIC_EMPTY,
        }));
      }

      // 7. The member joins the team, so its page lists two people.
      await step('add member to team', async () => {
        await dp.goto(G + `/teams/${teamId}`);
        await dp.fill('#member-email', memberEmail);
        await Promise.all([dp.waitForLoadState('load'), dp.click('form:has(#member-email) button[type=submit]')]);
      });

      // 8. The signed-in admin's pages, at each size.
      for (const [vp, page] of admins) {
        for (const v of G_ADMIN) {
          if (v.route.includes('{team}') && !teamId) {
            note(v.slug, vp, 'default', 'gap', 'the team could not be made');
            continue;
          }
          await step(`${v.slug} ${vp}`, () => captureView({ page, origin: G, vp }, v));
        }
      }
      await dctx.close();
      await mctx.close();
      for (const ctx of extra) await ctx.close();
    });
  });
});
