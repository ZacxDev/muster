# Finance documents example: notes for an agent

What the page is, how to run it and how to configure it are in
[README.md](README.md). This file is only what you need to change it safely.

## Files

| file | change it to |
|---|---|
| `index.html` | change the page's structure; leave the loader that links the UI kit from muster alone |
| `app.css` | change layout (grid, flex, spacing) only |
| `app.js` | change how files are read, how the list and the detail draw, or the chat's tools and instructions |
| `extract.js` | change a field rule for PDFs and CSVs (pure functions, no DOM) |
| `image.js` | change how a `readImage` answer becomes an image's fields (pure functions, no DOM) |
| `tools.js` | change what a tool answers (pure functions, no DOM) |
| `*.test.mjs` | the tests for the three files above; CI runs all three |
| `samples/make-samples.mjs`, `samples/make-image.mjs` | change the sample documents, then run `make-samples.mjs` |
| `config.js` | the muster server's address: the page's only source for it |

Keep these ids and attributes: the browser tests use them. `#file-input`,
`#load-samples`, `#doc-list` with one `[data-doc-id]` per document holding
`[data-field="kind"|"vendor"|"date"|"total"|"currency"|"pages"|"status"]`
(each with the raw value in `data-value`; vendor, date, total and currency
also carry `data-source`: `parsed`, `ai` or `none`), the
`[data-read-by="ai"]` chip (with `data-model`), `#doc-detail` with
`#detail-note` and `#detail-fields`, and `#chat`.

## Rules

- **Fields have one of two sources, and the page says which.** A PDF's or
  CSV's fields come from the rules in `extract.js` (`data-source="parsed"`).
  An image's come from muster's vision model through `chat.readImage`
  (`data-source="ai"`) and stay marked **Read by AI** wherever they are shown.
  Never show a model's reading as parsed, and never send a PDF or CSV to
  `readImage`.
- **Never call a model from the page except through `<muster-chat>`**
  (questions, tools, `readImage`): no other API, key or OCR.
- **Never put document text in `chat.setContext`**: it takes the index only
  (`{id, name, pages, kind, fields}`, at most 48 KiB and 200 documents;
  `fields` values are strings). muster keeps no other key, so anything else
  the model must see (`source`, `total_note`) goes in `fields`. Text reaches
  the model only through the tools.
- No build step and no dependencies: plain HTML, CSS and ES modules. No npm
  packages, no bundler, no external CDN. The UI kit, pdf.js and the chat come
  from the muster server through `kit.js`; never copy or vendor them.
- Style with the kit's `mu-*` classes; `app.css` is for layout and uses the
  `--mu-*` tokens for any colour.
- Invented names only, in samples and tests: no real companies or people.

## Add or change a field rule

1. Edit the rule in `extract.js` (or `image.js`) and its comment, which states the rule.
2. Add a case to its test with a literal expected value, and check it fails
   before your change.
3. If a sample document changes, change it in `samples/`, run
   `make-samples.mjs`, and update the sample's case in the test (the tests
   check the committed samples against the generator).

## Add a tool

1. Write the tool as a pure function in `tools.js`, with a test in `tools.test.mjs`.
2. Declare it in `setupChat()` in `app.js` with `chat.defineTool({name, description, input_schema}, run)`.
   `run` gets the input and returns a string or a JSON value; a throw is a failed call.
3. Keep results small: a tool result is at most 32 KiB **JSON-encoded** (escapes
   count) or the whole turn fails. Fit it with `fitCount` and paginate or cut
   with a note; `setupChat` wraps every tool in `capResult` as a last guard. And cite-able: return
   `document` (the name) and `page` with anything taken from a document, so the
   model can cite `[name, p. N]`.
4. At most 16 tools. Mention a new tool in `INSTRUCTIONS` if the model needs to know when to use it.
