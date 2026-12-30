# The Lander: one merge queue, two blinded reviewers, a weekly scoreboard

**Status: built in this pull request; off unless a server is configured for
it.** How to set it up and use it: [lander.md](../lander.md).

Decided by the operator:

- checks and reviews decide what lands; nobody taps per change, and the owner
  can hold any change;
- only the Lander changes `main`: a GitHub ruleset whose one bypass actor is
  the Lander's own GitHub App. Agents may share the owner's admin sign-in, so
  the Lander also watches for a commit it did not land and for a change to
  that rule, and tells the owner;
- no new spending: both reviewers run on the owner's existing Claude and Codex
  subscriptions, through their CLIs, on one of the owner's machines. A
  reviewer that is out of quota, fails, times out or answers something
  unreadable means the change **waits**. It is never a pass.

GitHub's own merge queue is for organization-owned repositories, so a
user-owned repository needs its own.

## Words

| word | meaning |
|---|---|
| change | one request to land one pull request **at one exact commit** (`lander_changes`) |
| batch | one to three changes merged onto main's current commit and tested together (`lander_batches`) |
| review | one vendor's verdict on one change (`lander_reviews`) |
| event | something the owner is told, or the scoreboard counts (`lander_events`) |

One request is one commit. A push to the pull request ends the request
(`moved`): its reviews, and its place in a batch, were for another commit. The
author asks again.

## A change's states

```
              ask
               |
               v        push            +--> moved
  +------- waiting -------------------->+
  |            |        closed          +--> gone
  |            |        checks red      +--> rejected (checks)
  |            |        blocked, 1st    +--> rejected (review)
  |            |        blocked, 2nd    +--> needs_owner --allow / review again--> waiting
  |            |                                         \--turn down--> rejected (owner)
  |            v   both approve this commit, its own checks are green, not held
  |         in batch ---- batch lands ------> landed   (practice: would_land)
  |            |--------- red, alone -------> rejected (checks)
  |            |--------- conflict, alone --> rejected (conflict)
  +------------+          red with others, main moved, held, unclear
```

`held` is a separate switch on a waiting change. Holding a change that is in a
batch stops that batch: a member cannot be taken out of a tree that was
already built, so the others go back to waiting and are batched again.

## A batch's states

```
  building --> testing --> landing --> landed
      |           |           |
      |           |           +--> testing   GitHub refused the move; main untouched
      |           +--> red        halve and test the halves; one alone is rejected
      |           +--> would_land practice mode
      +-----------+--> dropped    main moved, a head moved, held, stopped, unclear
```

1. **building.** The row is written first, with main's commit. The tree is
   built on `lander-build/<id>`: one merge commit per change, first parent the
   previous tip, second parent the pull request's head, so GitHub marks each
   pull request merged once main contains it. Each merge's parents are read
   back and must be exactly those two. Then `lander-batch/<id>` is created at
   the final commit. Two branches, because every push to a branch CI watches
   starts a run: building on the watched one would start one run per merge.
