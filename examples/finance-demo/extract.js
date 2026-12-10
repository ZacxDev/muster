// extract.js: deterministic field extraction from a document's text.
//
// Pure functions, no DOM: the page (app.js) and the unit tests
// (extract.test.mjs) both import this file. Every rule is written out next to
// the function that applies it; change a rule and its test together.

// ---- amounts -----------------------------------------------------------------

// parseAmount reads one amount written either way round:
//   "1,234.56" and "1.234,56" are both 1234.56.
// Rules, in order:
//   - currency codes and symbols, spaces and a leading "+" are ignored; a
//     leading "-" or surrounding parentheses make it negative;
//   - with both "," and "." present, the LAST one is the decimal mark and the
//     other is a thousands separator;
//   - with only ",": it is the decimal mark when it appears once and is
//     followed by one or two digits ("12,5", "1240,00"); otherwise it
//     separates thousands ("1,234", "1,234,567");
//   - with only ".": it is the decimal mark when it appears once ("18.75",
//     "1.5"); more than once it separates thousands ("1.234.567").
// Returns a number, or null when the text holds no amount.
export function parseAmount(text) {
  if (text == null) return null;
  let s = String(text).trim();
  let negative = false;
  if (/^\(.*\)$/.test(s)) { negative = true; s = s.slice(1, -1); }
  s = s.replace(/\b(USD|EUR|GBP|CAD)\b/gi, '').replace(/[$€£\s+]/g, '');
  if (s.startsWith('-')) { negative = !negative; s = s.slice(1); }
  if (!/^\d[\d.,]*$/.test(s)) return null;
  const lastComma = s.lastIndexOf(',');
  const lastDot = s.lastIndexOf('.');
  let normal;
  if (lastComma >= 0 && lastDot >= 0) {
    const decimal = lastComma > lastDot ? ',' : '.';
    const thousands = decimal === ',' ? '.' : ',';
    normal = s.split(thousands).join('').replace(decimal, '.');
  } else if (lastComma >= 0) {
    const once = s.indexOf(',') === lastComma;
    normal = once && /,\d{1,2}$/.test(s) ? s.replace(',', '.') : s.split(',').join('');
  } else if (lastDot >= 0) {
    normal = s.indexOf('.') === lastDot ? s : s.split('.').join('');
  } else {
    normal = s;
  }
  const n = Number(normal);
  if (!Number.isFinite(n)) return null;
  return negative ? -n : n;
}

// AMOUNT_RE finds amount-looking tokens in a line: digits grouped by
// thousands separators with an optional decimal part ("1.240,00",
// "2,500.00"), or plain digits with an optional decimal part ("412.50").
const AMOUNT_RE = /-?\d{1,3}(?:[.,]\d{3})+(?:[.,]\d{1,2})?(?!\d)|-?\d+(?:[.,]\d{1,2})?(?!\d)/g;

// formatAmount writes an amount with two decimals and no separators ("1240.00").
export function formatAmount(n) {
  return n == null ? '' : (Math.round(n * 100) / 100).toFixed(2);
}

// ---- dates -------------------------------------------------------------------

const MONTHS = ['january', 'february', 'march', 'april', 'may', 'june', 'july',
  'august', 'september', 'october', 'november', 'december'];

function iso(y, m, d) {
  y = Number(y); m = Number(m); d = Number(d);
  if (m < 1 || m > 12 || d < 1) return null;
  const days = new Date(Date.UTC(y, m, 0)).getUTCDate();
  if (d > days) return null;
  return `${String(y).padStart(4, '0')}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`;
}

