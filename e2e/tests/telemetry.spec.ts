import http from 'node:http';
import { AddressInfo } from 'node:net';
import { test, expect } from '../lib/fixtures';
import { telemetryMetricsPort, telemetryPort } from '../lib/env';
import { MirrorRig, cc, entryMatches, mirroredEntries } from '../lib/mirrorhost';

// OPENING A SESSION, TRACED (docs/telemetry.md), against a REAL muster-server
// and a REAL muster-mirror (the e2emirror build: only tmux is faked), with
// tracing on in both and the browser's telemetry relayed same-origin.
//
// The receivers are this spec's own fakes: an OTLP/HTTP endpoint that keeps
// every export it is sent (both binaries export to it), and a Faro receiver
// behind muster's relay (MUSTER_FARO_UPSTREAM) that keeps every batch. The
// spec asserts on what ARRIVED there, not on what the page meant to send.

test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

interface Post {
  path: string;
  body: Buffer;
}

// receiver is a loopback HTTP server that keeps every POST.
async function receiver(status: number): Promise<{ url: string; posts: Post[]; close: () => Promise<void> }> {
  const posts: Post[] = [];
  const srv = http.createServer((req, res) => {
    const chunks: Buffer[] = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      posts.push({ path: req.url ?? '', body: Buffer.concat(chunks) });
      res.writeHead(status, { 'Content-Type': 'application/json' });
      res.end('{}');
    });
  });
  await new Promise<void>((r) => srv.listen(0, '127.0.0.1', () => r()));
  const { port } = srv.address() as AddressInfo;
  return { url: `http://127.0.0.1:${port}`, posts, close: () => new Promise((r) => srv.close(() => r())) };
}

let otlp: Awaited<ReturnType<typeof receiver>>;
let faro: Awaited<ReturnType<typeof receiver>>;
let rig: MirrorRig;

test.beforeAll(async () => {
  otlp = await receiver(200);
  faro = await receiver(202);
  rig = new MirrorRig(telemetryPort, 'e2e-otel', {
    OTEL_EXPORTER_OTLP_ENDPOINT: otlp.url,
    MUSTER_FARO_UPSTREAM: faro.url + '/collect',
    MUSTER_FARO_TRACING: '1',
    MUSTER_METRICS_PORT: String(telemetryMetricsPort),
  });
  await rig.start();
});

test.afterAll(async () => {
  await rig.stop();
  await otlp.close();
  await faro.close();
});

async function startHost(): Promise<void> {
  const tr = rig.transcript(cc.prompt('Synthetic question about the weather.') + cc.reply('Synthetic answer: it is sunny.'));
  await rig.startHost({ MUSTER_MIRROR_E2E_SESSIONS: 'main', MUSTER_MIRROR_E2E_CLAUDE: 'main=' + tr, OTEL_EXPORTER_OTLP_ENDPOINT: otlp.url });
}

// faroItems is every item of a kind (events, measurements) the relay
// delivered to the fake Faro receiver.
function faroItems(kind: 'events' | 'measurements' | 'exceptions' | 'logs'): Record<string, any>[] {
  const out: Record<string, any>[] = [];
  for (const p of faro.posts) {
    try {
      const b = JSON.parse(p.body.toString('utf8'));
      for (const it of b[kind] ?? []) out.push(it);
    } catch {
      // not a Faro batch
    }
  }
  return out;
}

// exportedBy is the OTLP exports that name service s (an OTLP/protobuf body
// carries its resource's strings as raw UTF-8).
function exportedBy(s: string): Buffer[] {
  return otlp.posts.filter((p) => p.path === '/v1/traces' && p.body.includes(Buffer.from(s))).map((p) => p.body);
}

