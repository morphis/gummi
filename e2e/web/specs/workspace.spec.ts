import { expect, showSession, test } from '../fixtures/test';
import type { Page } from '@playwright/test';
import { shot } from '../fixtures/shots';

// The workspace's shell against a real `gummi web`: the rail, switching sessions,
// the panel's tabs, the three-pane layout at each viewport, the theme and
// the keyboard. Routes the server does not answer yet (501) must leave a
// quiet "not available yet", never a broken page.

let ids: { gate: string; session: string; others: string[] }; // gate: a session waiting on its question

test.use({
  seed: {
    run: async (ws) => {
      const gate = (await ws.seedAsk('Add a wave helper')).id;
      const [session, ...others] = await ws.seedSessions(['Greet panics on an empty name', 'Add a shrug helper', 'Add a nod helper']);
      ids = { gate, session, others };
    },
  },
});

function watchErrors(page: Page): string[] {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  page.on('console', (m) => {
    if (m.type() === 'error' && !/501|Not Implemented|404/.test(m.text())) errors.push(m.text());
  });
  return errors;
}

test('the rail shows the seeded sessions and a session opens with its head', async ({ pairedPage: page }, info) => {
  const errors = watchErrors(page);
  // boot names the auto-picked session in the address bar; from there the
  // reload reopens it (the hash persists). A phone opens on the sessions,
  // which name no session: a reload stays on them.
  if (info.project.name === 'phone') {
    await expect(page.getByTestId('app')).toHaveAttribute('data-view', 'sessions');
    await expect(page).not.toHaveURL(/#/);
    await page.reload();
    await expect(page.getByTestId('rail')).toBeVisible();
    await page.waitForTimeout(300);
    await expect(page.getByTestId('app')).toHaveAttribute('data-view', 'sessions');
  } else {
    await expect(page).toHaveURL(/#/);
    await page.reload();
  }
  for (const id of [ids.gate, ids.session, ...ids.others]) {
    await expect(page.getByTestId(`rail-row-${id}`)).toBeVisible();
  }
  await expect(page.getByTestId(`rail-row-${ids.gate}`)).toHaveAttribute('data-status', 'needs');
  await expect(page.getByTestId('rail-group-needs')).toBeVisible();
  await page.getByTestId(`rail-row-${ids.session}`).click();
  await expect(page.getByTestId('session-title')).toHaveText('Greet panics on an empty name');
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.session);
  await expect(page).toHaveURL(new RegExp(`#${ids.session}`));
  await expect(page.getByTestId('thread')).toBeVisible();
  await shot(page, info, 'workspace');
  if (info.project.name === 'phone') await page.getByTestId('session-back').click();
  await page.getByTestId(`rail-row-${ids.gate}`).click();
  await expect(page.getByTestId('session-title')).toHaveText('Add a wave helper');
  // an open session is neither closed nor retired: its head says neither
  await expect(page.locator('[data-testid="session-closed"], [data-testid="session-retired"]')).toHaveCount(0);
  await shot(page, info, 'asking');
  expect(errors).toEqual([]);
});

test('a deep link opens the session it names, and #spend the Spend page', async ({ pairedPage: page, server }, info) => {
  await page.goto(`${server.url}/#${ids.session}`);
  await showSession(page, ids.session);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.session);
  await page.goto(`${server.url}/#spend`);
  await page.reload();
  await expect(page.getByTestId('spend')).toBeVisible();
  await expect(page.getByTestId('conversation')).toBeHidden();
  if (info.project.name === 'phone') await page.getByTestId('tabbar-sessions').click();
  await page.getByTestId(`rail-row-${ids.session}`).click();
  await expect(page.getByTestId('spend')).toBeHidden();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.session);
});

