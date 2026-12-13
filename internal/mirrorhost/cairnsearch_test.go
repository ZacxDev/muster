package mirrorhost

import (
	"context"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST'S SEARCH against a FAKE Cairn client (CairnReader.RunSearch): the
// one fixed argv, the query its own element after "--"; every exit code
// mapped to its status by the code (and, for 2, the too-old rule); the
// document read strictly enough that a missing piece is an error.

// fakeSearch answers every search with one canned (stdout, stderr, exit, err)
// and records every argv.
type fakeSearch struct {
	out, stderr string
	truncated   bool
	exit        int
	err         error
	calls       [][]string
}

func (f *fakeSearch) run(_ context.Context, bin string, args []string) ([]byte, []byte, bool, int, error) {
	f.calls = append(f.calls, append([]string{bin}, args...))
	return []byte(f.out), []byte(f.stderr), f.truncated, f.exit, f.err
}

func (f *fakeSearch) reader() *CairnReader {
	return &CairnReader{On: true, RunSearch: f.run, LookPath: func(name string) (string, error) { return "/opt/bin/" + name, nil },
		Stat: func(string) (os.FileInfo, error) { return dirInfo{}, nil }}
}

// searchHitsJSON is a served live search with two hunks, out of score order,
// carrying a field the reader does not rely on.
const searchHitsJSON = `{"schema":1,"verb":"search","status":"search-hit","scope":"personal","query":"rollout plan","threshold":0.25,
 "served_from":"live","entries_searched":17,"hunks_total":93,"future_field":{"x":1},"malformed":[],
 "hunks":[
  {"entry":"gadget/notes.md","heading":"Rollout","path":"gadget/notes.md","line_start":4,"line_end":9,"score":0.41,
   "kind":"line","sensitivity":"internal","sensitivity_declared":true,"text":"roll it to half the fleet first"},
  {"entry":"gadget/plan.md","heading":"Plan","path":"gadget/plan.md","line_start":1,"line_end":3,"score":0.87,
   "kind":"entry-name","sensitivity":"internal","sensitivity_declared":false,"declared_sensitivity":"hush","text":"the plan is two waves","session":"abc"}
 ]}`

const searchNoHitsJSON = `{"schema":1,"verb":"search","status":"search-no-match","scope":"personal","query":"q","threshold":0.25,
 "served_from":"cache","state_detail":"store unreachable; cache synced 3h ago","entries_searched":17,"hunks_total":93,
 "malformed":[{"entry":"a/broken.md","reason":"bad front matter"},{"entry":"a/other.md","reason":"x"}],"hunks":[]}`

// searchUnreadableJSON is exit 3's document when the scope was read but no
// entry in it parsed.
const searchUnreadableJSON = `{"schema":1,"verb":"search","status":"search-unreadable","scope":"personal","query":"q",
 "malformed":[{"entry":"a/one.md"},{"entry":"a/two.md"},{"entry":"a/three.md"}],"hunks":[]}`

// The stderr an old client prints for the flag it does not know, as measured
// from a client that predates `search --json`.
const oldClientFlagStderr = `cairn: search does not accept "--json" (accepts: --scope, --repo, --no-sync, --all-scopes, --ref-to, --tag)` + "\n"

func TestTheSearchRunsOneFixedArgvWithTheQueryAfterDashDash(t *testing.T) {
	// Every shell and option metacharacter a query might carry, and a leading
	// dash: one argv element, after "--", untouched.
	query := `--repo /etc $(touch x); "a" 'b' | c && d > e`
	f := &fakeSearch{out: searchHitsJSON}
	got := f.reader().Search(context.Background(), arcTestCwd, query)
	want := [][]string{{"/opt/bin/cairn", "search", "--json", "--repo", arcTestCwd, "--", query}}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("argv %q, want %q", f.calls, want)
	}
	if got.Status != mirror.CairnHits {
		t.Fatalf("status %q (%q)", got.Status, got.Detail)
	}
}

