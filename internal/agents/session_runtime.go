package agents

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/ZacxDev/muster/internal/openaiprice"
)

// A CHAT SESSION'S RUNTIME AND MODEL (migration 0030).
//
// A claude-code chief's ccd runs more than one Claude Code CLI. A session is
// tagged with its runtime, and a model, when it is created, and both are fixed
// for its life (a database trigger refuses a change). muster routes each turn by
// the tag (internal/api's sessionRoute).
//
//	SessionRuntimeLegacy     ""            the agent's own kind; for a claude-code
//	                                       agent, the ONE CLI ccd has always run.
//	                                       Every session that existed before 0030.
//	SessionRuntimeClaudeCode "claude-code" a CLI of its own in ccd, started with
//	                                       --model when Model is set.
//	SessionRuntimeOpencode   "opencode"    an opencode server of its own in ccd
//	                                       (migration 0184) on an OpenRouter
//	                                       model ("openrouter/<id>", always set),
//	                                       reached through muster's LLM proxy:
//	                                       no provider key enters the pod.
//	SessionRuntimeCodex      "codex"       Codex, started by ccd for each turn
//	                                       (migration 0269), on an OpenAI model
//	                                       with a price (internal/openaiprice),
//	                                       reached the same way
//	                                       (docs/codex-containers.md).
//
// ⚠ THE COLUMN STILL ADMITS "gateway": a second runtime, run beside ccd in the
// chief's pod, was offered here until it was removed with no session ever
// started on it. A row carrying it routes as legacy.
const (
	SessionRuntimeLegacy     = ""
	SessionRuntimeClaudeCode = KindClaudeCode
	SessionRuntimeOpencode   = "opencode"
	SessionRuntimeCodex      = "codex"
)

// SessionRuntimes is every explicit runtime, in the order a picker shows them.
var SessionRuntimes = []string{SessionRuntimeClaudeCode, SessionRuntimeOpencode, SessionRuntimeCodex}

// SessionRuntimeLabel is what the session list and the picker show.
func SessionRuntimeLabel(runtime string) string {
	switch runtime {
	case SessionRuntimeClaudeCode:
		return "Claude Code"
	case SessionRuntimeOpencode:
		return "OpenRouter"
	case SessionRuntimeCodex:
		return "Codex"
	}
	return "Default"
}

// OnClaude reports whether a session on runtime runs in Claude Code, on a Claude
// account: only its failures say anything about that account.
func OnClaude(runtime string) bool {
	return runtime != SessionRuntimeOpencode && runtime != SessionRuntimeCodex
}

// RunsCodex reports whether an agent of kind on model runs Codex in its container, and no
// Claude Code: THE rule, for an agent's row. It is a claude-code agent (the same image and
// supervisor) whose model is one muster has an OpenAI price for. An officer's instance
// goes by its officer instead (officers.Officer.CodexModel).
func RunsCodex(kind, model string) bool {
	_, priced := openaiprice.Lookup(model)
	return priced && ResolveKind(kind) == KindClaudeCode
}

// SessionModelLabel is how a session's stored model is shown on the session
// strip and list: an OpenRouter model's catalogue id without the route
// prefix ("deepseek/deepseek-v4.1-flash"), any other model as stored.
func SessionModelLabel(model string) string {
	if SessionOnOpenRouter(model) {
		return strings.TrimPrefix(model, OpenRouterModelPrefix)
	}
	return model
}

