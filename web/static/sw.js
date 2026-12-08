/*
 * muster service worker.
 *
 * Served from "/sw.js" (root scope) so it controls the whole origin, with the
 * running build stamped into BUILD below by the server (internal/api/pwa.go) —
 * so every deploy changes these bytes and is offered to open pages as an
 * update. It does four jobs:
 *   1. Provide a minimal offline app shell (cache the root document + CSS so
 *      the UI still opens with no network; live data still needs the network
 *      and degrades gracefully). 🔴 Served ONLY while navigator.onLine is
 *      false — see the navigate branch in the fetch handler for why that gate
 *      is load-bearing rather than defensive.
 *   2. Handle Web Push: render a notification, and close stale ones on a
 *      "resolved" control message.
 *   3. Handle notification clicks: focus/open the app at the relevant card.
 *   4. Wait to be told. A new worker does NOT take over at install; it waits
 *      until the page's "Reload" (pwaScript) posts SKIP_WAITING, so an open
 *      page is never switched under its own scripts.
 *
 * 🔴 THIS IS NOT THE UPSTREAM WORKER, AND ONE BRANCH IS DELIBERATELY ABSENT.
 * Upstream this file also decides permission requests, by POSTing to the
 * permission router's decision route. That route is on the `router` side of the
 * route partition manifest — muster does not register it and never will.
 * Carrying the branch across would give the worker a button that POSTs to a
 * 404: a tap that reports nothing, changes nothing, and reads as "the approval
 * did not go through" with no error anywhere. (A privilege-request decision
 * branch was carried here until the privilege subsystem was removed.)
 *
 * The buttons this worker draws are the SERVER'S (payload.actions, from the
 * one kind table: internal/push/kinds.go): Open on most, and — only on a
 * plain ask its owner may answer in place — one button per option, which
 * posts that option to the ask's own answer route, /attention/asks/<id>/answer
 * (answerFromShade). Nothing else here POSTs. A confirmation, an approval or a
 * proposal never has a button that acts: the server draws none, and the route
 * refuses one anyway.
 *
 * ⚠ THE DECISION ROUTE'S PATH IS DELIBERATELY NOT SPELLED ANYWHERE IN THIS
 * FILE. A test asserts this file does not contain it, and a string check on
 * JavaScript cannot tell a comment from a fetch — so naming it here to explain
 * its absence would red the guard from inside the explanation.
 *
 * Fetches use credentials:"include" so the session cookie rides along.
 */

'use strict';

// Replaced by the server with the build version (a JSON string literal). The
// placeholder must appear exactly once; the server refuses to serve otherwise.
const BUILD = "__MUSTER_BUILD__";
// Per-build shell cache, so each deploy refreshes the offline shell instead of
// it living forever. activate carries forward what this build could not fetch
// and only then deletes the older shell caches.
const CACHE_PREFIX = 'muster-shell-';
const CACHE = CACHE_PREFIX + BUILD;
// The stylesheet's URL as the pages link it: /static/app.css?v=<content hash>,
// replaced by the server like BUILD (exactly once). The shell precaches THAT
// URL, so it holds this build's stylesheet under the key the cached pages ask
// for — the bare /static/app.css could come back from an edge cache that still
// holds the last release's copy.
const APP_CSS = "__MUSTER_APP_CSS__";
// The pages' own scripts as the pages link them — every /static/js/<name>.js
// ?v=<content hash> (internal/ui static_script.go) — replaced by the server
// with a JSON array, exactly once. 🔴 THE OFFLINE SHELL NEEDS THEM: the
// document's code is no longer inside the document, so a shell precached
// without them would open offline styled and inert (no sidebar, no tabs, no
// theme).
const SHELL_JS = "__MUSTER_SHELL_JS__";
// The minimal shell: the document, the compiled CSS and the pages' scripts.
// Vendored JS is fetched fresh (it is small and benefits from normal HTTP
// caching) to avoid serving a stale htmx during development.
const SHELL = ['/', APP_CSS, '/manifest.webmanifest'].concat(SHELL_JS);
// 🔴 "/" IS FETCHED AS THE BOARD-LESS SHELL AND STORED UNDER "/". A signed-in
// "/" is not a shell at all — it redirects to the chief's chat (internal/api
// redirectHome), which usable() refuses — and the board's own document
// (/tasks) draws the user's tasks. This cache outlives the session that filled
// it (sign-out's Clear-Site-Data: "cache" does not empty Cache Storage, and
// activate carries entries forward), so a stored board would show the previous
// user's tasks to an offline open after a sign-out. "/?shell=1"
// (offlineShellParam) is the server's board-less shell; a drawn board carries
// data-tasks-drawn, and boardless() still refuses any "/" that does — an older
// worker's stored copy, carried forward, or a board handed to this fetch.
const SHELL_FETCH = { '/': '/?shell=1' };
async function boardless(path, res) {
  if (path !== '/') return true;
  return !(await res.clone().text()).includes('data-tasks-drawn');
}

