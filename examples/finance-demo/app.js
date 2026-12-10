// app.js: the page. Reads files into documents (extract.js), lists them, and
// wires muster's chat (<muster-chat>, docs/ui-kit.md) to the tools in tools.js.
// A document's text never leaves this page except as a tool's result.

import { extractFields, extractCsv, parseCSV, pageText, formatAmount } from './extract.js';
import { buildIndex, searchDocuments, getPage, sumAmounts } from './tools.js';

const SAMPLES = [
  'invoice-brightfield.pdf',
  'invoice-calder-moss.pdf',
  'receipt-harbor-lane.pdf',
  'receipt-tallow-pine.pdf',
  'statement-juniper-ridge.csv',
];
const CSV_ROWS_PER_PAGE = 50;
const KIND_LABEL = { invoice: 'Invoice', receipt: 'Receipt', bank_statement: 'Bank statement', other: 'Other' };
const STATUS = {
  reading: { cls: 'mu-chip--progress', text: 'Reading' },
  done: { cls: 'mu-chip--complete', text: 'Read' },
  empty: { cls: 'mu-chip--warning', text: 'No text' },
  error: { cls: 'mu-chip--error', text: 'Failed' },
};

const $ = sel => document.querySelector(sel);
const docs = [];        // {id, name, size, kind, pages: [text], fields, status, note}
let selected = null;    // the id shown in #doc-detail
let chat = null;        // the <muster-chat>, once kit.js has defined it

// ---- reading files -----------------------------------------------------------

function uniqueId(name) {
  const base = name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'document';
  let id = base, n = 2;
  while (docs.some(d => d.id === id)) id = `${base}-${n++}`;
  return id;
}

function typeOf(file) {
  const name = file.name.toLowerCase();
  if (file.type === 'application/pdf' || name.endsWith('.pdf')) return 'pdf';
  if (file.type === 'text/csv' || name.endsWith('.csv')) return 'csv';
  if (/^image\/(png|jpeg)$/.test(file.type) || /\.(png|jpe?g)$/.test(name)) return 'image';
  return '';
}

async function readPdf(file) {
  if (!window.MusterKit) throw new Error('Reading a PDF needs the muster UI kit: set the muster server (see the notice above).');
  const pdfjs = await window.MusterKit.pdf();
  const doc = await pdfjs.getDocument({ data: new Uint8Array(await file.arrayBuffer()) }).promise;
  const pages = [];
  for (let n = 1; n <= doc.numPages; n++) {
    const page = await doc.getPage(n);
    pages.push(pageText((await page.getTextContent()).items));
  }
  return { pages, fields: extractFields(pages) };
}

async function readCsv(file) {
  const rows = parseCSV(await file.text());
  const lines = rows.map(r => {
    const cells = r.map(c => c.trim());
    while (cells.length > 1 && cells[cells.length - 1] === '') cells.pop();
    return cells.join(' | ');
  });
  const pages = [];
  for (let i = 0; i < lines.length; i += CSV_ROWS_PER_PAGE) pages.push(lines.slice(i, i + CSV_ROWS_PER_PAGE).join('\n'));
  return { pages, fields: extractCsv(rows) };
}

async function addFile(file) {
  const type = typeOf(file);
  if (!type) {
    toast(`${file.name}: only PDF, CSV, PNG and JPEG files are read.`, 'warning');
    return;
  }
  const doc = {
    id: uniqueId(file.name), name: file.name, size: file.size, kind: 'other', pages: [],
    fields: { vendor: '', date: '', total: '', currency: '' }, status: 'reading', note: '',
  };
  docs.push(doc);
  render();
  try {
    if (type === 'image') {
      doc.note = 'image: no text extracted';
    } else {
      const { pages, fields } = type === 'pdf' ? await readPdf(file) : await readCsv(file);
      doc.pages = pages;
      doc.kind = fields.kind;
      doc.fields = { vendor: fields.vendor, date: fields.date, total: formatAmount(fields.total), currency: fields.currency };
    }
    doc.status = doc.pages.some(p => p.trim()) ? 'done' : 'empty';
    if (doc.status === 'empty' && !doc.note) doc.note = 'no text found (a scanned PDF has none; there is no OCR here)';
  } catch (err) {
    doc.status = 'error';
    doc.note = String(err && err.message || err);
  }
  render();
  updateContext();
}

