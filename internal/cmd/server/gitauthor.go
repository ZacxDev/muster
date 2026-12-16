package server

import (
	"context"
	"log"
	"sync/atomic"
	"time"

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
func runGitBotEmail(ctx context.Context, app botIdentity, logger *log.Logger, after func(time.Duration) <-chan time.Time, store func(string)) {
	for {
		wait := gitBotEmailRefresh
		if email, ok := readGitBotEmail(ctx, app, logger); ok {
			store(email)
		} else {
			wait = gitBotEmailRetry
		}
		select {
		case <-ctx.Done():
			return
		case <-after(wait):
		}
	}
}

// readGitBotEmail is one read of the App's bot address: its slug (required)
// and its bot user id (without which the id-less form is used).
func readGitBotEmail(ctx context.Context, app botIdentity, logger *log.Logger) (string, bool) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	slug, err := app.Slug(rctx)
	if err != nil {
		logger.Printf("github app: could not read the App's slug for agents' git author email (%v); retrying in %s", err, gitBotEmailRetry)
		return "", false
	}
	id, err := app.BotUserID(rctx, slug)
	if err != nil {
		logger.Printf("github app: could not read the App's bot user id (%v): agents' git author email is the id-less noreply form", err)
		id = 0
	}
	email := officership.BotNoreplyEmail(slug, id)
	if email == "" {
		logger.Printf("github app: the App's slug %q cannot name its bot: agents' git author email stays ccd's fallback", slug)
		return "", false
	}
	return email, true
}