// usable reports whether a response may be stored as (or kept as) a shell
// entry: a same-origin 200 that was not reached through a redirect. A signed-out
// worker fetch of "/" is refused (401 from muster, a redirect to a login portal
// from a forward-auth edge); neither may become the shell. The install fetches
// with redirect:'manual', so a redirect arrives as an opaqueredirect (status 0)
// and fails here; `redirected` also rejects a followed redirect already sitting
// in an older cache.
function usable(res) {
  return !!res && res.status === 200 && res.type === 'basic' && !res.redirected;
}

// namesItsBytes reports whether a response may be stored under path as far as
// its BYTES go: anything but a page script passes; a page script
// (/static/js/<name>.js?v=<hash>) passes only when the SHA-256 of its body
// starts with the ?v= it is stored under.
//
// 🔴 A 200 FOR A SCRIPT URL IS NOT THAT URL'S BYTES. The server reads ?v= only
// to choose the Cache-Control: during a rollout a worker installing for the
// new build can reach a pod still serving the old one, which answers the new
// URL with ITS bytes. Stored, they would be served cache-first (below) under
// the new URL until the next deploy, and no reload would fix it. Refused, the
// entry is simply missing: the page fetches it from the network, and the next
// install stores it.
async function namesItsBytes(path, res) {
  const u = new URL(path, self.location.origin);
  if (!u.pathname.startsWith('/static/js/')) return true;
  const v = u.searchParams.get('v') || '';
  if (!/^[0-9a-f]{12}$/.test(v)) return false;
  try {
    const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', await res.clone().arrayBuffer()));
    let hex = '';
    for (const b of sum.slice(0, 6)) hex += (b < 16 ? '0' : '') + b.toString(16);
    return hex === v;
  } catch (e) {
    return false;
  }
}

self.addEventListener('install', (event) => {
  // Each entry is fetched and judged on its own: one refused entry costs that
  // entry, not the others, and never fails the install (push keeps working).
  event.waitUntil(
    caches.open(CACHE).then((cache) =>
      Promise.all(
        SHELL.map((path) =>
          fetch(SHELL_FETCH[path] || path, { redirect: 'manual' })
            .then(async (res) =>
              usable(res) && (await boardless(path, res)) && (await namesItsBytes(path, res)) ? cache.put(path, res) : undefined
            )
            .catch(() => undefined)
        )
      )
    )
  );
  // 🔴 NO SKIP-WAITING CALL HERE. It used to be unconditional, so a deploy swapped
  // the worker under every open page silently. The page offers the update and
  // the operator's Reload sends SKIP_WAITING (the message handler below).
});

