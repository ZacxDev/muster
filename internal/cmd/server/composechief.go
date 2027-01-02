package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/credentials"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/provision/compose"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON THE DOCKER COMPOSE INSTALL (MUSTER_CHIEF_RUNTIME=compose)
//
// The Compose file runs a `chief` container (the claude-code-agent image,
// the chief-container add-on, deploy/addons/chief-container.yml) beside muster.
// muster configures it through a shared
// volume, using the compose driver (internal/provision/compose), and never
// starts a container itself: there is no Docker socket.
//
// 🔴 ONE VARIABLE TURNS IT ON, AND IT SETS THE AGENT PLANE ITSELF. The agent
// plane's own variables (MUSTER_AGENT_PROVISIONER, _GATEWAY, _KINDS,
// _CC_IMAGE, _CC_ACCOUNTS, …) describe a Kubernetes deployment that dispatches
// agents. On Compose they would be a puzzle with one right answer, so
// applyComposeChief fills them in and REFUSES any that the environment set:
// a Compose chief beside a hand-set provisioner is two claims about where
// agents run.
//
// What it sets:
//   - the provisioner is the compose driver, admitting exactly one instance:
//     the admin's chief (agents.ChiefName, user 1) — the container is one;
//   - the only agent kind is claude-code (the image the container runs);
//   - the chat wire is hooks-sha256 (agentgateway's), with a model sentinel
//     ccd never reads;
//   - the chief's Claude account is api.ComposeChiefAccount, holding
//     MUSTER_CHIEF_CLAUDE_TOKEN when that is set. Without it the chief runs on
//     its owner's OpenRouter key through muster's LLM proxy (the LLM route).
//
// What it refuses beside it, each by name: every agent-plane variable above,
// POD officers (they dispatch agents; host officers run beside it), the
// chief's dispatch owners (agent_dispatch
// has no target here), chief session runtimes (not part of this runtime yet),
// and tag auto-dispatch.
// ---------------------------------------------------------------------------

const (
	// chiefRuntimeCompose and chiefRuntimeHost are the values
	// MUSTER_CHIEF_RUNTIME takes: the chief in the Compose `chief` container,
	// or the chief on a machine each user chooses (api chief_host.go).
	chiefRuntimeCompose = compose.DriverName
	chiefRuntimeHost    = "host"
	// chiefRuntimeNone is the chief with no runtime of its own: it runs where
	// the agent provisioner puts it (a Kubernetes pod), or nowhere when there
	// is none. It is what an unset MUSTER_CHIEF_RUNTIME meant before three
	// components PR 5c, and what it still means beside an agent provisioner
	// (chiefRuntimeDefault).
	chiefRuntimeNone = "none"

	// provisionerCompose is agentProvisioner()'s answer on a Compose chief. It
	// is not a MUSTER_AGENT_PROVISIONER value (provisionerChoices does not list
	// it): only applyComposeChief sets it.
	provisionerCompose = compose.DriverName

	// defaultChiefSpecDir is where the Compose file mounts the shared volume
	// in muster's container.
	defaultChiefSpecDir = "/run/muster-spec"

	// composeChiefImage is the claude-code image reference recorded in the
	// chief's spec. The image that runs is the Compose file's (the driver
	// starts nothing), so this names where it comes from rather than a tag.
	composeChiefImage = "docker-compose-service:chief"

	// composeGatewayModel is the chat wire's model field. ccd ignores it; the
	// gateway requires one (agentgateway.Config.Model).
	composeGatewayModel = "claude-code"

	// composeSpecGroup and composeFilesGroup are the groups the compose driver
	// gives the chief's spec and its files (compose.Config.SpecGroup,
	// FilesGroup). They are the claude-code-agent image's own: 1001 is its
	// muster-keyholder group, the container supervisor's primary group in the
	// Compose file, and 1000 the agent's (images/claude-code-agent/Dockerfile).
	// The agent's session therefore cannot read spec.json, which holds its turn
	// bearer. muster holds both as supplementary groups (group_add).
	composeSpecGroup  = 1001
	composeFilesGroup = 1000

	// composeConnectPort is the connect door's port inside the Compose stack
	// (not published to the host), and composeMusterPort muster's own when
	// MUSTER_PORT is unset (the Compose file sets 8105).
	composeConnectPort = 8106
	composeMusterPort  = 8105
)