func TestTheSearchMapsEveryExitToItsStatus(t *testing.T) {
	for _, c := range []struct {
		name string
		f    fakeSearch
		want string
	}{
		{"exit 0, hunks", fakeSearch{out: searchHitsJSON}, mirror.CairnHits},
		{"exit 0, no hunks", fakeSearch{out: searchNoHitsJSON}, mirror.CairnNoHits},
		{"exit 0, not JSON", fakeSearch{out: "hunk 1: rollout\n"}, mirror.CairnError},
		{"exit 0, two documents", fakeSearch{out: searchNoHitsJSON + searchNoHitsJSON}, mirror.CairnError},
		{"exit 0, scope-absent", fakeSearch{out: `{"schema":1,"verb":"search","status":"scope-absent","hunks":[]}`}, mirror.CairnSearchScopeAbsent},
		{"exit 0, an unknown status", fakeSearch{out: strings.Replace(searchHitsJSON, "search-hit", "search-maybe", 1)}, mirror.CairnError},
		{"exit 0, a later schema", fakeSearch{out: strings.Replace(searchHitsJSON, `"schema":1`, `"schema":2`, 1)}, mirror.CairnError},
		{"exit 0, hit naming no hunk", fakeSearch{out: strings.Replace(searchNoHitsJSON, "search-no-match", "search-hit", 1)}, mirror.CairnError},
		{"exit 0, no-match with hunks", fakeSearch{out: strings.Replace(searchHitsJSON, "search-hit", "search-no-match", 1)}, mirror.CairnError},
		{"exit 0, no hunks list", fakeSearch{out: `{"status":"search-no-match","served_from":"live","threshold":0,"entries_searched":0,"hunks_total":0}`}, mirror.CairnError},
		{"exit 0, unknown served_from", fakeSearch{out: strings.Replace(searchNoHitsJSON, `"cache"`, `"stale"`, 1)}, mirror.CairnError},
		{"exit 0, no counts", fakeSearch{out: `{"status":"search-no-match","served_from":"live","hunks":[]}`}, mirror.CairnError},
		{"exit 0, stdout past its cap", fakeSearch{out: searchHitsJSON, truncated: true}, mirror.CairnError},
		{"exit 2, an old client: unknown flag", fakeSearch{exit: 2, stderr: oldClientFlagStderr}, mirror.CairnTooOld},
		{"exit 2, an old client: unknown verb", fakeSearch{exit: 2, stderr: `cairn: unknown subcommand "search" (one of: sync, recall)`}, mirror.CairnTooOld},
		{"exit 2, another usage refusal", fakeSearch{exit: 2, stderr: `cairn: search: --repo is not a directory`}, mirror.CairnError},
		{"exit 2, silent", fakeSearch{exit: 2}, mirror.CairnError},
		{"exit 3, no document: unreachable and no cache", fakeSearch{exit: 3}, mirror.CairnUnreachable},
		{"exit 3, a search-unreadable document", fakeSearch{exit: 3, out: searchUnreadableJSON}, mirror.CairnSearchScopeUnreadable},
		{"exit 3, a document of another status", fakeSearch{exit: 3, out: searchHitsJSON}, mirror.CairnUnreachable},
		{"exit 3, not a document", fakeSearch{exit: 3, out: "cairn: unreachable\n"}, mirror.CairnUnreachable},
		{"exit 3 naming --json is not too old", fakeSearch{exit: 3, stderr: oldClientFlagStderr}, mirror.CairnUnreachable},
		{"exit 5, refused archive", fakeSearch{exit: 5}, mirror.CairnError},
		{"exit 11, unrouted", fakeSearch{exit: 11}, mirror.CairnScopeUnrouted},
		{"the client is gone", fakeSearch{err: exec.ErrNotFound}, mirror.CairnMissing},
		{"the client timed out", fakeSearch{err: context.DeadlineExceeded}, mirror.CairnUnreachable},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := c.f
			got := mirror.NormalizeCairnSearch(f.reader().Search(context.Background(), arcTestCwd, "rollout plan"))
			if got.Status != c.want {
				t.Fatalf("status %q (detail %q), want %q", got.Status, got.Detail, c.want)
			}
			if !mirror.CairnSearchRead(got.Status) && (got.Hunks != nil || got.ServedFrom != "") {
				t.Fatalf("a status that read nothing carries a read's fields: %+v", got)
			}
		})
	}
}