self.addEventListener('message', (event) => {
  const msg = event.data || {};
  if (msg.type === 'SKIP_WAITING') {
    self.skipWaiting();
    return;
  }
  // A muster page opened or came to the front: close what it shows about
  // items no longer open (sweepStale).
  if (msg.type === 'SWEEP_NOTIFICATIONS') {
    const p = sweepStale();
    if (event.waitUntil) event.waitUntil(p);
    return;
  }
  // Lets a page (and the e2e suite) ask which build a worker is. The update
  // pill asks the WAITING worker this to show "Update <current> → <new>"
  // (internal/ui/pwa.go, workerVersion); a waiting worker answers too.
  if (msg.type === 'GET_VERSION' && event.ports && event.ports[0]) {
    event.ports[0].postMessage({ build: BUILD });
  }
});

// 🔴 CARRY FORWARD, THEN DELETE. A deploy installed while signed out cannot
// fetch "/", so this build's cache has no shell document. Deleting the older
// caches at that point used to leave the device with NO offline shell at all.
// Each SHELL entry this build lacks is copied from an older shell cache that
// holds a usable one (in reverse caches.keys() order) — and so is every asset
// the shell document it ends up with LINKS (shellAssets): a carried "/" from an
// older build links that build's /static/app.css?v=<old hash> (or the bare
// path, from before the hash) and its /static/js/…?v=<old hash> scripts, which
// are not this build's APP_CSS and SHELL_JS. Only then are the older shell
// caches deleted.
//
// ⚠ WHY CARRY THE OLD STYLESHEET, NOT MATCH ANY (ignoreSearch). Offline, the
// fallback below matches the EXACT URL the document asks for, so an older
// document gets the stylesheet it was built against. An ignoreSearch match
// would hand it whichever app.css the cache holds — this build's, newer than
// the document — and a class the older markup uses but the newer build no
// longer emits would silently go unstyled.
// shellAssets is every /static/app.css and /static/js/ URL (with its ?v=, if
// any) that the cached shell document in cache links.
async function shellAssets(cache) {
  const doc = await cache.match('/');
  if (!usable(doc)) return [];
  const text = await doc.clone().text();
  const out = [];
  for (const m of text.matchAll(/(?:href|src)="(\/static\/(?:app\.css|js\/)[^"]*)"/g)) {
    out.push(m[1].replace(/&amp;/g, '&'));
  }
  return out;
}

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      const cache = await caches.open(CACHE);
      const older = (await caches.keys()).filter((k) => k !== CACHE && k.startsWith(CACHE_PREFIX)).reverse();
      for (const path of SHELL) {
        if (usable(await cache.match(path))) continue;
        for (const k of older) {
          const res = await (await caches.open(k)).match(path);
          if (usable(res) && (await boardless(path, res)) && (await namesItsBytes(path, res))) {
            await cache.put(path, res);
            break;
          }
        }
      }
      for (const asset of await shellAssets(cache)) {
        if (usable(await cache.match(asset))) continue;
        for (const k of older) {
          const res = await (await caches.open(k)).match(asset);
          if (usable(res) && (await namesItsBytes(asset, res))) {
            await cache.put(asset, res);
            break;
          }
        }
      }
      await Promise.all(older.map((k) => caches.delete(k)));
      await self.clients.claim();
    })()
  );
});

