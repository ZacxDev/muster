import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test, expect } from '../lib/fixtures';
import { signIn } from '../lib/signin';
import { dsn, repoRoot, sessionPlaceNamePort } from '../lib/env';
import { cc, MirrorRig } from '../lib/mirrorhost';
import { writeFileAtomic } from '../lib/atomic';

// THE HEADER'S ⓘ SHOWS THE SESSION'S STABLE NAME (an operator report: in an
// agent's chat, tapping the icon showed only the session's tmux name rather
// than the readable stable name every other surface shows).
//
// The ⓘ beside the Rendered view's status line is the header's one icon that
// opens something about the session. Its sheet was headed "Where it runs" and
// named the session only by its tmux address ("tmux qpvsess:3 @ <host>"). It is
// now headed by the name the header, the tab title and the sidebar row draw;
// the address stays under it (the technical detail the ⓘ is for). Between
// them, the window's codename exactly as a push spells it ("<label>@<host>"),
// each with its own Copy.
//
// A real muster-server and a real (e2emirror) muster-mirror, on a phone
// (390×844, touch) and a desktop (1280×800), each viewport its own window. The
// stable name, the codename and the tmux session are pairwise distinct, and
// none is "Where it runs".

const rig = new MirrorRig(sessionPlaceNamePort, 'e2e-place');
const origin = rig.origin;
const host = rig.host;
const stamp = Date.now().toString(36);
const agentName = 'e2e-place-' + stamp;
const now = Math.floor(Date.now() / 1000);
const tmuxSession = 'qpvsess';
const codename = 'ironbark';
const stable = { phone: 'Payroll export cleanup', desktop: 'Webhook retry audit' };
const sids = { phone: 'place-phone-' + stamp, desktop: 'place-desktop-' + stamp };
const windows = { phone: 3, desktop: 4 };
const view = (w: number) => `/mirror/view?host=${host}&session=${tmuxSession}&window=%40${w}`;
const TAIL = [
  { role: 'user', text: 'Clean up the payroll export job' },
  { role: 'assistant', text: 'Reading the export job first.' },
];

function mkchat(env: NodeJS.ProcessEnv, input = '') {
  execFileSync('go', ['run', './e2e/mkchat'], { cwd: repoRoot, input, env: { ...process.env, DATABASE_URL: dsn, MUSTER_E2E_AGENT: agentName, ...env } });
}

test.beforeAll(async () => {
  await rig.start();
  mkchat({}, JSON.stringify([{ role: 'user', content: 'Hold the fixtures.' }]));
  const rows: string[] = [];
  for (const k of ['phone', 'desktop'] as const) {
    const tr = path.join(rig.dir, sids[k] + '.jsonl');
    fs.writeFileSync(tr, cc.prompt('Clean up the payroll export job') + cc.reply('Reading the export job first.'));
    rows.push(`${tmuxSession}|@${windows[k]}|${windows[k]}|${k === 'phone' ? 1 : 0}|claude|${now - 60 * windows[k]}|${tr}`);
  }
  const windowsFile = path.join(rig.dir, 'windows');
  const labelsFile = path.join(rig.dir, 'labels.json');
  writeFileAtomic(windowsFile, rows.join('\n') + '\n');
  fs.writeFileSync(labelsFile, JSON.stringify({ [tmuxSession]: codename }));
  await rig.startHost({ MUSTER_MIRROR_E2E_WINDOWS_FILE: windowsFile, MUSTER_MIRROR_LABELS_FILE: labelsFile, MUSTER_MIRROR_INTERACTIVE: '1' });
  // Each conversation's stable name: its first good focus title.
  mkchat({
    MUSTER_E2E_FOCUS_ONLY: '1',
    MUSTER_E2E_FOCUS: JSON.stringify((['phone', 'desktop'] as const).map((k) => ({ subject: 'mirror:' + sids[k], title: stable[k], tail: TAIL }))),
  });
});

test.afterAll(async () => {
  await rig.stop();
  mkchat({ MUSTER_E2E_DELETE: '1', MUSTER_E2E_FOCUS: JSON.stringify(Object.values(sids).map((s) => ({ subject: 'mirror:' + s, title: 'x' }))) });
});

