package server

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/codexspend"
)

// CODEX IN MUSTER'S CONTAINERS (docs/codex-containers.md): one switch,
// MUSTER_CODEX_CONTAINERS=1, and the key it spends on.
//
// 🔴 THE KEY ALONE TURNS NOTHING ON, AND A SETTING NOTHING READS IS REFUSED: either would
// be a door that spends money, or a limit, that its owner believes to be other than it is.

const (
	envCodexContainers = "MUSTER_CODEX_CONTAINERS"
	envCodexOpenAIKey  = "MUSTER_CODEX_OPENAI_API_KEY"
	envCodexDailyUSD   = "MUSTER_CODEX_DAILY_USD"
	envCodexChatUSD    = "MUSTER_CODEX_CHAT_USD"
)

type codexContainersConfig struct {
	On     bool
	Key    string
	Limits codexspend.Limits
}

func (c *config) applyCodexContainers(getenv func(string) string) error {
	get := func(name string) string { return strings.TrimSpace(getenv(name)) }
	sw := get(envCodexContainers)
	switch sw {
	case "", "0":
		for _, name := range []string{envCodexOpenAIKey, envCodexDailyUSD, envCodexChatUSD} {
			if get(name) != "" {
				return fmt.Errorf("%s is set but %s is not 1, so nothing reads it: set %s=1 to let chats run in Codex, or unset it",
					name, envCodexContainers, envCodexContainers)
			}
		}
		return nil
	case "1":
	default:
		return fmt.Errorf("invalid %s %q: 1 (on) or unset", envCodexContainers, sw)
	}
	cc := codexContainersConfig{On: true, Key: get(envCodexOpenAIKey), Limits: codexspend.Limits{DailyUSD: api.DefaultCodexDailyUSD}}
	if cc.Key == "" {
		return fmt.Errorf("%s=1 runs Codex on an OpenAI API key, billed by use, and %s is unset: set it, or unset %s",
			envCodexContainers, envCodexOpenAIKey, envCodexContainers)
	}
	for _, l := range []struct {
		name string
		to   *float64
	}{{envCodexDailyUSD, &cc.Limits.DailyUSD}, {envCodexChatUSD, &cc.Limits.SessionUSD}} {
		if v := get(l.name); v != "" {
			usd, err := positiveUSD(v)
			if err != nil {
				return fmt.Errorf("invalid %s %q: %v", l.name, v, err)
			}
			*l.to = usd
		}
	}
	c.CodexContainers = cc
	return nil
}

// enableCodexContainers opens the doors (api.EnableCodexContainers).
func enableCodexContainers(srv *api.Server, c codexContainersConfig, pool *pgxpool.Pool) error {
	err := errors.New("its spending is kept in the database, and this server has none")
	if pool != nil {
		err = srv.EnableCodexContainers(api.CodexContainers{Key: c.Key, Limits: c.Limits, Store: codexspend.New(pool)})
	}
	if err != nil {
		return fmt.Errorf("%s=1: %w", envCodexContainers, err)
	}
	return nil
}
