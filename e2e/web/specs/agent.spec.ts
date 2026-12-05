import { expect, test } from '../fixtures/test';

// An agent, against a real `gummi web`: New agent in the rail's new menu opens
// the session draft as an agent's, the first message mints it, and its page is a session's without anything a branch would
// give it.
test('an agent starts with no branch surfaces', async ({ pairedPage: page }, info) => {
  test.skip(info.project.name === 'phone', 'the rail foot is the desktop entry');
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await page.getByTestId('rail-new-menu').click();
  await page.getByTestId('rail-new-agent').click();
  await expect(page.getByTestId('card-title')).toHaveText('New agent');
  await expect(page.getByTestId('draft-where')).toHaveCount(0);

  const input = page.getByTestId('composer-input');
  await input.fill('Watch the nightly CI.');
  await input.press('Enter');
  await expect(page.getByTestId('card-id')).toHaveAttribute('data-id', /^FF-/, { timeout: 20_000 });
  const id = (await page.getByTestId('card-id').getAttribute('data-id'))!;

  await expect(page.getByTestId('card-kind')).toHaveText('Agent');
  await expect(page.getByTestId('card-home')).toHaveText(`⌂.gummi/homes/${id}`);
  await expect(page.getByTestId('rail-group-agents').getByTestId(`rail-row-${id}`)).toBeVisible();

  // no memory: its cost is the panel's only document surface
  await expect(page.getByTestId('tab-stats')).toBeVisible();
  await expect(page.getByTestId('tab-memory')).toHaveCount(0);
});
