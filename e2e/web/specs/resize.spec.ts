import { expect, test } from '../fixtures/test';
import type { Locator, Page } from '@playwright/test';

// The page's side surfaces keep their widths by the person's drag: the session
// rail at its right edge — kept per browser, reset by a double click. (The
// terminal's own resizer has its spec in panel.spec.ts.)

test.beforeEach(({}, info) => {
  test.skip(info.project.name === 'phone', 'a phone has no rail edge to drag');
});

async function box (loc: Locator) {
  let b = null;
  await expect.poll(async () => { b = await loc.boundingBox(); return !!b }).toBe(true);
  return b!;
}

async function drag (page: Page, from: { x: number; y: number }, to: { x: number; y: number }) {
  await page.mouse.move(from.x, from.y);
  await page.mouse.down();
  await page.mouse.move(to.x, to.y, { steps: 4 });
  await page.mouse.up();
}

test('the rail is dragged at its right edge, kept across a reload, and reset', async ({ pairedPage: page }) => {
  await page.goto(page.url());
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  const rail = page.getByTestId('rail');
  const resizer = page.getByTestId('rail-resizer');
  const width = async () => Math.round((await box(rail)).width);
  const before = await width();
  // dragging the edge left narrows the rail, right widens it
  let at = await box(resizer);
  const midY = at.y + at.height / 2;
  await drag(page, { x: at.x + at.width / 2, y: midY }, { x: at.x + at.width / 2 - 60, y: midY });
  await expect.poll(width).toBeLessThan(before);
  const narrowed = await width();
  at = await box(resizer);
  await drag(page, { x: at.x + at.width / 2, y: midY }, { x: at.x + at.width / 2 + 80, y: midY });
  await expect.poll(width).toBeGreaterThan(narrowed);
  const dragged = await width();
  // the width is kept per browser: a reload draws the rail at it again
  await page.reload();
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await expect.poll(width).toBe(dragged);
  // a double click on the edge goes back to the default
  await resizer.dblclick();
  await expect.poll(width).toBe(before);
});