// Navigations are handled by the BROWSER unless the device is known to be
// offline (see below). The pages' scripts are cache-first (below). app.css is network-first (with a cache fallback + cache
// refresh) — it must never be served stale, because each UI change ships a
// freshly-compiled Tailwind app.css with new classes; a cache-first strategy
// here silently breaks every new feature's styling for returning users. Other
// requests pass through to the network.
self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;

  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;

  // Never intercept the SSE stream or API calls — they must hit the network.
  if (url.pathname === '/events' || url.pathname.startsWith('/api/')) return;

  if (req.mode === 'navigate') {
    // 🔴 THE OFFLINE SHELL IS ONLY EVER SERVED WHEN THE DEVICE IS OFFLINE, AND
    // THAT GATE IS THE WHOLE POINT OF THIS BRANCH.
    //
    // This used to be `fetch(req).catch(() => caches.match('/'))` — a bare
    // catch, with "the fetch rejected" standing in for "we are offline". Those
    // are NOT the same thing, and the difference is a dead app.
    //
    // When the app sits behind a forward-auth edge, a top-level navigation with
    // an expired session gets a CROSS-ORIGIN 302 to the login portal. Upstream
    // measured a stuck tab reporting deliveryType "cache-storage" and
    // transferSize 0 for the document while its SUBRESOURCES reached the portal
    // in the same second — i.e. the network was up and only the document came
    // from this cache. The browser therefore never followed the 302; the app
    // rendered as if logged in, every subsequent script load was answered with
    // a cross-origin redirect, and a `script-src 'self'` CSP blocked it. A dead
    // page that looks authorised.
    //
    // ⚠ WHY the fetch took the catch branch was NOT established — do not write a
    // mechanism into this comment. What is established is the OBSERVABLE, and
    // this gate makes the observable impossible regardless of the mechanism:
    // while the device is online the worker does not touch the navigation at
    // all, so the browser performs it natively and follows any redirect —
    // including the one to the auth portal.
    //
    // navigator.onLine is used only in the direction it is trustworthy: `false`
    // means the browser has no network route at all. A wrongly-true reading
    // costs the offline shell (degraded); a wrongly-served shell costs the whole
    // app (broken). Fail in the cheap direction.
    if (navigator.onLine !== false) return;
    event.respondWith(caches.match('/').then((r) => r || fetch(req)));
    return;
  }

  // The pages' scripts: the cached copy first. Their URL names their bytes
  // (?v=<content hash>), and only bytes that hash to it are ever stored
  // (namesItsBytes), so the exact-URL match — never ignoreSearch — can only be
  // the right file; it is what makes the offline shell run. A URL the
  // cache does not hold goes to the network (and the HTTP cache, which keeps it
  // a year: the server marks it immutable).
  if (url.pathname.startsWith('/static/js/')) {
    event.respondWith(caches.match(req).then((r) => r || fetch(req)));
    return;
  }

  if (url.pathname === '/static/app.css') {
    event.respondWith(
      fetch(req)
        .then((res) => {
          // Refresh the cached copy for offline use, then serve the fresh one.
          const copy = res.clone();
          caches.open(CACHE).then((c) => c.put(req, copy)).catch(() => undefined);
          return res;
        })
        .catch(() => caches.match(req))
    );
  }
});

// --- Web Push ---

// muster's own notification icon and badge, when a payload names none.
const DEFAULT_ICON = '/static/icons/icon-192.png';
const DEFAULT_BADGE = '/static/icons/badge-72.png';

