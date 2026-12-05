import { expect, ref, test, type GummiServer } from '../fixtures/test';
import type { Page } from '@playwright/test';

// A question the workspace stops at — a delete — is ordinary control
// flow, so the server answers it 202 (webapi.StatusQuestion) rather than as
// an HTTP error. A browser logs every 4xx/5xx a page fetches as "Failed to
// load resource" in red, and no page code can silence that; these flows
// must leave the console clean, while still asking every question.

// watch collects the console's failed loads, and the questions the server
// answered (a 202 from an answer or an action), so a test can tell that it
// really went through a question and that the question logged nothing.
function watch(page: Page) {
  const failed: string[] = [];
  const questions: string[] = [];
  page.on('console', (m) => {
    if (m.type() === 'error' && /Failed to load resource/.test(m.text())) failed.push(`${m.text()} — ${m.location().url}`);
  });
  page.on('response', (r) => {
    if (r.status() === 202 && /\/api\/sessions\/[^/]+\/(answer|actions\/)/.test(r.url())) questions.push(r.url());
  });
  return { failed, questions };
}

async function open(page: Page, server: GummiServer, id: string) {
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
}

// The console is the same on every viewport; one project is enough.
test.beforeEach(async ({}, info) => {
  test.skip(info.project.name !== 'desktop', 'console noise does not depend on the viewport');
});

test.describe('a session to delete', () => {
  let sessions: string[];
  test.use({
    seed: {
      run: async (ws) => {
        sessions = await ws.seedSessions(['Add a shrug helper']);
      },
    },
  });

  test('delete asks without a console error', async ({ pairedPage: page, server, api }) => {
    const { failed, questions } = watch(page);

    // a delete from the menu stops at the workspace's own question
    const mid = questions.length;
    await open(page, server, sessions[0]);
    await page.getByTestId('session-actions').click();
    await page.getByTestId('action-delete').click();
    await expect(page.getByTestId('action-question')).toContainText(/Delete “.+”\?/);
    await page.getByTestId('action-confirm').click();
    await expect.poll(async () => (await api('GET', `/api/sessions/${sessions[0]}`)).status, { timeout: 90_000 }).toBe(404);
    expect(failed, 'failed loads logged to the console').toEqual([]);
    expect(questions.length, 'the delete asked first').toBeGreaterThan(mid);
  });
});