for (const vp of [
  { key: 'phone' as const, name: 'phone 390×844 touch', use: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true } },
  { key: 'desktop' as const, name: 'desktop 1280×800', use: { viewport: { width: 1280, height: 800 }, hasTouch: false, isMobile: false } },
]) {
  test.describe(vp.name, () => {
    test.use({ ...vp.use, storageState: { cookies: [], origins: [] } });

    test("the header's ⓘ is headed by the session's stable name, not its tmux title", async ({ page }) => {
      const w = windows[vp.key];
      const name = stable[vp.key];
      await signIn(page, origin);
      await rig.waitListed(page, `${codename}:${w}`);
      await page.goto(origin + view(w));

      // CONTROL: the header itself draws the stable name — the name the ⓘ
      // must agree with.
      await expect(page.locator('header [data-session-name="auto"]')).toHaveText(name);

      const info = page.locator('#mv-place-open');
      await expect(info).toBeVisible();
      if (vp.key === 'phone') await info.tap();
      else await info.click();
      const sheet = page.locator('#mv-place');
      await expect(sheet).toBeVisible();

      // The stable name heads the sheet, and is its accessible name.
      await expect(sheet.locator('#mv-place-title')).toHaveText(name);
      await expect(sheet).toHaveAccessibleName(name);
      // The sheet's heading is not the tmux title in any form.
      const heading = await sheet.locator('#mv-place-title').innerText();
      for (const raw of [codename, tmuxSession, `${tmuxSession}:${w}`, 'Where it runs']) {
        expect(heading, `the heading does not spell ${raw}`).not.toContain(raw);
      }
      // The name is the FIRST thing the sheet says: before the tmux address.
      const text = await sheet.innerText();
      expect(text.indexOf(name), 'the stable name is shown').toBeGreaterThanOrEqual(0);
      expect(text.indexOf(name), 'the name comes before the tmux address').toBeLessThan(text.indexOf(`tmux ${tmuxSession}:${w}`));
      // The address is still there, under the name, for Copy.
      await expect(sheet.locator('[data-info-code]')).toHaveText(`tmux ${tmuxSession}:${w} @ ${host}`);

      // THE CODENAME, AS A PUSH SPELLS IT (mirror.Place.Codename): the
      // window's label and its host, compact — between the name and the
      // tmux address, so the owner can tell which session a "<codename>@<host>
      // · …" notification was about. Each row's Copy copies its own text.
      const codenameText = `${codename}:${w}@${host}`;
      await expect(sheet.locator('[data-info-codename]')).toHaveText(codenameText);
      expect(text.indexOf(codenameText), 'the codename comes after the name').toBeGreaterThan(text.indexOf(name));
      expect(text.indexOf(codenameText), 'the codename comes before the tmux address').toBeLessThan(text.indexOf(`tmux ${tmuxSession}:${w}`));
      await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], { origin });
      const copyCodename = sheet.locator('[data-info-copy-codename]');
      await expect(copyCodename).toHaveAccessibleName('Copy codename');
      if (vp.key === 'phone') await copyCodename.tap();
      else await copyCodename.click();
      await expect(copyCodename).toHaveText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText()), "the codename's Copy copies the codename").toBe(codenameText);
      const copyAddress = sheet.locator('[data-info-copy]');
      if (vp.key === 'phone') await copyAddress.tap();
      else await copyAddress.click();
      await expect(copyAddress).toHaveText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText()), "the address's Copy still copies the address").toBe(`tmux ${tmuxSession}:${w} @ ${host}`);

      await page.keyboard.press('Escape');
      await expect(sheet).toBeHidden();

      // A RENAME IN PLACE (the ⋯ menu's Rename…, no reload) renames the ⓘ too
      // — its sheet's heading and its trigger's name — and every question
      // card's "Cancel question" dialog on the page. No question is open in
      // this rig, so a stand-in carrying the dialog's name mark is placed;
      // renameScript sets every such mark from the answer's event.
      await page.evaluate(() => {
        const s = document.createElement('span');
        s.id = 'e2e-cancel-name';
        s.setAttribute('data-ask-cancel-name', '');
        s.textContent = 'stale';
        document.body.appendChild(s);
        (window as unknown as { __placeMarker: string }).__placeMarker = 'same-page';
      });
      const renamed = `Ledger review ${vp.key}`;
      await page.locator('#switcher-more-btn').first().click();
      await page.locator('#switcher-rename').click();
      const dialog = page.locator('#session-rename');
      await expect(dialog).toBeVisible();
      await dialog.locator('input[name="name"]').fill(renamed);
      await dialog.getByRole('button', { name: 'Save', exact: true }).click();
      await expect(dialog).toBeHidden();
      await expect(page.locator('header [data-session-name="manual"]')).toHaveText(renamed);
      expect(await page.evaluate(() => (window as unknown as { __placeMarker?: string }).__placeMarker), 'renamed in place, not by a reload').toBe('same-page');
      await expect(page.locator('#e2e-cancel-name'), 'the Cancel dialogs read the new name').toHaveText(renamed);
      await expect(info).toHaveAccessibleName(`Where ${renamed} runs`);
      if (vp.key === 'phone') await info.tap();
      else await info.click();
      await expect(sheet).toBeVisible();
      await expect(sheet.locator('#mv-place-title'), 'the ⓘ is headed by the new name without a reload').toHaveText(renamed);
      await expect(sheet).toHaveAccessibleName(renamed);
      await expect(sheet.locator('[data-info-code]')).toHaveText(`tmux ${tmuxSession}:${w} @ ${host}`);
    });
  });
}