// chiefCompose reports whether this server runs the Compose chief.
func (c config) chiefCompose() bool { return c.ChiefRuntime == chiefRuntimeCompose }

// chiefOnHost reports whether this server offers the chief on a host.
func (c config) chiefOnHost() bool { return c.ChiefRuntime == chiefRuntimeHost }

// chiefRuntimeDefault is what an UNSET MUSTER_CHIEF_RUNTIME means (three
// components PR 5c, docs/design/three-components.md "As built: PR 5c"):
//
//   - with no agent provisioner (MUSTER_AGENT_PROVISIONER unset or none: the
//     Docker Compose install, a Helm install without agents), host — the chief
//     runs on a machine each user chooses. Before 5c such an install had no
//     chief at all (or, on Compose, only with MUSTER_CHIEF_RUNTIME=compose,
//     which an install that set it keeps), so nobody's chief moves;
//   - BESIDE an agent provisioner (Kubernetes, or the test noop), none — the
//     chief runs in a pod as before. Those installs have pod chiefs: making
//     host their default would, on the next update of every Kubernetes
//     install, including ones whose operator chose to change nothing, give
//     every owner the machine picker and the move of their pod chief to a
//     machine (chief_host_move.go), and open the host chief's door on every
//     connected machine, all without opting in. So they opt in with
//     MUSTER_CHIEF_RUNTIME=host, as before.
//
// 🔴 THE PROVISIONER DECIDES, NEVER THE DATABASE: the answer is the same at
// every boot of the same environment, so a restart never flips an install.
func (c config) chiefRuntimeDefault() string {
	if c.agentProvisioner() == provisionerNone {
		return chiefRuntimeHost
	}
	return chiefRuntimeNone
}

