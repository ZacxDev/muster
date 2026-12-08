package officership

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// THE RATE LIMITS IN A BUSY REPOSITORY. The infra repository's pulls list
// (served over HTTP to the real REST.OfficerPRs) holds 3,742 pull requests
// opened since the officer App was created — anyone's, a handful the
// officer's — so reading it back to the App's creation is 38 pages, past
// maxPages (30): before each count was bounded, EVERY create there was
// refused ("too many to vouch for"). Now each count reads only as far back as
// it can reach: the open count the OPEN list (~420 entries), the daily count
// to today's UTC midnight, the per-item count to the item's creation.
//
// The list is dense today (one every 4 minutes, so today's pull requests
// span three pages and the midnight bound is not on page 1) and sparse before
// (one every 47 minutes). Every officer pull request sits where ONE bound
// decides whether it is read: the open ones far older than every other bound,
// today's past page 1, the item's past the midnight page. The fixture's times
// and numbers are pairwise distinct and none is a page multiple.
// ---------------------------------------------------------------------------

var (
	bigApp         = time.Date(1999, 6, 14, 8, 0, 0, 0, time.UTC)  // the officer App's creation
	bigNewest      = time.Date(2000, 1, 5, 14, 51, 0, 0, time.UTC) // dNow is 15:00 that day
	bigItemOld     = time.Date(2000, 1, 2, 6, 10, 0, 0, time.UTC)  // item 17's creation (most cases)
	bigItemNew     = time.Date(2000, 1, 5, 9, 20, 0, 0, time.UTC)  // item 17's creation, TODAY (the daily case)
	bigItemAncient = time.Date(1999, 9, 25, 11, 0, 0, 0, time.UTC) // so old its window is still past maxPages
)

const (
	bigTotal  = 3742
	bigDense  = 230 // entries 0..229 four minutes apart, the rest 47
	bigNumTop = 60000
)

func bigAt(k int) time.Time {
	if k < bigDense {
		return bigNewest.Add(-time.Duration(k) * 4 * time.Minute)
	}
	return bigNewest.Add(-time.Duration(bigDense)*4*time.Minute - time.Duration(k-bigDense+1)*47*time.Minute)
}

func bigNum(k int) int { return bigNumTop - k }

type bigPull struct {
	k           int
	state       string
	author, typ string
	body, head  string
}

// bigRepo is the infra repository's pulls list: an entry per k (0 newest).
type bigRepo struct {
	mu    sync.Mutex
	pulls []bigPull
	pages map[string]int // pages served, per state asked
	// at is entry k's creation time (bigAt unless a test sets another).
	at func(k int) time.Time
}

func newBigRepo() *bigRepo {
	b := &bigRepo{pages: map[string]int{}, at: bigAt}
	for k := 0; k < bigTotal; k++ {
		st := "closed"
		if k%9 == 4 {
			st = "open"
		}
		b.pulls = append(b.pulls, bigPull{k: k, state: st, author: "unrelated-person", typ: "User",
			body: "someone else's change " + strconv.Itoa(k), head: "feature/" + strconv.Itoa(k)})
	}
	return b
}

// own makes entry k the officer's pull request for item, in state.
func (b *bigRepo) own(slug string, k, item int, state string) PR {
	head := "bot/engineering-example-web/" + itoa(item) + "-x"
	b.pulls[k] = bigPull{k: k, state: state, author: BotLogin(slug), typ: "Bot", body: goodBody(item), head: head}
	return PR{Number: bigNum(k), State: state, Author: BotLogin(slug), AuthorType: "Bot", HeadRef: head, HeadRepo: dInfra,
		CreatedAt: bigAt(k), Body: goodBody(item)}
}

