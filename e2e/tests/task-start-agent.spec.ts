import crypto from 'node:crypto';
import http from 'node:http';
import { request as pwRequest } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { hookToken, taskStartAgentConnectPort, taskStartAgentFakePort, taskStartAgentPort, versionTerm } from '../lib/env';
import { startServer, Running } from '../lib/server';

// START AGENT ON A TASK'S PAGE (internal/api task_start_agent.go, docs/tasks.md
// "Start agent"), at 390px, against a real muster-server that can start
// agents: the noop agent driver behind an agent gateway, task routing on
// WITHOUT the operator in MUSTER_CHIEF_DISPATCH_OWNERS (the operator is an
// admin, whom Start agent is offered to), and a fake GitHub App listing two invented
// repositories. Synthetic data only.
//
//   an open task with no agent → its page shows Start agent → it opens a form
//   in plain words: where it runs, the AI model, the GitHub project to pick
//   (the task names none) → the form is a step-up form, and the page carries
//   the "Confirm it's you" dialog.
//
// What a press then does — the held start, the ledger, the caps, the stale
// sign-in's refusal, another owner's 404 — is the Go tests'
// (internal/api/task_start_agent_pg_test.go): the noop driver starts nothing a
// browser could see.

const origin = `http://localhost:${taskStartAgentPort}`;
const fake = `http://127.0.0.1:${taskStartAgentFakePort}`;
const REPOS = ['example-org/app', 'example-org/other'];
const APP_ACCOUNT = { login: 'e2e-taskstart', id: 6161, type: 'User' };
const APP_KEY = crypto.generateKeyPairSync('rsa', { modulusLength: 2048 }).privateKey.export({ type: 'pkcs1', format: 'pem' }).toString();

let server: Running | undefined;
let upstream: http.Server | undefined;

test.use({ storageState: { cookies: [], origins: [] }, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

test.beforeAll(async () => {
  test.setTimeout(120_000);
  upstream = http.createServer((req, res) => {
    res.setHeader('Content-Type', 'application/json');
    const u = new URL(req.url || '/', fake);
    if (u.pathname === '/app/installations') return res.end(JSON.stringify([{ id: 99, account: APP_ACCOUNT }]));
    if (u.pathname === '/app/installations/99/access_tokens') {
      return res.end(JSON.stringify({ token: 'ghs_e2e_taskstart_not_a_real_token', expires_at: new Date(Date.now() + 3600_000).toISOString() }));
    }
    if (u.pathname === '/installation/repositories') {
      return res.end(JSON.stringify({ total_count: REPOS.length, repositories: REPOS.map((full_name) => ({ full_name, private: false })) }));
    }
    res.end('{}');
  });
  await new Promise<void>((r) => upstream!.listen(taskStartAgentFakePort, '127.0.0.1', () => r()));
  server = await startServer(versionTerm, taskStartAgentPort, {
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
    // An agent gateway: without one no first turn can be delivered, and the
    // deployment cannot start an agent (the form is not drawn).
    MUSTER_AGENT_GATEWAY: 'hooks-sha256',
    MUSTER_AGENT_GATEWAY_MODEL: 'e2e-sentinel',
    MUSTER_AGENT_RUNTIME_CONFIG: '{}',
    MUSTER_AGENT_RUNTIME_INSTALL: 'exec true',
    MUSTER_AGENT_OPENROUTER_KEY: 'sk-or-e2e-taskstart-not-a-real-key',
    MUSTER_GITHUB_APP_ID: '616161',
    MUSTER_GITHUB_APP_PRIVATE_KEY: APP_KEY,
    MUSTER_GITHUB_APP_ACCOUNTS: `${APP_ACCOUNT.login}:${APP_ACCOUNT.id}`,
    MUSTER_CONNECTOR_ENCRYPTION_KEY: Buffer.alloc(32, 0x5b).toString('base64'),
    MUSTER_CONNECT_PORT: String(taskStartAgentConnectPort),
    MUSTER_AGENT_CONNECT_URL: `http://127.0.0.1:${taskStartAgentConnectPort}`,
    MUSTER_E2E_GITHUB_API: fake,
    // Task routing (its ledger: the reservation and the caps) needs plugins on.
    MUSTER_PLUGINS: '1',
    MUSTER_PLUGIN_TASK_NAMESPACES: 'tracker',
    MUSTER_TASK_ROUTING: '1',
  });
});

test.afterAll(async () => {
  await server?.stop();
  await new Promise<void>((r) => (upstream ? upstream.close(() => r()) : r()));
});

test("an open task's page offers Start agent in plain words, as a step-up form (390px)", async ({ page }) => {
  const api = await pwRequest.newContext({ baseURL: origin, extraHTTPHeaders: { Authorization: `Bearer ${hookToken}` } });
  const created = await api.post('/api/tasks', { data: { title: 'Start from the page ' + Date.now().toString(36), body: 'An invented task.' } });
  expect(created.status(), await created.text()).toBe(200);
  const { id } = (await created.json()) as { id: number };
  await api.dispose();

  await signIn(page, origin);
  await page.goto(`${origin}/tasks/${id}`);
  const block = page.locator(`[data-task-start="${id}"]`);
  await expect(block).toBeVisible();
  await block.getByText('Start agent', { exact: true }).click();
  const form = page.locator(`[data-task-start-form="${id}"]`);
  await expect(form).toBeVisible();
  await expect(form).toHaveAttribute('data-step-up-form', '');
  // By name, not by label: a label's accessible name takes in its select's
  // chosen option ("Another AI model …"), so a label match is ambiguous.
  const where = form.locator('select[name="target"]');
  await expect(where).toBeVisible();
  await expect(form).toContainText('Where it runs');
  await expect(where.locator('option')).not.toHaveCount(0);
  await expect(form.locator('input[name="model"]')).toBeVisible();
  // The task names no GitHub project: the picker is offered, its list loaded
  // only once it is opened (never while the page renders).
  await expect(form.locator(`[data-task-start-repo="${id}"] [data-combobox-input]`)).toBeVisible();
  // Plain words only on the top layer: no target ids as text.
  await expect(form).not.toContainText('pod/');
  await expect(form.getByRole('button', { name: 'Start', exact: true })).toBeVisible();
  // The page carries the "Confirm it's you" dialog the form asks through.
  await expect(page.locator('#term-confirm')).toHaveCount(1);
});
