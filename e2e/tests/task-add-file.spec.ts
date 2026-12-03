import { request as pwRequest } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { baseURL, hookToken } from '../lib/env';

// ADDING A FILE TO A TASK THAT EXISTS (docs/tasks.md "Files on a task"), at a
// phone and a desktop width, each set explicitly: the task's page has an
// "Add file" control; choosing a file and tapping Add file puts it on the task,
// and the task page lists it as a link to the file. Every task this spec makes
// is deleted again, whatever the outcome.
//
// 🔴 REGRESSION TEST: on the base there is no [data-task-attach] form.
//
// Every title and file name is invented.

const stamp = Date.now().toString(36);
// A PNG's leading bytes padded to 6 MiB: a phone-sized upload, well past
// what the task page's own 15 s timeout would carry on a slow link (the form
// carries its own 180 s).
const png = Buffer.concat([Buffer.from('89504e470d0a1a0a0000000d4948445200000001000000010806000000', 'hex'), Buffer.alloc(6 << 20, 0x42)]);

async function deleteTask(id: number) {
  const ctx = await pwRequest.newContext({ baseURL, extraHTTPHeaders: { Authorization: `Bearer ${hookToken}` } });
  const r = await ctx.delete(`/api/tasks/${id}`);
  expect(r.status(), `delete task ${id}: ${await r.text()}`).toBeLessThan(300);
  await ctx.dispose();
}

for (const vp of [
  { name: 'phone', viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true },
  { name: 'desktop', viewport: { width: 1280, height: 800 }, isMobile: false, hasTouch: false },
]) {
  test.describe(`at ${vp.name} width`, () => {
    test.use({ viewport: vp.viewport, isMobile: vp.isMobile, hasTouch: vp.hasTouch });

    test('Add file on a task page puts the file on the task', async ({ page, api }) => {
      test.setTimeout(120_000);
      const task = await api.createTask(`Terminal captures ${vp.name} ${stamp}`, 'A synthetic task for the add-file spec.');
      try {
        await page.goto(`/tasks/${task.id}`);
        const form = page.locator(`#task-${task.id} [data-task-attach]`);
        await expect(form).toBeVisible();
        // Its own timeout, not the page's 15 s.
        await expect(form).toHaveAttribute('hx-request', '{"timeout":180000}');
        await expect(form.getByText('Add a file (up to 10 MiB each)')).toBeVisible();
        const name = `capture-${vp.name}-${stamp}.png`;
        await form.locator('input[type="file"]').setInputFiles({ name, mimeType: 'image/png', buffer: png });
        const button = form.getByRole('button', { name: 'Add file' });
        // The button sits inside the card at this width.
        const [c, b] = [await page.locator(`#task-${task.id}`).boundingBox(), await button.boundingBox()];
        expect(c && b && b.x >= c.x && b.x + b.width <= c.x + c.width + 0.5, `button ${JSON.stringify(b)} inside card ${JSON.stringify(c)}`).toBe(true);
        await button.click();
        const link = page.locator(`#task-${task.id} a[href^="/tasks/${task.id}/attachments/"]`, { hasText: name });
        await expect(link).toBeVisible({ timeout: 60_000 });
        // It is on the task, not only on the page: a fresh load lists it.
        await page.goto(`/tasks/${task.id}`);
        await expect(page.locator(`#task-${task.id} a[href^="/tasks/${task.id}/attachments/"]`, { hasText: name })).toBeVisible();
      } finally {
        await deleteTask(task.id);
      }
    });
  });
}
