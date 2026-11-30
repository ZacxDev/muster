package credentials

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ccpool"
)

// Personal is what [Plane] reads from the per-owner store ([PGStore]).
type Personal interface {
	ClaudeTokens(ctx context.Context, owner int64) (map[string]string, error)
	OpenRouterKey(ctx context.Context, owner int64) (string, bool, error)
	HasOpenRouterKey(ctx context.Context, owner int64) (bool, error)
}

// RoleReader reads a user's role (internal/users.PGStore.Role) and the
// lowest-id enabled admin (internal/users.PGStore.FirstAdmin: the server
// pool's marks owner, [Plane.EnvPoolOwner]).
type RoleReader interface {
	Role(ctx context.Context, id int64) (authz.Role, error)
	FirstAdmin(ctx context.Context) (int64, error)
}

// The messages a member sees for a kind they have no credential for. One
// spelling each, shared by the dispatch form, the refusal and the tests.
const (
	NeedClaude     = "Add your Claude setup token in Account → Your AI accounts to use Claude Code agents."
	NeedOpenRouter = "Add your OpenRouter key in Account → Your AI accounts to use Standard agents."
	// TeamNoGateway is a team's gateway-kind refusal (team sharing phase 4):
	// a team's agents are Claude Code agents on the server pool.
	TeamNoGateway = "A team's agents are Claude Code agents; Standard agents are not available to a team."
	// TeamPoolNotConfigured is a LISTED team's claude-code refusal when the
	// server has no Claude pool (EnvClaude nil): the team is on the server
	// pool, and the pool has no accounts to lend.
	TeamPoolNotConfigured = "This team is listed on the server pool, but this server has no Claude pool configured."
)

// Plane decides whose model-provider credentials an OWNER's agents run on.
//
// 🔴 [Plane.usesEnvironment] IS THE ONE PREDICATE, AND EVERY QUESTION GOES
// THROUGH IT: which Claude accounts the dispatch form lists, which account a
// dispatch may select, which token a pod is built with, which OpenRouter key a
// gateway pod gets, and whether a kind is available at all. An admin uses the
// environment (the pool and MUSTER_AGENT_OPENROUTER_KEY); anyone else uses ONLY
// what they entered — and when they entered nothing, the answer is a refusal,
// never the environment's. A second copy of this decision (one in the api,
// one in the provisioner) is how a member's dispatch would one day list only
// their own accounts while their pod was built from the admin's.
type Plane struct {
	// EnvClaude is the environment pool (nil: the claude-code kind is off).
	EnvClaude ccpool.Source
	// EnvOpenRouterKey is MUSTER_AGENT_OPENROUTER_KEY ("" is today's
	// admin behaviour: a gateway pod with no key placed).
	EnvOpenRouterKey string
	// Personal is the per-owner store (nil: none configured — every member
	// then has no credential).
	Personal Personal
	// Roles reads an owner's role. nil: user 1 is admin, everyone else a
	// member (the seeded row, as internal/api's roleOf does with no store).
	Roles RoleReader
	// TeamsOnServerPool is MUSTER_TEAMS_ON_SERVER_POOL (team sharing phase 4,
	// slice 4.5): the TEAMS whose Claude Code agents run on the environment's
	// pool (EnvClaude), as an admin's do. internal/cmd/server refuses to boot
	// when an id in it is a person or names nobody, so every key is a team.
	// It lends the pool ONLY: a listed team gets no OpenRouter key (gateway
	// agents are not team agents), and an unlisted team gets nothing at all.
	TeamsOnServerPool map[int64]bool
	Logger            *log.Logger
}

var _ ccpool.Source = (*Plane)(nil)

// usesEnvironment reports whether owner's agents run on the ENVIRONMENT's
// credentials — true exactly for an admin.
//
// 🔴 IT READS THE ROLE UNDER authz.System (a System-ledger site): the pod-spec
// path runs for an agent's owner from loops with no principal, and a member's
// principal cannot read the role of anyone but itself. It reads one column of
// one row and returns one boolean.
//
// 🔴 EVERY FAILURE IS "NO", NEVER "YES". A read error, a missing row or an
// unknown role means the member's own credentials — a wrong "yes" builds a
// member's pod with the operator's subscription; a wrong "no" refuses a
// dispatch with a message saying why.
func (p *Plane) usesEnvironment(ctx context.Context, owner int64) bool {
	if owner <= 0 {
		return false
	}
	if p.Roles == nil {
		return owner == authz.OperatorUserID
	}
	r, err := p.Roles.Role(authz.System(ctx), owner)
	if err != nil {
		if p.Logger != nil {
			p.Logger.Printf("credentials: reading user %d's role: %v (using their own credentials)", owner, err)
		}
		return false
	}
	return r == authz.RoleAdmin
}

// UsesEnvironment is [Plane.usesEnvironment] for the credentials page, which
// tells an admin where their credentials come from.
func (p *Plane) UsesEnvironment(ctx context.Context, owner int64) bool {
	return p.usesEnvironment(ctx, owner)
}

// onServerPool reports whether owner is a team an admin listed in
// MUSTER_TEAMS_ON_SERVER_POOL: its Claude accounts are the environment's pool.
// It answers for the Claude pool alone ([Plane.Accounts], [Plane.Unavailable]'s
// claude-code arm), never for the OpenRouter key.
func (p *Plane) onServerPool(owner int64) bool {
	return owner > 0 && p.TeamsOnServerPool[owner]
}

