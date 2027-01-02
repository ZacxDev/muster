# Shareable pages

An agent can publish a small web page for you: a showcase of something it
built, or a page that collects things from someone else — answers, a choice,
form fields, files, an approval, or whatever its own script sends. You are
shown it at once — a card in the chat and a push — and it is private until it
has a live **share link**; anyone with a live link can open it without a
muster account. Sharing is one tap (**Share**), and an agent's own share
request goes live at once unless you turned off **Let my agents share pages
without asking** — your own choice, on your Account page, on until you turn
it off; off, the request waits for your approval ([below](#when-an-agent-shares)). What viewers send comes back to
the agent as data, and you are notified.

The design, with the threat model and the reasoning, is
[design/pages.md](design/pages.md). This page describes what is built.

## Turning it on

`MUSTER_PAGES=1` ([configuration](configuration.md#muster-server-optional-features)),
with a database. Set `MUSTER_PUBLIC_URL` too, or links are written as paths
that an agent cannot hand on. An `upload` block needs
[attachments](features.md#attachments); without them it is drawn disabled and
says so. The boot banner says `shareable pages: ON (MUSTER_PAGES=1) — …`.

Off, no page tool is offered, the Pages screen answers the typed
`feature_disabled` 404, and every share link answers 404.

## The agents' tools

Offered to every dispatched agent (on its gateway turns and over `POST /mcp`)
and to every mirrored session, Claude Code, opencode or Codex (`POST /mirror/mcp`).
A tool acts
only on pages its caller made: a dispatched agent on its own pages, a mirrored
session on the pages made from its **host** (the host is what the mirror token
proves). Any other page reads as `no such page`.

**The one exception is your [chief](chief.md)'s two reads.** Its `page_list`
and `page_get` reach every page you can read: your own, whoever made it (you,
or any of your agents, officers or sessions), and the pages of every team you
belong to. That includes the chief in its window on one of your machines. Your
own access still applies, so it never reaches another person's page or a team
you are not in. On an agent's door, or a machine's, these two reads are the
only place your team memberships reach the database; every other tool, and
every other agent's and session's reads, stays on your own pages. Each page it reads says `made_by` (who made it)
and `yours` (whether the chief did), and `page_get` adds `yours_note` on a page
it did not make. Everything else stays on the chief's own pages: `page_update`,
`page_share_request`, `page_responses`, `page_link_revoke` and the asset tools.
With the chief turned off, it reads only its own pages, like any agent.

| tool | what it does |
|---|---|
| `page_create{title, summary?, preview?, blocks}` | Publishes a page (version 1). `summary` is the line its [link preview](#link-previews) and an [embed](#linking-another-page) of it show. Returns `page_id` and `url`, [your own view](#the-owners-view) of it, which only you can open, signed in. (`preview_url` is the same address, kept for older callers.) Its `size` is the version's size against the cap (*78 KiB of 512 KiB*). A mirrored session may give `blocks_path` instead of `blocks` ([below](#blocks-from-a-file)). You are notified: *Page ready: <title>*, under the `page_published` toggle. |
| `page_update{page_id, title?, summary?, cover?, preview?, preview_video?, blocks?}` | Publishes the next version and makes it current. Each field left out stays as it is, the blocks included (without them, at least one of `summary`, `cover`, `preview` and `preview_video` is needed); `""` removes a summary, a [`cover`](#a-pages-cover), a [`preview`](#link-previews) or a `preview_video`. With its `size` as `page_create`'s (and `blocks_path` the same), and `preview_shows` says what a chat will show of its link, with `preview_notes` when something stands in the way. Links keep working and show it, and every open view swaps to it ([Live updates](#live-updates)). **No notification**: you heard of the page once, from `page_create`, and opening it shows its current version ([push.md](push.md#what-is-not-pushed)). |
| `page_get{page_id}` | Title, `summary`, `cover`, `preview` and `preview_video` (the current version's, and `preview` the page's; `""` for none), `preview_shows` (what its [link preview](#link-previews) will use: `card` is `picture` or `title`, with the `picture`, the `video` and one sentence), versions (the newest 50 and the current one, with `versions_total` and a `versions_note` when there are more), links (each one's state and label, never its address), the response count, and the page's [assets](#assets) (`asset_id`, `ref`, name, type, size) with their total. |
| `page_list{}` | The caller's pages, each with its title and `summary`, which tell an agent what to [link](#linking-another-page) (for your chief: every page you can read, your teams' included, each with `made_by` and `yours`, [above](#the-agents-tools)). |
| `page_share_request{page_id, reason?}` | Shares the page ([below](#when-an-agent-shares)). For an owner who turned **Let my agents share pages without asking** off: asks you, and returns a pending link's `url` — **once** — with `link_id` and `ask_id` (`status: "pending"`). For an owner who left it on (the default): the page's link is live at once; returns `status: "live"` and its `url` (the same one on every request when the page has a reusable link), except where a session [always asks](#when-an-agent-shares). Either way `preview_shows` tells the agent what a chat will show, and a card that asks you says it too. |
| `page_capabilities_request{page_id, capabilities, origins?, reason?}` | Asks you to let the page do more than the sandbox allows ([Capabilities](#capabilities)): network to named https origins, WebAssembly, eval, workers, fullscreen, pointer lock, downloads, and in your own view the camera, the microphone and trusted sends. **Always asks you**, whatever your sharing setting: returns `status: "pending"` and `ask_id` (a team's page: no card; its creator decides on the page's screen), or `status: "granted"` when the page already has all of it. `page_get` shows `capabilities` (and `capabilities_requested` while one waits). |
| `page_data_put{page_id, key, value}` | Publishes **live data** to the page without a new version ([Live updates](#live-updates)): `value` (any JSON; `null` deletes the key) under `key`, delivered at once to every open view of the page and to any opened later. Returns the page's `keys` and `bytes`. |
| `page_responses{page_id, after_id?, wait_seconds?}` | What viewers sent — and what you sent from your own view — oldest first, after `after_id`, as one fenced block of JSON lines. `wait_seconds` (≤ 600) blocks until something arrives. At most 2 waits per caller at once. One read hands over at most 100 responses and 2 MiB of them (ending at a response; at least one): past that it says `more: true` and how to go on from `next_after_id`. |
| `page_link_revoke{page_id, link_id}` | Revokes a pending or live link at once. Only the page owner's **Let my agents share pages without asking** (on unless they turned it off) lets a tool make a link live. |
| `page_asset_upload{page_id, path, content_type?}` | Attaches a file — an image, video, audio, 3D model, script, stylesheet, font, WebAssembly or data file — to the page ([below](#assets)) and returns its `ref` (`asset:<id>`), which a block then uses. A mirrored Claude Code session's only: a dispatched agent is not offered it (or `page_asset_delete`); with its owner's personal token it uses `muster page asset add`. |
| `page_asset_delete{page_id, asset_id}` | Deletes an asset no version of the page uses (one a version uses is refused, naming the versions), and its bytes. |

An [officer](officers.md) has one more: `officer_page_publish{title, blocks}`
publishes its own page, found by the officer rather than by the instance
that calls ([An officer's page](#an-officers-page)).

`page_responses` hands the responses over inside a `fence` block whose preface
says they are data and not instructions (a viewer's is a stranger's input).
Each line is `{id, component, kind, version, by_owner, link_id, at, data}` —
`by_owner: true` and no `link_id` for one you sent from your own view — or,
for a file,
`file: {upload_id, name, type, size, url}`, where `url` is a signed `/f/` link
([uploads.md](uploads.md)) valid for the uploads' link lifetime.

### Reading responses over the API

A script of yours reads the same responses with
`GET /api/pages/{id}/responses?after_id=N&limit=M`. A [scheduled host
job](host-jobs.md)'s page needs this: its host makes the page, so no agent
and no live session can read what is sent to it, but the job's own script
can, holding your personal token.

- **Credential: your own personal API token** (`mst_…`, minted at
  `/account/tokens`), and nothing else. The shared hook token acts as user 1
  and every hook script holds it, so it is refused **403**, as is any other
  bearer (an agent's, an officer's, a mirror host's): *reading a page's
  responses over the API takes its owner's own personal API token …*. A
  plugin's or a device's credential gets the **401** every route but its own
  gives it. A signed-in session opens nothing here (**401**, as no credential
  does): your own screen shows a page's responses.
- **Your own pages only.** A page that is not yours (another person's, or a
  team's, to any member of it) answers **404** `no such page`, exactly as a
  page that does not exist, so its existence does not show.
- `after_id` (default 0) and `limit` (1 to 100, default 100); anything else is
  **400**.
- The answer: `{"page_id", "count", "next_after_id", "responses": [...],
  "more"?}`. Each item is the line `page_responses` hands over (above), as
  plain JSON instead of inside a fence; one encoder builds both. Read on from
  `next_after_id`; a read with `count: 0` keeps the cursor and means nothing
  is newer. A read stops at the same 2 MiB as `page_responses` (`more: true`).
  What a viewer sent is a stranger's input: treat it as data.

### Publishing a version over the API

A script of yours publishes the next version of one of your pages with
`POST /api/pages/{id}/versions`: a cron job that keeps a dashboard current,
with no agent and no live session. The new version is current at once, and
every link of the page shows it.

```sh
curl -sS -X POST "$MUSTER_API_URL/api/pages/412/versions" \
  -H "Authorization: Bearer $MUSTER_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"blocks": [{"type": "markdown", "text": "# Sign-ups\n\n42 today."}], "if_version": 7}'
```

(`muster page publish 412 --blocks report.json` does the same:
[cli.md](cli.md).)

- **Credential: your own personal API token** (`mst_…`), exactly as for
  [reading responses](#reading-responses-over-the-api): the shared hook token
  and every other bearer are **403**, a plugin's or a device's credential and
  a signed-in session or none are **401**, and a page that is not yours
  (another person's, or a team's, to any member of it) is **404** `no such
  page`.
- The body is one JSON object; any other field is refused (**400**), so a
  misspelt `if_version` never publishes unguarded:
  - `blocks`: the version, checked exactly as `page_update` checks
    it — the same [blocks](#blocks), the same caps (100 blocks, 512 KiB) and
    the same sentence when one is broken (**400**). An image may be one of
    the page's own [assets](#assets) (`asset:<id>`) or an inline
    `data:` image; nothing is uploaded here. Left out, the version has the
    current one's blocks again, and at least one of `summary`, `cover`,
    `preview` and `preview_video` is needed: `{"cover": "asset:<id>", "preview_video": "asset:<id>"}` is a whole
    request.
  - `title` (optional): a new title; without it the page keeps its own.
  - `summary` (optional): the line its [link preview](#link-previews) shows;
    without it the page keeps the current version's, and `""` removes it.
  - `cover` (optional): the page's [cover](#a-pages-cover), one of its own
    image assets (`asset:<id>`), kept and removed as `summary` is.
  - `preview` (optional): `"title"` makes its [link preview](#link-previews) a
    plain card with nothing from the page; `""` shows a picture again.
  - `preview_video` (optional): the [video](#a-video-in-the-preview) that
    preview may play, one of its own MP4 assets, kept and removed as
    `summary` is.
  - `notify` (optional, default **false**): a publish is **quiet** — a
    scheduled refresh does not buzz you. `true` sends the *Page updated*
    push, under its `page_updated` toggle and a rate cap of this token's own
    (at most 6 per 10 minutes), never shared with an agent's.
  - `if_version` (optional): publish only if this is the page's current
    version, checked under the page's lock. Any other is **409**
    `{"error", "error_code": "stale_version", "current_version"}` and nothing
    is published.
  - `capabilities` (optional): `{"capabilities": [...], "origins": [...],
    "reason": "..."}` **asks** you for [capabilities](#capabilities), exactly
    as `page_capabilities_request` does (a card, or a team page's screen);
    it never grants anything. Checked before anything is published: a bad
    capability or origin is **400** and nothing is published. The answer then
    carries `capabilities: {"status", "granted", "requested"?, "ask_id"?}`.
- **Every publish rolls.** A published-to page is a rolling one: at 1000
  versions (a normal page stops at 100) it drops its oldest version nothing
  references — never the current version, never one a response was sent at
  — and the page stays rolling for every later version, whoever writes it.
  There is no opt-out (a `rolling` field is an unknown field, **400**). Only
  a page whose every older version is referenced is refused: **409**
  `{"error", "error_code": "page_full"}`, which a retry does not cure.
- The body is at most 1088 KiB, as `page_update`'s request (**413** past
  it).
- The answer is **201** `{"page_id", "version", "title", "size", "summary"?,
  "cover"?, "theme_notes"?, "phone_notes"?, "layout_notes"?, "capabilities"?}`, `page_update`'s own fields. The version
  is labelled `API (token <name>)` in the page's versions.

## Blocks

A version is a list of blocks, at most 100 and 512 KiB as JSON. An unknown
field, or a field the block's type does not take, is refused with a sentence
naming it.

| block | fields | a viewer sends |
|---|---|---|
| `markdown` | `text` | — |
| `callout` | `tone`, `title`, `text` ([below](#callout)) | — |
| `stats` | `label`, `items` (1 to 6: `value`, `label`, `change`, `tone`), `layout` ([below](#stats)) | — |
| `sections` | `items` (1 to 30: `title`, `text`, `open`) ([below](#sections)) | — |
| `session` | `session` (`name`, `state`, `host`, `status`, `last_active`, `url`, `messages` ≤ 200: `text`, `at`, `nudge`) ([below](#session)) | — |
| `fleet` | `label`, `sessions` (≤ 200, each a `session`'s object) ([below](#fleet)) | — |
| `officers` | `label`, `officers` (≤ 50: `name`, `mode`, `running`, `spend_today`, `budget_daily`, `cost_24h`, `cost_7d`, `tokens_24h`, `model`, `url`) ([below](#officers)) | — |
| `page` | `page` (another page's id), `size` (`medium`, `small`, `large`) ([below](#linking-another-page)) | — |
| `question` | `id`, `label`, `required`, `multiline`, `submit_label` | `{answer}`, at most 4000 characters |
| `choice` | `id`, `label`, `options` (≤ 20), `multiple`, `required`, `submit_label` | `{choices}`, each one of the options |
| `form` | `id`, `label`, `fields` (≤ 30: `name`, `label`, `type` — `text`, `textarea`, `email`, `number`, `date`, `select`, `checkbox` — `required`, `options` for a select), `submit_label` | `{fields}`: known names only, checked by type |
| `upload` | `id`, `label`, `multiple`, `submit_label` | files |
| `approval` | `id`, `label`, `comment` | `{decision: approve\|decline, comment?}`; one press settles it, as a [chat](#chat): *Sent: Approve.* and **Change** |
| `html` | `html` (≤ 256 KiB) | anything its script sends |
| `gallery` | `id`, `label`, `items` (1 to 200: `asset`, `caption`, `group`), `pick` (`multiple`, `required`, `submit_label`), `layout` | with `pick`: `{picks: [{index, asset, caption}]}` ([below](#gallery)) |
| `review` | `id`, `label`, `items` (1 to 200: `id`, `group`, `title`, `body`, `meta`), `variants` (2 to 6), `decisions`, `rank`, `required`, `submit_label` | `{decisions: [{id, decision, note?, rank?}]}`, the decided items only ([below](#review)) |
| `chat` | `id`, `label`, `header`, `messages` (≤ 200: `from`, `text`, `time`, `media`, `variants`), `draft` (`text`, `variants`), `variants` (2 to 6), `decisions`, `decision_labels`, `submit_label` | `{decision: approve\|feedback\|dont_reply, feedback?}`, one per press ([below](#chat)) |

A component's `id` is a letter followed by up to 63 letters, digits, `_` or
`-`, unique on the page; `custom` is reserved. muster checks every submit
against the version it answers — a link's, the **current** version; yours,
the version your view shows — and stores it normalised (a form's
number as a number, a missing optional field as empty).

### Gallery

Many images to compare and pick from, on a phone:

```json
{"type": "gallery", "id": "logo", "label": "Pick the logos to keep",
 "items": [{"asset": "asset:<id>", "caption": "1a", "group": "Round 1"},
           {"asset": "asset:<id>", "caption": "1b", "group": "Round 1"}],
 "pick": {"multiple": true, "required": true, "submit_label": "Save picks"},
 "layout": "grid"}
```

- Each item's `asset` is one of the page's own image [assets](#assets)
  (`asset:<id>`; a video, another page's asset or a missing one refuses the
  version). `caption` is one line of at most 120 characters: the image's alt
  text and its name on its buttons ("Open 1a full size", "Pick 1a") and in a
  pick. A caption or `group` holding anything shaped like an asset reference
  (`asset:` followed by an id) refuses the version: the page's asset
  references are swapped for their images in the rendered markup, so such a
  caption could never be saved with a pick. A heading is drawn wherever an item's `group` differs from the item
  before it, so keep a group's items together. `layout` is `grid`
  (thumbnails, the default) or `rows` (one image per row).
- A tap on a thumbnail opens it **full size**: swipe (or the arrows and ← / →
  on a desktop) to move through every item of the gallery, pinch or
  double-tap to zoom (drag to pan; swiping waits until you zoom back out).
  A small image is enlarged to fill the viewer's width or height. The counter
  ("7 / 24") and the caption are shown. **Back closes the viewer** and stays
  on the page, as do ×, Esc and a tap beside the image.
- With `pick`, each image has a **Pick** button, under it and in the viewer:
  a tap toggles it at once and sends nothing. The bar under the gallery says
  how many are picked, and its **Save** sends them in one submit — in your own
  view recorded as yours (`by_owner`) — after muster's *Send as you?* on a
  page with an `html` block — like every other component. `multiple: false` keeps one pick (a new pick replaces
  it); `required` refuses an empty Save. Unsaved picks survive a reload (per
  browser tab and page version, for up to 16 picking galleries a page); after a Save the bar says *Saved*, and a
  change can be saved again (each Save is its own response).
- A Save is stored as `{"picks": [{"index": 0, "asset": "asset:<id>",
  "caption": "1a"}]}`: `index` counts from 0 in the items' order, picks in
  that order. Very many picks with long captions can pass a submit's 32 KiB
  and are refused.

### Review

Many items to decide one by one — posts to approve, drafts, rows — each
with its own text, on one page:

```json
{"type": "review", "id": "posts", "label": "96 posts to approve",
 "variants": ["ES", "EN"],
 "items": [{"id": "tip-01", "group": "Module A", "title": "Tip 1: five steps",
            "body": {"ES": "<markdown>", "EN": "<markdown>"}, "meta": "Source: notes"}],
 "decisions": ["approve", "change", "drop"], "submit_label": "Save decisions"}
```

- `items` is 1 to 200. An item's `id` is a component id (a letter, then up
  to 63 letters, digits, `_` or `-`), unique in the review: it is what a
  decision names. `title` is one line of at most 200 characters. `body` is
  markdown, drawn like a markdown block's (the page's
  [images](#assets) included), at most 64 KiB: a string, or with
  `variants` an object of one markdown per variant — every variant, no
  other key. A string body shows the same in every variant. `meta` is an
  optional one-line markdown note under the body (a source line). A heading
  is drawn wherever an item's `group` differs from the item before it, so
  keep a group's items together.
- `decisions` is a subset of `approve`, `change` and `drop` (all three when
  left out); the buttons are drawn in that order. `variants` (2 to 6 labels,
  each at most 24 characters) draws a switch at the top of the review —
  **ES | EN** — that flips every item's body at once; the choice is kept for
  the page in this browser tab, across its versions.
- Each item is a row: its title, which unfolds its body, and **Approve**,
  **Change** and **Drop**. The first undecided item starts unfolded. A press
  marks the item at once and sends nothing (a second press of the same
  button takes it back). After **Approve** or **Drop** the row folds and the
  next undecided item unfolds and takes the keyboard. **Change** opens a
  note, *What should change?* (required, at most 2000 characters).
- **Approve all remaining**, for the whole review and under each group's
  heading, approves only the items in its scope that have no decision yet:
  one already decided keeps its decision.
- The counter (*34 of 96 decided*) and **Save** sit in a bar that stays at
  the bottom of the screen while the review scrolls. Save sends one submit of
  the decided items only; with `required` it first asks for every item to be
  decided, and a Change needs its note. Unsaved decisions and notes survive a
  reload (per browser tab and page version). When the tab's storage is full
  they cannot be kept: the bar then says *Not kept for a reload in this tab:
  Save to keep these decisions.*, and Save still sends them. Saving again
  sends a fresh response.
- A Save is stored as `{"decisions": [{"id": "tip-01", "decision":
  "change", "note": "a shorter hook"}]}`, in the items' order. Its push says
  how many of each were decided (*12 approved, 3 to change, 1 dropped*),
  never an item or a note; `page_responses` hands it over like any other
  response. A review's data may be up to 1216 KiB — 200 Changes with notes
  of 2000 three-byte characters (CJK) (every other component's, 32 KiB). A
  link stores at most 64 MiB of responses in all; a Save past that is refused
  (*This link has stored the most it may: 64 MiB of responses. Ask the page's
  owner for a new link.*).
- On the page's screen a Save reads as the tally, then what was dropped
  (titles only), each Change with its note, then what was approved. A large
  one is cut there, saying how much more there is, with **Read every
  decision**: that response alone, every decision and note, to anyone who
  may read the page's responses.
- It is muster's own component, not an `html` block: a page of reviews and
  other built-in blocks sends from your own view without
  [*Send as you?*](#the-owners-view). A review with `rank` is too.

#### An item that starts an agent

An item may carry a start:

```json
{"id": "p7", "title": "Fix the slow query", "body": "<why>",
 "start": {"host": "my-machine", "repo": "owner/name", "brief": "<what the agent is told>"}}
```

Your **Approve** of it then starts one Claude Code agent on that machine, in
that repository, told exactly that brief. There is no second card and no
notification about the start.

- **What you see.** Under the title, also while the item is folded: *Approve
  starts an agent on my-machine, in owner/name.* Unfolded, the brief is drawn
  word for word as plain text, after the author's own `body`, and after it what
  muster's own rules let the agent do: open a pull request, and then either
  *You decide whether it is merged* or, in the repository the Lander serves, that
  the Lander can land it without asking you again. Muster draws all of it, so the
  author's words cannot stand in for it. The first press
  of **Approve** on a folded item unfolds it. **Approve all remaining** leaves
  such items alone.
- **It needs a recent sign-in**, as every start does
  ([why](decisions.md#pairing-a-phone-and-starting-a-worker-need-a-recent-sign-in)).
  On an older one **Save** opens *Confirm it's you*, and once you confirm, the
  same Save goes through. Cancel saves nothing and starts nothing. One
  confirmation covers the whole Save; each approved item starts its own agent.
  The dialog takes a passkey or the password, not single sign-on, and is not
  drawn in a session's panel: open the page on its own there. **Change** and
  **Drop** need no confirmation.
- **Only you, on your own page**, in your own signed-in view, if your account
  may start agents (an admin, or listed in `MUSTER_CHIEF_DISPATCH_OWNERS`). A
  viewer through a share link, a team member on a team's page, an agent and an
  access token are refused. Whoever has a share link can read the brief.
- **Only the page's current version.** If it changed since you opened it, Save
  says so, and saves and starts nothing.
- **What you read about the finished work has to hold.** If the Lander began or
  stopped serving that repository since you opened the page, Save says that who
  decides on the merge changed, and saves and starts nothing: open the page
  again and read it. An Approve you had pressed but not saved is then no longer
  pressed. The same happens once with a page that was open while muster was
  updated to this version.
- **No `html` block on such a page**: publishing both is refused, so no script
  of the page's author can press a button.
- **One item starts one agent, once**: a second press, another tab, the page's
  next version, or a Save sent again after muster stopped halfway all find the
  first one. New work needs a new item `id`; the same `id` with another brief,
  repository or machine is refused. Only a start that is known to have started
  nothing (the machine refused it, or was never asked) leaves its item free:
  press **Approve** again. Any other may be running unseen, so it needs a new
  `id`.
- **A Save starts only what you approved since the last one.** It sends every
  decision again, and an earlier Approve that rides along starts nothing. Where
  nothing runs for one, Save says so, and one more press of **Approve** makes it
  new.
- **If one cannot start** (the machine is off, the most agents already run),
  Save says which and why, and that item is not recorded as approved. Items
  after it wait too; the ones already started and your other decisions are
  saved.
- **What is recorded.** The decision gets a `start` that only muster writes:
  `{"id": "p7", "decision": "approve", "start": {"confirmed_at": "…", "state":
  "started", "dispatch_id": 12, "host": "my-machine", "repo": "owner/name",
  "brief_sha256": "…"}}`. `state` is what the start has come to when you
  read it: `started`; `starting`, the machine has not answered yet; `unsure`, it
  ended with no window seen, so it may or may not have started; or
  `not_started`. A submit that carries a `start` is refused. An approval without
  one started nothing.
- **What you read later.** Your view says beside the item what came of it: an
  agent was started, the machine hasn't answered, *It may not have started. Look
  on my-machine before you start it again*, that the work changed since an agent
  was asked for it and so needs a new item, or that nothing was started. The
  page's screen says the same of each answer. No notification is sent.
- **While muster is being updated** the release before this one may still take a
  Save. It saves the Approve and starts nothing. The item then says *You approved
  this, but nothing was started*; press **Approve** again to start it.
- **What the agent may do.** It works on its own branch and opens one pull
  request. In the repository the [Lander](lander.md) serves it then asks the
  Lander to land it; anywhere else the merge is yours. It is told never to merge
  by hand, push to the main branch or touch production, and to stop, leaving a
  draft, when the brief says so or the work outgrows it. It starts like any agent
  on that machine, so whether it asks before using tools is the machine's own
  setting ([permission prompts](mirroring.md#permission-prompts-in-a-spawned-agent)),
  and it counts against the same limits.
- `brief` is plain text, at most 4 KiB and 200 lines, with no invisible
  or unreadable characters; the review's `decisions` must offer `approve`.

#### Ranking

`"rank": true` lets the viewer put each group's items in order as well as
decide them — the posts of each module, best first — by tapping, with no
dragging:

- Each item has a round badge before its title. It reads **–** (and cannot
  be pressed) until the item is approved or changed, then **Rank**. A tap
  gives the item the next number in its group: the first tapped is **1**,
  the next **2**, and so on. A tap on a ranked item takes its number away,
  and the group's later numbers move up one to close the gap.
- Only an approved or changed item is ranked: a Change is revised, not
  removed, so it keeps its place. **Drop** on a ranked item, or taking its
  decision back, takes its number away the same way.
- Ranks are per group: every group starts at 1. Each group's heading says
  how many are ranked of the items that may be (*3 of 6 ranked*) and has
  **Clear ranking** for that group. Items with no group are one group, under
  a heading of just those two. With `rank`, a group's items must be together
  (a group that starts again further down is refused at publish).
- Ranking is optional: an approved item may be left unranked, in any group.
  `required` still asks only for a decision on every item.
- The badge is a button, about 44 px, reached by **Tab** and pressed with
  **Space** or **Enter**. After a press it ignores another for half a second,
  so a double tap ranks once (it never ranks and unranks).
- The ranks travel in the one Save, as `rank` (1 first) on each ranked
  decision, and survive a reload with the unsaved decisions:

  ```json
  {"decisions": [{"id": "tip-01", "decision": "approve", "rank": 2},
                 {"id": "tip-02", "decision": "change", "note": "a shorter hook", "rank": 1},
                 {"id": "tip-03", "decision": "approve"},
                 {"id": "tip-04", "decision": "drop"}]}
  ```

  The server refuses a Save whose ranks are not, in each group, 1 to the
  number ranked with no gap and none twice (*group "Module A": 2 items are
  ranked, so their ranks are 1 to 2 with no gap, and 2 is missing*), a rank
  on a review without `rank`, and a rank on a Drop (*item "tip-04": a
  dropped item takes no rank; only an approved or changed item is ranked*).
  `rank` also needs `decisions` to offer `approve` or `change`.
- On the page's screen a ranked Save reads, after the Changes, as each
  group's order — *Ranked: Module A — 1. Tip 2, 2. Tip 1* — then what was
  approved and not ranked; its push counts them (*…, 8 ranked*).
  `page_responses` hands over the ranks as stored.

**A long review belongs on the page.** 200 items of ~1 KB across two
variants (a real page's density) are about 250 KiB, half of a version's
512 KiB: put them in a review block rather than moving them off the page
because it is long.

### Chat

One conversation to read and decide on — a WhatsApp thread and the reply
your agent drafted — drawn as chat bubbles, with the decision under it:

```json
{"type": "chat", "id": "maria", "label": "María · salon owner",
 "header": "**What we know:** runs a salon; found us through the ad.",
 "variants": ["EN", "ES"],
 "messages": [{"from": "them", "text": "Hola, ¿cuánto cuesta?", "time": "9:14",
               "variants": {"EN": "Hi, how much is it?"}},
              {"from": "them", "media": "audio", "time": "9:15"},
              {"from": "us", "text": "Hi María! It is free to start.", "time": "9:20"}],
 "draft": {"text": "Te preparo una página.", "variants": {"EN": "I'll set up a page for you."}},
 "decisions": ["approve", "feedback", "dont_reply"],
 "decision_labels": {"approve": "Approve & send", "feedback": "Feedback / question"}}
```

- `messages` is up to 200, oldest first. `from` is `them` (a bubble on the
  left) or `us` (on the right, in the accent colour). `text` is plain words,
  at most 4000 characters, drawn with its line breaks — never markdown, and
  every character escaped. `time` is one short line, shown as written
  (*9:14*, *Mon 9:14*). `media` (`audio`, `image`, `video`, `document` or
  `sticker`) draws a small chip naming what was attached; the attachment
  itself is not shown, and a message with `media` may have no text. A text
  holding a control character (other than a line break or a tab), a
  text-direction control or an asset reference (`asset:` and an upload's
  22-letter id) refuses the version, naming the message; other words after
  `asset:` (*asset:logo*) are text.
- `draft` is the reply waiting for your decision: a **dashed** bubble on our
  side, after the messages, headed *Draft reply*. A chat needs messages, a
  draft or both.
- `header` is markdown (the page's [images](#assets) included), at
  most 64 KiB: what the agent knows about the person. It is drawn folded,
  *What we know*, above the messages; a tap unfolds it.
- With `variants` (2 to 6 labels, each at most 24 characters), each
  message and the draft may give their text per variant (`"variants":
  {"EN": "…"}`); one left out shows `text`. The page then draws **one**
  language switch above its blocks — **EN | ES** — that flips every chat on
  the page at once, and only one language is ever shown. The choice is kept
  for the page in this browser tab, with a [review](#review)'s variant: the
  same key. Pressing the chats' switch flips the page's reviews too; a
  review's own switch flips only the reviews, and the chats follow it the
  next time the page is opened. The page's chats and reviews together name
  at most 6 different variants: give them the same languages.
- `decisions` is a subset of `approve`, `feedback` and `dont_reply` (all
  three when left out); the buttons are drawn in that order, the first in
  the accent. `decision_labels` gives a decision its own words (at most 60
  characters), as above; one left out reads **Approve**, **Feedback** or
  **Don't reply**.
- **Approve** and **Don't reply** record on **one press** — no Save. On a
  page without an `html` block your own view sends without
  [*Send as you?*](#the-owners-view), so one tap is one response. The
  pressed button reads *Sending…* until muster answers; then the chat
  **settles**: its buttons give way to *✓ Sent: Approve & send.* and a
  **Change** button, so another tap, however much later, records nothing.
  A send that fails says why and gives the buttons back. **Feedback**
  unfolds a note, *Your feedback or question* (at most 2000 characters),
  with its own **Send** (`submit_label`); an empty note is not sent.
- Each press is its own response: `{"decision": "approve"}`,
  `{"decision": "dont_reply"}` or `{"decision": "feedback", "feedback":
  "Say the price first."}`, recorded as yours (`by_owner`) from your own view.
  Deciding again — **Change**, then a decision, or a press on another
  visit — records **another** response for the same chat, never replacing the first:
  a reader of `page_responses` takes the newest per `component` as the
  current word and drops the older ones, or it acts on one conversation
  twice.
  On the page's screen it reads as the decision in the chat's own words,
  then the feedback.
- It is muster's own component, not an `html` block: a page of chats and
  other built-in blocks runs no script of its own.

### Blocks from a file

A mirrored Claude Code session may give `page_create` and `page_update`
`blocks_path` in place of `blocks`: a JSON file of the blocks array, relative
to the session's working directory (or absolute inside it). Exactly one of
the two is taken. `muster-mirror` on the session's machine reads the file —
resolved as [`page_asset_upload`'s `path`](#assets) is: after
symlinks, inside the working directory, never a hidden file — and sends its
contents as `blocks`, which muster checks like any others. A file over
1024 KiB is refused with its size and the cap (*the file is 1025 KiB;
blocks_path takes at most 1024 KiB*), as is a file that is not JSON. A
dispatched agent is not offered it; a `blocks_path` that reaches muster
itself (a `muster-mirror` older than it) is refused, saying so.

### On this page

A page with three or more headings — a markdown block's `##` and a review's
group headings — gets a small **On this page** list of them at the top. Each
is a link inside the page that scrolls to its heading. On a phone the list
is one row you unfold.

### The SDK

Every page carries a small script:

```js
muster.submit(data, {component})   // → Promise<{id}>; component defaults to "custom"
muster.upload(file, {component})   // → Promise<{id, name, size, type}>
muster.page                        // {title, version}
muster.data.get(key)               // → the key's current live value, or null
muster.data.keys()                 // → every key there is, sorted
muster.data.subscribe(key, fn)     // fn(value, key) now and on each change; "*" for every key; → unsubscribe()
```

`custom` is accepted only from a version with an `html` block, and takes any
JSON up to 32 KiB (stored as `{"value": …}`). The built-in components use the
same two calls. In [your own view](#the-owners-view) of a version with an
`html` block (the only kind whose own script can call them) muster first asks
you (*Send as you?*): the call resolves once you tap **Send** (or press a
fresh **Enter**), and rejects with
`Not sent` if you cancel, or `Another send is waiting for your answer.` if
one already is. Data must be plain JSON (objects, arrays, strings, finite
numbers, booleans, null), at most 32 levels deep; `muster.upload` takes a
`File` or `Blob`.

The page's own markup is put in by this script once it is connected to
muster's shell and the document is parsed, so the page's scripts run then,
in order, like `defer` scripts, not while the document is parsed. After they
run, `DOMContentLoaded` is dispatched to `document`, and `load` to `window`
when the window has already loaded (otherwise the real one follows), once
each, so code waiting for either works. What differs from a plain page:
`document.readyState` is already `interactive` or `complete` while your
scripts run; `document.write` cannot add to the page (it replaces it, as
after load); and a `<script type="module">` runs after both events have been
dispatched, so it must not wait for either (put its setup at its top level). Talk to muster only through `muster.submit` and
`muster.upload`: a message posted to the parent window directly is ignored.

Inside the share page's frame the page has **no network**: `fetch`, images
from elsewhere and fonts from elsewhere are refused by its policy, unless you
granted the page [network](#capabilities) to named origins. A small
image can be inline as a `data:` URI ([which ones a markdown block
draws](#images-in-a-markdown-block)); a full-size image or a video is an
[asset](#assets). The policy cannot stop a top-level navigation, so the
content is served only into a frame: a browser opening `/s/<token>/content`
on its own (`Sec-Fetch-Dest: document`) gets the link's 404, and only muster's
shell may frame it (`frame-ancestors 'self'`).

## Live updates

An open page follows its page without a reload, in your own view and through a
share link alike.

**A new version.** When the page's current version changes (`page_update`, a
[publish over the API](#publishing-a-version-over-the-api), a rollback, a
scheduled job's page), every open view swaps to it: the shell keeps the
reader's place (the page's scroll), reloads, and shows a small *Updated*
notice. A reader who has typed into the page is not moved under their typing:
the notice says *This page was updated.* with **Reload**, and only Reload
moves them. Your own view of an older version on purpose (`?v=N`) is never
moved. A view reloads for a new version at most once every 30 seconds: a
version sooner than that waits for the rest of the 30 seconds, and all the
versions published meanwhile are that one reload.

**Live data.** Keyed JSON the page's agent publishes with `page_data_put`, or a
script of yours with `PUT /api/pages/{id}/data/{key}` (your personal token, the
[publish API](#publishing-a-version-over-the-api)'s door; the body is the value,
one JSON value, `null` deletes), **without** a new version. The page's script
reads it with `muster.data` ([the SDK](#the-sdk)): `subscribe` is called at once
with each value there is, then on each change; a page opened later gets the
current values. Newest value wins. Only the page's creator and your own token
write it; a share link's viewer reads it only through the page itself, so treat
it as visible to anyone with the link. An object's keys may come back in
another order (the database keeps them its own way).

**How it gets there.** The page's frame still has no network to muster: the
**shell** (muster's own document) holds one server-sent event stream —
`GET /s/<token>/live?since=<version>` for a link (the link is its only
credential, as every `/s/` route), `GET /pages/{id}/live?since=<version>` for
your own view (your session) — and hands each data value to the page over the
SDK's private port. A share link's stream says only **that** a new version
exists, nothing else, and carries only its own page's data. A write here
reaches open views within a quarter of a second (the page is read once for all
its open views, however many writes come); a change from another server
instance, or written any other way, arrives within 30 seconds (each open page
is re-read every 30 seconds). A stream ends after 10 minutes and the browser
reconnects.

**A stream lasts only as long as its link or your sign-in.** Revoking a link
ends its open streams before they send anything more (at once when this server
revoked it; otherwise before the next thing the stream would send, and within
30 seconds). The same holds for the feature being turned off, for your
session (an expired one; a sign-out ends a GoTrue session's streams at once,
while a password session's cookie is stateless, so signing out of one ends no
stream already open, as everywhere else in muster), and on a team's page for
your membership: removed from the team on this server, your open view of its
page stops at once; removed on another server instance, it is sent nothing
more once 5 seconds have passed since its last check, and ends within 10
seconds (the team sweep).

**Connections.** A stream is open only while its tab is visible: a hidden tab
closes it, and showing the tab again reopens it (a version missed meanwhile
reloads the page then). Your own view framed in a session's panel opens none.
On a server reached over plain HTTP/1.1 a browser keeps at most six
connections to one address, and each open page holds one; serve muster over
HTTP/2 (a TLS proxy in front does) to lift that. Streams are shared fairly:
each viewer (client address) of a link may open a few, and you a few of your
own; one past its share is answered *busy* with a time to come back, and the
browser comes back then, so nobody can switch live updates off for others.
A stream the browser gives up on is reopened after 5 seconds, doubling to 5
minutes.

## Capabilities

Every page runs in the [sandbox](#what-a-viewer-sees): no network, no `eval`,
no WebAssembly, no workers, no fullscreen, no pointer lock, no downloads, no
camera or microphone, and every send from [your own view](#the-owners-view) of
a scripted version confirmed (*Send as you?*). An agent that needs more for a
page — a 3D view from a CDN library, a game, a dashboard that calls an API —
asks with `page_capabilities_request`, and **you** grant it. Nothing is granted
by default, and no setting grants a request on its own (unlike
[sharing](#when-an-agent-shares)): you read each one first.

| capability | what the page gets |
|---|---|
| `network` | Each https origin the agent names (you see every one) is added to `script-src`, `style-src`, `img-src`, `media-src` and `font-src`, and becomes `connect-src`: a library from a CDN and an external API both work. Its requests carry `Origin: null` (the page's origin is still opaque), so an API must answer CORS for any origin. Only `https://host[:port]`, or `https://*.example.com`; never `http`, an IP address, `localhost` or a `.localhost` name, a port outside 1 to 65535, a bare `*`, a wildcard over a public suffix or over a domain with public suffixes beneath it (`*.co.uk`, `*.github.io`, `*.amazonaws.com`: the public suffix list), names for your own network (`.local`, `.lan`, `.home.arpa`, `.internal`, `.localdomain`) and the DNS services that answer with your own machine's address (`nip.io`, `sslip.io`, `xip.io`, `lvh.me`, `localtest.me`, `vcap.me`, `lacolhost.com`, `traefik.me`), a path, or muster's own address (`MUSTER_PUBLIC_URL`'s host and the pages listener's, on any port, or a wildcard over either; on a server with neither set there is nothing to compare against, so set `MUSTER_PUBLIC_URL`). At most 20. Without `workers`, `worker-src 'none'`. |
| `wasm` | `'wasm-unsafe-eval'` in `script-src`: WebAssembly. |
| `eval` | `'unsafe-eval'` in `script-src`. **A plain warning**: code built from text (`eval`, `new Function`) runs, which also makes injected text easier to run. Grant it only to a page you trust. |
| `workers` | `worker-src blob:` (and network's origins): `new Worker(URL.createObjectURL(blob))`. |
| `fullscreen` | `allow="fullscreen"` on the frame. |
| `pointer-lock` | `allow-pointer-lock` in the sandbox. |
| `downloads` | `allow-downloads` in the sandbox: an `<a download href="blob:…">` the page makes downloads. |
| `camera`, `microphone` | **Your own view only.** `camera=*` / `microphone=*` in the content's and the shell's `Permissions-Policy`, and on the frame's `allow`. A share link's viewer never gets them, even when granted: a link's viewer is a stranger on their own device, and granting a page *your* camera is not a decision about theirs. |
| `trusted-sends` | **Your own view only.** `muster.submit` from the page's own script is sent as you at once, without *Send as you?*; the response is still recorded as yours (`by_owner`). Never through a share link (a link's viewer's sends were never confirmed: they are the link's, not yours). |

Whatever is granted, the page never gets `allow-same-origin`, top navigation,
popups or modals; `frame-ancestors 'self'`, `form-action 'none'` and
`base-uri 'none'` stay. Its script is never muster's origin and reaches muster
only through the SDK.

**Asking.** `page_capabilities_request{page_id, capabilities, origins?,
reason?}` records what the page does not already have as its one pending
request (a new one replaces it, and its card is withdrawn) and sends you a
card: the page by its title, who asks, every capability and origin, the
reason. A request for what the page already has, or the same request again,
files nothing. New requests are limited per hour: 6 a page, 12 a requester
(an agent, a session's machine, a script's token) and 20 for you across all
your pages, counted from the pages' own logs (a restart forgets nothing). Each card decides only the request it describes: a
card whose request was replaced before it was attached is withdrawn. **Grant** or **Not now**, from muster or your paired phone; an answer
from a session is refused. A team's page files no card (no person is the
team): its creator decides on the page's screen. A script publishing [over
the API](#publishing-a-version-over-the-api) asks the same way.

**The page's screen** lists what the page may do, the waiting request with
**Grant** and **Decline**, a toggle for each capability and the network
origins, one per line, with **Save** (behind *Change what this page may do*;
a page with nothing granted or asked shows one closed *Capabilities*): you can
turn each one off at any time. **Grant decides exactly the request the screen
showed you**: if the agent replaced it since, your tap is refused (*That
request changed. Review it again.*) and nothing is granted. Every change is
logged on the page, under *Changes*: who requested, granted, revoked or
declined what, and when. The log keeps the newest 20 requests and the newest
50 decisions, each kind apart, so it always shows who asked last and what
you decided. Only a person who may
manage the page changes it: you, on a team's page its creator; never an
agent, a share link's viewer or another member of the team.

**A change applies the next time the page is opened** (the shell and the
page are never cached). The frame's `sandbox` and `allow` attributes and the
page's headers are built by one function from the same granted set, because
a browser applies only what both say.

**What you accept when you grant:**

- **network**: a script loaded from an allowed origin runs as the page's own.
  It can read everything the page shows and everything typed into it, and send
  it to any allowed origin. Grant only origins you trust as much as the page.
- **trusted-sends**: the page's script, including one loaded from an allowed
  origin, can send responses as you as soon as you open the page, without a
  confirm.
- **A grant is for the page, not one version**: it applies to every version
  the agent publishes later, as a share link shows the latest version.
- **A revoke applies the next time the page is opened**: a view already open
  keeps what it loaded until it reloads.
- **An allowed name may resolve to your own machine or network**: muster
  refuses the well-known names that do, but any domain's owner can point it
  at a private address.

## Showing information

Three read-only blocks show information in a shape a reader scans rather than
reads: a **callout** for the takeaway or a caution, **stats** for the numbers,
and **sections** for detail a reader opens only if they need it. They take no
`id`, send nothing and run no script, so a page of them (and markdown) is
script-free like a markdown page: your own view sends without the "Send as
you?" bar. They are drawn in the theme's tokens, so they follow the server's
theme. Titles, labels and values are plain text, escaped; a callout's and a
section's `text` is markdown, drawn as a markdown block's is (its links,
images and assets included).

A page reads best when it leads with the takeaway (a callout or stats first),
then uses headings and short paragraphs, a list or table for anything list-
or grid-shaped, and sections for long detail: one idea per block, and a
built-in block rather than `html` where one fits.

### Callout

```json
{"type": "callout", "tone": "warning", "title": "Deploy is paused",
 "text": "The nightly job failed twice. **Nothing was lost**; see the log below."}
```

`tone` is `info`, `success`, `warning` or `danger` (required): a tinted box
with an icon of its own per tone, so the tone is never told by colour alone,
and a word a screen reader reads first ("Warning:"). The box is a
`role="note"`. `title` is optional, one line of at most 120 characters;
`text` is required markdown, at most 8 KiB.

### Stats

```json
{"type": "stats", "label": "This week",
 "items": [
   {"value": "1,284", "label": "Signups", "change": "+12%", "tone": "good"},
   {"value": "3.1%", "label": "Churn", "change": "+0.4 pt", "tone": "bad"},
   {"value": "42", "label": "Open tickets"}
 ]}
```

1 to 6 tiles in a `<dl>`: each a big `value` (at most 24 characters), a small
`label` (80) and an optional `change` line (24) that `tone` colours — `good`,
`bad` or `neutral` — with an arrow (up for `good`, down for `bad`) so the
tone is not told by colour alone, and the tone's word for a screen reader. A `tone`
without a `change` is refused. The tiles wrap: several in a row on a wide
screen, two (or one) on a phone. `layout: "list"` draws compact key/value
rows instead of tiles (`"grid"`, the default, is the tiles). `label` is an
optional heading, at most 120 characters.

### Sections

```json
{"type": "sections",
 "items": [
   {"title": "What changed", "text": "- the importer\n- the retry policy", "open": true},
   {"title": "Full log", "text": "```\n...\n```"}
 ]}
```

1 to 30 collapsible sections, each a native `<details>`: its `title` (one
line, at most 120 characters) is the row a reader taps — or tabs to and opens
with Enter or Space — and its `text` (markdown, at most 64 KiB) shows under
it. Closed unless `open`.

### Layout notes

`page_create`, `page_update`, `officer_page_publish` and the publish API
answer a version that reads as a wall of text with `layout_notes`, beside
`phone_notes`. The notes are advice, never a refusal, and name the block as
`phone_notes` does (`blocks[i]`):

- a page whose blocks are all markdown, over 400 words in all, with no
  heading, list, table or quote anywhere: one note suggesting a callout or
  stats for the takeaway and sections for detail;
- a markdown block over 250 words with no heading, list, table or quote:
  `blocks[2] (markdown): a 310-word wall: break it up with headings or lists,
  lead with a callout or stats, or move detail into sections.`;
- otherwise a markdown block with a paragraph over 120 words:
  `blocks[2] (markdown): a 140-word paragraph: split it.`

Words are counted on the markdown source, leaving out fenced code. A block
gets one note at most, and a version at most 4, then one line saying how many
more. A version with nothing to say has no `layout_notes`.

## Sessions and officers

Three more read-only blocks draw a fleet report as cards a phone can scan,
instead of a markdown list per session and a table of officers: a
**session** card, a **fleet** of them grouped by state, and **officers**.
Like the display blocks they take no `id`, send nothing and run no script
(a page of them is script-free), are drawn in the theme's tokens (light and
dark), and every word on them is plain text, escaped. A state, a mode and
whether an officer runs are said in words on a chip, never by colour alone.

A card's `url` is where its **Open session** (or **Open officer**) goes: a
path naming one of this server's screens, such as `/agents/12`, or an
`http(s)` address. Anything else — `javascript:`, `data:`, `//host`, a
relative name, a path this server has no screen for — is refused when the
version is written. A tap opens it in a new tab, as a markdown link does.

Times (`last_active`, a message's `at`) are RFC 3339 (`2026-12-06T14:05:00Z`)
and are drawn as how long ago, as the Pages list draws them (*5 min ago*,
*3 h ago*, then the day), against the moment the page is opened.

### Session

```json
{"type": "session",
 "session": {"name": "api refactor", "state": "waiting", "host": "laptop",
   "status": "Asked which migration to run first",
   "last_active": "2026-12-06T14:05:00Z", "url": "/agents/12",
   "messages": [
     {"text": "Split the PR in two", "at": "2026-12-06T13:40:00Z"},
     {"text": "Continue", "at": "2026-12-06T13:55:00Z", "nudge": true}
   ]}}
```

One session's card. `name` (one line, 120 characters) and `state` are
required; `state` is `waiting` (drawn **Waiting on you**), `busy` or `idle`,
and anything else is refused. `host` is one line (80), `status` one line
(200). `messages` are the session's owner's messages, at most 200, in any
order: each `text` is plain words with its line breaks (at most 4000
characters) and `at` is required; `nudge: true` marks an automatic nudge
such as "Continue".

The card shows the name (cut with an ellipsis when it is too long; the whole
name is its tooltip), the state's chip, the host and how long ago it was
active, the status (at most two lines), the newest message that is not a
nudge (the newest nudge when every one is), and **Open session**. A tap on
the message opens the history — a native `<details>`, so the keyboard opens
it too — listing every message newest first in a list that scrolls on its
own; a nudge is dimmed and tagged **Nudge**. While it is open its row reads
**Close**, and a tap there closes it. A session without messages says *No
messages yet*.

### Fleet

```json
{"type": "fleet", "label": "Sessions",
 "sessions": [
   {"name": "api refactor", "state": "waiting", "url": "/agents/12"},
   {"name": "docs pass", "state": "busy", "host": "build-box"},
   {"name": "old spike", "state": "idle"}
 ]}
```

Up to 200 sessions, each the same object as a session block's `session`
and drawn as the very same card. They are grouped by state in a fixed
order — **Waiting on you**, **Busy**, **Idle** — each group headed by its
count, and each group keeps the order you wrote. A state with no sessions
has no heading (it is left out, not drawn as a zero). A fleet with no
sessions (`sessions` left out or `[]`) says *No sessions*. `label` is an
optional heading (120 characters).

### Officers

```json
{"type": "officers", "label": "Officers",
 "officers": [
   {"name": "Ops", "mode": "live", "running": true,
    "spend_today": 2.10, "budget_daily": 5, "cost_24h": 3.10, "cost_7d": 18.40,
    "tokens_24h": 1200000, "model": "a-model", "url": "/agents/3"},
   {"name": "Scout", "mode": "shadow", "running": false}
 ]}
```

Up to 50 officer cards, in the order written. `name`, `mode` (`live` or
`shadow`) and `running` (`true` draws **Running**, `false` **Held**) are
required — `running` left out is refused rather than drawn as Held. The
money fields are US dollars (numbers, not negative); `tokens_24h` is a
count, drawn short (*1.2M tokens (24h)*); `model` is one line (80).

`spend_today` against `budget_daily` is a bar: filled to the share spent
(*$2.10 of $5.00 today*); past the budget it is full, in the bad colour, and
says **Over budget**. With no budget (left out or `0`) there is no bar, only
*$2.10 today · no daily budget*; with a budget and no spend, *Budget $5.00 a
day*. An empty `officers` says *No officers*.

## Assets

The page's author (or its owner, over the API) attaches a file **once**, and
the page's blocks and script refer to it: full-size review media, a song, a
3D model, a library like three.js, a stylesheet, a font, a WebAssembly module
or a data file — anything a `data:` URI (inside the 512 KiB a version may
hold) cannot carry.

| | |
|---|---|
| images | PNG, JPEG, WebP, GIF, AVIF, SVG (an SVG is only ever an image: see [Never a page](#never-a-page)) |
| video | MP4, WebM |
| audio | MP3, Ogg (Vorbis or Opus), WAV, AAC, M4A, FLAC |
| 3D | glTF binary (`.glb`) and JSON (`.gltf`), OBJ and MTL, STL (ASCII or binary), USDZ |
| code and data | JavaScript, CSS, WebAssembly, JSON, CSV, plain text |
| fonts | WOFF2, WOFF, TTF, OTF |
| one asset | `MUSTER_PAGES_ASSET_MAX_BYTES` (200 MiB) |
| a page's assets | `MUSTER_PAGES_ASSETS_MAX_BYTES` (1 GiB) in all, and `MUSTER_PAGES_ASSETS_MAX_COUNT` (200) assets |

**The type is read from the file's bytes.** Every binary type has a
signature, and the bytes decide; a declared type (the request's
`Content-Type`, `page_asset_upload`'s `content_type`, `muster page asset add
--type`, or the file's extension) must be one the bytes may be, or the file is
refused (415) naming both. For a text file the bytes can say only that it IS
text — UTF-8, no control bytes, not HTML or other markup (an SVG apart), not a
PDF — so the declaration names which text it is (`.js`, `.css`, `.json`,
`.csv`, `.obj`, `.mtl`, `.gltf`); undeclared, a text file is plain text (or
JSON when it begins as JSON). A binary STL has no signature at all, so it is
taken only when declared as STL. HTML is no asset type, whatever it is
declared as.

**Attaching one**, from where the file is (muster-server never reads an
agent's disk, and the bytes never travel inside an MCP request):

- **A mirrored Claude Code session** calls `page_asset_upload{page_id, path}`,
  `path` relative to its working directory. Its host's `muster-mirror` takes
  the path out of the call, resolves it inside the session's working directory
  (after symlinks; a hidden file, a path outside it or a file swapped while it
  is read is refused, as for an ask's attachments), checks the type and size,
  and sends the file to `POST /mirror/pages/{id}/assets` with the host's
  mirror token and the calling session; the call goes on to muster with the
  asset's id, and answers its `ref`. An older `muster-mirror` forwards the path
  and muster answers that the host must be updated. Only the page's
  **author** adds one this way: the route acts for the host that made the
  page; any other page — another owner's, or the same owner's made by an agent
  or another host — answers 404.
- **The page's owner, over the API** — a script, or a dispatched agent handed
  the owner's personal token — runs `muster page asset add <page-id> <file>`
  (`--type` to name a text file's type, `--name` to store it under another
  name), which sends the file to `POST /api/pages/{id}/assets?filename=<name>`
  with the body as the file's bytes. The door is the [publish
  API's](#publishing-a-version-over-the-api): the owner's own personal API
  token only (the hook token and every other bearer 403, a session or none
  401), and it reaches every page the owner owns — an agent's or a session's
  included — and no other (another person's, or a team's, is the 404 of no such
  page). The answer is the asset's record, with its `ref`.

A dispatched agent is not offered the asset tools; one that calls them is told
to use `muster page asset add` with its owner's token.

Muster checks the bytes again whatever sent them. A refused file stores
nothing; the two caps refuse with their own codes, `asset_too_large` (the one
asset's) and `page_assets_full` (the page's or the count), before a byte is
read when the length is known, and the page's total is counted again under
its row's lock.

**Using one:** attach after `page_create` (a new page has no assets yet), then
publish a version whose blocks use the `ref`:

| in the page | the asset |
|---|---|
| markdown `![what it shows](asset:<id>)` | an image, a video player for a video, an audio player for audio (any other kind is left as written) |
| `<img src="asset:<id>">`, `<video src="asset:<id>" controls>`, `<audio src="asset:<id>" controls>`, a `<source>` or a `poster` | an image, video or audio |
| `<script src="asset:<id>"></script>` | a JavaScript asset, run **in its place, in order** with the page's own scripts (a `type="module"` one as a module) |
| `<link rel="stylesheet" href="asset:<id>">` | a CSS asset, applied in its place; an `asset:<id>` inside it names a font (or a loaded image) |
| `url(asset:<id>)` in the page's own `<style>` | a font |
| `await muster.asset("asset:<id>")` | `{url, type, size}`: a `blob:` URL of it (a stream's URL for a streamed video), for anything that takes a URL |
| `await muster.assetBytes("asset:<id>")` | its bytes, an `ArrayBuffer`: a glTF or STL model to parse, a WebAssembly module, JSON or CSV |

Name the asset by its whole `asset:<id>` in the page's script, as anywhere
else: a version's assets are the `asset:<id>` references its blocks hold, so
a bare id names an asset only if the version also refers to it that way.

The page goes in only once the scripts, stylesheets and fonts it names have
arrived (or failed: a failed script is skipped, marked
`data-muster-asset="failed"`); images and video fill in as they arrive, as
before. A model loader that fetches its file by URL cannot: the frame has no
network, `blob:` URLs included — use `assetBytes` and the loader's parse
(three.js's `GLTFLoader.parse(bytes, "", onLoad)`). A WebAssembly module
compiles only where the page's policy allows it (`'wasm-unsafe-eval'`, a
per-page capability).

A version may refer only to its own page's assets: naming another page's (or
one that does not exist) refuses the version, naming it. A gallery's items
must be images.

### How a page gets its assets

The page's frame has no network. The shell — muster's own document around it —
fetches each asset the version refers to (a link's with no credentials,
through its token; the owner's with their session) and hands the bytes to the
frame, where the SDK makes a `blob:` URL of each. A script or stylesheet
asset becomes an inline script or style element of its text, and a font a
`data:` URL, so the frame's policy needs no new source: it already runs the
page's inline script and style.

**A video or audio asset can stream** — play before it has all arrived — where
the frame's policy lets its media elements play one: the shell then asks
muster for a **stream** of it instead (`GET …/assets/{id}/stream`), a
short-lived capability URL (`/page-media/<cap>`, four hours) for that one
asset of that page, which the element reads in ranges (206), as it reads any
video. A link's stream ends the moment the link is revoked or the version
stops using the asset. The frame's policy plays one only when its
`media-src` names the stream route (`<origin>/page-media/`); today's policy
does not (it is the per-page capabilities' to grant), so the shell hands every
video over whole, as before, and the page shows meanwhile. A stream that will
not play is fetched whole. Until then the stream routes answer 404. A stream
is the one asset response that is `Cross-Origin-Resource-Policy:
cross-origin`: its reader is the frame's player, whose origin is not
muster's; its cap is the credential.

### Never a page

Every asset response — SVG and JavaScript included — goes out as its own
type, never HTML; as an **attachment** (opening its address downloads it);
with `X-Content-Type-Options: nosniff`; and under a sandbox policy that
allows nothing (`default-src 'none'; frame-ancestors 'none'; sandbox`), so
were it rendered as a document anyway it would have an opaque origin and run
no script. And it is served only to the shell's fetch or, for a stream, a
media element: a request the browser marks as a script, a stylesheet, a
frame, an image or a navigation (`Sec-Fetch-Dest`) is refused, so a page's
JavaScript asset can never run as a script of muster's origin. An SVG in an
`<img>` runs no script in any browser.

**Ranges.** Every asset route answers a `Range` (one range: 206 with its
`Content-Range`, a suffix `bytes=-N` too; past the end 416), and the whole
file without one. An open range (`bytes=N-`, a media element's) is answered
with at most 8 MiB, and the element asks for the rest. A link's byte budget
(all its viewers, a minute) is 2 GiB, or four whole views of a page at its
asset cap (`MUSTER_PAGES_ASSETS_MAX_BYTES`), or one asset at its cap,
whichever is most — so every asset can be served whole — and counts what
each read serves: a range's length, not the file's size. A `HEAD` is
answered from the record, spending nothing. An upload has no fixed
time limit: it has as long as it keeps arriving — at most a minute with no
byte, and on average at least 64 KiB a second once its first minute has
passed — and one that stalls or trickles is refused (408 `too_slow`)
within about a minute of falling behind, freeing its upload slot.

### Images in a markdown block

A markdown block draws exactly two kinds of image; every other image syntax
is shown as the text it was written as:

| written | drawn as |
|---|---|
| `![what it shows](asset:<id>)` | the asset: an image, a video player for a video, an audio player for audio |
| `![what it shows](data:image/png;base64,…)` — `png`, `jpeg`, `webp` or `gif`, base64 that decodes | an `<img>` of it, at most the column's width |

Not drawn: an `http(s)` address (the frame has no network), an SVG
(`data:image/svg+xml`) or any other `data:` type, a `data:` URI that is not
base64, and the syntax inside a code span or a fenced block (shown as code,
as written). An html block may use any `data:` URI the frame's policy allows.
An inline image counts toward the 512 KiB a version may hold; a large one is
an asset.

### Links in a markdown block

`[text](url)` is a link when `url` is an `http(s)` address or a **path that
names one of this server's own screens**: one `/`, then a path whose first
segment is a route muster serves to a browser, such as `/pages/12/view`
(another of your pages), `/tasks?x=1` or `/asks`. The set of first
segments is not written down anywhere: the server derives it from its own
route list (every `GET` route, minus `/api` and the machine-only routes the
browser listener refuses), so a path like `/usr/src/notes.md` or
`/owner/repo/pull/3` is not a link. Every other address is shown as the text
it was written as: `//host/…` and `/\host…` (a browser reads each as another
host), `javascript:`, `data:`, `mailto:` and every other scheme, and a path
without its leading `/`. A bare address in the text is linked only when it is
`http(s)`; a bare `/path` stays text. Chat messages, asks, task bodies and
comments are drawn by the same renderer and follow the same rules. Two
things differ: only a page draws a link to another page as an
[embed](#linking-another-page); and text that came from another site is not
linked by a path: a referenced task's body and its upstream
comments, a reply queued to go upstream, and a plugin's message or draft on an
ask card never link a `/path`, since it names a page of that site.

A click on a link opens it in a **new tab**, in your own view, in a session's
panel and through a share link alike (all three draw the page in the same
frame). The page's frame cannot open a window itself: it hands the click to
muster's page, which opens the address only if it is an `http(s)` URL or a
path naming one of muster's screens, and drops anything else.

A path names this server for everyone who reads the page, a link's viewer
included — and `/pages/12/view` is **your** view of that page, behind
sign-in. A link's viewer who is not signed in to this server (or may not see
that page) cannot open it: they see *Private page* in its place, unless that
page is shared too ([below](#who-sees-what)).

### Linking another page

A markdown link to another page of this server is drawn as an **embed**: that
page's title, and its picture when it has one, rather than bare words.

| the link is | drawn as |
|---|---|
| inside a sentence, a list, a table, a heading or a quote | **small**: the page's title, in the line, with a tiny picture |
| alone on its own line of a paragraph | **medium**: a card with its picture, title, summary and when it was last updated |

Linked by its own view (`/pages/12/view`, or `/pages/12`), by a share link
(`/s/<token>`), or by either under this server's own address, a page is
recognised. An embed always shows the page **as it is now**, so a page written
long ago has them too, with no new version. The link's own words give way to
the page's title. These stay plain links: a page's link to itself, one to a
page that does not exist, one in a code span or block, one asking for more than
the page (`?v=3`, `#part`), and a picture that links a page. At most **20** a
page are drawn; the rest stay links.

A block of its own says the size:

```json
{"type": "page", "page": 12, "size": "medium"}
```

`size` is `medium` (the default), `small`, one row with the title and the
summary, or `large`, the page's [content to read in place](#a-large-one). An
agent may name a
page it made, your chief any page it can read, and you, [over the
API](#publishing-a-version-over-the-api), any page of yours. Any other page is
refused in one sentence, the same whether that page exists or not, and so is
the page itself. When the page is deleted later, the block says *This page is
no longer available* (on a page with an `html` block, *Open page* still:
[below](#who-sees-what)).

A page with no summary is described by its own first words — the first
paragraph, list item or callout, never one that links another page — in an
embed only: a [link preview](#link-previews) shows a picture from the page and
never its words. Chat messages, tasks and asks draw a link to a page as a link,
as before.

#### A large one

```json
{"type": "page", "page": 12, "size": "large"}
```

shows the other page's content where the block stands, under a heading with
its title, which opens it. Only a block that says so is large: a link never is.

It is there **to read**. Prose, callouts, stats, sections, tables, galleries and
the session, fleet and officer cards are drawn as they are on their page.
Nothing in it runs, and nothing in it can be answered: a question, choice,
form, upload or approval shows its words and *Open the page to use this*; a
review shows its items, folded, and a chat its messages, each in the first of
its languages, without their decisions; a gallery shows its pictures without
the viewer or the picks; a video's place says *Open the page to play this*. An
`html` block shows its words and pictures, plainly (headings, paragraphs,
bulleted and numbered lists; not what [its own markup hides](#link-previews), and not its script or
styles), and *Open the page to see all of this part*.

Content taller than about half a screen is cut there, and **Show more** opens the
rest in place. That is only how it is drawn: the whole of what is shown is in
the document, so a screen reader reads it all, and the keyboard or a search in
the page that reaches a part out of sight opens it, and what was reached stays
where it is on the screen. The button keeps the keyboard, and nothing is
animated. A section the reader opens in it stays open when the window changes. (A page is put in its frame by muster's
script, so with scripts off in the browser no page shows, embeds included; if
only that button's part fails, the content is simply not cut.)

**Pages it links are small**, whatever the page itself asks for, so two pages
that show each other are no trouble. Each is decided again for whoever is
looking, exactly as in that page's own view ([below](#who-sees-what)).

**What it may take.** Past any of these it shows less, never an error:

| | limit | past it |
|---|---|---|
| large embeds | the first 3 of a page | medium |
| content | 128 KiB of drawn text and markup each | cut at a whole paragraph, item, row or line of code (one longer paragraph, at a space): *This is the first part. Open the page to read the rest.* When not even that is possible, medium |
| pictures | 8 each, at most 960 by 1200 pixels and 96 KiB (480 and 40 KiB in a gallery) | *Open the page to see this picture* |
| pictures of a page's large embeds together | 1.5 MiB | the same |
| embeds in it | count toward the page's 20 | links, or *Private page* for one the reader may not see; past 200 different pages, *Private page* |
| making the pictures | 4 seconds a request, for all of a page's embeds | the content without the rest of them, which are there the next time; content that could not be read in time is a medium embed |

Its pictures are made by the server and stand in the document, under the same
limits as an embed's small one ([below](#a-pages-cover)): the frame still
loads files of its own page only.

An open page does not follow the pages it shows: a new version of one is there
the next time this page is opened, reloaded or
[updated](#live-updates), and their live data is not shown.

#### Who sees what

What an embed shows depends on who is looking, so your view of a page and what
its share link shows can differ:

- **Through a share link**, a page is drawn only while it has a live share
  link of its own, and it opens through that link. Any other is a box that says
  *Private page*, the same for one that is private, deleted, revoked or was
  never there; the link's own words and address are left out too, since the
  words are usually the page's title. That holds for every address of this
  server that is a page's, however it is spelled and whatever follows it, past
  the 20 too. Revoking a page's link takes it out of
  every page that embeds it from the next time one is opened. A page shared
  only by an [older link](#sharing), whose address muster does not keep, counts
  as private: press **Share** on it once.
- **In your own view**, every page you can read is drawn. While your page has a
  live link, each one people with that link cannot see says so: *People with
  the link can't see this*.
- **On a team's page**, each member sees the pages they themselves may read,
  and *Private page* for any other.

The pages that a [large](#a-large-one) embed's content names go through the same
rule once more, from that page's side: a stranger sees there what its own share
link would show them, and you what your own view of it would. The words of a
link inside an `html` block that names a page, or whose address is relative
(`../7/view`: muster cannot tell what it names), are left out of it for
everyone (*another page*), and so is a card's address that names a page.

Two more rules are about the **agent** that made the page:

- **Through a share link, an agent's page shows only pages that agent could
  read itself**: its own, or any of yours for your chief. An agent holds its
  page's share link, so it could otherwise read your other agents' shared
  pages through it. To put another agent's shared page on a page, link its
  **share link**.
- **On a page with an `html` block, a page its agent did not make stays the
  plain link it wrote** (a `page` block says *Open page*, whether that page
  still exists or not), in your own view
  too: the block's script could read an embed and send it to the agent. Your
  chief's pages are the exception, since it may read any page of yours. A chief
  that runs in a window of one of your machines is not: its pages belong to the
  machine, where any other session could write that script. The script beside a
  large embed can read what is in it, so there the rule covers the pages it
  names too.

⚠ **What muster cannot take out of a shared page.** It knows only the
addresses it was told are its own (`MUSTER_PUBLIC_URL` and
`MUSTER_PAGES_PUBLIC_URL`): a link by any other name for the server, such as
its IP address, stays the link its author wrote, for everyone. And an address
or a title written where markdown makes no link — in a code span or block, a
bare `/pages/12/view`, a link broken by a blank line, an `html` block's own
markup — is the author's text, and is shown as it was written.

#### A page's cover

`cover` in `page_update`, the [publish API](#publishing-a-version-over-the-api)
or `muster page publish --cover` names the picture that stands for the page, in
embeds of it and in its [link preview](#link-previews): one of the page's own
image [assets](#assets), by its `ref`. Left out, it stays;
`""` removes it. A new page has no assets yet, so `page_create` takes none.
Without a cover, it is the first picture the page shows ([one it hides](#link-previews)
is not): in markdown, a
callout, a section, a gallery or an `html` block's `<img>`, an inline `data:`
image included, never one on another site. A page with neither has no picture,
and no gap where one would be.

In an embed, pictures are cropped to their middle and drawn small (at most 320 by 240
pixels), inside the page itself, so a page of many embeds stays light. A
picture is left out when its file is over 10 MiB, or decoding it would take more
than 64 MiB of memory: an ordinary photo of 12 megapixels and a screenshot of
3840 by 2160 fit, a progressive JPEG up to about 8 megapixels, a CMYK one up to
about 2.7, and a lossless WebP up to about 5 (less for a large file). So is an
SVG or AVIF over 48 KiB, which muster cannot scale.

### Written for a phone

A page is read on a phone more often than not. A markdown block's text wraps
wherever a line cannot otherwise fit (a long code span, URL or unbroken run),
images never exceed the column, and a table keeps each column at least 6rem
wide and scrolls inside its own box when it is wider than the screen.

`page_create` and `page_update` answer each published version with
`phone_notes` when a markdown block has a shape that still reads badly: a
table of more than 5 columns, an inline code span of more than 60
characters, or an image the block cannot draw. Each note names the block
(`blocks[i]`, as the call's array) and what to change. The version is
published either way; a version with nothing to say has no `phone_notes`.
A callout's text and each section's text are checked too (`blocks[i]
(sections) item k`). Beside them, `layout_notes` names a wall of text
([Layout notes](#layout-notes)).

**How it is shown.** The frame's policy is not widened: the page still has no
network. Muster's own shell — on muster's origin, outside the frame — fetches
each asset the version uses, through a link's token (`GET
/s/<token>/assets/<id>`, no credentials) or the owner's session (`GET
/pages/{id}/versions/{v}/assets/<id>`), and hands the bytes to the frame on
its private channel; the frame makes a `blob:` URL of each.

**The page renders at once.** Its markup goes in straight away, each
`asset:<id>` replaced by a **placeholder** — a `data:` URL of a 1×1
transparent image ending `#muster-asset-<id>` — on an element marked
`data-muster-asset="loading"`, drawn as a 16:9 box at the full width. As each
asset arrives, every `src` or `poster` still holding its placeholder is set to
the asset's `blob:` URL and the mark is removed (a `<source>`'s video is
reloaded), so the element's own `load` or `loadedmetadata` follows. An image of
another shape than 16:9 moves the layout once, when it arrives. One that
could not be loaded keeps its placeholder, marked `data-muster-asset="failed"`.
⚠ **A page's own script that reads an asset before it arrives sees the
placeholder**, not the asset: wait for the element's `load`
(`loadedmetadata` for a video), or read its `src` again after. An element the
script creates with the reference AFTER that asset has arrived keeps the
placeholder: create media from the markup, or before the page's `load`.

**Cached.** An asset's id never names other bytes, so each response is
`Cache-Control: private, max-age=31536000, immutable`, and the shell's fetch
uses the browser's cache: a repeat view does not fetch it again. Through a
link, each viewer's reads are capped (per link and client address, so one
viewer never throttles another), and so are the bytes all of a link's viewers
draw together ([Limits](#limits)); either answers 429 with `Retry-After`, in
its own words.

⚠ **On plain HTTP, an asset the owner's view cached outlives signing out.**
It is cached in that browser for up to a year (`private`: no shared cache
keeps it). Signing out sends `Clear-Site-Data: "cache"`, which empties it —
but a browser honours that only on a secure origin (HTTPS, or localhost), so
on a muster served over plain HTTP the owner's cached media stays in that
browser after sign-out. On a shared computer, serve muster over HTTPS, or
clear the browser's cache.

**Who can read one:** exactly who can read the page. A link serves only an
asset its page's **current** version uses (a revoked link serves none); the
owner's view serves an asset the version it shows uses. Another owner, and a
link of another page, get the one 404. Each response is served as every
uploaded file is ([uploads.md](uploads.md#serving-uploaded-files)), and
`Cross-Origin-Resource-Policy: same-origin`.

**How long it lives:** while any version of the page uses it — an older
version keeps its assets, which the owner's view of that version still shows
— and `page_asset_delete` refuses one in use. Deleting the page deletes every
asset with it (their bytes are under the page's own prefix, [below](#files)).

## Styling: theme and width

A page is drawn in **the server's theme**: muster's dark palette, with the
preset and accent an admin picked on Account → Theme
([ui-kit.md](ui-kit.md#the-theme)). Every document a page is served as — the
content and the shell, through a link and in the owner's view (a session's
Pages tab included) — inlines the same theme block `/ui-kit/v1/theme.css`
serves (the content's policy loads no stylesheet), so the page follows the
theme the moment it changes. The theme depends on the server only,
never on who is looking: a viewer's device or colour-scheme preference changes
nothing.

**Use the tokens, not colour literals.** The content defines these CSS
variables on its root, each following the theme:

| Token | For |
|---|---|
| `--bg` | the page's ground (`body` already has it) |
| `--s1`, `--s2` | a card or panel's surface; a raised one inside it |
| `--line` | borders, dividers, table rules, a stripe |
| `--edge` | an input's border (stronger than `--line`) |
| `--fg` | text (`body` already has it) |
| `--fg2` | secondary text: captions, hints |
| `--accent` | emphasis, a link, a button's fill |
| `--on-accent` | text on an `--accent` fill |
| `--good`, `--bad` | a success or an error message |

```html
<style>
  .card { background: var(--s1); border: 1px solid var(--line); border-radius: 12px; padding: 16px; }
  .card h2 { color: var(--fg); } .card small { color: var(--fg2); }
  table { width: 100%; border-collapse: collapse; }
  td, th { border-bottom: 1px solid var(--line); padding: 6px 8px; text-align: left; }
  .go { background: var(--accent); color: var(--on-accent); }
</style>
```

Don't set the page's background or its text colour with a literal: a
`background: #fff` is a white patch on a dark page, and `color: #111` with no
background of its own is unreadable on it. `page_create` and `page_update`
answer such a version with **`theme_notes`** (beside `phone_notes`), naming
the declaration and the token to use instead; the version is published either way.

**Full width.** The content is the frame's full width, for every block, with
a 16px gutter each side and room for the shell's header at the top: there is
no maximum width. A page that wants a narrower column sets one on its own
markup (`max-width: 44rem; margin: 0 auto`).

## Share links

A link is `https://<MUSTER_PUBLIC_URL>/s/<token>` (or under
`MUSTER_PAGES_PUBLIC_URL`, [for people outside your
network](#sharing-with-people-outside-your-network)), where the token is 256
random bits. It serves the page's current version until it is revoked. A link
that is unknown, waiting for approval, declined or revoked answers 404 with one
body, whichever it is.

A viewer's request is looked up by the token's **sha256**, compared in
constant time; the token itself is never the lookup.

### Sharing

**Share** — on the page's card in the chat, each row of `/pages` and the
page's screen — is one tap. It asks muster for the page's **one reusable
link** (making it on the first tap) and hands it to your phone's **share
sheet** (`navigator.share`, with the page's title); cancelling the sheet does
nothing. Where the browser has no share sheet, or it fails, the link is
**copied**, with a *Link copied* toast (and if the browser refuses the copy
too, the toast shows the link to copy by hand). Every later Share gives the
**same** link. The **⋯** menu beside it has **Revoke link** (it stops working
at once) and **New link** (the old link stops working and a new one replaces
it, in one step).

🔴 **The reusable link's token is kept encrypted at rest** (AES-256-GCM, a key
derived from `MUSTER_CONNECTOR_ENCRYPTION_KEY` and bound to the link's owner,
page and token hash) so Share can show it again; it is wiped the moment the
link is revoked. **Without that key** there are no reusable links, and Share
still works: each tap makes a new **one-off** (hash-only) live link and shares
or copies it — its address is in that answer only — so the page's screen
lists one link per tap; revoke the ones you no longer need there.

With the key, the address is fetched **as your finger goes down** on Share
(pointerdown, or focus from a keyboard), before the tap completes, so the tap
itself can open the share sheet at once — iOS Safari opens it only from inside
the tap. A press that turns into a scroll has made (or found) the page's ONE
link and given it to nobody; the card then says the page has a live link.
**Without the key there is no such fetch**: each ask would mint another
one-off live link, so a press or a tab-through would leave links nobody holds
(and fill the page's 10-link cap, which also refuses an agent's request) —
there the tap alone makes the link. If the tap still beats the fetch, the link is copied in the same
tap and the sheet is tried when it arrives; if the browser refuses it, the
toast says the link is copied, and the next tap shares at once. The Pages
screens draw the address on the button already. On a server without the key,
the ⓘ beside Share on the page's screen says so (*Sharing isn't set up on this
server*) and what Share does there; the setting it needs is in that ⓘ for an
admin only (anyone else is told to ask their admin).

**Older links** — every link made before reusable links existed, an agent's
link you approved on Asks, and every link made on a server without the key —
are **hash-only**: muster stores only the token's sha256, so such a link was
shown once, to whoever made it, and cannot be shown again. They keep working
and can be revoked; the page's screen labels them *an earlier link, which can't
be copied again*. Share does not reuse them — it makes the page's
reusable link beside them. ⚠ An agent's link **is** in that agent's
transcript, and so with its model provider: `page_share_request`'s result
carries it. Treat a link an agent shared as shared with whatever sees that
session.

### Link previews

Post a live share link in Slack, Discord, iMessage, WhatsApp, X or any app
that draws link previews, and it shows a card:

- **the page's title**;
- **its summary**: one line, at most 200 characters, that the page's author
  may write for this and for [embeds](#linking-another-page) (`summary` in `page_create`, `page_update` and the
  [publish API](#publishing-a-version-over-the-api)). Without one, as on every
  page made before summaries existed, it says *Shared from <your server's
  name>*, or *A shared page* when the server has no name;
- **a picture from the page**: its [cover](#a-pages-cover), or without one the
  first image the page shows, filling a card 1200 by 630 with the title and your
  server's [logo or name](branding.md) along the bottom;
- or, for a page with no image, **a title card**: the logo and name, the
  theme's colours and the title;
- **a short video**, only when the page's author
  [picks one](#a-video-in-the-preview).

🔴 **The picture goes out by itself.** Once a page has a live link, anyone who
sees that link in a chat sees the picture, whether or not they open the page,
and the app keeps its copy, **even after you revoke the link**. The page's
own words are never in a preview, only its title and its summary; put nothing
private in those two, and set `preview` when the page's images are not for
everyone who may see the link:

```json
page_update{"page_id": 12, "preview": "title"}
```

`"title"` is the title card whatever images the page holds, and no video;
`""` is the picture again. It is the **page's** setting, not a version's: it
holds for every version, later ones and any you make current again, until it is
changed. Over the API it is `preview` in the
[publish API](#publishing-a-version-over-the-api), and in a terminal `muster
page publish 12 --preview title`.

**You are told first.** The page's own screen shows that picture as **In
a chat**, with one sentence behind its ⓘ saying what a chat will show. The
page's card in the chat, the tooltip of **Share** in the page's view and the
card that asks you to approve a link say it too.
An agent gets the same as `preview_shows`.

- **Which pictures.** A JPEG, PNG, WebP or GIF (the first frame), within the
  same size limits as [an embed's](#a-pages-cover). An SVG or AVIF, a
  damaged or larger file, or one under 64 pixels on a side gives the title card,
  never an error; `preview_shows` says so of the last three once the card has
  been asked for. A picture on another site is never fetched, and neither is
  anything of a page this one embeds.
- **An image nobody sees is not picked**: in an `html` block, one in a comment,
  a `<template>`, a script or a `<noscript>`, or one that is `hidden` or
  `display:none` by its own attributes, or inside something that is. **One
  hidden by a stylesheet's class, or by a script, can still be picked**, since
  muster does not run the page: name a `cover`, or set `preview` to `"title"`.
- **How it is cut.** An ordinary shape fills the card, cut at its edges. A
  portrait, a banner or a small picture is shown whole over a blur of itself;
  one more than 4 times as wide as it is high is first cut to its middle, and
  one more than 2½ times as high as it is wide to its top.
- **The title on it.** A title with a character the font lacks (Chinese,
  Japanese, Korean, Arabic, Hebrew, an emoji) is left off the picture; the app
  still shows it as text.
- **Chat apps keep their own copy.** They fetch the preview once and store it.
  [Revoking](#sharing) the link stops muster serving the page and the picture
  at once, but a card already in a conversation stays there until that app
  drops it: delete the message to remove it. A new version, cover, logo or
  theme gives the picture a new address, so a link posted again shows the
  new one; an app may still show its old copy for a while.
- **The app must reach the link.** Its server, not your phone, usually fetches
  the preview, so a link only your own network can open gets none. Turn on
  [the public pages listener](#sharing-with-people-outside-your-network).
- **muster must know its own address**: `MUSTER_PAGES_PUBLIC_URL`, or
  `MUSTER_PUBLIC_URL`. With neither, a preview has the title and the summary
  and no picture.
- **Only a live link has one.** A link that is waiting, declined, revoked or
  unknown is the same 404 as ever, for the page, the picture
  (`/s/<token>/card.jpg`, or `card.png` for a title card; either address serves
  the page's current card) and the video alike, and your own view of a page has
  no preview. Search engines are still told not to index a shared page.

#### A video in the preview

`preview_video` names one of the page's own MP4 [assets](#assets) for an app that
plays video in a chat. It is never chosen for you, not even from a page that
shows one, and the page itself need not show it:

```sh
muster page asset add 12 teaser.mp4            # prints its ref, asset:<id>
muster page publish 12 --cover asset:<image id> --preview-video asset:<video id>
```

(or `page_update{page_id, cover, preview_video}`; the blocks may be left out.)
It must be **H.264** in an MP4 of at most **8 MiB**, and is refused otherwise,
as is a file cut short. muster reads its size and codec from the file and does not convert it. Two
things are taken with a note in `preview_notes`: a file whose index is at its
end, which starts slowly (`ffmpeg -i in.mp4 -c copy -movflags +faststart
out.mp4`), and colour few devices decode (`-pix_fmt yuv420p`).

The link's page then carries `og:video` tags beside the picture, which is what
an app shows until the video plays. By
[Discord's documentation](https://docs.discord.com/developers/link-previews/overview)
it plays such a file, shows no description beside it, and keeps a preview about
30 minutes. **What other apps do with it is up to them**: many show the picture
only.

The file is served at `/s/<token>/preview.mp4`, in ranges, while it is the one
picked on the page's current version. Another video, none, `"title"`, or
revoking the link ends that address at the next request, in the middle of a play
too; an app that made its own copy keeps it. No other file of the page can be
read there. It counts toward the link's [limits](#limits): 2 GiB a minute at the
least, 256 whole plays of the largest video.

### Sharing with people outside your network

A default install is reachable only over your own network (your tailnet), so
a link under `MUSTER_PUBLIC_URL` does not open for a client outside it. To
let it, turn on the **public pages listener**: a port of its own that serves
share links and nothing else.

```sh
MUSTER_PAGES_PUBLIC_LISTEN=:8108
MUSTER_PAGES_PUBLIC_URL=https://pages.example.com
```

([configuration](configuration.md#muster-server-optional-features)). Then
**you** make that port reachable from outside: a reverse proxy, a tunnel or
Tailscale Funnel pointed at it. muster only opens the port. Keep everything
else as it is: the rest of muster stays on your network.

- **What it serves**: a link's page (`/s/<token>`), its content and its
  images and video, the picture and video of its [preview](#link-previews), a viewer's submit and upload, and the shell's logo and
  icon. That list is one list in the code (`api.PagesPublicRoutes`). Every
  other path is a 404 there, including `/`, `/api/`, sign-in, `/plugin/`,
  MCP, `/health` and `/metrics`.
- **No credential crosses it.** Only a short list of request headers is
  passed on (`api.PagesPublicRequestHeaders`: the body's type and length,
  `Accept*`, the caching headers, `Range`, `Origin`, `Referer`,
  `User-Agent` and `Sec-Fetch-*`, plus your `MUSTER_CLIENT_IP_HEADER`, which
  muster believes only from `MUSTER_TRUSTED_PROXIES`). Every other header,
  cookies included, is removed before muster sees the request, and no
  response sets a cookie, so your own signed-in browser gets nothing more
  there than a stranger does. There is no CORS on it.
- **A slow client is cut off.** The listener has its own timeouts: 30 s to
  read a request (a submit has 15 s for its body, an upload its own minute),
  2 minutes to answer it, and 1 minute for an idle connection.
- **The links you hand on** (Share, an agent's `page_share_request`, the
  page's screen) are written under `MUSTER_PAGES_PUBLIC_URL`. Your own view
  of a page and every other link stay under `MUSTER_PUBLIC_URL`. A token
  works on both listeners, so a link handed on earlier keeps working on your
  network.
- **The same limits apply**: the rate limits, caps and refusals in
  [Limits](#limits) are the share routes' own, on either listener. They are
  counted per client address, so behind a proxy or tunnel set
  [`MUSTER_TRUSTED_PROXIES`](configuration.md#client-addresses-behind-a-proxy),
  or every viewer shares the proxy's one address. One difference: on this
  listener an address past the failed-lookup limit is answered 429 for the
  minute **before** its link is looked up, so it cannot open even a live
  link until then. On your own network a throttled address still opens a
  live link, and only its misses are refused.
- Prefer a hostname of its own for `MUSTER_PAGES_PUBLIC_URL`, not muster's:
  a page link's shell then shares no origin with your muster.

### When an agent shares

What an agent's `page_share_request` does is **the page owner's own choice**,
the switch **Let my agents share pages without asking** in the Pages section of
their Account page. It is per user, **on for every user until they turn it
off**, and only they can flip it (a signed-in, same-origin write of their own
row; no agent or session token reaches it). It is not a server setting. A
choice already saved is kept: a user who had it off (including one whose
preferences row was written, off, before the default changed) stays off until
they turn it on. A team's pages, if a team-owned agent makes one, ALWAYS get the ask
flow, whatever is stored: nobody signs in as a team, so nobody could turn it
off for one. And a session on a machine the [step-up gate](design/officers-on-hosts.md)
covers — one that runs a host officer or starts agents for the chief, or a
session mirrored to another muster — ALWAYS asks, even with the switch on: any
process on such a machine can name your session, so its request proves
nothing about who sent it. **An opencode or Codex session asks for every new link, on
every machine**, even with the switch on
([why](attention.md#what-needs-your-tap)). Only a link you made live yourself is
handed to it with no question, with the switch on and on a machine that gate does not
cover. A call that names a Claude Code session, and that muster could not confirm came
from it, always asks.

- **Off** — the agent asks, and you approve, below.
- **On** (everyone's default) — for your pages the link goes **live at once**, and the agent is given
  its address: the page's reusable link (the one you may already have shared,
  or a new one the agent made), or, without the key, a new hash-only link. No
  question is filed. 🔴 **No one approves it**: anything the agent publishes is
  public to whoever it gives the link, before you have looked. You are
  **told**: a push (*Page shared: <title>*, opening the page's screen), the
  chat's page card says *Shared by <agent>*, and the page's screen lists the
  link as *made live by <agent> without asking you*, with Revoke beside it.
  An agent can still share only a page it made for you — never another
  agent's page, never another member's.

While it is off:

- **An agent asks** with `page_share_request`. That files a **pending** link
  and a question for you on the Asks page and your phone: *Share the page
  “<title>”? <agent> asks to let anyone who has its link open it.*, saying the
  link always shows the page's latest version — a version the agent publishes
  after you approve is shown with no new approval — with **Open the page**
  ([your own view](#the-owners-view) of it, one tap away; the question holds no
  address) and **Approve link** /
  **Not now**. Approve link makes the link live; Not now declines it for good.
  Only you can decide it, in muster or on your paired phone: a mirrored
  session's `attention_answer` is refused, and so is any answer that is not one
  of the two. A dispatched agent is told your answer as a new message; a
  mirrored session reads it with `attention_wait{id: ask_id}`. The agent got
  the link's `url` when it asked; it opens the page once you approve.
- **You share it yourself** with **Share** (above), whatever the switch says.
- **Revoking** (on the page's screen, or `page_link_revoke`) stops it at once
  and withdraws its card if it was still waiting.

At most 10 links per page may be pending or live together.

## The page itself

A link's viewer and you see the same page under the same header: one slim
row (about 40px) with the instance's logo and name, and the page's title on
one line, cut short with an ellipsis (the whole title shows on hover). The
header slides away as the page is scrolled down and comes back on any scroll
up, whenever the page is near its top, on its own 3 seconds after the page
last scrolled further down, and at most 8 seconds after it hid, whatever the
page does — after which it hides again only on a fresh scroll down of more
than its own height; it is always there when the page opens. The page cannot hide it on its own: the frame reports its scroll on a
private channel the page's own script never holds (it is connected before any
of the page's script runs), and the shell only accepts
a number there.

### The owner's view

`/pages/{id}/view` (any version with `?v=N`) is the page as a viewer sees it,
signed in as you. **What you send from it is recorded**, as yours: a form, an
answer, a file go through the same checks, size limits and rate limits as a
link's, and show on the page's screen and in `page_responses` as yours
(`by_owner`), not a link's. A link's lifetime caps (its 1000 responses, 50
files and 64 MiB of responses' data, [below](#limits)) are not yours: what
you send from your own view counts toward none of them and is never stopped
by one; only the rate limits bound it. A response from an older version (`?v=N`) answers
that version: it is checked against version N's components and recorded with
its number. Your own responses do not notify you.

**A page with no `html` block sends at once.** When the version you are
looking at has no `html` block, nothing but muster's own script runs in it,
so every send from it is your own press of one of muster's components:
**Approve**, an answer's **Send**, a Save — and it is recorded at once, with
no bar (the operator's decision, to make approving asks quick). It goes
through the same route, checks and size cap as below. The flip side: on such
a page one click records, so a mis-click records too (send again, or tell the
agent). muster decides this when it draws your view, from that version's
blocks; nothing in the page can turn the bar off.

🔴 **On a page with an `html` block, nothing is sent as you until you confirm
it.** Every send from your view of such a version — a form, an answer, a
file, or something the page's own script sends, the moment it opens or
later — first shows muster's own **Send as you?** bar at the bottom of the
screen (a sheet on a phone, a box at the bottom centre on a wider screen).
It says which component it is for and shows what will be sent: **every
field**, one per line, each name and value written as JSON (`"email":
"me@example.com"`), so a line break, a control or an invisible or
direction-changing character shows as its escape (`\n`, `\u202e`) instead of
faking a second line or reordering the text; the box scrolls. For files, each
file's name (written the same way) and size. Nothing is ever cut: a send too
long to show whole is refused (*This is too much to show you before sending;
nothing was sent.*). The data is shown after muster has turned it into JSON
— what JSON cannot carry is gone, a date is its ISO text — so **Send**
records exactly what you read. **Cancel** records nothing, and the page is
told *Not sent*; so does **Escape** while the keyboard is in muster's part
of the screen (if it is in the page, muster cannot see the key: tap Cancel).
**Enter** sends while the keyboard is in the bar — it takes the keyboard when
it opens, unless you are typing in a box of muster's own (the page
switcher's search): then the keyboard stays where you are typing, and you
click **Send** or Tab to it. Only a plain, fresh press after the bar's first half second sends. Any
other key in the bar — a letter, Shift, Ctrl, a held Enter — starts the half
second again, and an Enter anywhere else on the screen (the version button,
the switcher's search) never sends, so the press that opened the bar, or typing
meant for something else, cannot also confirm it. Mind the flip side: once
the bar has been open for half a second, one Enter confirms it.
Left alone for 10 minutes, the bar cancels itself. The bar is muster's,
outside the page: the page's script cannot reach it, press it or change
what it shows. Send is never focused when the bar opens, and a press of the
bar in its first half second does nothing and starts that half second
again, so a burst of taps that opened the bar cannot also press Send; Send
then takes a press that begins on it. One send waits at a time — another,
while the bar is open, is refused (*Another send is waiting for your
answer.*). A viewer through a link sees no bar: what they send is recorded
as before, turned into JSON the same way.

### Dictating an answer

In your own view of a page with **no `html` block**, on a server with
[dictation](dictation.md), every text box of muster's own components has a
**microphone** under it: a chat's Feedback note, a form's `textarea` field,
an approval's comment, a multi-line question's answer and a review's *What
should change?* note. Tap it and speak;
while it records it shows a ✓ and the time recorded so far. Tap it again and
the transcript is **inserted into the box at the cursor** (with a space either
side where the text needs one). **Nothing is sent**: read it, edit it, then
press the component's own **Send** or **Approve**, which records it at once,
as every press on such a page does. One box records at a time; while it does,
the other microphones are disabled. A second tap while the microphone is still opening cancels. If nothing was heard, the recording could
not be made or the transcription failed, the box is left as it was and the
reason shows beside the microphone.

**Transcribe & send.** While a box's microphone records, the component's own
send button — a form's or a question's **Send**, a chat note's **Send** (its
`submit_label` too, such as *Send feedback*) — reads **Transcribe & send**.
Press it (or Ctrl/⌘+Enter) and the recording stops, is transcribed, the
transcript goes **after** what the box already holds, and the component is
sent at once, exactly as that button sends it. The button is disabled while
it transcribes; if nothing was transcribed, nothing is sent, the button gets
its own words back and the reason shows beside the microphone. Tapping the
microphone itself still only inserts. An approval's comment (two decisions,
no one send button) and a review's notes (one Save for the whole review)
keep only the microphone.

The recording is made by muster's own frame around the page (the shell), with
the same recorder, limits and `POST /transcribe` as every other microphone
([Dictation](dictation.md)): the page itself is still denied the microphone
and the network. The microphone is in the page's boxes only for that reason:
on a page with no `html` block no script but muster's own runs there. So:

- a page **with an `html` block** has no microphone in its boxes (its own
  script could otherwise press one);
- a **share link's viewer** has none: `/transcribe` is yours alone;
- a [team's page](#a-teams-pages) has none in a member's view.

### Answering by keyboard

muster's own components can be answered without the mouse, on any page:

- **Tab** walks every control in page order: each option of a choice (a
  single choice is one stop; the arrow keys move between its options), the
  fields, **Approve** and **Decline**, a gallery's **Pick** buttons, a
  review's item toggles and decision buttons, then the component's submit.
  The control with the keyboard has a visible ring.
- **Space** picks the option or presses the button that has the keyboard.
  **Approve** and **Decline** send that decision at once (one press, one
  decision, as a click).
- **Ctrl+Enter** (**⌘+Enter** on a Mac) anywhere in a component — in a text
  box too — sends that component, as its submit button would; the hint beside
  each submit says so. In an approval it sends the decision that has the
  keyboard (anywhere else in it, it asks you to choose). A held key sends
  once. **Shift+Enter** in a multi-line answer is a new line.
- After a send, the keyboard moves on to the next component below that you
  have not sent from this view, scrolled into sight. For half a second its
  first control ignores a press (a double press, double tap or double
  Ctrl+Enter never answers two asks); typing in it starts at once. On a page without an
  `html` block that is the whole loop: Space, Ctrl+Enter, the next ask. On a
  page with one, Ctrl+Enter opens **Send as you?**, and a fresh **Enter**
  after its half second sends.
- In a [chat](#chat), Ctrl+Enter on **Approve** or **Don't reply** sends
  that decision, and in the feedback note it sends the feedback (never
  Approve); anywhere else in the chat it asks you to choose.
- In a [review](#review), Ctrl+Enter anywhere in it is **Save**. After
  **Approve** or **Drop** on an item (Space or Enter on the button), that row
  folds and the keyboard moves to the **next undecided item**, unfolded, on
  its first decision button — through the same half-second window, so a
  double press decides one item, never two. **Change** moves the keyboard to
  its note instead. With [ranking](#ranking), Tab also reaches each
  approved or changed item's rank badge (before its title), and Space or
  Enter ranks it; the badge then ignores a press of itself for the same
  half second, and Ctrl+Enter still saves at once.

Your header starts with the **menu button** (☰) every other screen has. It
opens the same sidebar over the page, at every width; the ✕, a tap beside it
or Escape closes it. The sidebar is loaded on the first tap, in a frame of
muster's own (`/ui/nav/frame`), never while you only read, and the page cannot
read, open or move it. A link's viewer has no menu button, nor has the page
opened in a session's panel, which already sits beside the sidebar. On a phone
the instance's logo makes room for the title (the sidebar shows it), and the
session button below is its icon alone.

After it come **breadcrumbs** where the instance's name would be:
**Pages ▾ ›**, one button that opens the [page switcher](#switching-pages)
(its **All pages** goes to the Pages screen), and on a team's page the team's
name after it (as words: there is no screen of one team's pages). On a narrow
screen the team's name is cut short first, then the title; the header stays
one row.

**Tap the title** to read all of it: a small popover with the whole title,
wrapped, then *Page #12 · v3 · updated today at 9:14* (the page's id, the
version you are viewing, and when the page last changed, in your own time
zone), and **Copy ID**, which puts the id on your clipboard.

Your header also has the **version** you are viewing, as small text with a
chevron (`v3 ▾`). It opens a list of every
version, when it was made in words (*today at 9:14*, in your own time zone)
and which is current (the one links show); tapping
one views it. Under the list is **Page details**, the page's screen. Both
popovers are a sheet from the bottom on a phone and hang under the header on
a wider screen; one is open at a time, and Escape, a tap outside or its own
button closes it.

**Share** ends the header, as an icon (the same Share as everywhere else): on a device
with a share sheet it opens it with the page's link; otherwise it copies the
link and says *Link copied*. It is drawn only for someone who may manage the
page — its owner, or on a team's page the person who started the agent that
made it (a manager of the team, once that person has left it); any other
team member does not see it here, and shares from the Pages screen instead.
A link's viewer sees none of these: their header is the instance's brand
and the title.

Beside the version is the **session that made the page**: a button with its
name, one tap to it. For a page a mirrored Claude Code session made, that is
the session's view in muster, at the window it runs in **now** — muster
records the session (not its window, which moves) when the page is made, and
looks it up among your own machines when you open the page. For an agent's
page, the agent's page. The version list says *Made by …* with the same
link, and so does the page's screen. When the session cannot be found — it
has ended, its machine is offline, or the page was made before muster
recorded sessions — there is no button and no link, only its name on the
page's screen: muster never guesses a window. Only you see it; a link's
viewer never does.

`/pages/{id}/preview`, the view's former address, redirects to it.

## A session's pages

When you look at a session, the pages it made are a tap away. The session's
header has one **Open** button (an icon and a count on a phone) that counts
its [previews](previews.md#what-you-do), its pages and its
[open asks](attention.md#a-sessions-asks) together, and opens a panel with
three tabs, **Previews**, **Pages** and **Asks** (swipe between them on a
phone). It is drawn whenever the session has any of them. Pages need no viewer
plugin. The panel opens on a tab that has something: the one you used last on
this browser when it has, otherwise the first that has.

The **Pages** tab is the [Pages screen](#the-pages-screen)'s own list —
the same search box, **Waiting on you** chip and rows (number, maker, badges,
**⋯** with Share and Details) — with the
[session filter](#finding-a-page) on: the pages the session **created**,
newest activity first, as on the Pages screen. Tap a row to read the page in the panel (your own view of it,
with its version list), or **Open full page** for `/pages/{id}/view`. A
search typed there narrows the session's pages without leaving the chat
(Enter included), and is still there when you come back from a page. **See in
Pages** opens the Pages screen with the same filter. The **From …** chip's
✕ widens the panel's list to every page right there (your search and filters
kept), without leaving the chat. The chip then stays, drawn off: tap it for the
session's pages again. Widening lasts only while you look: switch tabs, come
back from a page or reopen the panel and the tab is the session's list again.
The Open button's page
count is the same query as the list, so they always agree.

Which session made a page:

- **A dispatched agent's** pages are on its page (`/agents/{name}`): the
  pages its tools made.
- **A mirrored window's** pages are every page made **in that window** on
  that machine (its tmux window), whichever Claude Code (or opencode)
  session made it, so a `/clear`, a restart or a resume in the window keeps
  them. muster records the session and the window a page came from when the
  page is made. The window also lists the pages made by the session running
  in it now, wherever that session made them.
- A window on another machine is never the same window, even with the same
  name. A tmux server restart reuses window ids, so a new window can match
  an old one of the same tmux session name on the same machine.
- **A page a mirrored session made before muster recorded sessions** has no
  session or window to match, so it is listed under no window. A page made
  after muster recorded sessions but before it recorded windows is listed
  only while its session runs in the window. Both are still on the Pages
  screen.
- Only your own pages are listed. A team session's window lists none: a
  team's pages are the team's, and its members do not see them.

## The Pages screen

The sidebar's **Pages** tab (there only with pages on) lists the 20 pages that
changed last, each opening [your own view](#the-owners-view) of it, with how
long ago it changed and whether it is **Live** or has links **waiting** for
your approval. The tab's list is read only once you open the tab, and again
every minute while it is shown. **All pages** at its foot opens this screen.

`/pages` lists your pages, newest
activity first. Each row is the page's title, its number (**#12**, small and
muted: what an agent's tools call its `page_id`, and what the search box
takes), who made it and how long ago it last
changed (*Updated just now*, *Updated 5 min ago*, *Updated 3 h ago*, *Updated
2 days ago*; from a week back the day, *Updated on Nov 11*), and a badge only for what
is there: the version (**v3**, when there is more than
one), **Live** (it has a live link), **2 waiting** (links waiting for your
approval) and **3 replies** (responses). Tapping a row opens [your own
view](#the-owners-view) of the page; its **⋯** holds **Share**, **Details**
(the page's screen) and, when the page has its Share link, **Revoke link** and
**New link**. What the screen is for is behind the **ⓘ** beside its heading.
The list takes the whole width beside the sidebar, as the Asks page does: its
rows flow into one column on a phone or tablet and up to four on a very wide
screen, read left to right.

### Finding a page

Over the list, once there is a page, are a search box and two filters (three
when the list is a session's). They narrow the list together, and each is in the address, so a filtered list
is a link you can bookmark, a reload keeps it, and it works with no script:

- **Search pages** (`?q=`). A number — `12`, `#12` or `page 12` — lists the
  page with that number first, when there is one, then every page whose title
  or maker's name holds the digits (`12`), in the list's own order. So a
  number that is no page's number still finds the titles that spell it. The
  page with that number is found even when it is older than the pages the list
  shows at once (the newest 500; past that the list says so).
  Anything else finds the pages whose title, or whose maker's name as the row
  shows it, holds the words (any case). (The Asks search is different: there a
  number finds that ask or draft only.)
- **Waiting on you** (`?waiting=1`; the chip shows how many pages). A page is
  waiting while, at its current version, either
  - an **approval**, or a part marked **required** — a question or choice with
    `required`, a form with a required field, a gallery whose `pick` is
    `required` — has no answer (an upload has no required mark, so it is never
    one); or
  - it asks something (a question, choice, form, upload, approval or gallery
    pick) and **nothing** on it has been answered yet.

  So a page whose required parts and approvals are answered is done, whatever
  optional parts are left, and an all-optional page is done once anyone
  answers any part of it. Anyone's answer counts: yours, a teammate's, or one
  sent through a link. An answer sent to an older version does not count: a
  new version asks again. A page that asks only through its own script (an
  `html` block) cannot be judged, so it is never listed here; the list's ⓘ
  says so.
- **Made by** (`?by=`), drawn only when the list holds pages by more than one
  maker: only the pages one of them made, named as the rows name them.
- **From a session** — a chip, **From** and the session's name (or **From
  this session** when it has no name of its own), drawn only while the filter
  is on: only the pages that session made, by the rules of
  [A session's pages](#a-sessions-pages). It is set by the Open panel's
  **See in Pages**, and is in the address as the Open button names the
  session: `?host=&session=&window=` for a mirrored window (all three: a host
  alone, or a session with no window, names none) or `?agent=<name>` for a
  dispatched agent. Tap the chip (its **✕**) for every page, the search and
  the other filters kept. The session's pages are read as that session's,
  not picked out of the newest 500, so an older one is never missing. A
  session that is not yours, or a window your machines no longer list, lists
  no pages.

With a script the list follows each keystroke and change at once, without a
reload, and the address follows it (no new history entry per keystroke); Enter
does the same as a plain form submit. Without a script, Enter searches and
**Apply** applies the filters. When nothing matches, the list says **No pages
match.** with **Clear filters** beside it. **/** puts the cursor in the search
box whenever you are not already typing in a field — on this screen it does
that instead of opening the search palette.

### Relative times

A row's time (and a card's in the [page switcher](#switching-pages)) says how
long ago, against your own clock, and redraws itself about once a minute while
the screen is open: *Updated 5 min ago* becomes *Updated 6 min ago* without a
reload. Hover over it for the exact date and time in your own time zone; on a
touch screen, press and hold it. Other screens keep their day words (*today
at 9:14*).

### Switching pages

In [your own view](#the-owners-view) of a page, **Pages ▾** in
the header opens the page switcher: your pages as cards, each
with its title, its number, who made it and how long ago it changed. **All
pages**, under its search box, goes to the Pages screen (in a session's Open
panel, in a new tab). The switcher is the Pages list in
another shape:

- **The same pages, in the same order**: every page the list shows you (your
  own and your teams'), newest activity first.
- **It opens where you are.** The page you are on is marked and scrolled to
  the middle, so the pages changed just before and after it sit right above
  and below. The list scrolls.
- **Search** at its top is the list's own search (a number such as `12` or
  `#12`, a title's words, a maker's name), asked for as you type.
- **A card opens that page's view.** In a session's Open panel, where the
  view is framed and the panel's header names the page it opened, a card opens
  the page's full view in a new tab instead, as the view's other links to
  muster's screens do there.

**Ctrl+K** (**⌘K** on a Mac) opens it with the cursor in its search box — also
while the keyboard is in the page itself, unless you are typing in one of its
fields or the page uses Ctrl+K itself. On a Mac, in a text box of the header's
own (the switcher's search), only **⌘K** opens it: there Ctrl+K
deletes to the end of the line. **↑** and **↓** move through the cards, **Enter** opens the highlighted
one, and **Escape** closes it and puts the focus back on **Pages**. **Tab** from the
search box reaches **All pages**. On a phone it
opens as a bottom sheet the width of the screen.

Its cards are fetched when you open it, never with the page. A link's viewer
has no switcher: it is only in your own view.

A page's screen (`/pages/{id}`) has, under the title, who made it and the
version shown:

- **Open** — [your own view](#the-owners-view) of the page — and **Share**. When
  the page has its Share link, a **⋯** beside them has **Revoke link** and
  **New link**. The screen never spells an address.
- **Links**, only when the page has one. Each live or waiting link: its state,
  who asked, when it was made in words (*Made today at 9:14*; the exact time
  is its tooltip), whether it is the page's Share link or an earlier one,
  **Copy** on the page's Share link (the one link whose address muster
  keeps, on any device), and **Revoke**. Revoked and declined links are
  folded under **Past links (n)**. (There is no separate "make a link"
  button: Share and ⋯ → New link make every link.)
- **Versions**, only when there is more than one: one row per version, newest
  first (*v2 · current · today at 9:14*; its exact time and size are the
  time's tooltip); tapping a row views that version. An older version's
  **⋯** has **Make current** (a rollback: the version becomes current, every
  link shows it, nothing is deleted). The newest 50 are listed, and the
  current version always is, wherever it is; the other older
  ones fold under **Show N older versions**, which opens in place, each with
  its own **Make current**. The view's version menu (*vN ▾* in its header) folds
  them the same way.
- **Responses**, only when there is one: everything viewers sent and you sent
  from your view (marked *Sent by you*), newest first, each as labelled fields named by the page's
  own form (the version it was sent through): a form's field labels, a
  question's *Answer*, a choice's *Chose*, an approval's *Decision* and
  *Comment*; what a page's own script sent, by its keys (followed four levels
  deep, deeper is *(nested data)*; each label and value is cut at 200 and
  2000 characters, and one response draws at most about 4,000 characters,
  the rest *N more not shown here*). A response to a version that no longer
  exists is *A response to an older version*. A message sent through the
  Feedback pill pages once drew below every view (removed: the session's own
  chat bar, under a page opened in its panel, does that job) stays here as
  *Feedback*, its *Message* line; `page_responses` returns it as kind
  `feedback`, data `{"text": …}`. They are shown 50 at a time,
  newest first, with **Show more** for the older ones. Each file is
  **Download the file** (`/uploads/{id}/file`: an attachment, never shown
  inline as a page). An admin also has a **Show raw** ⓘ on each: the part's
  id, the version, the link it came through and the data as stored — its
  first 2,000 characters, with **Download the full response**
  (`/pages/{id}/responses/{rid}/raw`, a JSON attachment) when it is longer. A
  response too large to keep is refused with a 413 in plain words.

- **Delete this page** (its ⓘ says what it removes) asks in place: it
  becomes *Delete this page and its responses?* with **Delete** and
  **Cancel** (Escape cancels too). Delete deletes the page, every
  version, link and response,
  and every file sent through it. It cannot be undone. From its first step
  the page takes no new link (an agent's share or a Share is refused), so
  nothing goes live while it is being deleted; a delete that fails leaves it
  so, until Delete is pressed again.

Both screens show live links (the Share buttons carry them), so they load no
front-end telemetry, and the page's screen is never cached.

## A team's pages

A page a [team's](auth.md#teams) agent makes belongs to the team. Everyone on
the team (viewer and up) sees it:

- **In Pages**, beside your own pages, marked **Team: <name>**.
- **On its screen and its view**, where you can answer its questions and
  forms. What you send is recorded as **yours**: the page's screen says
  *Sent by <your name>* to everyone else on the team, and *Sent by you* to
  you. Everyone's responses from the page's own view count together toward
  its cap (1,000 per page, the same as one link's), not 1,000 each. Files
  can't be sent from a team page yet: a file field there says so. The
  page's own [images and video](#assets) are shown to everyone on
  the team, as the page is.
- **Share** works for anyone on the team: one tap makes the page's link
  public, or shows it again if it already has one. The link's row names who
  tapped. (The page's own view draws Share only for whoever may manage the
  page; the others share from the Pages screen or the page's screen.)

**The page's creator manages it**: the person who started the team agent that
made it (the person whose say-so the team chief's start was). Only they see,
and can use, **Delete this page** and **Make current** (an older version's ⋯). Anyone else on the
team gets a 403 from those routes: *this is a team's page: only the person who
started the agent that made it can delete it or change its version (a manager
of the team can when that person has left the team)*. The creator keeps this
whatever their role on the team: a creator made a viewer still manages the
page they started. Leaving the team is what ends it.

**A manager of the team steps in**:

- When the page records no creator (its agent's start named nobody, like the
  team chief itself), or its creator has **left the team**, any manager of the
  team manages it instead. Otherwise nobody could ever delete it.
- A manager can **always revoke** the page's links (a link's **Revoke**, and
  ⋯ **Revoke link**) and make a **New link** (a revoke and a Share, both
  theirs), even while the creator is on the team, so a mistaken Share is
  undone at once. Anyone else is refused: *only the person who started the
  agent that made it, or a manager of the team, can revoke its links or make
  a new one*.

**A team agent never makes a link live by itself.** Its `page_share_request`
always files a pending link and a card, whatever any setting says. *Let my
agents share pages without asking* is never read for a team. Anyone on the
team answers the card on Asks, in a browser or on a paired phone; answering
it is the same act as Share. The card records who answered.

Your own pages stay yours: nobody on your teams sees them, and a team's
pages are seen only through a signed-in browser or paired phone (never a
personal API token or your agents), like every team row. A member who leaves
the team stops seeing its pages on their next request.

Postgres holds every statement to these rules (migration 0165): the read
policies, the creator check (`muster_page_manager`), and guards that let
anyone else on the team do only three things. They can touch a page's
*updated* time when they answer. They can make a live link (Share). They can
move a pending link to live or denied (the card). A manager can also revoke a
link. Only the page's owner (its agent) names the card that decides a link.
A member's answer to the card is recorded by `muster_answer_team_page_card`,
because a viewer may not write the team's asks otherwise. That function
answers only an agent's link's card, and only with one of the card's own
options. For the same reason, a creator or manager's revoke withdraws the
link's card through `muster_cancel_team_page_card`, and their delete revokes
the page's file rows (under `pages/<id>/`) through
`muster_revoke_team_page_uploads`. Each of these functions answers one kind
of row, and only the application role may call it.

## An officer's page

An [officer](officers.md#its-page-officer_page_publish) may keep ONE page, its
dashboard, published with `officer_page_publish{title, blocks}` (the blocks
are the same as `page_create`'s, html blocks included, in the same sandbox and
under the same limits).

- **One per officer.** The first call makes the page; every later call adds
  the next version to it and makes that current. The page is found by the
  **officer** (`pages.officer_id`, migration `0203`, unique per owner), not by
  the instance that published it, so a replacement instance — a new agent row,
  a restart, a pod officer or a host one — publishes to the same page. The
  page's creator (the *From …* line) is the instance that published its
  newest version.
- **Rolling.** It keeps its newest 1,000 versions, dropping the oldest one
  nothing references, and never refuses a publish at that cap.
- **Quiet.** A publish sends no notification, the first time or after.
- **On the officer's screen.** Right after its Instructions, the officer's
  screen shows the newest version in place (the owner's view, embedded as a
  session's panel shows a page) under **Its page**, with **Open full page**
  for the full view and its earlier versions. No page yet: nothing is shown.
- **Whose it is.** The officer's owner's. A team officer's page is the
  team's, so everyone on the team sees it, on the officer's screen and in
  Pages, as any [team page](#a-teams-pages); it records no creator, so a
  manager of the team manages it.
- **Only its officer writes it.** Another officer publishes to its own page,
  and naming another officer is refused; an agent that is no officer's
  instance is refused the tool, and `page_update` on the page finds no such
  page for it.
- Shared, answered, rolled back and deleted like any other page. Deleted,
  the officer's next publish makes a new one.

## In the chat

When an agent calls `page_create`, `page_update` or `page_share_request`, its
chat draws a **page card** under the tool's row: the title, what happened (a
new page, a new version, shared, or waiting for you), **Open** — [your own
view](#the-owners-view), the page itself as a viewer sees it — **Share**, and **⋯** (Page
settings; Revoke link and New link too while the page has a live link). It is drawn in a dispatched agent's chat (its
stored transcript and its live stream) and in a mirrored Claude Code
session's view. The card never holds a link's address: Share asks muster for
the page's current link on each tap, so a card from an hour ago never copies
a revoked link.

🔴 **The card is the page's, never the transcript's.** Only muster's own page
tools draw one (`page_create`, or `mcp__muster__page_create` from a mirrored
session — never another MCP server's tool of the same name), and only as a
reference to WHICH page: its title, whether it has a live link and who made
it are read from the page itself, as you — so a tool result cannot put words
on a card, and a page that is not yours draws no card at all. (The mirrored
view draws an empty placeholder that fills itself from muster.)

## Files

A file sent through a page's link — and the author's [assets](#assets)
— is stored in the uploads bucket under the
page's own prefix, `pages/<page id>/<random id>` — **not** under `uploads/`,
whose lifecycle rule expires objects after days. It is kept until its page is
deleted, and deleting the page deletes it (the files go first: if one cannot be
deleted, the page is kept and Delete can be pressed again).

- 🔴 **Do not add a lifecycle rule on `pages/`.** It would delete files a page
  still shows. With pages on, the boot check warns about any rule that would
  expire objects there, a rule with no prefix included. (Content-set media
  under `plugin-content/` are kept the same way, and a rule expiring them
  refuses the boot: [uploads.md](uploads.md#content-set-media).)
- With pages and attachments on, muster writes and deletes one object under
  `pages/` at boot, and refuses to boot when the key cannot.
- Deleting a page first revokes its links (so no upload is recorded through
  them after), then deletes its files' rows, then **every object under
  `pages/<page id>/`, by listing the bucket** — so a file that arrived while the
  page was being deleted goes too — and only then the page. A file stored but
  not recorded (its link revoked meanwhile, a cap reached) is taken back at
  once; when even that fails it is logged and counted
  (`muster_page_upload_rollback_failures_total`), and the page's deletion still
  removes it.
- A page's files are limited to `MUSTER_PAGES_UPLOAD_BYTES` in all (500 MiB by
  default); an upload that would pass it is refused, saying how much room is
  left.
- Strangers' uploads have their own slots — per link and for all pages on the
  server — apart from yours, and one minute to deliver a file: a link holder
  cannot keep your own attach busy.
- **Rolling migration 0116 back** removes the `pages/%` upload rows but not
  their objects. Delete those with the store's own tool, e.g.
  `mc rm --recursive --force <alias>/<bucket>/pages/`.
- The access key needs the same object permissions on
  `arn:aws:s3:::<bucket>/pages/*` as on `uploads/*`
  ([uploads.md](uploads.md#configuration)); the bundled store's key already has
  them.
- The signed `/f/` link an agent is given for a file still expires with the
  uploads' link lifetime; the file itself does not.

## What a viewer sees

`/s/<token>` is a thin page: your server's [branding](branding.md) (logo and
display name, when set; no muster mark) and the page's title in [one slim
header](#the-page-itself), and a frame of the page. The page itself is served at `/s/<token>/content` with exactly this, for a page granted no [capability](#capabilities) (each capability changes exactly what its row says; a link's viewer never gets the camera, the microphone or trusted sends):

```
Content-Security-Policy: sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'
X-Content-Type-Options: nosniff
X-Frame-Options: SAMEORIGIN
Referrer-Policy: no-referrer
Cross-Origin-Resource-Policy: same-origin
Permissions-Policy: camera=(), microphone=(), geolocation=(), display-capture=(), usb=(), payment=()
Cache-Control: no-store
```

The `sandbox` is an HTTP header, so the page has an opaque origin even when
it is opened directly: its script is never muster's, cannot read a muster
cookie, and its requests carry `Origin: null`. The page cannot open a window
or navigate the viewer's tab (no `allow-popups`, no `allow-top-navigation` of
any kind), whatever it is granted. A click on a link in it is sent to the parent, which opens the
address in a new tab only if it is an `http(s)` URL or a path naming one of
muster's screens ([links](#links-in-a-markdown-block)). It reaches muster only by
posting a message to the frame's parent; the parent (muster's own script)
checks the message came from its own frame and calls `POST /s/<token>/submit`
or `/upload` with no credentials. Those routes, and the three `GET`s (the
shell, the content and an [asset](#assets)) and the [preview's](#link-previews) picture and video, read no
cookie: the token is their only credential. (In [your own
view](#the-owners-view) the parent posts to `/pages/{id}/versions/{v}/submit`
or `/upload` instead, with your session, same-origin, as every write of
yours; those routes read no token.)

No page response sets a cookie. The access log writes every `/s/` path as
`/s/[redacted]`. Nothing about a viewer is stored but what they send; the
failed-lookup limit holds client addresses in memory only.

An uploaded file may be of any type. Its type is sniffed from its bytes, and it
is only ever served back as [uploads.md](uploads.md#serving-uploaded-files)
serves every upload: to the owner, as an attachment (images inline), under a
`sandbox` policy.

## Notifications

- **Page ready: <title>** when an agent publishes a NEW page (`page_create`),
  opening your view of it.
- **Page updated: <title> (v<N>)** only when your own script publishes a
  new VERSION with `notify: true` (the publish API, above), opening that
  version (`/pages/{id}/view?v=<N>`): at most 6 per 10 minutes from one token,
  each replacing the page's last one on your device
  ([push.md](push.md#an-agent-notifies-you)). An agent's new version
  (`page_update`) sends nothing: you heard of the page once, and opening it
  shows its current version ([push.md](push.md#what-is-not-pushed)).
- **Page shared: <title>** EVERY time an agent hands a page's link on without
  asking (the switch is on) — a new link, or the one you had already shared (the
  push says which) — opening the page's screen, where Revoke is.

They are three toggles on Account → Notifications: **An agent published a page
for you**, **Your own script published a new version of one of your pages**
(its own: only your script's `notify` publish sends it)
and **An agent shared one of your pages without asking**. 🔴 The
last is its own on purpose: it is the one notice that a page went public
with nobody approving it, so muting "a page is ready" must never also mute it.
It is on by default, like every notification; muting it is its own, explicit
choice.

A response pushes you **A viewer sent something through one of your pages'
links** (its own toggle on Account → Notifications), naming the page and the
part by its label (*Through “Your details”*), never what was sent; at most
one a minute per page.

**The mirrored session that made the page is told too**, through its window's
send queue ([attention.md](attention.md#waking-a-mirrored-session)), using the
session and host recorded when the page was made:

- **your own response** (from [your own view](#the-owners-view)) is relayed
  with its content, fenced: `muster: you responded on page #12 (component
  q1), which this session made, from your own view. …` then each field as
  JSON, one per line (a file says only that you sent one);
- **anyone else's** — a link's viewer, a team member — becomes ONE line,
  `muster: page #12, which this session made, got 3 new responses from its
  viewers — read them with page_responses{page_id: 12}.`, with no part of what
  they sent. Responses that arrive before the line is queued fold into it.

The page's title is not in either line. A dispatched agent's pages wake
nothing (it reads `page_responses` itself).

### If a page's notification did not arrive

Each page notification that reaches nobody is logged where it is dropped:
`push: dropped tag=page-<id>-ready …` (or `-updated`), with the reason — the
event muted in Account → Notifications, a cap reached, no device subscribed
([push.md](push.md#every-dropped-notification-is-logged)). A delivered one
logs `push: delivered tag=page-<id>-ready owner=<id> to N/M device(s)`, which
means a push service accepted it, not that the device showed it.

## Limits

| | limit |
|---|---|
| pages per owner | no limit; a list (the Pages screen, `page_list`) shows the newest 500 and says so |
| versions per page | 100, and the next is refused. A **rolling** page — one muster makes for a [scheduled host job](host-jobs.md#the-page), or any page [published to over the API](#publishing-a-version-over-the-api) — keeps its newest 1000 instead: the oldest version nothing references is dropped. The owner's screens show the newest 50 (and the current one) and fold the rest under *Show N older versions*; `page_get` lists the newest 50 and the current one, with the total. At worst a normal page's versions hold 100 × 512 KiB (50 MiB) of blocks and a rolling page's 1000 × 512 KiB (500 MiB); a real version is a few KiB |
| a version | 512 KiB, 100 blocks; an `html` block 256 KiB; a `markdown` block 64 KiB; a `gallery` 200 items, each caption 120 characters; a `review` 200 items, each title 200 characters and body 64 KiB, each note 2000 characters; a `chat` 200 messages, each text 4000 characters, its header 64 KiB, its feedback 2000 characters; a `callout` title 120 characters and text 8 KiB; a `stats` 6 items, its label 120 characters, each value 24, label 80 and change 24 characters; a `sections` 30 items, each title 120 characters and text 64 KiB; a `session` 200 messages, each 4000 characters; a `fleet` 200 sessions; an `officers` block 50 officers |
| pending and live links per page | 10 |
| a submit's data | 32 KiB; a review's 1216 KiB |
| responses' data per link (not yours) | 64 MiB (53 of the largest review Saves, or thousands of real ones; no other component reaches it: 1000 × 32 KiB is 31 MiB) |
| one `page_responses` read | 100 responses and 2 MiB, whichever comes first (the largest Save fits whole) |
| responses per link (not yours) | 1000, files included |
| files per link (not yours) | 50, each at most `MUSTER_UPLOAD_MAX_BYTES` |
| a page's files in all | `MUSTER_PAGES_UPLOAD_BYTES` (500 MiB) |
| one author asset | `MUSTER_PAGES_ASSET_MAX_BYTES` (200 MiB; at most 4 GiB); the [asset types](#assets) |
| a page's author assets | `MUSTER_PAGES_ASSETS_MAX_BYTES` (1 GiB) and `MUSTER_PAGES_ASSETS_MAX_COUNT` (200) assets in all |
| one ranged asset read | one range; an open one (`bytes=N-`) at most 8 MiB |
| a media stream's cap | 4 hours, and only while its link is live and the version uses the asset |
| page uploads in flight | 2 per link, 8 on the server (apart from the composer's), 1 minute each |
| submits per link | 300 a minute (yours: per page) |
| uploads per link | 100 a minute (yours: per page) |
| asset reads per link and viewer (client address) | 600 a minute (a repeat view reads from the browser's cache) |
| asset bytes per link, all viewers | 2 GiB a minute, or 4 × `MUSTER_PAGES_ASSETS_MAX_BYTES`, or one asset at its cap, whichever is most |
| a page's summary | 200 characters, one line |
| pages embedded in a page | 20 drawn, the first 3 that ask for it [large](#a-large-one): each at most 128 KiB of content and 8 pictures, 1.5 MiB of pictures together. The server keeps the content of 64 (at most 8 MiB) and 256 pictures (at most 16 MiB) in memory, and makes one at a time |
| preview pictures | counted as asset reads and asset bytes (above); drawn 2 at a time on the server, one image decoded at a time, the 64 newest kept in memory (at most 16 MiB); a card with a picture is kept under 300 KiB |
| a preview's video | an H.264 MP4 of at most 8 MiB, counted as asset reads and asset bytes (above); when one is named, 2 are read at a time on the server, others wait up to 15 s |
| failed link lookups per client address | 60 a minute, then 429 |
| one MCP request (`page_create` / `page_update`) | 1088 KiB: the blocks as sent, up to 1 MiB (twice the stored 512 KiB, for an encoder that escapes more than muster's), plus 64 KiB for the rest |
| a `blocks_path` file | 1024 KiB |
| one MCP request (any other tool or method) | 64 KiB |
| a page's [network](#capabilities) origins | 20, each at most 200 characters |
| a capability request's reason | 500 characters (cut) |
| a page's capability log | the newest 20 requests and the newest 50 decisions |
| new capability requests an hour | 6 a page, 12 a requester, 20 an owner |
| a page's [live data](#live-updates) | 64 keys, 256 KiB in all (keys and values as compact JSON); a value 64 KiB and 32 levels deep; a key 1 to 64 letters, digits, `_`, `-` or `.` |
| live data writes | 600 a minute per writer (an agent, a token) |
| live streams | 120 connects a minute per viewer (client address) of a link (yours: per person), 8 open at once per viewer (yours: per person), 200 per link, 2000 on the server; past a share: *busy*, come back in 20 to 40 seconds; each ends after 10 minutes |
| forced reloads of an open view | at most one every 30 seconds |

The MCP request bound is one constant (`mirror.MaxMCPRequestBytes`, derived
from the page limit) read by both hops a mirrored session's call crosses:
muster's MCP server and the host's local proxy in `muster-mirror`. A page past
512 KiB but inside it gets `page_create`'s own refusal ("a version holds at
most 512 KiB"); a request past it is refused 413 by whichever hop read it,
which names itself (`muster refused …` or `muster-mirror on this host
refused …`). A `muster-mirror` older than this bound still refuses any
request over 64 KiB with its old `{"error":"the request is too large"}`: a
page over 64 KiB from a mirrored session needs the host's `muster-mirror`
updated as well as the server.

The other way round, a current `muster-mirror` in front of a muster older
than v0.239.0: that muster reads at most 64 KiB per request and answers a
larger one with a bare JSON-RPC `-32700 could not read the request`. The
host proxy replaces that answer with one that names the muster, the
request's size and both limits (`muster at <host> could not read this MCP
request of N bytes: it reads at most 64 KiB per request, so it is probably
older than v0.239.0 …`). The fix is to upgrade that muster. Every muster the
host reaches counts, including any extra instance in its MCP targets file
([mirroring.md](mirroring.md#several-muster-instances)). A `markdown` block
holds at most 64 KiB on any version, so a probe of one large `markdown` block
is refused by the page tool even when the transport is fine. Use `html`
blocks to test a large page.

## Telemetry

`muster_page_link_requests_total{route,outcome}` (`route` is `shell`,
`content`, `submit`, `upload`, `asset`, `live`, `card` or `video`; `served`, `not_found`,
`throttled`), `muster_page_responses_total{kind,outcome}` (`kind` is `submit` or
`upload`; `recorded`,
`invalid`, `throttled`, `full`, `not_found`, `error`) and
`muster_page_share_decisions_total{decision}` (`requested`, `approved`,
`denied`, `minted`, `revoked`, `auto` — an agent's link made live for an owner whose switch is on) and `muster_page_upload_rollback_failures_total`. No token, page id or viewer data is a label.

## Not done

- **A turn pushed into the agent's session per response** is a planned
  follow-up. Today an agent reads responses with `page_responses` (and may
  block in it), the contract a mirrored session already has for answers, and
  you are pushed.
- **Require the viewer's email** per link.
- **A streamed video by default**: the stream route, its caps and the shell's
  side are built, but the frame plays a stream only once its page's policy's
  `media-src` names the stream route. No [capability](#capabilities) adds it yet
  (the stream source must name the origin the page is served on), so a video
  plays once it has all arrived.
- **A loader that fetches by URL inside the frame** (`fetch`, an
  `XMLHttpRequest`, a Worker): the frame has no network, `blob:` included;
  read the bytes with `muster.assetBytes`.
- **An image named only inside a stylesheet asset** shows only if it arrived
  before the stylesheet was applied; name it in an `<img>` too, or as a font.
- **Capabilities in a session's panel**: the owner's view framed in a
  session's panel sits in that panel's own sandboxed frame, which grants no
  fullscreen, pointer lock, downloads, camera or microphone; open the page on
  its own for those.
- **A capability card's "Open the page" button**: the card names the page by
  its title; open it from Pages to see the request on its screen.
- **Live data from the page to its agent** (the other way round): a page
  still sends with `muster.submit`.
- **Following an embedded page live**: an open page shows a new version of a page
  it embeds from its next load.
- **Swapping a version in place**: a new version reloads the shell (keeping the
  scroll), so state the page's script holds in memory is lost unless it keeps
  it (a gallery's picks are kept).
- **A separate origin for pages**: a page still runs on muster's host, so it
  never gets `allow-same-origin` (and so no storage of its own); that waits
  for a dedicated pages domain.
