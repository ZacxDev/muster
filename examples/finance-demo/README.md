# Finance documents: a muster preview example

A small static web page that reads financial documents in the browser and lets
whoever is looking at it chat about them with muster's own chat. It is meant
to be opened as a muster [preview](../../docs/previews.md), and it shows the
two things the [UI kit](../../docs/ui-kit.md) adds for that: reading PDFs
(`MusterKit.pdf()`) and the `<muster-chat>` element.

- **Upload** PDFs, CSVs and PNG/JPEG images (file picker or drag and drop), or
  press **Load sample documents**.
- **Read**: PDF text is extracted page by page with pdf.js; a CSV is parsed
  (quoted fields included), 50 rows to a page; an image is listed but not read
  (there is no OCR, and no model is asked to read it).
- **Fields**: each document gets a kind (invoice, receipt, bank statement,
  other), vendor, date, total and currency, by fixed rules in
  [`extract.js`](extract.js). Click a document to see its text.
- **Chat**: ask about the documents. The model answers with the page's own
  tools and cites its sources as `[document name, p. N]`.

No build step and no dependencies: plain HTML, CSS and ES modules. The look,
the PDF reader and the chat are loaded live from your muster server.

## Run it locally

```sh
cd examples/finance-demo
python3 -m http.server 8000 --bind 127.0.0.1
```

Open `http://127.0.0.1:8000/?muster=https://your-muster.example` (your muster
server's address). Documents load, are read and listed; the chat shows
"Chat works when this page is opened as a muster preview", because its token
comes from the preview gateway. Without a muster address the page says how to
set one, and only CSVs and images can be read.

The muster address is read from, in order: the `<meta name="muster-url">` in
`index.html`, `window.MUSTER_URL` in [`config.js`](config.js), and the
`?muster=` parameter. The parameter is used only when neither of the others is
set: set `config.js` for any page other people open, so that a link cannot
point the page at another server's scripts.

## Run it as a preview

1. In a **mirrored session** (a tmux window `muster-mirror -preview` watches),
   start the server on a port the host allows in its
   [`previews.json`](../../docs/previews.md#setting-it-up) (the example file
   allows `8000-8099`), bound to loopback:
   `python3 -m http.server 8000 --bind 127.0.0.1`.
2. Set your muster's address in `config.js`.
3. Open it: the session's agent calls `preview_open{port: 8000, label: "Finance documents"}`,
   or the owner presses **Open** on the offer in the session's Preview panel.
4. To let others chat, [share the session](../../docs/mirroring.md#sharing-a-session):
   anyone holding the link can open the preview and chat, with or without a
   muster account ([previews of a shared session](../../docs/previews.md#previews-of-a-shared-session)).

## What the operator configures for the chat

The chat runs on muster's server, on one OpenRouter key muster mints for
preview chats. See [configuration: chat inside a preview](../../docs/configuration.md#chat-inside-a-preview).

| setting | what it is |
|---|---|
| `MUSTER_OPENROUTER_PROVISIONING_KEY_FILE` | the OpenRouter management key's file; the switch. Without it the element says "Chat isn't set up on this server" |
| `MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD` | the USD limit on the minted key (default 5) |
| `MUSTER_PREVIEW_CHAT_DAILY_USD` | the daily cap per preview (default 1) |
| `MUSTER_PREVIEW_CHAT_MODEL` | the model the chat uses |
| `MUSTER_PLUGINS=1`, `MUSTER_PLUGIN_ORIGINS`, `MUSTER_CONNECTOR_ENCRYPTION_KEY` | plugins on, with the preview zone's origins allowed (previews run on the owner's viewer plugin) |

## How the chat's tools work

The page tells the chat about the documents with `chat.setContext({instructions, documents})`,
where `documents` is an **index** only: `{id, name, pages, kind, fields: {vendor, date, total, currency}}`,
never the text. It sends it again whenever the documents change. The model
reads the documents only through four tools, declared with `chat.defineTool`
and run in this page ([`tools.js`](tools.js)):

| tool | answers |
|---|---|
| `search_documents({query, document?})` | up to 8 hits `{document_id, document, page, snippet}`: case-insensitive term matching over page text, snippets of at most 300 characters |
| `get_page({document_id, page})` | that page's text, at most 12 KB (cut with a note) |
| `sum_amounts({filter})` | `{count, total, currency, documents}` for `filter: {kind?, vendor?, currency?, from?, to?}`. Different currencies are never added: several give one group per currency. A bank statement's balance is counted only when `kind` is `bank_statement` |
| `list_documents()` | the index |

## Privacy

The documents stay in the browser tab. Files are read in the page; nothing is
uploaded. muster receives only the index (names and extracted fields), the
questions, and the results of the tools the model calls (a snippet, a page, a
sum). The conversation is stored by muster under the preview owner's account
and ends when the preview closes ([docs/ui-kit.md](../../docs/ui-kit.md#muster-chat)).

## Files and tests

| file | what it is |
|---|---|
| `index.html` | the page, and the loader that links the kit from muster |
| `config.js` | the muster address |
| `app.js` | reading files, the list, the chat's wiring |
| `app.css` | layout only (kit classes do the rest) |
| `extract.js` | the field rules, pure functions |
| `tools.js` | the chat's tools, pure functions |
| `extract.test.mjs`, `tools.test.mjs` | unit tests |
| `samples/` | sample documents (invented names), and `make-samples.mjs`, which writes the PDFs |

```sh
node --test examples/finance-demo/extract.test.mjs examples/finance-demo/tools.test.mjs
node examples/finance-demo/samples/make-samples.mjs   # rewrite the samples
```
