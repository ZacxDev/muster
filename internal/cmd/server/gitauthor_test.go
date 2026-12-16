package server

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/api"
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
	if d := recvOne(t, waits, "refresh wait"); d != 6*time.Hour {
		t.Fatalf("after a read it waits %s, want 6h", d)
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
	if d := recvOne(t, waits, "retry wait"); d != 5*time.Minute {
		t.Fatalf("after a failed read it waits %s, want 5m", d)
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

// TestAFailedReReadKeepsTheLastGoodAddress: once the id-prefixed address is
// held, a re-read whose bot user id fails (and one whose slug fails) stores
// nothing — the id-less form never replaces it — and retries after 5m; the
// next complete read stores again.
func TestAFailedReReadKeepsTheLastGoodAddress(t *testing.T) {
	app := &fakeBot{slug: "fixture-app", id: 4242}
	waits, tick, stored := botLoop(t, app)
	if got := recvOne(t, stored, "first address"); got != "4242+fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("first address %q", got)
	}
	recvOne(t, waits, "refresh wait")
	app.mu.Lock()
	app.idErr = errors.New("rate limited")
	app.mu.Unlock()
	tick <- time.Time{}
	if d := recvOne(t, waits, "retry wait after a partial read"); d != 5*time.Minute {
		t.Fatalf("after a partial re-read it waits %s, want 5m", d)
	}
	select {
	case s := <-stored:
		t.Fatalf("a partial re-read replaced the held address with %q", s)
	default:
	}
	app.mu.Lock()
	app.idErr = nil
	app.mu.Unlock()
	tick <- time.Time{}
	if got := recvOne(t, stored, "address after recovery"); got != "4242+fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("after recovery %q", got)
	}
}

// podFactsProv records what wireAgentPodFacts hands the provisioner.
type podFactsProv struct {
	mu     sync.Mutex
	source func() string
}

func (p *podFactsProv) UseGitAuthorEmail(f func() string) { p.mu.Lock(); p.source = f; p.mu.Unlock() }
func (p *podFactsProv) PoolEgressLocked(a agents.Agent) bool {
	return a.WorkerPool == "locked-pool"
}

// TestWireAgentPodFactsWiresBoth: with an App, the provisioner's git author
// source answers the App's bot address; the extensions' PoolEgressLocked is
// the provisioner's own (it answers as the provisioner does, for a locked
// pool and another). Without an App no email source is wired, and the egress
// fact still is. Each wiring line, deleted, fails here.
func TestWireAgentPodFactsWiresBoth(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logger := log.New(io.Discard, "", 0)

	var ext api.Extensions
	prov := &podFactsProv{}
	wireAgentPodFacts(ctx, &ext, prov, &fakeBot{slug: "fixture-app", id: 31}, logger)
	prov.mu.Lock()
	src := prov.source
	prov.mu.Unlock()
	if src == nil {
		t.Fatal("no git author email source was handed to the provisioner")
	}
	deadline := time.Now().Add(10 * time.Second) // a failure backstop
	for src() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := src(); got != "31+fixture-app[bot]@users.noreply.github.com" {
		t.Fatalf("the wired source answers %q", got)
	}
	if ext.PoolEgressLocked == nil {
		t.Fatal("Extensions.PoolEgressLocked was not wired")
	}
	if !ext.PoolEgressLocked(agents.Agent{WorkerPool: "locked-pool"}) || ext.PoolEgressLocked(agents.Agent{WorkerPool: "open-pool"}) {
		t.Fatal("Extensions.PoolEgressLocked does not answer as the provisioner does")
	}

	var noApp api.Extensions
	bare := &podFactsProv{}
	wireAgentPodFacts(ctx, &noApp, bare, nil, logger)
	if bare.source != nil {
		t.Fatal("without an App, an email source was wired")
	}
	if noApp.PoolEgressLocked == nil {
		t.Fatal("without an App, Extensions.PoolEgressLocked was not wired")
	}
}

// TestBuildAppCallsWireAgentPodFactsOnce: buildApp — the assembly no unit test
// above runs — calls wireAgentPodFacts exactly once, so the wirings
// TestWireAgentPodFactsWiresBoth pins are the ones a booted server has. A
// STRUCTURAL guard on the call (parsed, not grepped): the behaviour behind it
// is TestWireAgentPodFactsWiresBoth's.
func TestBuildAppCallsWireAgentPodFactsOnce(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "buildApp" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "wireAgentPodFacts" {
					calls++
				}
			}
			return true
		})
	}
	if calls != 1 {
		t.Fatalf("buildApp calls wireAgentPodFacts %d time(s), want exactly 1", calls)
	}
}
