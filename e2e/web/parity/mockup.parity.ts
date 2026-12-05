import * as fs from 'node:fs';
import * as path from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Browser, Page } from '@playwright/test';
import { test, expect, GummiServer, Workspace, api, pair } from '../fixtures/test';

const mockup = process.env.GUMMI_PARITY_MOCKUP!;
const out = process.env.GUMMI_PARITY_OUT!;

const ask = {
  question: 'Where should the README mention Farewell? The README has a "Usage" section with one Greet example, and an API table at the end.',
  options: [
    { label: 'Beside the Greet example in Usage (recommended)', detail: 'One extra line in the code block people copy.' },
    { label: 'A row in the API table', detail: 'Complete, but nobody reads that far.' },
    { label: 'Both', detail: 'Two edits; keeps the table exhaustive.' },
  ],
};
const tool = (name: string, detail: string, seconds = 0) => ({ tool: name, detail, seconds });
const done = (say: string, credits: number) => [tool('read', 'README.md'), { say }, { usage: credits }];

const script = {
  'Greet has no goodbye': [
    tool('read', 'greet.go', 1), tool('read', 'greet_test.go'), tool('edit', 'greet.go', 1), tool('edit', 'greet_test.go'), tool('bash', 'go vet', 1), tool('bash', 'go test'),
    { say: 'Added `Farewell(name string) string` next to `Greet`, with a table test covering the empty name. `go test ./...` passes.\n\n```go\nfunc Farewell(name string) string {\n    if name == "" { name = "friend" }\n    return "Goodbye, " + name + "!"\n}\n```' },
    { usage: 111 },
  ],
  'Also export it': [tool('read', 'README.md', 1), tool('read', 'doc.go'), tool('read', 'README.md'), { usage: 19 }, { ask }, { say: 'Done.' }],
  'Move the config loader': [
    { usage: 620 }, tool('read', 'internal/config/*.go', 1), tool('edit', 'a v1 → v2 fixture', 1), { tool: 'bash', detail: 'go test ./internal/config', hang: true },
  ],
  'Write the release notes': [{ usage: 142 }, { tool: 'read', detail: 'CHANGELOG.md', hang: true }],
  'tidy-readme': done('Done: rewrote the install section.', 88),
  'flaky-hub': done('Found the race in hub.go; fix ready.', 920),
  'shrug': done('Done: added Shrug() with tests.', 64),
  'audit': done('No vulnerable dependencies.', 217),
  'wave': done('Added Wave().', 120),
  'toast': done('Fixed the contrast.', 300),
  'old': done('Done.', 90),
};

interface Ids { farewell: string; migrate: string; notes: string }

