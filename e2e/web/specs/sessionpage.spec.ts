import { expect, showSession, test } from '../fixtures/test';
import { mockRetired, mockSession, retired } from '../fixtures/contract';
import { shot } from '../fixtures/shots';

// The session page's drawing against contract-shaped answers (fixtures/
// contract.ts), for states the harness cannot put a session in on demand: a
// thread holding every item kind at once (markup that must stay text, a
// stretch, a live stream) and a run with every section in its stats. The session head and the workspace come from a
// real `gummi web`. Answering decisions, the composer, the session's menu and
// the new-session form run against the real server in decisions.spec.ts,
// actions.spec.ts and newsession.spec.ts.

let id: string;
test.use({ seed: { run: async (ws) => { id = await ws.seedReady('Add a wave helper'); await ws.seedSessions(['Add a shrug helper']); } } });

test('the thread draws every item kind, plainly', async ({ pairedPage: page }, info) => {
  await mockSession(page, id);
  await page.reload();
  await showSession(page, id);
  const items = page.getByTestId('thread-items');
  // one flat conversation: no stage segments to fold
  await expect(items.locator('details.sg, [data-testid^="stage-group-"]')).toHaveCount(0);
  await expect(items.getByTestId('reply')).toHaveCount(2);
  await expect(items.getByTestId('activity')).toContainText('3 tool calls');
  await expect(items.getByTestId('activity')).toContainText('1 failed');
  await expect(items.getByTestId('bubble')).toContainText('Keep the adopted branch alive');
  await expect(items.locator('[data-type="note"]')).toHaveText(/Paused by Tester/);
  await expect(page.getByTestId('live')).toContainText('reading the failure');
  // the safe renderer: markup in a message is text, links are http(s) only
  await expect(items.locator('script')).toHaveCount(0);
  await expect(items).toContainText('<script>alert(1)</script>');
  await expect(items.locator('a[href="https://example.com/design"]')).toHaveAttribute('rel', /noopener/);
  await shot(page, info, 'thread');
});

// A row of a retired kind left in an old database is shown plainly: in a
// Retired group of its own, last on the rail, and on its page with its type
// and a retired tag in place of any stage, its history as messages, tool
// calls and one-line notes.
test('a retired row reads plainly, read-only', async ({ pairedPage: page, server }, info) => {
  await mockRetired(page);
  await page.reload();
  await expect(page.getByTestId(`rail-row-${retired.id}`)).toHaveAttribute('data-status', 'retired');
  await expect(page.locator('#sessions section.group').last()).toHaveAttribute('data-testid', 'rail-group-retired');
  // no type is worded on a row: the rail says what it is doing, not what kind it is
  await expect(page.getByTestId(`rail-row-type-${retired.id}`)).toHaveCount(0);
  await page.goto(`${server.url}/#${retired.id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', retired.id);
  await expect(page.getByTestId('session-kind')).toHaveCount(0);
  await expect(page.getByTestId('session-retired')).toHaveText('Retired');
  await expect(page.locator('[data-testid="session-stages"], [data-testid^="stage-"]')).toHaveCount(0);
  const items = page.getByTestId('thread-items');
  await expect(items.locator('[data-type="note"]').first()).toContainText('Answered');
  await expect(items.getByTestId('activity')).toContainText('1 failed');
  await expect(items.locator('[data-testid="receipt"], [data-testid="verify"]')).toHaveCount(0);
  await shot(page, info, 'retired');
});

// The cost reads of a session live in its head: a ring and a figure, and a
// popover over contract-shaped stats. The pass tables, the clock and the
// tool counts of the old stats tab are not drawn anywhere on a session's page.
test('the budget popover reads the session’s stats, and no stats tab is drawn', async ({ pairedPage: page }, info) => {
  await mockSession(page, id);
  await page.reload();
  await showSession(page, id);
  for (const t of ['tab-stats', 'tab-memory', 'stats', 'stats-hands', 'stats-clock', 'stats-table']) await expect(page.getByTestId(t)).toHaveCount(0);
  await expect(page.getByTestId('panel')).toBeHidden();
  await page.getByTestId('session-spend').click();
  const pop = page.getByTestId('budget-pop');
  await expect(pop).toContainText('This session');
  await expect(page.getByTestId('budget-left')).toContainText('$');
  await expect(page.getByTestId('budget-tokens')).toContainText('in ·');
  await shot(page, info, 'budget');
});