// applyComposeChief reads the Compose chief's variables into c and, when it is
// on, fills in the agent plane (see the header). It runs at the end of
// loadConfig, after every agent-plane variable was read, so it can refuse the
// ones that were set. An unset runtime resolves to chiefRuntimeDefault, and
// ChiefRuntimeDefaulted says so.
func (c *config) applyComposeChief(getenv func(string) string) error {
	c.ChiefRuntime = strings.ToLower(strings.TrimSpace(getenv(envChiefRuntime)))
	c.ChiefSpecDir = strings.TrimSpace(getenv(envChiefSpecDir))
	c.ChiefClaudeToken = strings.TrimSpace(getenv(envChiefClaudeToken))
	c.ChiefLLMModel = strings.TrimSpace(getenv(envChiefLLMModel))
	// The Compose container's own settings beside no runtime (or none) are
	// refused with the sentence they always had, whatever an unset runtime
	// resolves to: an upgraded install that set them reads the same refusal.
	composeOnly := func() error {
		if c.ChiefSpecDir != "" || c.ChiefClaudeToken != "" || (c.ChiefLLMModel != "" && !c.chiefLLMOptIn()) {
			return fmt.Errorf("%s, %s or %s is set but %s is not %s: they configure the chief's Compose "+
				"container and nothing else would read them (%s is also read with %s=%s). Set %s=%s, or unset them",
				envChiefSpecDir, envChiefClaudeToken, envChiefLLMModel, envChiefRuntime, chiefRuntimeCompose,
				envChiefLLMModel, envChiefLLM, chiefLLMOpenRouter, envChiefRuntime, chiefRuntimeCompose)
		}
		return nil
	}
	c.ChiefRuntimeDefaulted = c.ChiefRuntime == ""
	if c.ChiefRuntimeDefaulted {
		if err := composeOnly(); err != nil {
			return err
		}
		c.ChiefRuntime = c.chiefRuntimeDefault()
	}
	switch c.ChiefRuntime {
	case chiefRuntimeNone:
		if err := composeOnly(); err != nil {
			return err
		}
		if c.chiefLLMOptIn() && c.ChiefLLMModel == "" {
			c.ChiefLLMModel = api.DefaultChiefLLMModel
		}
		return nil
	case chiefRuntimeHost:
		// THE CHIEF ON A HOST (docs/design/three-components.md, PR 5a): each
		// user chooses one of their own machines under Account → Chief, and
		// muster starts the chief there as a tmux window. It touches no agent
		// plane, so nothing beside it is refused but the Compose container's
		// own settings, which nothing would read.
		if c.ChiefSpecDir != "" || c.ChiefClaudeToken != "" {
			return fmt.Errorf("%s or %s is set with %s=%s: they configure the chief's Compose container, and the chief "+
				"on a host uses that machine's own Claude Code login. Unset them, or set %s=%s",
				envChiefSpecDir, envChiefClaudeToken, envChiefRuntime, chiefRuntimeHost, envChiefRuntime, chiefRuntimeCompose)
		}
		if c.chiefLLMOptIn() && c.ChiefLLMModel == "" {
			c.ChiefLLMModel = api.DefaultChiefLLMModel
		}
		if !c.chiefLLMOptIn() && c.ChiefLLMModel != "" {
			return fmt.Errorf("%s is set with %s=%s: the chief on a host runs on that machine's own login, never "+
				"muster's LLM proxy. Unset it", envChiefLLMModel, envChiefRuntime, chiefRuntimeHost)
		}
		return nil
	case chiefRuntimeCompose:
	default:
		return fmt.Errorf("invalid %s %q: it takes %s (the chief in the docker compose install's `chief` container), "+
			"%s (the chief on a machine each user chooses) or %s (only where the agent provisioner runs it)",
			envChiefRuntime, c.ChiefRuntime, chiefRuntimeCompose, chiefRuntimeHost, chiefRuntimeNone)
	}
	if c.ChiefSpecDir == "" {
		c.ChiefSpecDir = defaultChiefSpecDir
	}
	if c.ChiefLLMModel == "" {
		c.ChiefLLMModel = api.DefaultChiefLLMModel
	}
	// The connect door and the URL the chief calls back on, on the Compose
	// stack's own network (the services are named muster and chief), unless
	// set: the Compose file forwards none of them.
	if c.ConnectPort == 0 {
		c.ConnectPort = composeConnectPort
	}
	if c.AgentConnectURL == "" {
		c.AgentConnectURL = fmt.Sprintf("http://muster:%d", c.ConnectPort)
	}
	if c.AgentAPIURL == "" {
		port := c.Port
		if port == 0 {
			port = composeMusterPort
		}
		c.AgentAPIURL = fmt.Sprintf("http://muster:%d", port)
	}
	if !filepath.IsAbs(c.ChiefSpecDir) {
		return fmt.Errorf("invalid %s %q: it must be an absolute path (the shared volume's mount point in "+
			"this container)", envChiefSpecDir, c.ChiefSpecDir)
	}
	var set []string
	for _, v := range []struct {
		env string
		on  bool
	}{
		{envAgentProvisioner, c.AgentProvisioner != "" && c.AgentProvisioner != provisionerNone},
		{envAgentGateway, c.AgentGateway != "" && c.AgentGateway != gatewayNone},
		{envAgentGatewayModel, c.AgentGatewayModel != ""},
		{envAgentKinds, len(c.AgentKinds) > 0},
		{envAgentImageRepo, c.AgentImageRepo != ""},
		{envAgentRuntimeConfig, c.AgentRuntimeConfig != "" || c.AgentRuntimeInstall != ""},
		{envAgentCCImage, c.AgentCCImage != ""},
		{envAgentCCAccounts, len(c.AgentCCAccountNames) > 0},
		{envAgentNSShared, c.AgentNamespaceShared},
		{envAgentNSClusterRole, c.AgentNamespaceClusterRole != ""},
		{envChiefDispatchOwners, len(c.ChiefDispatchOwners) > 0},
		// A team chief is Kubernetes only (team sharing decision 9).
		{envTeamsOnServerPool, len(c.TeamsOnServerPool) > 0},
		{envChiefSessionRuntimes, len(c.ChiefSessionRuntimes) > 0},
		{envTagAutoDispatch, c.TagAutoDispatch},
		// Plugin auto-start starts agents: dispatch, which this stack has not.
		{envPluginAutostart, c.PluginAutostart},
		// The hosted store's credential lands in the chief's spec as a 0600
		// secret file, which the compose driver refuses (it can only write a
		// file the agent's group reads): refused here, at boot, instead of at
		// the chief's first start.
		{envAgentCairnURL, c.AgentCairnURL != ""},
		{envAgentCairnToken, c.AgentCairnToken != ""},
	} {
		if v.on {
			set = append(set, v.env)
		}
	}
	// 🔴 OFFICERS ON HOSTS ARE NOT THE AGENT PLANE (officers redesign O-B,
	// B2). A "runtime": "host" officer's instances are windows on a mirrored
	// machine, started through its muster-mirror: nothing the compose driver
	// is asked to run. Only a POD officer dispatches agents, which this
	// install cannot — so only those are refused, by name. (An officer
	// declared in the database is resolved per roster load: a pod one there
	// is reported as not running, and "auto" picks a host.)
	var pods []string
	for _, o := range c.Officers {
		if !o.OnHost() {
			pods = append(pods, o.ID)
		}
	}
	if len(pods) > 0 {
		return fmt.Errorf("%s=%s runs the chief in its Compose container, and %s declares officers that run in pods (%s): "+
			"a pod officer's instances are agents muster dispatches on Kubernetes, which this install does not do. "+
			"Run them on a host instead (\"runtime\": \"host\" with \"host\": the mirror host's name; docs/officers-builtin.md), or remove them",
			envChiefRuntime, chiefRuntimeCompose, envOfficers, strings.Join(pods, ", "))
	}
	if len(set) > 0 {
		return fmt.Errorf("%s=%s runs the chief in its Compose container and sets the agent plane itself, "+
			"but %s %s also set: those describe agents muster dispatches (on Kubernetes), which this "+
			"install does not do. Unset %s", envChiefRuntime, chiefRuntimeCompose, strings.Join(set, ", "),
			map[bool]string{true: "is", false: "are"}[len(set) == 1], strings.Join(set, ", "))
	}
	// Task routing hands the chief a task's events to decide on, with
	// agent_dispatch, task_forward or task_route_attention — none of which the
	// Compose chief is offered (agentspec.ComposeChiefAllowedMCPTools) — and a
	// task event is no_reply, so nothing puts an undecided one in front of the
	// owner either. Refused rather than delivered to a chief that cannot act.
	if c.TaskRouting {
		return fmt.Errorf("%s=%s runs the chief in its Compose container, which cannot decide a task event (it is not "+
			"offered agent_dispatch, task_forward or task_route_attention), but %s is also set. Unset %s",
			envChiefRuntime, chiefRuntimeCompose, envTaskRouting, envTaskRouting)
	}
	c.AgentProvisioner = provisionerCompose
	c.AgentGateway = gatewayHooksSHA256
	c.AgentGatewayModel = composeGatewayModel
	c.AgentKinds = []string{agents.KindClaudeCode}
	c.AgentCCImage = composeChiefImage
	if c.ChiefClaudeToken != "" {
		c.AgentCCAccountNames = []string{api.ComposeChiefAccount}
		c.AgentCCTokens = map[string]string{api.ComposeChiefAccount: c.ChiefClaudeToken}
	}
	return nil
}