async function seed(page: Page, server: GummiServer): Promise<Ids> {
  const call = async (method: string, p: string, body?: unknown) => {
    const r = await api(page.context().request, server, method, p, body);
    if (!r.ok) throw new Error(`${method} ${p} → ${r.status}: ${r.text}`);
    return r.json;
  };
  const make = async (title: string, description: string, envelope: number, model: string) => {
    const r = await call('POST', '/api/sessions', { kind: 'freeform', title, description, envelope, backend: 'headless', model });
    return String(r.id ?? r.session?.id);
  };
  const settled = (id: string, status: string) => expect.poll(async () => (await call('GET', `/api/sessions/${id}`)).status, { timeout: 30_000 }).toBe(status);
  const close = async (id: string) => {
    const post = (body: object) => api(page.context().request, server, 'POST', `/api/sessions/${id}/actions/close`, body);
    const against = (await call('GET', `/api/sessions/${id}`)).decision?.against?.token;
    let r = await post({ against });
    const confirm = r.json?.confirm;
    if (confirm) r = await post({ against, confirm });
    if (!r.ok) throw new Error(`close ${id} → ${r.status}: ${r.text}`);
    await expect.poll(async () => (await call('GET', `/api/sessions/${id}`)).status, { message: r.text }).toBe('done');
  };
  const sonnet = 'claude-sonnet-5-5';
  const opus = 'claude-opus-5-5';
  for (const [title, key, model] of [['Bump the Go toolchain', 'old one', sonnet], ['Rename the config keys', 'old two', sonnet], ['Fix dark-mode toast contrast', 'toast', opus], ['Add a wave helper', 'wave', sonnet]]) {
    const id = await make(title, `Please: ${key}`, 1000, model);
    await settled(id, 'idle');
    await close(id);
  }
  const audit = await make('Nightly dependency audit', 'Run the audit', 2000, 'claude-haiku-5-5');
  const shrug = await make('Add a shrug helper', 'Please: shrug', 2000, sonnet);
  const flaky = await make('Flaky TestHubReconnect', 'Please: flaky-hub', 1000, opus);
  const tidy = await make('Tidy the README', 'Please: tidy-readme', 2000, sonnet);
  for (const id of [audit, shrug, flaky, tidy]) await settled(id, 'idle');
  const sched = await call('POST', '/api/schedules', { name: 'Nightly dependency audit', kind: 'heartbeat', target: audit, when: '0 6 * * *', prompt: 'Run the audit' });
  await call('POST', `/api/schedules/${sched.id}/enable`, {});
  const notes = await make('Release notes for 0.14', 'Write the release notes', 500, sonnet);
  const migrate = await make('Migrate config loader to v2', 'Move the config loader to the v2 format, keep reading v1 files, and make sure the tests cover both.', 1000, opus);
  const farewell = await make('Add a farewell helper', 'Greet has no goodbye. Add `Farewell(name)` beside it, with a test.', 2000, sonnet);
  await settled(farewell, 'idle');
  await call('POST', `/api/sessions/${farewell}/send`, { text: 'Also export it from the package docs and mention it in the README.' });
  await settled(farewell, 'needs');
  await settled(migrate, 'running');
  await settled(notes, 'running');
  return { farewell, migrate, notes };
}

/** Writes mockup | real into one picture. */
async function beside(browser: Browser, name: string, left: Buffer, right: Buffer, width: number) {
  const page = await browser.newPage({ viewport: { width: width * 2 + 24, height: 400 } });
  const img = (b: Buffer) => `<figure style="margin:0"><img width="${width}" style="display:block;outline:1px solid #888" src="data:image/png;base64,${b.toString('base64')}"></figure>`;
  await page.setContent(`<body style="margin:0;background:#e0218a;display:flex;gap:24px;align-items:flex-start">${img(left)}${img(right)}</body>`);
  await page.screenshot({ path: path.join(out, `${name}.png`), fullPage: true });
  await page.close();
}

async function drawn(browser: Browser, theme: string, file: string, query: string, phone?: number): Promise<Buffer> {
  const context = await browser.newContext(phone === undefined
    ? { viewport: { width: 1440, height: 900 } }
    : { viewport: { width: 2240, height: 980 }, deviceScaleFactor: 2 });
  const page = await context.newPage();
  const url = pathToFileURL(path.join(mockup, file)).href;
  await page.goto(`${url}?${query}${theme === 'dark' ? '&theme=dark' : ''}`);
  await page.evaluate(() => document.fonts.ready);
  const shot = phone === undefined ? await page.screenshot() : await page.locator('.phone').nth(phone).screenshot();
  await context.close();
  return shot;
}

/** No two rail rows, or strip tiles, nearer than 4px. */
async function apart(page: Page, selector: string) {
  const gaps = await page.locator(selector).evaluateAll(els => els.map(e => e.getBoundingClientRect())
    .filter(b => b.height > 0).sort((a, b) => a.top - b.top).map((b, i, all) => i ? b.top - all[i - 1].bottom : 99));
  expect(gaps.length, selector).toBeGreaterThan(1);
  expect(Math.min(...gaps), `${selector}: ${gaps.join(', ')}`).toBeGreaterThanOrEqual(3.9);
}

