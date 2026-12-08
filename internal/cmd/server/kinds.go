package server

import (
	"context"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/credentials"
)

// kindSet implements api.AgentKinds over the configured kinds, the claude-code
// account pool (nil when that kind is not enabled) and the credential plane.
//
// 🔴 EVERY ANSWER IS FOR AN OWNER, AND COMES FROM THE PLANE. The pool's Source
// IS the plane, so the names listed, the account selected and the token a pod
// later gets are one decision about one owner.
type kindSet struct {
	kinds []string
	pool  *ccpool.Pool
	plane *credentials.Plane
}

// The chief replacement refuses a dead account only through this optional
// interface; losing it here would silently drop that refusal.
var _ api.ClaudeAccountHealth = kindSet{}

// The chief on a machine moves to another Claude account only through this
// optional interface (api chief_limit_host.go).
var _ api.ChiefAccountSwitch = kindSet{}

// Enabled is in agents.Kinds order — gateway first — whatever order
// MUSTER_AGENT_KINDS was written in: the picker checks its first option, and
// the default must be the kind every deployment had before kinds existed.
func (k kindSet) Enabled() []string {
	on := map[string]bool{}
	for _, kind := range k.kinds {
		on[kind] = true
	}
	var out []string
	for _, kind := range agents.Kinds {
		if on[kind] {
			out = append(out, kind)
		}
	}
	return out
}

func (k kindSet) ClaudeAccounts(ctx context.Context, owner int64) ([]string, error) {
	if k.pool == nil {
		return nil, nil
	}
	return k.pool.Names(ctx, owner)
}

func (k kindSet) SelectClaudeAccount(ctx context.Context, owner int64, pin string) (string, error) {
	if k.pool == nil {
		return "", ccpool.ErrNoUsableAccount
	}
	return k.pool.Select(ctx, owner, pin)
}

// ClaudeAccountAuthFailure is api.ClaudeAccountHealth: ccpool's mark read for
// one account. With no pool there is no account to be healthy.
func (k kindSet) ClaudeAccountAuthFailure(ctx context.Context, owner int64, account string) (string, error) {
	if k.pool == nil {
		return "", ccpool.ErrNoUsableAccount
	}
	return k.pool.AuthFailure(ctx, owner, account)
}

// ClaudeAccountStates is api.AgentKinds': ccpool's marks for every one
// of owner's accounts, for the job API's worker-pool selection. With no pool
// there are no accounts.
func (k kindSet) ClaudeAccountStates(ctx context.Context, owner int64) (map[string]ccpool.AccountState, error) {
	if k.pool == nil {
		return nil, ccpool.ErrNoUsableAccount
	}
	return k.pool.States(ctx, owner)
}

func (k kindSet) Unavailable(ctx context.Context, owner int64) map[string]string {
	if k.plane == nil {
		return map[string]string{}
	}
	return k.plane.Unavailable(ctx, owner, k.Enabled())
}

// MarkClaudeLimit is api.ChiefAccountSwitch's: the chief on a machine hit
// owner's account's usage limit, recorded as a turn's usage limit is.
func (k kindSet) MarkClaudeLimit(ctx context.Context, owner int64, account, detail string) error {
	if k.pool == nil {
		return ccpool.ErrNoUsableAccount
	}
	return k.pool.MarkFailure(ctx, owner, account, ccpool.FailureRateLimited, detail)
}

// ClaudeFailoverTarget is api.ChiefAccountSwitch's: ccpool's failover choice
// over owner's accounts. With no pool there is none.
func (k kindSet) ClaudeFailoverTarget(ctx context.Context, owner int64, from string) (string, bool, error) {
	if k.pool == nil {
		return "", false, nil
	}
	return k.pool.FailoverTarget(ctx, owner, from)
}

// ClaudeAccountToken is api.ChiefAccountSwitch's: owner's account's token,
// for the chief on a machine to be started on. Never logged.
func (k kindSet) ClaudeAccountToken(ctx context.Context, owner int64, account string) (string, error) {
	if k.pool == nil {
		return "", ccpool.ErrNoUsableAccount
	}
	return k.pool.Token(ctx, owner, account)
}
