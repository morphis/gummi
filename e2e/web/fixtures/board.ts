import { expect, type APIRequestContext } from '@playwright/test';
import { api, seedFreeform, type GummiServer } from './server';
import type { Workspace } from './workspace';

/**
 * A board with one card in every state a person meets, for the specs that
 * look at the whole page (visual QA, accessibility, the keyboard walk).
 * `seedBoard` runs before the server starts, on the workspace's seeding
 * board; `seedLive` after, through the test server's API (what needs the
 * live board).
 */
export interface Board {
  // a session whose work is committed on its branch
  ready: string;
  // another
  commented: string;
  ask: string;
  closed: string;
  sessions: string[];
  // filled by seedLive
  freeform?: string;
  running?: string;
}

export async function seedBoard(ws: Workspace): Promise<Board> {
  const ready = await ws.seedReady('Add a wave helper');
  const commented = await ws.seedReady('Add a shout helper');
  const ask = (await ws.seedAsk('Pick where the greeting lives')).id;
  const closed = await ws.seedClosed('Add a farewell helper');
  const sessions = await ws.seedSessions(['Add a shrug helper', 'Add a nod helper']);
  return { ready, commented, ask, closed, sessions };
}

/** The half that needs the running board: a session and a running one. */
export async function seedLive(request: APIRequestContext, server: GummiServer, b: Board, opts: { running?: boolean } = {}): Promise<Board> {
  const call = (method: string, path: string, body?: unknown) => api(request, server, method, path, body);
  b.freeform = await seedFreeform(request, server, 'Tidy the README');

  if (opts.running !== false) {
    // a session whose turn streams slowly (the workspace sets GUMMI_E2E_SLOW_SECONDS)
    const id = await seedFreeform(request, server, '[slow] Add a lazy helper');
    await expect.poll(async () => (await call('GET', `/api/cards/${id}`)).json.status).toBe('running');
    b.running = id;
  }
  return b;
}
