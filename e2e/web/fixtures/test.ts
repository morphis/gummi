import { test as base, expect, type BrowserContext, type Page } from '@playwright/test';
import fs from 'node:fs';
import path from 'node:path';
import { collectCoverage, type ScriptCoverage } from './coverage';
import { api, pair, type ApiResponse, GummiServer } from './server';
import { Workspace } from './workspace';

export { expect };
export { GummiServer, Workspace };
export { api, pair, seedFreeform, freePort } from './server';

/**
 * What to put in the workspace before the server starts. An object rather than
 * a bare function because Playwright reads a function passed to test.use()
 * as a fixture implementation, not as the option's value.
 */
export interface Seed {
  run(ws: Workspace): Promise<void>;
}

/** `api` bound to the paired page's cookie and the server's origin. */
export type BoundApi = <T = any>(
  method: string,
  pathname: string,
  body?: unknown,
  opts?: { origin?: string | null; headers?: Record<string, string> },
) => Promise<ApiResponse<T>>;

interface Fixtures {
  _coverage: void;
  /**
   * Option: runs against the fresh workspace BEFORE the server starts, so a
   * test's sessions exist when the workspace first loads:
   *
   *   test.use({ seed: { run: async (ws) => { await ws.seedReady('Add a wave helper'); } } });
   */
  seed: Seed | null;
  /** Option: extra environment for every gummi process (agent pacing etc.). */
  workspaceEnv: NodeJS.ProcessEnv;
  /** Option: extra `gummi web` flags. */
  serverArgs: string[];
  /** Option: the name pairedPage pairs as. */
  person: string;

  /** A fresh, seeded workspace; removed after the test. */
  workspace: Workspace;
  /** `gummi web` on a free loopback port for that workspace; stopped after. */
  server: GummiServer;
  /** A page whose context is paired (cookie set) and has the workspace open. */
  pairedPage: Page;
  /** JSON API calls as the paired page's device, same-origin by default. */
  api: BoundApi;
}

export const test = base.extend<Fixtures>({
  seed: [null, { option: true }],
  workspaceEnv: [{}, { option: true }],
  serverArgs: [[], { option: true }],
  person: ['Tester', { option: true }],

  // GUMMI_E2E_COVERAGE=<dir> records which bytes of the page's own
  // scripts ran, for scripts/web-cover.mjs to read back. It follows every
  // page the test opens — the built-in one and those of contexts the test
  // makes itself — and starts before anything on the page loads.
  _coverage: [
    async ({ context, browser }, use, testInfo) => {
      const dir = process.env.GUMMI_E2E_COVERAGE;
      if (!dir) return use();
      // A page's coverage cannot be read once it is closed, and specs do
      // close pages and contexts, so each one is read out just before.
      const results: Array<Promise<ScriptCoverage[]>> = [];
      const pageReads: Array<() => void> = [];
      const follow = (c: BrowserContext) => {
        c.on('page', (p) => {
          const ready = collectCoverage(p);
          let read: Promise<ScriptCoverage[]> | null = null;
          const take = () => {
            if (!read) {
              read = ready.then((stop) => stop()).catch(() => []);
              results.push(read);
            }
            return read;
          };
          pageReads.push(() => void take());
          const close = p.close.bind(p);
          p.close = async (o) => {
            await take();
            return close(o);
          };
        });
        const close = c.close.bind(c);
        c.close = async (o) => {
          for (const take of pageReads) take();
          await Promise.all(results);
          return close(o);
        };
      };
      follow(context);
      const made = browser.newContext.bind(browser);
      browser.newContext = async (o) => {
        const c = await made(o);
        follow(c);
        return c;
      };
      await use();
      browser.newContext = made;
      for (const take of pageReads) take();
      const all = (await Promise.all(results)).flat();
      fs.mkdirSync(dir, { recursive: true });
      fs.writeFileSync(path.join(dir, `${testInfo.project.name}-${testInfo.testId}.json`), JSON.stringify(all));
    },
    { auto: true },
  ],

  workspace: async ({ seed, workspaceEnv }, use, testInfo) => {
    const ws = await Workspace.create({ env: workspaceEnv, name: testInfo.project.name });
    if (seed) await seed.run(ws);
    // the seeding workspace holds the workspace's instance lock: the test's server
    // takes it next
    await ws.closeSeeder();
    await use(ws);
    if (testInfo.status !== testInfo.expectedStatus) {
      for (const name of ['agent.log']) {
        const p = `${ws.logs}/${name}`;
        if (fs.existsSync(p)) await testInfo.attach(name, { path: p, contentType: 'text/plain' });
      }
    }
    await ws.dispose();
  },

  server: async ({ workspace, serverArgs }, use, testInfo) => {
    const server = await GummiServer.start(workspace, { args: serverArgs });
    await use(server);
    await server.stop();
    if (testInfo.status !== testInfo.expectedStatus && fs.existsSync(server.logFile)) {
      await testInfo.attach('server.log', { path: server.logFile, contentType: 'text/plain' });
    }
  },

  pairedPage: async ({ page, server, person }, use) => {
    await pair(page, server, person);
    // a phone's pinned decision shows its first answer and folds the rest
    // behind "More": the specs press answers by name, so the list is opened
    // for them wherever it is folded (a spec about the fold itself takes
    // this off with removeLocatorHandler)
    await page.addLocatorHandler(page.getByTestId('decision-all'), async (more) => { await more.click(); });
    await use(page);
  },

  api: async ({ pairedPage, server }, use) => {
    const request = pairedPage.context().request;
    await use((method, pathname, body, opts) => api(request, server, method, pathname, body, opts));
  },
});

// ref is a session as the page names it: its number alone ("#178"). The page
// keeps the session's id on the head's session-id element, as data-id.
export function ref(id: string): string {
  const m = /^(?:FD|BG|RS|GL|FF)-0*(\d+)$/.exec(id);
  return m ? `#${m[1]}` : id;
}

/**
 * Open session `id` the way a person would on a phone: a phone's workspace opens
 * on its sessions list (and comes back to it on reload), so the session is
 * tapped there. Anywhere wider the workspace already shows the session it
 * picked, and this does nothing.
 */
export async function showSession(page: Page, id: string): Promise<void> {
  if ((page.viewportSize()?.width ?? 1440) > 760) return;
  // the workspace is up once it is live; a deep link has already opened the
  // session by then, and the sessions list is only showing when it has not
  await expect(page.getByTestId('conn')).toHaveAttribute('data-state', 'live');
  if ((await page.getByTestId('app').getAttribute('data-view')) === 'sessions') await page.getByTestId(`rail-row-${id}`).click();
  await expect(page.getByTestId('session-id')).toHaveAttribute('data-id', id);
}

// showTerminal opens the terminal beside the thread from the session's head
// (the page has no other tabs). The Terminal button opens it and the panel's
// close button puts it away, so this presses only when it is not showing.
export async function showTerminal(page: Page): Promise<void> {
  if (!(await page.getByTestId('panel').isVisible())) await page.getByTestId('session-terminal').click();
  await expect(page.getByTestId('panel')).toBeVisible();
}
