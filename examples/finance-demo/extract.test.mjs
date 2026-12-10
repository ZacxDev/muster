// node --test examples/finance-demo/extract.test.mjs
//
// One block per rule in extract.js, then one case per sample document (its
// text as pdf.js gives it, line by line). Every expectation is a literal.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { inflateSync } from 'node:zlib';
import {
  parseAmount, formatAmount, findDate, detectKind, detectVendor, detectTotal, readTotal,
  detectCurrency, extractFields, totalNote, parseCSV, extractCsv, csvPages, pageText,
} from './extract.js';
import { sampleFiles } from './samples/make-samples.mjs';

test('parseAmount: both decimal conventions, signs and symbols', () => {
  assert.equal(parseAmount('1,234.56'), 1234.56);
  assert.equal(parseAmount('1.234,56'), 1234.56);
  assert.equal(parseAmount('1.240,00'), 1240);
  assert.equal(parseAmount('2,500.00'), 2500);
  assert.equal(parseAmount('412.50'), 412.5);
  assert.equal(parseAmount('240,00'), 240);
  assert.equal(parseAmount('12,5'), 12.5);
  assert.equal(parseAmount('1,234'), 1234);           // a lone comma before 3 digits: thousands
  assert.equal(parseAmount('1,234,567'), 1234567);
  assert.equal(parseAmount('1.234.567'), 1234567);    // several dots: thousands
  assert.equal(parseAmount('$18.75'), 18.75);
  assert.equal(parseAmount('€ 1.240,00'), 1240);
  assert.equal(parseAmount('£64.20'), 64.2);
  assert.equal(parseAmount('412.50 USD'), 412.5);
  assert.equal(parseAmount('-412.50'), -412.5);
  assert.equal(parseAmount('(45.00)'), -45);
  assert.equal(parseAmount(''), null);
  assert.equal(parseAmount('n/a'), null);
});

test('formatAmount: two decimals, no separators', () => {
  assert.equal(formatAmount(1240), '1240.00');
  assert.equal(formatAmount(64.2), '64.20');
  assert.equal(formatAmount(null), '');
});

test('findDate: ISO, day/month/year and month names, first valid one wins', () => {
  assert.equal(findDate('Invoice date: 2026-03-02\nDue date: 2026-04-01'), '2026-03-02');
  assert.equal(findDate('Date: 15/03/2026'), '2026-03-15');
  assert.equal(findDate('5/3/2026'), '2026-03-05');
  assert.equal(findDate('March 9, 2026 08:41'), '2026-03-09');
  assert.equal(findDate('Sep 30 2025'), '2025-09-30');
  assert.equal(findDate('Dated December 1, 2025'), '2025-12-01');
  assert.equal(findDate('31/02/2026 then 2026-02-28'), '2026-02-28'); // impossible date skipped
  assert.equal(findDate('Invoice 7 2026'), '');                        // not a month name
  assert.equal(findDate('no date here'), '');
});

test('detectKind: the earliest keyword wins', () => {
  assert.equal(detectKind('ACME\nINVOICE\nno. 12'), 'invoice');
  assert.equal(detectKind('RECEIPT\nkeep this receipt'), 'receipt');
  assert.equal(detectKind('Account statement'), 'bank_statement');
  assert.equal(detectKind('Receipt for invoice 12'), 'receipt');
  assert.equal(detectKind('Invoice; see your statement'), 'invoice');
  assert.equal(detectKind('Quarterly letter'), 'other');
  assert.equal(detectKind('Invoiced amounts'), 'other');               // whole words only
});

test('detectVendor: a label wins, else the first line that is not the kind', () => {
  assert.equal(detectVendor(['Harbor Lane Coffee', 'RECEIPT']), 'Harbor Lane Coffee');
  assert.equal(detectVendor(['', '  ', 'Ashgrove Print', 'INVOICE']), 'Ashgrove Print');
  assert.equal(detectVendor(['RECEIPT', 'From: Tallow & Pine Hardware']), 'Tallow & Pine Hardware');
  assert.equal(detectVendor(['Bill to: Someone', 'Vendor:  Ashgrove Print ']), 'Ashgrove Print');
  assert.equal(detectVendor(['INVOICE', 'Ashgrove Print']), 'Ashgrove Print');
  assert.equal(detectVendor(['', '']), '');
});

