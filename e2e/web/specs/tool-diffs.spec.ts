import { expect, test } from '../fixtures/test';

// An edit or write call in a turn's activity shows its change as a compact
// diff (red/green lines, the file's path, long ones folded behind "Show
// more"), and the agent's TodoWrite list sits above the composer as a
// "Todo n/m" panel that folds and goes away once everything is done.

async function open(page, server, api, title: string) {
  const made = await api('POST', '/api/sessions', { kind: 'freeform', title });
  const id = String(made.json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live', { timeout: 30_000 });
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  return id;
}

async function say(page, text: string) {
  const input = page.getByTestId('composer-input');
  await input.click();
  await input.fill(text);
  await page.keyboard.press('Enter');
}

test('an edit and a write show as diffs in the activity, the long one folded', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  await open(page, server, api, 'Diffs in the thread');
  await say(page, '[edit-diff] change the greeting');
  await expect(page.getByTestId('reply').filter({ hasText: 'Edited greet.go and wrote notes.txt.' })).toBeVisible({ timeout: 30_000 });

  const activity = page.getByTestId('activity').last();
  await activity.locator(':scope > summary').click();
  // an open head has no dangling separator after its last segment
  const head = (await activity.locator(':scope > summary').innerText()).trim();
  expect(head).not.toMatch(/[·•]\s*$/);
  const diffs = activity.getByTestId('tool-diff');
  await expect(diffs).toHaveCount(2);

  // the edit: path, one red line, one green line
  const edit = diffs.nth(0);
  await expect(edit).toContainText('greet.go');
  await expect(edit.locator('.tdiff-del .tdiff-t')).toContainText('return "hello"');
  await expect(edit.locator('.tdiff-add .tdiff-t')).toContainText('return "hello, world"');
  const red = await edit.locator('.tdiff-del').first().evaluate((el) => getComputedStyle(el).backgroundColor);
  const green = await edit.locator('.tdiff-add').first().evaluate((el) => getComputedStyle(el).backgroundColor);
  expect(red).not.toBe(green);
  await edit.scrollIntoViewIfNeeded();
  await edit.screenshot({ path: info.outputPath(`diff-edit-${info.project.name}.png`) });

  // the write: 60 added lines, 40 shown, the rest behind "Show more"
  const write = diffs.nth(1);
  await expect(write).toContainText('notes.txt');
  await expect(write.locator('.tdiff-add:visible')).toHaveCount(40);
  const more = write.getByTestId('tool-diff-more');
  await expect(more).toContainText('20 more lines');
  await more.click();
  await expect(write.locator('.tdiff-add:visible')).toHaveCount(60);
  await more.click();
  await expect(write.locator('.tdiff-add:visible')).toHaveCount(40);

  // no sideways scroll of the page itself
  const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(over).toBeLessThanOrEqual(1);
});

test('the agent’s todo list is a panel above the composer that folds and ends', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  await open(page, server, api, 'Todo panel');
  await expect(page.getByTestId('todo-panel')).toHaveCount(0);

  await say(page, '[todo] plan it');
  await expect(page.getByTestId('reply').filter({ hasText: 'Planned.' })).toBeVisible({ timeout: 30_000 });
  const panel = page.getByTestId('todo-panel');
  await expect(panel).toBeVisible();
  await expect(page.getByTestId('todo-title')).toHaveText('Todo 1/3');
  const items = page.getByTestId('todo-item');
  // a phone starts folded to one line naming the step in progress; a
  // desktop starts open
  const phone = (page.viewportSize()?.width ?? 1280) <= 760;
  if (phone) {
    await expect(items).toHaveCount(0);
    await expect(page.getByTestId('todo-now')).toHaveText('· ▸ Changing the helper');
    const h = (await panel.boundingBox())!.height;
    expect(h).toBeLessThan(70);
    await page.screenshot({ path: info.outputPath(`todo-folded-${info.project.name}.png`) });
    await page.getByTestId('todo-toggle').click();
    await expect(page.getByTestId('todo-now')).toHaveCount(0);
  } else {
    await expect(page.getByTestId('todo-now')).toHaveCount(0);
  }
  await expect(items).toHaveCount(3);
  await expect(items.nth(0)).toHaveAttribute('data-status', 'done');
  await expect(items.nth(1)).toHaveAttribute('data-status', 'active');
  await expect(items.nth(1)).toContainText('Changing the helper');
  await expect(items.nth(2)).toHaveAttribute('data-status', 'pending');

  // it sits above the composer, not over it
  const pb = (await panel.boundingBox())!;
  const cb = (await page.getByTestId('composer').boundingBox())!;
  expect(pb.y + pb.height).toBeLessThanOrEqual(cb.y + 1);
  await page.screenshot({ path: info.outputPath(`todo-${info.project.name}.png`) });

  await page.getByTestId('todo-toggle').click();
  await expect(page.getByTestId('todo-list')).toHaveCount(0);
  await expect(page.getByTestId('todo-title')).toHaveText('Todo 1/3');
  await expect(page.getByTestId('todo-now')).toContainText('Changing the helper');
  await page.getByTestId('todo-toggle').click();
  await expect(page.getByTestId('todo-item')).toHaveCount(3);

  // all done: the panel goes away
  await say(page, '[todo-done] finish');
  await expect(page.getByTestId('reply').filter({ hasText: 'Planned.' })).toHaveCount(2, { timeout: 30_000 });
  await expect(page.getByTestId('todo-panel')).toHaveCount(0);
});
