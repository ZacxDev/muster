package mirrorhost

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/ZacxDev/muster/internal/atomicfile"
)

// A SPAWNED CLAUDE IS STARTED WITH THIS MIRROR'S OWN MCP ENDPOINT AS `muster`
// (docs/design/three-components.md, "As built: PR 5c").
//
// The problem it closes, measured on a real deployment: a spawned Claude Code
// loads the USER-level MCP configuration, whose `muster` entry names the
// DEFAULT mirror's endpoint (docs/features.md's `claude mcp add-json`). A
// window on a TENANT's tmux server reaches that endpoint as a pane of another
// server, which it answers with no tools, so a host chief there had none of
// its tools though its spawn prompt names mcp__muster__…; called directly
// with the pane's headers, the tenant mirror's own endpoint served every one.
// And a machine whose user never registered the endpoint gave a spawned
// agent no muster tools at all.
//
// So, once this mirror's endpoint is up (SetSpawnMCP), every claude it spawns
// — the chief, an officer instance, an agent the chief starts, on the default
// server and a tenant's alike — gets `--mcp-config <file>` naming a server
// `muster` at THIS mirror's endpoint. Measured against Claude Code 2.1.289
// (an isolated CLAUDE_CONFIG_DIR whose user scope names `muster` at one
// endpoint, and --mcp-config naming `muster` at another): the --mcp-config
// entry is the one connected, the user-scope endpoint is never contacted, and
// the user's OTHER servers are kept (no --strict-mcp-config: the chief's
// spawn alone adds it, below); `${VAR}` and
// `${VAR:-}` in its headers expand from the process environment.
//
// 🔴 THE SECRET IS NEVER AN ARGV WORD, NEVER IN THE CONFIG FILE, AND NEVER IN
// A FILE ANOTHER USER CAN READ. The config names it as ${MUSTER_SPAWN_MCP_SECRET:-}.
// The spawn writes it to a 0600 file beside the prompt file (O_EXCL, in the
// 0700 prompt directory), and the constant wrapper claudeMCPWrapper reads it
// into that variable and deletes the file before it execs claude, exactly as
// it does the prompt. The variable is then in claude's environment, and its
// children's, as the user's own MUSTER_MIRROR_MCP_SECRET export already is:
// they run as the user who can read the secret file anyway.
//
// 🔴 THE CHIEF GETS MUSTER ONLY. A host chief handles routed plugin messages
// (text from outside), so every MCP server it loads is reachable by a prompt
// injection; a live test found one loading every server its machine user had
// configured (an admin console, the user's live browser driver). So the
// CHIEF's spawn alone also carries `--strict-mcp-config`. Measured against
// Claude Code 2.1.289 (`claude -p`, an isolated CLAUDE_CONFIG_DIR and HOME,
// an HTTP listener per server): without the flag the user-scope servers and
// an approved project `.mcp.json` server are contacted beside the
// --mcp-config one; with it, only the --mcp-config server is; with it and no
// --mcp-config, none. An agent or officer instance keeps the user's servers
// plus this mirror's `muster` (their owner's tools are their job).
//
// The chief's config names `muster` alone, not this mirror's `preview` server
// (/preview-mcp on the same listener): it is this mirror's own, but the chief
// serves no web pages, and least reach is the point of the strict config.
//
// 🔴 AND FAILS CLOSED: without this mirror's endpoint (no -mcp-listen, or not
// up yet) the chief is REFUSED (spawnChiefNoMCP), never started on the user's
// configuration, whose `muster` names another mirror's endpoint or none.
// Strict with no config would start a chief with no tools at all, which
// cannot do its job and says nothing about why; the refusal names the cause
// in the log and the spawn reply.
//
// opencode spawns are unchanged (opencode reads its MCP servers from its own
// configuration, docs/opencode.md).

// spawnMCPSecretEnv is the variable the wrapper exports and the config's
// Authorization header expands.
const spawnMCPSecretEnv = "MUSTER_SPAWN_MCP_SECRET"

// spawnMCPServerName is the server's name in the config: the one the spawn
// prompts' tool names (mcp__muster__…) and the user-level entry use.
const spawnMCPServerName = "muster"

// spawnMCPConfigName is the config file's name in the prompt directory (with
// the mirror's tenant namespace before it). It holds no secret.
const spawnMCPConfigName = "mcp-config.json"

// claudeMCPWrapper is claudeWrapper with the MCP secret: $1 the prompt file,
// $2 the secret file. Both are read into double-quoted variables and deleted
// before claude starts; a failed secret read exits 96. The shell never parses
// either value.
const claudeMCPWrapper = `p=$(cat -- "$1" && printf x) || exit 97; p=${p%x}; rm -f -- "$1"; ` +
	spawnMCPSecretEnv + `=$(cat -- "$2") || exit 96; rm -f -- "$2"; export ` + spawnMCPSecretEnv + `; shift 2; exec "$@" "$p"`

