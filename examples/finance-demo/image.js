// image.js: what the page does with an image, as pure functions (no DOM).
//
// An image's fields are not parsed: muster's vision model reads them, through
// <muster-chat>'s readImage(blob) (docs/ui-kit.md), and the page shows them
// as read by AI. app.js calls these; image.test.mjs tests them.

export const IMAGE_TYPES = { png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', webp: 'image/webp', gif: 'image/gif' };
export const IMAGE_BYTES_MAX = 4 * 1024 * 1024; // what readImage takes

// imageType: the image's media type, from the file's own type or else its
// name's extension; '' when it is not one readImage takes.
export function imageType(name, type) {
  if (Object.values(IMAGE_TYPES).includes(type)) return type;
  const ext = String(name || '').toLowerCase().match(/\.([a-z0-9]+)$/);
  return (ext && IMAGE_TYPES[ext[1]]) || '';
}

const VENDOR_MAX = 120;

function isoDate(v) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(v || '').trim());
  if (!m) return '';
  const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]));
  return d.getUTCMonth() === +m[2] - 1 && d.getUTCDate() === +m[3] ? m[0] : '';
}

function amount(v) {
  const s = String(v ?? '').trim();
  return /^-?\d+(\.\d+)?$/.test(s) ? Number(s).toFixed(2) : '';
}

// imageFields turns readImage's answer into a document's fields. Each field
// is kept only in the shape the rest of the page uses (vendor: trimmed, at
// most 120 characters; date: a real YYYY-MM-DD; total: two decimals;
// currency: a three-letter code, upper case), else ''. kind is 'receipt'
// when there is a total, else 'other'. source is always 'ai'.
export function imageFields(result) {
  const r = result || {};
  const fields = {
    vendor: String(r.vendor ?? '').replace(/\s+/g, ' ').trim().slice(0, VENDOR_MAX),
    date: isoDate(r.date),
    total: amount(r.total),
    currency: /^[a-z]{3}$/i.test(String(r.currency ?? '').trim()) ? String(r.currency).trim().toUpperCase() : '',
  };
  return { kind: fields.total ? 'receipt' : 'other', fields, source: 'ai', model: String(r.model ?? '').trim() };
}

// readImageWith asks the chat to read an image once. state is the chat's
// last muster-chat-state detail ({state, message}), or null before the
// first: readImage waits for the chat to open, but a chat that has already
// settled in another state (not set up, not a preview, closed) will not
// open, so that is refused here at once, with the chat's own message.
export function readImageWith(chat, state, blob) {
  if (state && state.state !== 'ready') {
    return Promise.reject(new Error(state.message || `the chat is ${state.state}`));
  }
  return Promise.resolve().then(() => chat.readImage(blob));
}
