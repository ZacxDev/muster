// node --test examples/finance-demo/image.test.mjs
//
// What the page does with an image (image.js), and the committed sample
// image against its generator. Every expectation is a literal.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { inflateSync } from 'node:zlib';
import { imageType, imageFields, readImageWith, IMAGE_BYTES_MAX } from './image.js';
import { receiptPixels } from './samples/make-image.mjs';

test('imageType: the file type first, else the extension; only what readImage takes', () => {
  assert.equal(imageType('a.bin', 'image/webp'), 'image/webp');
  assert.equal(imageType('scan.JPG', ''), 'image/jpeg');
  assert.equal(imageType('receipt-image.png', 'application/octet-stream'), 'image/png');
  assert.equal(imageType('x.gif', ''), 'image/gif');
  assert.equal(imageType('x.tiff', 'image/tiff'), '');
  assert.equal(imageType('x.pdf', 'application/pdf'), '');
  assert.equal(IMAGE_BYTES_MAX, 4194304);
});

test('imageFields: a full answer becomes a receipt read by AI', () => {
  assert.deepEqual(imageFields({ vendor: 'Pebble & Fern Cafe', date: '2026-04-12', total: '23.40', currency: 'EUR', model: 'vision/model-a' }), {
    kind: 'receipt', source: 'ai', model: 'vision/model-a',
    fields: { vendor: 'Pebble & Fern Cafe', date: '2026-04-12', total: '23.40', currency: 'EUR' },
  });
});

test('imageFields: each field kept only in the page\'s shape, else blank', () => {
  assert.deepEqual(imageFields({ vendor: '  Quill   Stationers \n', date: '2026-02-30', total: '7', currency: 'gbp', model: '' }), {
    kind: 'receipt', source: 'ai', model: '',
    fields: { vendor: 'Quill Stationers', date: '', total: '7.00', currency: 'GBP' },
  });
  assert.deepEqual(imageFields({ vendor: 'x'.repeat(200), date: '12/04/2026', total: '1,240.00', currency: 'EURO' }).fields,
    { vendor: 'x'.repeat(120), date: '', total: '', currency: '' });
  assert.equal(imageFields({ total: 18.5 }).fields.total, '18.50');
});

test('imageFields: no total means kind other; an empty answer is all blank', () => {
  assert.deepEqual(imageFields({ vendor: 'Quill Stationers', date: '2026-01-05', total: '', currency: 'USD', model: 'm' }).kind, 'other');
  assert.deepEqual(imageFields({}), {
    kind: 'other', source: 'ai', model: '', fields: { vendor: '', date: '', total: '', currency: '' },
  });
  assert.deepEqual(imageFields(null).fields, { vendor: '', date: '', total: '', currency: '' });
});

test('readImageWith: asks the chat while it has not settled, or is ready', async () => {
  const calls = [];
  const chat = { readImage: async blob => { calls.push(blob); return { vendor: 'V', model: 'm' }; } };
  assert.deepEqual(await readImageWith(chat, null, 'blob-1'), { vendor: 'V', model: 'm' });
  assert.deepEqual(await readImageWith(chat, { state: 'ready', message: '' }, 'blob-2'), { vendor: 'V', model: 'm' });
  assert.deepEqual(calls, ['blob-1', 'blob-2']);
});

test('readImageWith: a chat settled in another state refuses at once, with its message', async () => {
  let called = 0;
  const chat = { readImage: async () => { called++; return {}; } };
  await assert.rejects(readImageWith(chat, { state: 'not_set_up', message: "Chat isn't set up on this server" }, 'b'),
    { message: "Chat isn't set up on this server" });
  await assert.rejects(readImageWith(chat, { state: 'closed', message: '' }, 'b'), { message: 'the chat is closed' });
  assert.equal(called, 0);
  const failing = { readImage: () => Promise.reject(new Error('the image was not read')) };
  await assert.rejects(readImageWith(failing, null, 'b'), { message: 'the image was not read' });
});

// ---- the committed sample image ------------------------------------------------

// decodePng reads back an 8-bit greyscale, filter-0 PNG as make-image.mjs
// writes it: enough to compare the committed file's pixels with the
// generator's, whatever zlib build compressed it.
function decodePng(buf) {
  assert.deepEqual([...buf.subarray(0, 8)], [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  let at = 8, width = 0, height = 0;
  const idat = [];
  while (at < buf.length) {
    const len = buf.readUInt32BE(at), type = buf.toString('latin1', at + 4, at + 8);
    const data = buf.subarray(at + 8, at + 8 + len);
    if (type === 'IHDR') {
      width = data.readUInt32BE(0); height = data.readUInt32BE(4);
      assert.deepEqual([...data.subarray(8)], [8, 0, 0, 0, 0]);
    }
    if (type === 'IDAT') idat.push(data);
    at += 12 + len;
  }
  const raw = inflateSync(Buffer.concat(idat));
  const pixels = new Uint8Array(width * height);
  for (let y = 0; y < height; y++) {
    assert.equal(raw[y * (width + 1)], 0);
    pixels.set(raw.subarray(y * (width + 1) + 1, (y + 1) * (width + 1)), y * width);
  }
  return { width, height, pixels };
}

test('sample image: receipt-image.png is the generator\'s receipt, and small', () => {
  const buf = readFileSync(new URL('./samples/receipt-image.png', import.meta.url));
  assert.ok(buf.length < 50 * 1024, `${buf.length} bytes`);
  const committed = decodePng(buf);
  const drawn = receiptPixels();
  assert.equal(committed.width, 516);
  assert.equal(committed.height, 348);
  assert.equal(committed.width, drawn.width);
  assert.equal(committed.height, drawn.height);
  assert.ok(Buffer.from(committed.pixels).equals(Buffer.from(drawn.pixels)), 'pixels differ: run samples/make-samples.mjs');
});
