package server

import (
	"context"
	"log"
	"sync/atomic"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/officership"
)

// A claude-code pod's commits need an author: `git commit` refuses with
// "Author identity unknown" otherwise, and an agent cannot fix that by itself
// without inventing one. ccd sets the pod's global git identity at seed time
// from the agent's name (cmd/ccd/gitidentity.go); this is the EMAIL half when
// the deployment has a GitHub App: the App's bot noreply address
// (officership.BotNoreplyEmail, the one helper muster builds it with), in the
// id-prefixed form GitHub attributes to the bot account when the bot's user
// id can be read. With no App, or until its slug has been read, there is none
// and ccd uses an address under a reserved, non-routable domain. Neither ever
// names a person.

// botIdentity is what gitBotEmail reads off the GitHub App
// (githubapp.App.Slug, githubapp.App.BotUserID).
type botIdentity interface {
	Slug(ctx context.Context) (string, error)
	BotUserID(ctx context.Context, slug string) (int64, error)
}

const (
	// gitBotEmailRetry is how long gitBotEmail waits after a failed slug
	// read before the next one.
	gitBotEmailRetry = 5 * time.Minute
	// gitBotEmailRefresh is how long a read address is kept before it is read
	// again: the slug is not fixed (githubapp.App.Slug: "a renamed App
	// changes its slug"), so the address is re-derived, never cached for good.
	gitBotEmailRefresh = 6 * time.Hour
)

// gitBotEmail returns the provisioner's git-author-email source
// (agentprovision.UseGitAuthorEmail) for app. The address is read in the
// BACKGROUND — a boot that waits on GitHub is a boot GitHub's outage can stop
// — and re-read every gitBotEmailRefresh until ctx ends. Until the first read
// succeeds the source answers "" (ccd's fallback); a later failed re-read
// keeps the last address read.
func gitBotEmail(ctx context.Context, app botIdentity, logger *log.Logger) func() string {
	var v atomic.Value
	v.Store("")
	go runGitBotEmail(ctx, app, logger, time.After, func(s string) { v.Store(s) })
	return func() string { return v.Load().(string) }
}

// runGitBotEmail is gitBotEmail's loop, with its clock (after) and its store
// injected.
//
// 🔴 A FAILED RE-READ NEVER REPLACES A GOOD ADDRESS. A complete read (slug
// and bot user id) is stored and kept for gitBotEmailRefresh. A partial one
// (no id: the id-less form) is stored only while nothing has been — better
// than ccd's fallback — and retried after gitBotEmailRetry; once an address
// is held, a partial or failed read leaves it as it is.
func runGitBotEmail(ctx context.Context, app botIdentity, logger *log.Logger, after func(time.Duration) <-chan time.Time, store func(string)) {
	held := ""
	for {
		wait := gitBotEmailRetry
		email, complete := readGitBotEmail(ctx, app, logger)
		switch {
		case email != "" && complete:
			store(email)
			held, wait = email, gitBotEmailRefresh
		case email != "" && held == "":
			store(email)
			held = email
		}
		select {
		case <-ctx.Done():
			return
		case <-after(wait):
		}
	}
}

// readGitBotEmail is one read of the App's bot address: its slug (required:
// "" without it) and its bot user id (without which it is the id-less form,
// and complete is false).
func readGitBotEmail(ctx context.Context, app botIdentity, logger *log.Logger) (email string, complete bool) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	slug, err := app.Slug(rctx)
	if err != nil {
		logger.Printf("github app: could not read the App's slug for agents' git author email (%v); retrying in %s", err, gitBotEmailRetry)
		return "", false
	}
	id, err := app.BotUserID(rctx, slug)
	if err != nil {
		logger.Printf("github app: could not read the App's bot user id (%v); retrying in %s", err, gitBotEmailRetry)
		id = 0
	}
	email = officership.BotNoreplyEmail(slug, id)
	if email == "" {
		logger.Printf("github app: the App's slug %q cannot name its bot: agents' git author email stays ccd's fallback", slug)
	}
	return email, email != "" && id > 0
}

// agentPodFacts is what wireAgentPodFacts needs of the provisioner
// (agentprovision.Adapter).
type agentPodFacts interface {
	UseGitAuthorEmail(func() string)
	PoolEgressLocked(agents.Agent) bool
}

// wireAgentPodFacts hands buildApp's provisioner and extensions the two
// facts about claude-code pods this change adds: their git author email (the
// App's bot, when bot is non-nil: gitBotEmail) and which pods are
// egress-locked by their pool (api.Extensions.PoolEgressLocked, the
// toolchain note's audience). One function, so a test reaches both wirings.
func wireAgentPodFacts(ctx context.Context, ext *api.Extensions, prov agentPodFacts, bot botIdentity, logger *log.Logger) {
	if bot != nil {
		prov.UseGitAuthorEmail(gitBotEmail(ctx, bot, logger))
	}
	ext.PoolEgressLocked = prov.PoolEgressLocked
}
