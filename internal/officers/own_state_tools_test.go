package officers_test

import (
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
)

// TestTheOwnStateToolsAreABuiltinPodOfficersOnly: the two rules that route
// the own-state tools through officers.IsOwnStateTool. ToolOffered gives each
// to a builtin pod officer, and to neither an HQ officer nor a host officer;
// ToolCapability classifies each as muster's own (no backend capability).
// The names are literal, so a tool dropped from the set is refused here.
func TestTheOwnStateToolsAreABuiltinPodOfficersOnly(t *testing.T) {
	pod := officers.Officer{ID: "marketing:example", Backend: officers.BackendBuiltin}
	host := pod
	host.Runtime, host.Host, host.Repo = officers.RuntimeHost, "host-alpha", "example-org/example-site"
	hq := officers.Officer{ID: "marketing:example", Backend: officers.BackendHQ}
	for _, tool := range []string{"officer_my_state", "officer_confirm_card", "officer_refusal_refile", "officer_refusal_drop"} {
		if !officers.ToolOffered(pod, tool) {
			t.Errorf("a builtin pod officer is not offered %s", tool)
		}
		if officers.ToolOffered(hq, tool) {
			t.Errorf("an HQ officer is offered %s", tool)
		}
		if officers.ToolOffered(host, tool) {
			t.Errorf("a host officer is offered %s", tool)
		}
		if c, known := officers.ToolCapability(tool); !known || c != "" {
			t.Errorf("ToolCapability(%s) = %q, %v; want muster's own (\"\", true)", tool, c, known)
		}
	}
	// Control: a near-miss name is neither offered nor classified.
	if officers.ToolOffered(pod, "officer_my_states") {
		t.Error("control: a builtin pod officer is offered officer_my_states")
	}
	if _, known := officers.ToolCapability("officer_my_states"); known {
		t.Error("control: officer_my_states is classified")
	}
}