async function addFiles(files) {
  for (const f of files) await addFile(f);
}

async function loadSamples() {
  const btn = $('#load-samples');
  btn.disabled = true;
  try {
    for (const name of SAMPLES) {
      if (docs.some(d => d.name === name)) continue;
      const res = await fetch(`samples/${name}`);
      if (!res.ok) { toast(`samples/${name}: HTTP ${res.status}`, 'error'); continue; }
      const blob = await res.blob();
      await addFile(new File([blob], name, { type: name.endsWith('.pdf') ? 'application/pdf' : 'text/csv' }));
    }
  } finally {
    btn.disabled = false;
  }
}

// ---- drawing -----------------------------------------------------------------

function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') node.className = v;
    else if (k === 'text') node.textContent = v;
    else node.setAttribute(k, v);
  }
  for (const c of children) if (c) node.append(c);
  return node;
}

// field draws one labelled value. data-field names it and data-value holds
// the raw value (the text may be a label, or "—" for none).
function field(name, label, value, shown = value) {
  return el('span', {},
    el('span', { class: 'doc-row__label', text: label }),
    el('span', { class: 'doc-row__value', 'data-field': name, 'data-value': String(value), text: shown === '' ? '—' : String(shown) }));
}

function render() {
  const list = $('#doc-list');
  list.replaceChildren(...docs.map(d => {
    const st = STATUS[d.status];
    const chip = el('span', { class: `mu-chip ${st.cls}`, 'data-field': 'status', 'data-value': d.status }, st.text);
    if (d.status === 'reading') chip.prepend(el('span', { class: 'mu-spinner', role: 'status', 'aria-label': 'Reading' }));
    const row = el('button', { type: 'button', class: 'doc-row', 'aria-controls': 'doc-detail' },
      el('span', { class: 'doc-row__head' }, el('span', { class: 'doc-row__name', text: d.name }), chip),
      el('span', { class: 'doc-row__fields' },
        field('kind', 'Kind', d.kind, KIND_LABEL[d.kind] || d.kind),
        field('vendor', 'Vendor', d.fields.vendor),
        field('date', 'Date', d.fields.date),
        field('total', 'Total', d.fields.total),
        field('currency', 'Currency', d.fields.currency),
        field('pages', 'Pages', d.pages.length)));
    row.addEventListener('click', () => {
      selected = d.id;
      render();
      $('#doc-detail').scrollIntoView({ block: 'nearest' }); // below the list on a phone
    });
    return el('li', { 'data-doc-id': d.id, 'aria-current': String(d.id === selected) }, row);
  }));
  $('#doc-empty').hidden = docs.length > 0;
  renderDetail();
}

function renderDetail() {
  const d = docs.find(x => x.id === selected);
  const box = $('#doc-detail');
  box.hidden = !d;
  if (!d) return;
  box.dataset.docId = d.id;
  $('#detail-title').textContent = d.name;
  $('#detail-note').textContent = [`${(d.size / 1024).toFixed(1)} KB`, d.note].filter(Boolean).join(' · ');
  $('#detail-pages').replaceChildren(...d.pages.map((text, i) =>
    el('section', { 'data-page': String(i + 1) }, el('h3', { text: `Page ${i + 1}` }), el('pre', { text }))));
}

function toast(message, kind = 'info') {
  if (window.MusterKit) window.MusterKit.toast(message, { kind });
  else console.warn(message);
}

// ---- the chat ----------------------------------------------------------------

const INSTRUCTIONS = `You help the person viewing this page with the financial documents they loaded into it: invoices, receipts and bank statements.
The document index lists each document's id, name, page count, kind and fields (vendor, date as yyyy-mm-dd, total, currency). The fields were read by simple rules and can be wrong or blank: check a document's text with the tools before relying on a field.
You can read the documents only through your tools: search_documents finds passages, get_page reads one page, sum_amounts adds up totals (use it instead of adding numbers yourself; it never adds different currencies together), list_documents returns the index.
Cite every fact taken from a document as [<document name>, p. <page>], for example [invoice-brightfield.pdf, p. 2].
If the documents do not answer the question, say so. If there are no documents yet, ask the person to upload some or press "Load sample documents".`;

