package server

import (
	"context"
	"log"
	"strings"
	"sync/atomic"
	"time"
)

// A claude-code pod's commits need an author: `git commit` refuses with
// "Author identity unknown" otherwise, and an agent cannot fix that by itself
// without inventing one. ccd sets the pod's global git identity at seed time
// from the agent's name (cmd/ccd/gitidentity.go); this is the EMAIL half when
// the deployment has a GitHub App: the App's bot noreply address,
// `<slug>[bot]@users.noreply.github.com` — the same form muster's officer tags
// are signed with (officership gates.go). With no App, or until its slug has
// been read, there is none and ccd uses an address under a reserved,
// non-routable domain. Neither ever names a person.

// gitBotEmailRetry is how long gitBotEmail waits after a failed slug read
// before the next one.
const gitBotEmailRetry = 5 * time.Minute

// gitBotEmail returns the provisioner's git-author-email source
// (agentprovision.UseGitAuthorEmail) for an App whose slug slug reads. The
// slug is read in the BACKGROUND — a boot that waits on GitHub is a boot
// GitHub's outage can stop — and retried every gitBotEmailRetry until it is
// read or ctx ends. Until then the source answers "" (ccd's fallback).
func gitBotEmail(ctx context.Context, slug func(context.Context) (string, error), logger *log.Logger) func() string {
	var v atomic.Value
	v.Store("")
	go func() {
		for {
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			s, err := slug(rctx)
			cancel()
			if email := botNoreplyEmail(s); err == nil && email != "" {
				v.Store(email)
				return
			}
			logger.Printf("github app: could not read the App's slug for agents' git author email (%v); "+
				"pods started meanwhile use ccd's fallback address; retrying in %s", err, gitBotEmailRetry)
			select {
			case <-ctx.Done():
				return
			case <-time.After(gitBotEmailRetry):
			}
		}
	}()
	return func() string { return v.Load().(string) }
}

// botNoreplyEmail is a GitHub App's bot noreply address for slug, or "" for a
// slug that cannot be one (empty, or carrying anything but [A-Za-z0-9-]).
func botNoreplyEmail(slug string) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ""
	}
	for _, r := range slug {
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return ""
		}
	}
	return slug + "[bot]@users.noreply.github.com"
}
