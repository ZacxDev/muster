// node --test examples/finance-demo/tools.test.mjs
//
// The chat's tools over a fixed set of documents. Every expectation is a literal.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  buildIndex, listDocuments, searchDocuments, getPage, sumAmounts, capResult, resultBytes, PAGE_BYTES_MAX,
} from './tools.js';
import { parseCSV, csvPages } from './extract.js';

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
    fields: { vendor: 'Ashgrove Print', date: '2026-03-02', total: '412.50', currency: 'USD', source: 'parsed' } });
  assert.ok(!JSON.stringify(documents).includes('Toner'));
});

test('buildIndex: documents past the size limit are omitted, not truncated', () => {
  // Entries of about 330 bytes: the size limit binds before the 200-document one.
  const many = Array.from({ length: 400 }, (_, i) => ({ ...docs[0], id: `doc-${i}`, name: `document-number-${i}-${'x'.repeat(150)}.pdf` }));
  const { documents, omitted } = buildIndex(many);
  assert.ok(documents.length > 100 && documents.length < 200, String(documents.length));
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
    documents: [{ id: 'inv-a', name: 'a.pdf', total: '412.50', source: 'parsed' }, { id: 'rec-c', name: 'c.pdf', total: '18.75', source: 'parsed' }],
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
    { count: 1, total: '5868.75', currency: 'USD', documents: [{ id: 'st-e', name: 'e.csv', total: '5868.75', source: 'parsed' }] });
});

// An image whose fields muster's vision model read (image.js imageFields):
// a receipt with no pages.
const aiImage = { id: 'receipt-image-png', name: 'receipt-image.png', kind: 'receipt', pages: [], source: 'ai', model: 'vision/model-a',
  fields: { vendor: 'Pebble & Fern Cafe', date: '2026-04-12', total: '23.40', currency: 'EUR' } };

test('buildIndex: an image read by AI is listed with its fields and no pages', () => {
  assert.deepEqual(buildIndex([aiImage]).documents, [{ id: 'receipt-image-png', name: 'receipt-image.png', pages: 0, kind: 'receipt',
    fields: { vendor: 'Pebble & Fern Cafe', date: '2026-04-12', total: '23.40', currency: 'EUR', source: 'ai' } }]);
});

