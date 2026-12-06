import type { Page, TestInfo } from '@playwright/test';
import { expect, test, type GummiServer } from '../fixtures/test';
import { seedWorkspace, seedLive, type SeededWorkspace } from '../fixtures/seeded';
import { shot } from '../fixtures/shots';

// Visual QA: a workspace with a session in every state, and every surface of the
// page photographed in the light and the dark theme (screens/, per
// viewport project). The screenshots are for a person to read; the test
// itself only fails on what a machine can see — text a template leaked
// ("undefined", "null", "NaN"), a page that scrolls sideways, a surface
// that did not open.

let seeded: SeededWorkspace;

test.use({
  workspaceEnv: { GUMMI_E2E_SLOW_SECONDS: '900' },
  seed: { run: async (ws) => { seeded = await seedWorkspace(ws); } },
});

const LEAKS = /\b(undefined|null|NaN|\[object Object\])\b/;

class Look {
  problems: string[] = [];
  theme: 'light' | 'dark' = 'light';
  constructor(readonly page: Page, readonly info: TestInfo, readonly server: GummiServer) {}

  get phone() { return this.info.project.name === 'phone'; }

  async theme_(t: 'light' | 'dark') {
    this.theme = t;
    await this.page.emulateMedia({ colorScheme: t });
  }

  async check(where: string) {
    const { text, wide } = await this.page.evaluate(() => ({
      text: document.body.innerText,
      wide: document.documentElement.scrollWidth > document.documentElement.clientWidth + 1,
    }));
    for (const line of text.split('\n')) {
      if (LEAKS.test(line)) this.problems.push(`${where}: "${line.trim().slice(0, 120)}"`);
    }
    if (wide) this.problems.push(`${where}: the page scrolls sideways`);
  }

  async snap(name: string) {
    await this.page.waitForTimeout(200);
    await this.check(`${this.theme}/${name}`);
    await shot(this.page, this.info, `${this.theme}-${name}`);
  }

  async settle() {
    await expect(this.page.getByTestId('thread-loading')).toHaveCount(0);
    await expect(this.page.getByTestId('panel-loading')).toHaveCount(0);
  }

  async open(id: string, tab?: string) {
    await this.page.evaluate(([i, t]) => { location.hash = t ? `${i}/${t}` : i; }, [id, tab ?? '']);
    await expect(this.page.getByTestId('session-id')).toHaveAttribute('data-id', id);
    // back on the sessions with the hash unchanged, the session is opened as a
    // person would: from its row
    if (this.phone && !(await this.page.getByTestId('session-back').isVisible())) await this.page.getByTestId(`rail-row-${id}`).click();
    await this.settle();
  }

  // budget opens the head's spend popover, which is where a session's cost lives
  async budget() {
    await this.page.getByTestId('session-spend').click();
    await expect(this.page.getByTestId('budget-pop')).toBeVisible();
  }

  // spend opens the Spend page: from the rail's foot, or a phone's tab bar
  async spend() {
    await this.rail();
    await this.page.getByTestId(this.phone ? 'tabbar-spend' : 'rail-fleet').click();
    await expect(this.page.getByTestId('spend')).toBeVisible();
    await expect(this.page.getByTestId('spend-loading')).toHaveCount(0);
  }

  async rail() {
    // back to the sessions, unless they are already the screen
    const back = this.page.getByTestId('session-back');
    if (this.phone && (await back.isVisible())) await back.click();
  }

  async view(name: string, open: () => Promise<void>) {
    await open();
    await expect(this.page.getByTestId(`view-${name}`)).toBeVisible();
    await expect(this.page.getByTestId(`view-${name}`).locator('.spinner')).toHaveCount(0, { timeout: 15_000 });
    await this.snap(`view-${name}`);
    await this.page.keyboard.press('Escape');
    await expect(this.page.getByTestId(`view-${name}`)).toHaveCount(0);
  }

  async more(name: string) {
    await this.rail();
    await this.page.getByTestId(this.phone ? 'tabbar-more' : 'rail-more').click();
    await this.page.getByTestId(`menu-${name}`).click();
  }
}

