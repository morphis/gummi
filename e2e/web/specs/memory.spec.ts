import { expect, test } from '../fixtures/test';
import type { Page } from '@playwright/test';
import fs from 'node:fs';
import path from 'node:path';

// The workspace's global memory — the file a person writes for every session
// here — reads on its own view, from More. A session's page shows no memory:
// its own notes are the agent's, not something to read beside the thread.
async function openMemory(page: Page, phone: boolean) {
  if (phone) await page.getByTestId('tabbar-more').click();
  else await page.getByTestId('rail-more').click();
  await page.getByTestId('menu-memory').click();
  await expect(page.getByTestId('view-memory')).toBeVisible();
  await expect(page.getByTestId('memory-src')).toContainText('.gummi/memory', { timeout: 30_000 });
}

test('the global memory reads from More, as the file stands', async ({ pairedPage: page, workspace }, info) => {
  const phone = info.project.name === 'phone';
  fs.mkdirSync(path.join(workspace.repo, '.gummi', 'memory'), { recursive: true });
  fs.writeFileSync(path.join(workspace.repo, '.gummi', 'memory', 'global.md'), "The repo's checks are `make ci`.\n");
  await openMemory(page, phone);
  await expect(page.getByTestId('memory-global')).toBeVisible();
  await expect(page.getByTestId('memory-global')).toContainText('make ci');
  // only the global document: a session's own are not drawn here
  await expect(page.getByTestId('memory-memory')).toHaveCount(0);
  await expect(page.getByTestId('memory-dead-ends')).toHaveCount(0);
});

test('a fold the reader closed stays closed the next time the view opens', async ({ pairedPage: page, workspace }, info) => {
  const phone = info.project.name === 'phone';
  fs.mkdirSync(path.join(workspace.repo, '.gummi', 'memory'), { recursive: true });
  fs.writeFileSync(path.join(workspace.repo, '.gummi', 'memory', 'global.md'), 'Prefer small commits.\n');
  await openMemory(page, phone);
  const doc = page.getByTestId('memory-global');
  await expect(doc).toHaveAttribute('open', /.*/);
  await doc.locator('summary').click();
  await expect(doc).not.toHaveAttribute('open', /.*/);
  await page.keyboard.press('Escape');
  await page.reload();
  await openMemory(page, phone);
  await expect(page.getByTestId('memory-global')).not.toHaveAttribute('open', /.*/);
});

test('a session shows no memory beside its thread', async ({ pairedPage: page, server, api }) => {
  const id = String((await api('POST', '/api/sessions', { kind: 'freeform', title: 'No memory on the page' })).json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('memory')).toHaveCount(0);
  await expect(page.getByTestId('tab-memory')).toHaveCount(0);
  await expect(page.getByTestId('panel')).toBeHidden();
});
