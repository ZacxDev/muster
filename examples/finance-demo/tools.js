// tools.js: the chat's tools, as pure functions over the page's documents.
//
// No DOM: app.js declares each one to <muster-chat> with defineTool, and
// tools.test.mjs tests them. A document here is
//   {id, name, kind, pages: [text, ...], fields: {vendor, date, total, currency},
//    source, totalNote}
// where fields.total is a string with two decimals ("412.50") or ''; source
// is 'parsed' (extract.js), 'ai' (read by muster's vision model) or 'none'
// (an image not read), and totalNote (optional) says why a total is blank.
// An image has no pages; its fields, if any, were read by AI (image.js).

export const SNIPPET_MAX = 300;          // characters in a search snippet
export const SEARCH_HITS_MAX = 8;        // hits search_documents returns
export const PAGE_BYTES_MAX = 12 * 1024; // UTF-8 bytes of page text get_page returns
export const INDEX_BYTES_MAX = 44 * 1024; // the index setContext sends (muster allows 48 KiB)
export const INDEX_DOCS_MAX = 200;       // documents setContext may send (muster allows 200)
export const RESULT_BYTES_MAX = 32 * 1024; // a tool result, JSON-encoded (muster's MaxToolResultBytes)
export const LIST_LIMIT_MAX = 200;       // documents one list_documents call returns
const VENDOR_MAX = 120;                  // characters of a vendor in the index

const bytes = s => new TextEncoder().encode(s).length;

// resultBytes: what a tool's result weighs when it reaches muster: the
// UTF-8 bytes of its JSON encoding (a string is sent as it is). Escapes
// count: a control character is six bytes ("\u0001").
export function resultBytes(v) {
  return bytes(typeof v === 'string' ? v : JSON.stringify(v));
}

// serverJsonBytes: the bytes muster's server (Go's encoding/json) measures
// for v: it also writes <, > and & as six-byte escapes (not 1 byte), and
// U+2028 and U+2029 escaped (6 bytes, not 3).
function serverJsonBytes(v) {
  const s = JSON.stringify(v);
  let extra = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c === 0x3c || c === 0x3e || c === 0x26) extra += 5; // < > &
    else if (c === 0x2028 || c === 0x2029) extra += 3;
  }
  return bytes(s) + extra;
}

// fitCount: the largest k in [0, n] for which build(k) is at most
// RESULT_BYTES_MAX bytes encoded (resultBytes grows with k).
function fitCount(n, build) {
  let lo = 0, hi = n;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    if (resultBytes(build(mid)) <= RESULT_BYTES_MAX) lo = mid; else hi = mid - 1;
  }
  return lo;
}

// capResult is the last guard on every tool's result (app.js wraps each
// tool in it): a result over RESULT_BYTES_MAX encoded would fail the whole
// chat turn, so it is replaced by a small one that says so. The tools below
// fit their results themselves; this only catches what they missed.
export function capResult(v) {
  const n = resultBytes(v);
  if (n <= RESULT_BYTES_MAX) return v;
  return { truncated: true, note: `the result was ${n} bytes, over the ${RESULT_BYTES_MAX} a tool may return: ask for less (one document, a smaller limit)` };
}

function sourceOf(d) {
  return d.source || (d.pages.length ? 'parsed' : 'none');
}

// indexEntry: what the chat is told about one document: never its text.
// Everything but id, name, pages and kind is in `fields`, as strings
// (muster keeps only those five keys): source says who read the fields
// ('parsed', 'ai' or 'none'), total_note (when there is one) why the total
// is blank. A vendor is cut to 120 characters.
export function indexEntry(d) {
  const f = d.fields || {};
  const vendor = String(f.vendor || '');
  const fields = {
    vendor: vendor.length > VENDOR_MAX ? vendor.slice(0, VENDOR_MAX - 1) + '…' : vendor,
    date: f.date || '', total: f.total || '', currency: f.currency || '', source: sourceOf(d),
  };
  if (d.totalNote) fields.total_note = d.totalNote;
  return { id: d.id, name: d.name, pages: d.pages.length, kind: d.kind, fields };
}

// buildIndex is the index setContext sends. Documents past INDEX_DOCS_MAX,
// or past INDEX_BYTES_MAX as muster's server measures it, are left out (and
// counted in `omitted`).
export function buildIndex(docs) {
  const documents = [];
  let size = 2, omitted = 0;
  for (const d of docs) {
    const entry = indexEntry(d);
    const n = serverJsonBytes(entry) + 1;
    if (documents.length >= INDEX_DOCS_MAX || size + n > INDEX_BYTES_MAX) { omitted++; continue; }
    size += n;
    documents.push(entry);
  }
  return { documents, omitted };
}