test('the document names its server trace, and the open is one trace from the page to the host', async ({ page }) => {
  await startHost();
  await rig.login(page);
  await rig.waitListed(page, 'main');

  const resp = await page.goto(rig.origin + rig.viewPath('main'));
  expect(resp, 'the view page answered').toBeTruthy();
  // The document's own server span, for the page to join (Server-Timing),
  // and the server's phases beside it.
  const timing = (await resp!.headerValue('server-timing')) ?? '';
  const tp = /traceparent;desc="(00-([0-9a-f]{32})-[0-9a-f]{16}-0[01])"/.exec(timing);
  expect(tp, `the document's Server-Timing: ${timing}`).not.toBeNull();
  const traceId = tp![2];
  expect(timing).toMatch(/\bentry;dur=[\d.]+/);
  expect(timing).toMatch(/\btotal;dur=[\d.]+/);

  await expect(page.locator('#mv-log')).toContainText('Synthetic answer: it is sunny.');

  // The page's open: a measurement the relay delivered, ok, carrying the
  // marks of the open and the document's trace id.
  await expect
    .poll(() => faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view'), {
      message: 'the open measurement reached the Faro receiver through the relay',
      timeout: 15_000,
    })
    .not.toHaveLength(0);
  const open = faroItems('measurements').find((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view')!;
  expect(open.context.outcome).toBe('ok');
  expect(open.context.trace_id).toBe(traceId);
  for (const k of ['stream_connected_ms', 'first_paint_ms', 'usable_ms', 'total_ms']) {
    expect(typeof open.values[k], `the open measured ${k}`).toBe('number');
  }
  // 🔴 THE OPEN'S BREAKDOWN IS A CLOSED LEDGER: numbers under the names the
  // view marks (mirror_view.go), and context values that are closed words.
  // This first open of a fresh browser has no snapshot (a miss) and draws its
  // first batch. A name added, dropped or renamed fails here until the
  // ledger — and docs/telemetry.md — say so.
  expect(Object.keys(open.values).sort()).toEqual(
    [
      'batch_insert_end_ms', 'batch_insert_start_ms', 'dom_content_loaded_ms', 'first_batch_ops', 'first_frame_ms', 'first_paint_ms', 'load_ms',
      'snapshot_read_end_ms', 'snapshot_read_start_ms', 'socket_created_ms', 'stream_connected_ms', 'total_ms', 'usable_ms', 'warm_overlap',
    ].sort(),
  );
  for (const [k, v] of Object.entries(open.values)) expect(typeof v, `${k} is a number`).toBe('number');
  const v = open.values as Record<string, number>;
  expect(v.socket_created_ms, 'the socket was created once the snapshot read ended').toBeGreaterThanOrEqual(v.snapshot_read_end_ms);
  expect(v.first_frame_ms).toBeGreaterThanOrEqual(v.socket_created_ms);
  expect(v.batch_insert_end_ms).toBeGreaterThanOrEqual(v.batch_insert_start_ms);
  expect(v.first_paint_ms, 'first_paint is after the batch was inserted').toBeGreaterThanOrEqual(v.batch_insert_end_ms);
  expect(v.first_batch_ops, 'the first batch drew the conversation').toBeGreaterThan(0);
  // No warm pass ran during this open (on a view page warming waits for the
  // open); the forced case below reads ≥ 1 through the same field.
  expect(v.warm_overlap, 'no warm pass overlapped a plain open').toBe(0);
  expect(Object.keys(open.context).sort()).toEqual(['outcome', 'reopen', 'snapshot', 'trace_id', 'view']);
  expect(open.context.snapshot).toBe('miss');
  for (const [k, c] of Object.entries(open.context)) if (k !== 'trace_id') expect(c, `context ${k} is a closed word`).toMatch(/^[a-z_]{1,32}$/);
  // The span carries the same moments as events, and only muster.* words
  // beside the ids Faro itself stamps on every span.
  await expect.poll(() => spansNamed('open mirror_view').some((sp) => sp.traceId === traceId), { message: "the page's open span arrived, in the document's trace", timeout: 15_000 }).toBe(true);
  const span = spansNamed('open mirror_view').find((sp) => sp.traceId === traceId);
  const evNames = (span.events ?? []).map((e: any) => e.name);
  expect((span.attributes ?? []).find((a: any) => a.key === 'muster.warm_overlap')?.value?.intValue ?? (span.attributes ?? []).find((a: any) => a.key === 'muster.warm_overlap')?.value?.doubleValue, 'the span carries warm_overlap').toBeDefined();
  for (const n of ['snapshot_read_start', 'socket_created', 'first_frame', 'batch_insert_start', 'batch_insert_end', 'first_paint', 'usable']) {
    expect(evNames, `the open span has the ${n} event`).toContain(n);
  }
  // Faro's own: the session id, under both of its spellings (measured).
  const FARO_OWN = ['session.id', 'session_id'];
  for (const a of span.attributes ?? []) if (!FARO_OWN.includes(a.key)) expect(a.key, 'a span attribute is muster-named').toMatch(/^muster\./);
  expect((span.attributes ?? []).find((a: any) => a.key === 'muster.snapshot')?.value?.stringValue).toBe('miss');
  expect((span.attributes ?? []).find((a: any) => a.key === 'muster.hidden')?.value?.boolValue, 'a visible open is not flagged hidden').toBe(false);
  // 🔴 THE FARO BUNDLES LOADED AFTER THE OPEN, not in the head: their
  // resource entries start after the open was usable.
  const bundles = await page.evaluate(() =>
    performance.getEntriesByType('resource').filter((e) => /\/static\/vendor\/faro-/.test(e.name)).map((e) => e.startTime),
  );
  expect(bundles, 'both Faro bundles were loaded').toHaveLength(2);
  // usable_ms is the usable moment ROUNDED to a whole millisecond (faro.go's
  // report; this first open's t0 is the navigation start, the timeline a
  // resource's startTime is on), so it can sit up to 0.5 ms after the moment
  // itself: a bundle requested 0.3 ms after usable read 126.9 against 127.
  // Rounding the start the same way keeps the order exact — rounding is
  // monotonic, so a start at or after usable rounds to at least usable_ms.
  for (const t of bundles) expect(Math.round(t), `a Faro bundle was requested after the open was usable (start ${t})`).toBeGreaterThanOrEqual(v.usable_ms);
  // No transcript text reached the receiver (the page drew it: above).
  for (const p of faro.posts) expect(p.body.toString('utf8')).not.toContain('Synthetic answer');

  // Both binaries exported spans of THAT trace: the server's, and the
  // host's — the host learned the trace only from the watch frame, which
  // learned it from the socket's ?tp=, which the page took from the document.
  const id = Buffer.from(traceId, 'hex');
  await expect
    .poll(() => exportedBy('muster-mirror').some((b) => b.includes(id)), {
      message: "the host exported a span in the document's trace",
      timeout: 20_000,
    })
    .toBe(true);
  expect(exportedBy('muster-server').some((b) => b.includes(id)), "the server exported a span in the document's trace").toBe(true);

  // 🔴 NO QUERY STRING LEFT THE PAGE: the view's URL names its host and
  // session in the query, and no Faro batch carries it. POSITIVE CONTROL: a
  // fetch WITH a query does arrive — as a fetch span and as a resource entry
  // — each with its URL cut at the '?'. Without that, "no query anywhere" is
  // also what a page that sent no URLs at all would show.
  await page.evaluate(() => fetch('/ui/nav/agents?q=querysecret7'));
  await expect
    .poll(() => urlsSent().filter((u) => /\/ui\/nav\/agents$/.test(u.url)).map((u) => u.kind).sort().join(','), {
      message: 'a fetch span and a resource entry for /ui/nav/agents arrived, query cut',
      timeout: 20_000,
    })
    .toMatch(/resource.*span|span.*resource/);
  for (const p of faro.posts) {
    const body = p.body.toString('utf8');
    expect(body).not.toContain('session=main');
    expect(body).not.toContain('querysecret7');
  }
});

// spansNamed is every span of that name a delivered batch carried.
function spansNamed(name: string): any[] {
  const out: any[] = [];
  for (const p of faro.posts) {
    let b: any;
    try {
      b = JSON.parse(p.body.toString('utf8'));
    } catch {
      continue;
    }
    for (const rs of b.traces?.resourceSpans ?? []) for (const ss of rs.scopeSpans ?? []) for (const sp of ss.spans ?? []) if (sp.name === name) out.push(sp);
  }
  return out;
}

// urlsSent is every URL a delivered batch carried: each trace span's http.url /
// url.full, and each resource event's name — with which kind it came as.
function urlsSent(): { kind: string; url: string }[] {
  const out: { kind: string; url: string }[] = [];
  for (const p of faro.posts) {
    let b: any;
    try {
      b = JSON.parse(p.body.toString('utf8'));
    } catch {
      continue;
    }
    for (const rs of b.traces?.resourceSpans ?? []) {
      for (const ss of rs.scopeSpans ?? []) {
        for (const sp of ss.spans ?? []) {
          for (const a of sp.attributes ?? []) {
            if (a.key === 'http.url' || a.key === 'url.full') out.push({ kind: 'span', url: a.value?.stringValue ?? '' });
          }
        }
      }
    }
    for (const e of b.events ?? []) {
      if (e.name === 'faro.performance.resource' && e.attributes?.name) out.push({ kind: 'resource', url: e.attributes.name });
    }
  }
  return out;
}

test('a disconnect is reported with its reason, by the page and by the server', async ({ page }) => {
  await startHost();
  await rig.login(page);
  await rig.waitListed(page, 'main');
  await page.goto(rig.origin + rig.viewPath('main'));
  await expect(page.locator('#mv-log')).toContainText('Synthetic answer: it is sunny.');
  const before = faroItems('events').filter((e) => e.name === 'muster.session_disconnected').length;
  // The open ends when the drawn batch has been PAINTED (a frame after it is
  // in the document): until then a disconnect is the open's ('opening').
  // Measured: stopping the host the moment the text was in the DOM read
  // 'opening' 3 times in 4. One frame later the view is live.
  await page.evaluate(() => new Promise<void>((r) => requestAnimationFrame(() => setTimeout(r, 0))));

  // The host goes away while the view is live: the server ends the stream
  // with its reason, and the page reports why it disconnected.
  await rig.stopHost();
  await expect(page.locator('#mv-status')).toHaveText(/Disconnected/);
  await expect
    .poll(() => faroItems('events').filter((e) => e.name === 'muster.session_disconnected').slice(before), {
      message: 'the disconnect reached the Faro receiver through the relay',
      timeout: 15_000,
    })
    .not.toHaveLength(0);
  const ev = faroItems('events').filter((e) => e.name === 'muster.session_disconnected').slice(before)[0];
  expect(ev.attributes.view).toBe('mirror_view');
  expect(ev.attributes.reason).toBe('host_disconnected');
  expect(ev.attributes.phase).toBe('live');

  // The server counted the same end, by the same closed word — on its metrics
  // listener, the only one that serves /metrics.
  const metrics = await (await page.request.get(`http://127.0.0.1:${telemetryMetricsPort}/metrics`)).text();
  expect(metrics).toMatch(/muster_view_disconnects_total\{reason="host_disconnected",view="mirror_view"\} [1-9]/);
});

// 🔴 NO FREE TEXT REACHES THE RECEIVER. A console line and a thrown error can
// carry anything the page holds (pane text, a prompt, a title), so the
// console is not captured and an exception keeps its shape, never its text.
// The sentinel is logged at every console level, thrown, and rejected, on a
// live view; it is in no batch the relay delivered.
//
// The positive controls: the relay DID deliver this page's events (a marker
// pushed after the sentinel), and the thrown error DID arrive as an exception
// — so a sentinel-free receiver is the scrub working, not a dead pipe.
test('a console line or a thrown error never carries its text to the receiver', async ({ page }) => {
  const sentinel = 'SENTINEL' + 'faro9d2';
  await startHost();
  await rig.login(page);
  await rig.waitListed(page, 'main');
  await page.goto(rig.origin + rig.viewPath('main'));
  await expect(page.locator('#mv-log')).toContainText('Synthetic answer: it is sunny.');
  const exceptionsBefore = faroItems('exceptions').length;

  await page.evaluate((s) => {
    console.log('pane text: ' + s);
    console.info('prompt: ' + s);
    console.warn('title: ' + s);
    console.error('error: ' + s);
    setTimeout(() => {
      throw new Error('thrown with ' + s);
    }, 0);
    void Promise.reject(new Error('rejected with ' + s));
  }, sentinel);
  // The marker, after the sentinel's every source has fired.
  await page.waitForTimeout(300);
  await page.evaluate(() => (window as any).cgTrack('muster.e2e_marker', { step: 'after' }));

  await expect
    .poll(() => faroItems('events').some((e) => e.name === 'muster.e2e_marker'), {
      message: 'POSITIVE CONTROL: the relay delivered the marker event',
      timeout: 15_000,
    })
    .toBe(true);
  await expect
    .poll(() => faroItems('exceptions').length, { message: 'POSITIVE CONTROL: the thrown error arrived as an exception', timeout: 15_000 })
    .toBeGreaterThan(exceptionsBefore);

  for (const p of faro.posts) {
    expect(p.body.toString('utf8'), 'a batch the relay delivered').not.toContain(sentinel);
  }
  expect(faroItems('logs'), 'no console line was sent').toHaveLength(0);
  for (const ex of faroItems('exceptions').slice(exceptionsBefore)) {
    expect(ex.value).toBe('[scrubbed]');
  }
});

// A WARM PASS DURING AN OPEN IS COUNTED ON IT — one that OPENED A WATCH. On a
// view page warming waits for the open to be usable, or VIEW_WAIT_MS (15 s,
// mirror-snap.js) at most. Here the view's socket is held past that, on a
// per-window host with a second Claude window the switcher lists (a warming
// candidate with no snapshot), so the store's warming opens a warm socket for
// it while the open still waits for its first batch; once the socket is let
// through, the open reports muster.warm_overlap ≥ 1. The warm socket itself
// is the positive control: seen by the browser, not inferred.
test('a warm pass that opens a watch during an open is counted on it', async ({ page }) => {
  test.setTimeout(90_000);
  const now = Math.floor(Date.now() / 1000);
  const one = rig.transcript(cc.prompt('Synthetic question one.') + cc.reply('Synthetic answer one.'), 'one');
  const two = rig.transcript(cc.prompt('Synthetic question two.') + cc.reply('Synthetic answer two.'), 'two');
  const windows = rig.transcript([`work|@1|1|1|claude|${now - 60}|${one}`, `work|@2|2|0|claude|${now - 120}|${two}`].join('\n') + '\n', 'windows');
  await rig.startHost({ MUSTER_MIRROR_E2E_WINDOWS_FILE: windows, MUSTER_MIRROR_E2E_REFRESH: '300ms', OTEL_EXPORTER_OTLP_ENDPOINT: otlp.url });
  await expect.poll(() => rig.log.includes('muster-mirror: connected to '), { message: `the host connected (log:\n${rig.log})`, timeout: 20_000 }).toBe(true);
  await rig.login(page);
  await expect
    // The sidebar's rows (GET /ui/nav/agents): both windows, online, each a
    // row that opens its Rendered view.
    .poll(async () => mirroredEntries(await (await page.request.get(rig.origin + '/ui/nav/agents')).text()).filter((e) => e.state === 'online' && e.markup.includes(`host=${rig.host}`) && entryMatches(e.markup, 'data-mirror-claude')).length, { timeout: 20_000 })
    .toBe(2);
  const warmSockets: string[] = [];
  page.on('websocket', (ws) => { if (ws.url().includes('warm=1')) warmSockets.push(ws.url()); });
  const before = faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view').length;
  let held = true;
  const queue: { ws: any; m: string | Buffer }[] = [];
  await page.routeWebSocket(
    (u) => u.pathname === '/mirror/view/ws' && !u.search.includes('warm=1'),
    (ws) => {
      const server = ws.connectToServer();
      server.onMessage((m) => (held ? queue.push({ ws, m }) : ws.send(m)));
      ws.onMessage((m) => server.send(m));
    },
  );
  await page.goto(rig.origin + `/mirror/view?host=${encodeURIComponent(rig.host)}&session=work&window=${encodeURIComponent('@1')}`);
  await expect.poll(() => warmSockets.length, { message: 'POSITIVE CONTROL: a warm socket opened while the open waited', timeout: 30_000 }).toBeGreaterThanOrEqual(1);
  expect(await page.evaluate(() => (window as any).musterSnap.warmState().starts), 'the store counted the pass that opened it').toBeGreaterThanOrEqual(1);
  expect(await page.locator('#mv-log [data-bubble]').count(), 'the open is still waiting').toBe(0);
  held = false;
  for (const q of queue.splice(0)) q.ws.send(q.m);
  await expect(page.locator('#mv-log')).toContainText('Synthetic answer one.');
  await expect
    .poll(() => faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view').length, { timeout: 20_000 })
    .toBeGreaterThan(before);
  const open = faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view')[before];
  expect(open.context.outcome).toBe('ok');
  expect(open.values.warm_overlap, 'the overlapping warm pass was counted').toBeGreaterThanOrEqual(1);
});

// 🔴 AN OPEN IN A HIDDEN TAB ENDS WHEN ITS BATCH IS DRAWN, FLAGGED hidden. A
// hidden tab runs no animation frames until it is shown, so an open that
// waited for the paint counted the whole background time (and was reported
// failed if its socket closed meanwhile). The tab is hidden by an init script:
// document.hidden / visibilityState read hidden and requestAnimationFrame
// never calls back, as in a background tab.
test('an open in a hidden tab ends ok at its insertion, flagged hidden', async ({ page }) => {
  await startHost();
  await rig.login(page);
  await rig.waitListed(page, 'main');
  await page.addInitScript(() => {
    Object.defineProperty(Document.prototype, 'hidden', { configurable: true, get: () => true });
    Object.defineProperty(Document.prototype, 'visibilityState', { configurable: true, get: () => 'hidden' });
    window.requestAnimationFrame = () => 0;
  });
  const before = faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view').length;
  await page.goto(rig.origin + rig.viewPath('main'));
  await expect(page.locator('#mv-log')).toContainText('Synthetic answer: it is sunny.');
  await expect
    .poll(() => faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view').length, {
      message: 'the hidden open ended and was reported',
      timeout: 25_000,
    })
    .toBeGreaterThan(before);
  const open = faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'mirror_view')[before];
  expect(open.context.outcome).toBe('ok');
  expect(typeof open.values.usable_ms).toBe('number');
  expect(open.values.first_paint_ms, 'nothing was painted').toBeUndefined();
  expect(open.values.usable_ms, 'it ended at the insertion').toBeGreaterThanOrEqual(open.values.batch_insert_end_ms);
  await expect
    .poll(() => spansNamed('open mirror_view').some((sp) => sp.traceId === open.context.trace_id), { timeout: 15_000 })
    .toBe(true);
  const span = spansNamed('open mirror_view').find((sp) => sp.traceId === open.context.trace_id);
  expect((span.attributes ?? []).find((a: any) => a.key === 'muster.hidden')?.value?.boolValue, 'the span says it was hidden').toBe(true);
});

