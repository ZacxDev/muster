package server

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/codexspend"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/router"
)

func TestTheCodexContainersSwitchAndItsRefusals(t *testing.T) {
	const key = "sk-proj-" + "FAKEfakeFAKEfake5555"
	for _, c := range []struct {
		name string
		env  map[string]string
		want codexContainersConfig
		err  string
	}{
		{"nothing set", nil, codexContainersConfig{}, ""},
		{"0 is off", map[string]string{envCodexContainers: "0"}, codexContainersConfig{}, ""},
		{"on", map[string]string{envCodexContainers: "1", envCodexOpenAIKey: " " + key + " "},
			codexContainersConfig{On: true, Key: key, Limits: codexspend.Limits{DailyUSD: 20}}, ""},
		{"on, with limits", map[string]string{envCodexContainers: "1", envCodexOpenAIKey: key, envCodexDailyUSD: "7.5", envCodexChatUSD: "2"},
			codexContainersConfig{On: true, Key: key, Limits: codexspend.Limits{DailyUSD: 7.5, SessionUSD: 2}}, ""},
		{"on without a key", map[string]string{envCodexContainers: "1"}, codexContainersConfig{}, envCodexOpenAIKey + " is unset"},
		{"a key and no switch", map[string]string{envCodexOpenAIKey: key}, codexContainersConfig{}, "nothing reads it"},
		{"a limit and no switch", map[string]string{envCodexDailyUSD: "5"}, codexContainersConfig{}, "nothing reads it"},
		{"a switch that is neither", map[string]string{envCodexContainers: "yes", envCodexOpenAIKey: key}, codexContainersConfig{}, "invalid " + envCodexContainers},
		{"no limit is not a limit", map[string]string{envCodexContainers: "1", envCodexOpenAIKey: key, envCodexDailyUSD: "0"}, codexContainersConfig{}, "invalid " + envCodexDailyUSD},
		{"nor is a word", map[string]string{envCodexContainers: "1", envCodexOpenAIKey: key, envCodexChatUSD: "lots"}, codexContainersConfig{}, "invalid " + envCodexChatUSD},
	} {
		var got config
		err := got.applyCodexContainers(func(k string) string { return c.env[k] })
		if (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) || err == nil && got.CodexContainers != c.want {
			t.Errorf("%s: %+v, %v", c.name, got.CodexContainers, err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%s: the key is in the error: %v", c.name, err)
		}
	}
	if err := enableCodexContainers(nil, codexContainersConfig{On: true, Key: key}, false, nil); err == nil || !strings.Contains(err.Error(), "database") {
		t.Errorf("without a database: %v", err)
	}
}

func TestAnOfficerDeclaredInCodexNeedsItOn(t *testing.T) {
	list, err := officers.Parse(`[{"id":"marketing:example","backend":"builtin","agent_cli":"codex"}]`, func(string) string { return "" }, "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	if err := (config{Officers: list}).validateCodexOfficers(); err == nil || !strings.Contains(err.Error(), "marketing:example") || !strings.Contains(err.Error(), envCodexContainers+"=1") {
		t.Errorf("off: %v", err)
	}
	if err := (config{Officers: list, CodexContainers: codexContainersConfig{On: true}}).validateCodexOfficers(); err != nil {
		t.Errorf("on: %v", err)
	}
}

func TestTheCodexContainersFeatureSaysWhereItCannotRun(t *testing.T) {
	on := config{CodexContainers: codexContainersConfig{On: true}, AgentKinds: []string{"claude-code"}}
	for name, c := range map[string]struct {
		cfg    config
		ext    api.Extensions
		state  features.State
		reason string
	}{
		"off":                        {config{}, api.Extensions{}, features.Off, envCodexContainers + " is unset"},
		"on, and no container chief": {on, api.Extensions{}, features.Misconfigured, "nowhere to start Codex"},
		"on Kubernetes":              {on, api.Extensions{Provisioner: bannerProvisioner(t, config{AgentProvisioner: provisionerNoop})}, features.On, "billed by use"},
		"in the Compose container":   {config{CodexContainers: on.CodexContainers}, api.Extensions{ComposeChief: &api.ComposeChief{}}, features.On, "billed by use"},
	} {
		a := &app{cfg: c.cfg}
		if f := a.featureStatuses(c.ext, router.Port{})[features.CodexContainers]; f.State != c.state || !strings.Contains(f.Reason, c.reason) {
			t.Errorf("%s: %v %q", name, f.State, f.Reason)
		}
	}
}