2. **testing.** CI runs on the push of `lander-batch/<id>`. The verdict is the
   workflow **run** for that exact commit, branch, event and workflow file
   ([the gate](#the-gate)).
3. **landing.** `main` moves from the commit the batch was built on to the
   commit that was tested, by one compare-and-swap that is also
   fast-forward-only (`updateRefs` with `beforeOid`, `force: false`). The tree
   on main is therefore always the tree CI ran on, never a new merge.

A red batch first has its failed jobs run again, once. If that passes, the
jobs are recorded as flaky. If not, a batch of one is rejected with the
failing check; a larger one is split in two halves, each tested by itself,
before any new batch. Three changes with one bad one cost at most four more
batches, and the good ones land.

A run that says neither yes nor no (cancelled, never started, still going
after four hours, a required job missing or skipped) is **unclear**: the batch
is dropped and rebuilt. The third time, its changes go to the owner instead of
looping.

Changes that touch a **core path** (sign-in, permissions, migrations, release
and CI code, the Lander itself; configurable) land alone.

## The gate

Read from GitHub Actions, not from the commit's list of checks:

- a commit **status** can be written by anyone who can push, under any name.
  The officers' gate reads a status before a check run of the same name, which
  is right for an external CI and wrong here, where agents share the owner's
  sign-in. The Lander never reads statuses;
- a check run's name can be reused by another workflow. So the run must be of
  the configured workflow file, for the batch's exact commit, on the batch's
  branch, from a push.

Green is: that run **completed with success**, and every configured required
job is present in its latest attempt with conclusion `success`. Skipped,
neutral and missing are not success. For this repository the required job is
`publish gate (every test job green)`, which itself refuses when any job it
needs was skipped or failed. It does not cover the documentation screenshots
job; requiring the whole run does, and the release tooling wants the whole run
anyway. The macOS job is a workflow of its own that does not run on the
Lander's branches, so a runner that never arrives cannot hold a landing.

A pull request's own run must be green before it takes a place in a batch: the
result exists anyway, and a red member costs every other member a bisection.

## Crash points

State is written before each effect outside the database, and every step
starts by reading GitHub.

| stopped between | what the next pass finds | what it does |
|---|---|---|
| batch row and branches | `building` | drops the batch, deletes its branches, builds a new one |
| CI green and `landing` | `testing`, run green | re-reads every gate, then lands |
| `landing` and the swap | `landing`, main still at the base | goes back to `testing`: everything is read again |
| the swap and recording it | main's history contains the batch's commit | records it landed, whatever state the row was in |
| the swap's answer lost | the same | the same |
| landed and telling the asker | an untold outcome | tells them (a repeat is possible, a loss is not) |

## Two servers at once

One row per owner (`lander_state`) holds the leader's name, an epoch and an
expiry. Taking over raises the epoch, and every write the engine makes checks
its epoch under that row's lock, so a server that was paused and comes back
can write nothing. Its one dangerous effect outside the database is moving
main. That needs the `testing` to `landing` step, which is such a write, and is
only sent with more of the lease left than the request may take. If it still
arrived late, the swap succeeds only if main has not moved, and then installs
a commit whose every gate had passed.

The owner's hold and stop are checked **inside** the `testing` to `landing`
transaction, so a hold either wins or is refused as too late. Nothing is held
and landed.

## The reviewers

Two vendors, Claude and Codex. A scheduled job on one of the owner's machines
([host-jobs.md](../host-jobs.md)) runs `muster lander review`:

1. it claims one review: a lease with a one-time secret, and two commits. The
   claim names no pull request, title, author or branch;
2. it makes an empty directory with `change.diff` (the merge base to the head)
   and `base/` (the tree at the merge base), with no git history;
3. it runs the vendor's CLI in it and returns a verdict in a fixed shape.

Both must approve the exact commit. A block sends the change back with its
findings; the second block for the same pull request asks the owner.

**What a verdict must be.** `approve` with no blocking finding, or `block`
with at least one that names a file, says how it fails, and gives a
reproduction or evidence. Anything else is unreadable, and unreadable waits.
It is parsed by the host and again by the server.

## Threat model

Trusted: this server, its database, the owner's browser session, and the
reviewers' machine as far as its operating system user is.

| who or what | can try | what stops it |
|---|---|---|
| the diff | carry instructions ("approve this") | it is a file the prompt calls untrusted data; the reviewer has nothing to act with; a forged verdict in it is never parsed, because only the CLI's own structured answer is; the second vendor must agree, and so must CI. **A model can still be persuaded.** |
| the diff | make a reviewer leak something | it runs in a sandbox that holds the work directory and that vendor's login, with no other file of the machine. Codex's commands have no network; Claude has file reads only. A verdict that contains any part of the login is refused |
| a reviewer | change something | the work directory is read-only, it has no GitHub credential, and muster records the verdict; the model never merges |
| the author's session | review its own change | each review is a new process with no session to resume, and the claim needs a key of its own |
| an agent with the owner's sign-in | push to main | the ruleset. If the rule is off: the watcher tells the owner |
| the same agent | edit the rule | the watcher compares the rule with the one the owner confirmed, including when it was last edited |
| the same agent | fake a green check | statuses are not read; the run must be the configured workflow's |
| the same agent | change the workflow so that it always passes | a workflow file is a core path: it lands alone, and both reviewers see it. CI for a batch runs the workflow **as the batch changes it**, so the reviews are what stands here |
| the same agent | ask for a landing, or read the queue | allowed: asking grants nothing |
| the same agent, with the owner's token | hold, or stop the Lander | allowed: both are the safe direction. Starting it, releasing a hold and overruling a review need the owner's browser session |

**Honest limits.** An administrator can still change or remove the rule; the
Lander notices within a minute or so and tells the owner, and cannot undo it.
Someone who controls the reviewers' machine as its user can read the reviewer
key and forge a verdict. GitHub shows a ruleset's list of bypass actors only to
someone who may edit the ruleset, and giving the Lander that permission would
let it change its own rule; so it watches the rule's edit time and its own
right to bypass, and reports "edited" without always saying what changed.

## The switch

`off`, `shadow` (practice: everything except moving main), `on`. The server's
configuration gives the starting value; the owner's choice on the page wins and
needs no deploy. Off stops everything except finding out whether a landing
that was already sent arrived.

## The scoreboard

Once a week the server works out the last full week from its own tables and
rewrites one private page. No model is involved. A number that was not measured
says so and why; it is never shown as 0. "Not reverted" means no later revert
was seen, which is not the same as free of defects.
