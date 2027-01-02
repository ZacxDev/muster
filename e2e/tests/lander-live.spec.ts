import { execFileSync } from 'node:child_process';
import { generateKeyPairSync } from 'node:crypto';
import type { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, hookToken, landerLivePort, password, repoRoot, versionA } from '../lib/env';
import { startServer, Running } from '../lib/server';

// THE LANDER'S PAGE FOLLOWS THE LANDER (internal/api lander_live.go,
// internal/ui lander_live.go), on a phone, against a real muster-server:
// without a reload, and without getting in the way of who reads it.
//
// The changes are fixture rows (e2e/landerfix): the server reaches no GitHub
// (its proxy is a closed port), so its own passes change nothing. What changes
// here changes through the server's own doors, as a session, a reviewer's run
// and the owner do.
//
// 🔴 RED AT THE BASE: the page had no stream, and showed what it was loaded with.

const origin = `http://localhost:${landerLivePort}`;
const reviewKey = 'e2e-review-key-not-a-real-one-0123456789';
let server: Running | undefined;

const fix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/landerfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } });
const appKey = generateKeyPairSync('rsa', { modulusLength: 2048 }).privateKey.export({ type: 'pkcs1', format: 'pem' }).toString();
const start = () =>
  startServer(versionA, landerLivePort, {
    MUSTER_LANDER: JSON.stringify({ repo: 'acme/widgets', owner_id: 1, app_id: 1, workflow: '.github/workflows/ci.yml', required_jobs: ['gate'], mode: 'on' }),
    MUSTER_LANDER_APP_KEY: appKey,
    MUSTER_LANDER_REVIEW_KEY: reviewKey,
    HTTPS_PROXY: 'http://127.0.0.1:1',
  });