/** What was taken out of the page must not come back. */
async function removed(page: Page) {
  for (const id of ['tab-memory', 'tab-stats', 'tab-diff', 'panel-tabs', 'session-kind', 'pill-today', 'live-freeform-head', 'rail-group-agents']) {
    await expect(page.getByTestId(id).filter({ visible: true }), id).toHaveCount(0);
  }
  await expect(page.getByTestId('panel')).toBeHidden();
  await expect(page.getByTestId('topbar')).not.toContainText('$');
  await expect(page.locator('body')).not.toContainText(/Hand off|Pick up again|Overview|Changes|session — implementer/);
}

for (const theme of ['light', 'dark'] as const) {
  test(`parity ${theme}`, async ({ browser }) => {
    fs.mkdirSync(out, { recursive: true });
    const scriptFile = path.join(out, `script.json`);
    fs.writeFileSync(scriptFile, JSON.stringify(script));
    const ws = await Workspace.create({ env: { GUMMI_E2E_SCRIPT: scriptFile, GUMMI_ENVELOPE: '20', GUMMI_MODEL: 'claude-sonnet-5-5' }, name: 'parity' });
    await ws.closeSeeder();
    const server = await GummiServer.start(ws, { args: ['--terminal'] });
    const errors: string[] = [];
    try {
      const desk = await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: theme });
      const page = await desk.newPage();
      page.on('pageerror', e => errors.push(e.message));
      page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
      await pair(page, server, 'Tester');
      const ids = await seed(page, server);

      const compare = async (name: string, file: string, query: string, real: Page, phone?: number) => {
        await real.evaluate(() => document.fonts.ready);
        await real.waitForTimeout(600);
        await beside(browser, `${name}-${theme}`, await drawn(browser, theme, file, query, phone), await real.screenshot(), phone === undefined ? 1440 : 390);
      };

      // ---- desktop: a session waiting on a question ----
      await page.goto(`${server.url}/#${ids.farewell}`);
      await page.reload();
      await expect(page.getByTestId('decision')).toBeVisible();
      await expect(page.getByTestId('pill-needs')).toContainText('1 needs you');
      await expect(page.getByTestId('pill-running')).toContainText('2 running');
      await expect(page.getByTestId('btn-palette')).toContainText('Jump to a session, search threads, run a command…');
      for (const id of ['rail-toggle', 'ws-repo', 'btn-theme', 'rail-new-session', 'rail-filters', 'rail-fleet', 'session-title', 'session-status', 'session-id', 'session-model-name', 'session-started', 'session-spend', 'session-terminal', 'session-actions', 'model-picker-btn', 'composer-send']) {
        await expect(page.getByTestId(id), id).toBeVisible();
      }
      await expect(page.locator('#sessions h3')).toHaveText([/^Needs you1$/, /^Running2$/, /^Open4$/, /^Done4$/]);
      await expect(page.getByTestId('rail-new-session')).toContainText('New session');
      await expect(page.getByTestId('rail-more-done')).toHaveText('Show 2 more');
      await expect(page.getByTestId('rail-fleet')).toContainText('Spend this week');
      await expect(page.getByTestId(`rail-row-word-${ids.farewell}`)).toContainText('Asks: where should the README mention Farewell?');
      await expect(page.getByTestId(`rail-row-word-${ids.migrate}`)).toContainText('Running go test ./internal/config');
      await expect(page.locator('#sessions')).toContainText('Done: rewrote the install section.');
      await expect(page.locator('#sessions')).toContainText('⟳ Every day 06:00 · next in');
      await expect(page.getByTestId('session-status')).toHaveText('Needs you');
      await expect(page.getByTestId('session-model-name')).toHaveText('Claude Sonnet 5.5');
      await expect(page.getByTestId('session-spend')).toContainText('$1.42 / $20');
      await expect(page.getByTestId('decision')).toContainText('The agent is waiting on you');
      await expect(page.getByTestId('decision')).toContainText('Recommended');
      await expect(page.getByTestId('decision')).toContainText('Or type your own answer below');
      await expect(page.getByTestId('decision-question')).toHaveText('Where should the README mention Farewell?');
      await expect(page.getByTestId('agent-head').first()).toContainText('Agent');
      await expect(page.getByTestId('activity').first()).toContainText(/Worked.*6 tool calls.*ran go test/);
      await expect(page.getByTestId('reply-copy').first()).toBeVisible();
      await expect(page.getByTestId('reply-rewind').first()).toBeVisible();
      await expect(page.getByTestId('composer-hints')).toContainText(/1–3 pick · ↵ send · \/ commands · @ files/);
      await removed(page);
      await apart(page, '#sessions .row');
      await compare('desktop-session', 'index.html', '', page);

      await page.getByTestId('session-spend').click();
      const pop = page.getByTestId('budget-pop');
      for (const t of ['This session', 'of $20.00', 'Left', 'Last turn', 'Tokens', 'Raise budget', 'All spend']) await expect(pop).toContainText(t);
      await compare('desktop-budget', 'index.html', 'budget=1', page);
      await page.keyboard.press('Escape');

      await page.getByTestId('rail-toggle').click();
      await expect(page.getByTestId('rail')).toBeHidden();
      await expect(page.getByTestId('strip-new')).toBeVisible();
      await expect(page.getByTestId('strip-expand')).toBeVisible();
      await page.getByTestId(`strip-row-${ids.migrate}`).hover();
      await expect(page.getByTestId(`strip-row-${ids.migrate}`).getByRole('tooltip')).toContainText('Migrate config loader to v2');
      await apart(page, '#mrail .mt');
      await compare('desktop-focus', 'index.html', 'focus=1', page);
      await page.getByTestId('strip-expand').click();

      await page.getByTestId('rail-fleet').click();
      const spend = page.getByTestId('spend');
      await expect(spend).toBeVisible();
      for (const r of ['Today', '7 days', '30 days', 'All time']) await expect(spend.getByRole('button', { name: r, exact: true })).toBeVisible();
      await expect(spend.locator('.kpi .l')).toHaveText(['This week', 'Today', 'Running now', 'Per session']);
      await expect(spend.locator('.panel2 h2')).toHaveText([/^By day/, /^By model/, /^By session/]);
      await expect(spend.locator('th')).toHaveText(['Session', 'State', 'Model', 'Budget', 'Spent', '']);
      await expect(spend).toContainText('92% of budget');
      await expect(spend).toContainText('Schedule ·');
      await expect(spend.getByTestId('spend-more')).toContainText(/more sessions?/);
      await removed(page);
      await compare('desktop-spend', 'index.html', 'view=stats', page);

      // ---- phone ----
      const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true, colorScheme: theme, storageState: await desk.storageState() });
      const m = await phone.newPage();
      m.on('pageerror', e => errors.push(e.message));
      await m.goto(server.url);
      await expect(m.getByTestId(`quick-${ids.farewell}-1`)).toContainText('1 · Beside');
      await expect(m.getByTestId(`quick-${ids.farewell}-more`)).toHaveText('More…');
      await expect(m.locator('#tabbar button span')).toHaveText(['Sessions', 'Schedules', 'Spend', 'Skills', 'More']);
      await expect(m.getByTestId('tabbar-needs')).toHaveText('1');
      await expect(m.getByTestId('mobile-new')).toHaveText('New session');
      await expect(m.getByTestId('mobile-search')).toHaveText('Search sessions and threads');
      await removed(m);
      await compare('phone-sessions', 'mobile.html', '', m, 0);

      await m.getByTestId(`rail-row-${ids.farewell}`).locator('.t').click();
      await expect(m.getByTestId('decision')).toBeVisible();
      for (const id of ['session-back', 'session-terminal', 'session-actions', 'session-spend', 'session-status']) await expect(m.getByTestId(id), id).toBeVisible();
      await expect(m.getByTestId('tabbar')).toBeHidden();
      await expect(m.getByTestId('composer-hints')).toBeHidden();
      await removed(m);
      await compare('phone-question', 'mobile.html', '', m, 1);

      await m.getByTestId('session-back').click();
      await m.getByTestId(`rail-row-${ids.migrate}`).click();
      await expect(m.getByTestId('session-status')).toHaveText('Running');
      await expect(m.locator('.activity.livelist')).toContainText('go test ./internal/config');
      await expect(m.getByTestId('composer-send')).toHaveAttribute('title', 'Stop this turn');
      await compare('phone-running', 'mobile.html', '', m, 2);

      await m.getByTestId('session-back').click();
      await m.getByTestId('mobile-new').click();
      await expect(m.getByTestId('draft-hero')).toContainText('What should we work on?');
      await expect(m.getByTestId('model-picker-btn')).toBeVisible();
      await expect(m.getByTestId('draft-budget')).toContainText('Budget $20');
      await m.getByTestId('composer-input').fill('The hub drops events when a browser reconnects mid-turn. Find out why and fix it');
      await compare('phone-new', 'mobile.html', '', m, 3);

      await m.goto(`${server.url}/#spend`);
      await m.reload();
      await expect(m.getByTestId('spend-kpi-period')).toContainText('This week');
      await expect(m.getByTestId('spend').locator('.rng button')).toHaveText(['Today', 'Week', 'Month', 'All']);
      await expect(m.getByTestId('spend')).toContainText('92% of its budget');
      await expect(m.getByTestId('spend')).toContainText(/By session/);
      await compare('phone-spend', 'mobile.html', '', m, 4);
      await phone.close();
      await desk.close();
      expect(errors).toEqual([]);
    } finally {
      await server.stop();
      fs.copyFileSync(server.logFile, path.join(out, `server-${theme}.log`));
      await ws.dispose();
    }
  });
}

