package agentspec

import (
	"fmt"
	"github.com/ZacxDev/muster/internal/podagent"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/provision"
)

// The claude-code kind's profile: the Claude Code pod (cmd/ccd + the pinned CLI,
// images/claude-code-agent).
//
// Every value below is a property of THAT IMAGE, read from its Dockerfile,
// entrypoint and ccd's own config, not chosen here:
//
//   - port 18789, named provision.DefaultPortName: ccd's listen port
//     (agentspec.DefaultGatewayPort — ccd serves muster's /v1/responses wire on it);
//   - health "/" on that port, startup + liveness and NO readiness (the k8s
//     driver's fixed shape, see k8s/render.go): ccd's `GET /` gates only on its
//     tmux session and its CLI not crash-looping, NEVER on auth or a rate limit,
//     so a rate-limited account cannot get its pod restarted;
//   - uid/gid 1000: the image's `USER 1000:1000`;
//   - the volume at /data: CLAUDE_CONFIG_DIR=/data/claude and
//     CCD_WORKSPACE=/data/workspace are siblings under it, so the conversation
//     transcripts `claude --resume <id>` resumes survive a pod restart;
//   - resources: the scoping measurement (an idle TUI ~300Mi/128m; long-running
//     real sessions 460-562MiB RSS) — request 512Mi/250m, limit 3Gi, no CPU limit.
const (
	// EnvClaudeOAuthToken is the variable the Claude Code CLI reads its
	// subscription `setup-token` from.
	//
	// 🔴 IT IS PLACED IN EXACTLY ONE PLACE: the claude-code agent's own per-agent
	// Secret (Spec.Secrets, rendered by the k8s driver as the `<agent>-env`
	// Secret, consumed by envFrom). Never Env, never a File, never another kind's
	// spec. TestTheClaudeTokenNameAppearsOnlyInTheClaudeCodeKindsSecret is the seam
	// ledger that holds it there.
	EnvClaudeOAuthToken = "CLAUDE_CODE_OAUTH_TOKEN"

	// EnvLLMRoute and LLMRouteMuster put a pod on the LLM route
	// ([ClaudeCodeSession.LLMRoute]); the entrypoint refuses any other value.
	EnvLLMRoute    = "CCD_LLM_ROUTE"
	LLMRouteMuster = "muster"

	// ClaudeCodeDataPath is where the agent's persistent volume is mounted.
	ClaudeCodeDataPath = "/data"
	// ClaudeCodeWorkspacePath is the CLI's workspace (the image's CCD_WORKSPACE).
	ClaudeCodeWorkspacePath = "/data/workspace"
	// ClaudeCodeConfigPath is the CLI's config directory (the image's
	// CLAUDE_CONFIG_DIR): its settings, and under projects/ every session's
	// transcripts.
	ClaudeCodeConfigPath = "/data/claude"
	// ClaudeCodeUID is the image's numeric user and group.
	ClaudeCodeUID = 1000
	// DefaultClaudeCodeStorage is the volume size when the profile names none.
	DefaultClaudeCodeStorage = "10Gi"
	// LabelKind is the label a claude-code instance carries naming its kind.
	LabelKind = "muster.agent/kind"
)

// ClaudeCodeResources is the claude-code kind's compute budget.
var ClaudeCodeResources = provision.Resources{CPURequest: "250m", MemoryRequest: "512Mi", MemoryLimit: "3Gi"}

// ClaudeCodeSecurity is the claude-code kind's isolation.
//
// 🔴 NoServiceAccountToken IS TRUE: a shell-capable agent holding a subscription
// token does not also get a Kubernetes API credential. A privilege profile
// granted to such an agent binds RBAC to a ServiceAccount whose token is never
// mounted, so the grant has no effect on it — by design, until a deliberate
// opt-in exists (scoping proposal Q6).
var ClaudeCodeSecurity = provision.Security{
	RunAsUser:             ClaudeCodeUID,
	RunAsGroup:            ClaudeCodeUID,
	FSGroup:               ClaudeCodeUID,
	RunAsNonRoot:          true,
	Restricted:            true,
	NoServiceAccountToken: true,
}

// ClaudeCodeNetwork is the claude-code kind's network confinement: reachable
// only by muster, on ccd's port; able to reach only name resolution and TCP 443
// on public addresses (the Anthropic API and GitHub).
//
// 🔴 IT IS UNCONDITIONAL, LIKE ClaudeCodeSecurity, AND THAT IS WHAT MAKES THE
// KIND FAIL CLOSED. There is no knob that builds a claude-code spec without it:
// a driver that cannot confine an instance refuses the spec (provision.CheckSpec)
// instead of starting a shell-capable pod holding a subscription token with the
// cluster's API, its neighbours and the operator's LAN in reach.
//
// ⚠ WHAT IT DOES NOT BUY: this is "public internet on 443", not "Anthropic and
// GitHub". Nothing here names a host. A prompt-injected agent can still send
// what it holds to any public HTTPS endpoint. An egress-locked agent (an officer
// instance: [ClaudeCodeSession.EgressLocked], or a worker of an egress-locked
// pool: [PoolEgressLocked]) does NOT get the public rule, or the DNS rule, at
// all; see claudeCodeNetworkFor.
//
// ⚠ MUSTER ITSELF IS NOT REACHABLE FROM THE POD through this policy, although
// the spec still hands it MUSTER_API_URL: that address is in-cluster, so it is on
// the wrong side of this. The ONE deliberate allowance is the connector surface:
// see claudeCodeNetworkFor, which adds egress to muster's connect port (and no
// other) when the deployment offers the connector store.
func ClaudeCodeNetwork() provision.Network {
	return provision.Network{Isolate: true, PublicEgressTCPPorts: []int{ClaudeCodePublicEgressPort}}
}

