package landreview

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// backstop ends a test that hangs.
const backstop = 2 * time.Minute

// pauses has every wait of this package end at once (or never), and keeps them.
func pauses(t *testing.T, end bool) func() []time.Duration {
	t.Helper()
	var mu sync.Mutex
	var got []time.Duration
	old := after
	t.Cleanup(func() { after = old })
	after = func(d time.Duration) <-chan time.Time {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, d)
		c := make(chan time.Time, 1)
		if end {
			c <- time.Time{}
		}
		return c
	}
	return func() []time.Duration { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }
}

// board is the server for two reviewers side by side.
type board struct {
	mu      sync.Mutex
	claim   func(vendor string, asked int) bool // whether a review is due
	asked   map[string]int
	open    map[int64]bool // handed out and not answered
	given   []string       // "vendor verdict", "vendor none: why", "vendor stopped"
	twice   int
	head    string
	onGiven func(string)
}

func (b *board) Claim(_ context.Context, vendor string) (landverdict.Claim, bool, error) {
	b.mu.Lock()
	b.asked[vendor]++
	n := b.asked[vendor]
	b.mu.Unlock()
	if !b.claim(vendor, n) { // may block, so outside the lock
		return landverdict.Claim{}, false, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	id := int64(n)
	if vendor == landverdict.Codex {
		id += 1000
	}
	b.open[id] = true
	return landverdict.Claim{ID: id, Lease: "l", Vendor: vendor, Repo: "acme/widgets", Base: "main", HeadSHA: b.head}, true, nil
}

func (b *board) Finish(_ context.Context, c landverdict.Claim, a landverdict.Answer) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open[c.ID] {
		b.twice++
	}
	delete(b.open, c.ID)
	said := c.Vendor + " none: " + a.Why
	if a.Stopped {
		said = c.Vendor + " stopped"
	} else if a.Verdict != nil {
		said = c.Vendor + " " + a.Verdict.Verdict
	}
	b.given = append(b.given, said)
	if b.onGiven != nil {
		b.onGiven(said)
	}
	return nil
}

func newBoard(head string, claim func(string, int) bool) *board {
	return &board{claim: claim, asked: map[string]int{}, open: map[int64]bool{}, head: head}
}

// used is a Git whose clone is there already, as on a machine that reviewed before: two
// reviewers that both make it can be in each other's way.
func used(t *testing.T, url, head string) Git {
	t.Helper()
	g := Git{Cache: t.TempDir(), URL: func(string) string { return url }}
	dir, err := g.Prepare(context.Background(), landverdict.Claim{ID: 1, Vendor: landverdict.Claude, Repo: "acme/widgets", Base: "main", HeadSHA: head})
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(dir)
	return g
}

// runs is Run, which must come back by itself.
func runs(t *testing.T, ctx context.Context, b *board, g Git, rs []Reviewer) Result {
	t.Helper()
	done := make(chan Result, 1)
	go func() { done <- Run(ctx, b, g, rs) }()
	select {
	case res := <-done:
		b.mu.Lock()
		defer b.mu.Unlock()
		if len(b.open) != 0 || b.twice != 0 {
			t.Errorf("%d reviews were never answered, %d answered twice", len(b.open), b.twice)
		}
		return res
	case <-time.After(backstop):
		t.Fatal("the run did not end")
		panic("unreachable")
	}
}

// TestAFailureDoesNotIdleAReviewerWhileTheOtherWorks: Claude's first review fails and the
// server holds it back for two more asks. Codex has a long review on its hands until
// Claude gave its verdict.
func TestAFailureDoesNotIdleAReviewerWhileTheOtherWorks(t *testing.T) {
	url, head := repo(t)
	waits := pauses(t, true)
	mark := filepath.Join(t.TempDir(), "failed")
	rs := setup(t, "if [ ! -e '"+mark+"' ]; then : >'"+mark+"'; echo overloaded >&2; exit 1; fi\n"+say(claudeOK), codexSays(goodAnswer))
	answered := make(chan struct{})
	b := newBoard(head, func(vendor string, asked int) bool {
		if vendor == landverdict.Claude {
			return asked == 1 || asked == 4
		}
		if asked == 2 {
			select {
			case <-answered:
			case <-time.After(10 * time.Second):
			}
		}
		return asked <= 2
	})
	b.onGiven = func(said string) {
		if said == "claude approve" {
			close(answered)
		}
	}
	res := runs(t, context.Background(), b, used(t, url, head), rs)
	if res.Reviewed != 3 || !slices.Contains(b.given, "claude approve") {
		t.Fatalf("%+v; given %q", res, b.given)
	}
	// Never at once: a minute after the failure, and a minute after each "nothing is due".
	if got := waits(); len(got) < 3 || !slices.Equal(got[:3], []time.Duration{time.Minute, time.Minute, time.Minute}) {
		t.Errorf("it waited %v", got)
	}
}