test('detectTotal: the last TOTAL / AMOUNT DUE / BALANCE DUE line, its last amount', () => {
  assert.equal(detectTotal(['Subtotal 375.00', 'Tax 37.50', 'Total 412.50 USD']), 412.5);
  assert.equal(detectTotal(['Subtotal 1.000,00', 'AMOUNT DUE € 1.240,00']), 1240);
  assert.equal(detectTotal(['Total 90.00', 'Balance due 45.00']), 45);
  assert.equal(detectTotal(['Total 1 item 12.00']), 12);   // last amount on the line
  assert.equal(detectTotal(['Total 99.00', 'Total pages']), 99); // a total line with no amount is skipped
  assert.equal(detectTotal(['Subtotal 375.00']), null);   // "Subtotal" is not TOTAL
  assert.equal(detectTotal(['TOTAL 1240.00']), 1240);     // plain digits, no separator
});

test('detectTotal: a date after the amount is not the total', () => {
  assert.equal(detectTotal(['Amount due: USD 412.50 by 2026-04-01']), 412.5);
});

test('detectTotal: an id such as INV-0042 is not a (negative) amount', () => {
  assert.equal(detectTotal(['Total due 412.50 (ref INV-0042)']), 412.5);
});

test('detectTotal: a line with only a date has no total', () => {
  assert.equal(detectTotal(['Balance due 2026-04-01']), null);
  assert.equal(detectTotal(['Total due 15/03/2026']), null);
  assert.equal(detectTotal(['Total due March 9, 2026 08:41']), null);
});

test('detectTotal: (412.50) is negative', () => {
  assert.equal(detectTotal(['Total (412.50)']), -412.5);
});

test('detectTotal: -$412.50 is negative', () => {
  assert.equal(detectTotal(['Total: -$412.50']), -412.5);
  assert.equal(detectTotal(['Total -412.50']), -412.5);
});

test('detectTotal: a later count line ("Total items: 3") does not win', () => {
  assert.equal(detectTotal(['Total 100.00', 'Total items: 3']), 100);
});

test('readTotal: "1.234" is 1234 only when the document writes "," as its decimal mark', () => {
  assert.deepEqual(readTotal(['Net 1.100,50', 'Total EUR 1.234']), { total: 1234, ambiguous: '' });
  assert.deepEqual(readTotal(['Net 1,100.50', 'Total 1,234']), { total: 1234, ambiguous: '' });
  assert.deepEqual(readTotal(['Total EUR 1.234']), { total: null,
    ambiguous: '"1.234" could be 1234 or 1.234: no other amount in the document shows which mark is the decimal' });
  assert.deepEqual(readTotal(['Net 1,100.50', 'Total EUR 1.234']), { total: null,
    ambiguous: '"1.234" could be 1234 or 1.234: with "." as the document\'s decimal mark it would have three decimals' });
});

test('extractFields: an ambiguous total is blank, with the reason, and totalNote says so', () => {
  const f = extractFields(['ACME\nINVOICE\nTotal EUR 1.234']);
  assert.equal(f.total, null);
  assert.equal(f.ambiguous, '"1.234" could be 1234 or 1.234: no other amount in the document shows which mark is the decimal');
  assert.equal(totalNote(f),
    'total left blank: "1.234" could be 1234 or 1.234: no other amount in the document shows which mark is the decimal');
  assert.equal(totalNote(extractFields(['Total 12.00'])), '');
});

test('detectCurrency: a code first, then € £ $', () => {
  assert.equal(detectCurrency('Total 412.50 USD'), 'USD');
  assert.equal(detectCurrency('CAD 20.00 ($15.00)'), 'CAD');
  assert.equal(detectCurrency('€ 1.240,00'), 'EUR');
  assert.equal(detectCurrency('£64.20'), 'GBP');
  assert.equal(detectCurrency('$18.75'), 'USD');
  assert.equal(detectCurrency('EURO 5'), '');             // codes are whole words
  assert.equal(detectCurrency('12.00'), '');
});

test('parseCSV: quotes, escaped quotes, commas and line breaks in fields', () => {
  assert.deepEqual(parseCSV('a,b\r\n"x, y","say ""hi"""\n\n"two\nlines",3'),
    [['a', 'b'], ['x, y', 'say "hi"'], ['two\nlines', '3']]);
  assert.deepEqual(parseCSV('a,,c'), [['a', '', 'c']]);
});