function readable() {
  return docs.filter(d => d.status !== 'reading');
}

function updateContext() {
  if (!chat) return;
  const { documents, omitted } = buildIndex(readable());
  const note = omitted ? `\nThe index leaves out ${omitted} document(s) for size; search_documents and list_documents still cover every document.` : '';
  chat.setContext({ instructions: INSTRUCTIONS + note, documents });
}

function setupChat() {
  chat = $('#chat');
  chat.defineTool({
    name: 'search_documents',
    description: 'Find passages in the documents by case-insensitive term matching. Returns up to 8 hits, best first, each {document_id, document, page, snippet}. Cite a hit as [document, p. page].',
    input_schema: {
      type: 'object',
      properties: {
        query: { type: 'string', description: 'Words to look for; a page matching more of them ranks higher.' },
        document: { type: 'string', description: 'Optional: a document id or name, to search only that document.' },
      },
      required: ['query'],
    },
  }, input => searchDocuments(readable(), input));
  chat.defineTool({
    name: 'get_page',
    description: "Read one page of a document (pages count from 1). Returns {document_id, document, page, pages, text}; text over 12 KB is cut, with a note.",
    input_schema: {
      type: 'object',
      properties: { document_id: { type: 'string' }, page: { type: 'integer', minimum: 1 } },
      required: ['document_id', 'page'],
    },
  }, input => getPage(readable(), input));
  chat.defineTool({
    name: 'sum_amounts',
    description: 'Add up the totals of the documents matching a filter. One currency: {count, total, currency, documents}. Several: {mixed_currencies: true, groups: [one per currency]}; amounts in different currencies are never added together. Bank statements (whose total is a closing balance) are counted only with kind "bank_statement".',
    input_schema: {
      type: 'object',
      properties: {
        filter: {
          type: 'object',
          properties: {
            kind: { type: 'string', enum: ['invoice', 'receipt', 'bank_statement', 'other'] },
            vendor: { type: 'string', description: 'Part of the vendor name, any case.' },
            currency: { type: 'string', description: 'A code such as USD or EUR.' },
            from: { type: 'string', description: 'First date, yyyy-mm-dd, inclusive.' },
            to: { type: 'string', description: 'Last date, yyyy-mm-dd, inclusive.' },
          },
        },
      },
    },
  }, input => sumAmounts(readable(), input));
  chat.defineTool({
    name: 'list_documents',
    description: 'The document index: each document id, name, pages, kind and fields.',
    input_schema: { type: 'object', properties: {} },
  }, () => buildIndex(readable()).documents);

  // The element draws its own state message; the page only enables its
  // suggestion buttons when the chat can take a question.
  chat.addEventListener('muster-chat-state', e => {
    const ready = e.detail.state === 'ready';
    document.querySelectorAll('#chat-suggestions [data-ask]').forEach(b => { b.disabled = !ready; });
    chat.closest('.chat-col').dataset.chatState = e.detail.state;
  });
  updateContext();
}

// ---- start -------------------------------------------------------------------

function wire() {
  const input = $('#file-input');
  input.addEventListener('change', () => { addFiles([...input.files]); input.value = ''; });
  const zone = $('#drop-zone');
  zone.addEventListener('dragover', e => { e.preventDefault(); zone.classList.add('is-over'); });
  zone.addEventListener('dragleave', () => zone.classList.remove('is-over'));
  zone.addEventListener('drop', e => {
    e.preventDefault();
    zone.classList.remove('is-over');
    addFiles([...e.dataTransfer.files]);
  });
  $('#load-samples').addEventListener('click', loadSamples);
  $('#clear-docs').addEventListener('click', () => { docs.length = 0; selected = null; render(); updateContext(); });
  $('#detail-close').addEventListener('click', () => { selected = null; render(); });
  document.querySelectorAll('#chat-suggestions [data-ask]').forEach(b =>
    b.addEventListener('click', () => chat && chat.ask(b.dataset.ask)));
}

wire();
render();
if (await window.musterKitLoaded) {
  await customElements.whenDefined('muster-chat');
  setupChat();
} else {
  $('#kit-notice').hidden = false;
}