// claudeCodeNetworkFor is ClaudeCodeNetwork plus, when the deployment offers the
// connector store ([Config.ConnectURL]), egress to muster's connector port — the
// one allowance that lets the pod reach muster, and only that surface of it.
//
// 🔴 FOR AN officer ([ClaudeCodeSession.EgressLocked]) THE PUBLIC RULE AND
// THE DNS RULE ARE BOTH GONE: the pod may reach muster's connect port, and
// NOTHING else — no name resolution, not even the Anthropic API. That is
// deliberate, and it is what makes the lock mean anything: a NetworkPolicy
// cannot name a host, and network plugins union allows, so a cluster-side FQDN
// allow (e.g. a Cilium toFQDNs policy for api.anthropic.com:443) narrows nothing
// while this policy still allows "any public address on 443" — and a
// cluster-side name-filtered DNS rule (Cilium rules.dns) narrows nothing while
// this policy still allows port 53 to the DNS pods. The operator ships both;
// without them a locked pod cannot resolve or reach the API at all (closed,
// loud: every turn fails) — unless the deployment admits them by address
// (the officer egress settings, below). See docs/officers.md "The instance's
// network".
//
// An egress-locked pool's worker ([PoolEgressLocked]) is locked the same way:
// muster writes no DNS and no public rule, and the operator's cluster policy,
// which selects the pod by [LabelEgress]=[EgressLocked], is the only allow
// (docs/jobs.md "A pool's egress lock").
//
// 🔴 THE OFFICER EGRESS SETTINGS ([Config.OfficerEgressCIDRs],
// [Config.OfficerEgressDNS]) REACH AN OFFICER AND NOTHING ELSE. They exist
// for a cluster without FQDN policies, where the lock above would leave an
// officer unable to reach the Anthropic API at all; they give an officer back
// exactly the named blocks and, when asked, DNS. A locked POOL worker does NOT
// get them, even when it is also an officer session: a deploy-key pool is
// locked to keep a private repository's mirror from leaving, and a
// deployment-wide officer setting must not widen that lock behind the
// operator's back — a pool's allow stays the operator's own cluster policy.
// Every other agent (task agents, the chief, unlocked workers) keeps the
// public rule and DNS and is unchanged.
func claudeCodeNetworkFor(cfg Config, officer, poolLocked bool) provision.Network {
	// The Compose container: not confined (Config.ComposeContainer).
	if cfg.ComposeContainer {
		return provision.Network{}
	}
	n := ClaudeCodeNetwork()
	if officer || poolLocked {
		n.PublicEgressTCPPorts = nil
		n.NoClusterDNS = true
	}
	if officer && !poolLocked {
		if len(cfg.OfficerEgressCIDRs) > 0 {
			n.EgressCIDRs = slices.Clone(cfg.OfficerEgressCIDRs)
		}
		if cfg.OfficerEgressDNS {
			n.NoClusterDNS = false
		}
	}
	if cfg.ClaudeCodeMCPOffered() {
		n.ControllerEgressTCPPorts = []int{cfg.ConnectPort}
	}
	return n
}

// OfficerReachesPublicAddresses reports whether an officer instance's pod may
// open a connection to an arbitrary public address — what it needs to fetch a
// link on muster's public URL (a file attached in its chat: docs/uploads.md).
//
// 🔴 ONE RULE: it is read off the network an officer's spec IS built with
// (claudeCodeNetworkFor, officer=true), never a second guess at it. True only
// where that network is not confined (the Compose container) or keeps a public
// egress port; an egress-locked officer's network keeps neither. The officer
// egress settings ([Config.OfficerEgressCIDRs], [Config.OfficerEgressDNS]) do
// not count: they admit the named blocks of the model's API, not muster's
// address.
func OfficerReachesPublicAddresses(cfg Config) bool {
	n := claudeCodeNetworkFor(cfg, true, false)
	return !n.Isolate || len(n.PublicEgressTCPPorts) > 0
}

// OfficerReachesConnectSurface reports whether an officer instance's pod
// reaches muster's connect surface AND is told where it is ([EnvConnectURL]):
// the path a file attached in its chat takes when the pod cannot open a
// public link (docs/uploads.md "An officer's chat") — the same port its MCP
// tools and GitHub reads already use.
//
// 🔴 ONE RULE, AS ABOVE: read off the network an officer's spec IS built with
// (claudeCodeNetworkFor, officer=true) and the env it is given
// (ClaudeCodeMCPOffered, which claudeCodeEnv reads), never a second guess. True
// only where the pod is told the address and its network either is not
// confined or allows that one controller port. Nothing here widens anything.
func OfficerReachesConnectSurface(cfg Config) bool {
	if !cfg.ClaudeCodeMCPOffered() {
		return false
	}
	// ⚠ A RELATIONSHIP GUARD, TRUE TODAY WHENEVER THE LINE ABOVE PASSES:
	// claudeCodeNetworkFor adds the connect port exactly when
	// ClaudeCodeMCPOffered, and the Compose container is unconfined. It is
	// kept, not dropped, so that a future change that stops admitting the
	// port to an officer turns this answer false (and the paperclip muted)
	// instead of offering a file the pod could no longer fetch.
	n := claudeCodeNetworkFor(cfg, true, false)
	return !n.Isolate || slices.Contains(n.ControllerEgressTCPPorts, cfg.ConnectPort)
}

// ComposeChiefAllowedMCPTools are the muster MCP tools the Compose chief runs
// without a prompt (operator decision): reading the fleet and the board, and
// routing work to a session — and asking its owner a question in its own chat
// (ask_owner: it only draws a card, operator decision). Every other prompt is
// denied in its container. Pinned by TestTheComposeChiefsAllowedToolsArePinned.
var ComposeChiefAllowedMCPTools = []string{
	"sessions_overview", "fleet_list", "fleet_find", "focus_search", "fleet_report",
	"tasks_list", "task_get", "attention_list", composeChiefRouteTool, "ask_owner",
}

// composeChiefRouteTool is the one ComposeChiefAllowedMCPTools entry muster
// serves only with session routing on (MUSTER_SESSION_ROUTING).
const composeChiefRouteTool = "route_to_session"

// ComposeChiefTools is what the Compose chief is told it can run
// ([ChiefInstructionsCompose]): ComposeChiefAllowedMCPTools, less
// route_to_session when session routing is off (muster does not serve it
// then). It is derived from the allow list, never a second list: the spec
// pre-allows ComposeChiefAllowedMCPTools, muster's MCP server offers the chief
// no tool outside it (internal/api toolsFor), and the prose names these.
func ComposeChiefTools(routing bool) []string {
	out := make([]string, 0, len(ComposeChiefAllowedMCPTools))
	for _, t := range ComposeChiefAllowedMCPTools {
		if t == composeChiefRouteTool && !routing {
			continue
		}
		out = append(out, t)
	}
	return out
}

// ComposeChiefAllowed reports whether name is one of the Compose chief's
// pre-allowed muster tools (ComposeChiefAllowedMCPTools).
func ComposeChiefAllowed(name string) bool {
	return slices.Contains(ComposeChiefAllowedMCPTools, name)
}

// claudeCodeResourcesFor is ClaudeCodeResources (with the configured
// ephemeral-storage request and limit, ClaudeCodeConfig.EphemeralStorage), or
// none for the Compose
// container (Config.ComposeContainer: its driver cannot enforce limits).
func claudeCodeResourcesFor(cfg Config) provision.Resources {
	if cfg.ComposeContainer {
		return provision.Resources{}
	}
	r := ClaudeCodeResources
	if cfg.ClaudeCode != nil && cfg.ClaudeCode.EphemeralStorage != "" {
		r.EphemeralStorageRequest = cfg.ClaudeCode.EphemeralStorage
		r.EphemeralStorageLimit = cfg.ClaudeCode.EphemeralStorage
	}
	return r
}

// EnvClaudeDisableNonessentialTraffic is the Claude Code CLI's switch for its
// non-inference traffic (auto-updater, telemetry, error reporting, feedback,
// release notes, feature flags — https://code.claude.com/docs/en/network-config
// and /en/data-usage). An egress-locked pod sets it to "1": those hosts are
// unreachable there by design, and the CLI is told not to try rather than having
// each attempt time out against the policy.
//
// ⚠ IT DOES NOT COVER EVERYTHING. Per the docs, the WebFetch domain-safety
// preflight (to api.anthropic.com, which a locked pod still reaches through the
// cluster's FQDN allow) and the claude.ai MCP connectors (mcp-proxy.anthropic.com,
// which it does not) are separate switches. Neither is needed for the pod to
// work: the first succeeds, the second fails closed.
const EnvClaudeDisableNonessentialTraffic = "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"

