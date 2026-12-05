# muster UI ledger

Every HTML view, the states it really has, and whether a screenshot proves
each one. A later UI/UX audit walks this ledger.

- **Provenance**: built by `e2e/capture/ui-ledger.spec.ts` at
  `d83328bc67ed79ff2a97e8f9572bde02c9321793`. The first pass ran the file with four differences since fixed in
  that commit (selectors not given their ids, an unbounded wait, the review
  badge counted as a page partial, two error actions now recorded as gaps);
  every view they touched was re-shot with the committed file, or is
  re-classified below from what the first pass measured.
- **Viewports**: desktop 1440×900; mobile 390×844 (isMobile, hasTouch).
- **Authority for the route set**: `internal/api/testdata/routes.golden`.
- **Shots** are not committed. A run writes `<view>/<state>-<desktop|mobile>.png`
  and `findings.tsv` (each attempt: shot / n/a / gap, and why) to
  `MUSTER_UI_LEDGER_RUN_DIR`.

## How the states are made

| State | How | What counts as captured |
|---|---|---|
| default | The route loaded fresh; what the view is FOR (its ready selector) waited for. | Always, unless the load failed. |
| focus | The view's primary control focused, then Shift+Tab, Tab, so `:focus-visible` holds — never the shell's first Tab stop. | The shot differs from the default. |
| hover | The view's main row or primary action, desktop only. | Differs from the default. Mobile is `n/a`: a touch viewport has no hover. |
| disabled | A control the view disables by state. | Only a separate screen counts; a disabled control already on the default screen is a gap, named. |
| error | The view's OWN failure: its lazy partial answering 500, a form submitted with input the server refuses, a token page given a token the server never issued, or the page the server renders for a failed read (an id that does not exist). | Differs from the default inside the view's content. |
| empty | The same route on a second server over a fresh database (`e2e/emptydb`); the gotrue admin pages before their first invite or team. | Differs from the default inside the view's content. |
| loading | The view's own partial held (or its socket accepted and never answered) while the shot is taken. | Differs from the default inside the view's content. |

**Verification, not trust.** Every shot was md5'd against its view's default
at the same viewport: identical is a gap. Then the content region (desktop:
right of the 290 px sidebar; mobile: below the top bar, above the dock) was
pixel-compared: a shot that differs only in the shell — the sidebar's lists,
the dock, a badge — is a gap too, because it does not show the view's state.
Error shots were also read by eye: a stubbed 500 that replaced the whole
document (a plain form POST) is the harness's text, not muster's error UI, and
is a gap.

## Servers

- **P** — password mode, the mirror plugin on over a fake mirrored host (one
  Claude Code session `main`, one terminal session `scratch`), pages, plugins
  with a plugin origin zone, the morning report, a connector key. Seeded
  (`e2e/seed`) plus one declared officer, one ask, one page and one morning
  report.
