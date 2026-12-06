import { expect, test } from '../fixtures/test';
import { sessionStats } from '../fixtures/contract';
import { shot } from '../fixtures/shots';

// A session (DESIGN §19.8) is started from a draft, not a form: New session
// empties the conversation column, the budget sits in the composer, the model is picked beside Send, and the first message sent
// is what creates the session and its first turn.
test('a session starts from its first message, on the model picked beside Send', async ({ pairedPage: page, api }, info) => {
  test.setTimeout(90_000);
  const phone = info.project.name === 'phone';
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await page.getByTestId((page.viewportSize()?.width ?? 1440) <= 760 ? 'mobile-new' : 'rail-new-session').click();

  await expect(page.getByTestId('draft-hero')).toBeVisible();
  // the draft is named by nothing yet, then by the first line typed
  await expect(page.getByTestId('session-title')).toHaveText(phone ? 'New session' : 'Your first message starts it');
  // nothing is minted until the first message is sent
  expect((await api('GET', '/api/workspace')).json.rows).toHaveLength(0);
  // the default is the workspace's default agent and model
  await expect(page.getByTestId('model-picker-btn')).toContainText('e2e-implementer');

  await page.getByTestId('model-picker-btn').click();
  await expect(page.getByTestId('model-picker')).toBeVisible();
  // a model nobody suggested is offered as typed, on the agent that runs it
  await page.getByTestId('model-search').fill('e2e-alt-implementer');
  await shot(page, info, 'session-model-picker');
  await page.getByTestId('model-typed-headless').click();
  await expect(page.getByTestId('model-picker')).toHaveCount(0);
  await expect(page.getByTestId('model-picker-btn')).toContainText('e2e-alt-implementer');

  await page.getByTestId('draft-budget').click();
  await page.getByTestId('draft-budget-500').click();
  await expect(page.getByTestId('draft-budget')).toContainText('$5');

  const input = page.getByTestId('composer-input');
  await input.fill('Tidy the readme.\n\nKeep it to one paragraph.');
  await expect(page.getByTestId('composer-says')).toContainText('starts the session');
  await expect(page.getByTestId('session-title')).toHaveText('Tidy the readme.');
  await shot(page, info, 'session-draft');
  await input.press('Enter');

  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', /^FF-/, { timeout: 20_000 });
  const id = (await page.getByTestId('session-id').getAttribute('data-id'))!;
  await expect(page.getByTestId('session-title')).toHaveText('Tidy the readme.');
  // an open session is neither closed nor retired, and says so by saying nothing
  await expect(page.locator('[data-testid="session-closed"], [data-testid="session-retired"]')).toHaveCount(0);
  const session = (await api('GET', `/api/sessions/${id}`)).json;
  expect(session.model).toEqual({ backend: 'headless', model: 'e2e-alt-implementer' });
  expect(session.envelope).toBe(500);
  // the whole first message is the first turn, not the title it was cut to
  await expect(page.getByTestId('thread')).toContainText('Keep it to one paragraph.', { timeout: 30_000 });

  // a second draft shows nothing of the session it was opened from, before
  // its first message is sent
  if (phone) return;
  // a session's page has no side panel and no cost tab: its spend is the head's ring
  await expect(page.getByTestId('session-spend')).toContainText('/ $5');
  await expect(page.getByTestId('tab-memory')).toHaveCount(0);
  await expect(page.getByTestId('tab-stats')).toHaveCount(0);
  await expect(page.getByTestId('panel')).toBeHidden();
  await page.getByTestId((page.viewportSize()?.width ?? 1440) <= 760 ? 'mobile-new' : 'rail-new-session').click();
  await expect(page.getByTestId('draft-hero')).toBeVisible();
  // a draft has no head figures
  await expect(page.getByTestId('session-spend')).toHaveCount(0);
});

// The model picker's search input takes focus as it opens, which on a phone
// raises the keyboard — and a headless browser stands in for that by
// shrinking the viewport, the same way typing-on-a-phone does. That shrink
// is a window resize, which the popover also closes on when the page moves
// out from under it; it must tell its own keyboard apart from that.
test('the model picker survives the keyboard it raises, on a phone', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name !== 'phone', 'the keyboard is a phone’s');
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await page.getByTestId((page.viewportSize()?.width ?? 1440) <= 760 ? 'mobile-new' : 'rail-new-session').click();
  await expect(page.getByTestId('draft-hero')).toBeVisible();

  const full = page.viewportSize()!;
  await page.getByTestId('model-picker-btn').click();
  await expect(page.getByTestId('model-picker')).toBeVisible();
  await page.setViewportSize({ width: full.width, height: Math.round(full.height * 0.5) });
  await expect(page.getByTestId('model-picker')).toBeVisible();
  await page.getByTestId('model-search').fill('e2e-alt-implementer');
  await expect(page.getByTestId('model-typed-headless')).toBeVisible();

  await page.setViewportSize(full);
});