// TestFailuresAreNotHurried, least of all when the next review would fail as well.
func TestFailuresAreNotHurried(t *testing.T) {
	var got []time.Duration
	for n := 1; n <= 6; n++ {
		got = append(got, failPause(n, "")/time.Minute)
	}
	if !slices.Equal(got, []time.Duration{1, 2, 4, 8, 10, 10}) {
		t.Errorf("minutes after each failure: %v", got)
	}
	for _, trouble := range []string{landverdict.SignIn, landverdict.Allowance} {
		if d := failPause(1, trouble); d != 10*time.Minute {
			t.Errorf("%s: %s", trouble, d)
		}
	}
	if askEvery <= callLimit {
		t.Errorf("asked every %s, and one ask may take %s", askEvery, callLimit)
	}
}

// TestTheRunEnds when nobody has anything to do, without waiting for a pause to pass.
func TestTheRunEnds(t *testing.T) {
	url, head := repo(t)
	for name, c := range map[string]struct {
		due  func(string, int) bool
		want []string
	}{
		"nothing is due":             {func(string, int) bool { return false }, nil},
		"one fails, the other idles": {func(v string, n int) bool { return v == landverdict.Codex && n == 1 }, []string{"codex none: "}},
		"one works, the other idles": {func(v string, n int) bool { return v == landverdict.Claude && n <= 3 }, []string{"claude approve", "claude approve", "claude approve"}},
	} {
		t.Run(name, func(t *testing.T) {
			pauses(t, false)
			b := newBoard(head, c.due)
			runs(t, context.Background(), b, used(t, url, head), setup(t, say(claudeOK), "echo overloaded >&2; exit 1"))
			if !slices.EqualFunc(b.given, c.want, strings.HasPrefix) {
				t.Errorf("given %q, want %q", b.given, c.want)
			}
		})
	}
}

// TestTheRunEndsForBothAtTheLimit: one reviewer always has work, and the other is not
// left to rest until it is done. Changes that cannot be reviewed, which are quick.
func TestTheRunEndsForBothAtTheLimit(t *testing.T) {
	url, head := repo(t)
	put(t, url, "bin", "\x00")
	var out []byte
	for _, a := range [][]string{{"checkout", "-q", head}, {"add", "bin"}, {"-c", "user.name=a", "-c", "user.email=a@example.test", "commit", "-q", "-m", "x"}, {"rev-parse", "HEAD"}} {
		var err error
		if out, err = exec.Command("git", append([]string{"-C", url}, a...)...).Output(); err != nil {
			t.Fatalf("git %v: %v", a, err)
		}
	}
	pauses(t, false)
	b := newBoard(strings.TrimSpace(string(out)), func(v string, _ int) bool { return v == landverdict.Claude })
	if res := runs(t, context.Background(), b, Git{Cache: t.TempDir(), URL: func(string) string { return url }}, setup(t, "exit 1", "exit 1")); res.Refused != maxPerPass || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
}

// TestAStopEndsARest and gives back what the other one was reading.
func TestAStopEndsARest(t *testing.T) {
	url, head := repo(t)
	pauses(t, false)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	b := newBoard(head, func(v string, n int) bool {
		if v == landverdict.Codex && n == 1 {
			stop()
			return true
		}
		return false
	})
	if res := runs(t, ctx, b, used(t, url, head), setup(t, say(claudeOK), codexSays(goodAnswer))); res.GivenBack != 1 || !slices.Equal(b.given, []string{"codex stopped"}) {
		t.Fatalf("%+v; given %q", res, b.given)
	}
}