// validateComposeChief is validateProvisioner for a Compose chief: what the
// chief needs that the Compose file does not set by itself.
func (c config) validateComposeChief() error {
	var missing []string
	if c.Database == "" {
		missing = append(missing, envDatabase)
	}
	if len(c.ConnectorEncKey) == 0 {
		missing = append(missing, envConnectorEncKey)
	}
	if c.ConnectPort == 0 {
		missing = append(missing, envConnectPort)
	}
	if c.AgentConnectURL == "" {
		missing = append(missing, envAgentConnectURL)
	}
	if c.AgentAPIURL == "" {
		missing = append(missing, envAgentAPIURL)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s=%s but %s %s not set: the chief reaches muster's tools only over the MCP "+
			"server on the connect port (%s, %s), which needs the connector store (%s), and it calls "+
			"back on %s. The runtime defaults all but %s on the Compose stack's network when they are unset",
			envChiefRuntime, chiefRuntimeCompose, strings.Join(missing, ", "),
			map[bool]string{true: "is", false: "are"}[len(missing) == 1],
			envConnectPort, envAgentConnectURL, envConnectorEncKey, envAgentAPIURL, envConnectorEncKey)
	}
	return nil
}

// chiefAddonFile is the chief container's Compose add-on, as .env's
// COMPOSE_FILE names it beside the core file (three components PR 5c).
const chiefAddonFile = "addons/chief-container.yml"

