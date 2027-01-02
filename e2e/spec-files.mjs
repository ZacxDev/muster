// spec is what a spec file is: under e2e/<dir>/, its name ending in <suffix>.
//
// 🔴 IT IS HERE AND NOT IN legs.json. It decides what "every spec ran" means, so
// the Lander asks the owner about a change to it (docs/lander.md, "Changes to
// the checks themselves"). legs.json changes with nearly every new spec, and
// while it held these two values a change to it could narrow the suite and still
// be judged complete (measured: 51 of 204 files, exit 0).
//
// Nothing else belongs here: playwright.config.ts imports it, and Playwright
// loads what its config imports as CommonJS, where legs.mjs (import.meta) does
// not load.
export const spec = { dir: 'tests', suffix: '.spec.ts' };
