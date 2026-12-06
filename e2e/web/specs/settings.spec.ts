import type { Page } from '@playwright/test';
import { expect, test } from '../fixtures/test';

// Settings' default agent is picked in the composer's own model picker,
// not typed: a model row saves as the workspace's default, and the first
// row puts it back to the agent found on this host.
async function openSettings (page: Page, phone: boolean) {
  await page.getByTestId(phone ? 'tabbar-more' : 'rail-more').click();
  await page.getByTestId('menu-settings').click();
  await expect(page.getByTestId('view-settings')).toBeVisible();
}

test('the default agent and model are picked from the model picker', async ({ pairedPage: page, api }, info) => {
  const phone = info.project.name === 'phone';
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await openSettings(page, phone);
  await expect(page.getByTestId('settings-coauthors')).toHaveCount(0);

  const pair = page.getByTestId('settings-pair');
  await pair.click();
  await expect(page.getByTestId('model-picker')).toBeVisible();
  // the first model the picker offers that is not the host's own default
  const row = page.getByTestId('model-picker').locator('.mrow:not([data-testid="model-blank"])').first();
  const model = await row.getAttribute('data-model');
  expect(model, 'the picker offers a model').toBeTruthy();
  await row.click();
  await expect(page.getByTestId('model-picker')).toHaveCount(0);
  await expect(pair).toHaveAttribute('data-model', model!);
  await page.getByTestId('settings-agent-save').click();
  await expect.poll(async () => (await api('GET', '/api/settings')).json?.agent?.model).toBe(model);

  // the first row is the agent found on this host: saved, the workspace
  // names no model of its own any more
  await pair.click();
  await page.getByTestId('model-blank').click();
  await expect(pair).toHaveAttribute('data-backend', '');
  await page.getByTestId('settings-agent-save').click();
  await expect.poll(async () => (await api('GET', '/api/settings')).json?.agent).toMatchObject({ model: '' });
});
