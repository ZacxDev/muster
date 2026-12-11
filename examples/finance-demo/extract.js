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

// AMOUNT_RE finds amount-looking tokens in a line (after DATE_TOKENS are
// blanked out): digits grouped by thousands separators with an optional
// decimal part ("1.240,00", "2,500.00"), or plain digits with an optional
// decimal part ("412.50"), optionally after a currency code or symbol. Rules:
//   - a token must not touch a letter, digit, "." or "," before it, and a "-"
//     counts as a minus sign only when no letter or digit is right before it:
//     "INV-0042" holds no amount, "Total: -$412.50" is negative;
//   - "(412.50)", parentheses around the number alone, is negative
//     (accounting style); "($15.00)" is not (it is usually a conversion);
//   - the number must not run on into another digit ("412.505" is no amount).
// Groups: 1 and 3 a minus sign, 4 "(", 5 the number, 6 ")".
const AMOUNT_RE = /(?<![\w.,-])(-\s*)?((?:USD|EUR|GBP|CAD)\s*|[$€£]\s*)?(-\s*)?(\(\s*)?(\d{1,3}(?:[.,]\d{3})+(?:[.,]\d{1,2})?|\d+(?:[.,]\d{1,2})?)(?![.,]?\d)(\s*\))?/gi;

// DATE_TOKENS are blanked out of a line before its amounts are read, so a
// date or a time is never taken for an amount: 2026-04-01, 2026/04/01,
// 01/04/2026, 1.4.26, 01-04-2026, "March 9, 2026", "9 March 2026", 08:41.
const MONTH = '(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\\.?';
const DATE_TOKENS = [
  /\b\d{4}[-/.]\d{1,2}[-/.]\d{1,2}\b/g,
  /\b\d{1,2}[-/.]\d{1,2}[-/.]\d{2,4}\b/g,
  new RegExp(`\\b${MONTH}\\s+\\d{1,2}(?:st|nd|rd|th)?,?\\s+\\d{4}\\b`, 'gi'),
  new RegExp(`\\b\\d{1,2}(?:st|nd|rd|th)?\\s+${MONTH},?\\s+\\d{4}\\b`, 'gi'),
  /\b\d{1,2}:\d{2}(?::\d{2})?\b/g,
];

// amountTokens lists a line's amounts as {num, negative}: num is the number
// as written ("1.234", "412.50"), with no sign or currency.
function amountTokens(line) {
  let s = String(line || '');
  for (const re of DATE_TOKENS) s = s.replace(re, ' ');
  return [...s.matchAll(AMOUNT_RE)].map(m => ({
    num: m[5],
    negative: Boolean(m[1] || m[3] || (m[4] && m[6])),
  }));
}

// AMBIGUOUS: one separator followed by exactly three digits ("1.234",
// "1,234") is a thousands separator or a decimal mark: alone, it cannot be told.
const AMBIGUOUS = /^\d{1,3}[.,]\d{3}$/;

// decimalMark: the document's decimal mark, from its amounts that show it:
// both separators ("1.234,56": the last one), or one separator followed by
// one or two digits ("412.50", "240,00"). Returns '.' or ',', or '' when no
// amount shows it or amounts show both.
function decimalMark(lines) {
  const seen = new Set();
  for (const line of lines) {
    for (const { num } of amountTokens(line)) {
      const lastComma = num.lastIndexOf(','), lastDot = num.lastIndexOf('.');
      if (lastComma >= 0 && lastDot >= 0) seen.add(lastComma > lastDot ? ',' : '.');
      else if (/[.,]\d{1,2}$/.test(num)) seen.add(num.includes(',') ? ',' : '.');
    }
  }
  return seen.size === 1 ? [...seen][0] : '';
}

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
// COUNT_LINE: a total that counts things, not money ("Total items: 3").
const COUNT_LINE = /\btotal\s+(?:number\s+of\s+)?(?:items?|qty|quantity|pages?|units?|lines?|count|pieces?|pcs|articles?)\b/i;