test('sumAmounts: an image read by AI counts with its total, marked source ai', () => {
  assert.deepEqual(sumAmounts([...docs, aiImage], { filter: { currency: 'EUR' } }), {
    count: 2, total: '1263.40', currency: 'EUR',
    documents: [{ id: 'inv-b', name: 'b.pdf', total: '1240.00', source: 'parsed' }, { id: 'receipt-image-png', name: 'receipt-image.png', total: '23.40', source: 'ai' }],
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

// ---- what the chat is told about sources --------------------------------------

test('buildIndex: each entry says who read its fields (fields.source)', () => {
  const unread = { id: 'img-x', name: 'x.png', kind: 'other', pages: [], source: 'none', fields: { vendor: '', date: '', total: '', currency: '' } };
  assert.deepEqual(buildIndex([docs[0], aiImage, unread]).documents.map(e => [e.id, e.fields.source]),
    [['inv-a', 'parsed'], ['receipt-image-png', 'ai'], ['img-x', 'none']]);
  // muster keeps only id, name, pages, kind and fields: source must be in fields.
  assert.deepEqual(Object.keys(buildIndex([aiImage]).documents[0]), ['id', 'name', 'pages', 'kind', 'fields']);
});

test('buildIndex: a blank total with a reason carries it as fields.total_note', () => {
  const amb = { ...docs[0], fields: { ...docs[0].fields, total: '' }, totalNote: 'total left blank: "1.234" is ambiguous' };
  assert.equal(buildIndex([amb]).documents[0].fields.total_note, 'total left blank: "1.234" is ambiguous');
});

// ---- the limits muster puts on the index and on tool results -------------------

const RESULT_MAX = 32768;
const enc = v => new TextEncoder().encode(JSON.stringify(v)).length;

// 300 documents whose index entries are about 330 bytes each: 99 KB in all.
const three00 = Array.from({ length: 300 }, (_, i) => ({
  id: `doc-${i}`, name: `quarterly-supplier-invoice-${i}-${'n'.repeat(80)}.pdf`, kind: 'invoice', pages: ['x'],
  fields: { vendor: `Supplier ${i} ${'v'.repeat(90)}`, date: '2026-03-02', total: '10.25', currency: 'USD' },
}));

test('buildIndex: at most 200 documents (muster refuses more)', () => {
  const small = three00.map(d => ({ ...d, name: d.id, fields: { ...d.fields, vendor: '' } }));
  const { documents, omitted } = buildIndex(small);
  assert.equal(documents.length, 200);
  assert.equal(omitted, 100);
});

test('buildIndex: measured as muster measures it (& < > are six bytes there)', () => {
  const amp = Array.from({ length: 100 }, (_, i) => ({ id: `d${i}`, name: `${'R&D '.repeat(60)}${i}.pdf`, kind: 'other', pages: ['x'],
    fields: { vendor: '', date: '', total: '', currency: '' } }));
  const { documents, omitted } = buildIndex(amp);
  const serverBytes = new TextEncoder().encode(JSON.stringify(documents).replace(/[<>&]/g, 'XXXXXX')).length;
  assert.ok(serverBytes <= 48 * 1024, `the server would measure ${serverBytes} bytes`);
  assert.ok(omitted > 0);
});

test('listDocuments: 300 documents, each page at most 32 KiB encoded, every document reachable', () => {
  const first = listDocuments(three00);
  assert.ok(enc(first) <= RESULT_MAX, `first page is ${enc(first)} bytes`);
  assert.equal(first.total_documents, 300);
  assert.equal(first.offset, 0);
  assert.ok(first.documents.length > 50 && first.documents.length < 300, String(first.documents.length));
  assert.equal(first.next_offset, first.documents.length);
  assert.equal(first.note, `documents 1 to ${first.documents.length} of 300: call list_documents with offset ${first.next_offset} for the rest`);
  const ids = [];
  let page = first, calls = 1;
  for (;;) {
    assert.ok(enc(page) <= RESULT_MAX, `a page is ${enc(page)} bytes`);
    ids.push(...page.documents.map(d => d.id));
    if (page.next_offset == null) break;
    page = listDocuments(three00, { offset: page.next_offset });
    assert.ok(++calls < 20);
  }
  assert.deepEqual(ids, three00.map(d => d.id));
  assert.equal(page.note, undefined);
  assert.deepEqual(listDocuments(three00, { offset: 10, limit: 2 }).documents.map(d => d.id), ['doc-10', 'doc-11']);
  assert.throws(() => listDocuments(three00, { limit: 0 }), /limit must be a whole number from 1 to 200/);
});

test('sumAmounts: 300 documents, at most 32 KiB encoded, totals cover all, the rest by offset', () => {
  const first = sumAmounts(three00, {});
  assert.ok(enc(first) <= RESULT_MAX, `result is ${enc(first)} bytes`);
  assert.equal(first.count, 300);
  assert.equal(first.total, '3075.00');
  assert.ok(first.documents.length > 50 && first.documents.length < 300, String(first.documents.length));
  assert.equal(first.next_offset, first.documents.length);
  assert.equal(first.documents_note,
    `the totals cover all 300 documents; listed: 1 to ${first.documents.length}; call sum_amounts again with offset ${first.next_offset} for the rest`);
  const ids = [];
  let out = first, calls = 1;
  for (;;) {
    assert.ok(enc(out) <= RESULT_MAX, `a result is ${enc(out)} bytes`);
    ids.push(...out.documents.map(d => d.id));
    if (out.next_offset == null) break;
    out = sumAmounts(three00, { offset: out.next_offset });
    assert.ok(++calls < 20);
  }
  assert.deepEqual(ids, three00.map(d => d.id));
});

test('getPage: a control-character-heavy CSV page stays within 32 KiB encoded', () => {
  // 50 rows (one page), each description 200 control characters: about
  // 10.7 KB of text (under get_page's 12 KB) but six times that as JSON.
  const ctl = Array.from({ length: 200 }, (_, i) => String.fromCharCode(1 + (i % 8))).join('');
  const csv = ['Date,Description,Amount', ...Array.from({ length: 49 }, (_, i) => `2026-03-01,"${ctl}",${i}.00`)].join('\n');
  const pages = csvPages(parseCSV(csv), 50);
  assert.equal(pages.length, 1);
  const doc = { id: 'ctl', name: 'ctl.csv', kind: 'bank_statement', pages, fields: {} };
  const out = getPage([doc], { document_id: 'ctl', page: 1 });
  assert.ok(enc(out) <= RESULT_MAX, `result is ${enc(out)} bytes`);
  assert.ok(enc(out) > RESULT_MAX - 64, `cut far more than needed: ${enc(out)} bytes`);
  assert.ok(pages[0].startsWith(out.text));
  assert.match(out.note, /^truncated: the page is \d+ bytes, this is the first \d+ \(its text escapes to more than the 32768 bytes a tool result may hold\)$/);
});

test('searchDocuments: hits are dropped, with a note, rather than exceed 32 KiB', () => {
  const ctl = String.fromCharCode(1).repeat(400);
  const wide = Array.from({ length: 8 }, (_, i) => ({ id: `w${i}-${'i'.repeat(1500)}`, name: `w${i}-${'n'.repeat(1500)}.csv`, kind: 'other', fields: {},
    pages: [`needle ${ctl}`] }));
  const out = searchDocuments(wide, { query: 'needle' });
  assert.ok(enc(out) <= RESULT_MAX, `result is ${enc(out)} bytes`);
  assert.ok(out.hits.length > 0 && out.hits.length < 8, String(out.hits.length));
  assert.equal(out.note, `${8 - out.hits.length} more hit(s) left out for size: search one document, or more words`);
});

test('capResult: a result over 32 KiB encoded is replaced by a note; a small one passes as it is', () => {
  assert.deepEqual(capResult({ x: 'a'.repeat(40000) }), { truncated: true,
    note: 'the result was 40008 bytes, over the 32768 a tool may return: ask for less (one document, a smaller limit)' });
  // Escapes count: 6000 control characters are 36008 bytes as JSON.
  const ctl = String.fromCharCode(1).repeat(6000);
  assert.equal(resultBytes({ x: ctl }), 36008);
  assert.equal(capResult({ x: ctl }).truncated, true);
  const small = { x: 'a'.repeat(32760) }; // 32768 bytes exactly
  assert.equal(capResult(small), small);
});

// ---- sum_amounts' filter -------------------------------------------------------

test('sumAmounts: from and to must be yyyy-mm-dd dates', () => {
  assert.throws(() => sumAmounts(docs, { filter: { from: '03/01/2026' } }),
    { message: 'filter.from must be a date written yyyy-mm-dd (like 2026-03-01), not "03/01/2026"' });
  assert.throws(() => sumAmounts(docs, { filter: { to: '2026-3-1' } }), /filter\.to must be a date written yyyy-mm-dd/);
  assert.throws(() => sumAmounts(docs, { filter: { to: '2026-02-30' } }), /filter\.to must be a date written yyyy-mm-dd/);
  assert.equal(sumAmounts(docs, { filter: { from: '2026-03-01', to: '2026-03-31', currency: 'EUR' } }).total, '1240.00');
});
