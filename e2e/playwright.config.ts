import { defineConfig, devices } from '@playwright/test';
import fs from 'node:fs';
import path from 'node:path';
import { baseURL } from './lib/env';
import { spec } from './spec-files.mjs';

// One worker, in order: every spec shares one server and one seeded database,
// and several of them write to it (a share creates a task, the badge spec flips
// statuses). Parallel workers would race those writes.
//
// The `capture` project is the manifest-screenshot generator, not a test. It
// runs only when MUSTER_E2E_CAPTURE=1 (`npm run capture`), so a CI run never
// rewrites a committed image.
const capture = process.env.MUSTER_E2E_CAPTURE === '1';
// The `docshots` project regenerates docs/img/*.png (`make screenshots`). Like
// capture, it runs only when asked (MUSTER_E2E_DOCSHOTS=1); CI runs it as a
// check only, its images sent to a temp dir (`make docshots-check`).
const docshots = process.env.MUSTER_E2E_DOCSHOTS === '1';
// The `uiledger` project shoots docs/ui-ledger.md's views and states
// (uiledger/ui-ledger.spec.ts). Its own directory and flag, MUSTER_E2E_UILEDGER=1,
// so `npm run capture` collects only the manifest screenshots, as before it.
const uiledger = process.env.MUSTER_E2E_UILEDGER === '1';

// 🔴 CI RUNS THE SUITE IN LEGS: MUSTER_E2E_LEG=N runs only leg N's spec files
// from legs.json, each leg on its own runner with its own database. Unset, every
// spec runs (make e2e). `verdict.mjs --all` over every leg's report refuses a
// spec that ran in no leg or in two. An unknown or empty leg THROWS rather than
// matching nothing, because a run of zero files is a green run.
const leg = process.env.MUSTER_E2E_LEG ?? '';
const { legs } = JSON.parse(fs.readFileSync(path.join(__dirname, 'legs.json'), 'utf8'));
const esc = (f: string) => f.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
function legMatch(): RegExp | RegExp[] {
  // 🔴 WHAT A SPEC IS COMES FROM spec-files.mjs — the SAME two values
  // `specFiles()` in legs.mjs walks with, so the whole suite and the `--all`
  // seam guard cannot disagree about which files exist. They did once: this was
  // an unanchored /tests\/.*\.spec\.ts/, which also collected a
  // `tests/x.spec.tsx` that no leg ran and `--all` never counted. Anchored at
  // both ends: a file under e2e/<dir>/, at any depth, whose name ends in <suffix>.
  if (!leg) return new RegExp(`^${esc(path.join(__dirname, spec.dir))}/.*${esc(spec.suffix)}$`);
  const files: unknown = legs[leg];
  if (!Array.isArray(files) || files.length === 0) {
    throw new Error(`MUSTER_E2E_LEG=${leg}: no such leg (or an empty one) in e2e/legs.json`);
  }
  // Anchored on the whole relative path, so tests/sw.spec.ts cannot also match
  // a file whose name merely ends in sw.spec.ts.
  return files.map((f: string) => new RegExp(`(^|/)${esc(f)}$`));
}

// 🔴 testMatch IS TESTED AGAINST THE ABSOLUTE PATH, so it is anchored at THIS
// directory. It was an unanchored /docshots\/.*\.spec\.ts/, which in a checkout
// whose own directory name ends in "docshots" (e.g. a worktree called
// muster-wt-docshots) matched every spec under it: `make screenshots` listed
// 977 tests in 111 files instead of the docshots file's own.
const under = (d: string) => new RegExp(`^${esc(path.join(__dirname, d))}/.*\\.spec\\.ts$`);

export default defineConfig({
  testDir: '.',
  globalSetup: './global-setup.ts',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 60_000,
  reporter: [['list'], ['json', { outputFile: 'test-results/results.json' }]],
  use: {
    baseURL,
    trace: 'retain-on-failure',
  },
  projects: docshots
    ? [{ name: 'docshots', testMatch: under('docshots'), use: { ...devices['Desktop Chrome'] } }]
    : uiledger
    ? [{ name: 'uiledger', testMatch: under('uiledger'), use: { ...devices['Desktop Chrome'] } }]
    : capture
    ? [{ name: 'capture', testMatch: under('capture'), use: { ...devices['Desktop Chrome'] } }]
    : [
        {
          name: 'chromium',
          testMatch: legMatch(),
          use: {
            ...devices['Desktop Chrome'],
            // Phone-class viewport by default (Pixel/Galaxy width); specs that
            // need another size set their own.
            viewport: { width: 390, height: 844 },
          },
        },
      ],
});
