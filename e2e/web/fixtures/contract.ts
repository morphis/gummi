import type { Page, Route } from '@playwright/test';

/**
 * Contract-shaped answers (internal/webapi) for the routes a session page reads,
 * so the page's drawing can be tested before — and independently of — the
 * server filling each route. `mockSession(page, id)` answers thread, live,
 * stats and answer for one session and pins an agent's question on its head
 * (the real head is fetched and extended). Returns a handle to steer the
 * next answer's outcome. `mockRetired(page)` adds one row of a retired kind
 * (a feature left in an old database) to the workspace and answers its
 * session page.
 */
export interface MockHandle {
  answers: any[];
  nextAnswer: { status: number; body: any } | null;
}

const t0 = '2026-09-27T09:12:00Z';
const at = (m: number) => new Date(Date.parse(t0) + m * 60_000).toISOString();

export const decision = {
  ref: 'ask-7',
  kind: 'ask',
  word: 'question',
  question: 'The adopted branch is deleted by `clean`. Keep it, or let it go?',
  against: { token: 'ask-7@a41c9e2', label: 'the agent’s question' },
  options: [
    { id: '0', label: 'Keep the adopted branch', detail: 'clean skips it', words: false },
    { id: '1', label: 'Let clean delete it', words: false },
    { id: 'chat', label: 'Chat about this', words: true, chat: true },
  ],
};

export function thread() {
  return {
    lastSeq: 40,
    items: [
      { key: 'm1', seq: 3, t: 'message', time: at(1), author: 'agent', text: 'The repro holds: a session whose `DocPath` is empty reaches **RemoveAll** on the workspace.\n\n- refuse an empty path in `domain`\n- let callers skip the remove\n\nSee [the design](https://example.com/design) and <script>alert(1)</script>.' },
      { key: 'a1', seq: 4, t: 'activity', time: at(2), items: [
        { t: 'tools', tools: [{ tool: 'read', label: 'internal/domain/delete.go', status: 'ok', ms: 12 }, { tool: 'grep', label: 'RemoveAll(', status: 'ok', ms: 40 }, { tool: 'run', label: 'go test ./internal/domain', status: 'fail', ms: 2100, output: '--- FAIL: TestCleanKeepsAdopted (0.21s)' }] },
        { t: 'message', author: 'thinking', text: 'The test fails before the fix, as it should.' },
      ] },
      { key: 'y1', seq: 21, t: 'you', time: at(22), by: 'Tester', via: 'steered', text: 'Keep the adopted branch alive in `clean`.' },
      { key: 'n1', seq: 22, t: 'note', time: at(25), text: 'Paused by Tester' },
      { key: 'm2', seq: 30, t: 'message', time: at(30), author: 'agent', text: 'Added `ErrNoDocument` and a regression test.' },
    ],
  };
}

// retired is a row of a retired kind as the workspace lists it: shown,
// never run, whatever stage it was left at.
export const retired = {
  id: 'FD-001', kind: 'feature', type: 'Feature', title: 'Add a retired helper', status: 'retired', spend: 11, envelope: 40,
};

// retiredThread is a retired row's history as it folds now: plain
// messages, tool calls (its old check runs among them) and one-line notes.
export function retiredThread() {
  return {
    lastSeq: 9,
    items: [
      { key: 'r1', seq: 1, t: 'message', time: at(0), author: 'agent', text: 'Planned the helper.' },
      { key: 'r2', seq: 2, t: 'note', time: at(5), text: 'Answered “Which way?” — Left · Yuki' },
      { key: 'r3', seq: 3, t: 'activity', time: at(10), items: [
        { t: 'tools', tools: [{ tool: 'run', label: 'go build ./...', status: 'ok', ms: 4100 }, { tool: 'run', label: 'go test ./...', status: 'fail', ms: 1900, output: '--- FAIL: TestWave' }] },
      ] },
      { key: 'r4', seq: 4, t: 'note', time: at(12), text: 'Parked' },
    ],
  };
}

