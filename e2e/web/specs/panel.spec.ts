import { expect, showTerminal, test } from '../fixtures/test';

// The terminal beside the thread against a real `gummi web --terminal`: the
// only surface there is, its width, and the draft that has none.

let id: string;
let other: string;
test.use({ serverArgs: ['--terminal'], seed: { run: async (ws) => { id = await ws.seedReady('Add a wave helper'); [other] = await ws.seedSessions(['Add a shrug helper']); } } });

test.beforeEach(({}, info) => {
  test.skip(info.project.name === 'phone', 'the terminal sits beside the thread here; the phone opens it over the session');
});

test('the terminal is the only surface beside the thread, named in the address while it is open', async ({ pairedPage: page }) => {
  await page.goto(page.url().replace(/#.*$/, '') + `#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  // no tabs: nothing stands beside the thread until the Terminal button is pressed
  await expect(page.getByTestId('panel')).toBeHidden();
  for (const t of ['tab-memory', 'tab-stats', 'tab-thread']) await expect(page.getByTestId(t)).toHaveCount(0);
  await showTerminal(page);
  await expect(page).toHaveURL(new RegExp(`#${id}/terminal$`));
  await expect(page.getByTestId('panel')).toBeVisible();
  // its own close button puts it away, and the address stops naming it
  await page.getByTestId('panel-close').click();
  await expect(page.getByTestId('panel')).toBeHidden();
  await expect(page).toHaveURL(new RegExp(`#${id}$`));
});

test('the terminal opens at one width a person can drag and reset', async ({ pairedPage: page }) => {
  await page.goto(page.url().replace(/#.*$/, '') + `#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await showTerminal(page);
  const surface = page.getByTestId('surface');
  const width = async () => Math.round((await surface.boundingBox())!.width);
  const before = await width();
  // dragging the edge moves the width
  const resizer = page.getByTestId('resizer');
  await resizer.focus();
  // at the narrowest the edge only widens; elsewhere either key moves it
  await resizer.press('ArrowRight');
  if ((await width()) === before) await resizer.press('ArrowLeft');
  await expect.poll(width).not.toBe(before);
  // a double-click on the resizer goes back to the default
  await resizer.dblclick();
  await expect.poll(width).toBe(before);
});

test('a new session’s draft has no terminal, and Cancel goes back', async ({ pairedPage: page }) => {
  await page.goto(page.url().replace(/#.*$/, '') + `#${other}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', other);
  await showTerminal(page);
  await page.getByTestId((page.viewportSize()?.width ?? 1440) <= 760 ? 'mobile-new' : 'rail-new-session').click();
  await expect(page.getByTestId('draft-hero')).toBeVisible();
  await expect(page.getByTestId('session-terminal')).toHaveCount(0);
  // a draft has nothing to open a shell in, so no surface stands open beside it, even
  // one that was open on the session before
  await expect(page.getByTestId('surface')).toBeHidden();
  expect(new URL(page.url()).hash).toBe('');
  await page.getByTestId('draft-cancel').click();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', other);
});