self.addEventListener('push', (event) => {
  let payload = {};
  if (event.data) {
    try {
      payload = event.data.json();
    } catch (e) {
      payload = { title: 'muster', body: event.data.text() };
    }
  }

  // A "resolved" control message: close any open notification for this id on
  // this device (it was decided elsewhere). Render nothing.
  if (payload.type === 'resolved') {
    const t = payload.tag || payload.id;
    event.waitUntil(Promise.all([closeByTag(t), forgetDismissed(t)]));
    return;
  }

  // A "notify" message: a fire-and-forget, informational notification. It is
  // NOT a decision prompt, so render a plain notification with no action
  // buttons and let it auto-clear (requireInteraction: false). A body tap just
  // opens the app.
  if (payload.type === 'notify') {
    const data = Object.assign({ type: 'notify' }, payload.data || {});
    if (!data.url) data.url = '/';
    const shown = shadeActions(payload.actions);
    data.answers = shown.answers;
    event.waitUntil(
      forgetDismissed(payload.tag).then(() =>
        self.registration.showNotification(payload.title || 'muster', {
          body: payload.body || '',
          icon: payload.icon || DEFAULT_ICON,
          badge: badgeOf(payload),
          tag: payload.tag || undefined,
          data: data,
          requireInteraction: false,
          actions: shown.actions,
        })
      )
    );
    return;
  }

  // payload.icon: the instance logo's icon when the server has one, else
  // muster's (internal/api sendPush; docs/branding.md). Absent from a payload
  // an older server sent, hence the fallback in both notification shapes.
  const title = payload.title || 'muster';
  const tag = payload.tag || payload.id || 'muster';
  // Always carry type + id on the notification data. payload.data may
  // add/override fields — a task push sets url:'/tasks/<id>' in the common case (the server derives it from the task
  // id), falling back to '/tasks' when there is no id (the coalesced
  // N-tasks-created push) and to an explicit '/agents/<name>' for the
  // agent-ready push.
  const data = Object.assign({ type: payload.type, id: payload.id }, payload.data || {});
  if (!data.url) data.url = '/#' + (payload.id || '');
  // Title + body, not pinned: a body tap focuses/opens data.url. Its buttons
  // are the server's (shadeActions): Open, or a plain ask's options.
  const shown = shadeActions(payload.actions);
  data.answers = shown.answers;
  const options = {
    body: payload.body || '',
    icon: payload.icon || DEFAULT_ICON,
    badge: badgeOf(payload),
    tag: tag,
    data: data,
    requireInteraction: false,
    actions: shown.actions,
    // A re-show of a notification this device already alerted for (the
    // server sends it only to browsers that honour it): no sound, no
    // vibration, and no re-alert under the tag.
    silent: payload.silent === true,
    renotify: false,
  };
  // 🔴 RESPECT THE SWIPE (docs/push.md "When a notification is withdrawn"):
  // a quiet payload (`silent`: a replacement in place, a re-show) for a tag the
  // user closed is NOT shown — the browser would bring the closed notification
  // back. A loud one (a genuine new alert) is shown, and forgets the close.
  if (options.silent) {
    event.waitUntil(
      isDismissed(tag).then((closed) => (closed ? undefined : self.registration.showNotification(title, options)))
    );
    return;
  }
  event.waitUntil(forgetDismissed(tag).then(() => self.registration.showNotification(title, options)));
});

// badgeOf is the notification's small monochrome badge: its kind's
// (payload.badge, a path on this origin), else muster's mark.
function badgeOf(payload) {
  const b = payload && typeof payload.badge === 'string' ? payload.badge : '';
  return /^\/static\/badges\/[a-z_]+-96\.png$/.test(b) ? b : DEFAULT_BADGE;
}

// MAX_SHADE_ACTIONS is the most buttons drawn: the server sends at most two.
const MAX_SHADE_ACTIONS = 2;

// shadeActions is the server's buttons (payload.actions) as the Notifications
// API takes them, and what each answer button answers, by its action id:
// {actions: [{action, title}], answers: {'answer-0': {ask, answer}}}. Only an
// 'open' or an 'answer-<n>' button with a numeric ask id and an answer is
// drawn; anything else is left out.
function shadeActions(list) {
  const actions = [];
  const answers = {};
  for (const a of Array.isArray(list) ? list : []) {
    if (actions.length >= MAX_SHADE_ACTIONS || !a || typeof a.title !== 'string' || !a.title) continue;
    if (a.action === 'open') {
      actions.push({ action: 'open', title: a.title });
    } else if (/^answer-[0-9]$/.test(a.action) && /^[1-9][0-9]*$/.test(String(a.ask)) && typeof a.answer === 'string' && a.answer) {
      actions.push({ action: a.action, title: a.title });
      answers[a.action] = { ask: String(a.ask), answer: a.answer };
    }
  }
  return { actions, answers };
}

