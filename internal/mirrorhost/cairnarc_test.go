package mirrorhost

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST'S ARC READ against a FAKE Cairn client (CairnReader.Run): every exit
// code the memberships read can give, mapped to its status by the exit code
// alone; the fields the reader relies on; and the no-arc fallback's recency
// order. The fixtures are the client's own output shapes.

// fakeCairn answers each verb (args[0]) with a canned (stdout, exit, err),
// keyed further by the arc slug for arc-show, and records every call.
type fakeCairn struct {
	mu    sync.Mutex
	calls [][]string
	dirs  []string
	verbs map[string]fakeCairnAnswer
	shows map[string]fakeCairnAnswer
}

type fakeCairnAnswer struct {
	out  string
	exit int
	err  error
}

func (f *fakeCairn) run(_ context.Context, bin string, args []string, dir string) ([]byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{bin}, args...))
	f.dirs = append(f.dirs, dir)
	a, ok := f.verbs[args[0]]
	if args[0] == "arc-show" {
		for i, x := range args {
			if x == "--slug" && i+1 < len(args) {
				a, ok = f.shows[args[i+1]]
			}
		}
	}
	if !ok {
		return nil, 99, nil
	}
	return []byte(a.out), a.exit, a.err
}

func (f *fakeCairn) reader() *CairnReader {
	return &CairnReader{On: true, Run: f.run, LookPath: func(name string) (string, error) { return "/opt/bin/" + name, nil }}
}

const (
	arcTestSID = "0b1e5c2a-7777-4a4a-8b8b-00000000aa01"
	arcTestCwd = "/work/projects/gadget"
)

// memberOfJSON is a member-of answer with two arcs, in the store's order
// (home, then slug), carrying fields the reader does not rely on as well.
const memberOfJSON = `{
  "schema": 1,
  "status": "member-of",
  "session": "0b1e5c2a-7777-4a4a-8b8b-00000000aa01",
  "damaged": false,
  "future_field": {"x": 1},
  "arcs": [
    {"home": "alpha-notes", "slug": "billing-cutover", "status": "unknown", "role": "wrote",
     "repo_path": "ignored", "summary": {"committed_at": "2000-01-03T04:05:06Z", "commit": "c0ffee1",
       "state_now": ["migrated the first ledger"], "state_now_count": 4,
       "next_steps": ["drain the old queue", "flip the flag"], "next_steps_count": 2}},
    {"home": "alpha-notes", "slug": "gadget-rollout", "status": "open", "role": "originated",
     "summary": {"committed_at": "2000-01-02T00:00:00Z", "commit": "beef002",
       "state_now": ["half the fleet runs it"], "state_now_count": 1,
       "next_steps": ["roll the rest"], "next_steps_count": 1}}
  ]
}
`

const noMembershipJSON = `{"schema": 1, "status": "no-membership", "session": "x", "damaged": false, "arcs": []}`

func TestTheArcReadMapsEveryExitToItsStatus(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer fakeCairnAnswer
		want   string
	}{
		{"exit 0, member-of", fakeCairnAnswer{out: memberOfJSON}, mirror.CairnFound},
		{"exit 0, no-membership", fakeCairnAnswer{out: noMembershipJSON}, mirror.CairnNoArc},
		{"exit 0, registrations-unconfigured", fakeCairnAnswer{out: `{"status":"registrations-unconfigured","arcs":[]}`}, mirror.CairnError},
		{"exit 0, member-of naming no arc", fakeCairnAnswer{out: `{"status":"member-of","arcs":[]}`}, mirror.CairnError},
		{"exit 0, an unknown status", fakeCairnAnswer{out: `{"status":"maybe","arcs":[]}`}, mirror.CairnError},
		{"exit 0, not JSON", fakeCairnAnswer{out: "cairn-memberships: status=member-of\n"}, mirror.CairnError},
		{"exit 2 (usage)", fakeCairnAnswer{exit: 2}, mirror.CairnError},
		{"exit 3 (nothing read)", fakeCairnAnswer{exit: 3}, mirror.CairnUnreachable},
		{"exit 5 (malformed)", fakeCairnAnswer{exit: 5}, mirror.CairnError},
		{"exit 11 (unrouted)", fakeCairnAnswer{exit: 11}, mirror.CairnScopeUnrouted},
		{"exit 7 (unknown)", fakeCairnAnswer{exit: 7}, mirror.CairnError},
		{"the client is gone", fakeCairnAnswer{err: exec.ErrNotFound}, mirror.CairnMissing},
		{"the client timed out", fakeCairnAnswer{err: context.DeadlineExceeded}, mirror.CairnUnreachable},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": c.answer,
				"arcs": {out: "cairn-arcs: status=no-arc-registered scope=gadget\n"}}}
			got := f.reader().Read(context.Background(), arcTestSID, arcTestCwd)
			if got.Status != c.want {
				t.Fatalf("status %q (detail %q), want %q", got.Status, got.Detail, c.want)
			}
			// The read is exactly the memberships verb, routed by the session's cwd.
			want := []string{"/opt/bin/cairn", "arc-memberships", "--session", arcTestSID, "--repo", arcTestCwd, "--json"}
			if len(f.calls) == 0 || !reflect.DeepEqual(f.calls[0], want) || f.dirs[0] != arcTestCwd {
				t.Fatalf("first call %v in %q, want %v in %q", f.calls, f.dirs, want, arcTestCwd)
			}
			// 🔴 Only no-membership runs the fallback: an unread store is never
			// followed by "the repo's arcs", which would read as no-arc.
			if ran := len(f.calls) > 1; ran != (c.want == mirror.CairnNoArc) {
				t.Fatalf("calls %v: the fallback ran=%v for status %q", f.calls, ran, got.Status)
			}
		})
	}
}