// EnvCCDMaxSessions is ccd's lane cap (cmd/ccd main.go, CCD_MAX_SESSIONS):
// how many session CLIs it runs beside the primary. Set from
// ClaudeCodeSession.MaxSessions only.
const EnvCCDMaxSessions = "CCD_MAX_SESSIONS"

// EnvClaudeAutoCompactWindow is the Claude Code CLI's own override of the
// window it auto-compacts a conversation against, in tokens; set to
// LLMRouteAutoCompactWindow on a pod on the LLM route only.
//
// 🔴 WHY, AND ONLY THERE. On the LLM route the CLI believes it is on a Claude
// model and compacts only near the window it believes that model has, while
// the provider behind muster's proxy counts tokens its own way and reserves
// room for the reply: the conversation can reach the provider's real limit
// first, and every turn after fails with its context-window error. This is the
// CLI-side backstop; the server-side fix is the chief's automatic primary
// rollover (internal/api chief_primary_rollover.go). A pod on a Claude account
// does not carry it: its spec is exactly what it was without it.
//
// READ FROM THE CLI'S OWN BUNDLE, the image's pinned 2.1.296 (its native
// binary, statically): the resolver of the auto-compact window reads this
// variable FIRST, before settings, as a token count — refused unless a
// positive number, raised to at least 100000 and capped at 1000000 — and the
// window it yields is min(the model's window, the value), source "env". Only
// a window of source "auto" defers to the API's own prompt-too-long instead of
// compacting at a threshold, so with it set the CLI compacts at the
// threshold whatever it believes about the model; that threshold is the window
// minus min(the model's max output, 20000) minus 13000. Read, not run: no pod
// has been measured with it.
const EnvClaudeAutoCompactWindow = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"

// LLMRouteAutoCompactWindow is EnvClaudeAutoCompactWindow's value on the LLM
// route: a 300000-token window, so the CLI compacts at about 267000 tokens —
// a quarter or so of a 1M window — well before a provider's limit.
const LLMRouteAutoCompactWindow = "300000"

// EnvClaudeDisableAutoMemory is the Claude Code CLI's switch for its
// auto-memory (ClaudeCodeSession.DisableAutoMemory). Read from the CLI's own
// bundle — 2.1.289, and statically the image's 2.1.296, where the function
// has the same shape: a truthy value turns auto-memory "off" BEFORE any
// setting is consulted, and the setting's own description is "When false,
// Claude will not read from or write to the auto-memory directory" (settings
// key autoMemoryEnabled). The variable is used rather than the setting
// because it is the pod's, set at provision time: a session can write its
// own settings.json, but not its CLI's environment. It reaches the CLI as
// every pod variable does (ccd's environment is the tmux server's, which the
// pane inherits). Read, not run: no officer pod has been measured with it.
const EnvClaudeDisableAutoMemory = "CLAUDE_CODE_DISABLE_AUTO_MEMORY"

// EnvClaudeDisableOrgMemory is the Claude Code CLI's separate switch for its
// org memory, set beside EnvClaudeDisableAutoMemory
// (ClaudeCodeSession.DisableAutoMemory). Its gate (2.1.289 and 2.1.296, read
// statically) checks this variable, a server-side feature flag and claude.ai
// authentication — and NOT the auto-memory variable — so an instance on a
// subscription token would otherwise keep that channel between items whenever
// the flag is on. Whether the flag is ever on for these accounts is not known.
const EnvClaudeDisableOrgMemory = "CLAUDE_CODE_DISABLE_ORG_MEMORY"

// ClaudeCodeMCPOffered reports whether a claude-code agent built from this
// Config can reach muster's MCP server — its ONLY route to muster's tools (the
// image carries no muster CLI). ccd registers that server exactly when the pod
// carries [EnvConnectURL] (cmd/ccd/seed.go seedMCP), which claudeCodeEnv sets
// from this same predicate, and the network policy's one controller allowance
// is decided by it too. A caller writing prose that names those tools reads it
// here rather than spelling `ConnectURL != ""` a second time.
func (c Config) ClaudeCodeMCPOffered() bool { return c.ConnectURL != "" }

// ClaudeCodeInstructionsPath is where a claude-code agent's [Options.Instructions]
// is placed: the Claude Code CLI's MANAGED-POLICY memory file on Linux.
//
// Documented at https://code.claude.com/docs/en/memory ("Choose where to put
// CLAUDE.md files": managed policy, "Linux and WSL: /etc/claude-code/CLAUDE.md";
// and "Managed policy CLAUDE.md files cannot be excluded"). It is loaded at every
// launch, first in load order, alongside — never instead of — any CLAUDE.md the
// session's working directory holds. MEASURED in the pinned CLI (2.1.296, the
// linux-x64 binary's bundled source): the "Managed" memory file is the managed
// directory joined with "CLAUDE.md", and that directory's non-macOS, non-Windows
// case returns "/etc/claude-code". Re-check it when CLAUDE_CODE_VERSION moves.
//
// 🔴 WHY THERE AND NOT THE WORKSPACE: /data/workspace is the agent's persistent
// volume and whatever it holds is the session's. A project CLAUDE.md placed there
// by a subPath mount would SHADOW a file of the same name the session wrote or a
// repository brought in, and would itself be edited by nobody. The managed path
// is outside every volume, so nothing the agent owns is touched, the file is
// read-only to it, and the driver re-renders it from the spec on every apply
// (the instance picks it up when its pod next starts — the same as the gateway
// kind's AGENTS.md).
//
// ⚠ NOT --append-system-prompt: the CLI is launched by ccd's supervisor with a
// fixed argv (`claude` / `claude --resume <id>`), so a flag would mean an image
// change, and the docs scope that flag to scripted use.
const ClaudeCodeInstructionsPath = "/etc/claude-code/CLAUDE.md"

// ClaudeCodePublicEgressPort is the one TCP port a claude-code agent may reach
// on public addresses: HTTPS.
const ClaudeCodePublicEgressPort = 443

// ClaudeCodeConfig enables the claude-code kind. A nil *ClaudeCodeConfig on
// [Config] means the kind is NOT enabled, and Build refuses a claude-code row.
type ClaudeCodeConfig struct {
	// Image is the FULL image reference, tag or digest included. Required.
	Image string
	// Accounts maps an account name to its setup-token. The agent row names its
	// account (agents.Agent.CCAccount); Build looks the token up here.
	Accounts map[string]string
	// StorageSize is the /data volume's size. Empty means [DefaultClaudeCodeStorage].
	StorageSize string
	// EphemeralStorage is the agent container's ephemeral-storage request AND
	// limit (its writable layer: the image's Nix store and every download into
	// it, caches, logs), a Kubernetes quantity. Empty sets none. Over it, the
	// kubelet evicts that one pod — its /data volume survives — instead of
	// the node reaching DiskPressure and evicting everything on it.
	EphemeralStorage string
	// BypassPools names the worker pools whose agents' JOB lanes run with
	// permissions bypassed (MUSTER_AGENT_CC_BYPASS_POOLS): see [JobBypassListed].
	// Empty is none, the default.
	BypassPools []string
	// BypassTasks gives every ordinary task agent the unlocked session bypass
	// (MUSTER_AGENT_CC_BYPASS_TASKS): see [TaskBypassEligible] and
	// [ClaudeCodeSession.TaskBypass]. False, the default, gives it to none.
	BypassTasks bool
	// PoolDeployKeys maps a worker pool's name to the read-only deploy key its
	// workers clone and fetch their PRIVATE repository with
	// (MUSTER_AGENT_CC_POOL_DEPLOY_KEYS): see [PoolDeployKeyFor]. A pool with no
	// entry — every pool, by default — clones and fetches anonymously.
	PoolDeployKeys map[string]PoolDeployKey
	// EgressLockedPools names the worker pools whose workers are egress-locked
	// (MUSTER_AGENT_CC_EGRESS_LOCKED_POOLS), on top of every deploy-key pool:
	// see [PoolEgressLocked]. A pool in neither keeps "any public address on
	// 443".
	EgressLockedPools []string
}