async function api(path: string, body: unknown = {}): Promise<any> {
  const r = await fetch(origin + path, { method: 'POST', headers: { Authorization: `Bearer ${hookToken}`, 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  const text = await r.text();
  expect(r.ok, `${path}: ${r.status} ${text}`).toBe(true);
  return JSON.parse(text);
}
const hold = (pr: number) => api(`/api/lander/changes/${pr}/hold`);

const row = (page: Page, pr: number) => page.getByTestId('lander-waiting').locator('li').filter({ has: page.getByText(`Change number ${pr}`, { exact: true }) });
const top = async (page: Page, pr: number) => Math.round((await row(page, pr).boundingBox())!.y);

// open loads the page and marks the document, so that a reload shows.
async function open(page: Page): Promise<void> {
  await page.goto(origin + '/lander');
  await page.evaluate(() => ((window as any).__same = true));
  await expect(row(page, 1)).toBeVisible();
}
const same = (page: Page) => page.evaluate(() => (window as any).__same === true);

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

test.beforeAll(async () => {
  test.setTimeout(180_000);
  fix('clear');
  server = await start();
});
test.beforeEach(async ({ page }) => {
  fix('seed', '8');
  await signIn(page, origin);
});
test.afterAll(async () => {
  try {
    fix('clear');
  } finally {
    await server?.stop();
  }
});

test('it follows a hold, a reviewer and a stop in every tab, and keeps the open details and the place', async ({ page, context }, info) => {
  const streams: string[] = [];
  // Whose page opened each: the one the sign-in landed on may still open its own.
  page.on('request', (r) => { if (r.url().endsWith('/events')) streams.push(new URL(r.headers()['referer']).pathname); });
  await open(page);
  const tab = await context.newPage();
  await open(tab);

  // Reading change 6, its details open, scrolled inside too.
  await row(page, 6).evaluate((el) => window.scrollTo(0, el.getBoundingClientRect().top + window.scrollY - 300));
  await row(page, 6).getByRole('button', { name: 'Details of this change' }).click();
  const sheet = row(page, 6).locator('[data-info-sheet]');
  await expect(sheet).toBeVisible();
  const before = await top(page, 6);
  const scrolled = await page.evaluate(() => window.scrollY);
  const tall = (await row(page, 1).boundingBox())!.height;

  await hold(1);
  await expect(row(page, 1).getByRole('button', { name: 'Let this version go on', includeHidden: true })).toHaveCount(1, { timeout: 3000 });
  await expect(row(tab, 1).getByRole('button', { name: 'Let this version go on' })).toBeVisible({ timeout: 3000 });
  expect((await row(page, 1).boundingBox())!.height, 'CONTROL: what changed is taller, and above what is read').toBeGreaterThan(tall + 20);
  expect(Math.abs((await top(page, 6)) - before), 'what is read stays where it is').toBeLessThanOrEqual(1);
  expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(scrolled);
  await expect(sheet).toBeVisible();

  // Each review is handed out oldest first: change 1 is held, so 2 … 6.
  for (let pr = 2; pr <= 6; pr++) {
    const { review } = await api('/api/lander/reviews/claim', { key: reviewKey, vendor: 'claude' });
    await api(`/api/lander/reviews/${review.id}/verdict`, { key: reviewKey, lease: review.lease, verdict: JSON.stringify({ verdict: 'approve', summary: `Read number ${pr}.`, findings: [] }) });
  }
  await expect(sheet).toContainText('Read number 6.', { timeout: 3000 });
  await expect(sheet).toBeVisible();
  expect(Math.abs((await top(page, 6)) - before)).toBeLessThanOrEqual(1);

  await api('/api/lander/stop');
  await expect(page.locator('[data-lander-head]')).toHaveText('Stopped', { timeout: 3000 });
  await expect(sheet).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(sheet).toBeHidden();
  expect(await same(page), 'it was never loaded again').toBe(true);
  expect(streams.filter((p) => p === '/lander'), 'one stream').toHaveLength(1);
  await page.screenshot({ path: info.outputPath('lander-phone.png') });
});

test('a button under the finger stays what it is until the finger is up', async ({ page }) => {
  await open(page);
  const button = row(page, 2).getByRole('button', { name: 'Hold' });
  await button.scrollIntoViewIfNeeded();
  const box = (await button.boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  const place = await row(page, 2).boundingBox(); // not the button's: it shrinks a little while it is pressed
  await page.mouse.down();
  const reads: string[] = [];
  page.on('response', (r) => { if (r.url().endsWith('/lander/live')) reads.push(r.url()); });
  await hold(1);
  await page.waitForTimeout(700); // an update is there within a few ms; nothing says "none was drawn"
  expect(await row(page, 2).boundingBox()).toEqual(place);
  await expect(row(page, 1).getByRole('button', { name: 'Hold' })).toBeVisible();
  expect(reads).toHaveLength(0);
  await page.mouse.move(5, box.y); // let go beside it: no press
  await page.mouse.up();
  await expect(row(page, 1).getByRole('button', { name: 'Let this version go on' })).toBeVisible({ timeout: 3000 });
  expect(await same(page)).toBe(true);
});

test('a press that begins as its button is moved there is not taken', async ({ page }) => {
  await open(page);
  // Each press is made in the page: at the very moment the update is drawn,
  // and again a while after.
  await page.evaluate(() => {
    const w = window as any;
    w.sent = 0;
    window.addEventListener('submit', (e) => { e.preventDefault(); w.sent++; });
    w.pressHold = () => {
      const b = document.querySelector('[data-testid="lander-waiting"] li:nth-child(2) [data-lander-do="hold"]')!;
      b.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
      b.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, button: 0 }));
      b.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }));
    };
    new MutationObserver((_, o) => { o.disconnect(); w.pressHold(); w.drawn = true; }).observe(document.getElementById('lander-live')!, { childList: true, subtree: true });
  });
  await hold(1);
  await page.waitForFunction(() => (window as any).drawn);
  expect(await page.evaluate(() => (window as any).sent)).toBe(0);
  await page.waitForTimeout(400); // past landerSettleMs
  await page.evaluate(() => (window as any).pressHold());
  expect(await page.evaluate(() => (window as any).sent), 'CONTROL: the same press later is taken').toBe(1);
});

