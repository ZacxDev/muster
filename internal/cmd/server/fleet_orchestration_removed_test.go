package server

import (
	"strings"
	"testing"
)

// TestTheRemovedFleetOrchestrationVariableIsIgnored: fleet proposals were
// removed, and MUSTER_FLEET_ORCHESTRATION with them. Like any unknown MUSTER_*
// name it is no longer read, so a deployment that still sets it boots — with
// the value that used to turn proposals on, without the fleet digest or
// session state it used to need, and with a value the old parser refused.
// None of them changes the configuration (the digest and session state stay
// as the rest of the environment sets them).
func TestTheRemovedFleetOrchestrationVariableIsIgnored(t *testing.T) {
	const retired = "MUSTER_FLEET_ORCHESTRATION"
	load := func(kv map[string]string) (config, error) {
		env := map[string]string{envDatabase: "postgres://x/y", envUIPassword: strings.Repeat("q", 40)}
		for k, v := range kv {
			env[k] = v
		}
		return loadConfig(func(k string) string { return env[k] })
	}
	for _, v := range []string{"propose", "auto", "off", ""} {
		cfg, err := load(map[string]string{retired: v})
		if err != nil {
			t.Fatalf("%s=%q refused the boot: %v; want it ignored", retired, v, err)
		}
		if cfg.FleetDigest || cfg.SessionState {
			t.Errorf("%s=%q turned on the digest (%v) or session state (%v); want neither", retired, v, cfg.FleetDigest, cfg.SessionState)
		}
	}
	// Beside the digest and session state, it still changes nothing they set.
	cfg, err := load(map[string]string{retired: "propose", envFleetDigest: "1", envSessionState: "1"})
	if err != nil || !cfg.FleetDigest || !cfg.SessionState {
		t.Fatalf("with the digest and session state on: digest %v, session state %v, err %v; want both on, no error", cfg.FleetDigest, cfg.SessionState, err)
	}
}
