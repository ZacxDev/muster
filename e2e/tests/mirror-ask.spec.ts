import { execFileSync, spawn, ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Page } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { binDir, dsn, mirrorAskPort, repoRoot, versionTerm } from '../lib/env';
import { serverBinary, startServer, Running } from '../lib/server';
import { writeFileAtomic } from '../lib/atomic';
import { touchDrag } from '../lib/touch';

// ASKUSERQUESTION IN BOTH PLACES AT ONCE, in a real browser at phone width,
// against a real muster-server (MUSTER_MIRROR=1, its own port), a real
// muster-mirror over the tunnel (the `-tags e2emirror` per-window fake, its
// window -interactive and running Claude session `ask-<stamp>`), and the REAL
// hook: `muster-mirror ask`, fed the PreToolUse payload Claude Code 2.1.289
// sends (the shape captured in internal/askq/testdata), playing the CLI's side.
//
// The hook only REGISTERS the question and returns at once, printing nothing,
// so the terminal draws its own picker while the rendered view draws the card.
// The terminal's picker is played by the fake host: while T.picker.json exists
// the picker is on screen; an answer from muster is typed into askdrive's
// FakePicker through the same verified driver the shipped binary uses, and the
// CLI's record of the result (the call and its tool_result with toolUseResult)
// is appended to the transcript. An answer "in the terminal" is the spec
// appending that record itself. T.picker.touched is someone having started to
// answer in the terminal.

const origin = `http://localhost:${mirrorAskPort}`;
const stamp = Date.now().toString(36);
const host = 'e2e-ask-' + stamp;
const claudeSession = 'ask-' + stamp;
const mirrorBin = path.join(binDir, 'muster-mirror-e2e');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mirror-ask-'));
const tr = path.join(dir, claudeSession + '.jsonl');
let server: Running | undefined;
let token = '';
const procs: ChildProcess[] = [];
let mirrorLog = '';

const rec = (o: object) => JSON.stringify(o) + '\n';
const prompt = (t: string) => rec({ type: 'user', promptId: 'p', origin: { kind: 'human' }, message: { role: 'user', content: t } });

const questions = [
  {
    question: 'Which color do you prefer?',
    header: 'Color',
    options: [
      { label: 'Red', description: 'Warm and loud' },
      { label: 'Blue', description: 'Cool and calm' },
      { label: 'Green', description: 'Somewhere between' },
    ],
    multiSelect: false,
  },
  {
    question: 'Which pets do you have?',
    header: 'Pets',
    options: [
      { label: 'Cat', description: 'Independent' },
      { label: 'Dog', description: 'Needs walks' },
      { label: 'Fish', description: 'Quiet' },
    ],
    multiSelect: true,
  },
  {
    question: 'What should the project be called?',
    header: 'Name',
    options: [
      { label: 'Alpha', description: 'First' },
      { label: 'Beta', description: 'Second' },
    ],
    multiSelect: false,
  },
];

type Question = (typeof questions)[number];

// longQuestions: the shape of a live failure — the second question too long
// for a line, so the CLI (and the fake host's picker) draws it wrapped inside a
// box, "│ " down its left edge.
const longQuestions: Question[] = [
  questions[0],
  {
    question:
      'The shared widget package renders every tool call the same way regardless of its status, so the spinner on a ' +
      'half-finished call never stops (see the notes in #12/#13). Should we fix it upstream, or patch our copy for now?',
    header: 'Where',
    options: [
      { label: 'Upstream', description: 'Fix the package' },
      { label: 'Patch', description: 'Fix our copy' },
    ],
    multiSelect: false,
  },
  questions[2],
];

// payload is the PreToolUse hook payload Claude Code sends for the call.
const payload = (toolUseID: string, qs: Question[] = questions) =>
  JSON.stringify({
    session_id: claudeSession,
    transcript_path: tr,
    cwd: dir,
    permission_mode: 'default',
    hook_event_name: 'PreToolUse',
    tool_name: 'AskUserQuestion',
    tool_input: { questions: qs },
    tool_use_id: toolUseID,
  });

// The call and its result as the CLI writes them once answered.
const askUse = (id: string) => rec({ type: 'assistant', message: { content: [{ type: 'tool_use', id, name: 'AskUserQuestion', input: { questions } }] } });
const askResult = (id: string, answers: Record<string, string>) =>
  rec({
    type: 'user',
    promptId: 'p',
    message: { content: [{ type: 'tool_result', tool_use_id: id, content: 'Your questions have been answered.' }] },
    toolUseResult: { questions, answers },
  });

interface Hook {
  done: Promise<{ code: number | null; out: string; err: string; ms: number }>;
}

// picker puts the call's picker on the terminal's screen (the CLI draws it as
// soon as the hook returns); touched says someone has started answering it;
// shown is what the picker shows (the questions asked, unless a spec says
// otherwise).
const pickerFile = () => tr + '.picker.json';
const touchedFile = () => tr + '.picker.touched';
function picker(toolUseId: string, touched = false, shown: Question[] = questions) {
  writeFileAtomic(pickerFile(), JSON.stringify({ toolUseId, questions: shown }));
  if (touched) fs.writeFileSync(touchedFile(), '');
  else fs.rmSync(touchedFile(), { force: true });
}
// answerInTerminal is the CLI recording an answer given in the terminal.
function answerInTerminal(id: string, answers: Record<string, string>) {
  fs.rmSync(pickerFile(), { force: true });
  fs.appendFileSync(tr, askUse(id) + askResult(id, answers));
}

// expectShownOnce: the call toolID is on the page once — its conversation row
// (rowID, the id its live card names in data-ask-row) shows, and its live card
// does not. By identity: the row's id and the card's tool, never its words.
async function expectShownOnce(page: Page, toolID: string, rowID: string) {
  const row = page.locator(`#mv-log [id="${rowID}"]`);
  const live = page.locator(`#mv-asks [data-ask-live][data-ask-tool="${toolID}"]`);
  await expect(row).toBeVisible();
  await expect(live, 'the live card of a call the conversation shows answered').toBeHidden();
  await expect(page.locator(`#mv-log [id="${rowID}"]:visible, #mv-asks [data-ask-live][data-ask-tool="${toolID}"]:visible`)).toHaveCount(1);
}

// registered runs the hook for a question shown in both places and checks it
// behaved as the CLI needs: quickly, with no output, exit 0.
async function registered(toolUseID: string, opts: { touched?: boolean; qs?: Question[]; shown?: Question[] } = {}) {
  picker(toolUseID, opts.touched, opts.shown ?? opts.qs ?? questions);
  const got = await hook(toolUseID, opts.qs).done;
  expect(got.code, got.err).toBe(0);
  expect(got.out, 'the hook printed something — the CLI would read it as the call\'s answer').toBe('');
  expect(got.ms, 'the hook held the call: the terminal waits on it').toBeLessThan(3000);
}

