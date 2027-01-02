# Design decisions, and the history behind them

This page records **why** things are the way they are, mostly in the form of
what went wrong first. The other pages describe what the code does now. When the
two disagree, the code wins. Please fix the page that is wrong.

## A package can compile, pass its tests, and never run

muster was carved out of a larger private service. For the whole of that carve,
`internal/api` registered 99 routes and `internal/ui` rendered every view, but
**no binary linked either of them**. `go list -deps ./cmd/...` resolved four of
the module's packages, and `internal/api` was not among them. Sixteen packages
compiled and were tested, yet no process could execute a line of them. Meanwhile
the README said "there is no server", which was true, and readers who saw a
non-empty `RegisterRoutes` drew the wrong conclusion.

Two gates now make that impossible to repeat, and neither is sufficient alone:

- `TestTheHTTPLayerLinksIntoABinary` pins the link graph;
- `TestTheServerListensAndServesHealth` binds a real port and serves a real
  request.

`TestEveryPackageEitherLinksOrIsLedgered` makes every package either reachable
from `./cmd/...` or explicitly ledgered as test-only.

The same lesson produced the configuration gate. `internal/api` and `internal/ui`
once documented a dozen `MUSTER_*` variables in comments that **nothing read**.
So every server variable name is now spelled exactly once, in
`internal/cmd/server/config.go`, enforced by
`TestEveryServerEnvNameIsSpelledOnceAndRead`. And the documented table must match
what the code reads, enforced by
`TestEveryEnvVarTheCodeReadsIsDocumentedAndViceVersa`.

## Provisioning is opt-in, and each half has its own switch

For a long time this tree served the board but could not provision. Nothing
implemented the provisioner interface, so every agent-control route was
registered and refused. When the provisioner arrived, its default stayed `none`.
An image bump must never start creating pods in someone's cluster, so opting in
has to be a deliberate act.

Chat got a second, separate switch (`MUSTER_AGENT_GATEWAY`), for two reasons:

- A deployment can reasonably want lifecycle without chat, and did for a whole
  release.
- The runtime name is a claim about what is inside the image, which only the
  operator can make.

Closing that seam took several steps:

1. An agent this binary provisioned **had no address**: the spec declared no
   port, so no Service was rendered. This was fixed, and
   `TestAnAgentThisBinaryProvisionsResolvesAnEndpoint` resolves an endpoint
   through a real driver.
2. Even with an address, it would have received its credential under a name the
   image does not read.
3. A dispatch then created a pod that was never told what to do. Now a dispatch
   that asks for a kickoff is refused with 409 unless delivery is actually wired.
   That check uses two conditions, not one: whether a gateway exists, **and**
   whether anything on the dispatch path calls it.

`internal/cmd/server/doc_seams.go` keeps the full record of each seam.

Runbooks and privilege profiles also existed once. Connectors superseded
privileges, both subsystems were removed, and migration `0005` dropped their
tables.

## `MUSTER_STANDALONE` is a declaration, not a convenience

Without a permission router, the server cannot ask whether a session transcript
exists, so every transcript link reads "no transcript recorded". With no router,
that is true. With a router you **forgot to configure**, it is a confident
falsehood. The two situations look the same from inside, so `/readyz` refuses to
report ready until you say which one you are in.

## The stylesheet is committed, and checked

The Tailwind build's output (`web/static/app.css`) is embedded with `go:embed`,
so it is a build input. `.gitignore`'s first line says nothing `go build` needs
may be ignored, because the project muster came from ignored exactly this file
and broke `go build` on a fresh clone.

Committing it would only move the failure from "missing" to "stale", so
`make css-check` ships with it, and the CI job and the image build both run it.
That check matters because Tailwind does **not** error on a content glob that
matches nothing. It emits a smaller, perfectly valid stylesheet and exits 0. The
check's control classes each prove that one glob still matches.

## A test run that skipped everything looks green