func (b *bigRepo) serve(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/repos/"+dInfra+"/pulls" || q.Get("head") != "" || q.Get("sort") != "created" || q.Get("direction") != "desc" ||
			q.Get("per_page") != "100" {
			t.Errorf("asked %s?%s", r.URL.Path, r.URL.RawQuery)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		state := q.Get("state")
		page, _ := strconv.Atoi(q.Get("page"))
		b.mu.Lock()
		b.pages[state]++
		at := b.at
		var match []bigPull
		for _, p := range b.pulls {
			if state == "all" || p.state == state {
				match = append(match, p)
			}
		}
		b.mu.Unlock()
		out := []map[string]any{}
		for i := (page - 1) * 100; i < page*100 && i < len(match); i++ {
			p := match[i]
			out = append(out, map[string]any{"number": bigNum(p.k), "state": p.state, "draft": true, "title": "t" + strconv.Itoa(p.k),
				"body": p.body, "created_at": at(p.k).Format(time.RFC3339),
				"user": map[string]any{"login": p.author, "type": p.typ},
				"head": map[string]any{"ref": p.head, "sha": "s", "repo": map[string]any{"full_name": dInfra}}})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
}

// pagedGH is the fake GitHub with its pulls list read by the real REST
// client from a bigRepo.
type pagedGH struct {
	*fakeGH
	rest *REST
}

func (p pagedGH) OfficerPRs(ctx context.Context, login, state string, since time.Time) ([]PR, error) {
	return p.rest.OfficerPRs(ctx, login, state, since)
}

// bigRig is the draft rig with the infra repository's pulls list a bigRepo,
// and item 17 created at created (nil: HQ gives no created_at).
type bigRig struct {
	*draftRig
	repo *bigRepo
	srv  *httptest.Server
}

func newBigRig(t *testing.T, created *time.Time) *bigRig {
	t.Helper()
	r := newDraftRig()
	b := newBigRepo()
	srv := b.serve(t)
	t.Cleanup(srv.Close)
	rest := restFor(srv)
	rest.Slug = func(context.Context) (string, error) { return r.infra.slug, nil }
	rest.Created = func(context.Context) (time.Time, error) { return bigApp, nil }
	r.g.GHFor[dInfra] = pagedGH{fakeGH: r.infra, rest: rest}
	r.g.ItemClaimed = func(_ context.Context, instance string, item int) (officers.Item, error) {
		if r.claims[item] != instance {
			return officers.Item{}, errors.New("fake HQ: not claimed")
		}
		return officers.Item{ID: officers.ItemID(itoa(item)), CreatedAt: created}, nil
	}
	return &bigRig{draftRig: r, repo: b, srv: srv}
}

// under is the fixture within every limit: THREE of the officer's pull
// requests open in infra (entries far older than every bound but the App's),
// TWO opened today (one in infra past page 1, one in web), NONE for item 17
// — and two controls: one for item 71 (between the item's creation and
// midnight), and the branch of an old open one (item 43), which the
// author-filter cross-check finds but the bounded list never reaches.
func (r *bigRig) under() {
	s := r.infra.slug
	r.repo.own(s, 1500, 41, "open")
	r.repo.own(s, 2100, 42, "open")
	p43 := r.repo.own(s, 2900, 43, "open")
	r.repo.own(s, 150, 51, "closed") // today, 04:51
	r.repo.own(s, 260, 71, "closed") // 2000-01-04, before midnight
	r.web.all = append(r.web.all, PR{Number: 8801, State: "closed", Author: BotLogin(r.web.slug), AuthorType: "Bot",
		HeadRef: "officer/engineering-example-web/52-x", CreatedAt: dNow.Add(-5 * time.Hour), Body: goodBody(52)})
	r.infra.branches[p43.HeadRef] = "c0ffee43"
	r.infra.all = append(r.infra.all, p43)
}

func timePtr(t time.Time) *time.Time { return &t }

// TestRateLimitsInABusyRepository: a create in a repository with more than
// maxPages*100 pull requests since the App was created is admitted under
// every limit, and refused over EACH limit alone — each with that limit's
// own refusal. The per-item and daily counts read only back to their bounds
// (pages asked are pinned), and the open count only the open list.
func TestRateLimitsInABusyRepository(t *testing.T) {
	for _, c := range []struct {
		name    string
		created time.Time
		extra   func(r *bigRig)
		want    string // "" = admitted
		// allPages is how many pages of the state-all list are read.
		allPages int
	}{
		{"under every limit", bigItemOld, nil, "", 4},
		{"five open here (four is the cap)", bigItemOld, func(r *bigRig) {
			r.repo.own(r.infra.slug, 1700, 44, "open")
			r.repo.own(r.infra.slug, 2500, 45, "open")
		}, "5 of this officer's pull requests are open in " + dInfra + "; the limit is 4", 4},
		{"four today (three is the limit), two before the item's creation today", bigItemNew, func(r *bigRig) {
			r.repo.own(r.infra.slug, 205, 53, "closed") // 01:11 today
			r.repo.own(r.infra.slug, 120, 54, "closed") // 06:51 today, before the item (09:20)
		}, "this officer opened 4 pull request(s) today (UTC); the limit is 3 a day", 3},
		{"two for the item (one is the limit), both before midnight", bigItemOld, func(r *bigRig) {
			r.repo.own(r.infra.slug, 303, 17, "closed")
			r.repo.own(r.infra.slug, 311, 17, "closed")
		}, "item 17 already has 2 pull request(s) (any state); the limit is 1 per item", 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newBigRig(t, timePtr(c.created))
			r.under()
			if c.extra != nil {
				c.extra(r)
			}
			err := r.create(goodCreate())
			if c.want == "" {
				if err != nil {
					t.Fatalf("err = %v; want the create admitted", err)
				}
			} else if !isGateRefusal(err) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v; want the refusal %q", err, c.want)
			}
			r.repo.mu.Lock()
			defer r.repo.mu.Unlock()
			if r.repo.pages["all"] != c.allPages || r.repo.pages["open"] != 5 || len(r.repo.pages) != 2 {
				t.Errorf("pages read: %v; want all:%d (its bound) and open:5 (the open list whole), nothing else", r.repo.pages, c.allPages)
			}
		})
	}
}

