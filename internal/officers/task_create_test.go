package officers_test

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
)

// AN OFFICER'S OWN TASKS (kickoff.go ToolTaskCreate; internal/api
// officer_task_create.go). The tool's name and the item kind are LITERALS
// here: the contract, compiled (and failing) against the code before it.

// taskOfficers is every shape of builtin officer: pod, each pool of a tiered
// one, host — each must be offered officer_task_create — and an HQ one, which
// must not.
func taskOfficers(t *testing.T) (builtins []officers.Officer, hq officers.Officer) {
	t.Helper()
	list, err := officers.Parse(`[
		{"id":"marketing:main","backend":"builtin"},
		{"id":"support:main","backend":"builtin","tiers":{"routine":{"model":"haiku","max_instances":1},"judgement":{"model":"opus","max_instances":1}}},
		{"id":"marketing:host","backend":"builtin","runtime":"host","host":"host-alpha"},
		{"id":"ops:example","hq_url":"http://hq.invalid/api/v1"}]`, func(k string) string {
		if k == "MUSTER_OFFICER_TOKEN_OPS_EXAMPLE" {
			return "tok"
		}
		return ""
	}, "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range list {
		if !o.IsBuiltin() {
			hq = o
			continue
		}
		builtins = append(builtins, o.Pools()...)
	}
	if len(builtins) < 4 || hq.ID == "" {
		t.Fatalf("fixture: %d builtin pools and HQ officer %q; want both pools of the tiered one, the pod and the host", len(builtins), hq.ID)
	}
	return builtins, hq
}

// TestEveryBuiltinOfficerIsOfferedOfficerTaskCreate: the one tool rule
// (ToolOffered, ToolServed against the built-in backend's capabilities)
// gives officer_task_create to every builtin officer — pod, each pool of a
// tiered one, host — and never to an HQ officer.
func TestEveryBuiltinOfficerIsOfferedOfficerTaskCreate(t *testing.T) {
	builtins, hq := taskOfficers(t)
	for _, o := range builtins {
		if !officers.ToolServed(o, officers.BuiltinCapabilities, "officer_task_create") {
			t.Errorf("%s (tier %q, %s) is not served officer_task_create", o.ID, o.Tier, o.RuntimeKind())
		}
	}
	if officers.ToolOffered(hq, "officer_task_create") {
		t.Errorf("HQ officer %s is offered officer_task_create", hq.ID)
	}
	if need, known := officers.ToolCapability("officer_task_create"); !known || need != "" {
		t.Fatalf("ToolCapability(officer_task_create) = %q, %v; want muster's own (\"\", true)", need, known)
	}
}

// TestEveryBuiltinKickoffTellsItToFileATask: every builtin officer's first
// message lists officer_task_create among its tools and tells it to file a
// task — not to escalate that it cannot — naming its own tasks' tools, the
// caps and the task.done item; an HQ officer's says none of it.
func TestEveryBuiltinKickoffTellsItToFileATask(t *testing.T) {
	builtins, hq := taskOfficers(t)
	for _, o := range builtins {
		got := officers.KickoffText(o, 1)
		if o.OnHost() {
			// A host officer's compact kickoff (hostKickoff) leaves the caps,
			// the own-task tools, task.done and the hand-off targets to the
			// tools' descriptions (internal/api
			// TestAHostOfficersToolDescriptionsCarryWhatItsKickoffDropped);
			// what no description says stays here.
			for _, want := range []string{
				", officer_task_create, officer_task_handoff. They act for officer " + o.ID,
				"file it with officer_task_create instead of escalating that you cannot, then finish the item as your charter says (it may wait on the task); never file again one your owner dismissed.",
				"officer_task_handoff sends a task you filed to the chief or a target; a person still approves it, so never say the work has started.",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("%s (host): the kickoff lacks %q", o.ID, want)
				}
			}
			continue
		}
		for _, want := range []string{
			", officer_task_create, officer_task_handoff. They act for officer " + o.ID,
			"do not escalate that you cannot do it: file a task on your owner's board with officer_task_create{item_id, title, body}",
			"you may file at most 5 tasks a day and have at most 10 open",
			"list, read and comment on with tasks_list, task_get, task_comment; you cannot mark one complete",
			"If your owner dismisses one, they do not want it done: never file it again (task_get still reads it).",
			"muster queues you a task.done item carrying the task's id, how it finished and its files",
			"hand it to your owner's chief with officer_task_handoff{task_id, why} (why: one line). The chief decides what happens to it; a person must approve any agent it starts",
			"When you know where the work must run, add target — host/<host>/claude with repo (owner/name) for one of your owner's hosts, or pod/claude-code — and muster puts the approval card to your owner directly, with no chief turn; a target your owner does not have now is refused, never replaced.",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s (tier %q, %s): the kickoff lacks %q", o.ID, o.Tier, o.RuntimeKind(), want)
			}
		}
	}
	if got := officers.KickoffText(hq, 1); strings.Contains(got, "officer_task_create") || strings.Contains(got, "task.done") {
		t.Errorf("the HQ officer's kickoff names the officer task tools")
	}
}

// TestTheTaskDoneKindHasPlainWords: the item a finished task queues reads as
// plain words on the officer's page, never as "A piece of work".
func TestTheTaskDoneKindHasPlainWords(t *testing.T) {
	if got := officers.ItemKindWords("task.done"); got != "A task it asked for is finished" {
		t.Fatalf("ItemKindWords(task.done) = %q", got)
	}
}

// TestAPostingOfficersKickoffNamesItsTasksFilesAsMedia: an officer whose type
// grants outbound drafts is told its own tasks' images and videos are media
// (task-<task_id>/<attachment id>) and that its owner still approves; one
// without the grant is not.
func TestAPostingOfficersKickoffNamesItsTasksFilesAsMedia(t *testing.T) {
	builtins, _ := taskOfficers(t)
	want := "The images and videos attached to a task you filed are media you may post: name one in officer_post_draft's media as " +
		"task-<task_id>/<attachment id> (the task.done item lists each file's id). Only your own tasks' files; your owner still approves every draft."
	for _, o := range builtins {
		if got := officers.KickoffTextWith(o, 1, officers.KickoffGrants{OutboundDrafts: true}); !strings.Contains(got, want) {
			t.Errorf("%s (tier %q, %s) granted outbound drafts: the kickoff lacks the media line", o.ID, o.Tier, o.RuntimeKind())
		}
		if got := officers.KickoffTextWith(o, 1, officers.KickoffGrants{}); strings.Contains(got, "task-<task_id>/<attachment id>") {
			t.Errorf("%s without the grant is told about task media", o.ID)
		}
	}
}
