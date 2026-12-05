import { expect, test } from '../fixtures/test';
import type { Page } from '@playwright/test';
import { shot } from '../fixtures/shots';

// The new-session form against a real `gummi web`: the choices come from
// GET /api/form, the session from POST /api/sessions (the TUI's own form,
// filled in and submitted), and a refusal is shown beside its field in the
// form's own words. The form makes a session: it offers no kind.

async function openForm(page: Page) {
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await page.getByTestId('rail-new-menu').click();
  await page.getByTestId('rail-new').click();
  await expect(page.getByTestId('view-newsession')).toBeVisible();
  await expect(page.getByTestId('newsession-title')).toBeVisible();
}

const phone = (info: { project: { name: string } }) => info.project.name === 'phone';

test('a session from the form, with its budget, agent and model', async ({ pairedPage: page, api }, info) => {
  await openForm(page);
  // one kind is no choice: there is no picker
  await expect(page.getByTestId('newsession-kinds')).toHaveCount(0);
  // nothing typed: the form's own refusal, beside the title
  await page.getByTestId('newsession-create').click();
  await expect(page.getByTestId('newsession-error-title')).toHaveText('A session needs a title');
  await page.getByTestId('newsession-title').fill('Add a farewell helper');
  await page.getByTestId('newsession-desc').fill('Greet has no goodbye. Add Farewell(name) beside it, with a test.');
  await expect(page.getByTestId('newsession-envelope')).toHaveValue('20');
  // a budget the form refuses, in its own words, beside the budget
  await page.getByTestId('newsession-envelope').fill('-5');
  await page.getByTestId('newsession-create').click();
  await expect(page.getByTestId('newsession-error-envelope')).toContainText('negative');
  await page.getByTestId('newsession-envelope').fill('3');
  await page.getByTestId('newsession-agent').selectOption('headless');
  await page.getByTestId('newsession-model').fill('e2e-alt-implementer');
  await shot(page, info, 'newsession-session');
  await page.getByTestId('newsession-create').click();
  await expect(page.getByTestId('view-newsession')).toHaveCount(0);
  await expect(page.getByTestId('session-title')).toHaveText('Add a farewell helper');
  const id = (await page.getByTestId('session-id').getAttribute('data-id'))!;
  expect(id).toMatch(/^FF-/);
  const session = (await api('GET', `/api/sessions/${id}`)).json;
  expect(session).toMatchObject({ kind: 'freeform', stage: 'open', envelope: 300 });
  expect(session.model).toEqual({ backend: 'headless', model: 'e2e-alt-implementer' });
});

test('a session opens at once', async ({ pairedPage: page }, info) => {
  await openForm(page);
  await expect(page.getByTestId('newsession-autopilot')).toHaveCount(0);
  await page.getByTestId('newsession-title').fill('Tidy the readme');
  await page.getByTestId('newsession-create').click();
  await expect(page.getByTestId('session-title')).toHaveText('Tidy the readme');
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', /^FF-/);
  // an open session has no stages at all, so it shows no badge for them
  await expect(page.getByTestId('session-stages')).toHaveCount(0);
  if (phone(info)) await page.getByTestId('tab-thread').click();
  await page.getByTestId('composer-input').fill('Add a line about the command');
  await expect(page.getByTestId('composer-says')).toContainText('a turn for this session');
  await shot(page, info, 'newsession-freeform');
});

// A title in any script names a session.
test('a title in any script makes a session', async ({ pairedPage: page }, info) => {
  for (const title of ['Привет мир', 'Café résumé']) {
    await openForm(page);
    await page.getByTestId('newsession-title').fill(title);
    await page.getByTestId('newsession-desc').fill('Say hello in the reader’s own words.');
    await page.getByTestId('newsession-create').click();
    await expect(page.getByTestId('session-title')).toHaveText(title);
    // the created session opened; back to the sessions for the next one
    if (phone(info)) await page.getByTestId('session-back').click();
  }
});
