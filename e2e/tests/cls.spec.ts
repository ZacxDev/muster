import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { Browser, BrowserContext, Page, chromium } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import {
  baseURL, clsAppEdgePort, clsAppPort, clsAppStubPort, clsChipPort, clsConnectPort, clsFullPort, clsListPort, clsGotrueBrowserPort, clsGotrueMainPort, clsSignedBrowserPort, clsSignedConnectPort,
  clsSignedGotruePort, clsSignedMainPort, dsn, e2eRoot, gotrueSecret, hookToken, onboardingPort, repoRoot, versionA, versionTerm,
} from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { clsInit, readCls, resetCls, settle, ClsResult } from '../lib/cls';
import { cc, MirrorRig, mkchat } from '../lib/mirrorhost';
import { writeFileAtomic } from '../lib/atomic';
import { createAgent } from '../lib/seed';
import { landedHome } from '../lib/nav';
import { APP_ENTRY, APP_ZONE, AppStub, appStubArgs } from '../lib/appstub';

// LAYOUT SHIFT UNDER 0.01 ON EVERY PAGE, at a phone (390×844, touch) and a
// desktop (1280×800): each page is loaded, its async htmx loads are let land
// (lib/cls.ts settle), and every layout-shift entry not caused by the reader's
// own input is summed. The chief panel's open state is measured too.
//
// 🔴 THE PAGE LIST IS THE ROUTE TABLE'S, NOT A LIST SOMEONE REMEMBERED. Every
// GET route in internal/api/testdata/routes.golden — the golden the Go suite
// holds the real mux to — must be named below, either as a page with the URL it
// is measured at, or as not-a-page with the reason. A route added to the mux
// changes the golden, and this spec then fails until the route is classified:
// a new page cannot ship unmeasured by being forgotten.
//
type Where = 'shared' | 'login' | 'full' | 'public' | 'signed-in' | 'app' | 'app-plain';
// `ready` is what the page is FOR, asserted visible after the measurement: a
// page that failed to draw its content shifts nothing, and must not pass as
// still. (The share sheet once did exactly that: opened empty, measured 0.)
const PAGES: Record<string, { where: Where; url: string; ready?: string }> = {
  // `/` opens the chief's chat; the shared server has no chief, so it lands on
  // the session opened last (internal/api/nav_agents.go homeTarget): the agent
  // the measurement opens first, whose chat is measured where it lands.
  'GET /{$}': { where: 'shared', url: '/', ready: '#chat-log [data-tool-group]' },
  'GET /tasks': { where: 'shared', url: '/tasks', ready: '#tasks-list article' },
  // The retired Agents list's URL lands where home does on a server with
  // something to open (measured there: the agent the measurement opened); with
  // nothing to open it is the onboarding page (measured below, on an empty
  // database).
  'GET /agents': { where: 'shared', url: '/agents', ready: '#chat-log [data-tool-group]' },
  // The shared server builds no connector store, so its /connectors falls back
  // to the board; the full server below builds it and draws the real tab.
  'GET /connectors': { where: 'full', url: '/connectors', ready: '#panel-connectors button' },
  // Account → Hosts (join a machine by its code): the mirror is on there.
  'GET /account/hosts': { where: 'full', url: '/account/hosts', ready: '#host-join-code' },
  'GET /asks': { where: 'shared', url: '/asks', ready: '[data-testid="attention-items"] li' },
  // The Asks page's History (Done, decided Drafts, Nudges, Log), on its Done tab.
  'GET /asks/history': { where: 'shared', url: '/asks/history', ready: '#asks-tabs [role="tab"][aria-selected="true"]' },
  // An open ask's own page (ASK: one made for the measurement, removed after).
  'GET /asks/asks/{id}': { where: 'shared', url: 'ASK', ready: '[data-ask-question]' },
  'GET /flows': { where: 'shared', url: '/flows', ready: 'main form button[type="submit"], main form button:not([type])' },
  'GET /share': { where: 'shared', url: '/share?title=Layout%20probe&text=hello', ready: '#task-modal textarea[name="body"]' },
  'GET /account': { where: 'shared', url: '/account', ready: '#notifications' },
  'GET /account/credentials': { where: 'shared', url: '/account/credentials', ready: 'main :is(form, section)' },
  'GET /account/tokens': { where: 'shared', url: '/account/tokens', ready: '#token-name' },
  'GET /account/features': { where: 'shared', url: '/account/features', ready: 'section[data-feature]' },
  // Server appearance (the server's name, logo and theme): an admin's page; the
  // shared server's operator is one, and its database holds the branding.
  'GET /account/appearance': { where: 'shared', url: '/account/appearance', ready: '#branding-form' },
  // The Update page (internal/api updates.go): an admin's; the shared server
  // runs build e2e-a with its update check off, so it draws the version, the
  // check's state and the commands.
  'GET /account/update': { where: 'shared', url: '/account/update', ready: '#update-current' },
  'GET /tasks/{id}': { where: 'shared', url: '/tasks/1', ready: '#task-1' },
  'GET /agents/{name}': { where: 'shared', url: '/agents/docs-sweeper', ready: '#chat-log [data-tool-group]' },
  'GET /login': { where: 'login', url: '/login', ready: '#muster-password' },
  'GET /mirror/view': { where: 'full', url: 'VIEW', ready: '#mv-log [data-tool-row]' },
  'GET /mirror/terminal': { where: 'full', url: 'TERMINAL', ready: '#mv-input' },
  // A mirrored session's Share page, and the page its link opens (session_share.go).
  'GET /session-shares': { where: 'full', url: 'SHARE_PAGE', ready: '#session-share-new' },
  'GET /w/{token}': { where: 'full', url: 'SHARE_LINK', ready: '#mv-log [data-tool-row]' },
  'GET /agents/{name}/terminal': { where: 'full', url: 'AGENT_TERMINAL', ready: '#term' },
  'GET /invite': { where: 'public', url: '/invite', ready: '#frag-form' },
  'GET /auth/claim': { where: 'public', url: '/auth/claim', ready: '#claim-form' },
  'GET /auth/reset': { where: 'public', url: '/auth/reset', ready: '#frag-form' },
  // The page a sign-in QR opens (signin_app.go): with no fragment, its paste field.
  'GET /auth/qr': { where: 'public', url: '/auth/qr', ready: '#frag-form' },
  // Signed in as a GoTrue admin, against a real GoTrue (passkeys on, plugins on).
  'GET /account/passkeys': { where: 'signed-in', url: '/account/passkeys', ready: '#passkey-add' },
  'GET /plugins': { where: 'signed-in', url: '/plugins', ready: 'h1' },
  // Routing rules and the chief's usage (routing_rules.go, usage.go): server-rendered lists.
  'GET /rules': { where: 'signed-in', url: '/rules', ready: 'h1' },
  'GET /usage': { where: 'signed-in', url: '/usage', ready: '[data-testid="usage-totals"]' },
  // Answer attempts (answers_page.go, #603): server-rendered rates and failures.
  'GET /answers': { where: 'signed-in', url: '/answers', ready: '[data-testid="answers-page"]' },
  // The error log (errors.go): a server-rendered list of error groups, admins only.
  'GET /errors': { where: 'signed-in', url: '/errors', ready: '[data-testid="errors-page"]' },
  // The error-report intake's page (error_reports.go): other installs' reports, grouped, admins only.
  'GET /admin/error-reports': { where: 'signed-in', url: '/admin/error-reports', ready: '[data-testid="error-reports-page"]' },
  'GET /admin/invites': { where: 'signed-in', url: '/admin/invites', ready: '#invite-ttl' },
  'GET /admin/users': { where: 'signed-in', url: '/admin/users', ready: '[data-user-email]' },
  'GET /admin/teams': { where: 'signed-in', url: '/admin/teams', ready: '#team-name' },
  // A team's own page, for its manager (teams_pages.go; TEAM: a team made for
  // the measurement on /admin/teams, the signed-in admin its first manager).
  'GET /teams/{id}': { where: 'signed-in', url: 'TEAM', ready: '#team-members [data-member-role="manager"]' },
  // The same team's officers, for its manager (team_officers_pages.go, team
  // sharing phase 3; the server's MUSTER_OFFICERS='[]' turns the store on):
  // the manager's new-type form is what the page is for.
  'GET /teams/{id}/officers': { where: 'signed-in', url: 'TEAM_OFFICERS', ready: '#type-key-new' },
  // The same team's chief (team_admin.go, team sharing phase 4): the team is
  // not on the server pool there, so the page states the chief's status and why.
  'GET /teams/{id}/chief': { where: 'signed-in', url: 'TEAM_CHIEF', ready: '#team-chief-status' },
  // The same team's connector requests (team_connectors.go, slice 4.8): the
  // team is not lent the GitHub App there, so the page says so over an empty list.
  'GET /teams/{id}/connectors': { where: 'signed-in', url: 'TEAM_CONNECTORS', ready: '#team-connector-requests' },
  // The same team's host tokens (team_hosts_page.go, team sharing 2b.2): a new
  // team has none, so the empty state is what it draws — or, on a server with
  // the mirror plugin off (this spec's signed-in server), the page's own
  // "no mirror plugin" card.
  'GET /teams/{id}/hosts': { where: 'signed-in', url: 'TEAM_HOSTS', ready: ':is(#team-host-tokens-none, #team-host-tokens li, #team-hosts-off)' },
  // The same team's viewer plugins (team_plugins_page.go, team sharing 2b.3b):
  // a new team has none, so the empty state is what it draws — or, on a server
  // without MUSTER_PLUGIN_ORIGINS, the page's own "plugins are off" card.
  'GET /teams/{id}/plugins': { where: 'signed-in', url: 'TEAM_PLUGINS', ready: ':is(#team-plugins-none, #team-plugins li, #team-plugins-off)' },
  // The admin's host officer spawns and their team lend (officer_spawn_share.go):
  // a fresh admin has none, so the empty state is what it draws.
  'GET /officers/spawns': { where: 'signed-in', url: '/officers/spawns', ready: '#officer-spawns-empty' },
  // The Officers pages (officers_pages.go, officers O-C): the admin's list, the
  // New-officer wizard (its first step, "Start from": O-D's templates), and one officer's page and edit form
  // (OFFICER: one made through the wizard's own POST for the measurement).
  'GET /officers': { where: 'signed-in', url: '/officers', ready: '#officer-new' },
  'GET /officers/new': { where: 'signed-in', url: '/officers/new', ready: '#officer-form input[name=template][value=blank]' },
  'GET /officers/{officer}': { where: 'signed-in', url: 'OFFICER', ready: '#officer-head h1' },
  'GET /officers/{officer}/edit': { where: 'signed-in', url: 'OFFICER_EDIT', ready: '#officer-form #officer-charter' },
  // One content entry's page (content_entry_detail.go: what a Content tab card
  // opens; its own page without htmx). CONTENT_ENTRY: one seeded under that
  // officer by pluginfix contententry for the measurement.
  'GET /plugins/content-entries/{id}': { where: 'signed-in', url: 'CONTENT_ENTRY', ready: '[data-content-detail]' },
  // The owner's auto-approval policies (content_policies.go): each policy
  // with its terms and Enable / Disable, or the empty state when there is
  // none (this admin has none: the page draws its empty line).
  'GET /plugins/content-policies': { where: 'signed-in', url: '/plugins/content-policies', ready: ':is([data-content-policy], [data-content-policies-empty])' },
  // Account → Teams (account_teams.go, team sharing phase 2b.1): the admin's
  // teams and each one's notify switch, or the empty state when it has none.
  'GET /account/teams': { where: 'signed-in', url: '/account/teams', ready: ':is(#account-teams li, #account-teams-none)' },
  // An app tab's page (app_page.go), on its own server with the stub app
  // plugin framed (lib/appstub.ts; APP: the plugin minted for the measurement).
  // Measured by that describe's measureApp, not measure(): the read waits for
  // the stub's page inside the frame (the swap included), and counts the
  // shifts a phone context flags as recent input; a positive control at each
  // size shows a shift after the swap reads above the bar.
  'GET /apps/{id}': { where: 'app', url: 'APP', ready: `[data-app-frame][src^="${APP_ENTRY}?muster_code="]` },
  // Server-installed apps (core PR 1h.2): served only with plugins and
  // MUSTER_PLUGIN_ORIGINS on, so measured on the app server (password mode,
  // its operator an admin) with the plain measure().
  'GET /admin/apps': { where: 'app-plain', url: '/admin/apps', ready: '#admin-app-install' },
  'GET /account/apps': { where: 'app-plain', url: '/account/apps', ready: ':is(#account-apps li, #account-apps-none)' },
  // The Work report (fleet_report.go): its window picker and either a session
  // card or the empty sentence, whichever the server's focus rows give.
  'GET /fleet-report': {
    where: 'shared',
    url: '/fleet-report',
    ready: '[data-testid="fleet-report"] :is([data-fleet-report-session], [data-testid="fleet-report-empty"])',
  },
};
const NOT_A_PAGE: Record<string, string> = {
  // The morning report is off on every server here (404); its page's layout
  // shift is measured where it is on, in morning-report.spec.ts.
  'GET /morning': 'measured in morning-report.spec.ts (the report is off on these servers)',
  'GET /morning/{date}': 'measured in morning-report.spec.ts (the report is off on these servers)',
  'GET /managed-sessions': 'measured in managed-sessions.spec.ts (managed sessions are off on these servers)',
  'GET /managed-sessions/line': 'an HTML fragment (a session page\'s managed line, polled into #mv-managed)',
  'GET /.well-known/assetlinks.json': 'JSON (Digital Asset Links)',
  'GET /login/app/status': "the app sign-in's status poll (JSON)",
  // Single sign-on (internal/api oidc_signin.go): off on every server here (404).
  // On, the start is a redirect to the provider and the callback a redirect or
  // a one-message notice — neither is a page that lays out.
  'GET /auth/oidc/start': 'a redirect to the single sign-on provider (off on these servers: 404)',
  'GET /auth/oidc/callback': "the provider's return: a redirect, or a one-message notice (off on these servers: 404)",
  'GET /account/passkeys/proof/status': "the Passkeys page's confirm-on-phone status poll (JSON)",
  'GET /agent/approvals/{id}': 'agent API (JSON)',
  'GET /agent/connectors': 'agent API (JSON)',
  'GET /agent/connectors/{name}': 'agent API (JSON)',
  'GET /mcp/ready': 'agent API (JSON)',
  'GET /agent/muster': 'agent API (JSON)',
  'GET /agent/officer/chat-files/{id}': 'a file download (a locked officer instance fetching a file attached in a person\'s chat, on its own token)',
  'GET /agent/task': 'agent API (JSON)',
  'GET /agents/{name}/logs/stream': 'event stream',
  'GET /agents/{name}/send': 'a redirect back to the agent page',
  'GET /sessions/tags': "the tag editor's list (JSON)",
  'GET /agents/{name}/terminal/ws': 'websocket',
  'GET /agents/{name}/ws': 'websocket',
  'GET /apple-touch-icon-precomposed.png': 'image',
  'GET /apple-touch-icon.png': 'image',
  'GET /events': 'event stream',
  'GET /favicon.ico': 'image',
  'GET /brand/logo.png': 'image (the instance logo)',
  'GET /brand/icon-192.png': 'image (the instance logo\'s icon)',
  'GET /brand/icon-512.png': 'image (the instance logo\'s icon)',
  // The plugin UI kit (docs/ui-kit.md): files a plugin's own page links, never
  // a document muster renders.
  'GET /ui-kit/v1/kit.css': 'a stylesheet (the UI kit, for plugins\' pages)',
  'GET /ui-kit/v1/theme.css': 'a stylesheet (the server\'s theme tokens)',
  'GET /ui-kit/v1/icons.svg': 'an image sprite (the UI kit\'s icons)',
  'GET /ui-kit/v1/kit.js': 'a script (the UI kit\'s behaviours)',
  'GET /ui-kit/v1/pdf.mjs': 'a script (the UI kit\'s PDF reader, pdf.js)',
  'GET /ui-kit/v1/pdf.worker.mjs': 'a script (the PDF reader\'s worker)',
  // The preview chat's frame: framed only by a preview origin, so a
  // top-level visit is refused (400); its layout is measured inside the
  // preview by preview-chat.spec.ts.
  'GET /embed/preview-chat': 'a frame only a preview may embed (preview-chat.spec.ts measures it in place)',
  'GET /health': 'JSON',
  'GET /readyz': 'JSON',
  'GET /manifest.webmanifest': 'JSON',
  'GET /mirror/connect': 'the mirror host tunnel',
  'GET /mirror/host': 'JSON (a machine\'s own connection state, for muster doctor)',
  'GET /mirror/terminal/send': 'a redirect back to the view',
  'GET /mirror/terminal/ws': 'websocket',
  'GET /mirror/view/asks': 'an HTML fragment (the Rendered view\'s question cards, polled into #mv-asks)',
  'GET /mirror/view/complete': 'JSON (the composer menu data)',
  'GET /mirror/view/suggest': 'JSON (the composer\'s suggested replies)',
  'GET /mirror/view/send': 'a redirect back to the view',
  'GET /mirror/view/chief': 'a redirect back to the view (a chief send that came back from a sign-in)',
  'GET /mirror/view/chief/log': 'an HTML fragment (the view\'s chief strip, fetched into #mv-chief-log)',
  'GET /mirror/view/proposal': 'JSON (a proposal read by id, for a view whose window is gone)',
  'GET /mirror/view/successor': 'JSON (the view\'s succession read: its card and where the successor is)',
  'GET /mirror/view/subagent': 'an HTML fragment (an opened subagent card\'s steps, fetched into the card)',
  'GET /mirror/view/ws': 'websocket',
  'GET /w/{token}/ws': 'websocket',
  'GET /w/{token}/terminal/ws': 'websocket',
  'GET /w/{token}/subagent': 'an HTML fragment (an opened subagent card\'s steps, fetched into the card)',
  'GET /w/{token}/watch': 'the same document as GET /w/{token} (one renderer, renderSessionLinkWatch), measured there; a full link watched without an account is driven in session-guest.spec.ts',
  // A guest's pages need GoTrue and a guest account: measured where those are.
  'GET /shared': 'measured in session-guest.spec.ts (a guest with one link is sent on to /shared/{id})',
  'GET /shared/{id}': 'measured in session-guest.spec.ts (a guest\'s shared session)',
  'GET /shared/{id}/asks': 'an HTML fragment (the shared session\'s own questions, polled into the page)',
  'GET /send-queue': 'an htmx partial (the queue list)',
  'GET /asks/items': 'an html partial (the attention list)',
  'GET /asks/badge': 'an htmx partial (the attention count badge)',
  'GET /attention': 'a 301 to /asks, the Asks page\'s former address (no document of its own)',
  'GET /attention/{rest...}': 'a 301 to the same address under /asks (no document of its own)',
  'GET /account/devices/live': 'an htmx partial (Account → Devices\' list, re-fetched live)',
  'GET /asks/drafts': 'JSON (the Asks page\'s Reply drafts lists, re-fetched live)',
  'GET /asks/log': 'an HTML fragment (the Asks page\'s Log tab panel, fetched when the tab is opened)',
  'GET /asks/asker': 'an HTML fragment (a session page\'s asks badge, re-fetched live)',
  'GET /asks/open/{key}': 'a redirect (a notification\'s tap, resolved to its session or its Asks item)',
  'GET /notify/open': 'a redirect (an agent\'s notification tap to an allowlisted address, re-checked on every tap; no document of its own)',
  'GET /static/': 'static files',
  'GET /sw.js': 'service worker script',
  'GET /tasks/{id}/attachments/{aid}': 'a file download',
  'GET /f/{id}': 'a file download (the signed link an agent fetches)',
  'GET /uploads/{id}/file': 'a file download (the owner\'s attachment thumbnail)',
  'GET /asks/asks/{id}/attachments/{upload}': 'a file download, not a rendered page (an ask\'s attachment: its thumbnail and full-size view)',
  'GET /plugins/drafts/{id}/media/{n}': 'a file download (an outbound draft\'s image or video, on its card)',
  'GET /plugins/content-entries/{id}/media/{n}': 'a file download (a content entry\'s bound image or video, on its card)',
  // The Lander needs a GitHub App of its own, which no server here has. Its page
  // is drawn whole by the server; a change of the Lander's redraws it in place.
  'GET /lander': 'not measured: 404 without MUSTER_LANDER (TestTheLandersPageIsPlain reads its markup; lander-live.spec.ts holds its place while it changes)',
  'GET /lander/live': 'an HTML fragment (what of the Lander\'s page follows the Lander, re-read into it)',
  // Shareable pages need MUSTER_PAGES and an agent-made page, which no server
  // here has: pages.spec.ts measures them (its own server, the same bar).
  'GET /pages': 'measured in pages.spec.ts (the Pages screen)',
  'GET /pages/{id}': 'measured in pages.spec.ts (one page)',
  'GET /pages/{id}/view': 'measured in pages.spec.ts (the owner\'s own view: its shell)',
  'GET /pages/{id}/preview': 'a redirect to /pages/{id}/view, the view\'s former address (no document of its own)',
  'GET /pages/{id}/versions/{v}/content': 'the sandboxed content document the owner\'s view frames',
  'GET /pages/{id}/versions/{v}/assets/{asset}': 'a file download (an author\'s image or video the owner\'s view hands its frame)',
  'GET /pages/{id}/versions/{v}/assets/{asset}/stream': 'a JSON cap for a video\'s stream, which the owner\'s view\'s shell fetches (no document of its own)',
  'GET /pages/{id}/live': 'event stream (the owner\'s view\'s live updates)',
  'GET /pages/{id}/card': 'a page card fragment the chat\'s live stream fetches and inserts (no document of its own)',
  'GET /pages/{id}/switcher': 'the page view\'s switcher cards, a fragment its shell fetches and inserts (no document of its own)',
  'GET /officers/{officer}/chat-log': 'an HTML fragment (an officer\'s Chat tab log, re-read into the tab; no document of its own)',
  'GET /officers/{officer}/chat-questions': 'an HTML fragment (an officer\'s Chat tab questions slot, re-read into the tab; no document of its own)',
  'GET /pages/{id}/responses/{rid}/raw': 'a file download (one response\'s stored form, an admin\'s raw ⓘ)',
  'GET /s/{token}': 'measured in pages.spec.ts (a stranger\'s shell)',
  'GET /s/{token}/content': 'the sandboxed content document the shell frames',
  'GET /s/{token}/assets/{asset}': 'a file download (an author\'s image or video the shell hands its frame)',
  'GET /s/{token}/assets/{asset}/stream': 'a JSON cap for a video\'s stream, which the link\'s shell fetches (no document of its own)',
  'GET /s/{token}/card.png': 'an image (the picture a chat app draws of a share link; no document of its own)',
  'GET /s/{token}/card.jpg': 'an image (the same, when it is a picture from the page; no document of its own)',
  'GET /s/{token}/preview.mp4': 'a video (the one a chat app may play of a share link; no document of its own)',
  'GET /pages/{id}/link-picture': 'an image (the share link\'s picture, on the page\'s own screen; no document of its own)',
  'GET /s/{token}/live': 'event stream (an open shared page\'s live updates)',
  'GET /page-media/{cap}': 'a media stream (a page\'s video or audio, in ranges, to its frame\'s player; no document of its own)',
};

