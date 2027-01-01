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
| review | one reviewer's verdict on one change (`lander_reviews`) |
| record | one hold, one refusal or one blocked review, made about one pull request (`lander_records`) |
| match | that a record reaches a pull request, and how (`lander_matches`) |
| event | something the owner is told, or the scoreboard counts (`lander_events`) |

One request is one commit. A push to the pull request ends the request
(`moved`): its reviews, and its place in a batch, were for another commit. The
author asks again.

## What the owner said

A hold or a refusal is a record of its own. The whole rule is six sentences at the top
of `internal/lander/records.go`, and the code that writes and reads it is in that file:

1. A record is made about one pull request, its origin, and stays open until the owner
   clears it.
2. It reaches its origin, and every pull request with the same work (a shared commit,
   whole diff or branch name with any request of one it reaches so). A look-alike, with
   mostly the same files or mostly the same text, is reached for the owner to look at, and
   carries it no further.
3. Reached is remembered, per record and pull request.
4. A request is blocked while any open hold or refusal reaches its pull request, unless the
   owner let exactly that request go. There is no stored "held": the queue, the landing
   and the page all ask the same question.
5. A release frees one request: that commit with that diff, from every record that stops it,
   and it takes no other list than that. The next push is blocked as if there had been no release.
6. Ending a record is another act. It names every request that goes free, and takes no
   other list.

A release used to be for the pull request, and then for "the work the owner saw". Both let
the held work in on a pull request that had been let go. One exact request leaves nothing
to judge.

The first two versions kept "held" per pull request and copied it between them. Both
failed: releasing a copy released the original, and an amended push shed it. A record
that is only matched, never copied, has nothing to fall out of step. A blocked review is
a record too, only counted.

A second writing of the rule, in plain maps, runs against the real one over random days
at the queue (`model_pg_test.go`): nothing lands while an open record reaches it, a
release frees nothing it did not name, and all of it ends. Because a model can share a
mistake with what it checks, another test (`owner_pg_test.go`) knows nothing of the rule:
it compares the text that reached main with the text the owner held, and wants nothing
more than eight tenths alike there unless they let that exact version go. It found that
pressing Hold again after a release did nothing.

**Text is compared by a fingerprint** (`internal/lander/content.go`): the changed lines are
cut into overlapping pieces of eight bytes, each is hashed, and the 8192 smallest hashes are
kept, so never more than 32 KiB whatever the size of the change. The texts themselves used to
be stored and compared under the queue's lock, which took 1.6 GiB and seconds for nine
changes of 2 MB. Only what is new is compared: a request just asked for with what the
records carry, and what a record has just begun to carry with the live requests. Thirty
changes at the largest size allowed: a hold allocates 1 MiB in all, an ask 3 MiB.

**What it cannot see:** held work written anew in other files, or less than half of a change's
text brought there, or a few lines of it inside a change of more than some tens of kilobytes; and a `/hold` that was
deleted from a line of the code before the Lander read it, if GitHub does not record that (not
tried). One edited away is read from the comment's history; that GitHub shows an App that
history was not tried either. What it does not show counts as a hold.

## A change's states

```
              ask
               |
               v        push            +--> moved
  +------- waiting -------------------->+
  |            |        closed          +--> gone
  |            |        checks red      +--> rejected (checks)
  |            |        blocked, 1-4    +--> rejected (review)
  |            |        blocked, 5th    +--> needs_owner --allow / review again--> waiting
  |            |                                         \--turn down--> rejected (owner)
  |            v   both approve this commit, its own checks are green, not held
  |         in batch ---- batch lands ------> landed   (practice: would_land)
  |            |--------- red, alone -------> rejected (checks)
  |            |--------- conflict, alone --> rejected (conflict)
  +------------+          red with others, main moved, held, unclear
```