test('extractCsv: a closing balance row wins over the sum of amounts', () => {
  const rows = parseCSV('Date,Description,Amount,Balance\n2026-01-02,Fee,-5.00,95.00\n2026-01-31,Closing balance,,95.00');
  assert.deepEqual(extractCsv(rows), { kind: 'bank_statement', vendor: '', date: '2026-01-31', total: 95, currency: '', header: 0 });
});

test('extractCsv: without a closing balance the total is the sum of amounts', () => {
  const rows = parseCSV('Ashgrove Credit Union\nDate,Details,Amount,Currency\n2026-02-01,A,10.10,CAD\n2026-02-03,B,"1,000.20",CAD\n2026-02-04,C,-0.30,CAD');
  assert.deepEqual(extractCsv(rows), { kind: 'other', vendor: 'Ashgrove Credit Union', date: '2026-02-04', total: 1010, currency: 'CAD', header: 1 });
});

test('extractCsv: several currencies are never added together', () => {
  const rows = parseCSV('Date,Details,Amount,Currency\n2026-02-01,A,10.10,CAD\n2026-02-03,B,5.00,eur\n2026-02-04,C,-0.30,CAD');
  const f = extractCsv(rows);
  assert.deepEqual(f, { kind: 'other', vendor: '', date: '2026-02-04', total: null, currency: '',
    totals: [{ currency: 'CAD', total: 9.8 }, { currency: 'EUR', total: 5 }], header: 0 });
  assert.equal(totalNote(f), 'total left blank: the amounts are in 2 currencies (CAD 9.80, EUR 5.00), not added together');
});

test('csvPages: cells trimmed, trailing empty cells dropped, joined with " | "', () => {
  assert.deepEqual(csvPages([['a ', ' b', ''], ['c', '', 'd'], ['e']], 2), ['a | b\nc |  | d', 'e']);
});

test('pageText: items grouped into lines by baseline, top to bottom, left to right', () => {
  const item = (str, x, y) => ({ str, transform: [1, 0, 0, 1, x, y] });
  assert.equal(pageText([item('Total', 56, 100), item('Name', 56, 700), item('412.50', 300, 100), item('', 56, 400)]),
    'Name\nTotal 412.50');
});

// ---- the sample documents ----------------------------------------------------

const brightfield = [
  'Brightfield Office Supply\n120 Lantern Row, Millbrook\nINVOICE\nInvoice no: BOS-1187\nInvoice date: 2026-03-02\nDue date: 2026-04-01\nBill to: Orchard Street Studio\nItem Qty Unit Amount\nArchive boxes (pack of 10) 3 85.00 255.00\nPrinter toner, black 4 30.00 120.00',
  'Brightfield Office Supply - invoice BOS-1187 (continued)\nSubtotal 375.00\nSales tax 10% 37.50\nTotal 412.50 USD\nThank you for your business.',
];
const calderMoss = ['Calder & Moss Catering\nKade 14, Veldhaven\nINVOICE 2026-031\nDate: 15/03/2026\nCustomer: Orchard Street Studio\nStudio lunch, 20 guests 2 x 500,00 1.000,00\nSubtotal 1.000,00\nVAT 24% 240,00\nAMOUNT DUE € 1.240,00\nPayable within 30 days.'];
const harborLane = ['Harbor Lane Coffee\n9 Quay Street\nRECEIPT\nMarch 9, 2026 08:41\nFlat white 2 x 4.25 8.50\nAlmond croissant 1 x 6.50 6.50\nTip 3.75\nTOTAL $18.75\nCard ending 4471'];
const tallowPine = ['RECEIPT\nFrom: Tallow & Pine Hardware\nDate: 2026-03-21\nWall hooks, brass (set) £12.50\nPaint, eggshell 2.5 l £38.90\nBrushes and tape £12.80\nTotal £64.20\nReturns within 28 days with this receipt.'];

test('sample: invoice-brightfield.pdf (two pages, USD)', () => {
  assert.deepEqual(extractFields(brightfield),
    { kind: 'invoice', vendor: 'Brightfield Office Supply', date: '2026-03-02', total: 412.5, currency: 'USD' });
});