// hook runs `muster-mirror ask` as the CLI would: the payload on stdin and
// the mirror token.
function hook(toolUseID: string, qs: Question[] = questions): Hook {
  const p = spawn(mirrorBin, ['ask'], {
    env: { ...process.env, MUSTER_MIRROR_URL: origin, MUSTER_MIRROR_ALLOW_HTTP: '1', MUSTER_MIRROR_TOKEN: token },
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  procs.push(p);
  let out = '';
  let err = '';
  p.stdout?.on('data', (d) => (out += d));
  p.stderr?.on('data', (d) => (err += d));
  const start = Date.now();
  p.stdin?.end(payload(toolUseID, qs));
  return { done: new Promise((r) => p.once('exit', (code) => r({ code, out, err, ms: Date.now() - start }))) };
}

test.beforeAll(async () => {
  execFileSync('go', ['build', '-tags', 'e2emirror', '-o', mirrorBin, './cmd/muster-mirror'], { cwd: repoRoot, stdio: 'inherit' });
  server = await startServer(versionTerm, mirrorAskPort, {
    MUSTER_MIRROR: '1',
    MUSTER_AGENT_PROVISIONER: 'noop',
    MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
    MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
  });
  token = execFileSync(serverBinary(versionTerm), ['mirror', 'token', 'create', host], { env: { ...process.env, DATABASE_URL: dsn } })
    .toString()
    .trim();
  expect(token.startsWith('mmt_'), 'a mirror token was minted').toBe(true);
  fs.writeFileSync(tr, prompt('help me set the project up'));
  const windows = path.join(dir, 'windows');
  writeFileAtomic(windows, `work|@1|0|1|claude|${Math.floor(Date.now() / 1000) - 60}|${tr}\n`);
  const p = spawn(mirrorBin, [], {
    env: {
      ...process.env,
      MUSTER_MIRROR_URL: origin,
      MUSTER_MIRROR_ALLOW_HTTP: '1',
      MUSTER_MIRROR_TOKEN: token,
      MUSTER_MIRROR_HOST: host,
      MUSTER_MIRROR_INTERACTIVE: '1',
      MUSTER_MIRROR_E2E_WINDOWS_FILE: windows,
      MUSTER_MIRROR_E2E_REFRESH: '250ms',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  p.stdout?.on('data', (d) => (mirrorLog += d));
  p.stderr?.on('data', (d) => (mirrorLog += d));
  procs.push(p);
});

test.afterAll(async () => {
  for (const p of procs) {
    if (p.exitCode === null) {
      const done = new Promise((r) => p.once('exit', r));
      p.kill('SIGTERM');
      await done;
    }
  }
  await server?.stop();
  fs.rmSync(dir, { recursive: true, force: true });
});

async function openView(page: Page) {
  await signIn(page, origin);
  await page.goto(origin + `/mirror/view?host=${encodeURIComponent(host)}&session=work&window=%401`);
  await expect(page.locator('#mv-status'), `the rendered view is live (log:\n${mirrorLog})`).toHaveText('Live', { timeout: 20_000 });
}

test.describe('phone 412×915 touch', () => {
  test.use({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

  const card = (page: Page, id: string) => page.locator(`#mv-asks [data-ask-live][data-ask-tool="${id}"]`);

  // 🔴 SHOWN AT ONCE, ANSWERED HERE: the hook returns at once with no output;
  // the view's socket says the window's questions changed and the card is
  // drawn; a three-question answer — one single-select by keyboard, one
  // multi-select by touch, one in the person's own words — is typed into the
  // terminal's picker, and the CLI's record of it flips the card to answered.
  test('a question shows at once and an answer given here is typed into the terminal', async ({ page }) => {
    await openView(page);
    const told: number[] = [];
    page.on('websocket', (ws) =>
      ws.on('framereceived', (f) => {
        if (typeof f.payload === 'string' && f.payload.includes('"type":"asks"')) told.push(Date.now());
      }),
    );
    // 🔴 The page's timers are paused, so its fallback poll never runs: the
    // card can only be drawn because the socket said so.
    await page.clock.install();
    await page.reload();
    await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 20_000 });
    await page.clock.pauseAt(new Date(Date.now() + 1000));
    const toolID = 'toolu_e2e_' + stamp;
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    expect(told.length, 'the view\'s socket said the questions changed').toBeGreaterThan(0);
    await page.clock.resume();
    await expect(c.locator('fieldset')).toHaveCount(3);
    await expect(c.getByText('Cool and calm')).toBeVisible();
    await expect(c).toContainText('whichever is answered first counts');
    const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
    expect(sw, 'no horizontal scroll with the form drawn').toBeLessThanOrEqual(cw);

    const q1 = c.locator('fieldset').nth(0);
    await q1.getByRole('radio', { name: 'Red' }).focus();
    await page.keyboard.press('ArrowDown');
    await expect(q1.getByRole('radio', { name: 'Blue' })).toBeChecked();
    const q2 = c.locator('fieldset').nth(1);
    await q2.getByText('Fish', { exact: true }).tap();
    await q2.getByText('Cat', { exact: true }).tap();
    const q3 = c.locator('fieldset').nth(2);
    await q3.getByRole('textbox').fill('Gamma, the third');
    await expect(q3.getByRole('radio', { name: 'Other' })).toBeChecked();

    // 🔴 A poll that finds the question still pending leaves the form alone.
    await page.waitForResponse((r) => r.url().includes('/mirror/view/asks'));
    await expect(q1.getByRole('radio', { name: 'Blue' })).toBeChecked();
    await expect(q2.getByRole('checkbox', { name: 'Fish' })).toBeChecked();
    await expect(q3.getByRole('textbox')).toHaveValue('Gamma, the third');

    // Before the CLI writes the call, the live card is the question's only
    // place on the page: the conversation has no row for it, and the card shows.
    const rowID = await c.getAttribute('data-ask-row');
    expect(rowID, 'the live card names the conversation row of its call').toMatch(/^mt-[0-9a-f]{16}$/);
    const row = page.locator(`#mv-log [id="${rowID}"]`);
    await expect(row).toHaveCount(0);
    await expect(c).toBeVisible();

    await c.getByRole('button', { name: 'Submit answers' }).tap();
    await expect(c).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
    await expect(c).toContainText('Answered here');
    await expect(c.locator('form')).toHaveCount(0);
    // What the terminal's picker submitted — the CLI's record.
    const lines = fs.readFileSync(tr, 'utf8').trim().split('\n').map((l) => JSON.parse(l));
    const result = lines.find((l) => l.toolUseResult && l.message?.content?.[0]?.tool_use_id === toolID);
    expect(result?.toolUseResult?.answers).toEqual({
      'Which color do you prefer?': 'Blue',
      'Which pets do you have?': 'Cat, Fish',
      'What should the project be called?': 'Gamma, the third',
    });
    expect(fs.existsSync(pickerFile()), 'the picker closed').toBe(false);
    // 🔴 SHOWN ONCE: the conversation draws the call from its result — the
    // row the live card names — and the live card goes, though the server
    // still lists it for a few minutes.
    await expect(row).toHaveAttribute('data-ask-state', 'history', { timeout: 20_000 });
    await expect(row).toContainText('Gamma, the third');
    await expectShownOnce(page, toolID, rowID!);
    // A refresh draws the conversation and polls the region in either order:
    // still once.
    await page.reload();
    await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 20_000 });
    await expect(row).toHaveAttribute('data-ask-state', 'history', { timeout: 20_000 });
    await expect(c, 'the server still lists the answered card').toHaveCount(1, { timeout: 10_000 });
    await expectShownOnce(page, toolID, rowID!);
  });

  // "OTHER" LEFT BLANK SKIPS A QUESTION, and a refused submit says so where
  // the person is: the note is at the form's top, Submit at its end, further
  // apart than a phone's screen is tall.
  test('a blank Other skips its question, and a refusal is seen from the Submit button', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_skip_' + stamp;
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    const [q1, q2, q3] = [0, 1, 2].map((i) => c.locator('fieldset').nth(i));
    await q1.getByRole('radio', { name: 'Other' }).tap();
    await q2.getByText('Cat', { exact: true }).tap();
    // Question 3 has nothing chosen: refused, and the refusal is on screen.
    const submit = c.getByRole('button', { name: 'Submit answers' });
    await submit.tap();
    await expect(c.locator('[data-ask-form] > [data-ask-error]')).toBeInViewport();
    await expect(c.locator('[data-ask-form] > [data-ask-error]')).toContainText('question 3 is not answered');
    await q3.getByText('Beta', { exact: true }).tap();
    await submit.tap();
    await expect(c).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
    const lines = fs.readFileSync(tr, 'utf8').trim().split('\n').map((l) => JSON.parse(l));
    const result = lines.find((l) => l.toolUseResult && l.message?.content?.[0]?.tool_use_id === toolID);
    expect(result?.toolUseResult?.answers).toEqual({
      'Which color do you prefer?': 'Skipped (no answer)',
      'Which pets do you have?': 'Cat',
      'What should the project be called?': 'Beta',
    });
  });

  // 🔴 THE CALL WITHOUT ITS ANSWER IS NOT THE ANSWERED CALL: a conversation
  // holding the call alone (a transcript cut between the two) draws it
  // "asking…", and the live card — the only place to answer it from — stays.
  // Once the CLI records the answer, the question shows once.
  test('the live card stays until the conversation draws the answered call', async ({ page }) => {
    await openView(page);
    await page.clock.install();
    await page.reload();
    await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 20_000 });
    const toolID = 'toolu_e2e_once_' + stamp;
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    const rowID = await c.getAttribute('data-ask-row');
    const row = page.locator(`#mv-log [id="${rowID}"]`);
    fs.appendFileSync(tr, askUse(toolID));
    await expect(row).toHaveAttribute('data-ask-state', 'waiting', { timeout: 20_000 });
    await page.waitForResponse((r) => r.url().includes('/mirror/view/asks'));
    await expect(c).toBeVisible();
    await expect(c.getByRole('button', { name: 'Submit answers' })).toBeVisible();
    answerInTerminal(toolID, { 'Which color do you prefer?': 'Blue', 'Which pets do you have?': 'Fish', 'What should the project be called?': 'Beta' });
    await expect(row).toHaveAttribute('data-ask-state', 'history', { timeout: 20_000 });
    await expect(c).toHaveAttribute('data-ask-state', 'answered-terminal', { timeout: 10_000 });
    await expectShownOnce(page, toolID, rowID!);
    // 🔴 THE CONVERSATION'S OWN CHANGES DECIDE IT, NOT ONLY THE POLL: with the
    // page's timers paused (no poll runs), the row leaving the conversation
    // shows the card again, and its return hides it.
    await page.clock.pauseAt(new Date(Date.now() + 1000));
    await page.evaluate((id) => {
      const r = document.getElementById(id)!;
      const mark = document.createComment('held');
      r.replaceWith(mark);
      (window as unknown as { held: [Element, Comment] }).held = [r, mark];
    }, rowID!);
    await expect(c, 'the conversation no longer shows the call: the live card is its only place').toBeVisible();
    await page.evaluate(() => {
      const [r, mark] = (window as unknown as { held: [Element, Comment] }).held;
      mark.replaceWith(r);
    });
    await expectShownOnce(page, toolID, rowID!);
    await page.clock.resume();
  });

  // ANSWERED IN THE TERMINAL: the card, form and all, flips to "answered in
  // the terminal" with the answers chosen there, and nothing is typed.
  test('an answer given in the terminal flips the card', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_term_' + stamp;
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    await c.locator('fieldset').nth(0).getByText('Red', { exact: true }).tap();
    const before = fs.readFileSync(tr, 'utf8').length;
    answerInTerminal(toolID, { 'Which color do you prefer?': 'Green', 'Which pets do you have?': 'Dog', 'What should the project be called?': 'Alpha' });
    const added = fs.readFileSync(tr, 'utf8').length - before;
    await expect(c).toHaveAttribute('data-ask-state', 'answered-terminal', { timeout: 10_000 });
    await expect(c).toContainText('Answered in the terminal');
    await expect(c).toContainText('Green');
    await expect(c.locator('form')).toHaveCount(0);
    expect(fs.readFileSync(tr, 'utf8').length - before, 'muster typed into an answered picker').toBe(added);
  });

  // 🔴 THE RACE: someone has started answering in the terminal when the answer
  // from here arrives. Nothing is typed into that picker; the card says to
  // finish it there; the terminal's answer then resolves it.
  test('an answer that loses the race to the terminal types nothing', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_race_' + stamp;
    await registered(toolID, { touched: true });
    const c = card(page, toolID);
    await expect(c).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    await c.locator('fieldset').nth(0).getByText('Blue', { exact: true }).tap();
    await c.locator('fieldset').nth(1).getByText('Dog', { exact: true }).tap();
    await c.locator('fieldset').nth(2).getByText('Beta', { exact: true }).tap();
    const before = fs.readFileSync(tr, 'utf8');
    await c.getByRole('button', { name: 'Submit answers' }).tap();
    await expect(c).toHaveAttribute('data-ask-state', 'failed', { timeout: 10_000 });
    await expect(c).toContainText('Someone else has started answering it in the terminal — finish it there.');
    await expect(c.locator('form[data-ask-form]'), 'a picker someone else is answering offers no retry').toHaveCount(0);
    await expect(c.getByRole('button', { name: 'Cancel question' }), 'it can still be dismissed from here').toHaveCount(1);
    expect(fs.readFileSync(tr, 'utf8'), 'something was submitted into a touched picker').toBe(before);
    expect(fs.existsSync(pickerFile()), 'the picker is still the terminal\'s').toBe(true);
    answerInTerminal(toolID, { 'Which color do you prefer?': 'Green', 'Which pets do you have?': 'Cat', 'What should the project be called?': 'Beta' });
    await expect(c).toHaveAttribute('data-ask-state', 'answered-terminal', { timeout: 10_000 });
    await expect(c).toContainText('Answered in the terminal');
  });

  // 🔴 A LONG QUESTION, AND A LONG ANSWER IN ONE'S OWN WORDS: the picker
  // draws the question boxed and wraps the typed answer over the text row's
  // lines (as Claude Code 2.1.289 does); both are read back as what muster
  // asked and typed, and the answer is submitted — not refused as someone
  // answering in the terminal, nor as the picker changing while typing.
  test('a long boxed question with a long answer of its own is typed into the terminal', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_long_' + stamp;
    await registered(toolID, { qs: longQuestions });
    const c = card(page, toolID);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    const own = 'The build agent needs to support running nightly batch-jobs, alongside the interactive sessions, where we are using models via a proxy.';
    // (Not Red: the historical-ask test finds ITS card by "Answer: Red".)
    await c.locator('fieldset').nth(0).getByText('Green', { exact: true }).tap();
    await c.locator('fieldset').nth(1).getByRole('textbox').fill(own);
    await c.locator('fieldset').nth(2).getByText('Beta', { exact: true }).tap();
    await c.getByRole('button', { name: 'Submit answers' }).tap();
    await expect(c, `typed (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
    const lines = fs.readFileSync(tr, 'utf8').trim().split('\n').map((l) => JSON.parse(l));
    const result = lines.find((l) => l.toolUseResult && l.message?.content?.[0]?.tool_use_id === toolID);
    expect(result?.toolUseResult?.answers).toEqual({
      [longQuestions[0].question]: 'Green',
      [longQuestions[1].question]: own,
      [longQuestions[2].question]: 'Beta',
    });
  });

  // 🔴 THE OPERATOR'S REPORT: "Multi question responses still dont work, it
  // gets stuck mid answer with 'someone else started answering'". A
  // three-question answer whose typing is lost after question 1 (the first
  // key of question 2 never reaches the picker) leaves question 1 answered in
  // the terminal; the card says muster lost track — NOT that someone else is
  // answering — and offers "Try again", which resends the same answer (no
  // form to change it); trying again continues from question 2 and the CLI
  // takes the whole answer.
  test('a three-question answer lost after question 1 is finished by trying again', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_resume_' + stamp;
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    await c.locator('fieldset').nth(0).getByText('Blue', { exact: true }).tap();
    await c.locator('fieldset').nth(1).getByText('Cat', { exact: true }).tap();
    await c.locator('fieldset').nth(1).getByText('Fish', { exact: true }).tap();
    await c.locator('fieldset').nth(2).getByText('Beta', { exact: true }).tap();
    // Key 1 answers question 1 (Blue); key 2, question 2's first, is lost.
    fs.writeFileSync(tr + '.picker.drop', '2');
    const before = fs.readFileSync(tr, 'utf8');
    await c.getByRole('button', { name: 'Submit answers' }).tap();
    await expect(c, `lost (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'failed', { timeout: 15_000 });
    await expect(c).toContainText("Muster lost track of the terminal's picker part-way through typing your answer, and nothing was submitted.");
    await expect(c).not.toContainText('started answering it');
    expect(fs.readFileSync(tr, 'utf8'), 'nothing was submitted').toBe(before);
    expect(fs.existsSync(pickerFile()), "the picker is still on the terminal's screen").toBe(true);
    // The card shows the answer it was typing, and Try again resends exactly
    // that: nothing on it can be changed (the picker holds part of it).
    await expect(c.locator('[data-ask-answer]')).toHaveText(['Answer: Blue', 'Answer: Cat, Fish', 'Answer: Beta']);
    await expect(c.locator('input[type=radio], input[type=checkbox], textarea'), 'a fixed retry: nothing editable').toHaveCount(0);
    await c.getByRole('button', { name: 'Try again' }).tap();
    await expect(c, `finished (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'answered', { timeout: 15_000 });
    await expect(c).toContainText('Answered here');
    const lines = fs.readFileSync(tr, 'utf8').trim().split('\n').map((l) => JSON.parse(l));
    const result = lines.find((l) => l.toolUseResult && l.message?.content?.[0]?.tool_use_id === toolID);
    expect(result?.toolUseResult?.answers).toEqual({
      'Which color do you prefer?': 'Blue',
      'Which pets do you have?': 'Cat, Fish',
      'What should the project be called?': 'Beta',
    });
  });

  // 🔴 THE LIVE FAILURE: options with previews. Claude Code draws such a
  // question with the cursor's preview boxed beside the options and no row
  // for an answer of one's own; muster refused it before a key as someone
  // answering in the terminal. The card shows each option's preview and no
  // "Other" for that question, and the answer is typed (a digit moves the
  // cursor, Enter takes it) and submitted.
  test('a question whose options have previews is shown with them and typed into the terminal', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_preview_' + stamp;
    const withPreviews: Question[] = [
      {
        question: 'Which layout should the report use?',
        header: 'Layout',
        options: [
          { label: 'Table', description: 'Rows', preview: 'name | size\n---- | ----\nalpha | 3' },
          { label: 'Cards', description: 'Boxes', preview: '[ alpha ]\n[ size 3 ]' },
          { label: 'List', description: 'Lines', preview: '- alpha (3)' },
        ],
        multiSelect: false,
      } as unknown as Question,
      questions[2],
    ];
    await registered(toolID, { qs: withPreviews });
    const c = card(page, toolID);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    const q1 = c.locator('fieldset').nth(0);
    await expect(q1.locator('[data-ask-preview]')).toHaveCount(3);
    await expect(q1.locator('[data-ask-preview]').nth(1)).toHaveText('[ alpha ]\n[ size 3 ]');
    await expect(q1.getByRole('radio', { name: 'Other' }), 'a preview question has no row for an answer of one\'s own').toHaveCount(0);
    await expect(c.locator('fieldset').nth(1).getByRole('radio', { name: 'Other' })).toHaveCount(1);
    const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
    expect(sw, 'no horizontal scroll with previews drawn').toBeLessThanOrEqual(cw);
    await q1.getByText('Cards', { exact: true }).tap();
    await c.locator('fieldset').nth(1).getByText('Alpha', { exact: true }).tap();
    await c.getByRole('button', { name: 'Submit answers' }).tap();
    await expect(c, `typed (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
    const lines = fs.readFileSync(tr, 'utf8').trim().split('\n').map((l) => JSON.parse(l));
    const result = lines.find((l) => l.toolUseResult && l.message?.content?.[0]?.tool_use_id === toolID);
    expect(result?.toolUseResult?.answers).toEqual({
      'Which layout should the report use?': 'Cards',
      'What should the project be called?': 'Alpha',
    });
  });

  // 🔴 CANCEL QUESTION: "We need a way to get out of question prompts (send
  // esc, with explicit confirm)". The card's "Cancel question" opens a dialog
  // naming the window; "Send Esc" sends ONE Escape to that pane (the terminal's
  // record of every key the fake picker received is checked byte for byte),
  // the picker goes, and the CLI's record of the ask declined flips the card
  // to dismissed. No step-up is asked (an operator decision).
  test('Cancel question sends one Escape after the confirm, and the card shows it dismissed', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_cancel_' + stamp;
    fs.rmSync(tr + '.picker.keys', { force: true });
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    const dlg = c.locator('[data-ask-cancel-dialog]');
    await expect(dlg).toBeHidden();
    await c.getByRole('button', { name: 'Cancel question' }).tap();
    await expect(dlg).toBeVisible();
    await expect(dlg).toHaveText(/Send Esc to work\? The question is dismissed\./);
    const [sw, cw] = await page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
    expect(sw, 'no horizontal scroll with the dialog open').toBeLessThanOrEqual(cw);
    expect(fs.existsSync(tr + '.picker.keys'), 'nothing is sent before the confirm').toBe(false);
    await dlg.getByRole('button', { name: 'Send Esc' }).tap();
    // The CLI's record of the ask declined resolves the card, as any
    // dismissal (the transient "Esc sent" note may be replaced first).
    await expect(c, `dismissed (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'declined', { timeout: 10_000 });
    await expect(c.getByRole('button', { name: 'Cancel question' })).toHaveCount(0);
    expect(fs.readFileSync(tr + '.picker.keys', 'utf8'), 'exactly one Escape reached the terminal').toBe('1b\n');
    expect(fs.existsSync(pickerFile()), 'the picker is gone').toBe(false);
  });

  // 🔴 AN ESCAPE THE TERMINAL DID NOT TAKE: the picker is still showing after
  // it. The card says so — and keeps the answer form AND Cancel (no dead end);
  // a later poll keeps it usable; when the picker finally goes (Cancel again,
  // the Escape taken), the CLI's record resolves the card.
  test('an Escape the terminal did not take leaves the card usable', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_stuck_' + stamp;
    fs.rmSync(tr + '.picker.keys', { force: true });
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    fs.writeFileSync(tr + '.picker.stuck', '');
    await c.getByRole('button', { name: 'Cancel question' }).tap();
    await c.locator('[data-ask-cancel-dialog]').getByRole('button', { name: 'Send Esc' }).tap();
    await expect(c, `the note (log:\n${mirrorLog})`).toContainText('Esc sent; the terminal still shows the question.', { timeout: 10_000 });
    expect(fs.readFileSync(tr + '.picker.keys', 'utf8'), 'one Escape was sent').toBe('1b\n');
    expect(fs.existsSync(pickerFile()), 'the picker is still up').toBe(true);
    const usable = async (why: string) => {
      await expect(c.locator('form[data-ask-form] fieldset'), `${why}: the answer form`).toHaveCount(3);
      await expect(c.getByRole('button', { name: 'Submit answers' }), `${why}: Submit`).toBeVisible();
      await expect(c.getByRole('button', { name: 'Cancel question' }), `${why}: Cancel`).toBeVisible();
    };
    await usable('after the note');
    await page.waitForResponse((r) => r.url().includes('/mirror/view/asks'));
    await page.waitForResponse((r) => r.url().includes('/mirror/view/asks'));
    await usable('after a poll');
    await expect(c.locator('[data-ask-sent-note]'), "the poll's card replaced the dismissal's").toHaveCount(0);
    await expect(c).toHaveAttribute('data-ask-state', 'pending');
    // The terminal takes the next Escape: the picker goes, the card resolves.
    fs.rmSync(tr + '.picker.stuck', { force: true });
    await c.getByRole('button', { name: 'Cancel question' }).tap();
    await c.locator('[data-ask-cancel-dialog]').getByRole('button', { name: 'Send Esc' }).tap();
    await expect(c, `resolved (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'declined', { timeout: 15_000 });
    expect(fs.existsSync(pickerFile()), 'the picker is gone').toBe(false);
  });

  // Cancel, then "Keep it": the dialog closes, nothing is sent, the question
  // stays — on the card and in the terminal.
  test('Cancel question then Keep it sends nothing', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_keep_' + stamp;
    fs.rmSync(tr + '.picker.keys', { force: true });
    await registered(toolID);
    const c = card(page, toolID);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    await c.locator('fieldset').nth(0).getByText('Green', { exact: true }).tap();
    await c.getByRole('button', { name: 'Cancel question' }).tap();
    const dlg = c.locator('[data-ask-cancel-dialog]');
    await expect(dlg).toBeVisible();
    const before = fs.readFileSync(tr, 'utf8');
    await dlg.getByRole('button', { name: 'Keep it' }).tap();
    await expect(dlg).toBeHidden();
    await page.waitForResponse((r) => r.url().includes('/mirror/view/asks'));
    await expect(c).toHaveAttribute('data-ask-state', 'pending');
    await expect(c.locator('fieldset').nth(0).getByRole('radio', { name: 'Green' }), 'the card was left as it was').toBeChecked();
    expect(fs.existsSync(tr + '.picker.keys'), 'nothing reached the terminal').toBe(false);
    expect(fs.readFileSync(tr, 'utf8')).toBe(before);
    expect(fs.existsSync(pickerFile()), "the picker is still the terminal's").toBe(true);
    answerInTerminal(toolID, { 'Which color do you prefer?': 'Green', 'Which pets do you have?': 'Cat', 'What should the project be called?': 'Beta' });
    await expect(c).toHaveAttribute('data-ask-state', 'answered-terminal', { timeout: 10_000 });
  });

  // 🔴 A QUESTION MUSTER CANNOT READ IS NOT BLAMED ON THE TERMINAL: the
  // picker is untouched but shows the question in other words than the hook
  // registered. Nothing is typed, and the card says muster could not read it —
  // NOT that someone has started answering it in the terminal.
  test('a question the terminal shows in other words is refused as unreadable, not as touched', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_unread_' + stamp;
    const shown = [{ ...questions[0], question: 'Which colour do you prefer?' }, questions[1], questions[2]];
    await registered(toolID, { shown });
    const c = card(page, toolID);
    await expect(c).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    await c.locator('fieldset').nth(0).getByText('Blue', { exact: true }).tap();
    await c.locator('fieldset').nth(1).getByText('Dog', { exact: true }).tap();
    await c.locator('fieldset').nth(2).getByText('Beta', { exact: true }).tap();
    const before = fs.readFileSync(tr, 'utf8');
    await c.getByRole('button', { name: 'Submit answers' }).tap();
    await expect(c).toHaveAttribute('data-ask-state', 'failed', { timeout: 10_000 });
    await expect(c).toContainText("Couldn't read this question off the terminal's screen as the one muster was sent — answer it in the terminal.");
    await expect(c).not.toContainText('started answering it');
    expect(fs.readFileSync(tr, 'utf8'), 'something was submitted into a picker muster could not read').toBe(before);
    expect(fs.existsSync(pickerFile()), "the picker is still the terminal's").toBe(true);
    answerInTerminal(toolID, { 'Which color do you prefer?': 'Green', 'Which pets do you have?': 'Cat', 'What should the project be called?': 'Beta' });
    await expect(c).toHaveAttribute('data-ask-state', 'answered-terminal', { timeout: 10_000 });
  });

  // An ask answered earlier is drawn from the transcript, read-only.
  test('a historical ask renders read-only with its answers', async ({ page }) => {
    const id = 'toolu_e2e_hist_' + stamp;
    fs.appendFileSync(tr, askUse(id) + askResult(id, { 'Which color do you prefer?': 'Red', 'Which pets do you have?': 'Dog', 'What should the project be called?': 'Alpha' }));
    await openView(page);
    const hc = page.locator(`#mv-log [data-ask][data-ask-state="history"]`, { hasText: 'Answer: Red' });
    await expect(hc).toBeVisible({ timeout: 20_000 });
    await expect(hc).toContainText('Answer: Dog');
    await expect(hc).toContainText('Answer: Alpha');
    await expect(hc.locator('input, textarea, button, form')).toHaveCount(0);
  });

  // 🔴 A PENDING QUESTION SURVIVES A MUSTER RESTART (the operator's report: the
  // question "expires and then it just goes to waiting for answer in
  // terminal"). The question store is in memory and the hook registers a call
  // once, so before the fix a restart (every deploy) lost the card for good.
  // Now muster itself, when the host reconnects, reads each waiting window's
  // transcript through it (the CLI writes the call when its picker opens) and
  // registers the call it shows open — no host change: the SAME question is a
  // pending card again, the conversation's no-card row is hidden behind it,
  // and an answer from here is typed into the terminal's picker as before.
  test('a pending question survives a muster restart and is answered here', async ({ page }) => {
    const toolID = 'toolu_e2e_restart_' + stamp;
    const waiting = tr + '.waiting';
    try {
      await openView(page);
      await registered(toolID);
      await expect(card(page, toolID)).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
      // The CLI has the call in its transcript while the picker shows, and its
      // session reports waiting.
      fs.appendFileSync(tr, askUse(toolID));
      fs.writeFileSync(waiting, '');

      const connects = () => (mirrorLog.match(/muster-mirror: connected to /g) ?? []).length;
      const connected = connects();
      await server!.stop();
      server = await startServer(versionTerm, mirrorAskPort, {
        MUSTER_MIRROR: '1',
        MUSTER_AGENT_PROVISIONER: 'noop',
        MUSTER_AGENT_IMAGE_REPO: 'registry.example.test/runtime',
        MUSTER_AGENT_API_URL: 'http://muster.example.test:8105',
      });
      // The host reconnects on its own (its backoff starts at a second).
      await expect.poll(connects, { message: `the host reconnected (log:\n${mirrorLog})`, timeout: 30_000 }).toBeGreaterThan(connected);
      await openView(page);
      const c = card(page, toolID);
      await expect(c, `the question is back after the restart (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 30_000 });
      expect(server.log(), 'muster read it open').toContain(`is asking an AskUserQuestion (3 question(s)) in session ${claudeSession}, read open from its transcript: registered`);
      const rowID = await c.getAttribute('data-ask-row');
      const row = page.locator(`#mv-log [id="${rowID}"]`);
      await expect(row, 'the conversation draws the open call').toHaveAttribute('data-ask-state', 'waiting', { timeout: 20_000 });
      await expect(row, 'the no-card row is hidden behind the live card').toBeHidden();
      await expect(c).toBeVisible();

      const before = fs.readFileSync(tr, 'utf8').length;
      await c.locator('fieldset').nth(0).getByText('Blue', { exact: true }).tap();
      await c.locator('fieldset').nth(1).getByText('Cat', { exact: true }).tap();
      await c.locator('fieldset').nth(2).getByText('Alpha', { exact: true }).tap();
      await c.getByRole('button', { name: 'Submit answers' }).tap();
      await expect(c).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
      await expect(c).toContainText('Answered here');
      const added = fs.readFileSync(tr, 'utf8').slice(before).trim().split('\n').map((l) => JSON.parse(l));
      const result = added.find((l) => l.toolUseResult && l.message?.content?.[0]?.tool_use_id === toolID);
      expect(result?.toolUseResult?.answers).toEqual({
        'Which color do you prefer?': 'Blue',
        'Which pets do you have?': 'Cat',
        'What should the project be called?': 'Alpha',
      });
    } finally {
      fs.rmSync(waiting, { force: true });
    }
  });
});

