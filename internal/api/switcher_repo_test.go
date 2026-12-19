package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheDockAndPaletteNameTheRepositoryFleetListDoes: THE SEAM between the
// chief's fleet_list and the human UI. For the same sessions, the switcher's
// items (the dock draws its rows from them) and the sidebar's rows (the
// palette draws from them and from the pills) name each session's
// repository exactly as fleet_list's `repository` does with the digest off
// (no pull requests read) — one literal per session, asserted on all three
// surfaces, so a surface that reads another field, or skips the GitHub
// origin, disagrees with the others.
//
// Fixture: the labelled window's GitHub origin and its checkout folder name
// different repositories (the origin must win); the unlabelled window has a
// plain folder only ("2026": no GitHub origin, no pull requests), which is NO
// repository on every surface — no `repository` on its fleet_list row, no
// chip; the agent's repository is mixed-case (one spelling: lower).
//
// Red at the commit before the plain-folder rule: all three surfaces named
// the folder "2026" as the unlabelled window's repository.
func TestTheDockAndPaletteNameTheRepositoryFleetListDoes(t *testing.T) {
	s := fleetTasksServer(t)
	fm := s.ext.Mirror.(*fakeMirror)
	fm.repos = map[string]string{"@37": "hub-worktree-3", "@4": "2026"}
	fm.githubRepos = map[string]string{"@37": "Nimbus-Works/Cargo-Hub"}
	s.ext.Agents = repoChipAgents{listAgents{list: []agents.Agent{{ID: 7, OwnerID: 1, Name: "ag-wren", Status: agents.StatusRunning,
		Repo: "Bramble-Co/Ledgerd", CreatedAt: fleetTasksNow.Add(-10 * time.Hour)}}}}
	ctx := s.attentionPrincipal(context.Background(), 1)

	type want struct{ full, short string }
	byFleetID := map[string]want{
		focus.MirrorSubject(whereLabelledSID).String(): {"nimbus-works/cargo-hub", "cargo-hub"},
		focus.AgentSubject(7).String():                 {"bramble-co/ledgerd", "ledgerd"},
	}

	// fleet_list, the chief's surface.
	text := s.toolFleetList(ctx, `{"view":"full"}`)
	for id, w := range byFleetID {
		if !strings.Contains(text, `"id":"`+id+`"`) {
			t.Fatalf("instrument check FAILED: fleet_list has no row %s:\n%s", id, text)
		}
		if !strings.Contains(text, `"repository":"`+w.full+`"`) {
			t.Errorf("fleet_list: no row names %q:\n%s", w.full, text)
		}
	}
	// The plain folder's row: there, and with no repository.
	var list struct {
		Sessions []struct {
			ID         string  `json:"id"`
			Repository *string `json:"repository"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		t.Fatalf("fleet_list is not JSON: %v\n%s", err, text)
	}
	plain := focus.MirrorSubject(whereUnlabelledSID).String()
	found := false
	for _, r := range list.Sessions {
		if r.ID == plain {
			found = true
			if r.Repository != nil {
				t.Errorf("fleet_list: the plain folder's row names repository %q, want none", *r.Repository)
			}
		}
	}
	if !found {
		t.Fatalf("instrument check FAILED: fleet_list has no row %s:\n%s", plain, text)
	}

	// The switcher's items: what the dock draws.
	sw := s.switcher(ctx, ui.SwitcherCurrent{})
	if sw == nil {
		t.Fatal("instrument check FAILED: no switcher was built")
	}
	got := map[string]string{}
	for _, it := range sw.All {
		got[it.Code] = it.Repository
	}
	for code, w := range map[string]string{"mango:1": "nimbus-works/cargo-hub", "build:7": "", "ag-wren": "bramble-co/ledgerd"} {
		if got[code] != w {
			t.Errorf("the switcher's %s: repository %q, want %q (all: %v)", code, got[code], w, got)
		}
	}

	// The sidebar's rows: what the palette draws.
	rec := httptest.NewRecorder()
	s.handleNavAgents(rec, httptest.NewRequest("GET", ui.NavAgentsPath, nil).WithContext(ctx))
	body := rec.Body.String()
	for _, w := range byFleetID {
		if a := `data-switcher-repo="` + w.short + `" data-switcher-repo-full="` + w.full + `"`; !strings.Contains(body, a) {
			t.Errorf("the sidebar lacks %s:\n%s", a, body)
		}
	}
	i := strings.Index(body, `data-switcher-code="build:7"`)
	if i < 0 {
		t.Fatalf("instrument check FAILED: the sidebar has no build:7 row:\n%s", body)
	}
	row := body[i:]
	row = row[:strings.Index(row, ">")]
	if strings.Contains(row, "data-switcher-repo") {
		t.Errorf("the sidebar's build:7 (a plain folder) carries a repo chip:\n%s", row)
	}
}

// repoChipAgents is listAgents with the last-message read the sidebar's list
// makes (none recorded).
type repoChipAgents struct{ listAgents }

func (repoChipAgents) LastMessageByAgentIDs(context.Context, []int64) (map[int64]time.Time, error) {
	return nil, nil
}

// countingPRLister is prListerFake counting its reads.
type countingPRLister struct {
	prListerFake
	n *atomic.Int64
}

func (c countingPRLister) LatestSessionPRs(ctx context.Context, keys []string, per int) (map[string][]plugins.PRSession, error) {
	c.n.Add(1)
	return c.prListerFake.LatestSessionPRs(ctx, keys, per)
}

// digestRepoServer is repoAttributionServer (the digest on; the hub window
// whose newest 10 pull requests land mostly in example-org/billing; the
// ledger-api window tied with one elsewhere) with an agent store the sidebar
// can list and a lister that counts its reads.
func digestRepoServer(t *testing.T) (*Server, *atomic.Int64) {
	t.Helper()
	s := repoAttributionServer(t)
	s.ext.Agents = repoChipAgents{s.ext.Agents.(listAgents)}
	n := &atomic.Int64{}
	s.ext.PRSessions = countingPRLister{prListerFake: s.ext.PRSessions.(prListerFake), n: n}
	return s, n
}

// chipRepos is the switcher's items' repository by codename, and the
// sidebar's HTML.
func chipRepos(t *testing.T, s *Server, ctx context.Context) (map[string]string, string) {
	t.Helper()
	sw := s.switcher(ctx, ui.SwitcherCurrent{})
	if sw == nil {
		t.Fatal("instrument check FAILED: no switcher was built")
	}
	got := map[string]string{}
	for _, it := range sw.All {
		got[it.Code] = it.Repository
	}
	rec := httptest.NewRecorder()
	s.handleNavAgents(rec, httptest.NewRequest("GET", ui.NavAgentsPath, nil).WithContext(ctx))
	return got, rec.Body.String()
}

// TestWithTheDigestOnTheChipIsFleetListsPullRequestWeightedRepository: THE
// SEAM with the digest ON. After fleet_list has read the sessions' pull
// requests, the switcher's items and the sidebar's chips name what
// fleet_list named — the hub window's example-org/billing (where most of its
// newest 10 pull requests land), NOT the infra-hub checkout its window sits
// in; the ledger-api window's own repository on a tie — and the page renders
// make no read of their own: fleet_list's read filled the cache.
//
// Red before: the chip was the checkout's (example-org/infra-hub).
func TestWithTheDigestOnTheChipIsFleetListsPullRequestWeightedRepository(t *testing.T) {
	s, n := digestRepoServer(t)
	ctx := s.attentionPrincipal(context.Background(), 1)
	text := s.toolFleetList(ctx, `{"view":"full"}`)
	for _, w := range []string{`"repository":"example-org/billing"`, `"repository":"example-org/ledger-api"`} {
		if !strings.Contains(text, w) {
			t.Fatalf("instrument check FAILED: fleet_list lacks %s:\n%s", w, text)
		}
	}
	if strings.Contains(text, `"repository":"example-org/infra-hub"`) {
		t.Fatalf("instrument check FAILED: fleet_list named the hub's checkout:\n%s", text)
	}
	reads := n.Load()
	got, body := chipRepos(t, s, ctx)
	for code, w := range map[string]string{"mango:1": "example-org/billing", "build:7": "example-org/ledger-api", "ag-wren": "example-org/ledger-api"} {
		if got[code] != w {
			t.Errorf("the switcher's %s: repository %q, want fleet_list's %q (all: %v)", code, got[code], w, got)
		}
	}
	if a := `data-switcher-repo="billing" data-switcher-repo-full="example-org/billing"`; !strings.Contains(body, a) {
		t.Errorf("the sidebar lacks %s:\n%s", a, body)
	}
	if strings.Contains(body, `data-switcher-repo-full="example-org/infra-hub"`) {
		t.Errorf("the sidebar names the hub's checkout, not fleet_list's repository:\n%s", body)
	}
	s.sessionRepos.wg.Wait()
	if d := n.Load() - reads; d != 0 {
		t.Errorf("the renders after fleet_list read pull requests %d time(s), want 0 (fleet_list's read is fresh)", d)
	}
}

// TestTheChipsPullRequestsAreReadOffTheRenderAtMostOncePerFreshness: with
// a cold cache (a restart) a render draws the checkout's repository at once
// and starts ONE background read; once it lands the next render draws the
// pull-request-weighted one; more renders inside sessionRepoFresh read
// nothing; a render past it starts exactly one more. The read count is the
// lister's own, so a per-render read shows as one per render.
func TestTheChipsPullRequestsAreReadOffTheRenderAtMostOncePerFreshness(t *testing.T) {
	s, n := digestRepoServer(t)
	ctx := s.attentionPrincipal(context.Background(), 1)
	got, _ := chipRepos(t, s, ctx)
	if got["mango:1"] != "example-org/infra-hub" {
		t.Errorf("cold cache: the hub's chip is %q, want its checkout's example-org/infra-hub (no read on the render)", got["mango:1"])
	}
	s.sessionRepos.wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("cold cache: %d background reads, want 1", n.Load())
	}
	for i := 0; i < 4; i++ {
		got, _ = chipRepos(t, s, ctx)
	}
	s.sessionRepos.wg.Wait()
	if got["mango:1"] != "example-org/billing" {
		t.Errorf("warm cache: the hub's chip is %q, want example-org/billing", got["mango:1"])
	}
	if n.Load() != 1 {
		t.Errorf("4 renders inside the freshness window read %d more time(s), want 0", n.Load()-1)
	}
	base := s.now()
	s.now = func() time.Time { return base.Add(sessionRepoFresh + time.Second) }
	got, _ = chipRepos(t, s, ctx)
	s.sessionRepos.wg.Wait()
	if n.Load() != 2 {
		t.Errorf("past sessionRepoFresh: %d reads, want 2", n.Load())
	}
	if got["mango:1"] != "example-org/billing" {
		t.Errorf("while refreshing, the hub's chip is %q, want the cached example-org/billing", got["mango:1"])
	}
	// Past sessionRepoMaxAge with no refresh landing since: the checkout again.
	s.ext.PRSessions = failingPRLister{}
	s.now = func() time.Time { return base.Add(sessionRepoMaxAge + sessionRepoFresh + 2*time.Second) }
	if got, _ = chipRepos(t, s, ctx); got["mango:1"] != "example-org/infra-hub" {
		t.Errorf("past sessionRepoMaxAge: the hub's chip is %q, want its checkout's", got["mango:1"])
	}
	s.sessionRepos.wg.Wait()
}

// TestWithTheDigestOffTheChipReadsNoPullRequests: digest off, fleet_list
// weighs no pull requests and neither does the chip: the hub's checkout, and
// not one read, however many renders.
func TestWithTheDigestOffTheChipReadsNoPullRequests(t *testing.T) {
	s, n := digestRepoServer(t)
	s.ext.FleetDigest = false
	ctx := s.attentionPrincipal(context.Background(), 1)
	text := s.toolFleetList(ctx, `{"view":"full"}`)
	if !strings.Contains(text, `"repository":"example-org/infra-hub"`) {
		t.Fatalf("instrument check FAILED: digest off, fleet_list did not name the checkout:\n%s", text)
	}
	var got map[string]string
	for i := 0; i < 3; i++ {
		got, _ = chipRepos(t, s, ctx)
	}
	s.sessionRepos.wg.Wait()
	if got["mango:1"] != "example-org/infra-hub" {
		t.Errorf("digest off: the hub's chip is %q, want example-org/infra-hub", got["mango:1"])
	}
	if n.Load() != 0 {
		t.Errorf("digest off: %d pull-request reads, want 0", n.Load())
	}
}

// failingPRLister is a lister whose every read fails, counted when n is set.
type failingPRLister struct {
	plugins.PRSessionStore
	n *atomic.Int64
}

func (f failingPRLister) LatestSessionPRs(context.Context, []string, int) (map[string][]plugins.PRSession, error) {
	if f.n != nil {
		f.n.Add(1)
	}
	return nil, errors.New("store down")
}

// TestTheChipCacheIsBoundedAcrossOwners: sessionRepoMaxKeys bounds the
// sessions held by EVERY owner together, not per owner — filling three
// owners past it empties the map rather than letting it grow, and the count
// it keeps matches what it holds, through puts and refreshes alike.
func TestTheChipCacheIsBoundedAcrossOwners(t *testing.T) {
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	third := sessionRepoMaxKeys/3 + 7
	for _, viaPut := range []bool{true, false} {
		var c sessionRepoCache
		held := func() int {
			n := 0
			for _, e := range c.m {
				n += len(e.byKey)
			}
			return n
		}
		for o := int64(1); o <= 4; o++ {
			by := map[string][]string{}
			keys := []string{}
			for i := 0; i < third; i++ {
				k := "s-" + strconv.FormatInt(o, 10) + "-" + strconv.Itoa(i)
				by[k] = []string{"cobalt-labs/kiln"}
				keys = append(keys, k)
			}
			if viaPut {
				c.put(o, by, now)
			} else {
				c.refreshed(o, keys, by, now, true)
			}
			if h := held(); h > sessionRepoMaxKeys || h != c.keys {
				t.Fatalf("put=%v, after owner %d: holds %d sessions, counts %d, bound %d", viaPut, o, h, c.keys, sessionRepoMaxKeys)
			}
		}
		if len(c.m) >= 4 {
			t.Errorf("put=%v: four owners of %d sessions each are all still held (%d): the bound is per owner", viaPut, third, held())
		}
	}
}

// TestTheChipCacheBoundNeverResetsTheRateLimit: more owners than
// sessionRepoMaxOwners, each with more sessions than sessionRepoMaxKeys
// leaves room for, so every pass evicts lists — yet a second pass of renders
// inside sessionRepoFresh starts NO read, and a pass after it exactly one per
// owner. The reads counted are the ones lookup starts (what
// sessionPRReposFor turns into a LatestSessionPRs call).
func TestTheChipCacheBoundNeverResetsTheRateLimit(t *testing.T) {
	var c sessionRepoCache
	owners := sessionRepoMaxOwners + 88
	perOwner := sessionRepoMaxKeys/sessionRepoMaxOwners + 3
	keysOf := func(o int) []string {
		var ks []string
		for i := 0; i < perOwner; i++ {
			ks = append(ks, "w-"+strconv.Itoa(o)+"-"+strconv.Itoa(i))
		}
		return ks
	}
	base := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	pass := func(now time.Time) int {
		reads := 0
		for o := 1; o <= owners; o++ {
			keys := keysOf(o)
			if _, refresh := c.lookup(int64(o), keys, now); refresh {
				reads++
				by := map[string][]string{}
				for _, k := range keys {
					by[k] = []string{"cobalt-labs/kiln"}
				}
				c.refreshed(int64(o), keys, by, now, true)
			}
		}
		return reads
	}
	if n := pass(base); n != owners {
		t.Fatalf("first pass: %d reads, want one per owner (%d)", n, owners)
	}
	if len(c.m) > sessionRepoMaxOwners || c.keys > sessionRepoMaxKeys {
		t.Fatalf("instrument check FAILED: %d owners, %d sessions held: the bounds were never crossed", len(c.m), c.keys)
	}
	if n := pass(base.Add(sessionRepoFresh / 2)); n != 0 {
		t.Errorf("a second pass inside sessionRepoFresh started %d reads, want 0 (the bound reset the rate limit)", n)
	}
	if n := pass(base.Add(sessionRepoFresh + time.Second)); n != owners {
		t.Errorf("a pass past sessionRepoFresh started %d reads, want one per owner (%d)", n, owners)
	}
}

// TestTheRateLimitMarksAreBoundedWithoutForgettingOne: more owners than
// sessionRepoMaxMarks render inside one sessionRepoFresh. The first
// sessionRepoMaxMarks start a read; the rest start none (their chips draw the
// checkout) rather than a mark being forgotten — and a second pass inside the
// window starts none at all.
func TestTheRateLimitMarksAreBoundedWithoutForgettingOne(t *testing.T) {
	var c sessionRepoCache
	base := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	owners := sessionRepoMaxMarks + 50
	pass := func(now time.Time) int {
		reads := 0
		for o := 1; o <= owners; o++ {
			keys := []string{"w-" + strconv.Itoa(o)}
			if _, refresh := c.lookup(int64(o), keys, now); refresh {
				reads++
				c.refreshed(int64(o), keys, nil, now, false)
			}
		}
		return reads
	}
	if n := pass(base); n != sessionRepoMaxMarks {
		t.Errorf("first pass: %d reads, want %d (the marks' bound)", n, sessionRepoMaxMarks)
	}
	if n := pass(base.Add(sessionRepoFresh / 2)); n != 0 {
		t.Errorf("a second pass inside sessionRepoFresh started %d reads, want 0", n)
	}
	if len(c.marks) > sessionRepoMaxMarks {
		t.Errorf("%d marks held, bound %d", len(c.marks), sessionRepoMaxMarks)
	}
}

// panickingPRLister is a lister whose read panics, counted.
type panickingPRLister struct {
	plugins.PRSessionStore
	n *atomic.Int64
}

func (p panickingPRLister) LatestSessionPRs(context.Context, []string, int) (map[string][]plugins.PRSession, error) {
	p.n.Add(1)
	panic("store exploded")
}

// TestAPanickingChipReadIsRecoveredAndReleased: a refresh whose read panics
// is recovered (the process lives, the WaitGroup is released) and clears its
// owner's in-flight mark, so a render past sessionRepoFresh starts another
// read rather than the owner's refreshes stopping for good.
func TestAPanickingChipReadIsRecoveredAndReleased(t *testing.T) {
	s, _ := digestRepoServer(t)
	n := &atomic.Int64{}
	s.ext.PRSessions = panickingPRLister{n: n}
	ctx := s.attentionPrincipal(context.Background(), 1)
	chipRepos(t, s, ctx)
	s.sessionRepos.wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("instrument check FAILED: %d reads, want 1", n.Load())
	}
	base := s.now()
	s.now = func() time.Time { return base.Add(sessionRepoFresh + time.Second) }
	chipRepos(t, s, ctx)
	s.sessionRepos.wg.Wait()
	if n.Load() != 2 {
		t.Errorf("past sessionRepoFresh after a panicking read: %d reads, want 2 (the in-flight mark was never cleared)", n.Load())
	}
}

// TestAFailingChipReadIsNotRetriedOnEveryRender: a refresh that fails
// leaves every session uncached (each render still wants one), yet renders
// inside sessionRepoFresh start no second read: one per owner per window,
// failed or not. The chip meanwhile is the checkout's.
func TestAFailingChipReadIsNotRetriedOnEveryRender(t *testing.T) {
	s, _ := digestRepoServer(t)
	n := &atomic.Int64{}
	s.ext.PRSessions = failingPRLister{n: n}
	ctx := s.attentionPrincipal(context.Background(), 1)
	var got map[string]string
	for i := 0; i < 4; i++ {
		got, _ = chipRepos(t, s, ctx)
		s.sessionRepos.wg.Wait()
	}
	if n.Load() != 1 {
		t.Errorf("4 renders over a failing store made %d reads, want 1", n.Load())
	}
	if got["mango:1"] != "example-org/infra-hub" {
		t.Errorf("the hub's chip is %q, want its checkout's", got["mango:1"])
	}
}