// chiefAddonComposeFile is the .env line that turns the add-on on.
const chiefAddonComposeFile = "COMPOSE_FILE=docker-compose.yml:" + chiefAddonFile

// chiefFeatureNote is the Chief feature's Note: on by default (no line to
// set), and what the container takes instead.
const chiefFeatureNote = "on by default with no agent provisioner: each user chooses one of their machines under Account → Chief " +
	"(" + envChiefRuntime + "=" + chiefRuntimeNone + " turns it off). For the chief in a Compose container instead, add the " +
	"chief-container add-on (" + chiefAddonComposeFile + ", which sets " + envChiefRuntime + "=" + chiefRuntimeCompose + ") and " +
	envConnectorEncKey + " in .env, and give it a credential: " + envChiefClaudeToken + " (a Claude subscription token, " +
	"`claude setup-token`) or the OpenRouter key " + envAgentOpenRouterKey + ". On OpenRouter muster adds no budget: set a " +
	"credit limit on the key itself (" + api.OpenRouterKeySettingsURL + ")"

// composeChiefHint is what an unreachable chief container is reported with.
const composeChiefHint = "start it: add the chief-container add-on (" + chiefAddonComposeFile + " in .env, with " + chiefAddonFile +
	" from the release beside docker-compose.yml) and run `docker compose up -d --wait` (docs/features.md#chief)"

// composeAdmit is the compose driver's admission rule: the admin's chief, and
// nothing else. The Compose file runs one chief container.
func composeAdmit(r provision.Ref) error {
	if r.Name != agents.ChiefName {
		return fmt.Errorf("this install runs one chief container, for the admin's chief (%q); %q has none",
			agents.ChiefName, r.Name)
	}
	return nil
}

// composeChown replaces the compose driver's group change. nil (always, outside
// tests) is the driver's own os.Lchown; a test, which cannot give a file
// another user's group, records the calls instead.
var composeChown func(path string, gid int) error

// chiefLLMUpstream replaces the chief proxy's provider API base. "" (always,
// outside tests) is llmproxy.DefaultUpstream; a test points it at a stub
// provider so nothing reaches OpenRouter.
var chiefLLMUpstream string

