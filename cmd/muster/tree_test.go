package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// ---------------------------------------------------------------------------
// THE VERB LEDGER.
//
// 🔴 EXACT EQUALITY, IN THREE DIRECTIONS, AND EACH ONE CATCHES A DIFFERENT
// MISTAKE. This binary's verb set was decided in the extraction plan: twelve,
// named. Anything that changes that set has to change this file, which is a
// line a reviewer reads.
//
//	(1) len(registered) == wantVerbCount     — a verb cannot be ADDED silently,
//	                                           even WITH a ledger row, because
//	                                           the count is pinned to the number
//	                                           the plan names rather than to
//	                                           len(wiring).
//	(2) len(wiring)     == wantVerbCount     — and the ledger cannot drift from
//	                                           it either.
//	(3) the two NAME SETS are equal          — so a verb cannot be renamed, and
//	                                           a ledger row cannot name a verb
//	                                           that does not exist.
//
// ⚠ PINNING ONLY len(registered) == len(wiring) IS THE WEAK FORM, AND IT IS THE
// ONE THE UPSTREAM LEDGER USED. Under it, adding a verb and adding its ledger
// row in the same commit passes — which is exactly how a set that was supposed
// to be a decision becomes a default. The literal below is the decision.
//
// And each row is asserted by EXERCISING the command and observing which route
// the fake server actually received. Asserting existence alone would prove only
// that a name is registered; this proves the name reaches an endpoint.
// ---------------------------------------------------------------------------

// wantVerbCount is the number of verbs this binary is specified to have.
//
// 🔴 CHANGING IT IS A DESIGN DECISION, NOT A TEST FIX. The extraction split the
// upstream CLI's verbs between two binaries; this half is: task ls/get/create/
// status/comment, agent ls/resolve/messages, agent task get/comment/status, and
// chief ask. If a thirteenth is genuinely wanted, change this number, add its
// ledger row, and say so in the commit — do not discover it in a diff.
//
// 23 → 28: the five `tenant` verbs (phase 1 of docs/design/multi-tenant.md),
// ledgered in tenantWiring below because four of them reach no route at all.
//
// 28 → 29: `nudge next` (nudge.go), a host's oldest chief-nudge notice as a
// tmux target for a jump key — read from the attention summary.
//
// 29 → 30: `agent create` (agent_create.go), POST /api/agents — the machine
// route that replaced the web UI's dispatch form (docs/design/chief-dispatch.md
// phase 2), on its own agent-create token.
//
// 43 → 44: `plugins deliver-to` (plugins.go), PUT /api/plugins/{id}/deliver-to —
// bind a plugin to a builtin officer.
//
// 44 → 45: `pr-session` (pr_session.go), GET /api/pr-sessions — which of your
// sessions created a pull request, and its `claude --resume` line.
//
// 46 → 47: `officer usage` (officer.go), GET /api/officers/defs/{officer}/usage
// — an officer's model spend per UTC day.
// 47 → 52: `officer ls|create|pause|resume|delete` (officer.go) — officers
// declared in the database (migration 0136), with no restart.
//
// 52 → 54: `asks log` and `asks summary` (asks.go), GET /api/asks/log and
// /api/asks/summary — reading the ask log (docs/asks.md).
//
// 54 → 57: `job list|runs|run` (job.go), /api/host-jobs — scheduled host
// jobs (docs/host-jobs.md): read what the hosts declare, read a job's runs,
// run one now. No verb declares or changes a job: that is the host's.
//
// 57 → 58: `job forget` (job.go), DELETE /api/host-jobs/{name} — forget a
// job of a host that is gone (its row, runs and schedule).
//
// 58 → 60: `content-set put` and `content-set media` (content_set.go),
// POST /api/plugins/{plugin}/content-sets and /api/content-entries/{id}/media
// — create an approved content set, and bind an entry's media.
//
// 60 → 61: `page publish` (page.go), POST /api/pages/{id}/versions — publish
// the next version of one of your pages from a script.
//
// 61 → 63: `job pause` and `job resume` (job.go), POST
// /api/host-jobs/{name}/pause|resume — pause or resume a job's schedule
// without its failure notice (docs/host-jobs.md).
//
// 63 → 64: `task attach` (task.go), POST /api/tasks/{id}/attachments — add a
// file to a task with your own personal token, as the task page's Add file
// does (docs/officers-builtin.md: delivering an officer's task's files).
//
// 64 → 66: `token request` and `token collect` (token_request.go), POST
// /mirror/token-requests and …/{id}/collect — a machine asks, with its own
// mirror token, for a narrow key its owner approves on their phone, and
// collects it once (docs/auth.md, "A narrow key approved on your phone").
//
// 66 → 67: `fleet-report` (fleet_report.go), GET /api/fleet-report — the
// chief's fleet_report tool's report, read with no chief turn.
//
// 67 → 72: `content-set policy put|ls|disable` (content_set.go), the owner's
// auto-approval policies (POST /api/plugins/{plugin}/content-policies, GET
// /api/content-policies, POST /api/content-policies/{id}/disable; enabling
// one is the browser's alone), and `agent content-set put|media`, the agent
// door (POST /agent/content-sets/{plugin}, /agent/content-entries/{id}/media)
// an agent working an officer's handed-off task files a set through.
//
// 72 → 74: `errors list` and `errors export` (errors.go), GET /api/errors and
// /api/errors/export — reading this install's error log (docs/errors.md).
//
// 74 → 75: `page asset add` (page.go), POST /api/pages/{id}/assets — attach a
// file to one of your pages with your own personal token.
//
// 75 → 80: `lander ask|status|hold|stop|review` (lander.go), /api/lander — the
// merge queue (docs/lander.md): ask for a pull request to be landed, read the
// queue, hold a change, stop it, and do its reviews on this machine. No verb
// starts it or lets anything through: that is its owner's page's.
const wantVerbCount = 80

