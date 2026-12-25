import * as fs from 'node:fs';
import * as path from 'node:path';
import { expect, test } from '../fixtures/test';
import type { Page } from '@playwright/test';

// End-to-end tests for /swarm and /teamwork across desktop and phone viewports,
// served with --terminal to verify Terminal and Swarm/Teamwork coexist cleanly
// (both in the desktop header, and on phone with Terminal in the header and
// Swarm/Teamwork in the session's ⋯ menu).

async function sendLine(page: Page, text: string) {
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
  const input = page.getByTestId('composer-input');
  await input.click();
  await input.fill(text);
  await page.keyboard.press('Enter');
  await expect(input).toHaveValue('');
  await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });
}

async function openSwarmPane(page: Page, phone: boolean, expectedLabel: 'Swarm' | 'Teamwork') {
  if (phone) {
    await expect(page.getByTestId('session-swarm')).toHaveCount(0);
    await page.getByTestId('session-actions').click();
    const menu = page.getByTestId('session-actions-menu');
    await expect(menu).toBeVisible();
    const item = menu.getByTestId('action-swarm');
    await expect(item).toContainText(expectedLabel);
    await item.click();
  } else {
    const btn = page.getByTestId('session-swarm');
    await expect(btn).toBeVisible();
    await expect(btn).toContainText(expectedLabel);
    await btn.click();
  }
  await expect(page.locator('.sw-root')).toBeVisible({ timeout: 15_000 });
}