// --- The stale-notification sweep -------------------------------------------
//
// A withdrawal is a push and can be lost (a device offline past its TTL, a
// push service that dropped it). So when a muster page opens or comes to the
// front it asks for a sweep: the attention notifications showing are sent to
// the server, which answers — for the signed-in owner only — which are about
// something no longer open (internal/api push_sweep.go), and those close.
// Nothing else is closed; a failed request closes nothing. At most one sweep
// per SWEEP_EVERY_MS.
const SWEEP_EVERY_MS = 10000;
let lastSweep = 0;
async function sweepStale() {
  const now = Date.now();
  if (now - lastSweep < SWEEP_EVERY_MS) return;
  lastSweep = now;
  let notes = [];
  try {
    notes = await self.registration.getNotifications();
  } catch (e) {
    return;
  }
  const tags = [];
  for (const n of notes) {
    if (n && typeof n.tag === 'string' && n.tag.startsWith('attention-') && !tags.includes(n.tag)) tags.push(n.tag);
  }
  if (!tags.length) return;
  try {
    const res = await fetch('/api/push/stale-tags', {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({ tags: tags }),
    });
    if (!res.ok) return;
    const reply = await res.json();
    const stale = reply && Array.isArray(reply.stale) ? reply.stale : [];
    for (const t of stale) {
      if (tags.includes(t)) await closeByTag(t);
    }
  } catch (e) {
    console.warn('muster sw: the stale-notification sweep failed', e);
  }
}

async function closeByTag(tag) {
  if (!tag) return;
  const notes = await self.registration.getNotifications({ tag });
  notes.forEach((n) => n.close());
}

// --- Tags the user closed --------------------------------------------------
//
// `notificationclose` fires when the USER dismisses a notification (a swipe,
// the ×), never for the worker's own close() (closeByTag, a tap's close), so
// the record is the user's alone. Kept in its own cache — never a shell cache,
// which activate prunes — under a path no request ever asks for.
const DISMISSED_CACHE = 'muster-dismissed-v1';
const dismissedKey = (tag) => '/__muster/dismissed-tag/' + encodeURIComponent(tag);

async function markDismissed(tag) {
  if (!tag) return;
  try {
    await (await caches.open(DISMISSED_CACHE)).put(dismissedKey(tag), new Response('1'));
  } catch (e) {
    /* storage refused: a later quiet update may show it again, nothing worse */
  }
}

async function isDismissed(tag) {
  if (!tag) return false;
  try {
    return !!(await (await caches.open(DISMISSED_CACHE)).match(dismissedKey(tag)));
  } catch (e) {
    return false;
  }
}

async function forgetDismissed(tag) {
  if (!tag) return;
  try {
    await (await caches.open(DISMISSED_CACHE)).delete(dismissedKey(tag));
  } catch (e) {
    /* nothing recorded, or storage refused */
  }
}

self.addEventListener('notificationclose', (event) => {
  event.waitUntil(markDismissed(event.notification && event.notification.tag));
});

// --- Notification clicks ---

self.addEventListener('notificationclick', (event) => {
  const note = event.notification;
  const data = note.data || {};
  const id = data.id || note.tag;
  note.close();

  // An answer button: post its option to the ask's own answer route, and
  // replace the notification with what happened. Never opens a window.
  const answer = event.action && data.answers ? data.answers[event.action] : null;
  if (answer) {
    event.waitUntil(answerFromShade(note, data, answer));
    return;
  }
  // Open, or a button this build does not know (one an OLDER worker drew):
  // open the item, as a body tap does.
  if (event.action) {
    event.waitUntil(focusOrOpen(sameOriginPath(data.url || '/#' + (id || ''))));
    return;
  }

  // Body tap: bring the app forward (or open it) at this card.
  const target = sameOriginPath(data.url || '/#' + (id || ''));
  // An agent's notification that links an EXTERNAL address (notify_owner,
  // internal/api notify_owner.go): its url is muster's own /notify/open,
  // which checks the address against the server's allowlist and redirects.
  // It opens in a NEW window, so the redirect never takes a muster tab away.
  if (data.open === 'external' && target.startsWith('/notify/open?')) {
    event.waitUntil(openNewWindow(target));
    return;
  }
  event.waitUntil(focusOrOpen(target));
});