test('the Spend page and Global memory open from the rail and More, and close again', async ({ pairedPage: page }, info) => {
  const phone = info.project.name === 'phone';
  if (phone) await page.getByTestId('tabbar-spend').click();
  else await page.getByTestId('rail-fleet').click();
  await expect(page.getByTestId('spend')).toBeVisible();
  await expect(page.getByTestId('spend-kpi-period')).toBeVisible();
  if (phone) await page.getByTestId('tabbar-sessions').click();
  else await page.getByTestId(`rail-row-${ids.session}`).click();
  await expect(page.getByTestId('spend')).toBeHidden();
  if (phone) await page.getByTestId('tabbar-more').click();
  else await page.getByTestId('rail-more').click();
  await page.getByTestId('menu-memory').click();
  await expect(page.getByTestId('view-memory')).toBeVisible();
  await expect(page.getByTestId('memory-global')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('view-memory')).toBeHidden();
});

test('the page has no side panel: only the terminal opens beside the thread', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'the phone shows one view at a time');
  await expect(page.getByTestId('panel')).toBeHidden();
  for (const id of ['tab-memory', 'tab-stats', 'tab-thread']) await expect(page.getByTestId(id)).toHaveCount(0);
  await expect(page.getByTestId('panel-tabs')).toBeHidden();
  // the rail and the conversation sit side by side and never overlap
  const rail = (await page.getByTestId('rail').boundingBox())!;
  const conv = (await page.getByTestId('conversation').boundingBox())!;
  expect(rail.x + rail.width).toBeLessThanOrEqual(conv.x + 1);
  const vw = page.viewportSize()!.width;
  expect(conv.x + conv.width).toBeLessThanOrEqual(vw + 1);
  // [ folds the rail to a 64px strip of initials, and the conversation takes the room
  await page.locator('body').press('[');
  await expect(page.getByTestId('rail')).toBeHidden();
  await expect(page.getByTestId('strip-new')).toBeVisible();
  expect((await page.getByTestId('rail-strip').boundingBox())!.width).toBeLessThanOrEqual(65);
  expect((await page.getByTestId('conversation').boundingBox())!.width).toBeGreaterThan(conv.width);
  await page.getByTestId('strip-expand').click();
  await expect(page.getByTestId('rail')).toBeVisible();
});

test('the phone opens on the sessions, and a session opens from them with its own head', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name !== 'phone', 'phone only');
  // the sessions are the root screen: a plain open lands there, sessionless
  await expect(page.getByTestId('rail')).toBeVisible();
  await expect(page.getByTestId('conversation')).toBeHidden();
  await expect(page.getByTestId('tabbar')).toBeVisible();
  await expect(page.locator('#tabbar button span')).toHaveText(['Sessions', 'Schedules', 'Spend', 'Skills', 'More']);
  await expect(page.getByTestId('tabbar-needs')).toHaveText('1');
  await shot(page, info, 'sessions');
  await page.getByTestId(`rail-row-${ids.session}`).click();
  await expect(page.getByTestId('conversation')).toBeVisible();
  await expect(page.getByTestId('rail')).toBeHidden();
  await expect(page.getByTestId('tabbar')).toBeHidden();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.session);
  await expect(page.getByTestId('session-back')).toBeVisible();
  await expect(page.getByTestId('panel')).toBeHidden();
  await page.getByTestId('session-back').click();
  await expect(page.getByTestId('rail')).toBeVisible();
});

test('the theme toggles and is kept', async ({ pairedPage: page }, info) => {
  const bg = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  const before = await bg();
  const theme = await page.evaluate(() => document.documentElement.dataset.theme ?? (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'));
  if (info.project.name === 'phone') {
    await page.getByTestId('tabbar-more').click();
    await page.getByTestId('menu-theme').click();
  } else {
    await page.getByTestId('btn-theme').click();
  }
  await expect.poll(bg).not.toBe(before);
  await expect(page.locator('html')).toHaveAttribute('data-theme', theme === 'dark' ? 'light' : 'dark');
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('data-theme', theme === 'dark' ? 'light' : 'dark');
  await shot(page, info, 'theme-toggled');
});

test('j and k walk the rail, ? lists the keys, ⌘K jumps', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'keyboard on desktop');
  const selected = () => page.locator('#sessions .row[aria-current="true"]').getAttribute('data-id');
  const first = await selected();
  await page.locator('body').press('j');
  await expect.poll(selected).not.toBe(first);
  await page.locator('body').press('k');
  await expect.poll(selected).toBe(first);
  await page.locator('body').press('?');
  await expect(page.getByTestId('keys-help')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('keys-help')).toBeHidden();
  await page.keyboard.press('Control+k');
  await expect(page.getByTestId('palette')).toBeVisible();
  await page.getByTestId('palette-input').fill(ids.session);
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.session);
});

