package api

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
)

// THE TOOL-SET SEAM LEDGERS. Two sets of tools are each routed by one
// predicate: the own-state tools (officers.OwnStateTools, tested by
// officers.IsOwnStateTool — ToolOffered, ToolCapability and
// dispatchOfficerTool ask it) and the chief's officer tools
// (chiefOfficerTools, tested by isChiefOfficerTool — dispatchAgentTool asks
// it). The tools OFFERED come from separate definition functions
// (ownStateToolDefs, chiefOfficerToolDefs). Each ledger pins the RELATIONSHIP
// to literal names: the definitions offered, the set, and what the predicate
// accepts across every tool muster serves are one and the same set, so a tool
// added to one side alone — offered but not accepted by the predicate, or
// accepted but never offered — fails here. It does not reach the handlers
// behind the predicate (officerOwnStateTool's and dispatchChiefOfficerTool's
// switches): a tool in all three sets with no handler case is green here and
// answers "unknown tool" at runtime.

// defNames is the sorted names of defs.
func defNames(defs []agents.ToolDef) []string {
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Name)
	}
	sort.Strings(out)
	return out
}

// checkToolSet pins one tool set: defs offered, the set itself and the
// predicate over universe (plus the literal names) all equal want.
func checkToolSet(t *testing.T, label string, want, set, offered, universe []string, is func(string) bool) {
	t.Helper()
	sorted := func(s []string) []string { s = slices.Clone(s); sort.Strings(s); return s }
	if got := sorted(offered); !slices.Equal(got, want) {
		t.Errorf("%s: the tool definitions offered are %v, want exactly %v", label, got, want)
	}
	if got := sorted(set); !slices.Equal(got, want) {
		t.Errorf("%s: the set is %v, want exactly %v", label, got, want)
	}
	var accepted []string
	for _, n := range slices.Compact(sorted(append(slices.Clone(universe), want...))) {
		if is(n) {
			accepted = append(accepted, n)
		}
	}
	if !slices.Equal(accepted, want) {
		t.Errorf("%s: the predicate accepts %v, want exactly %v", label, accepted, want)
	}
}

// TestTheOwnStateToolSetIsOneSet: the own-state tools offered
// (ownStateToolDefs), officers.OwnStateTools and what officers.IsOwnStateTool
// accepts among every served tool are exactly the four own-state tools.
func TestTheOwnStateToolSetIsOneSet(t *testing.T) {
	want := []string{"officer_confirm_card", "officer_my_state", "officer_refusal_drop", "officer_refusal_refile"}
	universe, errs := servedToolNames(t)
	for _, e := range errs {
		t.Errorf("tool-definition ledger: %s", e)
	}
	// Positive control: the universe holds near misses the predicate must
	// refuse, so "accepts exactly want" can move (want itself is added by
	// checkToolSet, so a definition dropped is reported by ITS assertion).
	for _, must := range []string{"officer_brief", "officer_page_publish", "agent_destroy"} {
		if !slices.Contains(universe, must) {
			t.Fatalf("instrument check FAILED: the served set lacks %s (%d names)", must, len(universe))
		}
	}
	checkToolSet(t, "own-state tools", want, officers.OwnStateTools, defNames(ownStateToolDefs()), universe, officers.IsOwnStateTool)
}

// TestTheChiefOfficerToolSetIsOneSet: the chief's officer tools offered
// (chiefOfficerToolDefs), chiefOfficerTools and what isChiefOfficerTool
// accepts among every served tool are exactly the six chief officer tools.
func TestTheChiefOfficerToolSetIsOneSet(t *testing.T) {
	want := []string{"chief_officer_confirm_card", "chief_officer_control", "chief_officer_message", "chief_officer_read",
		"chief_officer_schedule", "chief_officers_list"}
	universe, errs := servedToolNames(t)
	for _, e := range errs {
		t.Errorf("tool-definition ledger: %s", e)
	}
	for _, must := range []string{"officer_confirm_card", "officer_brief", "agent_destroy"} {
		if !slices.Contains(universe, must) {
			t.Fatalf("instrument check FAILED: the served set lacks %s (%d names)", must, len(universe))
		}
	}
	checkToolSet(t, "chief officer tools", want, chiefOfficerTools, defNames(chiefOfficerToolDefs()), universe, isChiefOfficerTool)
}

// TestTheOperatorChatHeaderNamesEveryOwnStateTool: the first turn of an
// owner's chat with an officer — words the model reads — names its brief and
// exactly the own-state tools, so a fifth own-state tool cannot be offered in
// the chat without the header telling the officer about it — and
// officer_propose_instructions, since a chat is where its owner corrects it
// (internal/officers operatorChatInstructionsNote).
func TestTheOperatorChatHeaderNamesEveryOwnStateTool(t *testing.T) {
	h := officers.OperatorChatHeader(officers.Officer{ID: "scout:main", Backend: officers.BackendBuiltin})
	var named []string
	for _, n := range regexp.MustCompile(`\bofficer_[a-z_]+\b`).FindAllString(h, -1) {
		if !slices.Contains(named, n) {
			named = append(named, n)
		}
	}
	sort.Strings(named)
	want := []string{"officer_brief", "officer_confirm_card", "officer_my_state", "officer_propose_instructions", "officer_refusal_drop", "officer_refusal_refile"}
	if !slices.Equal(named, want) {
		t.Errorf("the operator chat header names %v, want exactly %v", named, want)
	}
	for _, n := range officers.OwnStateTools {
		if !strings.Contains(h, n) {
			t.Errorf("the operator chat header does not name own-state tool %s", n)
		}
	}
}