// minRunnableCommands is a hardcoded floor BELOW wantVerbCount. It exists so
// that a tree wired to NOTHING cannot pass this file vacuously: a tree that lost
// its subcommands would count 0 and fail here with a message about the wiring
// rather than about the ledger.
const minRunnableCommands = 8

// wiring is the command -> route map.
var wiring = []struct {
	name      string
	args      []string
	wantRoute string
}{
	{"agent ls", []string{"agent", "ls"}, "GET /api/agents"},
	{"agent resolve", []string{"agent", "resolve", "clever-fox"}, "GET /api/agents"},
	// The machine read of an agent's chat. It takes the NAME in the path, so
	// unlike `chief ask` it performs no resolve step — asserting it reaches
	// /api/agents/{name}/messages rather than /api/agents is what pins that.
	{"agent messages", []string{"agent", "messages", "chief"}, "GET /api/agents/chief/messages"},
	// Creating an agent (agent_create.go) on MUSTER_AGENT_CREATE_TOKEN, which
	// the runner below sets: the verb refuses locally without it.
	{"agent create", []string{"agent", "create", "--start=false", "--prompt", "x"}, "POST /api/agents"},
	// Removing an agent by name (agent_rm.go): a host officer instance's
	// left-over row needs no provisioner (docs/design/officers-on-hosts.md).
	{"agent rm", []string{"agent", "rm", "officer-marketing-example-1"}, "DELETE /api/agents/officer-marketing-example-1"},
	// The /agent/task* family carries no id: the token identifies the caller and
	// the server resolves the bound task from it. That these three reach
	// /agent/task* rather than /api/tasks/* is the whole point of the commands —
	// those routes are what preserve agent attribution and the complete gate.
	{"agent task get", []string{"agent", "task", "get"}, "GET /agent/task"},
	{"agent task comment", []string{"agent", "task", "comment", "--body", "x"}, "POST /agent/task/comment"},
	{"agent task status", []string{"agent", "task", "status", "in_progress"}, "PATCH /agent/task/status"},
	{"task ls", []string{"task", "ls"}, "GET /api/tasks"},
	{"task get", []string{"task", "get", "5"}, "GET /api/tasks/5"},
	{"task create", []string{"task", "create", "--body", "x"}, "POST /api/tasks"},
	{"task status", []string{"task", "status", "5", "in_progress"}, "PATCH /api/tasks/5/status"},
	{"task comment", []string{"task", "comment", "5", "--body", "x"}, "POST /api/tasks/5/comments"},
	{"task attach", []string{"task", "attach", "5", "/dev/null"}, "POST /api/tasks/5/attachments"},
	// `chief ask` resolves the agent name over GET /api/agents first, so the
	// route asserted here is the SECOND of its two requests.
	{"chief ask", []string{"chief", "ask", "--text", "how are things?"},
		"POST /api/agents/chief/messages"},
	// Replacing the chief (chief_replace.go): without --confirm the server
	// changes nothing and answers the plan.
	{"chief replace", []string{"chief", "replace", "--kind", "claude-code", "--cc-account", "acct", "--confirm", "chief"}, "POST /api/chief/replace"},
	// Accounts PR 6: personal API tokens and the identity probe.
	{"token ls", []string{"token", "ls"}, "GET /api/tokens"},
	{"token revoke", []string{"token", "revoke", "9"}, "DELETE /api/tokens/9"},
	// A narrow key requested with this machine's mirror token (a later --token
	// overrides the runner's), approved on the owner's phone, collected once.
	{"token request", []string{"token", "request", "--scope", "task-delivery", "--wait", "--token", testMirrorToken}, "POST /mirror/token-requests"},
	{"token collect", []string{"token", "collect", "3", "--token", testMirrorToken}, "POST /mirror/token-requests/3/collect"},
	{"whoami", []string{"whoami"}, "GET /api/whoami"},
	// Browser flows (muster 0012): a personal token's queue and read verbs.
	{"flow enqueue", []string{"flow", "enqueue", "muse.poll", "--param", "thread=Side chat"}, "POST /api/flows/jobs"},
	{"flow ls", []string{"flow", "ls"}, "GET /api/flows/jobs"},
	{"flow status", []string{"flow", "status", "9"}, "GET /api/flows/jobs/9"},
	// The 22nd verb (muse dispatch): cancel a queued / dismiss a needs_operator job.
	{"flow cancel", []string{"flow", "cancel", "9"}, "POST /api/flows/jobs/9/cancel"},
	// Session routing: a mirrored session's reply_to_chief (route.go).
	{"route reply", []string{"route", "reply", "rt_0123456789abcdef01234567", "--body", "x"}, "POST /api/routes/rt_0123456789abcdef01234567/reply"},
	// Retrying an unconfirmed plugin message (plugin_retry.go).
	{"plugins retry", []string{"plugins", "retry", "6"}, "POST /api/plugins/messages/6/retry"},
	// Binding a plugin to a builtin officer (plugin_outbound.go).
	{"plugins deliver-to", []string{"plugins", "deliver-to", "6", "officer:example:main"}, "PUT /api/plugins/6/deliver-to"},
	// Approved content sets (content_set.go): the file is sent unparsed (stdin
	// here: the runner passes none), and the media as multipart.
	{"content-set put", []string{"content-set", "put", "example-relay", "--file", "-"}, "POST /api/plugins/example-relay/content-sets"},
	{"content-set media", []string{"content-set", "media", "412", "/dev/null"}, "POST /api/content-entries/412/media"},
	// Auto-approval policies (content_set.go): propose, list, stop.
	{"content-set policy put", []string{"content-set", "policy", "put", "example-relay", "--posting-officer", "social:main",
		"--author-officer", "content:main", "--venue", "example.social"}, "POST /api/plugins/example-relay/content-policies"},
	{"content-set policy ls", []string{"content-set", "policy", "ls"}, "GET /api/content-policies"},
	{"content-set policy disable", []string{"content-set", "policy", "disable", "7"}, "POST /api/content-policies/7/disable"},
	// The agent door (content_set.go): the calling agent's own token is the identity.
	{"agent content-set put", []string{"agent", "content-set", "put", "example-relay", "--file", "-"}, "POST /agent/content-sets/example-relay"},
	{"agent content-set media", []string{"agent", "content-set", "media", "412", "/dev/null"}, "POST /agent/content-entries/412/media"},
	// Publishing a page's version (page.go): the blocks from a file, since
	// the verb refuses blocks that are not JSON before any request.
	{"page publish", []string{"page", "publish", "412", "--blocks", "testdata/page-blocks.json"}, "POST /api/pages/412/versions"},
	// Attaching a file to a page (page.go): a file that exists, since the
	// verb reads it before any request.
	{"page asset add", []string{"page", "asset", "add", "412", "testdata/page-blocks.json"}, "POST /api/pages/412/assets"},
	// The built-in officer store's admin API (officer.go, #503 slice 7): ten
	// verbs. `officer type put` reads its charter from a file (stdin here: the
	// runner passes none, so the empty charter is what is sent).
	{"officer type ls", []string{"officer", "type", "ls"}, "GET /api/officers/types"},
	{"officer type get", []string{"officer", "type", "get", "marketing"}, "GET /api/officers/types/marketing"},
	{"officer type put", []string{"officer", "type", "put", "marketing", "--charter-file", "-"}, "PUT /api/officers/types/marketing"},
	{"officer type delete", []string{"officer", "type", "delete", "marketing"}, "DELETE /api/officers/types/marketing"},
	{"officer def ls", []string{"officer", "def", "ls"}, "GET /api/officers/defs"},
	{"officer def put", []string{"officer", "def", "put", "marketing:example"}, "PUT /api/officers/defs/marketing:example"},
	{"officer def delete", []string{"officer", "def", "delete", "marketing:example"}, "DELETE /api/officers/defs/marketing:example"},
	{"officer item ls", []string{"officer", "item", "ls", "marketing:example"}, "GET /api/officers/defs/marketing:example/items"},
	{"officer item enqueue", []string{"officer", "item", "enqueue", "marketing:example", "--kind", "post", "--subject", "s1"}, "POST /api/officers/defs/marketing:example/items"},
	{"officer item resolve", []string{"officer", "item", "resolve", "marketing:example", "7"}, "POST /api/officers/defs/marketing:example/items/7/resolve"},
	// Schedules (slice 8): three more.
	{"officer schedule ls", []string{"officer", "schedule", "ls", "marketing:example"}, "GET /api/officers/defs/marketing:example/schedules"},
	{"officer schedule put", []string{"officer", "schedule", "put", "marketing:example", "nightly", "--cron", "0 6 * * *", "--kind", "k", "--subject", "s"}, "PUT /api/officers/defs/marketing:example/schedules/nightly"},
	{"officer schedule delete", []string{"officer", "schedule", "delete", "marketing:example", "nightly"}, "DELETE /api/officers/defs/marketing:example/schedules/nightly"},
	// An officer's model spend per day (officer_llm_usage).
	{"officer usage", []string{"officer", "usage", "marketing:example", "--days", "7"}, "GET /api/officers/defs/marketing:example/usage"},
	// Officers declared in the database (0136): five more.
	{"officer ls", []string{"officer", "ls"}, "GET /api/officers/declared"},
	{"officer create", []string{"officer", "create", "scout:main", "--runtime", "pod"}, "POST /api/officers/declared"},
	{"officer pause", []string{"officer", "pause", "scout:main"}, "POST /api/officers/declared/scout:main/pause"},
	{"officer resume", []string{"officer", "resume", "scout:main"}, "POST /api/officers/declared/scout:main/resume"},
	{"officer delete", []string{"officer", "delete", "scout:main"}, "DELETE /api/officers/declared/scout:main"},
	// The 23rd verb: `doctor` (doctor.go), the onboarding check. The harness
	// serves plain http, so `server` would FAIL; it is skipped here, as are the
	// checks that need a sign-in. What this row pins is the route.
	{"doctor", []string{"doctor", "--skip", "server,manifest,sign-in,push,dictation"}, "GET /api/doctor"},
	// A host's chief-nudge notices (nudge.go), read from the attention summary.
	{"nudge next", []string{"nudge", "next", "--host", "alpha"}, "GET /api/attention/summary"},
	// Which session created a pull request (pr_session.go), read from session_prs.
	{"pr-session", []string{"pr-session", "acme/widget#12"}, "GET /api/pr-sessions"},
	// Reading the ask log (asks.go): your asks, and their summary.
	{"asks log", []string{"asks", "log", "--kind", "plain_text", "--since", "7d"}, "GET /api/asks/log"},
	{"asks summary", []string{"asks", "summary"}, "GET /api/asks/summary"},
	// Reading the error log (errors.go): its groups, and the export bundle.
	{"errors list", []string{"errors", "list", "--since", "7d"}, "GET /api/errors"},
	{"errors export", []string{"errors", "export"}, "GET /api/errors/export"},
	// The fleet report with no chief turn (fleet_report.go): --json, so the
	// stdout sweep (output_test.go) reads the one JSON form.
	{"fleet-report", []string{"fleet-report", "--since", "2d", "--json"}, "GET /api/fleet-report"},
	// Scheduled host jobs (job.go): the declared jobs, a job's runs, run now.
	{"job list", []string{"job", "list"}, "GET /api/host-jobs"},
	{"job runs", []string{"job", "runs", "smoke", "--host", "alpha"}, "GET /api/host-jobs/smoke/runs"},
	{"job run", []string{"job", "run", "smoke"}, "POST /api/host-jobs/smoke/run"},
	{"job pause", []string{"job", "pause", "smoke"}, "POST /api/host-jobs/smoke/pause"},
	{"job resume", []string{"job", "resume", "smoke", "--host", "alpha"}, "POST /api/host-jobs/smoke/resume"},
	{"job forget", []string{"job", "forget", "alpha", "smoke"}, "DELETE /api/host-jobs/smoke"},
	// The Lander (lander.go).
	{"lander ask", []string{"lander", "ask", "7"}, "POST /api/lander/changes"},
	{"lander status", []string{"lander", "status"}, "GET /api/lander"},
	{"lander hold", []string{"lander", "hold", "#7"}, "POST /api/lander/changes/7/hold"},
	{"lander stop", []string{"lander", "stop"}, "POST /api/lander/stop"},
	{"lander review", append(landerReviewArgs(), "--json"), "POST /api/lander/reviews/claim"},
}