const BAR = 0.01;
const viewports = [
  { name: 'phone 390×844', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { name: 'desktop 1280×800', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
];

function goldenGets(): string[] {
  const golden = fs.readFileSync(path.join(repoRoot, 'internal/api/testdata/routes.golden'), 'utf8');
  return golden
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l.startsWith('GET /') && !l.startsWith('GET /api/') && !l.startsWith('GET /ui/') && !l.startsWith('GET /runner/') && !l.startsWith('GET /plugin/'));
}

test('every GET route is measured here, or named as not a page', () => {
  const gets = goldenGets();
  expect(gets.length, 'positive control: the golden lists page routes').toBeGreaterThan(30);
  const named = new Set([...Object.keys(PAGES), ...Object.keys(NOT_A_PAGE)]);
  expect(gets.filter((r) => !named.has(r)), 'routes with no layout-shift classification — measure them here').toEqual([]);
  expect([...named].filter((r) => !gets.includes(r)), 'classified routes the golden no longer has').toEqual([]);
});

function report(label: string, r: ClsResult): string {
  return `${label}: ${r.total} — ${JSON.stringify(r.shifts)}`;
}

async function measure(page: Page, url: string, ready?: string): Promise<ClsResult> {
  await page.goto(url);
  await settle(page);
  const r = await readCls(page);
  if (ready) await expect(page.locator(ready).first(), `${url} drew its content (${ready})`).toBeVisible();
  return r;
}

// measureWithDraft is measure() of url with a three-line draft stored for its
// message box (box: the textarea), and checks the draft WAS restored — the
// state measured — then removes it.
const draftText = 'a restored draft\nwith a second line\nand a third';
async function measureWithDraft(page: Page, url: string, box: string): Promise<ClsResult> {
  await page.goto(url);
  const key = await page.locator(box).getAttribute('data-draft-key');
  expect(key, `${url}: its box keeps a draft`).toBeTruthy();
  await page.evaluate(([k, t]) => localStorage.setItem(k, JSON.stringify({ t, at: Date.now() })), [key!, draftText]);
  const r = await measure(page, url, box);
  await expect(page.locator(box), `${url}: the draft was restored (the state measured)`).toHaveValue(draftText);
  await page.evaluate((k) => localStorage.removeItem(k), key!);
  return r;
}

// pluginfix runs the e2e fixture command against the shared database.
const pluginfix = (...args: string[]) =>
  execFileSync('go', ['run', './e2e/pluginfix', ...args], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn } }).toString().trim();