test('on a page that changes all the time the second press is taken', async ({ page }) => {
  // Ten changes a second, each of which moves the button, and answers that take
  // longer than that.
  await page.addInitScript(() => {
    const w = window as any, ES = window.EventSource, real = window.fetch;
    w.sent = w.draws = w.taps = 0;
    const Wrapped = function (url: string) { return (w.stream = new ES(url)); } as unknown as typeof EventSource;
    Wrapped.prototype = ES.prototype;
    window.EventSource = Wrapped;
    window.fetch = async function (this: unknown, ...a: Parameters<typeof fetch>) {
      const r = await real.apply(this, a);
      if (!String(a[0]).endsWith('/lander/live')) return r;
      await new Promise((ok) => setTimeout(ok, 250));
      const html = (await r.text()).replace('data-lander-line>', 'data-lander-line>' + 'It moves.<br>'.repeat(1 + (++w.draws % 2)));
      return new Response(html, { status: r.status });
    } as typeof fetch;
    window.addEventListener('submit', (e) => { e.preventDefault(); w.sent++; });
  });
  await open(page);
  const got = await page.evaluate(async () => {
    const w = window as any, wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
    setInterval(() => w.stream.dispatchEvent(new MessageEvent('lander.changed', { data: '{"id":""}' })), 100);
    const moved = () => new Promise<void>((r) => new MutationObserver((_, o) => { o.disconnect(); r(); }).observe(document.getElementById('lander-live')!, { childList: true, subtree: true }));
    const press = () => {
      const b = document.querySelector('[data-testid="lander-waiting"] li:nth-child(2) [data-lander-do="hold"]')!;
      for (const t of ['pointerdown', 'pointerup']) b.dispatchEvent(new PointerEvent(t, { bubbles: true, button: 0 }));
      b.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }));
    };
    await moved();
    await moved();
    press();
    const first = w.sent;
    await wait(700);
    press();
    const second = w.sent, then = w.draws;
    await wait(2500);
    return { first, second, goesOn: w.draws > then };
  });
  expect(got).toEqual({ first: 0, second: 1, goesOn: true });
});

// rewritten has the page read `html` with each pair replaced, and no event of the
// server's, until told: then it hears one.
async function rewritten(page: Page, pairs: () => [RegExp, string][]): Promise<() => Promise<void>> {
  await page.addInitScript(() => {
    const ES = window.EventSource, w = window as any;
    const Wrapped = function (url: string) { return (w.stream = new ES(url)); } as unknown as typeof EventSource;
    Wrapped.prototype = ES.prototype;
    window.EventSource = Wrapped;
    w.sent = [];
    window.addEventListener('submit', (e) => { e.preventDefault(); w.sent.push(String(new URLSearchParams(new FormData(e.target as HTMLFormElement) as any))); });
  });
  await page.route(origin + '/lander/live', async (route) => {
    const r = await route.fetch();
    let body = await r.text();
    for (const [a, b] of pairs()) {
      expect(body, 'CONTROL: it is there to be replaced').toMatch(a);
      body = body.replace(a, b);
    }
    await route.fulfill({ response: r, body });
  });
  return () => page.evaluate(() => void (window as any).stream.dispatchEvent(new MessageEvent('lander.changed', { data: '{"id":""}' })));
}

test('a key pressed as what its button sends changes is not taken; any other is', async ({ page }) => {
  await hold(2);
  let pairs: [RegExp, string][] = [];
  const told = await rewritten(page, () => pairs);
  await open(page);
  const go = row(page, 2).getByRole('button', { name: 'Let this version go on' });
  const sent = () => page.evaluate(() => (window as any).sent as string[]);
  await go.focus();
  await page.keyboard.press('Enter');
  await page.keyboard.press('Space');
  expect(await sent(), 'CONTROL: keys press it').toHaveLength(2);

  // Each press below is made in the page, at the moment the update is drawn.
  const atDraw = () => page.evaluate(() => {
    const w = window as any;
    w.sent = [];
    w.drawn = new Promise<void>((done) => new MutationObserver((_, o) => {
      o.disconnect();
      const b = document.activeElement!;
      b.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
      b.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 0 }));
      b.dispatchEvent(new KeyboardEvent('keyup', { key: 'Enter', bubbles: true }));
      done();
    }).observe(document.getElementById('lander-live')!, { childList: true, subtree: true, attributes: true, characterData: true }));
  });
  // It only moved: what is above grew.
  pairs = [[/data-lander-line>/, 'data-lander-line>It grew.<br>']];
  await atDraw();
  await told();
  await page.evaluate(() => (window as any).drawn);
  expect(await sent(), 'moved, but the focus went with it').toHaveLength(1);
  await page.waitForTimeout(100);
  // Another hold came to what it lets go.
  pairs.push([/name="records" value="(\d+)"/, 'name="records" value="$1,99999"']);
  await atDraw();
  await told();
  await page.evaluate(() => (window as any).drawn);
  expect(await sent(), 'it sends another hold than was there').toEqual([]);
  await expect(go).toBeFocused();
  await page.waitForTimeout(400);
  await page.keyboard.press('Enter');
  const after = await sent();
  expect(after, 'the next one is taken').toHaveLength(1);
  expect(after[0]).toContain('%2C99999');
});