// TestThePerItemCountReadsAnHourBeforeTheItem: the per-item list reads back
// to the item's creation LESS itemClockSlack (an hour), never more and never
// less. Entry 400 opens page 5; entry 399, which closes page 4, is 47 minutes
// newer. Each case puts the item's one pull request at entry 400, where the
// bound alone decides whether page 5 is read:
//   - created 5 minutes BEFORE that pull request: a bound an hour AFTER the
//     item (the slack's sign flipped) is newer than page 4's last entry, so
//     page 5 would not be read and the pull request not counted;
//   - created 50 minutes AFTER it (GitHub's clock behind HQ's, within the
//     slack): a bound AT the item (no slack) is newer than page 4's last
//     entry too.
//
// Both are refused with the per-item limit, reading 5 pages.
func TestThePerItemCountReadsAnHourBeforeTheItem(t *testing.T) {
	for name, created := range map[string]time.Time{
		"the pull request 5 minutes after the item":                bigAt(400).Add(-5 * time.Minute),
		"the pull request 50 minutes before the item (clock skew)": bigAt(400).Add(50 * time.Minute),
	} {
		t.Run(name, func(t *testing.T) {
			r := newBigRig(t, timePtr(created))
			r.under()
			r.repo.own(r.infra.slug, 400, 17, "closed")
			err := r.create(goodCreate())
			if want := "item 17 already has 1 pull request(s) (any state); the limit is 1 per item"; !isGateRefusal(err) || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v; want the refusal %q", err, want)
			}
			r.repo.mu.Lock()
			defer r.repo.mu.Unlock()
			if r.repo.pages["all"] != 5 {
				t.Errorf("pages read: %v; want all:5 (page 5 holds the item's pull request)", r.repo.pages)
			}
		})
	}
}

// TestRateLimitsInABusyRepositoryStayFailClosed: a window that is itself
// past maxPages — an item created so long ago that 3,000+ pull requests have
// been opened since, or an item whose creation HQ does not give (read back to
// the App's creation) — is still a refusal naming the bound, never a
// truncated or zero count (an error, which the proxy answers 502: never
// forwarded).
func TestRateLimitsInABusyRepositoryStayFailClosed(t *testing.T) {
	for name, created := range map[string]*time.Time{
		"an item older than 3,000 pull requests": timePtr(bigItemAncient),
		"an item without a created_at":           nil,
	} {
		t.Run(name, func(t *testing.T) {
			r := newBigRig(t, created)
			r.under()
			err := r.create(goodCreate())
			if err == nil || !strings.Contains(err.Error(), "more than 3000 pull requests in "+dInfra) ||
				!strings.Contains(err.Error(), "too many to vouch for") || !errors.Is(err, ErrItemWindowBounded) {
				t.Fatalf("err = %v; want the refusal to vouch past maxPages, as the item's (ErrItemWindowBounded)", err)
			}
		})
	}
}

