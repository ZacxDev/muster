# Finance documents example: notes for an agent

You may be asked (by the session's owner, or a guest the session is shared
with) to change this page while it runs as a muster preview. Read
[README.md](README.md) first for what it does.

## Files

| file | change it to |
|---|---|
| `index.html` | change the page's structure; it also holds the loader that links the UI kit from muster (leave the loader alone) |
| `app.css` | change layout (grid, flex, spacing) only |
| `app.js` | change how files are read, how the list draws, or the chat's tools and instructions |
| `extract.js` | change a field rule (pure functions, no DOM) |
| `tools.js` | change what a tool answers (pure functions, no DOM) |
| `extract.test.mjs`, `tools.test.mjs` | the tests for the two files above |
| `samples/make-samples.mjs` | change the sample documents (then run it) |
| `config.js` | the muster server's address |

Keep these ids and attributes: the browser tests use them. `#file-input`,
`#load-samples`, `#doc-list` with one `[data-doc-id]` per document holding
`[data-field="kind"|"vendor"|"date"|"total"|"currency"|"pages"|"status"]`
(each with the raw value in `data-value`), `#doc-detail`, `#chat`.

## Add or change a field rule

1. Edit the rule in `extract.js` and its comment, which states the rule.
2. Add a case to `extract.test.mjs` with a literal expected value, and check
   it fails before your change.
3. If a sample document changes, change it in `samples/make-samples.mjs`, run
   it, and update the sample's case in the test.

## Add a tool

1. Write the tool as a pure function in `tools.js`, with a test in `tools.test.mjs`.
2. Declare it in `setupChat()` in `app.js` with `chat.defineTool({name, description, input_schema}, run)`.
   `run` gets the input and returns a string or a JSON value; a throw is a failed call.
3. Keep results small (a tool result is at most 32 KiB) and cite-able: return
   `document` (the name) and `page` with anything taken from a document, so the
   model can cite `[name, p. N]`.
4. At most 16 tools. Mention a new tool in `INSTRUCTIONS` if the model needs to know when to use it.

## Test

```sh
node --test examples/finance-demo/extract.test.mjs examples/finance-demo/tools.test.mjs
```

## Serve and re-open the preview

The page is static files, so an edit shows on the next reload: no restart is
needed. If the server stopped, start it again from this folder, on a port the
host's `previews.json` allows, bound to loopback:

```sh
python3 -m http.server 8000 --bind 127.0.0.1
```

Then call `preview_open{port: 8000, label: "Finance documents"}` (it is also
offered to the owner automatically), and tell the person it is ready on the
session's page in muster: no URL is returned, so do not make one up.

## Constraints

- No build step and no dependencies: plain HTML, CSS and ES modules. No npm
  packages, no bundler, no external CDN. The UI kit, pdf.js and the chat come
  from the muster server, through `kit.js`; never copy or vendor them.
- Style with the kit's `mu-*` classes; `app.css` is for layout and uses the
  `--mu-*` tokens for any colour.
- Never put document text in `chat.setContext`: it takes the index only
  (`{id, name, pages, kind, fields}`, at most 48 KiB). Text reaches the model
  only through the tools.
- Never ask a model to read a document for the page (no OCR or extraction by
  model): the field rules stay deterministic.
- Invented names only, in samples and tests: no real companies or people.