// A chief agent with threads, so the panel's open state is a real one (intro,
// the chat on screen named, the sessions dropdown), not the "no chief" notice. Its own agent, removed afterwards.
const chiefName = 'e2e-cls-chief-' + Date.now().toString(36);
function mkchief(del: boolean) {
  execFileSync('go', ['run', './e2e/mkchat'], {
    cwd: repoRoot,
    env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_AGENT: chiefName, MUSTER_E2E_DISPLAY_NAME: 'chief', MUSTER_E2E_THREADS: '1', ...(del ? { MUSTER_E2E_DELETE: '1' } : {}) },
    input: del ? '' : JSON.stringify([
      { title: 'Release checklist', hoursAgo: 3, messages: [{ role: 'user', content: 'what is left for the release?' }, { role: 'assistant', content: 'Two items.' }] },
      { title: 'Flaky test triage', hoursAgo: 1, messages: [{ role: 'user', content: 'which tests flaked?' }] },
    ]),
  });
}

for (const vp of viewports) {
  test.describe(vp.name, () => {
    test.use(vp.use);
    test.beforeEach(async ({ page }) => {
      await page.addInitScript(clsInit);
    });

    // The positive control for the instrument: a shift the page did not ask for
    // (a block inserted above the content after load, no input) MUST read above
    // the bar, or a green run below means nothing.
    test('positive control: an unprovoked shift is measured', async ({ page }) => {
      await page.goto('/tasks');
      await settle(page);
      await page.evaluate(() => {
        const d = document.createElement('div');
        d.style.height = '160px';
        const list = document.getElementById('tasks-list')!;
        list.parentElement!.insertBefore(d, list);
      });
      await settle(page, 500);
      const r = await readCls(page);
      expect(r.unsupported, 'the browser reports layout-shift entries').toBeUndefined();
      expect(r.total, report('injected shift', r)).toBeGreaterThan(BAR);
    });

    test(`every page on the shared server shifts less than ${BAR}`, async ({ page }) => {
      test.setTimeout(240_000);
      const bad: string[] = [];
      const seen: string[] = [];
      // An agent opened first, so home (`/`, and /agents) opens it, and its
      // session switcher has a Recent entry — the state a returning operator
      // sees.
      await page.goto('/agents/docs-sweeper');
      await settle(page);
      // An open ask of the operator's, for its page (the ASK url).
      const askID = pluginfix('ask', '1', 'docs-sweeper', 'Deploy the docs site now, or after the review?');
      try {
        for (const [route, p] of Object.entries(PAGES)) {
          if (p.where !== 'shared') continue;
          const url = p.url === 'ASK' ? `/asks/asks/${askID}` : p.url;
          const r = await measure(page, url, p.ready);
          seen.push(`${route} ${r.total}`);
          if (r.total >= BAR) bad.push(report(`${route} (${url})`, r));
        }
      } finally {
        pluginfix('rmask', '1', askID);
      }
      console.log(`[cls ${vp.name}] ` + seen.join(' | '));
      expect(bad).toEqual([]);
    });

    test(`an agent's chat with a restored draft shifts less than ${BAR}`, async ({ page }) => {
      const r = await measureWithDraft(page, '/agents/docs-sweeper', '#chat-input');
      console.log(`[cls ${vp.name}] GET /agents/{name} with a restored draft ${r.total}`);
      expect(r.total, report('/agents/docs-sweeper with a restored draft', r)).toBeLessThan(BAR);
    });

    test(`the sign-in page shifts less than ${BAR}`, async ({ browser }) => {
      const ctx = await browser.newContext({ ...vp.use, baseURL, storageState: { cookies: [], origins: [] } });
      try {
        const page = await ctx.newPage();
        await page.addInitScript(clsInit);
        const r = await measure(page, '/login', PAGES['GET /login'].ready);
        console.log(`[cls ${vp.name}] GET /login ${r.total}`);
        expect(r.total, report('/login', r)).toBeLessThan(BAR);
      } finally {
        await ctx.close();
      }
    });

    // A tool group's height animates open (tool_groups.go), moving what is
    // below it. Opened by a TAP that is the page answering the reader, which CLS
    // excludes — and this spec must exclude it the same way, while still
    // counting the very same movement when no input caused it.
    test('a tapped tool-group expand is not counted; the same expand without input is', async ({ page }) => {
      await measure(page, '/agents/docs-sweeper', '#chat-log [data-tool-group]');
      const group = page.locator('#chat-log [data-tool-group]').first();
      await resetCls(page);
      await group.locator(':scope > summary').click();
      await expect(group).toHaveAttribute('open', '');
      await settle(page, 700);
      const tapped = await readCls(page);
      expect(tapped.total, report('tapped expand', tapped)).toBeLessThan(BAR);
      expect(tapped.excluded, 'the expand did move content — and it was excluded as input').toBeGreaterThan(0);
      // Closed again, then opened by script: no input, so it counts.
      await group.locator(':scope > summary').click();
      await expect(group).not.toHaveAttribute('open', '');
      await page.waitForTimeout(700);
      await resetCls(page);
      await group.evaluate((d) => (d.querySelector(':scope > summary') as HTMLElement).click());
      await expect(group).toHaveAttribute('open', '');
      await settle(page, 700);
      const scripted = await readCls(page);
      expect(scripted.total, report('scripted expand (positive control)', scripted)).toBeGreaterThan(0);
    });

    // AFTER THE LOAD. A page does not stop moving when it has loaded: the
    // sidebar's list re-renders itself on every sse:agent.changed, and a
    // boosted navigation swaps the body and then loads its lists. Each is
    // started by SCRIPT here (a scripted event or click is not input), so every
    // shift it causes is counted. (The Agents list page's own cases — its
    // re-render, an arrival held behind its "N new ↑" pill, the tab switch to
    // it — went with that page.)
    test(`after the load: a sidebar refresh and a boosted navigation each shift less than ${BAR}`, async ({ page }) => {
      test.setTimeout(120_000);
      const results: Record<string, ClsResult> = {};
      const nudge = () => page.evaluate(() => (window as any).htmx.trigger(document.body, 'sse:agent.changed'));
      const refreshed = () => page.waitForResponse((r) => new URL(r.url()).pathname === '/ui/nav/agents');

      // The sidebar's list on screen: the rail on a desktop, the drawer
      // (opened by script) on a phone. On the board, which holds the stream.
      await measure(page, '/tasks', '#tasks-list article');
      if (vp.use.viewport.width < 1024) {
        await page.evaluate(() => (document.getElementById('sidebar-open') as HTMLElement).click());
        await expect(page.locator('#sidebar')).toBeInViewport({ ratio: 0.99 });
      }
      await expect(page.locator('#sidebar-agents-list a[data-nav-agent]').first()).toBeVisible();
      await settle(page);
      await resetCls(page);
      let done = refreshed();
      await nudge();
      await done;
      await settle(page);
      results['sidebar refresh, nothing changed'] = await readCls(page);

      // ⚠ WHAT THIS CAN AND CANNOT SEE. The sidebar's refresh swaps the
      // list's innerHTML: every row is a NEW node, and Chromium's layout-shift
      // entries count only nodes that persist and move — so the rows' own
      // movement is invisible here by construction (an agent arriving, drawn
      // at once at the top, read 0 at both sizes). What the measurement does
      // see is everything that persists: the board under the list, the
      // sidebar's head and its More. 🔴 THE POSITIVE CONTROL is therefore on
      // what persists, right after a refresh: an agent arriving (a real
      // change, refreshed by script), then a block put above the board, which
      // must read a shift.
      const control = 'e2e-cls-control-' + Date.now().toString(36);
      mkchat(control, null);
      mkchat(control, [{ role: 'user', content: 'arrived, and applied at once' }]);
      try {
        await resetCls(page);
        done = refreshed();
        await page.evaluate(() => (window as any).htmx.trigger(document.body, 'agents:changed'));
        await done;
        await settle(page);
        await expect(page.locator(`#sidebar-agents-list a[data-nav-agent][href^="/agents/${control}"]`), 'applied: the control agent is a row').toBeVisible();
        results['sidebar refresh, an agent arrived'] = await readCls(page);
        await page.waitForTimeout(600);
        await resetCls(page);
        await page.evaluate(() => {
          const d = document.createElement('div');
          d.style.height = '160px';
          const list = document.getElementById('tasks-list')!;
          list.parentElement!.insertBefore(d, list);
        });
        await settle(page, 500);
        const c = await readCls(page);
        console.log(`[cls ${vp.name}] after a sidebar refresh, a block above the board (positive control): ${c.total}`);
        expect(c.total, report('a block above the board after a sidebar refresh (positive control)', c)).toBeGreaterThan(BAR);
      } finally {
        mkchat(control, null);
      }

      // A boosted navigation: from an agent's page (no panels) to the board.
      await measure(page, '/agents/docs-sweeper', '#chat-log');
      await resetCls(page);
      await page.evaluate(() => (document.querySelector('.sidebar-tab[data-tab="tasks"]') as HTMLElement).click());
      await expect(page).toHaveURL(/\/tasks$/);
      await settle(page);
      await expect(page.locator('#tasks-list article').first()).toBeVisible();
      results['boosted navigation agent → tasks'] = await readCls(page);

      console.log(`[cls ${vp.name}] after the load: ` + Object.entries(results).map(([k, r]) => `${k} ${r.total}`).join(' | '));
      const bad = Object.entries(results).filter(([, r]) => r.total >= BAR).map(([k, r]) => report(k, r));
      expect(bad).toEqual([]);
    });

    test(`the chief panel, opened and restored open, shifts less than ${BAR}`, async ({ page }) => {
      test.setTimeout(120_000);
      mkchief(true);
      mkchief(false);
      try {
        // Opened: not a tap (a tap's shifts are excluded as input) but a click
        // dispatched by script on a launcher — a button carrying
        // data-chief-panel-toggle, whose handler is delegated on document — so whatever the panel's loading
        // moves is counted.
        await measure(page, '/tasks');
        await resetCls(page);
        await page.evaluate(() => {
          const b = document.createElement('button');
          b.setAttribute('data-chief-panel-toggle', '');
          b.style.cssText = 'position:fixed;left:-9999px;top:0';
          document.body.appendChild(b);
          b.click();
        });
        await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
        await expect(page.locator('#chief-panel-body [data-chief-chat-strip], #chief-panel-body #chat-form').first()).toBeAttached({ timeout: 15_000 });
        await settle(page);
        const opened = await readCls(page);
        // Restored open: the next page load comes up with the panel open and
        // loads its body itself. (The board: with a chief on, `/agents` would
        // open the chief's own chat.)
        const restored = await measure(page, '/tasks');
        await expect(page.locator('#chief-panel')).toHaveAttribute('data-chief-panel-open', '1');
        console.log(`[cls ${vp.name}] chief panel opened ${opened.total}, restored ${restored.total}`);
        expect(opened.total, report('chief panel opened', opened)).toBeLessThan(BAR);
        expect(restored.total, report('chief panel restored open on /tasks', restored)).toBeLessThan(BAR);
      } finally {
        await page.evaluate(() => { try { localStorage.removeItem('muster.chief.v1.open.chief-panel'); } catch (e) {} });
        mkchief(true);
      }
    });
  });
}