// TestTheDrainOpensInABusyRepository: a queued create of item 17 in the busy
// repository is opened by the drain once there is room — its per-item count
// read back to the item's creation as HQ lists it (ItemGone). Without HQ's
// created_at the count reads back to the App's creation, past maxPages: the
// create is NOT opened (fail closed) and keeps its place, the drain is not
// stopped (no error, no wait), and HQ is told once, at the first drain only.
func TestTheDrainOpensInABusyRepository(t *testing.T) {
	for _, c := range []struct {
		name    string
		created map[int]time.Time
		opened  bool
	}{
		{"HQ gives the item's creation", map[int]time.Time{17: bigItemOld}, true},
		{"HQ gives none", map[int]time.Time{}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newBigRig(t, timePtr(bigItemOld))
			r.under()
			q := memQueue{st: officers.NewMemPRQueueStore(), officer: dOfficer}
			r.g.Queue = q
			r.g.ItemGone = (&hqItems{gone: map[int]string{}, created: c.created}).itemGone
			ctx := context.Background()
			row, err := q.Add(ctx, officers.QueuedPR{Repo: dInfra, Branch: dBranch, HeadSHA: fxHead, Title: "Raise the limit", Body: goodBody(17),
				Item: 17, Instance: dInstance})
			if err != nil {
				t.Fatal(err)
			}
			wait, err := r.g.drainOne(ctx, r.g.Ship.Repos[1], r.g.ghFor(dInfra), row)
			if c.opened {
				if wait || err != nil || len(r.infra.openedDrafts) != 1 || r.infra.openedDrafts[0] != dBranch {
					t.Fatalf("wait %v, err %v, opened %v; want the queued create opened", wait, err, r.infra.openedDrafts)
				}
				return
			}
			if wait || err != nil || len(r.infra.openedDrafts) != 0 {
				t.Fatalf("wait %v, err %v, opened %v; want it kept unopened, the drain going on", wait, err, r.infra.openedDrafts)
			}
			if _, err := r.g.drainOne(ctx, r.g.Ship.Repos[1], r.g.ghFor(dInfra), row); err != nil || len(r.infra.openedDrafts) != 0 {
				t.Fatalf("second drain: err %v, opened %v; want it kept unopened again", err, r.infra.openedDrafts)
			}
			left, _ := q.List(ctx, dInfra)
			if len(left) != 1 || left[0].ID != row.ID {
				t.Fatalf("queue %+v; want the row kept in its place", left)
			}
			if len(r.notices) != 1 || !strings.Contains(r.notices[0].Summary, "WAITS: its item is so old that more than 3000 pull requests were opened in "+dInfra) {
				t.Fatalf("notices %+v; want ONE saying it waits for its item's age", r.notices)
			}
		})
	}
}

