package mirrorhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE SEARCH AGAINST THE CLIENT'S OWN OUTPUT. testdata/cairn-search holds
// what `cairn search --json` printed (<name>.json, byte for byte) and the
// exit code it returned (<name>.exit), produced by the Cairn client's own
// code at the commit that introduced `search --json` — not written by hand.
//
// How they were produced: the client's source at that commit was exported to
// a temporary directory and one throwaway test was added to its
// internal/client package (never committed there). It used that package's
// own test fixtures (its ledgerHost cache store and seedSearchFixtures
// entries) and ran its CLI entry point four times, saving stdout and the exit:
//
//	repo-hit-from-cache   search --json --repo <fixture repo> -- synthetic
//	                      (the consumer's own argv shape; the store unreachable,
//	                      so it is served from cache with its state_detail)
//	hit-partial-declared  search --json --scope beta-notes --no-sync -- clutch plate glazes
//	                      (a broken entry beside the hit, and a declared marker
//	                      the store does not know)
//	no-match              search --json --scope beta-notes --no-sync -- zygomorphic quokka
//	unreadable            search --json --scope alpha-notes --no-sync -- synthetic
//	                      (every entry broken: exit 3 WITH a document)
//
// Each expectation below is a literal read off the golden by eye. The
// goldens' state_detail is deliberately absent from every expectation: the
// host never decodes it (it names the store's address).

func goldenSearch(t *testing.T, name string) mirror.CairnSearch {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("testdata", "cairn-search", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "cairn-search", name+".exit"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSearch{out: string(out), exit: code}
	return mirror.NormalizeCairnSearch(f.reader().Search(context.Background(), arcTestCwd, "q"))
}

// TestNothingOfTheClientsStateDetailLeavesTheHost: the golden's state_detail
// names the store's address; nothing of it is in what the host sends.
func TestNothingOfTheClientsStateDetailLeavesTheHost(t *testing.T) {
	raw, _ := os.ReadFile(filepath.Join("testdata", "cairn-search", "repo-hit-from-cache.json"))
	if !strings.Contains(string(raw), "127.0.0.1:1 unreachable") {
		t.Fatal("instrument check: the golden no longer carries the address")
	}
	sent, err := json.Marshal(goldenSearch(t, "repo-hit-from-cache"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"127.0.0.1", "unreachable", "SERVED FROM CACHE", "revision"} {
		if strings.Contains(string(sent), leak) {
			t.Errorf("the host's answer carries %q: %s", leak, sent)
		}
	}
}

func TestTheSearchReadsTheClientsOwnOutput(t *testing.T) {
	t.Run("repo-hit-from-cache", func(t *testing.T) {
		got := goldenSearch(t, "repo-hit-from-cache")
		want := mirror.CairnSearch{Status: mirror.CairnHits, ServedFrom: "cache", Threshold: 0.6, EntriesSearched: 1, HunksTotal: 2, Matched: 2,
			Hunks: []mirror.CairnHunk{
				{Entry: "alpha-notes/one", Heading: "What it is", Path: "alpha-notes/one.md", LineStart: 8, LineEnd: 8, Score: 1, Kind: "line",
					Sensitivity: "client-confidential", Text: "synthetic."},
				{Entry: "alpha-notes/one", Heading: "Nuance / work-history", Path: "alpha-notes/one.md", LineStart: 16, LineEnd: 16, Score: 1, Kind: "line",
					Sensitivity: "client-confidential", Text: "- 2000-01-01: synthetic."},
			}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got\n%+v\nwant\n%+v", got, want)
		}
	})
	t.Run("hit-partial-declared", func(t *testing.T) {
		got := goldenSearch(t, "hit-partial-declared")
		want := mirror.CairnSearch{Status: mirror.CairnHits, ServedFrom: "cache", Threshold: 0.6, EntriesSearched: 3, HunksTotal: 1, Matched: 1,
			Malformed: 1,
			Hunks: []mirror.CairnHunk{
				{Entry: "beta-notes/clutch", Heading: "Nuance / work-history", Path: "beta-notes/clutch.md", LineStart: 13, LineEnd: 13, Score: 1,
					Kind: "line", Sensitivity: "client-confidential", SensitivityDeclared: true, DeclaredSensitivity: "top-secret",
					Text: "- 2000-04-03: the clutch plate glazes when slipped."},
			}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got\n%+v\nwant\n%+v", got, want)
		}
	})
	t.Run("no-match", func(t *testing.T) {
		got := goldenSearch(t, "no-match")
		want := mirror.CairnSearch{Status: mirror.CairnNoHits, ServedFrom: "cache", Threshold: 0.6, EntriesSearched: 3}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got\n%+v\nwant\n%+v", got, want)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		got := goldenSearch(t, "unreadable")
		if got.Status != mirror.CairnSearchScopeUnreadable || got.Malformed != 1 || mirror.CairnSearchRead(got.Status) {
			t.Fatalf("got %+v", got)
		}
	})
}
