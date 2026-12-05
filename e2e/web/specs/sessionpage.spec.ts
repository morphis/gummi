import { expect, showSession, showTab, test } from '../fixtures/test';
import { mockSession, stats } from '../fixtures/contract';
import { shot } from '../fixtures/shots';

// The session page's drawing against contract-shaped answers (fixtures/
// contract.ts), for states the harness cannot put a session in on demand: a
// thread holding every item kind at once (markup that must stay text, a
// stretch, a live stream) and a run with rework in its stats. The session head and the workspace come from a
// real `gummi web`. Answering decisions, the composer, the session's menu and
// the new-session form run against the real server in decisions.spec.ts,
// actions.spec.ts and newsession.spec.ts.

let id: string;
test.use({ seed: { run: async (ws) => { id = await ws.seedReady('Add a wave helper'); await ws.seedSessions(['Add a shrug helper']); } } });

test('the thread folds past stages and draws every item kind', async ({ pairedPage: page }, info) => {
  await mockSession(page, id);
  await page.reload();
  await showSession(page, id);
  const items = page.getByTestId('thread-items');
  await expect(page.getByTestId('stage-group-verify')).toHaveAttribute('open', '');
  await expect(page.getByTestId('stage-group-plan')).not.toHaveAttribute('open', '');
  await expect(page.getByTestId('stage-group-plan')).toContainText('approved');
  await expect(items.getByTestId('verify')).toContainText('1 failed');
  // the verify pass wears an avatar like every other role's
  await expect(items.getByTestId('verify-avatar')).toHaveText('VE');
  await expect(items.getByTestId('check-clean')).toContainText('TestCleanKeepsAdopted');
  await expect(page.getByTestId('live')).toContainText('reading the failure');
  // the safe renderer: markup in a message is text, links are http(s) only
  await page.getByTestId('stage-group-plan').locator(':scope > summary').click();
  await expect(items.locator('script')).toHaveCount(0);
  await expect(items).toContainText('<script>alert(1)</script>');
  await expect(items.locator('a[href="https://example.com/design"]')).toHaveAttribute('rel', /noopener/);
  await shot(page, info, 'thread');
});

test('the stats tab draws its reads', async ({ pairedPage: page }, info) => {
  await mockSession(page, id);
  await page.reload();
  await showSession(page, id);
  await showTab(page, 'stats');
  await expect(page.getByTestId('stats-spent')).toContainText('$0.11');
  await expect(page.getByTestId('stats-table').locator('tr.rework')).toHaveCount(1);
  // where it went: the stage/role/model bars, the estimated mark among them
  await expect(page.getByTestId('stats-bars')).toContainText('implement');
  await expect(page.getByTestId('stats-bars')).toContainText('$0.07');
  await expect(page.getByTestId('stats-bars')).toContainText('estimated');
  // the redo block names the pass, and flags the one that cost more than
  // the first pass of the same work
  await expect(page.getByTestId('stats-redo')).toContainText('corrected');
  await expect(page.getByTestId('stats-redo')).toContainText('cost more than the first');
  // the clock: a bar over the segments the session has, no idle one
  await expect(page.getByTestId('stats-clock')).toContainText('agent working');
  await expect(page.getByTestId('stats-clock')).toContainText('waiting on you');
  await expect(page.getByTestId('stats-clock')).toContainText('elapsed');
  await expect(page.getByTestId('stats-clock')).toContainText('to first gate');
  await expect(page.getByTestId('stats-clock')).toContainText('to verified');
  await expect(page.getByTestId('stats-clock')).not.toContainText('nothing running');
  // its hands: the tool table, what was handed to a skill and a subagent,
  // and gummi's checks with the excused marking
  await expect(page.getByTestId('stats-hands')).toContainText('turns 9');
  await expect(page.getByTestId('stats-hands')).toContainText('12 calls, 1 failed');
  await expect(page.getByTestId('stats-tools')).toContainText('run');
  await expect(page.getByTestId('stats-hands')).toContainText('gummi-go-verify');
  await expect(page.getByTestId('stats-hands')).toContainText('1 spawned');
  await expect(page.getByTestId('stats-hands')).toContainText('find the fold');
  await expect(page.getByTestId('stats-checks')).toContainText('clean');
  await expect(page.getByTestId('stats-checks')).toContainText('pre-existing, excused');
  // its judgment: gates and asks split by who answered, and the park
  await expect(page.getByTestId('stats-judgment')).toContainText('2 gates');
  await expect(page.getByTestId('stats-judgment')).toContainText('1 ask —');
  await expect(page.getByTestId('stats-judgment')).toContainText('1 of 3 checks failed');
  // the envelope line carries the utilization
  await expect(page.getByTestId('stats-envelope')).toContainText('granted $0.40 · spent $0.11 · 28% used');
  // the passes table's honesty marks: per-pass tokens with the components
  // beside the total, and the context occupancy where the pass reported one
  await expect(page.getByTestId('stats-table')).toContainText('81k');
  await expect(page.getByTestId('stats-table')).toContainText('31k cached');
  await expect(page.getByTestId('stats-table')).toContainText('2.1k out');
  await expect(page.getByTestId('stats-table').locator('.ctxm')).toHaveCount(1);
  await shot(page, info, 'stats');
});

// The honesty sentence on an absent tools array: a backend that reports no
// tool calls reads as words — never as a zeroed tools line.
test('the stats tab says none recorded where a backend reports no tool calls', async ({ pairedPage: page }, info) => {
  await mockSession(page, id);
  // JSON.stringify drops undefined keys, so tools gone from the spread
  // answers the wire's absent array, not an empty one the session made none of
  await page.route(`**/api/sessions/${id}/stats`, (r) => r.fulfill({
    status: 200,
    contentType: 'application/json',
    body: JSON.stringify({ ...stats, hands: { ...stats.hands, tools: undefined } }),
  }));
  await page.reload();
  await showSession(page, id);
  await showTab(page, 'stats');
  await expect(page.getByTestId('stats-hands')).toContainText('turns 9');
  await expect(page.getByTestId('stats-no-tools')).toContainText('none recorded');
  await expect(page.getByTestId('stats-hands')).not.toContainText('0 calls');
  await expect(page.getByTestId('stats-tools')).toHaveCount(0);
  await shot(page, info, 'stats-no-tools');
});