// TestExit3IsNeverNoArc pins the one confusion that matters most on its own:
// a store that was not read answers cairn-unreachable, with no recent arcs,
// whatever the listing would have said.
func TestExit3IsNeverNoArc(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {exit: 3}, "arcs": {out: arcsListing}}}
	got := mirror.NormalizeCairnArc(f.reader().Read(context.Background(), arcTestSID, arcTestCwd))
	if got.Status != mirror.CairnUnreachable || mirror.CairnStatusRead(got.Status) || got.Recent != nil || got.Arcs != nil {
		t.Fatalf("exit 3 answered %+v", got)
	}
}

// TestAFoundAnswerCarriesTheReliedOnFieldsInRoleOrder: originated before
// wrote, whatever the store's order; each arc's summary head, counts, commit
// and date; unknown fields ignored.
func TestAFoundAnswerCarriesTheReliedOnFieldsInRoleOrder(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: memberOfJSON}}}
	got := mirror.NormalizeCairnArc(f.reader().Read(context.Background(), arcTestSID, arcTestCwd))
	want := []mirror.CairnArcItem{
		{Home: "alpha-notes", Slug: "gadget-rollout", Status: "open", Role: "originated",
			StateNow: []string{"half the fleet runs it"}, StateNowCount: 1, NextSteps: []string{"roll the rest"}, NextStepsCount: 1,
			Commit: "beef002", Date: "2000-01-02T00:00:00Z", DateSource: mirror.CairnDateSummaryCommit},
		{Home: "alpha-notes", Slug: "billing-cutover", Status: "unknown", Role: "wrote",
			StateNow: []string{"migrated the first ledger"}, StateNowCount: 4, NextSteps: []string{"drain the old queue", "flip the flag"}, NextStepsCount: 2,
			Commit: "c0ffee1", Date: "2000-01-03T04:05:06Z", DateSource: mirror.CairnDateSummaryCommit},
	}
	if got.Status != mirror.CairnFound || !reflect.DeepEqual(got.Arcs, want) {
		t.Fatalf("got %+v\nwant arcs %+v", got, want)
	}
}

// arcsListing is `cairn arcs --repo` as the client prints it: an instance line,
// the store's freshness paragraph (whose prose holds a "- " nowhere at column
// 0), the header lines, and five arcs.
const arcsListing = `cairn: instance=a
🔴 SNAPSHOT, NOT THE SOURCE — seeded=2000-01-09T00:00:00Z. UNSTAMPED/UNREADABLE/NONE each mean the stated fact could not be established.

cairn-arcs: status=arcs-listed scope=gadget
  coverage: writes measured from entry trailers · reads NOT recorded
  statuses: open 1 · closed 0 · unknown 4

arcs: 5, ordered by home scope then slug
- gadget/aa-oldest · declared · status unknown · closing check · 2 members
- gadget/bb-summary · declared · status unknown · closing check · 1 member
- gadget/cc-reported · declared · status open · closing check · 3 members
- other-scope/dd-registered · inferred · status unknown · closing pr · 1 member
- gadget/ee-unreadable · declared · status unknown · closing check · 1 member`

// outline is an arc-show --outline answer with the given registered/reported
// dates and, when commit is set, a summary line.
func outline(home, slug, registered, reported, commit, committed string) fakeCairnAnswer {
	s := "cairn-arc: status=arc-found home=" + home + " slug=" + slug + " view=outline\n\nstatus: unknown\nclosing condition: check\n" +
		"registered: " + registered + " by tooling · reported by the tool at " + reported + "\n\n"
	if commit != "" {
		s += "summary: the registering tool's own word, read from notes/handoff.md at commit " + commit + " (committed " + committed + ")\n"
	} else {
		s += "summary: none registered\n"
	}
	return fakeCairnAnswer{out: s + "state_now: 2 items, 80 B\n"}
}