test('every surface, in both themes', async ({ pairedPage: page, server, api }, info) => {
  test.setTimeout(600_000);
  await seedLive(page.context().request, server, seeded);
  await page.reload();
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  const L = new Look(page, info, server);
  const b = seeded;

  for (const theme of ['light', 'dark'] as const) {
    await L.theme_(theme);

    // the workspace, with a session whose work is committed open
    await L.open(b.ready);
    await L.rail();
    await L.snap('rail');
    await L.open(b.ready);
    await L.snap('ready-thread');

    // another committed session: its thread, its cost in the head's popover
    await L.open(b.commented);
    await L.snap('commented-thread');
    await L.budget();
    await L.snap('commented-budget');
    await page.keyboard.press('Escape');

    // an agent's question
    await L.open(b.ask);
    await L.snap('ask-thread');

    // a running session, streaming
    await L.open(b.running!);
    await L.snap('running-thread');

    // closed, sessions
    await L.open(b.closed);
    await L.snap('closed-thread');
    await L.budget();
    await L.snap('closed-budget');
    await page.keyboard.press('Escape');
    await L.open(b.sessions[1]);
    await L.snap('session-thread');
    await L.open(b.freeform!);
    await L.snap('freeform-thread');

    // the session's menu and one of its dialogs
    await L.open(b.sessions[0]);
    await page.getByTestId('session-actions').click();
    await expect(page.getByTestId('session-actions-menu')).toBeVisible();
    await L.snap('session-menu');
    await page.getByTestId('action-envelope').click();
    await expect(page.getByTestId('action-dialog')).toBeVisible();
    await L.snap('action-dialog');
    await page.getByTestId('action-cancel').click();
    await page.getByTestId('session-actions').click();
    await page.getByTestId('action-delete').click();
    await L.snap('confirm-dialog');
    await page.getByTestId('action-cancel').click();

    // the rail's More menu, the palette, the keys, a toast
    await L.rail();
    await page.getByTestId(L.phone ? 'tabbar-more' : 'rail-more').click();
    await expect(page.getByTestId('rail-more-menu')).toBeVisible();
    await L.snap('more-menu');
    await page.keyboard.press('Escape');
    if (!L.phone) {
      await page.getByTestId('btn-palette').click();
      await expect(page.getByTestId('palette')).toBeVisible();
      await L.snap('palette');
      await page.getByTestId('palette-input').fill('help');
      await L.snap('palette-query');
      await page.keyboard.press('Escape');
      await page.keyboard.press('?');
      await expect(page.getByTestId('keys-help')).toBeVisible();
      await L.snap('keys-help');
      await page.keyboard.press('Escape');
    }
    await page.evaluate(async () => {
      const { toast } = await import('/assets/toast.js');
      toast('Answered: approve');
      toast('BG-104: rebasing onto main failed — the branch has conflicts', { err: true, ms: 8000 });
    });
    await L.snap('toasts');

    // the workspace's other surfaces
    await L.view('schedules', () => L.more('schedules'));
    await L.view('doctor', () => L.more('doctor'));
    await L.view('memory', () => L.more('memory'));
    await L.spend();
    await L.snap('spend');
  }

  // a decision pinned at the smaller desktop heights leaves room to read
  if (info.project.name === 'desktop') {
    await L.theme_('light');
    for (const [w, hgt] of [[1280, 720], [1024, 768], [1440, 900]]) {
      await page.setViewportSize({ width: w, height: hgt });
      for (const id of [b.commented, b.ask]) {
        await L.open(id);
        const thread = await page.getByTestId('thread').boundingBox();
        expect(thread!.height, `${id} at ${w}×${hgt}: the thread keeps room`).toBeGreaterThan(hgt * 0.3);
        await L.snap(`dock-${id}-${w}x${hgt}`);
      }
    }
    await page.setViewportSize({ width: 1440, height: 900 });
  }

  // the connection drops: the pill says so and answers pause
  await L.open(b.ready);
  await server.stop();
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'reconnecting');
  for (const theme of ['light', 'dark'] as const) {
    await L.theme_(theme);
    await L.snap('reconnecting');
  }

  expect(L.problems).toEqual([]);
});
