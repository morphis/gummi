import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { expect, test } from '../fixtures/test';
import { seedWorkspace, seedLive, type SeededWorkspace } from '../fixtures/seeded';

// Accessibility: axe on the page's main surfaces — the workspace with a session
// open, each document tab, each view, the palette and the keys sheet — in
// the light and the dark theme. A serious or critical violation fails the
// test, listed by rule and the elements it found.

let seeded: SeededWorkspace;

test.use({
  workspaceEnv: { GUMMI_E2E_SLOW_SECONDS: '900' },
  seed: { run: async (ws) => { seeded = await seedWorkspace(ws); } },
});

async function audit(page: Page, where: string, found: string[]) {
  const r = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'])
    .analyze();
  for (const v of r.violations) {
    if (v.impact !== 'serious' && v.impact !== 'critical') continue;
    if (process.env.AXE_DUMP && v.id === 'color-contrast') for (const n of v.nodes) {
      const d: any = n.any[0]?.data || {};
      console.log(`CC ${where.split('/')[0]} ${d.fgColor} on ${d.bgColor} ${d.contrastRatio} :: ${n.target.join(' ')} :: ${n.html.slice(0, 90)}`);
    }
    const targets = v.nodes.slice(0, 4).map((n) => n.target.join(' ')).join(' | ');
    found.push(`${where}: ${v.id} (${v.impact}, ${v.nodes.length}) ${targets}`);
  }
}

async function open(page: Page, id: string, tab?: string) {
  await page.evaluate(([i, t]) => { location.hash = t ? `${i}/${t}` : i; }, [id, tab ?? '']);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('thread-loading')).toHaveCount(0);
  await expect(page.getByTestId('panel-loading')).toHaveCount(0);
}

test('the main surfaces pass axe in both themes', async ({ pairedPage: page, server }, info) => {
  test.skip(info.project.name !== 'desktop', 'one viewport is enough for the audit');
  test.setTimeout(300_000);
  await seedLive(page.context().request, server, seeded);
  await page.reload();
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  const found: string[] = [];
  const b = seeded;

  for (const theme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
    const at = (s: string) => `${theme}/${s}`;

    await open(page, b.commented);
    await audit(page, at('workspace, a committed session'), found);
    await page.getByTestId('session-spend').click();
    await expect(page.getByTestId('budget-pop')).toBeVisible();
    await audit(page, at('budget popover'), found);
    await page.keyboard.press('Escape');
    for (const id of [b.ready, b.ask, b.running!, b.freeform!, b.closed]) {
      await open(page, id);
      await audit(page, at(`session ${id}`), found);
    }

    await page.getByTestId('btn-palette').click();
    await audit(page, at('palette'), found);
    await page.keyboard.press('Escape');
    await page.keyboard.press('?');
    await audit(page, at('keys'), found);
    await page.keyboard.press('Escape');
    await page.getByTestId('session-actions').click();
    await audit(page, at('session menu'), found);
    await page.keyboard.press('Escape');

    // the Spend page is a page, not a view
    await page.getByTestId('rail-fleet').click();
    await expect(page.getByTestId('spend')).toBeVisible();
    await expect(page.getByTestId('spend-loading')).toHaveCount(0);
    await audit(page, at('spend page'), found);
    await open(page, b.commented);

    const views: Array<[string, () => Promise<void>]> = [];
    for (const name of ['schedules', 'skills', 'memory', 'doctor', 'settings']) {
      views.push([name, async () => { await page.getByTestId('rail-more').click(); await page.getByTestId(`menu-${name}`).click(); }]);
    }
    for (const [name, go] of views) {
      await go();
      const v = page.getByTestId(`view-${name}`);
      await expect(v).toBeVisible();
      await expect(v.locator('.spinner')).toHaveCount(0, { timeout: 15_000 });
      await audit(page, at(`view ${name}`), found);
      await page.keyboard.press('Escape');
      await expect(v).toHaveCount(0);
    }
  }

  console.log(`axe: ${found.length} serious or critical\n${found.join('\n')}`);
  expect(found).toEqual([]);
});
