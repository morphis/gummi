import { expect, test } from '../fixtures/test';
import type { Page } from '@playwright/test';
import { shot } from '../fixtures/shots';

// Fleet stats: the workspace's run over a window, fleetrun's fold. Seeded with
// a closed session (its closing mark), one with its work committed, and
// one whose agent asked a question (an open wait on you).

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

async function openFleet(page: Page) {
  await page.getByTestId('rail-fleet').click();
  await expect(page.getByTestId('view-fleet')).toBeVisible();
}

test('the headline, the clock, the breakdowns and the timeline, to scale', async ({ pairedPage: page, api }, info) => {
  const phone = info.project.name === 'phone';
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  await openFleet(page);
  await expect(page.getByTestId('fleet-window-7d')).toHaveAttribute('aria-pressed', 'true');

  const rep = (await api('GET', `/api/fleet?from=${encodeURIComponent(new Date(Date.now() - 7 * 864e5).toISOString())}`)).json;
  expect(rep.credits).toBeGreaterThan(0);
  await expect(page.getByTestId('fleet-spent')).toContainText(`$${(rep.credits / 100).toFixed(2)}`);
  await expect(page.getByTestId('fleet-alltime')).toContainText(`${rep.allTimeSessions} session`);
  await expect(page.getByTestId('fleet-clock-agent')).toBeVisible();
  await expect(page.getByTestId('fleet-clock-you')).toBeVisible();

  // where the money went, by model, biggest first
  await expect(page.getByTestId('fleet-model-bars')).toContainText('e2e-implementer');

  // one lane per session; the closed one shows its closing, the asking one
  // its open wait on you
  const closed = page.getByTestId(`fleet-lane-${ids.closed}`);
  const asking = page.getByTestId(`fleet-lane-${ids.ask}`);
  await expect(closed).toBeVisible();
  await expect(page.getByTestId(`fleet-lane-${ids.ready}`)).toBeVisible();
  await expect(asking).toBeVisible();
  await expect(closed.locator('.blk')).not.toHaveCount(0);
  await expect(closed.locator('.closed')).toHaveCount(1);
  await expect(asking.locator('.wait.open')).toHaveCount(1);
  await expect(asking).toContainText('on you since');
  await expect(page.getByTestId('fleet-legend')).toContainText('waiting on you');
  // spans sit inside their track
  const track = await closed.locator('.track').boundingBox();
  const blk = await closed.locator('.blk').first().boundingBox();
  expect(blk!.x).toBeGreaterThanOrEqual(track!.x - 1);
  expect(blk!.x + blk!.width).toBeLessThanOrEqual(track!.x + track!.width + 3); // a 2px minimum at the edge

  if (!phone) {
    // every mark carries its numbers on hover: value first, then the name
    await page.getByTestId('fleet-model-bars').locator('tr').first().hover();
    await expect(page.getByTestId('fleet-tip')).toBeVisible();
    await expect(page.getByTestId('fleet-tip')).toContainText(/\$.*e2e-implementer$/);
    await closed.locator('.closed').hover();
    await expect(page.getByTestId('fleet-tip')).toContainText('closed');
  } else {
    // the timeline scrolls sideways on a phone instead of squeezing
    const sc = page.getByTestId('fleet-timeline-scroll');
    const [sw, cw] = await sc.evaluate((el) => [el.scrollWidth, el.clientWidth]);
    expect(sw).toBeGreaterThan(cw);
  }
  await shot(page, info, 'fleet');
  await page.getByTestId('fleet-timeline').scrollIntoViewIfNeeded();
  await shot(page, info, 'fleet-timeline');

  // the window picker refetches: all time asks for from=all
  const all = page.waitForRequest((r) => r.url().includes('/api/fleet?from=all'));
  await page.getByTestId('fleet-window-all').click();
  await all;
  await expect(page.getByTestId('fleet-span')).toContainText('whole history');
  await expect(page.getByTestId(`fleet-lane-${ids.closed}`)).toBeVisible();
  await page.getByTestId('fleet-window-24h').click();
  await expect(page.getByTestId('fleet-window-24h')).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByTestId(`fleet-lane-${ids.ready}`)).toBeVisible();

  // a lane's id opens the session
  await page.getByTestId(`fleet-lane-${ids.ready}`).locator('.id').click();
  await expect(page.getByTestId('view-fleet')).toHaveCount(0);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', ids.ready);
  expect(errors).toEqual([]);
});

test('reads in the dark theme too', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name !== 'desktop', 'one theme screenshot is enough');
  await page.getByTestId('btn-theme').click();
  await openFleet(page);
  await expect(page.getByTestId(`fleet-lane-${ids.closed}`)).toBeVisible();
  await shot(page, info, 'fleet-dark');
});

// The timeline's marks, against a report the test writes: a closed session
// carries the closing check and an open one none, a window longer than what ran in it starts the track at the first
// activity instead of squeezing every mark into its right edge, and a
// wait still open is drawn once — the closed wait before it ends where
// the open one begins.
test('closing marks sit where a session closed, and short activity is drawn to scale', async ({ pairedPage: page }) => {
  const now = Date.now();
  const at = (minAgo: number) => new Date(now - minAgo * 60e3).toISOString();
  const to = at(0);
  const lane = (id: string, extra: Record<string, unknown>) => ({
    id, title: id, kind: id.startsWith('FF') ? 'freeform' : 'feature', credits: 1,
    tokens: {}, blocks: [{ from: at(50), to: at(30) }], ...extra,
  });
  const report = {
    from: at(7 * 24 * 60), to, credits: 3, allTimeCredits: 3, allTimeSessions: 3,
    agentMs: 60e3, onYouMs: 60e3, idleMs: 0, elapsedMs: 120e3,
    byModel: [], peakLanes: 1,
    lanes: [
      lane('FF-001', {}),
      lane('FD-002', { closedAt: at(20) }),
      lane('FD-003', { waits: [{ from: at(40), to }], openWaitFrom: at(25) }),
    ],
  };
  await page.route('**/api/fleet?*', (r) => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(report) }));
  await openFleet(page);

  const open = page.getByTestId('fleet-lane-FF-001');
  await expect(open.locator('.closed')).toHaveCount(0);
  await expect(open).not.toHaveAttribute('aria-label', /closed/);
  const done = page.getByTestId('fleet-lane-FD-002');
  await expect(done.locator('.closed')).toHaveText('✔');
  await expect(done).toHaveAttribute('aria-label', /closed/);
  await expect(page.getByTestId('fleet-legend')).toContainText('closed');

  // the hour of work fills the track rather than its last sliver
  await expect(page.getByTestId('fleet-timeline')).toContainText('the first activity in this window');
  const track = (await page.getByTestId('fleet-lane-FD-002').locator('.track').boundingBox())!;
  const blk = (await page.getByTestId('fleet-lane-FD-002').locator('.blk').boundingBox())!;
  expect(blk.width).toBeGreaterThan(track.width * 0.2);

  // one closed wait up to where the open one starts, never over it
  const waits = page.getByTestId('fleet-lane-FD-003').locator('.wait');
  await expect(waits).toHaveCount(2);
  const shut = (await waits.nth(0).boundingBox())!;
  const still = (await page.getByTestId('fleet-lane-FD-003').locator('.wait.open').boundingBox())!;
  expect(shut.x + shut.width).toBeLessThanOrEqual(still.x + 1);
});