test('a key that pressed nothing is not held against a later press without one', async ({ page }) => {
  await hold(2);
  let pairs: [RegExp, string][] = [];
  const told = await rewritten(page, () => pairs);
  await open(page);
  const go = row(page, 2).getByRole('button', { name: 'Let this version go on' });
  pairs = [[/name="records" value="(\d+)"/, 'name="records" value="$1,99999"']];
  // A key that presses no button, at the moment what it sends changes.
  await go.focus();
  await page.evaluate(() => {
    (window as any).drawn = new Promise<void>((done) => new MutationObserver((_, o) => {
      o.disconnect();
      for (const t of ['keydown', 'keyup']) document.activeElement!.dispatchEvent(new KeyboardEvent(t, { key: 'Shift', bubbles: true }));
      done();
    }).observe(document.getElementById('lander-live')!, { childList: true, subtree: true, attributes: true }));
  });
  await told();
  await page.evaluate(() => (window as any).drawn);
  await page.waitForTimeout(600);
  // As a screen reader presses: a click with no key and no finger.
  await go.evaluate((b) => (b as HTMLElement).click());
  expect(await page.evaluate(() => (window as any).sent)).toHaveLength(1);
});

const needs = (page: Page) => page.getByTestId('lander-needs').locator('li');
const yes = 'Yes, it may change the checks';

test("its owner's yes carries the question that is on the page, and a question that changes as it is pressed is not answered", async ({ page }) => {
  fix('question', '2', '4:0', 'The first sentence.');
  await open(page);
  // Whatever changes in the page, what is read and what each button would send
  // are looked at together.
  await page.evaluate((yes) => {
    const w = window as any, list = document.getElementById('lander-live')!;
    w.sent = [];
    window.addEventListener('submit', (e) => { e.preventDefault(); w.sent.push(new FormData(e.target as HTMLFormElement).get('shown')); });
    const look = () => {
      const li = list.querySelector('[data-testid="lander-needs"] li')!;
      const shown = [...li.querySelectorAll<HTMLInputElement>('input[name="shown"]')].map((i) => i.value);
      return li.querySelector('[data-lander-line]')!.textContent + ' | ' + [...new Set(shown)].join(' and ') + ' | ' + shown.length;
    };
    w.press = () => {
      const b = [...list.querySelectorAll('button')].find((x) => x.textContent === yes)!;
      b.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0, buttons: 1 }));
      b.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, button: 0 }));
      b.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }));
    };
    w.seen = [look()];
    new MutationObserver(() => {
      const now = look();
      if (now === w.seen[w.seen.length - 1]) return;
      w.seen.push(now);
      w.press();
    }).observe(list, { childList: true, subtree: true, attributes: true, characterData: true });
  }, yes);
  fix('question', '2', '4:0,4:1', 'The first sentence. And a second one.');
  await hold(1); // the server writes, and looks
  await expect(needs(page)).toContainText('And a second one.', { timeout: 3000 });
  expect(await page.evaluate(() => (window as any).seen)).toEqual(['The first sentence. | 4:0 | 2', 'The first sentence. And a second one. | 4:0,4:1 | 2']);
  expect(await page.evaluate(() => (window as any).sent), 'pressed as it changed').toEqual([]);
  await page.waitForTimeout(400);
  await page.evaluate(() => (window as any).press());
  expect(await page.evaluate(() => (window as any).sent)).toEqual(['4:0,4:1']);
});

