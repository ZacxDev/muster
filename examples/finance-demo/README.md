# Finance documents: a muster preview example

A small static web page that reads financial documents in the browser and lets
whoever is looking at it chat about them with muster's own chat. It is meant
to be opened as a muster [preview](../../docs/previews.md), and it shows the
things the [UI kit](../../docs/ui-kit.md) adds for that: reading PDFs
(`MusterKit.pdf()`), the `<muster-chat>` element, and its `readImage()`.

- **Upload** PDFs, CSVs and PNG, JPEG, WebP or GIF images (file picker or drag
  and drop), or press **Load sample documents**.
- **Read**: PDF text is extracted page by page with pdf.js; a CSV is parsed
  (quoted fields included), 50 rows to a page. An image is sent once to
  muster's vision model through the chat (`chat.readImage`), which reads its
  vendor, date, total and currency; it has no text.
- **Fields**: each document gets a kind (invoice, receipt, bank statement,
  other), vendor, date, total and currency. A PDF's or CSV's are parsed by
  fixed rules in [`extract.js`](extract.js); a total that cannot be told
  (`1.234` with no other amount showing the decimal mark, or a CSV in several
  currencies) is left blank and the row and detail say why. An image's are read by AI and
  shown so: a **Read by AI** chip on its row and in its detail (the model's
  name in its tooltip), and its kind is receipt when a total was read, else
  other. When the chat cannot open (for example "Chat isn't set up on this
  server") the image stays unread and its detail says why. Click a document
  to see its text, or its image.
- **Chat**: ask about the documents. The model answers with the page's own
  tools and cites its sources as `[document name, p. N]`.

No build step and no dependencies: plain HTML, CSS and ES modules. The look,
the PDF reader and the chat are loaded live from your muster server.

## Run it locally

1. Put your muster server's address in [`config.js`](config.js):
   `window.MUSTER_URL = 'https://your-muster.example';`. It is the page's only
   source for it (there is no address parameter, so a link cannot point the
   page at another server's scripts).
2. Serve the folder:

   ```sh
   cd examples/finance-demo
   python3 -m http.server 8000 --bind 127.0.0.1
   ```

3. Open `http://127.0.0.1:8000/`. PDFs and CSVs load, are read and listed;
   the chat shows "Chat works when this page is opened as a muster preview",
   because its token comes from the preview gateway, so images stay unread.
   Without a muster address the page says how to set one, and only CSVs can
   be read.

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
| `MUSTER_PREVIEW_CHAT_VISION_MODEL` | the model that reads an uploaded image (`readImage`), on the same key and daily cap |
| `MUSTER_PLUGINS=1`, `MUSTER_PLUGIN_ORIGINS`, `MUSTER_CONNECTOR_ENCRYPTION_KEY` | plugins on, with the preview zone's origins allowed (previews run on the owner's viewer plugin) |

## How the chat's tools work

The page tells the chat about the documents with `chat.setContext({instructions, documents})`,
where `documents` is an **index** only: `{id, name, pages, kind, fields: {vendor, date, total, currency, source, total_note?}}`,
never the text (at most 200 documents and 48 KiB, muster's limits). It sends it again whenever the documents change.
`fields.source` says who read the fields: `parsed`, `ai` (an image read by
the vision model, which `sum_amounts` counts and marks `source: "ai"`) or
`none`. The model reads the documents only through four tools, declared with `chat.defineTool`
and run in this page ([`tools.js`](tools.js)). Every result is at most 32 KiB
JSON-encoded (muster's limit for a tool result): a longer one is paginated or cut, with a note.

| tool | answers |
|---|---|
| `search_documents({query, document?})` | up to 8 hits `{document_id, document, page, snippet}`: case-insensitive term matching over page text, snippets of at most 300 characters |
| `get_page({document_id, page})` | that page's text, at most 12 KB (cut with a note) |
| `sum_amounts({filter, offset?})` | `{count, total, currency, documents}` for `filter: {kind?, vendor?, currency?, from?, to?}` (dates `yyyy-mm-dd`, anything else refused). Different currencies are never added: several give one group per currency. A bank statement's balance is counted only when `kind` is `bank_statement`. Totals cover every match; a partial documents list has `next_offset` |
| `list_documents({offset?, limit?})` | the index, every document, a page at a time: `{total_documents, offset, documents, next_offset}` |

## Privacy

The documents stay in the browser tab. PDFs and CSVs are read in the page and
never uploaded. An image is sent once to muster, which has its vision model
read it and does not keep it. Otherwise muster receives only the index (names
and fields), the questions, and the results of the tools the model calls (a
snippet, a page, a sum). The conversation is stored by muster under the preview owner's account
and ends when the preview closes ([docs/ui-kit.md](../../docs/ui-kit.md#muster-chat)).

## Files and tests

| file | what it is |
|---|---|
| `index.html` | the page, and the loader that links the kit from muster |
| `config.js` | the muster address |
| `app.js` | reading files, the list, the chat's wiring |
| `app.css` | layout only (kit classes do the rest) |
| `extract.js` | the field rules for PDFs and CSVs, pure functions |
| `image.js` | an image's read-by-AI fields, pure functions |
| `tools.js` | the chat's tools, pure functions |
| `extract.test.mjs`, `image.test.mjs`, `tools.test.mjs` | unit tests (CI runs them) |
| `samples/` | sample documents (invented names); `make-samples.mjs` writes them, the receipt image drawn by `make-image.mjs` |

```sh
node --test examples/finance-demo/extract.test.mjs examples/finance-demo/image.test.mjs examples/finance-demo/tools.test.mjs
node examples/finance-demo/samples/make-samples.mjs   # rewrite the samples
```
