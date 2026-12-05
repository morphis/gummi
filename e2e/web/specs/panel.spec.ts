import { expect, showTab, test } from '../fixtures/test';

// The right-hand panel's own behaviour against a real `gummi web`: the tab
// a person chose, one width for every surface, and the panel under a new
// session's draft.

let id: string;
let other: string;
test.use({ seed: { run: async (ws) => { id = await ws.seedReady('Add a wave helper'); [other] = await ws.seedSessions(['Add a shrug helper']); } } });

test.beforeEach(({}, info) => {
  test.skip(info.project.name === 'phone', 'the panel sits beside the thread here; the phone moves the same tabs into the session screen');
});

test('the tab a person picked on a session is where its next visit opens', async ({ pairedPage: page }) => {
  await page.goto(page.url().replace(/#.*$/, '') + `#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await showTab(page, 'memory');
  await expect(page.getByTestId('tab-memory')).toHaveAttribute('aria-selected', 'true');
  await expect(page).toHaveURL(new RegExp(`#${id}/memory$`));
  await page.getByTestId(`rail-row-${other}`).click();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', other);
  await page.getByTestId(`rail-row-${id}`).click();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('tab-memory')).toHaveAttribute('aria-selected', 'true');
  await expect(page).toHaveURL(new RegExp(`#${id}/memory$`));
});

test('every surface beside the thread opens at one width', async ({ pairedPage: page }) => {
  await page.goto(page.url().replace(/#.*$/, '') + `#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  const surface = page.getByTestId('surface');
  const tabs = ['memory', 'stats'];
  const widthsOf = async () => {
    const ws: number[] = [];
    for (const tab of tabs) {
      await showTab(page, tab);
      ws.push(Math.round((await surface.boundingBox())!.width));
    }
    return ws;
  };

  const before = await widthsOf();
  expect(new Set(before).size).toBe(1);

  // dragging one surface's edge moves every surface's width, not just the open one's
  const resizer = page.getByTestId('resizer');
  await resizer.focus();
  await resizer.press('ArrowRight');
  await expect.poll(async () => Math.round((await surface.boundingBox())!.width)).toBe(before[0] - 24);
  const dragged = await widthsOf();
  expect(new Set(dragged).size).toBe(1);
  expect(dragged[0]).toBe(before[0] - 24);

  // a double-click on the resizer goes back to the shared default
  await resizer.dblclick();
  await expect.poll(async () => Math.round((await surface.boundingBox())!.width)).toBe(before[0]);
  const reset = await widthsOf();
  expect(new Set(reset).size).toBe(1);
  expect(reset[0]).toBe(before[0]);
});

test('a new session’s draft has no documents, and Cancel goes back', async ({ pairedPage: page }) => {
  await page.goto(page.url().replace(/#.*$/, '') + `#${other}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', other);
  await page.getByTestId('rail-new-session').click();
  await expect(page.getByTestId('draft-hero')).toBeVisible();
  await expect(page.getByTestId('tab-stats')).toHaveCount(0);
  // a draft has no documents, so no surface stands open beside it, even
  // one that was open on the session before
  await expect(page.getByTestId('surface')).toBeHidden();
  expect(new URL(page.url()).hash).toBe('');
  await page.getByTestId('draft-cancel').click();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', other);
});
