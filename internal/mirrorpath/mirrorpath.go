// Package mirrorpath is where muster-mirror keeps its local files by default,
// as ONE rule that muster-mirror and `muster doctor` both call — so the
// doctor looks for the MCP endpoint's secret exactly where muster-mirror
// writes it, on Linux (XDG_CONFIG_HOME, else ~/.config) and on macOS
// (~/Library/Application Support) alike. It imports only the standard library.
package mirrorpath

import (
	"os"
	"path/filepath"
	"strings"
)

// MCPSecretFileName is the local MCP endpoint's secret, in muster-mirror's
// config directory.
const MCPSecretFileName = "mcp-secret"

// MCPSecretFileIn is the secret's path under a user config directory.
func MCPSecretFileIn(configDir string) string {
	return filepath.Join(configDir, "muster-mirror", MCPSecretFileName)
}

// DefaultMCPSecretFile is where muster-mirror keeps the secret when
// -mcp-secret-file / MUSTER_MIRROR_MCP_SECRET_FILE does not say: under
// os.UserConfigDir(). "" when there is no user config directory.
func DefaultMCPSecretFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return MCPSecretFileIn(dir)
}

// TokenFileName is the host's mirror token, in muster-mirror's config
// directory: where `muster host join` writes it unless told otherwise
// (install.sh writes $HOME/.config/muster-mirror/token and passes it).
const TokenFileName = "token"

// DefaultTokenFile is where `muster host join` writes the token when
// -token-file / MUSTER_MIRROR_TOKEN_FILE does not say: under
// os.UserConfigDir(). "" when there is no user config directory.
func DefaultTokenFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "muster-mirror", TokenFileName)
}

// UsagePingFileName is muster-mirror's usage ping state — its random install
// id and last attempt (internal/usageping; docs/usage-ping.md) — in its
// config directory.
const UsagePingFileName = "usage-ping.json"

// DefaultUsagePingFile is where muster-mirror keeps it: under
// os.UserConfigDir(). "" when there is no user config directory.
func DefaultUsagePingFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "muster-mirror", UsagePingFileName)
}

// AttemptCodeFileName is the running muster-mirror's attempt code (team
// sharing 2b.2: a held team host is confirmed by it), in muster-mirror's
// config directory, where `muster doctor` reads it to show it.
const AttemptCodeFileName = "attempt-code"

// DefaultAttemptCodeFile is where muster-mirror leaves its attempt code when
// -attempt-code-file / MUSTER_MIRROR_ATTEMPT_CODE_FILE does not say: under
// os.UserConfigDir(). "" when there is no user config directory.
func DefaultAttemptCodeFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "muster-mirror", AttemptCodeFileName)
}

// AskLastRunFileName is the time `muster-mirror ask` last ran (internal/askq
// RecordRun), in muster-mirror's state directory: `muster doctor` reads it to
// confirm a hook that wraps `muster-mirror ask` really runs it.
const AskLastRunFileName = "ask-last-run"

// AskLastRunFile is $XDG_STATE_HOME/muster-mirror/ask-last-run, else
// <home>/.local/state/muster-mirror/ask-last-run (the state directory
// muster-mirror's agent-spawn log already uses, on every OS). "" when
// XDG_STATE_HOME is unset and home is "". The hook and the doctor each pass
// their own environment and home, so a hook run with another XDG_STATE_HOME
// than the doctor's shell writes where the doctor does not look.
func AskLastRunFile(getenv func(string) string, home string) string {
	if d := getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "muster-mirror", AskLastRunFileName)
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "state", "muster-mirror", AskLastRunFileName)
}

// CodexHookDir is where Codex's hook (`muster-mirror codex-hook`) and the running
// muster-mirror meet: a directory beside record, the hook settings that process wrote
// (MUSTER_MIRROR_HOOK_CONFIG, else ~/.muster/mirror-hook.json), one per record.
func CodexHookDir(record string) string { return strings.TrimSuffix(record, ".json") + "-codex" }

// CodexHookSocket is the socket muster-mirror answers the hook on, in that directory.
func CodexHookSocket(dir string) string { return filepath.Join(dir, "hook.sock") }
