import type { Page, Route } from '@playwright/test';

/**
 * Contract-shaped answers (internal/webapi) for the routes a session page reads,
 * so the page's drawing can be tested before — and independently of — the
 * server filling each route. `mockSession(page, id)` answers thread, live,
 * stats and answer for one session and pins a verify-failed decision on its
 * head (the real head is fetched and extended). Returns a handle to steer
 * the next answer's outcome.
 */
export interface MockHandle {
  answers: any[];
  nextAnswer: { status: number; body: any } | null;
}

const t0 = '2026-09-27T09:12:00Z';
const at = (m: number) => new Date(Date.parse(t0) + m * 60_000).toISOString();

export const decision = {
  ref: 'dec-7',
  kind: 'verify',
  question: 'Verify failed on 1 of 3 checks. How should this session continue?',
  against: { token: 'dec-7@a41c9e2', label: 'verify at 10:03 · branch a41c9e2' },
  options: [
    { id: 'sendback', label: 'Send back to implement with the failure', detail: 'implementer', words: false },
    { id: 'note', label: 'Send back to implement with your note', words: true, relabel: 'Send back to implement with this note' },
    { id: 'excuse', label: 'Excuse the failing check', detail: 'needs a reason', words: true, relabel: 'Excuse the check for this reason' },
    { id: 'park', label: 'Park the session', detail: 'keeps the branch', words: false },
  ],
};

export function thread() {
  return {
    lastSeq: 40,
    items: [
      { key: 's1', seq: 12, t: 'stage', time: at(0), stage: 'plan', role: 'architect', model: 'e2e-architect', verdict: 'approved', credits: 4.5 },
      { key: 'm1', seq: 3, t: 'message', time: at(1), stage: 'plan', role: 'architect', model: 'e2e-architect', text: 'The repro holds: a session whose `DocPath` is empty reaches **RemoveAll** on the workspace.\n\n- refuse an empty path in `domain`\n- let callers skip the remove\n\nSee [the design](https://example.com/design) and <script>alert(1)</script>.' },
      { key: 't1', seq: 4, t: 'tools', time: at(2), stage: 'plan', tools: [{ tool: 'read', label: 'internal/domain/delete.go', status: 'ok', ms: 12 }, { tool: 'grep', label: 'RemoveAll(', status: 'ok', ms: 40 }, { tool: 'run', label: 'go test ./internal/domain', status: 'fail', ms: 2100 }] },
      { key: 'r1', seq: 5, t: 'receipt', time: at(19), stage: 'plan', receipt: { ok: true, text: 'Design approved', by: 'Yuki' } },
      { key: 's2', seq: 20, t: 'stage', time: at(20), stage: 'implement', role: 'implementer', model: 'e2e-implementer', verdict: 'done', credits: 3.1 },
      { key: 'y1', seq: 21, t: 'you', time: at(22), stage: 'implement', by: 'Tester', via: 'steered', text: 'Keep the adopted branch alive in `clean`.' },
      { key: 'm2', seq: 22, t: 'message', time: at(30), stage: 'implement', role: 'implementer', model: 'e2e-implementer', text: 'Added `ErrNoDocument` and a regression test.' },
      { key: 's3', seq: 30, t: 'stage', time: at(40), stage: 'verify', role: 'verify' },
      { key: 'v1', seq: 31, t: 'verify', time: at(41), stage: 'verify', checks: [
        { name: 'build', cmd: 'go build ./...', ok: true, ms: 4100 },
        { name: 'repro', cmd: 'go test ./cmd/gummi -run BG104', ok: true, ms: 2800 },
        { name: 'clean', cmd: 'go test ./cmd/gummi -run TestCleanKeepsAdopted', ok: false, ms: 1900, output: '--- FAIL: TestCleanKeepsAdopted (0.21s)\n    clean_test.go:142: adopted branch was deleted' },
      ] },
      { key: 'd1', seq: 40, t: 'decision', time: at(42), stage: 'verify', decision: { kind: 'verify', question: decision.question } },
    ],
  };
}

