import { expect, test } from '../fixtures/test';

// Every event the page hears is an invalidation, and most leave what the
// open session shows as it was. A change elsewhere in the workspace, and a refetch
// that answers what the page already holds, must draw nothing: a node taken
// out and drawn again loses the reader's selection in it, the scroll of its
// output and whatever they had unclamped.

test('a change elsewhere in the workspace leaves the open session’s thread and panel standing', async ({ pairedPage: page, server, api }, info) => {
  test.skip(info.project.name !== 'desktop', 'node identity is page state; one viewport is enough');
  test.setTimeout(90_000);
  const made = await api('POST', '/api/sessions', { kind: 'freeform', title: 'Hold still' });
  const id = String(made.json?.id);
  await page.goto(`${server.url}/#${id}/memory`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  await expect(page.getByTestId('live-freeform-head')).toBeVisible();
  await expect(page.locator('#pane > *').first()).toBeVisible();
  // once the head says its turn is over it has settled, and the page has
  // drawn it once it falls quiet
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json?.status, { timeout: 30_000 }).not.toBe('running');
  await page.evaluate(() => new Promise<void>((done) => {
    let t = setTimeout(fin, 800);
    const mo = new MutationObserver(() => { clearTimeout(t); t = setTimeout(fin, 800); });
    function fin () { mo.disconnect(); done(); }
    for (const sel of ['#pane', '#thread-live']) mo.observe(document.querySelector(sel)!, { childList: true });
  }));

  // tag what is drawn now: a node drawn again comes back without the tag
  const tag = () => page.evaluate(() => {
    const els = [
      document.querySelector('[data-testid="live-freeform-head"]'),
      document.querySelector('#thread-live [data-testid="bubble"]'),
      document.querySelector('#pane > *')
    ];
    els.forEach(el => { if (el) (el as any).__kept = true; });
    return els.map(el => !!el);
  });
  const kept = () => page.evaluate(() => [
    document.querySelector('[data-testid="live-freeform-head"]'),
    document.querySelector('#thread-live [data-testid="bubble"]'),
    document.querySelector('#pane > *')
  ].map(el => !!(el as any)?.__kept));
  const present = await tag();
  expect(present).toEqual([true, true, true]);

  // another session is made: the workspace moves, the open session does not
  const other = await api('POST', '/api/sessions', { kind: 'freeform', title: 'Somewhere else' });
  await expect(page.locator(`[data-id="${other.json.id}"]`).first()).toBeVisible({ timeout: 15_000 });
  expect(await kept()).toEqual([true, true, true]);
});
