import { request as pwRequest } from '@playwright/test';
import { test, expect } from '../lib/fixtures';
import { baseURL, hookToken } from '../lib/env';

// A TASK CARD'S ⋯ (internal/ui notes.go taskCardMenu), at a phone and a
// desktop width, each set explicitly. The card's action row holds the status
// and the ⋯; Edit and Delete are in the ⋯'s menu:
//   - Edit opens the task modal (and closes the menu), and when the modal
//     closes the focus returns to the ⋯ — the Edit item is in a closed menu by
//     then and cannot take it;
//   - Delete is two steps (Delete, then Confirm delete) and removes the card.
//
// 🔴 REGRESSION TEST: on the base, Edit and the trash button are in the action
// row itself and there is no [data-task-menu-open].
//
// Every title is invented.

const stamp = Date.now().toString(36);

async function deleteTask(id: number) {
  const ctx = await pwRequest.newContext({ baseURL, extraHTTPHeaders: { Authorization: `Bearer ${hookToken}` } });
  const r = await ctx.delete(`/api/tasks/${id}`);
  // 404: the spec deleted it through the menu already.
  expect(r.status() < 300 || r.status() === 404, `delete task ${id}: ${await r.text()}`).toBe(true);
  await ctx.dispose();
}

for (const vp of [
  { name: 'phone', viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true },
  { name: 'desktop', viewport: { width: 1280, height: 800 }, isMobile: false, hasTouch: false },
]) {
  test.describe(`at ${vp.name} width`, () => {
    test.use({ viewport: vp.viewport, isMobile: vp.isMobile, hasTouch: vp.hasTouch });

    test('Edit and Delete are behind the card’s ⋯, and each still works', async ({ page, api }) => {
      test.setTimeout(60_000);
      const task = await api.createTask(`Card menu ${vp.name} ${stamp}`, 'A synthetic task for the card-menu spec.');
      try {
        await page.goto(`/tasks/${task.id}`);
        const card = page.locator(`#task-${task.id}`);
        const row = card.locator('[data-task-actions]');
        const more = row.locator('[data-task-menu-open]');
        await expect(more).toBeVisible();
        await expect(more).toHaveAccessibleName('Task actions');
        const mb = (await more.boundingBox())!;
        expect(mb.height >= 44 && mb.width >= 44, `the ⋯ is a 44px target: ${JSON.stringify(mb)}`).toBe(true);
        // The row itself shows neither Edit nor Delete.
        await expect(row.getByRole('button', { name: 'Edit task' })).toBeHidden();
        await expect(row.locator('[data-delete-trigger]')).toBeHidden();
        await expect(row.getByLabel('Task status')).toBeVisible();

        // EDIT: opens the modal and closes the menu; closing the modal gives the
        // focus back to the ⋯.
        await more.click();
        const menu = card.locator('[data-task-menu]');
        await expect(menu).toBeVisible();
        await expect(menu).toHaveAttribute('role', 'dialog');
        await expect(more).toHaveAttribute('aria-haspopup', 'dialog');
        const box = (await menu.boundingBox())!;
        expect(box.x >= -0.5 && box.x + box.width <= vp.viewport.width + 0.5, 'the menu fits the screen').toBe(true);
        await menu.getByRole('button', { name: 'Edit task' }).click();
        await expect(menu).toBeHidden();
        await expect(page.locator('#task-modal')).toBeVisible();
        await expect(page.locator('#task-modal-body form')).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(page.locator('#task-modal')).toBeHidden();
        await expect(more, 'the focus returns to the ⋯').toBeFocused();

        // DELETE: two steps, and the card is gone.
        await more.click();
        await expect(menu).toBeVisible();
        const confirm = menu.locator('[data-delete-confirm]');
        await expect(confirm).toBeHidden();
        await menu.locator('[data-delete-trigger]').click();
        await expect(confirm).toBeVisible();
        await expect(confirm).toHaveText('Confirm delete');
        await confirm.click();
        await expect(card).toHaveCount(0, { timeout: 15_000 });
      } finally {
        await deleteTask(task.id);
      }
    });
  });
}