// The labels an egress-locked pool's worker carries, for the operator's
// cluster policy to select (agentspec only adds them to LOCKED workers, so
// every other agent's labels are unchanged):
const (
	// LabelPool names the worker's pool.
	LabelPool = "muster.agent/pool"
	// LabelEgress, with value EgressLocked, marks a worker whose
	// NetworkPolicy allows no DNS and no public egress: a cluster policy
	// selecting it is its only allow.
	LabelEgress = "muster.agent/egress"
	// EgressLocked is LabelEgress's one value.
	EgressLocked = "locked"
)

// PoolEgressLocked reports whether agent a's pool is egress-locked: ONLY a
// pooled agent (never a chief) whose pool has a deploy key ([PoolDeployKeyFor])
// or is listed in EgressLockedPools.
//
// 🔴 A DEPLOY-KEY POOL IS LOCKED WHETHER OR NOT IT IS LISTED: its workers hold
// a private repository's mirror, and the lock is what keeps a session from
// sending it to any public host. muster only REMOVES egress (no DNS, no public
// rule) and labels the pod; what the worker may reach is the operator's
// cluster policy. Without that policy a locked worker reaches nothing public
// (closed, loud). Written when the spec is applied (dispatch, Start, reapply).
func PoolEgressLocked(a agents.Agent, cfg Config) bool {
	cc := cfg.ClaudeCode
	if cc == nil || a.WorkerPool == "" || agents.IsChiefName(a.Name) {
		return false
	}
	_, keyed := cc.PoolDeployKeys[a.WorkerPool]
	return keyed || slices.Contains(cc.EgressLockedPools, a.WorkerPool)
}

// PoolDeployKey is one worker pool's private-repository access: the ONE
// repository its key may be used for, and the Secret holding the key.
type PoolDeployKey struct {
	// Repo is owner/name. A worker of the pool must work on it, and a job on
	// such a worker must name it; anything else is refused.
	Repo string
	// Secret names a Secret the operator makes in muster's own namespace (the
	// kubernetes driver copies it into each worker's namespace; muster never
	// changes the source), whose key
	// [DeployKeySecretKey] holds the PRIVATE half of a deploy key added to Repo
	// WITHOUT write access.
	Secret string
}

// The deploy key's place in the pod: in its KEY HOLDER alone
// (provision.KeyHolder) — a container named DeployKeyHolderName, under uid
// DeployKeyHolderUID — which mounts the Secret's one key at DeployKeyPath,
// GitHub's pinned host keys (podagent.GitHubKnownHosts) at KnownHostsPath, and
// keeps the repository's mirror at MirrorPath in MirrorDir, which the agent's
// container mounts READ-ONLY. ccd is told only the mirror's path
// (EnvCCDRepoMirror): no path to the key, and the key, are in no variable of
// the agent's container.
const (
	// DeployKeySecretKey is the key of the operator's Secret that holds the
	// private key: the key a `kubernetes.io/ssh-auth` Secret uses.
	DeployKeySecretKey = "ssh-privatekey"
	// DeployKeyPath is where that key is mounted, in the holder only.
	DeployKeyPath = "/etc/muster/deploy-key/ssh-privatekey"
	// KnownHostsPath is where GitHub's pinned host keys are placed, in the
	// holder only.
	KnownHostsPath = "/etc/muster/deploy-key/known_hosts"
	// DeployKeyHolderName is the holder's container.
	DeployKeyHolderName = "deploy-key"
	// DeployKeyHolderUID is the holder's uid and gid: not ClaudeCodeUID, which
	// the agent's session runs as.
	DeployKeyHolderUID = 1001
	// MirrorDir is the directory the holder shares (an emptyDir: written by the
	// holder, read-only in the agent's container), outside the workspace.
	MirrorDir = "/var/lib/muster-mirror"
	// MirrorPath is the bare mirror of the repository in it.
	MirrorPath = MirrorDir + "/repo.git"
	// EnvCCDRepoMirror hands ccd the mirror's path (cmd/ccd/checkout.go): it
	// clones from it.
	EnvCCDRepoMirror = "CCD_REPO_MIRROR"
)

// DeployKeyHolderResources is the holder's budget: it idles, and clones and
// fetches one repository.
var DeployKeyHolderResources = provision.Resources{CPURequest: "10m", MemoryRequest: "64Mi", MemoryLimit: "1Gi"}

// PoolDeployKeyFor is the deploy key agent a's pool is configured with: ONLY a
// pooled agent (a.WorkerPool set), never a chief, and only for a pool
// PoolDeployKeys names. ok=false is the anonymous default.
//
// ⚠ Like [JobBypassListed], it is read when the spec is built and when a job's
// worktree is made: a pool added to the configuration reaches a running worker's
// clone only at its next Stop -> Start (a worker that already has its checkout
// is not re-cloned), while its jobs' fetches follow the configuration at once.
func PoolDeployKeyFor(a agents.Agent, cfg Config) (PoolDeployKey, bool) {
	cc := cfg.ClaudeCode
	if cc == nil || a.WorkerPool == "" || agents.IsChiefName(a.Name) {
		return PoolDeployKey{}, false
	}
	k, ok := cc.PoolDeployKeys[a.WorkerPool]
	return k, ok
}

// PoolRepoRefusal is THE rule that a deploy-key pool's worker works on that
// key's one repository: nil when agent a is in no pool with a deploy key
// ([PoolDeployKeyFor]) or works on its repository ([SameRepo]), else why not,
// as a clause that follows the agent's name ("is in worker pool …"). Build
// refuses the spec by it; the API asks it before it spends a held start on an
// agent Build would refuse. a needs only its WorkerPool, Repo and Name.
func PoolRepoRefusal(a agents.Agent, cfg Config) error {
	k, ok := PoolDeployKeyFor(a, cfg)
	if !ok || SameRepo(a.Repo, k.Repo) {
		return nil
	}
	return fmt.Errorf("is in worker pool %q, whose deploy key is for repository %q, but it works on %q; a pool with a "+
		"deploy key serves that one repository", a.WorkerPool, k.Repo, a.Repo)
}

// StripsRepoConfig reports whether a job on agent a gets NONE of its
// repository's agent configuration — every `.claude/`, the root CLAUDE.md,
// CLAUDE.local.md, AGENTS.md and .mcp.json removed from its worktree and none
// restored — whatever the job asks: an agent of a pool with a deploy key (a
// private repository's reviewers, whose configuration muster does not vouch
// for). It is THE predicate; the job API refuses a config_ref by it and the
// worktree script strips by it.
func StripsRepoConfig(a agents.Agent, cfg Config) bool {
	_, ok := PoolDeployKeyFor(a, cfg)
	return ok
}

