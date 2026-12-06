import { expect, ref, test, type GummiServer } from '../fixtures/test';
import type { Page } from '@playwright/test';
import { shot } from '../fixtures/shots';

// A session's menu against a real `gummi web`: every entry collects what it
// needs first (a number, sessions, a message, a yes), prefilled with what the
// workspace suggests, and runs through the code the TUI's key runs.

async function open(page: Page, server: GummiServer, id: string, phone: boolean) {
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
}

async function menu(page: Page, action: string) {
  await page.getByTestId('session-actions').click();
  await expect(page.getByTestId('session-actions-menu')).toBeVisible();
  await page.getByTestId(`action-${action}`).click();
}

const phone = (info: { project: { name: string } }) => info.project.name === 'phone';

test.describe('a session', () => {
  let ids: string[];
  test.use({ seed: { run: async (ws) => { ids = await ws.seedSessions(['Add a shrug helper', 'Add a nod helper']); } } });

  test('the budget is raised from the number it is now', async ({ pairedPage: page, server, api }, info) => {
    await open(page, server, ids[0], phone(info));
    await menu(page, 'envelope');
    const input = page.getByTestId('action-input');
    await expect(input).toHaveValue('20');
    await input.fill('25');
    await shot(page, info, 'action-budget');
    await page.getByTestId('action-confirm').click();
    await expect(page.getByTestId('action-dialog')).toHaveCount(0);
    await expect(page.getByTestId('session-spend')).toContainText('/ $25');
    expect((await api('GET', `/api/sessions/${ids[0]}`)).json.envelope).toBe(2500);
  });

  test('a budget that is not a dollar amount is said in the dialog, not sent', async ({ pairedPage: page, server }, info) => {
    await open(page, server, ids[0], phone(info));
    const sent: string[] = [];
    page.on('request', (r) => { if (r.method() === 'POST' && /\/actions\/envelope$/.test(r.url())) sent.push(r.postData() || '') });
    await menu(page, 'envelope');
    await expect(page.getByTestId('action-confirm')).toHaveText('Set budget');
    for (const v of ['1.505', '1e20', '-3']) {
      await page.getByTestId('action-input').fill(v);
      await page.getByTestId('action-confirm').click();
      await expect(page.getByTestId('action-error')).toContainText(/cent|dollar amount|negative/);
      await expect(page.getByTestId('action-dialog')).toBeVisible();
    }
    expect(sent).toEqual([]);
  });

  test('delete asks first, then the session is gone', async ({ pairedPage: page, server, api }, info) => {
    const id = ids[1];
    await open(page, server, id, phone(info));
    const sent: any[] = [];
    page.on('request', (r) => { if (r.url().includes('/actions/delete') && r.method() === 'POST') sent.push(r.postDataJSON() || {}); });
    await menu(page, 'delete');
    // the question is the server's own, whole: sent bare, asked back
    await expect(page.getByTestId('action-question')).toContainText(/Delete “.+”\?/);
    await expect(page.getByTestId('action-question')).toContainText('removes its record and thread');
    expect(sent).toHaveLength(1);
    expect(sent[0].confirm).toBeUndefined();
    await shot(page, info, 'action-delete');
    await page.getByTestId('action-cancel').click();
    expect((await api('GET', `/api/sessions/${id}`)).status).toBe(200);
    // a bare yes is not one
    expect((await api('POST', `/api/sessions/${id}/actions/delete`, { confirm: true })).status).toBe(400);
    await menu(page, 'delete');
    await page.getByTestId('action-confirm').click();
    // the yes is the token the question came with
    await expect.poll(() => sent.length).toBe(3);
    expect(typeof sent[2].confirm).toBe('string');
    expect(sent[2].confirm.length).toBeGreaterThan(8);
    await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).status).toBe(404);
    // where it was open, it is said to be gone; the page does not move
    // itself onto another session (on a phone it is this screen's own delete,
    // so the page is back on the sessions already)
    await expect(page.getByTestId('session-title')).toHaveText(`${ref(id)} · deleted`);
    await expect(page.getByTestId('session-id')).toHaveCount(0);
    await expect(page.getByTestId(`rail-row-${id}`)).toHaveCount(0);
  });
});

test.describe('a running session', () => {
  test.use({ workspaceEnv: { GUMMI_E2E_SLOW_SECONDS: '30' } });

  test('stops its turn from the head’s button', async ({ pairedPage: page, server, api }, info) => {
    const c = (await api('POST', '/api/sessions', { kind: 'freeform', title: '[slow] Add a lazy helper' })).json;
    await expect.poll(async () => (await api('GET', `/api/sessions/${c.id}`)).json.status).toBe('running');
    await open(page, server, c.id, phone(info));
    // the round send button is the stop button while a turn runs and the line is empty
    const pause = page.getByTestId('composer-send');
    await expect(pause).toHaveAttribute('title', 'Stop this turn');
    await shot(page, info, 'running');
    await pause.click();
    await expect.poll(async () => (await api('GET', `/api/sessions/${c.id}`)).json.status).not.toBe('running');
    if (phone(info)) await page.getByTestId('session-back').click();
    await expect(page.getByTestId(`rail-row-${c.id}`)).not.toHaveAttribute('data-status', 'running');
  });
});
