package officers_test

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
)

// TestProposeInstructionsIsOfferedInTheOwnersChatOnly (audit D1): an
// officer's proposed change to its own instructions is drafted where its
// owner corrects it — their chat — never by an instance working the queue,
// which reads outside content (items, posts, replies) that could steer it.
// So: no work kickoff (a builtin pod officer's or a host officer's) names the
// tool; a host officer, whose chat has no lane, is not offered it at all; a
// builtin pod officer is, but only as an owner-chat-only tool, which
// internal/api lists and runs for its owner's chat lane alone.
//
// 🔴 RED at 4cdcd8832: both kickoffs listed officer_propose_instructions and
// told the officer to use it, and a host officer was offered it.
func TestProposeInstructionsIsOfferedInTheOwnersChatOnly(t *testing.T) {
	pod := officers.Officer{ID: "marketing:example", Backend: officers.BackendBuiltin, MaxInstances: 1}
	host := pod
	host.Runtime, host.Host = officers.RuntimeHost, "host-alpha"
	hq := officers.Officer{ID: "marketing:example", Backend: officers.BackendHQ, MaxInstances: 1}
	for name, o := range map[string]officers.Officer{"builtin pod": pod, "builtin host": host, "hq": hq} {
		k := officers.KickoffTextWith(o, 1, officers.KickoffGrants{OutboundDrafts: true, Contacts: true})
		if strings.Contains(k, "officer_propose_instructions") || strings.Contains(k, "Improving your own instructions") {
			t.Errorf("the %s officer's work kickoff offers officer_propose_instructions:\n%s", name, k)
		}
	}
	if officers.ToolOffered(host, "officer_propose_instructions") {
		t.Error("a host officer is offered officer_propose_instructions")
	}
	if officers.ToolOffered(hq, "officer_propose_instructions") {
		t.Error("an HQ officer is offered officer_propose_instructions")
	}
	if !officers.ToolOffered(pod, "officer_propose_instructions") || !officers.OperatorChatOnlyTool("officer_propose_instructions") {
		t.Error("a builtin pod officer is not offered officer_propose_instructions as an owner-chat-only tool")
	}
	// control: the queue tools are not owner-chat-only
	for _, tool := range []string{"officer_claim", "officer_task_create", "officer_confirm_card"} {
		if officers.OperatorChatOnlyTool(tool) {
			t.Errorf("control: %s is owner-chat-only", tool)
		}
	}
}
