# The plugin UI kit

muster serves a small, versioned UI kit so a plugin's own page (an
[app tab](plugins.md#app-tab), a [server app](plugins.md#server-apps), a viewer)
looks like muster and follows the server's theme. The kit is three files and a
stylesheet of tokens, all under one versioned path:

| URL | what it is |
|---|---|
| `/ui-kit/v1/kit.css` | the theme's tokens, then every component class below |
| `/ui-kit/v1/theme.css` | the theme's tokens alone (for a page that styles itself) |
| `/ui-kit/v1/icons.svg` | the icon sprite: one `<symbol>` per [icon](#icons) |
| `/ui-kit/v1/kit.js` | the [behaviours](#kitjs): tooltips, toggles, focus trap, sheets, menus, toasts, and the [`<muster-chat>`](#muster-chat) element |
| `/ui-kit/v1/pdf.mjs`, `/ui-kit/v1/pdf.worker.mjs` | the [PDF reader](#reading-pdfs) (pdf.js), loaded by `MusterKit.pdf()` (added in 1.3) |

Link the kit **live**, from the muster server the plugin belongs to, and do not
copy it into your build:

```html
<link rel="stylesheet" href="https://muster.example.test/ui-kit/v1/kit.css">
<script src="https://muster.example.test/ui-kit/v1/kit.js" defer></script>
```

A theme an admin saves reaches the plugin on its next page load, with no
rebuild and no redeploy.

## Versioning

- **`v1` is additive only.** A token, a class, a modifier, an icon id, a
  `kit.js` function or option may be **added** to `v1`. None is ever removed,
  renamed, or given a different meaning, and a class keeps the element
  structure it documents here.
- **A breaking change is `v2`**, served beside `v1` at `/ui-kit/v2/`. `v1`
  keeps being served. A plugin moves when it chooses to.
- **Pin the major version, not a build.** The URL names the major version only.
  What is behind it changes with muster releases (additions) and with the
  server's theme.
- `MusterKit.version` is the full kit version (`1.<minor>.<patch>`), for a
  plugin that wants to feature-test an addition.

## What the responses carry

The kit holds nothing about any person. It is the same bytes for every caller,
signed in or not, and muster reads no session and no cookie to serve it.

| header | value |
|---|---|
| `Content-Type` | `text/css; charset=utf-8`, `image/svg+xml`, `text/javascript; charset=utf-8` |
| `ETag` | the first 16 hex digits of a sha256 over the response body. The theme is part of `kit.css` and `theme.css`, so a theme change is a new ETag |
| `Cache-Control` | `?v=<the current etag>`: `public, max-age=31536000, immutable`. No `v`, or any other `v`: `no-cache` (the current bytes, revalidated every time; the ETag answers that with a `304`) |
| `Cross-Origin-Resource-Policy` | `cross-origin`, so a page that sets `Cross-Origin-Embedder-Policy: require-corp` can still load it |
| `X-Content-Type-Options` | `nosniff` |

A plugin links the files unversioned, so every load revalidates and a new theme
shows at once. muster's own pages link the versioned URL.

**No CORS, on purpose** (with one exception: the [PDF reader](#reading-pdfs)'s
two files). A `<link rel="stylesheet">` and a `<script src>`
need no CORS header, so any page can use the kit, whether or not its origin
is in the server's `MUSTER_PLUGIN_ORIGINS`. Nothing in the kit has to be read
from script: `kit.js` carries the icon sprite inside itself and puts it in
the page (a browser will not draw `<use href>` from another origin, so a
separate `icons.svg` would need CORS). muster sends no
`Access-Control-Allow-Origin` for the kit, to anyone. `icons.svg` is still
served, for a page on muster's own origin or a tool that wants the sprite as
a file.

### Your page's Content-Security-Policy

If your page sets a CSP, add muster's origin to:

- `style-src` (kit.css),
- `script-src` (kit.js),
- `img-src` (the [brand images](branding.md)).

`kit.js` makes no request of its own. Two features you opt into do:

- `MusterKit.pdf()` imports muster's `pdf.mjs` and fetches `pdf.worker.mjs`:
  add muster's origin to `script-src` and `connect-src`, and `blob:` to
  `worker-src`;
- [`<muster-chat>`](#muster-chat) asks your page's own origin for a chat token
  (`'self'` in `connect-src`) and frames muster: add muster's origin to
  `frame-src`.

```
Content-Security-Policy: default-src 'self'; style-src 'self' https://muster.example.test;
  script-src 'self' https://muster.example.test; img-src 'self' https://muster.example.test
```

## Tokens

The theme is a set of CSS custom properties on `:root`. Colour tokens are RGB
**channels**, not a colour, so an opacity can be applied:

```css
.my-thing { color: rgb(var(--mu-text)); background: rgb(var(--mu-accent) / .15); }
```

The kit is dark only (muster is). `kit.css` sets `color-scheme: dark`.

### Colour

| token | meaning |
|---|---|
| `--mu-bg` | the page background, the lowest surface |
| `--mu-s1` | a card, a panel, a sheet: one step above the page |
| `--mu-s2` | a raised element on a card: a menu, a hovered row, a secondary button |
| `--mu-s3` | the highest surface: a pressed or selected element on `s2` |
| `--mu-line` | a decorative hairline between regions (not a control's edge) |
| `--mu-edge` | a control's boundary: an input's or a secondary button's outline (3:1 on `bg` and `s1`) |
| `--mu-text` | body text and headings (4.5:1 on every surface) |
| `--mu-text2` | secondary text (4.5:1 on every surface) |
| `--mu-muted` | the least emphasis that is still text: hints, timestamps (4.5:1 on every surface) |
| `--mu-accent` | the brand colour: primary buttons, links, the selected state, a speaking tile's ring (4.5:1 on every surface) |
| `--mu-on-accent` | text and icons on an `accent` fill (4.5:1) |
| `--mu-focus` | the keyboard focus ring (3:1 on `bg`, `s1`, `s2`) |
| `--mu-danger` | destructive actions: delete, leave the call (3:1 on `s1`) |
| `--mu-on-danger` | text and icons on a `danger` fill (4.5:1) |
| `--mu-st-<status>-fg` | a status's label and glyph (4.5:1 on its own `-bg`, 3:1 on `s1`) |
| `--mu-st-<status>-bg` | a status's chip fill |

`<status>` is one of `open`, `progress`, `review`, `complete`, `error`,
`warning`, `running`: 14 tokens.

The contrast ratios in this table are **checked**: a theme that breaks any of
them cannot be saved ([the theme](#the-theme)).

### Shape, type and motion

| token | value in v1 | meaning |
|---|---|---|
| `--mu-radius-sm` | `.375rem` | inputs, buttons, chips' inner elements |
| `--mu-radius-md` | `.5rem` | menus, toasts, tiles |
| `--mu-radius-lg` | `1rem` | cards and sheets |
| `--mu-radius-full` | `9999px` | pills, avatars, icon buttons |
| `--mu-font-sans` | the system UI stack | all text |
| `--mu-font-mono` | the system monospace stack | code, ids |
| `--mu-dur-fast` | `120ms` | a press, a hover, a toggle |
| `--mu-dur-base` | `200ms` | a menu, a tooltip, a toast in |
| `--mu-dur-slow` | `200ms` | a sheet or dialog in or out |
| `--mu-ease-standard` | `cubic-bezier(.2, 0, 0, 1)` | something that moves and stays |
| `--mu-ease-enter` | `cubic-bezier(0, 0, 0, 1)` | something arriving |
| `--mu-ease-exit` | `cubic-bezier(.3, 0, 1, 1)` | something leaving |

**Reduced motion.** Under `prefers-reduced-motion: reduce`, `kit.css` sets the
three `--mu-dur-*` tokens to `0ms`, so every kit transition is instant; the
spinner stops turning and draws a still ring; a speaking tile's ring does not
pulse. Use the duration tokens in your own transitions and you inherit the
rule. `kit.js` reads the same media query and never animates a scroll.

## Components

Every class is prefixed `mu-`. A modifier is `--name`; a part is `__name`. Every
control draws its focus ring (`--mu-focus`) on `:focus-visible`, and is at least
44 × 44 px except where a `--sm` modifier says otherwise.

### Matching muster's own

The kit draws what muster's own pages draw. muster has several button styles;
the kit matches the family its account, admin and sign-in pages share, which
is also the most used one. These pairs are **locked by a browser test**
(`e2e/tests/ui-kit-parity.spec.ts`, at a phone's size and a desktop's): the
computed font size, line height, weight, padding, corner radius, border,
ring, colours and height must be equal, and the test fails when either side
changes.

| kit | muster's own |
|---|---|
| primary button, `mu-btn--primary` | the Account page's **Sign out** (`rounded-md bg-accent px-3 py-2 text-base font-semibold`) |
| secondary button, `mu-btn--secondary` | the branding section's **Reset logo** (`rounded-md bg-bg px-3 py-2 text-base font-semibold ring-1 ring-inset ring-edge`) |
| text field, `mu-input` | the branding section's **Display name** field (`rounded-md bg-bg px-3 py-2 text-base ring-1 ring-inset ring-edge`) |
| card, `mu-card` | an Account page section (`rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line`) |
| icon button, `mu-icon-btn` | the sidebar's **Search** button (`h-11 w-11 rounded-lg text-muted`) |

Matched by value but not by the browser test (muster draws its own only in
places the test cannot open): `mu-chip--<status>` (muster's status chip:
`rounded-full px-2.5 py-1 text-xs font-semibold`, the status colours and a
40% ring) and `mu-menu__item` (muster's header menu item: `rounded-lg px-3
text-sm font-medium`, `s2` on hover). The kit's other components have no muster
equivalent yet.

### Base

| class | what it is |
|---|---|
| `mu-root` | put on `<body>` (or your app's root): the background, text colour, font and `color-scheme` |
| `mu-icon` | an inline `<svg>` drawn from the sprite: `1.25em` square, `currentColor` |
| `mu-visually-hidden` | hidden on screen, read by a screen reader |

### Buttons

| class | what it is |
|---|---|
| `mu-btn` | the base button: a label, optionally a leading `mu-icon` |
| `mu-btn--primary` | `accent` fill, `on-accent` label: the one main action |
| `mu-btn--secondary` | `bg` fill, `edge` outline |
| `mu-btn--ghost` | no fill until hovered |
| `mu-btn--danger` | `danger` fill, `on-danger` label |
| `mu-btn--sm` | a compact button (32 px high, for dense rows only) |
| `mu-btn--block` | full width |
| `mu-icon-btn` | **an icon button**: one `mu-icon`, no visible text: 44 px square with `--mu-radius-md` corners, no fill and `muted` until hovered (as muster's own sidebar icon buttons). **It must carry an `aria-label`**; `kit.js` shows that label (or `data-mu-tooltip`, when set) as its tooltip, and warns in the console about one without a label |
| `mu-icon-btn--danger` | a `danger` icon button (leave the call) |
| `mu-icon-btn--lg` | a 56 px icon button (a call's main controls) |
| `mu-toggle` | **a toggle button**: a `mu-btn` or `mu-icon-btn` that also carries `aria-pressed="true"` or `"false"`. Pressed draws the `s3` fill and an `accent` ring. With `data-mu-toggle`, `kit.js` flips it on click |
| `mu-toggle--alert` | a toggle whose pressed state is a warning, not a selection (a muted microphone): pressed draws `st-error` colours |
| `mu-toolbar` | a row of buttons with `role="toolbar"`: a call's control bar |

A disabled button (`disabled` or `aria-disabled="true"`) draws at reduced
emphasis and does not react to hover.

### Chips and badges

| class | what it is |
|---|---|
| `mu-chip` | a pill label: `s2` fill, `text2` text, an optional leading `mu-icon` |
| `mu-chip--<status>` | a status chip, in that status's `-fg` on `-bg` (`<status>` as in [the tokens](#colour)) |
| `mu-badge` | a small count or dot on a corner of its parent (the parent is `position: relative`) |
| `mu-badge--accent` | the badge in `accent` |
| `mu-badge--danger` | the badge in `danger` |

A status must never be told by colour alone: put the word (or an icon whose
`aria-label` says it) in the chip.

### Cards

| class | what it is |
|---|---|
| `mu-card` | a panel on `s1` at 70%, a `line` border and ring, `--mu-radius-lg` corners (muster's own section card) |
| `mu-card--raised` | the card on `s2` |
| `mu-card__title` | the card's heading |
| `mu-card__body` | the card's text |

### Sheet and dialog

| class | what it is |
|---|---|
| `mu-backdrop` | the dimmed layer behind an open sheet |
| `mu-sheet` | a modal: a bottom sheet below 640 px wide, a centred dialog above. Hidden while it has the `hidden` attribute. Give it `role="dialog"`, `aria-modal="true"` and an `aria-labelledby` |
| `mu-sheet__header` | the title row (a heading and a close `mu-icon-btn`) |
| `mu-sheet__body` | the scrolling content |
| `mu-sheet__footer` | the action row |

Open and close it with `MusterKit.openSheet` and `closeSheet`: they show the
backdrop, trap focus, close on Escape and on the backdrop, and return focus to
what opened it.

### Menu

| class | what it is |
|---|---|
| `mu-menu` | a floating list of actions (`role="menu"`), hidden while `hidden` |
| `mu-menu__item` | one action (`role="menuitem"`, a `<button>`), an optional leading `mu-icon` |
| `mu-menu__item--danger` | a destructive action |
| `mu-menu__sep` | a separator (`role="separator"`) |

A trigger carrying `data-mu-menu="<menu id>"` opens it; `kit.js` sets
`aria-haspopup`, `aria-expanded` and `aria-controls`, moves focus with the
arrow keys, Home and End, and closes on Escape, on a choice and on a click
outside.

### Avatars and tiles

| class | what it is |
|---|---|
| `mu-avatar` | a round picture (`<img>` inside) or initials; 40 px |
| `mu-avatar--sm` | 28 px |
| `mu-avatar--lg` | 64 px |
| `mu-tile` | a 16:9 participant tile on `s2`: a `<video>` or a `mu-avatar` centred in it |
| `mu-tile--speaking` | the tile of whoever is speaking: an `accent` ring |
| `mu-tile__label` | the name, bottom left, on a legible scrim |
| `mu-tile__status` | a row of small icons, top right (a muted microphone, a raised hand, signal strength) |
| `mu-tile-grid` | a responsive grid of tiles |

### Toasts

| class | what it is |
|---|---|
| `mu-toast-region` | the fixed, `aria-live` region toasts appear in (`kit.js` creates it) |
| `mu-toast` | one toast: `s2`, a message, an optional action and a close button |
| `mu-toast--success`, `mu-toast--warning`, `mu-toast--error` | a toast of that kind (an icon and colour; the message says it in words) |

### Spinner

| class | what it is |
|---|---|
| `mu-spinner` | a turning ring in `currentColor`. Give it `role="status"` and an `aria-label` |
| `mu-spinner--lg` | a 40 px spinner |

### Inputs

| class | what it is |
|---|---|
| `mu-field` | a label, its control and its help text, stacked |
| `mu-label` | a control's label |
| `mu-input` | a text input (`bg` fill, `edge` outline) |
| `mu-select` | a `<select>` |
| `mu-textarea` | a `<textarea>` |
| `mu-check` | a checkbox or radio, at 20 px with a 44 px row |
| `mu-switch` | an on/off switch: an `<input type="checkbox" role="switch">` |
| `mu-help` | help text under a control (`muted`) |
| `mu-error` | an error under a control (`st-error-fg`). Point the control's `aria-describedby` at it and set `aria-invalid="true"`: the control then draws its outline in `danger` |

### Tooltip

| class | what it is |
|---|---|
| `mu-tooltip` | the tooltip `kit.js` draws for an element; you do not write it yourself |

## Icons

`icons.svg` holds one `<symbol>` per icon, each `id="mu-<name>"`, drawn on a
24-unit grid in `currentColor`. With `kit.js` loaded:

```html
<button class="mu-icon-btn mu-toggle mu-toggle--alert" aria-label="Mute" aria-pressed="false" data-mu-toggle>
  <svg class="mu-icon" aria-hidden="true"><use href="#mu-mic"/></svg>
</button>
```

or `MusterKit.icon("mic")`. An icon is decoration (`aria-hidden`): the button's
`aria-label`, or text beside it, says what it is.

| name | draws |
|---|---|
| `mic` | a microphone |
| `mic-off` | a struck-through microphone (muted) |
| `camera` | a video camera |
| `camera-off` | a struck-through video camera |
| `screen-share` | a screen with an arrow up |
| `screen-share-stop` | a struck-through screen |
| `leave` | a telephone handset, down: leave the call |
| `phone` | a telephone handset: join or call |
| `people` | two people: participants |
| `chat` | a speech bubble |
| `transcript` | lines of text in a document: a transcript |
| `captions` | a "CC" box: live captions |
| `settings` | a gear |
| `more` | three dots in a row |
| `more-vertical` | three dots in a column |
| `copy` | two overlapping sheets |
| `link` | two chain links: a share link |
| `share` | a box with an arrow out |
| `hand` | a raised hand |
| `check` | a tick |
| `close` | an X |
| `warning` | a triangle with an exclamation mark |
| `info` | a circle with an i |
| `error` | an octagon with an X |
| `signal-0` … `signal-4` | signal strength: four bars, 0 to 4 of them filled |
| `record` | a filled circle: recording |
| `stop` | a filled square |
| `pin` | a pushpin |
| `fullscreen` | four corners out |
| `fullscreen-exit` | four corners in |
| `volume` | a speaker with waves |
| `volume-off` | a struck-through speaker |
| `send` | a paper plane |
| `plus` | a plus |
| `minus` | a minus |
| `search` | a magnifying glass |
| `chevron-up`, `chevron-down`, `chevron-left`, `chevron-right` | a chevron |
| `external` | a box with an arrow leaving it: opens elsewhere |
| `lock` | a padlock: sign-in and passkeys (added in 1.1) |
| `key` | a key: access keys (1.1) |
| `spark` | a four-point spark: AI accounts (1.1) |
| `sliders` | three sliders: features and options (1.1) |
| `grid` | four squares: apps (1.1) |
| `person` | one person: users (1.1) |
| `mail` | an envelope: invites (1.1) |
| `palette` | a painter's palette: appearance (1.1) |
| `monitor` | a computer screen: hosts (1.1) |
| `shield` | a shield: roles and officers (1.1) |
| `puzzle` | a puzzle piece: plugins (1.1) |
| `log-in` | an arrow into a door: sign in (1.2) |
| `person-plus` | one person with a plus: make an account (1.2) |
| `eye` | an eye: watch only (1.2) |

## muster's own pages: settings tiles, the settings filter and the page width

These are **not part of the kit** (a plugin page does not get them): they are
the components muster's own server-drawn pages share, documented here beside
the kit because they draw its icons.

**The page width.** Every page inside muster's navigation gets one adaptive
column by default (`ui.NavDocumentColumnClass`), the same ladder as an
agent's page: about 576 px on a phone or tablet, 1024 px on a laptop, 1760 px
on a big desktop, 2400 px on an ultrawide. A page lays its cards out with
`ui.NavCardGridClass` (one column on a phone or tablet, two on a laptop, three
on a big desktop, four on an ultrawide); a heading or notice that must span
the row carries `ui.NavSpanAllClass`. Sentences stay near 70 characters wide
on their own element, and form fields are held to their card's width. Only a
page that is one small form or one message by design keeps the narrow column
(`navNarrow`), and those pages are a ledger in the tests.

**A settings tile** (`ui.SettingsTileNode`) is one whole-card link: a kit
icon, a title, a one-line plain description and, when the page already knows
it, a short count or state. The link's accessible name is the title; the
description and state describe it. It is at least 44 px tall, moves by
transform only (the `press` motion, stilled by reduced motion), and the page
being shown is marked `aria-current="page"`.

**On a phone a tile is compact.** Below the `sm` breakpoint a tile is its icon
and its title only, two tiles to a row; its description and state are
`sr-only` there (`ui.SettingsTileDescClass`: `sr-only … sm:not-sr-only`), so
they are still the link's accessible description and a screen reader still
hears what the tile is for. From `sm` up the tile is drawn in full. The tap
target stays at least 44 px at every width.

```html
<li data-settings-tile data-settings-words="Access keys Let an app or script act as you. api tokens">
  <a id="account-tokens" href="/account/tokens" data-tile aria-labelledby="account-tokens-title" aria-describedby="account-tokens-desc" class="…">
    <span …><svg class="mu-icon" aria-hidden="true">…</svg></span>
    <span …><span id="account-tokens-title">Access keys</span><span id="account-tokens-desc" class="sr-only … sm:not-sr-only">Let an app or script act as you.</span></span>
  </a>
</li>
```

Tiles come in **sections** (`ui.SettingsSectionNode`: a small heading and a
grid of tiles, two compact tiles to a row on a phone). The tiles, the settings
filter and the global search all read **one registry** of settings pages
(`internal/ui/settings.go`): title, description, words it is also found by,
where it opens, who may see it and what the server must serve for it. An
admin-only page is in no member's or guest's tiles or search results; a
team's page whose subsystem is off (its officers, its connector requests) is
no tile on the team's page. A setting that a screen already opens (Features)
is found once in the search, as the screen.

Each settings page opens with **one `<h1>`**, the page's name — Account, an
admin page's name, the team's name — above the filter and the tiles; its
cards' titles are `<h2>`s.

**The settings filter** (`ui.SettingsFilterHTML`) sits at the top of the
Account, admin and team pages. Typing narrows the tiles with no page load; it
says "No settings match" when nothing does, Escape clears it, and the count is
announced politely. It has a real label. With script off the box is not shown
and every tile and card stays visible.

**Only a marked card is a filter target.** On Account the filter also narrows
the settings cards, and each card carries `data-settings-card`
(`ui.SettingsCardAttr`) on its own `<section>`. On the admin and team pages no
card is marked: there the filter narrows the tiles only, never the page's
working forms and lists. Never mark, or put inside a marked card, a
`<dialog>`, a `<script>` or a `<template>`: the page's "Confirm it's you"
dialog (`#term-confirm`) and its scripts sit after the card that draws them.
Hiding a dialog makes `showModal()` open an invisible modal, and a script's
source text would match queries. A card's text is read without its scripts,
styles, templates and dialogs.

## kit.js

`kit.js` defines one global, `window.MusterKit`, and wires the `data-mu-*`
attributes below in the document when it loads (and in any element you pass to
`scan`). It uses no framework and makes no request: the icon sprite is inside
it.

| member | what it does |
|---|---|
| `MusterKit.version` | the kit version, `"1.<minor>.<patch>"` |
| `MusterKit.ready` | a Promise that resolves once the icon sprite is in the page |
| `MusterKit.icon(name)` | a new `<svg class="mu-icon" aria-hidden="true">` drawing `name` |
| `MusterKit.tooltip(el, text?)` | shows `text` (default: `el`'s `data-mu-tooltip`, else its `aria-label`) as a tooltip on hover and on keyboard focus, hidden on Escape, blur and leave. Returns a function that removes it. Every `mu-icon-btn` and every `[data-mu-tooltip]` gets one automatically. The tooltip does not replace the accessible name |
| `MusterKit.toggle(el, pressed?)` | sets `el`'s `aria-pressed` to `pressed`, or flips it, and dispatches a bubbling `mu-toggle` event whose `detail.pressed` is the new state. Returns the new state. A click on a `[data-mu-toggle]` does this |
| `MusterKit.trapFocus(container)` | keeps Tab and Shift+Tab inside `container` and focuses its first focusable element. Returns a function that releases it and restores focus to what had it |
| `MusterKit.openSheet(el, {onClose})` | shows a `mu-sheet` with a `mu-backdrop`, traps focus in it, closes it on Escape and on a backdrop click (then calls `onClose`) |
| `MusterKit.closeSheet(el)` | hides it, removes the backdrop, releases focus to what opened it |
| `MusterKit.toast(message, {kind, timeout, action})` | shows a toast. `message` is drawn as **text**, never HTML. `kind` is `"info"` (default), `"success"`, `"warning"` or `"error"`; `timeout` is milliseconds (default `5000`; `0` keeps it until closed; an `error` defaults to `0`); `action` is `{label, onClick}`. Returns a function that dismisses it |
| `MusterKit.scan(root)` | wires the `data-mu-*` attributes inside `root`, for content added after load |
| `MusterKit.pdf()` | a Promise of Mozilla's pdf.js (`pdfjsLib`), loaded from this muster with its worker started ([reading PDFs](#reading-pdfs)). Added in 1.3 |
| `MusterKit.origin` | the origin of the muster this `kit.js` was loaded from. Added in 1.3 |

| attribute | effect |
|---|---|
| `data-mu-toggle` | a click flips `aria-pressed` (`MusterKit.toggle`) |
| `data-mu-tooltip="<text>"` | a tooltip with that text |
| `data-mu-menu="<id>"` | the element opens the `mu-menu` with that id |
| `data-mu-sheet="<id>"` | the element opens the `mu-sheet` with that id |
| `data-mu-close` | inside a sheet: a click closes it |

## Reading PDFs

Added in 1.3. muster vendors Mozilla's [pdf.js](https://mozilla.github.io/pdf.js/)
for its own PDF viewer, and serves the same copy under the kit's prefix, so a
page reads PDFs without bundling the library:

```js
const pdfjs = await MusterKit.pdf();
const doc = await pdfjs.getDocument({ data: await file.arrayBuffer() }).promise;
for (let n = 1; n <= doc.numPages; n++) {
  const page = await doc.getPage(n);
  const text = (await page.getTextContent()).items.map(i => i.str).join(' ');
}
```

`MusterKit.pdf()` imports `/ui-kit/v1/pdf.mjs` as a module, fetches
`/ui-kit/v1/pdf.worker.mjs` and starts it as a worker from a `blob:` URL (a
worker must come from the page's own origin), and resolves to the library.
These two files are the only kit files muster serves with
`Access-Control-Allow-Origin: *`: a module script and a worker's bytes from
another origin can be used only when they may be read. They are the same
public library for every caller and carry nothing about anyone.

## `<muster-chat>`

Added in 1.3. **muster's own chat, inside a [preview](previews.md).** A page
served as a preview puts the element where the chat should be, tells it about
its documents and the tools it answers, and the person looking at the preview
(the owner, or anyone holding a share link of the session, with or without a
muster account) chats with a model about them. It is muster's chat: the same
bubbles, markdown, tool rows and streaming, drawn by muster in a frame, on
muster's key and under muster's limits.

```html
<script src="https://muster.example.test/ui-kit/v1/kit.js" defer></script>
<muster-chat label="Ask about these documents" style="height: 32rem"></muster-chat>
<script type="module">
  await customElements.whenDefined('muster-chat');
  const chat = document.querySelector('muster-chat');
  chat.setContext({
    instructions: 'You answer questions about the uploaded invoices.',
    documents: [{ id: 'inv-1', name: 'invoice-1.pdf', pages: 2, kind: 'invoice',
                  fields: { vendor: 'Example Supply', total: '120.00', currency: 'USD' } }],
  });
  chat.defineTool({
    name: 'search_documents',
    description: 'Find passages in the documents. Returns document, page and text.',
    input_schema: { type: 'object', properties: { query: { type: 'string' } }, required: ['query'] },
  }, ({ query }) => search(query));   // runs in your page
</script>
```

| member | what it does |
|---|---|
| `setContext({instructions, documents})` | what the model is told about your page on every question. `documents` is an **index** — each `{id, name, pages, kind, fields}` — never the documents' text, which stays in your page and reaches the model only through your tools. At most 48 KiB of index and 8 KiB of instructions |
| `defineTool({name, description, input_schema}, run)` | a tool the model may call; `run(input)` answers it in your page, with a string or any value (sent as JSON); a throw is a failed call. Names are `[a-zA-Z0-9_-]{1,64}`; at most 16 tools. The model has **no other tool**: none of muster's |
| `ask(text)` | asks `text` as if it had been typed (queued until the chat is ready) |
| `readImage(blob)` | muster reads an image (a receipt, an invoice) once with its vision model (`MUSTER_PREVIEW_CHAT_VISION_MODEL`), on this chat's token, key and daily cap, and resolves to `{vendor, date, total, currency, model}` (`""` for what it could not read; `date` is `YYYY-MM-DD`, `total` two decimals, `currency` an ISO code). The image is not kept. PNG, JPEG, WebP or GIF, at most 4 MiB. Rejects when the chat cannot open. Show such fields as read by a model, not parsed |
| `label` attribute | the frame's accessible title |
| event `muster-chat-state` | `detail.state`: `ready`, `not_set_up`, `closed`, `unavailable`, `error` |
| event `muster-chat-tool` | a tool call is being answered: `detail.name`, `detail.input` |

**Size it yourself.** The element is a block whose height you set (it has a
20rem minimum). Its frame fills it, and every state — opening, ready, "not set
up" — is drawn inside that box, so the page never moves when the chat opens.

**When it does nothing.** On a server with no
[management key](configuration.md#chat-inside-a-preview), the element shows
"Chat isn't set up on this server" and makes no further call (it asks the
gateway once, and the answer says so). On a page that is not opened as a
preview, it says "Chat works when this page is opened as a muster preview."

### How it works

1. The element asks **its own origin** for a chat token:
   `POST /__muster/chat-token`. On a preview that is the
   [preview gateway](previews.md), which alone sees the viewer's preview
   cookie: it admits the request as it admits every other request to the
   preview, then asks muster (with the preview owner's viewer plugin token,
   `POST /plugin/v1/preview-chat/tokens`) for a token bound to **that preview,
   its exact origin `https://p-<id>.<zone>`, and that viewer** (`owner`, or the
   session share's id). The token lasts 15 minutes; the element asks again
   when the chat needs another.
2. The element frames `https://<muster>/embed/preview-chat?origin=<the page's origin>`.
   muster serves that page only for an origin of a preview under its
   `MUSTER_PLUGIN_ORIGINS`, with `frame-ancestors` set to exactly that origin
   and muster's own (a preview opened in muster's Preview panel is framed by
   muster, and every ancestor is checked), so no other page can frame it.
3. They talk by `postMessage`, version 1, each side checking the other's
   **origin and window**: the element accepts messages only from muster's
   origin and from its own frame, and sends only to muster's origin; the frame
   accepts messages only from the preview origin it was served for and from
   its parent, and sends only to that origin. muster also refuses a token
   whose preview origin is not the frame's (`403 wrong_origin`), so a token of
   another preview cannot be used in this one.

| from | message | meaning |
|---|---|---|
| frame | `muster-chat:ready` | the frame is listening |
| element | `muster-chat:init` `{token, chat, context, tools}` | start (or resume `chat`) |
| frame | `muster-chat:chat` `{chat}` | the conversation's handle, kept by the element for a reload of the frame |
| frame | `muster-chat:state` `{state, message}` | `ready`, `not_set_up`, `closed`, `error` |
| element | `muster-chat:context` `{context}`, `muster-chat:tools` `{tools}` | a new index or tool list |
| element | `muster-chat:ask` `{text}` | `ask(text)` |
| frame | `muster-chat:need-token` | the token expired: the element fetches another |
| element | `muster-chat:token` `{token}` | the fresh token |
| frame | `muster-chat:tool-call` `{id, name, input}` | the model called a tool |
| element | `muster-chat:read-image` `{id, media_type, data}` | `readImage`: the image, base64 |
| frame | `muster-chat:read-image-result` `{id, ok, fields, error}` | what the model read |
| element | `muster-chat:tool-result` `{id, ok, content}` | the page's answer (at most 32 KiB) |

4. Each question is one or more **turns** on muster: the frame posts the
   question with the index and the tool list; muster runs ONE model call and
   streams the answer; if the model asked for tools, the frame hands each call
   to the element, which runs your `run`, and posts the results as the next
   turn. A question may take at most 8 model calls.

**The chat in the frame is muster's own chat**, the same client an agent's
chat page runs: the streamed answer drawn by muster's markdown renderer, the
tool rows, the "working…" row, following the newest message with a "New
messages" button when you have scrolled up, and reconnecting after a dropped
connection. Only its connection differs: it reaches muster through the
preview chat's own routes (`/embed/preview-chat/api/*`) with the chat token,
never with a muster sign-in, and it makes no other request to muster.

**The model, and today's spend.** The chat's header has muster's model
picker, limited to the server's `MUSTER_PREVIEW_CHAT_MODELS` (inexpensive
models; any viewer may pick, and muster refuses any other model), and the
preview's spend today against its daily cap.

**What it costs, and who pays.** Every turn runs on one OpenRouter key muster
minted for preview chats with the operator's management key, never on an
owner's or the agents' key, with a USD limit on the key and a daily cap per
preview ([configuration](configuration.md#chat-inside-a-preview)). A preview's
viewers together get 30 questions-or-tool-rounds a minute, and one viewer
(the owner, or one share link, whose anonymous holders muster cannot tell
apart) 12.

**Where it lives.** A conversation belongs to its preview and is stored under
the preview owner's account, apart from every other chat of theirs: a chat
token opens its own preview's conversations for its own viewer and nothing
else. When the preview closes, its chats end: the frame says so, and nothing
more is sent.

## The theme

The tokens in the kit are the server's **theme**: one of muster's presets,
optionally with the admin's own accent colour. An admin sets it on
**Account → Server appearance → Theme**; muster's own pages and every plugin that links the kit
follow it.

| preset | accent |
|---|---|
| `brass` | muster's own palette, the default |
| `harbor` | blue |
| `verdigris` | green |
| `ember` | coral |

Every preset keeps muster's surfaces, text and status colours; a preset
changes the accent and the two colours drawn from it (`on-accent`, `focus`).
The surfaces stay because the phone's status bar and the installed app's
colour are muster's `bg` and are read before any stylesheet.

**An accent colour** (`#RRGGBB`) replaces the preset's accent. muster derives
`on-accent` (the accent darkened to a near-black label, which for any accent
that passes the check is the better-reading one) and
`focus` (the accent, lighter) itself, then checks the whole theme against the
contrast table above. **A theme that fails any pair is refused at save**, with
the failing pairs named; nothing is stored.

`GET /api/instance` carries the theme:

```json
"theme": {
  "preset": "harbor",
  "accent": "#5AA9F0",
  "etag": "9c41d07a2be3f816",
  "css": "/ui-kit/v1/theme.css?v=9c41d07a2be3f816"
}
```

`accent` is `null` when the preset's own is used. `etag` changes whenever any
token does.
