// How the UI kit (internal/uikit kit.js, read as its source) finds the muster
// it was loaded from — MusterKit.origin, which the chat and the PDF reader
// call — run against a stub window and document.
//
//   - From document.currentScript's src when there is one.
//   - When document.currentScript is null (the kit run from a module or a
//     handler), from the page's <script src=".../ui-kit/v1/kit.js">.
//   - With neither, the origin is '' and pdf() refuses with a reason: the kit
//     never guesses this page's own origin.
//
//   node --test e2e/uikit-origin.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const src = fs.readFileSync(path.join(here, '..', 'internal', 'uikit', 'kit.js'), 'utf8').replace('__MU_SPRITE__', '""');

function load({ current, tags }) {
  const document = {
    readyState: 'loading', currentScript: current,
    addEventListener() {},
    querySelectorAll: (sel) => (sel.includes('/ui-kit/v1/kit.js') ? tags : []),
    querySelector: () => null,
  };
  const window = { document };
  const ctx = vm.createContext({ window, document, location: { href: 'https://app.example.org/page' }, URL, Promise, Object, Error, console });
  vm.runInContext(src, ctx);
  return window.MusterKit;
}

test('the kit is told its muster by its own script tag', () => {
  const kit = load({ current: { src: 'https://muster.example.net/ui-kit/v1/kit.js' }, tags: [] });
  assert.equal(kit.origin, 'https://muster.example.net', 'CONTROL: from document.currentScript');
});

test('without document.currentScript it reads the kit\'s script element', () => {
  const kit = load({ current: null, tags: [{ src: 'https://other.example.com/x.js' }, { src: 'https://muster.example.net/ui-kit/v1/kit.js' }] });
  assert.equal(kit.origin, 'https://muster.example.net');
});

test('with neither it fails visibly rather than guessing', async () => {
  const kit = load({ current: null, tags: [] });
  assert.equal(kit.origin, '');
  await assert.rejects(kit.pdf(), /cannot find its server/);
});
