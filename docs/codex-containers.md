# Codex in containers

A chat with your chief can run in **Codex** instead of Claude Code, where the chief runs in
a container.

> **It is billed by use.** Codex in a container spends on an **OpenAI API key**, not on a
> ChatGPT plan. Being signed in to ChatGPT, or to Codex on one of your machines, pays for
> none of it.

On one of your own machines there is nothing to set up here: choose Codex for the chief under
**Account → Chief**, and it uses that machine's own sign-in
([chief.md](chief.md)).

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

`muster doctor` and **Account → Features** say whether it is on, or what is missing. Only the
admin's chief is offered it: the key is theirs.

## Using it

In the chat list, open the arrow beside **New chat**, pick a model under **Codex**, and tap
**Start**. **Continue in a new session** offers it too. A chat keeps its model for its life.

Claude Code stays the default everywhere. A Codex chat cannot be made the primary chat, and
the primary chat cannot be put on Codex, since every message to your chief would then be
billed.

**Going back to a version of muster from before this feature:** unset all four
`MUSTER_CODEX_*` settings and restart, delete the Codex chats, messages included, then go back. The older version does not know them, and would hand what is
written in one to the chief's primary Claude Code chat. The statements are at the top of
`internal/db/migrations/0269_codex_containers.sql`.

## What it costs, and the limits

| setting | default | |
|---|---|---|
| `MUSTER_CODEX_DAILY_USD` | `20` | the most all Codex chats together may spend in a day (UTC) |
| `MUSTER_CODEX_CHAT_USD` | none | the most one chat may ever spend |

At a limit the chat shows a card and nothing is sent. Close to one, a message can be refused
with some money left: muster first sets aside the most that message could cost, and the refusal
says how much that is and how much is left. Such a message was sent to OpenAI to be counted (see
below), and no model was run on it.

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

## What a Codex chat may do

Like Codex on a machine, it **asks you before it acts for you**: a tool that sends, starts,
restarts, renames or lends something waits for your confirmation on your phone, or with your
passkey. Reading, and asking you a question, need none. Claude Code's chats are unchanged.

It has **muster's tools and nothing else**: it cannot run commands, or read or change files, in
the container, also where Claude Code there can. A command could find the container's muster
token and use it as the Claude Code chat beside it, which is not asked for your confirmation.

### How it differs from Claude Code beside it

| | Claude Code | Codex |
|---|---|---|
| the model's credential in the container | a Claude account's token, unless the chief is on a key of muster's | none |
| commands, and the files and network of the container | yes, as the chief's setup allows | none |
| muster's tools that act for you | run at once | wait for your confirmation |
| other MCP servers | those the image and the chief's setup register | muster's only |
| a repository's own settings | `.claude/` applies | `.codex/` does not: no provider, server, hook or approval of its own. Its skills do, as Claude Code's do |
| `AGENTS.md`, `CLAUDE.md` in a repository | read by itself | not read |
| web search, image generation, plugins, apps | Claude Code's own | off |
| a terminal in the browser | yes | no |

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
- **The model door** (`POST /llm/v1/responses`) serves a request only when it names a Codex
  chat of the agent whose token it carries. The model is the chat's, whatever the request
  says, and the speed is always the standard one. The request is written anew from a list of
  the fields muster knows the cost of (`internal/openaireq`): a tool that OpenAI itself would
  run (a web search, a program, another server), a file or picture it would fetch, and any kind
  of input the list does not name refuse the request, and any other field is left out.
- **`ccd`** starts Codex's app-server for each turn and ends it with the turn. The
  conversation is on the agent's volume, under `/data/codex`. A turn counts against
  `CCD_MAX_SESSIONS` while it runs.
- **The image** holds a fixed version of the app-server, checked by its digest. It is not the
  `codex` command, and has no way to sign in. `ccd codex-check`, part of the image's test,
  runs it against a stand-in in a repository with a hostile `.codex`.
- **The book** is `codex_llm_requests` ([schema.md](schema.md)): numbers only, one row a
  request.

## Left out

The chief's primary chat, officers, and agents started for a task still run Claude Code in a
container. On one of your machines each can run in Codex already. A Codex chat has no terminal
page, and what it spends is not on the Usage page yet.