// SameRepo reports whether two owner/name spellings name one GitHub repository
// (GitHub's names are case-insensitive).
func SameRepo(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

// JobBypassListed reports whether agent a's worker pool is configured for
// job-lane permission bypass: ONLY a pooled agent (a.WorkerPool set) whose pool
// BypassPools lists, and never a chief, whatever its row says. It is the
// CONFIGURATION half; Build also needs Options.JobBypassVeto to be empty before
// the pod gets [EnvCCDJobPermissionMode] = [CCDJobPermissionBypass].
//
// 🔴 THE ENVIRONMENT IS WRITTEN WHEN THE SPEC IS BUILT, i.e. when the agent is
// provisioned or started. An agent's pool is fixed at creation
// (agents.Agent.WorkerPool), but the deployment's list is not: a pool added to or
// removed from MUSTER_AGENT_CC_BYPASS_POOLS reaches an agent already running only
// at its next Stop -> Start, which re-applies the spec.
func JobBypassListed(a agents.Agent, cfg Config) bool {
	cc := cfg.ClaudeCode
	if cc == nil || a.WorkerPool == "" || agents.IsChiefName(a.Name) {
		return false
	}
	return slices.Contains(cc.BypassPools, a.WorkerPool)
}

// TaskBypassEligible reports whether agent a may run with the task agents'
// unlocked session bypass ([ClaudeCodeSession.TaskBypass]): the deployment
// turned it on (ClaudeCodeConfig.BypassTasks, MUSTER_AGENT_CC_BYPASS_TASKS),
// the instance is a pod this binary confines (not the Compose container), the
// agent is in NO worker pool, is not a chief, and its name does not carry the
// officer-instance prefix (officers.InstanceNamePrefix, reserved by that
// package for officer instances).
//
// 🔴 THE NAME CHECK IS THE FAIL-CLOSED HALF OF "NOT AN OFFICER". The provisioner
// also skips any agent its officer session source answers for, but that source
// reads an in-memory roster: an orphaned instance row, a roster a few seconds
// stale, an officer dropped from the database or an owner mismatch would make
// an officer instance look like a task agent — and give it the UNLOCKED bypass
// instead of its locked one. The reserved prefix is on the row, so it holds
// whatever the roster says. Build also refuses TaskBypass beside the officer's
// BypassPermissions.
//
// 🔴 A GITHUB GRANT DOES NOT EXCLUDE AN AGENT HERE, unlike the job-lane bypass
// (Options.JobBypassVeto). Operator decision: an agent holding a connector
// grant that reaches GitHub gets the bypass too, and the risk that an injected
// command sends the pod's credentials out is accepted, as for the chief.
//
// Like [JobBypassListed] it is read when the spec is built (dispatch, Start,
// reapply): a change to the setting reaches a running agent at its next
// Stop -> Start.
func TaskBypassEligible(a agents.Agent, cfg Config) bool {
	cc := cfg.ClaudeCode
	if cc == nil || !cc.BypassTasks || cfg.ComposeContainer {
		return false
	}
	return a.WorkerPool == "" && !agents.IsChiefName(a.Name) && !strings.HasPrefix(a.Name, officers.InstanceNamePrefix)
}

// ccImage is the image a claude-code pod runs: the session's own (an officer's
// runner image) when set, else the deployment's.
func ccImage(cc *ClaudeCodeConfig, sess ClaudeCodeSession) string {
	if img := strings.TrimSpace(sess.Image); img != "" {
		return img
	}
	return cc.Image
}

// ccImagePullSecret is the registry credential a claude-code pod's image is
// pulled with: the session's, and only when the session's own image is the one
// ccImage picked. The deployment's image never gets it.
func ccImagePullSecret(sess ClaudeCodeSession) string {
	if strings.TrimSpace(sess.Image) == "" {
		return ""
	}
	return strings.TrimSpace(sess.ImagePullSecret)
}

// buildClaudeCode is Build for a claude-code row. Pure, like Build.
//
// 🔴 EVERY MISSING INPUT IS A REFUSAL, NAMING IT. A claude-code pod with no
// image, no account, an unknown account or no hooks token would still be a
// valid-looking Deployment — and would boot into a TUI that cannot answer one
// turn (or a ccd that refuses to start), which reads on the card as a slow agent.
//
// ⚠ Options IS MOSTLY NOT APPLICABLE HERE, AND WHAT IS NOT APPLICABLE IS
// REFUSED: SeedFiles, ExtraEnv and CairnEligible — a caller that asked for them
// would otherwise get an agent silently without them. Instructions IS honoured:
// it is placed at [ClaudeCodeInstructionsPath], the CLI's managed-policy
// CLAUDE.md (see that constant for why there and not in the workspace).
func buildClaudeCode(a agents.Agent, cfg Config, opts Options) (provision.Spec, error) {
	cc := cfg.ClaudeCode
	if cc == nil {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q is kind %s, which this deployment has not "+
			"enabled (MUSTER_AGENT_KINDS)", a.Name, agents.KindClaudeCode)
	}
	if strings.TrimSpace(cc.Image) == "" {
		return provision.Spec{}, fmt.Errorf("agentspec: ClaudeCodeConfig.Image is required")
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		return provision.Spec{}, fmt.Errorf("agentspec: Config.APIBaseURL is required (an instance with no base URL cannot reach muster)")
	}
	if len(opts.SeedFiles) > 0 || len(opts.ExtraEnv) > 0 || opts.CairnEligible {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q is kind %s, which takes no seed files, extra "+
			"environment or subsystem-store credential", a.Name, agents.KindClaudeCode)
	}
	codex := opts.ClaudeCodeSession.CodexModel
	if codex != "" {
		if err := codexPodRefusal(a, cfg, opts.ClaudeCodeSession); err != nil {
			return provision.Spec{}, err
		}
	}
	if a.CCAccount == "" && codex == "" {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q is kind %s but names no Claude account", a.Name, agents.KindClaudeCode)
	}
	// 🔴 A SESSION ON THE LLM ROUTE NEEDS NO TOKEN: it places none
	// (claudeCodeSecrets), and the Compose chief without a subscription token
	// has its account but no token at all. Every other session still refuses a
	// missing one.
	token, ok := cc.Accounts[a.CCAccount]
	if !opts.ClaudeCodeSession.LLMRoute && codex == "" && (!ok || token == "") {
		// The account NAME only — never a token, and not the configured set's
		// values either.
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q runs on Claude account %q, which is not "+
			"configured (MUSTER_AGENT_CC_ACCOUNTS); an agent keeps its account for life, so restore that "+
			"account's token rather than expecting a re-selection", a.Name, a.CCAccount)
	}
	repo, err := podRepo(a)
	if err != nil {
		return provision.Spec{}, err
	}
	if a.HooksToken == "" {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q has no hooks token, which is its muster "+
			"identity (%s)", a.Name, EnvToken)
	}
	// 🔴 THE TURN CREDENTIAL IS THE AGENT'S OWN RANDOM SECRET, NEVER THE hooks-sha256
	// DERIVATION. The session holds the hooks token (MUSTER_HOOK_TOKEN), so a
	// bearer derived from it could be computed by any tool call and used to drive
	// ccd's turn API; and ccd refuses to start on one (cmd/ccd/turncred.go).
	if a.GatewaySecret == "" {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q has no turn credential of its own "+
			"(agents.Agent.GatewaySecret, minted by the provisioner); ccd refuses a bearer its session "+
			"could derive from %s", a.Name, EnvToken)
	}
	route := opts.ClaudeCodeSession.LLMRoute
	if route && cfg.ConnectURL == "" {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q is on the LLM route, which reaches muster's proxy at "+
			"Config.ConnectURL + \"/llm\", but Config.ConnectURL is not set", a.Name)
	}
	if route && opts.ClaudeCodeSession.Model != "" {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %q is on the LLM route and names model %q; the proxy pins "+
			"the model, so a routed session takes none", a.Name, opts.ClaudeCodeSession.Model)
	}
	if cfg.ConnectURL != "" && (cfg.ConnectPort < 1 || cfg.ConnectPort > 65535) {
		return provision.Spec{}, fmt.Errorf("agentspec: Config.ConnectURL is set but Config.ConnectPort (%d) is not a "+
			"port; a claude-code agent's network policy could not allow it to reach the connector surface", cfg.ConnectPort)
	}

	ref := provision.Ref{Name: a.Name, ID: a.ID}
	if err := ref.Validate(); err != nil {
		return provision.Spec{}, fmt.Errorf("agentspec: agent %d has an unusable name: %w", a.ID, err)
	}
	size := cc.StorageSize
	if size == "" {
		size = DefaultClaudeCodeStorage
	}
	labels := buildLabels(a, cfg)
	labels[LabelKind] = agents.KindClaudeCode
	poolLocked := PoolEgressLocked(a, cfg)
	if poolLocked {
		labels[LabelPool] = a.WorkerPool
		labels[LabelEgress] = EgressLocked
	}

	spec := provision.Spec{
		Ref: ref,
		// 🔴 NO WorkingDir, and the image has none under /data either: a container
		// runtime creates a missing working directory as ROOT after mounting the
		// volume, which on a fresh volume made /data/workspace root-owned 0755 and
		// crash-looped every agent with a repository (0.49.0). The entrypoint's
		// `ccd seed` creates the workspace as uid 1000, the entrypoint then cd's
		// into CCD_WORKSPACE, and ccd starts the CLI there
		// (images/claude-code-agent/entrypoint.sh).
		Runtime: provision.Runtime{Image: ccImage(cc, opts.ClaudeCodeSession)},
		Env:     claudeCodeEnv(cfg, a.Name, opts.GitAuthorEmail, repo, JobBypassListed(a, cfg) && opts.JobBypassVeto == ""),
		// 🔴 THE ONLY PLACE EnvClaudeOAuthToken IS EVER WRITTEN (claudeCodeSecrets).
		//
		// 🔴 NO EnvGatewayToken (HOOKS_TOKEN): ccd takes its bearer from
		// EnvGatewayBearer, the agent's own secret, and nothing in the pod derives
		// one from the hooks token any more. EnvToken stays: it is the session's
		// muster identity. ccd unsets EnvGatewayBearer before it starts the CLI
		// (cmd/ccd/turncred.go).
		//
		// 🔴 A POD ON THE LLM ROUTE CARRIES NO SUBSCRIPTION TOKEN: its model is
		// reached through muster's proxy with its own muster token, and the
		// entrypoint refuses a routed pod that also holds one.
		Secrets:   claudeCodeSecrets(a, token, route || codex != ""),
		Resources: claudeCodeResourcesFor(cfg),
		Workspace: provision.Workspace{Path: ClaudeCodeDataPath, Size: size, Persist: true},
		Ports:     []provision.Port{{Name: provision.DefaultPortName, Port: DefaultGatewayPort}},
		Health:    provision.Health{HTTPGetPath: DefaultGatewayHealthPath, PortName: provision.DefaultPortName},
		Security:  ClaudeCodeSecurity,
		Network:   claudeCodeNetworkFor(cfg, opts.ClaudeCodeSession.EgressLocked(), poolLocked),
		Labels:    labels,
		Repo:      repo,

		ImagePullSecret: ccImagePullSecret(opts.ClaudeCodeSession),
	}
	if opts.Instructions != "" {
		spec.Files = []provision.File{{Path: ClaudeCodeInstructionsPath, Content: []byte(opts.Instructions)}}
	}
	// 🔴 A PRIVATE-REPOSITORY POOL'S DEPLOY KEY, MOUNTED ONLY FOR ITS ONE
	// REPOSITORY. A worker of the pool that works on any other repository is
	// refused: the key would otherwise be in a pod whose clone and jobs name a
	// repository it was never meant for (and GitHub would refuse it there anyway,
	// a deploy key being one repository's).
	if k, ok := PoolDeployKeyFor(a, cfg); ok {
		if err := PoolRepoRefusal(a, cfg); err != nil {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q %w", a.Name, err)
		}
		cmd, err := podagent.MirrorHolderCommand(k.Repo, MirrorPath, DeployKeyPath, KnownHostsPath)
		if err != nil {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q: %w", a.Name, err)
		}
		// 🔴 THE KEY IS THE HOLDER'S ALONE: mounted into its container only,
		// under DeployKeyHolderUID; the agent's container gets the mirror's
		// directory read-only and the mirror's path, nothing more.
		spec.KeyHolder = &provision.KeyHolder{
			Name:         DeployKeyHolderName,
			RunAsUser:    DeployKeyHolderUID,
			Command:      cmd,
			Env:          []provision.EnvVar{{Name: "HOME", Value: "/tmp"}},
			Files:        []provision.File{{Path: KnownHostsPath, Content: []byte(podagent.GitHubKnownHosts)}},
			SecretMounts: []provision.SecretMount{{Secret: k.Secret, Key: DeployKeySecretKey, Path: DeployKeyPath}},
			SharedDir:    MirrorDir,
			Resources:    DeployKeyHolderResources,
		}
		spec.Env = append(spec.Env, provision.EnvVar{Name: EnvCCDRepoMirror, Value: MirrorPath})
	}
	// 🔴 BYPASS WITHOUT THE LOCK IS THE CLAUDE-CODE CHIEF'S ALONE
	// (ClaudeCodeSession.ChiefBypass, EgressLocked): refused for any other
	// agent, whoever asks, and in the Compose container (whose posture is its
	// nine pre-allowed tools and deny-if-unanswered).
	if opts.ClaudeCodeSession.ChiefBypass {
		if !agents.IsChiefName(a.Name) {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q asks for the chief's bypass (every tool, no prompt, "+
				"public egress kept), which only the claude-code chief may have; any other agent's bypass is "+
				"egress-locked (BypassPermissions)", a.Name)
		}
		if cfg.ComposeContainer {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q runs in the Compose container, whose pre-allowed "+
				"tools are ComposeChiefAllowedMCPTools alone: the chief's bypass is not offered there", a.Name)
		}
	}
	// The task agents' unlocked bypass (ClaudeCodeSession.TaskBypass): only an
	// agent TaskBypassEligible names, and never beside another bypass — an
	// officer's BypassPermissions must keep its lock, and the chief has its own.
	if opts.ClaudeCodeSession.TaskBypass {
		if !TaskBypassEligible(a, cfg) || opts.ClaudeCodeSession.BypassPermissions || opts.ClaudeCodeSession.ChiefBypass {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q asks for the task agents' bypass (every tool, no "+
				"prompt, public egress kept), which only an unpooled, non-chief, non-officer agent may have, and only "+
				"with ClaudeCodeConfig.BypassTasks on (MUSTER_AGENT_CC_BYPASS_TASKS)", a.Name)
		}
	}
	// The agent's own session settings (podagent/session.go), only when set:
	// an agent without them keeps the spec — and so the fingerprint — it had.
	// The Compose chief: exactly its read and route tools pre-allowed
	// (operator decision), and no other source of an allow list. Every other
	// prompt is denied in its container by the supervisor (ccd compose sets
	// CCD_APPROVE_UNANSWERED=deny for its child), because nobody can answer one.
	if cfg.ComposeContainer {
		if len(opts.ClaudeCodeSession.AllowMCPTools) > 0 {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q runs in the Compose container, whose allowed tools are "+
				"ComposeChiefAllowedMCPTools alone; the session asks for %v", a.Name, opts.ClaudeCodeSession.AllowMCPTools)
		}
		if opts.ClaudeCodeSession.HQMCP {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q runs in the Compose container, which is offered no HQ "+
				"server: its pre-allowed tools are ComposeChiefAllowedMCPTools alone", a.Name)
		}
		opts.ClaudeCodeSession.AllowMCPTools = slices.Clone(ComposeChiefAllowedMCPTools)
	}
	if names := opts.ClaudeCodeSession.AllowMCPTools; len(names) > 0 {
		v, err := podagent.FormatAllowMCPTools(names)
		if err != nil {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q: %w", a.Name, err)
		}
		spec.Env = append(spec.Env, provision.EnvVar{Name: podagent.EnvAllowMCPTools, Value: v})
	}
	if codex != "" {
		spec.Env = append(spec.Env, provision.EnvVar{Name: podagent.EnvCodexModel, Value: codex})
	}
	if m := opts.ClaudeCodeSession.Model; m != "" {
		if err := podagent.ValidModel(m); err != nil {
			return provision.Spec{}, fmt.Errorf("agentspec: agent %q: %w", a.Name, err)
		}
		spec.Env = append(spec.Env, provision.EnvVar{Name: podagent.EnvModel, Value: m})
	}
	// The officer's bypass (locked), the chief's or a task agent's (not): the
	// same pod variable every way; only EgressLocked differs.
	if opts.ClaudeCodeSession.BypassPermissions || opts.ClaudeCodeSession.ChiefBypass || opts.ClaudeCodeSession.TaskBypass {
		spec.Env = append(spec.Env, provision.EnvVar{Name: podagent.EnvPermissionMode, Value: podagent.PermissionModeBypass})
	}
	if opts.ClaudeCodeSession.HQMCP {
		spec.Env = append(spec.Env, provision.EnvVar{Name: podagent.EnvHQMCP, Value: "1"})
	}
	if route {
		spec.Env = append(spec.Env, provision.EnvVar{Name: EnvLLMRoute, Value: LLMRouteMuster},
			provision.EnvVar{Name: EnvClaudeAutoCompactWindow, Value: LLMRouteAutoCompactWindow})
	}
	if opts.ClaudeCodeSession.DisableAutoMemory {
		spec.Env = append(spec.Env, provision.EnvVar{Name: EnvClaudeDisableAutoMemory, Value: "1"},
			provision.EnvVar{Name: EnvClaudeDisableOrgMemory, Value: "1"})
	}
	if n := opts.ClaudeCodeSession.MaxSessions; n > 0 {
		spec.Env = append(spec.Env, provision.EnvVar{Name: EnvCCDMaxSessions, Value: strconv.Itoa(n)})
	}
	if opts.ClaudeCodeSession.EgressLocked() || poolLocked {
		// An egress-locked pool's worker too: the CLI's optional hosts
		// (telemetry, error reporting, auto-update, release notes) are not
		// in the cluster policy's allowlist, so it is told not to try them.
		spec.Env = append(spec.Env, provision.EnvVar{Name: EnvClaudeDisableNonessentialTraffic, Value: "1"})
	}
	if err := spec.Validate(); err != nil {
		return provision.Spec{}, fmt.Errorf("agentspec: built an invalid spec for agent %q: %w", a.Name, err)
	}
	return spec, nil
}

