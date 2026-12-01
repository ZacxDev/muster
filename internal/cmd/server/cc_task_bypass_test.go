package server

import (
	"log"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/api"
)

// TestTheTaskBypassSettingIsReadStrictlyAndReachesTheSpecConfig: every accepted
// spelling of MUSTER_AGENT_CC_BYPASS_TASKS reads as its value, unset is off, a
// value that is not a boolean is refused at boot naming the variable (from an
// otherwise valid claude-code config), and the spec config carries the value.
func TestTheTaskBypassSettingIsReadStrictlyAndReachesTheSpecConfig(t *testing.T) {
	for v, want := range map[string]bool{"1": true, " TRUE ": true, "yes": true, "On": true,
		"": false, "0": false, "false": false, "no": false, "OFF": false} {
		cfg, err := loadConfig(func(k string) string { return map[string]string{envAgentCCBypassTasks: v}[k] })
		if err != nil {
			t.Fatal(err)
		}
		if cfg.AgentCCBypassTasks != want || cfg.AgentCCBypassTasksErr != nil {
			t.Errorf("%q: read %v (err %v), want %v", v, cfg.AgentCCBypassTasks, cfg.AgentCCBypassTasksErr, want)
		}
	}
	bad, err := loadConfig(func(k string) string { return map[string]string{envAgentCCBypassTasks: "enabled"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	cc := ccTestConfig()
	cc.AgentCCBypassTasks, cc.AgentCCBypassTasksErr = bad.AgentCCBypassTasks, bad.AgentCCBypassTasksErr
	if err := cc.validate(); err == nil || !strings.Contains(err.Error(), `invalid MUSTER_AGENT_CC_BYPASS_TASKS "enabled"`) {
		t.Fatalf("a non-boolean value: err = %v, want a boot refusal naming it", err)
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
	render := func(on bool) string {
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
		return lineNaming(renderBanner(t, cc, api.Extensions{Provisioner: prov}), envAgentKinds)
	}
	on, off := render(true), render(false)
	if !strings.Contains(on, "Task agent bypass: ON (MUSTER_AGENT_CC_BYPASS_TASKS=1) — every unpooled, non-chief, "+
		"non-officer agent runs every tool with no permission prompt and keeps public egress, GitHub grant or not; an "+
		"injected command could send its Claude token, MUSTER_HOOK_TOKEN or a connector token to any public host.") {
		t.Fatalf("task bypass on: %q", on)
	}
	if !strings.Contains(off, "Task agent bypass: OFF (MUSTER_AGENT_CC_BYPASS_TASKS unset): task agents keep permission "+
		"prompts; leaving the bypass means destroying and recreating the agent.") {
		t.Fatalf("task bypass off: %q", off)
	}
	if strings.Contains(off, "Task agent bypass: ON") || strings.Contains(on, "Task agent bypass: OFF") {
		t.Fatalf("the two states are not distinct:\non:  %q\noff: %q", on, off)
	}
}
