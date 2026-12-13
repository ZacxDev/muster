package mirror_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// THE SEARCH over the wire (cairnsearch.go): a REAL muster-mirror, its Cairn
// client faked at the runner seam, answering a real Service — bound to the
// host's owner and to the session the window runs now, the query reaching the
// client as its own argv element, and never asked of a host that does not
// advertise the search (one that reads arcs included).

// searchWireRunner answers every search with one hit and records each argv.
type searchWireRunner struct {
	mu    sync.Mutex
	calls [][]string
}

func (s *searchWireRunner) run(_ context.Context, _ string, args []string) ([]byte, []byte, bool, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, append([]string(nil), args...))
	return []byte(`{"schema":1,"verb":"search","status":"search-hit","served_from":"live","threshold":0.3,"entries_searched":4,"hunks_total":20,` +
		`"hunks":[{"entry":"alpha/notes.md","score":0.9,"sensitivity":"internal","sensitivity_declared":true,"text":"wire hit"}]}`), nil, false, 0, nil
}

func (s *searchWireRunner) ran() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]string(nil), s.calls...)
}

func TestARealHostSearchesItsSessionsStoreForItsOwnerOnly(t *testing.T) {
	r := newRig(t)
	sr := &searchWireRunner{}
	tok, _ := r.store.mint(t, 1, "srch")
	b := arcBackend(arcWireSID)
	connectArc(t, r, "srch", tok, b, &mirrorhost.CairnReader{On: true, RunSearch: sr.run,
		LookPath: func(n string) (string, error) { return "/opt/" + n, nil }})
	r.online(t, 1, "srch", "main")

	query := `rollout "plan" $(x)`
	s, err := r.svc.CairnSearch(asUser(1), "srch", "main", "", arcWireSID, query)
	if err != nil || s.Status != mirror.CairnHits || len(s.Hunks) != 1 || s.Hunks[0].Text != "wire hit" ||
		s.ServedFrom != mirror.CairnServedLive || s.Matched != 1 || s.ReadAt == 0 {
		t.Fatalf("owner's search: %v %+v", err, s)
	}
	calls := sr.ran()
	want := []string{"search", "--json", "--repo", b.cwd, "--", query}
	if len(calls) != 1 || strings.Join(calls[0], "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv %q, want %q", calls, want)
	}
	if _, err := r.svc.CairnSearch(asUser(2), "srch", "main", "", arcWireSID, query); !errors.Is(err, mirror.ErrHostOffline) {
		t.Fatalf("another owner: %v, want ErrHostOffline", err)
	}
	s, err = r.svc.CairnSearch(asUser(1), "srch", "main", "", "0b1e5c2a-7777-4a4a-8b8b-00000000cc03", query)
	if err != nil || s.Status != mirror.CairnNotVisible {
		t.Fatalf("a session the window does not run: %v %+v", err, s)
	}
	// A query the hub refuses is never sent.
	if _, err := r.svc.CairnSearch(asUser(1), "srch", "main", "", arcWireSID, "a\nb"); !errors.Is(err, mirror.ErrCairnSearchQuery) {
		t.Fatalf("a two-line query: %v, want ErrCairnSearchQuery", err)
	}
	if n := len(sr.ran()); n != 1 {
		t.Fatalf("the client ran %d times after the refusals, want 1", n)
	}
}

// TestAHostThatReadsArcsButPredatesTheSearchIsNeverAskedToSearch: a raw host
// advertising the arc read but NOT the search is refused with
// ErrCairnSearchUnsupported and sent nothing; the same raw host advertising
// the search IS sent the request, carrying the query.
func TestAHostThatReadsArcsButPredatesTheSearchIsNeverAskedToSearch(t *testing.T) {
	r := newRig(t)
	for _, advertise := range []bool{false, true} {
		host := map[bool]string{false: "srchold", true: "srchnew"}[advertise]
		tok, _ := r.store.mint(t, 1, host)
		hl := hello(host, true, "main")
		hl.Claude = []string{"main"}
		hl.CairnReport = true
		hl.CairnSearchReport = advertise
		raw, err := r.rawConnect(t, tok, hl)
		if err != nil {
			t.Fatal(err)
		}
		r.online(t, 1, host, "main")
		ctx, cancel := context.WithTimeout(asUser(1), 300*time.Millisecond)
		_, err = r.svc.CairnSearch(ctx, host, "main", "", arcWireSID, "rollout")
		cancel()
		asked := false
		raw.mu.Lock()
		for _, m := range raw.text {
			if m.Type == mirror.TypeCairnSearch && m.Gen == arcWireSID && m.CairnQuery == "rollout" {
				asked = true
			}
		}
		raw.mu.Unlock()
		if advertise != asked {
			t.Fatalf("advertise=%v: asked=%v (err %v)", advertise, asked, err)
		}
		if !advertise && !errors.Is(err, mirror.ErrCairnSearchUnsupported) {
			t.Fatalf("an older raw host: %v, want ErrCairnSearchUnsupported", err)
		}
	}
}