// findDate returns the FIRST date in the text, normalised to ISO yyyy-mm-dd.
// Accepted forms: "2026-03-02" (ISO), "15/03/2026" (day/month/year) and
// "March 9, 2026" or "Mar 9, 2026" (an English month name or its first three
// letters). An impossible date ("31/02/2026") is skipped. Returns '' if none.
export function findDate(text) {
  const re = /\b(\d{4})-(\d{2})-(\d{2})\b|\b(\d{1,2})\/(\d{1,2})\/(\d{4})\b|\b([A-Za-z]{3,9})\.?\s+(\d{1,2}),?\s+(\d{4})\b/g;
  let m;
  while ((m = re.exec(String(text || ''))) !== null) {
    let out = null;
    if (m[1]) out = iso(m[1], m[2], m[3]);
    else if (m[4]) out = iso(m[6], m[5], m[4]);
    else {
      const name = m[7].toLowerCase();
      const month = MONTHS.findIndex(full => full === name || (name.length === 3 && full.startsWith(name)));
      if (month >= 0) out = iso(m[9], month + 1, m[8]);
    }
    if (out) return out;
  }
  return '';
}

// ---- kind, vendor, total, currency ------------------------------------------

const KINDS = [
  { kind: 'invoice', re: /\binvoice\b/i },
  { kind: 'receipt', re: /\breceipt\b/i },
  { kind: 'bank_statement', re: /\bstatement\b/i },
];

// detectKind: the kind whose keyword (INVOICE, RECEIPT, STATEMENT, any case)
// appears EARLIEST in the text wins, since a document names itself near the
// top. No keyword: 'other'.
export function detectKind(text) {
  let best = { kind: 'other', at: Infinity };
  for (const k of KINDS) {
    const m = k.re.exec(String(text || ''));
    if (m && m.index < best.at) best = { kind: k.kind, at: m.index };
  }
  return best.kind;
}

const VENDOR_LABEL = /^\s*(?:from|vendor|merchant|seller)\s*:\s*(.+?)\s*$/i;
const KIND_WORD_ONLY = /^\s*(?:invoice|receipt|(?:bank\s+|account\s+)?statement|tax\s+invoice)\s*$/i;

// detectVendor: a line labelled "From:", "Vendor:", "Merchant:" or "Seller:"
// wins; otherwise the first non-empty line that is not just the document's
// kind ("INVOICE", "RECEIPT", "Statement"). Returns '' if there is none.
export function detectVendor(lines) {
  for (const line of lines) {
    const m = VENDOR_LABEL.exec(line);
    if (m) return m[1];
  }
  for (const line of lines) {
    const t = line.trim();
    if (t && !KIND_WORD_ONLY.test(t)) return t;
  }
  return '';
}

const TOTAL_LINE = /\b(?:total|amount\s+due|balance\s+due)\b/i;

// detectTotal: among lines mentioning TOTAL, AMOUNT DUE or BALANCE DUE (any
// case; "Subtotal" does not count), the LAST line that carries an amount
// gives the total, and of that line's amounts the last one. Returns null if
// there is none.
export function detectTotal(lines) {
  let total = null;
  for (const line of lines) {
    if (!TOTAL_LINE.test(line)) continue;
    const amounts = (line.match(AMOUNT_RE) || []).map(parseAmount).filter(n => n != null);
    if (amounts.length) total = amounts[amounts.length - 1];
  }
  return total;
}

// detectCurrency: an ISO code (USD, EUR, GBP, CAD) anywhere in the text wins,
// the first one found; else a symbol: € is EUR, £ is GBP, $ is USD. Returns
// '' if there is neither.
export function detectCurrency(text) {
  const s = String(text || '');
  const code = /\b(USD|EUR|GBP|CAD)\b/.exec(s);
  if (code) return code[1];
  if (s.includes('€')) return 'EUR';
  if (s.includes('£')) return 'GBP';
  if (s.includes('$')) return 'USD';
  return '';
}

// extractFields reads a text document (its pages' text, in order) into
// {kind, vendor, date, total, currency}; total is a number or null.
export function extractFields(pages) {
  const text = pages.join('\n');
  const lines = text.split(/\r?\n/);
  return {
    kind: detectKind(text),
    vendor: detectVendor(lines),
    date: findDate(text),
    total: detectTotal(lines),
    currency: detectCurrency(text),
  };
}

