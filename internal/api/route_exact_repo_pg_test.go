package api

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/notes"
)

// THE REPOSITORY RULE OF THE EXACT ROUTE (route_exact_target.go's banner,
// route_exact_repo.go), through the real server and Postgres: an item that
// names no pull request, branch or task link of a live session, but names a
// repository structurally (owner/name, its URL, a task's repo field), goes to
// the ONE live session on that repository — and with two it is refused and put
// in front of the owner with both. A pull request still decides first, and an
// item naming a pull request never falls back to its repository.
//
// The fixture's two windows on host tower: @4 runs routeSID, @5 otherRouteSID.
// Every repository is invented.
const (
	rrLedger = "acme-labs/ledger-core"
	rrParcel = "acme-labs/parcel-ui"
)

// withOrigins sets the two windows' checkout origins (@4 routeSID's, @5
// otherRouteSID's).
func (f *routeFixture) withOrigins(routeOrigin, otherOrigin string) {
	f.mirror.set(func(m *routeMirror) { m.origins = map[string]string{"@4": routeOrigin, "@5": otherOrigin} })
}

// messageRoute is route_to_session for message id with no subject.
func messageRoute(id int64) string { return `{"message_id":` + strconv.FormatInt(id, 10) + `}` }

// TestAMessageNamingOnlyARepoGoesToItsOneLiveSession: the message names
// acme-labs/ledger-core (as a token, and as a URL), which only routeSID's
// checkout is on: with no subject it routes there. A bare word naming the
// same repository ("ledger-core", "the ledger") routes nowhere.
//
// RED on main: "repo names are never a target", so every case is refused.
func TestAMessageNamingOnlyARepoGoesToItsOneLiveSession(t *testing.T) {
	for name, c := range map[string]struct{ subject, body string }{
		"token": {"Nightly build failed", "The nightly build of " + rrLedger + " failed at the migrate step."},
		"url":   {"Nightly build failed", "See https://github.com/" + rrLedger + "/actions for the failed run."},
	} {
		t.Run(name, func(t *testing.T) {
			f := newExactRouteFixture(t)
			f.withOrigins(rrLedger, rrParcel)
			_, m := f.pluginMessageWith(t, "repo-only-"+name, c.subject, c.body)
			if text := f.chiefRoute(t, messageRoute(m.ID)); refusedAs(text) != "" {
				t.Fatalf("route: %s", text)
			}
			if got := f.routeTargets(t); !reflect.DeepEqual(got, []string{routeSID}) {
				t.Fatalf("routed to %v, want [%s]", got, routeSID)
			}
		})
	}
	t.Run("a bare word", func(t *testing.T) {
		f := newExactRouteFixture(t)
		f.withOrigins(rrLedger, rrParcel)
		_, m := f.pluginMessageWith(t, "repo-word", "Nightly build failed", "The ledger-core nightly build failed again.")
		if r := parseRefusal(t, f.chiefRoute(t, messageRoute(m.ID))); r.Refused != RefusedNoExactTarget {
			t.Fatalf("a bare word routed: %+v", r)
		}
		if got := f.routeTargets(t); len(got) != 0 {
			t.Fatalf("a bare word was routed to %v", got)
		}
	})
}

// TestAMessageNamingARepoTwoSessionsAreOnIsRefusedWithBoth: both windows'
// checkouts are on acme-labs/ledger-core, so the message naming it has two
// candidates: refused (no_exact_target), both named, and put in front of the
// owner.
//
// RED by mutation: the exactly-one rule loosened to the first session on the
// repository (it routes to one of them).
func TestAMessageNamingARepoTwoSessionsAreOnIsRefusedWithBoth(t *testing.T) {
	f := newExactRouteFixture(t)
	f.withOrigins(rrLedger, rrLedger)
	_, m := f.pluginMessageWith(t, "repo-two", "Nightly build failed", "The nightly build of "+rrLedger+" failed.")
	r := parseRefusal(t, f.chiefRoute(t, messageRoute(m.ID)))
	got := slices.Clone(r.Candidates)
	slices.Sort(got)
	want := []string{"mirror:" + otherRouteSID, "mirror:" + routeSID}
	slices.Sort(want)
	if r.Refused != RefusedNoExactTarget || !r.surfaced() || !reflect.DeepEqual(got, want) {
		t.Fatalf("refusal: %+v", r)
	}
	if got := f.routeTargets(t); len(got) != 0 {
		t.Fatalf("an ambiguous repository was routed to %v", got)
	}
}