// --- The FULL server: every optional store built — the e2eterm binary (its noop
// driver plays a terminal) with the mirror plugin on, claude-code enabled, and
// the connector store keyed — so the Connectors tab, the
// mirrored views and a claude-code agent's terminal are the real pages. A fake
// mirrored host's `main` session is a Claude Code pane over a transcript this
// spec writes.
const rig = new MirrorRig(clsFullPort, 'e2e-cls', {
  MUSTER_AGENT_KINDS: 'gateway,claude-code',
  MUSTER_AGENT_CC_IMAGE: 'ghcr.io/example-org/claude-code-agent:e2e',
  MUSTER_AGENT_CC_ACCOUNTS: 'alpha',
  MUSTER_AGENT_CC_TOKEN_ALPHA: 'sk-ant-oat01-FAKE-e2e-cls-alpha',
  MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x5a).toString('base64'),
  // The store refuses to boot without the URL agents are told to use.
  MUSTER_CONNECT_PORT: String(clsConnectPort),
  MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${clsConnectPort}`,
});
const morigin = rig.origin;
const host = rig.host;
let ccAgent = '';

test.describe('the full server', () => {
  test.use({ storageState: { cookies: [], origins: [] } });
  test.beforeAll(async () => {
    test.setTimeout(180_000);
    await rig.start();
    const transcript = rig.transcript(
      cc.prompt('list the files') + cc.reply('Listing them.') + cc.toolUse('tu_1', 'Bash', { command: 'ls' }) +
        cc.toolResult('tu_1', 'a\nb') + cc.reply('Two files.'),
    );
    await rig.startHost({ MUSTER_MIRROR_INTERACTIVE: '1', MUSTER_MIRROR_E2E_SESSIONS: 'main,scratch', MUSTER_MIRROR_E2E_CLAUDE: 'main=' + transcript });
  });

  test.afterAll(async () => {
    await rig.stop();
    // The claude-code agent this spec dispatched, so no later spec lists it.
    if (ccAgent) mkchat(ccAgent, null);
  });

  async function signedInContext(browser: Browser, use: object): Promise<{ ctx: BrowserContext; page: Page }> {
    const ctx = await browser.newContext({ ...use, storageState: { cookies: [], origins: [] } });
    const page = await ctx.newPage();
    await signIn(page, morigin);
    await page.addInitScript(clsInit);
    return { ctx, page };
  }

  // shareLink is a read link to main (made once, by the first viewport).
  let shareLink = '';

  // A claude-code agent of this spec's own, created stopped through POST
  // /api/agents (lib/seed.ts: the terminal spec's path, which replaced the
  // deleted dispatch sheet), so its terminal page exists.
  async function dispatchCC(page: Page): Promise<string> {
    const names = async () => new Set(((await (await page.request.get(morigin + '/ui/nav/agents')).text()).match(/href="\/agents\/[^"/?]+/g) || []).map((h) => h.slice(14)));
    const before = await names();
    const agent = await createAgent(morigin, { kind: 'claude-code', prompt: 'e2e cls terminal' });
    const created = [...(await names())].filter((n) => !before.has(n));
    expect(created, 'exactly one agent created').toEqual([agent.name]);
    return created[0];
  }

  test(`connectors, the mirrored views and an agent terminal shift less than ${BAR}, at both sizes`, async ({ browser }) => {
    test.setTimeout(180_000);
    const view = `/mirror/view?host=${host}&session=main`;
    const term = `/mirror/terminal?host=${host}&session=scratch`;
    const bad: string[] = [];
    for (const vp of viewports) {
      const { ctx, page } = await signedInContext(browser, vp.use);
      try {
        // main reported as a Claude pane: its sidebar row opens a rendered view.
        await rig.waitListed(page, 'data-mirror-claude');
        if (!ccAgent) ccAgent = await dispatchCC(page);
        // A link to main, made through its Share page's own form, for the page
        // a link's holder opens.
        const sharePage = `/session-shares?host=${host}&session=main`;
        if (!shareLink) {
          await page.goto(morigin + sharePage);
          await page.locator('#session-share-new button[type="submit"]').click();
          const made = page.locator('#session-share-made input[type="text"]');
          await expect(made, 'the Share page made a link').toHaveCount(1);
          shareLink = new URL(await made.inputValue(), morigin).pathname;
        }
        const urls: Record<string, string> = { VIEW: view, TERMINAL: term, AGENT_TERMINAL: `/agents/${ccAgent}/terminal`, SHARE_PAGE: sharePage, SHARE_LINK: shareLink };
        for (const [route, p] of Object.entries(PAGES)) {
          if (p.where !== 'full') continue;
          const r = await measure(page, morigin + (urls[p.url] ?? p.url), p.ready);
          console.log(`[cls ${vp.name}] ${route} ${r.total}`);
          if (r.total >= BAR) bad.push(report(`${vp.name} ${route}`, r));
        }
        // The view really drew its transcript (a blank page shifts nothing).
        await page.goto(morigin + view);
        await expect(page.locator('#mv-log [data-tool-row]')).toHaveCount(1, { timeout: 15_000 });
        // 🔴 A RESTORED DRAFT IS NOT A SHIFT (composer_draft.go): the mirrored
        // views loaded with a three-line draft waiting for their box — it is put
        // in, and the box grown to it, before the box is painted.
        for (const [label, url] of [['VIEW', view], ['TERMINAL', term]] as const) {
          const r = await measureWithDraft(page, morigin + url, '#mv-input');
          console.log(`[cls ${vp.name}] ${label} with a restored draft ${r.total}`);
          if (r.total >= BAR) bad.push(report(`${vp.name} ${label} with a restored draft`, r));
        }
        // 🔴 THE RENDERED ↔ TERMINAL SWITCH (internal/ui/view_swap.go): the
        // first tap opens the other view in a frame over the page, later taps
        // show or hide it. Measured in BOTH documents — the page's and the
        // frame's (clsInit runs in every frame) — and each tap is started by
        // SCRIPT (a scripted click is not input), so every shift counts. (The
        // Rendered view's #view-terminal is its ⋯ menu's Terminal entry,
        // header_menu.go: clicked by script, the menu is never opened, and so
        // adds no shift of its own.)
        await page.goto(morigin + view);
        await expect(page.locator('#mv-log [data-tool-row]')).toHaveCount(1, { timeout: 15_000 });
        await settle(page);
        const frame = () => page.frames().find((f) => f !== page.mainFrame() && f.url().includes('/mirror/terminal'));
        type Cls = { total: number; shifts: unknown[] };
        const frameCls = async (reset: boolean): Promise<Cls> => {
          const f = frame();
          if (!f) {
            // Before the first switch there is no frame to reset; after it, a
            // missing frame is a measurement that did not happen, never a 0.
            if (reset) return { total: 0, shifts: [] };
            throw new Error('no view frame to measure');
          }
          return f.evaluate((r) => {
            const S = (window as unknown as { __cls: { total: number; shifts: unknown[]; last: number } }).__cls;
            const out = { total: +S.total.toFixed(5), shifts: S.shifts };
            if (r) { S.total = 0; S.shifts = []; S.last = performance.now(); }
            return out;
          }, reset);
        };
        for (const [label, inFrame, link, ready] of [
          ['switch to the terminal (opens the frame)', false, '#view-terminal', '#term .xterm-rows'],
          ['switch back to the rendered view (kept)', true, '#view-rendered', '#mv-log [data-tool-row]'],
          ['switch to the terminal again (kept)', false, '#view-terminal', '#term .xterm-rows'],
        ] as const) {
          await resetCls(page);
          await frameCls(true);
          const where = inFrame ? page.frameLocator('iframe[data-muster-view]') : page;
          await where.locator(link).evaluate((a) => (a as HTMLElement).click());
          const shown = label.includes('terminal') ? page.frameLocator('iframe[data-muster-view]') : page;
          await expect(shown.locator(ready).first(), `${label} drew its content`).toBeVisible();
          await settle(page);
          await page.waitForTimeout(1000);
          const top = await readCls(page);
          const fr = await frameCls(false);
          console.log(`[cls ${vp.name}] ${label} page ${top.total} frame ${fr.total}`);
          if (top.total >= BAR) bad.push(report(`${vp.name} ${label} (the page)`, top));
          if (fr.total >= BAR) bad.push(`${vp.name} ${label} (the frame): ${fr.total} ${JSON.stringify(fr.shifts)}`);
        }
        await expect(page.locator('iframe[data-muster-view]'), 'one frame: the switch opened it once and kept it').toHaveCount(1);
      } finally {
        await ctx.close();
      }
    }
    expect(bad).toEqual([]);
  });
});

// --- A LONG SIDEBAR LIST. The Agents list page this measured is retired; its
// entries are the sidebar's rows, on every signed-in page. The fixture is the
// size of a real operator's list: sixty-four mirrored tmux windows on one fake
// host (pairwise-distinct activity, 2 minutes to ~7.5 hours ago) and two
// dispatched agents. The sidebar's list is a lazy partial, filled into a slot
// of its own (internal/ui/nav_agents.go): its arrival on a page with the rail,
// its live refresh, Back to a page and a boosted navigation must move nothing.
// (The list page's first-paint cards, its restored chip and host tab, and the
// arrival held behind its pill have no successor.)
const lrig = new MirrorRig(clsListPort, 'e2e-clslist', { MUSTER_FOCUS_INTERVAL: '0' });
const lstamp = Date.now().toString(36);
const lagents = [`cls-list-a-${lstamp}`, `cls-list-b-${lstamp}`];
const NWIN = 64;
const lwin = (i: number) => 'cl' + String(i).padStart(2, '0');

test.describe('a long sidebar list', () => {
  test.use({ storageState: { cookies: [], origins: [] } });
  test.beforeAll(async () => {
    test.setTimeout(180_000);
    await lrig.start();
    const now = Math.floor(Date.now() / 1000);
    const windows = path.join(lrig.dir, 'windows');
    const lines: string[] = [];
    for (let i = 0; i < NWIN; i++) lines.push(`${lwin(i)}|@${i + 1}|1|1|zsh|${now - (2 + 7 * i) * 60}|`);
    writeFileAtomic(windows, lines.join('\n') + '\n');
    await lrig.startHost({ MUSTER_MIRROR_E2E_WINDOWS_FILE: windows, MUSTER_MIRROR_E2E_REFRESH: '300ms' });
    mkchat(lagents[0], [{ role: 'user', content: 'rebalance the shards' }], { MUSTER_E2E_ACTIVE_MINUTES_AGO: '33' });
    mkchat(lagents[1], [{ role: 'user', content: 'trim the dashboards' }], { MUSTER_E2E_ACTIVE_MINUTES_AGO: '211' });
  });
  test.afterAll(async () => {
    await lrig.stop();
    for (const a of lagents) mkchat(a, null);
  });

  for (const vp of viewports) {
    test(`${vp.name}: the list's arrival, a live refresh, Back and a boosted navigation shift less than ${BAR}`, async ({ browser }) => {
      test.setTimeout(180_000);
      const ctx = await browser.newContext({ ...vp.use, storageState: { cookies: [], origins: [] } });
      try {
        const page = await ctx.newPage();
        await lrig.login(page);
        await lrig.waitListed(page, `data-f-session="${lwin(NWIN - 1)}"`);
        await page.addInitScript(clsInit);
        const rows = page.locator('#sidebar-agents-list a[data-nav-agent]');
        const phone = vp.use.viewport.width < 1024;
        // show puts the list on screen: the rail is; the phone's drawer is
        // opened by script (not input), so what its list's arrival moves counts.
        const show = async () => {
          if (phone) {
            await page.evaluate(() => (document.getElementById('sidebar-open') as HTMLElement).click());
            await expect(page.locator('#sidebar')).toBeInViewport({ ratio: 0.99 });
          }
          await expect.poll(() => rows.count(), { timeout: 20_000 }).toBeGreaterThanOrEqual(NWIN + lagents.length);
          await settle(page);
        };
        const results: Record<string, ClsResult> = {};

        // The board (its stream, so the list follows live events), the list's
        // arrival with it.
        await page.goto(lrig.origin + '/tasks');
        await show();
        results['load, the list arriving'] = await readCls(page);

        // A live nudge: the list refreshes and is swapped whole; nothing moves.
        await resetCls(page);
        const got = page.waitForResponse((r) => new URL(r.url()).pathname === '/ui/nav/agents');
        await page.evaluate(() => (window as any).htmx.trigger(document.body, 'sse:agent.changed'));
        await got;
        await settle(page);
        results['a live refresh, nothing changed'] = await readCls(page);

        // Back and forward: away to the account page, then Back.
        await page.goto(lrig.origin + '/account');
        await settle(page);
        await resetCls(page);
        await page.goBack();
        await expect(page).toHaveURL(/\/tasks$/);
        await show();
        results['back to /tasks'] = await readCls(page);

        // A boosted navigation to the board, from a page with no panels.
        await page.goto(lrig.origin + '/agents/' + lagents[0]);
        await settle(page);
        await resetCls(page);
        await page.evaluate(() => (document.querySelector('.sidebar-tab[data-tab="tasks"]') as HTMLElement).click());
        await expect(page).toHaveURL(/\/tasks$/);
        await show();
        results['boosted navigation to /tasks'] = await readCls(page);

        console.log(`[cls ${vp.name}] long sidebar list: ` + Object.entries(results).map(([k, r]) => `${k} ${r.total}`).join(' | '));
        const bad = Object.entries(results).filter(([, r]) => r.total >= BAR).map(([k, r]) => report(k, r));
        expect(bad).toEqual([]);

        // POSITIVE CONTROL: the instrument sees the list move when it does — a
        // block pushed in above the rows, by script.
        await page.waitForTimeout(600);
        await resetCls(page);
        await page.evaluate(() => {
          const d = document.createElement('div');
          d.style.height = '160px';
          document.querySelector('#sidebar-agents-list')!.prepend(d);
        });
        await settle(page);
        const c = await readCls(page);
        expect(c.total, report('a block pushed in above the rows (positive control)', c)).toBeGreaterThan(BAR);
      } finally {
        await ctx.close();
      }
    });
  }
});

