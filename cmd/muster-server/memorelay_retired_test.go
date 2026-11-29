package main

import (
	"bytes"
	"log"
	"slices"
	"strings"
	"testing"
)

// memoBase is a configuration that validates with nothing optional set: the
// shared base of the config tests (it predates the relay's move and kept its
// name).
func memoBase() config {
	return config{Database: "postgres://x/y", Standalone: true, AgentProvisioner: provisionerNone, AgentGateway: gatewayNone,
		HookToken: fixtureHookToken}
}

// TestTheRetiredMemoRelayVariablesWarnAndNeverRefuseBoot: the memo relay left
// muster-server (it is cmd/muster-memorelay, a plugin). A deployment that
// still sets MUSTER_MEMO_URL, MUSTER_MEMO_TOKEN or MUSTER_MEMO_SCOPE_MAP —
// even with a value the old relay refused (a token with no URL, a map that
// does not parse) — loads and validates, and the boot log says ONE warning
// naming exactly the variables set. With none set there is no warning.
func TestTheRetiredMemoRelayVariablesWarnAndNeverRefuseBoot(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want []string
	}{
		"none":            {map[string]string{}, nil},
		"a token, no URL": {map[string]string{"MUSTER_MEMO_TOKEN": "memo-credential-fixture"}, []string{"MUSTER_MEMO_TOKEN"}},
		"all three, a bad map": {map[string]string{"MUSTER_MEMO_URL": "http://memos.example.invalid:8125",
			"MUSTER_MEMO_TOKEN": "memo-credential-fixture", "MUSTER_MEMO_SCOPE_MAP": "Not A Map"},
			[]string{"MUSTER_MEMO_URL", "MUSTER_MEMO_TOKEN", "MUSTER_MEMO_SCOPE_MAP"}},
		"blank is unset": {map[string]string{"MUSTER_MEMO_URL": "  "}, nil},
	} {
		got := retiredMemoRelayVars(func(k string) string { return c.env[k] })
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: retired %v; want %v", name, got, c.want)
		}
		cfg := memoBase()
		cfg.RetiredMemoRelayVars = got
		if err := cfg.validate(); err != nil {
			t.Errorf("%s: validate refused the boot: %v", name, err)
		}
		var buf bytes.Buffer
		(&app{cfg: cfg, logger: log.New(&buf, "", 0)}).logRetiredMemoRelay()
		warned := strings.Count(buf.String(), "the cairn memo relay is no longer part of muster-server")
		if (len(c.want) > 0) != (warned == 1) || warned > 1 {
			t.Errorf("%s: %d warning(s); want %d", name, warned, map[bool]int{true: 1, false: 0}[len(c.want) > 0])
		}
		if len(c.want) > 0 && !strings.Contains(buf.String(), "WARNING — "+strings.Join(c.want, ", ")+" ") {
			t.Errorf("%s: the warning does not name %v:\n%s", name, c.want, buf.String())
		}
	}
}
