// node --test examples/finance-demo/tools.test.mjs
//
// The chat's tools over a fixed set of documents. Every expectation is a literal.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildIndex, searchDocuments, getPage, sumAmounts, PAGE_BYTES_MAX } from './tools.js';

const docs = [
  { id: 'inv-a', name: 'a.pdf', kind: 'invoice', pages: ['Ashgrove Print\nINVOICE\nToner cartridges', 'Total 412.50 USD\nToner again'],
    fields: { vendor: 'Ashgrove Print', date: '2026-03-02', total: '412.50', currency: 'USD' } },
  { id: 'inv-b', name: 'b.pdf', kind: 'invoice', pages: ['Fenwick Catering\nLunch for twenty\nAMOUNT DUE € 1.240,00'],
    fields: { vendor: 'Fenwick Catering', date: '2026-03-15', total: '1240.00', currency: 'EUR' } },
  { id: 'rec-c', name: 'c.pdf', kind: 'receipt', pages: ['Corner Coffee\nRECEIPT\nTOTAL $18.75'],
    fields: { vendor: 'Corner Coffee', date: '2026-03-09', total: '18.75', currency: 'USD' } },
  { id: 'img-d', name: 'd.png', kind: 'other', pages: [], fields: { vendor: '', date: '', total: '', currency: '' } },
];

test('buildIndex: the index carries no text', () => {
  const { documents, omitted } = buildIndex(docs);
  assert.equal(omitted, 0);
  assert.deepEqual(documents[0], { id: 'inv-a', name: 'a.pdf', pages: 2, kind: 'invoice',
    fields: { vendor: 'Ashgrove Print', date: '2026-03-02', total: '412.50', currency: 'USD' } });
  assert.ok(!JSON.stringify(documents).includes('Toner'));
});

test('buildIndex: documents past the size limit are omitted, not truncated', () => {
  const many = Array.from({ length: 400 }, (_, i) => ({ ...docs[0], id: `doc-${i}`, name: `document-number-${i}.pdf` }));
  const { documents, omitted } = buildIndex(many);
  assert.ok(documents.length > 100 && documents.length < 400);
  assert.equal(documents.length + omitted, 400);
  assert.ok(new TextEncoder().encode(JSON.stringify(documents)).length <= 44 * 1024);
});

test('searchDocuments: case-insensitive, ranked by terms matched, cites page', () => {
  assert.deepEqual(searchDocuments(docs, { query: 'TONER total' }).hits.map(h => [h.document_id, h.page]),
    [['inv-a', 2], ['inv-a', 1], ['rec-c', 1]]);
  const [hit] = searchDocuments(docs, { query: 'lunch' }).hits;
  assert.deepEqual(hit, { document_id: 'inv-b', document: 'b.pdf', page: 1,
    snippet: 'Fenwick Catering Lunch for twenty AMOUNT DUE € 1.240,00' });
  assert.deepEqual(searchDocuments(docs, { query: 'nothing-like-this' }).hits, []);
});

test('searchDocuments: limited to one document by id or name', () => {
  assert.deepEqual(searchDocuments(docs, { query: 'total', document: 'c.pdf' }).hits.map(h => h.document_id), ['rec-c']);
  assert.throws(() => searchDocuments(docs, { query: 'x', document: 'nope' }), /no document "nope"/);
  assert.throws(() => searchDocuments(docs, { query: '  ' }), /query is empty/);
});

test('searchDocuments: at most 8 hits, snippets at most 300 characters', () => {
  const long = { id: 'long', name: 'long.pdf', kind: 'other', fields: {},
    pages: Array.from({ length: 12 }, (_, i) => `${'x'.repeat(500)} needle ${i} ${'y'.repeat(500)}`) };
  const { hits } = searchDocuments([long], { query: 'needle' });
  assert.equal(hits.length, 8);
  assert.equal(hits[0].snippet.length, 300);
  assert.ok(hits[0].snippet.startsWith('…') && hits[0].snippet.endsWith('…') && hits[0].snippet.includes('needle 0'));
});

test('getPage: by id, 1-based, errors name the range', () => {
  assert.deepEqual(getPage(docs, { document_id: 'inv-a', page: 2 }),
    { document_id: 'inv-a', document: 'a.pdf', page: 2, pages: 2, text: 'Total 412.50 USD\nToner again' });
  assert.throws(() => getPage(docs, { document_id: 'inv-a', page: 3 }), /a.pdf has pages 1 to 2/);
  assert.throws(() => getPage(docs, { document_id: 'zzz', page: 1 }), /no document "zzz"/);
});