// --- THE ONBOARDING PAGE: GET /agents with nothing to open (a fresh database:
// e2e/emptydb) draws it instead of redirecting (internal/api/nav_agents.go
// handleAgentsHome). Its own server, on the onboarding spec's port (the suite
// runs one spec at a time; each stops its server).
test.describe('the onboarding page', () => {
  test.use({ storageState: { cookies: [], origins: [] } });
  let oserver: Running | undefined;
  const oorigin = `http://localhost:${onboardingPort}`;
  test.beforeAll(async () => {
    const emptyDSN = execFileSync('go', ['run', './e2e/emptydb'], { cwd: repoRoot, env: { ...process.env, DATABASE_URL: dsn }, encoding: 'utf8' }).trim();
    oserver = await startServer(versionA, onboardingPort, { DATABASE_URL: emptyDSN, MUSTER_MIRROR: '1' });
  });
  test.afterAll(async () => {
    await oserver?.stop();
  });

  test(`GET /agents with nothing to open (the onboarding page) shifts less than ${BAR}, at both sizes`, async ({ browser }) => {
    const bad: string[] = [];
    for (const vp of viewports) {
      const ctx = await browser.newContext({ ...vp.use, storageState: { cookies: [], origins: [] } });
      try {
        const page = await ctx.newPage();
        await signIn(page, oorigin);
        await page.addInitScript(clsInit);
        const r = await measure(page, oorigin + '/agents', '#agents-empty #onboarding-prompt-open');
        expect(new URL(page.url()).pathname, 'the onboarding page, not a redirect').toBe('/agents');
        console.log(`[cls ${vp.name}] GET /agents (onboarding) ${r.total}`);
        if (r.total >= BAR) bad.push(report(`${vp.name} onboarding`, r));
      } finally {
        await ctx.close();
      }
    }
    expect(bad).toEqual([]);
  });
});