Two more ways to `needs_owner`: the change touches a file that defines the gate, in a way that
is not [routine](#routine-or-sensitive), and its owner has not said yes to that commit (`gate`), or something in it cannot be
shown to a reviewer (`unseen`). One more to `rejected`: it is too large to be
reviewed (`size`).

Held is not a state: it is whether an open record reaches the change ([above](#what-the-owner-said)). Holding a change that is in a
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
   back and must be exactly those two, and it may change no file that its pull
   request does not. (Compared by the two trees, which has no limit of files. A file
   that main has moved since is followed, if the merge makes exactly the pull request's
   edit there.) Then `lander-batch/<id>` is created at
   the final commit. Two branches, because every push to a branch CI watches
   starts a run: building on the watched one would start one run per merge.
2. **testing.** CI runs on the push of `lander-batch/<id>`. The verdict is the
   workflow **run** for that exact commit, branch, event and workflow file
   ([the gate](#the-gate)).
3. **landing.** `main` moves from the commit the batch was built on to the
   commit that was tested, by one compare-and-swap that is also
   fast-forward-only (`updateRefs` with `beforeOid`, `force: false`). The tree
   on main is therefore always the tree CI ran on, never a new merge.

A red batch first has its failed jobs run again, once. Only that attempt counts:
another run of the same commit, or an attempt the Lander has no record of asking
for, is somebody re-running until it is green. It is not used, the owner is told
and the batch is built afresh. If the re-run passes, the
jobs are recorded as flaky. If not, a batch of one is rejected with the
failing check; a larger one is split in two halves, each tested by itself,
before any new batch. Three changes with one bad one cost at most four more
batches, and the good ones land.

A run that says neither yes nor no (cancelled, never started, still going
after four hours, a required job missing or skipped) is **unclear**: the batch
is dropped and rebuilt. The third time, its changes go to the owner instead of
looping. "Never started" is said only of a run that was never seen: GitHub's
list of runs leaves one out now and then for a moment, and a run seen before
is waited for.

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

**Changes to the checks.** CI runs a batch as the batch changes it, so its green says
little about a change to what decides green. The **core** (`gate_paths`: the workflows and
their scripts, the browser suite's judge, the leak scanner, the Go test sharder and judge, the
Lander itself) also needs the owner's yes, unless it is [routine](#routine-or-sensitive). Everything else CI runs or reads to decide is
**watched** (`watched_paths`): no question, but it lands alone, and the claim names those
files to both reviewers, who must block a check that is weakened, skipped, narrowed or
removed without a reason. On one month of this repository that is 7.8% and another 20.5%
of changes.
`TestTheGateFilesAreWhatCIRuns` follows the workflow and wants every such file in one
list or the other. What counts as a browser test, and that a run needs its database, have
files of their own, out of two lists that nearly every new test extends.

### Routine or sensitive

**Two things here are looser than they were, and both are the owner's own decision**, made
knowing what they give up: a change to the core that both reviewers call routine lands without
them, because only what is really sensitive or high risk should reach them; and a blocked review goes
back to the session up to four times before they are asked.

Every change to the core used to ask the owner. Most were harmless, and a question asked too
often is not read. The rule now (all of it in `internal/lander/risk.go`):

1. The claim of such a change asks each reviewer for one more answer, `routine` or
   `sensitive` with a sentence. The verdict and this answer do not touch each other: an
   answer that cannot be read is dropped and the verdict stands. Nothing but two times
   `routine`, from the two reviewers configured now, about this commit, lets it go on
   unasked. So an older run, which does not know the question, is heard, and the owner is
   asked. A newer run with an older server is not asked and sends no answer, which that
   server would refuse.
2. A short list asks without any model. It is read when the change is asked for, by the
   server that runs, from the files at the merge base and at the commit. A workflow is parsed,
   and what counts is its triggers, what each job may write, which secret goes to which
   action, at which version, or command, and what a publishing job waits for. Of the Lander's code, single
   functions count, by their words without comments; an import they use and a line the
   compiler obeys (`//go:`) count as well. The list of core files is compared by its entries,
   and only a function that answers a plain list of strings is understood. Nothing guarded is
   a variable (`TestNothingGuardedIsAVariable`), so code elsewhere cannot give it another value. `TestThePathOfAnAnswerIsGuarded` finds the
   functions an answer goes through by itself, from the fields and columns it is kept in and
   from who calls whom; each it meets is on the list, or is named there with a reason why not.
   It cannot see a function that is only handed over, such as an HTTP handler.
3. A reviewer's `sensitive` stands for the [work](../lander.md#when-you-are-asked) until the
   owner says yes to a question that showed them its sentence. Otherwise a session could ask
   again, or twice at once, until nobody says it. Each sentence is written down with the
   request it was said of (`gate_said`), and is only ever added to: a new review starts the
   verdicts over, and not that. A question names the sentences that stand in it
   (`gate_shown`) and, to find the work again, all that were open (`gate_open`). The button
   sends back which it showed, a yes to any other question is refused, and one that is taken
   takes over exactly those (`gate_yes`). Everything else is worked
   out at the moment it is needed. For the same reason
   `land_status` does not show who called it what.
4. It is asked when a change is about to take its place, and again in `land`, with the
   approvals and the green run, right before main is moved; rule 3 once more in the
   transaction that begins the landing, which a reviewer's answer waits for or comes before.
   `consider` is not on the list: whatever it lets by, `land` reads again by itself.

On the last 60 changes to the core the list fires for 8: two that made the Lander and its
setting of reviewers, two that added workflows, and four that gave a job a permission or a secret.

A blocked review used to reach the owner the second time. Now it is the fifth
(`MaxRounds`). That is also the bound on spending: at most ten reviews for one piece of work,
counted by the work and not by its number.

### What else asks the owner

| what | why it stays |
|---|---|
| a file the reviewers cannot be shown (`unseen`) | nobody else has seen it |
| tests with no clear answer three times, five errors in a row, a merge that is not what was asked for (`unclear`) | trying again did not help, and a wrong merge may be somebody's doing. Rare |
| a hold or a refusal that reaches a change, a look-alike too | it is the owner's own word. A look-alike can be a false alarm |
| the rule on main is missing, weaker or edited; a commit past the Lander; tests run again by someone else | the only sign of somebody going around it |
| a reviewer's sign-in was refused | only the owner can mend it |

A pull request's own run must be green before it takes a place in a batch: the
result exists anyway, and a red member costs every other member a bisection.

The reviewers are asked while that run is still going. Neither answer stands in for the
other: `consider` calls a change ready only with the run green and both approvals, and a
review that blocks sends it back without waiting for the run. The price is a review now and
then of a change whose tests then fail, and that a block found so counts as a round. They
are not asked before the run exists (GitHub starts none for a change that conflicts).

### Why a pull request's own run never stands in for the batch's

When a change is alone in its batch and main has not moved, its own run may have tested the
very tree the batch has. Using that result would save a whole run. It is not done, because
it cannot be known, and the result is worth less:

- **GitHub does not say which tree a pull request's run tested.** It checks out a merge
  GitHub made of the head and main as it was then. The run and its jobs name only the head
  (`head_sha`); the pull requests listed with a run, and a pull request's
  `merge_commit_sha`, are as they are now, not as they were for the run. That leaves times
  and the run's own log. Times are a guess, and the log is written on the machine that runs
  the change's code.
- **Its green can be somebody else's.** A pull request's run restores caches, Go's test
  results among them, and one who can push a branch can leave one in that pull request's
  reach with a commit that is gone by the time it is asked for. A batch restores none for
  that reason.

Both might be closed in the workflow: a run that restores no cache, and a statement of the
commit it tested signed by GitHub for a job that runs none of the change's code.

## No change stalls the others

- A change that cannot be built into a batch is charged with that and left out, and the
  rest are built in the same pass. A merge that is wrong, or cannot be checked, goes to
  its owner at once; any other error, the third time.
- When no one change is in sight (a branch GitHub will not make for several together, a
  batch whose tests hang), the changes are tried each alone from there.
- Five passes in a row that end in an error about the batch drop it: several changes are
  tried each alone, one alone goes to its owner.
- An error about a waiting change is that change's own.

## Seeing

The Lander is the owner's only witness of what goes around it. So every pass first looks at
three things (the repository as its App, main and its history, the rule), before anything
that may end the pass, and one that cannot be read never hides another
(`internal/lander/health.go`). The minutes in which one could not be read are added up over
a day: one good answer in between does not start the count again. At an hour the owner is
told once, and once more when it was readable for a whole hour, with what changed meanwhile. A test fails each GitHub call in turn
and wants the owner to know, all the same, of a rule switched off and a push to main.

GitHub's hourly limit is a way to go blind too, so the Lander stays below it
(`internal/officership/github_looks.go`, `internal/lander/pace.go`). One GraphQL question
reads 25 pull requests with their comments, reviews and deletions; what a comment said
before an edit is asked once; every REST answer is remembered by its ETag, and one that has
not changed is free. Measured: 50 pull requests cost 26 points a look, 1560 of the 5000 an
hour. What is left is read from every answer. Each look works out how far apart looks must
be for it to last, keeping a fifth back, and only looking at waiting changes is ever put
off. When GitHub says to wait, nothing is asked until then.

A change that waits is told of as well: to its asker at once when it is held, and to asker
and owner when it has waited a day for the same thing. That GitHub could not be read is not
another thing: it does not start the day again.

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

Two, whom the configuration names (`Config.Reviewers`): Claude and Codex, two vendors, by
default; or two Claudes with two sign-ins and two models, which are less independent.
A scheduled job on one of the owner's machines
([host-jobs.md](../host-jobs.md)) runs `muster lander review`:

1. it claims one review: a lease with a one-time secret, and two commits. The
   claim names no pull request, title, author or branch;
2. it makes an empty directory with `change/` (the diff from the merge base to the
   head, in parts small enough to be read whole), `files.txt` (every file it
   touches) and `base/` (the tree at the merge base), with no git history. A change
   that cannot be shown in full as text stops here, and the server is told why;
3. it runs the vendor's CLI in it and returns a verdict in a fixed shape.

**The setting is read again at every step, never remembered with a change.** `judge` counts
only the approvals of the two that are configured now, before a change is put into a batch and
again (`unapproved`) before the batch may land, so a verdict of a reviewer who was replaced
decides nothing. Its name is its own (`claude-b`), so an older server does not take
it for Codex's. An older server does not count again before it lands, so a batch that others
approved carries a mark (`lander_batches.recount`) with which the database refuses it the landing.

**Two Claudes have to be two.** `Together` refuses one token, one account or one model for both,
as far as the files on the machine say. Claude Code's own switches to another model are off,
and a result whose `modelUsage` names another than the one asked for is no verdict.

**Why there is no verdict** is one of three kinds (`landverdict.SignIn`, `Allowance`, or
neither), read on the reviewers' machine from the CLI's own error. A wrong guess mislabels a
wait and lets nothing through. A refused sign-in is one notice, until a run of
that reviewer ends in another way.

Both must approve the exact commit. A block sends the change back with its
findings, up to four times; the fifth block for the same work asks the owner.

**What a verdict must be.** `approve` with no blocking finding, or `block`
with at least one that names a file, says how it fails, and gives a
reproduction or evidence. Anything else is unreadable, and unreadable waits.
It is parsed by the host and again by the server.

## Threat model

Trusted: this server, its database, the owner's browser session, and the
reviewers' machine as far as its operating system user is.

| who or what | can try | what stops it |
|---|---|---|
| the diff | carry instructions ("approve this") | it is a file the prompt calls untrusted data; the reviewer has nothing to act with; a forged verdict in it is never parsed, because only the CLI's own structured answer is; the second reviewer must agree, and so must CI. **A model can still be persuaded.** |
| the diff | hold what a diff does not say: a NUL byte that makes git print "Binary files differ", a link, a file made runnable, text that runs backwards, a line too long for the reviewer's tools, bytes after the end of a picture | each entry is checked against git's raw listing and each added line for characters that do not show. One that fails goes to the owner by name. Long lines are cut into marked pieces |
| the diff | remove or weaken a test | the reviewers are told to block that; nothing mechanical does |
| the diff | make a reviewer leak something | it runs in a sandbox that holds the work directory and that reviewer's login (not the other's: `Together` refuses to run if one would show it), with no other file of the machine. Codex's commands run under a permission profile that lists what they may read: the change and the system's programs, not the login, and no network. Before each review the same command line is run with a stand-in model that has it try, plainly and asking to be let out. Claude has file reads only, and none outside the work directory; that is tried in the same way, by each of its tools on each path to the login. A verdict that contains any part of the login is refused as well |
| a reviewer | change something | the work directory is read-only, it has no GitHub credential, and muster records the verdict; the model never merges |
| the author's session | review its own change | each review is a new process with no session to resume, and the claim needs a key of its own |
| an agent with the owner's sign-in | push to main | the ruleset. If the rule is off: the watcher tells the owner |
| the same agent | edit the rule | the watcher compares the rule with the one the owner confirmed, including when it was last edited, and tells each edit. The first rule needs the owner's word too |
| the same agent | stop the Lander, take the rule off, push, put it all back | the stop is told at once. Once the Lander has ever been on, the rule and main are watched in every mode, and what happened while the server was down is told when it is back |
| the same agent | fake a green check | statuses are not read; the run must be the configured workflow's |
| the same agent | leave a cache with a passing test result for a batch to find | a batch restores no cache, and nobody can guess its branch's name |
| the same agent | take the App away, or its rights, and then change main | the owner is told after an hour that the Lander cannot see, and of what happened when it can |
| the same agent | run failed tests again until they pass | only the first attempt and the Lander's own re-run count |
| the same agent | change the workflow so that it always passes | it is core: it lands alone, and both reviewers must approve it and call it routine, or the owner is asked. More power for a workflow asks them whatever the reviewers say. **A weaker check that both models call routine lands** |
| the diff | say that it is routine, or tell a reviewer to answer so | the question calls that sensitive, and what a change says of itself a claim. It takes both reviewers. The short list asks no model |
| the same agent | push again, open it under another number or branch, or ask twice at once, until no reviewer says `sensitive` | the same work goes on asking its owner (rule 3 [above](#routine-or-sensitive)). One that was sent back for a defect counts as well. **Work written anew is not recognised** |
| the same agent | cut it into parts, each harmless to read | a part of what was called sensitive is recognised. Of parts never asked for as a whole, the reviewers are told that preparing a way past a check is sensitive. **Nothing else stands there** |
| the same agent | take back a change that made a check stricter | the list compares both ways, and the reviewers are told that it is sensitive |
| the same agent | let code outside the core write the Lander's tables, or stand in for its sign-in | **the two reviewers, as before**: such a change never asked the owner |
| the same agent | take the rule itself away, a piece at a time | the rule, the list, the question and the functions that carry them out are on the list, and the server that judges the change is the one from before it |
| the same agent | weaken another check (a watched file) | it lands alone, and both reviewers are told that the file is a check. **They are models**, and nothing else stands there |
| the same agent | push and ask again, or open the same work anew, to shed a hold or a refusal; delete the `/hold` comment | they are records that reach the work, not the number ([above](#what-the-owner-said)). A comment once seen is a hold of its own, and its owner is told that it is gone |
| the same agent | press the buttons in the owner's signed-in browser | what lets something through needs a fresh sign-in (`landerAllowGate`). 🔴 That does **not** prove a person was there: a password manager can be set to answer the passkey prompt by itself. The safeguard is the notice: whatever is let through is told to the owner at once and by name, as a stop or a change to the rule is |
| **any program running as the account the reviews run in** | read the review key and the token, take reviews and answer them | **nothing.** See below |
| the same agent | ask for a landing, or read the queue | allowed: asking grants nothing |
| the same agent, with the owner's token | hold, or stop the Lander | allowed: both are the safe direction. Starting it, releasing a hold and overruling a review need the owner's browser session and a fresh sign-in. A stop is told to the owner |

**Honest limits.** An administrator can still change or remove the rule; the
Lander notices within a minute or so and tells the owner, and cannot undo it.
GitHub shows a ruleset's list of bypass actors only to
someone who may edit the ruleset, and giving the Lander that permission would
let it change its own rule; so it watches the rule's edit time and its own
right to bypass, and reports "edited" without always saying what changed.

**The review key.** The server believes a verdict because it comes with the review
key and the claim's one-time secret. Both are within reach of every program that
runs as the user of the reviewers' machine, agent sessions included, and so are
the two vendors' logins. Such a program can approve in the name of both vendors
with no model run at all, and nothing the server sees differs. What still stands
then: CI on the exact commit, the owner's hold and stop, the short list of
[what always asks them](#routine-or-sensitive), and the notices. It can also call a change to
the gate routine, in both names.

- **The reviews are meant to run in an account of their own** that agents cannot read
  ([lander.md](../lander.md#5-the-reviewers)): its own home, its own two sign-ins, the key
  and an access key. `muster lander review` needs nothing else, and reads the public
  repository without signing in. It holds as far as agents cannot read the server's own
  settings, where the same key is, **and cannot become root**. A main account in the `docker`
  group, or trusted by Nix, can become root without a password. On such a host a separate
  account does not stop a determined program that runs as that user; it stops casual reads.
  What the owner relies on there is the notices.
- *One key per vendor* is worth little alone: both would lie in the same account. With two
  accounts, one per vendor, neither could forge both. The server has one key today; a
  second is a small change.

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