// TestAnOldItemsQueuedCreateDoesNotHoldBackTheQueue: the queue holds item
// 19's create (its item so old its per-item count is past maxPages) ahead of
// item 17's. The drain keeps 19's in its place, unopened, and opens 17's.
// And a NEW create of 17 that finds only 19's queued is queued behind it (no
// queue-jumping) and opened by the drain that create runs.
func TestAnOldItemsQueuedCreateDoesNotHoldBackTheQueue(t *testing.T) {
	const oldBranch = "bot/engineering-example-web/19-old-work"
	setup := func(t *testing.T) (*bigRig, memQueue, officers.QueuedPR) {
		r := newBigRig(t, timePtr(bigItemOld))
		r.under()
		r.claims[19] = dInstance
		r.infra.branches[oldBranch] = "0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d0d19"
		q := memQueue{st: officers.NewMemPRQueueStore(), officer: dOfficer}
		r.g.Queue = q
		r.g.ItemGone = (&hqItems{gone: map[int]string{}, created: map[int]time.Time{19: bigItemAncient, 17: bigItemOld}}).itemGone
		old, err := q.Add(context.Background(), officers.QueuedPR{Repo: dInfra, Branch: oldBranch, HeadSHA: r.infra.branches[oldBranch],
			Title: "Old work", Body: goodBody(19), Item: 19, Instance: dInstance})
		if err != nil {
			t.Fatal(err)
		}
		return r, q, old
	}
	check := func(t *testing.T, r *bigRig, q memQueue, old officers.QueuedPR) {
		t.Helper()
		if len(r.infra.openedDrafts) != 1 || r.infra.openedDrafts[0] != dBranch {
			t.Fatalf("opened %v; want item 17's create opened, behind item 19's", r.infra.openedDrafts)
		}
		left, _ := q.List(context.Background(), dInfra)
		if len(left) != 1 || left[0].ID != old.ID || left[0].Branch != oldBranch {
			t.Fatalf("queue %+v; want item 19's create kept, alone, in its place", left)
		}
	}
	t.Run("the drain goes past it", func(t *testing.T) {
		r, q, old := setup(t)
		if _, err := q.Add(context.Background(), officers.QueuedPR{Repo: dInfra, Branch: dBranch, HeadSHA: fxHead, Title: "Raise the limit",
			Body: goodBody(17), Item: 17, Instance: dInstance}); err != nil {
			t.Fatal(err)
		}
		if err := r.g.drainQueue(context.Background(), r.g.Ship.Repos[1], r.g.ghFor(dInfra)); err != nil {
			t.Fatalf("drain: %v; want no error (item 19's wait is its own)", err)
		}
		check(t, r, q, old)
	})
	t.Run("a new create queued behind it is opened", func(t *testing.T) {
		r, q, old := setup(t)
		if err := r.create(goodCreate()); !isQueued(err) {
			t.Fatalf("create: %v; want it queued behind item 19's (no queue-jumping)", err)
		}
		check(t, r, q, old)
	})
}

// TestATodayWindowPastTheBoundIsTheRepositorys: when the list read back only
// to today's UTC midnight is itself past maxPages, the error is the
// repository's, NOT ErrItemWindowBounded (which would let the drain go past
// the row, as though only that item were the cause).
func TestATodayWindowPastTheBoundIsTheRepositorys(t *testing.T) {
	created := time.Date(2000, 1, 5, 13, 7, 0, 0, time.UTC) // today: its bound is midnight
	r := newBigRig(t, &created)
	r.repo.mu.Lock()
	r.repo.at = func(k int) time.Time { return bigNewest.Add(-time.Duration(k) * 9 * time.Second) } // all 3742 today
	r.repo.mu.Unlock()
	_, _, _, err := r.g.limitCounts(context.Background(), r.g.Ship.Repos[1], 17, created)
	if !errors.Is(err, ErrTooManyPRs) || errors.Is(err, ErrItemWindowBounded) {
		t.Fatalf("err = %v; want past maxPages, and not the item's", err)
	}
	// Control: the same list with the item created long before: the item's.
	_, _, _, err = r.g.limitCounts(context.Background(), r.g.Ship.Repos[1], 17, bigItemOld)
	if !errors.Is(err, ErrItemWindowBounded) {
		t.Fatalf("control: err = %v; want ErrItemWindowBounded", err)
	}
}