// 🔴 QUEUED MESSAGES NEVER COVER THE QUESTION'S SUBMIT (the operator's report:
// "the queued messages cover the submit button for the question, so I can't
// submit them"). The composer — and the queue list in it — is pinned to the
// bottom of the screen; the question card sits above it. With a full queue and
// a long question, the card's Submit must still be reachable: scrolled to, the
// point at its centre is the button itself, not the composer over it. At a
// phone and at a desktop. On origin/main the card did not shrink into the room
// left above a tall composer, so its Submit was drawn under the queue.
for (const vp of [
  { name: 'phone 412×915 touch', viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true },
  { name: 'short phone 390×664 touch', viewport: { width: 390, height: 664 }, hasTouch: true, isMobile: true },
  { name: 'desktop 1280×800', viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false },
]) {
  test.describe(vp.name, () => {
    test.use({ viewport: vp.viewport, hasTouch: vp.hasTouch, isMobile: vp.isMobile, storageState: { cookies: [], origins: [] } });

    test('with messages queued, the question’s Submit is not covered and submits', async ({ page }) => {
      await openView(page);
      // A full-looking queue: queued by the window's own route (the composer's
      // Queue posts the same), before the question is asked.
      const ids: number[] = [];
      for (let i = 0; i < 6; i++) {
        const st = await page.evaluate(async ({ host, i }) => {
          const r = await fetch('/send-queue', {
            method: 'POST',
            credentials: 'same-origin',
            headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-Requested-With': 'XMLHttpRequest' },
            body: new URLSearchParams({ host, session: 'work', window: '@1', text: `queued while a question is open, number ${i}` }),
          });
          return r.status;
        }, { host, i });
        expect(st, 'queued').toBe(204);
      }
      await page.reload();
      await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 20_000 });
      const queuedRows = page.locator('#mv-queue [data-queue-state="queued"]');
      await expect(queuedRows).toHaveCount(6);
      for (const id of await queuedRows.evaluateAll((els) => els.map((e) => Number(e.getAttribute('data-queue-id'))))) ids.push(id);

      try {
        const toolID = `toolu_e2e_cover_${vp.viewport.width}_${stamp}`;
        await registered(toolID, { qs: longQuestions });
        const c = page.locator(`#mv-asks [data-ask-live][data-ask-tool="${toolID}"]`);
        await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
        const submit = c.getByRole('button', { name: 'Submit answers' });
        await submit.scrollIntoViewIfNeeded();
        const hit = await submit.evaluate((b) => {
          const r = b.getBoundingClientRect();
          const at = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
          return { inside: !!at && (at === b || b.contains(at)), at: at ? (at.id || at.tagName) + ' ' + (at.className || '').toString().slice(0, 60) : 'nothing', top: r.top, bottom: r.bottom, vh: window.innerHeight };
        });
        expect(hit.inside, `the point at Submit's centre is Submit, not ${hit.at} (Submit ${hit.top}–${hit.bottom} of ${hit.vh})`).toBe(true);
        // And it can be used: an answer submitted with the queue still drawn.
        await c.locator('fieldset').nth(0).getByText('Blue', { exact: true }).click();
        await c.locator('fieldset').nth(1).getByText('Patch', { exact: true }).click();
        await c.locator('fieldset').nth(2).getByText('Alpha', { exact: true }).click();
        if (vp.hasTouch) await submit.tap();
        else await submit.click();
        await expect(c, `submitted (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
      } finally {
        // Tidy: the queued messages are cancelled, so no later test sees them.
        for (const id of ids) {
          await page.evaluate(async (id) => (await fetch(`/send-queue/${id}/cancel`, { method: 'POST', credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } })).status, id);
        }
      }
    });
  });
}

// 🔴 THE QUESTION DOES NOT HIDE THE CONVERSATION (the operator's report: "ask
// user question shows as an overlay and makes it impossible to see the
// conversation preceding the question"). A pending question is a card at the
// END of the conversation — in its flow, inside the one scroll region — not a
// box between the conversation and the composer that takes most of the screen.
// With a long conversation and a long question: the card is in the
// conversation and on screen when it arrives; the conversation keeps its
// height; scrolled up by a real gesture (a finger on a phone, the wheel on a
// desktop) its earliest message and the message just before the question are
// each wholly visible — the points at their top, centre and bottom are the
// message itself, not the card or the composer over it; and answering still
// works. On origin/main the card was drawn in #mv-asks above the composer,
// up to 70% of the screen tall, leaving the conversation a strip.
for (const vp of [
  { name: 'phone 412×915 touch', viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true },
  { name: 'desktop 1280×800', viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false },
]) {
  test.describe(vp.name, () => {
    test.use({ viewport: vp.viewport, hasTouch: vp.hasTouch, isMobile: vp.isMobile, storageState: { cookies: [], origins: [] } });

    test('a pending question is a card at the end of the conversation, and what preceded it can be scrolled to', async ({ page }) => {
      const tag = `${vp.viewport.width}-${stamp}`;
      const reply = (t: string) => rec({ type: 'assistant', message: { content: [{ type: 'text', text: t }] } });
      // A long conversation: 30 more exchanges, the last one marked.
      let more = prompt(`let us plan the release (${tag})`);
      for (let i = 0; i < 30; i++) {
        more += reply(`Step ${i} of the plan.\n\nThis paragraph is here so the conversation is long enough to scroll through several screens.`);
        more += prompt(`ok, step ${i} done`);
      }
      more += reply(`preceding message ${tag}: before going on I need three decisions from you.\n\n- the colour\n- the place to fix it\n- the name`);
      fs.appendFileSync(tr, more);
      await openView(page);
      const log = page.locator('#mv-log');
      // The conversation's earliest message: the transcript's first prompt
      // (other tests in this file add to the same transcript before this one).
      const earliest = log.locator('[data-bubble]').first();
      const preceding = log.locator('[data-bubble]', { hasText: `preceding message ${tag}` });
      await expect(preceding).toBeVisible({ timeout: 20_000 });

      const toolID = `toolu_e2e_inline_${vp.viewport.width}_${stamp}`;
      await registered(toolID, { qs: longQuestions });
      const c = page.locator(`[data-ask-live][data-ask-tool="${toolID}"]`);
      await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
      if (process.env.ASKQ_SHOTS) await page.screenshot({ path: path.join(process.env.ASKQ_SHOTS, `arrived-${vp.viewport.width}.png`) });

      // (b) On screen as it arrives: the point at its head's centre is the card.
      await expect.poll(async () => c.evaluate((card) => {
        const head = card.firstElementChild!.getBoundingClientRect();
        const at = document.elementFromPoint(head.left + head.width / 2, head.top + head.height / 2);
        return !!at && card.contains(at);
      }), 'the card is scrolled into view when it arrives').toBe(true);

      // (a) Scrolled up by a real gesture, the earliest message is wholly
      // visible and uncovered.
      const box = (await log.boundingBox())!;
      for (let i = 0; i < 200 && (await log.evaluate((l) => l.scrollTop)) > 0; i++) {
        if (vp.hasTouch) {
          const x = box.x + box.width / 2;
          await touchDrag(page, { x, y: box.y + box.height * 0.2 }, { x, y: box.y + box.height * 0.8 }, 6);
        } else {
          await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
          await page.mouse.wheel(0, -2000);
          await page.waitForTimeout(30);
        }
      }
      expect(await log.evaluate((l) => l.scrollTop), 'scrolled to the start of the conversation').toBe(0);
      if (process.env.ASKQ_SHOTS) await page.screenshot({ path: path.join(process.env.ASKQ_SHOTS, `scrolled-up-${vp.viewport.width}.png`) });
      const uncovered = (loc: typeof earliest) =>
        loc.evaluate((el) => {
          const r = el.getBoundingClientRect();
          const x = r.left + Math.min(r.width / 2, 24);
          const pts = [r.top + 2, r.top + r.height / 2, r.bottom - 2];
          const hits = pts.map((y) => document.elementFromPoint(x, y));
          const bad = hits.map((h, i) => (h && el.contains(h) ? '' : `${Math.round(pts[i])}:${h ? (h.id || h.tagName) : 'nothing'}`)).filter(Boolean);
          return bad.join(', ');
        });
      await expect(earliest).toContainText('help me set the project up');
      await expect(earliest).toBeInViewport();
      expect(await uncovered(earliest), 'the earliest message is wholly visible, not under the card or the composer').toBe('');
      // The conversation has the screen to be read in: scrolled up, the points
      // down the middle of the screen from the header to the composer are the
      // conversation's — not a question card over it, not a region that
      // squeezed it into a strip.
      const reading = await page.evaluate(() => {
        const l = document.getElementById('mv-log')!;
        const x = l.getBoundingClientRect().left + l.getBoundingClientRect().width / 2;
        let ok = 0, n = 0;
        for (let y = 0; y < window.innerHeight; y += 10) {
          n++;
          const at = document.elementFromPoint(x, y);
          if (at && l.contains(at) && !at.closest('[data-ask-live]')) ok++;
        }
        return ok / n;
      });
      expect(reading, `the conversation shows on ${Math.round(reading * 100)}% of the screen with a question open`).toBeGreaterThan(0.6);
      // And the message just before the question, scrolled to.
      await preceding.scrollIntoViewIfNeeded();
      expect(await uncovered(preceding), 'the message before the question is wholly visible').toBe('');

      // The card is IN the conversation, after every message in it.
      await expect(log.locator(`[data-ask-live][data-ask-tool="${toolID}"]`), 'the card is in the conversation').toHaveCount(1);
      const after = await log.evaluate((l, id) => {
        const card = l.querySelector(`[data-ask-live][data-ask-tool="${id}"]`)!;
        return Array.from(l.querySelectorAll('[data-bubble]')).every((r) => !!(r.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING));
      }, toolID);
      expect(after, 'every message comes before the card').toBe(true);

      // (c) Answering still works.
      const submit = c.getByRole('button', { name: 'Submit answers' });
      await c.locator('fieldset').nth(0).getByText('Blue', { exact: true }).click();
      await c.locator('fieldset').nth(1).getByText('Patch', { exact: true }).click();
      await c.locator('fieldset').nth(2).getByText('Alpha', { exact: true }).click();
      await submit.scrollIntoViewIfNeeded();
      if (vp.hasTouch) await submit.tap();
      else await submit.click();
      await expect(c, `submitted (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
    });
  });
}

// 🔴 OPENED ON A QUESTION ALREADY PENDING (a notification's tap): the view
// lands on the question's FIRST LINE, not the card's bottom. On open the
// card's poll and the transcript's first batch race (measured: the poll first,
// 34 ms against 44 ms); a reveal on a log with nothing in it yet, followed by
// the transcript's reset batch sticking to the bottom, left question 1 above
// the screen (this spec at 9d451102: 400 px at 412×915, 671 px at 390×664,
// 415 px at 1280×800). An ended question's card also on the page — it shows
// until the conversation's answered call hides it — must not take the
// reveal from the pending one (askScript's pending). Asserted once the page has
// SETTLED (the log's scroll position unchanged for 750 ms), never polled: the
// card at the top of an empty log puts question 1 on screen for a moment
// before the bottom-stick takes it away. On a fresh open and again on a
// reload (the snapshot's paint, then the socket).
//
// And THE REGION STAYS THE CONVERSATION'S LAST CHILD (mirrorViewScript's
// tail): after the reset batch that draws the conversation, and after rows
// stream in, #mv-asks is in the document once and is #mv-log's last child —
// asserted directly, before anything waits on the card, so a tail() that
// loses it fails HERE rather than as a card that never shows.
for (const vp of [
  { name: 'phone 412×915 touch', viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true },
  { name: 'phone 390×664 touch', viewport: { width: 390, height: 664 }, hasTouch: true, isMobile: true },
  { name: 'desktop 1280×800', viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false },
]) {
  test.describe(vp.name, () => {
    test.use({ viewport: vp.viewport, hasTouch: vp.hasTouch, isMobile: vp.isMobile, storageState: { cookies: [], origins: [] } });

    test('opened on a tall question already pending, the view lands on its first line', async ({ page }) => {
      const tag = `open-${vp.viewport.width}x${vp.viewport.height}-${stamp}`;
      const reply = (t: string) => rec({ type: 'assistant', message: { content: [{ type: 'text', text: t }] } });
      let more = prompt(`a long talk before the question (${tag})`);
      for (let i = 0; i < 20; i++) {
        more += reply(`Point ${i}.\n\nThis paragraph is here so the conversation runs to several screens before the question.`);
        more += prompt(`go on (${i}) ${tag}`);
      }
      fs.appendFileSync(tr, more);
      const log = page.locator('#mv-log');
      // #mv-asks: in the document once, and the conversation's last child.
      const regionLast = () =>
        page.evaluate(() => {
          const all = document.querySelectorAll('#mv-asks');
          const l = document.getElementById('mv-log')!;
          const last = l.lastElementChild;
          return `${all.length} in the document, in the log: ${all.length === 1 && all[0].parentElement === l}, the log's last child: ${last ? last.id || last.tagName : 'none'}`;
        });
      const want = '1 in the document, in the log: true, the log\'s last child: mv-asks';

      // An EARLIER question, answered in the terminal: the server still lists
      // its card for a few minutes, and on open it shows until the
      // conversation draws its answered call. The view must land on the
      // PENDING question, not reveal this one and count the pending one shown.
      const ended = `toolu_e2e_ended_${vp.viewport.width}x${vp.viewport.height}_${stamp}`;
      await openView(page);
      await expect(log.locator('[data-bubble]', { hasText: `go on (19) ${tag}` })).toBeVisible({ timeout: 20_000 });
      expect(await regionLast(), 'after the batch that drew the conversation (first open), the region is its last child').toBe(want);
      await registered(ended);
      await expect(page.locator(`[data-ask-live][data-ask-tool="${ended}"]`)).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
      answerInTerminal(ended, { 'Which color do you prefer?': 'Red', 'Which pets do you have?': 'Cat', 'What should the project be called?': 'Beta' });
      await expect(page.locator(`[data-ask-live][data-ask-tool="${ended}"]`)).toHaveAttribute('data-ask-state', 'answered-terminal', { timeout: 10_000 });
      await page.goto('about:blank');
      fs.appendFileSync(tr, reply(`last message before the question ${tag}`));

      // The question is pending BEFORE the view opens.
      const toolID = `toolu_e2e_open_${vp.viewport.width}x${vp.viewport.height}_${stamp}`;
      await registered(toolID, { qs: longQuestions });

      const c = page.locator(`[data-ask-live][data-ask-tool="${toolID}"]`);
      const lastMsg = log.locator('[data-bubble]', { hasText: `last message before the question ${tag}` });
      // The log's scroll position unchanged for 750 ms.
      const settle = async () => {
        let prev = -1;
        for (let i = 0; i < 40; i++) {
          const now = await log.evaluate((l) => l.scrollTop);
          if (now === prev) return;
          prev = now;
          await page.waitForTimeout(750);
        }
        throw new Error('the conversation never stopped scrolling');
      };
      // Where question 1's first line is: its top and one line below it inside
      // the conversation's box, and the point on it is the question itself.
      const firstLine = () =>
        c.evaluate((card) => {
          const l = document.getElementById('mv-log')!.getBoundingClientRect();
          const q = card.querySelector('[data-ask-question] legend .font-medium') as HTMLElement;
          const r = q.getBoundingClientRect();
          const line = parseFloat(getComputedStyle(q).lineHeight) || 20;
          const at = document.elementFromPoint(r.left + Math.min(r.width / 2, 24), r.top + line / 2);
          // The cards on the page, for a failure's message.
          const cards = Array.from(document.querySelectorAll('[data-ask-live]'))
            .map((x) => `${x.getAttribute('data-ask-tool')}:${x.getAttribute('data-ask-state')}${(x as HTMLElement).hidden ? ':hidden' : ''}`)
            .join(' ');
          if (r.top < l.top) return `above the conversation by ${Math.round(l.top - r.top)} px (cards: ${cards})`;
          if (r.top + line > l.bottom) return `below the conversation by ${Math.round(r.top + line - l.bottom)} px (cards: ${cards})`;
          if (!at || !q.contains(at)) return `covered by ${at ? at.id || at.tagName : 'nothing'}`;
          return 'in view';
        });

      for (const how of ['open', 'reload'] as const) {
        if (how === 'open') await openView(page);
        else {
          await page.reload();
          await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 20_000 });
        }
        await expect(lastMsg, `the conversation is drawn (${how})`).toBeVisible({ timeout: 20_000 });
        expect(await regionLast(), `after the batch that drew the conversation (${how}), the region is its last child`).toBe(want);
        await expect(c, `the question is drawn (${how}; log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
        await settle();
        if (process.env.ASKQ_SHOTS) await page.screenshot({ path: path.join(process.env.ASKQ_SHOTS, `opened-${how}-${vp.viewport.width}x${vp.viewport.height}.png`) });
        expect(await firstLine(), `${how}: question 1's first line is on screen`).toBe('in view');
      }

      // Rows stream in while the question is open: they go in before it.
      fs.appendFileSync(tr, reply(`streamed after the question ${tag}`));
      await expect(log.locator('[data-bubble]', { hasText: `streamed after the question ${tag}` })).toBeAttached({ timeout: 20_000 });
      expect(await regionLast(), 'after rows streamed in, the region is the conversation\'s last child').toBe(want);

      // Answered, so the next spec's view opens on its own question only.
      const submit = c.getByRole('button', { name: 'Submit answers' });
      await c.locator('fieldset').nth(0).getByText('Blue', { exact: true }).click();
      await c.locator('fieldset').nth(1).getByText('Patch', { exact: true }).click();
      await c.locator('fieldset').nth(2).getByText('Alpha', { exact: true }).click();
      await submit.scrollIntoViewIfNeeded();
      if (vp.hasTouch) await submit.tap();
      else await submit.click();
      await expect(c, `submitted (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'answered', { timeout: 10_000 });
    });
  });
}

// 🔴 A FAILED CARD SAYS WHAT HAPPENED, AND SENDS ITS ANSWER AS A MESSAGE
// (docs/mirroring.md#answer-attempts). The terminal's picker goes before the
// answer is typed (the fake host finds no picker, and sends the pane it read):
// the card fails, links to its own record on the Answers page — the attempt,
// its reason and the pane snapshot — and offers "Send as a message", which
// queues the answer for the window (no dismissal: the picker is gone) and is
// the card's attempt 2, by message. The Answers page groups the failure.
test.describe('a failed card, phone 412×915 touch', () => {
  test.use({ viewport: { width: 412, height: 915 }, hasTouch: true, isMobile: true, storageState: { cookies: [], origins: [] } });

  test('links to its failure record and sends the answer as a message', async ({ page }) => {
    await openView(page);
    const toolID = 'toolu_e2e_msg_' + stamp;
    await registered(toolID);
    const c = page.locator(`#mv-asks [data-ask-live][data-ask-tool="${toolID}"]`);
    await expect(c, `the question is drawn (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'pending', { timeout: 10_000 });
    // The picker leaves the terminal's screen before muster types.
    fs.rmSync(pickerFile(), { force: true });
    await c.locator('fieldset').nth(0).getByText('Red', { exact: true }).tap();
    await c.locator('fieldset').nth(1).getByText('Cat', { exact: true }).tap();
    await c.locator('fieldset').nth(2).getByText('Alpha', { exact: true }).tap();
    await c.getByRole('button', { name: 'Submit answers' }).tap();
    await expect(c, `the typing failed (log:\n${mirrorLog})`).toHaveAttribute('data-ask-state', 'failed', { timeout: 10_000 });
    await expect(c).toContainText('no longer on the terminal');
    const link = c.locator('[data-ask-record]');
    await expect(link).toHaveAttribute('href', '/answers?card=' + toolID);

    // Its record: one attempt, no-picker, with the pane the host read.
    const rp = await page.context().newPage();
    const tl = rp.locator('[data-testid="answers-card"]');
    // The card fails a moment before its attempt is stored, and the page is read once.
    // One that is never stored still fails here, with what the server said of it.
    await expect(async () => {
      await rp.goto(origin + '/answers?card=' + encodeURIComponent(toolID));
      const said = (server?.log() ?? '').split('\n').filter((l) => l.includes('answer attempts:')).join('\n');
      await expect(tl, `the first attempt is recorded (server log: ${said || 'no failed write'})`).toHaveAttribute('data-attempts', '1', { timeout: 1_000 });
    }).toPass({ timeout: 15_000 });
    const first = tl.locator('[data-attempt-number="1"]');
    await expect(first).toHaveAttribute('data-reason', 'no-picker');
    await expect(first.locator('[data-attempt-snapshot]')).toContainText('no picker on screen');

    // Send as a message: queued for the window, the card says so.
    await c.getByRole('button', { name: 'Send as a message' }).tap();
    await expect(c, `sent as a message (log:\n${mirrorLog})`).toContainText('Sent as a message', { timeout: 10_000 });
    await expect(c.getByRole('button', { name: 'Send as a message' }), 'the answer is not offered twice').toHaveCount(0);
    // The attempt log is written in the background (internal/api ask_attempts.go),
    // so the page is read again until the second one is in it. One that never
    // arrives still fails here.
    await expect(async () => {
      await rp.reload();
      await expect(tl).toHaveAttribute('data-attempts', '2', { timeout: 1_000 });
    }, 'the second attempt is recorded').toPass({ timeout: 15_000 });
    const second = tl.locator('[data-attempt-number="2"]');
    await expect(second).toHaveAttribute('data-reason', 'queued');
    await expect(second).toHaveAttribute('data-method', 'message');

    // The Answers page groups the failure by its reason.
    await rp.goto(origin + '/answers');
    await expect(rp.locator('[data-testid="answers-page"]')).toBeVisible();
    await expect(rp.locator('[data-answers-reason="no-picker"]')).toBeVisible();
    const [sw, cw] = await rp.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]);
    expect(sw, 'no horizontal scroll on the Answers page').toBeLessThanOrEqual(cw);
    await rp.close();

    // Tidy: the queued message is cancelled, and the CLI records the
    // question answered, so no later spec sees either.
    await page.reload();
    await expect(page.locator('#mv-status')).toHaveText('Live', { timeout: 20_000 });
    const queued = await page
      .locator('#mv-queue [data-queue-state="queued"]')
      .evaluateAll((els) => els.map((e) => Number(e.getAttribute('data-queue-id'))));
    for (const id of queued) {
      await page.evaluate(
        async (id) =>
          (await fetch(`/send-queue/${id}/cancel`, { method: 'POST', credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } })).status,
        id,
      );
    }
    answerInTerminal(toolID, { 'Which color do you prefer?': 'Red', 'Which pets do you have?': 'Cat', 'What should the project be called?': 'Alpha' });
  });
});
