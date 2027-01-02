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
- A Linux machine of yours with `git`,
  [bubblewrap](https://github.com/containers/bubblewrap) (`bwrap`), Claude Code
  and Codex, best in an account of their own ([step 5](#5-the-reviewers)), each signed
  in with a subscription. Or Claude Code alone, with two subscriptions
  ([two Claudes](#two-claudes-instead-of-claude-and-codex)).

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

🔴 **Restore no cache for a batch.** A cached test result is a pass nobody ran, and anyone
who can push a branch can leave a cache. Add this to every step that restores one
(`actions/cache`, and `cache:` of `setup-go` and `setup-node`):

```yaml
if: ${{ !startsWith(github.ref, 'refs/heads/lander-batch/') }}
```

(The batches' branch names also end in something nobody can guess.) In muster's own runs
this made no difference one can measure: the one cold run of the largest group of Go tests
took 19.5 minutes, warm ones 8.5 to 27.

**Main need not be tested a second time.** The push to main is the very commit the batch's run
tested. In muster's own workflow a first job looks that run up, and the test jobs are skipped
when it was this commit's, on a `lander-batch/` branch, and every job in it succeeded; anything
missing, unreadable or not green, and they all run
([`tag_gate.py`](../.github/scripts/tag_gate.py)). Let only main's run do this, never a batch's:
the Lander takes a required job that was skipped for one that did not pass.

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

Then open the Lander's page and **confirm the rule** there. It takes no rule on
trust, the first one included, because GitHub does not show it who else may pass.
Check that yourself on GitHub: Settings → Rules → Rulesets → the rule → *Bypass
list* holds the Lander's App and nothing else, *Target* is main, and *Exclude* is
empty (a pattern there is read as "main is not covered").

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

#### Whose comments are yours

`owner_logins` lists the GitHub accounts that are you, for example
`"owner_logins":["your-login"]`. It decides one thing: a comment of theirs that was deleted
before the Lander read it holds the change. Without it, that is the account the repository
belongs to. 🔴 **An organization writes no comments, so for an organization's repository it
must be set**: the server refuses to start without it.

`owner_id` is `gh api users/OWNER --jq .id`. Each field:
[configuration.md](configuration.md#muster-server-the-lander). The log then says
`lander: ON`. It starts practising (`"mode":"shadow"`).

#### Who the reviewers are

`reviewers` names the two, `["claude","codex"]` unless you say otherwise. The third name
there is `claude-b`, a second Claude
([below](#two-claudes-instead-of-claude-and-codex)). Exactly two different names: anything
else, and the server refuses to start.

`required_jobs` are needed on top of the whole run having succeeded, because
GitHub calls a run a success when a job in it was skipped. Name the job that
notices that.

### 5. The reviewers

The reviews run as `muster lander review` on a Linux machine of yours. **Give them an
account of their own.** The server believes a review because it comes with the review
key. Any program that can read that key can approve in the name of both reviewers, and
that includes every agent that runs as you. An account your agents cannot read closes
that.

The account needs nothing of yours. It has its own home, its own two sign-ins, the
review key and an access key for the server. It fetches the code from the public
repository without signing in to GitHub.

**On NixOS**, with muster's flake as an input:

```nix
{ pkgs, inputs, ... }:
let
  muster = inputs.muster.packages.${pkgs.stdenv.hostPlatform.system}.muster-cli;
  tools = [ muster pkgs.git pkgs.bubblewrap pkgs.claude-code pkgs.codex ];
in {
  environment.systemPackages = tools;
  users.groups.muster-reviewer = { };
  users.users.muster-reviewer = {
    isSystemUser = true;
    group = "muster-reviewer";
    home = "/var/lib/muster-reviewer";
    createHome = true;
    homeMode = "0700";
  };
  systemd.services.muster-reviews = {
    description = "Reviews that are due for the Lander";
    wants = [ "network-online.target" ];
    after = [ "network-online.target" ];
    path = tools;
    serviceConfig = {
      Type = "oneshot";
      User = "muster-reviewer";
      Group = "muster-reviewer";
      WorkingDirectory = "/var/lib/muster-reviewer";
      ExecStart = "${muster}/bin/muster lander review";
      TimeoutStartSec = "2h";
      UMask = "0077";
      ProtectHome = true;
      ProtectSystem = "strict";
      ReadWritePaths = [ "/var/lib/muster-reviewer" ];
      PrivateTmp = true;
      PrivateDevices = true;
      NoNewPrivileges = true;
      ProtectControlGroups = true;
      RestrictSUIDSGID = true;
      LockPersonality = true;
    };
  };
  systemd.timers.muster-reviews = {
    wantedBy = [ "timers.target" ];
    timerConfig = { OnBootSec = "5min"; OnUnitInactiveSec = "5min"; };
  };
}
```

Do not add `RestrictNamespaces`, `ProtectKernelTunables`, `ProtectKernelLogs` or a
`SystemCallFilter`: each stops the reviewers' own sandbox, which builds a namespace and
mounts a `/proc` of its own. Then no review runs; none runs without the sandbox.

After the switch, set the account up once. This opens a shell as it:

```sh
sudo -u muster-reviewer -H env -C /var/lib/muster-reviewer bash
```

In that shell:

```sh
umask 077
mkdir -p ~/.muster/reviewers/claude ~/.muster/reviewers/codex
CLAUDE_CONFIG_DIR=~/.muster/reviewers/claude claude auth login   # shows a link: open it in your browser
CODEX_HOME=~/.muster/reviewers/codex codex login --device-auth   # shows a link and a code
cat > ~/.muster/reviewers/key       # paste MUSTER_LANDER_REVIEW_KEY, Enter, Ctrl-D
cat > ~/.muster/muster.env          # these two lines, Enter, Ctrl-D:
#   MUSTER_API_URL=https://your-muster-server
#   MUSTER_TOKEN=an access key you made for this alone (Account, Access keys)
muster lander review                # says what is missing, if anything
exit
```

Sign each in **by itself**, with the subscription you already have. A copy of your
everyday sign-in would be renewed in two places, which can sign you out of both.

Then check three things:

```sh
sudo systemctl start muster-reviews && journalctl -u muster-reviews -n 20
systemctl list-timers muster-reviews
cat /var/lib/muster-reviewer/.muster/reviewers/key     # as yourself: must say "Permission denied"
```

- **Make a new review key for this**, if the old one was ever in your own account, and
  delete it there. The server holds the key too: keep its settings where agents cannot
  read them.
- 🔴 **It stops a determined program only if your own account cannot become root.**
  `sudo` must ask for a password. And if your account is in the `docker` group, or is a
  trusted user of Nix, any program that runs as you can become root without one, and then
  read the key here too. On such a machine the separate account only stops casual reads:
  an agent that looks through files it can open. What you rely on there is the
  [notifications](#your-page). To close it, take your account out of both, or run the
  reviews on another machine.
- Updating: the service runs the versions in your system configuration, so they change
  when you rebuild. The server and the reviewers' `muster` may be updated in either order. Until
  both are, you are asked about every [change to the checks](#when-you-are-asked).

#### Two Claudes instead of Claude and Codex

**What you lose.** Two models of one family are trained by one company on much the same
material, so they miss more of the same things than two vendors' models do, and a text
that persuades one is likelier to persuade the other. Two approvals from them are worth
less than one each from Claude and Codex. Take this when you have no Codex subscription,
or when its allowance is what your changes wait for, and not because it is as good.

1. Tell the server, in `MUSTER_LANDER`: `"reviewers":["claude","claude-b"]`, and restart it.
2. On the reviewers' machine, in their account, sign the second one in **with another
   subscription** and in a directory of its own:

   ```sh
   umask 077
   mkdir -p ~/.muster/reviewers/claude-b
   CLAUDE_CONFIG_DIR=~/.muster/reviewers/claude-b claude auth login
   muster lander review
   ```

That is all. `muster lander review` asks the server who the reviewers are, runs those two and
needs nothing of Codex any more. The first uses the model `opus` and the second `fable`;
`--claude-model` and `--claude-b-model` choose others.

- **It refuses to run one reviewer twice:** two sign-ins of the same account or with the same
  token, one directory for both, or the same model for both. `--same-model` allows the last
  one. The account is known only from a sign-in in the browser. A long-lived token does not
  say whose it is, so with one of those you have to see to it yourself that the two are two
  subscriptions.
- **Name a model that is one model:** `fable`, `opus`, `sonnet`, `haiku`, or one in full, such as
  `claude-opus-5-6`. `best`, `default` and `opusplan` are refused, because they can be the same
  model as the other's.
- **The answer has to be that model's.** Claude Code can go on with another model when a
  request is flagged or a model is not to be had. That is switched off for these runs, and
  a result that names another model is no answer: the change waits. (Haiku, which Claude Code
  uses for small tasks of its own, may be named beside it.)
- **A long-lived token** (`claude setup-token`) works too, and has nothing to renew. Put it
  in `~/.muster/reviewers/claude-b/.credentials.json`, readable by that account alone:
  `{"claudeAiOauth":{"accessToken":"THE TOKEN"}}`.
- **Changes that wait** when you change the setting: only the reviewers named now count. What
  one that is no longer named said, a yes or a no, is not read any more, and the new one is
  asked. A change whose tests are already running goes back to wait for the new one. A change
  that a reviewer had already sent back stays sent back.
- **Going back to a version of muster from before this setting:** press **Stop** first, then take
  `reviewers` out of `MUSTER_LANDER`, because that version refuses to start with it. It asks
  Claude and Codex, and what two Claudes approved waits there for Codex. Without the Stop,
  what was being tested at that moment is not landed either, but set aside for you after a
  few tries. Only a landing that had begun already goes on. Taking the database change back
  as well is refused while anything is being tested.

**On another Linux**, do the same with a system user and the same unit and timer. The
programs go in `PATH`. One outside the system's directories may need
`--show <directory>` (for Codex, the directory of its whole installation, which holds the
sandbox it brings along), and a full path in `--claude` or `--codex`.

**In your own account** it also works, as a [scheduled host job](host-jobs.md) with the
same files under your own `~/.muster`. That is good enough for practising. The
[limits](#limits) say what it leaves open.

## Asking

A session calls `land_request{pr}`; from a shell, `muster lander ask <pr>`. The
pull request must be open, not a draft, into main, and from a branch of the
repository itself: **a fork is refused**, because its code would run in your CI
with your repository's rights.

A request is for the commit the pull request is at. A push ends it: push first,
then ask again. The session is told how it ended, and `land_status{pr}` (or
`muster lander status <pr>`) says why, with the failed test or each reviewer's
findings.

A session is told once it is idle. If it has asked again by then, or you have decided what it
waited for, the line is out of date and is not sent. What is sent names the commit the
request was for.

A change waits for:

1. its own tests to pass, and both reviewers to approve that exact commit. The reviewers
   are asked as soon as its tests have begun, not when they end, so a problem one of them
   finds is sent back while the tests still run. Both are needed, whichever is done first;
2. **your yes, only if it changes the checks themselves in a way that is sensitive**
   ([below](#changes-to-the-checks-themselves));
3. its turn. At most three are tested together. A change that touches a core
   path (sign-in, permissions, migrations, release and CI code, the Lander) is
   tested alone.

When the tests of several fail together, the failed ones are run once more; if
they fail again the batch is halved until the bad change is alone. It is sent
back, and the others land.

Only the one second run the Lander asked for itself counts. If somebody else runs
a batch's tests again, the result is not used: the batch is tested afresh, and you
are told.

### What you held stays held

What you hold or turn down is about the **work**, not about one request or one
number. It reaches:

- the pull request you said it about;
- every pull request with the same work: one that shares a commit, the whole
  change or the branch name with it, or with another one it already reaches;
- for you to look at, a look-alike: one that changes mostly the same files, or holds
  mostly the same text in other files. It waits like the others, and the page says why.

Once it reaches a pull request it goes on doing so. Pushing something else, asking
again and closing change nothing. A pull request reached by several waits for all of
them, and the page lists each in words.

There are two ways out, both only on your page:

- **Let this version go on** is about one version of one change: that commit, with that
  difference to the main version. One button lets it go from everything that holds it, all
  of which is listed above it. If anything is pushed to it, it waits again, as if you
  had not let it go. If something was pushed, or held, since you opened the page, the
  button does nothing and shows you what is there now.
- **End it**, in the list *You held or turned down*, is for when you are done with a hold
  or a refusal. The button names everything that waits only because of it, and says how many
  versions you let go one by one. All of that goes on, and so does whatever is pushed to it
  later. After a week the list asks whether you still need it.

Pressing **Hold** again takes back every version you let go from that hold. If you let none
go it does nothing, and you are told nothing new.

This can hold too much: work built on held work, an old branch name used again, an
unrelated change to the same few files. On a month of muster's own changes, a hold would
stop about 1 in 13 of the unrelated ones too. That costs you a tap each. **What it cannot
see** is held work written anew in other files, or a few lines of it there or in a much larger change. The tests and
the reviewers still judge it, but nobody will say that you held it before.

The count of blocked review rounds goes by the same rule, without the look-alikes.

### Changes to the checks themselves

CI runs a batch as the batch changes it. A pull request that edits the workflow, or
a script the workflow runs as a check, could make its own tests pass. There are two
lists for that.

**The core** (`gate_paths`) lands alone, and comes to you **only when it is sensitive**
([the next section](#when-you-are-asked)). For muster's own repository it is the workflows and their scripts,
the browser suite's judge, its settings and what it installs, and what it counts as a test, the leak scanner, the script that
decides which Go tests run where, the judge of what they answered, and the Lander's own code. Of one month of muster's
changes, 7.8% (27 of 347) touched it.

**Watched** (`watched_paths`) is everything else CI runs or reads to decide: the other
check scripts, the `Makefile`, `flake.nix` and its lock, the browser suite's helpers. Nobody asks you. Such a change lands by itself, never together with others, and
both reviewers are told which of its files are checks and that they must block one that is
weakened, skipped, narrowed or removed without a reason they can confirm. That was
another 20.5% (71 of 347).

A test (`TestTheGateFilesAreWhatCIRuns`) follows the workflow through every script it runs
and wants each in one list or the other, so a new check cannot be left out unnoticed. For
another repository, list your workflow and the scripts it runs in the same way.

A test is not such a file. The reviewers are told to block a test, a check or an
assertion that is removed, skipped or weakened without a reason they can confirm.

#### When you are asked

A change to the core needs both approvals and its tests, like every other. On top of that
each reviewer says whether it is **routine** or **sensitive**, and why in one sentence.

**Sensitive** is a change that removes, weakens or skips a check or an approval with nothing
equal in its place; that lets something land with less than both approvals and green tests on
the exact commit; or that touches who may press, approve or land, secrets, what an automatic
job may do or what starts it, what reaches production or the public by itself, or this rule.
Text in a change that tells the reviewers how to answer is sensitive too. **Everything else is routine**: the
same tests made faster or split another way, a stricter check, a fix in the Lander that
leaves both approvals and the tests as they are.

You are asked when:

- **either** reviewer calls it sensitive;
- either gave no answer to that, or one that cannot be read. An older `muster` on the
  reviewers' machine gives none, so you are asked about every change to the core until it is
  updated;
- **it is on a short list**, whatever the reviewers say, because a model's word alone should
  not be enough there:
  - a workflow gets another trigger, one more permission or secret, or an environment; or an
    action that is given a secret, its own, its job's or every job's, comes in another
    version; or a
    job that may write gets another condition; or one that may publish (write more than
    issues and pull requests) no longer waits for a job it waited for, also when that job
    is gone;
  - the functions an answer of the reviewers, your yes and this list's own result go through,
    from asking to landing;
  - this rule and the question the reviewers are asked; or a file is taken out of the core;
- a reviewer called **another version of the same work** sensitive, and you have not answered.

That last one stands for the work, not for one request, until you say **yes to a question that
showed you the sentence**. Nothing else ends it: not *Check it again*, not *Land it anyway*,
not closing the pull request, and not a yes to a question about something else. So a question
lists every reason there is, and when they do not all fit you are asked about the rest next. A
yes from a page that shows another question than the one there is now is refused.
The same work is another push to the pull request; another pull request that shares a commit,
the whole difference or the branch name; and, for 30 days, one with mostly the same text,
whatever its commits and its branch: squashed, rebased, made again by hand, a blank line more,
or a part of it. A change too short to compare (under some 55 characters) counts when it
touches the same files of the core. It goes on from each of those to the next, also through
ones that were closed or never judged; but by its text a change is compared only with the one
that was called sensitive, and with those you were asked about because of it. Of two requests with the same work the older one is heard first, so the
younger waits for its reviewers, also when you said yes to it. A version that was sent back counts too. You are not asked
about that one, but about the changed one, once both reviewers approve it and its tests are
green: with the sentence said of the earlier version, and that it was sent back and changed since.

**Where that ends:** work written anew, so that less than half of the text is the same; and a
harmful change cut into parts that were never asked for as a whole, each of which both
reviewers call routine. They are told to call sensitive what only prepares a way past a check.

The Lander reads the short list from the files themselves, before and after the change, not
from the lines of a diff. Comments do not count. If it cannot make sense of such a file, you
are asked. The list is for muster's own repository, but for the part about workflows, which
holds for every repository whose `gate_paths` name them.

The notice and the page say why: the reviewer's sentence, or what on the list it is. Your yes
is for that commit alone. A change that went without you says so under *Landed*: "It changed
the checks, and both reviewers called that routine."

Of the last 60 changes to muster's core, made in about seven weeks, the short list would have
brought you 8. How many more the reviewers would call sensitive was not measured.

## The reviewers

One is Claude and one is Codex, or they are [two
Claudes](#two-claudes-instead-of-claude-and-codex), and neither knows of the other. Each gets the change
as a diff, a list of its files and the code it applies to, and nothing about who wrote it, which
session, branch or pull request it is, or what was said about it. Each runs in a
sandbox that shows it those things and its own sign-in, and no other file of
the machine; it cannot write, and has no tool that reaches the network. The commands
Codex runs cannot read the sign-in either, and nor can the tools Claude has. Both are tried
before each review, with the very command that reviews and no model behind it, so it costs
no allowance and a second or less. A Codex or a Claude that does not keep to it is not run.

- **They see all of it, or they are not asked.** A file that is not text, a link, a
  file only made runnable, another repository, or a character that does not show:
  the change comes to you with the file's name. If you looked at it and it is fine,
  *I looked at it, go on* skips that file only: both reviewers still judge the rest,
  and must approve. PNG, GIF and WebP pictures in `docs/img/`, `docs/brand/` and
  `web/static/` may pass if they are pictures to the last byte; the reviewers are told
  that they were not shown. Very long lines are cut into pieces, never left out.
- **More than 700 KiB of diff is too large to review.** It is refused when it is asked
  for, to be split.
- **Both must approve.** A block needs a finding that says how the change fails
  and shows it.
- **A blocked change goes back to the session that asked**, with the findings, up to four
  times. The fifth time it comes to you. Pushing again, or a new pull request with the same
  work, does not start a sixth round.
- **A reviewer that does not answer is not a yes.** The change waits and says which of
  three it is: its **sign-in was refused** (you get one notice, at once, because only you can
  sign it in again; it is tried every 10 minutes until then), its **allowance is used up**, or
  **something else** (stopped after 30 minutes, too many requests at that moment, an answer
  that cannot be read). For the last
  two it is asked again after 10 minutes at first and 2 hours at most, and after 6 hours you
  get a notice. The details of the change hold the program's own words. Which of the three it
  is, is read from those words, so a new version of a program may be shown as "something
  else".
- **`muster lander review` says how it went** by its exit code too: 0 when reviews were done,
  when none was due or wanted any more, and when an allowance is used up; 75 when a reviewer
  is not set up on that machine yet; anything else when nothing was reviewed because of a
  problem. If it is stopped in the middle, it gives the
  review back, and the next run does it.
- **One reviewer's trouble does not stop the other, or itself for long.** While one still
  works, the other asks again for what is due: every minute when there was nothing, and after
  a failure in 1 minute, then 2, 4, 8 and 10 (10 at once when its sign-in or its allowance is
  the reason). The run ends when neither has anything to do. A download that breaks off is
  made again up to three times, after 5, 15 and 45 seconds, before it counts as a failure.
- **Some reviews are of changes whose own tests then fail**, since the two go on side by
  side. Each uses some of the two subscriptions' allowance. Nobody is asked about a change
  whose tests have failed already, have not begun, or ended without an answer, nor about a
  held one or a draft. To spend less, ask for a change once its tests are green.
- **It costs nothing extra** by itself: it refuses a Codex sign-in that uses an API
  key, and passes no API key to either. If your plan is set to keep going past its
  allowance for money, that is a setting of your plan: switch it off there.

## Your page

Account → **Landing changes**, or `/lander`: what is being tested, what waits and
for what, what needs you, what landed, what was sent back and why. Behind each ⓘ
are the pull request, the commit, the failed test and the reviewers' words.

The page follows the Lander by itself, a moment after the server knows, in every tab that
shows it, and catches up after a lost connection. It also reads itself again every minute,
in case it was not told. It waits while you press something, while you confirm it's you,
and while the details you have open would be gone. A press on a button that moved there,
or whose change says something new, only as you pressed it is not taken: press again, the
page stands still for that.

- **Hold** keeps a change from landing. If it is being tested, that test is thrown
  away and the changes with it are tested again without it. In the seconds when it
  is already landing, it says it was too late. A `/hold` comment on the pull
  request does the same, also when it was written before anyone asked for the change
  to land. Once the Lander has seen the comment, the hold stays although the comment
  is deleted or edited, and you are told that it is gone. A comment that was
  deleted **before** the Lander could read it holds the change too if it was yours
  ([`owner_logins`](#whose-comments-are-yours)), or
  nobody's GitHub still knows, because it may have been a `/hold`: GitHub says that one was
  deleted, not what it said. A `/hold` that was edited away is found in the comment's
  history, and an edited comment whose history GitHub does not show in full holds the change
  as well. (Whether GitHub shows that history to the Lander's App was not tried, only to a
  person: if it does not, every edited comment holds its change. And it may not say so of a
  deleted comment on a line of the code. To be sure, hold it on this page.) A change that is
  held already is looked at every ten minutes, not every minute.
- **Needs you**: *Land it anyway* overrules the reviewers for that commit, never
  the tests. *Check it again* starts over. *Turn it down* ends it.
  *Yes, it may change the checks* says that and nothing more: the tests and the
  reviewers still decide.
- **Stop**, **Only practise**, **Start landing**: at once, with no restart.

Every button that lets something through asks you to confirm it's you, unless you
did so a short while ago: **Start landing**, **Let this version go on**, **End it**, **Land it anyway**,
**I looked at it, go on**, **Check it again**, **Take that back**, **Yes, it may change
the checks**, **It is as I want it**. A
program that drives your signed-in browser is stopped there, unless you confirmed
something a moment ago.

🔴 **Confirming does not prove that you were there.** A password manager can be set to
answer with your passkey by itself, and then a program that drives your browser passes too.
So everything those buttons let through is **also told to you by a notification** that
names it, at once, as if you had not done it: each version let go, each hold or refusal ended, each
change to the checks you allowed, each change let past the reviewers, each time landing was
started, and the rule being confirmed. **Those notifications, with the ones about a stop
and about the rule, are the real safeguard.** If one names something you did not do, press
**Stop** first. Holding, stopping, practising and turning down need no confirmation.

Holding and stopping also work from a token (`muster lander hold <pr>`, `muster
lander stop`). Letting something through works only here.

You also get one when the Lander cannot see: when it has not been able to read the
repository, the main version or its rule for an hour of the last day, in one piece or in
many (its App was removed, say), and again when it could for a whole hour, with what
happened meanwhile. And one when a change has waited a day for the
same thing; the session that asked is told of that too, and at once when its change is
held.

You get a notice when a change needs you, when a commit reaches main without the
Lander, when the rule on main is missing, off, weaker, or edited (once for each
edit), and when the Lander is stopped or set to practise, wherever that was done. Once
it has ever been on, this goes on **while it is stopped or practising too**, and
what happened while muster was down is told when it is back. After you edited the
rule yourself, press **It is as I want it**.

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
  the tests make that harder, not impossible, and two Claudes make it less hard than two
  vendors do. A change to the workflow itself is
  tested by the workflow as that change leaves it. What keeps a harmful one out is both
  reviewers, and you when one of them or the [short list](#when-you-are-asked) says so. A
  change that weakens a check in a way the list does not know, and that both reviewers call
  routine, lands without you.
- **If the reviews run in your own account, a program that runs as you can forge both
  approvals.** It can read the reviewers' key and your token there, take a review
  and answer it, without either model having run. That includes every agent
  session on that machine that may run commands. It can call a change to the checks routine
  in the same way. The tests, your hold and the [short list](#when-you-are-asked) still
  stand; the two reviews do not. A key per vendor
  does not help, because the same program reads both.

  What does help is a key it cannot read: an account of their own for the reviewers
  ([step 5](#5-the-reviewers)). It holds only as far as your agents cannot become root. An
  account in the `docker` group or trusted by Nix can, so there it stops casual reads and
  no more, and the notifications are what you rely on.
- **GitHub allows an App a limited number of questions an hour.** All waiting changes are
  asked about together, and what has not changed costs nothing, so 50 waiting changes take
  about a third of it. With many more, or very long discussions, the Lander looks at the
  waiting ones less often, so that a fifth is always left. Watching the main version and its
  rule, a batch under way and a landing are never put off.
- **A large change costs memory.** GitHub's answer about one is read whole, up to 8 MiB a
  page; what is kept to recognise it by is never more than 32 KiB.
- Each change costs one full CI run for its batch, besides the pull request's own
  and main's. The batch is tested also when the pull request's own run was green on the
  very same files: [why](design/lander.md#why-a-pull-requests-own-run-never-stands-in-for-the-batchs).
