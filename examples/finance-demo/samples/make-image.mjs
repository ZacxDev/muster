// make-image.mjs: the sample receipt image, as PNG bytes. No side effects:
// make-samples.mjs writes it to receipt-image.png, and image.test.mjs checks
// the committed file's pixels against receiptPixels().
//
// Pure Node, no dependencies. The receipt is drawn with a 5x7 bitmap font,
// so a vision model can read it; the page itself never parses the image.
// The vendor is invented. 9.60 + 7.50 + 6.30 = 23.40.

import { deflateSync } from 'node:zlib';

export const RECEIPT_LINES = [
  'PEBBLE & FERN CAFE',
  '12 WILLOW YARD',
  'RECEIPT',
  'DATE: 2026-04-12',
  '',
  'OAT LATTE 2 X 4.80    9.60',
  'SOURDOUGH TOAST       7.50',
  'CARROT CAKE           6.30',
  '',
  'TOTAL EUR            23.40',
];

// 5x7 glyphs, one string of five bits per row, top to bottom.
const GLYPHS = {
  ' ': '00000 00000 00000 00000 00000 00000 00000',
  A: '01110 10001 10001 11111 10001 10001 10001',
  B: '11110 10001 10001 11110 10001 10001 11110',
  C: '01110 10001 10000 10000 10000 10001 01110',
  D: '11110 10001 10001 10001 10001 10001 11110',
  E: '11111 10000 10000 11110 10000 10000 11111',
  F: '11111 10000 10000 11110 10000 10000 10000',
  G: '01110 10001 10000 10111 10001 10001 01111',
  H: '10001 10001 10001 11111 10001 10001 10001',
  I: '01110 00100 00100 00100 00100 00100 01110',
  K: '10001 10010 10100 11000 10100 10010 10001',
  L: '10000 10000 10000 10000 10000 10000 11111',
  M: '10001 11011 10101 10101 10001 10001 10001',
  N: '10001 10001 11001 10101 10011 10001 10001',
  O: '01110 10001 10001 10001 10001 10001 01110',
  P: '11110 10001 10001 11110 10000 10000 10000',
  R: '11110 10001 10001 11110 10100 10010 10001',
  S: '01111 10000 10000 01110 00001 00001 11110',
  T: '11111 00100 00100 00100 00100 00100 00100',
  U: '10001 10001 10001 10001 10001 10001 01110',
  W: '10001 10001 10001 10101 10101 10101 01010',
  X: '10001 10001 01010 00100 01010 10001 10001',
  Y: '10001 10001 01010 00100 00100 00100 00100',
  0: '01110 10001 10011 10101 11001 10001 01110',
  1: '00100 01100 00100 00100 00100 00100 01110',
  2: '01110 10001 00001 00010 00100 01000 11111',
  3: '11111 00010 00100 00010 00001 10001 01110',
  4: '00010 00110 01010 10010 11111 00010 00010',
  5: '11111 10000 11110 00001 00001 10001 01110',
  6: '00110 01000 10000 11110 10001 10001 01110',
  7: '11111 00001 00010 00100 01000 01000 01000',
  8: '01110 10001 10001 01110 10001 10001 01110',
  9: '01110 10001 10001 01111 00001 00010 01100',
  '.': '00000 00000 00000 00000 00000 01100 01100',
  '-': '00000 00000 00000 11111 00000 00000 00000',
  ':': '00000 01100 01100 00000 01100 01100 00000',
  '&': '01100 10010 10100 01000 10101 10010 01101',
};

const SCALE = 3, CELL_W = 6, LINE_H = 10, MARGIN = 24;
const PAPER = 0xfa, INK = 0x22;

// receiptPixels draws the receipt: 8-bit greyscale, row-major.
export function receiptPixels(lines = RECEIPT_LINES) {
  const cols = Math.max(...lines.map(l => l.length));
  const width = MARGIN * 2 + cols * CELL_W * SCALE;
  const height = MARGIN * 2 + lines.length * LINE_H * SCALE;
  const pixels = new Uint8Array(width * height).fill(PAPER);
  lines.forEach((line, li) => [...line].forEach((ch, ci) => {
    const glyph = GLYPHS[ch];
    if (!glyph) throw new Error(`no glyph for ${JSON.stringify(ch)}`);
    glyph.split(' ').forEach((row, gy) => [...row].forEach((bit, gx) => {
      if (bit !== '1') return;
      const x0 = MARGIN + (ci * CELL_W + gx) * SCALE, y0 = MARGIN + (li * LINE_H + gy) * SCALE;
      for (let dy = 0; dy < SCALE; dy++) pixels.fill(INK, (y0 + dy) * width + x0, (y0 + dy) * width + x0 + SCALE);
    }));
  }));
  return { width, height, pixels };
}

const CRC_TABLE = Array.from({ length: 256 }, (_, n) => {
  let c = n;
  for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  return c >>> 0;
});
function crc32(buf) {
  let c = 0xffffffff;
  for (const b of buf) c = CRC_TABLE[(c ^ b) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function chunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const body = Buffer.concat([Buffer.from(type, 'latin1'), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(body));
  return Buffer.concat([len, body, crc]);
}

// receiptPng encodes receiptPixels() as a PNG: greyscale, 8 bits, no
// interlace, filter 0 on every row.
export function receiptPng() {
  const { width, height, pixels } = receiptPixels();
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;  // bit depth
  ihdr[9] = 0;  // colour type: greyscale
  const raw = Buffer.alloc((width + 1) * height);
  for (let y = 0; y < height; y++) raw.set(pixels.subarray(y * width, (y + 1) * width), y * (width + 1) + 1);
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', deflateSync(raw, { level: 9 })),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}
