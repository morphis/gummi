import * as fs from 'node:fs';
import * as path from 'node:path';
import { expect, test } from '../fixtures/test';
import { pixelPNG } from '../fixtures/paths';

// An agent names a file it wrote by its absolute path, as in "open
// <workspace>/mockup.html directly in a browser". In a session's thread that
// path links to the server's copy of the file: viewable pages open sandboxed
// in a tab of their own, images open in the in-app lightbox, and downloadable
// files download in place without target="_blank" so mobile never lands on a
// stuck blank/black screen behind the system download dialog.

test('a workspace path in a message opens the file, sandboxed', async ({ pairedPage: page, server, api }, info) => {
  test.skip(info.project.name !== 'desktop', 'sandboxed popup verification runs on desktop');
  test.setTimeout(90_000);
  const id = String((await api('POST', '/api/sessions', { kind: 'freeform', title: 'Mock up the sessions' })).json?.id);
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.files?.url, { timeout: 30_000 }).toBeTruthy();
  const files = (await api('GET', `/api/sessions/${id}`)).json.files as { dir: string; url: string };

  fs.mkdirSync(path.join(files.dir, 'mock up'), { recursive: true });
  fs.writeFileSync(path.join(files.dir, 'mock up', 'sessions.css'), 'h1 { color: rgb(1, 2, 3); }\n');
  fs.writeFileSync(path.join(files.dir, 'mock up', 'sessions.js'), [
    "document.getElementById('ran').textContent = 'script ran';",
    "let cookie = 'readable';",
    "try { void document.cookie } catch { cookie = 'blocked' }",
    "document.getElementById('cookie').textContent = cookie;",
    "fetch('/api/sessions').then((r) => r.status, () => 'refused').then((s) => { document.getElementById('api').textContent = String(s) });",
  ].join('\n'));
  fs.writeFileSync(path.join(files.dir, 'mock up', 'sessions.html'), [
    '<!doctype html><link rel="stylesheet" href="sessions.css">',
    '<h1>Multi-repo sessions</h1><p id="ran"></p><p id="cookie"></p><p id="api"></p>',
    '<script src="sessions.js"></script>',
  ].join('\n'));

  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  const full = `${files.dir}/mock up/sessions.html`;
  const hrefs = await page.evaluate(async ({ files, full }) => {
    const { markdown } = await import('/assets/markdown.js');
    const el = markdown([
      `See ${files.dir}/notes.md:12.`,
      `Open \`${full}\` directly in a browser, or [the mockup](${files.dir}/mock%20up/sessions.html).`,
      'Not mine: /etc/passwd, and `/etc/hosts`.',
      'Touched `mock up/sessions.css`? No: `notes/out.txt:3`, `README.md`, `../x.go`, `ls` and `1.2.3`.',
    ].join('\n\n'), { files });
    el.id = 'files-probe';
    document.getElementById('files-probe')?.remove();
    document.body.append(el);
    return [...el.querySelectorAll('a')].map((a) => a.getAttribute('href'));
  }, { files, full });
  // plain text, a code span and a link each link; the line number and the
  // sentence's full stop are not part of the path; a path outside is text.
  // Plain text ends a path at a space, so only the other two may hold one.
  // A code span names a file relative to the workspace, as most agents do;
  // one with a space, one that climbs out, a word and a version do not.
  expect(hrefs).toEqual([
    `${files.url}notes.md`,
    `${files.url}mock%20up/sessions.html`,
    `${files.url}mock%20up/sessions.html`,
    `${files.url}notes/out.txt`,
    `${files.url}README.md`,
  ]);

  const link = page.locator('#files-probe a', { hasText: full });
  await expect(link).toHaveAttribute('target', '_blank');
  const [tab] = await Promise.all([page.waitForEvent('popup'), link.click()]);
  await expect(tab.locator('h1')).toHaveText('Multi-repo sessions');
  await expect(tab.locator('h1')).toHaveCSS('color', 'rgb(1, 2, 3)');
  await expect(tab.locator('#ran')).toHaveText('script ran');
  // no origin: no cookie to read, and the workspace's API does not answer it
  await expect(tab.locator('#cookie')).toHaveText('blocked');
  await expect(tab.locator('#api')).not.toHaveText('');
  await expect(tab.locator('#api')).not.toHaveText('200');
});