test('sample: invoice-calder-moss.pdf (EUR, 1.240,00, dd/mm/yyyy)', () => {
  assert.deepEqual(extractFields(calderMoss),
    { kind: 'invoice', vendor: 'Calder & Moss Catering', date: '2026-03-15', total: 1240, currency: 'EUR' });
});

test('sample: receipt-harbor-lane.pdf (month name, $)', () => {
  assert.deepEqual(extractFields(harborLane),
    { kind: 'receipt', vendor: 'Harbor Lane Coffee', date: '2026-03-09', total: 18.75, currency: 'USD' });
});

test('sample: receipt-tallow-pine.pdf (From: label, £)', () => {
  assert.deepEqual(extractFields(tallowPine),
    { kind: 'receipt', vendor: 'Tallow & Pine Hardware', date: '2026-03-21', total: 64.2, currency: 'GBP' });
});

test('sample: statement-juniper-ridge.csv (the committed file)', () => {
  const csv = readFileSync(new URL('./samples/statement-juniper-ridge.csv', import.meta.url), 'utf8');
  const rows = parseCSV(csv);
  assert.equal(rows.length, 9);
  assert.deepEqual(rows[6], ['2026-03-18', 'Client payment, Wren & Hale Design', '2,500.00', '7068.75', 'USD']);
  assert.deepEqual(extractCsv(rows),
    { kind: 'bank_statement', vendor: 'Juniper Ridge Bank', date: '2026-03-31', total: 5868.75, currency: 'USD', header: 2 });
});

// pngContent: a PNG's chunks with its image data INFLATED (and no CRCs): what
// the generator decides. The compressed bytes are zlib's, and differ between
// zlib builds (Node's own, or a system zlib-ng) for the same pixels.
function pngContent(buf) {
  assert.ok(buf.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])), 'not a PNG');
  const chunks = [];
  const idat = [];
  for (let at = 8; at < buf.length;) {
    const len = buf.readUInt32BE(at), type = buf.toString('latin1', at + 4, at + 8), data = buf.subarray(at + 8, at + 8 + len);
    if (type === 'IDAT') idat.push(data); else chunks.push(type + ':' + data.toString('hex'));
    at += 12 + len;
  }
  return { chunks, pixels: inflateSync(Buffer.concat(idat)).toString('hex') };
}

test('the committed samples are byte for byte what make-samples.mjs writes (a PNG: its chunks and pixels)', () => {
  const files = sampleFiles();
  assert.deepEqual(Object.keys(files).sort(), ['invoice-brightfield.pdf', 'invoice-calder-moss.pdf', 'receipt-harbor-lane.pdf',
    'receipt-image.png', 'receipt-tallow-pine.pdf', 'statement-juniper-ridge.csv']);
  for (const [name, bytes] of Object.entries(files)) {
    const committed = readFileSync(new URL(`./samples/${name}`, import.meta.url));
    const same = name.endsWith('.png')
      ? JSON.stringify(pngContent(committed)) === JSON.stringify(pngContent(Buffer.from(bytes)))
      : committed.equals(Buffer.from(bytes));
    assert.ok(same, `samples/${name} differs from the generator's output: run samples/make-samples.mjs`);
  }
});

test('sample texts match the committed PDFs', () => {
  // The PDFs are written by samples/make-samples.mjs: one "(line) Tj" per
  // text line. Read those lines back (spaces collapsed, as pageText does)
  // and compare them with the sample texts above, so the two cannot drift.
  const has = (file, text) => {
    const bytes = readFileSync(new URL(`./samples/${file}`, import.meta.url)).toString('latin1');
    const lines = [...bytes.matchAll(/\(((?:\\.|[^\\)])*)\) Tj/g)]
      .map(m => m[1].replace(/\\(.)/g, '$1').replace(/\x80/g, '€').replace(/\s+/g, ' ').trim())
      .filter(Boolean);
    assert.deepEqual(lines, text.join('\n').split('\n'), file);
  };
  has('invoice-brightfield.pdf', brightfield);
  has('invoice-calder-moss.pdf', calderMoss);
  has('receipt-harbor-lane.pdf', harborLane);
  has('receipt-tallow-pine.pdf', tallowPine);
});