// tenantWiring is the `tenant …` half of the ledger. These verbs manage files
// under ~/.muster, so they cannot run through `wiring`'s runner (which passes
// --token, which `tenant add` refuses): each row runs in its own temp HOME.
// wantRoute "" means the verb is LOCAL and must send no request at all.
var tenantWiring = []struct {
	name      string
	run       func(f *leakFixture) result
	wantRoute string
}{
	{"tenant list", func(f *leakFixture) result { return f.run(nil, "tenant", "list") }, ""},
	{"tenant current", func(f *leakFixture) result { return f.run(nil, "tenant", "current") }, ""},
	{"tenant use", func(f *leakFixture) result { return f.run(nil, "tenant", "use", "default") }, ""},
	{"tenant remove", func(f *leakFixture) result { f.addWork(); return f.run(nil, "tenant", "remove", "work") }, ""},
	{"tenant add", func(f *leakFixture) result {
		return f.runStdin(nil, workTok+"\n", "tenant", "add", "work", "--api-url", f.work.srv.URL)
	}, "GET /api/whoami"},
}

func TestEveryTenantVerbReachesItsRouteOrNone(t *testing.T) {
	for _, w := range tenantWiring {
		t.Run(w.name, func(t *testing.T) {
			f := newLeakFixture(t)
			got := w.run(f)
			if got.code != exitOK {
				t.Fatalf("exit = %d, stderr=%q", got.code, got.stderr)
			}
			var seen []string
			for _, h := range []*harness{f.dflt, f.work, f.alien} {
				for _, r := range h.requests() {
					seen = append(seen, r.method+" "+strings.SplitN(r.uri, "?", 2)[0])
				}
			}
			want := []string{}
			if w.wantRoute != "" {
				want = []string{w.wantRoute}
			}
			if strings.Join(seen, ",") != strings.Join(want, ",") {
				t.Errorf("%s sent %v, want exactly %v", w.name, seen, want)
			}
		})
	}
}

