package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
)

// TestABuiltinHostOfficersFirstMessageFitsAHostSpawn: the first message of a
// builtin host officer with everything its kickoff can list — a repository,
// a connector, outbound drafts and contacts granted — fits a host spawn
// (mirror.MaxSpawnPrompt), with room to spare for a longer id or host name.
// A kickoff that outgrows it is refused at every start ("its first message is
// N bytes, over a host spawn's 8192"): the officer never runs.
func TestABuiltinHostOfficersFirstMessageFitsAHostSpawn(t *testing.T) {
	list, err := officers.Parse(`[{"id":"marketing:example","backend":"builtin","runtime":"host","host":"host-alpha","repo":"example-org/example-repo","connectors":["pg-example"]}]`,
		func(string) string { return "" }, "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	prompt := officerSpawnPrompt(officers.KickoffTextWith(list[0], 1, officers.KickoffGrants{OutboundDrafts: true, Contacts: true}))
	const room = 512
	if n := len(prompt); n > mirror.MaxSpawnPrompt-room {
		t.Fatalf("the first message is %d bytes; a host spawn takes %d, and this leaves less than %d to spare", n, mirror.MaxSpawnPrompt, room)
	}
}

// TestAHostOfficersToolDescriptionsCarryWhatItsKickoffDropped is the SEAM
// between a host officer's compact kickoff (officers.hostKickoff) and its
// tools: the kickoff no longer spells out the claim rules, the ask contract,
// the lease an ask ends, the task caps and follow-ups or the hand-off
// targets, because each of these tool descriptions does — the ones a host
// instance is served (hostOfficerToolDefs). A description that drops one of
// these lines leaves the officer told it nowhere, and fails here.
func TestAHostOfficersToolDescriptionsCarryWhatItsKickoffDropped(t *testing.T) {
	desc := map[string]string{}
	for _, d := range hostOfficerToolDefs() {
		desc[d.Name] = d.Description
	}
	for tool, wants := range map[string][]string{
		"officer_claim": {"item null when nothing is claimable", "Give an item_id only when your charter says to claim a particular item",
			"A conflict answer (refused, status 409) means ANOTHER instance holds it: pick another item"},
		"officer_complete": {"escalate with the ask contract's fields and refs", "do not escalate about one already sent",
			"A decision goes through officer_ask_person or an escalation, never attention_ask"},
		"officer_ask_person": {"Asking ENDS your lease on the item", "do not heartbeat, complete or release it",
			"say the default was applied because they did not answer"},
		"officer_task_create": {"Use it INSTEAD of escalating that you cannot do something", "tasks_list, task_get, task_comment",
			"only your owner marks one complete", "muster queues you a task.done item", "At most 5 a day and 10 open"},
		"officer_task_handoff": {"host/<host>/claude", "pod/claude-code", "do not say the work has started", "at most 3 a day"},
		"officer_brief":        {"Call it first when you wake, instead of looking for an earlier conversation"},
	} {
		d, ok := desc[tool]
		if !ok {
			t.Errorf("a host officer is not served %s", tool)
			continue
		}
		for _, w := range wants {
			if !strings.Contains(d, w) {
				t.Errorf("%s's description no longer says %q (its host kickoff relies on it)", tool, w)
			}
		}
	}
}