// --- Answering an ask from its notification --------------------------------
//
// SHADE_TEXT is what replaces the notification, by the state the answer
// route reports (internal/api push_answer.go). Every replacement keeps the
// item's url, so a tap still opens it.
const SHADE_TEXT = {
  answered: (a) => 'Answered: ' + a,
  already_answered: () => 'Already answered.',
  expired: () => 'This question expired.',
  closed: () => 'This question is closed.',
  open_it: () => 'Open muster to answer this one.',
  gone: () => 'This question is not there any more.',
  invalid: () => 'That answer was not taken. Open muster to answer.',
  signin: () => 'Sign in to muster to answer. Tap to open.',
  failed: () => 'Could not answer. Tap to open.',
};

// answerFromShade posts a.answer as ask a.ask's option to its own answer
// route — the Attention view's, with this origin's session cookie
// (credentials: 'include'; a worker's fetch is same-origin) — and shows the
// outcome under the same tag, quietly. 🔴 IT ANSWERS ONCE: the route refuses a
// second press (already_answered), and the replacement has no buttons.
async function answerFromShade(note, data, a) {
  let state = 'failed';
  try {
    const res = await fetch('/attention/asks/' + a.ask + '/answer', {
      method: 'POST',
      credentials: 'include',
      redirect: 'manual',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        'X-Muster-Push-Answer': '1',
        Accept: 'application/json',
      },
      body: 'option=' + encodeURIComponent(a.answer),
    });
    let reply = null;
    try {
      reply = await res.json();
    } catch (e) {
      reply = null;
    }
    if (reply && typeof reply.state === 'string' && SHADE_TEXT[reply.state]) {
      state = reply.state;
    } else if (res.status === 401 || res.type === 'opaqueredirect') {
      state = 'signin';
    }
  } catch (e) {
    console.warn('muster sw: could not answer ask ' + a.ask, e);
  }
  const keep = { type: data.type, id: data.id, url: data.url };
  return self.registration.showNotification(note.title || 'muster', {
    body: SHADE_TEXT[state](a.answer),
    icon: note.icon || DEFAULT_ICON,
    badge: note.badge || DEFAULT_BADGE,
    tag: note.tag || undefined,
    data: keep,
    requireInteraction: false,
    actions: [],
    silent: true,
    renotify: false,
  });
}

// sameOriginPath is u as a path on THIS origin, or '/' when it is anything
// else. 🔴 A NOTIFICATION NEVER STEERS A MUSTER TAB OFF MUSTER: an absolute
// URL on another origin, a scheme-relative '//host', a '/\host' (which a
// browser reads as '//host'), a 'javascript:' or 'data:' URL and anything
// that does not parse all become '/'. An absolute URL on this origin is kept
// as its path.
function sameOriginPath(u) {
  const raw = (u === undefined || u === null ? '' : String(u)).trim();
  if (!raw) return '/';
  if (raw[0] !== '/' || raw[1] === '/' || raw[1] === '\\' || /[\\\u0000-\u001f\u007f]/.test(raw)) {
    try {
      const abs = new URL(raw);
      if (abs.origin === self.location.origin) return notSchemeRelative(abs.pathname + abs.search + abs.hash);
    } catch (e) {
      /* not an absolute URL either */
    }
    return '/';
  }
  try {
    const resolved = new URL(raw, self.location.origin);
    if (resolved.origin !== self.location.origin) return '/';
    return notSchemeRelative(resolved.pathname + resolved.search + resolved.hash);
  } catch (e) {
    return '/';
  }
}

// notSchemeRelative is p, or '/' when p begins '//' or '/\'. 🔴 THE CHECK IS
// ON THE RESULT, AFTER NORMALISATION: URL parsing keeps an empty first
// segment, so '/.//host', '/%2e//host', '/a/..//host' and this origin's own
// 'https://<origin>//host' all come out as '//host', which a navigation then
// reads as another host.
function notSchemeRelative(p) {
  return p.startsWith('//') || p.startsWith('/\\') ? '/' : p;
}

