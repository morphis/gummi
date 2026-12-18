import { expect, test } from '../fixtures/test';
import * as fs from 'node:fs';
import * as path from 'node:path';

test.describe('channel thread composer on a phone', () => {
  test('matches the session thread composer layout, controls, and keyboard behavior', async ({ pairedPage: page, server, api }, info) => {
    test.skip(info.project.name !== 'phone', 'the stacked mobile composer is the phone’s');
    test.setTimeout(60_000);

    const created = await api('POST', '/api/channels', { name: 'mobile-parity', brief: 'Check mobile composer parity.' });
    expect(created.status).toBe(201);
    const cid = created.json.id;

    // Seed a thread by posting an @agent message.
    const msg = await api('POST', `/api/channels/${encodeURIComponent(cid)}/messages`, { body: '@agent hello from mobile' });
    expect(msg.status).toBe(201);
    const sid = msg.json.thread.sessionId;

    // First visit the session thread view so we can compare geometry directly.
    await page.goto(`${server.url}/#${sid}`);
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
    await expect(page.getByTestId('model-picker-btn')).toBeVisible();

    const shotDir = process.env.GUMMI_SHOT_DIR;
    if (shotDir) {
      fs.mkdirSync(shotDir, { recursive: true });
      await page.screenshot({ path: path.join(shotDir, 'session-thread-mobile.png') });
    }

    const sessCompStyle = await page.getByTestId('composer').evaluate((el) => {
      const s = getComputedStyle(el);
      return { borderRadius: s.borderRadius, flexDirection: s.flexDirection };
    });
    const sessSendBox = await page.getByTestId('composer-send').boundingBox();
    expect(sessSendBox).not.toBeNull();

    // Now open the channel and verify the channel stream composer matches too.
    await page.goto(`${server.url}/#channel/${encodeURIComponent(cid)}`);
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

    const chMainComp = page.getByTestId('channel-composer');
    const chMainModel = page.getByTestId('channel-composer-model');
    const chMainSend = page.getByTestId('channel-composer-send');
    await expect(chMainComp).toBeVisible();
    await expect(chMainModel).toBeVisible();
    await expect(chMainSend).toBeVisible();
    const chMainStyle = await chMainComp.evaluate((el) => {
      const s = getComputedStyle(el);
      return { borderRadius: s.borderRadius, flexDirection: s.flexDirection };
    });
    expect(chMainStyle).toEqual(sessCompStyle);
    const chMainSendBox = await chMainSend.boundingBox();
    expect(chMainSendBox).not.toBeNull();
    expect(Math.round(chMainSendBox!.width)).toBe(Math.round(sessSendBox!.width));
    expect(Math.round(chMainSendBox!.height)).toBe(Math.round(sessSendBox!.height));
    // Attachment file input and dictation mic control exist on the channel composer.
    await expect(page.getByTestId('channel-composer-file')).toHaveCount(1);
    await expect(page.getByTestId('channel-composer-mic')).toHaveCount(1);

    // Now open its thread sidebar.
    await page.locator('.ch-tlink').first().click();
    await expect(page.getByTestId('channel-side-thread')).toBeVisible();

    const comp = page.getByTestId('channel-thread-composer');
    const input = page.getByTestId('channel-thread-input');
    const model = page.getByTestId('channel-thread-model-btn');
    const send = page.getByTestId('channel-thread-send');

    await expect(comp).toBeVisible();
    await expect(model).toBeVisible({ timeout: 15_000 });
    await expect(send).toBeVisible();

    if (shotDir) {
      await page.screenshot({ path: path.join(shotDir, 'channel-thread-mobile.png') });
    }

    // Same rounded stacked card and circular send button dimensions as session composer.
    const chCompStyle = await comp.evaluate((el) => {
      const s = getComputedStyle(el);
      return { borderRadius: s.borderRadius, flexDirection: s.flexDirection };
    });
    expect(chCompStyle).toEqual(sessCompStyle);

    const chSendBox = await send.boundingBox();
    expect(chSendBox).not.toBeNull();
    expect(Math.round(chSendBox!.width)).toBe(Math.round(sessSendBox!.width));
    expect(Math.round(chSendBox!.height)).toBe(Math.round(sessSendBox!.height));

    // Textarea stays strictly above the model picker and send button, even with a long prompt.
    const longPrompt = Array.from({ length: 10 }, (_, i) => `Line ${i + 1}: checking scrolled reply text never overlaps the action bar.`).join('\n');
    await input.fill(longPrompt);
    const tb = await input.boundingBox();
    const mb = await model.boundingBox();
    const sb = await send.boundingBox();
    expect(tb!.y + tb!.height).toBeLessThanOrEqual(mb!.y + 0.5);
    expect(mb!.x + mb!.width).toBeLessThanOrEqual(sb!.x + 0.5);

    // Send button sits on the right side of the composer card.
    const cb = await comp.boundingBox();
    expect(cb!.x + cb!.width - (sb!.x + sb!.width)).toBeLessThanOrEqual(16);

    // Keyboard open tightens the composer and keeps input + send above the keyboard.
    const full = page.viewportSize()!;
    await input.click();
    const kb = { width: full.width, height: Math.round(full.height * 0.5) };
    await page.setViewportSize(kb);
    await expect(page.locator('html')).toHaveClass(/\bkb\b/);

    for (const loc of [input, send]) {
      const box = await loc.boundingBox();
      expect(box).not.toBeNull();
      expect(box!.y).toBeGreaterThanOrEqual(0);
      expect(box!.y + box!.height).toBeLessThanOrEqual(kb.height + 0.5);
    }

    await input.blur();
    await page.setViewportSize(full);
    await expect(page.locator('html')).not.toHaveClass(/\bkb\b/);
  });

  test('channel and thread composers share layout, attachments, and audio on desktop', async ({ pairedPage: page, server, api }, info) => {
    test.skip(info.project.name !== 'desktop', 'desktop narrow-sidebar and parity checks');
    test.setTimeout(60_000);

    const created = await api('POST', '/api/channels', { name: 'desktop-parity', brief: 'Check desktop composer parity.' });
    expect(created.status).toBe(201);
    const cid = created.json.id;

    const msg = await api('POST', `/api/channels/${encodeURIComponent(cid)}/messages`, { body: '@agent hello from desktop' });
    expect(msg.status).toBe(201);

    await page.goto(`${server.url}/#channel/${encodeURIComponent(cid)}`);
    await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');

    // Channel composer has unified .composer structure, file input, and mic control.
    const chComp = page.getByTestId('channel-composer');
    await expect(chComp).toBeVisible();
    await expect(page.getByTestId('channel-composer-file')).toHaveCount(1);
    await expect(page.getByTestId('channel-composer-mic')).toHaveCount(1);

    // Upload a 1x1 PNG via channel-composer-file and post it; thumbnail renders in channel stream.
    const png = Buffer.from(
      'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC',
      'base64'
    );
    await page.getByTestId('channel-composer-file').setInputFiles({
      name: 'pixel.png',
      mimeType: 'image/png',
      buffer: png,
    });
    await expect(page.getByTestId('channel-composer-chips')).toBeVisible();
    await expect(page.getByTestId('channel-composer-chips')).toContainText('pixel.png');
    await page.getByTestId('channel-composer-input').fill('check this screenshot');
    await page.getByTestId('channel-composer-send').click();
    await expect(page.locator('.ch-stream .thumbs .thumb img')).toHaveCount(1);

    // Open thread sidebar and verify narrow desktop thread composer keeps Send right-aligned.
    await page.locator('.ch-tlink').first().click();
    await expect(page.getByTestId('channel-side-thread')).toBeVisible();
    const tComp = page.getByTestId('channel-thread-composer');
    const tSend = page.getByTestId('channel-thread-send');
    await expect(tComp).toBeVisible();
    await expect(tSend).toBeVisible();
    await expect(page.getByTestId('channel-thread-file')).toHaveCount(1);
    await expect(page.getByTestId('channel-thread-mic')).toHaveCount(1);

    const cb = await tComp.boundingBox();
    const sb = await tSend.boundingBox();
    expect(cb).not.toBeNull();
    expect(sb).not.toBeNull();
    expect(cb!.x + cb!.width - (sb!.x + sb!.width)).toBeLessThanOrEqual(20);

    // When the session reports composer.images=true, the thread attach button is visible
    // and clicking it opens the file chooser and uploads the selected image into chips.
    const sid = msg.json.thread.sessionId;
    await page.route(`**/api/sessions/${encodeURIComponent(sid)}`, async (route) => {
      const resp = await route.fetch();
      const data = await resp.json();
      data.composer = { ...(data.composer || {}), images: true };
      await route.fulfill({ response: resp, json: data });
    });
    await page.locator('.ch-tlink').first().click();
    await page.getByTestId('channel-thread-close').click();
    await page.locator('.ch-tlink').first().click();
    const tAttach = page.getByTestId('channel-thread-attach');
    await expect(tAttach).toBeVisible();
    const [chooser] = await Promise.all([
      page.waitForEvent('filechooser'),
      tAttach.click(),
    ]);
    await chooser.setFiles({ name: 'thread-shot.png', mimeType: 'image/png', buffer: png });
    await expect(page.getByTestId('channel-thread-chips')).toBeVisible();
    await expect(page.getByTestId('channel-thread-chips')).toContainText('thread-shot.png');
  });
});