// breaking puts a git on PATH whose first n fetches fail with words, and counts them.
func breaking(t *testing.T, n int, words string) func() int {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	body := "#!/bin/sh\nif [ \"$1\" = fetch ]; then\n  echo x >>'" + count + "'\n  n=0; while read -r _; do n=$((n+1)); done <'" + count + "'\n  if [ $n -le " +
		strconv.Itoa(n) + " ]; then echo '" + words + "' >&2; exit 128; fi\nfi\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int { b, _ := os.ReadFile(count); return strings.Count(string(b), "x") }
}

const broken = "error: RPC failed; curl 56 Recv failure: Connection reset by peer fetch-pack: unexpected disconnect while reading sideband packet fatal: early EOF"

// TestABrokenDownloadIsMadeAgain: two that break off cost a review nothing; one that
// always does is one failed attempt.
func TestABrokenDownloadIsMadeAgain(t *testing.T) {
	url, head := repo(t)
	for _, c := range []struct {
		breaks, fetches int
		given           string
		waits           []time.Duration
	}{
		{2, 3, "claude approve", []time.Duration{5 * time.Second, 15 * time.Second}},
		{99, 4, "claude none: prepare the change: git fetch", []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second}},
	} {
		waits := pauses(t, true)
		rs := setup(t, say(claudeOK), "")
		fetches := breaking(t, c.breaks, broken)
		b := newBoard(head, func(_ string, n int) bool { return n == 1 })
		runs(t, context.Background(), b, Git{Cache: t.TempDir(), URL: func(string) string { return url }}, rs[:1])
		if len(b.given) != 1 || !strings.HasPrefix(b.given[0], c.given) || fetches() != c.fetches {
			t.Errorf("%d broken: given %q after %d fetches, want %q after %d", c.breaks, b.given, fetches(), c.given, c.fetches)
		}
		if got := waits(); len(got) < len(c.waits) || !slices.Equal(got[:len(c.waits)], c.waits) {
			t.Errorf("%d broken: it waited %v, want %v", c.breaks, got, c.waits)
		}
	}
}

// TestWhatCannotSucceedIsFetchedOnce: git's own words for a commit that is not there,
// and GitHub's for what it refuses.
func TestWhatCannotSucceedIsFetchedOnce(t *testing.T) {
	url, head := repo(t)
	pauses(t, true)
	try := func(head string) error {
		dir, err := Git{Cache: t.TempDir(), URL: func(string) string { return url }}.Prepare(context.Background(),
			landverdict.Claim{ID: 1, Vendor: landverdict.Claude, Repo: "acme/widgets", Base: "main", HeadSHA: head})
		os.RemoveAll(dir)
		return err
	}
	fetches := breaking(t, 0, "")
	if err := try(strings.Repeat("0", 39) + "1"); err == nil || fetches() != 1 {
		t.Errorf("a missing commit: %v after %d fetches", err, fetches())
	}
	for _, words := range []string{
		"remote: Repository not found. fatal: repository https://github.com/acme/widgets.git/ not found",
		"fatal: could not read Username for https://github.com: terminal prompts disabled",
		"error: RPC failed; HTTP 403 curl 22 The requested URL returned error: 403 fatal: the remote end hung up unexpectedly",
		"fatal: remote error: upload-pack: not our ref " + head + " fatal: early EOF",
		"fatal: something nobody has seen before",
	} {
		t.Setenv("PATH", strings.SplitN(os.Getenv("PATH"), string(os.PathListSeparator), 2)[1])
		fetches := breaking(t, 1, words)
		if err := try(head); err == nil || fetches() != 1 {
			t.Errorf("%s: %v after %d fetches", words, err, fetches())
		}
	}
	for _, words := range []string{broken, "fatal: unable to access: Could not resolve host: github.com", "error: RPC failed; HTTP 502 curl 22 The requested URL returned error: 502"} {
		if !brokeOff.MatchString(words) || forGood.MatchString(words) {
			t.Errorf("not tried again: %s", words)
		}
	}
}