test('a yes to a question that has changed meanwhile is refused, and the page shows the one there is', async ({ page }) => {
  fix('question', '2', '4:0', 'The first sentence.');
  await open(page);
  await page.route(origin + '/lander/live', (route) => route.abort());
  fix('question', '2', '4:0,4:1', 'The first sentence. And a second one.');
  await needs(page).getByRole('button', { name: yes }).click();
  await page.waitForURL(origin + '/lander?said=question');
  await page.unroute(origin + '/lander/live');
  await expect(page.getByRole('alert')).toHaveText('This question has changed. Read it again.');
  await expect(needs(page)).toContainText('And a second one.');
  await expect(needs(page).locator('input[name="shown"]').first()).toHaveValue('4:0,4:1');
  // And it follows from there, what it was told still there.
  fix('question', '2', '4:2', 'Another one altogether.');
  await hold(1);
  await expect(needs(page)).toContainText('Another one altogether.', { timeout: 3000 });
  await expect(needs(page).locator('input[name="shown"]').first()).toHaveValue('4:2');
  await expect(page.getByRole('alert')).toHaveText('This question has changed. Read it again.');
});

test('a press as new findings or another reason come under its button is not taken', async ({ page }) => {
  let pairs: [RegExp, string][] = [];
  const told = await rewritten(page, () => pairs);
  await open(page);
  const pressAtDraw = async (pr: number, more: [RegExp, string]) => {
    pairs = [...pairs, more];
    const button = await row(page, pr).getByRole('button', { name: 'Hold' }).elementHandle();
    await button!.evaluate((b) => {
      const w = window as any, was = b.getBoundingClientRect();
      w.sent = [];
      w.press = () => {
        b.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0, buttons: 1 }));
        b.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, button: 0 }));
        b.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }));
      };
      w.drawn = new Promise<number>((done) => new MutationObserver((_, o) => {
        o.disconnect();
        w.press();
        done(Math.abs(b.getBoundingClientRect().top - was.top));
      }).observe(document.getElementById('lander-live')!, { childList: true, subtree: true, attributes: true, characterData: true }));
    });
    await told();
    expect(await page.evaluate(() => (window as any).drawn), 'CONTROL: it did not move').toBe(0);
    const now = await page.evaluate(() => (window as any).sent.length);
    await page.waitForTimeout(2200); // the page stands still, then follows again
    await page.evaluate(() => (window as any).press());
    return [now, await page.evaluate(() => (window as any).sent.length)];
  };
  const inRow = (pr: number, was: string) => new RegExp(`(Change number ${pr}<[^]*?)${was}`);
  expect(await pressAtDraw(2, [inRow(2, 'Review round 1'), '$1Review round 2']), 'in the details').toEqual([0, 1]);
  expect(await pressAtDraw(3, [inRow(3, 'Two reviewers are reading it'), '$1One reviewer is reading it']), 'the reason').toEqual([0, 1]);
  // CONTROL: of another row, it is none of this button's business.
  expect(await pressAtDraw(4, [inRow(5, 'Review round 1'), '$1Review round 2']), 'another row').toEqual([1, 2]);
});

test('a page that is wrong and never told corrects itself, but not under a finger', async ({ page }) => {
  let streams = 0;
  await page.clock.install();
  await page.addInitScript(() => {
    const on = EventSource.prototype.addEventListener;
    EventSource.prototype.addEventListener = function (this: EventSource, name: string, ...rest: any[]) {
      // Nor the heartbeat: after the clock's jump a stream that had one is replaced.
      if (name !== 'lander.changed' && name !== 'muster.ping') (on as any).call(this, name, ...rest);
    } as any;
  });
  page.on('request', (r) => { if (r.url().endsWith('/events') && new URL(r.headers()['referer']).pathname === '/lander') streams++; });
  await open(page);
  const wrong = () => expect(row(page, 1).locator('[data-lander-holds]')).toHaveCount(0);
  await hold(1);
  await page.waitForTimeout(700);
  await wrong(); // CONTROL: it was not told
  const button = (await row(page, 2).getByRole('button', { name: 'Hold' }).boundingBox())!;
  await page.mouse.move(button.x + 10, button.y + 10);
  await page.mouse.down();
  await page.clock.fastForward(61_000);
  await page.waitForTimeout(700);
  await wrong();
  await page.mouse.move(5, button.y);
  await page.mouse.up();
  await expect(row(page, 1).locator('[data-lander-holds]')).toHaveCount(1, { timeout: 5000 });
  await hold(3);
  await page.clock.fastForward(61_000);
  await expect(row(page, 3).locator('[data-lander-holds]')).toHaveCount(1, { timeout: 5000 });
  expect(streams, 'not by a new stream, which reads the page as well').toBe(1);
  expect(await same(page)).toBe(true);
});

