package server

import (
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"testing"
	"time"
)

// fakeBot is the App's identity as gitBotEmail reads it: a slug and a bot
// user id per read.
type fakeBot struct {
	mu      sync.Mutex
	slug    string
	slugErr error
	id      int64
	idErr   error
}

func (f *fakeBot) Slug(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slug, f.slugErr
}

func (f *fakeBot) BotUserID(_ context.Context, slug string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if slug != f.slug {
		return 0, errors.New("asked for another slug's bot")
	}
	return f.id, f.idErr
}

func (f *fakeBot) set(slug string, slugErr error, id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slug, f.slugErr, f.id = slug, slugErr, id
}

// botLoop runs runGitBotEmail with a clock the test drives: each wait is
// handed over on waits (its duration) and released by a send on tick; each
// stored address arrives on stored.
func botLoop(t *testing.T, app botIdentity) (waits chan time.Duration, tick chan time.Time, stored chan string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	waits, tick, stored = make(chan time.Duration, 1), make(chan time.Time), make(chan string, 4)
	after := func(d time.Duration) <-chan time.Time { waits <- d; return tick }
	go runGitBotEmail(ctx, app, log.New(io.Discard, "", 0), after, func(s string) { stored <- s })
	return waits, tick, stored
}

func recvOne[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(10 * time.Second): // a failure backstop, never the ordering
		t.Fatalf("no %s", what)
	}
	var zero T
	return zero
}

// TestTheGitBotEmailIsTheAppsAttributedAddressAndFollowsARename: the address
// is the id-prefixed noreply form of the App's bot, and it is read again
// after gitBotEmailRefresh, so a RENAMED App's new slug reaches the next pod
// (githubapp.App.Slug: "a renamed App changes its slug").
func TestTheGitBotEmailIsTheAppsAttributedAddressAndFollowsARename(t *testing.T) {
	app := &fakeBot{slug: "fixture-app", id: 4242}
	waits, tick, stored := botLoop(t, app)
	if got := recvOne(t, stored, "first address"); got != "4242+fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("first address %q", got)
	}
	if d := recvOne(t, waits, "refresh wait"); d != gitBotEmailRefresh {
		t.Fatalf("after a read it waits %s, want %s", d, gitBotEmailRefresh)
	}
	app.set("renamed-app", nil, 4242)
	tick <- time.Time{}
	if got := recvOne(t, stored, "address after the rename"); got != "4242+renamed-app[bot]@users.noreply.github.com" {
		t.Fatalf("after the rename %q", got)
	}
}

// TestTheGitBotEmailFallsBackWithoutAnIDAndRetriesWithoutASlug: no bot user
// id gives the id-less form; no slug stores nothing and retries after
// gitBotEmailRetry.
func TestTheGitBotEmailFallsBackWithoutAnIDAndRetriesWithoutASlug(t *testing.T) {
	_, _, stored := botLoop(t, &fakeBot{slug: "fixture-app", idErr: errors.New("rate limited")})
	if got := recvOne(t, stored, "id-less address"); got != "fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("without an id %q", got)
	}

	bad := &fakeBot{slugErr: errors.New("no route to GitHub")}
	waits, tick, stored := botLoop(t, bad)
	if d := recvOne(t, waits, "retry wait"); d != gitBotEmailRetry {
		t.Fatalf("after a failed read it waits %s, want %s", d, gitBotEmailRetry)
	}
	select {
	case s := <-stored:
		t.Fatalf("a failed read stored %q", s)
	default:
	}
	bad.set("fixture-app", nil, 7)
	tick <- time.Time{}
	if got := recvOne(t, stored, "address after the retry"); got != "7+fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("after the retry %q", got)
	}
}

// TestGitBotEmailAnswersEmptyUntilRead: the provisioner's source answers ""
// (ccd's fallback) before the first read lands, then the address.
func TestGitBotEmailAnswersEmptyUntilRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	src := gitBotEmail(ctx, blockingBot{release}, log.New(io.Discard, "", 0))
	if got := src(); got != "" {
		t.Fatalf("before the read the source answers %q", got)
	}
	close(release)
	deadline := time.Now().Add(10 * time.Second) // a failure backstop
	for src() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := src(); got != "9+fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("after the read the source answers %q", got)
	}
}

type blockingBot struct{ release chan struct{} }

func (b blockingBot) Slug(ctx context.Context) (string, error) {
	select {
	case <-b.release:
		return "fixture-app", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (blockingBot) BotUserID(context.Context, string) (int64, error) { return 9, nil }
