package server

import (
	"io"
	"log"
	"testing"

	"github.com/ZacxDev/muster/internal/agentprovision"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/provision"
)

// TestTheOfficerRuntimeIsToldWhetherItsPodsReachPublicAddresses: the
// officer runtime's InstancesReachPublic comes from the provisioner's OWN
// spec config (the network an officer's pod is built with): false for a
// Kubernetes spec (egress-locked), true for the Compose container
// (unconfined), and false with no provisioner (fail closed). The two
// configurations differ only in ComposeContainer, so the answer is the
// spec's, not a constant.
func TestTheOfficerRuntimeIsToldWhetherItsPodsReachPublicAddresses(t *testing.T) {
	adapter := func(spec agentspec.Config) *agentprovision.Adapter {
		t.Helper()
		a, err := agentprovision.New(agentprovision.Config{Driver: provision.MustNewNoop(), Store: oneAgent{}, Spec: spec,
			Logger: log.New(io.Discard, "", 0)})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	k8s := agentspec.Config{ImageRepo: "ghcr.io/example-org/agent-runtime", APIBaseURL: "http://muster.example.test"}
	compose := k8s
	compose.ComposeContainer = true
	if officersConfig(config{}, adapter(k8s)).InstancesReachPublic {
		t.Error("a Kubernetes spec: the officer runtime is told its pods reach public addresses")
	}
	if !officersConfig(config{}, adapter(compose)).InstancesReachPublic {
		t.Error("the Compose container: the officer runtime is told its pods do not reach public addresses")
	}
	if officersConfig(config{}, nil).InstancesReachPublic {
		t.Error("no provisioner: not the fail-closed false")
	}
}
