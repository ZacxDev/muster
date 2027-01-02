# Mirrored sessions

A **mirrored session** is a tmux window on one of your own machines, listed in
muster's sidebar (and the bottom bar's views). You can watch it, open its terminal, read a Claude
Code conversation as a chat, and send it a message, all from a phone.

Mirroring is off unless the server runs with `MUSTER_MIRROR=1`, and it needs a
database. When it is off, `GET /mirror/connect` and the mirror routes answer
404, and nothing mirrored is drawn.

A web server running in a mirrored window (a dev server an agent started) can
be shown to you inside muster or in a new tab, through the preview gateway:
see [previews.md](previews.md). It is off unless the host runs with `-preview`.

![A mirrored Claude Code window rendered as a chat](img/mirror-rendered.png)

## Mirrored sessions and dispatched agents

They are easy to confuse, and they behave differently:

| | mirrored session | dispatched agent |
|---|---|---|
| what it is | a session **you** started, in tmux, on your machine | a new session **muster** starts, in a Kubernetes pod |
| a message from muster | is typed into that same session | goes to the agent's own session |
| at your keyboard afterwards | the same session, with everything in it | nothing: it never ran on your machine |
| history | the session's own | its own, separate from yours |
| set up by the one-prompt install | yes | no: opt-in, needs a cluster ([provisioner.md](provisioner.md)) |