- **E** — the same features over a fresh database: the empty states.
- **G** — gotrue mode against a real GoTrue (`e2e/gotrue/compose.yml`, as the
  admin specs run it), plugins and the mirror on. The admin is claimed with a
  real claim link; a team is made through `/admin/teams`; an invite link is
  made, opened and redeemed by a member; that member is added to the team and
  given a reset link. The admin, team and account-teams/passkeys pages exist
  only in this mode (password mode answers them 404 or "No accounts to
  manage").

## State matrix

`captured` = a shot proves it (md5 and content checked). `n/a` = the view has
no such state. `gap` = it was attempted or exists but no shot proves it; the
reason is in Gaps. `d:`/`m:` split a cell where the two viewports differ.

| View | Route | Server | default | focus | hover | disabled | error | empty | loading |
|---|---|---|---|---|---|---|---|---|---|
| `login` Sign-in form | `/login` | P, signed out | captured | gap | d: captured / m: n/a | n/a | captured | n/a | n/a |
| `agents-home` Agents home (lands on the session opened last) | `/agents` | P | captured | captured | d: captured / m: n/a | n/a | gap | captured | d: gap / m: n/a |
| `agents-docs-sweeper` Agent chat | `/agents/{name}` | P | captured | captured | d: captured / m: n/a | n/a | captured | n/a | gap |
| `tasks` Tasks board | `/tasks` | P | captured | captured | d: gap / m: n/a | gap | captured | captured | gap |
| `task-detail` Task detail | `/tasks/{id}` | P | captured | captured | d: captured / m: n/a | n/a | captured | n/a | n/a |
| `account` Account | `/account` | P | captured | captured | d: captured / m: n/a | n/a | gap | n/a | n/a |
| `account-credentials` Account → AI accounts | `/account/credentials` | P | captured | captured | d: gap / m: n/a | n/a | gap | n/a | n/a |
| `account-tokens` Account → Access keys | `/account/tokens` | P | captured | captured | d: captured / m: n/a | n/a | gap | d: gap / m: captured | n/a |
| `account-features` Account → Features | `/account/features` | P | captured | captured | d: captured / m: n/a | n/a | gap | n/a | n/a |
| `account-hosts` Account → Hosts (join a machine) | `/account/hosts` | P | captured | captured | d: captured / m: n/a | n/a | captured | gap | n/a |
| `account-apps` Account → Apps | `/account/apps` | P | captured | captured | d: gap / m: n/a | n/a | gap | gap | n/a |
| `account-teams` Account → Teams | `/account/teams` | G | captured | captured | d: gap / m: n/a | n/a | gap | captured | n/a |
| `account-passkeys` Account → Passkeys | `/account/passkeys` | G | captured | captured | d: captured / m: n/a | n/a | gap | n/a | n/a |
| `attention` Asks queue | `/attention` | P | captured | captured | d: gap / m: n/a | gap | gap | captured | n/a |
| `attention-ask` One ask | `/attention/asks/{id}` | P | captured | captured | d: captured / m: n/a | gap | captured | n/a | n/a |
| `answers` Answer attempts | `/answers` | P | captured | captured | d: gap / m: n/a | n/a | gap | gap | n/a |
| `pages` Pages list | `/pages` | P | captured | captured | d: captured / m: n/a | n/a | gap | captured | n/a |
| `page-detail` One page | `/pages/{id}` | P | captured | captured | d: captured / m: n/a | n/a | captured | n/a | n/a |
| `flows` Browser tasks | `/flows` | P | captured | captured | d: captured / m: n/a | n/a | captured | gap | n/a |
| `plugins` Plugins | `/plugins` | P | captured | captured | d: captured / m: n/a | n/a | captured | gap | n/a |
| `rules` Routing rules | `/rules` | P | captured | captured | d: gap / m: n/a | n/a | gap | gap | n/a |
| `usage` Chief usage | `/usage` | P | captured | captured | d: gap / m: n/a | n/a | gap | gap | n/a |
| `officers` Officers | `/officers` | P | captured | captured | d: captured / m: n/a | n/a | gap | captured | n/a |
| `officers-new` New officer wizard | `/officers/new` | P | captured | captured | d: captured / m: n/a | n/a | gap | n/a | n/a |
| `officers-spawns` Officer sessions (spawns) | `/officers/spawns` | P | captured | gap | d: gap / m: n/a | n/a | gap | n/a | n/a |
| `officer-detail` One officer | `/officers/{officer}` | P | captured | captured | d: gap / m: n/a | n/a | captured | n/a | n/a |
| `officer-edit` Officer edit form | `/officers/{officer}/edit` | P | captured | captured | d: gap / m: n/a | gap | captured | n/a | n/a |
| `morning` Morning report | `/morning` | P | captured | captured | d: captured / m: n/a | n/a | gap | captured | n/a |
| `morning-date` Morning report by date | `/morning/{date}` | P | captured | captured | d: captured / m: n/a | n/a | captured | n/a | n/a |
| `share` Share target (new task sheet) | `/share` | P | captured | gap | d: captured / m: n/a | gap | captured | n/a | captured |
| `connectors` Connectors tab | `/connectors` | P | captured | captured | d: captured / m: n/a | n/a | captured | gap | captured |
| `admin-apps` Admin → Apps | `/admin/apps` | P | captured | captured | d: captured / m: n/a | n/a | captured | gap | n/a |
| `admin-users` Admin → Users | `/admin/users` | G | captured | captured | d: gap / m: n/a | n/a | gap | n/a | n/a |
| `admin-invites` Admin → Invites | `/admin/invites` | G | captured | captured | d: captured / m: n/a | n/a | gap | captured | n/a |
| `admin-teams` Admin → Teams | `/admin/teams` | G | captured | captured | d: captured / m: n/a | n/a | captured | gap | n/a |
| `team-detail` Team members | `/teams/{id}` | G | captured | captured | d: gap / m: n/a | n/a | gap | n/a | n/a |
| `team-chief` Team chief | `/teams/{id}/chief` | G | captured | captured | d: gap / m: n/a | n/a | captured | n/a | n/a |
| `team-connectors` Team connector requests | `/teams/{id}/connectors` | G | captured | gap | d: gap / m: n/a | n/a | captured | n/a | n/a |
| `team-hosts` Team hosts | `/teams/{id}/hosts` | G | captured | captured | d: gap / m: n/a | n/a | captured | n/a | n/a |
| `team-officers` Team officer types | `/teams/{id}/officers` | G | captured | captured | d: gap / m: n/a | n/a | captured | n/a | n/a |
| `team-plugins` Team viewer plugins | `/teams/{id}/plugins` | G | captured | captured | d: gap / m: n/a | n/a | captured | n/a | n/a |
| `invite-page` Invite redemption | `/invite#<token>` | G, signed out | captured | captured | d: captured / m: n/a | n/a | captured | n/a | n/a |
| `auth-claim` Claim the admin account | `/auth/claim#<token>` | G, signed out | captured | captured | d: captured / m: n/a | n/a | captured | n/a | n/a |
| `auth-reset` Password reset | `/auth/reset#<token>` | G, signed out | captured | captured | d: captured / m: n/a | n/a | captured | n/a | n/a |
| `mirror-view` Rendered session view | `/mirror/view` | P + fake host | captured | captured | d: gap / m: n/a | gap | captured | n/a | d: captured / m: gap |
| `mirror-terminal` Mirror terminal | `/mirror/terminal` | P + fake host | captured | d: gap / m: captured | d: gap / m: n/a | gap | captured | n/a | captured |
| `sb-dt-agents` Sidebar rail, Agents tab | `(shell)` | P, desktop | captured | n/a | captured | n/a | gap | captured | gap |
| `sb-dt-officers` Sidebar rail, Officers tab | `(shell)` | P, desktop | captured | n/a | n/a | n/a | gap | captured | gap |
| `sb-dt-asks` Sidebar rail, Asks tab | `(shell)` | P, desktop | captured | n/a | n/a | n/a | captured | captured | captured |
| `sb-mobile-drawer-open` Mobile drawer open (Agents) | `(shell)` | P, mobile | captured | n/a | n/a | n/a | captured | captured | captured |
| `sb-mobile-drawer-officers` Mobile drawer, Officers tab | `(shell)` | P, mobile | captured | n/a | n/a | n/a | n/a | n/a | n/a |
| `sb-mobile-drawer-asks` Mobile drawer, Asks tab | `(shell)` | P, mobile | captured | n/a | n/a | n/a | n/a | n/a | n/a |
| `sb-mobile-drawer-closed` Mobile drawer closed | `(shell)` | P, mobile | captured | n/a | n/a | n/a | n/a | n/a | n/a |

### Notes on captured states

- `agents-home`: `/agents` lands on the session opened last, so each capture
  opens the same agent first; both viewports show the same chat.
- `connectors` error and loading: with its own partials failing or held, the
  panel is blank: no message and no skeleton. That is the screen captured.
- `team-officers` error: a type key with capitals is refused with the raw
  database constraint text, which the audit should look at.
- `account-tokens` empty (mobile): the mobile default lists a key that the
  desktop error attempt created (see Gaps); the empty install lists none.
- `login`, `share`: the primary field is focused on load, so the default
  already shows the focus state (gap: identical).

## Gaps

Every state that exists or was attempted but is not proved by a shot, and why.
"identical to the default (md5)" and "differs only outside the view's own
content" are measured, not assumed.

| View | State | Viewport | Reason |
|---|---|---|---|
| `login` | focus | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: input#muster-password "" (sel); :focus-visible by keyboard |
| `login` | focus | mobile | identical to the default (md5) (tried: input#muster-password "" (sel); :focus-visible by keyboard) |
| `agents-home` | error | desktop | identical to the default (md5) (tried: own partials answered 500: /ui/agents/docs-sweeper/chat-log) |
| `agents-home` | error | mobile | server-rendered in one response with no input to reject; a failed read here needs a database fault |
| `agents-home` | loading | desktop | identical to the default (md5) (tried: own partials held: /ui/agents/docs-sweeper/chat-log) |
| `agents-docs-sweeper` | loading | desktop, mobile | identical to the default (md5) (tried: own partials held: /ui/agents/docs-sweeper/chat-log) |
| `tasks` | hover | desktop | identical to the default (md5) (tried: article#task-1 "Rotate the staging webhook secretOld sec" (sel)) |
| `tasks` | disabled | desktop, mobile | the disabled control (button) is already on the default screen; no separate state |
| `tasks` | loading | desktop, mobile | identical to the default (md5) (tried: own partials held: /ui/connectors,/ui/notifications) |
| `account` | error | desktop, mobile | a failed save (branding, 500) shows no message: the shot differed only by the typed name and the scroll |
| `account-credentials` | hover | desktop | identical to the default (md5) (tried: a "Back to account" (first-in-content)) |
| `account-credentials` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `account-tokens` | error | desktop, mobile | every input is accepted: a name over the limit is cut and the key CREATED (the one-time key screen), so no refusal exists to show |
| `account-tokens` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /account/tokens |
| `account-features` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `account-hosts` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 516 px in the content; attempted: fresh install (empty database), /account/hosts |
| `account-hosts` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 31 px in the content; attempted: fresh install (empty database), /account/hosts |
| `account-apps` | hover | desktop | identical to the default (md5) (tried: a "Back to Account" (first-in-content)) |
| `account-apps` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `account-apps` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /account/apps |
| `account-apps` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /account/apps |
| `account-teams` | hover | desktop | identical to the default (md5) (tried: button#team-notify-3 "Turn off" (first-in-content)) |
| `account-teams` | error | desktop, mobile | server-rendered in one response with no input to reject; a failed read here needs a database fault |
| `account-passkeys` | error | desktop, mobile | adding a passkey needs a WebAuthn authenticator; no failure is reachable without one |
| `attention` | hover | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: li#ask-2 "ledger-ask-<stamp> agoAsk #2 View in " (sel) |
| `attention` | disabled | desktop, mobile | the disabled control (button#answer-2-submit, button#answer-1-submit) is already on the default screen; no separate state |
| `attention` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `attention-ask` | disabled | desktop, mobile | the disabled control (button#ask-send) is already on the default screen; no separate state |
| `answers` | hover | desktop | identical to the default (md5) (tried: a "Usage" (first-in-content)) |
| `answers` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `answers` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /answers |
| `answers` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /answers |
| `pages` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `flows` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /flows |
| `flows` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /flows |
| `plugins` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /plugins |
| `plugins` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /plugins |
| `rules` | hover | desktop | identical to the default (md5) (tried: a "Usage" (first-in-content)) |
| `rules` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `rules` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /rules |
| `rules` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /rules |
| `usage` | hover | desktop | identical to the default (md5) (tried: a "Last 7 days" (sel)) |
| `usage` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `usage` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /usage |
| `usage` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /usage |
| `officers` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `officers-new` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `officers-spawns` | focus | desktop, mobile | no focusable control in the content |
| `officers-spawns` | hover | desktop | nothing in the content to hover |
| `officers-spawns` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `officer-detail` | hover | desktop | identical to the default (md5) (tried: button#officer-tabs-tab-overview "Overview" (first-in-content)) |
| `officer-edit` | hover | desktop | identical to the default (md5) (tried: textarea#officer-charter "Summarise the queue. Never post." (sel)) |
| `officer-edit` | disabled | desktop, mobile | the disabled control (input) is already on the default screen; no separate state |
| `morning` | error | desktop, mobile | server-rendered in one response with no input to reject (failing the shell review badge changed nothing, md5-identical); a failed read here needs a database fault |
| `share` | focus | desktop, mobile | identical to the default (md5) (tried: textarea "What needs doing? (a sentence is plenty)" (sel); :focus-visible by keyboard) |
| `share` | disabled | desktop, mobile | the disabled control (button) is already on the default screen; no separate state |
| `connectors` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /connectors |
| `connectors` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /connectors |
| `admin-apps` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 484 px in the content; attempted: fresh install (empty database), /admin/apps |
| `admin-apps` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: fresh install (empty database), /admin/apps |
| `admin-users` | hover | desktop | identical to the default (md5) (tried: li "<email> admin " (sel)) |
| `admin-users` | error | desktop, mobile | every control acts on a real account; none takes input the server rejects without side effects |
| `admin-invites` | error | desktop, mobile | the lifetime is a fixed list (a select) and the form has no other input, so nothing out of range can be submitted |
| `admin-teams` | empty | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 249 px in the content; attempted: before the first invite and team existed |
| `admin-teams` | empty | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: before the first invite and team existed |
| `team-detail` | hover | desktop | identical to the default (md5) (tried: li "<email> (you) " (sel)) |
| `team-detail` | error | desktop, mobile | identical to the default (md5) (tried: bad input: adding an email with no account) |
| `team-chief` | hover | desktop | identical to the default (md5) (tried: button#team-chief-why-open "Why the team chief can't run" (first-in-content)) |
| `team-connectors` | focus | desktop, mobile | no focusable control in the content |
| `team-connectors` | hover | desktop | nothing in the content to hover |
| `team-hosts` | hover | desktop | identical to the default (md5) (tried: button#team-hosts-how-open "How team computers work" (first-in-content)) |
| `team-officers` | hover | desktop | identical to the default (md5) (tried: input#type-key-new "" (sel)) |
| `team-plugins` | hover | desktop | identical to the default (md5) (tried: button#team-plugins-how-open "How viewer plugins work" (first-in-content)) |
| `mirror-view` | hover | desktop | identical to the default (md5) (tried: details "🔧Bashls -la /srv✓Input{"command":"ls -l" (sel)) |
| `mirror-view` | disabled | desktop, mobile | the disabled control (button#mv-title, textarea#mv-input, button#mv-send) is already on the default screen; no separate state |
| `mirror-view` | loading | mobile | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: socket held open with no frames (\/mirror\/view\/ws) |
| `mirror-terminal` | focus | desktop | differs from the default only outside the view's own content (the shell: sidebar, dock, badges) — 0 px in the content; attempted: textarea "Terminal input" (first-in-content); :focus-visible by keyboard |
| `mirror-terminal` | hover | desktop | identical to the default (md5) (tried: textarea "Terminal input" (first-in-content)) |
| `mirror-terminal` | disabled | desktop, mobile | the disabled control (button, button, button) is already on the default screen; no separate state |
| `sb-dt-agents` | error | desktop | identical to the default (md5) (tried: the sidebar's own lists (GET /ui/nav/*) answered 500) |
| `sb-dt-agents` | loading | desktop | identical to the default (md5) (tried: the sidebar's own lists (GET /ui/nav/*) held) |
| `sb-dt-officers` | error | desktop | identical to the default (md5) (tried: the sidebar's own lists (GET /ui/nav/*) answered 500) |
| `sb-dt-officers` | loading | desktop | identical to the default (md5) (tried: the sidebar's own lists (GET /ui/nav/*) held) |

### Views not captured

| Route | Why |
|---|---|
| `GET /officers/{officer}/chat-log` | An HTML fragment polled into the officer page's Chat tab. |
| `GET /agents/{name}/terminal` | Needs a dispatched claude-code agent with a terminal; the capture servers dispatch none. |
| `GET /plugins/content-entries/{id}` | Needs an officer run's content entry under a plugin; not seeded here. |
| `GET /apps/{id}` | Needs an installed app plugin with a framed stub app. |
| `GET /pages/{id}/view`, `GET /s/{token}` | The owner's and a stranger's page shells; need a published page version. |
| `GET /auth/qr` | Needs `MUSTER_ANDROID_PACKAGE`. |
| `GET /auth/oidc/start`, `GET /auth/oidc/callback` | Single sign-on is off: redirects or a one-line notice, not pages. |

## Non-view routes

Routes in the golden that are GET but render no page of their own. The first
pass shot several of these as if they were views.

| Route | What it is |
|---|---|
| `GET /mirror/host` | JSON: a machine's own connection state, for `muster doctor`. |
| `GET /send-queue` | An htmx partial (the queue list); the queue's writes are POST. |
| `GET /sessions/tags` | JSON: the tag editor's list. |
| `GET /mirror/view/asks` | An HTML fragment polled into the Rendered view's `#mv-asks` (shot as a page it is blank). |
| `GET /mirror/view/chief` | A redirect back to the view (a chief send that came back from a sign-in). |
| `GET /mirror/view/chief/log`, `/mirror/view/subagent` | HTML fragments fetched into the view. |
| `GET /mirror/view/complete`, `/suggest`, `/proposal`, `/successor` | JSON for the view's composer, proposals and succession. |
| `GET /mirror/view/send`, `/mirror/terminal/send`, `/agents/{name}/send` | Redirects back to the view. |
| `GET /mirror/connect`, `GET /events`, `.../ws`, `.../logs/stream` | The host tunnel, the event stream, websockets. |
| `GET /`, `GET /attention/open/{key}`, `GET /notify/open`, `GET /pages/{id}/preview` | Redirects. |
| `GET /attention/items`, `/attention/badge`, `/attention/log`, `/attention/asker`, `/attention/drafts`, `/account/devices/live` | Partials, fragments and JSON the pages fetch. |
| `GET /ui/*` | htmx partials; their result is in the shell pages' shots. |
| `GET /api/*`, `/agent/*`, `/plugin/v1/*`, `/llm/*`, `/runner/*` | Machine APIs. |
| `GET /login/app/status`, `/account/passkeys/proof/status` | Status polls (JSON). |
| Static files, `/brand/*`, `/ui-kit/*`, `/sw.js`, `/manifest.webmanifest`, `/health`, `/readyz`, downloads (`/f/{id}`, attachments, media, raw responses) | Not documents. |