// TestOfficerPRsStopsAtSince: the caller's bound stops the read like the
// App's creation does, whichever is LATER; for another login it is the only
// bound. Every page down to the first that reaches past the bound is read.
func TestOfficerPRsStopsAtSince(t *testing.T) {
	b := newBigRepo()
	b.own("fixture-lister-3", 7, 61, "closed")
	b.own("fixture-lister-3", 133, 62, "closed")
	srv := b.serve(t)
	defer srv.Close()
	rest := restFor(srv)
	rest.Slug = func(context.Context) (string, error) { return "fixture-lister-3", nil }
	rest.Created = func(context.Context) (time.Time, error) { return bigApp, nil }
	read := func(login string, since time.Time) (string, int) {
		b.mu.Lock()
		b.pages = map[string]int{}
		b.mu.Unlock()
		prs, err := rest.OfficerPRs(context.Background(), login, "all", since)
		var nums []string
		for _, p := range prs {
			nums = append(nums, strconv.Itoa(p.Number))
		}
		if err != nil {
			nums = append(nums, "err: "+err.Error())
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		return strings.Join(nums, ","), b.pages["all"]
	}
	// bigAt(150) is 04:51 today: page 2 (entries 100..199) reaches past it.
	if got, pages := read(BotLogin("fixture-lister-3"), bigAt(150)); got != "59993,59867" || pages != 2 {
		t.Errorf("since 04:51 today: got %q in %d pages; want 59993,59867 in 2", got, pages)
	}
	if got, pages := read("unrelated-person", bigAt(150)); pages != 2 || strings.Contains(got, "err") {
		t.Errorf("another login, since 04:51 today: got %q in %d pages; want 2 pages, no error", got, pages)
	}
	// A since before the App's creation: the App's creation is the bound,
	// and this list is past maxPages back to it.
	if got, pages := read(BotLogin("fixture-lister-3"), bigApp.Add(-time.Hour)); !strings.Contains(got, "too many to vouch for") || pages != maxPages {
		t.Errorf("since before the App: got %q in %d pages; want the refusal after %d", got, pages, maxPages)
	}
}

// TestAPullRequestAtMidnightIsToday: one created at exactly 00:00:00 UTC
// counts toward today's limit (the day starts AT midnight): with two more
// today, a fourth create is refused with the daily limit. Control: one
// second before midnight it is yesterday's, and the create is admitted.
func TestAPullRequestAtMidnightIsToday(t *testing.T) {
	midnight := time.Date(2000, 1, 5, 0, 0, 0, 0, time.UTC) // dNow's day
	for _, c := range []struct {
		at      time.Time
		refused bool
	}{{midnight, true}, {midnight.Add(-time.Second), false}} {
		r := newDraftRig()
		own := func(n, item int, at time.Time) PR {
			return PR{Number: n, State: "closed", Author: BotLogin(r.web.slug), AuthorType: "Bot",
				HeadRef: "officer/engineering-example-web/" + itoa(item) + "-x", CreatedAt: at, Body: goodBody(item)}
		}
		r.web.all = []PR{own(611, 61, c.at), own(612, 62, dNow.Add(-2*time.Hour)), own(613, 63, dNow.Add(-7*time.Hour))}
		err := r.create(goodCreate())
		if c.refused && (!isGateRefusal(err) || !strings.Contains(err.Error(), "this officer opened 3 pull request(s) today (UTC); the limit is 3 a day")) {
			t.Errorf("one at %s: err = %v; want the daily limit (it is today's)", c.at.Format(time.RFC3339), err)
		}
		if !c.refused && err != nil {
			t.Errorf("one at %s: err = %v; want admitted (it is yesterday's)", c.at.Format(time.RFC3339), err)
		}
	}
}

// TestOfficerPRsReadsPastAPageEndingExactlyAtSince: page 1's last entry and
// page 2's first are BOTH created exactly at since; the read does not stop
// at an entry equal to its bound, so page 2 is read and the officer's pull
// request there (at since) is in the answer.
func TestOfficerPRsReadsPastAPageEndingExactlyAtSince(t *testing.T) {
	const slug = "fixture-lister-7"
	b := newBigRepo()
	since := bigAt(99)
	b.at = func(k int) time.Time {
		if k == 100 {
			return since
		}
		return bigAt(k)
	}
	b.own(slug, 100, 64, "closed")
	srv := b.serve(t)
	defer srv.Close()
	rest := restFor(srv)
	rest.Slug = func(context.Context) (string, error) { return slug, nil }
	rest.Created = func(context.Context) (time.Time, error) { return bigApp, nil }
	prs, err := rest.OfficerPRs(context.Background(), BotLogin(slug), "all", since)
	if err != nil || len(prs) != 1 || prs[0].Number != bigNum(100) {
		t.Fatalf("got %+v, %v; want #%d (created exactly at since, on page 2)", prs, err, bigNum(100))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pages["all"] != 2 {
		t.Fatalf("read %d pages; want 2", b.pages["all"])
	}
}
