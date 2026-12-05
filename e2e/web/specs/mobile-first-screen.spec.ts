import { expect, test } from '../fixtures/test';
import type { Page } from '@playwright/test';
import { shot } from '../fixtures/shots';

// The phone's first screen: the sessions are the root screen (mobile.js), so a
// plain open lands on the sessions list — never on whichever session boot would
// auto-pick. A deep link still opens the session it names; one naming an id
// that is not in this workspace falls back to the sessions list and says so.

let ids: { gate: string; sessions: string[] };

test.use({
  seed: {
    run: async (ws) => {
      ids = {
        gate: await ws.seedReady('Add a wave helper'),
        sessions: await ws.seedSessions(['Add a shrug helper', 'Add a nod helper']),
      };
    },
  },
});

test('a plain open starts on the sessions list', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name !== 'phone', 'the first screen is a phone question');
  await expect(page.locator('#app')).toHaveAttribute('data-view', 'sessions');
  await expect(page.getByTestId('rail')).toBeVisible();
  await expect(page.getByTestId('conversation')).toBeHidden();
  // the sessions are the root: nothing of one session is on screen over them
  await expect(page.getByTestId('mobile-session')).toBeHidden();
  await shot(page, info, 'mobile-first-screen');
});

// A goto that only adds a hash is a same-session hash change (the router
// handles those); a cold open is a fresh page whose first URL carries the
// hash, which is what boot has to get right.
async function coldOpen(page: Page, url: string): Promise<Page> {
  const fresh = await page.context().newPage();
  await fresh.goto(url);
  return fresh;
}

test('a deep link opens the session it names', async ({ pairedPage: page, server }, info) => {
  test.skip(info.project.name !== 'phone', 'the first screen is a phone question');
  const fresh = await coldOpen(page, `${server.url}/#${ids.gate}`);
  await expect(fresh.locator('#app')).toHaveAttribute('data-view', 'thread');
  await expect(fresh.getByTestId('session-id')).toHaveAttribute('data-id', ids.gate);
  await expect(fresh.getByTestId('conversation')).toBeVisible();
  await fresh.close();
});

test('a deep link naming a session outside this workspace stays on the sessions list', async ({ pairedPage: page, server }, info) => {
  test.skip(info.project.name !== 'phone', 'the first screen is a phone question');
  const fresh = await coldOpen(page, `${server.url}/#ZZ-999`);
  await expect(fresh.locator('#app')).toHaveAttribute('data-view', 'sessions');
  await expect(fresh.getByTestId('rail')).toBeVisible();
  await expect(fresh.getByTestId('conversation')).toBeHidden();
  await expect(fresh.getByTestId('toast').filter({ hasText: 'ZZ-999 is not in this workspace' })).toBeVisible();
  await fresh.close();
});