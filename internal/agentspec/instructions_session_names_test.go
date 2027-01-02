package agentspec

import (
	"strings"
	"testing"
)

// TestTheSessionNamesSectionIsPinnedWhole pins both chiefs' session-name
// guidance WHOLE against independently typed literals (a keyword guard is
// walkable by rewording): muster owns names, session_rename renames, no name
// re-titles from the focus, "this session" is the subject: line's, never
// Claude Code's /rename, and the old and new names said back.
func TestTheSessionNamesSectionIsPinnedWhole(t *testing.T) {
	norm := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	const rest = " (when your tool list has it) with the session and the new name; with no name it re-titles the session " +
		"from its current focus. A message your owner sent from a session's view names that session on its `subject:` " +
		"line: \"this session\" is that one. Never suggest Claude Code's `/rename`: muster does not read it. Tell your " +
		"owner the old name and the new one. Renaming back to the old name sets it as a manual name, like any rename."
	for _, c := range []struct{ name, got, want string }{
		{"gateway", chiefSessionNamesSection, "## Session names — muster owns them " +
			"When your owner asks to rename a session, call `session_rename`" + rest},
		{"claude-code", chiefSessionNamesSectionClaudeCode, "## Session names — muster owns them " +
			"When your owner asks to rename a session, call `mcp__muster__session_rename`" + rest},
	} {
		if got := norm(c.got); got != c.want {
			t.Errorf("the %s chief's session names section has changed.\ngot:  %q\nwant: %q\nThis is a whole-string pin: "+
				"if the reword is intended, retype the literal here and read the diff.", c.name, got, c.want)
		}
	}
}

// TestTheSessionNamesSectionShipsToEveryChiefOfferedTheTool: the section is
// in the gateway chief's prose and the claude-code chief's, whatever else is
// on, and never in the Compose chief's (it is not offered session_rename).
func TestTheSessionNamesSectionShipsToEveryChiefOfferedTheTool(t *testing.T) {
	for _, cairn := range []bool{false, true} {
		for _, plugins := range []bool{false, true} {
			if !strings.Contains(ChiefInstructions(cairn, plugins), chiefSessionNamesSection) {
				t.Errorf("cairn=%v plugins=%v: the gateway chief lacks the session names section", cairn, plugins)
			}
		}
	}
	for _, plugins := range []bool{false, true} {
		for _, routing := range []bool{false, true} {
			if !strings.Contains(ChiefInstructionsClaudeCode(plugins, routing, "", nil), chiefSessionNamesSectionClaudeCode) {
				t.Errorf("plugins=%v routing=%v: the claude-code chief lacks the session names section", plugins, routing)
			}
			if strings.Contains(ChiefInstructionsCompose(plugins, routing), "session_rename") {
				t.Errorf("plugins=%v routing=%v: the Compose chief is told of session_rename, which it is not offered", plugins, routing)
			}
		}
	}
}