Database-backed tests skip without a database, and `go test` reports `ok`. That
is why `MUSTER_TEST_REQUIRE_DB=1` exists, why `make test` sets it, and why CI
sets it. It is also why `internal/dbtest` is the **only** reader of both test
variables. A fixture with its own opinion about whether to skip is a test that
CI's requirement silently does not reach. A ledger test enforces this.

## `nix flake check` passed while the build was broken

`nix flake check` answers "does every output evaluate". Nix skips anything
already in the store, and was measured printing "running 0 flake checks / all
checks passed!". Until CI ran `nix build` on the named outputs, nothing built a
Nix output at all. Meanwhile `nix build .#muster-migrate` was broken on `main`:
`internal/api` imports the root-level `web` package, which the source filter did
not include. A full green tick sat on top of that for the flake's whole life.

## The leak gate audits its own fixtures

muster was extracted from a private deployment, so `tests/leakscan.py` refuses
credentials, private addresses, lab hostnames, private registries, operator
identities, a denylist of names (stored as keyed digests), and dated incident
references.

The gate's own negative controls must contain realistic sensitive strings, so
its own file was exempt from the scan. Something hid in that exemption: a
`private-ip` control carried the LAN address of a real cluster into public
history, past a hand review, because it looked exactly like its synthetic
neighbours. Exempt files are now audited **by value**, and anything new fails
closed. See [limits.md](limits.md#the-leak-gate) for what the audit still accepts.

## Mirroring: outbound only, and never move the operator's window

A host dials out to muster, never the reverse. So muster holds no SSH key,
address or inbound route to any host, and a host holds no muster credential
except its own token.

A tmux session has one current window, shared by every client. Attaching a
viewer to the operator's own session would move the window the operator is
looking at. So each viewer gets its own linked session with `ignore-size`. This was measured with an operator's client attached
throughout: its current window and size did not change while a viewer opened
another window, typed into it, pasted into it, and left.

## A host officer's window is the one window muster closes by itself

muster never closes a host-spawned window: the chief's dispatches are closed by
the owner (chief-dispatch decision 17 / D7), and by the 2026-11-09 rule nothing about
one of the owner's sessions is ended without the owner's tap
([chief-in-agent-view](design/chief-in-agent-view.md)). An officer on a host
needs a stop for scale-to-zero, and leaving it to the instance obeying "exit
when idle" is not a mechanism. So, by operator decision (2026-11-13, "Yes,
opt-in is enough"), **declaring an officer `"runtime": "host"` is the owner's
consent for muster to close that officer's instance windows** — only the
window muster recorded from the spawn reply, running the conversation it
recorded, through the existing `agent-close`, asked only while the host
reports the window idle (`/exit` at the empty idle prompt, the window closed
30 s later if it has not exited; a window not at an empty idle prompt when the
close arrives is closed at once). No other window, and no
chief-dispatched window, is closed this way. The ledger of `CloseAgent`'s
callers names both: the owner's tap and the host officer fleet's `Stop`.
[design/officers-on-hosts.md](design/officers-on-hosts.md#closing-a-window-the-exception-to-d7).

## On a host officer's machine, an owner decision needs the phone

A mirrored session's MCP door names its caller by a header the caller sets:
the machine's loopback endpoint maps whatever pane a process names to a
session. On a machine that also runs a host officer, that process may be the
officer, so a decision reached through that door — approving its own draft,
deciding its own connector request — proved nothing about who made it. By
operator decision (2026-11-13), while any host officer is declared on a
machine, every owner-authority tool reached through that machine's door
files a confirmation card instead, and runs only when the owner confirms it
on their paired phone: the phone's signed action, single use and bound to
that card and that answer, so it can be neither replayed for another
decision nor ridden as a time window. Deciding in muster's own web UI is
unchanged. [design/officers-on-hosts.md](design/officers-on-hosts.md).

## On a machine that starts agents, the same; and skipping their prompts is opt-in

A host-spawned agent runs as the machine's user, so it can name another of the
owner's panes, clear its own window's dispatch tag, or read the host's token
and call the door directly — each of which reached the owner's authority on
muster, not just the host. By operator decision ("opt-in skip + host gate"):
`-agent-spawn-skip-permissions` is **off by default** (each of those steps is
then a permission prompt the owner sees); the owner tools decide whether a
caller is a spawned agent from the server's own host-dispatch record, not the
window's tag; and a machine that starts agents for the chief (its host token is marked
as a spawning host's, an agent muster started there has not ended, or it
advertises `-agent-spawn` now) is gated
exactly as a host officer's machine is, whichever session the call names.
"Starts agents" is a mark on the host TOKEN, kept in the database and cleared
only by rotating the token — a spawned agent can read the token, so a restart
or the host no longer advertising `-agent-spawn` proves nothing; rotate the
token when spawning is turned off, once the agents it started have ended. A
`route_reply` to the very session and host a message was routed to is not
carded while no agent muster started there is running; a `dispatch_approve`
card shows the held start (its instructions in full or labelled as an
excerpt, with their length and SHA-256); the owner-authority reads are refused to a spawned agent's session and
not carded for the owner's. The cost: the owner's own sessions on such a
machine get a card for each other owner-authority call.
[mirroring.md](mirroring.md#a-machine-that-starts-agents-is-step-up-gated).

## A routed reply that stays inside muster skips the card, by your own switch

The rule above has one deliberate exception, in the style of `chief_restart`'s:
**a covered caller always asks — except a session answering what its owner's
chief routed to it, when the answer never leaves muster.** The operator did
not want to approve these: a covered machine is exactly one that runs host
officers or has spawned agents running, so every answer a working session gave
to a routed request became a phone confirmation.

- **What is skipped.** With the owner's switch on (Account → Sessions, **Let
  sessions answer routed requests without confirming**,
  `notify_preferences.route_reply_no_confirm`, migration 0223), a
  `route_reply` files no card when all of these hold: the route was sent to
  this very session on this very host (`SentToMirrorSessionOn`); its answer is
  internal — a request or one-way route, answered to the chief's chat
  (`AnswersToChief`), a task route whose task is not a reference (a task
  synced from a tracker queues its comment upstream), a task handed back
  (`decline`: it reaches only the owner's card, whatever the task is), or a message
  said to need no answer (`no_answer`: it is settled, and nothing is sent); and the caller is not a
  session mirrored to another muster. On a covered machine of any kind.
- **What is never skipped.** A reply to an outside sender's plugin message
  (where it goes is still the allowlist's rule), a comment on a reference
  task, a remote caller, a route sent to another session or host, and every
  other gated tool. A team owner never has it on, whatever is stored: nobody
  signs in as a team to turn it off.
- **On by default**, existing owners included (the operator's decision): the
  column is `NOT NULL DEFAULT true`, and a person with no row reads on.
- **Audited.** Every skip writes one `audit_log` row,
  `stepup.route_reply_auto_confirmed`: the owner, the route, the destination
  kind, the session and host, and that the switch allowed it. A skip whose
  row cannot be written is not made; the card is filed.
- 🔴 **The accepted risk, plainly.** On a machine that also runs host
  officers or other agents, one of them could answer in the session's place:
  the door names its caller by a pane, and any process of that machine's user
  can name the routed session's pane. That answer reaches the owner's chief as
  input (or becomes a comment on a local task), and no card stops it. It never
  reaches anyone outside muster, and a session muster recorded as an agent it
  started is still refused by the tool. The Account page says so in the
  switch's own words ("Another agent on the same computer could answer in a
  session's place."). An owner who does not accept it turns the switch off
  and confirms each answer.
- **A task that becomes synced afterwards.** The gate decides "internal" when
  the call is made, but the answer can be relayed later (the sweep's deferred
  path), after a plugin sync turned the task into a reference. So the answer
  is recorded as one no card confirmed (`session_routes.answered_unconfirmed`),
  and the relay never queues such an answer upstream: it keeps it on the task
  in muster only and files the step-up card that would have been asked
  ("Send this answer to the task's tracker?"). Confirm sends it, once.
- **Only a route still waiting.** A reply to a route that is no longer waiting
  is carded (and then refused by the tool); it writes no audit row.
- **One rule, one place.** The gate asks one predicate
  (`routeReplySpared`, `internal/api/host_stepup.go`), which holds both this
  rule and the older one for a machine that only starts agents and runs none.

## The chief may send a task to the session it judges is on it, with no tap

A message or a task used to reach a session only when an exact identifier named
one, after routing by similar words had sent a review follow-up to the wrong
session. People write most tasks in plain words, so every one of those came to the
owner instead. The owner asked for the chief to place new tasks by itself. So, for
a task that nothing exact places, the chief picks the session, **and the paste
tells that session to take the task on if it is its own work**. With a Claude Code
or a model-API chief nobody taps anything in between.

- **What that accepts.** Text a tracker holds, which someone else may have
  written, can start work in one of the owner's own sessions, on a model's
  judgement.
- **What bounds it.** The session runs under the permissions it already had, and
  is told the message grants none and to ask before anything destructive. It gets
  the stored task, fenced as data, and must first check that the task is its own.
  muster chooses which sessions can be named, from the owner's own online ones,
  and checks the pick again. A gated, claimed or agent-held task, and one that
  refers to a pull request, is never judged. One judged route per task event. A
  task handed back or not answered goes to the owner, with what the session said.
  Every route, with its reason, is on the task's page and in the audit log.
- **A Codex chief still asks** before it hands over any task, as it does before
  everything it does for its owner.
- **Not taken: asking the owner to confirm each judged route.** That is the card
  the owner asked to be rid of.

[plugins.md](plugins.md#when-the-chief-judges).

## The chief may choose a message's session too, per plugin, off by default

A message kept the exact rule when tasks stopped being bound by it, because a
message is written by somebody outside. The owner asked for the messages of one chat
to be placed the same way. So the same selection, list and server check now serve
both, behind a switch on each plugin's card that only the signed-in owner can press.

- **What still holds from the exact rule.** An identifier wins and the chief's choice
  is not consulted. A message about a pull request none of the owner's sessions made
  is never judged: that misroute is why the exact rule exists.
- **What is stricter than for a task.** The session's answer always waits for the
  owner, an allowlisted sender's too, because a wrong guess would otherwise send one
  session's work to somebody outside. There is one judged route per message, ever.
- **What is quieter.** Fitting no session is the normal case for a chat, so it raises
  no card.
- **The list is eight lines, for tasks as well.** It was up to forty sessions and
  8 KiB, kept in the chief's conversation on every later turn. On an invented owner of
  sixty sessions (`internal/api/task_candidate_replay_test.go`, 18 tasks and 18
  messages, on three versions of the owner) the first eight held the right session
  for 53 of 54 tasks and 54 of 54 messages, in about 1.8 KiB. A message lists only
  sessions sharing two telling words with its body. That keeps 23 of 24 notices free,
  whatever channel they name, and costs a list for a few real messages: 50 of 54
  listed the right session.
- **The rule is the server's, not the chief's.** With nothing listed, a pick is
  refused; the list is worked out again at the call rather than stored.
- **The setting is a time on the plugin**, not a flag, so that a message from before it
  is not judged by it.

[plugins.md](plugins.md#letting-the-chief-choose-for-a-plugins-messages).

## Step-up: twelve hours, per browser session

Typing into a mirrored session can run commands on a host, so it needs a recent
sign-in. Here is how that rule settled:

- **The window.** It was first a fixed five minutes, then 12 hours by default.
  It was then **30 minutes** by default (`MUSTER_STEPUP_WINDOW`, bounded 1m–24h),
  with a passkey as the fast way to confirm: the same window now also gates
  creating an access key, pairing a phone, approving a connector request and
  typing into an agent's terminal, so a default of hours made a stolen session
  cookie worth a shell and a lasting credential for that long. A deployment
  that wants fewer prompts sets a longer window on purpose. A sign-in by "Sign
  in with the muster app" never counts as fresh.
- **One hour, sliding, under a 12-hour cap** (operator decision, 2026-12). A
  fixed window asked again in the middle of a working session. The default is
  now **1 hour**, and every step-up action the session performs and that
  succeeds restarts it from that action; reads, polling, refused or failed
  actions and anything an agent does on its own do not. However busy the
  session, it must sign in or confirm again **12 hours** after its last real
  authorization (`MUSTER_STEPUP_MAX_AGE`). Adding a passkey keeps its fixed 5
  minutes. The slides are kept in memory, so a restart only shortens a window
  ([auth.md](auth.md#the-step-up-window-slides-under-a-hard-cap)).
- **What counts as the sign-in time.** It is the sign-in's own `amr` timestamp,
  which a token refresh does not move. Otherwise a refresh would renew freshness
  forever. Only a password or a passkey counts (an allowlist): a link, a
  one-time code, or a method muster does not know is no sign-in, so a new
  GoTrue method fails closed.
- **Who is fresh.** Freshness belongs to the **browser session**, not to the
  user. Confirming on your laptop must not make a stolen phone fresh.

## Pairing a phone and starting a worker need a recent sign-in

Both used to take any valid session. Both now need the step-up sign-in, because
a stolen session cookie should not be worth a lasting credential or a new
agent.

- **Pairing a phone** (operator decision, 2026-11-29, "Require step-up").
  🔴 This supersedes the earlier operator decision that pairing has **no
  recent-sign-in window**: that let a stolen session cookie pair a phone whose
  device credential outlives the session. **Pair this phone** now asks "Confirm
  it's you" when the sign-in is stale.
- **Starting a worker** (operator decision, 2026-11-29, "Gate dispatch only":
  "Starting workers (from the chief or a dispatch card) needs fresh step-up;
  plain chat messages to an existing agent don't"). A turn you type with a
  stale sign-in still reaches the chief, but it does not count as you asking it
  to start an agent: the chief files an approval card instead, and approving
  that card in the browser needs a fresh sign-in. A plain message to an
  existing agent needs none.

## Sign out everywhere signs out paired phones too

Sign out everywhere ends GoTrue sessions, and it also deletes every paired phone
(each was paired by a sign-in at or before it). Personal API tokens are not
affected. A disable and a password reset delete the phones too.

- **Why the phones.** A phone holds a session-like credential: it was minted from
  a browser session and acts on a person's behalf from a device that can be lost.
  "Everywhere" should include it.
- **Why not the tokens.** A personal token is a deliberate, named credential for a
  script or the CLI, and it has its own revoke button. Ending every script's
  access as a side effect of a sign-out would surprise.
- **Whose idea.** This is the Android design's recommendation, not an operator
  requirement ([design/android.md](design/android.md), server change 25).
- **How.** The sign-out's record (`users.signed_out_at`, the same one the send
  queue reads) and the deletion of the phones are one transaction. As a second
  wall, the device records the pairing session's sign-in time, and every
  request, and every push to the phone, compares it with that record. If the
  record cannot be written, the page says so instead of redirecting as though
  it had worked. Password mode has no Sign out everywhere, so there a phone is
  removed on Account → Devices.
- **Why delete, not only refuse.** A refused credential is not a silent phone:
  an audit found a signed-out phone still receiving notifications through its
  push registration, still counting toward the 20-phone limit, and still listed
  as live on Account → Devices.

## A phone answers an ask with a signed action, and a suggestion may be sent from it

A notification on a paired phone can answer an ask: tap an option or a
suggested reply, or type an inline answer, then confirm with the phone's
step-up key (a fresh biometric, or the PIN where the operator allows PIN keys).
The web service worker still offers no buttons.

- **Why signed.** The operator's rule for the phone is one rule: every action
  that changes server state is signed by the step-up key, refusals included
  ([design/android.md](design/android.md#which-actions-are-gated)). A stolen
  device credential alone changes nothing on the server; what it can read is
  [below](#a-paired-phone-reads-a-short-summary-with-its-credential-alone).
- **Why a challenge.** It is single use, lives two minutes, is bound to the
  action, the ask and the sha256 of the exact answer, and is spent before the
  signature is judged — so a replay, a retry after a refusal, or a signature
  carried to another answer or another ask is refused.
- **A suggestion is sent from here, and only here.** On the web a suggested
  reply only fills the composer ([suggested-replies.md](suggested-replies.md)).
  On the phone, tapping one on an ask's notification sends it — after the
  step-up confirmation, whose prompt shows the exact text (operator decision).
  The confirmation is the send button.
- **One core.** A signed answer is the Attention page's own answer
  (`answerAskFrom`), under the device owner's principal; the only difference
  is the `device.action` audit row, written after the action with its outcome.

## A phone approves or denies a connector request with a signed action

A connector request's notification on a paired phone carries **Approve** and
**Deny** (operator request: "swipe down on the notification and confirm it in
one tap"). One tap, then the phone's step-up prompt, decides it.

- **Same rule as the asks.** Both are signed by the step-up key over a
  challenge bound to the action and the request, single use, two minutes;
  Deny too, though the web's Deny needs no fresh sign-in
  ([design/android.md](design/android.md#which-actions-are-gated)).
- **The first gated web route with a phone twin.** The web's Approve needs a
  sign-in from the last 12 hours. On the phone the verified signature is that
  one action's fresh proof, made at the moment it verified: a new freshness
  source, scoped to the single action it was signed for. It makes no sign-in
  fresh and opens nothing else.
- **One core.** The tap is the Connectors tab's own decision
  (`decideConnectorGrant`), under the device owner's principal, shared approval
  included. The connector audit line names the phone, and the `device.action`
  row records the outcome.
- **A person's requests only.** A team agent's request goes to the team's
  managers without buttons: a manager decides it as the team, on the team's
  page, and a phone acts only as its own owner.

## A paired phone reads a short summary with its credential alone

A home-screen widget must draw without anyone unlocking a key, so the phone
reads `GET /api/device/state` with its device credential and no signature
(owner decision).

- 🔴 **What a stolen device credential can read now**, until the phone is
  removed: how many things wait on you and how many sessions are working,
  finished or quiet; each session's and agent's **name** and state (at most 30);
  **the first line of each question** put to you, cut to 140 characters, who
  asks, **the reason they gave** (at most 280 characters), and the options of a
  short one; the title of a task that waits for
  you, and who a draft replies to (at most 10 of all these together); and
  whether you have a chief and how many of its replies are unread. The links
  open muster's own pages, and a mirrored session's names its computer and tmux
  window. **And, since the widget has tabs** (owner decision): **the titles of the
  tasks and starts your chief has in flight**, with who has each and its state,
  and **the titles of your own pages** with when each last changed (at most 20 of
  each, and how many there are). As before, it can also read an officer's draft while that draft's
  card is open, and register an address of its own for this phone's
  notifications, which carry a question's text.
- **What it still cannot read:** any chat or transcript, what a session said
  last before it asked, the command a session
  waits to run, a reply draft's or a message's text (beyond that open card), a
  task's body, what a page holds or its share link, files or settings. A task
  with no title is called by its first line, which is then sent as its title. No
  other route takes the credential.
- **What it still cannot do:** change anything about your work. Every action is
  signed by the phone's step-up key, the message to the chief included. The
  credential alone can only replace or remove its own push registration and
  unpair itself.
- **Names and questions, or numbers only, per phone.** The default shows names.
  Numbers only leaves out the titles too, and keeps how many there are.
  **Account → Devices** switches one phone to the counts alone, and only that
  signed-in page switches it, in either direction: the credential cannot turn
  the names back on.
- 🔴 **An answer is offered only when the phone has everything the ask's card
  shows:** your own open question, one option to pick, with the whole question,
  the whole reason and every option on the phone. "Proceed?" is another question
  under "I will drop the customers table next." So a file, a reference, an
  officer's account or recommendation, the session's last words, or a reason too
  long to send whole each mean it is opened first. One list in the code says
  what the card draws and what the phone gets of it, and a test fails when the
  card gains a part the list does not have. The answer itself is still signed.
- **The update signal is silent.** A `status` push carries no content, so the
  push service learns only that something changed
  ([push.md](push.md#the-silent-update-signal)).

## A paired phone sends a message to the chief with a signed action

`POST /api/device/chief/message` is you typing to your chief, from the phone.

- **Same rule as the asks:** the step-up key signs a challenge bound to the
  exact text, single use, two minutes. A signature for other words sends
  nothing.
- 🔴 **It counts as your own typed message on a fresh sign-in**, so the chief may
  start an agent on it, as on a line you type in the browser soon after
  signing in. The browser proves that with a session and a recent sign-in; the
  phone proves it by unlocking its step-up key for these very words: a
  fingerprint or face, or the phone's PIN where the operator allows PIN keys
  (`MUSTER_ANDROID_ALLOW_PIN_KEYS`, off by default).
  As in the browser, a message that had to wait for a sleeping chief to wake is
  delivered without that: the chief then asks before it starts an agent.
- **It answers none of the chief's questions**, as no line typed to the chief
  does. Each has its own signed answer.

## The message box must not fail silently, or deliver twice

On a phone behind an auth proxy, a script's `fetch` can get a sign-in redirect
and no usable answer. So every message box is a real HTML form that falls back to
a native submit. Each message carries a nonce, so a message re-posted after a
lost answer is delivered once.

The app-wide `Referrer-Policy: no-referrer` turned out to make a browser send
`Origin: null` on its own form submits, which the same-origin check
(`requireSameOrigin`) refuses. So pages that carry a message box are served
`same-origin` instead, and later `same-origin` became the app-wide default.
The central origin check every cookie-authenticated write passes reads
`Sec-Fetch-Site` before `Origin` for the same reason
([auth.md](auth.md#cross-origin-writes)).

## Plugins pull; muster never calls out

A plugin connects muster to some other system, such as an inbox. muster could
have called the plugin, posting each approved reply to a URL the plugin
registered. It does not. The plugin calls muster for everything: it posts the
messages it receives, long-polls for the replies its owner approved, and
reports what happened to each one.

- **muster holds no address and no credential for anything outside it.** A
  plugin is a process on someone else's terms. If muster called out, it would
  need a URL per plugin, an egress path to it, and a way to authenticate the
  plugin's endpoint. Each of those is something to get wrong, and a URL an
  owner can set is a way to make muster send requests wherever that owner
  chooses. With pull, the plugin's token is the only link, and it opens
  `/plugin/v1/*` and nothing else.
- **There is no background loop.** The plugin's long-poll is the clock. Each
  claim first retries the owner's messages that could not be delivered to the
  chief. A plugin that stops polling stops costing anything.
- **At most once is the plugin's promise to keep, and muster makes it
  checkable.** A claimed reply is leased for two minutes. If no result comes
  back, the reply is marked unconfirmed and is never offered again, because the
  plugin may have sent it before it died; not even its owner can approve it
  again. A new reply to the message is a new draft, and if the unconfirmed one
  is reported sent after all, every other reply to that message that no plugin
  has collected yet is superseded. A push design would have to answer the same
  question ("did the call that timed out arrive?") with nothing but a retry.

## Why the task table is called `notes`

Every id in it is a task number people cite. Renaming the table would be a data
migration that buys only a word.

## A chief chat shows its own asks

For a while every chief chat pinned every open ask of the chief's at its top.
The reason was real: the chief's page opens on the chat viewed last, and a card
drawn only where it was raised could be out of sight. The result was worse. The
first message of a brand-new chat brought a stack of cards about unrelated work
into it, and a conversation about one thing opened on questions about ten
others.

The owner's decision: asks that are not about what is going on in this chat do
not belong in it. They reach the owner through the queue and the notifications
that already exist. So a chief chat draws an ask only when a call in that same
chat raised it (or a reply in it names the ask), and there is no second list,
no new surface and no extra notification to make up for the pin: the Asks page
lists every open ask, its badge counts them, and each is notified, or not, by the
rule it had before. `TestAChiefChatDrawsOnlyTheAsksRaisedInIt` and
`TestEveryAskOutsideItsChatIsInTheAsksQueue` hold the two halves together: an
ask that leaves the chats must be in the queue.

## A saved prompt is not a nudge

A nudge must quote its owner's recent words, checked byte for byte, because the
chief picks them. That guard is why it seldom fires, and it is right: loosening
it would let a model speak for the owner. Some sessions need something else.
They run in rounds and go idle between them, and their owner would type the same
words each time.

So [managed sessions](managed-sessions.md) are a second, separate authority. The
owner writes the words once, for one session, under a recent sign-in. The chief
is asked only whether now is the time. What was chosen, and why:

- **The limits are code and run three times**: before a model is asked, under a
  row lock when the round is recorded, and as the prompt is typed. The model can
  hold a prompt back; it can never cause one the limits refuse.
- **It follows the conversation, not the window.** `/clear` puts a stranger in
  the window, so managing pauses and says so rather than carry over.
- **Only the owner's browser turns it on.** An agent can hand the owner a link
  that fills in the form. A confirmation card was considered for that and
  rejected: a card answers a tool call, and a tool that could turn this on, even
  behind a card, is one more door to a standing permission to type.
- **Resume is a turning on**, so it needs the recent sign-in too. A reply typed
  into the session does not resume it: muster cannot tell who typed in a pane.
- **A question, a usage limit or an error always stops it, and the owner is told
  once.** The owner's decision. A question and a limit end by themselves, so they
  hold it without pausing, and it carries on with nothing to press: answering in
  the session, or the limit lifting, is all it takes. An error, and a stop the
  chief judged, pause it until the owner resumes it. A question the owner is
  already told of (on the screen, an open ask, a stop session state pushed) gets no
  second notice, and one limit gets one, however many sessions it holds.
- **Three tries in a row that come to nothing are the owner's to know.** Retrying
  quietly for ever looks the same as working.
- **The chief's answer is one JSON object and nothing else.** It reads the
  session's words, and may quote them; an object picked out of prose could be one
  the session wrote.
- **Signing out everywhere ends it**, as it cancels queued messages. A prompt a
  stolen session saved must not outlive the sign-out.
- **An unread stop is still pushed.** Where no classifier can say whether the
  session asked something, it is announced as for any session: quiet is only for
  a stop that was read and asked nothing.

## A message goes to its conversation, not to the words in it

A chief that reads a chat channel had to guess from words which session a message was
for, and guessed wrong or not at all. What a message replies to, and which agent wrote
it, say it better, and cost no model call. So a message whose
[conversation](plugins.md#which-conversation-a-message-belongs-to) is certain goes straight
to that session, and only the rest costs a chief turn.

- **Certain is narrow on purpose.** One part of a delivery that points elsewhere, one other
  session that wrote in between, one edit: each leaves all of it to the chief. A wrong
  direct route is silent; a chief turn is only a cost.
- **A mark never decides alone.** It is text in a message, and anybody can copy text. It
  groups what one verified sender writes in one channel. It cannot name another account's
  session, and it does not make a reply go out unread: every such answer waits for the owner.
- **Somebody looks now and then.** Six messages of a conversation in a row may pass the chief
  and the owner; the next is the chief's. A session acts on what it reads, and an approved
  answer is the only thing anybody else sees of it.
- **A session may say that nothing is needed.** "Thanks" otherwise waits four hours, costs a
  chief turn and ends a conversation that is going well.
- **Straight comes before the owner's routing rules.** A rule says where a sender's messages
  go in general; a reply says where this one goes.
- **The chief is told, not asked.** One line in its next turn. A turn for each would cost
  what the route saved.
- **A straight message that comes back is delivered as new.** The chief never read it, so a
  note naming its number would tell it nothing.
