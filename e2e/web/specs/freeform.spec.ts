import { expect, test } from '../fixtures/test';
import fs from 'node:fs';
import path from 'node:path';

// A freeform session is a conversation: one enter sends a line as a turn, the
// agent's reply lands in the thread, and when the turn ends the session stops
// offering to stop it — without a reload.
test('a freeform turn is sent by one enter and ends on the page when it ends', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  const made = await api('POST', '/api/sessions', { kind: 'freeform', title: 'Poke at the rounding' });
  const id = String(made.json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  // the session's opening turn runs and ends
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  // a line sent before the stream is up is held with a toast, not sent
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

  const posts: string[] = [];
  page.on('request', (r) => { if (r.method() === 'POST' && /\/api\/sessions\/[^/]+\/(send|answer)$/.test(r.url())) posts.push(r.url().split('/').pop()!) });
  const input = page.getByTestId('composer-input');
  await input.click();
  await input.fill('make the week view sum before rounding');
  await page.keyboard.press('Enter');
  // one enter was enough: the line went as a turn, not as an answer
  await expect(input).toHaveValue('');
  await expect.poll(() => posts).toEqual(['send']);

  // the reply arrives, and the session is no longer working
  await expect(page.getByTestId('thread')).toContainText('Done: noted it in NOTES.md.', { timeout: 30_000 });
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 10_000 });
  await expect(page.getByTestId('decision-question').filter({ hasText: 'working on a turn' })).toHaveCount(0);
  // what the agent did folds to one line once the turn is over and opens
  // to one row per step: the thought previewed on its row, and the call
  // it made settled with an outcome rather than hanging unresolved
  const activity = page.getByTestId('activity').last();
  await expect(activity).toContainText('Worked');
  await expect(activity).not.toHaveAttribute('open', '');
  await activity.locator(':scope > summary').click();
  await expect(activity.getByTestId('thought-row')).toContainText('The ask belongs in NOTES.md');
  await expect(activity.getByTestId('tool-row').first()).toBeVisible();
  const live = (await api('GET', `/api/sessions/${id}/live`)).json;
  const turns = JSON.stringify(live.freeform?.turns ?? []);
  expect(turns).toContain('"author":"thinking"');
  expect(turns).toContain('"status":"ok"');
  const session = (await api('GET', `/api/sessions/${id}`)).json;
  expect(JSON.stringify(session.decision ?? {})).not.toContain('working on a turn');
});

// A closed session says closed, on its head and on the rail, and nothing
// else: it walked no stages to tick.
test('a closed session says closed and claims no stages', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  const id = String((await api('POST', '/api/sessions', { kind: 'freeform', title: 'Poke at the padding' })).json?.id);
  // an idle session pins no decision: its closing is its menu's close
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.actions?.some((a: any) => a.id === 'close'), { timeout: 30_000 }).toBe(true);
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.status, { timeout: 30_000 }).not.toBe('running');
  expect((await api('GET', `/api/sessions/${id}`)).json.decision).toBeUndefined();
  let r = await api('POST', `/api/sessions/${id}/actions/close`, {});
  for (let i = 0; i < 3 && r.json?.confirm; i++) {
    r = await api('POST', `/api/sessions/${id}/actions/close`, { confirm: r.json.confirm });
  }
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.status, { timeout: 30_000 }).toBe('done');
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('session-closed')).toHaveText('Done');
  await expect(page.locator('[data-testid="session-stages"], [data-testid^="stage-"]')).toHaveCount(0);
  if (info.project.name === 'phone') await page.getByTestId('session-back').click();
  await expect(page.getByTestId('rail-group-done')).toBeVisible();
});

// A line sent while the agent is mid-turn waits under the conversation
// instead of being refused; it can be taken back to edit, and what is left
// goes to the agent once the turn ends.
test('a line sent mid-turn is queued and can be taken back', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  const made = await api('POST', '/api/sessions', { kind: 'freeform', title: '[slow] Queue behind a turn' });
  const id = String(made.json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('live-freeform')).toBeVisible({ timeout: 30_000 });

  const input = page.getByTestId('composer-input');
  for (const line of ['first queued line', 'second queued line']) {
    await input.click();
    await input.fill(line);
    await page.keyboard.press('Enter');
    await expect(input).toHaveValue('');
  }
  const queued = page.getByTestId('queued');
  await expect(queued).toContainText('first queued line');
  await expect(queued).toContainText('second queued line');
  // edit takes the line back into the composer and out of the queue
  await page.getByTestId('queued-edit').last().click();
  await expect(input).toHaveValue('second queued line');
  await expect(queued).not.toContainText('second queued line');

  // the rest goes once the turn in flight ends
  await expect(queued).toHaveCount(0, { timeout: 45_000 });
  await expect(page.getByTestId('thread')).toContainText('first queued line', { timeout: 30_000 });
});

// A line typed and sent while the one before it is still on its way is
// neither wiped when that send answers nor dropped: it goes next.
test('a line sent while the last is still on its way is not lost', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  test.skip(info.project.name !== 'desktop', 'the composer’s rule is the same at every width');
  const id = String((await api('POST', '/api/sessions', { kind: 'freeform', title: 'Poke at the rounding' })).json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  // a line sent before the stream is up is held with a toast, not sent
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

  // hold the first send's answer until the second line has been typed
  let release!: () => void;
  const held = new Promise<void>((r) => { release = r });
  await page.route(`**/api/sessions/${id}/send`, async (route) => {
    await held;
    await route.continue();
  }, { times: 1 });
  const sent: string[] = [];
  page.on('request', (r) => { if (r.method() === 'POST' && r.url().endsWith('/send')) sent.push(JSON.parse(r.postData() || '{}').text) });

  const input = page.getByTestId('composer-input');
  await input.fill('alpha line');
  await input.press('Enter');
  await expect.poll(() => sent).toEqual(['alpha line']);
  await input.fill('beta line');
  await input.press('Enter');
  release();
  await expect.poll(() => sent).toEqual(['alpha line', 'beta line']);
  await expect(input).toHaveValue('');
  await expect(page.getByTestId('thread')).toContainText('beta line', { timeout: 30_000 });
});