// A session's model is switched from the same picker mid-conversation: the
// switch is the session's model action, the thread says so, and the next turn
// runs on the new model. A session in the workflow has no picker at all.
test('a session switches its model mid-conversation, and a retired workflow session has no picker', async ({ pairedPage: page, server, api }) => {
  test.setTimeout(90_000);
  const made = await api('POST', '/api/sessions', { kind: 'freeform', description: 'Poke at the rounding', backend: 'headless', model: 'e2e-implementer' });
  const id = String(made.json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  // the opening turn runs and ends before the model can change under it
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  await expect(page.getByTestId('composer-input')).toHaveAttribute('placeholder', /Message the agent|Steer the agent/);

  await page.getByTestId('model-picker-btn').click();
  await page.getByTestId('model-search').fill('e2e-alt-implementer');
  await page.getByTestId('model-typed-headless').click();
  await expect(page.getByTestId('model-picker-btn')).toContainText('e2e-alt-implementer');
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.model?.model).toBe('e2e-alt-implementer');

  const input = page.getByTestId('composer-input');
  await input.fill('now sum before rounding');
  await input.press('Enter');
  await expect(page.getByTestId('thread')).toContainText('Done: noted it in NOTES.md.', { timeout: 30_000 });

  // the workflow kinds are retired: the API makes sessions only
  expect((await api('POST', '/api/sessions', { kind: 'feature', title: 'Configurable retries' })).status).toBe(400);
});

// The session's spend answers from its head: the ring and the figure against
// the envelope, and a popover with what is left, the last turn and the tokens.
// A session has no passes, so hands, judgment, the clock and a pass table are
// not drawn anywhere on its page.
test('the head’s budget popover draws the spend, what is left and the tokens', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  const made = await api('POST', '/api/sessions', { kind: 'freeform', description: 'Poke at the rounding', backend: 'headless', model: 'e2e-implementer' });
  const id = String(made.json?.id);
  await page.route(`**/api/sessions/${id}/stats`, (r) => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(sessionStats) }));
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await page.getByTestId('session-spend').click();
  const pop = page.getByTestId('budget-pop');
  await expect(pop).toBeVisible();
  await expect(pop).toContainText('This session');
  await expect(pop).toContainText(/of \$\d+/);
  await expect(page.getByTestId('budget-left')).toContainText('$');
  await expect(page.getByTestId('budget-tokens')).toContainText('182k in · 9k out');
  await expect(page.getByTestId('budget-raise')).toBeVisible();
  await shot(page, info, 'session-budget');
  // All spend leads to the Spend page
  await page.getByTestId('budget-all').click();
  await expect(page.getByTestId('spend')).toBeVisible();
});

// A draft's budget is never quietly uncapped: one sent before the workspace's
// form arrived waits for its default, and a budget typed wrong is refused
// in words rather than read as 0. Popovers opened and closed in a hurry
// leave nothing behind that would swallow the next one's choice, and a
// model id typed in full is taken as typed.
test('a draft keeps its budget honest, and its popovers keep working', async ({ pairedPage: page, api }, info) => {
  test.skip(info.project.name !== 'desktop', 'the draft’s rules are the same at every width');
  test.setTimeout(90_000);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await page.route('**/api/form*', async (r) => { await new Promise((ok) => setTimeout(ok, 1500)); await r.continue(); });
  await page.getByTestId((page.viewportSize()?.width ?? 1440) <= 760 ? 'mobile-new' : 'rail-new-session').click();
  await expect(page.getByTestId('draft-budget')).toContainText('the workspace default');
  const input = page.getByTestId('composer-input');
  await input.fill('Count the helpers.');
  await input.press('Enter');
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', /^FF-/, { timeout: 20_000 });
  const id = (await page.getByTestId('session-id').getAttribute('data-id'))!;
  expect((await api('GET', `/api/sessions/${id}`)).json.envelope).toBe(2000);
  await page.unroute('**/api/form*');

  await page.getByTestId((page.viewportSize()?.width ?? 1440) <= 760 ? 'mobile-new' : 'rail-new-session').click();
  await expect(page.getByTestId('draft-budget')).toContainText('$20');
  // the picker opened and closed within one task leaves no listener behind
  await page.evaluate(() => { const b = document.querySelector<HTMLElement>('[data-testid=model-picker-btn]')!; b.click(); b.click(); });
  await page.waitForTimeout(200);
  await page.getByTestId('draft-budget').click();
  await page.getByTestId('draft-budget-input').fill('-30');
  await page.getByTestId('draft-budget-set').click();
  await expect(page.getByTestId('draft-budget-error')).toContainText('negative');
  await page.getByTestId('draft-budget-input').fill('');
  await page.getByTestId('draft-budget-set').click();
  await expect(page.getByTestId('draft-budget-error')).toContainText('0 is uncapped');
  await page.getByTestId('draft-budget-500').click();
  await expect(page.getByTestId('draft-budget')).toContainText('$5');

  // enter takes the id typed, not the first suggestion containing it
  await page.getByTestId('model-picker-btn').click();
  await page.getByTestId('model-search').fill('e2e-alt');
  await page.getByTestId('model-search').press('Enter');
  await expect(page.getByTestId('model-picker')).toHaveCount(0);
  await expect(page.getByTestId('model-picker-btn').locator('.m')).toHaveText('e2e-alt');
});