test('the Spend page opens from the rail and More opens the other surfaces', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'the phone uses its tab bar (above)');
  await page.getByTestId('rail-fleet').click();
  await expect(page.getByTestId('spend')).toBeVisible();
  await page.getByTestId('rail-more').click();
  await page.getByTestId('menu-doctor').click();
  await expect(page.getByTestId('view-doctor')).toBeVisible();
});

// The collapsed rail is a strip of initials: the open
// sessions as tiles with their status dot, a tooltip saying what each is
// doing, and the way back to the full rail.
test('the collapsed rail is a strip of tiles with a tooltip, and expands again', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'the phone has no strip');
  await expect(page.getByTestId('app')).not.toHaveClass(/rail-compact/);
  await page.getByTestId('rail-toggle').click();
  await expect(page.getByTestId('app')).toHaveClass(/rail-compact/);
  await expect(page.getByTestId('rail')).toBeHidden();
  const tile = page.getByTestId(`strip-row-${ids.gate}`);
  await expect(tile).toBeVisible();
  await tile.hover();
  await expect(tile.getByRole('tooltip')).toContainText('Add a wave helper');
  await page.getByTestId(`strip-row-${ids.session}`).click();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.session);
  await page.getByTestId('strip-expand').click();
  await expect(page.getByTestId('app')).not.toHaveClass(/rail-compact/);
  await expect(page.getByTestId(`rail-row-${ids.session}`)).toHaveClass(/\bsel\b/);
});

test('the rail filters from one menu, names what applies, and matches a status in words', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'the phone searches from its search box and the palette');
  const errors = watchErrors(page);
  const row = (id: string) => page.getByTestId(`rail-row-${id}`);
  await expect(row(ids.gate)).toBeVisible();
  await page.getByTestId('rail-filters').click();
  // a session needs no kind: only the retired kinds are offered, and there are none
  await expect(page.getByTestId('rail-kind-FF')).toHaveCount(0);
  await expect(page.getByTestId('rail-status-needs')).toContainText('1');
  await page.getByTestId('rail-status-needs').click();
  await expect(page.getByTestId('rail-status-needs')).toHaveAttribute('aria-checked', 'true');
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('rail-filters')).toBeFocused();
  // sessions that need you: the one waiting on its question and nothing else
  await expect(row(ids.gate)).toBeVisible();
  await expect(row(ids.session)).toHaveCount(0);
  await expect(row(ids.others[0])).toHaveCount(0);
  // the filter is named under the box with its own way off
  await page.getByTestId('rail-token-status-needs').getByRole('button').click();
  await expect(row(ids.session)).toBeVisible();
  await expect(row(ids.others[0])).toBeVisible();
  await expect(page.getByTestId('rail-tokens')).toBeHidden();
  // Find by title reveals the box, which matches what a row says, not only its title
  await page.getByTestId('rail-filters').click();
  await page.getByTestId('rail-find').click();
  const word = ((await page.getByTestId(`rail-row-word-${ids.gate}`).textContent()) ?? '').trim();
  expect(word).not.toBe('');
  await page.getByTestId('rail-filter').fill(word.slice(0, 12));
  await expect(row(ids.gate)).toBeVisible();
  await expect(row(ids.session)).toHaveCount(0);
  await page.getByTestId('rail-filter').fill('no such session');
  await page.getByTestId('rail-empty-clear').click();
  await expect(page.getByTestId('rail-filter')).toHaveValue('');
  await expect(row(ids.session)).toBeVisible();
  expect(errors).toEqual([]);
});
