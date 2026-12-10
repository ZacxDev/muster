// app.js: the page. Reads files into documents (extract.js parses PDFs and
// CSVs; muster's vision model reads images through <muster-chat>'s
// readImage, image.js), lists them, and wires muster's chat (<muster-chat>,
// docs/ui-kit.md) to the tools in tools.js. A document's text never leaves
// this page except as a tool's result; an image leaves it only for readImage.

import { extractFields, extractCsv, parseCSV, csvPages, pageText, formatAmount, totalNote } from './extract.js';
import { buildIndex, listDocuments, searchDocuments, getPage, sumAmounts, capResult } from './tools.js';
import { imageType, imageFields, readImageWith, IMAGE_BYTES_MAX } from './image.js';

const SAMPLES = [
  'invoice-brightfield.pdf',
  'invoice-calder-moss.pdf',
  'receipt-harbor-lane.pdf',
  'receipt-tallow-pine.pdf',
  'statement-juniper-ridge.csv',
  'receipt-image.png',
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
// {id, name, size, kind, pages: [text], fields, source, model, status, note, totalNote, url}
// source: 'parsed' (extract.js), 'ai' (read by the vision model) or 'none'
// (an image not read); model: the vision model, for 'ai'; totalNote: why
// the total is blank (ambiguous, or several currencies), else ''; url: an
// image's object URL, for the detail view.
const docs = [];
let selected = null;    // the id shown in #doc-detail
let chat = null;        // the <muster-chat>, once kit.js has defined it
let chatState = null;   // the chat's last muster-chat-state detail, {state, message}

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
  if (imageType(name, file.type)) return 'image';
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
  return { pages: csvPages(rows, CSV_ROWS_PER_PAGE), fields: extractCsv(rows) };
}

// readImage asks muster's vision model, through the chat, to read an image
// once. Images only: a PDF's or a CSV's fields are parsed by extract.js.
async function readImage(file) {
  const type = imageType(file.name, file.type);
  if (file.size > IMAGE_BYTES_MAX) throw new Error('the image is over 4 MiB, the most muster reads');
  if (!(await window.musterKitLoaded)) throw new Error('reading an image needs the muster chat: set the muster server in config.js');
  await customElements.whenDefined('muster-chat');
  const blob = file.type === type ? file : new Blob([file], { type });
  return imageFields(await readImageWith($('#chat'), chatState, blob));
}