function checkCount(name, v, min, max) {
  const n = Number(v);
  if (!Number.isInteger(n) || n < min || n > max) throw new Error(`${name} must be a whole number from ${min} to ${max}`);
  return n;
}

// listDocuments: the index, a page at a time. Every document is in it (none
// is left out for size): entries from `offset` (default 0), at most `limit`
// (default and most LIST_LIMIT_MAX), as many as fit in RESULT_BYTES_MAX.
// Returns {total_documents, offset, documents, next_offset}: next_offset is
// where the next call starts, or null at the end, and `note` says so when
// there is more.
export function listDocuments(docs, { offset = 0, limit = LIST_LIMIT_MAX } = {}) {
  const start = checkCount('offset', offset, 0, Math.max(0, docs.length));
  const max = checkCount('limit', limit, 1, LIST_LIMIT_MAX);
  const entries = docs.slice(start, start + max).map(indexEntry);
  const build = k => {
    const next = start + k < docs.length ? start + k : null;
    const out = { total_documents: docs.length, offset: start, documents: entries.slice(0, k), next_offset: next };
    if (next != null) out.note = `documents ${start + 1} to ${start + k} of ${docs.length}: call list_documents with offset ${next} for the rest`;
    return out;
  };
  const k = fitCount(entries.length, build);
  if (k === 0 && entries.length) throw new Error(`document ${start + 1} is too large to list`);
  return build(k);
}

// findDoc finds a document by its id or, failing that, its exact name.
export function findDoc(docs, ref) {
  if (ref == null || ref === '') return null;
  const r = String(ref);
  return docs.find(d => d.id === r) || docs.find(d => d.name === r) || null;
}

// snippet: at most SNIPPET_MAX characters of flat (whitespace-collapsed)
// text around position `at`, with an ellipsis where it was cut.
function snippet(flat, at) {
  const start = Math.max(0, at - 120);
  let s = flat.slice(start, start + SNIPPET_MAX);
  if (start > 0) s = '…' + s.slice(1);
  if (start + SNIPPET_MAX < flat.length) s = s.slice(0, -1) + '…';
  return s;
}

// searchDocuments: case-insensitive term matching. The query is split on
// whitespace; a page scores one point per distinct term it contains, pages
// with no term are skipped, and the best SEARCH_HITS_MAX pages are returned
// (higher score first, then document order, then page order), fewer if they
// would not fit in RESULT_BYTES_MAX (then `note` says so). `document` (an id
// or a name) limits the search to that document.
export function searchDocuments(docs, { query, document } = {}) {
  const terms = [...new Set(String(query || '').toLowerCase().split(/\s+/).filter(Boolean))];
  if (!terms.length) throw new Error('query is empty');
  let pool = docs;
  if (document) {
    const d = findDoc(docs, document);
    if (!d) throw new Error(`no document ${JSON.stringify(document)}`);
    pool = [d];
  }
  const hits = [];
  pool.forEach((d, di) => d.pages.forEach((text, pi) => {
    const flat = text.replace(/\s+/g, ' ');
    const lower = flat.toLowerCase();
    let score = 0, first = -1;
    for (const t of terms) {
      const at = lower.indexOf(t);
      if (at < 0) continue;
      score++;
      if (first < 0 || at < first) first = at;
    }
    if (score) hits.push({ score, di, pi, hit: { document_id: d.id, document: d.name, page: pi + 1, snippet: snippet(flat, first) } });
  }));
  hits.sort((a, b) => b.score - a.score || a.di - b.di || a.pi - b.pi);
  const best = hits.slice(0, SEARCH_HITS_MAX).map(h => h.hit);
  const build = k => (k < best.length
    ? { hits: best.slice(0, k), note: `${best.length - k} more hit(s) left out for size: search one document, or more words` }
    : { hits: best });
  return build(fitCount(best.length, build));
}