// --- The public pages of a GoTrue-mode server. They render without a GoTrue to
// talk to (nothing on them is fetched until a form is submitted), so the server
// is started without one.
const gport = clsGotrueMainPort;
const gbrowser = clsGotrueBrowserPort;
test.describe('public pages in gotrue mode', () => {
  let gserver: Running | undefined;
  test.beforeAll(async () => {
    gserver = await startServer(versionA, gport, {
      MUSTER_AUTH_MODE: 'gotrue',
      MUSTER_DIRECT_CLIENTS: '1', // the browser reaches muster directly
      MUSTER_GOTRUE_URL: 'http://127.0.0.1:9',
      MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
      MUSTER_BROWSER_PORT: String(gbrowser),
      MUSTER_PUBLIC_URL: `http://localhost:${gbrowser}`,
    });
  });
  test.afterAll(async () => {
    await gserver?.stop();
  });

  test(`invite, claim and reset shift less than ${BAR}, at both sizes`, async ({ browser }) => {
    const bad: string[] = [];
    for (const vp of viewports) {
      const ctx = await browser.newContext({ ...vp.use, storageState: { cookies: [], origins: [] } });
      try {
        const page = await ctx.newPage();
        await page.addInitScript(clsInit);
        for (const [route, p] of Object.entries(PAGES)) {
          if (p.where !== 'public') continue;
          const r = await measure(page, `http://localhost:${gbrowser}${p.url}`, p.ready);
          console.log(`[cls ${vp.name}] ${route} ${r.total}`);
          if (r.total >= BAR) bad.push(report(`${vp.name} ${route}`, r));
        }
      } finally {
        await ctx.close();
      }
    }
    expect(bad).toEqual([]);
  });
});