// chiefCredentialEnv is the variable Claude Code reads its account token from
// (the same one ccd's pods are given, internal/agentspec): the chief on a
// Claude account muster chose (mirror.AgentSpawnReq.Credential).
const chiefCredentialEnv = "CLAUDE_CODE_OAUTH_TOKEN"

// claudeMCPCredWrapper is claudeMCPWrapper with the chief's Claude account
// token: $3 the credential file, read into chiefCredentialEnv and deleted
// before claude starts like the other two; a failed read exits 95. 🔴 The
// token is never an argv word (ps would show it) nor in tmux's environment
// (show-environment would): only the exec'd claude's own environment holds it.
const claudeMCPCredWrapper = `p=$(cat -- "$1" && printf x) || exit 97; p=${p%x}; rm -f -- "$1"; ` +
	spawnMCPSecretEnv + `=$(cat -- "$2") || exit 96; rm -f -- "$2"; export ` + spawnMCPSecretEnv + `; ` +
	chiefCredentialEnv + `=$(cat -- "$3") || exit 95; rm -f -- "$3"; export ` + chiefCredentialEnv + `; shift 3; exec "$@" "$p"`

// spawnMCPConfigFlag is claude's flag for an MCP configuration file.
const spawnMCPConfigFlag = "--mcp-config"

// spawnMCPStrictFlag is claude's flag for "only the servers --mcp-config
// names": the chief's spawn carries it (see above).
const spawnMCPStrictFlag = "--strict-mcp-config"

// spawnChiefNoMCP is the refusal's detail for a chief spawn without this
// mirror's MCP endpoint.
const spawnChiefNoMCP = "the chief needs this mirror's MCP endpoint (-mcp-listen), which is not up: it is never started with the user's own MCP servers"

// spawnMCPWords are a claude spawn's MCP argv words: the secret file the
// wrapper reads and the config file claude loads, both host-built paths in
// the prompt directory checked against hostWordRE like every other; strict
// (the chief's) adds spawnMCPStrictFlag.
type spawnMCPWords struct {
	secret, config string
	strict         bool
	// cred is the chief's credential file (claudeMCPCredWrapper's $3), ""
	// for the machine's own login; resume makes the session word
	// `--resume` (a chief relaunch) instead of `--session-id`.
	cred   string
	resume bool
}

func (w spawnMCPWords) on() bool { return w.secret != "" && w.config != "" }

// spawnMCPEndpoint is this mirror's MCP endpoint as a spawn names it: its URL
// (http://<the address it listens on>/mcp) and the file holding its secret.
type spawnMCPEndpoint struct {
	URL, SecretFile string
}

// SetSpawnMCP records that this mirror's MCP endpoint is up at url (its
// http://…/mcp) with its secret in secretFile: from then on every claude it
// spawns is started with it as `muster` (see above). The host role calls it
// once the endpoint listens; before that, or without -mcp-listen, a spawned
// agent or officer gets the user's own MCP configuration, as before, and the
// chief is refused (spawnChiefNoMCP).
func (c *Client) SetSpawnMCP(url, secretFile string) {
	if url == "" || secretFile == "" {
		c.spawnMCP.Store(nil)
		return
	}
	c.spawnMCP.Store(&spawnMCPEndpoint{URL: url, SecretFile: secretFile})
}

// spawnMCPConfig is the --mcp-config document for endpoint url: one server,
// `muster`, over HTTP, whose headers are what the user-level registration
// sends (docs/features.md), the bearer from spawnMCPSecretEnv.
func spawnMCPConfig(url string) ([]byte, error) {
	return json.Marshal(map[string]any{"mcpServers": map[string]any{
		spawnMCPServerName: map[string]any{
			"type": "http",
			"url":  url,
			"headers": map[string]string{
				"Authorization": "Bearer ${" + spawnMCPSecretEnv + ":-}",
				MCPPaneHeader:   "${TMUX_PANE:-}",
				MCPTmuxHeader:   "${TMUX:-}",
			},
		},
	}})
}

// writeSpawnMCPFiles writes the spawn's MCP files into the prompt directory:
// the config (configPath, replaced whole: it holds no secret) and the secret
// (secretPath, O_EXCL 0600, read from ep.SecretFile under readMCPSecret's own
// rules). An error leaves no secret file behind.
func writeSpawnMCPFiles(runtimeDir string, ep spawnMCPEndpoint, configPath, secretPath string) error {
	d := promptDir(runtimeDir)
	if filepath.Dir(configPath) != d || filepath.Dir(secretPath) != d {
		return errors.New("an MCP file is outside the prompt directory")
	}
	secret, err := readMCPSecret(ep.SecretFile)
	if err != nil {
		return err
	}
	doc, err := spawnMCPConfig(ep.URL)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(d, 0o700); err != nil {
		return err
	}
	if err := atomicfile.Write(configPath, doc); err != nil {
		return err
	}
	// The secret, as the prompt is written: never one that was there before.
	return writePromptFile(runtimeDir, secretPath, secret)
}