test('downloadable workspace files download in place without opening a blank tab', async ({ pairedPage: page, context, server, api }, info) => {
  test.skip(info.project.name !== 'desktop' && info.project.name !== 'phone', 'verified on desktop and phone');
  test.setTimeout(90_000);
  const isPhone = info.project.name === 'phone';
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  const id = String((await api('POST', '/api/sessions', { kind: 'freeform', title: 'Export printable files' })).json?.id);
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.files?.url, { timeout: 30_000 }).toBeTruthy();
  const files = (await api('GET', `/api/sessions/${id}`)).json.files as { dir: string; url: string };

  const modelBytes = Buffer.from('PK\x03\x04fake-3mf-payload');
  const pdfBytes = Buffer.from('%PDF-1.4\n%fake-pdf\n');
  fs.mkdirSync(path.join(files.dir, 'out'), { recursive: true });
  fs.writeFileSync(path.join(files.dir, 'out', 'planter.3mf'), modelBytes);
  fs.writeFileSync(path.join(files.dir, 'out', 'report.pdf'), pdfBytes);
  fs.copyFileSync(pixelPNG, path.join(files.dir, 'out', 'preview.png'));
  fs.writeFileSync(path.join(files.dir, 'notes.md'), '# Notes\n');

  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

  await page.evaluate(async ({ files }) => {
    const { markdown } = await import('/assets/markdown.js');
    const el = markdown('Files: `out/planter.3mf`, `out/report.pdf`, `out/preview.png`, `notes.md`.', { files });
    el.id = 'dl-probe';
    document.getElementById('dl-probe')?.remove();
    document.body.append(el);
  }, { files });

  const startURL = page.url();
  let popups = 0;
  page.on('popup', () => { popups++; });

  const modelLink = page.locator('#dl-probe a', { hasText: 'out/planter.3mf' });
  await expect(modelLink).not.toHaveAttribute('target', '_blank');
  await expect(modelLink).toHaveAttribute('download', 'planter.3mf');
  const [dl] = await Promise.all([page.waitForEvent('download'), modelLink.click()]);
  expect(dl.suggestedFilename()).toBe('planter.3mf');
  expect(dl.url()).toContain('download=1');
  const saved = await dl.path();
  expect(saved).toBeTruthy();
  expect(fs.readFileSync(saved!).equals(modelBytes)).toBe(true);
  expect(popups).toBe(0);
  expect(context.pages().length).toBe(1);
  expect(page.url()).toBe(startURL);
  await expect(page.getByTestId('app')).toBeVisible();

  const pdfLink = page.locator('#dl-probe a', { hasText: 'out/report.pdf' });
  if (isPhone) {
    await expect(pdfLink).not.toHaveAttribute('target', '_blank');
    await expect(pdfLink).toHaveAttribute('download', 'report.pdf');
    const [pdfDl] = await Promise.all([page.waitForEvent('download'), pdfLink.click()]);
    expect(pdfDl.suggestedFilename()).toBe('report.pdf');
    expect(popups).toBe(0);
    expect(page.url()).toBe(startURL);
  } else {
    await expect(pdfLink).toHaveAttribute('target', '_blank');
  }

  // Inline markdown opens as text/plain, not a forced download.
  const mdLink = page.locator('#dl-probe a', { hasText: 'notes.md' });
  await expect(mdLink).toHaveAttribute('target', '_blank');
  const mdRes = await page.request.get(`${server.url}${files.url}notes.md`);
  expect(mdRes.status()).toBe(200);
  expect(mdRes.headers()['content-type']).toBe('text/plain; charset=utf-8');

  // Image code link opens in-app lightbox with a working in-place Download button.
  const imgLink = page.locator('#dl-probe a', { hasText: 'out/preview.png' });
  await imgLink.click();
  await expect(page.getByTestId('lightbox')).toBeVisible();
  expect(popups).toBe(0);
  const [imgDl] = await Promise.all([
    page.waitForEvent('download'),
    page.getByTestId('lightbox-download').click(),
  ]);
  expect(imgDl.suggestedFilename()).toBe('preview.png');
  expect(popups).toBe(0);
  await page.getByTestId('lightbox-close').click();
  await expect(page.getByTestId('lightbox')).toBeHidden();
  expect(page.url()).toBe(startURL);
});