test.describe('swarm and teamwork end to end', () => {
  test.use({ serverArgs: ['--terminal'], workspaceEnv: { SHELL: '/bin/sh' } });

  test('swarm lifecycle: name, add member, board, members, graph, and terminal coexist', async ({ pairedPage: page, server, api }, info) => {
    test.setTimeout(120_000);
    const phone = info.project.name === 'phone';
    const errors: string[] = [];
    page.on('pageerror', (e) => errors.push(String(e)));

    const made = await api('POST', '/api/sessions', { kind: 'freeform', description: '/swarm clean up the parser and api' });
    expect(made.status, JSON.stringify(made.json)).toBe(201);
    const id = String(made.json?.id);

    await page.goto(`${server.url}/#${id}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
    await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });

    // Terminal button is visible on both desktop and phone
    await expect(page.getByTestId('session-terminal')).toBeVisible();

    // Name the swarm, add a member, post on the board
    await sendLine(page, '[call swarm_start {"name":"api-cleanup"}]');
    await expect(page.getByTestId('thread')).toContainText('api-cleanup', { timeout: 30_000 });

    await sendLine(page, '[call swarm_member_add {"name":"parser","brief":"own the parser","envelope":5}]');
    await expect(page.getByTestId('thread')).toContainText('added @parser', { timeout: 30_000 });

    await sendLine(page, '[call board_post {"text":"@parser start on the parser"}]');
    await expect(page.getByTestId('thread')).toContainText('posted #', { timeout: 30_000 });

    // Open the Swarm pane (header button on desktop, ⋯ menu on phone)
    await openSwarmPane(page, phone, 'Swarm');
    await expect(page.locator('.sw-name')).toHaveText('api-cleanup');
    await expect(page.locator('.sw-ovnote')).toContainText('@parser');

    // Board tab shows the brief and the mention post
    await page.locator('.sw-seg button', { hasText: /^Board$/i }).click();
    await expect(page.getByTestId('swarm-board')).toBeVisible();
    await expect(page.getByTestId('swarm-board')).toContainText('own the parser');
    await expect(page.getByTestId('swarm-board')).toContainText('@parser start on the parser');

    // Graph tab renders an SVG
    await page.locator('.sw-seg button', { hasText: /^Graph$/i }).click();
    await expect(page.locator('.sw-graph svg')).toBeVisible();

    // Members tab shows @parser and navigates to its session
    await page.locator('.sw-seg button', { hasText: /^Members$/i }).click();
    const memberCard = page.getByTestId('swarm-member-parser');
    await expect(memberCard).toBeVisible();
    await memberCard.locator('button').click();
    await expect(page.getByTestId('session-id')).not.toHaveAttribute('data-id', id, { timeout: 15_000 });

    // Back to coordinator and prove Terminal still opens cleanly
    if (phone) {
      await page.getByTestId('session-back').click();
      await page.locator(`[data-id="${id}"]`).first().click();
    } else {
      await page.goto(`${server.url}/#${id}`);
    }
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
    await page.getByTestId('session-terminal').click();
    await expect(page.getByTestId('terminal')).toHaveAttribute('data-state', 'open', { timeout: 15_000 });

    expect(errors).toEqual([]);
  });

  test('teamwork lifecycle: scoping, begin under .gummi/teamwork, milestones ledger, and board', async ({ pairedPage: page, server, api, workspace }, info) => {
    test.setTimeout(120_000);
    const phone = info.project.name === 'phone';
    const errors: string[] = [];
    page.on('pageerror', (e) => errors.push(String(e)));

    const made = await api('POST', '/api/sessions', { kind: 'freeform', description: '/teamwork migrate the REST API to Fastify' });
    expect(made.status, JSON.stringify(made.json)).toBe(201);
    const id = String(made.json?.id);

    await page.goto(`${server.url}/#${id}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
    await expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 30_000 });

    // Scoping phase: Teamwork pane is available and shows scoping + empty ledger
    await openSwarmPane(page, phone, 'Teamwork');
    await expect(page.locator('.sw-ovtiles')).toContainText('phase scoping');
    await page.locator('.sw-seg button', { hasText: /^milestones$/i }).click();
    await expect(page.getByTestId('swarm-milestones')).toContainText('The ledger is empty');

    // Return to thread on phone so composer is visible
    if (phone) {
      await page.getByTestId('panel-close').click();
    }

    // Begin the teamwork, set the milestone plan, activate milestone 1
    await sendLine(page, '[call teamwork_begin {"project":"Fastify Migration","brief":"migrate the REST API to Fastify","integrity":"benchmark","envelope":20}]');
    await expect(page.getByTestId('thread')).toContainText('the teamwork is begun', { timeout: 30_000 });

    // Project directory must live underneath .gummi/teamwork/<project>
    const expectedDir = path.join(workspace.repo, '.gummi', 'teamwork', 'fastify-migration');
    expect(fs.existsSync(expectedDir), `expected teamwork dir at ${expectedDir}`).toBe(true);

    await sendLine(page, '[call teamwork_plan_set {"milestones":[{"title":"Scaffold Fastify","gate":"app builds and health route answers"},{"title":"Port routes","gate":"all ported tests pass"}]}]');
    await expect(page.getByTestId('thread')).toContainText('the ledger holds 2 milestones', { timeout: 30_000 });

    await sendLine(page, '[call teamwork_milestone_update {"n":1,"state":"active","notes":"scaffolding in progress"}]');
    await expect(page.getByTestId('thread')).toContainText('milestone 1 is active', { timeout: 30_000 });

    // Reopen/inspect the Teamwork pane
    if (phone) {
      await openSwarmPane(page, phone, 'Teamwork');
    } else {
      // Ensure pane refreshes to the executing teamwork
      await page.reload();
      await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
      await openSwarmPane(page, phone, 'Teamwork');
    }

    await expect(page.locator('.sw-name')).toHaveText('fastify-migration');
    await page.locator('.sw-seg button', { hasText: /^Overview$/i }).click();
    await expect(page.locator('.sw-ovtiles')).toContainText('phase executing');
    await expect(page.locator('.sw-ovtiles')).toContainText('2 milestones · integrity benchmark');

    // Milestones tab shows both milestones with state, gate, and notes
    await page.locator('.sw-seg button', { hasText: /^milestones$/i }).click();
    const m1 = page.getByTestId('swarm-milestone-1');
    await expect(m1).toContainText('Scaffold Fastify');
    await expect(m1).toContainText('active');
    await expect(m1).toContainText('app builds and health route answers');
    await expect(m1).toContainText('scaffolding in progress');
    const m2 = page.getByTestId('swarm-milestone-2');
    await expect(m2).toContainText('Port routes');
    await expect(m2).toContainText('pending');

    // Board tab shows Sentinel's brief post to @orchestrator
    await page.locator('.sw-seg button', { hasText: /^Board$/i }).click();
    await expect(page.getByTestId('swarm-board')).toContainText('@orchestrator your brief: migrate the REST API to Fastify');

    // Terminal button is still visible and functional on both desktop and phone
    await expect(page.getByTestId('session-terminal')).toBeVisible();
    await page.getByTestId('session-terminal').click();
    await expect(page.getByTestId('terminal')).toHaveAttribute('data-state', 'open', { timeout: 15_000 });

    expect(errors).toEqual([]);
  });
});