// codexPodRefusal is why agent a's pod may not run Codex as sess asks, nil when it may.
//
// 🔴 ONLY WHERE CLAUDE CODE WOULD RUN COMMANDS WITHOUT ASKING: Codex has nobody to ask in
// a pod, so anywhere else it could do nothing it was started for.
func codexPodRefusal(a agents.Agent, cfg Config, sess ClaudeCodeSession) error {
	why := ""
	switch {
	case agents.IsChiefName(a.Name):
		why = "a chief's container runs Claude Code; a chat with it can run in Codex"
	case a.WorkerPool != "":
		why = "a worker pool's jobs run in Claude Code"
	case sess.Model != "" || sess.LLMRoute:
		why = "it names a second model"
	case cfg.ConnectURL == "":
		why = "it reaches its model through muster (MUSTER_AGENT_CONNECT_URL), which is not set"
	case !sess.BypassPermissions && !sess.TaskBypass:
		why = "it could not run a command: agents started for a task run commands without asking only with MUSTER_AGENT_CC_BYPASS_TASKS=1"
	default:
		return nil
	}
	return fmt.Errorf("agentspec: agent %q cannot run Codex: %s", a.Name, why)
}

// claudeCodeSecrets is a claude-code pod's secrets: its muster identity, its
// turn credential and — unless it is on the LLM route or runs Codex — its
// account's subscription token.
func claudeCodeSecrets(a agents.Agent, token string, noToken bool) []provision.EnvVar {
	s := []provision.EnvVar{
		{Name: EnvToken, Value: a.HooksToken},
		{Name: EnvGatewayBearer, Value: a.GatewaySecret},
	}
	if !noToken {
		s = append(s, provision.EnvVar{Name: EnvClaudeOAuthToken, Value: token})
	}
	return s
}