// 🔴 A BOOSTED SWAP INTO AN AGENT IS AN OPEN OF ITS OWN: measured from the
// swap's request, in the swap's trace — not from the board's navigation, in
// the board's. The board stays open a while first, so an open measured from
// the navigation would read seconds.
test('an open after a boosted swap is measured from the swap, in its own trace', async ({ page }) => {
  await rig.login(page);
  const resp = await page.goto(rig.origin + '/tasks');
  const boardTrace = /traceparent;desc="00-([0-9a-f]{32})-/.exec((await resp!.headerValue('server-timing')) ?? '')![1];
  await page.waitForTimeout(3000);
  const before = faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'agent').length;
  // A boosted link in the shell's body, as a notification row is: htmx swaps
  // the agent's page in without a navigation. At the top of the board's
  // <main> (inside the boosted body), not after everything: the window's foot
  // is the global switcher bar's (internal/ui/switcher_global.go), which only
  // the page's own content is padded clear of.
  await page.evaluate(() => {
    const a = document.createElement('a');
    a.href = '/agents/docs-sweeper';
    a.id = 'e2e-boosted';
    a.textContent = 'open';
    document.querySelector('main')!.prepend(a);
    (window as any).htmx.process(a);
  });
  await page.click('#e2e-boosted');
  await page.waitForURL((u) => u.pathname === '/agents/docs-sweeper');
  await expect
    .poll(() => faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'agent').length, {
      message: "the agent page's open reached the receiver",
      timeout: 20_000,
    })
    .toBeGreaterThan(before);
  const open = faroItems('measurements').filter((m) => m.type === 'muster_open' && m.context?.view === 'agent')[before];
  expect(open.values.total_ms, 'measured from the swap, not from the board opened 3 s before').toBeLessThan(2500);
  expect(open.context.trace_id, "the swap's own trace").toMatch(/^[0-9a-f]{32}$/);
  expect(open.context.trace_id, "not the board's trace").not.toBe(boardTrace);
  expect(open.context.reopen).toBe('false');
});

// The page's telemetry stays well under the relay's per-tab window (120 a
// minute): one open view, idle, for 30 s. The rate is logged (batches a
// minute). The polls are what filled it: a view polls its asks every 3 s.
test('one open view sends a few batches a minute', async ({ page }) => {
  await startHost();
  await rig.login(page);
  await rig.waitListed(page, 'main');
  await page.goto(rig.origin + rig.viewPath('main'));
  await expect(page.locator('#mv-log')).toContainText('Synthetic answer: it is sunny.');
  await page.waitForTimeout(2000);
  const start = faro.posts.length;
  await page.waitForTimeout(30_000);
  const perMinute = (faro.posts.length - start) * 2;
  console.log(`telemetry: one idle open view sent ${perMinute} batch(es)/min through the relay`);
  // Measured: 40/min before (Faro's 250 ms batching, the 3 s ask poll
  // captured), 12/min with only the batching changed, 2/min now.
  expect(perMinute, 'batches a minute from one view').toBeLessThanOrEqual(6);
});
