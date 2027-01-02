<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/lockup-horizontal.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/brand/lockup-horizontal-on-light.svg">
  <img src="docs/brand/lockup-horizontal-on-light.svg" width="350" height="74" alt="muster">
</picture>

# muster

### Every coding agent on every machine, in one list on your phone.

[![CI](https://github.com/ZacxDev/muster/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ZacxDev/muster/actions/workflows/ci.yml?query=branch%3Amain)
[![Latest release](https://img.shields.io/github/v/release/ZacxDev/muster?label=release&color=e5b84b)](https://github.com/ZacxDev/muster/releases/latest)
[![License: MIT](https://img.shields.io/github/license/ZacxDev/muster?color=7c5cff)](LICENSE)
[![Go version](https://img.shields.io/github/go-mod/go-version/ZacxDev/muster)](go.mod)

<img src="docs/img/hero.gif" width="300" alt="On a phone: the sidebar lists every session on two machines, called by their work. Searching 'opencode' finds the opencode session and 'codex' finds the two Codex windows; one Codex window opens as a live terminal. The Claude Code session 'Rate-limit the public API' then asks whether to limit per API key or per client IP, and its question shows on the Asks page with a count; one tap opens its chat, Per API key and Submit answer it, the session runs its tests and says it is done, and the list ends with nothing waiting">

</div>

## What it is

muster is a self-hosted server that puts every coding agent session on every
one of your machines into one list on your phone: **Claude Code, Codex,
opencode** (any model, OpenRouter included) **and anything else you run in
tmux.** When a Claude Code session needs you, you get a push, answer from your
phone, and it carries on.

It is for people who run several coding agents at once, on one machine or
many, and want to see and steer them away from the keyboard. Everything stays
on your machines and your own Tailscale network: muster starts on this machine
at a `http://localhost` address, and your phone and other machines join over
your tailnet.

## How it works

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/img/how/overview-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/img/how/overview-light.svg">
  <img src="docs/img/how/overview-light.svg" width="480" alt="You, on your phone or computer, are at the top. Below you are three things. The chief: you talk to it, and it finds the right session for the work. Asks: questions waiting for your answer, which goes back to the agent that asked. Pages: results from your agents to look at and share. Below those are your agents: sessions, which are Claude Code, Codex and others on your machines, and officers, which each have one standing job and wake to do it. At the bottom are tasks, the shared to-do list your agents work from and add to.">
</picture>
</p>

The chief, officers and pages are optional. Each part has
[a picture below](#the-parts-in-pictures), and an example in
**[How muster works](docs/how-it-works.md)**.

What runs where:

```mermaid
flowchart LR
  phone["Your phone<br/>(installable web app)"]
  subgraph server_machine["One of your machines"]
    server["muster server<br/>(Go + Postgres, Docker Compose)"]
  end
  subgraph machines["Each of your machines"]
    tmux["tmux windows<br/>Claude Code, Codex, opencode, shells"]
    mirror["muster-mirror"]
    tmux <--> mirror
  end
  phone -- "your tailnet (tailscale serve)" --> server
  mirror -- "dials out" --> server
```

1. A server (one Go binary and Postgres, in Docker Compose) runs on one of your
   machines, reached over your tailnet through `tailscale serve`.
2. On each machine, `muster-mirror` dials out to it and mirrors every tmux
   window as a **mirrored session**; a message from your phone is typed into
   that same session, so it is all there when you are back at the keyboard.
3. Your phone opens the server as an installable web app (a PWA).

muster sees only sessions inside tmux, and the one-prompt install sets up
mirrored sessions only. How to bring a session you already have into tmux, and
how mirrored sessions differ from the opt-in **dispatched agents** that muster
starts in Kubernetes pods:
[docs/mirroring.md](docs/mirroring.md#mirrored-sessions-and-dispatched-agents).
The components and what each trusts: [docs/architecture.md](docs/architecture.md).

## Quick start

**1. Install muster on this machine.** Paste this one prompt into the coding
agent (Claude Code, Codex, opencode, Gemini CLI, …) on the machine that should
run muster:

```text
Set up muster for me. Download its install guide with `curl -fsSL -o muster-install.md https://github.com/ZacxDev/muster/releases/latest/download/INSTALL.md`, read that whole file and follow it step by step. If that download fails, stop and tell me what it printed; never work from another copy of the guide, such as the one on the main branch, or from memory. Ask me everything you need in one go up front, then do the rest yourself. Where the guide and the machine disagree, trust `muster doctor`, each command's `--help` and the code at https://github.com/ZacxDev/muster over memory.
```

The agent downloads [INSTALL.md](INSTALL.md), a guide written for agents to
execute, from the newest release, asks its questions once, up front, installs
muster and finishes with `muster doctor`
([docs/onboarding.md](docs/onboarding.md)). Or do it by hand, with Docker
(Compose v2) and tmux: this one line starts muster with every secret generated.

```sh
curl -fsSL https://github.com/ZacxDev/muster/releases/latest/download/install.sh | sh
```

**2. Start an agent in tmux:** `tmux new -A -s work claude`. It shows up in
muster at its `http://localhost` address. On each further machine, paste the
same prompt and tell the agent muster already runs.

**3. Add your phone** over Tailscale (on iOS, then add the app to the Home
Screen for push): [docs/quickstart-local.md](docs/quickstart-local.md#add-your-phone).

## The parts, in pictures

- **[Asks](docs/how-it-works.md#asks-an-agent-needs-you):** an agent that is stuck
  asks you, and your answer goes back to the same session.
- **[The chief](docs/how-it-works.md#the-chief-work-finds-the-right-session)**
  (optional): passes work to the session already on it, or asks you.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/img/how/asks-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/img/how/asks-light.svg">
  <img src="docs/img/how/asks-light.svg" width="400" alt="Two columns, a session and you. 1: the session gets stuck and asks you. 2: the question reaches you, here “Merge now?” with the buttons “Merge it” and “Wait for me”. Meanwhile the session waits for you. 3: you tap an answer. 4: the same session reads your answer and carries on.">
</picture>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/img/how/chief-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/img/how/chief-light.svg">
  <img src="docs/img/how/chief-light.svg" width="400" alt="You hand the chief work, or a task arrives. Either way the chief looks at what each session is on, here the sign-in page, billing emails and release notes. When one clearly fits, that session gets the work. When none does, or the chief is unsure, you decide.">
</picture>
</p>

- **[Officers](docs/how-it-works.md#officers-a-standing-job)** (optional): one
  standing job each; they wake for it and ask before anything goes out.
- **[Tasks](docs/how-it-works.md#tasks-the-to-do-list):** the to-do list you share
  with your agents, where you have the last word.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/img/how/officers-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/img/how/officers-light.svg">
  <img src="docs/img/how/officers-light.svg" width="400" alt="A loop of four steps. 1: there is something for the officer to do, because of a schedule, because you pressed Run now, or because a message arrived. 2: the officer wakes and does the work. 3: it asks you first; nothing is posted or sent until you say yes. 4: it goes to sleep until there is more to do, and next time it starts again at 1.">
</picture>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/img/how/tasks-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/img/how/tasks-light.svg">
  <img src="docs/img/how/tasks-light.svg" width="400" alt="A task moves through four stages. Open: written down, not started. An agent picks it up and it is in progress: someone is on it. The agent has finished and it is ready for review: you are told, and look. You say it is done and it is complete: you looked, and you agree. If the work is not right yet, it goes from ready for review back to in progress.">
</picture>
</p>

- **[Pages](docs/how-it-works.md#pages-something-to-look-at)** (optional): an agent
  makes something to look at or fill in, and the answers come back to it.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/img/how/pages-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/img/how/pages-light.svg">
  <img src="docs/img/how/pages-light.svg" width="400" alt="1: an agent makes a page, to show or ask something. 2: the page is private at first, and only you can open it. 3: it is shared, one of two ways: you share it with one tap, or the agent shares it and you are told. 4: it is open to others, and anyone with the link can look. 5: the answers people give come back to the agent that made it.">
</picture>
</p>

## Features

<table>
<tr>
<td align="center" valign="top" width="33%">
<img src="docs/img/sidebar.png" width="220" alt="The sidebar on a phone: every session on two machines and the dispatched agents, like channels in a chat app. Claude Code sessions are called by their work ('Speed up the task-list endpoint', with its current focus under it); a Codex window, an opencode window and shells by their machines' labels ('web-lint:1', 'csv-import:1', 'api-logs:1'); the open session is marked"><br>
<a href="docs/mirroring.md"><b>Every session, one list</b></a><br>
<sub>Every tmux window on every machine, Claude Code, Codex, opencode and shells alike, with the ones waiting on you first.</sub>
</td>
<td align="center" valign="top" width="33%">
<img src="docs/img/ask-card.png" width="220" alt="A Claude Code session, 'Write the 2.4 release notes', on a phone: its question, whether to tag and publish v2.4.0 now, drawn as a form with Publish now, Hold for review and Other, and a Submit answers button"><br>
<a href="docs/attention.md"><b>Agents ask instead of stopping</b></a><br>
<sub>A Claude Code question becomes a form on your phone, pushed with its text; answer it and the session carries on. One-time setup per machine.</sub>
</td>
<td align="center" valign="top" width="33%">
<img src="docs/img/tool-context.png" width="220" alt="A Claude Code session, 'Speed up the task-list endpoint', rendered as a chat on a phone"><br>
<a href="docs/sending-and-step-up.md"><b>A chat, not a terminal</b></a><br>
<sub>A Claude Code session reads as a chat, with the message box under your thumb.</sub>
</td>
</tr>
<tr>
<td align="center" valign="top">
<img src="docs/img/dictation.png" width="220" alt="A Claude Code session's message box on a phone, the microphone recording"><br>
<a href="docs/dictation.md"><b>Talk instead of typing</b></a><br>
<sub>Optional dictation: tap the mic and speak, and read the transcript in the box before you press Send.</sub>
</td>
<td align="center" valign="top">
<img src="docs/img/queue-next.png" width="220" alt="A busy Claude Code session, 'Migrate billing to Stripe webhooks', on a phone, with two messages queued above its box: the queue sends one at a time, each when Claude Code has been idle a while"><br>
<a href="docs/sending-and-step-up.md#queue-send-when-claude-code-is-idle"><b>Queue the next message</b></a><br>
<sub>Queue messages while the agent works: the server sends each one once Claude Code has been idle for 30 s, even with your phone closed.</sub>
</td>
<td align="center" valign="top">
<img src="docs/img/officer-ask.png" width="220" alt="The Asks page on a phone: an officer asks whether to write up a proposal, with three options to tap"><br>
<a href="docs/officers-builtin.md"><b>Officers and a chief</b></a><br>
<sub>Optional: standing agents with a job, which can ask you on the Asks page, and a chief you can ask what every session is on.</sub>
</td>
</tr>
</table>



Every feature, what it needs and the `.env` lines that turn it on:
[docs/features.md](docs/features.md). The long version of this page (what you
get, notifications, the core and the optional features, the comparison with
Remote Control, the limits): [docs/overview.md](docs/overview.md).

## Ecosystem

muster grows with what you plug into it.

- **Plugins** bring your other inboxes to muster: email, a chat, a forum, a
  support desk. Your agents read what arrives and draft the answers, and
  nothing is sent until you approve the exact words, unless you choose to
  let muster answer someone you trust automatically.
- **Officers** are agents with one standing job, such as answering support,
  writing release notes or testing each change. Each works on its own and
  asks you before anything leaves.
- **Together**, a plugin and an officer make an assistant for one channel:
  it handles the routine messages, brings you the ones that need you, and
  sends only the replies you approve.

Anyone can build one and share it. See what exists and how to list yours in
[Building on muster](docs/ecosystem.md), build your first plugin with
[Build a plugin in 15 minutes](docs/plugins-quickstart.md), and give it an
officer with
[Recipe: a specialised officer with its own plugin](docs/officer-plugin-recipe.md).

<!-- MEDIA SLOT (ecosystem): the film goes here, then 2-3 stills in a row
     (a message arriving, the draft on the Asks page, the reply sent).
     Add them once shot; no placeholder images. -->

## Install options

Every release publishes these assets on its
[release page](https://github.com/ZacxDev/muster/releases/latest), with a
`checksums.txt` of their sha256.

| option | what you download | for | guide |
|---|---|---|---|
| **Docker Compose** (recommended) | `install.sh`, or `docker-compose.yml` with `env.example` saved as `.env` (the chief's container, optional: `chief-container.yml` saved as `addons/chief-container.yml`) | the server on one machine; the images come from GHCR | [docs/quickstart-local.md](docs/quickstart-local.md) |
| **Helm chart** | `muster-<X.Y.Z>.tgz` | the server on Kubernetes, and dispatched agents | [docs/kubernetes.md](docs/kubernetes.md) |
| **The muster binary** | `muster_<os>_<arch>.tar.gz` | each machine: the CLI (`muster doctor`, tasks and the rest from a terminal) and `muster host`, the daemon that shows its tmux sessions (also run as `muster-mirror`, a symlink) | [docs/cli.md](docs/cli.md), [docs/mirroring.md](docs/mirroring.md) |
| **Mirror daemon** (deprecated name) | `muster-mirror_<os>_<arch>.tar.gz` | the same binary under its old name, for older installers; it leaves the release after the deprecation period | [docs/releases.md](docs/releases.md#what-a-release-contains) |
| **Linux packages** (opt-in) | `muster_linux_<arch>.deb`, `muster_linux_<arch>.rpm` | the binary and its `muster-mirror` symlink in `/usr/bin`, for every user (it replaces an older release's `muster-mirror` package): `apt`/`dnf` install, or `install.sh` with `MUSTER_PACKAGE=deb` or `rpm` | [docs/releases.md](docs/releases.md#installing-by-platform) |
| **Homebrew** | `muster.rb` (`muster-mirror.rb` is a deprecated alias of it) | macOS and Linux: `brew install zacxdev/muster/muster` once the tap is published (it needs the release's tap token); until then these formula files in a local tap | [docs/releases.md](docs/releases.md#homebrew-and-scoop) |
| **Windows** (CLI only) | `muster_windows_<arch>.zip`, or Scoop with `muster.json` | the CLI on Windows; `muster host` does not run there (it needs tmux): use WSL for that | [docs/releases.md](docs/releases.md#installing-by-platform) |
| **From source** | a clone of this repository | working on muster | [docs/development.md](docs/development.md) |

`<arch>` is `amd64` or `arm64` everywhere; the archives' `<os>` is `linux` or
`darwin`; Windows gets the CLI only. Every download is in `checksums.txt` and
carries a build-provenance attestation ([verify](docs/releases.md#verifying-a-download)).
There is no server binary: the server ships as the container image the Compose
file and the chart run.

<details>
<summary><b>Install from inside Claude Code, or as a skill</b></summary>

The one prompt above is the main path. In Claude Code you can instead add this
repository as a plugin marketplace and install the `muster` plugin:

```text
/plugin marketplace add ZacxDev/muster
/plugin install muster@muster
```

Then ask Claude Code to "set up muster". The plugin holds one skill,
`muster-setup`, which downloads the same [INSTALL.md](INSTALL.md) from the
newest release and follows it, so it never carries a copy of the steps.

Other coding agents can install the same skill with the
[skills](https://skills.sh) CLI:

```text
npx skills add ZacxDev/muster --skill muster-setup
```

This is muster by ZacxDev. Other repositories publish unrelated
skills named `muster`, so install it by this repository's name, not by
searching for the word.

</details>

## Requirements

- **Docker with Compose v2** on the machine that runs the server, or a
  Kubernetes cluster for the Helm chart.
- **tmux on every machine** whose sessions you want to see: muster sees only
  sessions inside tmux. What each machine needs is checked by
  [INSTALL.md, "Preflight (every machine)"](INSTALL.md#step-0-preflight-every-machine).
- **Linux.** macOS machines are experimental; there is no Windows support.
- **Tailscale** for your phone and your other machines. On iOS, install the app
  to the Home Screen before it can receive push.

What it does not do, or has not proven: [docs/limits.md](docs/limits.md).

## Learn more

- [Documentation index](docs/README.md) and the [glossary](docs/glossary.md)
- [Every feature and what it needs](docs/features.md), and a
  [guide per optional feature](docs/README.md#set-it-up-the-core-first-then-one-feature-at-a-time)
- [muster compared with other ways to reach coding agents from a phone](docs/comparison.md)
- [The anonymous usage ping](docs/usage-ping.md): what muster sends once a day,
  and how to turn it off (`MUSTER_USAGE_PING=off`)
- [Contributing](CONTRIBUTING.md), the [Code of Conduct](CODE_OF_CONDUCT.md)
  and the [security policy](SECURITY.md)
- [Releases](https://github.com/ZacxDev/muster/releases) and
  [Discussions](https://github.com/ZacxDev/muster/discussions)

## License

MIT. See [LICENSE](LICENSE).
