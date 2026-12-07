import { expect, test } from '../fixtures/test';
import { shot } from '../fixtures/shots';

// A phone's keyboard takes about half the screen. While a line is being
// written the page keeps what matters above it — the conversation, the
// pinned decision's question and the composer with its Send — and moves
// the nav and the top bar out of the way. A headless browser has no
// keyboard, so the test does what one does to the page: the composer
// takes focus and the visible viewport shrinks.
test.describe('typing on a phone', () => {
  let id: string;
  test.use({ seed: { run: async (ws) => { id = (await ws.seedAsk('Add a wave helper')).id; } } });

  test('the composer and Send stay on screen above the keyboard', async ({ pairedPage: page, server }, info) => {
    test.skip(info.project.name !== 'phone', 'the typing layout is the phone’s');
    await page.goto(`${server.url}/#${id}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
    await expect(page.getByTestId('decision')).toBeVisible();
    const full = page.viewportSize()!;

    await page.getByTestId('composer-input').click();
    await page.getByTestId('composer-input').fill('What is the plan for the tests?');
    // the keyboard arrives
    const kb = { width: full.width, height: Math.round(full.height * 0.5) };
    await page.setViewportSize(kb);
    await expect(page.locator('html')).toHaveClass(/\bkb\b/);
    await expect(page.getByTestId('topbar')).toBeHidden();
    // the head keeps its title; its second line gives way
    await expect(page.getByTestId('session-status')).toBeHidden();

    // everything the person needs is inside what the keyboard leaves
    for (const tid of ['composer-input', 'composer-send', 'decision-question', 'session-title']) {
      const box = await page.getByTestId(tid).boundingBox();
      expect(box, `${tid} is on screen`).not.toBeNull();
      expect(box!.y, `${tid} starts on screen`).toBeGreaterThanOrEqual(0);
      expect(box!.y + box!.height, `${tid} ends above the keyboard`).toBeLessThanOrEqual(kb.height + 0.5);
    }
    // and the conversation still has room to be read
    const th = await page.getByTestId('thread').boundingBox();
    expect(th!.height).toBeGreaterThan(80);
    // nothing scrolls the page itself sideways or down
    expect(await page.evaluate(() => [document.scrollingElement!.scrollTop, document.scrollingElement!.scrollLeft])).toEqual([0, 0]);
    await shot(page, info, 'typing-keyboard');

    // the keyboard goes away: the head's second line is back (a session's
    // screen has no top bar of its own; the sessions list keeps it)
    await page.getByTestId('composer-input').blur();
    await page.setViewportSize(full);
    await expect(page.locator('html')).not.toHaveClass(/\bkb\b/);
    await expect(page.getByTestId('session-status')).toBeVisible();
    await expect(page.getByTestId('topbar')).toBeHidden();
  });

  test('long prompts scroll cleanly above the model selector without overlap', async ({ pairedPage: page, server }, info) => {
    test.skip(info.project.name !== 'phone', 'the stacked mobile composer is the phone’s');
    await page.goto(`${server.url}/#${id}`);
    await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);

    const input = page.getByTestId('composer-input');
    const model = page.getByTestId('model-picker-btn');
    const send = page.getByTestId('composer-send');
    await expect(model).toBeVisible();

    const assertNoOverlap = async (label: string) => {
      const tb = await input.boundingBox();
      const mb = await model.boundingBox();
      const sb = await send.boundingBox();
      expect(tb, `${label}: textarea box`).not.toBeNull();
      expect(mb, `${label}: model box`).not.toBeNull();
      expect(sb, `${label}: send box`).not.toBeNull();
      // textarea stays strictly above the model selector and send bar
      expect(tb!.y + tb!.height, `${label}: textarea ends above model selector`).toBeLessThanOrEqual(mb!.y + 0.5);
      expect(mb!.x + mb!.width, `${label}: model selector stays left of send`).toBeLessThanOrEqual(sb!.x + 0.5);
    };

    // short prompt: no premature 2px border-box overflow
    await input.fill('Fix the header layout bug');
    const shortOverflow = await input.evaluate((el: HTMLTextAreaElement) => el.scrollHeight - el.clientHeight);
    expect(shortOverflow).toBeLessThanOrEqual(1);
    await assertNoOverlap('short');

    // long scrolling prompt: overflows internally while staying strictly above the bar
    const longPrompt = Array.from({ length: 10 }, (_, i) => `Line ${i + 1}: checking that scrolled prompt text and scrollbars never overlap the model picker.`).join('\n');
    await input.fill(longPrompt);
    const longOverflow = await input.evaluate((el: HTMLTextAreaElement) => {
      el.scrollTop = 32;
      return el.scrollHeight - el.clientHeight;
    });
    expect(longOverflow).toBeGreaterThan(20);
    await assertNoOverlap('long');
    await shot(page, info, 'mobile-composer-long');
  });
});