async function addFile(file) {
  const type = typeOf(file);
  if (!type) {
    toast(`${file.name}: only PDF, CSV and PNG, JPEG, WebP or GIF files are read.`, 'warning');
    return;
  }
  const image = type === 'image';
  const doc = {
    id: uniqueId(file.name), name: file.name, size: file.size, kind: 'other', pages: [],
    fields: { vendor: '', date: '', total: '', currency: '' }, source: image ? 'none' : 'parsed',
    model: '', status: 'reading', note: '', totalNote: '', url: image ? URL.createObjectURL(file) : '',
  };
  docs.push(doc);
  render();
  try {
    if (image) {
      try {
        const read = await readImage(file);
        Object.assign(doc, { kind: read.kind, fields: read.fields, source: read.source, model: read.model, status: 'done' });
        doc.note = `fields read by AI${read.model ? ` (${read.model})` : ''}: check them against the image`;
      } catch (err) {
        doc.status = 'empty';
        doc.note = `not read by AI: ${String(err && err.message || err)}`;
      }
    } else {
      const { pages, fields } = type === 'pdf' ? await readPdf(file) : await readCsv(file);
      doc.pages = pages;
      doc.kind = fields.kind;
      doc.fields = { vendor: fields.vendor, date: fields.date, total: formatAmount(fields.total), currency: fields.currency };
      doc.totalNote = totalNote(fields);
      doc.status = doc.pages.some(p => p.trim()) ? 'done' : 'empty';
      if (doc.status === 'empty') doc.note = 'no text found (a scanned PDF has none; there is no OCR here)';
      else doc.note = doc.totalNote;
    }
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
      const type = name.endsWith('.pdf') ? 'application/pdf' : name.endsWith('.csv') ? 'text/csv' : imageType(name, '');
      await addFile(new File([blob], name, { type }));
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
// the raw value (the text may be a label, or "—" for none). source, given
// for the four read fields, is its data-source: "parsed", "ai" or "none".
function field(name, label, value, shown = value, source = '') {
  const attrs = { class: 'doc-row__value', 'data-field': name, 'data-value': String(value), text: shown === '' ? '—' : String(shown) };
  if (source) attrs['data-source'] = source;
  return el('span', {}, el('span', { class: 'doc-row__label', text: label }), el('span', attrs));
}

// readFields: the four fields a document's reader fills, marked with its
// source. A blank total with a reason (d.totalNote) shows "unclear" and
// carries the reason in data-note and its tooltip.
function readFields(d) {
  return ['vendor', 'date', 'total', 'currency'].map(name => {
    const why = name === 'total' && d.totalNote;
    const node = field(name, name[0].toUpperCase() + name.slice(1), d.fields[name], why ? 'unclear' : d.fields[name], d.source);
    if (why) {
      const value = node.querySelector('[data-field]');
      value.dataset.note = d.totalNote;
      value.setAttribute('data-mu-tooltip', d.totalNote);
    }
    return node;
  });
}

// aiChip marks a document whose fields were read by muster's vision model.
function aiChip(d) {
  if (d.source !== 'ai') return null;
  return el('span', {
    class: 'mu-chip mu-chip--review', 'data-read-by': 'ai', 'data-model': d.model,
    'data-mu-tooltip': `Read by AI${d.model ? ` (${d.model})` : ''}, not parsed: check it against the image`,
  }, 'Read by AI');
}

function render() {
  const list = $('#doc-list');
  list.replaceChildren(...docs.map(d => {
    const st = STATUS[d.status];
    const chip = el('span', { class: `mu-chip ${st.cls}`, 'data-field': 'status', 'data-value': d.status }, st.text);
    if (d.status === 'reading') chip.prepend(el('span', { class: 'mu-spinner', role: 'status', 'aria-label': 'Reading' }));
    const row = el('button', { type: 'button', class: 'doc-row', 'aria-controls': 'doc-detail' },
      el('span', { class: 'doc-row__head' }, el('span', { class: 'doc-row__name', text: d.name }),
        el('span', { class: 'doc-row__chips' }, aiChip(d), chip)),
      el('span', { class: 'doc-row__fields' },
        field('kind', 'Kind', d.kind, KIND_LABEL[d.kind] || d.kind),
        ...readFields(d),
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
  $('#detail-fields').replaceChildren(...[aiChip(d), ...readFields(d)].filter(Boolean));
  const img = $('#detail-image');
  img.hidden = !d.url;
  if (d.url) { img.src = d.url; img.alt = d.name; } else { img.removeAttribute('src'); img.alt = ''; }
  $('#detail-pages').replaceChildren(...d.pages.map((text, i) =>
    el('section', { 'data-page': String(i + 1) }, el('h3', { text: `Page ${i + 1}` }), el('pre', { text }))));
}

function toast(message, kind = 'info') {
  if (window.MusterKit) window.MusterKit.toast(message, { kind });
  else console.warn(message);
}

// ---- the chat ----------------------------------------------------------------

const INSTRUCTIONS = `You help the person viewing this page with the financial documents they loaded into it: invoices, receipts and bank statements.
The document index lists each document's id, name, page count, kind and fields (vendor, date as yyyy-mm-dd, total, currency, source, and total_note when the total is blank for a reason). fields.source says who read the fields: "parsed" (a PDF's or CSV's, read by simple rules: they can be wrong or blank, so check the document's text with the tools before relying on one), "ai" or "none".
fields.source "ai" means the fields were read from an image by a vision model and may be wrong; the document has no text for the tools to read. Say so whenever you use such a value (sum_amounts marks those documents source "ai" too), and cite it as [<document name>]. "none" means an image that was not read: it has no fields.
You can read the documents only through your tools: search_documents finds passages, get_page reads one page, sum_amounts adds up totals (use it instead of adding numbers yourself; it never adds different currencies together), list_documents returns the index a page at a time (call it again with next_offset while next_offset is not null).
Cite every fact taken from a document as [<document name>, p. <page>], for example [invoice-brightfield.pdf, p. 2].
If the documents do not answer the question, say so. If there are no documents yet, ask the person to upload some or press "Load sample documents".`;

function readable() {
  return docs.filter(d => d.status !== 'reading');
}

function updateContext() {
  if (!chat) return;
  const { documents, omitted } = buildIndex(readable());
  const note = omitted ? `\nThe index leaves out ${omitted} document(s) for size: list_documents (page through it with offset) lists every document, and search_documents and sum_amounts cover every document.` : '';
  chat.setContext({ instructions: INSTRUCTIONS + note, documents });
}

function setupChat() {
  chat = $('#chat');
  // Every result passes capResult: one over muster's 32 KiB would fail the turn.
  const define = (spec, run) => chat.defineTool(spec, input => capResult(run(input)));
  define({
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
  define({
    name: 'get_page',
    description: "Read one page of a document (pages count from 1). Returns {document_id, document, page, pages, text}; text over 12 KB (or over 32 KiB once JSON-escaped) is cut, with a note.",
    input_schema: {
      type: 'object',
      properties: { document_id: { type: 'string' }, page: { type: 'integer', minimum: 1 } },
      required: ['document_id', 'page'],
    },
  }, input => getPage(readable(), input));
  define({
    name: 'sum_amounts',
    description: 'Add up the totals of the documents matching a filter. One currency: {count, total, currency, documents}. Several: {mixed_currencies: true, groups: [one per currency]}; amounts in different currencies are never added together. Each document is {id, name, total, source}; source "ai" means a vision model read it. Bank statements (whose total is a closing balance) are counted only with kind "bank_statement". Totals cover every match; when the documents list is partial, next_offset says where to continue (pass it as offset).',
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
        offset: { type: 'integer', minimum: 0, description: 'Where the documents list starts (a previous next_offset); default 0.' },
      },
    },
  }, input => sumAmounts(readable(), input));
  define({
    name: 'list_documents',
    description: 'The document index, a page at a time: {total_documents, offset, documents, next_offset}, each document its id, name, pages, kind and fields (with source). Every document is listed: while next_offset is not null, call again with offset = next_offset.',
    input_schema: {
      type: 'object',
      properties: {
        offset: { type: 'integer', minimum: 0, description: 'The first document to list; default 0.' },
        limit: { type: 'integer', minimum: 1, maximum: 200, description: 'At most this many; default 200 (fewer when they would not fit).' },
      },
    },
  }, input => listDocuments(readable(), input));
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
  $('#clear-docs').addEventListener('click', () => {
    docs.forEach(d => { if (d.url) URL.revokeObjectURL(d.url); });
    docs.length = 0; selected = null; render(); updateContext();
  });
  $('#detail-close').addEventListener('click', () => { selected = null; render(); });
  document.querySelectorAll('#chat-suggestions [data-ask]').forEach(b =>
    b.addEventListener('click', () => chat && chat.ask(b.dataset.ask)));
  // The element draws its own state message. The page keeps the last state
  // (an image read is refused at once when the chat will not open) and
  // enables its suggestion buttons only when the chat can take a question.
  // Listened for from the start, so no state is missed before setupChat.
  const box = $('#chat');
  box.addEventListener('muster-chat-state', e => {
    chatState = { state: e.detail.state, message: e.detail.message };
    const ready = e.detail.state === 'ready';
    document.querySelectorAll('#chat-suggestions [data-ask]').forEach(b => { b.disabled = !ready; });
    box.closest('.chat-col').dataset.chatState = e.detail.state;
  });
}

wire();
render();
if (await window.musterKitLoaded) {
  await customElements.whenDefined('muster-chat');
  setupChat();
} else {
  $('#kit-notice').hidden = false;
}
