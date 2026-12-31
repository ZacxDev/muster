// 🔴 With this set, a missing database FAILS the run instead of skipping it. A
// skip is invisible in a pass/fail verdict; CI sets it, and the verdict step
// also caps the skip count (e2e/verdict.mjs).
//
// In a file of its own because it decides what a run is worth, so the Lander
// asks the owner about a change to it (docs/lander.md, "Changes to the checks
// themselves"). env.ts, where it was, changes with nearly every new spec.
export const requireFull = process.env.MUSTER_E2E_REQUIRE_FULL === '1';