// --- The signed-in GoTrue pages: an admin's account pages, the admin pages and
// the plugins page, as a GoTrue-mode server draws them for a signed-in admin —
// against the real GoTrue image (e2e/gotrue/compose.yml), passkeys on, plugins
// on. The admin is claimed the way invites.spec.ts claims one.
const signedURL = `http://localhost:${clsSignedBrowserPort}`;
const signedGotrue = `http://127.0.0.1:${clsSignedGotruePort}`;
const signedCompose = path.join(e2eRoot, 'gotrue', 'compose.yml');
const signedComposeEnv = {
  ...process.env,
  MUSTER_E2E_GOTRUE_PROJECT: `muster-e2e-gotrue-${clsSignedGotruePort}`,
  MUSTER_E2E_GOTRUE_PORT: String(clsSignedGotruePort),
  MUSTER_E2E_GOTRUE_SITE: signedURL,
  MUSTER_E2E_GOTRUE_PASSKEYS: 'true',
};
// The plugin the signed-in measurement's content entry sits under (pluginfix contententry).
const clsContentPlugin = 'cls-content';
test.describe('signed-in pages in gotrue mode', () => {
  let sserver: Running | undefined;
  test.use({ storageState: { cookies: [], origins: [] } });
  test.beforeAll(async () => {
    test.setTimeout(300_000);
    execFileSync('docker', ['compose', '-f', signedCompose, 'up', '-d', '--wait'], { env: signedComposeEnv, stdio: 'inherit' });
    execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: { ...process.env, DATABASE_URL: dsn } });
    sserver = await startServer(versionA, clsSignedMainPort, {
      MUSTER_AUTH_MODE: 'gotrue',
      MUSTER_DIRECT_CLIENTS: '1', // the browser reaches muster directly
      MUSTER_GOTRUE_URL: signedGotrue,
      MUSTER_GOTRUE_JWT_SECRET: gotrueSecret,
      MUSTER_BROWSER_PORT: String(clsSignedBrowserPort),
      MUSTER_PUBLIC_URL: signedURL,
      MUSTER_PLUGINS: '1',
      // The built-in officer store, with no officer declared: /teams/{id}/officers.
      MUSTER_OFFICERS: '[]',
      MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x2e).toString('base64'),
      MUSTER_CONNECT_PORT: String(clsSignedConnectPort),
      MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${clsSignedConnectPort}`,
    });
  });
  test.afterAll(async () => {
    await sserver?.stop();
    try {
      pluginfix('rmplugin', '1', clsContentPlugin);
    } catch (e) {
      console.log(`[cls] removing the content fixture: ${e}`);
    }
    execFileSync('docker', ['compose', '-f', signedCompose, 'down', '-v'], { env: signedComposeEnv, stdio: 'inherit' });
    // The claim bound user 1 to this spec's GoTrue user: unbind it again, or the
    // next spec that claims the admin (gotrue-login does, without a reset of its
    // own) is refused.
    execFileSync('go', ['run', './e2e/seed', '--accounts-only'], { cwd: repoRoot, stdio: 'inherit', env: { ...process.env, DATABASE_URL: dsn } });
  });

  test(`passkeys, plugins and the admin pages shift less than ${BAR}, at both sizes`, async ({ browser }) => {
    test.setTimeout(180_000);
    // Claim the admin (the server binary prints the link), signed in by the claim.
    const claim = execFileSync(serverBinary(versionA), ['invite', '--claim-admin'], {
      env: { ...process.env, DATABASE_URL: dsn, MUSTER_PUBLIC_URL: signedURL, MUSTER_GOTRUE_URL: signedGotrue, MUSTER_GOTRUE_JWT_SECRET: gotrueSecret },
    }).toString().trim();
    const email = `cls-admin-${Date.now()}@example.com`;
    const pw = 'e2e-admin-password-not-a-real-one';
    const first = await browser.newContext({ storageState: { cookies: [], origins: [] } });
    const fp = await first.newPage();
    await fp.goto(claim);
    await fp.fill('#claim-email', email);
    await fp.fill('#claim-password', pw);
    await fp.fill('#claim-password2', pw);
    await Promise.all([fp.waitForURL(landedHome(signedURL)), fp.click('button[type=submit]')]);
    // A team this admin manages, for its page (the TEAM url): made through the
    // admin page's own form. The accounts reset in afterAll removes it (a team
    // is a users row).
    const teamName = `CLS team ${Date.now().toString(36)}`;
    await fp.goto(signedURL + '/admin/teams');
    await fp.fill('#team-name', teamName);
    await fp.selectOption('#team-manager', { label: email });
    await Promise.all([fp.waitForURL(signedURL + '/admin/teams'), fp.click('form[action="/admin/teams"] button[type=submit]')]);
    const teamID = await fp.locator('#admin-teams [data-team-id]', { has: fp.locator('[data-team-name]', { hasText: teamName }) }).getAttribute('data-team-id');
    expect(teamID, 'the team was made').toMatch(/^\d+$/);
    // An officer of the admin's, for its page (the OFFICER url): created by the
    // wizard's own POST, as the form submits it.
    const made = await fp.request.post(signedURL + '/officers/new', {
      headers: { Origin: signedURL },
      form: { template: 'blank', name: 'CLS officer', charter: 'Measure nothing; never post.', starter_prompts: 'What are you working on?\nWhat is waiting on me?\nWhat did you do today?', runtime: 'auto', wake: 'manual', mode: 'shadow' },
      maxRedirects: 0,
    });
    expect(made.status(), 'the officer was made').toBe(303);
    await first.close();
    // A content entry of that officer's (the CONTENT_ENTRY url): no route makes
    // one without an officer run, so the fixture does. The admin is user 1 (the
    // claim bound it); rmplugin in afterAll removes it.
    const entryID = pluginfix('contententry', '1', 'cls-officer:main', clsContentPlugin, 'example.social', 'A post measured for layout shift.');
    expect(entryID, 'the content entry was made').toMatch(/^\d+$/);

    const bad: string[] = [];
    for (const vp of viewports) {
      const ctx = await browser.newContext({ ...vp.use, storageState: { cookies: [], origins: [] } });
      try {
        // Each size signs in on its own: GoTrue's access tokens live 5 s here and a
        // refresh rotates the refresh token, so another context's cookies go stale.
        const page = await ctx.newPage();
        await page.goto(signedURL + '/login');
        await page.fill('#muster-email', email);
        await page.fill('#muster-password', pw);
        await Promise.all([page.waitForURL(landedHome(signedURL)), page.click('button[type=submit]')]);
        await page.addInitScript(clsInit);
        for (const [route, p] of Object.entries(PAGES)) {
          if (p.where !== 'signed-in') continue;
          const url = p.url === 'TEAM' ? `/teams/${teamID}` : p.url === 'TEAM_OFFICERS' ? `/teams/${teamID}/officers`
            : p.url === 'TEAM_CHIEF' ? `/teams/${teamID}/chief`
            : p.url === 'TEAM_CONNECTORS' ? `/teams/${teamID}/connectors` : p.url === 'TEAM_HOSTS' ? `/teams/${teamID}/hosts`
            : p.url === 'TEAM_PLUGINS' ? `/teams/${teamID}/plugins`
            : p.url === 'OFFICER' ? '/officers/cls-officer:main' : p.url === 'OFFICER_EDIT' ? '/officers/cls-officer:main/edit'
            : p.url === 'CONTENT_ENTRY' ? `/plugins/content-entries/${entryID}` : p.url;
          const r = await measure(page, signedURL + url, p.ready);
          console.log(`[cls ${vp.name}] ${route} ${r.total}`);
          if (r.total >= BAR) bad.push(report(`${vp.name} ${route}`, r));
        }
      } finally {
        await ctx.close();
      }
    }
    // The measured officer goes (it is user 1's, in the database every spec
    // shares): through the shared server's admin API, as the operator.
    const gone = await fetch(`${baseURL}/api/officers/declared/cls-officer:main`, { method: 'DELETE', headers: { Authorization: `Bearer ${hookToken}` } });
    expect(gone.status, 'the measured officer was removed').toBe(200);
    expect(bad).toEqual([]);
  });
});

// --- THE SESSION VIEWS WITH A LIVE PREVIEW (internal/ui/plugin_chip.go): the
// header's Preview button is drawn with the page (the host reports something
// to preview in both windows: MUSTER_MIRROR_E2E_PREVIEWS_FILE) and its panel
// is position:fixed and closed, so the Rendered and Terminal views shift no
// more with them than without. Only this server (and plugin-chip.spec's and
// previews.spec's) sets MUSTER_PLUGIN_ORIGINS; the viewer plugin is minted
// through the real /plugins form and removed after.
const chipZone = 'https://*.viewer.example.net';
const crig = new MirrorRig(clsChipPort, 'e2e-clschip', { MUSTER_PLUGINS: '1', MUSTER_PLUGIN_ORIGINS: chipZone });
let chipPluginName = '';

test.describe('the session views with a live preview', () => {
  test.use({ storageState: { cookies: [], origins: [] } });
  test.beforeAll(async () => {
    test.setTimeout(180_000);
    await crig.start();
    const now = Math.floor(Date.now() / 1000);
    const tr = crig.transcript(cc.prompt('measure the chip') + cc.reply('Measured.'), 'chip');
    const windows = crig.transcript(`work|@1|1|1|claude|${now - 60}|${tr}\nwork|@2|2|0|zsh|${now - 120}|\n`, 'windows');
    const previews = crig.transcript('@1 1 1\n@2 1 0\n', 'previews');
    await crig.startHost({ MUSTER_MIRROR_E2E_WINDOWS_FILE: windows, MUSTER_MIRROR_E2E_REFRESH: '300ms', MUSTER_MIRROR_E2E_PREVIEWS_FILE: previews });
  });

  test.afterAll(async () => {
    if (chipPluginName) pluginfix('rmplugin', '1', chipPluginName);
    await crig.stop();
  });

  test(`the Rendered and Terminal views with the Preview button shift less than ${BAR}, at both sizes`, async ({ browser }) => {
    test.setTimeout(180_000);
    const q = (w: string) => `host=${encodeURIComponent(crig.host)}&session=work&window=${encodeURIComponent(w)}`;
    const bad: string[] = [];
    for (const vp of viewports) {
      const ctx = await browser.newContext({ ...vp.use, storageState: { cookies: [], origins: [] } });
      try {
        const page = await ctx.newPage();
        await signIn(page, crig.origin);
        await crig.waitListed(page, 'data-mirror-claude');
        if (!chipPluginName) {
          chipPluginName = 'e2e-clschip-' + Date.now().toString(36);
          const form = new URLSearchParams({ name: chipPluginName, label: 'Example viewer', data_scope: 'example', origin: chipZone,
            entry_url: 'https://w.viewer.example.net/__muster/enter' });
          form.append('capability', 'viewer');
          const r = await page.request.post(crig.origin + '/plugins', {
            headers: { Origin: crig.origin, 'Content-Type': 'application/x-www-form-urlencoded' }, data: form.toString() });
          expect(r.status(), 'the viewer plugin was minted').toBe(200);
        }
        // The host's counts have reached muster for both windows.
        for (const w of ['@1', '@2']) {
          await expect
            .poll(async () => (await (await page.request.get(crig.origin + `/ui/mirror/preview-button?${q(w)}`)).text()).includes('id="preview-toggle"'), {
              message: `the host reported ${w}'s previews`,
              timeout: 20_000,
            })
            .toBe(true);
        }
        await page.addInitScript(clsInit);
        for (const [label, url, ready] of [
          ['VIEW with a Preview button', `/mirror/view?${q('@1')}`, '#mv-log [data-bubble="user"]'],
          ['TERMINAL with a Preview button', `/mirror/terminal?${q('@2')}`, '#term'],
        ] as const) {
          const r = await measure(page, crig.origin + url, ready);
          // The state measured: the button is there.
          // (in the header row on a desktop, in its second row on a phone).
          await expect(page.locator('header [data-preview-toggle]:visible'), `${label}: the Preview button is drawn`).toHaveCount(1);
          console.log(`[cls ${vp.name}] ${label} ${r.total}`);
          if (r.total >= BAR) bad.push(report(`${vp.name} ${label}`, r));
        }
      } finally {
        await ctx.close();
      }
    }
    expect(bad).toEqual([]);
  });
});