**Permission prompts.** muster assumes your sessions run without permission
prompts (Claude Code in `bypassPermissions` or auto mode, opencode allowing by
default), and has no approve button for a Claude Code prompt. One that does
appear in a mirrored session waits for you in the Terminal view, and muster
never types into it ([sending-and-step-up.md](sending-and-step-up.md)). (An
opencode permission request is the exception: on an `-interactive` host its
card offers Allow once and Reject, [below](#opencodes-permission-requests-and-questions).)
The agents a host starts for your chief are started in their normal permission
mode by default; starting them without permission prompts is opt-in
([below](#permission-prompts-in-a-spawned-agent)).

A mirrored session is a window onto a session you are already running. muster
starts no process for it, and keeps no copy of the conversation. So when you
answer it from your phone and come back to your machine, the conversation is
already there.

**muster sees only sessions inside tmux.** If you start Claude Code in a plain
terminal tab or in an editor, muster cannot see it. A second session that you
start in tmux to "get it into muster" is a separate conversation: it may share
the project's memory files, but your messages from muster go to it, and the
session you left open never hears about them. Run the session you actually use
inside tmux instead.

### Bring a session you already have into tmux

Quit Claude Code where it runs now, then, from the same directory:

```sh
tmux new -A -s work \; new-window -c "$PWD" 'claude --resume || claude'
```

This opens a new window in the tmux session `work` (creating `work` if it does
not exist yet) and starts the conversation picker there; pick the conversation
you were in. Already inside tmux,
`tmux new-window -c "$PWD" 'claude --resume || claude'` does the same.

- **Why not `tmux new -A -s work 'claude …'`:** `-A` attaches to `work` when it
  already exists and **ignores the command**, so nothing is resumed.
- **Why `--resume`, not `--continue`:** `--continue` takes the most recent
  conversation in the directory, which may be the separate session muster was
  typing into, not the one you had open. Use `claude --continue || claude` in
  place of `claude --resume || claude` only when you are sure the newest one is
  yours.
- **Why `|| claude`:** with no conversation to resume, `claude --continue`
  prints "No conversation found to continue" and exits, and pressing Esc in the
  `--resume` picker exits too (both with status 1, measured on Claude Code
  2.1.289). Without a fallback the tmux window closes with it; with one, a new
  conversation starts instead.

**Quit it first.** `claude --resume` of a conversation that is still open in
another terminal does not attach to it: Claude Code copies the conversation
into a NEW session and carries on there. muster mirrors that copy, and your
messages from muster go to it, not to the session you left open. When the other
copy is a Claude Code session on the same host, in the same project directory,
the window's Rendered and Terminal views say **Running in two
places** and name the other session's id. See [Two copies of one
conversation](#two-copies-of-one-conversation).

**Resuming an ended session** (`-resume-spawn`, below) is the one way a host
starts a Claude Code process itself. It is off by default, needs settings on
both the host and the server, and the one-prompt install sets neither.

## How it connects

A host connects to muster; muster never connects to a host. A small binary,
`muster-mirror`, runs on each host. It lists that host's tmux windows and opens
**one** WebSocket to muster, authenticated by a per-host *mirror token*. Terminal
attaches and rendered views are multiplexed back down that one connection.

muster holds no SSH key, address or inbound route to the host, and the host holds
no muster credential except its own token.

```sh
# on the host
nix profile install github:ZacxDev/muster#muster   # muster, and muster-mirror (a symlink: muster host); or: go install ./cmd/muster-mirror
muster host join https://muster-machine.example.com   # prints a code: an owner approves it in the browser
muster host -url https://muster-machine.example.com -token-file ~/.config/muster-mirror/token
```

Or mint the token where the server runs, and put it in the token file by hand
(the way before joining from the browser, and still the way for a script or a
hub whose browser sign-in is off):

```sh
# where the server runs (needs DATABASE_URL); the token is printed once
muster-server mirror token create <host>      # also: mirror token ls, mirror token revoke <id>
# on the host
install -D -m600 /dev/stdin ~/.config/muster-mirror/token  # paste the token
```

🔴 `-url` is muster's **main (machine) port** (`MUSTER_PORT`), never the public
browser address. The browser listener refuses mirror host tokens and the mirror
hub outright ([architecture.md](architecture.md#the-browser-listener)), so a
mirror pointed at it is answered 403. A host that is not on muster's network
(a laptop away from home, say) reaches the main port over a private network
such as a VPN or mesh. muster-mirror refuses a
plain `http://` URL on another machine (it would send the token in cleartext;
`-allow-http` is for tests), so put TLS in front of the main port on that
network, as the example's `muster-machine.example.com` stands for. Do not
publish the main port to the internet to make a mirror connect: it serves
every machine door.

`<host>` is a lowercase DNS label. `muster-server mirror token create` requires
it. `muster-mirror -host` defaults to the short hostname. A token minted for one
host cannot register another.

Every flag can also be set as a `MUSTER_MIRROR_*` variable (the full list is in
[configuration.md](configuration.md#muster-mirror-host-agent)). Use the variables
when running under a systemd user unit, so the token never appears on a command
line. If muster sits behind an auth proxy, `GET /mirror/connect` must bypass it:
the route checks its own tokens. So must `POST /mirror/mcp` if you use the
host's MCP endpoint for its Claude Code sessions ([attention.md](attention.md#mirrored-claude-code-sessions)).

### Join a machine from the browser

`muster host join <url>` (or `muster-mirror join <url>`) on the machine that
wants to join asks muster for a code and prints it, with the address to approve
at. An owner of that muster opens **Account → Hosts → Add a machine** in a
browser, types the code, and sees what is asking: the name it proposes, the
address it asked from and the program it says it is. The owner names the
machine and approves (or denies). muster mints the host's mirror token **as
that owner**, so the host is theirs, and hands it to the waiting command,
which writes it to the token file (`-token-file`, else
`MUSTER_MIRROR_TOKEN_FILE`, else `token` in muster-mirror's config directory;
mode 600). `install.sh` with `MUSTER_JOIN_URL` and no token runs it for you.
The flags are in `muster host join -h`.

What protects it (the phone sign-in's design,
[qr-sign-in.md](design/qr-sign-in.md), run for a host; the server's half is
`internal/api/host_join.go`, the store `internal/hostjoin`):

- **Only an owner's browser sign-in approves**, with a recent sign-in (the
  step-up: muster asks "Confirm it's you" first). The shared hook token, an
  access key, a device or an agent token cannot, and neither can a member:
  minting a host token over any credential that merely reaches muster would
  let that credential reach the owner's terminals.
- **The code alone gets nothing.** The command also holds a 256-bit secret
  that it never prints; the token goes only to a request carrying that
  secret, so a code read off a screen or a shoulder cannot collect it.
- **Once, and for 10 minutes.** A code is approved or denied once, an
  approval mints one token, and after 10 minutes it names nothing. Ctrl-C
  ends it at once. With `-wait`, the command stops waiting and keeps the
  code; running it again resumes the same code. An approved token is
  collected within 2 minutes past the code's 10; one nobody collects (the
  machine gave up, or never came back) is revoked, never left live and
  unused.
- **One key per name.** A newer connection under a host name replaces the
  machine connected under it, so the approval refuses a name the owner
  already has a live key for: name the machine differently, or revoke the old
  key first. The check and the mint are one transaction under a lock per
  (owner, name), so two approvals at once cannot both mint.
- **An answer sent is not an answer read.** The hub cannot tell that the
  machine read the answer carrying its token (its `-wait` may run out just as
  the owner approves, or a proxy may drop the reply), so until the code's
  time and the 2 minutes are up, a wait carrying the same secret is handed
  the same token again: the next run collects it instead of being told the
  code was used. If writing the token fails, it waits for the machine's next
  wait, and is revoked when the time is up if none comes.
- **Throttled.** Starting a code is limited per address and overall, waiting
  on or cancelling an unknown secret per address, and typing codes that name
  nothing per owner. At most 100 codes wait at once, and at most 3 from one
  address, so one address cannot keep every other machine from joining.
- **The card says what approving grants.** A joined machine acts as its owner
  on muster: its terminals show as theirs, and its sessions reach the tools
  its mirror token opens (`POST /mirror/mcp`: answering asks, approving
  connector requests, sending plugin replies, starting and stopping agents,
  restarting the chief; [auth.md](auth.md), "Mirror token"). The card shows
  the asking machine's address beside the owner's own.
- **Audited.** An approval (`host.join.approve`, naming the token) and a
  denial (`host.join.deny`) are audit log rows, as the owner, with the
  address, program, both names and the code's fingerprint (never the code).

What it cannot stop: an owner who approves a code they did not start has let
someone else's machine join. The card says to approve only a code you started
yourself, on a machine in front of you, and shows where it came from.

Joining is served on the main (machine) port like the rest of the mirror
(`POST /mirror/join`, `/mirror/join/wait`, `/mirror/join/cancel`; the browser
listener refuses them), and the approval on the browser address
(`MUSTER_PUBLIC_URL`, which the command prints). Pending codes are kept in the
server's memory: a restart forgets them, and the command says to run it again.
Revoking a joined machine's token is the same as any other
(`muster server mirror token revoke <id>`; the approval names the key's id,
and `muster server mirror token ls` lists them).

## What you see

- **One entry per tmux window.** Each window is addressed by its session and
  tmux's own window id (`@12`), not by its index, which tmux renumbers. An
  entry knows what runs in the window's active pane: Claude Code, Codex, opencode, a
  shell, or the command name (the search finds it by that kind). A host lists up
  to 512 windows and reads them with one tmux call per refresh, every 5 seconds.
  A Claude Code session's status (busy, idle, waiting) is sent sooner: the host
  watches Claude Code's `sessions/` directory and refreshes about 50 ms after the
  CLI rewrites its file, at most once every 250 ms however often it writes. If
  that directory cannot be watched (it does not exist yet, or the system is out
  of file watches), the host logs it once and the 5-second refresh carries the
  status as before.
- **Where they are listed.** The **sidebar**'s **Agents** tab lists every entry
  like channels in a chat app: your chief first (if you turned one on), then
  every entry waiting on you, then the rest. Your officers, when you
  have any, are a section above them. Beside it, the **Asks** and **Pages**
  tabs (each only when its feature is on) list what waits on you and your
  newest pages; **Agents** and **Asks** carry a count of what waits, the sidebar
  remembers the last tab you chose in this browser, and on a phone a sideways
  swipe on the list moves to the next or previous tab (on the last tab, the
  same swipe closes the menu, as it does anywhere else in it). The **session switcher**, the bar under the message box
  of a window's Rendered view, its terminal and an agent's chat page, has the
  same entries in four views (below). Home (`/`) opens your chief's chat, or the
  session you opened last.
- **Titles.** An entry is titled `<session>:<index>`. With `-labels-file` you
  can map a session to a codename: a JSON object `{"<session>": "<codename>"}`.
  Each of that session's windows is then titled `<codename>:<index>`. The raw
  session name is not drawn beside the title anywhere (the headers' room is the
  session's [tags](#session-tags)); it is the title's tooltip, it is in the
  Rendered view's full title (tap the title), and the search finds it. Each entry is checked on its
  own: an invalid one is logged and skipped, and a missing or unreadable file is
  logged and ignored, never fatal.
  When the same title appears on more than one host, every one of them carries
  its host (`mango:1 · <host>`); when it repeats on one host (two sessions given
  one codename), each also carries its tmux address (`mango:1 · <session>:<index>`).
  The sidebar, the switcher, both view headers and the page title always agree.
  These titles are the **fallback**: once a window's conversation has a
  [name](focus.md#a-sessions-name) (frozen from its first good focus title, or
  one you gave it with **Rename…** in the session's ⋯ menu), every one of those
  places calls it by that name instead, with no host or address beside it, and
  the codename, the tmux address and the host move to the name's tooltip (and
  the Rendered view's full title). The search still finds the entry by its
  codename first.
- **Most recently active first.** One flat order across all your hosts AND
  your dispatched agents, by last activity, newest first. A **Claude Code**
  window's last activity is its conversation's last message (the newest user or
  assistant message in its transcript, to the minute — not tmux's activity,
  which a tmux restart resets for every window, and not the rows a resumed
  session writes on start, nor the "No response requested." Claude Code writes
  itself); while that session is WORKING — a turn running, waiting on you, a
  background shell of its own — it is now, since Claude Code writes nothing
  meanwhile. A host from before this reports none, and the window falls back to
  tmux's. Any other window's is when its host last saw it active, to the
  minute; output in a pane counts as activity, not only keystrokes. A
  dispatched agent's is the newer of its last chat message and its last change
  (a status write, a rename). The host is not a section: it is the icon on each
  entry. A window whose host did not report activity comes last. Ties keep a
  stable order: agents first, then windows by host, session and index.
- **How recent, at a glance.** Each sidebar row draws a small grey dot that
  fades in 8 steps, on tmux's idle-fade buckets: brightest under 10 minutes,
  then to 30, to an hour, to 2 hours, to 4, to 8, to a day, and most muted past
  it. The dot is never red: being idle is not an error.
- **Idle.** An entry with no activity for longer than `MUSTER_AGENTS_IDLE_AFTER`
  (14 days by default; [configuration](configuration.md)) is drawn last in the
  sidebar, under a collapsed **Idle (N)** group — never one waiting on you, the
  chief, or the page you are on. The group remembers whether you opened it.
  Nothing on a host is closed.
- **Officers.** Every officer you can see has one row in an **Officers**
  group below the sessions (and any team's group) and above **Superseded** and
  **Idle**; an officer's instance is not listed as a session of its own unless
  it waits on you ([officers-builtin.md](officers-builtin.md#the-officers-page)).
- **What a row says.** Besides its name: how many things wait on you there, a
  dot when it waits on you with nothing to count (an agent at a permission
  prompt), a small amber **Stalled** mark with how long (`Stalled · 12m`)
  when the stall classifier judged it stalled (idle, and not asking you
  anything: [attention.md](attention.md#stalled--waiting-session-state); such
  a stall sends no notification, so this is where you see it),
  **offline** while its host is not serving it, and how many
  subagents and background shells it has running, and a small browser-window
  mark when it has a web server to preview or a preview open
  ([previews.md](previews.md)). A long name is cut; the
  whole name is the row's tooltip. A window's own Rendered view and terminal
  say under their header when its host is offline, and show the host's note
  about it.
- **Not an agent, and not stored.** muster keeps each connected host's window
  list in memory, under the token owner's account. A mirrored window cannot be
  dispatched, deleted, or mistaken for a muster agent. A disconnected host stays
  listed as `offline` for a day. The database holds `mirror_tokens`, as sha256
  hashes, and your pins and session tags (below), all under row-level security.
- **Pins.** On a session's own page (a window's Rendered view, an agent's chat
  page, or the Terminal view of either) the session switcher's **⋯** menu — at
  the switcher's right end, or, on a window's Rendered view, in the message
  box's row beside Send — has **Pin this session** / **Unpin this session** — a window with no
  Rendered view is pinned from its Terminal view. Your pins are the session switcher's **Pins** view (below),
  on every device you sign in on, and come first in its **All** view.
  A mirrored pin is the window's address — host, session and tmux window id —
  so it survives renumbering, a list refresh and a muster restart. A pin whose
  window is gone is kept and shown nothing; it comes back with the window. A
  tmux-server restart (a reboot) reissues window ids, so after one a pin names
  whichever window now has that id in a same-named session, or nothing — re-pin.
- **Session tags.** The same **⋯** menu has **Tags…**, your own labels on the
  session, drawn in its headers and found by the search: see
  [Session tags](#session-tags).
- **The session switcher.** The bar under the message box of a window's
  Rendered view and an agent's chat page, and at the bottom of the Terminal
  view of either (whether or not that view can send), so you switch sessions
  without going back to the Rendered view. Its left button shows the current
  view's icon — a clock, a bell, a pin, a grid — and opens a menu of four
  views, each named beside its icon: **Recent** (the entries you last opened, on any device), **Waiting**
  (the entries waiting on you: an agent or a Claude Code session called
  `attention_ask`, a mirrored Claude Code session stopped at a prompt or
  holding an `AskUserQuestion` picker — the [attention queue](attention.md)'s
  **Question**, **Session waiting** and **Session question** items — or a
  dispatched agent blocked at a permission prompt; a reply draft does not
  count), **Pins** and **All** (every entry, pins first). Each pill shows the
  entry's whole name, a window's codename with its `:<index>` (`wheat:2`).
- **Search.** The magnifier on the switcher, the magnifier at the top of the
  sidebar, or `/` outside a text field, opens one search box that finds any
  entry by its tmux codename (`mango`, `wheat:2`) or its title as you type —
  and, after those, by its repository, its kind (`opencode`, `shell`), a
  window's raw tmux session name (`scratch11`), its **host's name**
  (`laptop`; `cluster` for dispatched agents) or one of your
  [tags](#session-tags) on it (`needs-review`). The Sessions dock's filter
  matches the same words. The arrows move and Enter opens
  it. On a page with no switcher it searches the sidebar's list.
  A session's result, like its Sessions dock row, starts with its
  repository chip: see [the repository chip](focus.md#the-repository-chip).

  The same box finds more than sessions. It also lists:

  - **Screens**, the app's own pages from the sidebar's menu, by their name
    or their address's words: `pages` lists the Pages screen, `asks` the Asks
    page, `settings` the Account and Features pages. A page your sidebar does
    not show (Admin for a member, or a feature that is off) is not listed.
  - **Asks**, your own asks, by their id (`1001`, `#1001`, `ask 1001`) or by
    their words. An id finds only the ask with that id. Words list open asks
    first, then answered and expired ones, newest first within each.
  - **Pages**, the shareable documents your Pages screen lists, by their id
    (`page 7`) or their title.

  Every result says what kind it is ("Screen · /pages", "Ask #12 · Open",
  "Page #7"). At most five asks and five pages are listed, and under **All**
  at most five screens; the **Screens** pill lists every screen that
  matches. Asks and pages are looked up a moment after you stop typing, once
  a query has three characters or is an id. A row of pills narrows the list
  to one kind: **All** (every time the box opens), **Sessions**, **Screens**,
  **Asks** and **Pages**. On a wide screen the pills are just under the
  input. On a phone or a narrow window the box sits at the bottom of the
  screen, above the keyboard: the input is at the bottom, the pills are just
  above it, and the best match is just above the pills. Tab moves between the
  input and the pills, and the arrows move between pills.
- **Host icons.** Every entry draws its host's icon beside its name — in the
  sidebar, its session-switcher entry and the badge on its own pages — with the
  host's name in the icon's tooltip. Dispatched pod agents draw the cluster's
  icon, which no mirrored host ever draws. A host given an icon in
  `MUSTER_HOST_ICONS` (`laptop=laptop`) draws it, and no other host does. Any
  other host's icon is picked by when its first mirror token was minted, so
  your first hosts usually each draw a different one, and minting a token for
  a new host (or a second token for an old one) never changes an existing
  host's icon.

![The sidebar's search open, matching Claude Code windows on two hosts by their kind](img/sidebar-search.png)
![A session page with the switcher's search open, finding a session by its name](img/switcher-search.png)

### Session tags

On a session's own page the **⋯** menu (see **Pins** above) has **Tags…**: a
small editor with your tags on the session as chips (× removes one) and a box
that adds one.

- **Spelled as a [task tag](tasks.md) is:** lower case, spaces become `-`,
  letters, digits and `. _ / -`, at most one `:`, up to 64 characters. A
  session carries at most 20. The task tags' reserved namespaces (`gate:`,
  `project:`, …) mean nothing on a session: every session tag is a plain label.
- **Yours alone.** Tags are kept by the server, so they follow you across
  devices, and nobody else — an admin included — sees them.
- **What they are on.** A mirrored window's tags are on its **tmux session**,
  so every window of that session carries them. A dispatched agent's are on
  the agent, and are deleted with it.
- **Where they show.** The Rendered and Terminal views draw them in the header
  after the title: one tag as its chip, more as the first chip and **+N**,
  which opens the full list. An edit shows at once, without a reload.
- **Search.** The search box (above) and the Sessions dock's filter find a
  session by any of its tags.

## Viewing never moves your terminal

A tmux session has one current window, shared by every client attached to it.
If muster attached to your session to show you a window, it would change the
window you are looking at.

So muster never shows a window through your session. Each viewer gets a
short-lived session of its own, `muster-view-<random>`, that **links** the one
window it shows. Its client takes no part in sizing (`ignore-size`), and tmux
removes the session when the viewer leaves (`destroy-unattached`).
`muster-mirror` also kills a viewer session on close, and removes any leftover
ones when it starts. A message is pasted into a *pane id*, which needs no window
switch at all.

⚠ While a viewer is attached, its session is visible to other tmux tooling:
`tmux ls`, a session picker, and `session-created` / `client-attached` hooks.

The terminal never shrinks your window either. The host reports the window's
size, and the browser's terminal uses that size unless the browser's own is
larger. On a phone, a wider window is shown in a scrolling, pinch-zoomable view
with a "Fit width" control.

## Rendered and terminal views

When a window's active pane runs Claude Code, its entry opens a **rendered** view
by default. Prompts and replies appear as chat bubbles, and each tool call as one
collapsed row showing the tool, its target, and whether it succeeded, failed or
is still running. It updates live while a turn runs. Thinking is never shown.
A call to one of muster's own tools is named in plain words ("Made a page",
"Asked you a question"), here and in the chief's chat; its exact name is in the
opened row's ⓘ. Something muster routed to the session (a message, a task, a
request of yours relayed by your chief) is drawn as a **From …** card, not as
your own bubble; the exact text the session received is in the card's ⓘ. The
session itself still receives it in full.

Under each of your messages and each reply is how long ago it was sent ("now",
"3m ago", "2h ago", "4d ago", then the date), kept current while the page is
open; hover or tap it for the date and time. A tool row has none of its own.
The time is the one Claude Code wrote into the transcript, so a reply from a
host running an older muster-mirror shows none. The chief's chat and an
agent's chat page show the same label.

A conversation too short to fill the screen sits at the bottom, next to the
composer. A bubble longer than about 15 lines is shortened, with a **Show more** control.
A reply from the agent shows its **last** lines, because the end of a reply is
usually what matters. Its **Show more** is at the top of the bubble. Opening it
reveals the earlier text above, and the part already on screen stays where it
is. **Show less**, also at the top, shortens it again. Your own long messages
show their **first** lines, with **Show more** under them. Tapping a shortened
bubble also opens it, but only **Show less** shortens it again. A message
streaming in is never shortened. The agent chat page and the chief panel
shorten bubbles the same way.

The Rendered view's header is one row: **☰**, the window's title and its
status line, the asks count while it has open asks, the **Open** button while
there is something to open, and **⋯**. Everything else is an entry of that ⋯
menu, so the title keeps its room on a phone and more tools fit later:

- **Search this chat** ([below](#searching-the-chat));
- **Your messages and what it worked on**, the message index sheet;
- **Terminal**, which opens the Terminal view over the chat. The Terminal
  view's header has the **Chat | Terminal** switch back (on a phone one
  icon button: a speech bubble opens the Rendered view).

A claude-code agent's page has the same row and the same kind of menu. The
Rendered view is meant to be where you do everything; the Terminal view is the
fallback for anything it does not show. A window that has no Rendered view says
why at the top of its Terminal view ([below](#why-a-window-opens-in-the-terminal)).

### Searching the chat

**⋯ → Search this chat** opens a search bar under the header. Type, and a
moment after you stop it jumps to the **newest** message that matches and
highlights it, with every other match highlighted more faintly and a count
("1 of 7", the newest being 1). **↑** or Enter goes to the next older match,
**↓** or Shift+Enter to the next newer one. Escape (while you are in the
bar) or **✕** closes the bar and clears the highlights.

- It searches every message on the page, yours and the agent's, without
  minding capitals or accents, and finds the words you type in that order
  even with other words between them. When nothing matches exactly, a word of
  four letters or more may have one typo.
- A shortened reply is opened before the jump, so the match is on screen.
- Your earlier messages that the page did not load (the message index lists
  them) are searched too: the ones that match are listed under the bar,
  marked **earlier — not loaded**, since there is nothing on the page to jump
  to. Where there is no such list (an agent's page), the bar says only the
  messages on this page are searched.
- New messages arriving while the bar is open are searched as they come, and
  the match you are on stays put: the count grows around it. A reply the
  agent is still writing is searched once it has landed as a message.
- Type at least 2 letters. At most 1000 matches are counted; past that the
  count says "1000+".
- The highlights do not change the messages themselves. A browser without the
  highlight feature scrolls to the matching message and flashes it instead.

muster measures how much conversation context each tool call and its result
added, but **does not draw the number**: a token count means nothing to most
people. The row, a subagent's card and a question card keep only the
measurement's kind and size on a hidden slot (`data-tool-ctx`: `measured`,
`split` or `estimate`; `data-tool-ctx-tokens`). The number is the context of the
turn after the call, minus the context of the turn that made it; several calls
in one turn split that growth by size; and where nothing can be measured
(opencode, which records no usage, or something else entered the context, or it
shrank) it is an estimate. A run of calls is one row, "3 steps".

![A Claude Code session's tool calls, grouped as steps](img/tool-context.png)

A **background** subagent's card counts only its launch: the call's result is
the acknowledgement that it started. Its report reaches the conversation later,
as a task notification (a harness notice the view draws as its own row), which
is not attributed to the card. The context the report adds shows in the
header's total, not on the card.

A call still running when the page's connection drops is still numbered when
its next turn arrives: each batch the server sends leaves a checkpoint of the
attribution, and a connection that resumes from exactly that place picks it up.
After a server restart, or a resume from anywhere else, such a call shows no
number.

### How the estimate is calibrated

An estimate is the calling turn's own `output_tokens` (its share of them, by the
size of each call's input, when it made several calls) plus the result's size at
**2.2 bytes per token**. With no `output_tokens` known (opencode, an older host),
it is the call and result size at that rate. That rate was fitted on Claude
Code transcripts only, so for another runtime or model the figure is not
validated, in either direction.

The rate and the negligible attachments are fitted, not assumed.
`go run ./cmd/muster-toolctx-calibrate` reads a directory of transcripts and
prints aggregates only (counts, medians, percentiles), never a path, id or any
text. Its samples are single-call gaps: one call, its result and the next turn,
with no prompt, notice or error between.

**Which attachments are negligible.** A gap's *excess* is its growth − the
turn's output − the result's tokens: what entered the context that is neither.
The baseline is the median excess of gaps with no attachment. A type is
negligible when at least 30 gaps hold it and otherwise only negligible types,
their median excess is within 50 tokens of the baseline, and their p75 within
100. The set is grown from the most frequent type down until nothing more joins.
The command prints the table and says whether the set matches the code's.
`TestTheNegligibleSetIsTheCalibratedOne` pins it. On a local set of 697
transcripts (baseline −1, n = 1,493):

| attachment type | gaps holding it | gaps judged | median excess | p75 | decision |
|---|---|---|---|---|---|
| `total_tokens_reminder` | 119,330 | 96,292 | 27 | 43 | negligible |
| `hook_permission_decision` | 70,087 | 56,944 | 29 | 46 | negligible |
| `task_reminder` | 8,674 | 7,913 | 152 | 166 | spoils the gap |
| `diagnostics` | 4,158 | 3,385 | 401 | 839 | spoils the gap |
| `silent_turn_reminder` | 3,055 | 2,830 | 57 | 76 | spoils the gap |
| `queued_command` | 2,151 | 1,667 | 450 | 1,675 | spoils the gap |
| `hook_success` | 1,717 | 17 | −4 | 4 | spoils the gap (too few to judge) |
| `hook_additional_context` | 1,693 | 0 | – | – | spoils the gap (too few to judge) |
| `command_permissions` | 1,533 | 1,169 | 8,364 | 17,108 | spoils the gap |
| `deferred_tools_record` | 1,508 | 1,319 | 36 | 438 | spoils the gap |
| `skill_listing` | 1,398 | 982 | 284 | 1,114 | spoils the gap |
| `edited_text_file` | 1,151 | 890 | 1,449 | 3,632 | spoils the gap |
| `prompt_snapshot` | 456 | 176 | 30 | 80 | negligible |
| `deferred_tools_delta` | 351 | 60 | 221 | 247 | spoils the gap |
| `mcp_instructions_delta` | 252 | 0 | – | – | spoils the gap (too few to judge) |
| `credential_org` | 177 | 120 | 20 | 40 | negligible |
| `environment` | 166 | 152 | 108 | 150 | spoils the gap |
| `read_truncation_notice` | 74 | 49 | −1,164 | −771 | spoils the gap |

Rarer types (fewer than 30 gaps) all spoil the gap, as does any type the table
does not name. Under this set, 100,487 of the 124,442 single-call gaps are
measured.

**The rate.** The measured growth minus the turn's `output_tokens` was never
negative, so the turn's output re-enters the context in full and the rest is the
result's. Transcripts are split in half by a hash of their path: the rate is
fitted on one half and the error reported on the other. The median of result
bytes / (growth − output), over results of 400 bytes or more, was 2.16 (p25
1.94, p75 2.40; n = 27,366), used as 2.2. On the held-out half (47,797 gaps),
|estimate − measured| / measured was:

| estimate | median | p90 | measured / estimate, median |
|---|---|---|---|
| before: (call + result bytes) / 4 | 0.61 | 0.78 | 2.55 |
| after: output + result bytes / 2.2 | 0.05 | 0.12 | 1.03 |
| after, with the output withheld: (call + result bytes) / 2.2 | 0.29 | 0.60 | 1.40 |

The last row is Claude Code's own gaps with the output withheld. It is not a
measurement of opencode or any other runtime.

`TestTheEstimateIsTheCalibratedSplit` pins the rate. Changing the rate or the
set is a decision made with that tool's numbers, not a drift.
Every window has its own view: two Claude Code windows in the same directory each
show their own conversation.

The **Terminal** view is one tap away, for every window. It is an xterm.js
terminal attached through the tunnel.

Switching between a window's Rendered and Terminal views keeps both open. The
first switch opens the other view over the current one. After that, a switch
only shows one view and hides the other: the transcript is not read again and
no new terminal is attached. Both views stay connected for as long as you stay
on the window. A window with both views open uses one rendered view and one
terminal of the host's limits below. Opening another window, going back to the
list or reloading closes both connections. Reloading opens the view you were
on, and Back leaves the window, because a switch does not add a history entry.
A dispatched claude-code agent's chat and Terminal switch the same way.

The Terminal view's back arrow goes back to where you were: the Rendered view
under it, or the muster page you came from. Opened with nothing before it (a
notification, a link from another app, a new tab), it opens the window's
Rendered view, or, for a window with none, your home.

![A mirrored terminal view with the message box (the screenshot's host is the e2e harness's fake tmux; the shell lines are canned text it draws, not commands muster sent)](img/mirror-terminal.png)

Rendered views stream bounded events: at most 300 when opened, taken from the
last 4 MiB of the transcript, with each field capped. Anything in them that
looks like a secret is replaced by `«redacted»` on the host, before it is sent:
prompts, replies, errors, tool calls' targets and arguments, tool output,
notices, questions and their answers, and the message index. The shapes it
knows are the [attention queue's](attention.md#what-is-in-it); it is a
heuristic, so a secret in a shape it does not know still passes. A host
running an older `muster-mirror` sends the transcript unredacted. The
transcript file itself is never sent, and nothing is stored on the server. Limits per host: 8 open
terminals, 8 rendered views. Limit per server: 64 hosts. muster's own
transcript reads share those 8 view slots and take at most 6 of them (4
[question watches](#answering-claudes-questions), 2 [open-question
reads](#a-question-survives-a-muster-restart-and-a-host-reconnect)), so at
least 2 stay free. Other short reads (the question log, the chief's nudges and
tools) share those for up to 30 seconds each, so a view can still be refused
while they hold them.

### A rendered view's snapshot, kept on this device

Each rendered view keeps a copy, in this browser (IndexedDB), of what it drew
and where its stream stood. Opening the window again paints that copy at once
and resumes the stream from where the copy ends, instead of waiting for the
host to send the conversation again. Until the stream answers, the status line
says "Connecting…"; after a second without an answer an **Updating…** chip
shows, in room the header always keeps for it. If the stream is refused or
closes before it answers, the copy is removed from the page and from the
browser, and the view starts again from the beginning.

- **What is kept** is what the page already showed, as the server sent it
  (redacted on the host as above), plus the stream's position. At most 2 MiB
  per window and 12 windows; the oldest go first.
- **Five minutes since it was written, thirty since a full read.** A copy is
  shown only within five minutes of its last save, and only within thirty
  minutes of the last time its conversation was read in full from the host
  (a copy that is only ever resumed keeps the HTML it was first drawn with, so
  after thirty minutes the window is read from the start again). Both are
  checked whenever a copy is read: when a window opens, and when warming
  resumes one.
- **Per user and per build.** A copy names the signed-in user and the muster
  version, and is checked against both before it is shown. Any other user's or
  version's copy is deleted unread.
- **When copies are deleted.** A copy that fails any of these checks is deleted
  when it is read, or when the next muster page that keeps copies (the Agents
  list, an agent's page, a rendered view) is loaded and sweeps them. Until
  then it stays in the browser's storage, unread: a session that ends at a
  sign-in proxy in front of muster, or a tab that is simply closed, leaves its
  copies there until the next such page load or a visit to muster's sign-in
  page. At most 12 copies of at most 2 MiB each are ever kept.
- **Signing out deletes them all.** The sign-in page (and every other page
  shown signed out) deletes them, and a sign-out ends there. Another tab still
  open on a rendered view stops keeping copies at that moment, for as long as
  it stays open.
- **Warming.** While you are on an agent's page or a rendered view, muster
  refreshes the copies of up to three windows you are likely to open next
  (pinned, then recently viewed, then the ones this browser has copies of), one
  at a time when the browser is idle, every two minutes at most, skipping a
  copy saved in the last two and a half minutes. It reads each
  through the window's stream, never its page, so a warmed window is not
  recorded as visited and does not move in **Recent**. It stops on a hidden
  tab, with Save-Data on, or on a 2G connection, and reads at most 3 MiB per
  pass. Refreshing a copy resumes its stream, so only what is new is read.

### Why a window opens in the terminal

The Rendered view is the main way to read a Claude Code session; the Terminal
view is the fallback. A window with no Rendered view opens in the Terminal view,
and a line under its header says why. The reasons:

| line | what it means | what to do |
|---|---|---|
| muster found no Claude Code conversation in this window. | nothing in the pane is an agent muster can show (a shell, Gemini CLI) | nothing; or start `claude` in it |
| Claude Code has not written this conversation yet. … | Claude Code started, but you have not sent its first message | send one; the window opens the Rendered view from the next refresh |
| Claude Code is running here, but muster-mirror cannot match it to a transcript … | neither Claude Code's sessions file nor its working directory leads to a transcript that is this window's alone: none at all, or only a guess another window in the same directory makes too | see the cases below; update Claude Code if it is old (a current one names its conversation in a sessions file); on the host, `muster-mirror -list -claude` lists the Claude Code windows it did resolve |
| Claude Code is running here, but muster-mirror cannot read its environment … | Claude Code runs, nothing else resolved it, and its environment cannot be read (another user's process; on macOS, a process the kernel returns no environment for), so its config directory is unknown | run Claude Code as the user muster-mirror runs as; on the host, `muster-mirror -list -claude` |
| muster-mirror cannot read this host's process table … | the host's OS has no process lookup (Linux and macOS have one), or reading it failed, and the window's command is `claude` | on the host, `muster-mirror -list -claude` |
| This host's muster-mirror is too old to send the Rendered view. … | the host runs a muster-mirror from before rendered views | update it |

A muster-mirror older than these reasons sends none, so its windows show the
first line whatever the cause.

Cases checked against the code:

- **A custom `CLAUDE_CONFIG_DIR`.** muster-mirror reads the variable from the
  Claude Code process's own environment (`/proc/<pid>/environ` on Linux, the
  `kern.procargs2` sysctl on macOS), so a value
  you export in your shell profile is followed even though muster-mirror's
  service never reads that profile. A process that sets none uses its own
  home's `.claude`, whatever muster-mirror's service sets. Only an absolute
  path is followed; a relative value, or an environment muster-mirror cannot
  read, falls back to muster-mirror's own `$CLAUDE_CONFIG_DIR` or `~/.claude`.
- **`claude` through `npx`, an npm global install, a NixOS wrapper or a
  wrapper script.** The process walk finds the Claude Code process anywhere
  below the pane's shell, by its name (`claude`, `.claude-wrapped`), its
  `argv[0]`, or the npm package's entry script in its arguments.
- **A session started before muster-mirror.** It makes no difference:
  every refresh reads the panes as they are now.
- **macOS (experimental).** macOS has no `/proc`, so muster-mirror asks the
  system instead, as your own user and with no root: one `ps` for the process
  table, the `kern.procargs2` sysctl for each of your processes' arguments and
  environment, and one `lsof` for working directories. The native installer's
  binary (`~/.local/share/claude/versions/<version>`) is recognised by that
  path. This lookup is tested against the documented formats but has not yet
  been run on a real Mac. The Terminal view's attach is Linux-only today
  (`internal/mirrorhost/pty_other.go`): on a Mac, a window without a Rendered
  view cannot be viewed at all.

### How a pane's transcript is found

The host walks the pane's process tree to the `claude` process. Then it tries
each of these in order:

1. **The pane map**, if `-pane-map-dir` is set. This is a directory that a
   Claude Code hook keeps current, holding one file per pane: `claude-p<N>.json`
   for pane `%N`. Its first JSON value is:

   ```json
   {"runtime":"claude","pane_id":"%N","tmux_pid":"<tmux server pid>","session_id":"…","transcript_path":"…","claude_pid":"<the claude process>","claude_start":"<its start time>"}
   ```

   The start time is field 22 of `/proc/<pid>/stat` on Linux, and on macOS
   the output of `LC_ALL=C TZ=UTC ps -o lstart= -p <pid>` with the ends
   trimmed: the same token Claude Code writes as `procStart` in its sessions
   file on each OS.

   An entry is used only while it still describes the pane: the same tmux
   server, the same Claude process (pid and start time), and a transcript that
   exists as `<session_id>.jsonl` under the Claude config directory's
   `projects/`. This comes first because Claude Code does not rewrite its
   sessions file when a conversation changes id within one process.
2. **The CLI's own sessions file**, `sessions/<pid>.json`. If Claude Code has
   parked a background job (`/bg`), the host follows it to the job's own
   session.
3. **A guess**: the newest transcript in the process's working directory. This
   is used only when the process has **no** sessions file. A guess that two
   panes would share is dropped.

If the sessions file exists but its transcript cannot be found, the window has
no rendered view; the host does not guess.

The Claude config directory is the `CLAUDE_CONFIG_DIR` in the Claude Code
process's own environment when that is an absolute path, else that process's
own `~/.claude` (see the cases above for the fallbacks). `muster-mirror -list -claude` prints one row per Claude Code window,
ending in how its transcript was resolved: `pane-map`, `sessions` or `guessed`.
`-list -windows` prints every window that would be registered.

### Two copies of one conversation

A copy made by `claude --resume` starts with the same rows as the original,
each with the same `uuid` and `timestamp`; only `sessionId` differs. No row
names the session it was copied from, so the host cannot tell which of the two
is the copy, and the warning does not claim to. The host compares the first
row that has both a `uuid` and a `timestamp` (the conversation's origin) with
the other transcripts in the same project directory. It warns on a window when
another transcript with the same origin is still running elsewhere, meaning
either:

- a running Claude Code process other than the window's own names it in its
  sessions file (`sessions/<pid>.json`, the same pid and start time); or
- no sessions file names it, and its last message is less than 5 minutes old
  (`LiveCopyWindow` in `internal/mirrorhost/livecopy.go`). A recent change time
  alone does not count: Claude Code appends bookkeeping rows to transcripts it
  is not running.

A `/bg` job's transcript is a copy too, but one you asked for: it is never
warned about. The host reads only each transcript's first rows, once, and
lists a project directory at most every 15 seconds.

Claude Code deletes its sessions file when it exits, so when you close the
other copy it falls to the second rule: the warning stays until 5 minutes have
passed since that copy's last message, then clears.

**Scope:** only Claude Code transcripts on the mirrored host, in the same
project directory (the same config directory and working directory) as the
window. A copy running on another machine, or under another config directory,
is not seen.

## Read-only, interactive, and sending

`muster-mirror` is **read-only by default**. muster then draws the Terminal
view's keys disabled and refuses an interactive attach. Read-only is enforced
in three places:

- muster refuses it;
- the host refuses it, and drops keystrokes on a read-only stream;
- tmux attaches the client read-only (`-f read-only,ignore-size` for a window
  viewer, `attach -r` for a session).

The host opens only windows it listed itself.

🔴 **`-interactive` is a shell on the host.** An interactive tmux client can
switch to any session on that tmux server, or open a new window. So anyone who
can type into the host's Terminal view in muster can run commands there, as the
user `muster-mirror` runs as. Live keys are **always on** in that view — there
is no switch — but they still need a recent sign-in: with a stale one the
terminal attaches without them, and the first key you press asks you to
confirm it's you (see [sending-and-step-up.md](sending-and-step-up.md)). The "only listed windows" rule limits what a
read-only viewer can see. It does not limit an attached interactive client.

With `-interactive`, both views get a message box. Typing into one requires a
recent sign-in. See [sending-and-step-up.md](sending-and-step-up.md).

muster itself also types into an interactive host's Claude Code window, through
the window's send queue only, for a few things you decided that a session is
waiting on: your answer to its ask, your Dismiss, your decision on a reply
draft it wrote and that draft's send outcome, and responses on a page it made
([attention.md](attention.md#waking-a-mirrored-session)). Each is muster's
line plus your own words, never anyone else's, pasted once the window is idle
and only into the Claude Code session it is for.

On a touch screen the **Rendered view's** box starts collapsed, to give the
conversation the room: its row is **Type a message** (a keyboard) beside the
mic, the session's **⋯** and Send. Tapping **Type a message** opens the box and
focuses it, and it stays open until you leave the page. Anything that puts text
in the box opens it too — a draft kept from before, the mic's transcript, a `/`
command, a suggested reply, a message put back with **Send again**, an attached
file — so text is never hidden. With a mouse (a fine pointer) the box is always
shown, as is the Terminal view's.

### What the host never types into

🔴 Before the host types anything into a pane — the Terminal view's message
box, a Claude Code send, an answer typed into Claude Code's question picker —
it walks the pane's process tree from its root process, at that moment, and
refuses when the tree holds:

- an opencode on the pane's terminal ([below](#muster-never-types-into-opencode));
- a Codex on the pane's terminal, unless the Terminal view's message box is what
  types ([below](#codex-windows));
- a terminal multiplexer client: `tmux`, `screen`, `dtach`, `abduco` or
  `zellij`. A tmux started inside the pane can show a session of another
  server, whose programs the host cannot see from this pane, so the host
  refuses rather than guess: "Not sent: this pane runs another terminal
  multiplexer…";
- a process it cannot read (its `stat` or its command line), which is not
  presumed safe: "Not sent: muster-mirror could not check what runs in this
  pane…". A process forked after the host read the process table — a busy
  Claude Code pane's tool calls fork all the time — is read on its own then,
  and walked like any other; only one that still cannot be read refuses.

Nothing reaches the pane, and the page says why, whether or not script ran.
The host decides this itself, by what runs in the pane at the moment it
types. It does not depend on the server's version. Shells, Claude Code and
other programs are otherwise unaffected. A host with no `/proc` (macOS)
cannot see processes, and types as before.

### muster never types into opencode

🔴 The same host guard refuses to type into a pane whose process tree holds
[opencode](https://github.com/anomalyco/opencode): a process whose name or
first argument is `opencode` (the Nix wrapper's `.opencode-wrapped`
included), **and that is on the pane's terminal**: its stdin, or its
controlling terminal, is the pane's. An opencode started with no terminal
(Claude Code's Bash tool running `opencode run`, stdin `/dev/null`) does not
make its Claude pane refuse. When either terminal cannot be read, the host
refuses. An npm or bun install's JavaScript shim is refused through the
native `opencode` it starts, which is in the same tree. A paste
into opencode is blind, because nothing checks what its screen shows, and
Enter there can answer a permission request it is showing. Every paste is
refused this way, the Terminal view's box included, and the page says "Not
sent from here: opencode runs in this pane, and muster never types into
it…". A message reaches opencode only through its own API, from the Rendered
view of a pane started with `muster-mirror opencode` ([sending to
opencode](#sending-to-opencode)).

The host decides this itself, from the pane's processes at the moment it
types, not from the window's `opencode` label: a window labelled `zsh` whose
pane runs opencode is refused too.

Known gaps (the host types into these panes as into any other):

- an opencode that runs inside a JavaScript runtime (`bun` or `node`) and
  starts no native `opencode` binary: neither process is named opencode;
- an opencode over `ssh`, or inside a container (`docker exec`, `podman
  exec`): its processes are not in the pane's tree;
- a renamed binary, or one run through a symlink of another name: its name
  and first argument do not say opencode.

### Codex windows

A window whose pane runs the Codex CLI is listed as a **Codex window**: a
`codex` process on the pane's terminal, started alone, with a prompt, or with
`resume` or `fork` (`codex exec`, `codex mcp-server` and the other subcommands
are not one). A pane that also runs Claude Code or opencode stays theirs.

The host names the conversation the window shows from the session files that
process holds open, under whatever `CODEX_HOME` it was started with:

- one conversation of yours open (its subagents' files do not count): that one;
- with [Codex's hook](#approving-codexs-commands-from-muster) set up: the one Codex
  itself named when the conversation began, unless another was opened since. The rest
  is for a window without it, or not certain of it;
- several, because Codex keeps the earlier one's file open after `/new`: the one
  whose name the pane's title shows, when it is exactly one. Otherwise the
  window names none and says why;
- none yet: a new Codex window has no file until its first message.

⚠ After `/new` only the earlier conversation's file is open until the new one's
first message, so the window still shows the earlier one. When the pane's title
names another conversation, or none though this one has a name, the view says it
may be out of date.

Codex shortens a long name in the title to 48 characters; the host reads such a
title by its start.

**The Rendered view** follows that session file: your messages, the replies,
each finished command, patch, MCP call and web search, and the errors a turn
ended in. What Codex is running this moment is listed under the conversation
("Running now"): its file does not say which finished command an earlier call
became. A subagent has a card like Claude Code's, at the call that started it: what it
does is read from its own session file, and only an agent whose file names this
conversation as its parent has one. A conversation Codex continued in a new file starts there and says so.

- A turn that begins, ends or stops for an approval reaches muster within about a
  second: `muster-mirror` follows the file, and otherwise looks every 5 seconds.
- **Busy, idle** and since when come from the file. A turn left open by a Codex
  that was killed counts as idle once another one runs in the pane. ⚠ Resumed
  from inside a Codex that was already running, it reads busy until its next turn.
- **Waiting** is an approval or a question. It is in Asks and pushed as a Claude
  Code prompt is, with the command and the reason Codex gave on the page, and only
  "Command" in the push. You [allow or refuse a
  command](#approving-codexs-commands-from-muster) and [answer a
  question](#answering-codexs-questions) in muster when that is set up. A prompt
  that Codex's terminal shows (its title says `[ ! ] Action Required`) is answered
  there, and muster says so.
- **The header's readout** is the model, the tokens its latest request was sent,
  and the model's window, as Codex records them.
- **A turn that failed** is reported with Codex's own code. A usage limit names a
  reset time only when the file states one. It is the account's, so it holds the
  queues of the host's other Codex windows that use the same Codex home and the same one of
  its limits, until one of them gets an answer, which frees the window that hit it too. A
  session refused before its first answer does not say which limit it met, so that one
  holds the whole home. It never holds another account's or another runtime's.
- Its name, focus and search work as a Claude Code session's.

Its session can use [muster's tools](#codex-and-musters-tools).

The Rendered view's message box sends to Codex when its host turned that on
([below](#sending-to-codex)). The Terminal view's box types into it as into any
program, and muster refuses every other way of typing into one, a Claude Code
send into a pane with Codex in front of it included: "Not sent from here: Codex
runs in this pane…". On a host with no `/proc` (macOS), Codex is not recognised.

#### Sending to Codex

A message is handed to Codex's own queue (`codex queue`), never typed, and the
Codex in the window takes it as its next turn, whether you started that Codex by
hand or not. It is sent when all of these hold, each checked by the host at the
moment of sending (most by muster too, before):

- the host's muster-mirror runs with `-interactive` and `-codex-send`
  (`MUSTER_MIRROR_CODEX_SEND`, off by default);
- the window shows the conversation the message was **written for**: the one your
  Rendered view showed when you typed or queued it;
- the host is **sure** the window shows it: Codex's
  [hook](#approving-codexs-commands-from-muster) named it, or the window's title names it, and no
  other conversation that Codex has loaded has the same name. The host knows
  which are loaded from the locks Codex holds on them, so a closed conversation
  with the same name does not matter. (A Codex that holds no such locks is judged
  against every conversation it ever named.) In a window muster started, a Codex that has
  loaded only one conversation needs neither the hook nor the title;
- Codex is idle, and not waiting on an approval;
- your sign-in is fresh, as for every send.

What is refused, and what you read:

| when | "Not sent: …" |
|---|---|
| the host did not turn it on | replying to Codex from muster is not turned on for this computer |
| after `/new`, until the new conversation's first message; or the title names another conversation | this Codex window seems to be showing a newer conversation than this one |
| the title does not name the conversation: it has no name yet, your Codex's title leaves the name out, or a loaded one has the same name | muster can't be sure this Codex window still shows this conversation |
| the window moved to another conversation since you wrote it | this Codex window shows another conversation now |
| Codex is working, or waiting for you | Codex is working. Queue it instead / Codex is waiting for you |
| the message starts like a Codex command (`/compact`, `/review`) | that starts like a Codex command. Codex would hand it to the model as text. A path (`/etc/hosts`, or a directory such as `/tmp`) is no command |
| the message holds what looks like a password or a key | other users of that computer could read it on its way to Codex |
| the window's Codex has no queue command | the Codex running in this window does not take messages from muster |
| the host could not read the window's process, or it is not its own user's | muster could not check the Codex running in this window |

⚠ **`codex queue` takes a message only on its command line**, which every user of
that machine can read while it runs (under a second). Leave `-codex-send` off
where others you do not trust have accounts. An attachment's link is on that line
too: it opens that one file until it expires.

The host runs the very program the window's process runs, so a Codex started
before an update gets the message from its own version; nothing is looked up on
the `PATH`.

**Sent** means Codex took the message *and* it is in the conversation. When either
is missing after 15 seconds the message is **Not confirmed**: Codex may still hold
it and run it later. ⚠ Unlike opencode, Codex cannot tell a repeat from a new
message, so muster never tries again by itself, and **Send again** can make it run
twice: look at the conversation first.

**A busy Codex.** Codex would keep a message for its next turn itself. muster
keeps it in its own queue instead and hands it over once Codex is idle, so you can
still edit or cancel it here, and the queue's usage-limit and failure holds apply
as they do to every other session.

Queue, the pending bubble, attachments and dictation work as for Claude Code
([sending](sending-and-step-up.md)).

**Codex's skills.** Typing `/` or `$` lists the skills Codex finds for the session's
directory (the repository's `.agents/skills`, your own, and the ones it brings), and
picking one writes `$<name>`, which Codex reads anywhere in a message. Left out: a skill
you turned off in your own Codex configuration (a repository's decides nothing here), one
linked in from outside those directories, one whose name another shares (Codex then runs neither), and a plugin's.
Codex's own commands are not listed, because they run only from its terminal's box.

#### Approving Codex's commands from muster

Codex can ask muster before its own terminal: `muster-mirror codex-hook` is a hook
for it. Without the hook every approval is asked in the terminal, as before.

⚠ **With `approval_policy = "never"` in Codex's configuration there is nothing to
approve from your phone: Codex never asks.** What would need your approval fails at
once, with the hook as without it. To be asked, set `approval_policy = "on-request"`.
`muster doctor` says so when it finds `never`.

You need a `muster-mirror` that runs as this machine's service with `-interactive`,
and Codex in a tmux window it lists. Then:

1. Add this to Codex's `config.toml` (`~/.codex/config.toml`, or under `CODEX_HOME`):

```toml
[[hooks.SessionStart]]
hooks = [{ type = "command", command = "muster-mirror codex-hook", timeout = 10 }]

[[hooks.PermissionRequest]]
hooks = [{ type = "command", command = "muster-mirror codex-hook", timeout = 600, statusMessage = "Answer in muster, or press a key to answer here" }]
```

2. Start Codex. It says "Hooks need review": choose **Review hooks**, check that the
   command is `muster-mirror codex-hook`, and trust it. **Codex runs no hook you have
   not trusted**, and asks again whenever the entry changes. (`/hooks` in Codex shows
   them later.)
3. Run `muster doctor`: its `codex-hook` line says whether both hooks are there, are
   trusted, and are answered.

**At the terminal**, while muster has the question, Codex shows no prompt: its status
line says "Answer in muster, or press a key to answer here".

| what happens | what the terminal does |
|---|---|
| you used this pane in the last 30 seconds | it asks at once; muster is not asked |
| you come to the pane, or press a key in it | it asks within about a second |
| it is something you [cannot allow from muster](#what-you-cannot-allow-from-muster) | it asks within about a second; muster says that Codex waits there |
| muster is not connected, is too old, or this window shows another conversation | it asks at once |
| muster goes away and stays away for 15 seconds | it asks then |
| nobody answers for 9 minutes | it asks then |
| you press Esc | Codex stops the turn, as Esc always does there, and muster withdraws the question |

If `muster-mirror` itself hangs, the hook leaves within about four seconds.

**In muster** the Rendered view shows the whole command, the folder Codex gives for it,
whether it asks to leave Codex's sandbox, and, marked as Codex's words, why. **Allow
once** lets that one command run, that one time; **Reject** tells Codex you refused.
There is no "always". The Asks page has the two buttons too, but only when its row says
all of that: a short command, folder and reason in plain characters. Otherwise the row
leads to the session. An answer needs what an opencode permission's does: your own
session (or a team's operator), and a fresh sign-in.

⚠ Codex doesn't tell its hook why a command that stays in the sandbox needs your
permission. One reason is a retry after a network connection was blocked, and then
muster isn't told the address. The card and the row say so.

⚠ For a command Codex runs on another computer (its remote environments) that folder is
Codex's own here. Codex does not tell its hook which it is.

##### What you cannot allow from muster

muster does not hold these. Codex asks in its terminal, muster says that it waits, and
you allow or refuse it there, also from muster's Terminal view:

- a command longer than 2000 characters;
- one of which muster hides a part, because it looks like a password or a key;
- one with characters a page shows as nothing or as something else (control characters,
  invisible ones, combining marks, spaces that are not the plain one), or with more than
  ten different characters outside plain ASCII. Up to ten are named on the card, because
  some look exactly like an English letter;
- one whose folder is missing or can't be shown whole, or whose reason is longer than
  600 characters;
- anything whose reason starts with `network-access`: that is how Codex asks to open a
  network connection, and the hook can't tell it from a command;
- a command that stays in the sandbox, unless the session's own record shows it in a
  script that does nothing but call commands, written out, and print what they return.
  Codex doesn't tell its hook when a command asks for extra permissions, and any other
  script could hide it;
- anything but a shell command (a file edit, an MCP tool), or a command that asks for
  a permission muster does not know.

**Once the terminal asks, only the terminal answers.** Codex offers no other way in,
and muster does not press keys in its prompt: it could not be sure which prompt gets
them.

🔴 muster's hook allows only on your answer. When it fails, is killed or runs out of
time it says nothing, and Codex goes on as it would without it: it asks in the terminal,
or, if you set Codex to review approvals automatically, its reviewer decides. Another
hook of yours can allow a command too: Codex runs them all, a refusal from any wins, and
else any allows. `muster doctor` names one it sees. `muster-mirror` holds an approval
only for the hook that Codex itself started in that pane, for the conversation the
window shows.

The hook also tells muster which conversation a window is in
([above](#codex-windows)), so a message is [sent](#sending-to-codex) after `/new` even
when two conversations have one name.

#### Answering Codex's questions

A question Codex posts while it works (its `request_user_input_async` tool) is in Asks
and in the Rendered view until you answer it, in either place, or the next turn
begins. This needs no hook. Codex has no other way in for an answer than a message, so
muster sends one [through Codex's queue](#sending-to-codex), written as Codex's own
terminal writes it: Codex shows it as the answer to that question. So the host needs
`-codex-send`, and must be sure which conversation the window shows. All the open
questions are answered together, because the first message begins a turn, which closes
the rest.

Codex reads the answer when it next takes a message: at once when it is idle, and
after the running turn when it is not. An answer that looks like it holds a password or
a key is refused, as every message to Codex is.

**A question holds up nothing.** While its turn runs, other messages wait in muster's
queue, as they always do. Once the turn has ended they are sent, and the first one
closes the question. Codex's terminal takes a question down when the turn ends; there
too you answer it with a message. **Dismiss** puts one away in muster without telling
Codex.

muster has no form for a question with an option longer than 200 characters, for more
than eight questions at once, or for one that looks like it holds a password or a key.
It shows them, and you answer with a message.

### Codex and muster's tools

A Codex session can use muster's tools (ask you a question and wait, read and work
your tasks, publish a page) through this machine's `muster-mirror`, as a Claude Code
session does. First turn the endpoint on ([features.md](features.md#agent-ask-tool),
step 1). Then add this to Codex's `config.toml` (`~/.codex/config.toml`, or under
`CODEX_HOME`), with `<path>` the secret's path
([Where the MCP secret is](features.md#where-the-mcp-secret-is)), and start Codex
again. `muster doctor` prints it with your address and path filled in, and checks it.

```toml
[mcp_servers.muster]
url = "http://127.0.0.1:47823/mcp"
http_headers = { "X-Muster-Client" = "codex" }
http_headers_helper = "printf '{\"Authorization\":\"Bearer %s\"}' \"$(cat '<path>')\""
tool_timeout_sec = 660
```

- **`http_headers`** is how muster knows the caller is Codex, and so reads which
  session is calling. Without it muster refuses the connection, and Codex reports that
  the server is unavailable.
- **`http_headers_helper`** reads the secret when Codex connects, so it is never in
  `config.toml` nor on a command line. It needs a POSIX shell.
- **`tool_timeout_sec`** lets a session wait up to ten minutes for your answer in one
  call. Without it Codex gives up on a call after 60 seconds; muster then answers
  "pending" at 50, and the session asks again.

Codex asks in the terminal before it runs these tools, by its own approval setting.
A question for you is no use if you must be at the terminal to let it be asked, so
allow at least these:

```toml
[mcp_servers.muster.tools]
attention_ask = { approval_mode = "approve" }
attention_wait = { approval_mode = "approve" }
track_task = { approval_mode = "approve" }
notify_owner = { approval_mode = "approve" }
```

A tool that acts for you (starting an agent, deciding a draft, writing to your other
sessions) waits for your tap on every machine, whatever Codex is set to
([what needs your tap](attention.md#what-needs-your-tap)).

A call works only from a Codex session shown in a mirrored window: one that
`codex exec` runs is refused, saying so. When a window has several conversations open
and its title does not say which it shows, its calls are refused until it does.

### opencode's token (`muster-mirror opencode-pair`)

muster-mirror reads a host's opencode v2 server (the background service every
opencode TUI on the host is a client of, `127.0.0.1:<port>`) through its HTTP
API, with a **pair token** of its own — never the server's password. It needs
**opencode 2 or later**: opencode 1 has no background service and writes no
registration file (upgrade a 1.x with `opencode upgrade --major`;
`opencode-pair` reads `opencode --version` and says which case it is).
opencode's plain installer, `curl -fsSL https://opencode.ai/install | bash`,
installs opencode **1**; `curl -fsSL https://opencode.ai/v2/install | bash`
installs 2 (into `~/.opencode/bin`). The registration file exists only once an
opencode 2 server has run on the host, so **run opencode once first** (the TUI,
or `opencode serve`). Then pair each host once:

```sh
muster-mirror opencode-pair
```

It reads the service's **registration file**, `$XDG_STATE_HOME/opencode/service-prod.json`
(else `~/.local/state/opencode/…`; `service.json` for the latest, dev, beta
and next channels; `-registration <file>` names another). That file is where
opencode keeps the server's url and password for its own clients. The pairing
step then:

1. refuses a url that is not a loopback address;
2. asks the server for a pairing code with the password (`POST /api/pair`);
3. redeems the code for a token (`GET /auth/connect/<code>`);
4. writes `{"url", "token"}` to `~/.muster/opencode-token` (mode 0600;
   `-token-file`, or `MUSTER_MIRROR_OPENCODE_TOKEN_FILE`).

It prints the file it read, the server, the token's fingerprint (the first 8
hex digits of its SHA-256) and its expiry, and the file it wrote. The password
is used for that one request and kept nowhere, and nothing prints the password,
the code or the token.

The daemon reads the same file (`-opencode-token-file`,
`MUSTER_MIRROR_OPENCODE_TOKEN_FILE`; default `~/.muster/opencode-token`). It
refuses a file others can read, a symlink, and a url that is not loopback. A
token lives 30 days. Within 10 days of its expiry, the daemon mints its
replacement with the token itself, writes it to the same file (0600, whole),
and only then uses it. It checks hourly and logs each renewal and each failure
by fingerprint. A failing renewal, a token within 3 days of expiry and an
expired token are also shown in the opencode window's rendered view and by
`-list -opencode`.

### opencode windows

A window whose pane runs the opencode TUI is listed as an **opencode window**.
The TUI is an `opencode` process on the pane's terminal (its stdin) with no
subcommand (`serve`, `run`, `pair`… are not the TUI). With a token, the host
also resolves the session the pane shows, **by the pane's title**. The TUI
names its pane `OC | <session title>` and cuts a long title with `…`. The host
matches that title against the server's root sessions: the whole title, or the
part before `…` as a prefix. It shows a session only when **exactly one** root
session matches. Two sessions with one title (opencode's default title, say)
match nothing, and that window gets no view rather than a guess. A TUI started
with `--standalone` or `--server` runs on another server and is never matched.

The window opens a **rendered view**: the session's prompts,
the agent's replies, and each tool call by its name and target (the command,
the file). Opening a tool's row shows its input and output, cut to the same
sizes as in a Claude Code view (2 KiB and 4 KiB) and with anything that looks
like a secret replaced on the host first. The model's reasoning is never shown.
The view opens with a row naming the session in plain words: "muster started
this opencode session" for a pane the launcher bound, or "Showing “<its
title>”" for a pane found by its title. Opening the row says how it was found:
by its launcher, by its title and checked with opencode (a pane muster also
sends to: [hand-opened panes](#hand-opened-opencode-panes)), or by its title
alone (a heuristic: a renamed session, or a TUI that switched sessions, moves
it). Text appears once
it is final (a reply streams in place upstream), and the view starts over when
something it drew changes. A subagent has a card like Claude Code's at the call that
started it, once opencode names its session there: what it does is read from that
session's status and messages. The busy marker comes from the server's event
stream (`session.status`). While that stream is down the status is unknown, and
unknown fails closed.

When the token needs the person — a renewal is failing, it is within 3 days
of expiry — the view's first row says so, in the same words `-list -opencode`
prints (and the window's note, below).

The composer of a window muster does not send to — a title match it could not
verify, or any opencode window on a host that did not opt in — is disabled and
says why. What the session **waits on** does reach muster (below).

**The header** shows the session's model and how much context it fills, as
a chip "`<model> · 47k/188k`" (the model without its provider prefix: a
`vendor/name` id shows `name`): the newest completed step's input + cache
read + cache write tokens (what the model was sent for that request, the same
count a Claude Code view shows beside its model, without a window: its transcript
names none), out of the model's context window from
opencode's `GET /api/model` (`limit.context`). Output and reasoning are not
counted: they are in the next request's input. opencode's own TUI adds them,
so its figure reads higher. A model the list does not name shows the count
alone; a session with no completed step shows nothing. A tap on the chip (or
its tooltip) shows the whole model id and the exact counts, "`<vendor>/<model>
— 46,809 of 187,500 tokens (25%)`", and how the number is made. The chip turns
amber at 70% of the window and red at 90%, only when the window is known; at a
phone's width its model name is cut short, never its numbers.

**A turn that failed** is a row in the view, as before. The host also reports
it with the window, as it does for Claude Code (`Window.TurnError`: the error's
name, its time, and how many turns in a row each failed within 10 s of their
prompt with no reply). So the send queue's circuit breaker holds after two
such failures instead of sending into the same wall ("Held — the last 2
messages each failed at once (api error); retries at …"). An error
opencode itself calls a used-up allowance, budget or quota is a usage limit, and holds
the queues of the host's opencode windows on the same provider and model until one of
them gets an answer, or until the wait the provider named is over. A passing "too many
requests" is not one: opencode retries that itself.

#### Sending to opencode

A message is sent to an opencode session through the opencode server's API,
never as keys, when all of these hold (each checked by muster and again by the
host):

- the host's muster-mirror runs with `-interactive` and `-opencode-send`
  (`MUSTER_MIRROR_OPENCODE_SEND`, off by default) and holds an opencode token;
- the pane was started with **`muster-mirror opencode`** (below), so the host
  knows its session, not by its title — or it is a [hand-opened
  pane](#hand-opened-opencode-panes) whose title match the host verified;
- the window still shows the session the message was **written for**: the
  one your Rendered view was showing when you typed it, carried with the
  message (and stored with it when you queue it). muster refuses it when the
  window's session has changed since — a queued message then fails, saying
  so, rather than landing in the new session — and the host refuses it again
  if the pane shows any other at the moment it posts ("this opencode pane
  shows another session now"). A message for a hand-opened pane that names no
  session (typed on a page from before this, or queued then) is refused too;
- the session is idle (a queued message waits until it is), with nothing it
  is waiting on;
- your sign-in is fresh, as for every send.

Send, Queue and the optimistic pending bubble work as for Claude Code
([sending](sending-and-step-up.md)), and so do attachments (each a line with a
signed link, as for Claude Code) and dictation. A message muster could not
confirm is **Not confirmed**, and its **Send again** posts the same opencode
message id, which opencode admits once.

**opencode's slash commands** (`/review`, `/init`, your own) work from the
message box. Typing `/` lists the commands opencode itself has for the
session's directory, never Claude Code's; one in a sub-directory
(`/git/commit`) is not listed but runs when typed. A message whose first word
is one of them runs that command, with the rest as its arguments, after the
same checks as any message. The session then shows the prompt the command
wrote, not the words you typed. 🔴 A command has no id opencode could recognise
a repeat by, so one that opencode did not confirm, or that failed part way, is
**Not confirmed** and muster never runs it again by itself: check the session
first, because **Send again** runs it a second time. While opencode's command
list cannot be read, a message starting with `/` is refused rather than handed
to the model as text (a path, `/etc/hosts …`, is still sent). A host whose
muster-mirror predates this shows no list and refuses the command.

**`muster-mirror opencode [flags] [<directory>]`** starts the opencode TUI
inside tmux on a session it names: a new one it creates first (so you can send
to it before typing anything), or `-s <session id>`. It records the pane and
its session for the host, then runs `opencode --session <id> …`. It refuses to
start when the TUI's version differs from the running opencode service (the
TUI would restart the service, which can sign other clients out), naming both
versions and the fix, `opencode service restart` — whether or not it can bind
the pane. A TUI whose version cannot be read starts all the same, with a
warning. Outside tmux, or with
`--standalone`, `--server` or `-c`, it starts opencode unbound and says why.

If the TUI then switches to another session, the window's note says so, and a
message still goes to the session the Rendered view shows (the one the pane
was started on).

#### Hand-opened opencode panes

opencode reports no endpoint or event naming the session a TUI shows, so a
pane `opencode` was started in by hand is bound by its title. The host sends to
it when **all** of these hold, and says why when one does not:

- the TUI runs on the host's own opencode server (no `--standalone`, no
  `--server`) and the server answers with its sessions;
- its event stream is open, so that list is current (every session event
  makes the host read it again) — else "the opencode server's event stream is
  not answering";
- exactly **one** session carries the pane's title — counting subagents'
  sessions as well as top-level ones — whether the title is whole or cut
  (`…`, then every title starting with what precedes it). Two top-level
  sessions sharing it are no match at all (no view). A subagent's session
  sharing it keeps the view but is not sent to — "a subagent's opencode
  session has the same title as this pane" — because the TUI can be showing
  that subagent's session;
- the TUI's own command line names no session, or names that one (`-s`) —
  else "started on one session (its -s) but its title names another".

At the moment of sending the host reads the title again, requires the session
muster named, and reads that session from opencode's API once more: it must
still be a top-level session whose title the pane shows. A session renamed,
deleted or replaced since is refused, and nothing is posted.


#### opencode's permission requests and questions

When the session a window shows — or a subagent's child session under it —
asks the person something, the host reads it from the opencode server's event
stream and the window becomes **waiting**, exactly as a Claude Code window with
a prompt does:

- a **permission request** (`permission.asked`: a tool call its rules say to
  ask about) is a *Session waiting* item, notified as "A session is waiting on
  you", "Waiting: <tool> · <window>" — the tool's name only on the lock
  screen, the command on the page;
- a **question** (the question tool's form, `form.created`) is a *Session
  question* item, notified as "<window> is asking" with its question and, for
  one question, its options — when muster can relay its answer; one it cannot
  keeps its card (which says to answer it in the terminal) and is notified as
  a plain waiting window.

Either notification waits 60 seconds and is sent only if the window still
waits then ([attention.md](attention.md#stalled--waiting-session-state)); the
item itself is on the page at once.

Answered, rejected or cancelled in the terminal (`permission.replied`,
`form.replied`, `form.cancelled`), the window stops waiting and the item and
its notification are withdrawn. An ask that was pending before the host's
event stream opened is read from the session's pending lists when its window
is first matched. If the stream drops, the asks last known stay up — no
notification is withdrawn — until the reconnect re-reads them; an interrupted
turn takes its permission request with it (opencode sends nothing else that
says so). A subagent's ask is shown on its root's window only when the
stream saw the subagent's session created; one started while the stream was
down is the terminal's.

**Answering from muster** follows the same gate as answering Claude Code's
questions: an `-interactive` host (with an opencode token) relays an answer
through opencode's API with its own token, never keys:

- a permission request: **Allow once** or **Reject**. muster never sends
  "always", which widens the session's rules past the one call;
- a question, from the **Attention item**: one of its options, when it is
  **one single-select question** of at most 4 options whose labels muster can
  show unchanged; any other form's item says to open the session;
- a question or a permission request, from the **session's Rendered view**:
  a card at the end of the conversation, as a Claude Code question gets. A
  question's card shows its whole form — every question, its options and
  their descriptions, checkboxes for a multi-select, and a box for an answer
  of your own — read from the host when the card is drawn; one Submit answers
  them all. The answer names each option by its place in that form, and the
  host maps it to the option's value for the session the ask came from.
  A permission request's card offers Allow once and Reject. A phone
  notification opens this view.

The answer needs a sign-in from the last few minutes. muster re-checks, at the
moment it sends, that the window still waits on exactly that ask and offers
that answer, and the host checks again against what opencode holds now. On a
read-only host (`-interactive` off), the ask still reaches the queue and
notifies; its card says the answer can't be relayed from there. A non-default
tenant's daemon follows its own `-interactive`: `-opencode-read-only` (set on
every `muster-mirror@<tenant>`) is about **renewing the token** only, and
decides nothing about answers.

A window has no view, and an unknown status, when the host has no token, the
server refuses the token (it expired, or the server's password was rotated),
the title matches no root session or several, or the TUI is on another server.
The window's terminal page says which, in one line ("opencode is not paired on this
host: run muster-mirror opencode-pair", "… ambiguous, so none is shown", …);
an open view that loses its session closes with the same line. The host sends
the line with the window (`Window.AgentNote`: at most 200 bytes, on at most 8
windows of a list). `muster-mirror -list -opencode` says it too, with the
detail:

- `token`: the token file, its fingerprint and expiry, or `none` and why;
  `token-health`: the token's line, when it has one (failing renewal, close to
  expiry, expired);
- `server`: `ok` and the server's version, `REFUSED the token`, or
  `unreachable`;
- per opencode window: its pane, TUI process, session (`-` for none), status
  and `source` (`title` when matched); its `pane-title`; the `match` ("matched
  by title", noting a prefix match); and `no-view` with the reason.

`-list -windows` prints an opencode window as
`opencode <pane> <state> <session id or -> <source>`.

🔴 **A token is not scoped and cannot be revoked on its own** (upstream at
`6ec5682`, docs/design/opencode.md). It reaches the whole opencode API. muster
only ever reads with it, except the renewal's `POST /api/pair` and — on a
`-interactive` host — the answer to a permission
request or question you gave in muster (`POST …/permission/<id>/reply`,
`POST …/form/<id>/reply`). To take muster's access away, rotate the opencode service
password. That revokes every token, muster's and every other paired client's.

### Hermes support was removed

muster no longer mirrors, views, sends to or answers the Hermes CLI. A pane
running Hermes is a plain terminal window: the Terminal view shows it, and
the host's message box types into it like any shell's (the guard above
refuses only what it lists).

An older `muster-mirror` may still be running on a host until its pin moves.
A newer muster takes its Hermes wire without an error: its hello's
`hermesSend` and `hermesAnswer` are ignored, a window it names
`runtime: "hermes"` is listed as a plain terminal window (no rendered view,
status, session key, pending approval or note), and its paste guard's
`hermes` refusal is shown as a plain refusal in the host's own words.

A newer `muster-mirror` has no Hermes flags or subcommands: one started with
a removed flag fails as with any unknown flag, and a leftover word
(`hermes-hook`, `hermes-allowlist`, a typo) fails with "unknown command or
argument". Remove them from a host's configuration before moving its pin.

Migration `0085` deleted the focus history Hermes windows left
(`hermes:<id>` keys) and narrowed the session-key CHECKs back to Claude Code
ids and `opencode:` keys ([schema.md](schema.md)).

## Answering Claude's questions

When Claude Code calls `AskUserQuestion`, the question shows in **both places
at once**: the terminal draws its own picker, and the window's Rendered view
draws the same questions as a form. Answer in either. Whichever is answered
first counts, and the other side shows what happened. Your phone is notified
only if the question is still open 60 seconds after Claude asked it
([attention.md](attention.md#stalled--waiting-session-state)), so a question
you answer at the terminal, or in muster, within a minute never buzzes it. This needs a Claude Code
hook on the host: `muster-mirror ask`. Add it to that machine's Claude Code
`settings.json`, with no flags:

```json
"PreToolUse": [
  {
    "matcher": "AskUserQuestion",
    "hooks": [
      {
        "type": "command",
        "command": "muster-mirror ask",
        "timeout": 10
      }
    ]
  }
]
```

The hook only tells muster about the question. It returns at once (it gives up
after 3 seconds), prints nothing, and never answers or holds the call, so the
terminal's picker appears as it would without it. It runs alongside any
`PermissionRequest` hook you already have, such as an approval router, and that
hook still runs for the call as it does today.

It needs no flags because it uses what the host's `muster-mirror` service runs
with. A Claude Code hook does not inherit that service's environment, so the
service runs `muster-mirror` with `MUSTER_MIRROR_WRITE_HOOK_CONFIG=1` (or
`-write-hook-config`). The daemon then writes its URL and token file path
(never the token) to `~/.muster/mirror-hook.json` (`MUSTER_MIRROR_HOOK_CONFIG`)
when it starts. Only a daemon started that way writes the file, so an ad-hoc or
development `muster-mirror` never repoints the hook. The hook reads the file
when it has no `-url` and no `MUSTER_MIRROR_URL`. It then uses the recorded
token file, or `~/.muster/mirror-token` when none is recorded.

The record also names the **tmux server** the daemon mirrors (its socket path,
worked out from `-tmux-socket` / `-tmux-socket-path` and `TMUX_TMPDIR`, so it
is right even when the daemon starts before tmux does). The hook uses the
record only for a session in that tmux server: it compares the socket path at
the start of the session's `$TMUX`. A session outside tmux, or in another tmux
server, keeps its question in the terminal. A record written by an older
`muster-mirror` names no socket and matches only the default tmux server.

With [a second muster server on this machine](multi-tenant-hosts.md),
each server's `muster-mirror@<tenant>` writes its own record to
`~/.muster/mirror-hook.d/<tenant>.json`, and the hook picks the one record whose
tmux server is the session's. If none matches, or two daemons mirror the same
tmux server, the question stays in the terminal. A per-tenant record must name
its token file: such a daemon given its token in `MUSTER_MIRROR_TOKEN` writes no
record, and the hook never uses `~/.muster/mirror-token` (tenant `default`'s)
for one. The tmux server decides where a question goes; it is not a security
boundary, since anything running as your user can read every tenant's files.

🔴 **The recorded token goes only to the recorded URL.** A hook given a URL by
`-url` or `MUSTER_MIRROR_URL` must also be given its own token (`-token-file`,
`MUSTER_MIRROR_TOKEN_FILE` or `MUSTER_MIRROR_TOKEN`); otherwise the question
shows in the terminal only. If the token file cannot be read, the hook writes
one line to stderr, which appears in Claude Code's debug log.

How it works:

- The window's Rendered view shows a card at the end of the conversation as
  soon as the hook registers the question (the view's connection is told; it
  does not wait for a poll), and scrolls it into view. It is part of the
  conversation, not a box over it: scroll up to read what led to the question.
  It has one section per question: the question's header, its
  options with their descriptions (radio buttons, or checkboxes for a
  multi-select question), and an **Other** box for your own answer, with
  the [microphone](dictation.md) when dictation is on. Choose **Other** and
  leave its box blank to skip a question: the agent is told "Skipped (no
  answer)". One
  **Submit** sends every answer. The question is also one item in the
  attention queue.
- **Answering in muster types your answer into the terminal's picker.** The
  host's `muster-mirror` sends the picker the keys a person would press (digits
  for options, the arrow keys, your own words, Enter). Before every key it
  reads the pane twice, a quarter of a second apart, and needs the picker in
  exactly the state the last key should have produced both times — Claude
  Code redraws a key in 4–72 ms (measured), so a key someone typed but the
  screen has not drawn yet shows up in the second look. Right before each key
  it also reads when the terminal last had input from a tmux client that can
  type (muster's own read-only viewer does not count); if a key from that
  moment might not be drawn yet, it waits until it would be and looks again.
  tmux's only such clock also moves for focus events and the mouse, so
  switching to the terminal to watch does not stop it; a key that changes
  the picker does. Only one answer is typed into a pane at a time (another
  one is refused: *another answer is being typed*). The keys go in with tmux
  `paste-buffer`, which works while muster's read-only viewer is attached:
  with `-S` on tmux 3.7 or later (3.7 made a plain paste sanitize control
  keys, and added `-S` to turn that off), and without it on an older tmux,
  whose paste never sanitized. The host log says once which one it uses.
  Which one is decided by the running tmux server: it rejects `-S` only
  if it is older than 3.7, and muster confirms that from the server's
  reported version (a server that rejects `-S` yet reports 3.7 or later is
  refused). Tested against real tmux 3.2a, 3.3a, 3.4 and 3.7c. A multi-select answer
  is its options joined by `, `, in the question's order.
- **The card follows what Claude Code recorded.** muster reads the call's result
  from the conversation's transcript: answered with the answers you typed in
  muster, the card says *Answered here*; with other answers, *Answered in the
  terminal*, with those answers; dismissed (Esc), *Dismissed in the terminal*.
- 🔴 **Never half an answer.** If someone has started answering in the terminal,
  or the picker is gone or changes while muster types, muster stops before the
  next key and nothing is submitted. The card says which: *someone else has
  started answering it in the terminal* (finish it there), or *muster lost
  track of the terminal's picker part-way through typing your answer*. An
  answer that arrives after the terminal's is refused, and nothing is typed.
- **Trying again continues muster's own partial answer.** When muster stopped
  part way (a key whose screen never came), it records how many keys of your
  answer it typed, and the card shows that answer with **Try again** — which
  resends exactly it (nothing on the card can be changed: the picker holds part
  of it). Trying again continues from the first key not yet taken, but only
  when the picker shows exactly what muster's own keys left; anything else is
  someone else's and is refused as above. Which answer an earlier question was
  given is not on the screen, so before the final submit muster checks the
  review screen lists exactly your answers — an earlier answer changed in the
  terminal is caught there, said as someone answering in the terminal, and
  nothing is submitted. A muster restart, or a typing whose outcome the host
  never reported, records nothing to continue.
- **Try again after any recoverable failure.** A card offers **Try again**
  for every reason the [table below](#which-failures-a-card-recovers-from)
  marks *retry*. Before its first key the host re-reads the picker: exactly
  as muster's own keys left it, it continues (above); untouched, it types; on
  the first question with only its cursor moved — or, on a multi-select
  question, options ticked — it first puts the picker back to the first option
  (Up a row at a time to the first option, then each ticked option's digit
  there — never a digit on the "Type something" row, where it would be typed
  as text — every key checked like any other), then types the answer again. A picker on a later question, or
  with an answer of one's own typed in, is not reset: it is refused as
  someone answering in the terminal, and nothing is typed. (Up's effect is
  the fake picker's model of Claude Code; `make test-liveclaude` does not
  measure the reset yet.) A host whose `muster-mirror` predates it ignores the
  reset and refuses a moved picker as before.
- **Send as a message.** When typing again cannot work — the picker is gone
  (*no-picker*), or muster cannot read it (*unreadable*, *unrecognised*) — the
  card offers **Send as a message** instead. It dismisses the picker with the
  same single Escape as **Cancel question** (unless the failure said it is not
  on screen; a host that answers "no picker" counts as dismissed), then queues
  the answer muster was typing as an ordinary message through the
  [send queue](#read-only-interactive-and-sending), one line per question:
  `Answer to “<header, or the question's first words>”: <your answer>`. The
  page never names the text — the server sends the answer the card was typing.
  It passes the queue's gates, recent sign-in included (403 and the step-up
  dialog when it is stale). The card is claimed before anything is done, so
  a second **Send as a message** while one is under way is refused with the
  card, and one answer is never queued twice. A host that finds no picker to
  dismiss (the screen is not a picker at all) counts as dismissed: nothing
  there can take the message's keys. If a picker is there but cannot be
  dismissed (one muster cannot read), nothing is sent — a message typed into
  an open picker would be keys into it — and the card says so and stops
  offering it: press Esc in the terminal, then send the answer from the
  composer.
- **Options with previews.** When a question's options carry a `preview`,
  Claude Code draws them in a column with the highlighted option's preview
  boxed beside them, and no row for your own answer (measured, 2.1.289). The
  card shows each option's preview under it and no **Other** for that
  question; muster moves the picker's cursor to your option and takes it. A
  note added to such a question in the terminal (`n`) is part of the answer:
  muster then types nothing, as for anyone answering there.
- **Cancel question.** A question the terminal still shows has **Cancel
  question** on its card. It opens a dialog naming the window (*Send Esc to
  <window>? The question is dismissed.*); only **Send Esc** sends anything —
  ONE Escape to that pane, which dismisses the whole ask (measured, Claude Code
  2.1.289: on any question or the review screen, part answered or not; the CLI
  records it declined). Before the key the host reads the pane once and needs
  a picker on it — without one, an Escape would interrupt Claude itself, so
  nothing is sent. It does not check that the picker is this card's ask (a
  picker taller than the terminal cannot be read; one picker shows at a time).
  The card says *Esc sent*, or, if the picker was still showing afterwards,
  that the terminal still shows the question — muster never sends a second
  Escape. When Claude Code records the ask declined, the card shows it
  dismissed. Same gates as an answer — your own host, `-interactive`, a
  same-origin request, one key at a time per pane — but no recent sign-in is
  asked: the dialog is the confirmation. A host whose `muster-mirror` predates
  it does not offer it, and muster never sends it one. (An opencode ask's
  card has no Cancel: it is answered through opencode's API, not by keys.)
- **One answer at a time.** Once you submit, closing the page does not stop
  it: muster waits for the host to report how it went. No second answer for
  the question starts until it has (or until 90 seconds have passed, when the
  host never reports).
- **A newer question replaces an older one.** Claude Code shows one picker at a
  time, so when the same session asks again, the older card says it was
  replaced and can no longer be answered.
- **A session that ends takes its questions with it.** When Claude exits or its
  window closes before the question is answered, the card says so once the
  host has been connected for 30 seconds without listing the session, and the
  question leaves the attention queue. Time the host is disconnected does not
  count. If the listing only missed the session for a while (Claude Code
  restarting in the pane, a window moved) and it is listed waiting on the same
  question again, the same card is reopened and can be answered
  ([below](#a-question-survives-a-muster-restart-and-a-host-reconnect)); if the
  transcript shows it answered (the session came back), the card changes to
  that answer.
- **No time limit while the session runs.** A question stays open for as long
  as its host lists the session asking it. Only a question whose session has
  not been listed for 6 hours (a host that went away for good) expires on its
  own.
- **At most 4 sessions of a host are watched for an answer at once, in turn.**
  muster learns that a question was answered or dismissed in the terminal by
  reading the session's transcript through the host. That read takes one of
  the host's 8 view slots, so muster reads at most 4 sessions' transcripts on
  one host at a time. The other 4 stay free for your views (at least 2
  while muster is also reading [waiting windows after a
  restart](#a-question-survives-a-muster-restart-and-a-host-reconnect)). When
  more than 4 sessions on a host have open questions, the rest queue and the
  sessions take turns of 30 seconds, so every one is read in turn: a session
  queued behind *p* others is read within ⌈(*p*+1)/4⌉ turns (with 9 sessions
  asking, about a minute at most). While a session waits its turn, an answer
  typed in the terminal (or one typed from its card, which then says
  *typing*) is shown once its turn comes. Everything else goes on as before:
  the question does not age out, and a session that ends still takes its
  questions with it. An answer is found as long as it is still within what a
  newly opened view loads when the turn comes (the transcript's newest 300
  entries, from its last 4 MiB). If the session wrote more than that in the
  meantime, the card stays open until the session asks a newer question,
  ends, or you dismiss it.
- **Which Claude Code pickers it reads.** The picker as Claude Code 2.1.289
  and 2.1.353 draw it — they differ in every line (2.1.353 indents
  everything, heads it "Ask · …" or with a tab bar, lists the review by each
  question's header, and drops the "Chat about this" row) and in one key: a
  single multi-select question on 2.1.353 is submitted from its Submit row,
  with no review screen. The host tells them apart from the screen and types
  the keys for the one it sees (`internal/askdrive`, its package doc names
  every measured behaviour). 2.1.353 offers no previews, so the preview
  reading below is 2.1.289's. On 2.1.353, dismissing a question puts any
  text typed into its own-words row back in the terminal's prompt, unsent;
  the card's dismissal note says so, and muster does not clear it.
- **When Claude Code changes its picker.** If the host cannot read the picker
  — including one showing this question with its rows drawn in a layout muster
  does not know, which is never blamed on someone in the terminal —
  the card says *couldn't recognise the terminal picker (Claude Code may have
  changed); answer in the terminal*, the host logs it, and muster counts it in
  `muster_mirror_ask_typing_total{result="unrecognised"}` (all outcomes are
  counted there). Run `make test-liveclaude` on every Claude Code upgrade: it
  answers a real Claude Code's pickers in a scratch tmux server, checks the
  CLI recorded those answers, and re-measures the redraw lag.
- **When muster cannot read the question.** Long questions (drawn boxed) and
  long answers (wrapped over several rows) are read back as one text. If the
  picker is untouched but its question still does not read as the one muster
  was sent, or the picker is taller than the terminal so its question is off
  screen, the card says *couldn't read this question off the terminal's
  screen* — not that someone is answering it — and it is counted as
  `result="unreadable"`. Nothing is typed; if the picker went off screen part
  way through typing, nothing is submitted and the card says it may be partly
  filled in. A taller terminal (or answering there) gets past it.
- Answering has the same rules as sending: you must own the host, the host must
  be `-interactive`, and your sign-in must be recent. A read-only host's card
  shows the questions without a form.
- Afterwards the conversation also shows the call read-only, with the answers it
  was given, wherever they were given.

### Answer attempts

Every **Submit** and **Dismiss** of a question card is recorded, one row each
(`ask_attempts`, migration 0113; `internal/askattempt`), for Claude Code and
opencode, from every door that answers one:

| door | what it is |
|---|---|
| `card` | the card in a session's rendered view, in a browser: an answer, **Cancel question**, **Send as a message**, an opencode card |
| `phone` | the same card in the Android app's shell (the page's `window.musterApp` bridge marks it) |
| `attention` | the Attention list's own answer buttons for an opencode ask (a Claude question there links to its card) |

The phone's signed actions (`/api/device/actions/attention/asks/…`) answer
`attention_ask` questions, not question cards; those are in the
[ask log](asks.md), not here.

A row holds when, the owner (row-level security: nobody else's rows are
visible, on the page or anywhere), the host, session and window, the runtime,
the door, the card's id (the call's `tool_use` id, or opencode's prompt id),
the action (`submit`, `dismiss`) and method (`typed`, `relayed`, `escape`,
`message`), the question's **shape** — how many questions, each one's option
count and whether it is multi-select, and whether an answer of one's own was
used — the outcome (`ok`, `refused` before anything reached the host,
`failed` after, `noop`) and its reason code, the keys that reached the
picker, how long it took, and which attempt on the card it was (a retry is
attempt 2).

🔴 **It never holds the question's or the answer's text.** The one exception
is a failure's **snapshot**: the terminal pane as the host read it when the
answer stopped. A pane can show the question and what was typed into the
picker, so it is redacted with muster's secret redactor (`redact.Secrets`)
and capped — redacted on the host first, then its tail from a line start,
under a "the top of the pane was cut" line, 16 KiB on the wire; redacted
again and its last 8000 characters stored — and kept
only as long as the row. A `muster-mirror` that predates it sends none. An
opencode relay has no pane to send.

A row is written after the door has answered (the response never waits for
it), at most 64 writes at once; a row past that, or a write that fails, is a
log line. Rows are deleted after **30 days** (the attention sweep prunes them
hourly).
Nothing alerts on them.

#### The Answers page

`/answers` (linked from `/usage`) shows the success rate — of answers, not
dismissals, nor the same answer submitted twice — overall, by runtime and by
question shape, over the last 24 hours and 7 days; every failure or refusal
grouped by its reason, with counts; and each failure expandable to its
snapshot and to its card's timeline (`/answers?card=<id>`: every attempt on
that card, oldest first). A failed card links to its own timeline (*What
happened*).

#### Which failures a card recovers from

The reasons are one enumerated set (`askattempt.Reasons`); the store refuses
any other, and a test pins the set every door can produce to it.

| reason | outcome | what happened | the card offers |
|---|---|---|---|
| `typed` | ok | typed into the picker | — |
| `relayed` | ok | answered through opencode's API | — |
| `dismissed` | ok | Esc sent | — |
| `queued` | ok | sent as a message | — |
| `duplicate` | noop | the same answers again | — |
| `too-large` | refused | the form was too large | — |
| `not-found` | refused | no such card for the window (muster restarted; another owner's) | — |
| `read-only` | refused | the host is not `-interactive` | — |
| `step-up` | refused | the sign-in was stale | Try again (after the step-up) |
| `invalid` | refused | not answers the question takes | — |
| `closed` | refused | the question was no longer open | — |
| `in-progress` | refused | another answer was being typed into it | Try again |
| `unsupported` | refused | the host's `muster-mirror` cannot | — |
| `not-waiting` | refused | opencode no longer waits on that ask | — |
| `unanswerable` | refused | the card cannot be answered here (offline host, no relay) | — |
| `not-offered` | refused | Send as a message was not offered for the card | — |
| `queue-refused` | refused | the send queue refused the message | — |
| `dismiss-failed` | failed | the picker could not be dismissed, so no message was sent | — |
| `not-sent` | failed | the answer never reached the host | Try again |
| `no-picker` | failed | the picker was not on screen | Send as a message |
| `unreadable` | failed | the question could not be read off the screen | Send as a message |
| `touched` | failed | someone was answering in the terminal | — (finish it there) |
| `lost` | failed | the picker changed part-way through typing | Try again |
| `unrecognised` | failed | the picker's layout was not recognised | Send as a message |
| `busy` | failed | another answer was being typed into the terminal | Try again |
| `timeout` | failed | the host did not report back in time | Try again (after 90 s) |
| `error` | failed | anything else | Try again |
| `gone` | failed | opencode moved on from the ask | — |
| `unreachable` | failed | the host could not reach opencode | Try again |
| `answer-unknown` | failed | opencode did not say whether it took the answer | — |
| `answer-refused` | failed | opencode refused the answer | — |

The typing reasons are also `muster_mirror_ask_typing_total`'s `result`
labels.

### A question survives a muster restart and a host reconnect

muster keeps questions in memory, and the hook registers each one once, when
Claude asks it. The **transcript** is what says a question is still open:
Claude Code writes the call to it when its picker opens, and writes its result
only when it is answered or dismissed (measured, Claude Code 2.1.289). So for
every window whose Claude Code session the host reports **waiting**, muster
reads the transcript's tail through the host — the same stream the rendered
view reads — and, when the newest unanswered call is an `AskUserQuestion`,
registers it:

- when a host connects — after a muster restart, such as a deploy, or after
  the host's own network gap;
- when a window starts waiting (including one that disappeared from its
  host's listing and came back).

Each waiting window is read once while it waits; it is not read while its
session already has an open question, nor when the host says the session waits
on another tool. These reads use the same host slots as rendered views (8 per
host), so muster runs at most **2 of one host's reads at a time** and queues
the rest. With the at most 4 [question
watches](#answering-claudes-questions), muster's own reads take at most 6 of a
host's 8 slots, so at least 2 stay free for views while a host with many
waiting windows connects, and 4 once those reads are done. A read counts only when it is complete. If a read fails, is
refused because the host's slots are full, or is cut short, muster tries again
after 2 s, then 4, 8, 16 and 30 s, up to 6 reads in all. The retries stop when
the window stops waiting or its host goes. A read that was still running when
its window stopped waiting does not count, and nothing is registered from it.

A read never replaces a newer question. If the window's session has another
open question by the time the read finishes, the read registers nothing. That
question was registered while the read ran, from the picker on screen now.

muster registers what it reads under the same key the hook used (owner, host,
Claude session, `tool_use` id), so it is the same card, answered the same way:
never a second card, never reopened once Claude Code recorded it answered,
dismissed or replaced. A question that expired because its session looked
gone is reopened. A call whose result is already in the transcript is never
registered, and a question past muster's size limits stays in the terminal
only. Nothing changes on the host: this works with every `muster-mirror` that
reports its windows' status.

A question read back this way is **not notified again**. With session state on
its push belongs to the window's stop, recorded in the database: one pushed
before the restart is not pushed again, and one that was never pushed (its 60
seconds had not passed) is pushed once they have, if it is still open
([attention.md](attention.md#stalled--waiting-session-state)). Before
the follow-up to #463 a restart re-sent every question it read back.

When muster has no card for an open call, the conversation still shows it,
with *Muster isn't tracking this question, so it can't answer it from here —
answer it in the terminal.* That line appears only when muster has no card for
the call; while it has one, the card takes its place and says itself why it
cannot be answered here, if it cannot (a read-only, offline or older host).

## Scrolling history

The Terminal view's own tmux client draws only the visible screen, so the
browser holds no history. On a host that can, **a vertical drag on the terminal
scrolls the pane's tmux history** (on a desktop, so does the mouse wheel). A
sideways drag still pans a far side wider than the page.

The host does it with tmux **copy-mode** on the window's active pane. It runs
`copy-mode -e` if the pane is not already in copy-mode, then
`send-keys -X -N <n> scroll-up` or `scroll-down`. The scrolled view arrives on
the page like any other output.

- **The pane leaves the host's copy-mode on its own.** `-e` exits when you
  scroll back to the bottom. If nobody scrolls that pane for 30 seconds, the
  host sends `-X cancel`. A disconnect cancels at once. A message sent from the
  composer cancels it first, so the message and its answer are on screen.
  - The 30 seconds count from the last *scroll*. Keys typed at the host do not
    reset them, so a selection someone starts at the host in that copy-mode is
    cut off when they run out. A message sent from a composer (the Terminal
    view's or the rendered view's) also ends the host's copy-mode, at once, so
    it cuts off such a selection too.
  - tmux modes stack. If someone opens a menu (choose-tree, say) over the
    host's copy-mode, the cancel cannot reach it. The host tries again every
    30 seconds, also after a disconnect, and cancels it once the menu closes.
  - Copy-mode the operator entered themselves (prefix-`[`) is scrolled but
    never cancelled, not even by a message. One case slips through: if the
    operator leaves the host's copy-mode by hand and enters their own before the
    host's 30 seconds are up, the host cancels theirs.
- **No step-up is asked for.** While a pane is in copy-mode, tmux sends input to
  copy-mode, not to the program. Scrolling sends nothing but copy-mode's own
  commands, so nothing reaches the program. The route still requires a signed-in
  session, a same-origin request and an `-interactive` host that advertised it.
  Each request moves at most 200 lines, and each user gets 240 requests a second.
  A page waits for each answer, and the host's own work is ~6–7 ms a scroll
  (measured on real tmux), so a page cannot send more than about 150 a second.
- **A scroll that does not land is sent again.** On a failure that names no
  reason (a timeout, a 429, a broken link), the page puts the lines back and
  retries: on the next frame, then after 100, 200 and 400 ms. After five
  failures in a row it drops what is pending and says *Scrolling is not reaching
  the host*.
- **A refusal with a reason keeps the gesture.** The page drops what is pending,
  shows a note, and clears it once a scroll lands:
  - *Host reconnecting* when the host is not connected right now;
  - *The pane is in another mode (e.g. a tmux menu)* when something other than
    copy-mode is on top of the pane;
  - *This window is no longer on the host*, or *The host refused the scroll*.

  Only a host that cannot scroll at all (read-only, or an older `muster-mirror`)
  turns the gesture off. **Reconnect** turns it back on.
- ⚠ **Copy-mode is the pane's, not the viewer's.** Everyone attached to that pane
  sees it scrolled. Someone typing at the pane during copy-mode types into
  copy-mode (its key table), not into the program, until it exits.

A read-only host, or a `muster-mirror` that predates scrolling, advertises
nothing. Its page wires no gesture, and touch pans the terminal as before.

An agent pod's Terminal view has no drag-to-scroll in this release. Only
mirrored windows do.

## Resuming an ended session (`-resume-spawn`)

A host started with `-interactive` **and** `-resume-spawn`
(`MUSTER_MIRROR_RESUME_SPAWN`) lets muster resume an ended session, of Claude Code,
Codex or opencode, when mail from a plugin with the `threads` capability arrives for it ([plugins](plugins.md#resuming-an-ended-session)).
It is off by default, because it starts a process on the host.

muster's request names the session id, which program it is, and nothing else. For
Claude Code the host finds the
transcript in its own config directory's `projects/` (muster-mirror's
`$CLAUDE_CONFIG_DIR`, else `~/.claude`: an ended session has no process to say
where it wrote, so if your profile sets `CLAUDE_CONFIG_DIR`, put the same line
in `~/.config/muster-mirror/env` or the resume is refused), takes the working
directory the transcript records, and refuses unless that directory still
exists and no Claude Code process or pane on the host runs the session (a
process is checked under its own config directory too). Then it starts a detached
window in the tmux session `muster-resume` (`-resume-session`), running
`claude --resume <id>` (`-resume-claude`). The window is mirrored like any
other. A host resumes one session at most once per 10 minutes, and at most 6
sessions an hour.

| | Codex | opencode |
|---|---|---|
| **needs** | `codex` on the tmux server's `PATH`, and Linux | what [starting it](#starting-agents-for-the-chief--agent-spawn) needs |
| **is found in** | muster-mirror's `$CODEX_HOME`, else `~/.codex` (an archived session is not found) | the opencode server |
| **is refused while** | a Codex process of yours has it open, in tmux or not | a window shows it |
| **runs** | `codex -c check_for_update_on_startup=false resume <id>` | `muster-mirror opencode -s <id>`, so muster can [send to it](#sending-to-opencode) |

In a directory you never told Codex to trust, the window stops at Codex's question, and
the mail goes to your chief. So does a worktree muster started an agent in, when what
is checked out there has [Codex settings of its own](#a-repository-with-its-own-codex-settings). An older muster-mirror resumes Claude Code sessions only,
and is not asked for others.

The window gets **your login environment, not muster-mirror's.** tmux gives a
new window the PATH of the client that asked for it, and muster-mirror usually
runs as a service whose PATH holds little more than tmux — a session started
with that PATH finds no shell tools and its hooks fail. So the window is
started with no PATH of muster-mirror's, which leaves it the tmux server's own,
and `claude` runs under tmux's `default-shell` as a login shell (`<shell> -l -c
'exec "$@"' claude claude --resume <id>`), which reads your profile — what
builds the PATH when this resume is what started the tmux server. The shell
interprets nothing but that constant `exec "$@"`; the binary, `--resume` and the
id reach it as separate arguments. A `default-shell` that is not `sh`, `bash`,
`zsh`, `dash`, `ksh` or `mksh` is passed over for `/bin/sh`, as is any shell when no tmux server is running
yet.

## Starting agents for the chief (`-agent-spawn`)

A host started with `-interactive` **and** `-agent-spawn`
(`MUSTER_MIRROR_AGENT_SPAWN`), on its **default** tmux server, lets your chief
start a Claude Code agent there, or a Codex one when `codex` is on its tmux server's
`PATH` and the host is Linux (or an opencode one, when the host also has
`-opencode-send`, an opencode token, `opencode` on its tmux server's `PATH` and
an absolute path to its muster-mirror binary, [above](#sending-to-opencode)) — or, on a tenant's mirror that also opts in
with `-agent-spawn-tenant-server`, into that tenant's tmux server (below) ([design](design/chief-dispatch.md), section 3).
It is off by default, because it starts a process on the host. Your chief
starts nothing until you also list repositories; an [officer](officers-builtin.md#officers-in-the-compose-stack-host-sessions)
with no repository starts in a private scratch directory with `-agent-spawn` alone:

| flag | env | default | |
|---|---|---|---|
| `-agent-spawn` | `MUSTER_MIRROR_AGENT_SPAWN` | off | turn it on (needs `-interactive`, and the default tmux server: a tenant's mirror refuses unless it also sets `-agent-spawn-tenant-server`) |
| `-agent-spawn-tenant-server` | `MUSTER_MIRROR_AGENT_SPAWN_TENANT_SERVER` | empty | a tenant's mirror only: opt in to spawning on its tmux server. The value must name **the same server** as the mirror's own `-tmux-socket` (a socket name) or `-tmux-socket-path` (an absolute path); see [tenants](#starting-agents-on-a-tenants-tmux-server) |
| `-agent-spawn-repos` | `MUSTER_MIRROR_AGENT_SPAWN_REPOS` | **empty: none** | the `<owner>/<repo>` this host spawns in, or `<owner>/*` for every repository of that owner (case-insensitive; the owner must match exactly, never as a prefix). With a wildcard, which repositories have a clone under `-agent-spawn-roots` (and are connected in muster) is the bound within that owner. Empty means your chief spawns nothing (an officer with no repository still starts, in a scratch directory) |
| `-agent-spawn-roots` | `MUSTER_MIRROR_AGENT_SPAWN_ROOTS` | `~/src` | colon-separated directories whose direct children are your clones |
| `-agent-spawn-dir` | `MUSTER_MIRROR_AGENT_SPAWN_DIR` | `$XDG_DATA_HOME/muster-mirror/agents` | where worktrees go |
| `-agent-spawn-rate` | `MUSTER_MIRROR_AGENT_SPAWN_RATE` | `3/10m,10/24h` | this host's own rate limit on the chief's spawns, counted from the audit log. Officer spawns do not count against it |
| `-agent-spawn-officer-rate` | `MUSTER_MIRROR_AGENT_SPAWN_OFFICER_RATE` | `20/10m,400/24h` | this host's own ceiling on every officer spawn together ([below](#officer-spawns-have-their-own-ceiling)) |
| `-claude-path` | `MUSTER_MIRROR_CLAUDE_PATH` | (the tmux server's PATH) | the absolute path of the `claude` a spawn runs, when the tmux server's PATH does not reach it |
| `-agent-spawn-log` | `MUSTER_MIRROR_AGENT_SPAWN_LOG` | `$XDG_STATE_HOME/muster-mirror/agent-spawn.jsonl` | the append-only audit log |
| `-agent-spawn-skip-permissions` | `MUSTER_MIRROR_AGENT_SPAWN_SKIP_PERMISSIONS` | **off** | opt-in: start each spawned agent **without permission prompts** ([below](#permission-prompts-in-a-spawned-agent)). Unset, each starts in its normal permission mode; set it (env `1` or `true`) to skip them, for Claude Code and opencode; a value that is not a bool stops the daemon |
| `-agent-spawn-codex-no-sandbox` | `MUSTER_MIRROR_AGENT_SPAWN_CODEX_NO_SANDBOX` | **off** | opt-in: start each spawned Codex with no approvals **and no sandbox** ([below](#permission-prompts-in-a-spawned-agent)). Unset, it has the approvals and sandbox of your own `config.toml`, or Codex's defaults |

**What the host decides, whatever muster sends.** muster names a runtime, a
repository, a base branch, the prompt and a display name. The host:

- writes the request to its audit log (JSON lines, `0600`) **before anything
  else**, prompt included, and refuses the spawn if it cannot; a second line
  records the result. Every field is capped before it is written, so no line
  passes 64 KiB, and a log over 64 MB refuses every spawn until you rotate it.
  `muster-mirror agent-spawn-log [-n N]` prints the last lines. A copy of each
  request goes to the mirror's own log;
- offers nothing when there is no `git` on its `PATH` at startup (it resolves
  `git` once, to an absolute path);
- refuses a repository not on `-agent-spawn-repos` before any git command, and
  needs exactly one clone of it directly under a root (matched by its configured
  `origin` URL). A worktree of that clone counts as the clone, and the new
  worktree is cut from the clone itself. Only a root's **direct children** are
  read: a clone nested deeper is found only through a worktree of it that is a
  direct child of a root (it resolves to its main working tree, which must
  itself be under a root), so a clone two levels under a root with no such
  worktree is not found at all. To make it one the host finds, add its parent
  directory to `-agent-spawn-roots`. A host whose complete list has no clone
  of a repository has its start refused by muster before anything is held. A
  listing that runs out of time (the host gives it 15 seconds) is never sent
  as a partial list: the host answers `clones_incomplete`, which muster reads
  as a list it cannot read right now (retry), and a spawn whose own listing
  runs out of time is refused `unavailable`, not `no_repo`;
- with **several** clones of it under the roots, cuts from the one muster names
  — and only when that is one of the clones it finds itself. Before a start,
  muster asks the host (`agent-clones`) for its clones of the repository; the
  host answers with its own list, each marked live when one of its listed
  windows (not a muster-started agent's) works in it, by the same rule as the
  repo chip (a worktree resolves to its main working tree through its
  `commondir`). muster picks the only live one, or asks you on the card, and
  sends the path back as a hint. The host re-enumerates and refuses a hint that
  is not one of its clones (`bad_clone`, written to the audit log with the
  request), and refuses several clones with no hint (`no_repo`), as before. A
  mirror older than this sends no list and is sent no hint;
- counts its rate limits from the audit log (an `admit` line, written before the
  next request is checked), so a restart does not reset them and concurrent
  requests cannot pass them: the chief's spawns against `-agent-spawn-rate`, and
  officer spawns against `-agent-spawn-officer-rate` ([below](#officer-spawns-have-their-own-ceiling));
- starts an officer with no repository in a private scratch directory,
  `<agent-spawn-dir>/scratch/<dispatch>`, made `0700` by the spawn, with the
  same trust-entry checks, and removes it (and its trust entry) once its window
  is gone. Only an officer's prompt, the chief's, or an admin's update
  agent's ([upgrading.md](upgrading.md#updating-from-muster)) starts there;
- starts a tmux server, when it must (no server runs yet), in a systemd scope
  of its own (`systemd-run --user --scope`) when it runs as a systemd user
  service with a working user manager, so a restart of `muster-mirror.service`
  (every re-run of install.sh) never ends the windows in it;
- writes the trust entry in Claude Code's state file under Claude Code's own
  lock (`<file>.lock`), keeping the file's mode and never through a symlink; if
  the lock is not had within 5 seconds the window shows the trust dialog;
- refuses a prompt that does not begin with muster's fixed preface (Claude Code
  reads a first word that names one of its subcommands as that subcommand, even
  after `--`);
- fetches `origin/<base>` and cuts a **new worktree** at
  `<agent-spawn-dir>/<owner>__<repo>/<dispatch>` on the branch
  `muster/<dispatch>-<slug>` (on a tenant's server, under its namespace:
  [tenants](#starting-agents-on-a-tenants-tmux-server)). Your own checkout is never touched; a dirty clone
  is fine. Submodules are initialised under a time budget, as a warning if they
  do not finish;
- writes Claude Code's folder-trust entry for that worktree and nothing else
  (`projects[<worktree>].hasTrustDialogAccepted` in `$CLAUDE_CONFIG_DIR/.claude.json`
  when muster-mirror's environment sets `CLAUDE_CONFIG_DIR`, else
  `~/.claude.json`: give muster-mirror's env file your `CLAUDE_CONFIG_DIR` if you
  set one, or the window stops at the trust dialog). **Nothing is written for Codex**:
  the worktree is trusted for that one run, on its command line;
- writes the prompt to a `0600` file under `$XDG_RUNTIME_DIR/muster-mirror/prompts/`
  (no `XDG_RUNTIME_DIR`: nothing spawns), which a constant wrapper reads and
  deletes, and opens a window `cc-<dispatch>-<slug>` in the session `agents`
  running `claude --session-id <uuid> -- <prompt>` under your login shell
  (with `-agent-spawn-skip-permissions`, `claude --session-id <uuid>
  --permission-mode bypassPermissions -- <prompt>`). An opencode window runs
  `muster-mirror opencode --opencode-bin <opencode> -s <session>` (with
  `--auto` when the setting is on). A Codex window, `cx-<dispatch>-<slug>`, gets the
  prompt the same way and runs with your own Codex settings, not the repository's, and with this mirror's muster
  tools when `-mcp-listen` is on. Those that ask you something or say what it is doing
  run without a question at its terminal; any other tool follows your Codex settings.
  A prompt that looks like it holds a password or a key is refused, as every message to
  Codex is. The window carries
  the tmux window option
  `@muster-dispatch <dispatch>`; a global or `agents`-session value of it blocks
  spawning;
- gives up 120 seconds after it received the request, and never opens a window
  past that.

A paste muster makes for the chief's forward names its dispatch, and the host
types it only into the window whose own `@muster-dispatch` matches, at most 12
times an hour per window. An hourly sweep removes a spawned worktree whose window
is gone **only** when it is clean and its branch has no commit the remote lacks;
anything else stays, logged.

**How a spawned agent says it finished.** A Claude Code agent calls
`agent_report_done` on the mirror MCP. An opencode agent may have no entry for that
server, so the host reads its reply, whether or not it also called the tool: for each idle window carrying `@muster-dispatch` and
running a launcher-bound opencode session, it reads that session's final reply
from the opencode server (once per change of the session) and sends its last
three lines on an `outcomes` message. For a Codex window it takes them from the session
file. muster records **done** only when the
reply's last line is `MUSTER-DONE: <summary>`, and **waiting** otherwise; a
later turn in the window puts the card back to Working. One that called
`agent_report_done` is done until its next turn, whatever its last line. An older host sends no
`outcomes` message, so its opencode dispatches stay Working until their window
closes. Details: [design](design/chief-dispatch.md), section 3.7.

### Officer spawns have their own ceiling

A spawn whose prompt begins with muster's officer preface is an **officer's**:
it counts against `-agent-spawn-officer-rate` (default `20/10m,400/24h`, every
officer on the host together) and **not** against `-agent-spawn-rate`, which is
the chief's alone. muster also limits each officer below that ceiling by its own
budget (its idle window, poll and shortest schedule), so one officer's restart
loop cannot spend the others' share.

🔴 **What bounds a misbehaving server.** Only the prompt prefix, which the
server chooses, marks a spawn as an officer's. So a muster that sent every
spawn as an officer's could start up to 400 a day under the officer ceiling
(beside the chief's 10), where before the ceiling the chief's limit of 10 a
day bounded every spawn. Lower
`-agent-spawn-officer-rate` if that is more than you would let this host start
unattended.

**Upgrading from a muster-mirror without this ceiling.** Before it, every spawn,
officers' included, counted against `-agent-spawn-rate`. After the upgrade:

- officer spawns stop counting against `-agent-spawn-rate`, and start counting
  against the new `-agent-spawn-officer-rate` with no action from you. Set it
  explicitly if the default is too high for this host;
- the audit log's older `admit` lines carry no officer flag, so they cannot be
  told apart. For the next 24 hours they count against **neither** limit, rather
  than all of them against the chief's (which could hold the chief at its limit
  for a day); new lines count as above.

### Permission prompts in a spawned agent

The agents a host starts for your chief start in their **normal permission
mode by default**: a tool use your settings do not allow waits for you in the
Terminal view. Starting them **without permission prompts is opt-in**
(`-agent-spawn-skip-permissions`). Skipping permissions means **the agent runs
every tool — shell commands, file edits, network fetches — without asking
anyone first**. Nobody approves a tool call; what bounds the agent is what
bounds the host spawn anyway: the repository allow-list, the fresh worktree,
the rate limit and audit log above, whatever deny rules your own CLI
configuration has, and the [step-up gate](#a-machine-that-starts-agents-is-step-up-gated)
on your own authority.

🔴 **Why it is opt-in.** A spawned agent runs as your user on that machine, so
it can do anything your user can there — including calling muster through
another of your sessions (naming its pane to the host's MCP endpoint), clearing
its own window's `@muster-dispatch` tag, or reading this mirror's token. In
normal permission mode each of those is a command you see and can refuse;
without prompts nothing asks you. What it cannot do either way is act with your
authority on muster without your phone: see below.

| runtime | by default | with `-agent-spawn-skip-permissions` |
|---|---|---|
| Claude Code | normal permission mode: each tool use your settings do not allow waits for you in the Terminal view | `--permission-mode bypassPermissions` (Claude Code's own flag, the same mode as `--dangerously-skip-permissions`) |
| Codex | the `approval_policy` and `sandbox_mode` of your own `config.toml`, or Codex's defaults (`on-request`, `workspace-write`); never the repository's ([below](#a-repository-with-its-own-codex-settings)). An approval waits in the window, and [in muster](#approving-codexs-commands-from-muster) with the hook | the same: this setting leaves Codex alone, because Codex's flag would take away its sandbox too. That is its own opt-in, `-agent-spawn-codex-no-sandbox` (below) |
| opencode | opencode's own default: it already runs without asking unless a rule of yours says `ask`, and such an ask reaches the [Attention view](attention.md) | `--auto` ("Auto-approve permissions that are not explicitly denied", `opencode --help`): your `deny` rules still hold, your `ask` rules are approved. ⚠ Unverified against a live opencode: that the TUI's `--auto` also approves asks raised by a prompt muster posted through the API (the launcher passes the flag on; `internal/cmd/host/opencode_launch.go`) |

- **Turning it on.** Start the mirror with `-agent-spawn-skip-permissions`, or
  set `MUSTER_MIRROR_AGENT_SPAWN_SKIP_PERMISSIONS=1` in its environment, and
  restart it. A running agent keeps the mode it was started with. ⚠ A host
  that relied on the old default (on) now starts its agents with permission
  prompts until you set it.
- **Codex without its sandbox** is `-agent-spawn-codex-no-sandbox`
  (`MUSTER_MIRROR_AGENT_SPAWN_CODEX_NO_SANDBOX=1`), off by default. It starts
  each spawned Codex with `--dangerously-bypass-approvals-and-sandbox`: no
  question, and no sandbox around its commands. A host that already had
  `-agent-spawn-skip-permissions` on when it began to start Codex keeps Codex's
  approvals and sandbox: you see each approval wait for you, and the daemon's
  startup line says which of the two is in force.
- <a id="a-repository-with-its-own-codex-settings"></a>**A repository with its own
  Codex settings.** In a folder it trusts, Codex takes settings from `.codex` there:
  they can lift its sandbox and approvals, and start commands. On a contributor's
  branch they are the contributor's. So a worktree with a `.codex` anywhere Codex
  would read it is started as **untrusted**, even if you trust the repository, and
  Codex waits at *Folder access* in its window until you choose **Open restricted**.
  It then runs without that `.codex`, and also without the repository's `AGENTS.md`.
  Your chief is told why it waits. Any other worktree starts at once.
  ⚠ **Do not type `/new` in a window muster started once such a branch is checked out
  there.** muster decided about the folder when Codex started, and `/new` loads what
  is there now: it can run the branch's commands **with no sandbox and no question**,
  whatever your own settings say. Close the window instead. muster shows a warning on
  that window when it sees a `.codex` in it.
  ⚠ muster reads the `config.toml` in the `CODEX_HOME` of `muster-mirror` itself: if
  your shell sets another, give `muster-mirror` the same. With profiles, permissions
  or a machine-wide configuration, it leaves your settings to Codex to read.
- <a id="a-repository-with-its-own-claude-code-or-opencode-settings"></a>**A repository
  with its own Claude Code or opencode settings.** muster does not hold these back, as
  it does a `.codex`: your own projects may rely on them. ⚠ **They can run commands on
  this machine as soon as the session starts, before anyone is asked, also in normal
  permission mode.** On a contributor's branch they are the contributor's.
  - **Claude Code** (seen with 2.1.358), in a folder it trusts: the hooks in the
    repository's `.claude/settings.json` run, the commands in its `.mcp.json` start if
    those settings enable them, and its `allow` rules skip prompts.
  - **opencode** (seen with 2.6.7) has no trust step: the MCP commands in the
    repository's `opencode.json` and the plugins in its `.opencode` run at once.

  So do not have muster start or reopen a session on code you do not trust. Read those
  files on the branch first, or run it on a machine that holds nothing of yours.
- **What the agent and your chief are told.** The host says in its hello
  whether it skips permissions, and muster words the spawned agent's first
  message and the chief's answer by it: "You run without permission prompts …"
  or "You run in normal permission mode: your owner answers your asks on
  muster." A host from before this setting says nothing, and is described as
  normal permission mode, which is what it does.
- **Claude Code's one-time consent.** Claude Code started in bypass mode
  shows a one-time screen ("WARNING: Claude Code running in Bypass
  Permissions mode … No, exit / Yes, I accept") and waits there unless
  `skipDangerousModePermissionPrompt` is true in its user, local, flag or
  policy settings; answering "Yes, I accept" writes it to your user settings.
  A spawn that skips permissions passes that key **for its own process only**,
  as `--settings '{"skipDangerousModePermissionPrompt":true}'` (Claude Code's
  flag settings source, which is always read), so a spawned agent starts its
  task without stopping at the screen, and **nothing on disk changes**: your
  `~/.claude/settings.json` is not written, and a `claude` you start yourself
  in bypass mode still asks you once. A spawn in normal permission mode
  (the default, or a root mirror) passes neither flag. Read from Claude Code
  2.1.289's own source and measured against it with an isolated config
  directory; `internal/mirrorhost/agentspawn.go` (`claudeBypassAccepted`)
  says how.
- **A window waiting at a startup screen is still its dispatch.** Claude Code
  writes no transcript until it is past its startup screens, so the host does
  not list such a window as Claude yet. muster tracks a spawned window by its
  tmux window id for its whole life: while the window is there its dispatch
  stays running, and its card reads **Waiting at a prompt** ("its window is
  open, but Claude Code has not started its first turn"). Open the window to
  answer whatever it shows. The dispatch ends "window gone" only once that
  window id is missing from two listings in a row.
- **When your settings disable bypass mode.** If Claude Code's settings set
  `permissions.disableBypassPermissionsMode`, a spawned claude does not refuse
  to start: it prints "Bypass permissions mode was disabled by settings" and
  runs in its default mode, so it **asks** — while the host's hello, and so
  what the agent and your chief are told, still say it runs without prompts.
  muster does not read your Claude Code settings and cannot tell. On such a
  host, leave this setting off so the wording matches what runs.
- **A mirror running as root.** Claude Code exits at once (status 1) when it
  is started with `bypassPermissions` as root outside a sandbox of its own. So
  when the mirror's effective uid is 0, the host starts **claude in normal
  permission mode whatever this setting says** — its argv is the default
  one — and says in its hello that it does not skip them, so the
  agent and your chief are told normal permission mode; the startup line says
  why. opencode's `--auto` is unaffected. The hello carries one bool per host
  rather than one per runtime because Claude Code's is the only wording that
  depends on it: an opencode agent is told it runs without asking either way.
- **What it does not change.** Sessions you start yourself are yours: start
  them with `--permission-mode bypassPermissions` (or auto mode) if you want
  them to match. A resumed session (`-resume-spawn`) runs `<-resume-claude>
  --resume <id>` as before. Agents in Kubernetes pods have their own settings
  (`CCD_PERMISSION_MODE`, `MUSTER_AGENT_CC_BYPASS_POOLS`,
  [configuration](configuration.md)). And muster's own refusal to type into a
  window that is waiting on a prompt stays
  ([sending-and-step-up.md](sending-and-step-up.md)): if a prompt does appear,
  you answer it in the Terminal view.

### A machine that starts agents is step-up gated

The mirror door names its caller by a header, and every process of your user
on a machine can set it, a spawned agent included. So muster does not take
the owner-authority tools (`attention_answer`, `connector_request_decide`,
`plugin_draft_decide`, `plugin_request_decide`, `plugin_message_route`,
`plugin_outbound_batch_decide`, `route_reply`, `dispatch_approve`,
`agent_destroy`, `officer_item_enqueue` and the rest of the step-up ledger,
`hostStepUpTools`) from such a machine as your decision. (`session_route` is
exempt by operator decision, and so is a `route_reply` to a session's route:
[chief.md](chief.md#routing-from-your-own-session). So is an `attention_answer`
that declines a chief's *Start this agent?* card with its own refusal option:
declining starts nothing, so it is recorded at once with no card, from any
caller the door takes (a remote one included), when the call names the card by
`id` —
[attention.md](attention.md#the-agent-tools).) On a
machine that **starts agents for the chief**, each of them is a **confirmation
card**, whichever of your sessions the call names, and nothing runs until you
answer Confirm on your paired phone (a signed action) —
[one tap on its notification](#confirming-a-card-from-its-notification) does it —
or on the card in muster with a fresh passkey ceremony
([in the browser](#confirming-a-card-in-the-browser-with-a-passkey)). An
ordinary browser answer is refused. It is the same gate a machine running a
[host officer](design/officers-on-hosts.md) has. An opencode
or Codex session is asked the same way on **every** machine, for these tools and a few
more ([what needs your tap](attention.md#what-needs-your-tap)). A call counts as coming
from such a machine when:

- the **host token** it came with is marked as a spawning host's: muster marks
  a token, in its database, the first time its host's mirror advertises
  `-agent-spawn` (before it admits that connection: if the mark cannot be
  written, the connection is refused and retried), or a host dispatch is
  started on that host; or
- an agent muster started on that host for the chief has not ended yet (an
  open host dispatch), whatever token the call came with; or
- the host's mirror advertises `-agent-spawn` now.

🔴 **The mark belongs to the token and is cleared only by rotating it.** A
spawned agent runs as your user and can read that token, so neither a muster
restart, nor the host no longer advertising `-agent-spawn`, nor a new
connection made with the same token clears it. **When you turn `-agent-spawn`
off on a machine, rotate its host token — but only after the agents it
started have ended** (their dispatches show ended): mint a new one for the
host, put it in the mirror's config, revoke the old one. The new token is
unmarked, and the old one opens nothing. While a spawned agent is still
running there, the host stays gated whatever token a call uses, because that
agent can read the new token too.

None of these triggers is anything a window can set, so an agent that names
your pane, clears its own window's tag, or calls muster with this host's token
directly — from that machine or from anywhere — is gated, with two
exceptions: the reply to a routed message (below), and `chief_restart`, which
is never gated ([its own section](#chief_restart-is-not-gated)).

- **Replies to routed messages are not carded — while no spawned agent runs
  there.** `route_reply` runs at once when it comes from the very session the
  chief routed the message to, on the very host it was routed to (muster
  records both on the route), and no agent muster started on that host is
  still running. ⚠ A session id is the caller's claim: an agent running on
  that host that names your routed pane would match, which is why the reply
  is carded while any agent muster started there is running. A reply naming a
  route sent to another session, or to the same session on another host, is
  carded (and then refused).
- **Replies that stay inside muster are not carded at all, by your own
  switch.** With **Let sessions answer routed requests without confirming**
  on (Account → Sessions; on by default, never for a team), `route_reply`
  from the very session and host a route was sent to files no card on ANY
  covered machine — a host officer's, or one with spawned agents running —
  when its answer stays inside muster: your request or a one-way heads-up
  (the answer goes to your chief's chat), a task that is not a reference
  (the answer becomes a comment on it), or a task it
  [hands back](plugins.md#when-the-chief-judges) (which goes on your board). Every such skip writes an
  `audit_log` row, `stepup.route_reply_auto_confirmed` (the route, the
  destination kind, the session and host, and that the switch allowed it);
  a skip whose row cannot be written is carded instead. Still carded: a
  reply to an outside sender's plugin message, a comment on a reference task
  (synced from a tracker: it goes upstream), a remote caller, and every
  other owner-authority tool. If the task becomes synced from a tracker after
  the reply but before muster relays it, the answer stays on the task in
  muster only and you get a card to send it to the tracker. ⚠ The accepted
  risk: on a machine that also runs host officers or other agents, one of
  them could answer in the session's place, and that answer reaches your
  chief as input (or a local task's comments) with no card. Turn the switch
  off to confirm each one
  ([decisions.md](decisions.md#a-routed-reply-that-stays-inside-muster-skips-the-card-by-your-own-switch)).
- **A held start's card shows the start.** `dispatch_approve`'s card names
  the target, the runtime and model, the task, the pool and the Claude
  account, then the instructions with their length and the SHA-256 of the
  full text: in full when they fit (up to 1,500 characters), otherwise
  **labelled as an excerpt** of their first 1,500 characters, with a plain
  warning of how many characters the card does not show. A card is capped at
  4,000 characters and a held prompt may be 8 KiB, so a long one cannot be
  shown whole; refuse a start whose rest you have not read. A hold that
  cannot be read files no card.
- **Reads are not carded.** The owner-authority reads (`agents_list`,
  `connector_requests_list`, `plugin_drafts_list`, `plugin_messages_list`,
  `plugin_requests_list`, `plugin_outbound_batch_get`) answer your own
  sessions at once.

#### What a card shows

A card leads with what is about to happen and why, and folds the rest away.

- **The title** is the action, short: **Post to X? · Draft #484** (or *Reply
  on …*, *Send a DM on …*, *Send this reply on …*) for a draft's approval,
  **Reject this draft? · Draft #484** for a rejection, and a short action for
  every other tool (*Start this agent?*, *Answer an ask as you?*, *Destroy an
  agent?* …). On a draft card it ends with the id of the draft the confirm
  acts on, LABELLED as a draft's ("Draft #484", never a bare "#484", which
  would read as an ask's id): the same id the Drafts tab's card shows, and
  what the Asks page's search finds the draft and its cards by
  ([attention.md](attention.md#searching-your-asks)). The changed-draft and
  unreadable-draft titles carry it too; a card stored before the label was
  added is drawn with it. It is the notification's title, the
  page's heading and the feed card's title.
- **The why** is one line. For a draft that a builtin officer filed for an
  item, it is the item: the officer's type name and the item's summary or
  subject ("Marketing: rebrand announcement"). Otherwise it is the session
  that asked ("Asked by work:1"). A rejection says *Reject this draft*,
  with the reason when one was given. Who asked is a small label under it.
- **The where line**, when the title and preview alone would not say which
  call this is: the message and session a `route_reply` answer goes on
  ("Answers plugin message #7, routed to work:1"), the outreach batch and how
  many different entries it sends ("Outreach batch b-17: 3 entries to send"),
  where `plugin_message_route` sends a message ("To this session" when it
  names none), the pairing code a `plugin_request_decide` names, and, on a
  draft card whose why is the officer's item or a reject's reason, who asked
  ("Asked by work:1").
- **The preview.** For `plugin_draft_decide`: the post as it will look on
  its venue, read from the draft the call names. It is a small post card:
  the venue's logo (X and Reddit have their own; any other venue, and a reply
  draft, gets a neutral speech-bubble icon) and name, what the draft does
  there (*New post*, *Reply*, *Direct message to @…*, *Thread · 3 posts*),
  the exact text as paragraphs with its line breaks, and the images or videos
  inline below it. An X post with `---8<---` lines is drawn as the thread it
  becomes, each part numbered, with medium *i* under part *i*+1. On the Asks
  feed the same card is compact: the first part (clamped until the card is
  expanded), how many more posts the thread has, and the media as
  thumbnails. A draft card filed before cards stored their venue is drawn
  with the venue and kind its title names. For
  `dispatch_approve`: the held start and its instructions block (above).
  For every other tool: one plain sentence built from its arguments, never
  their JSON.
- **An excerpt says so, outside the post.** A preview longer than 2,600
  characters is cut. An X thread is split into its posts first, so the card
  keeps its first whole posts and still counts the whole thread (*Thread · 20
  posts*, *1/20*, "+19 more posts in this thread"); any other preview keeps
  its first characters. One line under the post, on the page and the feed,
  and in the text the phone confirms, says it is an excerpt ("the first 9 of
  the thread's 20 posts") and to refuse unless you have read the rest.
- **Look-alike letters are flagged.** The text is drawn as it reads, so a
  letter that only looks like another would read as the real one. A word that
  mixes scripts (a Cyrillic а in "pаypal.com"), a link, domain, e-mail
  address or @handle with any non-ASCII character in it, and a combining
  overlay mark (a letter struck through with U+0336) are highlighted, and one
  line under the post says "Contains look-alike letters — check the
  highlighted words." Ordinary accented words ("café"), a word in one other
  script, and emoji are not.
- **A long part is cut, never refused.** The title, why, where line, venue
  and media refs each have a bound (300 characters for the why, 64 for the
  venue, 150 for a media ref), and a longer one ends in "…". A long reject
  reason, plugin label, media ref or item subject still files the card.
- **Details**, collapsed on the card's page and absent from the notification
  and the feed: the machine, the session, the tool and its arguments in words
  ("The call: route_reply, with body “See you Friday.”, route_id “r1”."),
  and why the phone is needed. They are stored with the card
  (`attention_asks.step_up`, [schema](schema.md)).
- **No hash, media type or size, on any face.** The page, its Details, the
  feed and the notification never show a SHA-256 (the body's, a medium's, a
  batch's or the call's own), a media type or a byte size, and Details leaves
  those arguments out. The hashes still bind the decision (below); they are
  just not drawn. The post's text is never spelled out either: a line break
  is drawn as one, never as `\n`, and a hidden, control or bidi character
  is drawn in its place as a visible flag naming it (`U+202E`; a card stored
  sanitised holds `U+FFFD` there), never as the character itself, so it
  cannot reorder the text; a line under the post says it has some.

The notification's body is the why, the where line and the start of the post.
The card's text (what the page shows and the phone's prompt confirms, below) is
the title, the why, the where line, the preview, the excerpt line when it is
one, and a media line ("With 1 image"). All three are built from
the same stored parts.

🔴 **A draft card shows only the draft its decision is bound to.** The
preview is read from the draft the call names (its id), and shown only when
that draft's body SHA-256 is the call's `body_sha256` and its media's are the
call's `media_sha256`, in order. Otherwise (or when the draft cannot be read)
the card shows nothing of the draft. It reads **This draft changed since it
was asked** and tells you to refuse. A Confirm of it decides nothing anyway,
because the decision refuses the mismatch. A draft's body cannot change, and
its uploaded media can only be added to, so what the card shows stays what
the decision names. The post is officer-written text: the page draws it
escaped, as text.

A card filed by an older muster has no stored parts and shows its full text
as before.

#### Confirming a card from its notification

A card is an [ask](attention.md) whose two options are **Confirm** and
**Refuse**, so on the paired phone its notification carries both as buttons,
and one tap decides it without opening muster:

1. Tap **Confirm** (or **Refuse**) on the notification. A locked phone asks
   for the unlock first.
2. The phone asks muster for a one-time challenge for that answer on that
   card. muster's answer carries the **card's own text** (`confirms`: its
   title, why and preview, [above](#what-a-card-shows), with no boilerplate),
   read from the pending decision itself, so what the phone shows is what the
   card was filed with.
3. The phone's step-up prompt names the answer ("Confirm this request?" or
   "Refuse this request?") and shows that text; your fingerprint (or PIN, for
   a key that takes one) signs the challenge with the phone's step-up key.
   Cancelling the prompt sends nothing and leaves the card open.
4. muster checks the signature against the key the phone paired with, spends
   the challenge, and runs the decision once (Confirm) or nothing (Refuse).
   A card already dismissed, withdrawn or expired runs nothing: the answer is
   refused as not open (`not_open`) and the request is dropped. The card is
   answered before its decision runs (an update of an open card only), so a
   dismissal racing a Confirm either lands first (nothing runs) or is itself
   refused as not open (the decision runs and the card says Confirm). A
   Confirm that muster could not read or record for another reason (a
   database error) runs nothing and leaves the request pending, so the next
   Confirm runs it.
5. The session whose call raised the card is told how it ended
   ([Waking a mirrored session](attention.md#waking-a-mirrored-session)): it
   ran, or it was refused, dismissed or settled. A call that ran is told so
   in a word, never the tool's output. A call **the tool refused** after you
   confirmed it is told the tool's refusal, one line, fenced as the tool's
   words, so the session can fix it rather than ask you to confirm the same
   refused call again; a tool whose refusals can carry words that are not
   muster's own relays none, and `plugin_draft_decide` withholds only its
   refusal that quotes the plugin's own reason.

🔴 **The tap does not weaken the gate.** It is the same signed ask action as
any other ([design/android.md](design/android.md#the-signed-ask-actions-as-built)):
the challenge lives two minutes, is single use, and is bound to the card's id
and the sha256 of the exact answer. A signature by any other key is refused
(`bad_signature`), a phone paired read-only gets no challenge
(`no_stepup_key`), and an ordinary answer from your signed-in browser (one
with no passkey ceremony made for that card) or from a machine's door
(`attention_answer`) is refused, the card left open. A
**browser** notification's buttons cannot decide a card either: the web
worker (`web/static/sw.js`) answers nothing, and a tap on its notification only
opens muster. The `confirms` text is display, never authority: muster still
decides only by the signature.

⚠ The prompt shows at most the first 1,000 characters of the card. A held
start's card (`dispatch_approve`), or a long post's, can be longer than that: refuse it from the
notification, or open the card, when the prompt does not show all of what it
starts.

**Tracing a tap.** The server logs one line for every request to the
challenge route and to each signed action route, whatever its outcome:

```
devices: challenge outcome=ok action=ask_answer ask=41 device=3 owner=7 status=200 in=12ms
devices: signed action outcome=not_open action=ask_answer ask=41 device=3 owner=7 status=409 in=30ms
devices: signed action outcome=ok action=connector_approve request=17 device=3 owner=7 status=200 in=40ms
```

A connector request's Approve or Deny names its target `request=`, an ask's
action `ask=`.

`outcome` is the route's refusal code (`challenge_expired`, `bad_signature`,
`not_open`, `not_operator` …), `ok`, `bad_token` for a credential the route
refused, or `status_<n>` for any other answer. A tap that failed on the phone
has a line with its code; a tap that has **no** line never reached the
server. The line carries the ids only: never the device token, the nonce, the
signed message, the signature or the answer's text.

#### Confirming a card in the browser, with a passkey

The card's page and its card on the Asks feed offer **Confirm** and
**Refuse** too, under the line *Confirm here with your passkey, or on your
phone.* Each runs a **passkey ceremony for that one decision**:

1. Reaching for a button (a press, or focus) asks muster for a passkey
   challenge for that card (`POST /asks/asks/{id}/stepup/passkey/options`).
   muster records it as minted for you and for that card. An account with no
   passkey is told so and no challenge is minted.
2. The tap runs the browser's passkey prompt, which must verify you (a PIN,
   a fingerprint, a face): an assertion without user verification is
   refused.
3. The assertion goes back with the answer
   (`POST /asks/asks/{id}/stepup/passkey/verify`). muster spends the
   challenge, refuses it unless it was minted for you and for **this** card,
   has GoTrue verify the assertion against its own single-use challenge,
   refuses a passkey of another account, and signs out the session GoTrue
   minted for it: the ceremony decides the card and makes no sign-in fresh.
4. The card is then decided exactly as the phone decides it: owner-scoped,
   claimed before its call runs, the call run once (Confirm) or not at all
   (Refuse), the session that raised it told. A phone and a browser deciding
   one card together decide it once: the other is told *This card was
   already decided.*

🔴 **A recent sign-in is not enough, and neither is a password.** A session
that signed in a minute ago still runs the ceremony: the proof is the
assertion made for that card, never the session's freshness. A prompt made
for one card cannot decide another, and a challenge is never honoured twice.
**The passkey must be one that may approve cards:** a passkey added with the
password alone may not ([adding a passkey](auth.md#adding-a-passkey)), so a
password never reaches card approval by adding one. A team files no step-up
card, so there is no team rule here. A card only the phone decides (*Add a
passkey to your account?*) offers no Confirm in the browser.

The page fetches a card's passkey options when you reach for a button (a
press), never when it draws the card, and runs the prompt in the tap itself,
as Safari requires. A tap that comes before the options are fetched says
*Getting ready. Tap again.* and prompts nothing. A Confirm that lands while
the phone is recording its own answer to the same card is told to try again,
not that the card was decided: the phone's write may still fail and leave the
card open.

An account with no passkey sees the phone line and where a passkey is added
(**Account → Passkeys**). One whose passkeys were all added with the password
alone sees the phone line and how to add one that may approve cards; a server without passkeys (password mode, or
GoTrue's passkeys off) shows the phone line alone. A browser that cannot run
WebAuthn puts the phone line back. Both doors write one `stepup.decided` audit
row naming the card, the tool, the answer and the door (`phone` or
`passkey`), and the server log says which door decided.

What it costs: on such a machine your own sessions' other owner-authority
calls are cards too. Deciding in muster's web UI (Attention, Connectors, the
Reply drafts tab) is never gated.
A `plugin_draft_decide` card is drawn on the Asks page **as its draft's own
card** — on the Open tab in the card's place, and on the Drafts tab — naming
the request ([attention.md](attention.md#reply-drafts)); your Approve or
Reject there decides the draft, closes the card and tells the session that
asked. The phone's Confirm still works until then, and is refused as not open
after.

A `route_reply` card is closed the same way when **its route stops waiting for
an answer** before you confirm it: its deadline passes and the message goes
back to the chief, it fails, or it is answered or settled another way. The
route sweep closes it (each pass), answered with why ("Closed: route rt_… is
no longer waiting for an answer (it is timed_out): …"), and tells the session
that asked ([the line it gets](attention.md#waking-a-mirrored-session)). A Confirm that arrives
before the sweep has seen the route reads it again first: the call does not
run, the card is closed the same way, and the phone is told why (`not_open`).

Separately, every owner-authority tool — the decisions **and the reads above**,
whose answers carry outside parties' messages — refuses a session muster
started for the chief outright ("a session muster started for the chief
cannot use it"), read from muster's own record of the host's dispatches (the
session and window the host's spawn reply named), not from the window's tag.
No card is filed for such a call.

### `chief_restart` is not gated

`chief_restart` restarts your chief **at once, on every machine**: one that
starts agents for the chief, one that runs a host officer, and a remote caller
alike, with `force` or without. It files no confirmation card. This is an
operator decision, so that a session can restart the chief after a release
without your phone; the browser's Stop and Start on the chief's agent page are
likewise not step-up gated.

🔴 **The accepted risk.** On such a machine any process of your user, an agent
muster started there included (by naming your pane), can restart your chief,
and with `force` cut off a turn the chief is in. The worst outcome is an
interrupted chief turn: no data is lost, no other agent is touched (the tool
restarts only your own chief and takes no agent), and it is what the web Stop
and Start already allow. Everything else about the tool is unchanged: it is
refused mid-turn without `force`, refused outright to a session muster recorded
as one it started for the chief, and it waits for the new pod
([chief.md](chief.md#restarting-the-chief)).

### Starting agents on a tenant's tmux server

A `muster-mirror@<tenant>` unit mirrors its own tmux server (`-tmux-socket
<tenant>`). Setting `-agent-spawn` there **alone still refuses** every spawn
(`not the default tmux server`), so a tenant unit that inherits the flag by
mistake starts nothing. To let that tenant's muster start agents on this host,
set both, and name the unit's own server:

```
MUSTER_MIRROR_INTERACTIVE=1
MUSTER_MIRROR_TMUX_SOCKET=acme
MUSTER_MIRROR_AGENT_SPAWN=1
MUSTER_MIRROR_AGENT_SPAWN_TENANT_SERVER=acme
MUSTER_MIRROR_AGENT_SPAWN_REPOS=acme-org/widgets
```

- The opt-in must resolve to the server the mirror mirrors (`acme` and
  `-tmux-socket-path <realpath(${TMUX_TMPDIR:-/tmp})>/tmux-<uid>/acme` are the
  same server). Naming any other server — another tenant's, or `default` —
  refuses every spawn with `-agent-spawn-tenant-server names another tmux
  server than the one this mirror mirrors`. A value that is neither a socket
  name nor an absolute path stops the mirror at startup.
- **The tenant's tmux server must already be running.** The host never starts
  it: a spawn while it is down is refused, `the tenant tmux server is not
  running (this host never starts it)`. (A server started by the host would
  load your default tmux configuration, whose session-saving plugins would
  write over the default server's saved sessions and restore your own sessions
  into the tenant's server, where its mirror shows them to the tenant.) Start
  it yourself with its own configuration, e.g. `tmux -L acme -f
  ~/.config/tmux/acme.conf new-session -d`. Should the server exit between the
  host's check and the window, the `new-session` the spawn sends carries
  `-f /dev/null`, so it loads no configuration.
- The window opens in session `agents` **of the tenant's server**, so the
  agent's `$TMUX` names that server: its MCP calls (`agent_report_done`,
  `chief_ask`, …) are answered by the tenant mirror's `-mcp-listen` endpoint
  (every other mirror's endpoint gives a session from another tmux server no
  tools), and its `AskUserQuestion` hook picks the tenant's hook record. **The
  tenant mirror starts it with its own endpoint:** with the tenant unit's
  `-mcp-listen` up, every Claude Code it spawns (an agent, an officer, the
  chief) is started with `--mcp-config` naming `muster` at THAT endpoint, its
  headers carrying `${TMUX_PANE}` and `${TMUX}` and the bearer from the
  tenant's own secret, which reaches the process as `MUSTER_SPAWN_MCP_SECRET`
  (read from a 0600 file the window's wrapper deletes, never an argument).
  Claude Code then uses it instead of the user-level `muster` entry (which names
  the default mirror's endpoint), and an agent keeps the user's
  other MCP servers; the chief does not (`--strict-mcp-config`: muster's
  server alone, [chief.md](chief.md#on-one-of-your-machines)), and neither
  does an officer instance unless its type grants `host_full_context`
  ([officers-on-hosts](design/officers-on-hosts.md#tokens-and-tools)). Give
  the tenant unit its own `-mcp-listen` port; without one, a spawned agent there
  has only what Claude Code's own configuration gives it, and the chief is not
  started there at all. A session you start
  yourself on the tenant's server still needs that tenant's endpoint
  registered, as before.
- Worktrees, branches and prompt files carry the tenant's namespace:
  `<agent-spawn-dir>/tenant-<tenant>/<owner>__<repo>/<dispatch>` on
  `muster/tenant-<tenant>-<dispatch>-<slug>` (an `-S` server's namespace is a
  short hash of its path). Two muster servers number dispatches independently,
  so the same number never shares a worktree, and each mirror's hourly sweep
  reads only its own directory.
- opencode spawns follow the same rules (with `-opencode-send`): the launcher
  runs in the tenant's server and the tenant mirror binds it.
- The audit log and rate limit are per `-agent-spawn-log`: left at its default,
  the tenant and default mirrors share one log, hence one host-wide limit.
  Give the tenant unit its own `-agent-spawn-log` for a limit of its own.
- Only the host changes: the tenant's muster server offers a host for
  dispatch once its mirror advertises spawning, as for any host.

**Turning it on, one step at a time.** Ship the binary with `-agent-spawn` unset
(nothing changes); then set `-agent-spawn` and **one** repository in
`-agent-spawn-repos` on one host's default mirror unit only, and restart it.
A `muster-mirror@<tenant>` unit also needs `-agent-spawn-tenant-server`
([above](#starting-agents-on-a-tenants-tmux-server)). To turn it off, drop either and
restart: a window already running keeps running, with its worktree.

## Reading a session's Cairn arc (`-cairn`)

A host started with `-cairn` (`MUSTER_MIRROR_CAIRN`) lets your chief read
which [Cairn](https://github.com/ZacxDev/cairn) work arc one of this host's
Claude Code sessions belongs to (the chief's
[`session_arc`](chief.md#a-sessions-cairn-arc-session_arc); the server also
needs `MUSTER_FLEET_CAIRN=1`). It is off by default.

| flag | env | default | |
|---|---|---|---|
| `-cairn` | `MUSTER_MIRROR_CAIRN` | off | turn it on. Off, the host answers `cairn-disabled` |
| `-cairn-bin` | `MUSTER_MIRROR_CAIRN_BIN` | `cairn` on the daemon's `PATH` | the client to run: a path, or a name looked up on the daemon's `PATH` at each read. None found: `cairn-missing` |

**What the host runs.** Only read verbs of the client, with arguments it
builds itself, naming the session's working directory as `--repo <cwd>`, as
the user the mirror runs as. A working directory that no longer exists answers
`cairn-error` (`cwd-missing`) and runs nothing, so it never reads as a missing
client. The client runs in a process group of its own (a timeout kills its
children too), without the mirror's `CLAUDE_CODE_SESSION_ID` or
`OPENCODE_SESSION_ID`:

1. `cairn arc-memberships --session <id> --repo <cwd> --json`;
2. when the session is in no arc, `cairn arcs --repo <cwd> --json`: the repo's
   arcs, newest registration first, of which the first 3 are kept.

Both answers are JSON documents, read with unknown fields ignored.

The client picks the scope and the store from its own routes table, exactly as
for the session itself. An unrouted repo is the client's refusal (exit 11:
`scope-unrouted`), never a guess. Each call has 5 seconds, a read 15, and the
host runs at most 4 client processes at once. A call's output is read to at
most 1 MiB: past it, the read answers `cairn-error` (`too-big`) and nothing of
it is parsed. The client's stderr is
discarded; its exit code decides: 0 the store answered, 3 nothing was read
(`cairn-unreachable`), 11 `scope-unrouted`, anything else `cairn-error` (5 is
also a store too old for the JSON listing). Only `no-arc-registered` (exit 0)
is reported as "no registered arc". `scope-absent` (exit 0) is reported as no
arc visible to this host's credential, since the store answers it alike for
a scope that is absent and one it may not read. Any other outcome of the
listing says it was not read.

**What muster can ask.** Only for a session this host lists, and only for the
Claude Code session that window runs now: a request naming another session id
answers `not-visible`. A muster-mirror without `-cairn` still advertises the
read, so muster can say `cairn-disabled` rather than `host-unsupported`.

⚠ A service unit's `PATH` is usually narrower than your shell's. If `cairn` is
in a directory the unit does not search, set `-cairn-bin` to its absolute path.
Prefer the real client binary over a wrapper that records each call, or every
read is recorded as a call of yours.

### Searching a session's entries (the same `-cairn`)

The same switch lets your chief search the Cairn **entries** in one of this
host's Claude Code sessions' store
([`session_cairn_search`](chief.md#searching-a-sessions-cairn-entries-session_cairn_search)).
The host runs one fixed command, exec'd without a shell, the query its last
argument after `--`:

```
cairn search --json --repo <cwd> -- <query>
```

Never a transcript search. The query is checked again on the host (one line,
at most 200 bytes, no control or invisible character) before anything runs.
The call has 12 seconds, counts toward the same 4 client processes, and its
output is read to at most 1 MiB (past it: `cairn-error`, `too-big`). The answer is one
JSON document (schema 1), read with unknown fields ignored; its exit code and
status decide together:

- 0 with `search-hit` or `search-no-match`: served, live or from the client's
  cache (`served_from` says which; the document's `state_detail` is not read,
  since it names the store's address and the cache's path); a non-empty
  `malformed` makes it a partial answer;
- 0 with `scope-absent`: `scope-absent`;
- 3 with no document: the store is unreachable **and** there is no cache
  (`cairn-unreachable`); 3 with a `search-unreadable` document: the scope was
  read but none of its entries parsed (`scope-unreadable`);
- 11 `scope-unrouted`; anything else, or a status its exit or hunks
  contradict, `cairn-error`.

**Exit 2** (the client refused the command) answers `cairn-error` with a fixed
detail: the host's `cairn` refused the search command and probably predates
`cairn search --json`. Upgrade the host's `cairn` client. The client's stderr
is discarded, as for every verb; no prose is read.

The search is its own capability in the host's hello: a muster-mirror that
reads arcs but predates the search is never sent one, and the chief hears
`host-unsupported`.

### The pushed arcs (the fleet reads)

With `-cairn` on, the host also reads the arc of **each of its own Claude Code
windows** on its own schedule and pushes the results to muster, for the
chief's [fleet-wide arc lines](chief.md#arc-lines-in-the-fleet-reads). muster
never asks for these reads.

- **When.** A window is read when it first shows a Claude Code session (or a
  new one). Every window is read again on a 10-minute timer: it starts when
  the connection's first round ends, and restarts each time a timed round
  ends (a round for a new window does not restart it).
- **How much.** One read at a time, each with the same bounds as a single read
  above (5 seconds a call, 15 a read, its own process group), so the push never
  holds more than one of the host's 4 client slots. Each read is the
  memberships call alone: for a session in no arc the push never lists the
  repo's arcs (only `session_arc` does). At most 256 windows are read, the
  first in listing order.
- **What is sent.** One `cairn-arcs` message with the whole map, after the
  window list and only when it changed: per window, the session it was read for
  and only what a line shows (the status, when it was read, and for a session
  in an arc the first arc's key, status, role and the head of its "state
  now"). Never the rest of the summary.
- **Reconnects.** The host keeps what it last read across connections: a
  reconnect sends it at once (each entry with its read time) and reads only
  the windows it holds nothing for.

muster keeps the latest map per host in memory, and shows an entry only while
its window still runs the session it was read for. Without `-cairn` nothing is
read or sent; an older muster ignores the message.

## Scheduled jobs (`-jobs-file`)

A host can run fixed commands on a cron and post their output to a page:
**scheduled host jobs**, declared in the host's own jobs file and never by
muster, which only fires them, records their runs and raises an Attention
item when one fails. They need neither `-interactive` nor `-agent-spawn`, and
declaring them does not step up the host's mirror door. The whole guide is
[host-jobs.md](host-jobs.md).

## Several muster instances

One `muster-mirror` mirrors its host's sessions to **one** muster: the
**primary**, `-url` and `-token-file` as ever. It can also name **other muster
instances** as MCP targets, so the host's Claude Code sessions can call those
instances' admin tools (`dispatch_request`, `agents_list`, …) through the same
local MCP endpoint, by passing `instance: "<name>"`. An extra target **never
receives this host's sessions**: the mirror connection dials the primary only.

### Setting it up

1. On each other instance (it runs `MUSTER_MIRROR=1` and a muster with this
   feature), mint a mirror token for this host, under the same host name:

   ```sh
   muster-server mirror token create <host>
   ```

   The host never connects there. It is an **MCP-only host** on that instance.
2. Put the token in a file only you can read (`chmod 600`).
3. List the instances in a targets file and point the mirror at it with
   `-mcp-targets-file` (`MUSTER_MIRROR_MCP_TARGETS_FILE`):

   ```json
   [
     {"name": "work", "url": "https://muster.work.example", "token_file": "~/.config/muster-mirror/work.token"}
   ]
   ```

   The primary is named `default` unless `-mcp-primary-name` says otherwise.
   The file is checked when the daemon starts. A failure is logged, naming the entry
   and never the token, and the file is ignored: MCP then reaches the primary
   only. Like every MCP setting, it is never fatal, so mirroring goes on. The rules are in
   [configuration.md](configuration.md#muster-mirror-host-agent).

The startup log names each target and its URL, never its token.

### What an extra target is sent

Only `POST /mirror/mcp`, with **that instance's** token for this host, the
header `X-Muster-Client: remote` and nothing of this host but the calling
session's id:

- `tools/list`, when a session lists its tools, on each tool-list watch
  (below), and before a call when the last read is older than the watch
  interval;
- `tools/call`, only for a call that names that instance. It carries the
  arguments the session passed, without `instance`, and the calling Claude
  session's id in `X-Muster-Remote-Session`.

It is never sent the window listing, a transcript, a terminal, the primary's
token, or the pane and tmux headers, and never an `initialize`.

### Which tools take `instance`

A tool that **some** muster offers a remote caller is an admin tool. Its
definition gains an optional `instance` argument, an enum of the instances that
offer it, and without it the call runs on the primary. A muster serves a remote
caller exactly these tools, when its features have them on (`internal/api`'s
`remoteMirrorTools`):

`attention_answer`, `agent_destroy`, `agents_list`, `chief_restart`,
`connector_requests_list`, `connector_request_decide`, `plugin_drafts_list`,
`plugin_draft_decide`, `plugin_requests_list`, `plugin_request_decide`,
`dispatch_request`, `dispatch_approve`, the task tools (over the tasks that
session created on that instance: `muster task create` run from the session
with `MUSTER_API_URL` pointing at that instance records the session's id on
the task, so the scope is real, not empty) and `muster_help`.

Everything else is **session-bound** and runs on the primary only. That covers
`attention_ask`, `attention_wait` and `attention_cancel`, and `chief_ask`,
whose answer is collected with `attention_wait`. It covers `track_task`, the
session's own [declared tasks](focus.md#a-sessions-tasks). It covers `route_reply`,
`plugin_messages_list` and `plugin_message_route`, because a route targets a
session the instance lists. It covers `agent_report_done` and the host-officer
tools, and the page tools.

The tool list a session sees is the **union** of the instances' tools:

- An argument only some instances take says which, in its description. A
  call that passes it to an instance without it is **refused**, never sent
  with the argument dropped.
- A tool the primary lacks requires `instance`. Its description says it is not
  on the primary.
- Only the arguments every offering instance requires are marked required.
- A tool whose own definition already has an argument named `instance` keeps
  it, runs on the primary, and is never routed by it.

### Refusals

A refused call is a tool error the model reads, and nothing is sent anywhere:

- an instance the mirror does not know, naming the ones it does. It is never
  sent to the primary instead;
- a session-bound tool named with another instance;
- an instance that does not offer the tool, or an argument it does not take;
- an instance whose muster is too old to serve an MCP-only host (its tool list
  lacks the remote mark), or that could not be reached for its tool list;
- a window muster started for the chief (a host dispatch). The other instance
  has no listing of this host to check that against, so the host refuses it.
  The same window still reaches the primary, which checks it there;
- an instance other than the primary's name while a configured targets file
  was **ignored** at start. The refusal says the file was ignored and why. A
  call naming the primary, or none, runs there with `instance` taken out.

With extra targets configured, every answer to a call starts with a text item
naming the instance that gave it: `[muster instance: <name>]`.

### The tool list stays current

Claude Code caches a server's tool list when it connects. Before this, a
long-running session kept the list from its first connect: one connected for
two weeks never saw `page_create`, `notify_owner`, `dispatch_*` or `track_task`
until `/mcp` → Reconnect, although the mirror had been upgraded and restarted
meanwhile. The mirror now keeps every connected session's list current in
three ways. All of them apply to a Claude Code caller of this host's tmux
server while the watch is on (`-mcp-tools-refresh`, default `1m`; `0` turns all
of this off).

**Each connection is an MCP session.** The `initialize` answer carries an
`Mcp-Session-Id`, and every later request on `/mcp` (POST, and the `GET`
stream) must send it back. The mirror remembers what each session last listed:
a hash of each whole tool object as served (name, description and schema),
so a reworded description counts as a change too.

**A session holding an old list is told, once.** The mirror re-reads every
instance's list on each tick, and at once each time its tunnel to muster
connects again (which is when an upgraded muster arrives). It also learns the
current list whenever any session lists it. When what `/mcp` serves differs
from what a session last listed, that session is sent
`notifications/tools/list_changed`:

- on its open `GET /mcp` stream, at once, or as soon as the stream opens if it
  was down when the list changed;
- with no stream, ahead of the answer to its next request. That answer comes as
  an event stream: the notification first, then the response. A long call's
  keep-alive becomes an SSE comment.

The `initialize` answer advertises `capabilities.tools.listChanged`. Claude
Code 2.1.289's client registers its list-changed handler only when a server's
`initialize` sets that capability, and the handler re-reads `tools/list`. This
works with the primary alone too.

**A session the mirror does not know initializes again.** After the mirror
restarts it has no record of the sessions its previous process issued. A
request naming such an id is answered `404 Session not found` (JSON-RPC
`-32001`), and the call is not run. Claude Code 2.1.289 (its bundled client's
`isMcpSessionExpiredError`) treats that as an expired session on a tool call:
it drops the connection, initializes again (reading the current capabilities
and tool list), and retries the call once. On a `GET` stream it does not
re-initialize, so recovery happens on the session's next tool call. The table
holds 512 sessions; past that the least recently seen is forgotten (an open
`GET` stream counts as activity) and re-initializes the same way.

A request with **no id at all** comes from a session that connected before the
mirror issued ids. It is refused with `400 Bad Request: Mcp-Session-Id header
is required` **only** when its `User-Agent` is `claude-code/<version>` at
2.1.289 or later. That is the first version known to take those words as an
expired session and re-initialize; 2.1.289's bundle was read, and no earlier
one was available to measure. Every other caller with no id, such as an
older or unidentified Claude Code or a script (Node's `fetch` sends
`User-Agent: node`), is served exactly as before: forwarded, with no list
tracking, and its `GET` stream is told of every change. The log counts such
requests. Refusing a client that does not recover would fail every one of its
calls until someone reconnects it by hand.

The `GET /mcp` stream is served only to a Claude Code caller of this host's tmux
server, at most 64 at once. Everyone else gets the transport's 405: an outsider,
an opencode caller, `/preview-mcp`, anyone while the watch is off, and anyone
past the 64. Shutting the mirror down ends every open stream at once, while a
call in flight still finishes.

After a change, each connected session re-reads `tools/list`. Within 2 seconds
of the watch's read, those re-reads reuse it for the other instances' lists, so
the instances are read once rather than once per session. The primary's own
list is always forwarded live.

**opencode callers are unchanged.** Their requests go to the primary exactly
as before: no `instance`, no merged list and no stream.

### On the other instance

A remote-marked call is served by `POST /mirror/mcp` under the auth model it
already had. The token is a mirror token scoped to its host and owner, and the
session id is the caller's claim, as it is on the primary, where a host's
listing is its own claim too. What changes is the tool set, which shrinks to
the admin tools above. The call is also refused:

- when the token's host is **known** to that instance's hub, online or offline.
  Its sessions are mirrored there, so its calls are bound to them. "Known" is
  the hub's memory: an offline host is kept for 24 hours, in memory only. After
  a `muster-server` restart, or more than 24 hours offline, a host that does
  mirror there is not known, and its remote-marked calls are served unbound
  (the admin tools only, owner-authority ones still behind the phone). A
  durable record would need a migration;
- when it also names a bound caller's session (`X-Muster-Claude-Session`, or
  an opencode key);
- when its session is not a Claude session id.

**An owner-authority tool always needs the owner's phone.** These are
`attention_answer`, `agent_destroy`, `connector_request_decide`,
`plugin_draft_decide`, `plugin_request_decide` and `dispatch_approve` (of the
step-up ledger, `hostStepUpTools`, the ones a remote caller is offered;
`session_route` is not offered to one: a route targets a session this muster
mirrors). `chief_restart` is not one of them: a
remote caller's restart runs at once, as a local one's does
([below](#chief_restart-is-not-gated)). That instance cannot see whether the
caller's machine runs a host officer, because officers are declared on the
muster the host is mirrored to. So every such call from a remote caller files a
step-up confirmation card and runs nothing until the owner confirms it from
their paired phone, or on the card with a passkey
([in the browser](#confirming-a-card-in-the-browser-with-a-passkey)). An
ordinary browser answer or an MCP answer to the card is refused. Then it runs
once, as the session that asked. `dispatch_request` itself is not gated: it
files a hold, so starting an agent there is `dispatch_request`, then
`dispatch_approve`, then one confirmation on the phone.

The rows those tools write name the host and the claimed session, as they do
for a bound caller. For example, `attention_answer` records
`answered_via_host` and `answered_via_session`, and `dispatch_request`'s hold
row records the host and session.

## Sharing a session

You can let someone who has no muster account **watch one of your mirrored
sessions**: its screen, or its conversation with everything said so far, live.

1. Open the session, then **⋯ → Share**.
2. Pick how long the link works: **1 hour**, **8 hours**, **24 hours** (the
   default), **7 days** or **14 days**, and **Make a link**.
3. **Copy link**, and send it to them. It is shown this once; muster keeps
   only a fingerprint of it.

The Share page lists the session's links that work now, each with what it
lets someone do, until when, and whether someone is watching it right now,
and a **Revoke** button.

What the person who opens it sees: the session's name (the one you gave it;
otherwise just "Shared session"), the conversation, or the terminal's screen
for a window with no rendered view, live, and when the link stops working.
There is no message box, no menu, and no way from that page to anything else
of yours. A link stops working when it expires, when you revoke it, or when the
window closes, and an open page notices within seconds. A `/clear` or a
restart of Claude Code in that window keeps the link working. A restart of tmux itself, or of the computer, ends it: tmux numbers its windows
afresh, and the link was made for the old one. Such a link is not lost: until
it expires it stays on the session's Share page under "Links that stopped
when their window went away". Once the session is back, open its Share page
and press **Point at this window** (muster asks you to confirm it's you if
your sign-in is not recent): the same link works again, for the same person,
until the same time. Sharing needs an up-to-date
`muster-mirror` on that computer; with an older one the Share page says so
and makes no link. Anyone holding the link can watch until then:
treat it like the conversation itself.

With GoTrue accounts on, you can choose **Watch and type** instead: only the
first person to open that link can watch and type in the session, with a guest
account they make there (or the account they already have). Whoever opens it
can type anything into this window on your computer, like you can, until the
link stops working; the Share page says so when you pick it. They type with
their own "Confirm it's you", only into this window, only while its computer
runs `muster-mirror -interactive`, and never through the send queue; they can
also answer the questions this window's conversation asks you. Nothing else of
yours is open to them. Their link's page also offers **Continue as
guest**: anyone holding the link can watch it that way, read-only, as with a
**Watch** link, and that takes nothing from the person who joins to type. The
Share page tells the two apart ("<name> is here now", "1 person is watching
without an account"). A guest account made for your links does not outlive
them: about an hour after the last link it held expires or is revoked, muster
removes it (its sign-in and email go; your history of what they did stays),
and you get a line in your audit log saying so. A link whose window went away
keeps its guest until it expires, so you can point it at the window again;
revoke it if you will not. An account a person already had is never removed
this way.

What a link is as a credential, and the limits on it, are in
[auth.md](auth.md#sharing-one-session) (and [full-access
links](auth.md#full-access-links-and-guest-accounts)).

## Team hosts

A **team host** is a `muster-mirror` connected with a **team host token**: a
mirror token owned by a team (team sharing phase 2b.2). Run it on a machine, or
a dedicated Unix user on one, that the team treats as shared, with its own tmux
server and its own `muster-mirror`.

- **Getting a token.** A manager of the team mints one on `/teams/<id>/hosts`
  (it is shown once), or the server's shell mints it:

  ```sh
  muster-server mirror token create build-01 --team 12
  ```

  Put it in the token file of that Unix user's `muster-mirror` and restart the
  unit. Host names are unique per owner: `build-01` may be a team host and a
  member's personal host at the same time, and the two never mix.
- **What it reaches.** The host registers under the team, and its sessions'
  `AskUserQuestion` prompts are the team's questions. Its sessions' MCP door
  offers the session's own asks, the tasks it created and `agent_report_done`
  only; every owner-authority tool, estate read and page tool is refused
  ([auth.md](auth.md#teams), "Team hosts"). A team host token is never served
  to another muster instance's remote calls.
- **What members see (team sharing 2b.3).** Every member — viewer and up —
  sees the team host's sessions in the sidebar and the session switcher,
  under the team's name, below their own; a member's own host of the same
  name is a separate entry. A team session's pages and sockets name the team
  (`owner=<team id>` beside `host=&session=&window=`). A member can open the
  Rendered view and the terminal **read-only**, see its subagents and its
  questions, and scroll its terminal (which moves it for every watcher). A
  team host session's `attention_ask` shows on every member's Attention, and
  an operator answers it there.
- **Typing (team sharing 2b.4).** An **operator** or a **manager** of the
  team types into a team session: the composer, the terminal's live keys,
  the send queue and answering a question in the pane, each with their own
  fresh sign-in ([sending-and-step-up.md](sending-and-step-up.md#a-team-sessions-queue)).
  A **viewer**'s composer is drawn disabled and says so, their question cards
  are drawn unanswerable (on the session's view and on the Asks page, where
  a team's ask, its end card included, shows no option, answer box or
  Dismiss, and is not counted on the Asks badge as waiting on them), and
  every typing route answers them 403. The
  composer on a team session keeps no draft (drafts are keyed by host name)
  and has no paperclip (an upload is the uploader's own file).
- **Not on a team session in this version.** The chief panel, proposals,
  succession and suggested replies are **off** on
  team sessions (they would send the team's transcript to a person's model or
  chief), and their routes answer 403. A team session has no focus title,
  and none of the viewer's own pins, tags or names. Its Preview button runs
  on the TEAM's viewer plugin, never the viewer's own; with none, a team
  session has no Preview button ([team previews](previews.md#team-previews-manual-step-for-the-gateways-admin)). Opening
  a team session does not settle its waiting stop: it settles when the window
  moves on.
- **Waiting and done pushes.** A team host session that waits on a prompt,
  or stops, is an episode of the team's, like a person's: its operators and
  managers get one push each (never a viewer), under each member's own
  notify switch, mutes and rate cap. No stall classifier runs for a team.
- **Leaving a team ends what you hold open.** A member removed from the team
  (here, on another replica, or from the CLI) has the team host's pages,
  sockets and their event stream ended within 10 seconds; the page
  reconnects with the teams they are in then. A member who is added sees the
  team's sessions from their next page load.
- **A personal host becoming a team host.** That is the same machine
  reconnecting with a team token: its personal entry goes offline and a team
  entry comes online, and the team's view of its sessions **starts empty**.
  Nothing the sessions had moves: their history, asks, queued sends, names,
  pins and tags stay the personal owner's. To keep both, run two
  `muster-mirror` daemons on two tmux servers on the machine, one personal and
  one team; they show as two hosts, and neither's sessions appear under the
  other owner.
- **One connection at a time.** While the team host is connected, a second
  connection with its token is held for a manager's confirmation on
  `/teams/<id>/hosts`, instead of replacing it (a personal host's newer
  connection replaces the older one). The held `muster-mirror` logs "pending
  a manager's confirmation" and keeps retrying.
- **Moving the host: give the manager the code.** Each `muster-mirror`
  process draws an **attempt code** when it starts and sends it on every
  connect (the `X-Muster-Attempt-Code` header; the tunnel protocol is
  unchanged). A held one logs

  ```
  muster-mirror: held: team host build-01 is already connected from another machine; give this code to a team manager: K7QM-2XWD-9RTB
  ```

  once per process (later holds say "`muster doctor` shows this machine's
  code"), and `muster doctor` there reports "held: … give this code to a
  team manager: K7QM-2XWD-9RTB". 🔴 Anyone who can read that log (the
  user's journal, an admin, wherever it is shipped) can learn the code. The
  code is also in the file
  `-attempt-code-file` names (`MUSTER_MIRROR_ATTEMPT_CODE_FILE`, else
  `muster-mirror/attempt-code` in the user config directory, mode 0600;
  `-attempt-code-file=` on the command line writes none), removed when
  muster-mirror exits. The manager types it on the hosts page
  (case, dashes and spaces do not matter): that code's next attempt takes
  over within 3 minutes, and no other connection does, whatever its
  address. A restart draws a new code, so type the one the running process
  shows.
- **A `muster-mirror` that sends no code** (older than the code) cannot be
  confirmed: behind a proxy or a Kubernetes NodePort every machine shares one
  address, so nothing tells it apart. It is held with "upgrade muster-mirror
  on this machine, or stop the live host"; the hosts page says the same.
  Upgrade it, or stop the live host (the next connection is then taken at
  once).
- A held machine (or any kept copy of the token) can still use `/mirror/mcp`
  and `/mirror/ask` as any session the connected host lists; revoking and
  re-minting the token is what stops it. A host that disconnected first (a
  restart) is taken back at once. A muster-mirror whose old connection is
  half-open waits for the keepalive to end it, and then reconnects.
- **Team host officers (team sharing 2b.5).** A team's `"runtime": "host"`
  officer runs its instances on the team host its `host` names, as windows
  in that host's `agents` session, so the host needs `-interactive
  -agent-spawn` (and the officer's `repo`, if it names one), as a personal
  host does. Only the
  team's host is used: a member's personal `build-01` is never spawned on,
  even if it is the only `build-01` online. An instance's officer tools are
  served on the team host's MCP door. No session there is offered an
  owner-authority tool, so no step-up card is ever filed for a team. A team
  host officer that declares `connectors` is refused
  ([officers-builtin.md](officers-builtin.md#a-teams-host-officer-team-hosts)).
- **Leaving.** A manager revokes the token: the connection ends at the next
  recheck and the team's sessions on that host vanish. When an operator or a
  manager leaves, drops to viewer or is disabled, the team's tokens are marked
  rotate on that page: revoke and re-mint them.

## Tokens, revocation, rate limits

- muster re-checks each host's token every 30 seconds. A **revoked** token ends
  the host's connection and its open terminals at the next check, and removes the
  host from the list.
- If the database cannot verify the token twice in a row (about a minute), the
  host is disconnected. It stays listed as `offline`, like any other disconnect.
- Repeated bad tokens from one peer (10 a minute) get 429. A valid token is never
  refused by that limit.
- The tunnel is in-process state, so run **one** muster replica.

## Rolling upgrades

muster accepts hosts on tunnel protocol v1 or v2. A v1 host simply has no rendered
view. A v2 `muster-mirror` falls back to v1 against an older muster, so either
side can be upgraded first.

Newer capabilities are announced in the host's hello, without a version bump:
pasting into non-Claude panes, per-window registration, scrolling a pane's
history, resuming an ended session, and reporting each
Claude Code window's status (`busy`, `idle`, `waiting`) with the time Claude
Code wrote it (`statusSince`, from its sessions file's `statusUpdatedAt`), which
the [send queue](sending-and-step-up.md#queue-send-when-claude-code-is-idle)
waits on. A host that does not report status, or reports it without its time,
is never sent a queued message. Claude Code's `shell` (idle, with a background
shell still running) is reported as `idle`. The host maps it before it sends,
so a `muster-mirror` older than the mapping reports `shell` as unknown,
whatever muster runs.
The same way, a host reports each Claude Code window's **session id**
(`claudeSession`), which its [focus](focus.md) is keyed by. A host that does not
report it still works; its windows have no focus, and a message queued for one
records no session and is delivered as before (see below).

A **queued Claude Code message** records the Claude session the window held
when it was queued, and muster refuses to paste it into a window whose
reported session has changed since (Claude Code restarted in the same pane,
or `/clear`): it fails, saying "the window no longer holds the Claude session
this was queued for", rather than landing in the new session. The paste then
carries that session (`agentSession`, the field opencode's gated send already
uses) and a current `muster-mirror` checks it against the pane's session at
the moment it types, before the paste and again before its Enter. That closes
the gap between the host's last report and the paste. 🔴 **Compatibility:**
an older `muster-mirror` ignores the field on a Claude Code paste (its paste
path never reads it), so muster's own check against the reported session is
then the only one; an older muster never sends it, and a current host checks
nothing for a paste that names no session. A row queued before this (no
session recorded) is delivered as before.
And a waiting window's **pending action** (`pending`: a one-line summary of the
tool call it waits on, its tool's name, and the last thing Claude said — each
capped, with anything that looks like a secret redacted on the host — on at most 8
windows per report), which the [attention queue](attention.md#what-is-in-it)
shows. An older muster ignores it; a host that does not send it gets muster's
generic "waiting" line.
And, with `-preview`, how many web servers each window offers to preview and
how many previews of it are open (a `previews` message of its own, counts
only: [previews.md](previews.md#what-muster-is-told)), from which the session
views draw their Preview button. An older muster drops the message; a host
that does not send it has no Preview button on its windows.

The time is Claude Code's, measured on Claude Code 2.1.289 (2026-10-15, one
Linux host, about 40 minutes of every live sessions file, read-only). The
CLI's session writer stamps `statusUpdatedAt` with the current time on every
write that carries a `status`. Across 122 observed status writes it moved on
every one, including all 6 into `idle` (4 from `busy`, 2 from `waiting`). One
turn lasted 0.86 s, shorter than the host's 5 s refresh, and its `idle` still
carried the newer time. No session re-wrote `idle` while already idle.
Re-stamps while `busy` do happen. They do not matter here, because `busy`
holds the queue whatever its time. An older host is
never asked for them, and an older muster never asks. A host that registers
windows still sends a per-session list too, so an older muster shows one card per
session as before. An older, per-session host is capped at 64 sessions.