// EnvCCDGatewayUpstreamBearer is the credential an OLDER muster gave ccd for
// the gateway runtime it ran beside a claude-code chief (a sidecar, removed).
// Nothing writes it now. It stays in [TurnCredentialEnv] because a pod built by
// that older muster keeps the variable until it is next started, and muster's
// execs into such a pod must still strip it.
//
// CLOSING CONDITION: delete it, and its entry in TurnCredentialEnv and in ccd's
// list, once no agent pod's spec carries it (every claude-code chief has been
// Stop → Started on a muster without the sidecar: its pod has one container).
const EnvCCDGatewayUpstreamBearer = "CCD_GATEWAY_UPSTREAM_BEARER"

// TurnCredentialEnv names every variable a claude-code container may carry that
// drives a TURN API: ccd's (EnvGatewayBearer, or EnvGatewayToken it can be
// derived from), and the retired [EnvCCDGatewayUpstreamBearer].
//
// 🔴 NO PROCESS AN AGENT'S SESSION CAN REACH MAY HOLD ONE. ccd unsets them before
// it starts the CLI (cmd/ccd/turncred.go, whose list a test holds equal to this
// one); every exec muster runs into the container strips them
// (internal/agentprovision/scrubexec, the adapter's only driver), because an exec inherits the
// container's environment, not ccd's.
var TurnCredentialEnv = []string{EnvGatewayBearer, EnvCCDGatewayUpstreamBearer, EnvGatewayToken}