// --- AN APP TAB'S PAGE (internal/ui/app_page.go): its own server (plugins and
// MUSTER_PLUGIN_ORIGINS on, the stub's zone) and the stub app plugin
// plugin-app.spec.ts frames (lib/appstub.ts, behind the previews specs' TLS
// edge), media off: what is measured is muster's page — the header, the mint
// at load and the frame swapped in — not the stub's. Its own browser, because
// the stub's zone resolves to the edge only by a launch flag; the app plugin
// is minted through the real /plugins form and removed after.
test.describe("the app tab's page", () => {
  let aserver: Running | undefined;
  const aorigin = `http://localhost:${clsAppPort}`;
  const astub = new AppStub(aorigin, clsAppStubPort, clsAppEdgePort, false);
  let appName = '';
  test.beforeAll(async () => {
    test.setTimeout(120_000);
    await astub.start();
    aserver = await startServer(versionA, clsAppPort, { MUSTER_PLUGINS: '1', MUSTER_PLUGIN_ORIGINS: APP_ZONE });
  });
  test.afterAll(async () => {
    if (appName) pluginfix('rmplugin', '1', appName);
    await aserver?.stop();
    await astub.stop();
  });

  // measureApp is measure() for this page, with the two gaps measure()
  // leaves here closed:
  //   - the frame's swap must have LANDED before settle starts: the mint is
  //     async, so a swap later than settle's quiet window was read before it
  //     happened (a 2.5 s delayed mint read 0). So: the stub's own page drawn
  //     inside the frame first, then settle, then the read.
  //   - 🔴 the reading is total + excluded. Measured (Chromium 153): in a
  //     context with isMobile, every layout shift in roughly the first 500 ms
  //     after navigation carries hadRecentInput with no input at all (on
  //     /tasks as well as here; hasTouch alone does not do it, a desktop
  //     context does not). The swap lands inside that window, so on the phone
  //     its shifts were excluded. This measurement gives no input after the
  //     navigation, so every flagged shift is unprovoked and is counted.
  //     ⚠ The rest of this file still reads `total` alone: a pre-existing gap
  //     for every phone measurement, not closed here.
  async function measureApp(page: Page, url: string, ready: string, route: string): Promise<ClsResult> {
    const before = astub.entries.length;
    await page.goto(url);
    await expect(page.frameLocator('[data-app-frame]').locator('#stub-app'), `${route}: the stub page is drawn in the frame`).toBeVisible({ timeout: 20_000 });
    await expect(page.locator(ready).first(), `${url} drew its content (${ready})`).toBeVisible();
    await settle(page);
    const r = await readCls(page);
    // The state measured: the frame reached the stub and its code redeemed.
    await expect.poll(() => astub.entries.length, { message: `${route}: the frame reached the stub` }).toBeGreaterThan(before);
    expect(astub.entries[astub.entries.length - 1].status, `${route}: the frame's code redeemed`).toBe(200);
    return r;
  }
  // shiftAfterSwap (an init script) inserts a 160px block above the header 50
  // ms after a frame with a src is inserted: the positive control's shift.
  const shiftAfterSwap = `(() => {
    new MutationObserver((ms, o) => {
      for (const m of ms) for (const n of m.addedNodes) {
        if (n.tagName === 'IFRAME' && n.getAttribute('src')) {
          o.disconnect();
          setTimeout(() => {
            const x = document.createElement('div');
            x.style.height = '160px';
            const h = document.querySelector('[data-app-header]');
            h.parentElement.insertBefore(x, h);
          }, 50);
        }
      }
    }).observe(document, { subtree: true, childList: true });
  })()`;

  test(`the server-app pages shift less than ${BAR}, at both sizes`, async () => {
    test.setTimeout(90_000);
    const browser = await chromium.launch();
    const bad: string[] = [];
    let measured = 0;
    try {
      for (const vp of viewports) {
        const ctx = await browser.newContext({ ...vp.use, storageState: { cookies: [], origins: [] } });
        try {
          const page = await ctx.newPage();
          await signIn(page, aorigin);
          await page.addInitScript(clsInit);
          for (const [route, p] of Object.entries(PAGES)) {
            if (p.where !== 'app-plain') continue;
            const r = await measure(page, aorigin + p.url, p.ready);
            measured++;
            console.log(`[cls ${vp.name}] ${route} ${r.total}`);
            if (r.total >= BAR) bad.push(report(`${vp.name} ${route}`, r));
          }
        } finally {
          await ctx.close();
        }
      }
    } finally {
      await browser.close();
    }
    expect(measured, 'positive control: the server-app pages were measured at both sizes').toBe(4);
    expect(bad).toEqual([]);
  });

  test(`GET /apps/{id} with its frame loaded shifts less than ${BAR}, at both sizes`, async () => {
    test.setTimeout(120_000);
    const browser = await chromium.launch({ args: appStubArgs(clsAppEdgePort) });
    const bad: string[] = [];
    try {
      for (const vp of viewports) {
        const ctx = await browser.newContext({ ...vp.use, ignoreHTTPSErrors: true, storageState: { cookies: [], origins: [] } });
        try {
          const page = await ctx.newPage();
          await signIn(page, aorigin);
          if (!appName) {
            appName = 'e2e-clsapp-' + Date.now().toString(36);
            const form = new URLSearchParams({ name: appName, label: 'Example app', data_scope: 'example', origin: APP_ZONE, entry_url: APP_ENTRY,
              app_label: 'Example app', app_icon: 'video' });
            form.append('capability', 'app');
            const r = await page.request.post(aorigin + '/plugins', {
              headers: { Origin: aorigin, 'Content-Type': 'application/x-www-form-urlencoded' }, data: form.toString() });
            const html = await r.text();
            expect(r.status(), 'the app plugin was minted').toBe(200);
            const token = /id="minted-plugin-token"[^>]*>(mpl_[A-Za-z0-9_-]+)</.exec(html)?.[1] ?? '';
            const self = await page.request.get(aorigin + '/plugin/v1/self', { headers: { Authorization: `Bearer ${token}` } });
            const id = String(((await self.json()) as { plugin_id: number }).plugin_id);
            astub.tokens.set(id, token);
          }
          const appID = [...astub.tokens.keys()][0];
          for (const [route, p] of Object.entries(PAGES)) {
            if (p.where !== 'app') continue;
            const url = aorigin + (p.url === 'APP' ? `/apps/${appID}` : p.url);
            // POSITIVE CONTROL, at this size: a 160px block inserted above the
            // header 50 ms after the frame is swapped in — no input, inside the
            // first 500 ms that a phone context flags as recent input — must
            // read above the bar, or the reading below means nothing.
            const control = await ctx.newPage();
            await control.addInitScript(clsInit);
            await control.addInitScript(shiftAfterSwap);
            const c = await measureApp(control, url, p.ready!, route);
            await control.close();
            console.log(`[cls ${vp.name}] ${route} positive control ${c.total} (+${c.excluded} flagged as recent input)`);
            expect(c.total + c.excluded, report(`${vp.name} ${route} positive control (an injected shift after the swap)`, c)).toBeGreaterThan(BAR);

            const page2 = await ctx.newPage();
            await page2.addInitScript(clsInit);
            const r = await measureApp(page2, url, p.ready!, route);
            await page2.close();
            console.log(`[cls ${vp.name}] ${route} ${r.total} (+${r.excluded} flagged as recent input)`);
            if (r.total + r.excluded >= BAR) bad.push(report(`${vp.name} ${route}`, r) + ` flagged: ${JSON.stringify(r.excludedShifts)}`);
          }
        } finally {
          await ctx.close();
        }
      }
    } finally {
      await browser.close();
    }
    expect(bad).toEqual([]);
  });
});