// onEnvironmentPool reports whether owner's Claude accounts are the
// environment's pool: an admin's, or a team's listed on the server pool. ONE
// predicate for [Plane.Accounts] and [Plane.MarksOwner], so the accounts an
// owner runs on and the marks it reads can never come from two answers.
func (p *Plane) onEnvironmentPool(ctx context.Context, owner int64) bool {
	return p.onServerPool(owner) || p.usesEnvironment(ctx, owner)
}

var _ ccpool.SharedAccounts = (*Plane)(nil)

// MarksOwner implements [ccpool.SharedAccounts]: every owner on the
// environment's pool shares its accounts, so their rate-limit and auth-failure
// marks are kept once, under [Plane.EnvPoolOwner] — the owner the usage poller
// reads and clears them as (internal/ccusage PoolOwned). A member's own
// accounts are theirs, and so are their marks (false).
//
// No pool owner (its read failed): false, so each owner keeps its own marks —
// unshared for a moment, never filed under somebody's personal accounts.
func (p *Plane) MarksOwner(ctx context.Context, owner int64) (int64, bool) {
	if p.EnvClaude == nil || !p.onEnvironmentPool(ctx, owner) {
		return 0, false
	}
	return p.EnvPoolOwner(ctx)
}

// EnvPoolOwner is the ONE answer to "whose id is the environment pool's shared
// account state kept under": the pool's rate-limit and auth-failure marks
// ([Plane.MarksOwner]) and the usage poller's readings, which also reads and
// clears those marks as this owner (the poller reads it off the plane,
// ccusage.PoolOwned). It is the lowest-id enabled admin.
//
// 🔴 NOT authz.OperatorUserID. Marks are keyed (owner, account name), and user
// 1 is a person who can be demoted: a fixed owner of 1 then filed every
// admin's and listed team's pool marks under user 1's PERSONAL accounts of the
// same name, steering user 1's own dispatches (and theirs steered the pool).
// An admin's own accounts ARE the pool, so an admin's id holds no personal
// marks to collide with.
//
// With no Roles (no database) it is user 1, as [Plane.usesEnvironment]
// answers then. A read error is false: no owner, nothing shared.
func (p *Plane) EnvPoolOwner(ctx context.Context) (int64, bool) {
	if p.Roles == nil {
		return authz.OperatorUserID, true
	}
	id, err := p.Roles.FirstAdmin(ctx)
	if err != nil || id <= 0 {
		if p.Logger != nil {
			p.Logger.Printf("credentials: reading the server pool's owner (the first enabled admin): %d, %v (pool marks not shared)", id, err)
		}
		return 0, false
	}
	return id, true
}

// Accounts implements [ccpool.Source]: owner's Claude accounts.
func (p *Plane) Accounts(ctx context.Context, owner int64) (map[string]string, error) {
	if p.onEnvironmentPool(ctx, owner) {
		if p.EnvClaude == nil {
			return map[string]string{}, nil
		}
		return p.EnvClaude.Accounts(ctx, owner)
	}
	if p.Personal == nil {
		return map[string]string{}, nil
	}
	return p.Personal.ClaudeTokens(ctx, owner)
}

// OpenRouterKey is the key owner's gateway pods are given. For a member with
// no key it is [ErrNoCredential] — never the environment's.
func (p *Plane) OpenRouterKey(ctx context.Context, owner int64) (string, error) {
	if p.usesEnvironment(ctx, owner) {
		return p.EnvOpenRouterKey, nil
	}
	if p.Personal == nil {
		return "", fmt.Errorf("%w: %s", ErrNoCredential, NeedOpenRouter)
	}
	key, ok, err := p.Personal.OpenRouterKey(ctx, owner)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrNoCredential, NeedOpenRouter)
	}
	return key, nil
}

// Unavailable returns, for each of kinds owner may NOT use for want of a
// credential, the sentence that says what to add. A kind absent from the map
// is available.
func (p *Plane) Unavailable(ctx context.Context, owner int64, kinds []string) map[string]string {
	out := map[string]string{}
	if p.usesEnvironment(ctx, owner) {
		return out
	}
	pool := p.onServerPool(owner)
	for _, k := range kinds {
		switch {
		case pool && k == agents.KindGateway:
			// A listed team is lent the Claude pool, not the OpenRouter key.
			out[k] = TeamNoGateway
		case pool && k == agents.KindClaudeCode && p.EnvClaude == nil:
			// Listed, but there is no pool to lend: NeedClaude ("add your
			// setup token") is not something a team can do.
			out[k] = TeamPoolNotConfigured
		case k == agents.KindClaudeCode:
			acc, err := p.Accounts(ctx, owner)
			if err != nil || len(acc) == 0 {
				out[k] = NeedClaude
			}
		case k == agents.KindGateway:
			// It runs on the OpenRouter key.
			ok := false
			if p.Personal != nil {
				var err error
				ok, err = p.Personal.HasOpenRouterKey(ctx, owner)
				ok = ok && err == nil
			}
			if !ok {
				out[k] = NeedOpenRouter
			}
		}
	}
	return out
}

// IsNoCredential reports whether err is a missing-credential refusal.
func IsNoCredential(err error) bool { return errors.Is(err, ErrNoCredential) }
