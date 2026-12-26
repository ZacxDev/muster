package builtin_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE CHARTER SUMMARY'S STORE RULES (charter_summary.go), over Postgres:
// one summary per charter version, the previous kept on a failure, a summary
// stored only for the version it was written from, and the backfill of a
// type that has a charter and no summary.

// fakeSummarizer is a model: it answers "Summary #<n> of <charter's first
// word>" — text that is no constant the code writes and differs per call —
// or err, and counts its calls.
type fakeSummarizer struct {
	mu    sync.Mutex
	calls []string
	err   error
	// during, when set, runs inside the call (a charter changed meanwhile).
	during func()
	// noKeyIf: a charter holding it is an owner with no key (no call made).
	noKeyIf string
}

func (f *fakeSummarizer) fn(_ context.Context, owner int64, charter string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, charter)
	n := len(f.calls)
	err, during := f.err, f.during
	if f.noKeyIf != "" && strings.Contains(charter, f.noKeyIf) {
		err = builtin.ErrNoSummaryKey
	}
	f.mu.Unlock()
	if during != nil {
		during()
	}
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(charter, " ")
	return "Summary #" + strconv.Itoa(n) + " of " + first + ".", nil
}

func (f *fakeSummarizer) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

// summaryOf is officer A's type's stored summary state.
func summaryOf(t *testing.T, w *pgWorld) builtin.Charter {
	t.Helper()
	c, err := w.store.CharterOf(ctxOp(), 1, backendtest.OfficerA)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func pass(t *testing.T, w *pgWorld, f *fakeSummarizer, now time.Time) builtin.CharterSummaryPass {
	t.Helper()
	p, err := w.store.SummarizeCharters(authz.System(context.Background()), func() time.Time { return now }, 0, f.fn)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestACharterIsSummarisedOncePerVersion: a type with a charter and no
// summary (the backfill) is summarised on the first pass; a second pass —
// the version unchanged, the back-off long past — calls the model NOT AT
// ALL; re-putting the same text (no new version) does not either; a changed
// charter is summarised again, from its new text, at its new version.
//
// 🔴 RED if the claim's `charter_summary_version <> charter_version` is
// dropped: the second pass calls the model again.
func TestACharterIsSummarisedOncePerVersion(t *testing.T) {
	w := newPGWorld(t, false)
	w.SetCharter("", "Watch the failing builds and label each one.")
	f := &fakeSummarizer{}
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

	p := pass(t, w, f, t0)
	if len(p.Written) != 1 || f.n() != 1 {
		t.Fatalf("first pass: %d written, %d model calls; want 1, 1", len(p.Written), f.n())
	}
	c := summaryOf(t, w)
	if c.Summary != "Summary #1 of Watch." || c.SummaryVersion != 2 || c.Version != 2 || !c.SummaryCurrent() {
		t.Fatalf("after the first pass: summary %q of version %d, charter version %d", c.Summary, c.SummaryVersion, c.Version)
	}

	// The version unchanged: no call, however late the pass.
	pass(t, w, f, t0.Add(48*time.Hour))
	w.SetCharter("", "Watch the failing builds and label each one.") // same text: same version
	pass(t, w, f, t0.Add(96*time.Hour))
	if f.n() != 1 {
		t.Fatalf("an unchanged version was summarised again: %d model calls, want 1", f.n())
	}

	// A new version: summarised from the new text.
	w.SetCharter("", "Read the support inbox and draft answers.")
	pass(t, w, f, t0.Add(97*time.Hour))
	c = summaryOf(t, w)
	if f.n() != 2 || f.calls[1] != "Read the support inbox and draft answers." || c.Summary != "Summary #2 of Read." || c.SummaryVersion != 3 {
		t.Fatalf("after a change: %d calls (last %q), summary %q of version %d", f.n(), f.calls[len(f.calls)-1], c.Summary, c.SummaryVersion)
	}
}

// TestAFailedSummaryKeepsThePreviousOne: the model failing on a new version
// leaves the previous version's summary in place (marked failed for this
// version, so the page shows it as an earlier one), records the error, and
// is retried only after the back-off — when a success replaces it.
//
// 🔴 RED if RecordCharterSummaryError also clears charter_summary: the
// earlier summary is gone.
func TestAFailedSummaryKeepsThePreviousOne(t *testing.T) {
	w := newPGWorld(t, false)
	w.SetCharter("", "Answer the questions in the team channel.")
	f := &fakeSummarizer{}
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	pass(t, w, f, t0)
	before := summaryOf(t, w)

	w.SetCharter("", "Close stale issues after a warning.")
	f.err = errors.New("the model refused: rate limited")
	p := pass(t, w, f, t0.Add(time.Minute))
	if len(p.Failed) != 1 {
		t.Fatalf("the failing pass: %d failed, want 1", len(p.Failed))
	}
	c := summaryOf(t, w)
	if c.Summary != before.Summary || c.SummaryVersion != before.SummaryVersion || !c.SummaryFailed || c.SummaryCurrent() {
		t.Fatalf("after a failure: summary %q of version %d (failed %v); want the previous %q of version %d, failed",
			c.Summary, c.SummaryVersion, c.SummaryFailed, before.Summary, before.SummaryVersion)
	}
	var stored string
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT charter_summary_error FROM officer_types WHERE key = 'triage'`).Scan(&stored); err != nil || stored != "the model refused: rate limited" {
		t.Fatalf("the recorded error: %q, %v", stored, err)
	}

	// Within the back-off: not tried again.
	f.err = nil
	pass(t, w, f, t0.Add(time.Minute+builtin.CharterSummaryBackoff-time.Second))
	if f.n() != 2 {
		t.Fatalf("a failed version was retried inside the back-off: %d calls, want 2", f.n())
	}
	// After it: retried, and the success replaces the earlier summary.
	pass(t, w, f, t0.Add(time.Minute+builtin.CharterSummaryBackoff))
	c = summaryOf(t, w)
	if f.n() != 3 || c.Summary != "Summary #3 of Close." || !c.SummaryCurrent() || c.SummaryFailed {
		t.Fatalf("after the back-off: %d calls, summary %q current %v failed %v", f.n(), c.Summary, c.SummaryCurrent(), c.SummaryFailed)
	}
}

// TestASummaryOfAnOutdatedCharterIsDropped: the charter changing while the
// model answers stores nothing for the old version; the new one is
// summarised (here in the same pass, which claims job by job).
func TestASummaryOfAnOutdatedCharterIsDropped(t *testing.T) {
	w := newPGWorld(t, false)
	w.SetCharter("", "Triage new bug reports by area.")
	f := &fakeSummarizer{}
	f.during = func() {
		f.mu.Lock()
		f.during = nil
		f.mu.Unlock()
		w.SetCharter("", "Triage new bug reports and ping owners.")
	}
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	p := pass(t, w, f, t0)
	// The old version's answer is dropped; the pass then claims the new one.
	if len(p.Stale) != 1 || p.Stale[0].Version != 2 || len(p.Written) != 1 || p.Written[0].Version != 3 {
		t.Fatalf("stale %+v, written %+v; want version 2 dropped, version 3 written", p.Stale, p.Written)
	}
	if c := summaryOf(t, w); c.Summary != "Summary #2 of Triage." || c.SummaryVersion != 3 || f.calls[1] != "Triage new bug reports and ping owners." {
		t.Fatalf("stored %q of version %d, from %q", c.Summary, c.SummaryVersion, f.calls[1])
	}
}

// TestTheBackfillTakesOnlyTypesWithACharterAndNoSummary: of three types —
// one with a charter and no summary, one already summarised at its version,
// one with no charter — a pass summarises the first alone.
func TestTheBackfillTakesOnlyTypesWithACharterAndNoSummary(t *testing.T) {
	w := newPGWorld(t, false)
	for _, ty := range []builtin.Type{
		{Key: "scribe", Name: "Scribe", Charter: "Write the weekly notes from the merged changes."},
		{Key: "keeper", Name: "Keeper", Charter: "Keep the release checklist current."},
		{Key: "blank", Name: "Blank"},
	} {
		if err := w.store.PutType(ctxOp(), 1, ty); err != nil {
			t.Fatal(err)
		}
	}
	// keeper is already summarised at its version.
	if ok, err := w.store.RecordCharterSummary(ctxOp(), 1, "keeper", 1, "Already summarised.", time.Now()); err != nil || !ok {
		t.Fatalf("seed keeper's summary: %v %v", ok, err)
	}
	f := &fakeSummarizer{}
	p := pass(t, w, f, time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))
	var keys []string
	for _, j := range p.Written {
		keys = append(keys, j.Key)
	}
	if strings.Join(keys, ",") != "scribe" || f.n() != 1 || f.calls[0] != "Write the weekly notes from the merged changes." {
		t.Fatalf("the backfill wrote %v from %v; want scribe alone", keys, f.calls)
	}
}

// TestCleanCharterSummary: whitespace collapsed; a long answer cut after
// its last whole sentence that fits; an empty one refused.
func TestCleanCharterSummary(t *testing.T) {
	if got, err := builtin.CleanCharterSummary("  It reads\n\nthe queue.   It labels it. "); err != nil || got != "It reads the queue. It labels it." {
		t.Fatalf("collapse: %q, %v", got, err)
	}
	long := strings.Repeat("It reads one more item from the queue. ", 30)
	got, err := builtin.CleanCharterSummary(long)
	if err != nil || len([]rune(got)) > builtin.MaxCharterSummaryRunes || !strings.HasSuffix(got, "queue.") {
		t.Fatalf("cut: %d runes, ends %q, %v", len([]rune(got)), got[len(got)-10:], err)
	}
	if _, err := builtin.CleanCharterSummary(" \n "); !errors.Is(err, builtin.ErrEmptySummary) {
		t.Fatalf("empty: %v", err)
	}
}

// TestAVersionTheModelAlwaysRefusesIsTriedThreeTimes: a charter the model
// fails on every time costs MaxCharterSummaryAttempts calls, however many
// back-offs pass — then the page reads it as failed (no summary promised);
// a new version starts over.
//
// 🔴 RED at 2fb9a6640: it was claimed again after every back-off, for ever.
func TestAVersionTheModelAlwaysRefusesIsTriedThreeTimes(t *testing.T) {
	w := newPGWorld(t, false)
	w.SetCharter("", "Sort the incoming mail by sender.")
	f := &fakeSummarizer{err: errors.New("the answer is not plain sentences")}
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 8; i++ {
		pass(t, w, f, t0.Add(time.Duration(i)*(builtin.CharterSummaryBackoff+time.Minute)))
	}
	if f.n() != builtin.MaxCharterSummaryAttempts {
		t.Fatalf("a version the model always refuses was tried %d times over 8 back-offs, want %d", f.n(), builtin.MaxCharterSummaryAttempts)
	}
	if c := summaryOf(t, w); !c.SummaryFailed || c.Summary != "" {
		t.Fatalf("after the cap: failed %v, summary %q", c.SummaryFailed, c.Summary)
	}
	w.SetCharter("", "Sort the incoming mail by sender and date.")
	pass(t, w, f, t0.Add(9*time.Hour))
	if f.n() != builtin.MaxCharterSummaryAttempts+1 {
		t.Fatalf("a new version was not tried: %d calls", f.n())
	}
}

// TestOwnersWithNoKeyDoNotStarveAFreshEdit: 25 types whose owner has no key
// (no call is made for them) and one type edited after them: the edited one
// is summarised in the FIRST pass; the no-key ones are not counted as
// attempts and are left alone for CharterSummaryNoKeyWait, then looked at
// again (a key may have been added).
//
// 🔴 RED at 2fb9a6640: the oldest 20 were claimed first, so the no-key types
// filled the pass and the fresh edit waited.
func TestOwnersWithNoKeyDoNotStarveAFreshEdit(t *testing.T) {
	w := newPGWorld(t, false)
	for i := 0; i < 25; i++ {
		if err := w.store.PutType(ctxOp(), 1, builtin.Type{Key: fmt.Sprintf("keyless-%d", i), Name: "K", Charter: fmt.Sprintf("NOKEY charter number %d.", i)}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(10 * time.Millisecond) // updated_at is the database's clock
	w.SetCharter("", "Watch the deploy queue and report each failure.")
	f := &fakeSummarizer{noKeyIf: "NOKEY"}
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	p := pass(t, w, f, t0)
	if len(p.Written) != 1 || p.Written[0].Key != "triage" {
		t.Fatalf("the first pass wrote %+v; want the freshly edited type", p.Written)
	}
	pass(t, w, f, t0.Add(time.Minute)) // the 6 no-key types the first pass did not reach
	n := f.n()
	pass(t, w, f, t0.Add(time.Minute+builtin.CharterSummaryBackoff+time.Second))
	if f.n() != n {
		t.Fatalf("no-key types were claimed again after the back-off: %d calls, want %d", f.n(), n)
	}
	pass(t, w, f, t0.Add(builtin.CharterSummaryNoKeyWait+2*time.Minute))
	if f.n() == n {
		t.Fatal("no-key types were never looked at again after the wait")
	}
	var attempts int
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT max(charter_summary_attempts) FROM officer_types WHERE key LIKE 'keyless-%'`).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("no key counted as an attempt: max attempts %d, %v", attempts, err)
	}
}

