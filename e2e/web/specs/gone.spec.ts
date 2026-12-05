import { expect, ref, test } from '../fixtures/test';
import { shot } from '../fixtures/shots';

// A session deleted while someone has it open — from another device, or by
// the session's own page — is said to be gone where it was open. The page used
// to move itself onto another session: the line being written was dropped,
// and enter then answered that session's decision (here, a landing) unread.

let verified: string;
let doomed: string;
test.use({ seed: { run: async (ws) => {
  verified = await ws.seedReady('Add a finished helper');
  [doomed] = await ws.seedSessions(['Add a doomed helper']);
} } });

test('a session deleted elsewhere stays gone where it was open', async ({ pairedPage: page, server, api }, info) => {
  await page.goto(`${server.url}/#${doomed}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', doomed);
  if (info.project.name === 'phone') await page.getByTestId('tab-thread').click();
  await page.getByTestId('composer-input').fill('half a thought about the helper');

  // another device deletes it
  const q = await api('POST', `/api/sessions/${doomed}/actions/delete`, {});
  await api('POST', `/api/sessions/${doomed}/actions/delete`, { confirm: q.json.confirm });
  await expect.poll(async () => (await api('GET', `/api/sessions/${doomed}`)).status).toBe(404);

  await expect(page.getByTestId('thread-gone')).toContainText(`${ref(doomed)} was deleted`);
  await expect(page.getByTestId('session-title')).toContainText('deleted');
  await expect(page.getByTestId('composer-input')).toHaveValue('half a thought about the helper');
  await expect(page.getByTestId('decision')).toHaveCount(0);
  expect(page.url()).not.toContain(verified);
  await shot(page, info, 'session-gone');

  // enter answers nothing
  await page.getByTestId('composer-input').press('Enter');
  await page.waitForTimeout(500);
  expect((await api('GET', `/api/sessions/${verified}`)).json.status).not.toBe('done');
});

// Deleting the open session from its own screen is the reader's own doing, so
// on a phone — where the session's screen covers the sessions and only a tap on
// back leaves it — the page goes back to the sessions by itself. Deleted
// somewhere else while it was open is different: the reader did nothing,
// and the page stays put (the test above).

test('deleting the open session from its own screen goes back to the sessions', async ({ pairedPage: page, server, api }, info) => {
  await page.goto(`${server.url}/#${doomed}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', doomed);
  if (info.project.name === 'phone') await page.getByTestId('tab-thread').click();
  await page.getByTestId('session-actions').click();
  await page.getByTestId('action-delete').click();
  await expect(page.getByTestId('action-question')).toContainText(/Delete “.+”\?/);
  await page.getByTestId('action-confirm').click();
  await expect.poll(async () => (await api('GET', `/api/sessions/${doomed}`)).status).toBe(404);
  if (info.project.name === 'phone') {
    await expect(page.getByTestId('app')).toHaveAttribute('data-view', 'sessions');
    await expect(page.getByTestId('mobile-session')).toBeHidden();
    await expect(page.getByTestId('rail')).toBeVisible();
  } else {
    await expect(page.getByTestId('session-title')).toContainText('deleted');
  }
});

// A session's dialog is about that session: opening another one by a link or a
// hash closes it, rather than leaving it up over a session it does not act
// on with the keys still going into it.
test('a session dialog closes when another session is opened', async ({ pairedPage: page, server }, info) => {
  test.skip(info.project.name === 'phone', 'the phone reaches the menu through its own panel');
  await page.goto(`${server.url}/#${verified}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', verified);
  await page.getByTestId('session-actions').click();
  await page.getByTestId('action-rename').click();
  await expect(page.getByTestId('action-dialog')).toBeVisible();
  await page.evaluate((id) => { location.hash = '#' + id; }, doomed);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', doomed);
  await expect(page.getByTestId('action-dialog')).toHaveCount(0);
});

// A hash naming no session in this workspace is said to be so, as a fresh load
// says it, and the session that was open stays open — not opened as an empty
// session whose thread "is not available yet". An id typed in lower case
// still names its session.
test('a hash naming no session keeps the open session and says so', async ({ pairedPage: page, server }) => {
  await page.goto(`${server.url}/#${verified}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', verified);
  await page.evaluate(() => { location.hash = '#nope'; });
  await expect(page.getByTestId('toast').filter({ hasText: 'nope is not in this workspace' })).toBeVisible();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', verified);
  await expect(page.getByTestId('thread-unavailable')).toHaveCount(0);
  expect(page.url()).toContain(`#${verified}`);
  await page.evaluate((id) => { location.hash = '#' + id.toLowerCase(); }, doomed);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', doomed);
  await expect(page).toHaveURL(new RegExp(`#${doomed}`));
});