export const stats = {
  id: 'FD-001', title: 'Add a wave helper', kind: 'feature',
  money: {
    credits: 11.0, estimated: 0.4, elsewhere: 0,
    byModel: [{ name: 'e2e-implementer', credits: 6.5 }, { name: 'e2e-architect', credits: 3.6 }, { name: 'e2e-reviewer', credits: 0.9 }],
  },
  clock: { agentMs: 1_500_000, onYouMs: 2_460_000, idleMs: 0, elapsedMs: 4_000_000 },
  hands: {
    turns: 9, toolCalls: 12, toolFails: 1,
    tools: [
      { name: 'read', calls: 6, totalMs: 480 },
      { name: 'run', calls: 6, fails: 1, detail: 'go test ./internal/tiny', totalMs: 4_900 },
    ],
    skills: [{ name: 'skill', calls: 1, detail: 'gummi-go-verify' }],
    subagents: [{ name: 'task', calls: 1, detail: 'find the fold' }],
    checks: [
      { name: 'build', runs: 2, fails: 0 },
      { name: 'clean', runs: 1, fails: 1, excused: true },
    ],
  },
  judgment: {
    asks: { total: 1, byYou: 0, byMachine: 1 },
    parks: [{ reason: 'verify failed', detail: '1 of 3 checks failed', at: at(42) }],
  },
  envelope: { credits: 40, left: 29.0 },
  passes: [
    { model: 'e2e-architect', started: at(0), ended: at(11), turns: 3, tools: 4, toolFails: 0, credits: 3.6, tokens: { input: 48_000, cached: 31_000, output: 2_100 }, contextPeak: 41_000, contextLimit: 200_000 },
    { model: 'e2e-reviewer', started: at(11), ended: at(14), turns: 1, tools: 0, toolFails: 0, credits: 0.9 },
    { model: 'e2e-implementer', started: at(20), ended: at(34), turns: 4, tools: 6, toolFails: 1, credits: 3.1, tokens: { input: 9_000, cached: 1_000, output: 500 } },
    { model: 'e2e-implementer', started: at(35), ended: at(39), turns: 1, tools: 2, toolFails: 0, credits: 3.4 },
  ],
};

// A session's stats (the session is freeform): spend against its envelope
// and the model table. Sessions have no passes, so there is no hands or
// judgment to carry.
export const sessionStats = {
  id: 'FF-001', title: 'Poke at the rounding', kind: 'freeform',
  money: {
    credits: 3.2, estimated: 0, elsewhere: 0,
    byModel: [{ name: 'e2e-implementer', credits: 3.2 }],
    tokens: { input: 182_000, cached: 0, output: 9_000 },
  },
  clock: { agentMs: 90_000, onYouMs: 0, idleMs: 0, elapsedMs: 120_000 },
  envelope: { credits: 500, left: 496.8 },
  passes: [],
};

export async function mockSession(page: Page, id: string, opts: { kind?: string; decision?: any; patch?: (session: any) => void } = {}): Promise<MockHandle> {
  const m: MockHandle = { answers: [], nextAnswer: null };
  // A request the page gave up on (a reload, or a session change the workspace
  // pushed while the session's own fetch was in flight) is already settled by
  // the time its handler answers; answering it again is not the test's
  // failure, so a settled route is let go.
  const json = async (route: Route, body: any, status = 200) => {
    try {
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    } catch (err) {
      if (!/already handled|Target .*closed|has been closed/.test(String(err))) throw err;
    }
  };
  const base = `**/api/sessions/${id}`;
  await page.route(base, async (route) => {
    let session: any;
    try {
      session = await (await route.fetch()).json();
    } catch (err) {
      if (/already handled|Target .*closed|has been closed|Request context disposed/.test(String(err))) return;
      throw err;
    }
    if (opts.kind) session.kind = opts.kind;
    session.decision = opts.decision ?? decision;
    session.decisionsMore = 0;
    session.composer = { says: 'answers the pinned decision', route: 'answer' };
    opts.patch?.(session);
    await json(route, session);
  });
  await page.route(`${base}/thread*`, (r) => json(r, thread()));
  await page.route(`${base}/live`, (r) => json(r, { busy: true, verb: 'reading the failure' }));
  await page.route(`${base}/stats`, (r) => json(r, stats));
  await page.route(`${base}/answer`, async (r) => {
    m.answers.push(r.request().postDataJSON());
    const next = m.nextAnswer;
    if (next) await json(r, next.body, next.status);
    else await r.fallback();
  });
  return m;
}

// mockRetired adds the retired row to every workspace read and answers its
// session page: its head (no model, no actions, nothing pinned), its thread
// and a quiet live block.
export async function mockRetired(page: Page): Promise<void> {
  const json = async (route: Route, body: any, status = 200) => {
    try {
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    } catch (err) {
      if (!/already handled|Target .*closed|has been closed/.test(String(err))) throw err;
    }
  };
  await page.route(/\/api\/workspace(\?.*)?$/, async (route) => {
    let ws: any;
    try {
      ws = await (await route.fetch()).json();
    } catch (err) {
      if (/already handled|Target .*closed|has been closed|Request context disposed/.test(String(err))) return;
      throw err;
    }
    ws.rows = [...(ws.rows || []).filter((r: any) => r.id !== retired.id), retired];
    await json(route, ws);
  });
  const base = `**/api/sessions/${retired.id}`;
  await page.route(`${base}/**`, (r) => json(r, { error: 'not found' }, 404));
  await page.route(base, (r) => json(r, { ...retired, decisionsMore: 0, actions: [], composer: { says: 'asks a read-only question beside it', route: 'consult' } }));
  await page.route(`${base}/thread*`, (r) => json(r, retiredThread()));
  await page.route(`${base}/live`, (r) => json(r, { busy: false }));
}