// runnableCommands walks the tree and returns the full path of every command
// that actually does work. Our commands all use RunE; cobra's built-in `help`
// uses Run, so this is a structural filter rather than a name blocklist.
//
// The two roles (`server`, `host`, roles.go) are not API verbs: each hands its
// argv to another program. They carry roleAnnotation and are counted by their
// own ledger, TestTheRolesAreExactlyServerAndHost, not by this one.
func runnableCommands(c *cobra.Command, prefix string) []string {
	var out []string
	name := strings.TrimSpace(prefix + " " + c.Name())
	if c.RunE != nil && c.Annotations[roleAnnotation] == "" {
		out = append(out, name)
	}
	for _, sub := range c.Commands() {
		out = append(out, runnableCommands(sub, name)...)
	}
	return out
}

func TestTheVerbLedgerIsExactlyTheSpecifiedSet(t *testing.T) {
	a := inspectApp()
	root := newRootCmd(a)
	var registered []string
	for _, r := range runnableCommands(root, "") {
		registered = append(registered, strings.TrimPrefix(r, a.progName+" "))
	}
	t.Logf("%d commands registered, %d+%d ledger rows, %d specified", len(registered), len(wiring), len(tenantWiring), wantVerbCount)

	if len(registered) < minRunnableCommands {
		t.Fatalf("only %d runnable commands registered (%v), want at least %d — the tree is wired to nothing",
			len(registered), registered, minRunnableCommands)
	}
	// (1) and (2): both sides pinned to the SPECIFIED number, not to each other.
	if len(registered) != wantVerbCount {
		t.Fatalf("🔴 this binary registers %d verbs (%v) and is specified to have %d.\n"+
			"Adding or removing a verb is a design decision: change wantVerbCount, add or drop the "+
			"ledger row, and say so in the commit.", len(registered), registered, wantVerbCount)
	}
	if len(wiring)+len(tenantWiring) != wantVerbCount {
		t.Fatalf("🔴 the wiring ledgers have %d+%d rows and this binary is specified to have %d verbs",
			len(wiring), len(tenantWiring), wantVerbCount)
	}

	// (3) the two NAME SETS are equal, with a duplicate check so two rows naming
	// one verb cannot stand in for a missing row.
	have := map[string]bool{}
	for _, r := range registered {
		if have[r] {
			t.Fatalf("the command tree reports %q twice; runnableCommands is not producing unique paths", r)
		}
		have[r] = true
	}
	want := map[string]bool{}
	names := []string{}
	for _, w := range wiring {
		names = append(names, w.name)
	}
	for _, w := range tenantWiring {
		names = append(names, w.name)
	}
	for _, n := range names {
		if want[n] {
			t.Fatalf("the wiring ledger names %q twice — two rows for one verb would hide a missing row", n)
		}
		want[n] = true
	}
	for name := range want {
		if !have[name] {
			t.Errorf("🔴 the ledger names %q but the tree does not have it; the tree has %v", name, registered)
		}
	}
	for name := range have {
		if !want[name] {
			t.Errorf("🔴 the tree has %q and the ledger does not exercise it. Every verb must prove it "+
				"reaches an endpoint; an unexercised one is a name with no evidence behind it.", name)
		}
	}
}