test('a finger whose going up is never heard does not stop the page', async ({ page }) => {
  await open(page);
  await page.mouse.move(200, 300);
  await row(page, 2).evaluate((el) => el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0, buttons: 1 })));
  await hold(1);
  await page.waitForTimeout(700);
  await expect(row(page, 1).locator('[data-lander-holds]'), 'CONTROL: it waits for the finger').toHaveCount(0);
  await page.mouse.move(210, 310);
  await expect(row(page, 1).locator('[data-lander-holds]')).toHaveCount(1, { timeout: 5000 });
});

test('an update in the middle of "Confirm it\'s you" changes nothing of it, and what was pressed is sent', async ({ page }) => {
  await hold(2);
  // The page believes the sign-in is an old one.
  await page.route(origin + '/lander', async (route) => {
    const r = await route.fetch();
    await route.fulfill({ response: r, body: (await r.text()).replace(/data-fresh-for="\d+"/, 'data-fresh-for="0"') });
  });
  await open(page);
  await row(page, 2).getByRole('button', { name: 'Let this version go on' }).click();
  const dialog = page.locator('#term-confirm');
  await expect(dialog).toBeVisible();
  await hold(1);
  await page.locator('#term-confirm-password').fill(password);
  await page.waitForTimeout(700);
  await expect(dialog).toBeVisible();
  await expect(page.locator('#term-confirm-password')).toHaveValue(password);
  await expect(row(page, 1).locator('[data-lander-holds]')).toHaveCount(0);
  const sent = page.waitForRequest((r) => r.url() === origin + '/lander/allow');
  await page.locator('#term-confirm-submit').click();
  expect((await sent).postData()).toMatch(/do=release&id=\d+&records=\d+/);
  await page.waitForURL(origin + '/lander');
  await expect(row(page, 2).locator('[data-lander-holds]')).toHaveCount(0);
  await expect(row(page, 1).locator('[data-lander-holds]')).toHaveCount(1);
});

test('a press on what changed meanwhile says so, and the page goes on following', async ({ page }) => {
  await hold(1);
  await open(page);
  await page.route(origin + '/lander/live', (route) => route.abort());
  const take = row(page, 1).getByRole('button', { name: 'Take it out' });
  await expect(take).toBeVisible();
  fix('seed', '8'); // the same pull requests, asked for anew
  await take.click();
  await page.waitForURL(origin + '/lander?said=changed');
  await page.unroute(origin + '/lander/live');
  await expect(page.getByRole('alert')).toHaveText('Something changed before you pressed that. This is how it is now.');
  await hold(3);
  await expect(row(page, 3).locator('[data-lander-holds]')).toHaveCount(1, { timeout: 3000 });
  await expect(page.getByRole('alert')).toHaveText('Something changed before you pressed that. This is how it is now.');
});

test('after the server was away it catches up by itself', async ({ page }) => {
  test.setTimeout(90_000);
  await open(page);
  // As behind a proxy, which answers 502 for a server that is away: that ends an
  // EventSource for good.
  let refused = 0;
  await page.route(origin + '/events', (route) => { refused++; return route.fulfill({ status: 502, body: 'bad gateway' }); });
  await server!.stop();
  fix('add', '9');
  await expect(row(page, 9), 'CONTROL: it cannot know yet').toHaveCount(0);
  await expect.poll(() => refused, { timeout: 15_000 }).toBeGreaterThan(0);
  server = await start();
  await page.unroute(origin + '/events');
  await expect(row(page, 9)).toHaveCount(1, { timeout: 30_000 });
  await hold(1);
  await expect(row(page, 1).locator('[data-lander-holds]'), 'it hears again').toHaveCount(1, { timeout: 20_000 });
  expect(await same(page)).toBe(true);
});
