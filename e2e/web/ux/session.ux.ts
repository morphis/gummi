import { expect, test } from '../fixtures/test';
import { Tour } from './tour';
import { sessionAction, live, send, settle, toTab, toThread } from './nav';

// The session loop on a fresh workspace: start a session, talk to it, read
// what it remembers and what it cost, and close it. The core loop gummi
// exists for, from a person who has never used it before.

test('a session from nothing to closed', async ({ pairedPage: page, server }, info) => {
  test.setTimeout(240_000);
  await page.goto(server.url);
  const t = new Tour(page, info, 'session', 'First use: start a session, talk to it, read its memory and cost, and close it');

  await live(t);
  await t.shot('empty-workspace', 'A workspace with nothing on it: is it clear what gummi is and how to start?');

  await t.click('start a new session', page.getByTestId('rail-new-session'));
  await t.wait('the draft opens', () => expect(page.getByTestId('draft-hero')).toBeVisible());
  await t.shot('new-draft', 'A new session before its first message: is it clear you just type what you want done?');
  await t.fill('say what to do', page.getByTestId('composer-input'), 'Add a farewell helper\n\nGreet has no goodbye. Add Farewell(name) beside it.');
  await t.act('send it', () => page.getByTestId('composer-input').press('Enter'));
  await t.wait('the session opens', () => expect(page.getByTestId('session-id')).toHaveAttribute('data-id', /^FF-/, { timeout: 20_000 }));
  await toThread(t);
  await t.shot('first-turn', 'The session just started: is it clear the agent is working, and on what?');
  await t.wait('the first turn ends', () => expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 45_000 }));
  await settle(t);
  await t.shot('first-reply', 'The first reply: what changed, and what can you do next?');

  await send(t, 'Also mention it in the README.');
  await t.shot('second-reply', 'A second exchange: is the thread easy to follow?');

  // what the session keeps and what it cost
  await toTab(t, 'memory');
  await t.shot('memory', 'The session’s memory: is it clear what it will remember next time?');
  await toTab(t, 'stats');
  await t.shot('cost', 'What the session cost: is the spend against its budget clear?');

  await toThread(t);
  await t.wait('any turn ends', () => expect(page.getByTestId('composer-says')).not.toContainText('stop this turn', { timeout: 45_000 }));
  await t.shot('before-close', 'Done with it: how does the person close the session?');
  await sessionAction(t, 'close', 'action-btn-close');
  await t.shot('close-dialog', 'Closing: what is asked, and is it clear what happens to the work?');
  await t.maybe('confirm the close', () => page.getByTestId('action-confirm').click({ timeout: 5_000 }));
  await t.shot('after-close', 'After closing: is the outcome clear?');
  t.finish();
});