// TestAPullRequestStillBeatsARepo: routeSID's checkout is on
// acme-labs/ledger-core; otherRouteSID created exRepo#4002. A message naming
// both the repository and the pull request goes to the pull request's author.
// And a message naming a pull request NO live session created (of the
// repository routeSID alone is on) never falls back to the repository: the
// review-follow-up misroute stays closed.
//
// RED by mutation: the repository looked up before the pull request, or the
// fallback taken while the item names a pull request.
func TestAPullRequestStillBeatsARepo(t *testing.T) {
	f := newExactRouteFixture(t)
	f.withOrigins(rrLedger, rrParcel)
	f.authored(t, otherRouteSID, exPRTarget)
	pr := exRepo + "#" + strconv.FormatInt(exPRTarget, 10)
	_, m := f.pluginMessageWith(t, "repo-and-pr", "Re: "+pr, "Also touches "+rrLedger+".")
	if text := f.chiefRoute(t, messageRoute(m.ID)); refusedAs(text) != "" {
		t.Fatalf("route: %s", text)
	}
	if got := f.routeTargets(t); !reflect.DeepEqual(got, []string{otherRouteSID}) {
		t.Fatalf("routed to %v, want the pull request's author [%s]", got, otherRouteSID)
	}
	// The pull request's URL names its repository too (textRepos reads it):
	// only the rule that a pull request mention disables the fallback keeps
	// this from routing to routeSID.
	_, m2 := f.pluginMessageWith(t, "unrecorded-pr", "Review of "+rrLedger, "Looks good, one nit on https://github.com/"+rrLedger+"/pull/9917.")
	if r := parseRefusal(t, f.chiefRoute(t, messageRoute(m2.ID))); r.Refused != RefusedNoExactTarget {
		t.Fatalf("a pull request no session created fell back to its repository: %+v", r)
	}
	if got := f.routeTargets(t); !reflect.DeepEqual(got, []string{otherRouteSID}) {
		t.Fatalf("routes %v, want only the first [%s]", got, otherRouteSID)
	}
}

// TestATaskWithARepoFieldRoutesByTheSameRule: a task with no identifier in its
// words and no link, whose repo field is acme-labs/ledger-core, goes to the one
// live session on it; with both on it, it is refused with both and the owner's
// "Task #N needs you" card is raised.
func TestATaskWithARepoFieldRoutesByTheSameRule(t *testing.T) {
	newRepoTask := func(t *testing.T, f *routeFixture) notes.Note {
		t.Helper()
		n, err := f.srv.ext.Notes.Create(f.asOwner, notes.Note{Title: "Speed up the nightly import", Body: "It takes too long.",
			Status: "open", Repo: rrLedger})
		if err != nil {
			t.Fatal(err)
		}
		if n.Repo != rrLedger {
			t.Fatalf("instrument check FAILED: the task's repo is %q", n.Repo)
		}
		return n
	}
	t.Run("one session", func(t *testing.T) {
		f := newExactRouteFixture(t)
		f.withOrigins(rrLedger, rrParcel)
		n := newRepoTask(t, f)
		if text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`); refusedAs(text) != "" {
			t.Fatalf("route: %s", text)
		}
		if got := f.routeTargets(t); !reflect.DeepEqual(got, []string{routeSID}) {
			t.Fatalf("routed to %v, want [%s]", got, routeSID)
		}
	})
	t.Run("two sessions", func(t *testing.T) {
		f := newExactRouteFixture(t)
		f.withOrigins(rrLedger, rrLedger)
		n := newRepoTask(t, f)
		r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`))
		if r.Refused != RefusedNoExactTarget || !r.surfaced() || len(r.Candidates) != 2 {
			t.Fatalf("refusal: %+v", r)
		}
		if asks := f.taskAsks(t, n); len(asks) != 1 {
			t.Fatalf("the owner's cards: %q, want 1", asks)
		}
	})
}

