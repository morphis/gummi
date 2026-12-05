import fs from 'node:fs';
import path from 'node:path';
import { expect, test } from '../fixtures/test';
import type { Workspace } from '../fixtures/workspace';
import { shot } from '../fixtures/shots';

// The first-run setup against a real `gummi web`: a workspace with no
// config.yaml, so this start seeds it and offers the wizard — an agent,
// then its model, written as the config's `agent:` block. What the
// machine holds is pinned: PATH is the system's own bin directories and a
// stub directory, so copilot is not installed, claude is a stub that answers
// its model list and is signed in through a fake key, and opencode is a stub
// whose catalog probe fails (it is offered the seed's own ids).

const claudeStub = `#!/usr/bin/env python3
import json, sys
for line in sys.stdin:
    req = json.loads(line)
    if req.get("type") == "control_request":
        print(json.dumps({"type": "control_response", "response": {
            "subtype": "success", "request_id": req["request_id"],
            "response": {"models": [{"value": "default"}, {"value": "opus"}, {"value": "sonnet"}, {"value": "haiku"}]}}}), flush=True)
        break
`;

async function firstRun(ws: Workspace): Promise<void> {
  const stubs = path.join(ws.root, 'stubs');
  await fs.promises.mkdir(stubs, { recursive: true });
  await fs.promises.writeFile(path.join(stubs, 'claude'), claudeStub, { mode: 0o755 });
  await fs.promises.writeFile(path.join(stubs, 'opencode'), '#!/bin/sh\nexit 1\n', { mode: 0o755 });
  Object.assign(ws.env, {
    PATH: [path.join(ws.root, 'bin'), stubs, '/usr/local/bin', '/usr/bin', '/bin'].join(path.delimiter),
    GUMMI_CLAUDE_BIN: path.join(stubs, 'claude'),
    GUMMI_OPENCODE_BIN: path.join(stubs, 'opencode'),
    ANTHROPIC_API_KEY: 'e2e-not-a-key',
  });
  // no config.yaml: the server's start seeds it, and that start is the first run
  await fs.promises.rm(configFile(ws), { force: true });
}

const configFile = (ws: Workspace) => path.join(ws.repo, '.gummi', 'config.yaml');

test.describe('first run', () => {
  test.use({ seed: { run: firstRun } });

  test('the wizard writes the default agent and model', async ({ pairedPage: page, api, workspace }, info) => {
    const view = page.getByTestId('view-firstrun');
    await expect(view).toBeVisible();
    await expect(page.getByTestId('firstrun-step')).toHaveText('1/2');
    await expect(page.getByTestId('firstrun-agent-copilot')).toContainText('not installed');
    await expect(page.getByTestId('firstrun-agent-copilot')).toContainText('install the copilot CLI — "copilot" is not on PATH');
    // nothing but the screen itself: no stray text after the buttons
    await expect(page.getByTestId('view-firstrun-body')).not.toContainText('null');
    await expect(page.getByTestId('firstrun-agent-copilot').locator('input')).toBeDisabled();
    await expect(page.getByTestId('firstrun-agent-claude')).toContainText('usable');
    await expect(page.getByTestId('firstrun-agent-opencode')).toContainText('usable');
    await shot(page, info, 'firstrun-agent');

    await page.getByTestId('firstrun-agent-claude').click();
    await page.getByTestId('firstrun-continue').click();
    await expect(page.getByTestId('firstrun-step')).toHaveText('2/2');
    // the claude stub's list (the workspace's model lists are sorted),
    // preselected on the CLI's everyday alias
    await expect(page.getByTestId('firstrun-model')).toHaveValue('sonnet');
    await expect(page.getByTestId('firstrun-model').locator('option')).toHaveText(['haiku', 'opus', 'sonnet']);
    await page.getByTestId('firstrun-model').selectOption('opus');
    await shot(page, info, 'firstrun-model');

    // back keeps the agent
    await page.getByTestId('firstrun-back').click();
    await expect(page.getByTestId('firstrun-step')).toHaveText('1/2');
    await expect(page.getByTestId('firstrun-agent-claude').locator('input')).toBeChecked();
    await page.getByTestId('firstrun-continue').click();
    await page.getByTestId('firstrun-model').selectOption('opus');

    await page.getByTestId('firstrun-save').click();
    await expect(view).toHaveCount(0);
    await expect(page.getByTestId('toast').filter({ hasText: 'sessions start on claude, opus' })).toBeVisible();
    await shot(page, info, 'firstrun-saved');

    const file = fs.readFileSync(configFile(workspace), 'utf8');
    expect(file).toMatch(/^agent:/m);
    expect(file).toMatch(/^\s+backend: claude$/m);
    expect(file).toMatch(/^\s+model: opus$/m);

    // done: the workspace offers it no more, and a second answer is refused
    expect((await api('GET', '/api/firstrun')).json.pending).toBe(false);
    expect((await api('POST', '/api/firstrun', { skip: true })).status).toBe(409);
    await page.reload();
    await expect(page.getByTestId('app')).toBeVisible();
    await expect(view).toHaveCount(0);
  });

  test('skip keeps the seeded config untouched', async ({ pairedPage: page, api, workspace }) => {
    await expect(page.getByTestId('view-firstrun')).toBeVisible();
    const seeded = fs.readFileSync(configFile(workspace), 'utf8');
    await page.getByTestId('firstrun-skip').click();
    await expect(page.getByTestId('view-firstrun')).toHaveCount(0);
    expect(fs.readFileSync(configFile(workspace), 'utf8')).toBe(seeded);
    expect((await api('GET', '/api/firstrun')).json.pending).toBe(false);
    await page.reload();
    await expect(page.getByTestId('app')).toBeVisible();
    await expect(page.getByTestId('view-firstrun')).toHaveCount(0);
  });

  test('closing the wizard is a skip', async ({ pairedPage: page, api, workspace }) => {
    await expect(page.getByTestId('view-firstrun')).toBeVisible();
    const seeded = fs.readFileSync(configFile(workspace), 'utf8');
    await page.keyboard.press('Escape');
    await expect(page.getByTestId('view-firstrun')).toHaveCount(0);
    await expect.poll(async () => (await api('GET', '/api/firstrun')).json.pending).toBe(false);
    expect(fs.readFileSync(configFile(workspace), 'utf8')).toBe(seeded);
  });
});

test('a workspace that has its config is not offered the wizard', async ({ pairedPage: page, api }) => {
  await expect(page.getByTestId('app')).toBeVisible();
  expect((await api('GET', '/api/firstrun')).json.pending).toBe(false);
  await expect(page.getByTestId('view-firstrun')).toHaveCount(0);
});