// TestAServedSearchCarriesTheReliedOnFieldsHighestScoreFirst.
func TestAServedSearchCarriesTheReliedOnFieldsHighestScoreFirst(t *testing.T) {
	f := &fakeSearch{out: searchHitsJSON}
	got := mirror.NormalizeCairnSearch(f.reader().Search(context.Background(), arcTestCwd, "rollout plan"))
	want := mirror.CairnSearch{Status: mirror.CairnHits, ServedFrom: "live", Threshold: 0.25, EntriesSearched: 17, HunksTotal: 93, Matched: 2,
		Hunks: []mirror.CairnHunk{
			{Entry: "gadget/plan.md", Heading: "Plan", Path: "gadget/plan.md", LineStart: 1, LineEnd: 3, Score: 0.87, Kind: "entry-name",
				Sensitivity: "internal", DeclaredSensitivity: "hush", Text: "the plan is two waves", Session: "abc"},
			{Entry: "gadget/notes.md", Heading: "Rollout", Path: "gadget/notes.md", LineStart: 4, LineEnd: 9, Score: 0.41, Kind: "line",
				Sensitivity: "internal", SensitivityDeclared: true, Text: "roll it to half the fleet first"},
		}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n%+v\nwant\n%+v", got, want)
	}
	nh := mirror.NormalizeCairnSearch((&fakeSearch{out: searchNoHitsJSON}).reader().Search(context.Background(), arcTestCwd, "q"))
	if nh.Status != mirror.CairnNoHits || nh.ServedFrom != "cache" || nh.Hunks != nil || nh.EntriesSearched != 17 ||
		nh.Malformed != 2 || nh.StateDetail != "store unreachable; cache synced 3h ago" {
		t.Fatalf("no hits from cache: %+v", nh)
	}
	un := mirror.NormalizeCairnSearch((&fakeSearch{exit: 3, out: searchUnreadableJSON}).reader().Search(context.Background(), arcTestCwd, "q"))
	if un.Status != mirror.CairnSearchScopeUnreadable || un.Malformed != 3 || mirror.CairnSearchRead(un.Status) {
		t.Fatalf("an unreadable scope: %+v", un)
	}
}

// TestTheHostRefusesABadQueryAndRunsNothing: whatever muster checked, the host
// validates the query again before anything runs; an off reader and a
// missing client run nothing either.
func TestTheHostRefusesABadQueryAndRunsNothing(t *testing.T) {
	for _, q := range []string{"", "  ", "a\nb", "a\x00b", strings.Repeat("q", 201)} {
		f := &fakeSearch{out: searchHitsJSON}
		if got := f.reader().Search(context.Background(), arcTestCwd, q); got.Status != mirror.CairnError || len(f.calls) != 0 {
			t.Fatalf("query %q: %+v, ran %v", q, got, f.calls)
		}
	}
	f := &fakeSearch{out: searchHitsJSON}
	off := f.reader()
	off.On = false
	if got := off.Search(context.Background(), arcTestCwd, "q"); got.Status != mirror.CairnDisabled ||
		got.Detail != "this host's muster-mirror runs without the Cairn search (MUSTER_MIRROR_CAIRN)" || len(f.calls) != 0 {
		t.Fatalf("off: %+v ran %v", got, f.calls)
	}
	gone := f.reader()
	gone.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if got := gone.Search(context.Background(), arcTestCwd, "q"); got.Status != mirror.CairnMissing || len(f.calls) != 0 {
		t.Fatalf("no client: %+v ran %v", got, f.calls)
	}
	// Positive control: the same reader with a good query runs once.
	if got := f.reader().Search(context.Background(), arcTestCwd, strings.Repeat("q", 200)); got.Status != mirror.CairnHits || len(f.calls) != 1 {
		t.Fatalf("a 200-byte query: %+v ran %v", got, f.calls)
	}
}