// TestANoKeyJobIsNotAFailure: a type whose owner has no key is reported in the
// pass's NoKey, not its Failed — the caller logs Failed one line per type, and
// a missing key is a configuration that must not read as a fault every
// CharterSummaryNoKeyWait. A real failure in a later pass is still Failed.
//
// 🔴 RED at origin/main: every no-key job was appended to Failed.
func TestANoKeyJobIsNotAFailure(t *testing.T) {
	w := newPGWorld(t, false)
	if err := w.store.PutType(ctxOp(), 1, builtin.Type{Key: "keyless", Name: "K", Charter: "NOKEY watch the queue."}); err != nil {
		t.Fatal(err)
	}
	w.SetCharter("", "Watch the deploy queue and report each failure.")
	f := &fakeSummarizer{noKeyIf: "NOKEY"}
	p := pass(t, w, f, time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC))
	if len(p.Failed) != 0 || len(p.NoKey) != 1 || p.NoKey[0].Key != "keyless" || len(p.Written) != 1 {
		t.Fatalf("pass: written %+v failed %+v no-key %+v; want the keyless type in NoKey only", p.Written, p.Failed, p.NoKey)
	}
	w.SetCharter("", "Close stale issues after a warning.")
	f.err = errors.New("the model refused: rate limited")
	p = pass(t, w, f, time.Date(2026, 11, 20, 9, 1, 0, 0, time.UTC))
	if len(p.Failed) != 1 || len(p.NoKey) != 0 {
		t.Fatalf("a real failure: failed %+v no-key %+v; want it in Failed", p.Failed, p.NoKey)
	}
}
