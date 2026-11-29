// Command muster-memorelay relays cairn scope memos to a muster owner's dispatched agents, as a
// muster PLUGIN: it reads the live memos of the scopes those agents work on from a cairn memo
// listener, with ONE read-only credential, and hands each agent each memo once, as a turn muster
// delivers through the agent's own gateway (docs/memo-relay.md).
//
// # Why it is a plugin
//
// cairn is one deployment's own project; muster's core carries no feature specific to it. The
// relay talks to muster through the plugin API alone, with a plugin token whose one capability
// is `turns` (docs/plugins.md "Delivering a turn to an agent"): GET /plugin/v1/agents for the
// owner's agents that can take a turn now, each with the keys this plugin already delivered to
// it, and POST /plugin/v1/agents/{id}/turns for one turn. muster decides which agents are
// reachable (the token owner's own, running, claude-code), fences the turn as untrusted data,
// keeps the once-per-key record and its limits, and never shows the plugin a reply.
//
// # Why muster relays, instead of each agent asking
//
// cairn's memos reach a host session through a hook that runs cairn's client with the host's own
// credential. An agent pod has neither: no client, no credential, and a network policy that keeps
// it off private addresses. Putting a credential in every pod would also multiply the one hazard
// the listener has — it locks a PEER out for 15 minutes after 5 refused credentials in a minute,
// and behind a node's masquerade every pod on that node is one peer, the node's own host sessions
// included. One process holding one credential is one backoff for the whole fleet ([Listener]).
//
// # Which agents, and which scope
//
// The ones muster lists for the token, which are its owner's alone. An agent's scopes are derived,
// never configured per agent and never guessed: the repository the agent was dispatched for, else
// the repository its task names, through [ScopeForRepo] — and then through [ScopeMap], which may
// name a SET of scopes for one repository (cairn files memos under a clone's directory name,
// which need not be the repository's). An agent with no repository gets nothing.
//
// The wire contract (`GET /client/v1/memos`, the memo's field names) and the block shape were read
// from cairn at revision f283823: internal/memowire, internal/memo/block.go, predicates.go.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// The environment muster-memorelay reads (docs/configuration.md, "muster-memorelay").
const (
	envMusterURL   = "MUSTER_URL"
	envPluginToken = "PLUGIN_TOKEN"
	envMemoURL     = "MEMO_URL"
	envMemoToken   = "MEMO_TOKEN"
	envScopeMap    = "MEMO_SCOPE_MAP"
	envInterval    = "MEMO_INTERVAL"
)

// config is the process's configuration, read once at start.
type config struct {
	musterURL, pluginToken string
	memoURL, memoToken     string
	scopeMap               ScopeMap
	interval               time.Duration
}

// loadConfig reads and checks the configuration. Every refusal names the variable.
func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		musterURL:   strings.TrimRight(strings.TrimSpace(getenv(envMusterURL)), "/"),
		pluginToken: strings.TrimSpace(getenv(envPluginToken)),
		memoURL:     strings.TrimRight(strings.TrimSpace(getenv(envMemoURL)), "/"),
		memoToken:   strings.TrimSpace(getenv(envMemoToken)),
		interval:    DefaultInterval,
	}
	var missing []string
	for _, v := range []struct{ name, val string }{{envMusterURL, c.musterURL}, {envPluginToken, c.pluginToken},
		{envMemoURL, c.memoURL}, {envMemoToken, c.memoToken}} {
		if v.val == "" {
			missing = append(missing, v.name)
		}
	}
	if len(missing) > 0 {
		return config{}, fmt.Errorf("%s must be set", strings.Join(missing, ", "))
	}
	m, err := ParseScopeMap(strings.TrimSpace(getenv(envScopeMap)))
	if err != nil {
		return config{}, fmt.Errorf("invalid %s: %w", envScopeMap, err)
	}
	c.scopeMap = m
	if raw := strings.TrimSpace(getenv(envInterval)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 30*time.Second || d > time.Hour {
			return config{}, fmt.Errorf("invalid %s %q: a duration from 30s to 1h", envInterval, raw)
		}
		c.interval = d
	}
	return c, nil
}

func main() {
	logger := log.New(os.Stderr, "", log.LstdFlags)
	if err := run(context.Background(), os.Getenv, logger); err != nil {
		logger.Printf("muster-memorelay: %v", err)
		os.Exit(1)
	}
}

// run builds the relay from the environment and runs it until a signal.
func run(ctx context.Context, getenv func(string) string, logger *log.Logger) error {
	if len(os.Args) > 1 && (os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help") {
		fmt.Fprintf(os.Stdout, "muster-memorelay relays cairn scope memos to a muster owner's agents, as a plugin.\n\n"+
			"Environment:\n  %s  muster's base URL\n  %s  a plugin token minted with Delivers turns\n"+
			"  %s  the cairn memo listener's base URL\n  %s  its read-only credential (read once, at start)\n"+
			"  %s  optional repo=scope[,scope…];… map\n  %s  optional, default %s\n\nSee docs/memo-relay.md.\n",
			envMusterURL, envPluginToken, envMemoURL, envMemoToken, envScopeMap, envInterval, DefaultInterval)
		return nil
	}
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	muster, err := NewMuster(cfg.musterURL, cfg.pluginToken, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", envMusterURL+"/"+envPluginToken, err)
	}
	listener, err := NewListener(cfg.memoURL, cfg.memoToken, time.Now)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", envMemoURL, err)
	}
	scopes := cfg.scopeMap.String()
	if scopes == "" {
		scopes = "unset — each repository reads the scope of its own name"
	}
	logger.Printf("muster-memorelay: ON — live cairn memos are read from %s every %s (ONE request at a time, none "+
		"for the first %s, and none for %s after a refused credential) and delivered once to each agent muster lists "+
		"for this plugin (%s) whose repository — its own, else its task's — names a scope, read through %s: %s",
		cfg.memoURL, cfg.interval, StartDelay, RefusedBackoff, cfg.musterURL, envScopeMap, scopes)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	NewRelay(muster, listener, cfg.scopeMap, logger).Run(ctx, cfg.interval)
	if errors.Is(ctx.Err(), context.Canceled) {
		logger.Printf("muster-memorelay: stopped")
	}
	return nil
}
