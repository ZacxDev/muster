package mirrorhost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

// fakeCairn answers each verb (args[0]) with a canned (stdout, exit, err) and
// records every call.
type fakeCairn struct {
	mu    sync.Mutex
	calls [][]string
	verbs map[string]fakeCairnAnswer
}

type fakeCairnAnswer struct {
	out  string
	exit int
	err  error
}

func (f *fakeCairn) run(_ context.Context, bin string, args []string) ([]byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{bin}, args...))
	a, ok := f.verbs[args[0]]
	if !ok {
		return nil, 99, nil
	}
	return []byte(a.out), a.exit, a.err
}

func (f *fakeCairn) reader() *CairnReader {
	return &CairnReader{On: true, Run: f.run, LookPath: func(name string) (string, error) { return "/opt/bin/" + name, nil },
		Stat: func(string) (os.FileInfo, error) { return dirInfo{}, nil }}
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
				"arcs": {out: arcsNoneJSON}}}
			got := f.reader().Read(context.Background(), arcTestSID, arcTestCwd)
			if got.Status != c.want {
				t.Fatalf("status %q (detail %q), want %q", got.Status, got.Detail, c.want)
			}
			// The read is exactly the memberships verb, routed by the session's cwd.
			want := []string{"/opt/bin/cairn", "arc-memberships", "--session", arcTestSID, "--repo", arcTestCwd, "--json"}
			if len(f.calls) == 0 || !reflect.DeepEqual(f.calls[0], want) {
				t.Fatalf("first call %v, want %v", f.calls, want)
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
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {exit: 3}, "arcs": {out: arcsListingJSON}}}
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

// arcsListingJSON is `cairn arcs --repo <cwd> --json` (schema 1): newest
// registration first, as the store sorts it, with fields this reader ignores.
// Each arc's dates are distinct; the summary commit dates are deliberately in
// a DIFFERENT order from the registrations, so a reader that re-sorted by the
// shown date would put a different arc first.
const arcsListingJSON = `{"schema": 1, "status": "arcs-listed", "scope": "gadget", "damaged": false, "future": [1],
  "arcs": [
    {"home": "gadget", "slug": "dd-newest", "status": "unknown", "registered_at": "2000-01-09T00:00:00Z", "summary": null},
    {"home": "gadget", "slug": "cc-second", "status": "open", "registered_at": "2000-01-08T00:00:00Z",
     "summary": {"committed_at": "2000-01-02T00:00:00Z", "commit": "ignored"}},
    {"home": "other-scope", "slug": "bb-third", "status": "closed", "registered_at": "2000-01-07T00:00:00Z",
     "summary": {"committed_at": "2000-01-06T00:00:00Z"}},
    {"home": "gadget", "slug": "aa-fourth", "status": "unknown", "registered_at": "2000-01-05T00:00:00Z", "summary": null}
  ]}`

// arcsNoneJSON is the store saying it holds no arc for the repo.
const arcsNoneJSON = `{"schema": 1, "status": "no-arc-registered", "scope": "gadget", "damaged": false, "arcs": []}`

// TestTheNoArcFallbackIsOneStructuredCall: the repo's arcs come from ONE call,
// `arcs --repo <cwd> --json`, kept in the store's order, the first three; each
// dated by its summary's commit, else its registration.
func TestTheNoArcFallbackIsOneStructuredCall(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{
		"arc-memberships": {out: noMembershipJSON},
		"arcs":            {out: arcsListingJSON},
	}}
	got := mirror.NormalizeCairnArc(f.reader().Read(context.Background(), arcTestSID, arcTestCwd))
	want := []mirror.CairnArcItem{
		{Home: "gadget", Slug: "dd-newest", Status: "unknown", Date: "2000-01-09T00:00:00Z", DateSource: mirror.CairnDateRegistered},
		{Home: "gadget", Slug: "cc-second", Status: "open", Date: "2000-01-02T00:00:00Z", DateSource: mirror.CairnDateSummaryCommit},
		{Home: "other-scope", Slug: "bb-third", Status: "closed", Date: "2000-01-06T00:00:00Z", DateSource: mirror.CairnDateSummaryCommit},
	}
	if got.Status != mirror.CairnNoArc || got.RecentStatus != "" || got.Damaged || !reflect.DeepEqual(got.Recent, want) {
		t.Fatalf("got %+v\nwant recent %+v", got, want)
	}
	wantCalls := [][]string{
		{"/opt/bin/cairn", "arc-memberships", "--session", arcTestSID, "--repo", arcTestCwd, "--json"},
		{"/opt/bin/cairn", "arcs", "--repo", arcTestCwd, "--json"},
	}
	if !reflect.DeepEqual(f.calls, wantCalls) {
		t.Fatalf("calls %v, want %v", f.calls, wantCalls)
	}
}