// openNewWindow opens target (a path on this origin) in a new window, and
// never moves an open muster tab.
async function openNewWindow(target) {
  if (!self.clients.openWindow) return;
  try {
    await self.clients.openWindow(target);
  } catch (e) {
    console.warn('muster sw: could not open a window for ' + target, e);
  }
}

// focusOrOpen moves an open muster tab to target and brings it forward, or
// opens target in a new window when no tab will take it.
//
// 🔴 A TAB THIS WORKER DOES NOT CONTROL CANNOT BE navigate()d. It rejects
// ("This service worker is not the client's active service worker"), and a
// tab gets into that state easily: a hard reload bypasses the worker, and
// hx-boost then moves the tab without the full navigation that would put it
// under control. This used to swallow that rejection, so the tap brought the
// tab forward and left it where it was, on every tap. So: a controlled tab is
// preferred; when navigate() is refused, the page itself is asked to go
// (askPageToOpen, answered by pwa.js); and when the page does not answer,
// target opens in a new window. Every refusal is logged.
//
// 🔴 focus() COMES LAST, AND NEVER BEFORE openWindow(). A trusted
// notificationclick grants ONE window-interaction token. Chromium's
// WindowClient.focus() consumes it, and Clients.openWindow() checks it and
// rejects ("Not allowed to open a window"). So the tab is focused only once it
// has taken the route (navigate() resolved, or the page answered), and the
// fallback opens its window with the token unspent. The token lasts about 10 s
// in Chromium; PAGE_OPEN_ACK_MS keeps the refused path well inside that.
// ⚠ FIREFOX, UNVERIFIED: its window-interaction allowance
// (dom.serviceWorkers.disable_open_click_delay) defaults to 1000 ms, shorter
// than PAGE_OPEN_ACK_MS, so there the openWindow fallback after a page that
// never answers may still be refused.
async function focusOrOpen(target) {
  const dest = target || '/';
  const controlled = new Set((await self.clients.matchAll({ type: 'window' })).map((c) => c.id));
  const tabs = (await self.clients.matchAll({ type: 'window', includeUncontrolled: true })).filter((c) => 'focus' in c);
  const client = tabs.find((c) => controlled.has(c.id)) || tabs[0];
  if (client) {
    let moved = null;
    try {
      // navigate() resolves with the tab's new client, or null when the result
      // is not one this worker may see; either way the tab took the route.
      moved = (await client.navigate(dest)) || client;
    } catch (e) {
      console.warn('muster sw: navigate() refused for the open tab; asking the page to go to ' + dest, e);
      if (await askPageToOpen(client, dest)) moved = client;
    }
    if (moved) {
      try {
        await moved.focus();
      } catch (e) {
        console.warn('muster sw: could not focus the open tab', e);
      }
      return;
    }
    console.warn('muster sw: the open tab did not take ' + dest + '; opening a window');
  }
  if (!self.clients.openWindow) return;
  try {
    await self.clients.openWindow(dest);
  } catch (e) {
    console.warn('muster sw: could not open a window for ' + dest, e);
  }
}

// PAGE_OPEN_ACK_MS is how long askPageToOpen waits for the page's answer.
// The page answers synchronously on receipt, so this only matters for a tab
// that never answers (a page without pwa.js, or a frozen one).
const PAGE_OPEN_ACK_MS = 3000;

// askPageToOpen asks client's page to go to url itself (pwa.js listens for the
// NAVIGATE message and does location.assign). True once the page confirms.
function askPageToOpen(client, url) {
  return new Promise((resolve) => {
    const ch = new MessageChannel();
    const timer = setTimeout(() => resolve(false), PAGE_OPEN_ACK_MS);
    ch.port1.onmessage = (e) => {
      clearTimeout(timer);
      resolve(!!(e.data && e.data.ok));
    };
    try {
      client.postMessage({ type: 'NAVIGATE', url }, [ch.port2]);
    } catch (e) {
      clearTimeout(timer);
      console.warn('muster sw: could not message the open tab', e);
      resolve(false);
    }
  });
}