// claudeCodeEnv is the claude-code kind's plain environment.
//
// With a repository (repo.URL set), ccd is also told which one to check out and
// where, and the CLI's working directory becomes that checkout (EnvCCDWorkspace
// overrides the image's CCD_WORKSPACE): see podRepo. Without one, none of
// the three is set and the pod is exactly what it was before repositories
// existed for this kind (TestAClaudeCodeSpecWithoutARepoIsUnchanged).
//
// With bypassJobs ([JobBypassListed] and no Options.JobBypassVeto), ccd is told to start the pod's JOB lanes with
// permissions bypassed ([EnvCCDJobPermissionMode]). Without it the variable is
// absent, never set to some "off" value: ccd refuses every value but the one.
//
// Every claude-code pod is told its agent's name ([EnvCCDAgentName]), and, when
// gitEmail is set, the email its commits are authored with ([EnvCCDGitEmail]):
// `ccd seed` makes them the pod's global git identity (cmd/ccd/gitidentity.go).
func claudeCodeEnv(cfg Config, agentName, gitEmail string, repo provision.Repo, bypassJobs bool) []provision.EnvVar {
	env := []provision.EnvVar{
		{Name: EnvAPIURL, Value: cfg.APIBaseURL},
		{Name: EnvGitTerminalPrompt, Value: "0"},
		{Name: EnvCCDAgentName, Value: agentName},
	}
	if gitEmail != "" {
		env = append(env, provision.EnvVar{Name: EnvCCDGitEmail, Value: gitEmail})
	}
	if cfg.ClaudeCodeMCPOffered() {
		env = append(env, provision.EnvVar{Name: EnvConnectURL, Value: cfg.ConnectURL})
	}
	if repo.URL != "" {
		env = append(env, provision.EnvVar{Name: EnvCCDRepo, Value: repo.URL})
		if repo.Branch != "" {
			env = append(env, provision.EnvVar{Name: EnvCCDRepoBranch, Value: repo.Branch})
		}
		env = append(env, provision.EnvVar{Name: EnvCCDWorkspace, Value: repo.Path})
	}
	if bypassJobs {
		env = append(env, provision.EnvVar{Name: EnvCCDJobPermissionMode, Value: CCDJobPermissionBypass})
	}
	return env
}

// EnvCCDJobPermissionMode tells ccd how to start the pod's JOB lanes (a machine
// job's worktree). Its one value is [CCDJobPermissionBypass]; ccd refuses any
// other (cmd/ccd/jobmode.go), and TestCcdReadsTheJobPermissionModeAgentspecWrites
// pins both spellings on both sides.
//
// 🔴 WHAT IT GRANTS: a job lane on such a pod runs every tool call without
// approval, on the code the job hands it — and can read anything ccd's user can
// in the pod, the agent's own Claude setup-token included. It is for pools that
// review trusted members' PRs only.
const (
	EnvCCDJobPermissionMode = "CCD_JOB_PERMISSION_MODE"
	CCDJobPermissionBypass  = "bypassPermissions"
)

// The variables that give a claude-code pod's commits an author. ccd reads them
// (cmd/ccd/gitidentity.go); TestCcdReadsTheGitIdentityVariablesAgentspecWrites
// pins the spellings on both sides.
const (
	// EnvCCDAgentName is the agent's muster name (its slug): the git author
	// name is "<it> (muster agent)", and the fallback email's local part.
	EnvCCDAgentName = "CCD_AGENT_NAME"
	// EnvCCDGitEmail is the git author email, when muster has one to give
	// (Options.GitAuthorEmail): the GitHub App's bot noreply address.
	EnvCCDGitEmail = "CCD_GIT_EMAIL"
)

// The variables that hand a claude-code pod its repository. ccd reads them
// (cmd/ccd/checkout.go); TestCcdReadsTheRepositoryVariablesAgentspecWrites pins
// the spellings on both sides.
const (
	// EnvCCDRepo is the repository, owner/name, ccd clones from
	// https://github.com/<owner/name> before it starts the CLI.
	EnvCCDRepo = "CCD_REPO"
	// EnvCCDRepoBranch is the branch to check out (empty: the remote's default).
	EnvCCDRepoBranch = "CCD_REPO_BRANCH"
	// EnvCCDWorkspace is the CLI's working directory. The image sets it to
	// ClaudeCodeWorkspacePath; the spec overrides it ONLY for an agent with a
	// repository, to the checkout, so the session's project is the repository —
	// its CLAUDE.md and .claude/skills load, and the workspace trust ccd seeds is
	// for that directory.
	EnvCCDWorkspace = "CCD_WORKSPACE"
)

// ccRepoDirName is a checkout directory name ccd may create: one path element,
// no traversal.
var ccRepoDirName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// podRepo declares a claude-code agent's repository: the row's
// owner/name and branch, checked out by the pod's supervisor (ccd) at
// ClaudeCodeWorkspacePath/<name>. No repository: the zero Repo.
//
// 🔴 THE CHECKOUT IS INSIDE THE WORKSPACE, ON THE AGENT'S VOLUME, so a pod
// restart finds it (neither supervisor re-clones over an existing checkout) and
// the conversation the agent resumes is one of that directory's.
//
// The name must be a plain directory name: a row naming "x/.." would otherwise
// make the agent's working directory somewhere else on the volume.
func podRepo(a agents.Agent) (provision.Repo, error) {
	if a.Repo == "" {
		// A branch alone means nothing without a repository, and was ignored
		// before repositories existed for this kind; it still is.
		return provision.Repo{}, nil
	}
	owner, name, ok := strings.Cut(strings.TrimSpace(a.Repo), "/")
	if !ok || !ccRepoDirName.MatchString(owner) || !ccRepoDirName.MatchString(name) {
		return provision.Repo{}, fmt.Errorf("agentspec: agent %q is kind %s and names repository %q, which is not "+
			"owner/name", a.Name, agents.ResolveKind(a.Kind), a.Repo)
	}
	return provision.Repo{
		URL:    owner + "/" + name,
		Branch: a.RepoBranch,
		Path:   path.Join(ClaudeCodeWorkspacePath, name),
	}, nil
}

// ClaudeCodeWorkingDir is the directory a claude-code agent's CLI works in: its
// repository's checkout when the row names one, else the bare workspace. With a
// repository it is the CCD_WORKSPACE claudeCodeEnv writes, derived by the same
// function, so a caller resolving a path "in the agent's workspace" cannot land
// somewhere the CLI is not.
func ClaudeCodeWorkingDir(a agents.Agent) (string, error) {
	repo, err := podRepo(a)
	if err != nil {
		return "", err
	}
	if repo.Path == "" {
		return ClaudeCodeWorkspacePath, nil
	}
	return repo.Path, nil
}
