import { defineConfig, devices } from '@playwright/test';
import * as path from 'node:path';

// The parity check (parity/): the real page, seeded to resemble the approved
// mockup, asserted to have what is drawn and nothing removed, and
// photographed beside the mockup. Run it with scripts/web-parity.sh; it needs
// the mockup (GUMMI_PARITY_MOCKUP) and is not part of the e2e suite.
export default defineConfig({
  globalSetup: './fixtures/global-setup.ts',
  testDir: './parity',
  testMatch: '*.parity.ts',
  timeout: 300_000,
  expect: { timeout: 15_000 },
  workers: 1,
  reporter: [['line']],
  outputDir: 'test-results-parity',
  use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 }, headless: true },
});