// readTotal: among lines mentioning TOTAL, AMOUNT DUE or BALANCE DUE (any
// case; "Subtotal" does not count, nor a line counting things such as
// "Total items: 3"), the LAST line that carries an amount gives the total,
// and of that line's amounts the last one (AMOUNT_RE says what an amount is;
// a date is not one). A total written "1.234" or "1,234" is read with the
// document's decimal mark (decimalMark): when the document's other amounts
// use "," as the decimal mark, "1.234" is 1234; when they use ".", "1,234"
// is 1234. Otherwise (no amount shows the mark, or the total would have
// three decimals) it is ambiguous: total null, and `ambiguous` says why.
// Returns {total, ambiguous}; ambiguous is '' when it is not.
export function readTotal(lines) {
  let last = null;
  for (const line of lines) {
    if (!TOTAL_LINE.test(line) || COUNT_LINE.test(line)) continue;
    const tokens = amountTokens(line);
    if (tokens.length) last = tokens[tokens.length - 1];
  }
  if (!last) return { total: null, ambiguous: '' };
  let n;
  if (AMBIGUOUS.test(last.num)) {
    const sep = last.num.includes(',') ? ',' : '.';
    const mark = decimalMark(lines);
    const why = mark ? `with "${mark}" as the document's decimal mark it would have three decimals`
      : 'no other amount in the document shows which mark is the decimal';
    if (!mark || mark === sep) {
      return { total: null, ambiguous: `"${last.num}" could be ${last.num.replace(sep, '')} or ${last.num.replace(',', '.')}: ${why}` };
    }
    n = Number(last.num.replace(sep, ''));
  } else {
    n = parseAmount(last.num);
  }
  return { total: last.negative ? -n : n, ambiguous: '' };
}

// detectTotal: readTotal's total, a number or null.
export function detectTotal(lines) {
  return readTotal(lines).total;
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
// {kind, vendor, date, total, currency}; total is a number or null. When the
// total is ambiguous (readTotal) it is null and `ambiguous` says why.
export function extractFields(pages) {
  const text = pages.join('\n');
  const lines = text.split(/\r?\n/);
  const { total, ambiguous } = readTotal(lines);
  return {
    kind: detectKind(text),
    vendor: detectVendor(lines),
    date: findDate(text),
    total,
    currency: detectCurrency(text),
    ...(ambiguous ? { ambiguous } : {}),
  };
}

// totalNote says why a document's total is blank, when its fields say:
// an ambiguous total, or a CSV whose amounts are in several currencies.
// Returns '' otherwise.
export function totalNote(fields) {
  if (fields.ambiguous) return `total left blank: ${fields.ambiguous}`;
  if (fields.totals) {
    const list = fields.totals.map(t => `${t.currency || 'no currency'} ${formatAmount(t.total)}`).join(', ');
    return `total left blank: the amounts are in ${fields.totals.length} currencies (${list}), not added together`;
  }
  return '';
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
//   - currency: a "Currency" column's value (the closing balance row's, when
//     that gives the total), else detectCurrency over the text;
//   - several currencies: when the total is a sum and the Currency column
//     holds more than one value, amounts in different currencies are never
//     added: total is null, currency '', and `totals` lists
//     {currency, total} per currency, in the order they first appear (a row
//     with a blank Currency cell counts under '').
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

  const curOf = r => (cCurrency >= 0 ? (r[cCurrency] || '') : '').trim().toUpperCase();
  const kind = cBalance >= 0 || /\bstatement\b/i.test(text) ? 'bank_statement' : detectKind(text);
  let total = null;
  let currency = curOf(body.find(r => curOf(r)) || []);
  const closing = cDesc >= 0 ? body.find(r => /closing\s+balance/i.test(r[cDesc] || '')) : undefined;
  if (closing) {
    total = parseAmount(cBalance >= 0 && closing[cBalance] ? closing[cBalance] : closing[cAmount]);
    currency = curOf(closing) || currency;
  } else {
    const cents = new Map(); // currency -> cents
    for (const r of body) {
      const n = parseAmount(r[cAmount]);
      if (n == null) continue;
      const c = curOf(r);
      cents.set(c, (cents.get(c) || 0) + Math.round(n * 100));
    }
    const named = [...cents.keys()].filter(Boolean);
    if (named.length > 1) {
      const totals = [...cents].map(([c, v]) => ({ currency: c, total: v / 100 }));
      return { kind, vendor, date, total: null, currency: '', totals, header: headerAt };
    }
    if (cents.size) total = [...cents.values()].reduce((a, b) => a + b, 0) / 100;
  }
  currency = currency || detectCurrency(text);
  return { kind, vendor, date, total, currency, header: headerAt };
}

// csvPages turns parsed CSV rows into the document's page texts: each row's
// cells trimmed (trailing empty cells dropped) and joined with " | ",
// `perPage` rows to a page.
export function csvPages(rows, perPage = 50) {
  const lines = rows.map(r => {
    const cells = r.map(c => c.trim());
    while (cells.length > 1 && cells[cells.length - 1] === '') cells.pop();
    return cells.join(' | ');
  });
  const pages = [];
  for (let i = 0; i < lines.length; i += perPage) pages.push(lines.slice(i, i + perPage).join('\n'));
  return pages;
}