// Rewind takes the conversation back to before one of the person's
// messages and puts it in the composer to edit; the branch is not rewound,
// and the session says so.
test('a freeform conversation can be rewound to before a message', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  const made = await api('POST', '/api/sessions', { kind: 'freeform', title: 'Poke at the rewind' });
  const id = String(made.json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  // a line sent before the stream is up is held with a toast, not sent
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

  const input = page.getByTestId('composer-input');
  await input.click();
  await input.fill('round the totals instead');
  await page.keyboard.press('Enter');
  // the turn has run and ended: the reply to it is in, and nothing is busy
  await expect.poll(async () => {
    const f = (await api('GET', `/api/sessions/${id}/live`)).json?.freeform;
    const turns = f?.turns ?? [];
    const mine = turns.findIndex((t: { text?: string }) => t.text === 'round the totals instead');
    return !f?.busy && mine >= 0 && turns.slice(mine + 1).some((t: { author: string }) => t.author !== 'you' && t.author !== 'tool');
  }, { timeout: 30_000 }).toBe(true);

  await page.locator('.msg.mine').last().hover();
  await page.getByTestId('turn-rewind').last().click();
  await expect(input).toHaveValue('round the totals instead');
  await expect(page.getByTestId('thread')).toContainText('The workspace was not rewound');
  const live = (await api('GET', `/api/sessions/${id}/live`)).json;
  const yours = (live.freeform?.turns ?? []).filter((t: { author: string }) => t.author === 'you').map((t: { text: string }) => t.text);
  expect(yours).not.toContain('round the totals instead');
});

// A half-typed "/word" on a freeform session offers the repository's own
// commands that it could become, and tab takes the highlighted one.
test('a project command is offered while its name is typed', async ({ pairedPage: page, server, api, workspace }, info) => {
  test.setTimeout(90_000);
  const id = String((await api('POST', '/api/sessions', { kind: 'freeform', title: 'Offer the commands' })).json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  // a line sent before the stream is up is held with a toast, not sent
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  const dir = path.join(workspace.repo, '.claude', 'commands');
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, 'review.md'), '---\ndescription: review the diff\n---\nReview $ARGUMENTS.\n');
  fs.writeFileSync(path.join(dir, 'release.md'), 'Cut a release.\n');

  const input = page.getByTestId('composer-input');
  const offer = page.getByTestId('composer-complete');
  await input.click();
  await input.fill('/re');
  await expect(offer).toBeVisible();
  // the session's own commands, then the repository's command files, then
  // the session's own words
  await expect(offer.getByRole('option')).toHaveText([
    /\/rename\s*retitle this session/,
    /\/retry\s*take back your last message/,
    /\/release\s*Cut a release\./,
    /\/review\s*review the diff/,
  ]);
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Tab');
  await expect(input).toHaveValue('/review ');
  await expect(input).toBeFocused();
  await expect(page.getByTestId('composer-says')).toContainText('runs the project\'s /review');
  await expect(offer).toBeHidden();
  // a word naming nothing offers nothing
  await input.fill('/nosuch');
  await expect(page.getByTestId('composer-says')).toContainText('opens the session\'s menu');
  await expect(offer).toBeHidden();
  // and on a session a menu word is handed over the same way: the menu
  // opens and the line leaves the field, never looping back
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('session-actions-menu')).toBeVisible();
  await expect(input).toHaveValue('');
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('session-actions-menu')).toBeHidden();
  await expect(input).toHaveValue('');

  // the completed command sends as a turn: the session hears the command
  await input.fill('/review');
  await expect(offer).toBeVisible();
  await page.keyboard.press('Tab');
  await expect(input).toHaveValue('/review ');
  await input.fill('/review the parser');
  await expect(page.getByTestId('composer-says')).toContainText('runs the project\'s /review');
  await page.keyboard.press('Enter');
  await expect(input).toHaveValue('');
  await expect(page.getByTestId('thread')).toContainText('/review the parser', { timeout: 30_000 });
});

// A question the session's agent asks is answered in the person's own words
// from the composer, as on a retired workflow session. The reported failure was a 409: the
// words went out as a turn to an agent that was blocked inside its ask.
test('a question asked in a session is answered in your words', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(90_000);
  const made = await api('POST', '/api/sessions', { kind: 'freeform', title: 'Poke at the persistence' });
  const id = String(made.json?.id);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  // a line sent before the stream is up is held with a toast, not sent
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

  const input = page.getByTestId('composer-input');
  await input.click();
  await input.fill('[ask] pick a way');
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('decision')).toHaveAttribute('data-kind', 'ask', { timeout: 30_000 });

  const posts: string[] = [];
  page.on('request', (r) => { if (r.method() === 'POST' && /\/api\/sessions\/[^/]+\/(send|answer)$/.test(r.url())) posts.push(r.url().split('/').pop()!) });
  await input.fill('Go up the middle');
  await expect(page.getByTestId('composer-says')).toHaveText('answers “Chat about this”');
  await page.keyboard.press('Enter');
  // the words answered the question: one answer, no turn, and the agent
  // echoes them back as the tool's result
  await expect(input).toHaveValue('');
  await expect.poll(() => posts).toEqual(['answer']);
  await expect(page.getByTestId('thread')).toContainText('You said: Go up the middle', { timeout: 30_000 });
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.decision?.kind).not.toBe('ask');
});
