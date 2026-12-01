package server

import (
	"log"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/api"
)

// TestTheTaskBypassSettingIsReadFailClosedAndReachesTheSpecConfig: only an
// explicit affirmative spelling of MUSTER_AGENT_CC_BYPASS_TASKS turns it on;
// unset, a negative or a misspelling is off (envFlag, fail-closed), and the
// spec config carries the value.
func TestTheTaskBypassSettingIsReadFailClosedAndReachesTheSpecConfig(t *testing.T) {
	for v, want := range map[string]bool{"1": true, " TRUE ": true, "yes": true, "On": true,
		"": false, "0": false, "false": false, "OFF": false, "enabled": false} {
		cfg, err := loadConfig(func(k string) string { return map[string]string{envAgentCCBypassTasks: v}[k] })
		if err != nil {
			t.Fatal(err)
		}
		if cfg.AgentCCBypassTasks != want {
			t.Errorf("%q: read %v, want %v", v, cfg.AgentCCBypassTasks, want)
		}
	}
	for _, on := range []bool{false, true} {
		c := ccTestConfig()
		c.AgentCCBypassTasks = on
		if err := c.validate(); err != nil {
			t.Fatalf("control: claude-code config with the task bypass %v is refused: %v", on, err)
		}
		if got := claudeCodeSpecConfig(c).BypassTasks; got != on {
			t.Fatalf("spec config BypassTasks = %v, want %v", got, on)
		}
	}
}

// The setting on without the claude-code kind is an armed switch that does
// nothing, refused by its own words; off without the kind boots.
func TestTheTaskBypassIsRefusedWithoutTheKind(t *testing.T) {
	c := ccTestConfig()
	c.AgentKinds, c.AgentCCImage, c.AgentCCAccountNames = nil, "", nil
	if err := c.validate(); err != nil {
		t.Fatalf("control: no kind, setting off: %v", err)
	}
	c.AgentCCBypassTasks = true
	if err := c.validate(); err == nil ||
		!strings.Contains(err.Error(), "MUSTER_AGENT_CC_BYPASS_TASKS is on but MUSTER_AGENT_KINDS does not include claude-code") {
		t.Fatalf("err = %v, want the armed-switch refusal", err)
	}
}

// The claude-code arm of the `agent kinds:` line says which state the task
// bypass is in, both ways, and the two lines differ.
func TestTheKindsBannerLineAnnouncesTheTaskBypassBothWays(t *testing.T) {
	renderAs := func(on, compose bool) string {
		logger := log.New(&strings.Builder{}, "", 0)
		cc := ccTestConfig()
		cc.AgentCCBypassTasks = on
		pool, err := buildClaudePool(cc, envPlane(t, cc), memMarks{})
		if err != nil {
			t.Fatal(err)
		}
		prov, _, err := buildAgentPlaneWith(cc, stubStore{}, pool, nil, logger)
		if err != nil {
			t.Fatal(err)
		}
		if compose {
			// Only the banner's view: the line reads the runtime from the config.
			cc.ChiefRuntime = chiefRuntimeCompose
		}
		return lineNaming(renderBanner(t, cc, api.Extensions{Provisioner: prov}), envAgentKinds)
	}
	render := func(on bool) string { return renderAs(on, false) }
	on, off := render(true), render(false)
	inert := renderAs(true, true)
	if !strings.Contains(inert, "Task agent bypass: INERT — MUSTER_AGENT_CC_BYPASS_TASKS=1 has no effect in the Compose container") ||
		strings.Contains(inert, "Task agent bypass: ON") {
		t.Fatalf("task bypass on, Compose: %q", inert)
	}
	if !strings.Contains(on, "Task agent bypass: ON (MUSTER_AGENT_CC_BYPASS_TASKS=1) — every unpooled, non-chief, "+
		"non-officer agent runs every tool with no permission prompt and keeps public egress, GitHub grant or not; an "+
		"injected command could send its Claude token, MUSTER_HOOK_TOKEN or a connector token to any public host.") ||
		!strings.Contains(on, "leaving the bypass means destroying and recreating the agent.") {
		t.Fatalf("task bypass on: %q", on)
	}
	if !strings.Contains(off, "Task agent bypass: OFF (MUSTER_AGENT_CC_BYPASS_TASKS unset): task agents keep permission "+
		"prompts.") {
		t.Fatalf("task bypass off: %q", off)
	}
	if strings.Contains(off, "Task agent bypass: ON") || strings.Contains(on, "Task agent bypass: OFF") {
		t.Fatalf("the two states are not distinct:\non:  %q\noff: %q", on, off)
	}
}