// pageText turns pdf.js text items (page.getTextContent().items) into lines:
// items on the same baseline (their y, rounded) form one line, left to right,
// and lines run top to bottom. The rules above read lines, so this matters:
// joining every item with a space would put the whole page on one line.
export function pageText(items) {
  const rows = new Map();
  for (const it of items) {
    if (!it || typeof it.str !== 'string' || it.str.trim() === '') continue;
    const y = Math.round(it.transform ? it.transform[5] : 0);
    if (!rows.has(y)) rows.set(y, []);
    rows.get(y).push({ x: it.transform ? it.transform[4] : 0, s: it.str });
  }
  return [...rows.entries()]
    .sort((a, b) => b[0] - a[0])
    .map(([, parts]) => parts.sort((a, b) => a.x - b.x).map(p => p.s).join(' ').replace(/\s+/g, ' ').trim())
    .join('\n');
}

// ---- CSV ---------------------------------------------------------------------

// parseCSV reads CSV text into rows of cells. A field may be quoted with ",
// and inside quotes a comma or a line break is part of the field and "" is a
// literal quote. Blank lines are dropped.
export function parseCSV(text) {
  const rows = [];
  let row = [], field = '', quoted = false;
  const s = String(text || '');
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (quoted) {
      if (c === '"' && s[i + 1] === '"') { field += '"'; i++; }
      else if (c === '"') quoted = false;
      else field += c;
    } else if (c === '"') quoted = true;
    else if (c === ',') { row.push(field); field = ''; }
    else if (c === '\n' || c === '\r') {
      if (c === '\r' && s[i + 1] === '\n') i++;
      row.push(field); field = '';
      if (row.some(f => f.trim() !== '')) rows.push(row);
      row = [];
    } else field += c;
  }
  row.push(field);
  if (row.some(f => f.trim() !== '')) rows.push(row);
  return rows;
}

// extractCsv reads parsed CSV rows. The header is the first row with an
// "Amount" cell; rows above it are a preamble. Rules:
//   - kind: 'bank_statement' when the header also has a "Balance" column or
//     the text says STATEMENT; otherwise detectKind over the text;
//   - vendor: the first non-empty preamble cell (the bank's name), else '';
//   - date: the LAST transaction date (the statement's closing date);
//   - total: the balance (or amount) of a row described as "Closing balance"
//     when there is one; otherwise the sum of the Amount column;
//   - currency: a "Currency" column's value, else detectCurrency over the text.
export function extractCsv(rows) {
  const text = rows.map(r => r.join(',')).join('\n');
  const headerAt = rows.findIndex(r => r.some(c => /^\s*amount\s*$/i.test(c)));
  if (headerAt < 0) return { ...extractFields([text]), header: -1 };
  const header = rows[headerAt].map(c => c.trim().toLowerCase());
  const col = name => header.indexOf(name);
  const cAmount = col('amount'), cBalance = col('balance'), cDate = col('date');
  const cDesc = header.findIndex(h => h === 'description' || h === 'details' || h === 'memo');
  const cCurrency = col('currency');
  const body = rows.slice(headerAt + 1);

  let vendor = '';
  for (const r of rows.slice(0, headerAt)) {
    const cell = r.find(c => c.trim() !== '');
    if (cell) { vendor = cell.trim(); break; }
  }

  let date = '';
  if (cDate >= 0) for (const r of body) { const d = findDate(r[cDate]); if (d) date = d; }

  let total = null;
  const closing = cDesc >= 0 ? body.find(r => /closing\s+balance/i.test(r[cDesc] || '')) : undefined;
  if (closing) {
    total = parseAmount(cBalance >= 0 && closing[cBalance] ? closing[cBalance] : closing[cAmount]);
  } else {
    let cents = 0, any = false;
    for (const r of body) {
      const n = parseAmount(r[cAmount]);
      if (n != null) { cents += Math.round(n * 100); any = true; }
    }
    total = any ? cents / 100 : null;
  }

  let currency = '';
  if (cCurrency >= 0) currency = (body.find(r => (r[cCurrency] || '').trim()) || [])[cCurrency] || '';
  currency = currency.trim().toUpperCase() || detectCurrency(text);

  const kind = cBalance >= 0 || /\bstatement\b/i.test(text) ? 'bank_statement' : detectKind(text);
  return { kind, vendor, date, total, currency, header: headerAt };
}
