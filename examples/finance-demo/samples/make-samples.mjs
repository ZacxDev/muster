// make-samples.mjs: writes the sample documents next to this file.
//
//   node examples/finance-demo/samples/make-samples.mjs
//
// Pure Node, no dependencies. Each PDF is a minimal PDF 1.4 file: one
// Helvetica font (WinAnsiEncoding, so € and £ print), one content stream of
// text lines per page, and a cross-reference table with exact byte offsets,
// so any PDF reader (pdf.js included) extracts its text. Every name is
// invented. The amounts add up: each document's lines sum to its total, and
// the bank statement's rows run from its opening to its closing balance.
// The receipt image (receipt-image.png) is drawn by make-image.mjs.

import { writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { receiptPng } from './make-image.mjs';

const here = dirname(fileURLToPath(import.meta.url));

// WinAnsiEncoding puts € at 0x80; latin1 covers the rest (£ is 0xA3).
const winAnsi = s => Buffer.from(s.replace(/€/g, '\x80'), 'latin1');
const escape = s => s.replace(/[\\()]/g, c => '\\' + c);

// pdf builds the file from pages, each an array of text lines.
function pdf(pages) {
  const objects = []; // byte buffers, object number = index + 1
  const add = body => { objects.push(Buffer.isBuffer(body) ? body : winAnsi(body)); return objects.length; };
  const catalog = add('');   // filled in below, once the page tree's number is known
  const tree = add('');
  const font = add('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>');
  const kids = [];
  for (const lines of pages) {
    const ops = ['BT', '/F1 11 Tf', '15 TL', '56 780 Td'];
    lines.forEach((line, i) => { if (i) ops.push('T*'); ops.push(`(${escape(line)}) Tj`); });
    ops.push('ET');
    const stream = winAnsi(ops.join('\n'));
    const content = add(Buffer.concat([
      winAnsi(`<< /Length ${stream.length} >>\nstream\n`), stream, winAnsi('\nendstream'),
    ]));
    kids.push(add(`<< /Type /Page /Parent ${tree} 0 R /MediaBox [0 0 595 842] ` +
      `/Resources << /Font << /F1 ${font} 0 R >> >> /Contents ${content} 0 R >>`));
  }
  objects[catalog - 1] = winAnsi(`<< /Type /Catalog /Pages ${tree} 0 R >>`);
  objects[tree - 1] = winAnsi(`<< /Type /Pages /Kids [${kids.map(k => `${k} 0 R`).join(' ')}] /Count ${kids.length} >>`);

  const parts = [winAnsi('%PDF-1.4\n%\xE2\xE3\xCF\xD3\n')];
  let offset = parts[0].length;
  const offsets = [];
  objects.forEach((body, i) => {
    const obj = Buffer.concat([winAnsi(`${i + 1} 0 obj\n`), body, winAnsi('\nendobj\n')]);
    offsets.push(offset);
    parts.push(obj);
    offset += obj.length;
  });
  const xref = ['xref', `0 ${objects.length + 1}`, '0000000000 65535 f ']
    .concat(offsets.map(o => `${String(o).padStart(10, '0')} 00000 n `)).join('\n');
  parts.push(winAnsi(`${xref}\ntrailer\n<< /Size ${objects.length + 1} /Root ${catalog} 0 R >>\nstartxref\n${offset}\n%%EOF\n`));
  return Buffer.concat(parts);
}

const files = {
  // A two-page USD invoice: the line items on page 1, the totals on page 2.
  // 3 x 85.00 + 4 x 30.00 = 375.00; tax 10% = 37.50; total 412.50.
  'invoice-brightfield.pdf': pdf([
    [
      'Brightfield Office Supply',
      '120 Lantern Row, Millbrook',
      '',
      'INVOICE',
      'Invoice no: BOS-1187',
      'Invoice date: 2026-03-02',
      'Due date: 2026-04-01',
      'Bill to: Orchard Street Studio',
      '',
      'Item                         Qty     Unit       Amount',
      'Archive boxes (pack of 10)     3    85.00       255.00',
      'Printer toner, black           4    30.00       120.00',
    ],
    [
      'Brightfield Office Supply - invoice BOS-1187 (continued)',
      '',
      'Subtotal                                        375.00',
      'Sales tax 10%                                    37.50',
      'Total                                       412.50 USD',
      '',
      'Thank you for your business.',
    ],
  ]),
  // A one-page EUR invoice written the European way: dd/mm/yyyy, 1.240,00.
  // 2 x 500,00 = 1.000,00; VAT 24% = 240,00; amount due 1.240,00.
  'invoice-calder-moss.pdf': pdf([[
    'Calder & Moss Catering',
    'Kade 14, Veldhaven',
    '',
    'INVOICE 2026-031',
    'Date: 15/03/2026',
    'Customer: Orchard Street Studio',
    '',
    'Studio lunch, 20 guests          2 x 500,00     1.000,00',
    'Subtotal                                        1.000,00',
    'VAT 24%                                           240,00',
    'AMOUNT DUE                                 € 1.240,00',
    '',
    'Payable within 30 days.',
  ]]),
  // A USD receipt with the date in words; vendor on the first line.
  // 2 x 4.25 + 1 x 6.50 + tip 3.75 = 18.75.
  'receipt-harbor-lane.pdf': pdf([[
    'Harbor Lane Coffee',
    '9 Quay Street',
    'RECEIPT',
    'March 9, 2026  08:41',
    '',
    'Flat white          2 x 4.25     8.50',
    'Almond croissant    1 x 6.50     6.50',
    'Tip                              3.75',
    'TOTAL                          $18.75',
    '',
    'Card ending 4471',
  ]]),
  // A GBP receipt that names itself first and labels its vendor ("From:").
  // 12.50 + 38.90 + 12.80 = 64.20.
  'receipt-tallow-pine.pdf': pdf([[
    'RECEIPT',
    'From: Tallow & Pine Hardware',
    'Date: 2026-03-21',
    '',
    'Wall hooks, brass (set)          £12.50',
    'Paint, eggshell 2.5 l            £38.90',
    'Brushes and tape                 £12.80',
    'Total                            £64.20',
    '',
    'Returns within 28 days with this receipt.',
  ]]),
};

// The bank statement: Orchard Street Studio's account. Opening 5,000.00;
// -412.50 - 18.75 + 2,500.00 - 1,200.00 = +868.75; closing 5,868.75.
// One description is quoted because it holds a comma, and the credit is
// written with a thousands separator, so the CSV parser's quoting is exercised.
files['statement-juniper-ridge.csv'] = Buffer.from([
  'Juniper Ridge Bank,Account statement,,',
  'Account holder,Orchard Street Studio,,',
  'Date,Description,Amount,Balance,Currency',
  '2026-03-01,Opening balance,,5000.00,USD',
  '2026-03-04,Brightfield Office Supply BOS-1187,-412.50,4587.50,USD',
  '2026-03-09,Harbor Lane Coffee,-18.75,4568.75,USD',
  '2026-03-18,"Client payment, Wren & Hale Design","2,500.00",7068.75,USD',
  '2026-03-28,Kestrel Properties rent,-1200.00,5868.75,USD',
  '2026-03-31,Closing balance,,5868.75,USD',
  '',
].join('\n'));

// A receipt that is only an image: the page asks muster's vision model to
// read it (readImage) and marks what it read as read by AI.
files['receipt-image.png'] = receiptPng();

// sampleFiles: every sample's name and bytes, as this script writes them
// (extract.test.mjs compares them with the committed files).
export function sampleFiles() {
  return files;
}

// Written only when run as a script, not when imported.
if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  for (const [name, bytes] of Object.entries(files)) {
    writeFileSync(join(here, name), bytes);
    console.log(`${name}  ${bytes.length} bytes`);
  }
}