test('getPage: long pages are cut to 12 KB with a note', () => {
  const big = [{ id: 'big', name: 'big.pdf', kind: 'other', fields: {}, pages: ['é'.repeat(10000)] }];
  const out = getPage(big, { document_id: 'big', page: 1 });
  assert.equal(PAGE_BYTES_MAX, 12288);
  assert.equal(out.text.length, 6144);
  assert.equal(out.note, 'truncated: the page is 20000 bytes, this is the first 12288');
});

test('sumAmounts: one currency gives one total', () => {
  assert.deepEqual(sumAmounts(docs, { filter: { currency: 'usd' } }), {
    count: 2, total: '431.25', currency: 'USD',
    documents: [{ id: 'inv-a', name: 'a.pdf', total: '412.50' }, { id: 'rec-c', name: 'c.pdf', total: '18.75' }],
  });
  assert.deepEqual(sumAmounts(docs, { filter: { kind: 'receipt' } }).total, '18.75');
  assert.deepEqual(sumAmounts(docs, { filter: { vendor: 'ashgrove' } }).total, '412.50');
});

test('sumAmounts: date range is inclusive', () => {
  assert.deepEqual(sumAmounts(docs, { filter: { from: '2026-03-09', to: '2026-03-15' } }).groups.map(g => [g.currency, g.total]),
    [['EUR', '1240.00'], ['USD', '18.75']]);
  assert.deepEqual(sumAmounts(docs, { filter: { from: '2026-03-10', to: '2026-03-31', currency: 'USD' } }),
    { count: 0, total: '0.00', currency: 'USD', documents: [] });
});

test('sumAmounts: a bank statement balance is added only when asked for by kind', () => {
  const withStatement = [...docs, { id: 'st-e', name: 'e.csv', kind: 'bank_statement', pages: ['x'],
    fields: { vendor: 'Ashgrove Credit Union', date: '2026-03-31', total: '5868.75', currency: 'USD' } }];
  assert.deepEqual(sumAmounts(withStatement, { filter: { currency: 'USD' } }).total, '431.25');
  assert.deepEqual(sumAmounts(withStatement, { filter: { kind: 'bank_statement' } }),
    { count: 1, total: '5868.75', currency: 'USD', documents: [{ id: 'st-e', name: 'e.csv', total: '5868.75' }] });
});

// An image whose fields muster's vision model read (image.js imageFields):
// a receipt with no pages.
const aiImage = { id: 'receipt-image-png', name: 'receipt-image.png', kind: 'receipt', pages: [], source: 'ai', model: 'vision/model-a',
  fields: { vendor: 'Pebble & Fern Cafe', date: '2026-04-12', total: '23.40', currency: 'EUR' } };

test('buildIndex: an image read by AI is listed with its fields and no pages', () => {
  assert.deepEqual(buildIndex([aiImage]).documents, [{ id: 'receipt-image-png', name: 'receipt-image.png', pages: 0, kind: 'receipt',
    fields: { vendor: 'Pebble & Fern Cafe', date: '2026-04-12', total: '23.40', currency: 'EUR' } }]);
});

test('sumAmounts: an image read by AI counts with its total', () => {
  assert.deepEqual(sumAmounts([...docs, aiImage], { filter: { currency: 'EUR' } }), {
    count: 2, total: '1263.40', currency: 'EUR',
    documents: [{ id: 'inv-b', name: 'b.pdf', total: '1240.00' }, { id: 'receipt-image-png', name: 'receipt-image.png', total: '23.40' }],
  });
  assert.deepEqual(sumAmounts([...docs, aiImage], { filter: { kind: 'receipt' } }).groups.map(g => [g.currency, g.total]),
    [['USD', '18.75'], ['EUR', '23.40']]);
});

test('getPage: an image has no page to read, and says so', () => {
  assert.throws(() => getPage([aiImage], { document_id: 'receipt-image-png', page: 1 }),
    /receipt-image.png has no text \(an image: its fields in the index are all there is\)/);
});

test('sumAmounts: never adds different currencies together', () => {
  const out = sumAmounts(docs, {});
  assert.equal(out.mixed_currencies, true);
  assert.deepEqual(out.groups.map(g => [g.currency, g.count, g.total]), [['USD', 2, '431.25'], ['EUR', 1, '1240.00']]);
  assert.equal(out.total, undefined);
});
