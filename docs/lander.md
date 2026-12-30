# The Lander

The Lander is a merge queue that is the only thing allowed to change your
repository's main branch. An agent asks it to land a pull request. It has two
independent reviewers read the change, tests it on top of main together with at
most two others, and moves main to exactly the commit that was tested. Nobody
taps anything per change; you can hold any change, and stop all of it.

It is off unless you set it up. Why it is built this way, its states, what
happens when the server stops half way, and the threat model:
[design/lander.md](design/lander.md).

- [What you need](#what-you-need)
- [Setting it up](#setting-it-up)
- [Asking](#asking)
- [The reviewers](#the-reviewers)
- [Your page](#your-page)
- [The scoreboard](#the-scoreboard)
- [Practice first](#practice-first)
- [In an emergency](#in-an-emergency)
- [Releases and other tools that write to main](#releases-and-other-tools-that-write-to-main)
- [Limits](#limits)

## What you need

- A muster server with a database, and [shareable pages](pages.md) on
  (`MUSTER_PAGES=1`) for the scoreboard. One Lander per server, for one
  repository, belonging to the server's operator.
- A public repository on github.com. (The reviewers fetch it without signing
  in. GitHub offers rulesets on a private repository only on a paid plan.)
- A GitHub Actions workflow that runs on a push to `lander-batch/**` and has a
  job that succeeds only when everything that matters did.
- A Linux machine of yours with [muster-mirror](mirroring.md), `git`,
  [bubblewrap](https://github.com/containers/bubblewrap) (`bwrap`), Claude Code
  and Codex, each signed in with a subscription.

## Setting it up

### 1. The workflow

Add the Lander's branches to the push trigger:

```yaml
on:
  push:
    branches: [main, 'lander-batch/**']
```

🔴 A batch may still be thrown away, so **no job that publishes or writes may run
for it**. Give each such job a condition that names main or a tag, for example
`if: ${{ github.ref == 'refs/heads/main' }}`. Do not add `lander-build/**`: the
tree is put together there, one push per change.

### 2. The GitHub App

Create an App for the Lander alone (GitHub → Settings → Developer settings →
GitHub Apps → New). No webhook. Install it on the one repository. Repository
permissions:

| permission | level | for |
|---|---|---|
| Contents | read and write | the batch branches, the merges, moving main |
| Workflows | read and write | a change that touches `.github/workflows/`. GitHub lists this permission for creating and moving a ref ([endpoints](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps#repository-permissions-for-workflows)); without it such a change is refused and waits |
| Actions | read and write | reading a run and its jobs, running failed ones again once, stopping a run nobody needs |
| Pull requests | read | the pull requests, their files and comments |
| Rulesets | read | the rule that protects main |
| Metadata | read | (GitHub adds it) |

Nothing else, and above all **not Administration**: with it the Lander could
change the rule that binds it. The Lander's token carries whatever the App was
granted, so what you grant here is what it can do.

Generate a private key and keep the `.pem` for step 4.

### 3. The rule

This makes the Lander's App the only one who may change main. Your own account is
**not** on the bypass list, on purpose: your agents may be signed in as you.

```json
{
  "name": "Only the Lander changes main",
  "target": "branch",
  "enforcement": "active",
  "conditions": { "ref_name": { "include": ["refs/heads/main"], "exclude": [] } },
  "rules": [
    { "type": "update", "parameters": { "update_allows_fetch_and_merge": false } },
    { "type": "deletion" },
    { "type": "non_fast_forward" }
  ],
  "bypass_actors": [
    { "actor_type": "Integration", "actor_id": 123456, "bypass_mode": "always" }
  ]
}
```

Put the App's id (its settings page shows it) in `actor_id`, save the file, and
do this **last**, once the Lander has practised:

```sh
gh api -X POST repos/OWNER/REPO/rulesets --input lander-ruleset.json
```

The rule must not ask for a pull request or for linear history: the Lander moves
main to a merge commit itself. Classic branch protection may stay beside it.
Required status checks there are met, because the batch's commit already carries
them.

### 4. The server

```sh
MUSTER_LANDER='{"repo":"OWNER/REPO","owner_id":1234567,"app_id":123456,
  "workflow":".github/workflows/ci.yml","required_jobs":["publish gate (every test job green)"]}'
MUSTER_LANDER_APP_KEY='<the .pem>'
MUSTER_LANDER_REVIEW_KEY='<openssl rand -hex 32>'
```

`owner_id` is `gh api users/OWNER --jq .id`. Each field:
[configuration.md](configuration.md#muster-server-the-lander). The log then says
`lander: ON`. It starts practising (`"mode":"shadow"`).

`required_jobs` are needed on top of the whole run having succeeded, because
GitHub calls a run a success when a job in it was skipped. Name the job that
notices that.

### 5. The reviewers' machine

```sh
mkdir -p ~/.muster/reviewers/claude ~/.muster/reviewers/codex && chmod -R go= ~/.muster/reviewers
CLAUDE_CONFIG_DIR=~/.muster/reviewers/claude claude auth login
CODEX_HOME=~/.muster/reviewers/codex codex login
(umask 077; cat > ~/.muster/reviewers/key)     # paste MUSTER_LANDER_REVIEW_KEY, then Ctrl-D
muster lander review                            # says what is missing, if anything
```

Sign each in **by itself**, with the subscription you already have. A copy of your
everyday sign-in would be renewed in two places, which can sign you out of both.

Then have it run on its own, as a [scheduled host job](host-jobs.md):

```json
{ "name": "lander-reviews", "command": ["/usr/local/bin/muster", "lander", "review"], "cron": "*/5 * * * *", "timeoutSeconds": 7200, "title": "Reviews for the Lander" }
```

Its credential is the `muster` CLI's own ([cli.md](cli.md#configuration)): your
personal token in `~/.muster/muster.env`. A program outside the system's
directories may need `--show <directory>`, and a full path in `--claude` or
`--codex`.

## Asking

A session calls `land_request{pr}`; from a shell, `muster lander ask <pr>`. The
pull request must be open, not a draft, into main, and from a branch of the
repository itself: **a fork is refused**, because its code would run in your CI
with your repository's rights.

A request is for the commit the pull request is at. A push ends it: push first,
then ask again. The session is told how it ended, and `land_status{pr}` (or
`muster lander status <pr>`) says why, with the failed test or each reviewer's
findings.

In order, a change waits for:

1. its own tests to pass;
2. both reviewers to approve that exact commit;
3. its turn. At most three are tested together. A change that touches a core
   path (sign-in, permissions, migrations, release and CI code, the Lander) is
   tested alone.

When the tests of several fail together, the failed ones are run once more; if
they fail again the batch is halved until the bad change is alone. It is sent
back, and the others land.

## The reviewers

One is Claude, one is Codex, and neither knows of the other. Each gets the change
as a diff and the code it applies to, and nothing about who wrote it, which
session, branch or pull request it is, or what was said about it. Each runs in a
sandbox that shows it those two things and its own sign-in, and no other file of
the machine; it cannot write, and has no tool that reaches the network.

- **Both must approve.** A block needs a finding that says how the change fails
  and shows it.
- After two blocked rounds the change comes to you, and pushing again does not
  start a third.
- **A reviewer that does not answer is not a yes.** Out of its allowance, signed
  out, stopped after 30 minutes, or an answer that cannot be read: the change
  waits and it is asked again, after 10 minutes at first and 2 hours at most.
  After 6 hours you get a notice.
- **It costs nothing extra** by itself: it refuses a Codex sign-in that uses an API
  key, and passes no API key to either. If your plan is set to keep going past its
  allowance for money, that is a setting of your plan: switch it off there.

## Your page

Account → **Landing changes**, or `/lander`: what is being tested, what waits and
for what, what needs you, what landed, what was sent back and why. Behind each ⓘ
are the pull request, the commit, the failed test and the reviewers' words.

- **Hold** keeps a change from landing. If it is being tested, that test is thrown
  away and the changes with it are tested again without it. In the seconds when it
  is already landing, it says it was too late. A `/hold` comment on the pull
  request does the same.
- **Needs you**: *Land it anyway* overrules the reviewers for that commit, never
  the tests. *Check it again* starts over. *Turn it down* ends it.
- **Stop**, **Only practise**, **Start landing**: at once, with no restart.

Holding and stopping also work from a token (`muster lander hold <pr>`, `muster
lander stop`). Letting something through works only here.

You get a notice when a change needs you, when a commit reaches main without the
Lander, and when the rule on main is missing, off, weaker, or edited. After you
edited it yourself, press **It is as I want it**.

## The scoreboard

Every Monday (UTC) the server rewrites one private page about the week before:
what landed, what was not reverted so far, what tests and reviewers caught, how
many changes carried tests, how many rounds and how long it took, and what went
around the Lander. No model writes it. What was not measured says so. *Write this
week's so far* on your page does it now.

"Not reverted" is not "free of defects": it means nobody has taken it back yet.
A change counts as reverted when a later one says so in the words GitHub's Revert
button or `git revert` writes.

## Practice first

In practice mode the Lander does everything except move main: it reviews, builds
batches, runs CI on them, and records what it would have landed. You go on merging
by hand. Let it run for a while, compare, then add the rule and press **Start
landing**. A change that "would have landed" has ended; ask for it again.

## In an emergency

To change main yourself:

1. press **Stop** on the Lander's page;
2. switch the rule off: GitHub → repository → Settings → Rules → Rulesets, or

   ```sh
   gh api -X PUT repos/OWNER/REPO/rulesets/RULESET_ID -f enforcement=disabled
   ```

3. make the change;
4. switch the rule on again (`enforcement=active`), press **Start landing**, and
   confirm the rule on the page.

If muster itself is down, steps 2 and 3 are enough: the Lander moves main only
from the commit it tested on top of, so it cannot overwrite what you did. When it
is back it tests again on the new main.

## Releases and other tools that write to main

With the rule on, **every** push to main but the Lander's is refused, a merge
button's included. A tool that opens a pull request keeps working, if something
then asks for it to be landed (`muster lander ask <pr>`). Pushing a tag is not a
change to main and is not affected.

For muster's own repository: the release tool's Compose bump is a pull request, so
it goes through the Lander like any other. Each landing keeps the
`<title> (#<number>)` subject on main's first-parent history, which the release
notes read.

## Limits

- **An administrator can still change the rule**, and an agent signed in as you
  is one. The Lander sees it within about a minute and tells you; it cannot stop
  it or undo it.
- GitHub shows a ruleset's bypass list only to someone who may edit the ruleset.
  The Lander may not, so it notices *that* the rule was edited, not always what
  changed.
- A reviewer is a model reading text that may try to persuade it. Two vendors and
  the tests make that harder, not impossible. A change to the workflow itself is
  tested by the workflow as that change leaves it, so there the reviews are the
  main defence.
- Whoever can act as the user of the reviewers' machine can read the reviewers'
  key and answer in their name.
- A change of more than 3 MiB of diff is not reviewed: split it.
- Each change costs one full CI run for its batch, besides the pull request's own
  and main's.