// TestOnlyTheStoreSayingNoneMeansNone: exit 0 with no-arc-registered or
// scope-absent is the one way to an empty, READ listing; every other outcome
// of the listing — one per exit code, a non-document, registrations
// unconfigured, a listed status naming nothing — says it was NOT read.
func TestOnlyTheStoreSayingNoneMeansNone(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer fakeCairnAnswer
		want   string // RecentStatus; "" = read, and empty
		none   string // RecentNone when read and empty
	}{
		{"exit 0, no-arc-registered", fakeCairnAnswer{out: arcsNoneJSON}, "", mirror.CairnNoneRegistered},
		{"exit 0, scope-absent", fakeCairnAnswer{out: `{"schema":1,"status":"scope-absent","scope":"gadget","damaged":false,"arcs":[]}`}, "", mirror.CairnNoneVisible},
		{"exit 0, registrations-unconfigured", fakeCairnAnswer{out: `{"schema":1,"status":"registrations-unconfigured","arcs":[]}`}, mirror.CairnError, ""},
		{"exit 0, arcs-listed naming none", fakeCairnAnswer{out: `{"schema":1,"status":"arcs-listed","arcs":[]}`}, mirror.CairnError, ""},
		{"exit 0, an unknown status", fakeCairnAnswer{out: `{"schema":1,"status":"maybe","arcs":[]}`}, mirror.CairnError, ""},
		{"exit 0, another schema", fakeCairnAnswer{out: `{"schema":2,"status":"no-arc-registered","arcs":[]}`}, mirror.CairnError, ""},
		{"exit 0, text (a store before the JSON listing)", fakeCairnAnswer{out: "cairn-arcs: status=no-arc-registered scope=gadget\n"}, mirror.CairnError, ""},
		{"exit 2 (usage)", fakeCairnAnswer{exit: 2}, mirror.CairnError, ""},
		{"exit 3 (nothing read)", fakeCairnAnswer{exit: 3}, mirror.CairnUnreachable, ""},
		{"exit 5 (malformed, or too old for the JSON listing)", fakeCairnAnswer{exit: 5}, mirror.CairnError, ""},
		{"exit 11 (unrouted)", fakeCairnAnswer{exit: 11}, mirror.CairnScopeUnrouted, ""},
		{"the client timed out", fakeCairnAnswer{err: context.DeadlineExceeded}, mirror.CairnUnreachable, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: noMembershipJSON}, "arcs": c.answer}}
			got := mirror.NormalizeCairnArc(f.reader().Read(context.Background(), arcTestSID, arcTestCwd))
			if got.Status != mirror.CairnNoArc || got.RecentStatus != c.want || got.RecentNone != c.none || got.Recent != nil {
				t.Fatalf("%+v, want status no-arc, recentStatus %q, recentNone %q, no recent arcs", got, c.want, c.none)
			}
		})
	}
}

// TestADamagedStoreIsCarried: either answer's damaged flag reaches the wire.
func TestADamagedStoreIsCarried(t *testing.T) {
	for name, verbs := range map[string]map[string]fakeCairnAnswer{
		"memberships": {"arc-memberships": {out: strings.Replace(memberOfJSON, `"damaged": false`, `"damaged": true`, 1)}},
		"arcs":        {"arc-memberships": {out: noMembershipJSON}, "arcs": {out: strings.Replace(arcsListingJSON, `"damaged": false`, `"damaged": true`, 1)}},
	} {
		f := &fakeCairn{verbs: verbs}
		if got := mirror.NormalizeCairnArc(f.reader().Read(context.Background(), arcTestSID, arcTestCwd)); !got.Damaged {
			t.Fatalf("%s: damaged not carried: %+v", name, got)
		}
	}
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: memberOfJSON}}}
	if got := f.reader().Read(context.Background(), arcTestSID, arcTestCwd); got.Damaged {
		t.Fatalf("an undamaged store reads as damaged: %+v", got)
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
// dirInfo is a directory's FileInfo, for a Stat that says the cwd exists.
type dirInfo struct{ os.FileInfo }

func (dirInfo) IsDir() bool { return true }

// TestAGoneWorkingDirectoryIsNotAMissingClient: a session whose directory was
// deleted answers cairn-error naming the directory — never cairn-missing —
// and runs nothing; the real Stat is used.
func TestAGoneWorkingDirectoryIsNotAMissingClient(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: memberOfJSON}}}
	r := f.reader()
	r.Stat = nil
	gone := filepath.Join(t.TempDir(), "deleted")
	got := r.Read(context.Background(), arcTestSID, gone)
	if got.Status != mirror.CairnError || !strings.HasPrefix(got.Detail, "cwd-missing:") || len(f.calls) != 0 {
		t.Fatalf("a gone cwd: %+v, calls %v", got, f.calls)
	}
	// Positive control: an existing directory is read.
	if got := r.Read(context.Background(), arcTestSID, t.TempDir()); got.Status != mirror.CairnFound {
		t.Fatalf("an existing cwd: %+v", got)
	}
}

func TestTheConfiguredBinaryIsTheOneRun(t *testing.T) {
	f := &fakeCairn{verbs: map[string]fakeCairnAnswer{"arc-memberships": {out: memberOfJSON}}}
	r := f.reader()
	r.Bin = "cairn-real"
	_ = r.Read(context.Background(), arcTestSID, arcTestCwd)
	if len(f.calls) != 1 || f.calls[0][0] != "/opt/bin/cairn-real" {
		t.Fatalf("calls %v", f.calls)
	}
}