// getPage returns one page's text (pages count from 1), cut to
// PAGE_BYTES_MAX bytes of text, and further so that the whole result is at
// most RESULT_BYTES_MAX bytes JSON-encoded (control characters escape to six
// bytes each), with a note when it is cut. An image has no pages: asking for
// one says so.
export function getPage(docs, { document_id, page } = {}) {
  const d = findDoc(docs, document_id);
  if (!d) throw new Error(`no document ${JSON.stringify(document_id)}`);
  if (!d.pages.length) throw new Error(`${d.name} has no text (an image: its fields in the index are all there is)`);
  const n = Number(page);
  if (!Number.isInteger(n) || n < 1 || n > d.pages.length) {
    throw new Error(`${d.name} has pages 1 to ${d.pages.length}`);
  }
  let text = d.pages[n - 1];
  const base = { document_id: d.id, document: d.name, page: n, pages: d.pages.length };
  const encoded = new TextEncoder().encode(text);
  let note = '';
  if (encoded.length > PAGE_BYTES_MAX) {
    text = new TextDecoder().decode(encoded.slice(0, PAGE_BYTES_MAX)).replace(/�+$/, '');
    note = `truncated: the page is ${encoded.length} bytes, this is the first ${PAGE_BYTES_MAX}`;
  }
  const full = text;
  const build = k => {
    let t = full.slice(0, k);
    if (/[\uD800-\uDBFF]$/.test(t)) t = t.slice(0, -1); // never half a character
    const cut = k < full.length;
    const out = { ...base };
    if (cut) out.note = `truncated: the page is ${encoded.length} bytes, this is the first ${bytes(t)} (its text escapes to more than the ${RESULT_BYTES_MAX} bytes a tool result may hold)`;
    else if (note) out.note = note;
    out.text = t;
    return out;
  };
  return build(fitCount(full.length, build));
}

// isoDate: is v a real date written yyyy-mm-dd?
function isoDate(v) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(v));
  if (!m) return false;
  const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]));
  return d.getUTCMonth() === +m[2] - 1 && d.getUTCDate() === +m[3];
}

// sumAmounts adds up documents' totals. filter: {kind, vendor, currency,
// from, to}: kind and currency match exactly (any case), vendor is a
// case-insensitive substring, from/to are inclusive dates written yyyy-mm-dd
// (anything else is refused; a document with no date is left out when either
// is given). Documents with no total are skipped, and so are bank statements
// unless kind is 'bank_statement': a statement's total is a balance, not
// money spent, so it must not be added to invoices. Amounts in different
// currencies are never added together: one currency gives {count, total,
// currency, documents}; several give {mixed_currencies: true, groups: [that,
// per currency], note}. Each listed document is {id, name, total, source}
// (source: 'ai' when muster's vision model read it).
// The totals and counts always cover every matching document; the documents
// listed are those from `offset` (default 0) that fit in RESULT_BYTES_MAX.
// When the list is partial, `next_offset` (null at the end) and `documents_note`
// say where the rest starts; offset counts matching documents in page order.
export function sumAmounts(docs, { filter, offset = 0 } = {}) {
  const f = filter || {};
  for (const k of ['from', 'to']) {
    if (f[k] != null && f[k] !== '' && !isoDate(f[k])) {
      throw new Error(`filter.${k} must be a date written yyyy-mm-dd (like 2026-03-01), not ${JSON.stringify(f[k])}`);
    }
  }
  const kind = f.kind ? String(f.kind).toLowerCase() : '';
  const groups = new Map();
  const matches = [];
  for (const d of docs) {
    const { vendor, date, total, currency } = d.fields;
    if (total === '' || total == null) continue;
    if (kind ? d.kind !== kind : d.kind === 'bank_statement') continue;
    if (f.currency && (currency || '').toUpperCase() !== String(f.currency).toUpperCase()) continue;
    if (f.vendor && !(vendor || '').toLowerCase().includes(String(f.vendor).toLowerCase())) continue;
    if ((f.from || f.to) && !date) continue;
    if (f.from && date < f.from) continue;
    if (f.to && date > f.to) continue;
    const cur = currency || 'unknown';
    if (!groups.has(cur)) groups.set(cur, { cents: 0, count: 0 });
    const g = groups.get(cur);
    g.cents += Math.round(Number(total) * 100);
    g.count++;
    matches.push({ cur, doc: { id: d.id, name: d.name, total, source: sourceOf(d) } });
  }
  if (matches.length === 0) return { count: 0, total: '0.00', currency: f.currency ? String(f.currency).toUpperCase() : '', documents: [] };
  const start = checkCount('offset', offset, 0, matches.length);
  const build = k => {
    const listed = matches.slice(start, start + k);
    const out = [...groups].map(([currency, g]) => ({
      count: g.count, total: (g.cents / 100).toFixed(2), currency,
      documents: listed.filter(m => m.cur === currency).map(m => m.doc),
    }));
    const res = out.length === 1 ? out[0]
      : { mixed_currencies: true, groups: out, note: 'Totals are per currency; amounts in different currencies are not added together.' };
    const next = start + k < matches.length ? start + k : null;
    if (start > 0 || next != null) {
      res.next_offset = next;
      res.documents_note = `the totals cover all ${matches.length} documents; listed: ${start + 1} to ${start + k}` +
        (next != null ? `; call sum_amounts again with offset ${next} for the rest` : '');
    }
    return res;
  };
  return build(fitCount(matches.length - start, build));
}