func TestValidCairnSearchQuery(t *testing.T) {
	for q, want := range map[string]string{
		"":                       "query is required: the words to search the session's store for",
		"   ":                    "query is required: the words to search the session's store for",
		strings.Repeat("é", 101): "query must be at most 200 bytes",
		"a\xffb":                 "query must be valid UTF-8 text",
		"a\nb":                   "query may not carry a control or invisible character (U+000A at byte 1)",
		"a\tb":                   "query may not carry a control or invisible character (U+0009 at byte 1)",
		"ab\x00":                 "query may not carry a control or invisible character (U+0000 at byte 2)",
		"a​b":                    "query may not carry a control or invisible character (U+200B at byte 1)",
		"a b":                    "query may not carry a control or invisible character (U+1680 at byte 1)",
		"a b":                    "query may not carry a control or invisible character (U+00A0 at byte 1)",
		"a‮b":                    "query may not carry a control or invisible character (U+202E at byte 1)",
		// Accepted: ordinary text, spaces, punctuation, a leading dash (it
		// follows "--"), and exactly 200 bytes.
		"rollout plan, wave 2":   "",
		"--repo /etc":            "",
		"état du déploiement":    "",
		strings.Repeat("é", 100): "",
	} {
		if got := mirror.ValidCairnSearchQuery(q); got != want {
			t.Errorf("ValidCairnSearchQuery(%q) = %q, want %q", q, got, want)
		}
	}
}

// TestNormalizeCairnSearchKeepsWhatTheWireMayCarry.
func TestNormalizeCairnSearchKeepsWhatTheWireMayCarry(t *testing.T) {
	if got := mirror.NormalizeCairnSearch(mirror.CairnSearch{Status: "fine"}); got.Status != mirror.CairnError {
		t.Fatalf("unknown status: %+v", got)
	}
	if got := mirror.NormalizeCairnSearch(mirror.CairnSearch{Status: mirror.CairnNoHits, ServedFrom: "stale"}); got.Status != mirror.CairnError {
		t.Fatalf("unknown served_from: %+v", got)
	}
	if got := mirror.NormalizeCairnSearch(mirror.CairnSearch{Status: mirror.CairnHits, ServedFrom: "live"}); got.Status != mirror.CairnError {
		t.Fatalf("hits with no hunk: %+v", got)
	}
	// A status that read nothing carries nothing a read would.
	un := mirror.NormalizeCairnSearch(mirror.CairnSearch{Status: mirror.CairnUnreachable, ServedFrom: "live", Matched: 3,
		Hunks: []mirror.CairnHunk{{Entry: "x", Score: 1}}})
	if un.ServedFrom != "" || un.Hunks != nil || un.Matched != 0 {
		t.Fatalf("unreachable kept a read's fields: %+v", un)
	}
	var many []mirror.CairnHunk
	for i := range 45 {
		many = append(many, mirror.CairnHunk{Entry: "e", Score: float64(i), Text: strings.Repeat("x", 1200)})
	}
	many = append(many, mirror.CairnHunk{Entry: "", Score: 99}, mirror.CairnHunk{Entry: "nan", Score: math.NaN()})
	got := mirror.NormalizeCairnSearch(mirror.CairnSearch{Status: mirror.CairnHits, ServedFrom: "cache", Hunks: many, Matched: 2})
	if len(got.Hunks) != 40 || got.Hunks[0].Score != 44 || got.Hunks[39].Score != 5 || got.Matched != 40 {
		t.Fatalf("kept %d hunks, first %v last %v, matched %d", len(got.Hunks), got.Hunks[0].Score, got.Hunks[len(got.Hunks)-1].Score, got.Matched)
	}
	if n := len([]rune(got.Hunks[0].Text)); n != 1000 {
		t.Fatalf("a hunk's text is %d runes, want the wire's 1000", n)
	}
}
