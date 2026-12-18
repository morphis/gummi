import { expect, test } from '../fixtures/test';

test('channel and thread composers complete slash commands and run /objective', async ({ pairedPage: page, server, api }) => {
  test.setTimeout(60_000);

  const created = await api('POST', '/api/channels', { name: 'goals', brief: 'Keep tests green.' });
  expect(created.status).toBe(201);
  const cid = created.json.id;

  await page.goto(`${server.url}/#channel/${cid}`);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

  const input = page.getByTestId('channel-composer-input');
  const complete = page.getByTestId('channel-composer-complete');

  // Main channel composer completes @agent mentions.
  await input.click();
  await input.fill('@cl');
  await expect(complete).toBeVisible();
  await expect(complete.getByRole('option').first()).toContainText('@claude');
  await page.keyboard.press('Tab');
  await expect(input).toHaveValue('@claude ');
  await expect(complete).toBeHidden();

  // Main channel composer completes /objective (standalone and after @mention).
  await input.fill('/obj');
  await expect(complete).toBeVisible();
  await expect(complete.getByRole('option').first()).toContainText('/objective');
  await page.keyboard.press('Tab');
  await expect(input).toHaveValue('/objective ');
  await expect(complete).toBeHidden();

  // Sending /objective from the main composer spawns a thread with an active objective.
  await input.fill('/objective fix the flaky test');
  await page.getByTestId('channel-composer-send').click();

  await expect(page.getByTestId('channel-side-thread')).toBeVisible();
  await expect(page.getByTestId('channel-objective')).toBeVisible({ timeout: 20_000 });
  await expect(page.getByTestId('channel-objective-text')).toContainText('fix the flaky test');

  // Thread reply composer completes session slash commands via /api/sessions/{id}/composer.
  const threadInput = page.getByTestId('channel-thread-input');
  const threadComplete = page.getByTestId('channel-thread-complete');

  await threadInput.click();
  await threadInput.fill('/obj');
  await expect(threadComplete).toBeVisible({ timeout: 15_000 });
  await expect(threadComplete.getByRole('option').first()).toContainText('/objective');
  await page.keyboard.press('Tab');
  await expect(threadInput).toHaveValue('/objective ');
  await expect(threadComplete).toBeHidden();

  // Running /objective alone renders the built-in status report in the thread.
  await threadInput.fill('/objective');
  await page.getByTestId('channel-thread-send').click();
  await expect(page.getByTestId('channel-cmd-output')).toBeVisible({ timeout: 15_000 });
  await expect(page.getByTestId('channel-cmd-output')).toContainText('fix the flaky test');

  // Clearing the objective from the objective strip removes it.
  await page.getByTestId('channel-objective-clear').click();
  await expect(page.getByTestId('channel-objective')).toBeHidden({ timeout: 15_000 });
});