// TestAPullRequestInAnyShapeNeverFallsBackToItsRepo (REGRESSION, round 1's
// F1): routeSID is the only session on acme-labs/ledger-core and no session
// created pull request 9917. A message naming that pull request in a shape
// prroute.Mentions does not read ("PR #9917", "pull/9917", "PR 1431",
// "pr1431", "pull request 9917") is about one pull request, so it is refused
// and put in front of the owner — never routed to the repository's session.
// Nor does a repository named only inside a fenced block, an indented or
// quoted line, or a stack trace's scheme-less path count.
//
// RED on bd158284c: every phrasing routed to routeSID. Round 3's cases RED at
// ee1997feb: each routed to routeSID.
func TestAPullRequestInAnyShapeNeverFallsBackToItsRepo(t *testing.T) {
	for name, c := range map[string]struct{ subject, body string }{
		"PR #N":          {"Review comments", "Review on " + rrLedger + " PR #9917: please fix the nil check."},
		"[repo] (PR #N)": {"[" + rrLedger + "] Fix the import (PR #9917)", "Thanks."},
		"pull/N":         {"Review comments", "On " + rrLedger + ", see pull/9917 for the nil check."},
		"PR N on repo":   {"Review comments", "PR 1431 on " + rrLedger + " needs a rebase."},
		"prN":            {"Review comments", rrLedger + ": pr1431 needs a rebase."},
		"pull request N": {"Review comments", "The pull request 9917 on " + rrLedger + " needs a rebase."},
		"fenced block":   {"Nightly build failed", "The import panicked:\n```\nat " + rrLedger + " main.go:12\n```\nCan someone look?"},
		"indented line":  {"Nightly build failed", "The import panicked:\n\tgithub.com/" + rrLedger + "/internal/load.Run(...)\nCan someone look?"},
		"stack trace":    {"Nightly build failed", "panic in github.com/" + rrLedger + "/internal/load.Run(0x1)"},
		// Round 2's: shapes a list of shapes walked past.
		"PR number N":             {"Review comments", "PR number 9917 on " + rrLedger + " needs a rebase."},
		"pull request number N":   {"Review comments", "The pull request number 9917 on " + rrLedger + " needs a rebase."},
		"PR no. N":                {"Review comments", "PR no. 9917 on " + rrLedger + " needs a rebase."},
		"the N PR":                {"Review comments", "The 9917 PR on " + rrLedger + " needs a rebase."},
		"PR, non-breaking space":  {"Review comments", "PR\u00a09917 on " + rrLedger + " needs a rebase."},
		"MR N":                    {"Review comments", "MR 9917 on " + rrLedger + " needs a rebase."},
		"PR #, full-width digits": {"Review comments", "PR #９９１７ on " + rrLedger + " needs a rebase."},
		"#, full-width digits":    {"Review comments", "Item #９９１７ on " + rrLedger + " needs a rebase."},
		"(!N)":                    {"Review comments", "The fix on " + rrLedger + " (!9917) needs a rebase."},
		"html pre":                {"Nightly build failed", "It failed:<pre>see " + rrLedger + " build log</pre>Can someone look?"},
		"html blockquote":         {"Nightly build failed", "<blockquote>" + rrLedger + " is red</blockquote>Can someone look?"},
		"inline code":             {"Nightly build failed", "The import of `" + rrLedger + "` panicked. Can someone look?"},
		"nbsp-indented line":      {"Nightly build failed", "It failed:\n\u00a0\u00a0at " + rrLedger + " main.go:12\nCan someone look?"},
		// Round 3's: CJK sides, full-width ASCII, GitHub's autolink, the
		// pull_request family, an API path.
		"CJK, Chinese":               {"Review comments", "仓库 " + rrLedger + " 的PR9917需要rebase"},
		"CJK, Japanese":              {"Review comments", "リポジトリ " + rrLedger + " のPR9917はリベースが必要です"},
		"full-width PR":              {"Review comments", "ＰＲ 9917 on " + rrLedger + " needs a rebase."},
		"GH-N":                       {"Review comments", "GH-9917 on " + rrLedger + " needs a rebase."},
		"underscored pull_request N": {"Review comments", "pull_request 9917 on " + rrLedger + " needs a rebase."},
		"PullRequest":                {"Review comments", "The PullRequest on " + rrLedger + " needs a rebase."},
		"/pulls/N":                   {"Review comments", "On " + rrLedger + ", see /pulls/9917 for the rebase."},
		// #1440's round 1: CJK words for a pull request, the prolonged mark.
		"ja プルリク":   {"Review comments", "リポジトリ " + rrLedger + " のプルリク9917をレビュー"},
		"zh 拉取请求":   {"Review comments", "仓库 " + rrLedger + " 的拉取请求9917需要rebase"},
		"ko 풀 리퀘스트": {"Review comments", "저장소 " + rrLedger + " 풀 리퀘스트 9917 확인 부탁"},
		"after ー":   {"Review comments", "リポジトリ " + rrLedger + " のサーバーPR9917を確認"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newExactRouteFixture(t)
			f.withOrigins(rrLedger, rrParcel)
			_, m := f.pluginMessageWith(t, "pr-shape-"+strings.ReplaceAll(name, " ", "-"), c.subject, c.body)
			r := parseRefusal(t, f.chiefRoute(t, messageRoute(m.ID)))
			if r.Refused != RefusedNoExactTarget || !r.surfaced() {
				t.Fatalf("refusal: %+v", r)
			}
			if got := f.routeTargets(t); len(got) != 0 {
				t.Fatalf("routed to %v", got)
			}
		})
	}
}

// TestATaskLinkBeatsItsRepoField (round 1's F4): the task is linked to
// routeSID (it worked it) and its repo field is acme-labs/parcel-ui, which
// only otherRouteSID's checkout is on. The link decides: it routes to
// routeSID, and the repository is never consulted.
//
// RED by mutation: the fallback taken whatever the identifiers found (two
// targets, refused).
func TestATaskLinkBeatsItsRepoField(t *testing.T) {
	f := newExactRouteFixture(t)
	f.withOrigins(rrLedger, rrParcel)
	n, err := f.srv.ext.Notes.Create(f.asOwner, notes.Note{Title: "Tidy the parcel labels", Body: "They overflow.",
		Status: "open", Repo: rrParcel})
	if err != nil {
		t.Fatal(err)
	}
	f.linkTask(t, n, routeSID, notes.RoleWorked)
	if text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`); refusedAs(text) != "" {
		t.Fatalf("route: %s", text)
	}
	if got := f.routeTargets(t); !reflect.DeepEqual(got, []string{routeSID}) {
		t.Fatalf("routed to %v, want the linked session [%s]", got, routeSID)
	}
}
