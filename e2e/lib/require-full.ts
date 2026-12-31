// With this set, a missing database fails the run (global-setup.ts). Without it
// every spec is skipped. CI sets it, and its verdict step also caps the skips
// (e2e/verdict.mjs), so there a run without a database cannot pass either way.
//
// In a file of its own because it decides what a run is worth: the Lander tells
// the reviewers that a change to it touches a check (docs/lander.md, "Changes to
// the checks themselves"). It is watched, not core, so the owner is not asked.
export const requireFull = process.env.MUSTER_E2E_REQUIRE_FULL === '1';