test('iOS standalone PWA shares downloaded files without navigating away', async ({ pairedPage: page, server, api }, info) => {
  test.skip(info.project.name !== 'phone', 'iOS standalone PWA flow runs on phone');
  test.setTimeout(90_000);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  const id = String((await api('POST', '/api/sessions', { kind: 'freeform', title: 'iOS PWA export' })).json?.id);
  await expect.poll(async () => (await api('GET', `/api/sessions/${id}`)).json.files?.url, { timeout: 30_000 }).toBeTruthy();
  const files = (await api('GET', `/api/sessions/${id}`)).json.files as { dir: string; url: string };

  fs.mkdirSync(path.join(files.dir, 'out'), { recursive: true });
  fs.writeFileSync(path.join(files.dir, 'out', 'part.stl'), 'solid part\nendsolid part\n');

  await page.goto(`${server.url}/#${id}`);
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);

  const got = await page.evaluate(async ({ files }) => {
    Object.defineProperty(window.navigator, 'standalone', { value: true, configurable: true });
    const shared: Array<{ title: string; name: string; text: string }> = [];
    let failFirst = true;
    Object.defineProperty(window.navigator, 'canShare', { value: () => true, configurable: true });
    Object.defineProperty(window.navigator, 'share', {
      value: async (data: { title?: string; files?: File[] }) => {
        if (failFirst) {
          failFirst = false;
          throw new DOMException('gesture expired', 'NotAllowedError');
        }
        const f = data.files?.[0];
        shared.push({ title: data.title || '', name: f?.name || '', text: f ? await f.text() : '' });
      },
      configurable: true,
    });

    const { markdown } = await import('/assets/markdown.js');
    const el = markdown('Download `out/part.stl`.', { files });
    el.id = 'ios-probe';
    document.getElementById('ios-probe')?.remove();
    document.body.append(el);
    (el.querySelector('a') as HTMLAnchorElement).click();

    // First attempt triggers NotAllowedError -> sticky Save toast button appears.
    const deadline = Date.now() + 5000;
    let btn: HTMLButtonElement | null = null;
    while (Date.now() < deadline) {
      btn = document.querySelector('[data-testid="toast-action"]');
      if (btn) break;
      await new Promise((r) => setTimeout(r, 25));
    }
    const toastBtnText = btn?.textContent || '';
    btn?.click();
    await new Promise((r) => setTimeout(r, 50));
    return { toastBtnText, shared };
  }, { files });

  expect(got.toastBtnText).toBe('Save');
  expect(got.shared).toEqual([{ title: 'part.stl', name: 'part.stl', text: 'solid part\nendsolid part\n' }]);
});

test('a channel thread renders workspace images and clickable file links', async ({ pairedPage: page, server, api }, info) => {
  test.skip(info.project.name !== 'desktop', 'verified on desktop');
  test.setTimeout(90_000);
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

  const made = await api('POST', '/api/channels', { name: 'files-thread', brief: 'Verify files and images in channel threads.' });
  expect(made.ok).toBe(true);
  const chId = String(made.json?.id ?? made.json?.channel?.id);

  const posted = await api('POST', `/api/channels/${encodeURIComponent(chId)}/messages`, {
    body: '@agent [share-files] share preview and notes',
    startThread: true,
  });
  expect(posted.ok).toBe(true);
  const sid = String(posted.json?.thread?.sessionId ?? posted.json?.message?.sessionId);
  expect(sid).toBeTruthy();

  await expect.poll(async () => (await api('GET', `/api/sessions/${sid}`)).json.files?.url, { timeout: 30_000 }).toBeTruthy();
  const files = (await api('GET', `/api/sessions/${sid}`)).json.files as { dir: string; url: string };

  fs.mkdirSync(path.join(files.dir, 'out'), { recursive: true });
  fs.copyFileSync(pixelPNG, path.join(files.dir, 'out', 'preview.png'));
  fs.writeFileSync(path.join(files.dir, 'notes.md'), '# Channel notes\n');

  await page.goto(`${server.url}/#channel/${encodeURIComponent(chId)}`);
  await expect(page.getByTestId('channel-center')).toBeVisible();
  await page.getByTestId(`channel-tlink-${sid}`).click();

  const threadStream = page.getByTestId('channel-thread-stream');
  await expect(threadStream).toBeVisible();

  const img = threadStream.locator('.md-figure img');
  await expect(img).toBeVisible({ timeout: 30_000 });
  await expect(img).toHaveAttribute('src', `${files.url}out/preview.png`);
  await expect.poll(async () => img.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth > 0)).toBe(true);

  const links = threadStream.locator('a.flink');
  await expect(links).toHaveCount(2);
  await expect(links.nth(0)).toHaveAttribute('href', `${files.url}notes.md`);
  await expect(links.nth(1)).toHaveAttribute('href', `${files.url}notes.md`);

  await img.click();
  await expect(page.getByTestId('lightbox')).toBeVisible();
  await page.getByTestId('lightbox-close').click();
  await expect(page.getByTestId('lightbox')).toBeHidden();
});
