import { expect, test } from '../fixtures/test';

// The browser's back button — a phone's back gesture — steps back inside
// the workspace before it leaves it: a menu, a dialog or the palette closes
// first, and on a phone the thread and documents return to the sessions.
// Only from the page's own root does back leave the site.
test.describe('back', () => {
  let a: string, b: string;
  test.use({ seed: { run: async (ws) => {
    a = await ws.seedReady('Add a wave helper');
    b = await ws.seedReady('Add a nod helper');
  } } });

  // A new session on a phone is a session's own screen, not a sheet over
  // the sessions: back (the gesture or the arrow) leaves it, and what was
  // typed goes with it.
  test('on a phone a new session is a screen that back leaves', async ({ pairedPage: page }, info) => {
    test.skip(info.project.name !== 'phone', 'the phone’s screens');
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
    for (const leave of ['gesture', 'arrow']) {
      await page.getByTestId('mobile-new').click();
      await expect(page.getByTestId('draft-hero')).toBeVisible();
      await expect(page.getByTestId('draft-back')).toBeVisible();
      await expect(page.getByTestId('draft-budget')).toBeVisible();
      await expect(page.getByTestId('rail')).toBeHidden();
      await expect(page.getByTestId('tabbar')).toBeHidden();
      await page.getByTestId('composer-input').fill('Look into the flaky build');
      if (leave === 'gesture') await page.goBack();
      else await page.getByTestId('draft-back').click();
      await expect(page.getByTestId('rail')).toBeVisible();
      await expect(page.getByTestId('tabbar')).toBeVisible();
      await expect(page.getByTestId('draft-hero')).toBeHidden();
    }
    await page.getByTestId('mobile-new').click();
    await expect(page.getByTestId('composer-input')).toHaveValue('');
  });

  test('on a phone it walks back to the sessions, closing what is open first', async ({ pairedPage, server }, info) => {
    test.skip(info.project.name !== 'phone', 'the phone’s views');
    // a fresh tab opened in the workspace, so its history starts at the workspace
    const page = await pairedPage.context().newPage();
    await page.goto(`${server.url}/#${a}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);
    await expect(page.getByTestId('session-back')).toBeVisible();

    // back from the session is the sessions
    await page.goBack();
    await expect(page.getByTestId('rail')).toBeVisible();
    expect(page.url()).toContain(server.url);

    // a session opened from the sessions: back returns to them
    await page.getByTestId(`rail-row-${b}`).click();
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', b);
    await page.goBack();
    await expect(page.getByTestId('rail')).toBeVisible();
    // the session stays the one that was open, whatever the address bar held before
    await page.waitForTimeout(600);
    expect(page.url()).toContain(`#${b}`);

    // a menu, then a dialog opened from it: back closes the dialog, and the
    // sessions are still there
    await page.getByTestId('rail-more').click();
    await expect(page.getByTestId('rail-more-menu')).toBeVisible();
    await page.goBack();
    await expect(page.getByTestId('rail-more-menu')).toHaveCount(0);
    await page.getByTestId('rail-more').click();
    await page.getByTestId('menu-doctor').click();
    await expect(page.getByTestId('view-doctor')).toBeVisible();
    await page.goBack();
    await expect(page.getByTestId('view-doctor')).toHaveCount(0);
    await expect(page.getByTestId('rail')).toBeVisible();

    // from the sessions there is nothing of the workspace's left to step back
    // through: back would leave the site
    await page.waitForTimeout(300);
    expect(await page.evaluate(() => history.state?.gummiLayer ?? null)).toBeNull();
    expect(await page.goBack()).toBeNull();
    await page.close();
  });

  test('on a desktop it closes the palette and a dialog, and never reverts the session', async ({ pairedPage, server }, info) => {
    test.skip(info.project.name === 'phone', 'the desktop’s overlays');
    const page = await pairedPage.context().newPage();
    await page.goto(`${server.url}/#${a}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);

    // the palette closes on back, and the session is unchanged
    await page.getByTestId('btn-palette').click();
    await expect(page.getByTestId('palette')).toBeVisible();
    await page.goBack();
    await expect(page.getByTestId('palette')).toHaveCount(0);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);
    expect(page.url()).toContain(`#${a}`);

    // a session picked in the palette stays picked once the palette's own
    // entry has gone
    await page.getByTestId('btn-palette').click();
    await page.getByTestId(`palette-row-${b}`).click();
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', b);
    await page.waitForTimeout(600);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', b);
    expect(page.url()).toContain(`#${b}`);

    // a dialog closed by its × leaves nothing behind: the next back leaves
    await page.getByTestId('rail-more').click();
    await page.getByTestId('menu-doctor').click();
    await expect(page.getByTestId('view-doctor')).toBeVisible();
    await page.getByTestId('view-doctor').getByTestId('modal-close').click();
    await expect(page.getByTestId('view-doctor')).toHaveCount(0);
    await page.waitForTimeout(300);
    expect(await page.evaluate(() => history.state?.gummiLayer ?? null)).toBeNull();
    expect(await page.goBack()).toBeNull();
    await page.close();
  });

  test('after a reload back still closes what opened since', async ({ pairedPage: page, server }, info) => {
    test.skip(info.project.name === 'phone', 'the desktop’s overlays');
    await page.goto(`${server.url}/#${a}`);
    await page.getByTestId('rail-more').click();
    await page.getByTestId('menu-doctor').click();
    await expect(page.getByTestId('view-doctor')).toBeVisible();
    await page.reload();
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);
    await page.getByTestId('rail-more').click();
    await page.getByTestId('menu-doctor').click();
    await expect(page.getByTestId('view-doctor')).toBeVisible();
    await page.goBack();
    await expect(page.getByTestId('view-doctor')).toHaveCount(0);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);
  });

  test('a session picked in the palette does not keep the old session’s address', async ({ pairedPage: page, server }, info) => {
    test.skip(info.project.name === 'phone', 'the desktop’s palette');
    await page.goto(`${server.url}/#${a}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);
    await page.getByTestId('btn-palette').click();
    await page.getByTestId(`palette-row-${b}`).click();
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', b);
    await page.waitForTimeout(800);
    // the address names the session picked, never the old session's address left standing
    expect(page.url()).toContain(`#${b}`);
    expect(page.url()).not.toContain(`#${a}`);
  });

  test('on a phone a reload keeps the screen it was on, and back still works', async ({ pairedPage: page, server }, info) => {
    test.skip(info.project.name !== 'phone', 'the phone’s views');
    // the sessions list, reloaded, is still the sessions list
    await page.goto(server.url);
    await expect(page.getByTestId('app')).toHaveAttribute('data-view', 'sessions');
    // once the workspace is up, the session it picked is not in the address
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
    await expect(page).not.toHaveURL(/#/);
    await page.reload();
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
    await expect(page.getByTestId('rail')).toBeVisible();
    await page.waitForTimeout(500);
    await expect(page.getByTestId('app')).toHaveAttribute('data-view', 'sessions');

    // a session's thread is the address, so a reload opens what was showing
    await page.getByTestId(`rail-row-${a}`).click();
    await expect(page).toHaveURL(new RegExp(`#${a}$`));
    await page.reload();
    await expect(page.getByTestId('app')).toHaveAttribute('data-view', 'thread');
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);
    // back from the reloaded session is the sessions, at the first press
    await page.goBack();
    await expect(page.getByTestId('app')).toHaveAttribute('data-view', 'sessions');
  });

  // A layer closed by its own control steps its history entry back out,
  // and that step is asynchronous: a session linked or typed into the address
  // while it is still under way must open, not be stepped back over.
  test('a link followed while a closed layer steps back still opens its session', async ({ pairedPage: page, server }, info) => {
    test.skip(info.project.name === 'phone', 'the desktop palette is the layer');
    await page.goto(`${server.url}/#${a}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', a);
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
    await page.keyboard.press('Control+k');
    await expect(page.getByTestId('palette')).toBeVisible();
    // close the palette and follow the link in one task: its step back is
    // queued, not yet done, when the address changes
    await page.evaluate((id) => {
      document.querySelector<HTMLElement>('[data-testid="palette-input"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
      location.hash = id;
    }, b);
    await expect(page.getByTestId('palette')).toHaveCount(0);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', b);
    await page.waitForTimeout(600);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', b);
    expect(page.url()).toContain(`#${b}`);
  });
});
