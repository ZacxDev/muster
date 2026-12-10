// tools.js: the chat's tools, as pure functions over the page's documents.
//
// No DOM: app.js declares each one to <muster-chat> with defineTool, and
// tools.test.mjs tests them. A document here is
//   {id, name, kind, pages: [text, ...], fields: {vendor, date, total, currency}}
// where fields.total is a string with two decimals ("412.50") or ''. An
// image has no pages; its fields, if any, were read by AI (image.js).

export const SNIPPET_MAX = 300;          // characters in a search snippet
export const SEARCH_HITS_MAX = 8;        // hits search_documents returns
export const PAGE_BYTES_MAX = 12 * 1024; // UTF-8 bytes of page text get_page returns
export const INDEX_BYTES_MAX = 44 * 1024; // the index setContext sends (muster allows 48 KiB)

const bytes = s => new TextEncoder().encode(s).length;

// buildIndex is what the chat is told about the documents: never their text.
// Documents past INDEX_BYTES_MAX are left out (and counted in `omitted`).
export function buildIndex(docs) {
  const documents = [];
  let size = 2, omitted = 0;
  for (const d of docs) {
    const entry = { id: d.id, name: d.name, pages: d.pages.length, kind: d.kind, fields: { ...d.fields } };
    const n = bytes(JSON.stringify(entry)) + 1;
    if (size + n > INDEX_BYTES_MAX) { omitted++; continue; }
    size += n;
    documents.push(entry);
  }
  return { documents, omitted };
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
// (higher score first, then document order, then page order). `document`
// (an id or a name) limits the search to that document.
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
  return { hits: hits.slice(0, SEARCH_HITS_MAX).map(h => h.hit) };
}

// getPage returns one page's text (pages count from 1), cut to
// PAGE_BYTES_MAX bytes with a note when it is longer. An image has no pages:
// asking for one says so.
export function getPage(docs, { document_id, page } = {}) {
  const d = findDoc(docs, document_id);
  if (!d) throw new Error(`no document ${JSON.stringify(document_id)}`);
  if (!d.pages.length) throw new Error(`${d.name} has no text (an image: its fields in the index are all there is)`);
  const n = Number(page);
  if (!Number.isInteger(n) || n < 1 || n > d.pages.length) {
    throw new Error(`${d.name} has pages 1 to ${d.pages.length}`);
  }
  let text = d.pages[n - 1];
  const out = { document_id: d.id, document: d.name, page: n, pages: d.pages.length };
  const encoded = new TextEncoder().encode(text);
  if (encoded.length > PAGE_BYTES_MAX) {
    text = new TextDecoder().decode(encoded.slice(0, PAGE_BYTES_MAX)).replace(/�+$/, '');
    out.note = `truncated: the page is ${encoded.length} bytes, this is the first ${PAGE_BYTES_MAX}`;
  }
  out.text = text;
  return out;
}

// sumAmounts adds up documents' totals. filter: {kind, vendor, currency,
// from, to}: kind and currency match exactly (any case), vendor is a
// case-insensitive substring, from/to are inclusive ISO dates (a document with
// no date is left out when either is given). Documents with no total are
// skipped, and so are bank statements unless kind is 'bank_statement': a
// statement's total is a balance, not money spent, so it must not be added
// to invoices. Amounts in different currencies are never added together: one
// currency gives {count, total, currency, documents}; several give
// {mixed_currencies: true, groups: [that, per currency], note}.
export function sumAmounts(docs, { filter } = {}) {
  const f = filter || {};
  const kind = f.kind ? String(f.kind).toLowerCase() : '';
  const groups = new Map();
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
    if (!groups.has(cur)) groups.set(cur, { cents: 0, documents: [] });
    const g = groups.get(cur);
    g.cents += Math.round(Number(total) * 100);
    g.documents.push({ id: d.id, name: d.name, total });
  }
  const out = [...groups].map(([currency, g]) => ({
    count: g.documents.length, total: (g.cents / 100).toFixed(2), currency, documents: g.documents,
  }));
  if (out.length === 0) return { count: 0, total: '0.00', currency: f.currency ? String(f.currency).toUpperCase() : '', documents: [] };
  if (out.length === 1) return out[0];
  return { mixed_currencies: true, groups: out, note: 'Totals are per currency; amounts in different currencies are not added together.' };
}