func TestEveryCommandReachesItsRoute(t *testing.T) {
	for _, w := range wiring {
		t.Run(w.name, func(t *testing.T) {
			h := newHarness(t)
			// 🔴 TWO ROWS, AND THE IDS ARE DIFFERENT ON PURPOSE. `chief ask`
			// resolves a name against this roster before it writes, so a fixture
			// where both agents shared an id could not tell a verb that resolved the
			// RIGHT name from one that took whatever came first.
			h.json("GET /api/agents", http.StatusOK,
				`[{"id":11,"name":"clever-fox"},{"id":12,"name":"chief"}]`)
			h.json("POST /api/agents", http.StatusCreated, `{"agent":{"id":13,"name":"spry-newt"},"started":false}`)
			h.json("GET /api/agents/chief/messages", http.StatusOK,
				`{"agent":"chief","agentId":12,"sessionId":8,"sessionCount":1,"sessions":[],`+
					`"messages":[{"id":1,"sessionId":8,"role":"user","kind":"text","content":"hi",`+
					`"toolId":"","toolName":"","toolOk":false,"createdAt":"2000-01-02T12:00:00Z"}],`+
					`"count":1,"limit":50,"maxLimit":200,"before":0,"hasMore":false,"nextBefore":0}`)
			h.json("POST /api/agents/chief/messages", http.StatusOK,
				`{"agent":"chief","agentId":12,"sessionId":8,"reply":"all quiet"}`)
			h.json("GET /api/tasks", http.StatusOK, `[]`)
			h.json("GET /api/tasks/5", http.StatusOK, `{"id":5}`)
			h.json("POST /api/tasks", http.StatusOK, `{"id":5}`)
			h.json("PATCH /api/tasks/5/status", http.StatusOK, `{"id":5}`)
			h.json("POST /api/tasks/5/comments", http.StatusOK, `{"id":5,"author":"claude-code"}`)
			// The /agent/task* family takes no id — the token identifies the caller
			// and the server resolves its bound task.
			h.json("GET /agent/task", http.StatusOK, `{"id":42,"status":"in_progress"}`)
			h.json("POST /agent/task/comment", http.StatusOK, `{"id":1,"noteId":42,"author":"spry-newt"}`)
			h.json("PATCH /agent/task/status", http.StatusOK, `{"id":42,"status":"in_progress"}`)
			h.json("GET /api/tokens", http.StatusOK, `[]`)
			h.json("DELETE /api/tokens/9", http.StatusOK, `{"id":9,"revoked":true}`)
			h.json("GET /api/whoami", http.StatusOK, `{"userId":7,"role":"member","via":"api-token"}`)
			tokenRequestRoutes(h)
			h.json("POST /api/flows/jobs", http.StatusCreated, `{"id":9,"flow":"muse.poll","status":"queued"}`)
			h.json("GET /api/flows/jobs", http.StatusOK, `[]`)
			h.json("GET /api/flows/jobs/9", http.StatusOK, `{"id":9,"status":"done"}`)
			h.json("POST /api/flows/jobs/9/cancel", http.StatusOK, `{"id":9,"status":"cancelled"}`)
			h.json("POST /api/routes/rt_0123456789abcdef01234567/reply", http.StatusOK, `{"route_id":"rt_0123456789abcdef01234567","state":"relayed","nested":{"a":1}}`)
			h.json("POST /api/plugins/messages/6/retry", http.StatusAccepted, `{"id":6,"status":"queued","retrying":true}`)
			h.json("PUT /api/plugins/6/deliver-to", http.StatusOK, `{"plugin_id":6,"plugin_name":"example-relay","deliver_to":"officer:example:main"}`)
			h.json("POST /api/plugins/example-relay/content-sets", http.StatusCreated, `{"id":3,"status":"pending","entries":[]}`)
			h.json("POST /api/content-entries/412/media", http.StatusOK, `{"id":412,"key":"d-001","media_sha256":["x"]}`)
			h.json("POST /api/plugins/example-relay/content-policies", http.StatusOK, `{"id":7,"status":"proposed","enable_at":"/plugins/content-policies#content-policy-7"}`)
			h.json("GET /api/content-policies", http.StatusOK, `{"policies":[]}`)
			h.json("POST /api/content-policies/7/disable", http.StatusOK, `{"id":7,"status":"disabled"}`)
			h.json("POST /agent/content-sets/example-relay", http.StatusCreated, `{"set":{"id":3,"status":"approved"},"auto_approved":true}`)
			h.json("POST /agent/content-entries/412/media", http.StatusOK, `{"id":412,"key":"d-001","media_sha256":["x"]}`)
			h.json("POST /api/pages/412/versions", http.StatusCreated, `{"page_id":412,"version":2,"size":"1 KiB of 512 KiB"}`)
			h.json("POST /api/pages/412/assets", http.StatusCreated, `{"asset_id":"AAAAAAAAAAAAAAAAAAAAAA","ref":"asset:AAAAAAAAAAAAAAAAAAAAAA"}`)
			h.json("POST /api/tasks/5/attachments", http.StatusOK, `{"task_id":5,"attachments":[]}`)
			h.json("DELETE /api/agents/officer-marketing-example-1", http.StatusAccepted, `{"removing":"officer-marketing-example-1","id":5,"teardown":"row"}`)
			h.json("GET /api/officers/types", http.StatusOK, `{"types":[]}`)
			h.json("GET /api/officers/types/marketing", http.StatusOK, `{"key":"marketing"}`)
			h.json("PUT /api/officers/types/marketing", http.StatusOK, `{"key":"marketing","charter_version":1}`)
			h.json("DELETE /api/officers/types/marketing", http.StatusOK, `{"deleted":"marketing"}`)
			h.json("GET /api/officers/defs", http.StatusOK, `{"defs":[]}`)
			h.json("PUT /api/officers/defs/marketing:example", http.StatusOK, `{"officer":"marketing:example"}`)
			h.json("DELETE /api/officers/defs/marketing:example", http.StatusOK, `{"deleted":"marketing:example"}`)
			h.json("GET /api/officers/defs/marketing:example/items", http.StatusOK, `{"items":[]}`)
			h.json("POST /api/officers/defs/marketing:example/items", http.StatusCreated, `{"id":7,"created":true}`)
			h.json("POST /api/officers/defs/marketing:example/items/7/resolve", http.StatusOK, `{"item":{"id":7}}`)
			h.json("GET /api/officers/defs/marketing:example/schedules", http.StatusOK, `{"schedules":[]}`)
			h.json("PUT /api/officers/defs/marketing:example/schedules/nightly", http.StatusOK, `{"name":"nightly"}`)
			h.json("DELETE /api/officers/defs/marketing:example/schedules/nightly", http.StatusOK, `{"deleted":"nightly"}`)
			h.json("GET /api/officers/defs/marketing:example/usage", http.StatusOK, `{"days":[],"total_cost_usd":0}`)
			h.json("GET /api/officers/declared", http.StatusOK, `{"officers":[]}`)
			h.json("POST /api/officers/declared", http.StatusCreated, `{"id":"scout:main","managed_by":"db"}`)
			h.json("POST /api/officers/declared/scout:main/pause", http.StatusOK, `{"id":"scout:main","paused":true}`)
			h.json("POST /api/officers/declared/scout:main/resume", http.StatusOK, `{"id":"scout:main","paused":false}`)
			h.json("DELETE /api/officers/declared/scout:main", http.StatusOK, `{"deleted":"scout:main"}`)
			h.json("GET /api/pr-sessions", http.StatusOK, `{"repo":"acme/widget","pr":12,"sessions":[{"claude_session":"00000000-0000-4000-8000-000000000012","host":"alpha","kind":"gh-pr-create","first_seen":"2000-01-02T12:00:00Z"}]}`)
			h.json("GET /api/asks/log", http.StatusOK, `{"asks":[{"id":3,"kind":"plain_text","question":"Shall I continue?","nested":{"a":1}}],"next":null}`)
			h.json("GET /api/asks/summary", http.StatusOK, `{"total":1,"by_kind":{"plain_text":1},"top_questions":[]}`)
			h.json("GET /api/errors", http.StatusOK, `{"groups":[]}`)
			h.json("GET /api/errors/export", http.StatusOK, `{"format":"muster-errors/1","groups":[]}`)
			h.json("GET /api/fleet-report", http.StatusOK, `{"type":"fleet_report","v":1,"window":{"since":"2000-01-01T00:00:00Z","until":"2000-01-03T00:00:00Z"},"coverage":{"sessions":0,"omitted":0,"hosts":[],"gaps":[]},"sessions":[]}`)
			h.json("POST /api/chief/replace", http.StatusOK, `{"deleted":null,"created":true,"agent":{"id":2,"name":"chief"}}`)
			h.json("GET /api/host-jobs", http.StatusOK, `{"hosts":[]}`)
			h.json("GET /api/host-jobs/smoke/runs", http.StatusOK, `{"host":"alpha","job":"smoke","runs":[]}`)
			h.json("POST /api/host-jobs/smoke/run", http.StatusOK, `{"host":"alpha","job":"smoke","run":{"id":4,"status":"running"}}`)
			h.json("POST /api/host-jobs/smoke/pause", http.StatusOK, `{"host":"alpha","job":"smoke","paused":true}`)
			h.json("POST /api/host-jobs/smoke/resume", http.StatusOK, `{"host":"alpha","job":"smoke","paused":false}`)
			h.json("DELETE /api/host-jobs/smoke", http.StatusOK, `{"forgot":"smoke","host":"alpha"}`)
			h.json("GET /api/lander", http.StatusOK, `{"mode":"shadow","queue":[],"ended":[]}`)
			h.json("POST /api/lander/changes", http.StatusCreated, `{"created":true,"change":{"pr":7}}`)
			h.json("POST /api/lander/changes/7/hold", http.StatusOK, `{"pr":7,"held":true}`)
			h.json("POST /api/lander/stop", http.StatusOK, `{"mode":"off"}`)
			h.json("POST /api/lander/reviews/claim", http.StatusOK, `{"review":null}`)
			h.json("GET /api/attention/summary", http.StatusOK, `{"partial":false,"items":[`+
				`{"key":"ask-3","kind":"notice","host":"alpha","target":"main:1","since":10}]}`)
			h.json("GET /api/doctor", http.StatusOK, `{"auth_mode":"password","hook_token_armed":true,`+
				`"push":true,"dictation":true,"mirror":{"enabled":true,"hosts":[{"host":"alpha","token":true,"online":true}]}}`)

			got := h.runCLIStdin(wiringStdin(w.name), w.args...)
			if got.code != exitOK {
				t.Fatalf("exit = %d, stderr=%q", got.code, got.stderr)
			}
			var hit bool
			for _, r := range h.requests() {
				if r.method+" "+strings.SplitN(r.uri, "?", 2)[0] == w.wantRoute {
					hit = true
				}
			}
			if !hit {
				t.Fatalf("command %q never reached %s; observed %+v", w.name, w.wantRoute, h.requests())
			}
		})
	}
}

// TestHelpDocumentsExitCodes: the exit-code contract must be readable from the
// binary, not only from a design document.
func TestHelpDocumentsExitCodes(t *testing.T) {
	h := newHarness(t)
	got := h.runCLI("--help")
	if got.code != exitOK {
		t.Fatalf("exit = %d", got.code)
	}
	for _, want := range []string{"Exit codes:", "8  non-JSON", "empty path parameter", "route absent"} {
		if !strings.Contains(got.stdout, want) {
			t.Fatalf("--help output does not document %q:\n%s", want, got.stdout)
		}
	}
}
