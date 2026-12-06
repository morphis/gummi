import * as fs from 'node:fs';
import * as path from 'node:path';
import { expect, showTerminal, test, type BoundApi } from '../fixtures/test';
import type { Page } from '@playwright/test';

// `gummi web --terminal` gives a session a Terminal tab: a shell in its
// workspace, drawn by a vendored xterm.js. The page's CSP allows no inline
// style, which is how xterm.js sizes its rows and colours its cells, so
// the vendored copy is patched (scripts/vendor-xterm.sh); these tests are
// what says the patched copy still draws, and breaks no rule doing it.

const desktopOnly = () => test.skip(test.info().project.name !== 'desktop', 'the shell and its socket are the same on every viewport');

async function mintSession(api: BoundApi, title = 'Poke around'): Promise<{ id: string; dir: string }> {
  const made = await api('POST', '/api/sessions', { kind: 'freeform', title });
  expect(made.json?.id, JSON.stringify(made.json)).toBeTruthy();
  const id = String(made.json.id);
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.files?.dir, { timeout: 30_000 }).toBeTruthy();
  return { id, dir: (await api('GET', `/api/sessions/${id}`)).json.files.dir };
}

const rows = (page: Page) => page.locator('.xterm-rows');

test.describe('a workspace served with --terminal', () => {
  test.use({ serverArgs: ['--terminal'], workspaceEnv: { SHELL: '/bin/sh' } });

  test('the Terminal button opens a shell in the workspace', async ({ pairedPage: page, server, api }) => {
    desktopOnly();
    test.setTimeout(90_000);
    const refused: string[] = [];
    page.on('console', (m) => { if (/Content Security Policy|Refused to/i.test(m.text())) refused.push(m.text()); });

    const { id, dir } = await mintSession(api);
    fs.writeFileSync(path.join(dir, 'marker-quokka.txt'), 'here\n');

    await page.goto(`${server.url}/#${id}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
    await showTerminal(page);
    const term = page.getByTestId('terminal');
    await expect(term).toHaveAttribute('data-state', 'open');
    // the key bar is a touch screen's
    await expect(page.getByTestId('terminal-keys')).toHaveCount(0);

    // it opens with the keyboard, and what is typed runs in the workspace
    await page.keyboard.type('ls marker-*; echo sum-$((6*7))\n');
    await expect(rows(page)).toContainText('marker-quokka.txt');
    await expect(rows(page)).toContainText('sum-42');

    // a cell with a colour of its own is coloured, and the rows are laid
    // out by the generated rules: both are what the CSP would have dropped
    await page.keyboard.type("printf '\\033[38;2;1;2;3mtinted\\033[0m\\n'\n");
    const tinted = rows(page).locator('span', { hasText: /^tinted$/ }).first();
    await expect(tinted).toHaveCSS('color', 'rgb(1, 2, 3)');
    expect(await page.evaluate(() => document.adoptedStyleSheets.length)).toBeGreaterThanOrEqual(3);
    expect(await rows(page).evaluate((el) => getComputedStyle(el.firstElementChild as Element).height)).not.toBe('auto');

    // the pane is redrawn when the session changes; the keyboard stays put
    await page.evaluate(async () => { (await import('/assets/store.js' + new URL((document.querySelector('script[type=module]') as HTMLScriptElement).src).search)).set({ sessionRev: Date.now() }); });
    await page.keyboard.type('echo kept-$((1+1))\n');
    await expect(rows(page)).toContainText('kept-2');

    // the shell is the session's: putting the pane away and opening it again finds it
    await page.getByTestId('panel-close').click();
    await expect(term).toBeHidden();
    // the keyboard goes back to the button that opens it again
    await expect(page.getByTestId('session-terminal')).toBeFocused();
    await showTerminal(page);
    await expect(term).toHaveAttribute('data-state', 'open');
    await expect(rows(page)).toContainText('sum-42');

    // exit ends it, and says so
    await page.getByTestId('terminal-screen').click();
    await page.keyboard.type('exit\n');
    await expect(page.getByTestId('terminal-note')).toContainText('The shell exited');
    await page.getByTestId('terminal-again').click();
    await expect(term).toHaveAttribute('data-state', 'open');

    // a reload comes back to the tab, and to the same shell
    await page.keyboard.type('echo before-$((3*3))\n');
    await expect(rows(page)).toContainText('before-9');
    await page.reload();
    await expect(term).toHaveAttribute('data-state', 'open');
    await expect(rows(page)).toContainText('before-9');

    // a shell that no longer answers its keys is ended from the page, asked twice
    await page.getByTestId('terminal-screen').click();
    await page.keyboard.type("trap '' INT HUP; echo deaf-$((1+1)); sleep 300\n");
    await expect(rows(page)).toContainText('deaf-2');
    await page.keyboard.press('Control+c');
    const end = page.getByTestId('terminal-end');
    await end.click();
    await expect(end).toHaveText('End it?');
    await expect(term).toHaveAttribute('data-state', 'open');
    await end.click();
    await expect(page.getByTestId('terminal-note')).toContainText('The shell was ended');
    await expect(end).toBeHidden();

    expect(refused).toEqual([]);
    expect(server.log).toContain(`opened a terminal in ${id}`);
    expect(server.log).toContain(`ended the terminal in ${id}`);
  });

  test('a shell past the workspace’s limit is refused in words', async ({ pairedPage: page, server, api }) => {
    desktopOnly();
    test.setTimeout(120_000);
    const sessions: string[] = [];
    for (let i = 0; i < 5; i++) sessions.push((await mintSession(api, `Poke around ${i}`)).id);
    for (const id of sessions.slice(0, 4)) {
      await page.goto(`${server.url}/#${id}/terminal`);
      await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
      await expect(page.getByTestId('terminal')).toHaveAttribute('data-state', 'open');
    }
    await page.goto(`${server.url}/#${sessions[4]}/terminal`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', sessions[4]);
    await expect(page.getByTestId('terminal-note')).toContainText('too many terminals are open');

    // exiting one makes room
    await page.goto(`${server.url}/#${sessions[0]}/terminal`);
    await expect(page.getByTestId('terminal')).toHaveAttribute('data-state', 'open');
    await page.keyboard.type('exit\n');
    await expect(page.getByTestId('terminal-note')).toContainText('The shell exited');
    await page.goto(`${server.url}/#${sessions[4]}/terminal`);
    await expect(page.getByTestId('terminal')).toHaveAttribute('data-state', 'open');
  });
});

// A phone's keyboard has no esc, tab, ctrl or arrows: the bar under the
// shell has them. bash, because these are its line editor's keys.
test.describe('a phone at a workspace served with --terminal', () => {
  test.use({ serverArgs: ['--terminal'], workspaceEnv: { SHELL: '/bin/bash' } });

  test('the key bar types what the phone’s keyboard cannot', async ({ pairedPage: page, server, api }) => {
    test.skip(test.info().project.name !== 'phone', 'the key bar is a touch screen’s');
    test.setTimeout(90_000);
    const { id, dir } = await mintSession(api);
    fs.writeFileSync(path.join(dir, 'marker-quokka.txt'), 'here\n');

    await page.goto(`${server.url}/#${id}`);
    await showTerminal(page);
    const term = page.getByTestId('terminal');
    await expect(term).toHaveAttribute('data-state', 'open');
    const key = (name: string) => page.getByTestId(`terminal-key-${name}`);
    const typing = () => page.evaluate(() => document.activeElement?.classList.contains('xterm-helper-textarea'));

    // the shell and the bar fit the screen, and the shell is wide enough to use
    const view = page.viewportSize()!;
    const bar = (await page.getByTestId('terminal-keys').boundingBox())!;
    expect(bar.y + bar.height).toBeLessThanOrEqual(view.height);
    expect(bar.width).toBeLessThanOrEqual(view.width);
    const cols = await page.evaluate(() => document.querySelector('.xterm-rows')!.firstElementChild!.getBoundingClientRect().width);
    expect(cols).toBeGreaterThan(300);

    // a tap on the shell brings the keyboard; a key on the bar keeps it
    await page.getByTestId('terminal-screen').tap();
    expect(await typing()).toBe(true);
    await page.keyboard.type('echo sum-$((6*7))\n');
    await expect(rows(page)).toContainText('sum-42');

    // tab completes
    await page.keyboard.type('cat marker-q');
    await key('tab').tap();
    await expect(rows(page)).toContainText('cat marker-quokka.txt');
    expect(await typing()).toBe(true);
    await page.keyboard.press('Enter');
    await expect(rows(page)).toContainText('here');

    // left moves the cursor in the line
    await page.keyboard.type('echo left-ac');
    await key('left').tap();
    await page.keyboard.type('b\n');
    await expect(rows(page)).toContainText('left-abc');

    // up recalls the line before
    await key('up').tap();
    await page.keyboard.type('-again\n');
    await expect(rows(page)).toContainText('left-abc-again');

    // ctrl holds for one key: ctrl c interrupts, and is then released
    await page.keyboard.type('sleep 300\n');
    await key('ctrl').tap();
    await expect(key('ctrl')).toHaveAttribute('aria-pressed', 'true');
    await page.keyboard.type('c');
    await expect(key('ctrl')).toHaveAttribute('aria-pressed', 'false');
    await page.keyboard.type('echo free-$((2+3))\n');
    await expect(rows(page)).toContainText('free-5', { timeout: 10_000 });

    // alt sends esc first: alt b is the line editor's "back a word"
    await page.keyboard.type('echo alt-yz');
    await key('alt').tap();
    await page.keyboard.type('b');
    await page.keyboard.type('x\n');
    await expect(rows(page)).toContainText('alt-xyz');

    // the rest, read back as the bytes they send: esc, home, end, page up
    // and down, and an arrow under ctrl
    await page.keyboard.type('cat -v\n');
    await key('esc').tap();
    await page.keyboard.type('E');
    for (const k of ['home', 'end', 'pgup', 'pgdn']) {
      await key(k).scrollIntoViewIfNeeded();
      await key(k).tap();
    }
    await key('ctrl').scrollIntoViewIfNeeded();
    await key('ctrl').tap();
    await key('left').tap();
    await expect(key('ctrl')).toHaveAttribute('aria-pressed', 'false');
    await page.keyboard.press('Enter');
    await expect(rows(page)).toContainText('^[E^[[H^[[F^[[5~^[[6~^[[1;5D^[E^[[H^[[F^[[5~^[[6~^[[1;5D');
    await key('ctrl').tap();
    await page.keyboard.type('c');

    // the far keys are reached by sliding the row
    await key('tilde').scrollIntoViewIfNeeded();
    await page.keyboard.type('echo pipe');
    await key('pipe').tap();
    await page.keyboard.type('tr a-z A-Z\n');
    await expect(rows(page)).toContainText('PIPE');
    await page.screenshot({ path: test.info().outputPath('terminal-phone.png') });
  });
});

test('a workspace served without --terminal has no Terminal button', async ({ pairedPage: page, server, api }) => {
  desktopOnly();
  const { id } = await mintSession(api);
  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('session-head')).toBeVisible();
  await expect(page.getByTestId('session-terminal')).toHaveCount(0);
});