// Whose a session is shows as nesting, never as a type badge. The mockup
// does not draw this, so it is asserted and photographed on its own.
for (const theme of ['light', 'dark'] as const) {
  test(`parity nesting ${theme}`, async ({ browser }) => {
    fs.mkdirSync(out, { recursive: true });
    const scriptFile = path.join(out, `script-nesting.json`);
    const start = (title: string, prompt: string) => ({ call: 'session_start', args: { title, prompt, envelope: 3 }, seconds: 1 });
    fs.writeFileSync(scriptFile, JSON.stringify({
      'Cut the release': [start('Pick the changelog wording', 'child-asks'), start('Collect the changes', 'child-runs'), { say: 'I started two sessions: one picks the wording, one collects the changes.' }],
      'is asking:': [{ say: 'That one is yours to decide; it is waiting under Needs you.' }],
      'child-asks': [{ ask }, { say: 'Done.' }],
      'child-runs': [{ tool: 'read', detail: 'CHANGELOG.md', hang: true }],
    }));
    const ws = await Workspace.create({ env: { GUMMI_E2E_SCRIPT: scriptFile, GUMMI_ENVELOPE: '20', GUMMI_MODEL: 'claude-sonnet-5-5' }, name: 'parity-nesting' });
    await ws.closeSeeder();
    const server = await GummiServer.start(ws);
    try {
      const desk = await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: theme });
      const page = await desk.newPage();
      await pair(page, server, 'Tester');
      const call = async (p: string, body?: unknown) => {
        const r = await api(page.context().request, server, body ? 'POST' : 'GET', p, body);
        if (!r.ok) throw new Error(`${p} → ${r.status}: ${r.text}`);
        return r.json;
      };
      const made = await call('/api/sessions', { kind: 'freeform', title: 'Release train', description: 'Cut the release', envelope: 2000, backend: 'headless', model: 'claude-sonnet-5-5' });
      const agent = String(made.id ?? made.session?.id);
      const rows = async () => (await call('/api/workspace')).rows as Array<{ id: string; title: string; status: string; dispatchedBy?: string }>;
      await expect.poll(async () => (await rows()).filter(r => r.dispatchedBy === agent).map(r => r.status).sort(), { timeout: 30_000 }).toEqual(['needs', 'running']);
      const kids = (await rows()).filter(r => r.dispatchedBy === agent);
      const asks = kids.find(r => r.status === 'needs')!.id;
      const runs = kids.find(r => r.status === 'running')!.id;

      await page.goto(`${server.url}/#${agent}`);
      await page.reload();
      const nest = page.getByTestId(`rail-kids-${agent}`);
      await expect(nest.getByTestId(`rail-row-${runs}`)).toBeVisible();
      await expect(nest.getByTestId(`rail-child-${asks}`)).toBeVisible();
      await expect(page.getByTestId('rail-group-needs').getByTestId(`rail-row-word-${asks}`).first()).toContainText('via Release train');
      await expect(page.getByTestId('rail-group-running')).toHaveCount(0);
      await expect(page.getByTestId('session-started-sessions')).toHaveText('started 2 sessions');
      await expect(page.getByTestId('thread-empty')).toHaveCount(0);
      await expect(page.getByTestId('thread-relay')).toContainText('Pick the changelog wording asks: Where should');
      await expect(page.getByTestId('thread')).not.toContainText(/session_answer|you are woken/);
      await expect(page.getByTestId('activity').first()).toContainText(/Worked for .*2 tool calls/);
      await removed(page);
      await expect(page.locator('#sessions .row')).not.toContainText([/^(Agent|Session)$/]);
      await apart(page, '#sessions .row');
      // one figure: the footer, the Spend page's seven days, and no less than
      // the open session has spent
      const dollars = async (id: string) => Number(((await page.getByTestId(id).innerText()).match(/\$([\d.,]+)/)?.[1] ?? 'NaN').replace(/,/g, ''));
      const own = await dollars('session-spend');
      await expect.poll(() => dollars('rail-week'), { message: `footer under the session's ${own}` }).toBeGreaterThanOrEqual(own);
      await page.getByTestId('rail-fleet').click();
      await expect(page.getByTestId('spend-kpi-period')).toContainText('$');
      await expect.poll(async () => await dollars('spend-kpi-period') - await dollars('rail-week'), { message: 'Spend page against the footer' }).toBe(0);
      await page.goto(`${server.url}/#${agent}`);
      await page.reload();
      await expect(page.getByTestId('session-started-sessions')).toBeVisible();
      await expect.poll(() => dollars('rail-week')).toBeGreaterThanOrEqual(own);
      await page.screenshot({ path: path.join(out, `nesting-agent-${theme}.png`) });
      await page.getByTestId('session-children-link').click();
      await expect(page.getByTestId('session-children')).toContainText('Collect the changes');
      await page.getByTestId(`child-${runs}`).click();
      await expect(page.getByTestId('session-parent')).toHaveText('started by Release train');
      await page.screenshot({ path: path.join(out, `nesting-child-${theme}.png`) });
      await page.getByTestId('session-parent-link').click();
      await expect(page.getByTestId('session-started-sessions')).toBeVisible();
      await page.getByTestId('session-actions').click();
      await expect(page.getByTestId('session-actions-menu')).toContainText(/start sessions/i);
      await page.keyboard.press('Escape');
      await page.getByTestId(`rail-fold-${agent}`).click();
      await expect(nest).toHaveCount(0);
      await page.getByTestId('rail-toggle').click();
      await expect(page.getByTestId(`strip-row-${agent}`)).toBeVisible();
      await expect(page.getByTestId(`strip-row-${runs}`)).toHaveCount(0);

      const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true, colorScheme: theme, storageState: await desk.storageState() });
      const m = await phone.newPage();
      await m.goto(server.url);
      await expect(m.getByTestId(`rail-kids-${agent}`).getByTestId(`rail-row-${runs}`)).toBeVisible();
      await expect(m.getByTestId('rail-group-needs')).toContainText('via Release train');
      await m.screenshot({ path: path.join(out, `nesting-phone-list-${theme}.png`) });
      await m.getByTestId(`rail-kids-${agent}`).getByTestId(`rail-row-${runs}`).click();
      await expect(m.getByTestId('session-parent')).toHaveText('started by Release train');
      await m.screenshot({ path: path.join(out, `nesting-phone-child-${theme}.png`) });
      await phone.close();
      await desk.close();
    } finally {
      await server.stop();
      fs.copyFileSync(server.logFile, path.join(out, `server-nesting-${theme}.log`));
      await ws.dispose();
    }
  });
}
