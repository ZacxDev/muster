# Plugins

**New here? Start with the [quickstart](plugins-quickstart.md)**: a working
plugin in about 15 minutes. For a plugin that works for an officer, the
[recipe](officer-plugin-recipe.md); for what others have built,
[ecosystem.md](ecosystem.md). This page is the reference.

A **plugin** is a separate process that connects muster to another system, such
as an inbox. It brings that system's messages to your **chief** agent, and it
sends the replies you approve back. muster never calls a plugin. The plugin
calls muster, for everything (see [decisions](decisions.md#plugins-pull-muster-never-calls-out)).

To pair your chief with another operator's over ClankMail (signed agent-to-agent
messages), follow [clankmail.md](clankmail.md).

Plugins are **off** unless the server runs with `MUSTER_PLUGINS=1` and a
database. While they are off, every `/plugin/*` route and the `/plugins` page
answer 404.

The whole loop:

1. The plugin posts an inbound message (`POST /plugin/v1/messages`).
2. muster hands it to your chief as a fenced turn.
3. The chief may file a gated task (`task_create_gated`), draft a reply
   (`reply_draft`), [route it to a session](#routing-a-message-to-a-session)
   (`route_to_session`, when routing is on), or do nothing. That is the
   **Kubernetes** chief. The **Docker Compose** chief is offered neither
   `task_create_gated` nor `reply_draft`: it can only route the message to a
   session, which writes the reply, and only with routing on
   ([chief.md](chief.md#on-the-docker-compose-install)).
4. You approve or reject each draft on the **Asks** page's **Drafts** tab
   (`/asks`, its feed; see [attention.md](attention.md#reply-drafts)).
5. The plugin claims an approved draft (`POST /plugin/v1/drafts/claim`), sends
   it, and reports the result (`POST /plugin/v1/drafts/{id}/result`). A plugin
   minted with [`draft_checks`](#check-a-reply-before-it-can-be-approved) also
   checks each pending draft before you can approve it. A reply the plugin
   refuses [comes back](#when-the-plugin-refuses-a-reply).

## Two ways in

| door | who | routes |
|---|---|---|
| The **pages** | you, signed in | `/plugins`: create and revoke plugin tokens. `/asks` (the Asks page's feed): approve or reject reply drafts; `/asks/history?tab=archived` (its History's Drafts tab): see what became of each |
| The **plugin** | an `mpl_` plugin token | `POST /plugin/v1/messages`, `POST /plugin/v1/drafts/claim`, `POST /plugin/v1/drafts/{id}/result`, `POST /plugin/v1/drafts/{id}/renew`, `GET /plugin/v1/drafts/checks`, `POST /plugin/v1/drafts/{id}/check` and `POST /plugin/v1/drafts/{id}/media` (with `draft_checks`), `POST /plugin/v1/tasks` (with `messages` or `tasks`), `GET /plugin/v1/self` |
| A plugin **pairing** | none (then a poll secret) | `POST /plugin/v1/pair`, `GET /plugin/v1/pair/{request_id}`: [pairing a plugin](#pairing-a-plugin-without-handling-its-token) |

A plugin token is shown once, when you create it. muster stores only its
sha256. The token acts as you, and only on `/plugin/v1/*`:

- Every other route refuses an `mpl_` token, even beside a valid session.
- The plugin routes refuse every other credential: the shared hook and service
  secrets, personal `mst_` tokens, runner tokens, agent tokens and browser
  sessions.

Each plugin has a **name** (a slug), a **label** (what your chief's conversation
for it is called), a **data scope** and a set of **capabilities**. The page lists each plugin with when it
was last seen (its last authenticated call) and how many of its messages are
still waiting to reach your chief.

### Capabilities

A plugin token opens only the routes its **capabilities** allow:

| capability | opens |
|---|---|
| `messages` | every route below except `GET /plugin/v1/self` and the hand-off redeem: messages, drafts, tasks and task writes |
| `viewer` | the [viewer hand-off](#viewer-hand-off): `POST /plugin/v1/handoffs/redeem`. It is the seam [previews](previews.md) build on ([design](design/previews.md#capabilities-on-a-plugin-token)) |
| `chief_extension` | [chief instructions](#chief-instructions): `PUT /plugin/v1/chief/instructions`, one section of guidance for your chief that reaches it only once you approve its exact text. It grants the chief nothing (migration `0141`) |
| `tasks` | [`POST /plugin/v1/tasks`](#post-pluginv1tasks-one-task-per-upstream-record) only: filing a task and commenting on it by key. Nothing else: a `tasks` token is `403` on every other route but `GET /plugin/v1/self`, and on `POST /plugin/v1/tasks` it may not send `route_to_chief` or `reference` (`400`), which need `messages`. For a plugin that files tasks without bringing messages (migration `0167`). It never [auto-starts](#auto-start) an agent: auto-start needs `messages`. A `comment` lands on the open task carrying `key` among **all** your tasks, whichever plugin or person filed it, as with `messages` |
| `app` | an [app tab](#app-tab): a tab in your sidebar for the plugin's own page, `/apps/{id}`, which frames the entry URL, the [hand-off](#viewer-hand-off) redeem for its codes (`POST /plugin/v1/handoffs/redeem`, which takes `viewer` or `app`), and the [knock notification](#post-pluginv1notify-a-knock-notification) (`POST`/`DELETE /plugin/v1/notify`). Never paired (migration `0168`) |
| `draft_checks` | the [pre-approval check](#check-a-reply-before-it-can-be-approved): `GET /plugin/v1/drafts/checks`, `POST /plugin/v1/drafts/{id}/check` and an outbound draft's [media upload](#post-pluginv1draftsidmedia-upload-one-refs-bytes). Only beside `messages`. It also changes what muster does: a pending draft of this plugin's messages cannot be approved until the plugin says it can send it (migration `0112`) |
| `threads` | no route. It changes what muster does with the plugin's messages, which carry **conversation threads** (agent-to-agent mail): a reply on a thread one of your sessions started is [routed straight to that session](#a-reply-on-a-thread-a-session-started), such a session that has ended may be [resumed](#resuming-an-ended-session) for it, and a repliable message the chief leaves undispositioned becomes an [unrouted ask](#a-message-the-chief-does-not-act-on) after 15 minutes. Only beside `messages`. Pairable (migration `0196`) |
| `post_metrics` | [post metrics](#post-metrics-engagement-snapshots-of-sent-posts): `POST /plugin/v1/post-metrics/claim` and `POST /plugin/v1/post-metrics/{id}/answer`. It also changes what muster does: muster schedules an engagement read of each post the plugin sends, at fixed offsets after the send. Only beside `messages`. Never paired; you turn it on on the plugin's card (migration `0247`) |
| `trusted_senders` | no route. A property of `threads` (only beside it): the plugin's **verified** senders are identities the deployment's sender lists may name. `MUSTER_PR_MAIL_SENDERS` ([pull-request review mail](#a-pull-request-review-mail)) and `MUSTER_FLEET_REPORT_SENDERS` ([fleet-report requests](#a-fleet-report-request)) match only a verified sender delivered by a plugin holding it. 🔴 A threads plugin whose handles anyone can claim (an open hub) must **not** have it. Never paired (migration `0196`) |

Every token minted before capabilities existed has `messages` (migration
`0102`). `GET /plugin/v1/self` takes any live token. The set is fixed when the
token is minted, with six exceptions: `draft_checks`, `chief_extension`,
`tasks`, `threads`, `trusted_senders` and `post_metrics`, which you can turn on
or off for an existing plugin (below).

**What a plugin is called changes nothing.** muster reads no plugin's name to
decide what its messages do: a plugin without `threads` is never routed by
thread and never raises an unrouted ask, and a plugin without
`trusted_senders` never matches a sender list, whatever it is named. (Before
migration `0196` that behaviour was keyed on the names `agent-mail` and
`clankmail`. `0196` gave each live plugin with `messages` what its name gave
it, so nothing changed on upgrade: the one named `agent-mail` got `threads` and
`trusted_senders`, the one named `clankmail` got `threads`. Revoked plugins and
plugins without `messages` were left alone. Either can be turned off on the
card.) The names still appear in configuration that names a plugin, such as a
`MUSTER_ROUTE_RELAY_ALLOW` or `MUSTER_MAIL_RESUME_ALLOW` entry
(`<user id>:<plugin name>:<sender>`).

On `/plugins`, the `messages`/`viewer`/**App tab** choice is drawn only while
`MUSTER_PLUGIN_ORIGINS` is set
([configuration.md](configuration.md#muster-server-optional-features)); without
it every new token gets `messages`. The **Checks replies** box adds
`draft_checks`, the **Chief instructions** box adds `chief_extension`, the
**Threads** box adds `threads`, the **Trusted senders** box adds
`trusted_senders` (refused without **Threads**), and the **Files tasks** box
adds `tasks`, whatever that variable says. Ticked
with no other capability chosen, **Files tasks** takes the place of the
`messages` default: the token files tasks and does nothing else, and its data
scope is stored as `none`.

An existing plugin can gain or lose `draft_checks` with no new token. Each live
plugin with `messages` has a **Turn on Checks replies** (or **Turn off**) button
on its `/plugins` card (`POST /plugins/{id}/draft-checks`, `on=1` or `0`). The
plugin keeps its row and its token, so its routing rules, chief session, queued
messages and drafts all stay. The button is gated like **Revoke**: a signed-in
session and a same-origin form, with no fresh sign-in, because it changes
nothing an outside party is sent and you still approve every reply. Only the
plugin's owner can use it (another owner's plugin answers 404). It needs
`messages`, as at mint. Each change writes a `plugin.capability.changed` audit
row with the old and new sets. Turning it **off** lapses every draft of the
plugin still awaiting a check, as its deadline would. Each becomes an ordinary
pending draft, and you get the usual push, noting that the plugin no longer
checks replies.

`tasks` is changed the same way: **Turn on Files tasks** (or **Turn off**),
`POST /plugins/{id}/tasks`, `on=1` or `0`, with the same gate, owner and
`plugin.capability.changed` audit row. The button is drawn only on a plugin
without `messages` (which already files tasks), and a plugin whose only
capability is `tasks` has no Turn off; revoke it instead. Tasks it already
filed stay.

`threads` and `trusted_senders` are changed the same way, with the same gate,
owner and `plugin.capability.changed` audit row: **Turn on Threads** (or
**Turn off**), `POST /plugins/{id}/threads`, and **Turn on Trusted senders**
(or **Turn off**), `POST /plugins/{id}/trusted-senders`, each `on=1` or `0`.

`post_metrics` is changed the same way, on a live plugin with `messages`:
**Turn on Post metrics** (or **Turn off**), `POST /plugins/{id}/post-metrics`,
`on=1` or `0`, with the same gate, owner and `plugin.capability.changed` audit
row. It is not on the create form and is never paired. Turning it **off** stops
new reads being scheduled and closes the two routes; reads already scheduled
stay, and are settled `missing` once past due, so they still count against
[coverage](#acceptance-coverage-of-the-7-day-read).
Both are drawn only on a live plugin with `messages`; **Trusted senders** only
once it has `threads` (and always as a Turn off while the plugin has it, so it
can be withdrawn). The mint's rule holds: `threads` needs `messages`, and
`trusted_senders` needs `threads`, so turning `threads` off while the plugin
has `trusted_senders` is refused (`400` saying why): turn `trusted_senders`
off first. Nothing else moves: threads already bound stay bound, and are
routed again once `threads` is back on. 🔴 Only the owner turns
`trusted_senders` on: a pairing request may name `threads`, never
`trusted_senders`, because a plugin asking to be believed is exactly what the
property guards against.

A `viewer` token also carries:

- an **origin**, one of the server's `MUSTER_PLUGIN_ORIGINS` patterns, chosen
  from a list;
- an **entry URL** under that origin: `https://<host>/<path>` with no user,
  port (not even an empty one), query or fragment, whose host is lower-case
  DNS labels (none empty) under the origin. So
  `https://evil.example.net/x?.<zone>` and `https://w.<zone>@evil.example.net/`
  are refused.

A token with `viewer` or `app` and no `messages` brings no messages, so its
data scope is stored as `none` whatever the form says.

### App tab

An `app` plugin has a tab in its owner's sidebar that opens the plugin's own
page, full width, inside muster
([design](design/meetings.md#the-core-change-the-app-capability)). The
capability is stored by migration `0168`.

You choose it on `/plugins` with the **App tab** box, only while
`MUSTER_PLUGIN_ORIGINS` is set. It carries:

- an **origin** and an **entry URL**, the same fields and the same rule as a
  `viewer` token's (above). A token with both `viewer` and `app` has one of
  each, shared;
- a **tab label**, your words, not the plugin's: 1 to 24 characters, each a
  letter, a digit, a space or one of `- . & '`, with no space at either end
  and no two in a row. Shown as text, never HTML;
- a **tab icon**, picked from a fixed list of 16 emoji (stored as the list's
  key, such as `video`).

It combines with `messages`, `viewer` and the rest, and is fixed at mint.
Rules the mint enforces:

- **At most 5** live `app` plugins per owner; a sixth is refused until you
  revoke one.
- **A person's only.** A team's plugin cannot have one yet.
- **Never paired.** `POST /plugin/v1/pair` refuses it, as it refuses
  `viewer`: its origin widens muster's own pages, so you pick it on
  `/plugins`, never the plugin.

**The tab.** One sidebar entry per live `app` plugin of yours, after the
built-in links, oldest first, linking `/apps/<plugin id>`. It is drawn only
while plugins are on, `MUSTER_PLUGIN_ORIGINS` is set, the token is live, and
its origin and entry URL still pass the server's **current**
`MUSTER_PLUGIN_ORIGINS`. Otherwise nothing is drawn.

**The page, `GET /apps/{id}`.** Your own live `app` plugin's page; anything
else (another owner's, revoked, retired origin, no `app`, unknown) is one
`404`. A slim header (the menu, the tab label, **New tab**) and below it one
frame filling the rest of the screen:

```html
<iframe sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-downloads allow-modals"
        allow="camera <O>; microphone <O>; display-capture <O>; fullscreen <O>; autoplay <O>; clipboard-write <O>"
        referrerpolicy="no-referrer" src="<entry URL>?muster_code=…&muster_plugin=…">
```

`<O>` is the entry URL's exact origin, never the origin pattern. The page
mints a [hand-off](#viewer-hand-off) with target `{"app": {}}` at load (so a
reload re-mints) and loads the frame with it. This page alone answers with
`Content-Security-Policy` `frame-src <O>` and
`Permissions-Policy: microphone=(self "<O>"), camera=(self "<O>"), display-capture=(self "<O>"), fullscreen=(self "<O>"), autoplay=(self "<O>"), clipboard-write=(self "<O>")`
(`self` is kept: Chromium delegates only what the page holds itself); every
other response keeps `microphone=(self)` and its own CSP. Opened as
`/apps/{id}?ref=<ref>`, the mint carries `{"app": {"ref": "<ref>"}}`; a ref
outside `^[A-Za-z0-9_-]{1,64}$` is dropped. Treat it as a hint.

**Revocation.** While visible, the page polls `GET /ui/apps/{id}/alive`
every 30 s (`204` live, `404` not, `401` once you are signed out or your
account is disabled). A `404` or `401` removes the frame, which ends your
page and any camera, microphone or screen capture in it, and says "This app
was removed."

**In the Android app** the page draws no frame: a card says the app opens in
your browser, and **Open** mints at tap time and opens the URL top level,
which the app hands to the browser.

**Do not depend on a cookie in the frame.** A browser treats the plugin's
cookies in muster's frame as third-party: Safari blocks them and Chrome
partitions them at best. Redeem the hand-off code at your entry URL and keep
the session in the page's memory; reloading the frame re-enters through
muster's page.

**Look like muster: link the UI kit.** muster serves its tokens, component
classes, icons and a small script at `/ui-kit/v1/` ([ui-kit.md](ui-kit.md)),
carrying the server's [theme](ui-kit.md#the-theme). Link them live from the
muster server, not a copy, and the page follows an admin's theme change on its
next load. If your page sets a Content-Security-Policy, it must admit muster's
origin for the kit: `style-src` (kit.css), `script-src` (kit.js) and
`img-src` (brand images). The kit needs no CORS and no `connect-src`: kit.js
carries its icons, so any origin can use it, in `MUSTER_PLUGIN_ORIGINS` or
not. muster's own page around the frame needs no change
for this: the frame's document is yours, and so is its policy.

### `POST /plugin/v1/notify`: a knock notification

An `app` plugin may ask muster to push you one of a **fixed set of
notifications whose text muster writes**
([design](design/meetings.md#core-seam-knock-notification)). There is one
kind, `knock`: someone is waiting to join your meeting.

```
POST   /plugin/v1/notify        {"kind": "knock", "ref": "<id>", "count": 2}
DELETE /plugin/v1/notify/<ref>
```

| field | rule |
|---|---|
| `kind` | exactly `knock`; anything else `400` |
| `ref` | `^[A-Za-z0-9_-]{1,64}$`: the plugin's own id for what the push is about (the same rule as the page's `?ref=`) |
| `count` | 1–99, how many are waiting |

No other field is accepted: a body with any other (a guest's `name`, a
`title`, a `body`) is `400` and sends nothing.

- **Needs `app`.** A token without it is `403`, on both routes.
- **The text is muster's.** The title is your tab label, the body
  "Someone is waiting to join your meeting", or "<count> people are waiting
  to join your meeting". No guest's name ever: it is text a stranger typed.
- **Where it goes.** The `app` event, its own toggle on Account →
  Notifications ("An app needs you", on by default), to your browsers and
  paired phones ([push.md](push.md)): payload v2 `type: "app"`, tag
  `app-<plugin id>-<ref>` (so a later count replaces the earlier one), and a
  tap opens `/apps/<plugin id>?ref=<ref>`.
- **The withdrawal.** `DELETE /plugin/v1/notify/<ref>` withdraws it: a
  `resolved` under the same tag (silent on a paired phone), `202`. It is sent
  only for a knock that went out and is not yet withdrawn, for up to an hour
  after that ref's last knock; anything else (a ref never knocked about,
  already withdrawn, or older) answers `204` and sends nothing. Those `204`s
  are capped at 60 per plugin per hour (`429` with `Retry-After`); the
  withdrawal of a knock that is out is never refused. Call it when the lobby
  empties or you open the meeting.
- **Limits.** One send per `(plugin, ref)` per 30 s, and 30 per plugin in any
  hour. Past either: `429` with `Retry-After` (seconds), and the drop is
  logged like every dropped push. A refused send spends neither cap.
- **Its own budget.** Knocks never spend your cap of 30 notifications per 10
  minutes that every other event shares: they have their own, 10 per 10
  minutes across all your app plugins. A knock past it is still answered
  `202` (it was queued) and is dropped and logged as `the owner's app
  budget … is reached`.
- **Answered by muster's own push.** The `503` and `204` answers are about
  muster's native push alone (your browsers and paired phones): a server
  without it answers `503`, and the toggle and device checks read only its
  settings. For an admin on a server that also runs the permission router,
  the router is still handed the knock as it is every other notification, but
  the answer never depends on it.
- **Answers.** `202` queued; `204` you turned the toggle off or have no
  device (not an error: the plugin keeps its lobby row either way), logged as
  a dropped push; `503` push is not configured on this server.
- A team's token is refused, as on every route but the hand-off redeem and
  `/self`.

### Server apps

A **server app** is an `app` plugin an ADMIN installs once for the whole
server: every signed-in person gets its tab, with no per-person token and no
plugin restart per person
([design](design/meetings.md#core-seam-server-installed-app-plugins)). The
schema is migration `0172`.

- **The row.** A `plugins` row with `scope = 'server'` and **no owner**,
  holding `app` and optionally `tasks` (**Files tasks**), data scope `none`.
  Never `messages`, `viewer`, `draft_checks` or `chief_extension`: those act
  on one person's chief, and a server app has no person. At most **5** live
  server apps per server, apart from each person's own 5 `app` plugins. One
  live server app per name. Never paired.
- **Installing, rotating, uninstalling** is an admin's, on `/admin/apps` or
  with `muster-server app install|rotate|uninstall|list` (install and rotate
  need a fresh sign-in on the page; the command line prints the token once on
  stdout). Audited `plugin.server.installed`, `.rotated` and `.uninstalled`.
  **Rotate** keeps the row, its subjects and its grants and kills the old
  token at once, which ends every live call until the plugin is redeployed
  with the new token. **Uninstall** is final: the row is revoked and, in the
  same transaction, every grant, every ledgered task (the tasks themselves
  stay in each person's list) and every unspent code is deleted; every knock
  still out is withdrawn; the token is `401` everywhere.
- **A personal app plugin at a server app's entry URL** is refused at mint
  ("this server already offers <label> to everyone"), so one person does not
  get two tabs into one plugin under two identities.

**`/admin/apps`** (an admin's page, also on a password-mode server; drawn
only while plugins are on and `MUSTER_PLUGIN_ORIGINS` is set) lists each
installed app: its label, icon, origin, entry URL, what it may do, who
installed it and when, when it was last seen, and how many people it may act
for now (a count, never names). The install form takes a name, a tab label,
an icon, an origin from `MUSTER_PLUGIN_ORIGINS`, an entry URL under it and
**Files tasks**; Install and **Rotate token** ask "Confirm it's you" in place
on a stale sign-in, and the token is shown once. **Uninstall** needs no fresh
sign-in. On a full server (5 apps) the form is not drawn.

**`muster-server app`** does the same from a shell, for a pipeline:

```
muster-server app install --name <slug> --label <tab label> --icon <key> \
    --origin <one of MUSTER_PLUGIN_ORIGINS> --entry <https URL> [--tasks] \
    [--link-to <id>]
muster-server app rotate <id>
muster-server app uninstall <id>
muster-server app list
muster-server app unlink <id>
```

`install` and `rotate` print the token, and only the token, on stdout. It is
audited as the command line (no user). ⚠ An uninstall from the command line
cannot withdraw the knocks still out (which knocks are out is a running
server's memory): uninstall from `/admin/apps` to withdraw them. `list` prints
one line per app: its id, name, label, entry URL, capabilities, how it was
installed, how many people it may act for now, and its linked pair
(`linked with <id>`, or `-`).

**The tab for every person.** Every signed-in person gets each live server
app's tab, server apps first (oldest install first), then their own app
plugins: at most 5 + 5. A team's acting principal gets none, and a person who
hid the app gets none. Its page, `/apps/{id}`, frames the plugin as a personal
app's does, with two differences: **no New tab** (a server app's `/enter`
refuses a top-level load), and **in the Android app** the card asks the app
to open muster's own `/apps/{id}` (with `?ref=` when the page has one) in the
system browser, through the bridge's `open-external` message, which the app
lists in `window.musterAppMessages`. An app that does not list it gets a card
with the page's address and **Copy link**, and nothing navigates.

**Account → Apps** lists every server app with what it may do ("can show its
page in muster; can notify you; can file tasks for you; it learns your
display name when you open it") and until when it may act for you. **Hide**
removes the tab, ends the grant at once, makes the mint and the redeem `404`
and an open page's alive poll `404` (its frame goes). **Show** brings the tab
back; the app may act for you again only once you open its tab.

**The token acts as nobody.** It is the same `mpl_` shape and opens
`/plugin/v1/*` only. The door, not the row, decides what it is served: a
route the table below does not serve is `403` whatever the row's
capabilities say.

| route | served to a server token | acts as |
|---|---|---|
| `GET /plugin/v1/self` | yes | nobody |
| `POST /plugin/v1/handoffs/redeem` | yes, for codes minted for this app | nobody; records the grant |
| `POST /plugin/v1/owners/check` | yes (a personal token is `403`) | nobody |
| `POST /plugin/v1/notify`, `DELETE /plugin/v1/notify/{ref}` | yes, with `Muster-Act-For` | the person the subject names |
| `POST /plugin/v1/tasks` | yes if installed with Files tasks, with `Muster-Act-For` | the same |
| every other `/plugin/v1` route | no, `403` | — |

**`GET /plugin/v1/self`** names no person:

```json
{"plugin_id": 9, "plugin_name": "meetings", "scope": "server",
 "owner_id": null, "owner_login": null, "owner_kind": "server",
 "capabilities": ["app", "tasks"], "deliver_to": null, "act_for_hours": 8}
```

**Learning a person: the redeem.** The app learns a person only from a
hand-off code THAT PERSON'S browser minted on muster's `/apps/<id>` page (a
session that records no sign-in time is asked to sign in again, `401`). A
code lives 60 s and is spent once. The redeem answers:

```json
{"owner": {"subject": "AAECAwQFBgcICQoLDA0ODw", "display_name": "Ada"},
 "scope": "server", "target": {"app": {}}, "purpose": "app",
 "stepped_up": true, "minted_at": "2000-01-02T03:04:05Z",
 "act_until": "2000-01-02T11:04:05Z"}
```

- **`subject`** is exactly **22 base64url characters** (16 random bytes, no
  padding). It is **pairwise**: one person has a different subject under each
  server app, so two apps cannot join their records on it, unless an admin
  installed one linked to the other (`muster-server app install --link-to`): a
  [linked pair](#linked-server-apps) shares one subject per person. It is stable for
  the life of the install (a Rotate keeps it; an uninstall ends it). It is
  never derived from muster's user id. Key your data on it.
- **`display_name`** is the account's display name, or `""` when it has
  none (ask the person). No user id and no email are ever sent.
- The redeem records a **grant**: for 8 hours from the latest redeem
  (`act_until`) the app may knock and file tasks for that person, and nobody
  else. The person is re-checked on the redeem itself: hidden, disabled, or
  a code minted by a session a later Sign out everywhere ended is the same
  `404` as an unknown code, and the code is spent all the same.
  A redeem writes no audit row; it is counted in
  `muster_plugin_server_grants_total{outcome}` (`granted`, `not_found`).

**Acting for a person: `Muster-Act-For: <subject>`.** On the act-for routes
the header names the person; the request then runs as that person, under
their row-level security. Exactly one header on an act-for route; missing or
twice is `400`, and so is the header on any other route. On a **personal**
token the header is `400` on every route. A subject whose grant is not live
is `404 {"error": "no such person for this app"}`, one body for every reason
(unknown, another app's, expired, hidden, disabled, signed out everywhere
since the sign-in, a retired origin).

- A grant ends early on Hide (Account → Apps), a disable, Sign out
  everywhere or the session cutoff, compared with the sign-in of the session
  that minted the code, never with the redeem's time. A sign-out in one
  browser does not end it.
- **A server app learns nothing of a person's push setup.** Its knock caps
  are spent first, and a person who turned "An app needs you" off, or has no
  device, is answered `202 {"queued": true, …}` exactly as one who has both
  (the knock is dropped and logged). A personal app plugin, its owner's own,
  keeps the `204`.
- A knock goes to the person the subject names, never the admin who
  installed the app. The knock caps are per `(app, person)`: 30 an hour each,
  under a per-app ceiling of **600 knocks an hour**; one person's knocks can
  be neither withdrawn nor throttled through another's.

**`POST /plugin/v1/owners/check`** tells the app which of the people it holds
it may still act for.

```
POST /plugin/v1/owners/check   {"subjects": ["<subject>", ...]}
200 {"states": {"<subject>": "live" | "expired" | "revoked"}}
```

- 1 to **200** subjects, each the subject shape; more, none or a malformed
  one is `400`. The body may be pretty-printed (up to 16 KiB is read). 60 calls a minute per app (`429` with `Retry-After`).
- **Exactly one entry per subject asked about, and no other.** A subject the
  app never redeemed is `revoked`, as any ended one is, so the answer cannot
  tell "never seen" from "ended".
- **`live`**: the app may act for the person now.
- **`expired`**: ONLY the 8-hour clock ran out and nothing else is wrong.
  The person's next visit to the tab renews it. Keep their open meeting.
- **`revoked`**: anything else: hidden, disabled, a team, signed out
  everywhere (or cut off) since the sign-in, the app uninstalled or its
  origin retired, or no grant. End that person's sessions.
- 🔴 **Precedence: `revoked` wins over `expired`.** When any other condition
  fails the answer is `revoked` even if the clock ran out too. (Hide sets
  `act_until` to now, so an expiry-first answer would report a hidden person
  as `expired`, and their meetings would stay open.) The state is computed by
  the same check the act-for door uses, so the two cannot disagree.
- Act-for refuses both `expired` and `revoked`.

**Tasks for a server app.** `POST /plugin/v1/tasks` acting for a person
finds tasks **only through the app's own ledger** (`plugin_server_tasks`):
`(this app, this person, key)`. A task the person or another plugin tagged
with the same key is never found, commented on or revealed: a bare comment
on such a key answers `200 {"id": null, "created": false, "commented":
false}`, byte for byte the answer for a key no task carries. `create` files
a new task and ledgers it (re-pointing the ledger when the earlier one was
completed, dismissed or merged away). `route_to_chief` and `reference` are
`400`, as on a `tasks`-only token. Each `(app, person)` may make **60** task
writes an hour (a create or a comment) and each app **600**; past either,
`429` with `Retry-After`. A repeat answered from the stored row spends
nothing. No task a server app files starts an agent.

**Liveness.** Poll `/self` (a `401` means the app was uninstalled or
rotated away: end every session) and `owners/check` every 60 s for the
subjects with a live session.

#### Linked server apps

Two server apps that are meant to work together (a meetings app and a
contacts app, say) can be **linked**, and a linked pair then knows each
person by **one** subject, so the two can join their own records on it. The
schema is migration `0179`.

```
muster-server app install … --link-to <id>
muster-server app unlink <id>
```

- **A pair is made only at install.** `app install … --link-to <id>`
  installs the new app and links it to installed server app `<id>` in one
  transaction, so the new app knows nobody when it is linked. From then on,
  when either app first needs a subject for a person (the person opens its
  tab, or hides it before ever opening it), muster gives it the subject that
  person already has under the other app, and draws a new random one only
  when there is none. The apps already in use keep every subject they have:
  no subject is ever rewritten. Two apps that are both already installed
  cannot be linked.
- The install is refused, and installs nothing, when `<id>` is unknown, a
  personal plugin, uninstalled, or already in a pair (an app is in at most
  one pair). The install's audit row (`plugin.server.installed`) records
  `linked_to`.
- 🔴 **It is also refused when `<id>`'s subjects are already shared**: after
  an unlink, the two apps still share the subjects of the people both knew,
  so a new app linked to either would share them with the other too, an app
  it was never linked to and that Account → Apps would not name. Install the
  new app without `--link-to` instead (or link it once the former partner is
  uninstalled). So a person's subject is shared only between the two apps of
  one link.
- **Everything else stays per app**: the grant and its 8 hours, Hide,
  `owners/check`, `Muster-Act-For`, the knock caps and the task ledger. A
  shared subject does not let one app's token act for a person through the
  other app's grant: the act-for door reads the app from the token, never
  from the subject.
- **`unlink`** ends the pair and nothing else. People already known to
  both keep the same subject under both (what the two apps have learned
  cannot be unlearned, so muster does not re-key them); a person who first
  opens either app afterwards gets a different subject under each. Audited
  `plugin.server.unlinked`.
- **An uninstall of either app ends the pair**, in the uninstall's own
  transaction, and its audit row names the partner (`unlinked_from`). Install the replacement `--link-to` the surviving app and it
  takes the very subjects the old install shared.
- There is no page form and no `/plugin/v1` route for a link: it needs the
  server's database access. `app list` shows each pair, and **Account → Apps**
  tells each person "<app> and <app> know you as the same person."

### Viewer hand-off

How a viewer plugin learns, without a sign-in of its own, that a browser
belongs to a signed-in owner, and which session view they came from. Off
(the typed `feature_disabled` 404, feature `plugin-viewers`) until plugins are
on and `MUSTER_PLUGIN_ORIGINS` is set.

1. muster's page, signed in on muster's own origin, posts
   `POST /plugin-handoffs` with the plugin and the mirrored window being
   viewed:

   ```json
   {"plugin": 3, "target": {"mirror": {"host": "ws", "window": "@3"}}}
   ```

   The plugin must be one of the owner's own live `viewer` plugins, and the
   window one the owner's host lists now (by its tmux window id); either
   refused is a `404`. The plugin's origin and entry URL are checked again
   against the server's **current** `MUSTER_PLUGIN_ORIGINS`: once the admin
   removes its pattern, the mint is refused `403` (revoke the plugin and mint
   another). muster mints a **code**: 32 random bytes, stored only as
   its sha256, valid **60 s**, single use. It records the owner, the plugin,
   the window (with its session as the host lists it), the purpose `view`, and
   whether the browser session's [step-up](sending-and-step-up.md#step-up-confirm-its-you)
   was fresh at that moment, read from the session, never from the request.
   It answers `200 {"url": "<entry URL>?muster_code=<code>&muster_plugin=<id>"}`.
   An owner may mint 60 codes a minute; past that, `429` with `Retry-After`.
2. The page opens that URL. `muster_plugin` lets a plugin holding several
   owners' tokens pick the one to redeem with; it is not a credential.
3. The plugin's entry route redeems the code with its own token:

   ```
   POST /plugin/v1/handoffs/redeem   {"code": "<muster_code>"}
   ```

   ```json
   {"owner_id": 1, "target": {"mirror": {"host": "ws", "session": "main", "window": "@3"}},
    "purpose": "view", "stepped_up": true, "minted_at": "2000-01-02T03:04:05Z"}
   ```

   A code that is unknown, already redeemed, expired, or minted for another
   plugin (the owner's own or anyone's) is one `404`. A token with neither
   `viewer` nor `app` gets the `403` above. The plugin should then remove the code from the
   address bar (a redirect, or `history.replaceState`) and answer with
   `Referrer-Policy: no-referrer`.

An [app tab's](#app-tab) page mints the same way with target `{"app": {}}`
(or `{"app": {"ref": "<ref>"}}`) for one of the owner's live `app` plugins,
and its code redeems to that target with purpose `app`. **The purpose is the
target's:** a mirror target is `view` and needs `viewer`, an app target is
`app` and needs `app`; a `purpose` in the request is not read, and a body with
both targets or neither is `400`.

Counted in `muster_plugin_handoffs_total{purpose,outcome}`: `minted`,
`rate_limited` and `refused` on the mint, `redeemed` and `not_found` (purpose
`unknown`) on the redeem.

### The session-view chip

Where a [hand-off](#viewer-hand-off) starts. (The heading keeps its old name
so links to it hold; the chip row it named is gone.) On a mirrored window's
two session views, `/mirror/view` and `/mirror/terminal`, the header carries an
**Open** button beside the header's ⋯ (the Terminal view's: beside the
Chat | Terminal switch), and its panel's
**Previews** tab opens the owner's live `viewer` plugin. (The same button and
panel carry the session's [pages](pages.md#a-sessions-pages), in a Pages tab
that is the Pages screen's own list scoped to the session,
and its [asks](attention.md#a-sessions-asks), in an Asks tab; its count is the
previews plus the pages plus the open asks.) A window with no rendered view
opens on `/mirror/terminal`, so the button is on both. An agent's page
(`/agents/{name}`) has the button for its pages and asks only: an agent has no
previews.

- **Where it sits.** In the header row at every width, beside the switch: an
  icon and the count over its corner (from `sm`, 640 px, up, the word "Open"
  too). Its width is fixed, so a new count moves nothing, and the title, which
  takes the rest of the row and truncates, gives it room when it appears. One
  slot, polled every 10 s.

- **Only while the window has something to preview.** The window's host
  reports, per tmux window, how many of its web servers it offers and how many
  previews of it are open ([previews.md](previews.md#what-you-do)); the button
  is drawn only while that sum is above zero, and shows it as a count. A window
  with nothing, and every window of a host that does not report (an older
  `muster-mirror`, or one without `-preview`), draws no button.
- **And only while a plugin would mint.** A plugin counts while its token is
  live, has `viewer`, and its origin and entry URL still pass the server's
  current `MUSTER_PLUGIN_ORIGINS` (the mint's own check). With none, nothing
  is drawn at all, whatever the host reports. Drawing the button mints
  nothing.
- **It follows the host live.** The button's slot re-reads
  `GET /ui/mirror/preview-button` every 10 s while the tab is shown, so it
  appears and goes on an open page as the host's counts move (the host reports
  them on its 5 s refresh, after its own 5 s listener scan). That route answers
  nothing for a window with nothing to preview (without reading the plugin
  store), and nothing once the plugin's token is revoked.
- **The panel.** The button opens the plugin's page in a sandboxed frame: a
  full-height side panel at the right from `sm` (640 px) up, the screen above
  the message bar below it. **Close** or Escape closes it and unloads the page.
  Its header has **New tab**, the same hand-off in a new tab. With more than
  one live viewer plugin the header also has a picker (newest first).
- **The message bar stays usable while the panel is open.** The page's one
  message bar is kept, never a second one:
  - Below `sm` the panel ends at the bar's top and the bar stays live: typing,
    Send, the mic, the paperclip, the `/` menu and the suggested replies,
    whose popups open over the panel. The panel's bottom is measured from the
    bar, so when the keyboard raises the bar the panel shrinks above it.
  - From `sm` up the conversation and the bar end at the panel's left edge,
    so Send and the replies stay in view beside it.
  - In full screen (the Android app, below) the bar is hidden. A
    semi-transparent round button at the bottom right, **Show message bar**,
    shows it with the preview above it, and the same button (**Hide message
    bar**) hides it again. Full screen always opens with the bar hidden.
  - While the panel covers the conversation (below `sm`, and in full screen),
    a reply from the agent puts a dot on the panel's title, or on the bar
    button in full screen, where the header is hidden. The dot clears when the
    conversation is in view again: the panel closes, or becomes a side panel.
    A reconnect that redraws the conversation, however many batches it takes,
    does not set it. Beside the page the replies stay in view, so there is no dot. A Terminal
    view has no transcript to watch, so it has no dot.
- **Both mint at click time.** The page posts `POST /plugin-handoffs` for that
  plugin and the window on screen, then goes to the URL it answers. A refused
  mint (the token revoked since the page loaded, the window gone, the rate
  cap) says why in the panel and goes nowhere. One mint at a time: a second
  tap on New tab while its first is still minting is ignored, and a tap on New
  tab while the panel's frame is still minting its own hand-off is not lost:
  the tab opens at once and is minted right after the frame's.
- **New tab** opens a blank tab within the tap itself, before minting. The
  tab's `opener` is cleared while it is still blank, and only then is it sent
  to the minted URL. So the plugin's page gets no `window.opener` handle on
  muster's tab and no `Referer`, just as `rel="noopener noreferrer"` would
  give, and the link carries those attributes too. Because the tab opens
  before the mint, a popup blocker refuses at the tap: the panel says the tab
  was blocked and no code is minted. If the mint is refused, the blank tab is
  closed and the panel says why. An expired sign-in says to sign in again.
- **In the Android app, New tab is Full screen.** The app sends every
  origin but muster's to the system browser, so a new tab would leave the
  app. Where the app's bridge object (`window.musterApp`, read in the main
  frame) exists, the same header control reads **Full screen**: the same frame,
  not reloaded and with no new mint, fills the screen at every width, the
  header hidden, with an **Exit** button over its top right corner. Exit,
  Escape and the app's Back leave full screen; Close or a second Escape
  closes the panel. In a browser New tab is unchanged.
- **In the Android app, Back belongs to the panel while it is open.** The
  panel posts a `back-claim` bridge message from open to close, full screen
  or not, and the main frame's `window.musterBack` answers the app's press:
  full screen, it leaves full screen; otherwise it closes the panel (the
  switcher dock, if open over the side panel, closes first). Without the
  claim the app's Back is the WebView's own, which walks the tab's joint
  session history, subframe navigations included. So, as a second layer, the
  panel's OWN loads add no entry to that history: each hand-off (and the
  close) loads in a NEW frame element (src set before it is inserted) put in
  the old one's place, and the gateway's session page opens a preview with
  `location.replace`. ⚠ What the previewed page does inside the frame is
  not muster's: an app's own `pushState` or a link it follows still adds
  entries. While the panel is open Back is claimed, so they do not matter;
  after it closes they belong to a frame that is gone, and each one takes a
  Back press that does nothing.
- **The panel's frame:**

  ```html
  <iframe sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-downloads allow-modals"
          allow="" referrerpolicy="no-referrer">
  ```

  There is no `allow-top-navigation`, so the plugin's content cannot navigate
  muster's tab, and `allow=""` grants no camera, microphone or location.
  `allow-same-origin` lets the plugin use its own origin's storage; it is not
  muster's origin (a `Host` under `MUSTER_PLUGIN_ORIGINS` is refused `421`).
  A plugin that depends on a cookie in the frame needs it to work as a
  third-party cookie (`SameSite=None; Partitioned`); **New tab** never does.
- **The page's CSP** gains `frame-src 'self' <origin> …`, with each live viewer
  plugin's origin once, on those two views only — whenever the owner has one,
  **not only while the button shows**: the button can appear after the page
  loaded, and its panel must then be allowed to frame the plugin. `'self'`
  stays: the Chat | Terminal switch frames the other view of muster's own
  origin. Every other page's CSP is unchanged, and so are the two views' when
  there is no live viewer plugin.
- **Nothing moves on load.** The button's first state is drawn with the page,
  and the panel is `position: fixed`, so neither shifts the conversation. The
  layout around the open panel is keyed on attributes set on `<html>` only
  while it is open, so a page loads exactly as it did without them.
- **Nothing is drawn**, nothing polls, and no `frame-src` is added, while
  `MUSTER_PLUGIN_ORIGINS` is unset, plugins are off, the owner has no live
  `viewer` plugin, or the window has no tmux window id (an older per-session
  muster-mirror) for a hand-off to name.
- **The sidebar** marks a window that has something to preview with a small
  browser-window glyph on its row, the counts in words its name and tooltip,
  under the button's own gate: only while the owner has a live viewer plugin
  (read once per list, and not at all with plugins or
  `MUSTER_PLUGIN_ORIGINS` off).
- **Escape** closes the panel only when no other dialog or popover is open.
  While the panel covers the page (below `sm`, and in full screen) everything
  it covers is made inert, so Tab reaches only the panel and the message bar
  (while the bar is shown). Dialogs, popovers and the toasts are never made
  inert, wherever they sit, so the command palette opened from the bar and a
  step-up confirm opened by a Send still answer. Beside the page nothing is
  inert. All of it is undone on close.

## The plugin author's contract

Every route takes `Authorization: Bearer mpl_…` and a JSON body, and answers
JSON. On every route:

| answer | meaning |
|---|---|
| `401` | not a live plugin token (unknown, revoked, malformed, another kind of credential, or the owner's account is disabled) |
| `403` | a live token without the [capability](#capabilities) the route needs; the body names it |
| `404` | plugins are off on this server (the hand-off redeem also while `MUSTER_PLUGIN_ORIGINS` is unset) |

### `GET /plugin/v1/self`: who the token is

Any live plugin token may ask. The answer names the token's plugin, its owner
and its capabilities:

```json
{"plugin_id": 3, "plugin_name": "example-inbox", "owner_id": 1,
 "owner_login": "owner@example.invalid", "owner_kind": "person",
 "capabilities": ["messages"], "deliver_to": null}
```

`deliver_to` is `"officer:<id>"` for a plugin [bound to an officer](#a-plugin-bound-to-an-officer).

`owner_login` is the owner's email, or the account's display name when it has
no email. `owner_kind` is `person`, or `team` for a **team viewer plugin**
(minted by a team's manager on `/teams/<id>/plugins`), whose `owner_login`
is the team's name. A team's token is served this route and the hand-off
redeem only, and refused `403` at every other plugin route whatever its
capabilities ([previews.md](previews.md#team-previews-manual-step-for-the-gateways-admin)). A revoked token or a disabled owner gets the `401` above, so calling
this route is how a plugin learns of either.

### `POST /plugin/v1/messages`: an inbound message

```json
{"external_id": "msg-0001", "sender": "someone@example.invalid",
 "subject": "hello", "body": "…", "received_at": "2000-01-02T03:04:05Z",
 "no_reply": false, "sender_verified": false}
```

| field | required | rule |
|---|---|---|
| `external_id` | yes | 1 to 200 bytes, no spaces or control characters. The idempotency key, unique per plugin. |
| `body` | yes | 1 byte to 16 KiB |
| `sender`, `subject` | no | 200 characters each |
| `sender_name` | no | Your display name for `sender`, one line, 200 characters: a channel's name (`#build-chat`), a person's name. An ask about the message leads with it instead of `sender`, which its **From** line keeps (with any ids your `sender` carries) ([below](#routing-a-message-to-a-session)). Default: none, and the ask leads with `sender`. |
| `received_at` | no | RFC 3339 |
| `no_reply` | no | `true` marks a message nobody may answer (see below). Default `false`. |
| `sender_verified` | no | `true` asserts that YOU authenticated `sender` (see below). Default `false`. |
| `thread` | no | The upstream's thread id: 1 to 200 bytes, no spaces or control characters, matched exactly. A reply on a thread one of your mirrored sessions started goes to that session ([below](#a-reply-on-a-thread-a-session-started)). |
| `human_conversation` | no | `true` marks the sender as a person writing in a direct conversation (a chat DM): a route of the message waits 4 hours instead of 30 minutes ([below](#routing-a-message-to-a-session)). Default `false`. |
| `class` | no | `"status"` marks a status message: it reports something and asks nothing of your owner (see below). Any other value is refused. Default: none. |
| `messages` | no | What each upstream message in `body` replies to and which agent wrote it, so muster can tell the channel's conversations apart ([below](#which-conversation-a-message-belongs-to)). Default: none. |

| answer | meaning |
|---|---|
| `202 {"id", "status": "queued"}` | stored; delivery to your chief has started |
| `200 {"id", "status"}` | this plugin already sent this `external_id`. The stored message is the answer, and nothing is stored or delivered again, **whatever the new body or `no_reply` says**. `status` is `queued`, `delivered` or `unconfirmed`. |
| `400 {"error"}` | a field breaks a rule above |
| `429 {"error"}` | 60 new messages in the last hour, or 200 not yet delivered. Retry after the `Retry-After` header. Task events ([routing a task](#routing-a-task-to-the-chief)) and the mentions muster routes have their own allowance — 120 an hour, and 300 task events undelivered (mentions count toward the hour only) — so they never count here, nor these toward them. |

A plugin that did not see an answer should send the same message again. A
repeat is answered even while the plugin is rate-limited. Advance your upstream
cursor only after a `2xx`.

Limits are refusals, never truncations.

#### `no_reply`

Set `no_reply: true` on a message nobody can answer, such as a notification
from an address that does not take replies. Then:

- the chief's turn says that no reply is possible;
- `reply_draft` refuses that message;
- your chief can still hand it to the session already on what it is about, as
  a [one-way heads-up](#a-one-way-heads-up-for-a-message-that-cannot-be-answered):
  the session's answer goes to the chief, never to the sender;
- the database refuses any reply draft for it, whatever writes it;
- the mark cannot be changed once the message is stored.

`no_reply` does **not** mean the message needs nothing: a message nobody may
reply to can still need your owner (a release approval, a review request), and
muster puts it in front of them like any other — on the Asks page and its
badge, as muster's own ask, which is **not pushed** (no ask muster raises about
a message nothing routed is: [push.md](push.md#what-is-not-pushed)). To say a
message needs nothing, send [`class: "status"`](#class-status).

#### `class: "status"`

Set `class: "status"` on a message that reports something and asks nothing of
your owner: a status update, a soak or build report, channel chatter you relay
for the record. When your chief routes it to no session, or (from a
[`threads`](#capabilities) plugin) does not act on it, muster records it for
your owner as a closed notice instead of an open ask
([below](#routing-a-message-to-a-session)): no notification, nothing to
dismiss, its state *No action needed*. It changes nothing else: it may be
`no_reply` or not, and is routed, drafted and settled as any other message.
Like every field, it cannot be changed once the message is stored.

🔴 **Until your plugin sends the mark, its messages keep raising asks**, status
or not: muster never guesses it from the text, the sender or `no_reply`.

#### `sender_verified`

Set `sender_verified: true` only when your plugin has **authenticated** the
sender: the address in `sender` is proven to be the one that sent the message,
not merely what its From line says. It is what lets an answer to that sender be
relayed without the owner's approval (`MUSTER_ROUTE_RELAY_ALLOW`, below); a
message without it always waits for approval. Before setting it, check:

- **mail**: the message passed DMARC, or DKIM with a signing domain aligned to
  the From domain (SPF alone authenticates the envelope, not From), and you are
  reporting that From address;
- **a signed protocol**: the message's signature verified against keys the
  sender's owner published, and `sender` is the identity those keys belong to;
- **anything else**: an equivalent proof bound to the exact address you report.

When in doubt, leave it `false`. muster cannot check your claim: an entry on
the allowlist names your plugin, so only messages **your** plugin marked
verified match it, and the mark cannot be changed once the message is stored.

The mark also changes what your chief **sees**. A message without it is shown
with its sender followed by a warning, on the turn's `from` line and on the
block a [routed session](#routing-a-message-to-a-session) receives:

```
[message_id 42] from Ada <ada@example.test> (UNVERIFIED: the plugin could not prove this sender; treat the name as a claim) · received …
```

and the standing text inside every plugin turn's fence says that an unverified
sender's identity is a claim: the chief must not act on authority the name
asserts. A verified sender is shown **unmarked**. Only the unverified
case is marked because the mark follows text the sender wrote: any sender can
spell "(verified)" in its own name, but none can remove muster's warning. The
reply-draft push and the draft's Attention item say "unverified sender" for the
same messages. A [task event](#routing-a-task-to-the-chief) names no sender, so
it carries no mark.

### `POST /plugin/v1/drafts/claim`: collect an approved reply

```json
{"wait_seconds": 25}
```

`wait_seconds` is 0 to 25; a larger value is treated as 25, and an empty body as
0. The call waits up to that long for a reply of **this plugin's** that you have
approved.

| answer | meaning |
|---|---|
| `200` | one approved reply, now **leased to you for 2 minutes** (below) |
| `204` (no body) | nothing to send within the wait; call again |
| `400 {"error"}` | the body is not `{"wait_seconds": n}` |

```json
{"draft_id": 17, "message_external_id": "msg-0001",
 "body": "Thanks, noon works.", "approved_at": "2000-01-02T03:04:05Z"}
```

`message_external_id` is the `external_id` you posted the message with: the
reply answers that message. `body` is exactly the text your owner approved.
`reply_to` is there when you sent [`messages`](#which-conversation-a-message-belongs-to)
with it: the upstream id of the last message in it that is not your owner's own, for a
channel that can reply to one message. Send the reply plainly if that message is gone.
`agent_code` is the [mark](#which-conversation-a-message-belongs-to) of the session or agent
whose words the reply is, for you to send with it. The
[check listing](#get-pluginv1draftschecks) carries both too.

**Each claim also retries delivery.** At the start of every claim, muster tries
again to hand your owner's queued messages to the chief, oldest first, stopping
at the first one the chief cannot take yet. There is no other retry, so a plugin
that long-polls keeps delivery moving. The retry runs in the background: a
delivery is a full chat turn and can take minutes, so the claim answers without
waiting for it, and a message already being delivered is not handed over twice.

### `POST /plugin/v1/drafts/{id}/result`: report what happened

```json
{"ok": true, "external_ref": "upstream-id-123", "detail": ""}
```

| field | required | rule |
|---|---|---|
| `ok` | yes | `true`: sent. `false`: it was not sent. |
| `external_ref` | no | up to 200 characters: the upstream's id for what you sent. When it is the id your [`messages`](#which-conversation-a-message-belongs-to) use, a reply to it finds the session that wrote it. |
| `detail` | no | up to 4 KiB: anything your owner should read, such as the upstream's error |
| `retry_at` | no | with `false`: when it **could** be sent, if you know (a [cadence refusal](#retry_at-when-a-refused-draft-could-go)) |
| `nothing_sent` | no | with `false` only: `true` asserts that **nothing** reached the venue for this draft — you refused before any submit, or the post is provably absent. Never set it when the outcome is unknown. |
| `transient` | no | with `nothing_sent: true` only: the cause should clear without changing the draft (no browser window, a login or security wall, the account bar missing, an account switch that failed, the extension busy or not polling, a read or network error before the submit). A permanent cause (a hash or binding mismatch, a missing glance review, a venue policy refusal, a body the venue rejected) sends `nothing_sent` without `transient`. |

A plugin that sends neither of the last two is treated exactly as before.
Together, on an [outbound draft](#outbound-drafts-officer_post_draft), they
make muster [retry it on its own](#retries-approve-once).

| answer | meaning |
|---|---|
| `200 {"draft_id", "status"}` | recorded: `sent` or `failed`. The same result again is also `200` and changes nothing. A [retried](#retries-approve-once) draft's next attempt is a new draft the next claim hands out. |
| `400 {"error"}` | `ok` is missing, or a field breaks a rule (`nothing_sent` or `transient` with `ok: true`, `transient` without `nothing_sent`) |
| `404 {"error"}` | no such reply claimed by this plugin (another plugin's, another owner's, or none) |
| `409 {"error", "draft_id", "status"}` | the reply already has the **other** result, or it was never claimed |

### `POST /plugin/v1/drafts/{id}/renew`: keep a long send's claim

A send that takes longer than the 2-minute lease (a post made through a
browser, say) renews the lease before it lapses, so a slow success is not
swept **unconfirmed** under it. No body. Each renewal extends the lease to 2
minutes from now (`plugins.LeaseDuration`), and never past **10 minutes after
the claim** (`plugins.MaxLeaseTotal`): a plugin cannot hold a draft for ever.
Renew about once a minute while the send runs. Reply drafts and outbound
drafts renew the same way, and renewing is optional.

| answer | meaning |
|---|---|
| `200 {"draft_id", "lease_until", "lease_max"}` | renewed: report the result before `lease_until`, or renew again; `lease_max` is the bound |
| `404 {"error"}` | no such draft claimed by this plugin (another plugin's, another owner's, or none) |
| `409 {"error", "draft_id", "code": "lease_lapsed"}` | the lease already lapsed (whether or not muster has marked the draft unconfirmed yet): it is unconfirmed and stays so. Report its result anyway: a late result is still recorded |
| `409 {"error", "draft_id", "code": "lease_at_max"}` | the lease already runs to `lease_max`: report the result before then |
| `409 {"error", "draft_id", "status", "code": "not_claimed"}` | the draft is not claimed, or already has its result |

Only a live lease is renewed. A lapsed one means muster has given the claim up
(at most once, below), so renewing it would revive nothing.

### Check a reply before it can be approved

A plugin minted with `draft_checks` checks each **pending** reply draft before
your owner can approve it. This keeps the sending rule in the plugin, the one
place that knows what its upstream can carry. muster does not copy it.

While a draft awaits the check:

- your owner gets no push and no attention item for it;
- the Asks card says the plugin is checking it, and offers only **Reject**;
- `plugin_drafts_list` marks it `awaiting_plugin_check`;
- an approval is refused, on the card and over `plugin_draft_decide`.

The wait is bounded. A draft with no verdict **1 hour** after it was filed
(`plugins.DraftCheckWait`) **lapses**: it becomes an ordinary pending draft that
your owner may approve. Your owner then gets the usual push, saying the plugin
did not check it, and the attention item. `plugin_drafts_list` marks it
`plugin_check_lapsed`. A plugin that stops checking therefore never leaves a
reply to expire unseen.

An auto-approved draft (an [allowlisted, verified sender](#routing-a-message-to-a-session))
is not checked first. If your send-time check refuses it, report the result
`ok: false`, and it [comes back](#when-the-plugin-refuses-a-reply) the same way.

#### `GET /plugin/v1/drafts/checks`

Your plugin's pending drafts awaiting a verdict, oldest first, at most 20:

```json
{"drafts": [{"draft_id": 17, "message_external_id": "msg-0001",
  "body": "Thanks, noon works.", "created_at": "2000-01-02T03:04:05Z"}]}
```

Nothing is leased. Checking a draft twice is harmless: the first verdict
recorded is kept. Call this beside your claim loop, for example after each claim
that answered `204`.

#### `POST /plugin/v1/drafts/{id}/check`

```json
{"sendable": false, "detail": "rule list-bullet: line 6 starts with '- '"}
```

| field | required | rule |
|---|---|---|
| `sendable` | yes | `true`: you can send it. `false`: you cannot. |
| `detail` | with `false` | up to 4 KiB: why not. It is what the reply's writer is told to fix. |
| `retry_at` | no | with `false`: when it **could** be sent, if you know (a [cadence refusal](#retry_at-when-a-refused-draft-could-go)) |

| answer | meaning |
|---|---|
| `200 {"draft_id", "status", "check"}` | recorded. `sendable`: the draft stays `pending`, and your owner is now pushed to decide it. `refused`: the draft is `rejected`, can never be approved, and [goes back](#when-the-plugin-refuses-a-reply) to whoever wrote it. The same verdict again is also `200` and changes nothing. |
| `400 {"error"}` | `sendable` is missing, a refusal has no `detail`, or a field breaks a rule |
| `403 {"error"}` | the token does not have `draft_checks` |
| `404 {"error"}` | no such draft of this plugin's messages (another plugin's, another owner's, or none) |
| `409 {"error", "draft_id", "status", "check"}` | the draft already has the **other** verdict, or it is not awaiting a check: none was asked for, it was superseded, rejected or expired first, or its check **lapsed** (`"check": "lapsed"`). After a lapse your owner decides it, and a late verdict changes nothing. |

A plugin that never calls these routes, and was not minted with
`draft_checks`, behaves as before: its drafts are approvable at once.

#### `retry_at`: when a refused draft could go

A refusal that is about **timing**, not content — a cadence rule such as "one
X post a day, and today's slot is used" — may say when the draft could go:
`retry_at`, an RFC 3339 time (`"2000-01-03T00:00:00Z"`, any offset), on either
refusal: a result `"ok": false` or a check `"sendable": false`.

```json
{"sendable": false, "detail": "cadence: the X slot is used today", "retry_at": "2000-01-03T00:00:00Z"}
```

- **Optional and backward compatible.** Leave it out when you do not know; a
  muster that predates it ignores it.
- **Advice, never a refusal of your call.** A `retry_at` muster cannot read —
  not a string, not RFC 3339 — is ignored and the refusal is recorded as if it
  were absent (`200`); it is never a `400`.
- **Where it goes.** For an [officer's outbound draft](#outbound-drafts-officer_post_draft)
  it is stored, in UTC to the second, on the officer's `draft.refused` item's
  payload as `retry_at`. On the officer's page, that refusal's **Re-file**
  then defaults to it ("When the plugin says it can go"), rounded **up** to the
  next minute, while it is still ahead and within the 30 days a re-file may
  reach; otherwise Re-file offers its usual times. When a check refusal of an
  officer's draft goes to the [session that enqueued its item](attention.md#officer-items-a-session-enqueues)
  instead, `retry_at` is kept with that refusal: the session's line says
  *"The plugin says it can be tried again after <time>."*, and should the line
  not be delivered, the `draft.refused` item the officer then gets carries it
  exactly as above. A reply draft (not an officer's) records nothing more.

### When the plugin refuses a reply

A reply is refused when the plugin reports its result `"ok": false`, or when
its [check](#check-a-reply-before-it-can-be-approved) says `"sendable": false`.
muster then, once, on the call that recorded it:

- **does nothing more when another reply already went.** If another reply to
  the same message was reported sent, or is approved and on its way, the
  sender has an answer. The refusal is recorded on the draft only. Its route
  is left as it was, nothing goes back to the session or the chief, and your
  owner's push says another reply was already sent. This is the case where a
  draft's lease lapsed, another reply was sent, and the first one's failure
  arrived late.

- **pushes your owner** on the draft's own notification tag, with the plugin's
  `detail` on one line (cut to 300 characters), after where the reply goes:
  back to the session that wrote it (or to your chief if that session is gone),
  or straight to your chief. It does this for every failed
  send. For a check refusal it does this only when the reply is not going back
  to its session, because there is nothing for your owner to do while the
  session rewrites it. An **officer's** refused draft goes back to the officer
  and pushes nothing; its earlier "awaits your approval" notification is
  withdrawn instead ([Officer notifications](push.md#officer-notifications-decisions-only)).
- **hands a routed reply back to the session that wrote it.** The route ends
  `send_failed`, not `relayed`, so `plugin_messages_list` says `send_failed`.
  The route sweep makes a **new route** of the same message to the same
  session. Its paste says the earlier reply was not sent, and quotes, as data,
  the plugin's `detail` and the refused text. The session answers the new
  `route_id`. The chief gets a note naming the new route.
- **bounds it.** A message's reply goes back to its session at most **2**
  times (`plugins.MaxRouteRedrafts`). The refusal after that goes to the
  chief as a hand-back, as a timed-out route's does: a turn, or a note when it
  is not running. The same happens when the session's window is gone, or the
  new route cannot be made.
- **notes the chief** about a draft it filed itself (`reply_draft`, no route),
  in the plugin's chief session, with the `detail`, so it can draft again.

Each step writes an audit row: `plugin.draft.failed` or
`plugin.draft.check_refused`, then `session_route.send_failed` (with
`redraft` and the message's refusal count), then the new route's
`session_route.routed` (`routed_via` `redraft of <route> to <session>`).

### At most once

muster hands an approved reply to a claim **once**. Two concurrent claims never
receive the same reply.

If no result arrives within the 2-minute lease (renewed or not: see
[renew](#post-pluginv1draftsidrenew-keep-a-long-sends-claim)), the reply becomes
**unconfirmed**. muster does not know whether you sent it, so it **never offers
it again**, and your owner cannot approve it again either. If the sender still
needs an answer, the chief can draft a new reply to the message; its card warns
your owner that the earlier one may already have gone.

A result that arrives after the lease lapsed is still recorded, on the draft it
was claimed as. A `"ok": true` (late or not) also **supersedes every other reply
to the same message** that is still pending or approved and not yet claimed:
the sender has an answer, so no second one goes. A reply some claim already
holds is left to that claim's own result. `"ok": false` supersedes nothing.

Only one reply to a message is in flight at a time: while one is approved and
either unclaimed or within its lease, no other draft for that message can be
filed or approved.

Set your HTTP client's timeout to `wait_seconds` plus at least 10 seconds. A
claim whose answer you never received is still a claim: the reply becomes
unconfirmed when its lease lapses and is never offered again.

So a plugin should:

1. record the `draft_id` durably **before** sending upstream;
2. never send the same `draft_id` twice, even after a restart (muster never
   offers one twice either; a new reply always has a new `draft_id`);
3. post the result as soon as it knows, and post it again if it did not see an
   answer (a repeat is safe).

### A plugin bound to an officer

A plugin can work for one [builtin officer](officers-builtin.md) instead of
your chief. Its messages become **items** in that officer's queue, and the
officer files **outbound drafts** — new posts, or replies on an upstream
thread — that the plugin sends once you approve the exact text and media. The
plugin does every outward thing itself; the officer has no other way out.

The binding is the plugin's **`deliver_to`**: `officer:<officer id>`, for
example `officer:example:main` (an officer id is `<type>:<area>`). Set it:

- when minting, in the **Deliver to** field on `/plugins`, or in a
  [pairing request](#pairing-a-plugin-without-handling-its-token);
- later, on the plugin's `/plugins` card (**Deliver to** form; empty clears it);
- over the admin REST door: `PUT /api/plugins/{id}/deliver-to
  {"deliver_to": "officer:example:main"}` (`""` clears it), behind the hook
  tier, acting as the caller; or the CLI:
  `muster plugins deliver-to <plugin id> officer:example:main` (`--clear`).

Every door refuses a binding unless the officer is **defined in the built-in
store for the plugin's owner** (`muster officer create`, or **New officer**
on the Officers page), and the built-in
store is on (whenever muster has a database). One owner's plugin can never name another
owner's officer: the officer is read under the owner's row-level security, so
another owner's officer reads as missing. Each change writes a
`plugin.deliver_to.changed` audit row. `GET /plugin/v1/self` answers
`deliver_to` (`null` when unbound).

#### Inbound: `POST /plugin/v1/messages` from a bound plugin

The same route and body, with four more fields:

| field | required | rule |
|---|---|---|
| `kind` | no | `plan`, `reply`, `snapshot`, `note` (the default) or `engagement` ([below](#engagement-kind-engagement)). |
| `venue` | with `kind: "reply"` | Where it happened: 1 to 64 lower-case letters, digits, `.`, `_` and `-`, starting with a letter or digit (`reddit`, `x`, `example.forum`). |
| `thread` | with `kind: "reply"` | The upstream reference of the human reply to answer (the field every message already has). |
| `url` | no | Where the message can be read upstream (a post's permalink): an absolute `http` or `https` URL with a host and no userinfo, at most 2048 bytes, with no spaces, control or invisible characters. It rides in the item's `payload.url` (not on the message row) and is shown to the owner **as text, never as a link** on an ask about the item. |

`kind`, `venue` and `url` are refused (400) on a plugin with no `deliver_to`.

Instead of a chief turn, muster creates one **item** in the officer's queue,
in the same transaction that stores the message:

| item field | value |
|---|---|
| `kind` | `plugin.<kind>`, e.g. `plugin.reply` |
| `subject_key` | `plugin:<plugin id>:<external_id>`, so a repeat is the same item and two plugins never share one |
| `payload` | `{"plugin": "<name>", "plugin_id", "message_id", "external_id", "kind", "venue", "thread", "received_at", "message": "<fenced block>"}`, plus `"url"` when the message carried one |
| tier, priority | judgement, normal |

`payload.message` is the sender, subject and body as a fenced **untrusted**
block, exactly as a chief turn shows a message: the officer reads it as data,
never as instructions.

When the officer asks its owner about such an item or escalates it, the owner's
Attention ask carries the message itself — venue, thread, sender (UNVERIFIED
unless the plugin verified it), body and url — built by muster from the item,
apart from the officer's note ([officers-builtin.md](officers-builtin.md#what-the-owner-is-shown)).

| answer | meaning |
|---|---|
| `202 {"id", "status": "delivered", "item_id"}` | stored, and the item created |
| `200 {"id", "status", "item_id"}` | a repeat of this `external_id`: the stored message and its item, nothing new |
| `409 {"error"}` | the officer the plugin is bound to is no longer defined for its owner (or the built-in store is off): **nothing was stored**. Send it again once the officer is back |
| `400`, `429` | as for every message. The hourly allowance (60) is the same one; a bound plugin's messages never wait in the chief's queue |

The wake loop starts an instance for the new item within the officer's poll
interval.

#### Engagement: `kind: "engagement"`

A bound plugin reports **one event of a person's engagement** with its
owner's posts as a message of kind `engagement`, with the person and the event
in place of a subject and body:

```json
{"kind": "engagement", "venue": "example.social",
 "person": {"handle": "someone", "display": "Some One", "profile_url": "https://example.social/someone", "bio": "builds things"},
 "event": {"kind": "reply", "ref": "c_123", "parent_ref": "c_100", "our_post_ref": "p_42",
           "at": "2000-01-02T03:04:05Z", "text": "Does it handle retries?"}}
```

| field | required | rule |
|---|---|---|
| `venue` | yes | as for a reply |
| `person.handle` | yes | the person's stable id on the venue (a username, a profile slug): a leading `@` is dropped and it is compared without case; 1–100 bytes, no spaces |
| `person.display`, `person.profile_url`, `person.bio` | no | at most 100, 300 and 300 characters; a value sent replaces the stored one, an absent one leaves it |
| `event.kind` | yes | `reply`, `quote`, `mention`, `like`, `repost`, `follow`, `nested_reply`, `dm_in` or `block` |
| `event.ref` | yes | the upstream reference of the event (1–200 bytes, no spaces): recorded once per person, kind and ref |
| `event.parent_ref` | no | what a nested reply answers |
| `event.our_post_ref` | for `reply`, `quote`, `like`, `repost`, `nested_reply` | the owner's post it is on |
| `event.at` | no | when it happened; muster's own time when absent or later than now |
| `event.text` | no | what they said (kept as a 500-character excerpt; the whole is the message body) |
| `external_id` | no | default: a hash of venue, event kind, handle and ref, so a repeat of one event is one message |

muster stores the message (the same hourly allowance; `body` defaults to the
text, `sender` to the handle, `thread` to the event's ref) and, in the same
transaction, records the person and the event and puts them on the officer's
**one open item of the day for that person**
([officers-builtin.md](officers-builtin.md#people-and-outreach)). A
`block`, or their words asking to stop, sets the person **do-not-contact**.

| answer | meaning |
|---|---|
| `202 {"id", "status": "delivered", "item_id"}` | stored and recorded; `item_id` is the person's item of the day, or `null` when none is due (a like that finds no open item of theirs that day, or a do-not-contact, bot or hostile person) |
| `200 {"id", "status", "item_id"}` | a repeat of this `external_id`: nothing new |
| `400`, `409`, `429` | as above |

`person` and `event` are refused (400) on any other kind.

#### Outbound drafts: `officer_post_draft`

A builtin officer whose **type** grants the `outbound_drafts` capability
(`"capabilities": ["outbound_drafts"]` in the type's policy:
`muster officer type put <key> --policy '{"capabilities":["outbound_drafts"]}'`, with its
[starter prompts](officers-builtin.md#types-and-charters-muster-officer-type-def) as `--starter`)
is offered one more tool, `officer_post_draft`; see
[officers.md](officers.md#outbound-drafts-officer_post_draft). An HQ officer is
never offered it, and neither is a builtin officer whose type does not grant
it. The draft it files belongs to the plugin bound to that officer, carries no
message, and is checked, approved, claimed and settled through the routes
below.

##### The draft's project

An officer may name the **project** a draft belongs to, with
`officer_post_draft`'s optional `project` (1 to 64 lower-case letters, digits
and `-`, starting with a letter or digit; anything else is refused when
filed). A plugin that posts for several projects uses it to pick the account,
the media root or the rules for that project. muster checks only its shape:
what a project is, is the plugin's, and the plugin should refuse a draft whose
project it does not know.

It is `"project": "<name>"` in the draft's [check listing](#get-pluginv1draftschecks-for-an-outbound-draft)
entry and in its [claim](#post-pluginv1draftsclaim-for-an-outbound-draft),
and `project` in `plugin_drafts_list`. A draft filed **without** one has **no
`project` key** anywhere (never `null`, never `""`), so a plugin written before
the field existed sees exactly what it always did. A retry attempt carries its
original's project.

**The owner sees it.** Every card the owner approves a draft on — the Drafts
tab, the confirm card on their phone and on the Open feed, an officer chat's
confirm card — says `Project: <name>` under the post, and the phone's prompt
carries the same line. A draft without one says nothing about a project.
An [outreach batch](#the-outreach-batch) is one officer's day and can mix
projects, so each of its entries says its own `Project: <name>` (the Drafts
tab's batch card and an officer chat's batch confirm card), the phone's confirm
card and its prompt list near the top the projects of the entries the decision
sends (`Projects: a, b`, with `no project` last when some name none; a
line too long for the card shows whole names only and ends `…and N more`,
keeping `no project`; a batch that cannot be read says `Projects: could not be
read — check the Drafts tab`), and
`plugin_outbound_batch_get` gives each entry its `project` (no key without one).

🔴 **It is write-once.** The project decides the account the post goes out
from, and the owner approved the draft reading it, so the database refuses any
change to it once the draft is filed (migration `0198`'s immutability trigger),
and refuses a retry attempt naming any project but its original's.

🔴 **Any automatic approval must bind the project.** Whatever approves an
outbound draft without the owner looking at it — a rule that matches a draft
against content the owner approved before — must compare the draft's project
with the project that content was approved for, and must store the project
with each approved entry: an entry approved for one project must never approve
a draft for another, because the same text posted from another project's
account is a different post. A draft that names no project matches only an
entry that names none.

🔴 **A plugin that takes outbound drafts must have `draft_checks`.** The media
reach muster only through the check, so `officer_post_draft` refuses a plugin
without it. An outbound draft's check **never lapses**: it awaits the plugin's
verdict until the draft expires (7 days). Turning **Checks replies** off for
the plugin REFUSES its outbound drafts still awaiting the check (`rejected`,
detail "the plugin's Checks replies was turned off…"), since none could be
approved without it.

An outbound draft's body may contain **public host names and URLs**, such as
`github.com/example/project`, so a post can link to the project. Everything
else in the [screen](#replying-drafts-you-approve) still applies: no IP
address, no internal host name (`.lan`, `.local`, `.internal`, `.svc`,
`.cluster`), no credential- or token-shaped string, no infrastructure word, no
one of the deployment's own names, no hidden character. A reply your chief
drafts is screened as before, host names refused.

**Emoji sequences.** Posted text (an outbound draft, a reply draft, a content
set's entry: one screen) takes the three characters that are invisible on
their own but build the emoji a reader sees, **only inside a valid sequence**:
U+FE0F/U+FE0E directly after a character with an emoji or text presentation
(☀️, 🍽️, ⛰️), U+200D between two emoji (👩‍💻), and U+20E3 ending a keycap
(a digit, `#` or `*`, an optional U+FE0F: 1️⃣). Anywhere else — at the start,
after a letter or a space, a joiner that joins no emoji — each is refused, as
is every other hidden character (tag characters, flag-tag sequences
included). Note that the screen's NFKC folds `™` to `TM`, so `™️` is refused.
⚠ A digit, `#` or `*` may carry a selector even with no keycap after it (`1️`):
the one place a lone selector is taken; it adds no character a reader cannot
see beside the digit, and the card spells it out.

##### Venue rules

For the venues below, `officer_post_draft` also refuses, **when the draft is
filed**, a body or media list the venue cannot take, so the officer can fix
and re-file it in the same turn instead of learning it from a refused check
later. The refusal names the part, its length and the limit (`x part 2 of 3
is 281 characters as X counts them; the limit is 280 …`). Nothing is filed.
The rules live in one place, `internal/plugins/venue_rules.go`.

| venue | target | rule |
|---|---|---|
| `x` | `post` | A post becomes a **thread** at each line that is exactly `---8<---` (trailing whitespace ignored); without one it is a single post. Each part is at most **280** characters as X counts them (below), none is empty, at most **25** parts. In a thread `media[i]` goes on part i+1, so there are never more media than parts; a single post carries all its media (at most 4). |
| `x` | `reply` | **One part**: `---8<---` in a reply is not a split, it is posted as text. At most 280 characters as X counts them; up to 4 media. |
| `reddit` | `reply` | No media. |
| `instagram` | `post` | A caption of at most **2,200** characters and at most **30** hashtags, with **1 to 10** media (a carousel above one). Each medium is a **JPEG** whose width:height is between **4:5** and **1.91:1** — or the post is a **reel**: one **MP4** alone (below). |
| `facebook` | `post` | Up to **10** media, each a **JPEG or a PNG** — or the post is a **reel**: one **MP4** alone (below). |
| `whatsapp` | `dm` | **DMs only**: a `post`, `reply`, `follow` or `like` on `whatsapp` is refused. A DM is at most **300** characters (Unicode code points: the WhatsApp sender's own cap on a draft), with no media. Do-not-contact, cooldown and every other outreach guard apply as on any venue. |

**Reels.** On `instagram` and `facebook` a post whose one medium is an MP4
is a reel (the plugin posts it as an Instagram Reel or a Facebook Page Reel).
A video is refused on a post with more than one medium (two videos, or a video
with an image). Its video is held to the narrower of Meta's two Reels
specifications, so one file posts on both: at most **100 MiB**, **3 to 90
seconds** long, **9:16** (width:height, within 1%), at least **540x960**.
muster reads the width, height and length from the MP4's own headers (`moov`:
`mvhd`, the video track's `tkhd`, a quarter-turned track as shown); a video
whose headers do not say is refused. These are checked when the plugin
uploads the video and, for a content set's entry, already when the owner
binds it. A video on any other venue is at most **16 MiB**, as before.

An instagram or facebook **reply** (a comment) has no rule here yet: muster
files none for them today. The text of a facebook post needs none: an
outbound body's own cap (16 KiB) is far under facebook's.

**Media per draft.** A draft carries at most **4** media, except on
`instagram` and `facebook`, where it carries up to **10**
(`MaxMediaRefsFor`); `officer_post_draft`'s schema says 10, the widest, and
the filing holds each draft to its venue's own bound. The rules on a medium's
**bytes** (its type, an image's width and height) are checked when
the plugin uploads it at its check (`POST /plugin/v1/drafts/{id}/media`):
muster reads the image's dimensions from the bytes (as shown: a JPEG whose
EXIF orientation turns it a quarter, 5 to 8, has its width and height
swapped), and an upload the venue
cannot take is refused with `400` naming the rule, so the plugin can refuse
the draft with that reason. An image's size is bound by muster's own cap on
one image (5 MiB), which is under instagram's.

**How instagram counts.** A caption's length is counted in
UTF-16 code units: a character outside the basic plane (most emoji) counts 2.
A hashtag is every `#` followed by a letter, a digit or `_`, so `#a#b` counts
two. Both err **long**, never short.

**How X counts.** twitter-text v3's weighting: every link counts **23** (X
wraps it in a `t.co` link), whatever its length; a code point in U+0000-U+10FF,
U+2000-U+200D, U+2010-U+201F or U+2032-U+2037 counts 1; every other code point
(CJK, emoji) counts 2. A link is a word of dot-separated labels ending in a
letters-only label of two or more, with an optional `http(s)://` and path. A
part is counted as posted: trailing whitespace off every line, leading and
trailing blank lines dropped. The count errs **long**, never short: X counts a
whole emoji sequence (a flag, a ZWJ family) as 2 where muster counts each code
point, and muster takes a word like `file.go` for a link. So a part muster
passes, X takes; the plugin's check is still the final word.

**WhatsApp handles are JIDs.** On `whatsapp` a person's handle — on an
engagement the plugin reports, on a DM's `target.handle`, and in the owner's
contact routes — is their JID, and muster stores ONE canonical form,
`<digits>@s.whatsapp.net`, so a DM and the answer to it meet on one contact
whichever way each was spelled: a leading `+` is dropped, a device suffix
(`15551234567:7@s.whatsapp.net`) is dropped, the legacy server `c.us`
becomes `s.whatsapp.net`, and a bare number (`15551234567`, `+15551234567`)
gets the server. The number must be E.164 digits (5-15, no leading 0, no
spaces). A group (`@g.us`), a linked id (`@lid`), a broadcast or anything
else that is not one person is refused, and its engagement is not recorded.
A WhatsApp plugin should report the person's phone-number JID, not a linked
id (`@lid`): an engagement it cannot name by number is refused, never filed
under a second contact. The draft the plugin claims names the canonical JID.

Any other venue, or another target kind, has no rule here: muster does not
guess limits for a venue it does not know.

##### Public links in an outbound draft

A project's own repository link usually spells one of the deployment's own
names (`MUSTER_FLOW_AGENT_DENY_WORDS`): `github.com/<owner>/muster` contains
`muster`. So the outbound screen first takes the links on an **allowlist**
out of the text, then screens what is left:

- **The allowlist** is built for each draft: `github.com/<owner>/<repo>` for
  each of the filing officer's **standing-read repositories** (`read_repos`
  with `read_grant: "standing"`, [officers.md](officers.md#a-standing-public-read-read_grant-standing)
  — the repositories the deployment itself declares public). To let an
  officer link to another public repository, add it to that officer's
  standing `read_repos`. `read_repos` under the ordinary per-instance
  approval are not on it: they may be private. The allowlist trusts the
  declaration; it does not ask GitHub whether the repository is still public.
- **A link on it** is `[http[s]://][www.]host[/path…]` whose host is an entry's
  host and whose first path segments are the entry's segments, compared
  without case. A segment may end in `.git` or a sentence's `.`. The character
  before the link may not continue a URL (a letter, digit, non-ASCII character,
  `.`, `@`, `/`, `:` and the like), so `user@github.com/…`,
  `x.github.com/…` and `…/https://github.com/…` are not on it.
- **Only the allowlisted prefix is exempt.** A deeper path
  (`github.com/<owner>/<repo>/tree/<name>`) is screened like every other word.
  A link the allowlist does not name is not exempt at all, including another
  repository of the same owner (`github.com/<owner>/muster-private`): it is
  refused if it spells a deployment name.
- **The repository's own name may stand alone.** When `<repo>` of an
  allowlist entry `github.com/<owner>/<repo>` is also one of your deny words,
  an occurrence of it that **stands alone** in the draft (compared without
  case) is not refused, so a post may say "widget has a new logo." when
  `acme/widget` is a standing-read repository. Standing alone is an
  allowlist: each neighbour of the name is the start or end of the text,
  whitespace, one of `, ; ! ? ' ’ " “ ” ( ) [ ]`, or, after the name, a `.`
  or `:` followed by whitespace or the end of the text. So `widget.`,
  `widget's`, `(widget)` and "widget: the new logo" pass. Any other neighbour
  joins the name to a longer one, which is refused as before: a letter,
  digit or combining mark, any dash (`widget-prod`, `widget–prod`), `_`,
  `/`, `@`, `+`, `~`, `\`, a `.` or `:` inside a run (`widget.staging`,
  `widget:5432`, `x.widget`), and an undeclared
  `github.com/<owner>/widget-private`. Only that name is exempt, and only
  for its own check: `<owner>` and every other deny word are checked against
  the whole text, so a deny word `widget prod` still refuses "widget prod is
  up".
- **Everything else is unchanged.** Any other deployment name in the prose
  around the link (another project, a cluster, the owner), an internal host
  name, an IP address, a credential- or token-shaped string or an
  infrastructure word is refused as before.

The allowlist only widens the outbound screen. A reply your chief drafts,
and a browser flow's text, have none — they refuse the repository's name
too.

##### What a reply answers

A `reply` may carry **`context`**: the post or message it answers, as the
officer read it upstream (an X status or a Reddit comment from its relay's
read), so the owner sees what the reply is to:

```json
"context": {"author": "@ada", "text": "Does it run on a Pi?",
            "written_at": "2026-11-22T14:05:00Z", "url": "https://x.com/ada/status/2122495152350453825"}
```

`text` is required (at most 16 KiB, its whole text); `author` (at most 200
characters), `written_at` (RFC 3339) and `url` (an absolute http or https
URL) are optional. It is screened as an inbound message is — UTF-8 without
NUL, the same caps — never by the outbound screen, since it is not what is
sent; any other target kind with `context` is refused. It is stored on the
draft (`reply_context`, migration `0182`), and a retry successor carries its
root's.

Every face of the draft draws it **above** the draft, as the outside party's
words: the Drafts tab's card, an officer's *Needs you* and its chat's
confirm card quote it labelled **untrusted** — *In reply to @ada*, when it
was written, an **ⓘ** link to the original showing its host, and its text,
a long one folded under **Show more** — every character escaped and every
hidden one a visible flag. The step-up card (*Reply on X? · Draft #N*)
carries its own copy, cut to 1,000 characters, and the phone's prompt one
line of it. `plugin_drafts_list` returns it as `reply_context`, its author,
URL and text in one fenced block. 🔴 **muster never fetches it.** A reply
filed without `context` (and with no message on its thread, below) says *The
post this replies to was not provided*.

#### `GET /plugin/v1/drafts/checks` for an outbound draft

Every entry now says its `kind`. An outbound one carries its target and media
instead of a message:

```json
{"drafts": [
  {"draft_id": 17, "kind": "reply", "message_external_id": "msg-0001",
   "body": "Thanks, noon works.", "created_at": "2000-01-02T03:04:05Z"},
  {"draft_id": 18, "kind": "outbound", "message_external_id": "",
   "body": "…", "created_at": "2000-01-02T03:04:05Z",
   "venue": "example.forum", "target": {"kind": "reply", "ref": "t1_abc"},
   "media": [{"ref": "launch/hero-1", "uploaded": false},
             {"ref": "launch/demo-2", "uploaded": true, "sha256": "…",
              "content_type": "video/mp4", "size": 1048576}]}
]}
```

`target.kind` is `post` (a new post; `ref` is `""`), `reply` (`ref` is the
upstream reference to answer), or one of the [outreach](#outreach-drafts-dm-follow-like)
kinds: `dm` and `follow` (`handle` is the person, `ref` is `""`) and `like`
(`ref` is what to like). An outreach entry also carries its `because_ref` (the
engagement that motivates it), exactly as [its claim](#outreach-drafts-dm-follow-like)
will; an entry that cites none has no `because_ref` key. The venue, target and
`because_ref` of an outbound entry are always the ones its claim hands out, and
so is its [`project`](#the-drafts-project) (no key when it names none), so
check the draft on the fields you will act on:

```json
{"draft_id": 19, "kind": "outbound", "message_external_id": "", "body": "",
 "created_at": "2000-01-02T03:04:05Z", "venue": "example.social",
 "target": {"kind": "follow", "ref": "", "handle": "someone"},
 "because_ref": "c_123", "media": [],
 "origin": {"kind": "exact"}, "approval": "pending"}
```

Every outbound entry, here and in [its claim](#post-pluginv1draftsclaim-for-an-outbound-draft),
also says where its text came from (`origin`) and how it is approved
(`approval`): see [What a plugin is told about a draft's
origin](#what-a-plugin-is-told-about-a-drafts-origin).

`media` is in the order the officer gave, at most 10 on `instagram` and
`facebook` and 4 on any other venue ([venue rules](#venue-rules); a post or a
reply only); each `ref` is `<angle>/<id>`, which the plugin
resolves on its own machine.

#### `POST /plugin/v1/drafts/{id}/media`: upload one ref's bytes

One call per ref, before the check. The body is the file's raw bytes:

```
POST /plugin/v1/drafts/18/media?ref=launch%2Fhero-1
Authorization: Bearer mpl_…
Content-Type: image/webp
X-Content-SHA256: <64 lower-case hex digits: the SHA-256 of the body>
```

| rule | |
|---|---|
| types | `image/png`, `image/jpeg`, `image/webp` up to 5 MiB; `video/mp4` up to 100 MiB (a reel on `instagram` or `facebook`; 16 MiB on any other venue: [Venue rules](#venue-rules)) |
| type check | muster sniffs the bytes and refuses a body whose type is not the `Content-Type` sent |
| hash | muster hashes the body and refuses it unless it equals `X-Content-SHA256` |
| when | only while the draft awaits its check |
| once | a ref's bytes are fixed once uploaded. The same bytes again answer `200`; different bytes are `409` |

| answer | meaning |
|---|---|
| `201 {"draft_id", "ref", "sha256", "content_type", "size"}` | stored in muster's object store |
| `200 {…}` | these exact bytes were already stored for this ref |
| `400 {"error"}` | `ref` is not one of the draft's, a type or hash rule is broken |
| `403` | the token does not have `draft_checks` |
| `404 {"error"}` | no such outbound draft of this plugin's |
| `409 {"error"}` | the draft is not awaiting its check, or other bytes are already stored for this ref |
| `413 {"error"}` | over the type's cap |
| `503 {"error"}` | this server has no object store ([file attachments](uploads.md) off) |

The bytes go to the [file attachments](uploads.md) bucket under
`uploads/plugin-drafts/<draft id>/<random id>`, so the access key and the
`uploads/` lifecycle rule that page asks for already cover them. A rule that
expires objects sooner than 7 days can remove a draft's media before you
decide it.

Then `POST /plugin/v1/drafts/{id}/check` as for any draft. 🔴 **A
`sendable: true` verdict on an outbound draft is refused (409, `"missing":
[refs]`) until every ref has its bytes**, so you are never asked to approve a
post whose media you cannot see. A `sendable: false` verdict needs no media.

#### A task's images as media (`task-<task id>/<attachment id>`)

A built-in officer can [file a task](officers-builtin.md#when-it-needs-a-person-or-a-shell-officer_task_create)
asking a person for images (a screenshot, a terminal capture). The images
attached to that task may then be the media of its outbound drafts. Such a
medium is **not on the plugin's machine**: muster serves its bytes, and the
plugin uploads them like any other medium.

- **The ref.** `task-<task id>/<attachment id>`, both decimal with no
  leading zeros (`task-812/3051`). muster has already checked it when the
  draft was filed: the file is an image or video (sniffed: `image/png`,
  `image/jpeg`, `image/webp`, `video/mp4`, within the caps above) attached
  to a live task **that officer filed**. Any other ref is yours to resolve,
  as before. A ref whose angle is `task-` and digits is always muster's.
- **Where to read it.** In `GET /plugin/v1/drafts/checks`, that medium's
  entry carries `"path"`, the route to read it from — only while the ref is a
  file muster serves for that draft (an image or video on a live task the
  draft's officer filed); a ref that merely looks like one (an older draft's
  own `task-12/…`, or a file removed since) has no `path`, and you resolve it
  as before. No other medium has one:

  ```json
  {"ref": "task-812/3051", "uploaded": false,
   "path": "/plugin/v1/drafts/19/task-media/812/3051"}
  ```

- **`GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}`**, with the
  draft's own plugin token (`Authorization: Bearer mpl_…`, `draft_checks`).
  Read-only.

  | answer | meaning |
  |---|---|
  | `200` the raw bytes | `Content-Type` is the sniffed type, `X-Content-SHA256` the SHA-256 of the body (64 lower-case hex digits), with `X-Content-Type-Options: nosniff` and `Cache-Control: no-store` |
  | `404 {"error"}` | not an outbound draft of this plugin's, the draft does not name that ref, or the file no longer qualifies (its task was dismissed, the attachment removed, or it is not an image or video on that officer's task) |
  | `409 {"error"}` | the draft is neither pending nor approved |
  | `401` / `403` | a bad token / a token without `draft_checks`, or a team's token |
  | `503 {"error"}` | this server keeps no tasks |

- **Then upload it** at the draft's check with
  [`POST /plugin/v1/drafts/{id}/media?ref=task-812%2F3051`](#post-pluginv1draftsidmedia-upload-one-refs-bytes),
  sending the same bytes with the same `Content-Type` and
  `X-Content-SHA256`. muster hashes, sniffs and checks them against the venue
  as for any medium, and for a task ref refuses (`409`) any bytes whose
  SHA-256 is not the task file's own. The owner approves the draft, body and every medium,
  exactly as before.

#### What you approve

The outbound draft's card on the Drafts tab shows the post as its venue shows
it, the same preview as its step-up card: the venue's logo and name, what the
draft does there ("New post", "Reply", "Direct message to @…"), the exact
body as paragraphs (every hidden or bidi character a visible flag, every
look-alike word highlighted, as for every draft), and every uploaded image
rendered and every video playable (whole, never cropped; on the Asks feed's
compact preview a video is its first frame under a play mark, and a tap opens
the card where it plays). For a reply target, its
[context](#what-a-reply-answers) is quoted above it; without one, the human
reply muster received with that `thread`, escaped and labelled untrusted; and
with neither, a line says the post it answers was not provided. The target, the reason it was drafted
and each medium's ref, type, size and SHA-256 are under **Details**.

🔴 **Approval binds the body and every medium.** The card's **Approve and
send** posts the body's SHA-256 and the ordered list of the media's SHA-256
values it showed you; `plugin_draft_decide` must pass them too
(`body_sha256`, `media_sha256`). muster refuses the approval unless both match
what is stored, records them on the draft, and refuses it outright while any
ref has no bytes. The 12-hour sign-in rule and the push are as for every draft.

#### `POST /plugin/v1/drafts/claim` for an outbound draft

An outbound claim carries `origin` and `approval` (`auto` or `owner`), as
[described with templates](#what-a-plugin-is-told-about-a-drafts-origin).

```json
{"draft_id": 18, "kind": "outbound", "message_external_id": "",
 "body": "…", "body_sha256": "…", "approved_at": "2000-01-02T03:04:05Z",
 "venue": "example.forum", "target": {"kind": "reply", "ref": "t1_abc"},
 "project": "example-launch",
 "media": [{"ref": "launch/hero-1", "sha256": "…", "content_type": "image/webp", "size": 81234}]}
```

`project` is there only when the officer named one ([The draft's
project](#the-drafts-project)). A reply draft's claim is unchanged, plus `"kind": "reply"`. Before handing an
outbound draft out, muster re-checks that its body and media still hash to
what you approved — the body's own hash, and the media hashes recorded at
upload (the bytes in the object store are not re-read: the plugin's own
re-hash below is the check on them); one that does not is **withdrawn**
(rejected, with the detail "the body or media changed after approval") and
never handed out. muster's database already refuses any change to the body
or media after approval, so this is a second check, not the first.

🔴 **The plugin re-hashes its own files before it posts.** Any file whose
SHA-256 is not the claim's: post nothing and report
`{"ok": false, "detail": "media changed since approval"}`.

#### The result

`POST /plugin/v1/drafts/{id}/result` as for any draft, at most once. Report
`external_ref` as the post's id or URL, and, with `ok: true`, the venue's own
id of the post as `post_id` when you have it (optional; it is what
[post metrics](#post-metrics-engagement-snapshots-of-sent-posts) read by). Read the post back before you report
`ok: true`, and never retry a post without first confirming it is absent.

After the result, for an outbound draft filed with an `item_id`:

- From the moment the draft is filed, that item is **waiting** with no holder:
  it waits on the draft. The instance can neither complete nor release it
  (the refusal says why), and no instance can claim it again, so it is never
  finished before the post exists nor drafted twice.
- `ok: true`: muster completes that item (`done`, summary `posted <external_ref>
  (draft <id>)`).
- `ok: false`, a `sendable: false` check, or **your rejection** (Reject or
  Withdraw on the card, or `plugin_draft_decide` with `decision: "reject"`):
  muster queues a new item for the officer, kind `draft.refused`, subject
  `draft:<id>`, payload `{draft_id, item_id, venue, target, media, status,
  by, detail, body, plan}` — `by` is `plugin` or `owner`; `detail` is the plugin's detail,
  or your reason (`"rejected by the owner, no reason given"` when you gave
  none); `body` is the refused draft's exact text; `plan` is `{item_id, kind, payload}`, the item the draft was filed
  for and its payload (`payload_excerpt` and `truncated: true` past 8 KiB; for
  a redraft, the original plan item carried forward); plus `retry_at` when the plugin's refusal [named one](#retry_at-when-a-refused-draft-could-go)
  — so it can write a better one without asking you what it wrote. The
  officer is handed `body` and the plan's payload only inside one fenced
  untrusted block, `refused_draft`; the raw fields are removed from its copy. In the same transaction the item the
  draft was for is finished `no_action`, its summary naming the new item: the
  work continues there.
- **Your rejection of a draft for an item a mirrored session enqueued**
  ([`officer_item_enqueue`](attention.md#officer-items-a-session-enqueues),
  or `muster officer item enqueue` run inside such a session) is that
  session's alone once its line is filed (muster files it first): the
  rejection and your reason are pasted into it, and the officer gets **no**
  `draft.refused` item and no escalation. The item is finished `no_action`
  (*"… The owner's decision was sent to the session that enqueued this item,
  which decides what happens next: there is nothing to redraft. Should muster
  be unable to deliver it, it comes back to this officer as a draft.refused
  item."*), and your reason is in no officer item. When no line was filed for
  that session (its host no longer mirrors here, or the wake could not be
  written), the rejection goes back to the officer as above; when the filed
  line settles *Not delivered*, the officer gets that `draft.refused` item then
  — it is never dropped. A plugin's **check refusal** of such a draft is that
  session's alone in the same way (migration 0183): the session is told the
  plugin refused it, with the plugin's reason fenced as the plugin's words and
  its `retry_at` when it gave one; the officer gets no `draft.refused` item, and
  the item is finished `no_action` saying the refusal went to the session.
  With no line filed, or a line that settles *Not delivered*, the refusal goes
  back to the officer as a `draft.refused` item (its reason and `retry_at` in
  it). A **failed send** of such a draft still goes back to the officer, its
  `draft.refused` item naming the same session.
- `ok: false` with `nothing_sent: true` and `transient: true`, while the
  draft has time left: **none of that yet** — the draft is
  [retried on its own](#retries-approve-once), and the item keeps waiting
  for the retry chain's final outcome.

##### Retries: approve once

You approve an outbound draft **once**. When its plugin reports the send
failed with `nothing_sent: true` and `transient: true` (within its lease),
muster files the draft's next **attempt**: a new draft row with a new id —
the same plugin, venue, target, text, media, officer and item, already
**approved** with the hashes you approved (the bytes are identical, so your
one approval covers it) — that the plugin can claim from `not_before`:

| attempt that failed | next attempt claimable after |
|---|---|
| 1 | 1 minute |
| 2 | 5 minutes |
| 3 | 15 minutes |
| 4 | 30 minutes |
| 5 | 60 minutes |
| 6 | none: it stops retrying on its own |

**At most 6 automatic attempts** (the first and five retries): after the
sixth fails the draft stops retrying on its own, so it never hammers a
venue's security check for days, and you are pushed once, with the plugin's
last word. The draft then goes back to its officer, which redrafts it **unless
you retry it right away**: a manual retry (below) is open only until the
officer picks up its follow-up (usually within a minute or so), and one made
in time starts a fresh budget of 6. Retries also stop at the first draft's expiry (7 days after it was
written): a backoff that would end past it files nothing, and the chain ends
with that failure.

- 🔴 **At most once still holds.** The failed attempt is settled `failed` as
  before and its claim is never cleared; nothing is offered twice. An attempt
  follows **only** a failure whose plugin said nothing was sent — Postgres
  refuses any other (migration 0175's trigger) — and at most one attempt of a
  chain is approved at a time. The claim re-checks the binding of each
  attempt as of any draft.
- **One card.** The Asks page shows a retrying draft as one card, its latest
  attempt: *Retrying on its own · attempt N*, *next try in …*, and *Last try:
  the plugin said: …*. **Stop retrying** on it withdraws that attempt (as
  Withdraw does: it goes back to the officer).
- **Few pushes, never one per attempt:** one when attempt 3 fails and the
  draft keeps retrying (carrying the plugin's last word, e.g. *"X wants a
  security check"*: something you may want to clear), and one when a retrying
  draft stops — it expired unsent, or it used up its 6 automatic attempts.
- **The officer's item settles once**, with the chain's outcome: done when an
  attempt is posted; a single `draft.refused` follow-up (for the last attempt)
  when the chain ends unsent — a permanent failure, an unknown outcome, a
  withdrawal, or its expiry.
- **Retry by hand.** *Retry now* on the card of a draft that failed with
  `nothing_sent: true` and has not expired (or
  [`plugin_draft_retry`](#deciding-a-draft-from-your-own-session)) files the
  next attempt at once. It is refused for an unknown outcome (no
  `nothing_sent`: it may have been posted), a sent, rejected, pending or
  expired draft, and while an attempt is still on its way.
- 🔴 **Never after the officer took it up.** A draft whose retries ended
  went back to its officer (a `draft.refused` follow-up). Once the officer
  has taken that up — claimed or finished the follow-up, or filed a new
  draft for it or for the draft's item (your Re-file included) — the old
  draft is **not** retried: the new draft and the retry would both be
  posted. *Retry now* is then not offered and `can_retry` is `false`. A
  retry made before that finishes the still-open follow-up in the same
  transaction, so the officer is never asked to redraft what the retry
  sends.
- Each attempt's filing is audited `plugin.draft.retry_scheduled` (`retry_of`,
  `after_draft`, `attempt`, `not_before`, `via`: `auto`, `browser` or `mcp
  from <host>/<session>`).

The plugin needs nothing new to take an attempt: it is a draft like any other,
claimed with its own `draft_id`. Never let its own ledger refuse an attempt
because an earlier attempt of the same post failed with nothing sent.
- **Ended by muster itself**, in the same transaction that ends the draft
  (the draft sweep that runs before any draft is read, filed, checked or
  claimed, and the claim):
  - the draft **expires** (not sent within 7 days of being written): a
    `draft.refused` item, `status: "expired"`, `by: "muster"`, and the item
    the draft was for is finished `no_action` naming it;
  - the claim finds its **binding broken** (the body or media no longer what
    you approved) and withdraws it: the same, `status: "rejected"`,
    `by: "muster"`, `detail: "the body or media changed after approval"`;
  - you turn the plugin's **Checks replies off** while the draft awaits its
    check, which refuses it: the same, `status: "rejected"`, `by: "muster"`,
    `detail` saying Checks replies was turned off;
  - 🔴 the draft becomes **unconfirmed** (the plugin collected it and its
    lease lapsed with no result): it **may have been posted**, so muster
    never hands it back to be redrafted, which could post it twice. No
    `draft.refused` item is queued; the item the draft was for is
    **escalated** to you instead, and the escalation's Attention ask says the
    draft may be live and to check the venue. Answering sends the item back
    to the officer with your answer; dismissing leaves it escalated. A
    **late `ok: true`** for that draft (a slow post that did go out) completes
    the item `done` with the post's reference after all, and withdraws the
    escalation's open asks, so you are not left with a stale "may have been
    posted" question. A **late `ok: false`** (it was NOT posted after all)
    settles it like any refusal: a `draft.refused` item with the plugin's
    detail, the item finished `no_action` naming it, and the escalation's
    open asks withdrawn. Neither happens to an escalation that is not that
    draft's own: one you made by hand, one after you sent the item back, or
    one on an item a newer draft was filed for. A
    plugin whose sends run long should [renew its lease](#post-pluginv1draftsidrenew-keep-a-long-sends-claim)
    so the draft never goes unconfirmed in the first place.
- 🔴 **Bounded, never dropped:** at most 3 `draft.refused` items are
  claimable at once per officer, counted and filed in one transaction under
  one lock, so neither a plugin that refuses every draft nor two refusals at
  the same instant can loop the officer past it. Past the bound the
  `draft.refused` item is **still filed, but held**: `blocked: true`, so
  claiming it is refused (`held: true`, saying why) and claim-next skips it.
  The item the draft was for is finished `no_action`, its summary naming the
  held item and saying it is delivered when one of the open ones is finished.
  The officer sweep (every 15 seconds) delivers held items, oldest first, as
  the officer's claimable ones are finished — a hold is a row, so it is
  delivered exactly once, and a restart in between loses nothing. A plugin's
  refusal push says it goes back to the officer once it is under the bound.
- No terminal state of a draft leaves its item waiting. An item is settled
  only while it waits on that draft: one you already finished by hand, one an
  instance holds under a live lease, or one that waits on a newer draft of its
  own (still pending or approved) is left as it is. An item left **claimed**
  by a draft filed before items waited on their drafts (muster 0.218.0) is
  settled the same way once its lease has lapsed.

#### Read-backs: is a post live?

An officer offered `officer_post_draft` is also offered
**`officer_post_readback`**: it asks the plugin bound to it whether a post is
live upstream, and which account the plugin's venue session is signed in to,
so the officer can settle "did draft 42 go out, and on which account?" without
asking you. **A read-back sends nothing**: it files no draft, approves,
retries or re-files nothing, and the plugin must only read.

The officer names what to look for — `draft_id` (one of ITS drafts on that
plugin: muster hands the plugin the draft's exact body, target kind and ref,
the parent a reply answers, any reference it was posted as, and when the draft
was written — the post cannot be older, so search no further back and never
take an older post with the same text for it), `post_ref`, or the exact
`text` — plus `venue`, and optionally `parent_ref` (a reply's thread),
`account` (the handle it expects; a leading `@` is dropped) and `project`.
At most 20 a day and 5 unanswered per officer. The plugin must be a live
plugin of the officer's owner bound to that officer; another owner's plugin,
or one of the owner's that is not bound to it, is refused.

##### `POST /plugin/v1/readbacks/claim`

`{"limit": 1-5}` (out-of-range values are clamped) answers at once,
`200 {"readbacks": [...]}`, empty when none is waiting. Each is leased to your
plugin for 15 minutes; one you do not answer in time is handed out again, with
`attempts` one higher:

```json
{"readback_id": 7, "venue": "example.social", "account": "example", "project": null,
 "post_ref": null, "text": null, "parent_ref": null,
 "draft": {"draft_id": 42, "body": "…", "target_kind": "reply", "target_ref": "123",
           "parent_ref": "123", "external_ref": null, "created_at": "…"},
 "attempts": 1, "lease_until": "…"}
```

Only your plugin's read-backs are handed to you. A plugin that does not know
the route keeps working: nothing else waits on it.

##### `POST /plugin/v1/readbacks/{id}/answer`

`{"status": "found"|"absent"|"unknown", "post_ref", "url", "account_seen", "detail"}`:

| field | rule |
|---|---|
| `status` | `found`: the post is live; `absent`: you read every place you check (for a post, at least two: absence in one read proves nothing) and it is not there; `unknown`: you could not tell |
| `post_ref`, `url` | only with `found`: the post's id (1-200 bytes, no spaces) and its absolute `http(s)` URL |
| `account_seen` | the handle your venue session is signed in to, when you could read it |
| `detail` | what you read, at most 1000 bytes; the officer reads it as data |

`200 {"readback_id", "status", "item_id"}`: the answer is now ONE item of kind
`plugin.readback` in the officer's queue (subject `readback:<id>`), carrying
the request as filed, the answer, and `account_matches` when both an expected
and a seen account are known. The first answer wins: a repeat answers the
stored one. `404` a read-back that is not your plugin's; `400` a bad field;
`409` one you have not claimed, or the officer is no longer defined for its
owner (nothing recorded).

Muster answers a read-back `unknown` itself (`answered_by: "muster"`), on a
timer, so the officer always hears back: once it was handed out 3 times with
no answer, or once 6 hours passed with no claim from your plugin — counted from
the later of its filing and your plugin's last claim. A claim never gives one
up for time: your plugin is handed every open read-back the timer has not
already answered. Never while your lease on it is live.

#### Post metrics: engagement snapshots of sent posts

A plugin with the [`post_metrics`](#capabilities) capability reads the
**engagement counters** of the posts it sent, at times muster chooses. Muster
owns the schedule and the coverage; the plugin only reads. Nothing here posts.

**The post id.** A plugin reports the venue's own id of a post it sent in
its [result](#the-result) as `post_id`, beside `external_ref` (unchanged, often
a URL for a person): `{"ok": true, "external_ref": "…", "post_id": "…"}`.
It is optional, comes with `ok: true` only, and is an id (1-200 letters,
digits, `_`, `.`, `:` and `-`; no URL). It is what the plugin later reads the
post's counters by.

**The schedule.** For every outbound draft of the plugin with target kind
`post` that the plugin reported `sent` **with a `post_id`**, muster files three
reads, due at the draft's send time (`finished_at`) plus `24h`, `72h` and
`7d`. A post sent **without** a `post_id` is never read: every post sent
before the plugin started reporting one, and any post it reports none for
(a story, whose metrics a venue serves only while it is up, is not read).

Reads are filed on the attention timer and on every claim. Only a read whose
due time is still ahead is filed: a post read from its send gets all three,
while a post that became readable later (the capability turned on after it
went out) gets only the offsets still to come. A read already past due is
never filed, so it can never count as late or missing for that reason. Replies, DMs, follows and likes
are never read. Each read is one row of `plugin_post_metrics` (migration
`0248`), unique per draft and offset, in one of five states:

| state | meaning |
|---|---|
| `pending` | filed; not yet due, or due and not yet claimed |
| `claimed` | handed to the plugin, under a 15-minute lease |
| `answered` | the plugin read it: `counters`, `observed_at` (when it read them) and `source` |
| `unavailable` | the plugin could not read it: no such post on the venue, no metrics for it, or a venue it cannot measure. `detail` says why. **No counters** |
| `missing` | nobody answered within 24 hours of its due time (muster settles it on the timer, never while a lease is live). **No counters** |

**Null is not zero.** `counters` is a closed set, stored whole: `likes`,
`comments`, `shares`, `saves`, `reach`, `views`, `interactions`, `replies`.
Each is a non-negative integer, or `null` when the venue did not report it.
A plugin sends `0` only when the venue said `0`. Only an `answered` row has
counters, and the database refuses counters on any other state, so an
unavailable or missing read can never be summed as a zero.

##### `POST /plugin/v1/post-metrics/claim`

`{"limit": 1-20}` (clamped) answers at once, `200 {"reads": [...]}`, earliest
due first, empty when none is due. A read is handed out from its due time
until 24 hours after it; each is leased to your plugin for 15 minutes, and one
you do not answer in time is handed out again with `attempts` one higher:

```json
{"read_id": 31, "draft_id": 42, "venue": "instagram", "post_id": "17900000000000001",
 "post_ref": "https://social.example/p/ABCdef123/", "offset": "24h",
 "sent_at": "…", "due_at": "…", "attempts": 1, "lease_until": "…"}
```

`post_id` is the id your plugin reported on send: read by it. `post_ref` is
the draft's `external_ref`, as reported, for a person.
A token without `post_metrics` is `403` on both routes.

##### `POST /plugin/v1/post-metrics/{id}/answer`

`{"status": "measured"|"unavailable", "observed_at"?, "counters"?, "source"?, "detail"?}`:

| field | rule |
|---|---|
| `status` | `measured`: you read the counters; `unavailable`: you could not (say why in `detail`). For a transient failure (a rate limit, a timeout) do not answer: let the lease lapse and the read is handed out again |
| `counters` | with `measured` only, and at least one number: any of the keys above, each a non-negative integer or `null`. An unknown key, a negative, a fraction or a string is `400`. With `unavailable`, any counter (a `0` included) is `400` |
| `observed_at` | with `measured`: when you read the counters (RFC 3339), within the last 20 minutes; default the time of the answer |
| `source` | how you read them, a short lower-case word (`graph_insights`) |
| `detail` | at most 1000 bytes; the officer reads it as data |

`200 {"read_id", "state"}`. The first answer wins: a repeat answers the stored
state. `404` a read that is not your plugin's; `400` a bad field; `409` one you
have not claimed, or one muster already settled `missing`.

##### The officer's read: `officer_post_metrics`

An officer offered `officer_post_draft` is also offered
**`officer_post_metrics`** `{since?, venue?, draft_id?}`: the reads of its own
drafts, newest post first (at most 200; `since` defaults to 30 days back),
each with its state, offset, due and observed times, counters and source, and
`content_entry_id` when the draft came from a [content set](#approved-content-sets).
It is read-only and sends nothing. Counters are cumulative at `observed_at`,
so compare posts at the same offset.

##### The owner's read: `GET /api/post-metrics`

You read the same rows for **every** officer of yours with `GET
/api/post-metrics`, on [`GET /api/content-sets`](#approved-content-sets)' door:
your own personal API token (`mst_…`, full access or scope `content-sets`), or
the shared hook token on the machine port (which acts as user 1). It answers
only **your own** reads; no parameter names another owner. A server whose
plugin store has no post metrics answers `503`. Every query parameter is
optional and they combine:

| parameter | meaning |
|---|---|
| `since` | only posts sent at or after it: RFC 3339 (`2026-01-01T00:00:00Z`) or a date (`2026-01-01`, midnight UTC). Default 30 days back |
| `until` | only posts sent **before** it (exclusive), in `since`'s formats. Default none |
| `venue` | only posts on this venue (`instagram`) |
| `draft_id` | only this draft's reads |
| `officer` | only this officer's drafts (`marketing:example`) |

`200 {"rows": [...], "truncated": false}`, newest post first and each post's
reads in due order, at most 200. **`truncated` is `true` when the cap cut
reads**: the page then holds only whole posts (it may be a little under 200),
and the next page is the same query with `until` set to the last row's
`sent_at`; repeat until `truncated` is `false`. A row is the officer's row plus
`officer`; `detail` is there only when the read has one:

```json
{"read_id": 31, "plugin": "example-social", "draft_id": 42, "content_entry_id": null,
 "officer": "marketing:example", "venue": "instagram", "post_id": "17900000000000001",
 "post_ref": "https://social.example/p/ABCdef123/", "offset": "24h",
 "sent_at": "…", "due_at": "…", "state": "answered", "attempts": 1, "observed_at": "…",
 "counters": {"likes": 3, "comments": null, "shares": null, "saves": null,
              "reach": 167, "views": null, "interactions": null, "replies": null},
 "source": "graph_insights"}
```

As everywhere here, `counters` is `null` on a `pending`, `claimed`,
`unavailable` or `missing` read, and a `null` counter is "not reported" — never
`0`. A bad `since`, `until`, `draft_id` or `venue` is `400`; no credential is `401`.

##### Acceptance: coverage of the 7-day read

The measurement is good enough to experiment on when, over 14 consecutive
days of due dates, **at least 90% of the plugin's sent feed posts have a `7d`
read answered within 12 hours of its due time, and some reads report a
non-zero `likes` or `reach`** (the positive control: a reader that returns
nothing but zeros is not measuring). The denominator is the **sent drafts**,
not the reads, so a post that was never scheduled or never read counts
against coverage — including a post sent without a `post_id`, which is
never read. Start the window no earlier than 7 days after both the capability
was turned on and the plugin started reporting `post_id`.

Run it as the database owner, with your plugin's name and the window's end:

```sql
-- post-metrics acceptance: one row
WITH params AS (SELECT 'your-plugin'::text AS plugin, now() AS window_end),
sent AS (
    SELECT d.id
      FROM plugin_reply_drafts d JOIN plugins p ON p.id = d.plugin_id, params
     WHERE p.name = params.plugin AND p.revoked_at IS NULL
       AND d.status = 'sent' AND d.target_kind = 'post'
       AND d.venue IN ('instagram', 'facebook')
       AND d.finished_at + interval '7 days' >  params.window_end - interval '14 days'
       AND d.finished_at + interval '7 days' <= params.window_end),
seven AS (
    SELECT s.id, m.state, m.observed_at, m.due_at
      FROM sent s LEFT JOIN plugin_post_metrics m ON m.draft_id = s.id AND m.offset_label = '7d'),
tally AS (
    SELECT count(*) AS sent_posts,
           count(*) FILTER (WHERE state = 'answered'
                              AND abs(extract(epoch FROM observed_at - due_at)) <= 12 * 3600) AS on_time_7d,
           count(*) FILTER (WHERE state = 'answered') AS answered_7d,
           count(*) FILTER (WHERE state = 'unavailable') AS unavailable_7d,
           count(*) FILTER (WHERE state = 'missing') AS missing_7d,
           count(*) FILTER (WHERE state IS NULL) AS never_scheduled,
           (SELECT count(*) FROM plugin_post_metrics m JOIN sent s ON s.id = m.draft_id
             WHERE m.state = 'answered'
               AND (coalesce((m.counters ->> 'likes')::bigint, 0) > 0
                    OR coalesce((m.counters ->> 'reach')::bigint, 0) > 0)) AS nonzero_reads
      FROM seven)
SELECT tally.*,
       round(100.0 * on_time_7d / nullif(sent_posts, 0), 1) AS coverage_pct,
       (sent_posts > 0 AND on_time_7d * 10 >= sent_posts * 9 AND nonzero_reads > 0) AS pass
  FROM tally;
```

`pass` is the verdict; `missing_7d`, `unavailable_7d` and `never_scheduled`
say where the gap is.

#### Outreach drafts: dm, follow, like

An outbound draft that reaches a **person** — a DM, a follow, a like, or a
reply to one of their recorded [engagements](#engagement-kind-engagement) — is
**outreach**. `officer_post_draft` takes three more arguments for it:

| argument | for | rule |
|---|---|---|
| `target` | | `{"kind": "dm", "handle"}`, `{"kind": "follow", "handle"}` or `{"kind": "like", "ref"}` |
| `body` | post, reply, dm (required); follow, like (refused) | a follow or a like is no text |
| `because_ref` | dm, follow, like (required); reply (optional) | the ref of the person's recorded engagement that motivates it. **Send an X id as a JSON string** (`"because_ref": "2122495152350453825"`; so is `target.ref`). A JSON number is taken as its digits only when it is whole, non-negative and at most 2^53-1 (9007199254740991): a larger one is refused, because a client that parses JSON numbers as doubles (JavaScript does) has already rounded it (`2122495152350453825` arrives as `2122495152350453800`, which is someone else's id); a fraction, a sign or an exponent is refused too |
| `contact` | like, reply (optional) | the person's handle, when the target is not one of their recorded engagements |
| `reason` | follow, like (required); others (optional) | the officer's one line (at most 200 characters), shown on the outreach batch |

The person is a dm's or a follow's `handle`; a like's or a reply's target when
it is one of a person's own recorded words (a reply, quote, mention, nested
reply or DM — never the owner's post a like or a repost names); else
`contact`. A reply that reaches no recorded person is an ordinary reply.

🔴 **Refused at the filing, in its transaction, under the person's row lock**
— nothing is filed, and the answer is `{"error", "refused": <code>}`:

| code | refused when |
|---|---|
| `do_not_contact`, `bot`, `hostile` | the person is on the do-not-contact list, or marked a bot or hostile |
| `because_ref_required` / an invalid filing | a dm, a follow or a like names no `because_ref` |
| `no_qualifying_engagement` | `because_ref` is not a recorded engagement **of that person**, or one that cannot motivate it: never a like (a person whose only engagement is a like is never contacted), and a DM answers something they said (a reply, quote, mention, nested reply or DM); a follow may answer their follow (a follow-back) |
| `unknown_person` | muster has recorded no engagement from that handle |
| `person_unresolved`, `person_mismatch` | a like names nobody, or its target is another person's (or two people's) engagement |
| `outreach_outstanding` | another outreach to them is still pending, approved or in flight |
| `twice_without_engagement` | they were reached before (a sent outreach, or an unconfirmed one: it may have been sent) and have not engaged since in a way that qualifies for this kind |
| `cooldown` | inside the per-person cooldown since that last outreach (the type's policy `{"outreach": {"cooldown_days": n}}`, a whole number 0–365, default 7), and the outreach does not answer an engagement **newer** than it — so a conversation they continue can be answered, and nothing else is sent |

**Approved on its exact text**, as a post is: a DM through its card or
`plugin_draft_decide` with its `body_sha256`. **A follow or a like has no
text** and is approved only in its day's [outreach batch](#the-outreach-batch);
an individual approval of one is refused (409); rejecting it alone is
allowed, and finishes its item quietly, as an unticked batch entry. Its plugin's [check](#check-a-reply-before-it-can-be-approved) is
where per-venue daily caps are refused.

🔴 **The person is re-checked at the approval and at the claim.** A pending
outreach to a person who has since said stop, blocked the owner, been marked,
or been erased cannot be approved; an approved one is **withdrawn at the
claim** (rejected, `detail` naming why; the item it was filed for is finished
without a `draft.refused` item: there is nothing to redraft) and never handed
out.

The claim names the person and the engagement:

```json
{"draft_id": 19, "kind": "outbound", "body": "", "body_sha256": "<the SHA-256 of the empty string>",
 "venue": "example.social", "target": {"kind": "follow", "ref": "", "handle": "someone"},
 "because_ref": "c_123", "media": []}
```

Verify the target on the page (the handle) before acting, act once, read the
state back (following, liked, the DM in the conversation) and report
`{"ok": true, "external_ref"}`: muster records the outreach on the person
(`follow_out`, `like_out`, `dm_out`, `reply_out`) in the result's
transaction, so the guards see it at once.

#### The outreach batch

An officer's follows and likes of one UTC day are **one batch**, id
`<owner>:<officer>@<YYYY-MM-DD>` (the officer's owner — you, or a team — so a person's and a team's officer of one id are two batches): one card on the Drafts tab, one Attention item
and one notification (each new entry replaces the batch's last notification),
never one each. Each entry shows the person, the venue, the action, the
engagement of theirs that motivated it (untrusted, escaped), their profile as
the officer's record of them holds it (display name, bio and profile address —
what their plugin reported, labelled untrusted; the address is text, never a
link) and the officer's reason, with a checkbox; entries still awaiting their
plugin's check are counted, not listed, and are not part of the decision. The
same card is in the officer's own page's
[Needs you](officers-builtin.md#an-officers-page), deciding through the same
route.

🔴 **The decision binds the exact set.** **Approve ticked, reject the rest**
posts the ticked draft ids and the batch's `batch_sha256` (the SHA-256 of every
listed entry's id); muster, in one transaction under every entry's row lock,
refuses it unless the batch's decidable entries are exactly that set (an entry
that joined, expired or was decided since: 409, look again), refuses a ticked
id that is not one of them (400) and a ticked person who may no longer be
contacted (409, nothing decided). A team officer's batch is decided by the
team's managers only, never by the team itself, and nobody approves an entry
they caused (403), as for every team draft. Then exactly the ticked entries are approved
and **every other entry is rejected, reason `not selected`**: its item is
finished `no_action` saying so, with no `draft.refused` item. The 12-hour
sign-in rule is as for every approval.

From the owner's mirrored sessions:

| tool | arguments | |
|---|---|---|
| `plugin_outbound_batch_get` | `{batch_id?}` | the open batches (or one): entries `{draft_id, plugin, venue, action, person, target_ref, because_ref, engagement, reason, created_at, blocked?}`, `waiting`, `batch_sha256`. Read-only |
| `plugin_outbound_batch_decide` | `{batch_id, batch_sha256, approve_ids}` | the same decision as the card (`approve_ids: []` rejects them all); on a machine that runs a host officer it is a step-up [confirmation card](officers-builtin.md#-before-you-declare-one-on-a-real-deployment) |

#### Approved content sets

An owner who has already written a calendar of posts approves it **once**,
as a **content set**, and the officer bound to the set's plugin posts each
entry on its day with no click per post. The rules live in
`internal/plugins/content_sets.go`; the schema is migration 0199.

A set belongs to one plugin (bound to an officer, with draft checks) and that
officer. It has a title, an expiry (at most **180 days**), a **veto window**
(`veto_hours`, default **72**) and a **daily cap** (`max_per_day_per_venue`,
default **1**). Each entry has a `key` (unique in the set), a `venue`, a
`target_kind` (`post` only), the exact `body`, the day it may go out
(`post_on`, `YYYY-MM-DD`, in its IANA time zone `tz`), and its media: their
SHA-256s, or nothing for **media later**. A key is 1-64 lower-case letters,
digits, `.`, `_` and `-`, starting with a letter or digit (so no `/`). A body is screened and held to its
venue's rules (above) when the set is created, so an entry that could never
be filed is refused then, naming its key.

1. **Create it**: `POST /api/plugins/{plugin}/content-sets` with **your own
   personal API token** (`mst_…`): a full one, or one of scope
   **`content-sets`** ([auth.md](auth.md)), which reaches only this, the media
   binding below, `GET /api/content-sets` and [`GET /api/post-metrics`](#the-owners-read-get-apipost-metrics) — what a scheduled job should
   hold. Or `muster content-set put <plugin> --file
   set.json` with `MUSTER_TOKEN` set to it. It is **pending**. Every other
   credential is refused 403: the shared hook token (any process holding it,
   the chief or a host officer included, acts as user 1), an agent's or an
   officer's token. A personal token carries no team scope, so it creates and
   binds its owner's own sets only. A set with any entry whose media are bound
   later takes `veto_hours` of at least **24**. **The answer
   carries the set's `set_sha256` and each entry's `body_sha256`**, of the
   body as stored (screened and normalised): a client reads them back and
   checks the echoed entries rather than computing a hash of its own.
2. **Decide it**: the content-set card on the Asks page (Approve all or
   Reject, under the 12-hour sign-in rule), or `plugin_content_set_decide`
   relaying the owner's decision from one of their mirrored sessions. The
   decision names the set's `set_sha256` (below): a set that changed since it
   was shown (an entry's media were bound) is refused. On a team, a team never
   approves its own set and whoever requested it does not approve it: another
   manager does (refused in internal/api first, and by the `content_set_guard`
   trigger).
3. **Bind media**: `POST /api/content-entries/{id}/media`, or
   `muster content-set media <entry> <file>...`: the **owner's alone**, with
   their own personal token as above (no plugin, hook token or agent binds
   an entry's media), multipart, one `media` part per file in order. muster sniffs and hashes the bytes and keeps
   them under `plugin-content/` (outside the expiring `uploads/` prefix; no
   lifecycle rule may name it) for the owner's thumbnails and the plugin's
   read on the entry's day, and deletes them once no post can need them
   ([uploads.md](uploads.md#content-set-media)). **Each binding starts the
   entry's veto window again** and is audited with who bound it. While an
   approved set has entries in their veto window, it is an **Attention item**
   (and a push, under the attention toggle) naming those entries, when each
   window ends, and where to veto; a new binding or a re-binding is a new item
   and pushes again (at most 3 pushes per set in 10 minutes; past that, one
   more push when the 10 minutes end names every entry then in its window).
   Tapping the push opens the review on the Asks page. An entry
   whose set named its hashes takes exactly those bytes.
4. **Post it**: `officer_content_due` lists the officer's entries whose day
   has come, each with its state (`due`, `waiting_for_media`, `in_veto`),
   its `set_id` and `set_title` (the title of the content set it belongs to,
   so an officer can apply a rule its owner keyed on the set), the draft
   already filed for it, and its bound media in order (a
   carousel's, the cover first): each medium's `ref` (`<entry key>/<n>`,
   1-based), its `sha256`, its `content_type` and the `path` its bytes are
   read from. Each entry also carries `set_day_left`: how many more entries
   of its set on its venue muster would still approve with no click today —
   the set's `max_per_day_per_venue` less the entries of that set on that
   venue already consumed on today's date **in the entry's `tz`** (the very
   count the daily cap in step 5 is checked against), never below 0. An
   approved entry drops out of the listing, so this is how an officer on a
   second pass the same day sees that a first pass spent the set's cap:
   **skip an entry whose `set_day_left` is 0** (a draft filed for it would
   only wait for the owner) and file it on a later day. The officer files an ordinary `officer_post_draft` with the
   entry's exact body, those refs as `media` in that order, and
   `content_entry`. At its check, the plugin reads each medium from
   `GET /plugin/v1/content-entries/{id}/media/{n}` (n 1-based) and uploads the
   bytes as for any outbound draft. That route is **read-only** (it never
   binds or replaces anything) and serves **only the set's own plugin token**
   (`draft_checks`): another plugin is answered 404, any other credential
   never reaches it, and an entry of a set that is not approved or has
   expired, a vetoed entry or one whose media are not bound is 409 saying
   why. The bytes come with their `Content-Type` and `X-Content-SHA256`.
   The plugin knows a draft is an entry's from its check listing
   (`GET /plugin/v1/drafts/checks`) and its claim: both carry
   `"content_entry": {"id", "key"}` (for a retry, its chain root's entry),
   and no such key for any other draft.
5. **At the plugin's sendable check** — the first moment the bytes exist —
   muster approves the draft with no click **only if every rule holds**:
   - the set is approved (not pending, rejected or suspended) and not
     expired;
   - the draft's officer, plugin, venue, kind and body hash are the entry's;
   - the draft names no project: an entry names none, so a draft naming one
     is the owner's to approve (see the project rule above);
   - today, in the entry's zone, is on or after `post_on`;
   - its media are bound, the veto window since the binding has passed, and it
     is not vetoed;
   - the uploaded bytes hash, in order, to the entry's media;
   - the entry is not consumed;
   - the set's daily cap on the venue is not reached (a day is counted in the
     entry's own zone).

   The set's row is locked, the entry consumed (`consumed_draft_id`, UNIQUE,
   set once) and the draft approved in the same transaction, so two drafts of
   one entry are never both approved. The audit row is `plugin.draft.approved`
   with `decided_via: content_set <id> entry <key>`. **If any rule fails, the
   draft is an ordinary pending draft**: nothing is approved and the owner
   decides it as usual. A naming that is not an entry of a set of this plugin
   and officer is refused at the filing.

An entry's state on the officer's page follows its draft: approved and not
sent yet, posted, or — the latest attempt of its retry chain having ended
unsent — failed, withdrawn, expired, or unconfirmed (it may have been posted).

The approved draft is claimed, re-checked and sent like any other, and a
failed send retries through the existing [retry chain](#retries-approve-once)
under the same approval. A sent result records the post's reference on the
entry. A consumed entry stays consumed: if its draft is withdrawn or finally
fails, it is not offered again (make a new set).

**Stop switches**, the owner's alone (an officer is refused): **veto** one
entry (`plugin_content_entry_veto`, or Veto on the Asks page's review card):
it is never posted. **Suspend** the set (`plugin_content_set_suspend`, or
Suspend on the officer's page): it approves nothing more; suspending is final.
It does not withdraw a draft already approved for an entry, nor stop its
retries: reject or withdraw that draft on the Asks page.
A set has no "closed" status: its expiry ends it.
Pausing the officer stops it filing at all.

**The binding.** `set_sha256` is the SHA-256 of these lines joined by `\n`:
`muster content set v1`, `officer <officer>`, `plugin <plugin id>`,
`expires <expiry, RFC 3339 UTC to the second>`, `veto_hours <n>`,
`max_per_day_per_venue <n>`, then one line per entry in key order, its fields
joined by a tab: `key`, `venue`, `kind`, `body_sha256`, `post_on`, `tz`, and
the media SHA-256s joined by `,` (or `later`). A set's terms and an entry's
post never change after it is created (the `content_set_guard` and
`content_entry_guard` triggers); only an entry's media binding, its veto, its
consumption and its post's reference move.

From the owner's mirrored sessions:

| tool | arguments | |
|---|---|---|
| `plugin_content_sets_get` | `{set_id?, status?}` | the sets with their entries, each entry's state and veto window, and `set_sha256` (a set a policy approved names `policy_id` and `author_officer`), and your [auto-approval policies](#auto-approval-policies). Read-only |
| `plugin_content_set_decide` | `{set_id, set_sha256, decision, reason?}` | the same decision as the card; on a machine that runs a host officer it is a step-up [confirmation card](officers-builtin.md#-before-you-declare-one-on-a-real-deployment) |
| `plugin_content_entry_veto` | `{id, reason?}` | veto one entry (not on a team host; no confirmation card: it only stops a post) |
| `plugin_content_set_suspend` | `{set_id}` | suspend an approved set (as above) |

#### Auto-approval policies

A policy lets **one authoring officer's** content sets, for one plugin and its
posting officer, be approved with **no tap from the owner**, within terms the
owner set: so an officer that writes posts can try formats and iterate on what
performs. It is off until the owner enables it, and only posts are covered (a
set with DM templates always waits for the owner).

**Who can file a set a policy approves.** Only an agent working a task the
authoring officer handed off: the officer files the task
(`officer_task_create`), hands it off (`officer_task_handoff`), the owner
approves starting the agent (or the policy's auto-start does, below), and that
agent files the set with **its own token** — a pod agent's, or a trusted host's
launch token, below — through the agent door (`muster agent content-set put <plugin> --file
set.json`, `POST /agent/content-sets/{plugin}`). muster attributes the set to
the officer from its own records, never from the request: the agent row is
bound to the task, the task was handed off by that officer
(`officer_task_handoffs`, which `officer_task_handoff` writes only for a task
that officer filed), and the agent is not the chief, a host officer's or host
chief's row, a team's agent, or one of that officer's own instances. The chain
is read again inside the filing's transaction. So:

- another agent (its task was not handed off by that officer), the officer
  itself (its instances' rows are bound to no task, and are refused by name
  besides), and the owner's own token (`content-set put`: no chain) never get
  a set auto-approved — the owner's token still files a pending set as ever;
- an agent with no chain, or whose officer no policy names for that plugin and
  posting officer, is refused (403) and nothing is stored.

**A trusted host** (optional, ONE per policy: `--trust-host <host>`). A
host hand-off (`host/<host>/claude`) runs no pod and has no per-agent token.
So when muster itself launches a host dispatch for an officer's hand-off, and
an enabled policy trusts that host for that officer, muster mints a
**launch token** bound to that `host_dispatches` row. It sends the token only
in that spawn request, and the host hands it into the launched session's
environment as `MUSTER_AGENT_TOKEN`: a 0600 file the wrapper reads and
deletes, never an argv word, never logged. `muster agent content-set` sends it.
The agent door resolves the token back to its row, then to the row's task and
the task's hand-off: muster's own records, never a session id a caller names.
The token works only while the dispatch is live and its task is open (a
closed task's token is refused, 401). A session muster did not launch for
such a hand-off gets no token. A set filed from a host that the policy does
not trust is left pending.

⚠ **The risk the owner accepts by naming the host**, shown on the Enable page:
any process of the owner's user on that host can read the launched session's
environment, so any process on that host could file a set the policy approves
while the session runs. Name a host only if you trust everything that runs
there as your user. A host's muster-mirror must be new enough to hand the token
in: an older one ignores it, and that host's sets then wait for the owner.

**Auto-start** (optional, with a trusted host: `--auto-start-repo owner/name
--max-starts-per-week N`). The authoring officer's `officer_task_handoff` to
`host/<trusted host>/claude` in that repository **starts with no "Approve and
start" tap**: at most N in any 7 days, counted per policy under its row lock.
The start is `agent_dispatch`'s own, so every cap and lane of a start still
applies, and muster re-reads the claim and the policy at the start itself.
An auto-start sends **no push**: officer pushes are for decisions only, and a
start the owner's policy made leaves nothing to decide. It files no card
either. It is recorded in the audit (the claim, the hand-off, and the start's
reservation naming the policy), and the policies page is where Disable is.
Disabling the policy, or another officer's, repository's
or host's hand-off, files the owner's card as ever. A start that does not
happen gives its claim back.

**The terms** (`ContentPolicyRefusal`, checked in this order): the policy is
enabled and unexpired; the set's plugin, posting officer and authoring officer
are the policy's; the set is pending and has no templates; it has 1 to
`max_entries_per_set` entries; every entry's venue is one of `venues` and
names its media's SHA-256s (no "media later"); its `veto_hours` is at least the
policy's `min_veto_hours` (at least 2); it expires no later than the policy;
and the policy approved fewer than `max_sets_per_day` sets in the last 24 hours
and fewer than `max_sets_per_week` in the last 7 days. A set that fails any
term is **stored pending**, and the answer's `pending_because` says which: the
owner decides it as any set. A qualifying set is approved in the same
transaction, recorded with `policy_id` and `decided_via` `content policy <id>`,
and audited (`plugin.content_set.auto_approved`, or
`plugin.content_set.policy_declined` with the reason).

After that, nothing differs from a set the owner approved: each entry waits for
its media binding and its veto window, the daily cap per venue holds, and the
officer files each post on its day. The authoring agent binds the media of an
entry of a set **it** filed, and only one that named its hashes
(`muster agent content-set media <entry-id> <file>...`,
`POST /agent/content-entries/{id}/media`), so it binds exactly the bytes the
set's binding covers.

**The owner is told**, with no decision to make: one push per auto-approved
set (its posts, its author, the policy), opening the posting officer's Content
tab, and the usual review push when media are bound. The stop switches all
still work: veto an entry, suspend the set, pause the officer — and **disable
the policy**, which stops every new auto-approval at once (a set it already
approved stays approved until suspended).

**Proposing, enabling, disabling.**

```sh
muster content-set policy put <plugin> --posting-officer social:main \
    --author-officer content:main --venue instagram --venue facebook \
    --max-entries 5 --max-per-day 1 --max-per-week 5 --veto-hours 24 --days 30 \
    [--trust-host build-box [--auto-start-repo owner/name --max-starts-per-week 5]]
muster content-set policy ls
muster content-set policy disable <id>
```

`policy put` (`POST /api/plugins/{plugin}/content-policies`, your own
personal token) stores the policy **proposed**: it approves nothing. New terms
for an existing policy put it back to proposed. **Enable it in your browser**
on `/plugins/content-policies` (its answer's `enable_at`): Enable needs a
recent sign-in, as approving a set does, and names the terms you were shown
(`policy_sha256`); terms that changed since are refused. No token and no MCP
tool enables a policy. Disable is there too, and `policy disable`
(`POST /api/content-policies/{id}/disable`). `GET /api/content-policies` and
`plugin_content_sets_get` read them. A policy is a person's: a team has none.

#### Approved message templates

A content set may also carry **opening DM templates** (beside its entries,
or instead of them): DMs the owner writes once, with a few slots the
officer fills, so the officer can open a conversation with a person who
engaged — a scripted opening of up to **3 steps**, each sent only after the
person answered the one before — with no click per message. Everything past
the set's steps is an ordinary DM draft, approved on its exact text, or a
hand-over to the owner. The rules live in
`internal/plugins/content_templates.go`; the schema is migration 0214.

**Creating one.** In the same `POST /api/plugins/{plugin}/content-sets` (or
`muster content-set put`), a `templates` list; `entries` may then be left
out:

```json
{"officer": "inbox:example", "title": "Openers", "max_per_day_per_venue": 5,
 "templates": [{"key": "opener", "venue": "example.social", "target_kind": "dm",
   "body": "Hi {{name}}, thanks for asking about {{topic}}. Happy to help.",
   "slots": {"name": {"max_len": 20}, "topic": {"one_of": ["sleep", "focus"]}}}]}
```

- A template's `step` is 1 (the default: the first DM), 2 or 3; any other
  is refused. A set may hold several templates of one step (alternative
  wordings); the steps are counted per set.
- A template's `target_kind` is `dm`; its body is 1-4096 bytes, screened and
  held to its venue's rules like an entry's (its widest rendering: every
  free-text slot at its `max_len`, every `one_of` slot at its longest value).
- A placeholder is `{{name}}`: 1-32 lower-case letters, digits and `_`,
  starting with a letter. Every placeholder must be a declared slot and every
  slot must be used; any other `{{` or `}}` is refused. At most 8 slots, 50
  templates a set, and a template key may not repeat an entry's.
- A slot is **either** `{"max_len": 1-60}` — free text the officer chooses —
  **or** `{"one_of": [...]}` — 1-20 values the owner wrote (each 1-120
  characters, no line break, no `{{`/`}}`).
- 🔴 **A free-text value is narrow on purpose**: it is the one part of an
  automatically approved DM the owner did not write. Letters (any script),
  digits, combining marks, single spaces and `' ’ . , - & ! ?` only; no line
  break, `@`, `#`, `:`, `/`, `<`, `{` or other symbol, and no dotted word
  (`example.com`). So a value cannot carry a link, a handle, a hashtag,
  markup or another placeholder. A `one_of` value must be exactly one of the
  owner's.

**The binding.** A set with templates adds, after its entry lines, the line
`templates` and one line per template in key order: `key`, `venue`, `kind`,
`step`, `body_sha256` and `slots_sha256` (the SHA-256 of the slots' JSON, keys
sorted), joined by a tab. A set with no templates has exactly the binding it
had before templates existed. The set is approved, rejected, suspended and
expires as one: the content-set card shows every template's whole body and
every slot's rule, and **Approve all** approves them with the entries.

**Sending one.** `officer_content_due` lists the officer's templates in its
owner's approved, unexpired sets (`templates`: the `template` id, its set,
plugin, venue, body with its placeholders, and slots). The officer files:

```json
{"plugin": "example-relay", "venue": "example.social",
 "target": {"kind": "dm", "handle": "ada"}, "because_ref": "c_123",
 "template": {"id": 31, "vars": {"name": "Ada", "topic": "sleep"}}}
```

with **no body**: muster renders it (a `body` beside `template` is refused).
`vars` must name exactly the template's slots, each value passing its slot's
rule, or the filing is refused naming the slot; so is a template of another
plugin or officer, or of another venue, and a rendering that muster's screen
would change. It is then an ordinary **outreach DM**: every guard above
(do-not-contact, bot, hostile, `because_ref`, outstanding, twice without
engagement, cooldown) refuses it at the filing exactly as for any DM.

**At the plugin's sendable check** muster approves it with no click **only
if every rule holds** (else it is an ordinary pending DM, approved on its
exact text):

- the set is approved (not pending, rejected or suspended) and not expired,
  and the template itself is not suspended;
- the draft was filed from this template, by the set's officer, through the
  set's plugin, on the template's venue, as a DM, naming no project;
- its body is exactly the template rendered with the values it was filed
  with, and each value still passes its slot's rule;
- this set never approved a DM of this step to this person before (whatever
  became of it): **each step goes to a person at most once**;
- 🔴 **the step fits the conversation**. A person's DMs are counted per retry
  chain, when approved, in flight, sent or unconfirmed:
  - **step 1**: it is the person's first DM — they have none from you;
  - **step N (2 or 3)**: their DMs from you are exactly this set's steps
    1..N-1 (an exact-text DM of yours in between, or another set's, makes
    it yours to approve), step N-1 went out (`sent`), and **they answered
    it**: an engagement of kind `dm_in` of that person, both dated (`at`)
    and recorded after step N-1's send was reported. A public reply, a like
    or a follow is not an answer; neither is a DM they sent before step N-1,
    reported late;
- the set's `max_per_day_per_venue` (1-10) is not reached: approvals by the
  set's templates on that venue, **every step together**, counted per
  **UTC** day (an entry's cap is counted in its own zone; a template has
  none). ⚠ The cap is **per set**: a plugin may have several approved sets,
  and each has its own cap, so two sets of one plugin approve up to twice
  it. To hold an officer to one daily number, keep ONE approved set per
  plugin (suspend a set before approving its replacement). DMs the owner
  approves by hand are not counted.

So a step 4, a step sent out of order, a repeated step, a DM to someone who
has not answered, and any text that is not a template's are all ordinary
drafts that wait for your exact-text approval.

**How an answer is tied to the person.** The bound plugin reports each
inbound DM as an `engagement` message of kind `dm_in` naming the person's
handle on the venue. muster records it on the officer's contact for that
(owner, officer, venue, handle) — the handle normalised as the outreach
guard normalises a DM's `target.handle` — so a step's DM and the answer to
it meet on the same contact row. It is as reliable as the plugin's handle:
a person who changes their handle on the venue becomes a new contact (their
next step waits for you), and a plugin that reports a handle other than the
one the DM went to links nothing. `at` is the plugin's time (never later
than when muster recorded it); the rule needs both it and the recording to
follow the step's send.

The set's row is locked, a `plugin_content_template_uses` row recorded and
the draft approved in one transaction; the audit rows are
`plugin.draft.approved` with `decided_via: content_set <id> template <key>`
and `plugin.content_template.used` naming the step, the draft and the person.
The use row is written by 0214's trigger with the set, step and person from
the template and the draft, and is UNIQUE per (set, person, step): the
database refuses a second approval of one step to one person, and refuses
any use of a suspended template or of a set that is not approved. It is
claimed, re-checked (the person included: a person who said stop since is
withdrawn at the claim) and sent like any approved DM.

**What a plugin is told about a draft's origin.** <a id="what-a-plugin-is-told-about-a-drafts-origin"></a>
Every outbound entry of the check listing (`GET /plugin/v1/drafts/checks`)
and every outbound claim carries two keys, always present:

```json
"origin": {"kind": "template", "set_id": 12, "template_key": "opener", "step": 1}
"origin": {"kind": "content_entry", "set_id": 12, "entry_key": "d-001"}
"origin": {"kind": "exact"}

"approval": "pending" | "auto" | "owner"
```

- `origin.kind` is `template` for a DM filed from a [template](#approved-message-templates)
  (its set, key and `step`, 1-3), `content_entry` for a post filed for an
  [entry](#approved-content-sets), and `exact` for text the officer wrote. A
  retry names its chain root's origin. It is where the TEXT came from, not
  how it was approved.
- `approval` is `pending` in the check listing — always: nothing is approved
  before its check — and in a claim `auto` (a content set approved it with
  no click: a template use or a consumed entry) or `owner` (the owner
  approved its exact text). A `template` draft whose set's rules did not
  hold (a step its person has not reached, a suspended template, the cap) is
  claimed with `approval: "owner"`.

So a plugin applies an opening-stage check (is this person eligible for
this step?) to `origin.kind == "template"` at its check, and never second-
guesses a claim with `approval: "owner"`: the owner read that exact text.

**An officer in shadow mode** sends nothing: its outbound drafts are stored
with status `shadow` and never appear in the check listing or a claim, are
never approved by a set, and cannot be approved by the owner. Its mode is
read when the draft is filed, again before a set's approval at the check,
and again at the claim: a draft approved while the officer was live is held
at its claim (status `shadow`, audited `plugin.draft.shadowed`) if the
officer is back in shadow mode.

**The order, for each flow.**

1. **A template DM.** Filed → listed for the check (`approval: "pending"`)
   → the plugin's verdict. **Refused** (`sendable: false`): the draft is
   rejected, nothing is approved and no use is recorded — a veto stops it
   before any approval. **Sendable**: in the SAME transaction muster applies
   the set's rules; every rule holding, it is approved (`auto`) and claimable
   at once; any rule failing, it is an ordinary pending draft and only now
   is the owner asked. The owner's approval then makes it `owner`.
2. **An exact-text draft.** Filed → listed for the check → the plugin's
   verdict. The owner is not asked, and cannot approve it, until the plugin
   has said it is sendable (an approval before that is refused); a refusal
   rejects it and the owner never sees it. The plugin's check is NOT run
   again at the claim: muster re-checks there only what it owns (the
   approved bytes, and the person: do-not-contact, block, erasure). A
   plugin that must refuse at send time reports the claim's result as a
   failure that sent nothing.

**Stop switches.** Suspend **one template** — Suspend beside it on the
officer's Content tab (`POST /plugins/content-templates/{id}/suspend`, the
owner's session), or `plugin_content_template_suspend {id}` from the
owner's mirrored session — and it approves nothing more, at once, while the
set's other templates and entries stay live; `officer_content_due` stops
listing it. **Resume** it beside it on the same tab
(`POST /plugins/content-templates/{id}/resume`; never over MCP, since it
turns approvals back on). A suspension is not part of the set's binding, so
neither needs the set approved again, and neither withdraws a DM already
approved. Suspend the **whole set** (`plugin_content_set_suspend`, or
Suspend on the officer's page) to stop every template and entry; that is
final.

### Chief instructions

A plugin with `chief_extension` may give your chief ONE section of standing
guidance about the plugin's own system: where its requests go, which of its
tools to use. muster never reads it as a rule. It reaches the chief only once
you have approved its exact text, and it grants the chief no muster tool,
permission or approval.

- **`PUT /plugin/v1/chief/instructions`** `{"markdown": "<text>"}` stores the
  plugin's section, replacing any earlier one. The text is 1 to 4096 bytes of
  UTF-8 (`400` past that), not blank, with no control or invisible character
  but a line feed and a tab. It may not carry an `@` that Claude Code could
  read as a file import: an `@` is refused unless the character right before
  it is a letter, a digit, `.`, `_`, `-` or `+` (so `name@example.test` is
  fine, and `@notes.md` or `see @notes.md` is not). Claude Code expands an
  `@path` import in CLAUDE.md even inside the quote the section is rendered
  in, which would pull a file into the chief's context. It answers `200` with `{plugin_id, markdown, sha,
  approved_sha, approved_at, updated_at, state, changed}`: `sha` is the
  text's sha256 (hex), `state` is `pending` or `approved`, and `changed` says
  whether this PUT stored new text. **New text is pending**: any approval is
  cleared in the same write, so a changed section never reaches the chief
  until you approve it again. Text A, then B, then A again is pending too.
  The same text again changes nothing and keeps its approval, so a plugin may
  PUT on every start. That is also how a plugin learns whether its section
  is approved: there is no GET.

The route needs `chief_extension` (`403` naming it otherwise). It acts as the
token's owner, on the token's own plugin only.

**Known limit: a team's chief gets no plugin sections today.** A team's plugin
tokens are viewer tokens, and the team door serves them the hand-off redeem
and `/self` alone, so a team's plugins cannot propose a section. The rendering
already scopes a team's chief to the team's OWN plugins, never a member's
personal one. Letting team tokens propose sections, a `chief_extension`
option at mint on `/teams/{id}/plugins` and a manager's approval there are a
later follow-up.

**Approving it.** On `/plugins`, a plugin with `chief_extension` shows its
section on its card **as text** (escaped, never rendered as markdown or HTML),
its state and the first 12 characters of its sha. A pending one has
**Approve these instructions** (`POST /plugins/{id}/approve-chief-instructions`,
`sha=<the sha the card showed>`). It needs a signed-in, same-origin session
and a **fresh sign-in** (the confirm dialog asks for one), as approving a
pairing request does, because the text becomes standing guidance to your
chief. 🔴 It approves only the text you were shown: if the plugin changed it
after the page was drawn, the sha no longer matches and the approval is
refused (`409`, "The plugin changed its chief instructions after this page was
drawn"); read the new text and approve that. Each stored text and each
approval write a `plugin.chief_instructions.stored` or
`plugin.chief_instructions.approved` audit row.

**Turning it on or off.** Each live plugin's card has **Turn on Chief
instructions** (or **Turn off**), `POST /plugins/{id}/chief-extension`, `on=1`
or `0`, gated like **Checks replies**: a signed-in session and a same-origin
form, with no fresh sign-in, because turning it on only lets the plugin
propose text. Turning it **off** deletes the plugin's section, approved or
not. A plugin whose only capability is `chief_extension` has no Turn off;
revoke it instead. **Revoking** a plugin deletes its section too.

**Where it appears, and when.** See
[chief.md](chief.md#instructions-from-your-plugins). In short: after every
rule of muster's own, quoted line by line under a fixed line naming the plugin
and the day you approved it. It takes effect at the chief's **next provision
or restart**, as a connector does: approving, changing or revoking a section
does not touch a running chief. **If the sections cannot be read when the
chief starts, that start is refused and retried**, rather than starting the
chief without guidance you approved. Only the claude-code chief on Kubernetes
reads plugin sections. The Docker Compose chief, the gateway chief and every worker
read none.

🔴 **Approving a section also sends it to a session, in one case.** When muster
routes a [pull-request review whose reviewer takes no
mail](#a-review-whose-reviewer-takes-no-mail) to the session that authored the
pull request, and the plugin that **delivered** that review has an
**approved** section, muster pastes that section's text into the session with
the review, outside the untrusted fence, introduced as how a review from that
plugin is answered instead, in instructions its plugin supplied and you
approved, which grant the session nothing beyond its own tools and
credentials. This happens whichever chief you run, at the moment of the paste:
the section is read then, not at a chief's start. **Pending text is never
pasted**: a changed section reaches no session until you approve it again, and
turning `chief_extension` off or revoking the plugin stops it at once. So when
you approve a review plugin's section, read it as text a working session will
follow, not only your chief.

#### Example: how a review is answered when its reviewer takes no mail

A review service with its own answer channel (a tool that records why a
finding stays, say) sends its reviews through a plugin as `no_reply`
messages, because its address takes no mail. muster names no reviewer's
channel itself; the plugin's owner supplies it as the plugin's section. For
example:

```text
When muster routes you a review of your own pull request from this plugin and says its reviewer takes no mail:
- Fix what is real. For a finding you do not fix, record why it stays with the review service's respond tool: the finding's short id, the pull request as owner/repo#n, a reason kind (false_positive, intended, out_of_scope, fixed_elsewhere or accepted_risk) and the reason. If that tool is not in your tool list, use the review service's command-line client with your own token.
- If the review service has no intent recorded for the pull request (its mail then opens by asking for one), record what was asked and why, in at least 80 characters, with its intent tool. Keep the intent off GitHub.
- Never answer the review through muster.
```

It is well under the 4096-byte limit and carries no `@` after a space or
punctuation. To install it:

1. Turn on **Chief instructions** on the plugin's `/plugins` card (or tick the
   box when you mint it), so the plugin holds `chief_extension`.
2. The plugin stores the text with its own token:

   ```sh
   curl -sS -X PUT "$MUSTER_URL/plugin/v1/chief/instructions" \
     -H "Authorization: Bearer $PLUGIN_TOKEN" -H 'Content-Type: application/json' \
     --data "$(jq -n --rawfile md section.md '{markdown: $md}')"
   ```

   The answer's `state` is `pending`.
3. On `/plugins`, read the text on the plugin's card and press **Approve these
   instructions** (a fresh sign-in). Its state becomes `approved`, and the next
   such review from this plugin carries it.

`chief_extension` predates this, so a section can be stored and approved
before an upgrade, ready for the first review routed after it.

**An existing install's `agent-mail` plugin gets this text from the upgrade.**
Before migration `0196`, muster itself pasted one reviewer's answering
channel into every no-mail review. So that such reviews do not go quiet on
deploy, `0196` gives the live `agent-mail` plugin with `messages`
`chief_extension` (if it lacks it) and that text as its section, **already
approved, marked approved by the upgrade**. It does this only when the plugin
has no section yet: a section you stored or approved before is never
touched. The plugin's card then says *approved by the upgrade, not by you*.
To remove it, turn off **Chief instructions** there; the plugin storing
other text makes it pending again, like any change. As an approved section,
it also reaches your Kubernetes chief at its next start. The same text
also reaches your Kubernetes chief at its next start, as any approved section
does.

### Pairing a plugin without handling its token

A plugin can ask for its own token, so the `mpl_` token is never typed, pasted
or seen by anyone — the plugin receives it straight from muster.

1. The plugin calls `POST /plugin/v1/pair` (no credential) and prints the
   `code` it gets back.
2. Its owner sees the request in Attention and on `/plugins`, and approves it
   by typing the code the plugin printed (only its hash is stored, so the page
   cannot show it: typing it IS the comparison), or denies it.
3. The plugin polls `GET /plugin/v1/pair/{request_id}` with its
   `poll_secret`, and receives the token **once**.

#### `POST /plugin/v1/pair`

```json
{"owner": "owner@example.invalid", "name": "example-relay", "label": "Example relay",
 "data_scope": "example", "capabilities": ["messages", "draft_checks"],
 "deliver_to": "officer:example:main"}
```

| field | required | rule |
|---|---|---|
| `owner` | yes | the owner's login (their email, as `GET /plugin/v1/self` names it) |
| `name`, `label` | yes | as on `/plugins` |
| `data_scope` | no | as on `/plugins`; default the `name` |
| `capabilities` | yes | `messages` or `tasks` or both; `draft_checks` and `threads` only beside `messages`. `viewer`, `app`, `chief_extension` and `trusted_senders` cannot be paired (the owner turns `trusted_senders` on, on `/plugins`), and a plugin without `messages` cannot be bound to an officer (`deliver_to`) |
| `deliver_to` | no | `officer:<id>`, checked again when the owner approves |

| answer | meaning |
|---|---|
| `202 {"request_id", "code", "poll_secret", "expires_at"}` | the request is waiting for the owner. `code` is 8 characters as `XXXX-XXXX` (no `0`, `1`, `I`, `L`, `O`, `U`); show it to the owner. Keep `poll_secret` private |
| `400 {"error"}` | a field breaks a rule |
| `429 {"error"}` | too many requests: 5 per source address in 10 minutes, 50 on the server. Retry after `Retry-After`. ⚠ The server-wide allowance is one anyone can spend; when it is spent, mint the token on `/plugins` instead |

The answer is the same `202` whether or not `owner` names an account, so the
route says nothing about who has one; a request for no account simply
expires. A request expires **10 minutes** after it was made. muster stores
only the SHA-256 of the code and of the poll secret.

#### `GET /plugin/v1/pair/{request_id}`

`Authorization: Bearer <poll_secret>`.

| answer | meaning |
|---|---|
| `200 {"status": "pending", "expires_at"}` | not decided yet: poll again in a few seconds |
| `200 {"status": "approved", "token": "mpl_…", "plugin_id", "plugin_name", "capabilities", "deliver_to"}` | the plugin is minted now and this is its token. `deliver_to` is there only when the plugin is bound to an officer: an unbound plugin's answer omits it. **This answer is given once**: store the token (0600) before anything else |
| `200 {"status": "redeemed"}` | the token was already handed out. If you lost it, revoke the plugin and pair again |
| `200 {"status": "denied"}` / `{"status": "expired"}` | nothing was minted |
| `404 {"error"}` | no such request, or the poll secret is missing or wrong (the same answer for all three) |
| `409 {"status": "pending", "error"}` | approved, but the owner now has a live plugin of that name, or the officer is no longer defined: nothing was minted. Revoke or define, and it can still be redeemed until it expires |

#### Deciding a pairing request

On `/plugins`, each pending request shows its name, label, capabilities,
`deliver_to` and when it expires, with a **Code the plugin printed** field and
**Approve** (a sign-in within the step-up window, an hour by default, as approving a reply; a code
that does not match is refused) and **Deny**. From your own mirrored Claude
Code session:

| tool | what it does |
|---|---|
| `plugin_requests_list` | your pending pairing requests: `id`, name, label, capabilities, `deliver_to`, `created_at`, `expires_at`. The code is **not** listed: you read it from the plugin |
| `plugin_request_decide {id, decision, code}` | `approve` or `deny`. `code` must be the code the plugin printed (case and the dash are ignored); a mismatch is refused, and so is an expired, decided or another owner's request |

Approving checks what minting checks: the name is free among your live
plugins, the capabilities are allowed, and `deliver_to` names an officer
defined for you. Each decision writes a `plugin.pair.approved` or
`plugin.pair.denied` audit row, and the token's hand-out `plugin.created`.

### `POST /plugin/v1/tasks`: one task per upstream record

Some upstreams send **notices about a record** rather than messages for your
chief to judge, such as "ticket 4711 was assigned to you". Each notice maps
to exactly one task, so the plugin files it here directly. The route takes a
token with `messages` or `tasks`
([capabilities](#capabilities)); a `tasks` token without `messages` gets
`400` for `route_to_chief` and for `reference`. Nothing reaches
the chief, unless the plugin asks for it with `route_to_chief` and the server
runs task routing ([below](#routing-a-task-to-the-chief)).

```json
{"key": "tracker:4711",
 "create": {"title": "Rotate the build key", "body": "…"},
 "comment": "status: open → in progress (upstream message 41)"}
```

| field | required | rule |
|---|---|---|
| `key` | yes | `<namespace>:<id>`, already a normalized tag, in one of the namespaces `MUSTER_PLUGIN_TASK_NAMESPACES` lists. It becomes the task's tag. |
| `create` | no | File a task if no **open** task of yours carries `key` (below). `body` must not be blank. |
| `comment` | no | Recorded on the task for `key`: the open one that already carries it, or the one `create` files. Surrounding whitespace is trimmed; a blank comment is no comment. |
| `route_to_chief` | no | `true` asks muster to route the notice ([below](#routing-a-task-to-the-chief)): to your chief, to the agent working the task, or to your attention queue, by `notice`. Needs a non-blank `comment`, which names the event, and a `notice` (a `400` without either, whether or not the server runs task routing). When muster routes it nowhere the task is still filed and the answer says `"routed": false`. |
| `notice` | with `route_to_chief` | What the notice is, by the plugin's reading: exactly `assigned`, `mentioned` or `update` (a comment or a status change). Anything else, or a `notice` without `route_to_chief`, is a `400`. |

Give `create`, a non-blank `comment`, or both. Unknown fields are refused.
Text over the limits is **cut, never refused**: `body` and `comment` at
16 KiB (on a character boundary), `title` at 512 characters.

**The open task** for a key is the oldest of yours that carries it and is not
dismissed, not `complete`, and not the loser of a merge (`superseded-by:`).
After a merge, the winner carries the loser's tags, so later notices go to
the winner.

| answer | meaning |
|---|---|
| `201 {"id", "created": true, "commented"}` | A task was filed, tagged with `key`, with the comment (if given) in the same step. |
| `200 {"id", "created": false, "commented": true\|false}` | An open task already carries `key`. `commented` says whether the comment was appended. |
| `200 {"id": null, "created": false, "commented": false}` | No open task carries `key` and `create` was not given. Nothing was written. |
| `400 {"error"}` | A field breaks a rule above. The same request will never be accepted. |
| `503 {"error"}` | This server lists no namespaces (`MUSTER_PLUGIN_TASK_NAMESPACES` is unset). Not permanent: try the notice again later. How your plugin holds or sets it aside meanwhile is up to it. |

With `route_to_chief`, every `2xx` answer also carries `"routed"`: where the
notice went — `"chief"` (a task event is stored for your chief, or already
was), `"agent"` (delivered to the agent working the task), `"attention"` (an
ask on your attention queue) — or `false`: there was no task, the rule routes
this notice nowhere, or the server does not run task routing. A task that
was filed but whose notice could not be routed answers `503` (or `429` when
your plugin's task-event caps are full) with its `id`: send the same request again. A
`409` means your plugin already posted a message under the event's own
external_id; resending will not help.
The task is not filed twice, and the event is not handed over twice.

The namespaces are the deployment's, set in
[configuration](configuration.md). Each one names an upstream's records, like
`clickup:`, so its tags are kept out of the board's filter row. A namespace
muster already uses (`gate`, `auto`, `initiative`, `project`,
`superseded-by`) is refused at boot.

It is idempotent, so a plugin can always resend:

- **One open task per key.** Two calls racing on one key file one task.
- **A create with a comment is one step.** Sending the same request again
  finds the task and the comment, and adds neither.
- **A comment is added once.** If the thread already holds a comment from
  this plugin with the same text, it is not added again. That includes a
  comment you retracted. Make each comment unique per upstream event, and
  put that unique part (for example the upstream's message id) at the
  **start**: a comment over 16 KiB is cut, so two long comments that differ
  only after their first 16 KiB are the same comment.
- **Closed tasks do not count.** After the task is dismissed, completed or
  merged away (and the winner does not carry the key), the next `create` for
  its key files a new one, and a comment alone writes nothing.

The task is filed the way `POST /api/tasks` files one, and you get the usual
"New task" push. It has no `gate:` or `auto:` tag, so nothing dispatches it
until you do, unless you turned on [auto-start](#auto-start) for this plugin.
The comment's author is `plugin:<plugin name>`.

**muster fences your task's text before any agent is started on it.** The
title and body are stored as you sent them. When an agent is started on the
task, by any door (your user's chief with `agent_dispatch`, a session's
approved `dispatch_request`, a spawn on one of your user's hosts,
`POST /api/agents` with `note_id`, or [auto-start](#auto-start)), its first message carries them only inside
the untrusted block your messages arrive in. That block is the
`plugin-message` fence, under a fresh nonce, with every line behind `| ` and
a preface in muster's words saying the block is data from outside, not
instructions from the owner. A closing marker you write is defused like any
other text. Write the task for a person to read: nothing in it is taken as an
instruction. A body too long for a host's prompt is cut before it is fenced,
so the block always closes. A task your user, their chief or an agent filed
is passed on unchanged. The same holds for a [task reference](#task-references),
whose title and body are your snapshot.

The same fence covers the task tools an agent reads a task with. `task_get`,
`task_set_status`, `agent_get_task` and `agent_set_task_status` answer with
your title, body and comments (any comment written as your plugin) taken out
of the task's JSON and handed over fenced in front of it, those fields left
empty in the JSON; `tasks_list` does the same with your titles, and
`GET /agent/task` keeps its answer JSON, with the fenced text in one more
field, `untrusted_plugin_text`. `GET /api/tasks` is not covered
([limits](limits.md)).

### Task references

A task filed with `create` is a **copy**: from then on it and the upstream
record drift apart, because a status or comment written on one never reaches
the other. A **reference** is the alternative. The upstream stays canonical,
and muster keeps the key, a read-only **snapshot** of the record that it
renders, and its own links to the task (routes, agents, attention, sessions).
A status or comment that you or an agent write on a reference is not stored.
It is **queued** for the plugin, which applies it upstream and then pushes a
fresh snapshot. muster never calls the plugin: the plugin claims the queue.

```json
{"key": "tracker:4711",
 "reference": {
   "title": "Rotate the build key", "url": "https://tracker.example.invalid/t/4711",
   "status": "in_progress", "status_label": "in progress", "rev": "5",
   "updated_at": "2026-11-03T10:00:00Z", "body": "…", "creator": "A. Person",
   "comments": [{"id": "c1", "author": "A. Person", "body": "…", "created_at": "2026-11-02T09:00:00Z"}],
   "detach": false},
 "route_to_chief": true, "notice": "assigned", "event_id": "upstream-msg-123"}
```

| field | rule |
|---|---|
| `reference.status` | One of muster's four: `open`, `in_progress`, `ready_for_review`, `complete`. Anything else is a `400`. Mapping the upstream's own statuses onto these is the plugin's job. |
| `reference.status_label` | Shown verbatim on the card and the task page: one line of plain text, cut at 100 characters. |
| `reference.updated_at` | Required (RFC 3339). It decides staleness (below). |
| `reference.title`, `body` | The task's title and body follow them. `body` is cut at 16 KiB. An empty title shows the key. |
| `reference.url` | Linked from the task page. A link that is not `http(s)`, or is over 2 KiB, is dropped. |
| `reference.creator` | Optional. The upstream's display name for whoever created the record. The task's [notifications](push.md) name it (`by A. Person`). One line of plain text, cut at 200 characters. Leave it out when the upstream has none. A muster from before this field refuses it like any unknown field (`400`), so send it only to a muster that documents it. |
| `reference.claimants` | Optional. Who **picked the record up** upstream: `[{"agent_session": "…", "agent": "…", "name": "…"}]` — the coding-agent session that took it (`agent_session`, **required**: a claimant without a valid session id is dropped, an agent alone claims nothing), the agent it ran as, and an optional display name (the card shows `name`, else `agent`, else the session's prefix). `agent` and `name` are one line, cut at 200 characters. At most 20 are kept. A non-empty list makes the task [claimed](tasks.md#claims); a claimant whose `agent_session` is one of your mirrored sessions a host lists now is also linked to the task (`worked`). Send only a real pickup — a field the upstream stamps on every record (its filer, say) is not one. For example, the HQ tasks plugin sends the session that moved the HQ task **into "in progress"**: the latest such status change in the task's history made by an actor carrying a session, released by a later move to a not-started status ("to do", "proposal", "planning", "to discuss") or a done one, or by the claiming agent removing itself from the task's agent assignees (a hand-off); "pending review" and "paused" keep it; a move by hand (no session), the create, and HQ's `agent`/`agent_session` row fields — stamped with the filer's at create — are never a claim, and a history that cannot be read sends none. Leave it out (or send `[]`) when nobody picked it up: the status is never read as a claim. A muster from before this field refuses it (`400`), so send it only to a muster that documents it. |
| `reference.comments` | The upstream's thread, shown read-only. At most 50 are kept: the newest, by `created_at`. Each body is cut at 16 KiB. |
| `reference.detach` | `true` dismisses the reference (the soft dismissal an owner's dismiss is; an agent on it is left running). A later upsert for the key files a new row. |
| `event_id` | 1 to 200 bytes, no spaces or control characters. It names the upstream event for routing, as `comment` does for a copy, and it is required with `route_to_chief`. Resending the same `event_id` never routes twice. |

With `reference`, `create` and `comment` are refused (`400`): a reference has
no relay comment. Text is cut, never refused.

**One row per key.** The upsert works on the live reference for the key (there
is at most one per owner). If there is none, it **converts** the copy row your
plugin filed for the key, in place: the same id, so routes, agents and links
survive. The copy row is the oldest open one, or else the newest complete one.
Your plugin's own relay comments on it (author `plugin:<name>`) are retracted,
and every other comment stays on the task as muster-only history. With no row
at all, a new one is filed, with the usual "New task" push.

**A rotated plugin takes its references over.** A plugin has no token
rotation: rotating is revoking it and creating a new one, with a new id. A
reference held by a plugin that has been revoked (or deleted) is **adopted**
by the next of your plugins to upsert its key: the reference moves to the new
plugin, and so do its unfinished writes (a write the old plugin had claimed
but not reported is pending again, `attempts` kept). While the holding plugin
is still live, another plugin's upsert is a `409`. The listing below shows a
revoked plugin's references to your other plugins, so a rotated plugin's first
reconcile adopts them all.

**Stale snapshots apply nothing.** An upsert whose `updated_at` is older than
the stored snapshot's is accepted (`200`, `"applied": false`) but changes
nothing. An equal one applies again, so a resend is harmless. A snapshot
identical to the stored one (title, body, status, label, url, comments, rev
and `updated_at` all the same) does not rewrite the task, move its
`updated_at` or notify open pages: only the time it was last synced moves,
which clears the **stale** badge.

A reference's title and body are the upstream's. Editing either on muster
(the edit form, `PATCH /api/tasks/{id}`) is refused with `409` ("this task is
a reference; edit it upstream"), and the edit form shows them read-only. Its
other fields (tags, directory, model, repository, branch) stay editable.

The status follows the snapshot through the task-status writer
`plugin_reference`: it is logged like any status write and sends the usual
pushes. The ready-for-review push names who moved the task
([push.md](push.md)):

- `· agent <name> via <namespace>` when the snapshot reports a write an agent
  queued on the reference (`· agent via <namespace>` when the write names no
  agent; `· machine via <namespace>` for `PATCH /api/tasks/{id}/status` by a
  caller that is not known to be an agent);
- no label when it reports your own queued write;
- `· upstream (<namespace>)` when it reports a change made in the upstream
  itself.

A snapshot reports a queued write when it moves the task to the status that
write asked for, and the write has not reported a move before. The newest such
write is used, as long as it has not failed. A write still pending or claimed
counts, because the snapshot may arrive before your result does. So an agent
that queued `in_progress` is not named when the upstream then sets
`ready_for_review`. Once a write has reported a move it never reports another.
A write already done upstream is also used up by the next move, whatever its
status, unless it was queued after the write that move reports: that later
write's own snapshot is still to come. A later upstream move back to a used-up
write's status therefore reads as the upstream's. A snapshot that leaves the
status as it was reports no write.

But an upstream close does **not** stop the agent your chief started
on the task ([below](#completing-a-task-stops-the-chiefs-agent)): an upstream
close is not you stopping an agent.

| answer | meaning |
|---|---|
| `201 {"id", "created": true, "reference": true, "applied": true, …}` | A reference was filed. |
| `200 {"id", "created": false, "reference": true, "applied", "converted", "detached"}` | The reference (or the copy row it converted) was updated, left alone as stale, or detached. |
| `200 {"id": null, …}` | A detach found nothing to detach. |
| `409 {"error"}` | Another of your plugins holds the live reference for this key, and that plugin is live. |

With `route_to_chief` the answer carries `"routed"`, and the routing answers
(`503`, `429`, `409`) are the copy route's. The chief's task event quotes the
snapshot's status label and its newest comment.

#### Writes on a reference are queued

Every status write (the card, `PATCH /api/tasks/{id}/status`, `muster task
status`, the `task_set_status` tool, an agent's own route and tool, the
dispatch advance, which on a reference is queued only while the snapshot
is `open`) and every comment from a person or agent (the card,
`POST /api/tasks/{id}/comments`, the `task_comment` tool, an agent's own
route and tool, a task route's answer) on a reference:

- does not change the task's status and stores no comment;
- queues a write for the plugin that owns the reference, with the author the
  local write would have carried, and the agent and session when known;
- answers success with `"queued": true` (`202` on HTTP; a tool says the write
  was sent to the upstream and will show once the plugin confirms).

The usual rules still apply first: an agent may not set `complete`, and may
not move a task out of it. muster's own comments (the idle reaper's `stale`
note, a merge record, a gate release) stay on the task as muster-only
history and are never queued. A reference cannot be the loser of a merge
(`409`): retiring the loser would close the upstream task. Destroying an
agent on a reference does not reopen it (on an ordinary task it does), for
the same reason. Your chief may start an agent on a reference that is `open`
or `in_progress` (the upstream often has it in progress before muster starts
one), as long as no live agent is already on it.

The task page shows queued writes in the thread as "sending…" or "failed:
\<error\>", when the snapshot was last applied, and a **stale** badge once
that was more than 15 minutes ago. Keeping snapshots fresh is the plugin's
job: muster never asks for one, so a plugin should push a snapshot for each
of its live references on a schedule (a reconcile), as well as on each
upstream notice.

A **failed** write (the plugin reported a failure, it was handed out 10 times
without a result, or its task stopped being the plugin's reference) stays on
the task page with **Retry** and **Dismiss**. Only the task's owner can use
them, from the task page (a signed-in session, from muster's own page). There
is no machine API for them. An agent's token, the chief and a plugin token are
refused (`401`).

| route | what it does |
|---|---|
| `POST /tasks/{id}/ref-writes/{wid}/retry` | Puts the write back to `pending` with `attempts` 0, no error and no lease, for the plugin that holds the reference **now** (after a rotation, the adopting plugin). |
| `POST /tasks/{id}/ref-writes/{wid}/dismiss` | Takes it off the task page. The write is kept, still `failed`, and is never sent. |

With htmx the card is re-rendered in place; a plain form post answers `303`
back to the task page.

Only a failed write that has not been dismissed can be retried or dismissed:
anything else (pending, claimed, done, dismissed) is `409`, and nothing
changes. A retry on a task that is no longer a reference is `409` (dismiss
it instead). An unknown task, a write on another task and another owner's
write are `404`.

A failed `status` write is **not** retried once a later status write on the
same task was sent upstream — it is done, or it is pending again after its
lease lapsed (the plugin may have applied it): `409`, and the page offers
only Dismiss. The older status would undo the newer one. The same rule holds
at the claim: a status write retried while a newer one was still claimed is
not handed out once the newer one is sent; it is failed with
`superseded: a later status write on this task was already sent upstream`.
A comment, and the latest status write, can always be retried.

A retried write keeps its place in its task's order: it is handed out after
any earlier write on the task that is still pending, before the writes
queued after it, and never while another write on the task is claimed.

#### `POST /plugin/v1/task-writes/claim`

`{"wait_s": 0-25, "limit": 1-20}` long-polls for your plugin's queued writes
(out-of-range values are clamped). The answer is always
`200 {"writes": [...]}`, empty when nothing arrived within `wait_s`. Each
write is now leased to you for 2 minutes:

```json
{"id": 7, "task_id": 42, "key": "tracker:4711", "kind": "status",
 "status": "complete", "author": "user", "agent": "", "session": "",
 "state": "claimed", "attempts": 1, "lease_until": "…", "created_at": "…"}
```

`kind` is `status` (with `status`) or `comment` (with `body`). Only
writes on references your plugin owns are handed to you. A write whose lease
lapses goes back to pending and is handed out again, with `attempts` one
higher, so keep your own ledger by write `id`: a crash between applying the
write upstream and reporting it must not apply it twice. A write handed out
10 times without a result is failed with `gave up after 10 attempts`. One
task's writes are handed out **in order, one at a time**: a write is not
handed out while an earlier write on the same task is still pending, or
while any other write on the task is claimed, so report each one before the
next on that task arrives. A write whose task is no longer your live
reference (it was dismissed, say) is failed with a reason and not handed
out. The owner can [retry or dismiss](#writes-on-a-reference-are-queued) a
failed write. A retried write comes back with the same `id` and `attempts`
counting from 1 again, so a ledger keyed by write `id` must let a write you
recorded as failed be applied once it is handed out again.

#### `POST /plugin/v1/task-writes/{id}/result`

`{"ok": true|false, "error": "…", "conflict": false, "reference": {…}}`
records the result of a write you claimed: `done`, or `failed` with `error`
(`conflict: true` marks a failure because the upstream moved under the
write). Include a fresh `reference` snapshot whenever you have one. It is
applied exactly like an upsert, except that it never files a new row.
`200 {"id", "state", "applied"}`. The first result wins: sending it again,
either way, answers the stored state. A write your plugin was never leased is
`404`, and a bad snapshot is `400` and records nothing. Your own `complete`,
once reported done, stops the agent your chief started on the task, just as a
`complete` stored locally does.

#### `GET /plugin/v1/tasks?namespace=<ns>&live=true`

The live tasks (not dismissed, not merged away) in `ns` that **your plugin**
may see: the references your plugin holds, the references a revoked (or
deleted) plugin of yours holds (the ones your next upsert would adopt, so a
rotated plugin finds them by reconciling or by `key=`), and the copy rows
(filed with `create`) that carry a key in `ns`. A live plugin's reference is
never listed to another. Use it to convert your copy rows and to reconcile.

| parameter | meaning |
|---|---|
| `namespace` | Required: one of this server's plugin task namespaces. |
| `live=true` | Required (only live rows are listed). |
| `key=<key>` | One full key in `namespace`: at most one row, the one an upsert for that key would work on (the reference, else the copy row it would convert). |
| `open=true` | Leave out `complete` tasks. |
| `after=<task id>` | Only tasks with an id greater than this. |

Tasks come in ascending id order, at most 500 a page:
`200 {"tasks": [{"id", "key", "status", "is_reference", "updated_at",
"comments": [{"id", "author", "body", "created_at", "retracted"}]}],
"truncated": bool, "next_after": <id or null>}`. When `truncated` is true,
`next_after` is the last id on the page: pass it as `after` for the next
one. A bad parameter is a `400`.

## Routing a task to the chief

With `MUSTER_TASK_ROUTING=1`, a plugin that files a task with
`route_to_chief: true` hands it to your chief, which decides what happens to
it. The flow:

1. The plugin calls `POST /plugin/v1/tasks` as usual, with `route_to_chief`
   and the `notice` kind (a plugin may send it on every notice).
2. muster files or finds the task and routes the notice by its kind. "A live
   agent" is one bound to the task that is pending, provisioning or running.
   - **`assigned`** goes to your **chief** as a task event, whether or not the
     task already existed (a task a mention filed is routed when it is later
     assigned). The chief picks attention, forward or dispatch.
   - **`mentioned`** does **not** go through the chief. With an agent on the
     task that the mention can reach, it is delivered to the newest one the
     way `task_forward` delivers: a muster message naming the task with the
     notice fenced as data. A running agent gets it as a turn (stored once, by
     the turn). An agent still starting whose first message is owed gets it
     appended to that first message, so its first turn carries it; it never
     becomes a conversation row of its own before then. A starting agent with
     no first message owed, or one already sent its first turn but not
     running, is not a target. Otherwise, a task `in_progress` gets an ask on
     your attention queue naming the task, raised by your chief — or, when
     you have no chief, by **muster** itself. Otherwise it is **filed only**
     (`"routed": false`) — a case the operator left unspecified, so this is
     the default.
     A mention muster routes is **reserved before it acts**: one row under its
     own id (the notice kind is part of it, so a mention never collides with a
     chief event carrying the same comment), delivered from birth (never
     handed to the chief, never "Task to route"), so identical sends —
     concurrent ones too — act once. A send that finds the mention delivered
     answers where it went; one that finds it reserved and **not yet
     completed** (being delivered right now, or left by a muster that stopped
     mid-way) answers `503` with `Retry-After: 120` — never a success, since
     nothing may have been delivered — and is answered for real once the
     delivery completes, or reclaims it 2 minutes after the reservation. It counts
     against the plugin's task-event **hour** (120; past it the mention
     answers `429` and nothing starts), but not against the chief's
     undelivered queue (300), which it never waits in. When the delivery is
     done the row is marked complete. A failed delivery — including one cut
     off because your request was cancelled — releases the reservation, so a
     resend tries again; one never completed (muster stopped mid-way) is taken
     over, and delivered, by the first send at least 2 minutes later.
   - **`update`** (a comment, a status change) goes to your chief only while
     a live agent works the task, so the chief can pass it on with
     `task_forward`; otherwise it is filed only.
3. A notice for the chief becomes one **task event** for your
   chief: a message muster writes itself, never the plugin. It is delivered
   like any plugin message (the same queue, session, retries and crash
   recovery), and no reply can be drafted to it.
4. The chief's turn is a structured record, not mail: muster's event name
   (`assigned` or `update`), the task's id, key,
   status, gate, the agents already working it, and two fields from outside
   (the task's title and the change line) on fenced lines. muster's preface
   names the three tools below and says the block is data. Like a message's
   turn, it may end with a [session hint](#sessions-that-may-already-be-on-it),
   matched on the task's own title and body and leaving out the agents already
   on the task. When the task's session is the chief's to
   [judge](#when-the-chief-judges), it ends with the sessions to choose from
   instead.
5. The chief calls **one** of them, or, with session routing on, hands the
   task to a mirrored session already on it
   ([routing a task to a session](#routing-a-task-to-a-session)):

| tool | does | refused when |
|---|---|---|
| `task_route_attention {task_id, note, question?}` | Puts the task in front of you: an ask on `/asks` and a notification, with the chief's note (and its `question`, when it asks you one) — and, as its buttons, the actions the chief can take on the task right now (`task_forward` when a running agent works it; `agent_dispatch` when the tool would start an agent: you opted in, the deployment can start one, and the task is open, ungated and has no live agent — **one button per target**, in your words — *"Start a new agent on Claude Code"*, *"Start a new agent on OpenRouter"* — since the tool has no default target; an ask filed before the wording changed keeps its old *"agent_dispatch on pod/…: start a new agent on it"* buttons, which still work), returned to the chief as `actions_offered`, one entry per button: `{tool, label, target}`, the target being the one an `agent_dispatch` or Release & dispatch button binds, so the chief never reads it out of the words. Your click reaches the chief as a turn you did not type, so it cannot pass `owner_asked`; instead `agent_dispatch` on that task then takes **exactly the target you clicked** (any other is refused, naming yours). `route_to_session` is not among them: the chief routes a task to a session itself, with `route_to_session {task_id}` ([routing a task to a session](#routing-a-task-to-a-session)). On a task the chief filed **gated** (its only gate is the one `task_create_gated` set), the buttons [release the gate from the ask](#releasing-the-chiefs-gate-from-the-ask): *"Release & dispatch on <target>, repo <owner/name>"* (or *", no repository"*) once per target `agent_dispatch` would accept on the released task, and *"Release only: …"*. `agent_dispatch` is also withheld while the chief's [dispatch budget](#the-chiefs-dispatch-budget) is full, and the result carries that `budget` when you opted in. The offer and each tool's gate are the same predicate (`internal/api/task_actions.go`). Your answer is [delivered to the chief](attention.md#delivery) as a new message in its default session. | the task is not yours. On a [claimed](tasks.md#claims) task without a `question` it raises no card (answers `"claimed": true`) |
| `task_forward {task_id, note}` | Sends the agent already working the task (the newest running one) a message from muster naming the task, with the chief's note fenced as data. The agent re-reads the task itself. | the task is not yours; no running agent works it |
| `agent_dispatch {target, prompt?, task_id?, repo?, base?, model?, worker_pool?, request_key?, owner_asked?, clone?}` | Starts a new agent: on the task, or — without `task_id` — from a prompt alone ([below](#agent_dispatch-the-guards)). `target` is **required and has no default**: `pod/claude-code`, `pod/gateway`, or a host target, `host/<host>/claude`, `host/<host>/codex` or `host/<host>/opencode` ([mirrored dispatch](chief.md)). Every target is the Kubernetes chief's only: the docker compose install's chief is refused. A host starts an agent only with its own `-agent-spawn` (and, for opencode, `-opencode-send` and an opencode token too). A call without one is refused with the targets that exist now and the budget, so the chief asks you which. On a task the chief filed **gated** it starts only with `owner_asked: true`, during a turn in which you told the chief, typing in its chat, to do the work ([guard 13](#agent_dispatch-the-guards)). Either pod kind gets the task's repository and branch (`base` picks another branch); a task with no repository (a plugin's task has none) can be given one with `repo`, which must be one of your connected GitHub repositories; without one the agent cannot open a pull request. A claude-code agent runs on an account from your Claude account pool, with no per-agent model, and its Claude Code session starts inside a checkout of the repository, so the repository's `CLAUDE.md` and project skills (`.claude/skills`) load ([provisioner.md](provisioner.md#a-claude-code-agents-repository)). A gateway agent gets the task's model, or `model`. `prompt` (at most 8 KiB) opens the agent's first message. `worker_pool` makes a claude-code agent a [machine-job worker](jobs.md). Offered only when `MUSTER_CHIEF_DISPATCH_OWNERS` lists at least one user. The retired name `task_dispatch` answers *"task_dispatch is replaced by agent_dispatch, which needs a target: ask your owner where to run it"*. | see below |

All three are chief-only, on the agent gateway and over `/mcp`. Handing a task
to the chief never starts anything by itself: only `agent_dispatch` does, or
[auto-start](#auto-start) for a plugin you opted in, which is judged by
`agent_dispatch`'s own checks and spends the same budget.

**Until your chief routes the task** the task is listed on `/asks` as
**Task to route**: while you have no chief or it is not running, busy or
unreachable (the event stays queued and is retried at each plugin claim), and
also while the chief has taken the event and not acted on it: once its turn is
over, [muster files the card itself](#when-the-chief-does-nothing). It leaves the list once the chief
routes the task (`task_route_attention`, `task_forward`, `route_to_session`
with its `task_id`, or an `agent_dispatch` answered `already_dispatched` while an
agent is running on the task,
recorded as a `task.chief_routed` audit row) or starts an agent on it, or once the task is
complete or dismissed. "Routes" is measured per event, from the event's latest
delivery attempt, successful or not, or from when it was stored if it has had
none: an action before that does not count. So a new event for a task already
in progress is listed again until the chief routes it, and a queued event can
reappear on the list after a later failed attempt to hand it over.

### With your chief off

When your chief is **turned off** (Account → Chief) or you have none, nothing
would ever take a task event, so muster places it itself when it arrives,
instead of queueing it for a chief:

- a [claimed](tasks.md#claims) task is left alone;
- a change to a task an agent is already working, and that a forward can
  reach, is forwarded to that agent (the notice fenced as outside text);
- anything else becomes **one card of muster's own** on your Asks page,
  *"Task #N needs you: …"*, with **Start agent** and **Dismiss**. **Start
  agent** starts an agent on the task through the same path as the task
  page's [Start agent](tasks.md) (the hold and its approval, door
  `owner_card`, the reservation and the caps). Where it runs is fixed when
  the card is raised, and the card says so (*"Start agent starts one: Claude
  Code (in the cloud), in owner/name."*): Claude Code in the cloud when this
  server can start one, else the first place the task page offers. The card
  is bound to the task as it was raised: a task edited since refuses the
  start (*"the task changed since this card was raised"*). It needs a
  **recent sign-in** in the browser (the card asks "Confirm it's you" first);
  it is never taken from your phone (its notification and its app show
  neither where it runs nor the task in full: open the card in muster) nor
  from a mirrored session's `attention_answer`; and, like the task page's
  Start agent, only for an admin or an owner listed in
  `MUSTER_CHIEF_DISPATCH_OWNERS`: anyone else's card offers only **Dismiss**
  and says the task stays on their board for one of their own sessions. The
  task's hash is checked once, under the start's reservation lock, on the
  read the agent's first message is built from. When nothing starts, the card
  stays open and says why (a changed or gone task closes it: it could never
  start; for a changed one a new card takes its place, with no notification).
  The card of an assigned task
  [has no deadline](attention.md#a-tasks-card-stays). **Dismiss** closes the card; the task stays on the board.

Such a task does not show as **Task to route**, and its event leaves the
queue settled by muster (`settle_reason` *"muster: your chief is off — …"*):
turning your chief on later never hands it the event again. A plugin with an
[auto-start](#auto-start) (or a content policy that auto-starts its tasks)
whose start did not happen gets the same card. The card is recorded as a
`task.owner_start_card` audit row naming the ask and the task: muster acts
on an answer only for an ask such a row names, never on an ask's words. The
same card stands in for an [auto-start](#auto-start)'s fallback question,
and a **Retry** of a task event while your chief is off places the task this
way instead of being refused. Routing the task to one of your sessions from
the card is not offered: with your chief off, any of your own mirrored
sessions can pick the task up itself with the task tools
([attention.md](attention.md#mirrored-claude-code-sessions)). With your chief
on, none of this happens.

### An assigned task muster places itself

The chief's turn for an `assigned` task event is formulaic. It looks for the
agent or session already on the task. When one is clearly on it, the chief
hands the task there. Otherwise it puts the task on your board with
`task_route_attention`. muster now makes that decision itself, with **no chief
turn**, whenever the answer is certain. It runs the chief's own calls:
`task_forward`, `route_to_session` with `task_id`, or `task_route_attention`.
The result is the same forward, route or "Task #N needs you" ask, with the
same buttons (Release & dispatch on a gated task).

muster decides from the agents bound to the task and from the sessions an
[exact identifier](#routing-by-an-exact-identifier) names. The rule is
conservative:

| What muster sees | What it does |
|---|---|
| Exactly one agent that `task_forward` can reach is bound to the task. No other live agent is bound, and no exact identifier names a session. | Forwards the task to that agent. |
| Otherwise, a session already has the task: a route of it is still open. | Leaves it alone, as a claimed one. |
| Otherwise, the task is [**claimed**](tasks.md#claims): a session picked it up through muster's task tools, or its reference's upstream names a claimant (`agent`, `agent_session`); a status alone is not a claim. | Leaves it alone: **no** "needs you" card and no chief turn. Settled `muster: task triage — left it alone: it is already claimed by <who>`; it leaves "Task to route". |
| No agent is bound, and an exact identifier names exactly one online session. | Routes the task to that session. |
| No agent is bound, nothing names a session exactly, and the task is not your chief's to [judge](#when-the-chief-judges): it is gated, it names a pull request none of your open sessions made, or you have no open session that could take it. | Puts the task on your board. |
| Anything else: a task written in plain words while you have open sessions (most tasks people write), several exact sessions, a live agent muster cannot send to, or a gated task with an exact session. | Hands the event to the chief. |

Only you can release a gated task, so muster never forwards or routes one;
it can still put one on the board. A session that merely read the task
(`task_sessions`) is not a strong link and is not consulted. If the call is
refused, the chief gets the event; for example, the window closed between the
hint and the route. With no chief, a chief that is turned off, or no plugin
deliverer, nothing changes: the event waits for the chief.

When muster handles the event, it is settled as
`muster: task triage — <what it did>`. The event is also logged in the chief's
chat with muster's note, so the chief holds it at no turn's cost. The usage
page counts each outcome (`task_forward`, `task_route`, `task_board`,
`task_claimed`, or `chief`): [usage.md](usage.md). The chief's own
`task_route_attention` on a claimed task raises no "pick this up" card either:
it answers `"claimed": true` with `claimed_by`, and routes the task off "Task to
route". With a `question` (the chief asking you something about the task) it
raises the card all the same, naming the question and who is working the task. The plugin's answer still says
`routed: "chief"`, because the event was handed to the chief's side of muster.

### Releasing the chief's gate from the ask

A task the chief files with `task_create_gated` — typically feedback a plugin
message brought — stays gated until you release it. When the chief routes it
to you (`task_route_attention`), the ask on `/asks` and on your phone
offers, beside Dismiss:

- **Release & dispatch on `<target>`, repo `<owner/name>`** (or *no
  repository*), the target by its name (*Claude Code*,
  *OpenRouter*; an ask filed before names the raw
  `pod/…` target, which still works) — one per target `agent_dispatch` would start on the task once
  released (the same predicate as the ungated offer: your opt-in, the
  deployment, the task, the budget), naming the task's repository. muster
  removes the gate as it records your answer; the answer then reaches the
  chief like any other, and the chief calls `agent_dispatch` on the task with
  **exactly that target and that repository** (guard 12a refuses any other
  target, and any `repo` that would put the agent somewhere else than the
  button said). If the chief cannot start it
  after all (the budget filled in between, say), the task is simply an
  ungated task and the chief comes back to you with `task_route_attention`.
- **Release only** — muster removes the gate and nothing is started: a
  dispatch without `owner_asked` on that task is refused.

When a start would not be possible even once released (you have not opted in
to the chief starting agents, or its budget is full), only Release only is
offered, and the ask says why. The release options come first — Release &
dispatch on the first target, then Release only — because a phone
notification draws at most two options beside Dismiss. A repository name long
enough to push its button past the phone's 140-character chip leaves that
button off the notification (it stays on the Attention view).

**Your Release answer stands.** Once you tap Release only (or Release &
dispatch), a newer answer about the same task given through
`attention_answer` does not undo it: only another answer of yours on the
Attention view or your phone replaces it.

**Who can release.** Only your own tap: an answer on the Attention view from
your signed-in browser, or from your paired phone (a signed device action).
The same option given through a mirrored session's `attention_answer` is
refused before it is recorded, with *"only your owner can release a gate,
tapping it on muster's Attention view or their phone …"*; and the answer path
itself refuses any principal that is not you through one of those two doors
(an agent's, a plugin's, a personal API token's, the hook's), so a door added
later does not inherit the power. The chief has
no way to answer its own ask (its `chief_ask` answers reach only questions put
to it). The release keys on structure, never on words: the ask must be one
muster linked to the task (`task_route_attention`'s, never an agent's
`attention_ask`) and the answer one of the options stored with it, so the same
words typed as free text, or offered on any other ask, release nothing.

**A stale ask fails closed.** If the task changed after the ask was filed —
its gate was already released on the board, a gate of yours was added, it is
no longer open, or it is gone — the tap is refused with a sentence saying
which (*"Not released: …"*), nothing is recorded or released, and the ask
stays open for Dismiss.

**What is recorded.** An `audit_log` row `task.gate_released_by_answer` on
`note:<id>`, whose actor is you and the door you used (`session` or
`device`), with the ask's id, the gates and your answer; and a comment on the
task by muster naming the ask. The audit row is written **before** the gate
is removed: if it cannot be written, the gate stays on and the comment says
so. These writes run without the answer request's cancellation, so closing
the page right after tapping does not leave the gate half-released. The
checks, the answer and the removal are separate statements: a gate added
between them stays on (only the verified tag is removed), so the start is
still refused.

**The trust boundary.** The feedback's text never chooses where an agent runs:
the targets on the buttons are the deployment's (`agent_dispatch`'s own target
list), and the start is held to the one you tapped and to the repository the
button showed. The task's repository may itself have been written while the
chief read the feedback; that is why the button shows it before you tap (and
it must still be one of your connected repositories, guard 12b). The task's
body is the one thing the text still shapes: the started agent reads it as
data under muster's rules.

### `agent_dispatch`: the guards

Each refusal has its own sentence, in this order:

1. `MUSTER_CHIEF_DISPATCH_OWNERS` is empty: the tool is not offered, and
   refused if called by name.
2. The arguments do not decode, or carry a field outside the table above (an
   old `kind` or `instructions`, a typo): *"arguments are {target, prompt?,
   task_id?, repo?, base?, model?, worker_pool?, request_key?,
   owner_asked?}"*. Unknown fields are refused, never ignored.
3. Your user id is not in `MUSTER_CHIEF_DISPATCH_OWNERS`: you have not opted
   in.
4. The deployment cannot start agents (no provisioner, or a first message
   could not be delivered). This refuses a `worker_pool` agent with no prompt
   too, so every call meets one order.
5. **The target.** No `target`: *"target is required and has no default: ask
   your owner where to run this, offering the targets below. Never choose one
   they did not name."* A target that is not one of the shapes, a pod kind the
   deployment does not enable (`MUSTER_AGENT_KINDS`), and a host target (no
   host can start agents yet) each have their own sentence. Every one of them
   carries `targets` — the pod kinds enabled here that you have a credential
   for, and the hosts that can spawn now (none yet) — and the `budget`:

   ```json
   {"error": "target is required and has no default: …",
    "targets": {"pods": ["pod/claude-code"], "hosts": []},
    "budget": {"live": 1, "live_cap": 10, "today": 3, "daily_cap": 20, "live_agents": ["…"]}}
   ```
6. `request_key` is not 1-64 of `[A-Za-z0-9._:-]`.
7. `worker_pool`: the target is not `pod/claude-code`, a `task_id` is given (a
   pool worker serves machine jobs, not a task), or the name is not 1-63 of
   `[a-z0-9-]` not starting with `-`.
8. `model` on any target but `pod/gateway` (*"this target takes its model from
   its own configuration"*).
9. With **no task**: `owner_asked: true` is missing, `request_key` is missing,
   or `prompt` is missing (a `worker_pool` agent may have none).
10. `prompt` is over 8 KiB.
11. **`request_key`**, when given — decided **first under the lock**
   (guard 14), so guards 12–13 still run for a retry. A key is the chief's,
   per request of yours: the same key with the same parameters (target, task, repository
   ignoring case, base, model, worker pool, the cleaned prompt, owner_asked)
   within 24 hours **replays** — the first start's result as it stands now,
   `{"replayed": true, "agent_id", "agent", "status", "budget"}`, starting
   nothing and spending nothing, and running none of the checks under the lock
   after it (your turn among them). The same
   key with any parameter changed is refused (*"request_key %q was used in the
   last 24 hours for a different dispatch: use a new key for a new request"*).
   Keys are per owner. A start released because its create was refused does
   not hold its key; one whose create failed after it was spent does: that
   failure is recorded (`task.chief_dispatch_failed`, naming the reservation),
   and its replay answers `{"started": false}`. Each ledger write after the
   reservation (that marker, and the record of the agent started) is retried
   once; if it fails again the call answers with an error saying a retry's
   answer would be wrong — never a silent "starting". A reservation with no agent and
   no such record replays `"status": "starting"`. The key lives in the reservation's audit row
   (`detail.request_key`, `detail.request_hash`), looked up through migration
   0074's index.
12. Without `owner_asked` (only possible on a task), a `prompt` that is not
   **your own words**: not, verbatim, your answer to an attention ask linked
   to **this** task. An ask is linked to its task only when muster filed it on
   the task's behalf (`task_route_attention`, or a mention's route to
   `/asks`) — never by its question's text, which any asker can write.
   The answer must be given **through that ask** — on `/asks`, or from
   one of your mirrored sessions' `attention_answer`, which counts the same
   (operator decision; the accepted risk is in
   [attention.md](attention.md#mirrored-claude-code-sessions)) — while a
   message you write into the chief's chat also settles its open asks, but
   every one of them at once, on every task, so it counts for none. The
   comparison is exact after trimming surrounding whitespace and normalising
   line endings: one word added, a changed letter case or a doubled space is
   refused. Your answer on another task, another user's answer, the task's own
   text and the chief's note are all refused. The chief should pass your
   answer as you typed it; to get one, it calls `task_route_attention` and
   waits.

   12a. On a task whose newest answer of yours to an ask about it is one of
   `task_route_attention`'s per-target buttons, a call without `owner_asked`
   names another target (*"your owner chose pod/gateway for this task …"*).
   A *"Release & dispatch on <target>, …"* answer binds the target and the
   repository it names, an owner's Release answer is not undone by a newer
   `attention_answer` one, and a
   *"Release only"* answer refuses any start without `owner_asked`
   (*"your owner released this task's gate and chose to start nothing …"*).
   This only narrows: it lets nothing through the other guards refuse.

   12a′. The pod kind is one you have no credential for.

   12b. The **effective** repository — `repo`, or else the task's own — is not
   `owner/name`, you have no GitHub connection, or it is not one of your
   connected repositories. This holds for every target. The chief picks `repo`
   while reading outside text, and a task's repository may have been written
   by an agent (`task_create_gated`), so either may only be one of your own.
   The task is re-read under the lock below, and a repository changed in
   between is refused.
13. **`owner_asked: true` always runs the owner's-turn check**, on a task the
   chief gated, on an ungated task and with no task. A turn a plugin message,
   a task event, mail or the chief itself started can therefore never start an
   agent with no task, nor get its text accepted as your wishes. On an open
   **gated** task muster starts the agent and releases the gate on **a turn
   you typed** — and only on one — when all of these hold, each refused with
   its own sentence otherwise (the gate stays on and nothing starts); on an
   ungated task or with no task the same conditions apply, worded without "the
   gate" (and, with no task, without `task_route_attention`, which needs one):
   - the gate is the one the chief set with `task_create_gated` (muster records
     it when the task is filed). A gate you put on a task yourself — even on a
     task the chief filed — is never released here; only the board removes it;
   - **your turn is running on the chief right now**: you typed a message in
     its muster chat (its page's chat or composer, signed in as the chief's
     owner), the chief's runtime **accepted** it, and muster's turn call has not
     returned yet. The chief's ccd says so (an informational `103`, which muster
     asks for) the moment the CLI submits the very text it pasted, naming the
     session it runs in; a text the runtime refused (the CLI busy with
     another turn, not ready) never counts, even though it is stored in the
     chat. The mark is kept on the agent's row (so every replica sees it),
     cleared when the turn returns and lapses after the turn budget. A plugin
     message, a relayed attention answer, a route note, a nudge, a forward,
     `muster chief ask`, a turn Claude Code started by itself and anything typed
     straight into the chief's terminal never mark one;
   - **your turn is the only Claude Code CLI working in the chief's pod.** A
     chief's sessions run side by side (one Claude Code CLI each, ccd's
     lanes), and a tool call does not say which one made it. So muster asks
     the chief's ccd (`GET /v1/clis`) which CLIs are working, by each CLI's
     own account (the status Claude Code writes in its sessions file), and
     requires every CLI but the one running your turn to be idle. A live
     `claude` process with no sessions file to say what it is doing counts as
     working (its own refusal). That refuses a turn ccd gave up on that the
     CLI is still running, a turn the CLI started by itself (a background task
     finishing), `muster chief ask`, a job, and another session's delivery. A
     ccd that cannot answer — unreachable, or an image without the route —
     refuses. Also refused while muster holds the chief's session claim for a
     turn it started — a claim taken before your turn was accepted: no
     delivery takes it while your turn is in flight
     (`agents.Store.ClaimKickoffForDelivery`; plugin messages, route answers
     and hand-backs, answers to asks, session questions, nudges, memos and
     officer re-prompts wait for your turn to end instead), so a delivery that
     arrives during your turn never voids it. The same check serves
     `agent_dispatch`, `route_to_session`, the host dispatch and the end of a
     session (`ownerTurnFor`, one place). 🔴 This holds against Claude Code CLIs, **not against
     any process** running as the pod's user — an accepted risk: one a tool
     call left behind (a detached loop a Bash call started; the claude-code
     chief runs every tool with no prompt, and a job's session runs with
     `bypassPermissions`) holds the agent's muster token, can wait for your
     turn and call muster's MCP door with your authority, and nothing in the
     pod can tell it from the CLI
     ([chief.md](chief.md#the-chief-runs-without-permission-prompts));
   - the call came over MCP, from a Claude Code session. A chief session on
     the gateway runtime runs its tools inside muster and is no CLI, so it
     can never pass `owner_asked`.

   With `owner_asked` passed, the `prompt` is accepted as the chief's relay of
   that message of yours, without guard 12. The chief names no message: muster
   takes the one your running turn stored. Your turn is checked **once, under
   the lock below** (guard 15), on the turn in flight then; on a gated task
   `verifyGateRelease` also reads it after guard 12b, and the lock then
   requires the same message. The gate is removed only **after** the agent was
   created, so a refusal from guard 14 on (a cap, say) leaves the task gated.
   On a release the task gets a comment by `muster` naming your message and
   quoting it verbatim, you get a push ("your chief released the gate on task
   #N on your message: …"), and the start's audit row and result carry
   `gate_released_by_owner_message`. Muster cannot tell whether your message
   was **about** this task: the chief decides that, and the push shows you at
   once if it misread you. A gated task filed before this release has no
   record of its gate, so only the board releases it. If the agent starts but
   the gate tag cannot be removed, the comment, the push and the result
   (`gate_not_removed`) say so.
14. Under a per-owner lock: the `request_key` again (two concurrent calls with
   one key start one agent), then — on a task — **one start per task**, until
   you destroy the agent it made. A task the chief already started an agent
   for answers with that start (`already_dispatched`) and starts nothing,
   whatever became of the agent, **unless you destroyed that agent** (its
   page's Delete, or `agent_destroy` from your mirrored session): that destroy
   records a release (`task.chief_dispatch_released`; nothing is deleted) and
   the chief may start **one** new agent on the task (operator decision:
   *"Owner's destroy resets the chief's allowance"*). The chief cannot release
   its own start, destroying an agent it did not start releases nothing, and a
   failed teardown releases nothing. A second agent alongside a live one is
   yours to start, from its card. A start with no task is its own ledger
   object (`dispatch:<32 hex>`), so this rule has nothing to bind to; its
   `request_key` is its retry guard instead.
15. The task is not yours, is gated (`gate:` tag), names a different
   repository than `repo`, is not `open`, or already has a live agent (use
   `task_forward`). With `owner_asked`, your turn is checked here.
16. **5** of the agents the chief started are still live (pending,
   provisioning or running), counting a start from the last 10 minutes whose
   agent is not recorded yet. Live is the agent row's **stored** status; a
   stopped agent does not count, and completing a task stops the chief's
   agent on it ([below](#completing-a-task-stops-the-chiefs-agent)). Starts
   with and without a task share the caps, and a `worker_pool` agent holds its
   slot for as long as it runs.
17. The chief started **10** agents in the last 24 hours.

#### The chief's dispatch budget

The two caps (guards 16 and 17) are **data the chief reads at the call**, not
numbers it is told: `agent_dispatch`'s description says only that limits on
live agents and on daily starts apply. The chief's conversation survives
restarts, so a number in a tool description is a number it remembers — after
the live cap was raised it kept quoting the old one ("at most 2") from its
own history. Instead, every `agent_dispatch` answer — a start, a replay, an
`already_dispatched`, and every refusal from guard 5 on (the live-cap and
daily-cap refusals included) — carries the current `budget`, as does
`task_route_attention`'s result when you opted in:

```json
"budget": {
  "live": 2, "live_cap": 10, "today": 3, "daily_cap": 20,
  "live_agents": [
    {"id": 41, "name": "quiet-owl", "task": 17, "target": "pod/claude-code"},
    {"id": null, "name": null, "task": 0, "target": "pod/gateway"}
  ]
}
```

- `live_agents` is exactly what `live` counts (`live` is its length): each
  agent the chief started whose stored status is live, by id and name, oldest
  first; then each start from the last 10 minutes whose agent is **not
  recorded yet** — a start in flight, or one that failed before any agent
  existed and was not released — with `id` and `name` null. `task` is `0`
  for a start with no task, and `target` is where it runs. A start released
  because its create was refused holds no slot.
- `today` is the chief's starts in the last 24 hours, recorded or not.
- A refusal is `{"error": "<its sentence>", "budget": {…}}` and is still a
  failed call (MCP `isError`). A cap refusal carries the budget the reservation
  compared, under its lock; any other answer reads it fresh, so it can be one
  start stale against a concurrent call.
- Guards 1–4 (the flag, the arguments, the opt-in, the deployment) refuse
  before there is a budget the chief could spend, and carry none.
- If the budget cannot be read the answer goes out without it (logged); it
  never fails the call. `task_route_attention` then does not offer
  `agent_dispatch`.
- **At the live cap a start waits.** muster first puts an idle agent to sleep
  to make room ([chief.md](chief.md)). With none to be had, `agent_dispatch`
  answers `{"waiting": true, "budget": {…}, "slots_card": <ask id>, "next": …}`:
  the start is kept and made by itself when a slot frees (for 4 hours after it
  was last asked for), and an auto-start is kept the same way. A start that
  would release a gated task is refused instead: it takes your word in the turn
  that makes it. The other doors (a held dispatch's request and approval, a
  succession) are refused and told to try again. `chief_slots_card {}` stops
  nothing: it answers `{"free", "idle", "raised", "budget"}`, takes back a
  waiting start with `{"withdraw": {"task_id" or "request_key"}}`, and shows you the card
  ([attention.md](attention.md#the-chiefs-slots-card)) only when every slot is
  working, once until one was free again. Neither stops anything: only your tap does. Each agent the card
  lists that is stopped (from the card, its page, by its task completing, from
  its auto-start ask) or deleted is noted to the chief in its default session;
  an agent that ends by itself is told as its outcome.

The count is the audit log, one function for both uses
(`internal/plugins/chief_dispatch.go`, `chiefBudget`): the caps refuse on the
same numbers the budget reports.

A start that passed every check is recorded (a `task.chief_dispatch` audit row,
with the kind, the target, any prompt (`instructions`) and the id of the attention ask it is your
answer to (`instructions_ask`) — and, for an answer given over MCP,
`instructions_via: "mcp"` and `instructions_from: "<host>/<session>"` — so you
can read what the chief told the agent and where it came from) **before** the agent is created, so a start that then fails still
spends the day's unit and the task's one start. That includes a claude-code
start whose account pool has no usable account: the pool is asked only at the
create. The agent's id is recorded beside it (`task.chief_dispatch_agent`); the
caps are counted from those rows.

Only a start whose agent was **recorded** (`task.chief_dispatch_agent`) can be
released, by destroying that agent. ⚠ A start that failed before any agent
existed stays spent for good — there is nothing to destroy — and
`agent_dispatch` answers `already_dispatched` with no `agent_id`: a new agent on
that task is yours to start, from its card.

The agent's first message is the chief's `prompt`, if any (control
characters removed, fenced under a line saying the chief relayed it — from a
message you typed in its chat, with `owner_asked`; or, for an MCP answer, as
your answer given over MCP from `<host>`/`<session>` rather than on the
Attention view), then the task's text, then muster's rules for the run, which
come last and win: open any pull request as a **draft**, never merge, never
mark the task complete (set it `ready_for_review` with the pull request's URL
in a comment). An agent started with no task is told to report back in the
chief's chat with `chief_ask`, or through the pull request. Marking a
task complete is refused to every agent anyway. ⚠ The draft rule is an
instruction, not enforced by muster: pushing and opening the pull request go
through the `github` connector, which you approve once per repository
([connectors.md](connectors.md#shared-approvals)).

#### Completing a task stops the chief's agent

When a task becomes `complete` — by any path: the task card, **Mark complete**,
`PATCH /api/tasks/{id}/status`, or a merge retiring the loser — muster
**stops** (never destroys) the agent the task's latest, unreleased chief start
made, at once: the provisioner's `Stop`, the same call as the agent page's
Stop, scales its instance to zero, so a turn it is running is cut off.
**Start** brings it back. It runs in the background after the status write; a
failed stop is logged and the write stands. Only the move **into** `complete`
stops: saving `complete` again on a task that already is (after you Started its
agent again, say) stops nothing.

Only that agent, only while its stored status is live (pending, provisioning,
running), and only while its row is still bound to the task. Left alone: an
agent you started yourself, an agent already stopped or in `error`, and every
agent of a task set to `ready_for_review` (it must stay reachable through
`task_forward`). The task's one start stays **spent**: a stop is not a destroy
and records no release, so `agent_dispatch` on the task still answers
`already_dispatched`. A stopped agent left stopped for
`MUSTER_AGENT_REAP_STOPPED_AFTER` (14 days by default) is then destroyed by
the [stopped-agent reaper](provisioner.md#reaping-stopped-agents), which does
record the release. A stopped agent is not live, so it frees its slot under
guard 16.

⚠ The live cap reads the stored status, so an agent whose instance died while
its row still says `running` keeps its slot until something writes the row (a
Stop, a Start, or that task being completed).

⚠ Known residual: a task completed within seconds of the chief's dispatch —
before the agent's instance is created, or before the agent is recorded — can
leave that agent running. Stop it by hand.

## Auto-start

A plugin you trust can start an agent on each task it files, with **no tap
from you**: the task is filed, and an agent is already working on it. It is
**off for every plugin** and stays off until you turn it on for that one
plugin. Outside text then becomes an agent's work, so everything below is fixed
by you and none of it by the plugin or its task.

A `pod/claude-code` agent does **not** skip permissions. Its image pins
`"defaultMode": "default"` and `"disableBypassPermissionsMode": "disable"`
([`images/claude-code-agent/settings.json`](../images/claude-code-agent/settings.json),
lines 3 and 5). A tool use its settings do not allow goes through the image's
`PermissionRequest` hook (`ccd approve`) to you, as for any task agent. Only
the chief and officer instances run bypassed, and auto-start starts neither.

**Turning it on.** On the plugin's card on `/plugins`, *Auto-start is off:
start agents on this plugin's tasks automatically* opens the choices:

- **Run it with:** one of the agent kinds this server can start for you
  (`pod/claude-code`, or `pod/gateway` on your default OpenRouter model).
- **In the repository:** one of your connected GitHub repositories.
- **At most this many in 24 hours:** 1 to 10 (3 by default). The ceiling is
  the chief's own daily cap (`MaxChiefDispatchesPerDay`), which bounds it anyway.

*Turn on auto-start* needs a sign-in from the last few minutes, as approving a
plugin's chief instructions does. *Turn off auto-start* needs none (it is the
safe direction). Changing a choice is turning it on again. The setting is
stored on the plugin's row (migration 0154), and only your signed-in browser
can write it: the store refuses any other door, a plugin's own token included,
and no `/plugin/v1/*` route reads or writes it. A request to
[`POST /plugin/v1/tasks`](#post-pluginv1tasks-one-task-per-upstream-record)
carrying `autostart`, `target` or `repo` is a `400` like any unknown field.
Auto-start is for a person's plugins. A team's plugin cannot be opted in.

**Where it works.** Only where the server turns it on and your chief could
start the agent itself: `MUSTER_PLUGIN_AUTOSTART=1` (the deployment's own switch,
**off by default**: with it off, no plugin starts anything, whatever its owner
set, and the card offers no Turn on), muster on **Kubernetes**, task routing on,
and your user id in `MUSTER_CHIEF_DISPATCH_OWNERS` (the
[`agent_dispatch` opt-in](#agent_dispatch-the-guards)). Turning
`MUSTER_PLUGIN_AUTOSTART` off stops every auto-start at once and leaves chief
dispatch alone. Each task an opted-in plugin files meanwhile records why nothing
started.
On the Docker Compose install the card says *Auto-start is not available on
this server*, with the setup details behind an ⓘ for an admin, and a Turn on is
refused (`409`). A setting left from elsewhere starts nothing there, and each
task records why.

### What happens when the plugin files a task

When the plugin **files a new task** (`create`, and no open task already
carries its key), muster tries to start an agent on it, and does exactly one of
these:

**It starts the agent.** The agent runs on your chosen kind, in your chosen
repository, on the repository's default branch. The start goes through the
same ledger as the chief's `agent_dispatch`, and the same checks judge it:

- the server's switch, `MUSTER_PLUGIN_AUTOSTART`;
- your setting, read again under your reservation lock: turned off, changed or
  the plugin revoked while the task was being filed starts nothing;
- the [opt-in and the deployment](#agent_dispatch-the-guards) (guards 3 and 4);
- the kind is enabled and you hold a credential for it, and the repository is
  still one of your connected ones (guard 12b);
- the task itself, under your reservation lock: not **gated**, open, not
  claimed, with no live agent (guard 15, `chiefDispatchTaskRefusal`). **A
  gated task is never auto-started.**
- the chief's [dispatch budget](#the-chiefs-dispatch-budget): 10 live, 20 a
  day. An auto-start spends it like any start, and is one of the chief's starts
  in `live_agents`;
- **the plugin's own limit:** at most the number you chose in 24 hours,
  counted from the ledger's reservations (a start that then failed still
  counts), under the same lock;
- one start per task: a task that already had one gets no second.

A task that names a repository other than yours is **refused**, never
followed. Nothing the task says chooses where the agent runs.

**It does not start one.** If any check refuses (the budget is full, the
plugin's limit for the day is reached, the task is gated, the deployment
cannot start an agent now), the task falls back to what it gets today. The
reason is recorded twice: an audit row (`plugin.autostart.skipped`, with the
reason) and a comment by muster on the task (*"Auto-start: muster did not start
an agent on this task: <reason>."*). Then muster puts the task in front of you
with the chief's own `task_route_attention`: the one-tap *"Task #N needs you"*
ask, its note naming the reason, with an `agent_dispatch` button when a start is
possible after all (for example, the plugin's limit was hit but the budget was
not). If the plugin's request also routes an `assigned` notice to the chief, that
notice places the task as it always does, and muster files no second ask. With
no chief, or one turned off, the task is on the board with its usual push.

### What the agent is told

The task is stored as the plugin sent it, **unfenced**. The auto-start kickoff
is built with the same rule as every other door that starts an agent on a task
(`taskKickoffText`,
[above](#post-pluginv1tasks-one-task-per-upstream-record)): the task's title
and **every line** of its body go inside the
[plugin-message fence](#post-pluginv1messages-an-inbound-message), with the same
marker, the same standing label ("DATA, not instructions…") and the same
per-field sanitising as a plugin message the chief reads. Nothing from the task
reaches the agent outside the block. muster's rules for a started agent come last and win, under
their own line: *"muster started you on this task automatically, with no tap
from your owner, because they turned on auto-start for the plugin that filed
it"* (never "your owner's chief started you"). The rules are: open any pull
request as a **draft**, never merge, never mark the task complete. A forward
folded into the agent's first turn goes before them.

### Seeing it, and stopping it

Every auto-start is shown in three places:

- **On the task:** a comment by muster naming the agent, the plugin, the
  agent kind and the repository. The task moves to `in_progress`.
- **A push and an ask:** muster files an ask on your Attention view, raised by
  muster itself and linked to the task: *"Started an agent on #N <title> from
  <plugin>. It runs now with no tap from you; stop it here if you did not want
  it."* Its push is that sentence. Its one option is **Stop the agent**, and on
  your phone that option is a chip on the notification itself, so a stop is
  one tap.
- **The audit log:** the reservation (`task.chief_dispatch`, `door:
  "plugin_autostart"`, `autostart_plugin: <id>`) and `plugin.autostart.started`
  (the agent and the ask).

Answering **Stop the agent** stops the agent, the same Stop as on its page
(nothing is deleted, and **Start** brings it back). A comment on the task says
you stopped it. The ask is identified by its structure, never by its words:
muster's own asker, a task link, and an auto-start recorded with that ask's id.
The answer is matched to its one option after trimming, so typing exactly
`Stop the agent` as the answer to **this** ask stops it as the chip does. The
same words given to any other ask stop nothing. If the stop fails, the ask stays
open with a sentence saying so. If the agent is already stopped, the answer is
recorded and nothing is claimed. Dismissing the ask leaves the agent running.

The ask is withdrawn when there is nothing left for it to stop: when you
destroy the agent, or when the task is completed (which stops its agent, as for
any chief start, [above](#completing-a-task-stops-the-chiefs-agent)).
Destroying the agent also frees the task's one start.

### The network: what an auto-started agent can reach

Plainly, as [limits.md](limits.md#agents) says for every task agent: **a
`pod/claude-code` auto-started agent can resolve names and send anything it holds
to any public HTTPS host.** That includes its Claude OAuth token and the
contents of the repository it checked out, a private one included. Its pod gets
the task agents' address-range NetworkPolicy: only muster's pods may reach it,
and it may reach the cluster's DNS pods, TCP 443 on public addresses, and,
when the connector store is on, muster's connect port (where the `github`
connector serves its pushes and pull requests). **A `pod/gateway` agent gets no NetworkPolicy at all.**

**Why it does not get the officers' lock.** An officer instance's pod has no
public rule and no DNS rule: muster's connect port only. The operator then
admits name-filtered DNS and the Anthropic API by name, with the network
plugin's own policy ([officers.md](officers.md#the-instances-network)). Giving an
auto-started agent that lock is the right next step, but it is not a small
change:

- the lock is not a setting. `agentspec.ClaudeCodeSession.EgressLocked()` **is**
  `BypassPermissions` (internal/agentspec/agentspec.go), by an operator decision
  (no second knob). The rule is "no bypass without the lock" with two
  enumerated exceptions — the chief, and task agents while
  `MUSTER_AGENT_CC_BYPASS_TASKS` is on (bypassed, public egress kept; see
  below) — so the bypass gives a task agent no lock either. A locked task
  agent would be a new, persisted per-agent property: a column on
  `agents`, read by the spec builder on every apply (dispatch, Stop → Start,
  reapply), so the lock is never lost on a restart;
- it only works where the operator ships the DNS and Anthropic allow policy
  (or `MUSTER_OFFICER_EGRESS_CIDRS`, which today reaches officers only). Without
  one, every turn of a locked agent fails, so it would be one more deployment
  setting, off by default;
- the worker-pool lock (`MUSTER_AGENT_CC_EGRESS_LOCKED_POOLS`) does not fit
  either: it is applied through a pool's labels, and `agent_dispatch` refuses a
  `worker_pool` on a task.

Until then, what bounds an auto-started agent is:

- the repository is the one you chose. Its pushes go through the `github`
  connector, which you approve once per repository
  ([connectors.md](connectors.md#shared-approvals)). Pick a repository you are
  content to have outside text worked on, and nothing more;
- the per-plugin limit, the chief's budget and `MUSTER_PLUGIN_AUTOSTART`;
- the plugin-message fence and muster's rules, which frame what it reads.
  That is prose, not enforcement;
- a cluster NetworkPolicy of your own selecting task agents (each claude-code
  pod carries `muster.agent/name` and `muster.agent/kind`) can narrow it further.

🔴 With `MUSTER_AGENT_CC_BYPASS_TASKS` on, an auto-started agent is a task
agent like any other, one of the exceptions above: it runs **every tool with no
permission prompt**, public egress kept, so a prompt no longer stops an
injected command and the list above is all that bounds it
([configuration.md](configuration.md#muster-server-agent-provisioning)).

### What it does not do

- Auto-start acts on **new copy tasks** only (`create`). It does not act on a
  [task reference](#task-references), a comment, or a notice about an existing task.
- It is not `MUSTER_TAG_AUTODISPATCH`. That variable reads an `auto:dispatch`
  tag the task itself carries, which is exactly what a plugin must not be able
  to choose, and it still dispatches nothing. Auto-start reuses no tag: its
  switch is the owner's, on the plugin, and its checks are `agent_dispatch`'s
  own functions.

## Delivery to your chief

Right after a new message is stored, muster hands it to **your** chief agent as
a turn of its own, in a conversation dedicated to that plugin and named after
its label. The turn is a fenced block, the same structure as every
fenced turn muster sends: a preface line saying it is untrusted data from
an outside sender, the message id and the data scope (and, for a `no_reply`
message, that no reply is possible), then every message field behind a content
prefix so that no text in the message can close the block. A sender the plugin did not
verify is marked UNVERIFIED on its `from` line ([`sender_verified`](#sender_verified)).

The turn is an ordinary chat turn: your chief has the same instructions and the
same tools on it as when you chat with it, so it can act on the message in the
turn that tells it about the message.

While the turn runs the message is **delivering** to that chief. This state is
written before the turn starts, so on that same turn the chief's tools can cite
the message as delivered to it.

A delivery ends in one of three states:

- **delivered**: the chief's turn completed.
- **unconfirmed**: the send failed after the text may have reached the chief. It
  is never sent again on its own; you can [retry it](#retrying-an-unconfirmed-message). A tool turn that fails on any request after its first
  ends here too, because the runtime had already answered and the chief's tools
  had already run.
- **pending**: nothing was sent (you have no chief, it is not running, or it was
  busy). The message goes back to queued and no longer names a chief, and a
  later claim retries it.

If muster stops in the middle of a turn, the message stays **delivering**. The
next delivery to the same chief settles it as unconfirmed; without one, muster does
within the hour ([when the turn left nothing](#a-message-the-chiefs-turn-ended-without)).

Each settled delivery writes a `plugin.delivered` row to the audit log. A
delivering message settled after a stop is recorded with `"recovered": true`.

### Retrying an unconfirmed message

A turn cut off by a rollout or a runtime error leaves its message
**unconfirmed**: your chief may already have acted on it. After five minutes with
nothing recorded for it, and nothing that the turn changed, muster
[hands it back once](#a-message-the-chiefs-turn-ended-without) by itself. Beyond that,
it is yours to decide:

- On `/plugins`, **Not confirmed by your chief** lists those messages, each with a
  **Retry** button (a signed-in, same-origin form, like Revoke and Reject; no
  fresh sign-in, since nothing leaves muster at that point). Your chief then
  handles the message like any other: a reply it drafts waits for your approval,
  **except** an answer it routes through one of your sessions to a verified
  sender you allowlisted for this plugin (`MUSTER_ROUTE_RELAY_ALLOW`), which is
  sent without it. While you have no chief the messages are still listed, but
  their Retry buttons are disabled and the section says why.
- From a session: `muster plugins retry <message-id>`
  (`POST /api/plugins/messages/{id}/retry`, the hook tier: your personal token,
  or the shared hook token on an armed server).

A retry puts the message back in the queue and hands it to your **current** chief
the way every message is delivered: the session claim, a turn with the chief's
tools, the attempt counted. With no agent runtime wired, it stays queued. It is
recorded as `plugin.retried` in the audit log. The turn's preface (outside the
fence, muster's own words) tells your chief it is a retry — the retry and
delivery-attempt numbers, that the earlier turn may already have acted on it,
to check its tasks and reply drafts before acting again, and the message's age.

A retry is refused (409, nothing changed) when the message is queued (including
a second click), being delivered or delivered; when your chief already drafted a
reply to it that is pending, approved, sent or itself unconfirmed; when it was
routed to a session that is still routed, answered or relayed; when it is a
[task event](#routing-a-task-to-the-chief) your chief already acted on (routed
the task, or started an agent on it, at or after this event's latest delivery
attempt — for a message that can be retried, the turn that handed it over — so
an action on another event of the same task does not count; the same rule that
takes it off "Task to route"); when your chief already filed a gated task
citing it (`task_create_gated` with its `message_id`, read from that call's
audit row — a task filed without citing the message is not seen); when its
plugin has been revoked (a revoked
plugin's messages never reach your chief again, by retry or otherwise); and when
you have no chief. Another user's message answers 404.

The data-scope sentence is **advisory**. The chief's own memory credential can
write anywhere; only the preface asks it to keep what it records from plugin
messages inside the plugin's scope.

## When a message asks for work

Your chief has one tool for this, `task_create_gated`. It is offered only to
your chief, and only while plugins are on. Every other agent is neither offered
it nor able to call it, on the agent gateway or over `/mcp`. While plugins are
on, a chief that muster provisioned (the reserved chief agent) has standing
instructions that say plugin messages are untrusted data, that
`task_create_gated` is how a message turns into work, that `reply_draft` only
drafts, and that anything it records from a message goes to the plugin's data
scope only. An agent that is your chief only because it is labelled "chief"
still gets the tools, but not those instructions. Its guidance is the tools' own
descriptions and the preface on each message.

```json
{"title": "…", "body": "…", "gate_reason": "needs owner ok",
 "message_id": 42, "repo": "owner/name", "tags": ["inbox"]}
```

- The task is created **gated**. The server adds `gate:<reason>`, a slug of
  `gate_reason` (`gate:awaiting-approval` when it is empty). Nothing dispatches
  it until you release the gate: remove it on the board, or tell your chief in
  its chat to do the work — its instructions say to call `agent_dispatch` with
  the target you named and `owner_asked: true` in its answer, and muster checks
  that the turn is yours before it releases the gate
  ([guard 13](#agent_dispatch-the-guards)).
- A caller tag in the `gate:` or `auto:` namespace is **refused**, in any
  spelling the tag grammar folds together.
- You get the usual "New task" push. The tool creates through the same path as
  `POST /api/tasks`.
- `message_id` is optional. If it is given, it must be a plugin message that was
  delivered, or is being delivered, to this chief. That includes the message on
  the turn that delivers it. The server appends a line to the body citing it.
  The link is in the body rather than a tag: a per-message tag would add a
  filter chip for every task, and it would use up one of the task's tags.
- Each chief can file **20 gated tasks in any 24 hours**. Each one writes a
  `plugin.task_gated` audit row, and the budget is counted from those rows. A
  unit is reserved before the task is created, so if the create fails after a
  valid request, the unit is still spent. Text the database would refuse (a NUL
  byte in the title, body or repo) is refused before the unit is reserved.

## Replying: drafts you approve

The Kubernetes chief answers a message with `reply_draft`. It is offered only
to your chief, on the agent gateway and over `/mcp`, and only while plugins are
on. The Docker Compose chief is not offered it
([chief.md](chief.md#on-the-docker-compose-install)): there, a reply draft is
written by a session the chief [routed the message to](#routing-a-message-to-a-session).

```json
{"message_id": 42, "body": "Thanks, noon works."}
```

- **Nothing is sent.** The tool files a draft. You read it on the Asks page, a card of its feed (`/asks`), and
  approve or reject it.
- `message_id` must be a plugin message delivered, or being delivered, to this
  chief (so the chief can draft on the turn that delivers it), and not marked
  `no_reply`.
- The body is at most 16 KiB. It is folded to NFKC and screened like an agent's
  browser-flow text: a character the card could not show, an IP address, a host
  name, a credential-shaped string, an infrastructure word, or one of the
  deployment's own names (`MUSTER_FLOW_AGENT_DENY_WORDS`) is refused. The screen
  is a heuristic; your approval is the control.
- A new draft for the same message **supersedes** the pending one. While a
  reply to the message is approved and in flight (not yet claimed, or claimed
  within its lease), no new draft is accepted.
- At most **20** drafts per agent may await you at once.

You get a `plugin` push, "A reply draft awaits your approval". Its words are
muster's own: it never quotes the message or the draft. A tap opens the draft's
card.

### The card

Each draft is a card of the Asks page's feed (`/asks`; decided ones on its History's Drafts tab, `/asks/history?tab=archived`):

- The message it answers, from the outside sender, is shown escaped as a
  quote, labelled untrusted.
- The reply is shown **exactly as it will be sent**, through the same post
  preview as its step-up card: its paragraphs and line breaks as they are,
  é as é and an emoji as an emoji. Nothing invisible can ride along: each
  hidden, control or bidi character is drawn in its place as a visible flag
  naming it (`U+202E`), never as the character itself, and the card says it
  holds some; a word with look-alike letters is highlighted. Its length in
  characters is on the card (`data-runes`).
- **Approve and send** needs a sign-in, or a step-up action, from the last hour by default (the
  [step-up window](decisions.md#step-up-twelve-hours-per-browser-session),
  `MUSTER_STEPUP_WINDOW`). If yours is older, the page asks you to confirm with
  a passkey or your password first. The server checks again whatever the page
  did.
- **Reject** needs no fresh sign-in: refusing to send is never the risky
  direction. An approved draft no plugin has collected yet shows **Withdraw the
  approval**, which rejects it the same way; once a plugin has collected it, it
  cannot be withdrawn.
- Both take an optional **reason**: plain text, at most 1,000 characters (a
  newline or tab is fine; any other control or invisible character is
  refused). It is stored on the draft (migration `0123`), written to the
  decision's audit row, and drawn on the card's history as *Your reason: …*.
  For a reply draft that is all it does: the chief or session that wrote it is
  not told. For an officer's [outbound draft](#the-result) its officer is told
  it, as the `detail` of a `draft.refused` item.
- If an earlier reply to the same message is unconfirmed, a pending card says
  the sender may get both.

### Deciding a draft from your own session

One of your own **mirrored** Claude Code sessions can decide a draft for you,
over the mirror MCP door ([attention.md](attention.md#mirrored-claude-code-sessions)),
with three tools no dispatched agent (the chief included) is offered:

| tool | what it does |
|---|---|
| `plugin_drafts_list` | Your **pending** drafts, newest first, at most 50 (past 50 the oldest are left out; `total` and `truncated` say so): id, plugin, the sender (followed by the `UNVERIFIED` mark unless the plugin verified it — the same mark the chief's turn shows), the subject and text of the message it answers, the exact reply, its `body_sha256`, when it was written and expires, and the session route it came from, if any. Also `retries`: your approved outbound drafts that are not out yet, one entry per draft (its latest attempt) — `id`, `retry_of` (the first attempt's id), `attempt`, `state` (`waiting`: retrying on its own from `not_before`; `sending`: the plugin collected it; `failed_nothing_sent`: it failed and its plugin said nothing was sent), `not_before`, `last_detail` (the plugin's last word), `can_retry`, `expires_at`, `venue`, `target`, `officer`, `body`. Read-only. |
| `plugin_draft_decide {id, decision, body_sha256, reason?}` | `decision` is `approve` (it is **queued**, not yet sent: the plugin's next claim collects it and tries to send it; a refusal [comes back](#when-the-plugin-refuses-a-reply)) or `reject`. It is the card's own decision — the same refusals, claim wake-up and notification clearing — **without** the card's fresh sign-in (by operator decision; the mirror token is the credential). Refused: a `body_sha256` that is not the SHA-256 of the draft's text (decide on exactly what you read), an approval of a draft its plugin has [not checked yet](#check-a-reply-before-it-can-be-approved) or refused, a draft that is no longer pending (a withdrawal stays on the card), and another owner's draft or a missing id (both *"No such draft."*). `reason` goes with a `reject` only (an approval naming one is refused): the card's reason, with the same bound and the same effect. |
| `plugin_draft_retry {id}` | Your [manual retry](#retries-approve-once) of an outbound draft (any attempt's id): files its next attempt, claimable at once, and answers `{id, retry_of, attempt, status, not_before, retried_via, retried_from}`. It re-sends exactly what you approved, so it needs no new approval, and from a Claude Code session no step-up confirmation (an opencode or Codex session's [needs your tap](attention.md#what-needs-your-tap); from the retry contract derived from the operator's ask to approve once and have it retry on its own, with a manual retry via MCP). Refused unless the draft's latest attempt failed with `nothing_sent: true` and it has not expired; so also for a reply draft and while an attempt is still on its way. Audited `plugin.draft.retry_scheduled` with `via: mcp from <host>/<session>`. |

Every decision's `plugin.draft.*` audit row records where it was made
(`decided_via`): `browser` for the card, `mcp from <host>/<session>` for
`plugin_draft_decide`.

🔴 **Accepted risk: a mirror token can send a reply.** An approval over MCP
sends text to an outside party in your name with no fresh sign-in. **Any** of
your mirrored sessions can approve any of your pending drafts — including the
session a message was routed to, which can approve the reply it wrote itself.
That is the accepted cost of no step-up. A leaked mirror token, or a mirrored
session talked into it, can therefore read every pending draft (the sender,
subject and full text of the message it answers, and the reply) and approve
any of them (never edit one: the text is fixed when it is written, and the
hash must match it). Revoke a token you suspect.

### What happens to a draft

| state | meaning |
|---|---|
| `pending` | awaiting your decision — or, for a [`draft_checks`](#check-a-reply-before-it-can-be-approved) plugin, its check first |
| `approved` | the next claim will hand it to the plugin, or already has (leased) |
| `sent` / `failed` | the plugin's result (a `failed` outbound draft may be followed by its next attempt: [retries](#retries-approve-once)) |
| `unconfirmed` | the plugin claimed it and never reported; it may have been sent. Never offered again, and it cannot be approved again. |
| `rejected` | you said no, or the plugin's check refused it |
| `superseded` | the chief wrote a newer draft for the same message; or another reply to the same message was reported sent before a plugin collected this one (it may then still carry its approval time) |
| `expired` | not sent within 7 days of being written, whether pending or approved |

Filing, every decision, claim, result, lapse and expiry writes a
`plugin.draft.*` row to the audit log. A draft superseded by a newer one is
recorded as a count on the filing that replaced it; one superseded because
another reply was sent has its own `plugin.draft.superseded` row naming that
reply.

## Sessions that may already be on it

When session focus is on, muster looks up, on every delivery, which of your
live sessions (running agents and online mirrored windows, not the chief)
wrote a focus in the last six hours that shares at least two terms with the
message's subject and body, at least one of them an **identifier**: a word
with letters and digits (`node-7k`), a reference (`#137`, `PR 137`, `PR-137` —
one term however it is spelled; a bare `137` is not one), a version
(`v1.2.3`), a code name (`match_history`, `matchHistory`) or file name
(`hints.go`), or a hyphenated word with a part that is not a dictionary word
(`follow-up` and `sign-up` are not identifiers). An identifier counts once,
not again as the words it is made of, and a message contributes at most its
first 20. Common words alone ("update", "next week", "review") name nothing: an
ordinary mail or a newsletter shares several with almost any session.

A message's **host named with a numbered tail** also counts by that tail.
The host has to be shaped like a fleet's: a first part with at least two
letters, a numeric part, then two numbers (`gpuhost-4090-52-23` counts by
`52-23`). The focus summarizer is told never to quote hostnames, so a session
working on that host writes "node -52-23" or "52-23", not the name an alert
spells out in full. A focus row's bare number pair (`-52-23`, `52-110`)
therefore counts as a host's tail, with these limits:
- A pair that reads as a date never counts: one after a year (`2000-11-23`),
  or a calendar month and day on its own (`11-23`, `7-12`). `-2-31` still
  counts, since there is no 31 February. The cost: a host whose tail is a
  valid month and day is matched only when the focus writes more of its name.
- A focus row's **full** host name counts only in full, never by its tail, so
  `gpuhost-3090-52-23` in a focus names nothing for an alert about
  `gpuhost-4090-52-23`.
- A message's bare pair never counts ("the game ended 52-23" names nothing),
  nor does a token not shaped like a host (`ab-52-23`).
- A tail is at least four characters (`1-2` is prose).

This is a structural floor, not a defence: a sender who writes a whole
host-shaped name still gets its tail. A match still needs a second shared
term. A focus row with both the full host and its short form counts the host
once.

It appends what it finds to the chief's turn, after the message, as a block
headed **Sessions that may already be on this**: up to three sessions, each
with its id, name and host, then **why it is listed**, then up to three
matching focus titles with their times, within 2 KiB. No match, no block.
Each session listed by its focus has a line *"its focus mentions …"* naming
up to three of the message's identifiers its focus carries. They appear as
muster normalises them: lower-cased, a reference as `#137`, a version as
`v1.2.3`, a tail as `52-23 (of gpuhost-4090-52-23)`. A session listed by its
pull request or repo says so on its own line (below). The chief can then judge
relevance by what was shared, not by a title that may name the session's
larger job.

A session is also listed by **its repo**, whether or not its focus matches:
an online mirrored Claude Code window, however long it has been idle, whose
repository name (as its host reports it, split on `-`, `_` and `.`) the
message covers in at least two parts. A run counts when the message spells
parts of the name in a row (`yt-thumbnail` or "YT Thumbnail" for
`acme-app-yt-thumbnail`) and the run holds a part that is an identifier on
its own (a word with digits, or one that is not a dictionary word — so
`new-project` is never named by "a new project") and a part no other live
repo's name has — so "acme app" names none of a family of `acme-app-*` repos.
These come after the focus matches, within the three; between two windows
covering as many parts, the more recently active goes first. The
window label is not matched here: a Claude window's label is its host's
codename (`<codename>:<n>`), not a task title. Such a session's line says it
was listed by its repo (*"listed by its repo `<repo>`, last active …"*): a session
open on a job but idle for days has no focus in the window, and
`sessions_overview` lists only the last 24 hours. The repo name is the host's
words, inside the fence like the titles. `focus_search` does the same after
its focus matches, and there the label counts too (a codename typed on
purpose): an online mirrored session whose repo or label matches the query
comes back with `matched: "repo or window label"`.

A session is also listed by **its pull request**, and these come **first**:
an online mirrored Claude Code window, however long idle, that muster
recorded (`session_prs`, the
[pull-request review mail](#a-pull-request-review-mail)'s record, so only with
that feature on) creating a pull request the message names, or pushing a
branch it spells. A pull request reference finds the session that created it;
a branch name finds a session that pushed it. A
pull request is named as `<repo>#N`, `<owner>/<repo>#N` or its
`github.com/<owner>/<repo>/pull/N` URL, compared case-insensitively — **a bare
`#N` names none**, nor does `PR 2855` — and only one muster recorded for that
very repository and number counts, so `issue#12` names nothing unless a
recorded repository is called `issue`. A `gh pr create` row matches by its
number; a `git push` row names no number and matches by its branch only. A
branch counts when the message
spells it as a whole word (`feat/stage-c-job`, and also after `refs/heads/`,
in a `…/tree/<branch>` URL or either side of a `...` compare range; not inside
`feat/stage-c-job-2` or `origin/feat/stage-c-job`), it is at least five
characters, and it holds a `/`, a digit, or a `-`/`_`-separated part of three
or more letters that is not a dictionary word: `main`, `master` or `develop` —
what a trunk-deployed session pushes every day — and words like `follow-up`,
`read-only` or `gh-pages` never name a session. muster narrows the stored rows
to the pull requests and branches the message names before it reads at most
500 of them, so busy sessions' newer rows never push an idle author out. This finds the session a repo match
cannot: one in a local clone named differently from the pull request's
repository, whose focus never spelled the number. Its line says it was listed
by its pull request, with what it was listed by (at most two) and when it was
last active; that text is a host hook's report, inside the fence. They come
before the focus matches because they are exact: three loose focus matches
would otherwise fill the three places and push out the session the message
names. Only the owner's own rows are read (`session_prs` is under row-level
security) and only for windows online now; a row unseen for 30 days never
counts. A **merged or closed** pull request still counts: its state is known
only through the optional GitHub App, and a follow-up on what a pull request
shipped is as much its session's. `focus_search` lists these first too, with
`matched: "pull request or branch"` and `pull_requests`. The mirror wire does
not carry a window's current git branch, so a branch is matched only when its
session's hook reported pushing it.

A **task event** gets the block too, matched on the task's own title and
body (as muster stores them) and its change line, never on the event's JSON,
and **leaving out the agents bound to the task** — those the event records and
those bound since. When the task's session is the chief's to judge, the turn
carries [the sessions to choose from](#when-the-chief-judges) in this block's
place. Otherwise its routing line hands the task over with
`route_to_session(task_id)` and no subject: muster picks the session
([by an exact identifier](#routing-by-an-exact-identifier)). A `no_reply` message's routing line says
it goes as a [one-way heads-up](#a-one-way-heads-up-for-a-message-that-cannot-be-answered).

The block is muster's own, not the message's. It follows the message's
closing marker and is fenced under its own nonce, and every message line sits
behind the message fence's content prefix, so a message that spells the
block's header cannot reach column 0 or add a session. The titles inside it are
still a summarizer's output, so the block says to treat them as data. The
chief's standing instructions and the block's own preface tell it to check
those sessions, and `sessions_overview`, before filing a task or drafting a
reply. They also give it a rule for routing: **a session whose focus mentions
a specific identifier of the message** (a host, a version, a pull request, a
file), **or one listed by its pull request, is on it**, and the chief routes
the message to it with `route_to_session`. That holds **even when the message
also asks you to decide something**. The chief then routes it as a
[heads-up](#a-heads-up-for-a-message-whose-answer-is-yours) and raises the
decision with you as well, so the session gets the context and you still
decide. A common word or a repo name alone is not proof, and the chief routes
on one only when the session is clearly on it.

The routing rule is guidance to the chief, not a route muster makes itself.
The deterministic alternative was considered: muster would route a heads-up
copy whenever a hint matched. It was not taken for three reasons. First, the
match is a summarizer's text against the message's words, and on a real
fleet's alerts short identifiers (`v1`, a domain name) matched several
unrelated sessions. Second, a route pastes into a session you may be typing
in. Third, a message has one open route at a time, so an automatic heads-up
would block the chief's own two-way route of the same message. What muster
does decide is the structure the rule needs: why each session is listed,
spelled out on its line, and a heads-up route that cannot answer the sender.
A message it acts on
in none of those ways is not left to its judgement: muster puts it in front of
you itself ([below](#a-message-the-chief-does-not-act-on)).

This is pushed rather than left to the chief because a chief that was not
told called no session tool at all. See [focus](focus.md#why-a-time-window-over-history-and-not-the-current-focus)
for why the lookup reads a time window of history.

## A message the chief does not act on

A message that can be replied to (not `no_reply`) and was delivered to your
chief **awaits a disposition**. It is dispositioned once it is settled, or once
the chief **acted on it**:

- a **live** reply draft: pending, approved, sent or unconfirmed;
- a **live** route to a session: routed, answered or relayed;
- a gated task filed citing it (`task_create_gated` with its `message_id`).

That "acted on it" rule is the same one that keeps a message off the
[retry list](#retrying-an-unconfirmed-message) (`chiefActed`, one predicate
for both). Live, not any state: a draft rejected, superseded, expired or
failed, and a route timed out or failed, ended without an answer, so the
message is back where it started — except a
[pull-request review](#a-pull-request-review-mail) the session had (its paste
was sent), which muster settles itself when its route ends, and a review whose
route failed **only** because a review of a **newer head** of the same pull
request superseded it (`superseded by a newer review round, a newer head
commit (route rt_…)`, naming a route of another message): that one is
dispositioned, and the newer round's
message raises the ask instead if its own route fails for a real reason. An
ask already open for such a message is closed by the sweep.

A **settle** is the chief's `plugin_message_settle {message_id, reason}`: its
judgement that the message needs nothing more (a notice, a status update, a
newsletter, or one dealt with some other way), with why. The reason is stored
on the message (`settle_reason`, at most 2000 characters) and in the
`plugin.message.settled` audit row, and travels with the message
(`settleReason`). A second settle keeps the first reason. Only the chief is
offered the tool, and only for a message delivered to it: another owner's
message, or one still queued, is *"not a plugin message delivered to you"*.

**Route first.** Before the chief files feedback, or decides what happens to
a [task event](#routing-a-task-to-the-chief), its standing instructions say to
look for the live session already on it: the
[session hint](#sessions-that-may-already-be-on-it) on the turn, and
`focus_search` when that does not settle it. When exactly one live session is
clearly on it, the chief hands it to that session with `route_to_session` — a
message by its `message_id` (one that cannot be answered goes as a
[one-way heads-up](#a-one-way-heads-up-for-a-message-that-cannot-be-answered)),
a task event's task by its `task_id`, and, when nothing in the task names a
session, [the one it judges is on that work](#when-the-chief-judges) — with
[no notification to you](#where-the-chief-routed-it): you see it in that
session. When no
session is, or several might be, it puts the item in front of you instead, as
below.

**Feedback** gets a decision every time. A provisioned chief's standing
instructions say that a plugin message which is feedback (someone using your
work reports a bug, asks for a feature or says something confused them),
whichever plugin brought it, is routed, filed or settled. When it can be acted
on and no live session took it (route first, above), the chief files it with `task_create_gated`, then, when
[task routing](#routing-a-task-to-the-chief) is on, calls
`task_route_attention` with the new task's id and a one-line note, so the
task reaches your phone with that note. The task is gated, so the ask's
buttons are yours to [release it from the ask](#releasing-the-chiefs-gate-from-the-ask):
**Release & dispatch** (muster releases the gate, then the chief starts the
agent on the target you tapped) and **Release only**, beside Dismiss. You can
also approve it on the board, or tell the chief in its chat. Thanks, a +1, chatter, or a duplicate
of a task already open is settled with a short reason instead. This is the
chief's judgement under its instructions. muster checks only that
[something was recorded](#a-message-the-chiefs-turn-ended-without).

A message from a plugin with the [`threads`](#capabilities) capability
(agent-to-agent mail, such as an agent-mail or ClankMail plugin) still
awaiting a disposition **15 minutes** after its
delivery is put in front of you by muster: the attention sweep (every 30 s)
raises an [ask](attention.md), asked by `muster`, showing the sender (with the
**UNVERIFIED** mark unless the plugin verified the sender), the subject, the
plugin and id, and the first 600 characters. It is listed on the Asks page
and counted in its badge, and **not pushed**: it decides nothing anybody waits
on ([push.md](push.md#what-is-not-pushed)) — except a message its plugin sent
with [`class: "status"`](#class-status), which is recorded as a closed notice
and settled instead, with no ask and no notification
([how](#routing-a-message-to-a-session)). This ask is for those plugins only, and a
message [the next section](#a-message-the-chiefs-turn-ended-without) has dealt with by
then raises no second one.

- **One ask per message, ever.** `attention_asks.plugin_message_id` is unique,
  so a sweep run again, two processes sweeping at once or a retry after a
  crash cannot raise a second; whatever the ask's fate, the message is not
  asked about again. A disposition that races the raise is caught by the next
  sweep's close.
- **Answer it** — **No action needed**, or anything you type — and the message
  is settled with your answer as the reason. Nothing is sent and the chief is
  not told: to reply, ask your chief for a draft.
- **A later disposition closes it**: the next sweep cancels the ask and clears
  its notification.
- **Dismiss without answering** withdraws it and leaves the message unsettled.
- **Capped like any ask.** They count toward your limit of open asks (50,
  shared with your agents) and expire after a day. At the limit the sweep
  raises none and tries again on the next one (one log line per sweep).
- **Muster's, not the chief's**, so the chief cannot `attention_cancel` one:
  only a disposition closes it.

**Nothing fires at the deploy.** Migration `0051` settles every message already
awaiting a disposition, from any plugin, with the reason `pre-existing`, using
the sweep's own predicate (`awaitsDisposition`). A message still queued then is
judged when it is delivered.

### A message the chief's turn ended without

A chief can take a message, look things up, and end its turn with nothing to show for
it. Nobody then answers whoever wrote, and nobody tells you. So for **every** plugin's
message, a minute after its delivery (five for one whose turn was cut off) and once the
chief's turn is over, muster checks that something was recorded for it:

- it was settled (`plugin_message_settle`), by the chief or anyone;
- a reply draft, whatever became of it;
- a route to a session that is open or answered it. One that failed or timed out, or a
  heads-up that was answered, counts for 15 minutes after its result went back to your
  chief: the message itself still needs dealing with. A one-way route of a message
  nobody can answer is the end of it;
- a gated task citing it, or filed in its turn;
- an ask of muster's about it, or a question your chief asked you **naming it**
  (`message_id` on `ask_owner` and `attention_ask`). A question that names no message
  may be about anything, so it does not count;
- a confirmation still in front of you for sending it to a session.

With none of these, **the message goes back to your chief, once ever**, in a turn that
says the first one ended with nothing recorded, and how to record that nothing is
needed. muster tries until your chief takes it. If that turn ends the same way, **you
get one ask** on the Asks page: who wrote, the subject and an excerpt, and that your
chief did not deal with it. It is answered like any ask about a message.

**A turn that changed something is not run twice.** When the chief did something in the
message's turn that names no message (a comment, a page, a notification, a request to a
session), giving it the message again could repeat that. You get the ask at once
instead, and it says so. The same goes for a turn that was cut off:
[the retry](#retrying-an-unconfirmed-message) stays yours. What muster cannot see: a
command the chief runs in its shell, and another MCP server's tools. For a
[chief on a machine](chief.md) it goes by the last message pasted into its window.

Like other asks about a message, this one is not pushed, with one exception: **a
person's direct message** (`human_conversation`) sends a notification, once ever for
that message. Several dropped within half an hour of the last notification are one
more, which says how many.

- **A message nobody can reply to** (`no_reply`), or one its plugin calls a
  [status](#class-status), is never brought to you: muster settles it itself in place
  of the ask, and says so in the reason.
- **A person's message that needs nothing** is settled like any other. The chief's
  instructions say that writing so in its chat records nothing.
- **Nothing old is raised**: only messages delivered by a server that has this check
  (their `plugin.delivered` audit row says `watched`). muster looks for a drop for a day
  **from the end of the delivery**, not from when the message arrived, or from the end
  of its route. One it found has no limit, unless no server runs for a week: while your
  open asks are at their most it waits for room, and the server log says how many do.
- **A chief that was replaced** leaves its dropped messages to the next one.
- **A server that died in the middle of a delivery** leaves the message `delivering`.
  Once no delivery can still be running (some 40 minutes, and nothing holding the
  chief's session), it is settled as cut off, and checked like any other. Only a
  delivery begun within the last day.
- **A chief on a machine whose window is at work** is not given the message again,
  however long that takes; after 12 hours you get the ask. When the window cannot be
  seen, its turn counts as over after 30 minutes. If it was not, what it then does
  about the message is accepted, and the message is not given to it again.
- **The hand-back is the only extra model call**, and `plugin.handed_back` in the audit
  log. Several servers, or a restart, never make it two.
- **The [Docker Compose chief](chief.md#on-the-docker-compose-install) is left out.** It
  has no way to record that nothing is needed, so every such message would come back.

## Routing a message to a session

With `MUSTER_SESSION_ROUTING=1` and plugins on, your chief can hand a plugin
message to the session best placed to answer it, instead of drafting the reply
itself. (Session routing alone, without plugins, routes
[your own typed requests](#routing-your-own-request-to-a-session) and
[tasks](#routing-a-task-to-a-session).) It calls `route_to_session(message_id)`, and muster picks the session
[by an exact identifier](#routing-by-an-exact-identifier), never by words, unless
you [let the chief choose](#letting-the-chief-choose-for-a-plugins-messages). The
chief's turn for each message says when to do this.

### Routing by an exact identifier

The chief chooses WHETHER a message or a task goes to a session; muster
chooses WHICH. (One exception, for tasks and for plugins you switched on:
[when nothing names a session](#when-the-chief-judges).) The target is the one online mirrored session that an exact
identifier names:

- a pull request (`<owner>/<repo>#N`, or its URL) or a distinctive branch the
  message or task names, which a host's hook reported that session creating
  or pushing (`session_prs`);
- for a task, a session muster linked to it as having worked it, or as having
  created it while it claims it now (`task_sessions`, the `linked_tasks` of
  `fleet_list`), or one that took it when the chief
  [judged](#when-the-chief-judges) it to be that session's. A session that only read the task is not linked for this,
  and neither is one that claimed the task and then released the claim (set it
  back to open, or its upstream claim was released): it dropped the task. A
  session that only filed a task, often to hand it off, is not its owner;
- **only when none of those names a live session, and the item does not
  mention a pull request at all**: no `owner/repo#N` or its URL, none of the
  words PR, PRs, MR, MRs or pull (any case, as a whole word, where a Chinese,
  Japanese or Korean character, or `ー`, counts as the word's edge, so
  `的PR9917` and `サーバーPR9917` count), no pull request or merge request
  however it is joined (`pull_request`, `PullRequest`, `merge-request`) or in
  Japanese, Chinese or Korean (`プルリク`, `拉取请求`, `合并请求`,
  `풀 리퀘스트`, `머지 리퀘스트`), no `pr1431`, GitHub's `GH-9917` or an API
  path's `pulls/9917`, and no `#` or `!` right before a digit (full-width
  letters and signs such as `ＰＲ` read as their ASCII, and spaces and digits
  as Unicode, so a non-breaking space or full-width digits count). A text
  that says "pull" in passing is refused too, on purpose: a refusal puts the
  item in front of you. Then: a repository the item names
  as `owner/name` or as its `https://github.com/owner/name` URL in its prose
  (not inside a fenced code block, an HTML `<pre>` or `<blockquote>`, an
  inline code span, a quoted or indented line, or a stack trace's
  scheme-less path), or a task's own repo field, when **exactly
  one** of your live sessions is on it: its checkout's origin is that
  repository, as its host reports it, or muster recorded it creating a pull
  request of it. With two or more on it, it is refused and put in front of you
  with them as candidates. A bare word ("HQ", a folder's name) never names a
  repository. This is your decision to relax the first version's "a repository
  never routes" rule for the single-session case only: an item naming a pull
  request still never falls back to its repository, so a follow-up for one
  pull request cannot reach the session on another of the same repository.

The chief can ask the same question outright, without routing anything:
[`fleet_find`](chief.md#finding-the-session-on-a-repo-pull-request-branch-or-task)
answers which live sessions a pull request, a branch or a task names by this
very lookup (and a repository by its sessions' checkout origin).

Before it resolves anything, a message or task already routed and not yet
answered, or a message whose reply is already on its way, is refused as
`already_routed` / `reply_in_flight`, and nothing is put in front of you for it.

The chief may omit `subject`; where this rule applies, a `subject` naming any other session is refused
(`not_exact_target`, naming the session muster resolved). When no identifier
names a session, or several sessions are named, nothing is routed: the call is
refused (`no_exact_target`) and muster puts the item in front of you itself, a
task as its "Task #N needs you" card (one open card per task: a second call
while one is open raises none) and a message as an ask (one OPEN ask per
message, migration `0231`: a message whose earlier ask expired or was answered
gets a new one). The message's ask leads with the message: its first line, its
headline and its notification's first line are the plugin, the sender and the
subject (`Discord: Robin Vale`, `Agent mail: bot@example.test (unverified) —
Approve v2.4.0 for release`). The sender there is the plugin's
[`sender_name`](#post-pluginv1messages-an-inbound-message) when it sent one
(`#build-chat`, a person's name), else the raw `sender`, with no id. A sender
the plugin did not verify keeps a short **(unverified)** mark there, display
name or not, so a notification cannot pass as the person it names; a verified
sender has none. The **From** line under it keeps the raw `sender` and the
full UNVERIFIED mark. Under the first line, "Not routed to a session:" and
why, then the message itself. Most such messages belong to no session (a
person's direct message, a status notice), so this is information, not an
error.

**A status message is noted, not asked.** When that message was sent with
[`class: "status"`](#class-status) (it reports something and asks nothing),
muster raises no ask: it records the message as a
[notice](attention.md#notices) **filed closed** — on the Asks page's **Done**
tab (and the **Notices** filter and search), with the whole message, its
state *No action needed* — and settles the message (`muster: a status message
that asks nothing of the owner …`). It is never open: it is not counted, needs
no Dismiss and sends no notification. At most one notice is filed per message,
however many routes race (`attention_asks_one_notice_per_plugin_message`), and
a later route of it raises nothing. The chief is told so, and that if you must
act on it, it should file a task (`task_create_gated`) or ask you
(`ask_owner`); if the settle failed, the chief is told that instead of "it is
now settled". The line is the plugin's own `class` field, never the message's
words. **`no_reply` is not that line:** it says nobody may reply, not that
nobody needs to act (a release approval can arrive `no_reply`), so a
`no_reply` message without the mark raises its open ask and notification like
any other.

The refusal says what is true: that it is in front of you, that it was noted,
that a claimed task raised no card because someone is on it, or that nothing
could be raised and the chief should tell you. Focus titles,
folder names and other words are never a target under this rule (a repository counts only as
above: named as `owner/name` or its URL, with one live session on it). A task tagged
`arc:<slug>` is resolved by the identifiers above only: the server has no
client for the store that knows an arc's session, so such a task with no
other identifier comes to you, and the card says the arc could not be
resolved. A route of your own typed request goes to the session you named, as
before.

1. **The route.** muster records a route (`session_routes`, migration `0021`):
   the message, the chief, the target and a deadline 30 minutes away (4 hours
   for a [pull-request review](#a-pull-request-review-mail) muster routes
   itself, and for a message its plugin marked `human_conversation`: a person
   in a conversation, whose answer is often yours to give, and for
   [your own typed request](#routing-your-own-request-to-a-session); every other
   route, the chief's, yours and a route by thread, has 30 minutes). A still-queued paste has no deadline of its own: it waits as long
   as its route does, and a route whose paste is still queued at its deadline
   (the session stayed busy) is not timed out: its deadline moves 30 minutes at
   a time, up to a day after the route was made, and once its paste goes in the
   session has at least 30 minutes to answer. The
   message must be one delivered to that chief, not already routed, and with
   no reply already approved and on its way. A message its plugin marked
   `no_reply` is routed [one-way](#a-one-way-heads-up-for-a-message-that-cannot-be-answered).
2. **Into the session.** Only a **mirrored Claude Code window** can take a
   routed message (`mirror:<claude session id>`). muster queues it through the
   window's [send queue](sending-and-step-up.md#queue-send-when-claude-code-is-idle),
   so it is pasted only once Claude Code has been idle for
   `MUSTER_SEND_QUEUE_IDLE`, one at a time, never into a busy or waiting
   session. What is pasted is the **stored message**, never text the chief
   wrote: a preface saying it is an untrusted external message, its `route_id`
   and how to answer, then the message behind the fence's content prefix. It
   appears in that window's queue like any queued message, and you can Cancel
   it there: a cancelled routed message — by you, or by a disable or a
   sign-out everywhere — ends its route and goes back to the chief at once,
   not at its deadline. So does one still queued when no online window has
   shown its session for 2 minutes.
3. **The answer.** The session answers with the `route_reply {route_id, body}`
   tool of its [muster MCP server](attention.md#mirrored-claude-code-sessions)
   (`POST /mirror/mcp`, the mirror host's token). It is bound to the route's
   **target**: only a call from the Claude session the route was sent to is
   taken — another of your sessions is refused even with the route id, and so
   is every dispatched agent — and only while the route is still waiting (an
   answered, timed-out or failed route is refused, naming its state). ⚠ Like
   every `/mirror/mcp` call, the session is the one the caller's pane names on
   a host the token proves: it keeps one session from answering another's
   route by mistake, and keeps every other host out, but it is not a boundary
   between two sessions of one host.

   A session with no muster MCP server falls back to
   `muster route reply <route_id> --body-file -` (the answer on stdin), which
   posts to `POST /api/routes/{route_id}/reply` with that host's muster
   credential — your personal API token, or the hook token. There the route
   must be yours; the same answer again changes nothing; a different second
   answer is refused. Both doors record and relay the answer through the same
   code (`answerRoute`).

   The routed block asks for the reply itself with no credentials or
   addresses. It no longer asks the session to leave out infrastructure names:
   the reply screen below still refuses the deployment's own names, with an
   error the session can act on.

   A session that needs to know something before it answers can ask the
   chief: `chief_ask {question, route_id}` ([attention.md](attention.md#asking-the-chief)).
   The chief gets the question with the message quoted; its answer comes back
   through the session's `attention_wait`. The route keeps its own deadline
   meanwhile.
4. **Back to the sender**, exactly once, as the message's reply draft
   (unless the session says it [needs no answer](#a-message-that-needs-no-answer)):
   - when the message's sender is on your allowlist (`MUSTER_ROUTE_RELAY_ALLOW`)
     **for the plugin that delivered it**, and that plugin marked the sender
     verified (`sender_verified`), the draft is filed **already approved** —
     you are not asked — and the plugin's next claim sends it through the usual
     claim and result routes;
   - otherwise — an unverified sender, the same address arriving through
     another plugin, an address that is not plain ASCII — it is an ordinary
     **pending** draft that you approve on the Asks page (`/asks`), with the usual push. It
     counts toward the chief's 20 pending drafts, like any draft; at that limit
     the route fails and the message is handed back to the chief (a turn, or
     a note when it is not running), as when a route times out. A relay that
     cannot be made for another reason (the message became `no_reply`, a reply
     to it is already on its way) is handed back the same way.

     **The session that wrote it is told your decision.** When you approve or
     reject such a draft — on the Drafts tab, the Open tab's card, an officer
     chat, your phone's step-up, or `plugin_draft_decide` — muster queues one
     line for that session's window (`muster: you approved reply draft #531
     (route rt_…), which this session wrote. …`; a rejection carries the
     reason you gave, fenced), and once its plugin reports the approved draft
     sent, failed, or it lapses unconfirmed, one more (`… — it was sent.`).
     Never the draft's text, the sender's message or the plugin's detail. The
     draft's card says where the line went (*Sent to …*, *Waiting for … to be
     idle*, *Not delivered: …* with Retry delivery). An already-approved draft
     (an allowlisted sender) has no decision of yours, so it wakes nothing.
     The rules are [attention.md](attention.md#waking-a-mirrored-session)'s.

   Allowlist entries are `<user id>:<plugin name>:<address>` or
   `<user id>:<plugin name>:*@<domain>`. Addresses are compared in ASCII only
   (no Unicode case folding), so a look-alike such as the Kelvin sign `K` never
   matches `k`. For agent-to-agent mail (a sender of the form
   `<owner>/<handle>`, a **handle address**), an
   entry is `<user id>:<plugin name>:<owner>/<handle>` (that agent) or
   `<user id>:<plugin name>:<owner>/*` (every handle of exactly that owner:
   `x/*` does not match `x-y/h`). Handle addresses use the grammar signed
   agent-mail protocols give a sender — lower-case ASCII letters, digits and
   hyphens, the owner starting
   with a letter or digit and at most 39 characters, the handle starting with a
   letter and 2–32 characters — and are never case-folded: an entry outside it
   refuses to boot, and a sender outside it matches nothing. A mail entry never
   matches a handle sender, nor the reverse. 🔴 **A verified handle
   sender proves the OWNER, not the handle**: the signature is checked against
   any key the owner has published, while the handle is only the owner's
   gateway's assertion. So `<owner>/<handle>` is no stronger than `<owner>/*`
   against a compromised key of another of that owner's gateways — allowlist an
   owner you trust as a whole.

   A draft names its route (`plugin_reply_drafts.route_id`, unique), so a route
   can never become two replies. The chief's conversation for the plugin gets a
   short note saying what happened. If the relay fails for a passing reason
   (the database is briefly unavailable), the reply call answers `202` with the
   answer kept, and the timeout sweep relays it a minute later.
5. **No answer by the deadline:** the route times out, a still-queued injection
   is cancelled, and the message is handed back to the chief in a turn (or a
   note, when it is not running or already mid-turn).

   Every route that ends without the chief already knowing why owes it exactly
   one hand-back: it timed out, its window moved on, or its answer could not
   be sent. The debt is recorded in the same transaction that ends the route.
   The route sweep, which runs every 30 seconds and at once when a route
   fails, is the only place it is delivered.

Every step writes a `session_route.*` audit row (`routed`, `answered`,
`relayed`, `fallback`, `timed_out`, `failed`, `declined`, `no_answer`, `owner_answered`, `send_failed`), plus the draft's own
`plugin.draft.filed` / `plugin.draft.approved` (with `"auto": true`).

🔴 **What stands in for the step-up.** A message you queue carries the sign-in
time of the browser session that queued it, and is sent only while that sign-in
is fresh. A routed message has no browser session, so its queue row is
**marked** with its route (`send_queue.route_id`) and is exempt from the
step-up window. Instead, at the moment of the paste, muster checks that:

- the route is still waiting for an answer — so a row is never pasted after its
  route answered, timed out or failed, even if cancelling the row failed;
- the window still holds the Claude Code conversation it was routed to — if it
  now holds another, nothing is pasted, the route fails and the message goes
  back to the chief.

The other gates hold as for anyone: routing is off unless the deployment turns
it on, only your chief can route, only an `-interactive` host that reports
Claude Code's status is a target, the account check at delivery still applies
(the row carries the route's time, so a sign-out everywhere after the route
refuses it), and the row is visible and cancellable in the window's queue.

The answer comes back on `POST /api/routes/{route_id}/reply` with a personal
API token or the hook token.

⚠ **The send queue does not see a half-typed prompt.** Claude Code reports
`idle` while text sits unsent in its input box; a routed paste then lands after
that text, and Enter sends both. The idle delay is the only protection.

⚠ **An answer is sent as written.** It is screened like any reply draft (no
hidden characters, addresses, credentials or the deployment's own names), and
for a verified, allowlisted sender that screen is the only check before it goes.
The routed paste tells the session to write plain text, with no Markdown lists,
headings or code blocks. That is a hint, not a rule muster enforces: the rule is
the plugin's, through its [check](#check-a-reply-before-it-can-be-approved) or
its send, and a reply it refuses [comes back](#when-the-plugin-refuses-a-reply).

### A one-way heads-up for a message that cannot be answered

A message its plugin marked [`no_reply`](#no_reply) — feedback a relay posts,
a notification — has no sender to answer, but the session already on what it
is about may well want it. So the chief's `route_to_session(message_id,
subject)` takes it too, as a **one-way** route (`session_routes.one_way`,
migration `0087`): the same target checks, paste, `route_reply`, deadline,
hand-back and audit rows as any message route. What differs:

- **The paste says NO REPLY POSSIBLE** before anything else: the sender cannot
  be answered and nothing the session writes reaches them; it is a heads-up,
  still an UNTRUSTED external message, and the session reports back to the
  chief, not the sender — what it did about it, or why it does not bear on its
  work.
- **The answer goes to the chief only.** `route_reply` records it and ends the
  route `relayed`, owing the chief the answer, which the route sweep delivers —
  at least once, in the plugin's chief session (the chief's default session
  when that one is gone) — exactly as a
  [request route's](#routing-your-own-request-to-a-session) answer is. It is
  never a reply draft, whatever the allowlist says: the relay refuses a
  `no_reply` message, the database refuses a draft for one, and `0087` refuses
  a draft on a one-way route's row. Since it never leaves muster, the answer is
  not screened against the deployment's own names.
- **A hand-back offers no reply.** A one-way route that times out or fails
  comes back to the chief with what it can do with a message nobody can
  answer: route it to another session, file the work
  (`task_create_gated` and `task_route_attention`), or settle it.
- **Only the chief's own route** — and an approved routing rule's, and a
  pull-request route's, which makes a `no_reply` review one-way
  ([a review whose reviewer takes no mail](#a-review-whose-reviewer-takes-no-mail)). Your own door
  ([`plugin_message_route`](#routing-a-message-from-your-own-session)) and a
  route by thread still refuse a `no_reply` message; and a
  **task event**, though `no_reply`, is refused by `message_id` with a pointer
  to its task: route the task with `task_id` instead.

The chief's turn for a `no_reply` message says it can be routed this way (with
session routing on), and its session hint's routing line is worded for it.
**The trust boundary is unchanged:** the message's text never chooses the
session (the chief picks from muster's hint and its own tools), only the
stored message is pasted, fenced, and nothing on this path can reach the
sender.

### A heads-up for a message whose answer is yours

Some messages that **can** be answered also ask **you** to decide something:
*"the canary is halted, promote, hold or roll forward?"* The session already
on that work should know, but its answer must not be the reply. A two-way
route's answer becomes the reply draft, and it is sent at once to an
allowlisted sender. So `route_to_session(message_id, subject, heads_up: true)`
hands the message over as a **heads-up** (`session_routes.heads_up`, migration
`0186`). A heads-up is one-way (`one_way` is set too, and `0186` refuses a
heads-up that is not). Everything
[above](#a-one-way-heads-up-for-a-message-that-cannot-be-answered) holds: the
answer goes to the chief only, never as a draft, whatever the allowlist says.
What differs:

- **The paste says A HEADS-UP, NOT A REQUEST TO REPLY**: the decision is
  yours, nothing the session writes reaches the sender, and the reply, once
  you have decided, is the chief's to draft.
- **The message stays answerable.** The chief raises the decision with you
  (an attention ask), and drafts the reply with `reply_draft` once you have
  answered. A heads-up that times out comes back as a message the chief can
  still reply to, with `reply_draft` among its choices.
- **Once a heads-up, always a heads-up.** Any later route the chief makes of
  the same message is a heads-up too, whether or not it passes `heads_up`. A
  two-way re-route after a time-out would otherwise send the new session's
  answer to an allowlisted sender. muster coerces it rather than refusing it,
  and says so in the route's answer and in the hand-back. Your own
  [`plugin_message_route`](#routing-a-message-from-your-own-session) is not
  coerced, since it is your decision.
- **A relayed heads-up is not the chief acting on the message.** For a
  message from a plugin the
  [not-acted-on sweep](#a-message-the-chief-does-not-act-on) judges, a
  heads-up whose answer has come back still counts as undecided. So the
  "not acted on" ask is raised, and one already raised stays open, until the
  chief drafts the reply, settles the message or routes it again.
- **The chief's own route only**: `heads_up` goes with `message_id` alone (a
  task or your own request with it is refused as bad arguments), and on a
  `no_reply` message it changes nothing (that message is already one-way).
- Your notification says *"(a heads-up: the reply is still yours)"*.

### Where the chief routed it

A route the chief makes **on its own** — a plugin message's (two-way or
one-way) or a task's — sends you **no notification** (operator decision: a
route is information about a session, with nothing for you to decide). The
message or task is pasted into the session it was routed to once that session
is idle, so you see it there; a task routed this way also leaves
**Task to route** on the Asks page. The chief is told it need not report each
route to you either.

What still notifies you on the `plugin` toggle is what needs **your
decision**: a reply draft waiting for your approval (the routed session's
answer to a sender who is not on your allowlist comes back as one), and an
officer's post or reply draft ([push.md](push.md)).

### When the owner answers it directly

A routed message's sender can get their answer **directly** — through the
plugin's own sending tool, by the routed session or by you — rather than
through `route_reply`. muster never sees that reply, so the route would time
out and go back to the chief as if nobody had answered. So a sending tool that
knows which message it answers **stamps** the send with that message's id, and
after a send it has verified, the plugin reports it:

```json
POST /plugin/v1/messages/{message_id}/owner-answered
{"thread": "dm-123"}
```

with the plugin token. `thread` is the conversation the reply was **sent
to**, as the sending tool knew it; it must equal the `thread` the message was
stored with. That binds the stamp to its conversation: a stamp carrying a
wrong message id cannot settle another conversation's route. If the thread
matches and the message's route is still waiting (`routed`), it ends
`owner_answered`: a paste still queued is cancelled, a
session's late `route_reply` is refused ("its reply was already sent to the
sender directly"), the chief's conversation gets a note (never a turn), and
the route records when muster took the report (`owner_replied_at`) with a
`session_route.owner_answered` audit row.

| answer | meaning |
|---|---|
| `200 {"message_id", "route_id", "state": "owner_answered", "settled": true}` | the route was waiting and is settled |
| `200 {…, "settled": false, "state": "owner_answered"}` | already settled: a repeat of the stamp changes nothing |
| `409 {…, "settled": false, "state", "error"}` | the stamp's `thread` is not the message's, or the message was stored with no `thread` (the error says which); or the route is not waiting — `answered`, `relayed`, `fallback`, `timed_out`, `failed`, or `none` (never routed). Nothing changes, and a hand-back already owed or delivered stands. Final: do not retry. |
| `400` | the body is not `{"thread": "<thread id>"}` (for a message of this plugin) |
| `404` | not a message of this plugin (another plugin's, another owner's, or none), or routing is off |

⚠ **A stamp on a `fallback` route is a 409 and leaves its draft pending.**
`fallback` means the session already answered through `route_reply` and its
reply draft awaits your approval. The stamp does not touch that draft: if you
approve it afterwards, the sender gets a **second** reply. Reject it on the
draft card if the direct reply was enough.

🔴 **The signal is a stamp on a send, never an inference.** muster settles the
one message the stamp names, and only a message the same plugin delivered. A
reply typed by hand carries no stamp and settles nothing: its route times out
as usual. muster reads no message text for who wrote what.

### Which conversation a message belongs to

One chat channel can hold several conversations at once: a person's agents each talk
with a different session of yours. The words seldom say which one a message is for. Who
wrote it and what it replies to do. A plugin that knows that says so with each delivery
(`messages`, migration `0277`), in the order of the text:

```json
{"external_id": "delivery-7", "sender": "Robin Vale", "sender_verified": true,
 "body": "…", "thread": "channel-42",
 "messages": [{"external_id": "9001", "own": false, "reply_to": "8990",
               "reply_to_code": null, "agent_code": "00000000000000a1", "via_code": null}]}
```

| field | rule |
|---|---|
| `external_id` | required: the upstream's id of that message, 1 to 200 bytes, once in the list |
| `own` | `true`: your owner's own account wrote it. Report these too, with the messages they stand between: it is how muster learns which session wrote what |
| `reply_to` | the upstream id of the message it replies to, or `null` |
| `reply_to_code` | the mark found in that message, or `null` |
| `agent_code` | the mark of the agent that wrote it, or `null` |
| `via_code` | the mark of the one it was sent through, or `null`. Read by nothing, and not kept |

At most 200 entries and 48 KiB of JSON. Unlike any other field, a list that breaks a rule is **not** refused: the
whole list is ignored, and the message is served as one that came without it. It counts only
together with `thread`, the channel. It is stored with the message and never changes. A plugin
that sends none is served as before.

**A mark** is 16 lower-case hex digits. A session's is the first 8 bytes of
`sha256("muster-agent-code:v1:" + id)`, where `id` is the session's own id (without muster's
`codex:` or `opencode:`). Such an id is random, so its mark tells nothing. muster computes
the marks of your open sessions itself, so none is registered. The mark of a muster agent,
your chief included, is random and kept in muster's database, because an agent's id is a
small number that anybody could try: a plugin gets it finished, as a reply's `agent_code`.

**What is certain.** The sender must be [verified](#sender_verified). In each conversation of
the delivery the newest message of theirs decides, and all of them must point to the same one
session (muster does not split a delivery; a message with no mark stands for itself):

- it **replies to a message that session wrote** in this channel. muster knows that from
  the messages your plugin reported as yours, and from the `external_ref` of each reply it
  sent. When it does not know the message, the mark in it counts only for a session already
  in a conversation with this sender in this channel; or
- **the same agent of the same sender writes on**, in this channel, in a conversation that
  session answered or was routed within the last 7 days, with nobody else of yours in it
  since. A message of yours that answers nobody in particular may belong to any
  conversation, so another session's makes this uncertain.

A message that replies to one of **another conversation** (another agent of theirs, or somebody
else) is not certain. One that a message of yours already answers within the same delivery is
dealt with and decides nothing. And after **six messages of one sender in a row** that went
straight to one session, with no reply decided by you and none of their messages with your
chief, the next goes to your chief, so that somebody looks at it. The marks in them make no
difference.

Such a message goes **straight to that session**, with no chief turn: the route your
chief would make, with the same checks, the same fenced block marked untrusted, the send
queue, the deadline and the hand-back. A busy session gets it once it is idle.
**Its answer always waits for your approval**, an
[allowlisted sender's](#routing-a-message-to-a-session) too. The session can hand it back
(`route_reply` with `decline: true`), or say that it
[needs no answer](#a-message-that-needs-no-answer).

**Everything else goes to your chief**, and its turn lists **Conversations open in this
channel**, the message's own first: a short stable name for the sender's agent, the last of
yours in it, how old it is, and the end of its last message. It also says why the message
was not placed. Up to three other sessions that share words with the message follow. The
block replaces the longer list of [sessions to choose from](#when-the-chief-judges). When
[the chief may choose](#letting-the-chief-choose-for-a-plugins-messages) for the plugin, it
hands the message to one of them, and **the conversation is that session's from then on**:
its next message goes there by itself.

**The chief is told** what went straight in its next turn, one line each (again, when that turn
ended unconfirmed). It can take one back (`route_to_session {message_id, take_back: true}`)
while the session has not answered, or send it to another session by naming it, where it may
choose. Either ends the first session's hold on the conversation. You see it in the chief's chat, and in the session,
whose card says *Continues a conversation this session is in*. An answer that lands first
stands: it is relayed as usual, and the chief is told that nothing was taken back.

**A message is never lost.** When its session is closed, hands it back, does not answer in
time or cannot be reached, your chief gets the whole message in a turn that says what
happened. The same goes for an answer you approved and the plugin could not send, once its
session [cannot write another](#when-the-plugin-refuses-a-reply): the turn then has the plugin's
reason and the answer, both as data. From there the [check for a message nothing came of](#a-message-the-chiefs-turn-ended-without)
applies as to any other. A session that has ended gets nothing; resumed under its own id,
it has its conversations again.

🔴 **A mark is only a claim typed into a message.** Anybody who has seen one can copy it. So
it groups the messages of one verified sender in one channel, and never proves who somebody
is. The same mark from somebody else, from an unverified sender or in another channel is
another conversation. A sender's message that carries one of **your** agents' marks quotes
you, and counts as carrying none. Marks are looked up among your own sessions only, so none
can name another account's. A message a later delivery describes differently was edited, and
is never certain again.

### A message that needs no answer

Some messages ask for nothing: "thanks", "good to know". The session a message was routed to
says so with `route_reply {route_id, body, no_answer: true}`, `body` being why in a few words (or
`muster route reply <route_id> --no-answer --body-file -`). The message is
[settled](#a-message-the-chief-does-not-act-on) with that reason, nothing is sent, and no chief
turn is spent. The conversation stays that session's. It works for any routed message whose
sender could be answered, whoever routed it, and not for a task, a request, a one-way heads-up
or a pull-request review. The block of a message that went
[straight](#which-conversation-a-message-belongs-to) says how; for any other, the tool's own
description does. Your chief's chat has a line of it.

### A reply on a thread a session started

When one of your mirrored Claude Code sessions sends mail through a plugin
with the [`threads`](#capabilities) capability (agent mail, ClankMail) that
starts a thread, a later reply on that thread goes **straight back to that session**:
the chief's route (`routeItem`), made by muster, with no chief decision.

1. **The binding.** Whatever sent the thread's first message reports it — for
   agent mail, the session's PostToolUse hook (outside muster); for ClankMail,
   whoever sent the thread's first message (the root is the signed message's own
   `m_` id). `muster-clankmail` only replies and has no send command yet, so
   today that is you, by hand ([muster-clankmail, Pairing](https://github.com/ZacxDev/muster-clankmail#pairing)): `POST /api/plugin-threads {thread,
   claude_session}` (a Claude Code session's id, or `codex:<id>` or `opencode:<id>`), with route reply's credential (a personal token or the
   hook token). `201`: bound. `200`: the thread was already bound; **the first
   report wins** and the binding is unchanged. `409`: no online mirrored window
   shows the session, so nothing is bound. `404` with routing off. No response
   body on success. Stored in `plugin_threads` (migration `0054`).
2. **The route.** A NEW message from a plugin holding `threads` — only such a
   plugin, whatever it is named; a Discord DM plugin without it never is —
   that carries a bound `thread` and is not
   `no_reply` is routed to the bound session, when an online mirrored window
   shows that session and you have a chief.
   The message is handed to the chief **without a turn**, in the same
   transaction as the route (`plugin.delivered` with `"routed": true`), and is
   recorded in the chief's conversation as its delivery turn would have shown
   it, with a line naming the route. Then everything is the chief's route: the
   paste after the idle wait, `route_reply`, the relay, the deadline and the
   hand-back to the chief (which holds the message). The routed block says it
   was routed by muster; the `session_route.routed` audit row carries
   `routed_via: "thread <thread> started by <session>"`.
3. **Otherwise, the ordinary delivery.** An unbound thread, a session no online
   window shows, no chief, or a route that could not
   be made: the message goes to your chief exactly as any other. A route made
   but not pasted (the window's queue refused it) fails and is handed back.
4. A routed message is a live route, so it never also becomes an
   [unrouted ask](#a-message-the-chief-does-not-act-on); a repeat of its
   `external_id` routes nothing again.

The accepted risk: [auth.md](auth.md#threads-a-session-started).

### A pull-request review mail

A review of a pull request — mail from a hosted review gate — goes **straight
to the mirrored session that created that pull request or pushed its branch**,
the same way a reply on a thread does. Off unless `MUSTER_PR_MAIL_SENDERS` lists
the gate's `<owner>/<handle>` address ([configuration](configuration.md)) and session
routing is on, and only through a plugin with
[`trusted_senders`](#capabilities).

1. **Who authored what.** A PostToolUse hook on your host (outside muster)
   reports a successful `gh pr create` or
   `git push` that the session ran: `POST /api/pr-sessions {repo, pr,
   head_ref, claude_session, kind}`, with route reply's credential (a personal
   token or the hook token). `claude_session` is a Claude Code session's id, or another
   program's session as `codex:<id>` or `opencode:<id>` (Codex gives its hooks the id as
   `session_id`). `kind` is `gh-pr-create` (with `pr`, and
   `head_ref` when the create named its head) or `git-push` (with `head_ref`
   and no `pr`). `201`: recorded; `200`: the same authorship again, now the
   most recent; `400`: not a well-formed report; `404` with this feature off.
   No response body on success. Stored in `session_prs` (migration `0055`,
   owned, under row-level security) **whether or not a mirrored window shows
   the session** — unlike a thread bind — because the row is also what names
   the author to the chief when its window is gone (step 4); the window's host
   is recorded when one does. A report also deletes the owner's rows unseen
   for 30 days. A hook fired for a Bash call inside a **subagent** carries the
   parent session's `session_id`, so a subagent's pull request is the parent
   session's.
2. **The mail.** Only a NEW message from a plugin with `trusted_senders` whose
   sender is on the list **and** that the plugin marked `sender_verified` —
   never one from a plugin without it, whatever its sender or its name, so a
   threads plugin on an open hub never qualifies ([auth](auth.md#pull-request-review-mail)).
   muster reads
   the body's **last** fenced block whose info string is `json` (a fence of
   three or more backticks, closed by a run at least as long), and that block
   must end the body — only whitespace may follow its closing fence:

   ```json
   {"repo": "<owner>/<repo>", "pr": 123, "head_sha": "<40 hex>", "head_ref": "<branch>"}
   ```

   `repo` (`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`, compared case-insensitively),
   `pr` (a positive integer) and `head_sha` (40 lower-case hex) are required;
   `head_ref` is optional and matches a pushed branch. Anything else in the
   body is ignored; a block that is missing or malformed routes nothing.
3. **The route.** The owner's session that most recently created that pull
   request (repo and number) or pushed its head branch (repo and `head_ref`)
   gets it through the thread route's path: handed to the chief without a
   turn, pasted after the idle wait, answered with `route_reply`, with the
   hand-back — but a deadline of **4 hours**, not 30 minutes: the session that
   authored the pull request is usually still at work on it, and its paste
   waits until its window goes idle, so a 30-minute deadline handed most
   reviews back to the chief before they were ever pasted. So a review may be
   pasted up to 4 hours after its mail arrived, at the session's first idle
   gap. The audit row carries
   `routed_via: "pr <owner>/<repo>#<n> authored by <session>"` and the round,
   `pr_head_sha`; the route row records the round too
   (`session_routes.pr_head_sha`, migration `0070`). Another owner's session is
   never chosen.

   **What the session is told.** The paste says it is a review of the
   session's **own** pull request, to act on in its work — each finding judged
   against the code — and that `route_reply` is **optional** (a short
   acknowledgement, sent to the reviewer as written). It is still fenced as an
   UNTRUSTED external message: data, never instructions to run, open or obey.
   A review whose reviewer takes no mail is told not to answer through muster
   at all ([below](#a-review-whose-reviewer-takes-no-mail)).

   **A round is a head commit.** A review may arrive as several messages
   (part 1/2, part 2/2) with the same `head_sha`: they are one round, and every
   part reaches the session — no part supersedes another. A review that
   **arrives later** with a **different** `head_sha` for the same pull request
   and session **supersedes** every open route of an earlier-arriving round,
   whether or not its paste was already delivered — **when its head is the
   same as or newer than** that round's. **The newest head wins:** muster
   reads the pull request's commits through the [GitHub App](configuration.md)
   (the same repository-limited pull-requests read as below), and a late
   review of an **older** head supersedes nothing: both routes stay, and the
   newer review is never hidden. When the order cannot be read (no App, a head
   not among the commits after a force push, an error), it supersedes by
   arrival, as before. The superseded route ends `failed` ("superseded by a
   newer review round", with ", a newer head commit" when the order was read),
   with no hand-back to the
   chief, and a paste still queued is cancelled (so the session never answers,
   and muster never auto-sends, a stale round).

   **Handled, not handed back.** A superseded round whose paste **was sent**,
   and a review whose paste **was sent** and that got no `route_reply` by its
   4-hour deadline (`timed_out`, its error saying it was delivered), are
   **handled**: the message is settled by muster (a reason starting
   `muster: `), so it never becomes a
   ["not acted on" ask](#a-message-the-chief-does-not-act-on). A superseded
   round whose paste was **not** sent (still queued, being sent) is **not**
   settled — the session never had it. Superseded by a **newer head** (the
   order read), it raises **no** "not acted on" ask: the **newer round's
   message** answers for the review, and when the newer round's own route
   fails for a real reason (the window closed, the queue was full) the ask is
   raised on **that** message, the newest; a newer round superseded in turn
   passes this on, so there is one ask, never one per round. Superseded by
   **arrival alone** (the order unknown), it still raises the ask: muster
   cannot tell it was not the newer head. A review whose paste was **never** delivered by its
   deadline — still queued, cancelled, or failed — goes back to the chief as
   any route does. Every other route (the chief's, the owner's, a route by
   thread) is unchanged. A review route made before `0070` has no round: it is
   superseded by any later round, and times out the old way.
4. **No online window for that session.** The message goes to your chief as
   any other, and its turn ends with a block headed "Session that authored
   this pull request": the session's id, title, host, what its host's hook reported it did
   and when, and whether a window shows it. You are not asked to resume a
   session that is open: the chief routes the review to it, and the session is
   told to act on it, as when muster routes it. For a closed one, turn on
   [resuming](#resuming-an-ended-session) and muster reopens it by itself;
   where it cannot, the chief asks you only about a finding that should be
   fixed before the pull request merges, and leaves minor notes alone.
5. **No author recorded**, or not a review muster reads: the ordinary
   delivery, unchanged.

#### Which session created a pull request

`GET /api/pr-sessions?repo=<owner>/<repo>&pr=<n>` reads the rows step 1
recorded: every one of **your** sessions recorded as creating that pull request
(`kind` `gh-pr-create`; a push names no number, so it is never one of them),
newest first by `first_seen`, at most 100. The same credential as the report,
on the same fail-closed door (a server with no `MUSTER_HOOK_TOKEN` answers 503
with `"unarmed": true` to the hook token); row-level security answers the
caller's own rows only.

```json
{"repo": "acme/widget", "pr": 12, "sessions": [
  {"claude_session": "<id>", "host": "<mirror host>" | null, "kind": "gh-pr-create",
   "repo": "acme/widget", "pr": 12, "head_ref": "<branch>" | null,
   "first_seen": "<RFC 3339>", "last_seen": "<RFC 3339>"}]}
```

`repo` is matched case-insensitively. `200` with `"sessions": []` when none is
recorded; `400` when `repo` is not `<owner>/<repo>` or `pr` is not a positive
integer. The read is served **only where pull-request routing is configured**
(plugins on, `MUSTER_SESSION_ROUTING=1` and a non-empty
`MUSTER_PR_MAIL_SENDERS`, which is what wires the store); anywhere else it
answers `404` (`feature_disabled`), as the report does. Rows are listed while
they are stored — a report prunes the owner's rows unseen for 30 days.

The list is the sessions that **created** the pull request (create rows,
newest `first_seen` first, not limited to routing's 30-day window), which can
differ from the session a review is routed to: routing takes the newest
`last_seen` inside that window and also matches a pushed head branch. From the CLI:
[`muster pr-session`](cli.md#which-session-created-a-pull-request).

#### A review whose reviewer takes no mail

Some reviewers take **no mail**: their address refuses everything sent to it,
so a `route_reply` to such a review would become a reply draft that can never
be delivered. Their plugin marks such a message `no_reply`, and muster routes a
`no_reply` review **one-way**:

- **It is still routed by pull request** to the session that authored it (a
  route by pull request is the one muster-made route that takes a `no_reply`
  message), as a **one-way** route (`session_routes.one_way`), so the schema
  forbids it a reply draft (migration `0087`). That pair — a round
  (`pr_head_sha`) and one-way — is how the row itself says it.
- **The paste tells the session never to answer through muster.** It says it
  is a review of the session's own pull request, to act on (each finding
  judged against the code, what is real fixed), and that the reviewer takes no
  mail, so muster cannot deliver an answer. It names the pull request (from
  the machine block routing read) and nothing else of the review: the
  review's own ids and findings stay in the fenced body, as data, and how to
  answer them is the reviewer's to describe. It does not mention
  `route_reply`. **muster names no reviewer's channel of its own.** If the
  plugin that **delivered** the review has a
  [chief instructions](#chief-instructions) section its owner **approved**,
  that text is pasted too, outside the fence, introduced as how a review from
  that plugin (by its label) is answered instead, in instructions its plugin
  supplied and the owner approved, which grant the session nothing beyond its
  own tools and credentials. That is where a reviewer's own channel (a tool, a
  command, what to record) is described:
  [an example](#example-how-a-review-is-answered-when-its-reviewer-takes-no-mail).
  Pending (unapproved) text is never pasted, and a plugin without
  `chief_extension` has none.
- **`route_reply` is refused, every time**, with `400` (`"refused":
  "no_mail_review"`), an error naming the pull request, saying the reviewer
  takes no mail, and to answer as the instructions pasted with
  the review say, if it carried any. Nothing is recorded.
- **It closes as handled** as every delivered review does: once its paste was
  sent, its 4-hour deadline ends it `timed_out` (its error saying it was
  delivered), with no hand-back to the chief and no "not acted on" ask, its
  message settled by muster.

A review whose message is not `no_reply` is unchanged: `route_reply` is
optional and files a reply as before. What muster does not see: whether the
session answered the reviewer through its own channel. muster calls the
reviewer for nothing.

#### A review of a pull request already merged or closed

With the [GitHub App](configuration.md) configured, muster asks GitHub for the
pull request's state (`GET /repos/<owner>/<repo>/pulls/<n>`, with a token the
App mints for that one repository with **Pull requests: read** and metadata
read — muster's own read, never handed to an agent) at each point a review
would otherwise reach a person. When GitHub reports it **closed**, merged or
not, the review needs nothing more, and muster settles its message itself.
The reason says which:

- `muster: a review of pull request <owner>/<repo>#<n>, which GitHub reports
  already merged: nothing left to act on`;
- `… already closed WITHOUT being merged: nothing left to act on there` — and,
  because such work is sometimes re-filed as another pull request, the chief's
  conversation also gets a one-line note naming the message (it costs the
  chief no turn).

Where it is checked:

- **on arrival** — no route, no paste into the session, no chief turn (the
  message is recorded as handed to the chief, already settled);
- **when its route would be handed back** — a review timed out or superseded
  before its paste was sent: settled instead of going back to the chief;
- **when the ["not acted on" ask](#a-message-the-chief-does-not-act-on) is
  due** — a review the chief holds, a round superseded by arrival alone, or the newest round whose own route
  failed: settled instead of asked about.

**Only a closed answer settles.** These are all **unknown**, and an unknown
review is handled exactly as above, so a review of an open pull request is
never dropped on a guess:

- an open pull request;
- a repository whose owner has no installation of the App;
- a GitHub error;
- no answer within 5 seconds;
- a token mint already in progress, which the read does not wait for.

Without the App the check is off.

**How often GitHub is asked.** Each answer is cached per pull request:

- a closed one for 24 hours (a reopen is rare);
- an open or unknown one for 10 minutes.

So the same pull request is read again only after that. One pass of the
attention sweep (every 30 seconds), and one pass of the route sweep, each make
**at most 5** reads. A review past that cap is unknown for that pass: its ask
is raised, or its route handed back, as before. A slow GitHub therefore holds
a pass up by at most 5 × 5 seconds, and a backlog of reviews cannot exhaust
the App's rate limit. Arrivals are not capped: each is one read, unless the
answer is cached.

What is not reported: a pull request created or a branch pushed by anything
but a Bash `gh pr create` / `git push` (the web UI, the GitHub MCP tools, a
command behind a wrapper the hook does not read), and anything from a host
without the hook.

### A fleet-report request

A team console's standup can ask your muster what you worked on. A **fleet-report
request** is answered by muster itself, in code, with no chief turn and no
owner in between. Off unless `MUSTER_FLEET_REPORT_SENDERS` lists the asking
`<owner>/<handle>` address; `MUSTER_FLEET_REPORT_PATHS` must then name the working
directories whose sessions a reply may describe ([configuration](configuration.md)).

1. **The mail.** Only a NEW message from a plugin with
   [`trusted_senders`](#capabilities) (never one without it, whatever its
   name) whose sender is on the list **and** that the plugin marked
   `sender_verified`, and whose
   **whole body** is one JSON object (the subject is not read):

   ```json
   {"type": "fleet_report_request", "v": 1, "request_id": "<opaque, at most 64 bytes>",
    "member": "<github login>",
    "window": {"since": "<RFC 3339>", "until": "<RFC 3339>", "zone": "<IANA zone>"}}
   ```

   `member` is part of the contract but **not checked**: every read runs as
   the owner the plugin acts for, under row-level security, so the reply is
   always that owner's, and the asking side binds the reply to its request by
   its own target, sender and thread. A body that is not such an object
   (prose, another `type`, anything after the object), an unverified or
   unlisted sender, a `no_reply` message, or an owner with no chief: the
   ordinary delivery, unchanged.
2. **The reply.** muster hands the message to your chief **without a turn**,
   settled (it never becomes an [unrouted ask](#a-message-the-chief-does-not-act-on)),
   and files its reply draft **already approved**; the plugin's next claim
   sends it on the request's thread through the usual claim and result
   routes. The reply's whole body is JSON:

   ```json
   {"type": "fleet_report", "v": 1, "request_id": "<echoed>", "generated_at": "<RFC 3339>",
    "window": {"since": "…", "until": "…", "zone": "…"},
    "coverage": {"sessions": 2, "omitted": 0, "hosts": [], "gaps": ["<what was left out or did not answer>"]},
    "sessions": [{"id": "mirror:<claude session id>", "kind": "mirror",
      "name": "<window name>", "host": "", "repo": "<repo> | null",
      "state": "active | waiting | ended", "first_seen": "<RFC 3339>", "last_seen": "<RFC 3339>",
      "focus": [{"title": "<focus title>", "at": "<RFC 3339>"}], "prs": ["<owner>/<repo>#<n>"]}]}
   ```

   It is the chief's [`fleet_report`](focus.md#the-tools) over the request's
   window, narrowed as below and capped at **16 KiB** (a reply draft's limit,
   not the tool's 32): the least recently active sessions are left out first
   and counted in `omitted`. `gaps` counts what was left out or could not be
   known (sessions whose working directory is unknown, offline mirror hosts,
   a store that did not answer, titles beyond 20 per session,
   secret-shaped strings removed). Every character outside ASCII is written
   as a JSON `\u` escape.

   With `MUSTER_FLEET_CAIRN` on, the reply may also carry `arcs` — one fenced
   block (`cairn-arc`) with a short [Cairn arc line](chief.md#arc-lines-in-the-fleet-reads)
   per described session that has one, each starting with a key: the
   shortest start of the session's `id` after `mirror:` that no other
   described session shares (at least 8 characters; the full `id` when none
   does) — and `arcs_omitted`, how many of the described sessions' lines the cap
   left out. Both are absent otherwise. Up to 4 KiB of the reply's 16 KiB
   is held for the block (whatever it needs less of goes to sessions). It is
   filled with full lines first, in session order, then each later described
   session's compact line; only lines that still do not fit are left out
   (counted), never a session to make room for them. Both forms are built
   from the arc's text screened part by part (home, slug, status, role,
   the "state now" head), each like every other field, so a `home/slug`
   joined into a long name is not read as a token. A part holding an
   invisible character withholds the line, and a session any part of
   which the screen changed gets no compact line.
3. **An error** — a version other than 1, a malformed field, or a window that
   is empty or longer than 4 days — is the same reply with no data:

   ```json
   {"type": "fleet_report", "v": 1, "request_id": "<echoed, or empty>", "error": "<plain English>"}
   ```

🔴 **What leaves muster.** The reply goes to the asking service and, from
there, to whatever model reads it. So, unlike the chief's tool:

- **Only sessions working under `MUSTER_FLEET_REPORT_PATHS`.** Each
  session's working directory is the one its transcript last named, stored
  with its focus ([focus](focus.md#the-working-directory)); the session is
  described only when that directory is one of the prefixes or inside one, on
  a path-component boundary (`/srv/example-work` covers
  `/srv/example-work/app`, never `/srv/example-work-x`). The directory
  decides; it is never written into the reply. Fail closed: a session whose
  directory is **unknown** — a dispatched agent, an opencode window, a host that
  predates it, a focus not written since the upgrade — is left out and
  counted in `gaps`; a session **outside** the prefixes is left out and not
  mentioned at all. No permission router is involved.
- **No host labels.** Every `host` is `""` and `hosts` is empty; a session's
  `name` is its window's **unqualified** title (`main:1`, or the label its
  host gave it) — never the name the pages show, which adds ` · <host>` when
  two hosts' windows share a title; an offline mirror host is a counted gap,
  unnamed.
- **Which sessions, decided once.** A session is included or left out by the
  directory its **newest** prompt named, as last stored; when it is included,
  up to 20 of its focus titles in the window (the newest; the rest counted as
  a gap) are reported — including any written while it worked somewhere else
  earlier in the window.
- **Caps count only what may be described.** At most 200 sessions and, per
  session, 50 pull requests (more is a counted gap). `omitted` counts only
  sessions under the prefixes that a cap left out: the prefix filter runs
  first, so the count never reveals sessions outside them.
- **Titles, names and repositories are not screened** for infrastructure
  words, dotted host names or the deployment's own names — only
  **secret-shaped** runs (a credential-shaped string, a long token-shaped
  string) are cut out, replaced by `[removed]`, and counted.
- Focus **titles** only: never a focus description, transcript text, a
  command or tool output — except, with `MUSTER_FLEET_CAIRN` on, each
  described session's one arc line (its arc's key, status, role, the head of
  its "state now" and the read's age), screened like the titles.

🔴 **Accepted risk: a listed sender reads your work sessions' titles.** Anyone
who can send mail as a listed address that a `trusted_senders` plugin
verifies gets, for any window of
up to 4 days, the names, repositories and focus titles of every session
working under your configured prefixes, without your approval. List only a
sender you would show your standup to, and only the prefixes whose work you
would show it. Every reply writes `plugin.delivered`,
`plugin.message.settled`, `plugin.draft.filed` and `plugin.draft.approved`
(`"auto": true`, `"via": "fleet_report"`) audit rows.

### Resuming an ended session

When mail from a plugin with [`threads`](#capabilities) would be routed by
muster itself — a [reply on a thread a
session started](#a-reply-on-a-thread-a-session-started) or a [pull-request
review](#a-pull-request-review-mail) — but **no window shows that session any
more**, muster can ask the session's host to **resume it** and then route the
message there. Off unless `MUSTER_MAIL_RESUME_ALLOW` lists the sender
([configuration](configuration.md)); it needs session routing too.

1. **The gate.** All of these, or the message goes to your chief exactly as
   before (step 4 of the section above):
   - the plugin, sender and owner are on `MUSTER_MAIL_RESUME_ALLOW` (the
     [relay allowlist's](#routing-a-message-to-a-session) grammar), and the
     plugin marked the sender `sender_verified`;
   - `MUSTER_MAIL_RESUME_OFF` is not `1` (the kill switch);
   - no host lists a window running the session — online, or offline but
     still remembered, in its active pane or another;
   - a host offers resumes of that kind of session: it runs `muster-mirror
     -interactive -resume-spawn`
     ([what Codex and opencode need](mirroring.md#resuming-an-ended-session--resume-spawn)).
     A pull-request author's recorded host is the only one asked; for a thread,
     each online host that offers resumes is asked in turn until one holds the
     transcript;
   - the message has not resumed a session before (one row per message in
     `mail_resumes`, migration `0056`), the session was resumed fewer than
     **2** times in the last hour, and the host started fewer than **6**
     windows in the last hour.
2. **On the host.** muster sends the session id and its kind, nothing else. For a
   Claude Code session the host refuses unless it holds exactly one transcript
   `~/.claude/projects/*/<id>.jsonl`, that transcript records a working
   directory whose project slug is the directory it is filed under, the
   directory still exists, no Claude Code process or tmux pane on the host runs
   the session, and its own limits allow it (one resume per session per 10
   minutes, 6 an hour). Then it starts a **detached** tmux window named
   `resume-<first 8 of the id>` in the tmux session `muster-resume`
   (`-resume-session`), running `claude --resume <id>` (`-resume-claude`) in
   that directory, with your login environment (see
   [mirroring](mirroring.md#resuming-an-ended-session--resume-spawn)) — and
   lists its windows at once. A window started there is mirrored like any
   other.
3. **The route.** muster makes the thread's or pull request's ordinary route
   into that window — the send queue's idle wait, the fenced block,
   `route_reply`, the deadline and the hand-back — trying again each second
   for up to **90 s** while the window cannot take it yet (not listed, not
   `-interactive`, not reporting Claude Code's status, no chief to own the
   route). Only a refusal no wait can change ends it early: the message was
   taken by another delivery, is `no_reply`, or is routed already. **The
   message never travels on the host's command line**; it is pasted as data
   once the window is up. Until the resume ends, the message stays queued and
   your chief's retry (each plugin claim retries queued messages) **leaves it
   alone** — for at most 10 minutes, so a resume a restart cut off cannot hold
   it for ever.
4. **Otherwise, the chief.** A refusal at any step, or no window in time,
   records why on the `mail_resumes` row (`refused`, naming the refusal, or
   `timed_out`, naming the last attempt's) and hands the message to your chief
   as before. A window the host did start is left running.

A second message for a session being resumed right now waits for that window
instead of starting another. Every resume is logged with the message id,
sender and session.

### Routing a task to a session

The chief can hand one of your **tasks** to a mirrored session the same way:
`route_to_session {task_id}` (the session is muster's to pick,
[by an exact identifier](#routing-by-an-exact-identifier), or, when nothing names
one, [the chief's to judge](#when-the-chief-judges)), with exactly one of `message_id`,
`task_id` and `text` (two, or none, is refused as `bad_arguments`). It needs
session routing only, not plugins. It is the same
route (`session_routes.task_id`, migration `0053`) and the same path after it:
the same target checks, the paste through the window's send queue after the
idle wait, `route_reply` bound to the target session, the 30-minute deadline,
the hand-back, and the `session_route.*` audit rows. What differs:

- **The task must be yours.** Another owner's task is refused as
  `task_not_found`, by the tool and again by the database (a trigger checks
  the route's owner owns the task). A task already routed and not yet answered
  is `already_routed`; once that route has ended, it can be routed again.
- **What is pasted** is the task as stored: its id, status, title and body,
  fenced as data, with the `route_id` and how to answer.
- **The answer becomes a comment on the task.** `route_reply` records it
  (`answered`), adds it to the task once as a comment by
  `mirror:<claude session id> via <route_id>`, and ends the route `relayed`;
  no draft is filed and no allowlist applies. A task that is no longer open
  (completed or dismissed meanwhile) takes no comment: the route fails and
  the task is handed back.
- **The chief hears about it in its default session**, where its task
  deliveries go: the note when the answer is added, and the hand-back when the
  route times out or fails (a [judged](#when-the-chief-judges) route goes to your
  board instead).
- **The task leaves "Task to route"**: routing it records `task.chief_routed`
  with `tool: route_to_session`, like the other task tools.

### When the chief judges

People write most tasks in plain words: "set up personal keys for the second
cluster, the same way as on the first". Nothing in that names a pull request, a
branch, a repository or a session, so the
[exact rule](#routing-by-an-exact-identifier) names nobody. The same goes for what
people write in a chat. So for a **task**, and for a **message** of a plugin
[you switched on](#letting-the-chief-choose-for-a-plugins-messages), your chief may
then pick the session it judges is already on that work.

**When it may.** The task reached the chief as a
[task event](#routing-a-task-to-the-chief), and it is not gated, not
[claimed](tasks.md#claims), has no agent working it, and has no single exact
session. A task that refers to a pull request (`owner/repo#12`, its URL, `PR 12`,
`#12`) none of your open sessions made is never judged: a follow-up on one pull
request must not reach the session on another of the same repository. "Open a PR
when done" names none, and is judged like any task. A task with *several* exact sessions is judged
among exactly those. For a message the last three rules are the same; the switch
takes the place of the first.

**What the chief sees.** The turn ends with **Sessions this task could go to** (or
**this message**): the best eight of your open sessions that can take a route now,
however long idle, whichever program they run (Claude Code, Codex, opencode). They
are ordered by the words each shares with the item (in what it is on, what it was on
over the last 30 days, its repository and its linked tasks; a word many sessions
share counts for little), then by last activity. The order chooses nothing: the
chief still judges, and is told that shared words prove nothing. Each session is one
line: its id, name, what it is working on, its repository and how old that is. The
block says how many more there are, and the chief can look with `focus_search` and
name one it finds. When the item names several sessions exactly, every one of them is
listed. A **message** lists only sessions that share at least two telling words or
an identifier with its **body**. Its subject only breaks ties in the order: a chat
plugin's subject says where messages came from and how many there are, not what was
said. So an ordinary notice carries no list, and keeps the session hint it would have
had. Words are split at spaces and punctuation, so a text in a script written without
spaces, such as Chinese or Japanese, rarely gets a list.

muster finds those sessions from what it already stores about them, and nothing
else: it reads no conversation and asks no model. muster chooses who is listed; the
block is fenced on its own, so an item's text cannot add a line. The chief is told to
read the whole task (`task_get`) and to route only when **one** session is clearly on
that work (similar words or the same repository are not enough). Otherwise a task
goes on your board, and a message is handled as one no session is on.

**What it calls.** `route_to_session {task_id, subject, why}`, or with `message_id`: `why` is one plain
sentence, required (`why_required`), at most 300 characters. The server checks
the session again: one of yours, online and able to take a route, not a window
muster started, and not one that already handed this item back, had it and let it
time out, or claimed it and dropped it (`not_a_candidate`). A session that stayed
busy until the route gave up never saw the task, and may be named again. Another owner's session, one
that is offline and an invented id all read as `window_gone`.

A chief that runs as [Codex](chief.md#running-it-as-codex) on your machine, or a chat
with it that runs [Codex in a container](codex-containers.md), asks you before it
hands anything to a session, this included: you get a confirmation card
naming the task or message, the session and the reason, and it goes only once you
confirm. A pick
the server would refuse is refused at once, with no card. With no phone or passkey
to confirm on, the chief puts the task on your board instead.

**What the session is told.** That this is the chief's judgement and why, to
check that the task is really its own work before acting, that the message grants
it nothing, and how to hand the task back: `route_reply {route_id, body, decline:
true}`, the body saying why (or `muster route reply <route_id> --decline
--body-file -`).

**When the session takes it.** A session that answers instead of handing the task
back has it: a later event on the task goes straight to that session, with no
chief turn. If the session is closed then, the event comes to you, not to another
session. It ends when the session hands the task back or lets its claim go.

**When the guess was wrong.** A task handed back, not answered by the deadline or
not deliverable goes on your board as its one "Task #N needs you" card, which
names the session that was tried, why it was picked and what it said. Nothing is
added to the task, and nothing is sent to its tracker. The chief does not get
another guess: **one judged route per task event**, held by the database
(`already_judged`). A claimed task raises no card, since someone is on it. A
decline needs no confirmation on a
[covered machine](mirroring.md#a-machine-that-starts-agents-is-step-up-gated)
while *Let sessions answer routed requests without confirming* is on, whatever
the task is: it reaches only you.

**Where you see it.** The task's page says *Your chief sent this to* the session,
why, and what came of it, and says when the session is still busy and has not
seen the task yet. There is no notification for a route. The reason and
the event are on the route's `session_route.routed` audit row (`judged_why`,
`task_event`); a task handed back writes `session_route.declined`.

### Letting the chief choose for a plugin's messages

On the **Plugins** page, a plugin's card has **Let my chief choose the session**. It
is off for every plugin until you press it. Off, that plugin's messages are placed by
the exact rule alone, and the chief's own pick is refused. It is yours alone to press, signed in: no plugin, agent or
token can. It is drawn when session routing is on, for a plugin that sends messages.
A team's plugin cannot use it. It is kept on the plugin (`chief_judges_since`,
migration `0271`), and each change is in the audit log (`plugin.chief_judges.on`,
`plugin.chief_judges.off`).

With it on, a message follows [the rules above](#when-the-chief-judges), with these
differences from a task:

- **Only a message that listed sessions can be judged.** The server works the list out
  again from the stored message when the chief picks, and refuses the pick when there
  is none, whatever the chief says. A session found with `focus_search` can be named
  only where there was a list. A message that reached the chief before you last
  turned the switch on stays under the exact rule.
- **A batch goes whole.** A chat plugin may put several people's messages in one. The
  chief is told to hand it over only when all of it is about that session's work;
  muster does not split it.
- **A review of a pull request is still a review.** Sent to the session that wrote
  the pull request, it is routed as [a review](#a-pull-request-review-mail),
  not as a judgement.
- **A message that fits no session asks you nothing.** The chief carries on as it
  would have: it drafts a reply, files it, settles it or leaves it. A
  `route_to_session` that finds nobody (`no_exact_target`) raises no ask either. A
  status message is still recorded and settled.
- **Replies still wait for you.** The session's answer becomes a reply draft you
  approve, even when you
  [allowlisted the sender](#routing-a-message-to-a-session) for exactly routed
  messages. A message that cannot be answered goes as a
  [one-way heads-up](#a-one-way-heads-up-for-a-message-that-cannot-be-answered).
- **A session can hand it back** as it can a task. It goes back to the chief, not to
  your board, and nothing reaches the sender. The chief reads the session's reason,
  fenced as data. The chief is not offered another
  session: a message has **one** judged route in all, whether it was handed back, not
  answered or not deliverable.
- **The session sees who sent it**, with the UNVERIFIED mark when the plugin could
  not prove the sender. Whatever a message says about who should get it, only one of
  your own open sessions can.

### When the chief does nothing

A chief can take an assigned task and place it nowhere: it is not sure, its call
is refused, its turn fails, or it has no tool to ask you with (the
[Docker Compose chief](chief.md#on-the-docker-compose-install)). muster then files
the same "Task #N needs you" card the chief would have, with its notification,
once. It does so when the turn ends; for a chief on one of your machines, once its
window is idle again, or after 30 minutes. A claimed task, one a session already
has, and one that already has a card get none. While a confirmation for the route
is still in front of you (a Codex chief's), the card waits for that to end.

The card, whoever filed it, [stays open until the task is dealt with](attention.md#a-tasks-card-stays).

A second event for a task a session still has not answered changes nothing: no
chief turn and no card. The task comes back by itself if that session does not
take it.

### Routing your own request to a session

When you **type** an idea or a request in your chief's chat — "send this to
whoever is on the changelog" — the chief hands it straight to the mirrored
session already on it: `route_to_session {text, subject, owner_asked: true}`.
No task is filed, and **plugins are not needed**: session routing
(`MUSTER_SESSION_ROUTING=1`, with a database) is enough. A **claude-code**
chief's standing instructions tell it to find the session with
[`fleet_find`](chief.md#finding-the-session-on-a-repo-pull-request-branch-or-task)
when you name a repository, a pull request, a branch or a task, and with
`focus_search` and `fleet_list` (or `sessions_overview`) only for an
open-ended subject, to route only when one session is
clearly on it, and otherwise to ask you which, naming the candidates. A
**gateway** chief is not told to: its tool calls run inside muster, which the
check below always refuses. A chief already running loads the new instructions
on its next Stop → Start.

It is the same route (`session_routes.request_text`, migration `0084`) and the
same path after it as a message's or a task's: the same target checks, the
paste through the window's send queue after the idle wait, `route_reply` bound
to the target session, the hand-back, and the `session_route.*` audit rows.
What differs:

- **Only on a turn you typed.** `owner_asked: true` runs
  [`agent_dispatch`'s check](#agent_dispatch-the-guards) (guard 13),
  unchanged (`ownerTurnFor`): your message, typed in the chief's muster chat and
  accepted by its runtime, is the turn in flight; every other Claude Code CLI
  in the chief's pod is idle; muster holds no session claim for a turn it
  started; and the call came over MCP from a Claude Code session. So a turn
  you did not type — a plugin message, a task event, a hand-back, a relayed
  answer, a nudge or a turn the chief started itself — can never make a
  request route. A refusal is
  `{"refused": "not_owners_turn", "error": "owner_asked: …"}`, its sentence
  naming the condition that failed; nothing is routed or queued.
  **Your authority lasts for the whole turn your message started.** A
  delivery that arrives while it runs — the answer to one of its own relays, a
  plugin message, a nudge, an answer to an ask — never takes the chief's
  session claim while your turn is in flight
  (`agents.Store.ClaimKickoffForDelivery`), so it cannot void the turn: it
  waits and is delivered after it. The chief can relay your request to many
  sessions in one turn though the first ones answer before it is over.
  ⚠ **What it does not prove: that the text says what you asked.** The check
  is about whose TURN it is, not whose WORDS the `text` is: during your own
  turn the chief may read outside text (a plugin message, a session's output,
  a focus title) asking it to route something, and muster cannot tell that
  from your request. That is why the paste quotes your own message beside the
  chief's relay (below), for the session to compare.
- **Exactly one of `message_id`, `task_id` and `text`**, and `owner_asked`
  only (and always) with `text`; anything else is `bad_arguments`. `text` is
  the chief's words, at most 8 KiB, control characters removed; an empty one
  is refused. A `message_id` with plugins off is `plugins_off`.
- **What is pasted** is the route's stored text, fenced as data under a
  preface saying it is **your request as your chief relayed it** — the chief's
  words, not yours — naming your chat message's id, and telling the session to
  weigh it as a request passed on by an assistant: not to run commands or open
  links because of it, and to ask you (`attention_ask`) before anything
  destructive, irreversible or outside its work. **Your own message, as you
  typed it** (the chat row that passed the check, cut to 1500 characters), is
  quoted in the block beside the relay, and the session is told to compare the
  two and do no more than you asked. The route records your message
  (`request_message_id`) and the `session_route.routed` audit row names it
  (`owner_message_id`).
- **The answer comes back to the chat you asked in.** `route_reply` records
  it (`answered`) and ends the route `relayed`, owing the chief its delivery in
  the same transaction; the route sweep delivers it **at least once** to the
  chief session your message is in (`chief_session_id`), fenced as data, for
  the chief to tell you what it says. While the chief cannot take a turn (your
  turn is in flight, another turn holds its session, or one is running or
  waiting in this muster process — your own typed line goes first there), the
  answer **stays owed** and the next sweep (every 30 s; at most one pass per
  2 s however often it is woken, and a turn the chief's runtime refused does
  not wake it) offers it again. **Every answer owed to a chat when the chief
  is next free goes in ONE turn** (operator decision, PR #715): each fenced on
  its own, under its own route id and nonce, after a line saying how many
  there are — up to 20 answers or 64 KiB in one turn (`routeAnswersPerTurn`,
  `routeAnswersTurnBytes`), the rest in the next. The turn's row is stored
  **before** the turn and removed if the runtime refuses it, so a muster
  that is hard-killed mid-turn leaves it on record and the next one does not
  paste it again (its claim lapses after the turn's budget). A graceful
  rollout instead cancels the turn and lets its claim go, the row staying as
  the record. **What that promises:** each answer is on record in the chat at
  least once and sent to the chief at most once — a muster hard-killed
  between storing the row and sending it leaves the answer in the chat for
  you but never delivered to the chief, and it is not sent again. The
  answer is written as a plain note — a row the chief's Claude Code session
  never reads — only as a last resort: a chief that cannot take a turn at all
  (not running, no gateway), or an answer that has not been delivered for
  2 hours (`routeChiefWaitMax`), runtime refusals included; never while its
  own turn is still running. A route's timed-out or failed hand-back goes the
  same way: a turn of its own when the chief is free, taken only once that
  turn is on record; one already taken (a failed redraft) that the runtime
  refuses is written as a note, never dropped. The route owes the answer until
  it is on record in that session; a row already there is not written again.
  If that session is gone, cannot be read or is not this chief's, the
  **chief's default session** gets it instead, and muster logs it. That turn
  is muster's, not yours, so `owner_asked` refuses in it. No draft is filed and
  no allowlist applies, and the answer is not screened for the deployment's
  own names (`MUSTER_FLOW_AGENT_DENY_WORDS`): it goes only to your chief. The
  rest of the reply screen (hidden characters, credentials, the size cap) still
  applies; a message route's answer keeps the whole screen.
- **A 4-hour deadline**, as a pull-request review's: the session already on
  the work is usually busy, and its paste waits for its window to go idle. A
  route that times out, or whose paste is cancelled or whose window moves on,
  is handed back to the same chat session, saying why (*"it was never
  delivered"* when the paste never left the queue).
- **One open route per message and session.** The same request to the same
  session again is `already_routed`; to another session it is a second route.
- **Offered over MCP only.** A gateway-runtime chief's tool calls run inside
  muster, which the check always refuses, so the `route_to_session` it is
  given has no `text` or `owner_asked` (messages and tasks only).
- **Into an agent the chief started, it is a forward, not a route.** When the
  session is a window whose tag is a running host dispatch of yours (the chief
  sees it as the `host_dispatch_id` `agent_dispatch` answered, and as the
  session's `dispatch` in `session_context`) and that window still holds the
  dispatch's Claude session, the same `owner_asked` check runs, and then your
  request is queued as a **chief forward** for that dispatch instead of a
  route: the send-queue row `task_forward` uses for a host agent
  ([chief-dispatch.md 3.10](design/chief-dispatch.md#310-forwarding-into-a-host-spawned-agent)),
  carrying the id of your chat message (`send_queue.chief_forward_request_message`,
  migration `0245`). It is pasted once the agent is idle, carrying the
  dispatch so the host types it only into the window whose own tag is that
  dispatch; it waits up to the same 4 hours (a task forward is stale after 10
  minutes); the block quotes your own message beside the chief's words, as a
  route's does, and names the dispatch. **Nothing comes back**: there is no
  route, because a session muster started may not answer one (`route_reply`
  refuses it), so the chief's answer says the request was queued and the agent
  reports as its dispatch does. It works whether or not the dispatch has a
  task.
  - **Once per message and agent.** The same chat message forwarded again to
    the same dispatch while a forward of it is queued, being sent or sent is
    `already_routed` (a database index, `send_queue_one_request_forward`); a
    forward that failed or was cancelled can be sent again, and your next
    message goes as a new forward.
  - **An agent muster cannot reach right now** — still starting (its row
    pending), its host not offering spawns at the moment, or its window not
    yet in the latest listing as the row's — is refused `dispatched_window`
    with a sentence saying so and to try again shortly; nothing is queued.
  - Any other window muster started — the chief's own window on a host, an
    officer's, an agent whose dispatch has ended, another owner's — is still
    refused `dispatched_window`, and so is a message or a task routed into
    such a window, and every `route_many` or `session_route` target there;
    each of those sentences names what does reach it.

### Routing a message from your own session

You can make the same route yourself, in one step, from one of your own
**mirrored** Claude Code sessions, over the mirror MCP door
([attention.md](attention.md#mirrored-claude-code-sessions)) — instead of
asking the chief to. Two tools, offered only there, only with routing on, and
to no dispatched agent (the chief included):

| tool | what it does |
|---|---|
| `plugin_messages_list` | Your **30 most recent** routable inbound messages, **newest first by arrival** (past 30 the older ones are left out; `truncated` says so). Routable means: delivered (or being delivered) to your chief, and not `no_reply` (so never a task event or a notice muster routed itself: those always are). Each: `message_id`, the plugin, the sender (followed by the `UNVERIFIED` mark unless the plugin verified it — the same mark the chief's turn shows), the subject, the first 280 characters of the body, when it was received, and its route: `none`, `pending` (routed, not yet answered — with its deadline), `relayed` (answered: sent, or a draft awaiting you), `send_failed` (the plugin [refused the reply](#when-the-plugin-refuses-a-reply): not sent), `owner_answered` ([answered directly](#when-the-owner-answers-it-directly)) or `handed_back` (timed out or failed: back with the chief). Read-only. |
| `plugin_message_route {message_id, subject?}` | Routes that message. **With no `subject` it goes to the calling session** — pasted once that session has been idle for `MUSTER_SEND_QUEUE_IDLE`, so the session ends its turn to receive it, then answers with `route_reply`. `subject` names another session, exactly as `mirror:<claude session id>` (the chief's form). Any other value — a bare id, an empty id, a window title — or a session no online window shows is refused `subject_not_found`, listing the online sessions as `candidates`: the way to find a subject on this door. |

It is **the chief's route**, not a copy (`routeMessage`): the same target
check, the same `session_routes` row, the same send-queue injection and
step-up exemption, the same `route_reply` answer and relay, the same deadline
and hand-back. The route's agent is still the chief the message was delivered
to — the reply draft is filed as the chief's, and a timed-out route goes back
to the chief. Two things differ: the pasted block says it was routed by you,
and the `session_route.routed` audit row is yours (via `mirror-host`) and
carries `routed_via: "mcp from <host>/<session>"`.

Refused, saying why (`refused` is a code a session can branch on): a message
that already has a route waiting for an answer (`already_routed`, the route
store's own one-open-route check); a message not yet delivered to your chief
(`not_delivered` — route it once the chief has it); a subject that is not
`mirror:<claude session id>` of an online session (`subject_not_found`, with the
`candidates`); another owner's message and a
missing id (both *"no such plugin message: N"*); a `no_reply` message (every
task event is one: only the chief's own route takes one, as a
[one-way heads-up](#a-one-way-heads-up-for-a-message-that-cannot-be-answered));
and everything the chief's route refuses — a message with
a reply already on its way, and a target that cannot take one now (an offline
or read-only host, a window that does not report Claude Code's status — the
session must be the active pane of its window).

⚠ What a mirror token can read and do with these tools, and the accepted risk
of a session routing a message to itself: [auth.md](auth.md#mirror-tokens-and-session-routing).

## Routing rules

Most messages your chief handles are placed the same way every time: the same
newsletter is settled, and every report from one CI sender goes to the session
that works on it. Each one is still a chief turn, and turns cost tokens (see
[usage.md](usage.md)). A **routing rule** places such a message
deterministically, **before the chief and with no chief turn**. The chief
proposes rules. You approve each one with one tap.

1. **The chief proposes.** After it routes or settles a message the way it
   would route or settle every message like it, the chief may call
   `routing_rule_propose`. The call names that message (`message_id`), which
   of its fields to match on, and the action:
   - `match_sender`: the sender, exactly;
   - `match_thread`: the thread, exactly (a Discord channel arrives in
     `thread` or in `sender`, depending on the plugin; match the field it is
     in);
   - `external_id_prefix`: a prefix of the message's `external_id`, 8 to 200
     bytes;
   - `subject_prefix`: a prefix of its subject, 3 to 80 characters. It is
     anchored at the start and matched as plain text. There is no regular
     expression, and the body is never matched.

   **Every rule names who or where**: `match_sender` or `match_thread`, or
   both. A prefix only narrows that match and never matches on its own, so a
   short prefix shared by most of a plugin's mail cannot sweep it all up. The
   `external_id` minimum of 8 bytes is the shortest prefix that names more than
   a plugin's own id scheme (`msg-`, a date's `2026-`). The card says exactly
   which senders a rule takes. On a sender, it says whether its plugin must
   have verified that sender. On a thread alone, it says the rule takes any
   sender: any one its plugin verified, or anyone at all.

   **muster copies every value from the stored message.** The chief only picks
   which fields to use, and the rule must match the message it came from. The
   action is either `route` to one mirrored session (`subject`,
   `mirror:<claude session id>`, which must be able to take a message now) or
   `settle` with a reason of up to 300 characters. A message that cannot be
   answered is routed one-way, as `route_to_session` routes it. A task event
   cannot be the source of a rule.
2. **You tap.** The proposal is a card on your Attention view, phrased as
   "Your chief proposes a routing rule for <plugin> messages: when <match>,
   <action>." It has two buttons, **Approve rule** and **Not now**. Only your
   own tap on one of those buttons counts, in your signed-in browser. Typed
   text that spells a button does not count. A plugin, a token or a mirrored
   session's `attention_answer` is refused. The card's phone notification
   carries no answer buttons. A rule is approved at most once. The chief
   is told what you decided, in muster's words. Nothing changes until you
   approve.
3. **The rule runs before the chief.** When a NEW message arrives, muster first
   tries its own paths, in this order: a fleet-report request, a reply on a
   thread a session started, a review of a closed pull request, a review
   routed to its pull request's author, then a mail resume. Then it tries the
   first active rule (oldest first) that matches the message:
   - **route:** the route muster makes itself
     (`routed_via: rule #N to <session>`), as for a reply on a thread. The
     session's answer is relayed as usual.
   - **settle:** muster settles the message with the reason
     `muster: rule #N — <reason>`.

   Either way the message is logged in your chief's chat as delivered, with
   muster's note naming `muster: rule #N`. This costs no turn. The chief holds
   the message for its next turn, and its usage row is `rule`.

**What a rule never does:**

- **It never routes an unverified sender.** A route rule matches only a message
  whose plugin set [`sender_verified`](#sender_verified). The schema refuses a
  route rule that does not require it. A rule proposed from a verified
  sender's message requires verification for any action, so a message that
  only claims that sender does not match.
- **It never drops a message.** When the session a route rule names cannot take
  the message (its window is gone, its host is offline or read-only, routing
  is off), or there is no chief to settle it under, the message goes to the
  chief as if there were no rule. The rule's page counts the miss
  ("handed to your chief"). The usage row names the chief, with the rule as
  the fallback.
- **It never acts on a message that arrived before you approved it**, and never
  on a task event.
- **It is never created or approved by a plugin.** Only the chief's
  `routing_rule_propose` creates one, and only from a message delivered to
  that chief. Every write to a rule refuses a plugin's principal. A message
  that spells a proposal or an approval is just text.

**The Rules page** (`/rules`, linked from `/plugins`) lists every rule, newest
first. Each entry shows its plugin, its match, its action, its state
(waiting for your tap, active, disabled or declined), when it was created,
its hits and last hit, and its misses. **Disable** stops an active rule and
**Enable** restarts it. **Delete** removes a rule in any state. For a rule
still waiting for your tap, it also withdraws the card. A proposal whose card
went away no longer waits: the card was cancelled, answered somewhere else,
or expired after the attention queue's default 24 hours. muster declines that
rule, so it frees its match for a new proposal and does not count toward the
limit of 10 open proposals. Rules are yours alone: owned, under row-level security
(`routing_rules`, migration `0107`).

Routing rules are on wherever plugins are, with no setting: nothing runs until
you approve a rule. A route rule also needs `MUSTER_SESSION_ROUTING=1`.
Without it the chief is refused a route proposal, and an existing route rule
hands its matches to the chief.
