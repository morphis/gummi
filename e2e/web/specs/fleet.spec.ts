import { expect, test } from '../fixtures/test';
import type { Page } from '@playwright/test';
import { shot } from '../fixtures/shots';

// The Spend page: the workspace's spend over a range, by day, by model and by
// session (GET /api/fleet, fleetrun's fold). Seeded with a closed session, one
// with its work committed, and one whose agent asked a question.

let ids: { closed: string; ready: string; ask: string };

test.describe.configure({ timeout: 180_000 });
test.use({
  seed: {
    run: async (ws) => {
      const closed = await ws.seedClosed('Add a wave helper');
      const ready = await ws.seedReady('Add a nod helper');
      const ask = (await ws.seedAsk('Add a bow helper')).id;
      ids = { closed, ready, ask };
    },
  },
});

async function openSpend(page: Page) {
  const phone = (page.viewportSize()?.width ?? 1440) <= 760;
  await page.getByTestId(phone ? 'tabbar-spend' : 'rail-fleet').click();
  await expect(page.getByTestId('spend')).toBeVisible();
  await expect(page.getByTestId('spend-loading')).toHaveCount(0);
}

const dollars = (n: number) => `$${(n / 100).toFixed(2)}`;

test('the ranges, the tiles, by day, by model and by session', async ({ pairedPage: page, api }, info) => {
  const phone = info.project.name === 'phone';
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  await openSpend(page);
  await expect(page.getByTestId('spend-range-week')).toHaveAttribute('aria-pressed', 'true');

  const rep = (await api('GET', `/api/fleet?from=${encodeURIComponent(new Date(Date.now() - 7 * 864e5).toISOString())}`)).json;
  expect(rep.credits).toBeGreaterThan(0);
  await expect(page.getByTestId('spend-kpi-period')).toContainText(dollars(rep.credits));
  // the footer and the page say the same week
  if (!phone) await expect(page.getByTestId('rail-week')).toHaveText(dollars(rep.credits));

  // by day: today's bar is there
  const byDay = phone ? page.locator('.days.mini') : page.getByTestId('spend-byday');
  await expect(byDay).toBeVisible();
  await expect(byDay.locator('.b.today')).toHaveCount(1);

  if (!phone) {
    // by model, biggest first
    await expect(page.getByTestId('spend-bymodel')).toContainText('e2e-implementer');
    await expect(page.getByTestId('spend-kpi-today')).toBeVisible();
    await expect(page.getByTestId('spend-kpi-running')).toBeVisible();
    await expect(page.getByTestId('spend-kpi-each')).toContainText('median');
  }

  // one row per session that spent: the closed one and the committed one
  for (const id of [ids.closed, ids.ready]) await expect(page.getByTestId(`spend-row-${id}`)).toBeVisible();
  await shot(page, info, 'spend');

  // the range picker refetches: All asks for from=all
  const all = page.waitForRequest((r) => r.url().includes('/api/fleet?from=all'));
  await page.getByTestId('spend-range-all').click();
  await all;
  await expect(page.getByTestId('spend-range-all')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByTestId(`spend-row-${ids.closed}`)).toBeVisible();
  await page.getByTestId('spend-range-today').click();
  await expect(page.getByTestId('spend-range-today')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByTestId(`spend-row-${ids.ready}`)).toBeVisible();

  // a row opens the session, and leaves the page
  await page.getByTestId(`spend-row-${ids.ready}`).click();
  await expect(page.getByTestId('spend')).toBeHidden();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.ready);
  expect(errors).toEqual([]);
});

test('reads in the dark theme too', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name !== 'desktop', 'one theme screenshot is enough');
  await page.getByTestId('btn-theme').click();
  await openSpend(page);
  await expect(page.getByTestId(`spend-row-${ids.closed}`)).toBeVisible();
  await shot(page, info, 'spend-dark');
});

// A session near its budget is flagged where the money is read: an amber tag,
// and a Raise link.
test('a session at 90% of its budget is flagged with a way to raise it', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'the phone’s alert card is asserted in the parity journey');
  await page.route('**/api/workspace', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    for (const r of body.rows) if (r.id === ids.ready) r.envelope = Math.max(1, Math.round(r.spend / 0.95));
    await route.fulfill({ response: res, json: body });
  });
  await page.reload();
  await openSpend(page);
  await expect(page.getByTestId(`spend-row-${ids.ready}`)).toContainText('% of budget');
  await expect(page.getByTestId(`spend-raise-${ids.ready}`)).toBeVisible();
  await expect(page.getByTestId(`spend-row-${ids.closed}`)).not.toContainText('% of budget');
});

// The by-day bars and the "N more" tail, against a report the test writes.
test('by day draws the report’s days, and the sessions past the first few fold into a tail', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'the bars are asserted on the desktop page');
  const day = (back: number) => {
    const d = new Date(Date.now() - back * 864e5);
    return new Date(d.getTime() - d.getTimezoneOffset() * 6e4).toISOString().slice(0, 10);
  };
  const lane = (id: string, credits: number) => ({ id, title: `Session ${id}`, kind: 'freeform', credits, tokens: {}, model: 'claude-sonnet-5-5', blocks: [] });
  const report = {
    from: new Date(Date.now() - 7 * 864e5).toISOString(), to: new Date().toISOString(), credits: 1000, allTimeCredits: 1000, allTimeSessions: 9,
    agentMs: 0, onYouMs: 0, idleMs: 0, elapsedMs: 0, byModel: [{ name: 'claude-sonnet-5-5', credits: 1000 }], peakLanes: 1,
    byDay: [6, 5, 4, 3, 2, 1, 0].map((b, i) => ({ date: day(b), credits: i === 3 ? 500 : 80, top: 'Session x' })),
    lanes: Array.from({ length: 9 }, (_, i) => lane(`FF-9${i}`, 100 - i)),
  };
  await page.route('**/api/fleet?*', (r) => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(report) }));
  await openSpend(page);
  await expect(page.getByTestId('spend-byday').locator('.b')).toHaveCount(7);
  await expect(page.getByTestId('spend-byday').locator('.b.peak')).toHaveCount(1);
  await expect(page.getByTestId('spend-more')).toContainText(/more sessions?/);
  await page.getByTestId('spend-more').click();
  await expect(page.getByTestId('spend-more')).toHaveCount(0);
});