// buildComposeDriver is buildDriver's compose arm.
func buildComposeDriver(cfg config, logger *log.Logger) (provision.Provisioner, error) {
	// 🔴 AN UPGRADE THAT DROPPED THE CONTAINER IS SAID AT BOOT, NOT AT THE
	// FIRST TURN (three components PR 5c). The chief's container and its spec
	// volume moved out of docker-compose.yml into the chief-container add-on:
	// an install that keeps MUSTER_CHIEF_RUNTIME=compose in .env but runs the
	// new core file alone has no volume here, and no container to read it.
	// Refused, naming the one line that brings both back, rather than left to
	// fail on the first spec write with the chief silently gone.
	if fi, err := os.Stat(cfg.ChiefSpecDir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%s=%s, but the chief's spec volume is not mounted at %s: the chief's container moved to the "+
			"chief-container add-on. Add %s to .env (with %s from the release beside docker-compose.yml), or unset %s "+
			"to run the chief on one of your machines instead (docs/chief.md)", envChiefRuntime, chiefRuntimeCompose,
			cfg.ChiefSpecDir, chiefAddonComposeFile, chiefAddonFile, envChiefRuntime)
	}
	d, err := compose.New(compose.Config{Root: cfg.ChiefSpecDir, Admit: composeAdmit, Hint: composeChiefHint,
		SpecGroup: composeSpecGroup, FilesGroup: composeFilesGroup, Chown: composeChown})
	if err != nil {
		return nil, err
	}
	// The port is agentspec.DefaultGatewayPort, the one the claude-code spec
	// always declares (ccd's), not cfg.agentGatewayPort(): MUSTER_AGENT_GATEWAY_PORT
	// moves the gateway kind's port and never this container's.
	logger.Printf("chief runtime: COMPOSE (%s=%s) — spec volume %s, container %s:%d, MCP door %s",
		envChiefRuntime, chiefRuntimeCompose, cfg.ChiefSpecDir, agents.ChiefName, agentspec.DefaultGatewayPort, cfg.AgentConnectURL)
	return d, nil
}

// composeSpec is api.ComposeChief.Spec: the generation (the compose driver's
// restart signal) and the replicas (0 stopped, 1 live) of the chief's
// spec.json under root.
func composeSpec(root string) func() (int64, int, error) {
	return func() (int64, int, error) {
		raw, err := os.ReadFile(filepath.Join(root, agents.ChiefName, "spec.json"))
		if err != nil {
			return 0, 0, err
		}
		var cs compose.ContainerSpec
		if err := json.Unmarshal(raw, &cs); err != nil {
			return 0, 0, err
		}
		return cs.Generation, cs.Replicas, nil
	}
}

// composeChiefCredential is THE rule for which credential the Compose chief
// runs on, handed to both of its readers (the api's Account page and refusal,
// and agentprovision's spec builder) so they cannot disagree:
//
//   - MUSTER_CHIEF_CLAUDE_TOKEN set: the Claude subscription (api.ComposeChiefAccount);
//   - otherwise the owner's OpenRouter key (the credential plane: the admin's
//     is MUSTER_AGENT_OPENROUTER_KEY) through muster's LLM proxy;
//   - neither: a refusal saying what to set.
func composeChiefCredential(cfg config, plane *credentials.Plane) func(ctx context.Context, owner int64) (api.ComposeChiefCred, error) {
	token := cfg.ChiefClaudeToken != ""
	return func(ctx context.Context, owner int64) (api.ComposeChiefCred, error) {
		if token {
			return api.ComposeChiefClaude, nil
		}
		key, err := plane.OpenRouterKey(ctx, owner)
		if err != nil && !credentials.IsNoCredential(err) {
			return "", err
		}
		if strings.TrimSpace(key) != "" {
			return api.ComposeChiefOpenRouter, nil
		}
		return "", fmt.Errorf("%w: %s", api.ErrComposeChiefNoCredential, api.ComposeChiefNeedsCredential)
	}
}

// composeChiefRoute is agentprovision.Config.ChiefLLMRoute (on Compose) over the same
// rule: the LLM route exactly when the chief runs on OpenRouter.
func composeChiefRoute(cred func(context.Context, int64) (api.ComposeChiefCred, error)) func(context.Context, int64) (bool, error) {
	return func(ctx context.Context, owner int64) (bool, error) {
		c, err := cred(ctx, owner)
		if err != nil {
			return false, err
		}
		return c == api.ComposeChiefOpenRouter, nil
	}
}