// claudeModelPattern is what a Claude Code session's model may be: an alias
// ("opus", "sonnet", "haiku") or a full model id, optionally with the CLI's
// "[1m]" context suffix. It is argv to the CLI (`--model <it>`), so it is a
// closed character set rather than "anything non-empty"; ccd checks the same
// set again before it starts a CLI.
var claudeModelPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,79}(\[1m\])?$`)

// ClaudeCodeModels are the models the picker offers for a Claude Code session.
// Aliases, so a model release does not need a muster release; any id matching
// the pattern above is accepted from the API as well.
var ClaudeCodeModels = []string{"opus", "sonnet", "haiku"}

// ClaudePoolDispatchModel is the model the cluster dispatch card's Claude
// choice pins on the agent it starts (ClaudePoolDispatchLabel): Claude Code
// on the pool's accounts, its pod's primary session on this model
// (podagent.EnvModel). A full id, not the "opus" alias, so the choice runs
// the model it is labelled with.
const ClaudePoolDispatchModel = "claude-opus-5-5"

// ClaudePoolDispatchLabel is that choice as the owner reads it.
const ClaudePoolDispatchLabel = "Claude Opus 5.5 (Claude pool)"

// DispatchClaudeModel reports whether m may be pinned on a DISPATCHED
// claude-code agent: one of ClaudeCodeModels or ClaudePoolDispatchModel, and
// nothing else. A claude-code dispatch with no model keeps the account's
// default, as it always did.
func DispatchClaudeModel(m string) bool {
	if m == ClaudePoolDispatchModel {
		return true
	}
	for _, c := range ClaudeCodeModels {
		if m == c {
			return true
		}
	}
	return false
}

// ClaudeContextWindow is the context window, in tokens, of a Claude model as
// muster names one — an alias (opus, sonnet, haiku) or a claude-* id — and 0
// for any other (a claude-code chief on its CLI's unknown default included)
// model: 1,000,000 with the CLI's "[1m]" suffix, else 200,000, the window
// every current Claude model has by default.
//
// ⚠ IT IS A TABLE OF MUSTER'S, NOT A READING, AND IT IS THE FALLBACK: a turn
// whose ccd reported the window its CLI ran on (the CLI's status line, cmd/ccd
// statusline.go) is measured against that (internal/api contextWindow). This
// is what a turn without one — an older ccd, a CLI whose status line never ran
// — is measured against. A model released with a different default window
// needs this changed.
func ClaudeContextWindow(model string) int64 {
	m := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(m, "anthropic/") {
		m = strings.TrimPrefix(m, "anthropic/")
	}
	long := strings.HasSuffix(m, "[1m]")
	m = strings.TrimSuffix(m, "[1m]")
	switch {
	case m == "opus", m == "sonnet", m == "haiku", strings.HasPrefix(m, "claude-"):
	default:
		return 0
	}
	if long {
		return 1_000_000
	}
	return 200_000
}

// OpencodeContextWindow is the context window, in tokens, an opencode
// session's one model is declared with in the config ccd generates for it
// (cmd/ccd opencode.go): opencode compacts the conversation there, whatever
// the model's own window. THE ONE HOME of the number: ccd declares it, and the
// chief chat's context chip measures an opencode session against it
// (internal/api contextWindow).
const OpencodeContextWindow int64 = 128_000

// ValidateSessionRuntime checks an explicit (runtime, model) pair a caller asks
// a new session to carry, and returns the model as it will be stored.
func ValidateSessionRuntime(runtime, model string) (string, error) {
	model = strings.TrimSpace(model)
	switch runtime {
	case SessionRuntimeClaudeCode:
		if model != "" && !claudeModelPattern.MatchString(model) {
			return "", fmt.Errorf("%q is not a Claude model (an alias such as opus, sonnet or haiku, or a model id)", model)
		}
	case SessionRuntimeOpencode:
		// 🔴 SHAPE ONLY. That the model is in OpenRouter's catalogue is the API
		// door's check (internal/api ResolveChiefSessionModel), made before
		// this one; this is the store's last word, and ccd checks the same set
		// again (cmd/ccd opencodeModelPattern) before the model reaches the
		// config it generates.
		if !openRouterModelPattern.MatchString(model) {
			return "", fmt.Errorf("%q is not an OpenRouter model as muster stores one (openrouter/<catalogue id>); "+
				"an opencode session always names its model", model)
		}
	case SessionRuntimeCodex:
		// 🔴 ONLY A MODEL WITH A PRICE: any other could not be kept to a limit.
		if _, ok := openaiprice.Lookup(model); !ok {
			return "", fmt.Errorf("%q is not a model Codex can use here: muster does not know what it costs", model)
		}
	default:
		return "", fmt.Errorf("runtime %q is not one a session can be started on (want %s)", runtime, strings.Join(SessionRuntimes, " or "))
	}
	return model, nil
}

// openRouterModelPattern is what an opencode session's stored model may be:
// "openrouter/" and a catalogue id of one to three path segments in a closed
// character set (OpenRouter's ids are vendor/model[:variant]; an id
// OpenRouter owns, "openrouter/auto", is stored as itself). It ends up in a
// JSON config ccd generates, so it is a closed set rather than "anything
// with the prefix". cmd/ccd compiles the same source (opencodeModelPattern).
var openRouterModelPattern = regexp.MustCompile(OpenRouterModelPatternSource)

// OpenRouterModelPatternSource is openRouterModelPattern's source, exported
// for the test that pins ccd's copy to it.
const OpenRouterModelPatternSource = `^openrouter/[A-Za-z0-9][A-Za-z0-9._:~-]{0,99}(/[A-Za-z0-9][A-Za-z0-9._:~-]{0,99}){0,2}$`

// OpenRouterModelPrefix is the route prefix of a model muster reaches through
// OpenRouter: "openrouter/<catalogue id>" (the form every model check stores).
const OpenRouterModelPrefix = "openrouter/"

// SessionOnOpenRouter reports whether a chat session whose stored model is
// model runs on OpenRouter: THE predicate the LLM proxy's chief-session door
// asks (internal/api chief_session_llm.go) before it spends the chief
// sessions' OpenRouter key on a session. A Claude session's model (an alias
// or a claude-* id, claudeModelPattern: no "/") and a session with no model
// never pass.
func SessionOnOpenRouter(model string) bool {
	return strings.HasPrefix(model, OpenRouterModelPrefix) && len(model) > len(OpenRouterModelPrefix)
}

// SessionRuntimeStore is the part of the session store migration 0030 added.
// PGStore implements it; it is a separate interface so the many fakes of
// [Store] do not each grow three methods, and a caller asserts it and falls
// back to the pre-0030 behaviour when the store lacks it.
type SessionRuntimeStore interface {
	// CreateSessionOn opens a new session on an explicit runtime and model
	// (ValidateSessionRuntime first). It is never the default.
	CreateSessionOn(ctx context.Context, agentID int64, agentName, runtime, model string) (ChatSession, error)
	// DefaultSession returns the agent's default session, electing one when it
	// has none: its legacy-key session, else its oldest, else a new legacy one.
	// The election and an existing default are the same row for every caller
	// (a partial unique index allows one).
	DefaultSession(ctx context.Context, agentID int64, agentName string) (ChatSession, error)
	// SetDefaultSession makes sessionID — which must be agentID's — the agent's
	// default, in one transaction with clearing the previous one.
	SetDefaultSession(ctx context.Context, agentID, sessionID int64) error
	// SessionByKey loads the agent's session with this session key.
	SessionByKey(ctx context.Context, agentID int64, sessionKey string) (ChatSession, error)
}