export const stats = {
  id: 'FD-001', title: 'Add a wave helper', kind: 'feature', stage: 'verify',
  money: {
    credits: 11.0, estimated: 0.4, firstPass: 7.6, rework: 3.4, corrected: 3.4, reproved: 0, elsewhere: 0,
    byStage: [{ name: 'plan', credits: 4.5 }, { name: 'implement', credits: 6.5 }],
    byRole: [{ name: 'architect', credits: 4.5 }, { name: 'implementer', credits: 6.5 }],
    byModel: [{ name: 'e2e-implementer', credits: 6.5 }, { name: 'e2e-architect', credits: 3.6 }, { name: 'e2e-reviewer', credits: 0.9 }],
  },
  clock: { agentMs: 1_500_000, onYouMs: 2_460_000, idleMs: 0, elapsedMs: 4_000_000, toFirstGateMs: 600_000, toVerifiedMs: 3_600_000 },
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
    gates: { total: 2, byYou: 1, byMachine: 1 },
    asks: { total: 1, byYou: 0, byMachine: 1 },
    parks: [{ reason: 'verify failed', detail: '1 of 3 checks failed', at: at(42) }],
  },
  envelope: { credits: 40, left: 29.0 },
  passes: [
    { stage: 'plan', role: 'architect', model: 'e2e-architect', started: at(0), ended: at(11), turns: 3, tools: 4, toolFails: 0, credits: 3.6, tokens: { input: 48_000, cached: 31_000, output: 2_100 }, contextPeak: 41_000, contextLimit: 200_000 },
    { stage: 'plan', role: 'reviewer', flavor: 'critique', model: 'e2e-reviewer', started: at(11), ended: at(14), turns: 1, tools: 0, toolFails: 0, credits: 0.9 },
    { stage: 'implement', role: 'implementer', model: 'e2e-implementer', started: at(20), ended: at(34), turns: 4, tools: 6, toolFails: 1, credits: 3.1, tokens: { input: 9_000, cached: 1_000, output: 500 } },
    { stage: 'implement', role: 'implementer', model: 'e2e-implementer', started: at(35), ended: at(39), turns: 1, tools: 2, toolFails: 0, credits: 3.4, redo: true, redoReason: 'corrected' },
  ],
};

// A session's stats (the session is freeform, stage open): spend against its
// envelope and the model table, with the stage/role buckets the session
// view draws as bars. Sessions have no passes, so there is no hands or
// judgment to carry.
export const sessionStats = {
  id: 'FF-001', title: 'Poke at the rounding', kind: 'freeform', stage: 'open',
  money: {
    credits: 3.2, estimated: 0, firstPass: 3.2, rework: 0, corrected: 0, reproved: 0, elsewhere: 0,
    byStage: [{ name: 'open', credits: 3.2 }],
    byRole: [{ name: 'session', credits: 3.2 }],
    byModel: [{ name: 'e2e-implementer', credits: 3.2 }],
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
    session.stage = 'verify';
    if (opts.kind) session.kind = opts.kind;
    session.decision = opts.decision ?? decision;
    session.decisionsMore = 0;
    session.composer = { says: 'answers the pinned decision', route: 'answer' };
    opts.patch?.(session);
    await json(route, session);
  });
  await page.route(`${base}/thread*`, (r) => json(r, thread()));
  await page.route(`${base}/live`, (r) => json(r, { busy: true, verb: 'reading the failure', spent: 0.4, streaming: 'Looking at `clean_test.go`…', tool: { tool: 'read', label: 'clean_test.go', status: 'running' } }));
  await page.route(`${base}/stats`, (r) => json(r, stats));
  await page.route(`${base}/answer`, async (r) => {
    m.answers.push(r.request().postDataJSON());
    const next = m.nextAnswer;
    if (next) await json(r, next.body, next.status);
    else await r.fallback();
  });
  return m;
}
