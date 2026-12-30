# Codex in containers

What muster runs in containers of its own can run in **Codex** instead of Claude Code: a chat
with your chief, an officer, and an agent started for a task.

> **It is billed by use.** Codex in a container spends on an **OpenAI API key**, not on a
> ChatGPT plan. Being signed in to ChatGPT, or to Codex on one of your machines, pays for
> none of it.

On one of your own machines there is nothing to set up here. Choose Codex for the chief under
**Account → Chief**, or for an officer in its form, and it uses that machine's own sign-in
([chief.md](chief.md), [officers-builtin.md](officers-builtin.md#running-one-as-codex)).

## Turning it on

It is off until you do all of this:

1. Make an OpenAI API key, in a project of its own at
   [platform.openai.com](https://platform.openai.com), and **set a monthly limit on that
   project**. muster's limits below are its own count; the project's is OpenAI's.
2. Give muster the key and the switch, then restart it.

   | | |
   |---|---|
   | Docker Compose, with the [chief-container](chief.md) add-on | `MUSTER_CODEX_CONTAINERS=1` and `MUSTER_CODEX_OPENAI_API_KEY=…` in `.env` |
   | Kubernetes | a Secret with the key `MUSTER_CODEX_OPENAI_API_KEY`, then `codexContainers.enabled=true` and `codexContainers.existingSecret=<its name>` |

3. Restart the chief (**Stop**, then **Start**) if its image is older than this feature. Until
   then a Codex chat says so and sends nothing.
4. For agents started for a task, `MUSTER_AGENT_CC_BYPASS_TASKS=1` too: Codex has nobody to
   ask in a container, so it runs only where agents run commands without asking.

`muster doctor` and **Account → Features** say whether it is on, or what is missing. Only the
admin's chief, officers and agents are offered it: the key is theirs.

## Using it

- **A chat with the chief.** In the chat list, open the arrow beside **New chat**, pick a
  model under **Codex**, and tap **Start**. **Continue in a new session** offers it too. It
  cannot be made the primary chat, since every message to your chief would then be billed.
- **An officer.** In its form choose **On muster's servers**, and **It runs: Codex**. "Let
  muster choose" never picks this for you. Its page then offers the models.
- **An agent for a task.** Tell your chief to use Codex, or pick it on the card that asks which
  model to run. In the API it is `POST /api/agents` with `"kind": "claude-code"` and
  `"model": "gpt-6.2-sol"`, or another model from the table below.

Each keeps its model. Claude Code stays the default everywhere. The chief's primary chat cannot
be put on Codex.

**Going back to a version of muster from before this feature:** unset all four
`MUSTER_CODEX_*` settings and restart, delete the Codex chats, messages included, then go back. The older version does not know them, and would hand what is
written in one to the chief's primary Claude Code chat. The statements are at the top of
`internal/db/migrations/0269_codex_containers.sql`, and of `0270_codex_container_agents.sql` for
agents and officers.

## What it costs, and the limits

| setting | default | |
|---|---|---|
| `MUSTER_CODEX_DAILY_USD` | `20` | the most all of it together may spend in a day (UTC) |
| `MUSTER_CODEX_CHAT_USD` | none | the most one conversation may ever spend: a chat's, or an agent's for its task. An officer goes by the day's limit alone |

At a limit nothing is sent. A chat shows a card, an officer is not woken for new work, and an
agent's turn ends saying so. Close to one, a message can be refused with some money left: muster
first sets aside the most that message could cost, and the refusal says how much that is and
how much is left. Such a message was sent to OpenAI to be counted (see below), and no model was
run on it.

OpenAI reports how many tokens a request used and not what it cost, so muster counts the
money from [OpenAI's published prices](https://developers.openai.com/api/docs/pricing), in US
dollars per million tokens:

| model | read | read again (cached) | written to the cache | answer |
|---|---|---|---|---|
| GPT-6.2 Sol | 2 | 0.10 | 2.50 | 10 |
| GPT-6.3 Astra | 8 | 0.40 | 10 | 40 |
| GPT-6.1 Terra | 1 | 0.05 | 1.25 | 5 |
| GPT-6 Luna | 0.10 | 0.01 | 0.125 | 0.50 |
| GPT-6.2 Astra | 8 | 0.40 | 10 | 40 |
| GPT-6.1 Sol | 2 | 0.10 | 2.50 | 10 |
| GPT-6 Astra | 10 | 1 | 12.50 | 50 |
| GPT-6 Sol | 2 | 0.20 | 2.50 | 10 |

A request that reads more than 272,000 tokens costs twice as much to read and one and a half
times as much to answer, all of it. Codex is told to shorten a conversation at 200,000, so that
an ordinary chat stays under that.

- **A model that is not in this table is never run.** The table is
  `internal/openaiprice`; a new model needs a release of muster.
- **Before a request is sent, the most it can cost is set aside**, so several chats at once
  cannot pass the limit together. Afterwards it is replaced by what the request did cost. How
  much there is to read is [OpenAI's own count](https://developers.openai.com/api/docs/guides/token-counting),
  asked for just before, at most 60 times a minute for one agent. Where there is none, muster
  counts a token for every byte, which is several times too many; after three failures in a row
  it does so for five minutes before it asks again. The rest is the longest answer the request may get.
- **When that is not known** (you stopped the turn, the connection broke, muster restarted)
  the whole amount set aside is counted. A day with many stopped turns therefore counts more
  than OpenAI charges, never less.
- ⚠ **What can make the count too low:** OpenAI raises a price before muster's table is
  updated, or your key's project has regional processing (10% more). That is what the limit
  on the project is for.

## What Codex may do there

Like Codex on a machine, it **asks you before it acts for you**: a tool that sends, starts,
restarts, renames or lends something waits for your confirmation on your phone, or with your
passkey. Reading, and asking you a question, need none. An officer's own tools need none
either: each that reaches further already waits for you. Claude Code is unchanged.

**In a chat with the chief it has muster's tools and nothing else**: it cannot run commands, or
read or change files, in the container, also where Claude Code there can. A command could find
the container's muster token and use it as the Claude Code chat beside it, which is not asked
for your confirmation.

**An officer or an agent has a container to itself.** muster knows it runs Codex by its own
record, whatever a call from there says or leaves out. So it may run commands there where
Claude Code would without asking (an officer, an agent where you turned that on).

### How it differs from Claude Code beside it

| | Claude Code | Codex |
|---|---|---|
| the model's credential in the container | a Claude account's token, unless it is on a key of muster's | none of OpenAI's, ever. A container that runs Codex alone has no Claude token either |
| commands, and the files and network of the container | yes, as its setup allows | in a chat with the chief none; in a container that runs Codex alone the same, muster's own token included, for git and `gh` |
| its own sandbox | none | none: it needs what a locked-down pod does not allow |
| muster's tools that act for you | run at once | wait for your confirmation |
| other MCP servers | those the image and the chief's setup register | muster's only |
| a repository's own settings | `.claude/` applies | `.codex/` does not: no provider, server, hook or approval of its own. Its skills do, as Claude Code's do |
| `AGENTS.md`, `CLAUDE.md` in a repository | read by itself | where it can read files, it is told to read them |
| web search, image generation, plugins, apps | Claude Code's own | off |
| something left running after a turn | goes on | is ended with the turn, unless it took `CODEX_HOME` out of its own environment, which is how it is found |
| a terminal in the browser | yes | no |

What an agent's or officer's Codex can do with the container's token and no tap from you is what
needs none as a tool either: report on its own task, and use the connectors you gave it. It
can report over muster's API as well as by tool. Where the task belongs to an outside tracker, the
API refuses it, and the tool waits for your confirmation (an officer's is refused).

⚠ An officer's chats share one container, as in Claude Code. Its Codex keeps each chat's
conversation apart and drops instructions one left in another's folder, and ends what it can
find that a turn left running. That is order, not a wall: a program that sets out to can still change shared files.

## How it works

```
container                                 muster                          OpenAI
ccd ── starts, one turn ── Codex
                            │  POST /llm/v1/responses                      
                            ├── the container's own token ──► model door ── the key ──► api.openai.com
                            └── the container's own token ──► POST /mcp
```

- **The key is in muster and nowhere else.** It is added to the request as it leaves, and
  taken out of anything that comes back. OpenAI's own words about a refused key quote part of
  it, so they are neither passed on nor written down.
- **The model door** (`POST /llm/v1/responses`) serves an agent whose container runs Codex,
  by muster's own record of it, or a request that names a Codex chat of the agent whose token
  it carries. The model is the one recorded, whatever the request says, and the speed is always
  the standard one. The request is written anew from a list of the fields muster knows the cost
  of (`internal/openaireq`): a tool that OpenAI itself would run (a web search, a program,
  another server), a file or picture it would fetch, and any kind of input the list does not
  name refuse the request, and any other field is left out.
- **`ccd`** starts Codex's app-server for each turn and ends it with the turn. The
  conversation is on the agent's volume, under `/data/codex`. A turn counts against
  `CCD_MAX_SESSIONS` while it runs.
- **The image** holds a fixed version of the app-server, checked by its digest. It is not the
  `codex` command, and has no way to sign in. `ccd codex-check`, part of the image's test,
  runs it against a stand-in in a repository with a hostile `.codex`.
- **The book** is `codex_llm_requests` ([schema.md](schema.md)): numbers only, one row a
  request.

## Left out

A chief in a container, as a whole, and its primary chat run Claude Code; so do a worker
pool's jobs. Codex has no terminal page here, and what it spends is not on the Usage page yet.
An officer still needs a Claude account on the server, which its container does not get, so
that it can be changed back.