// TestTheNoArcFallbackIsTheReposMostRecentArcs: the repo's arcs, each dated by
// its summary's commit, else the reported date, else the registration —
// sorted newest first, three kept, and the counts say how many were listed and
// dated. Every date is distinct, and the newest of all is a REPORTED one, so an
// order that read only summary dates would put a different arc first.
func TestTheNoArcFallbackIsTheReposMostRecentArcs(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{
		"arc-memberships": {out: noMembershipJSON},
		"arcs":            {out: arcsListing},
	}, shows: map[string]fakeCairnAnswer{
		"aa-oldest":     outline("gadget", "aa-oldest", "2000-01-01T00:00:00Z", "2000-01-01T00:00:00Z", "a01", "2000-01-01T12:00:00Z"),
		"bb-summary":    outline("gadget", "bb-summary", "2000-01-08T00:00:00Z", "2000-01-08T00:00:00Z", "b02", "2000-01-05T00:00:00Z"),
		"cc-reported":   outline("gadget", "cc-reported", "2000-01-02T00:00:00Z", "2000-01-07T00:00:00Z", "", ""),
		"dd-registered": outline("other-scope", "dd-registered", "2000-01-04T00:00:00Z", "an unstated time", "", ""),
		"ee-unreadable": {exit: 3},
	}}
	got := mirror.NormalizeCairnArc(f.reader().Read(context.Background(), arcTestSID, arcTestCwd))
	want := []mirror.CairnArcItem{
		{Home: "gadget", Slug: "cc-reported", Status: "open", Date: "2000-01-07T00:00:00Z", DateSource: mirror.CairnDateReported},
		{Home: "gadget", Slug: "bb-summary", Status: "unknown", Commit: "b02", Date: "2000-01-05T00:00:00Z", DateSource: mirror.CairnDateSummaryCommit},
		{Home: "other-scope", Slug: "dd-registered", Status: "unknown", Date: "2000-01-04T00:00:00Z", DateSource: mirror.CairnDateRegistered},
	}
	if got.Status != mirror.CairnNoArc || got.RecentStatus != "" || got.RecentListed != 5 || got.RecentDated != 4 {
		t.Fatalf("got status %q recentStatus %q listed %d dated %d", got.Status, got.RecentStatus, got.RecentListed, got.RecentDated)
	}
	if !reflect.DeepEqual(got.Recent, want) {
		t.Fatalf("recent %+v\nwant %+v", got.Recent, want)
	}
	// Each arc is read by its OWN home, with fixed verbs only.
	var shows []string
	for _, c := range f.calls {
		if c[1] == "arc-show" {
			shows = append(shows, strings.Join(c[1:], " "))
		}
	}
	if !contains(shows, "arc-show --scope other-scope --slug dd-registered --outline") || len(shows) != 5 {
		t.Fatalf("arc-show calls %v", shows)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestANoArcWhoseListingFailedSaysSo: the store was read (no-arc), the
// listing was not — RecentStatus names why, and Recent is empty rather than a
// confident "no arcs".
func TestANoArcWhoseListingFailedSaysSo(t *testing.T) {
	for exit, want := range map[int]string{3: mirror.CairnUnreachable, 11: mirror.CairnScopeUnrouted, 2: mirror.CairnError} {
		f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: noMembershipJSON}, "arcs": {exit: exit}}}
		got := mirror.NormalizeCairnArc(f.reader().Read(context.Background(), arcTestSID, arcTestCwd))
		if got.Status != mirror.CairnNoArc || got.RecentStatus != want || got.Recent != nil {
			t.Fatalf("listing exit %d: %+v, want recentStatus %q", exit, got, want)
		}
	}
}

// TestAnOffOrClientlessHostRunsNothing: off answers cairn-disabled and a
// missing binary cairn-missing, neither running anything; an unreadable cwd
// is cairn-error.
func TestAnOffOrClientlessHostRunsNothing(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: memberOfJSON}}}
	off := f.reader()
	off.On = false
	if got := off.Read(context.Background(), arcTestSID, arcTestCwd); got.Status != mirror.CairnDisabled {
		t.Fatalf("off: %+v", got)
	}
	var nilReader *CairnReader
	if got := nilReader.Read(context.Background(), arcTestSID, arcTestCwd); got.Status != mirror.CairnDisabled {
		t.Fatalf("nil reader: %+v", got)
	}
	missing := f.reader()
	missing.Bin = "/nowhere/cairn"
	missing.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	if got := missing.Read(context.Background(), arcTestSID, arcTestCwd); got.Status != mirror.CairnMissing {
		t.Fatalf("missing: %+v", got)
	}
	if got := f.reader().Read(context.Background(), arcTestSID, ""); got.Status != mirror.CairnError {
		t.Fatalf("no cwd: %+v", got)
	}
	if len(f.calls) != 0 {
		t.Fatalf("ran %v", f.calls)
	}
}

// TestTheConfiguredBinaryIsTheOneRun: -cairn-bin is resolved and run.
func TestTheConfiguredBinaryIsTheOneRun(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: memberOfJSON}}}
	r := f.reader()
	r.Bin = "cairn-real"
	_ = r.Read(context.Background(), arcTestSID, arcTestCwd)
	if len(f.calls) != 1 || f.calls[0][0] != "/opt/bin/cairn-real" {
		t.Fatalf("calls %v", f.calls)
	}
}
