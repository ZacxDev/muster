package errlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeIntake records every report it is sent, and answers status.
type fakeIntake struct {
	mu      sync.Mutex
	bodies  []string
	auth    []string
	status  int
	reports []Batch
}

func (f *fakeIntake) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.bodies = append(f.bodies, string(b))
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		var rep Batch
		_ = json.Unmarshal(b, &rep)
		f.reports = append(f.reports, rep)
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeIntake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

// TestAReportCarriesExactlyItsFieldsAndNoName: one pass sends ONE batch,
// bearing the token; each error's message is NORMALISED (no path, address,
// URL or secret: Scrub), a host's name (a row's origin) appears nowhere, and two
// rows that differ only by origin are one error, their counts summed. The
// JSON's keys are exactly ReportedError's. Red with ReportedErrors sending
// the raw message (mutation-checked: the path and the address leak).
func TestAReportCarriesExactlyItsFieldsAndNoName(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	msg := "open /srv/project/work/notes.txt from 192.0.2.7 for https://muster.example.test/agents/x: token=" + fakeToken
	_, _ = m.Record(ctx, []Event{
		{At: t0, Source: SourceMirror, Kind: "mirror.paste.failed", Message: msg, Location: "mirrorhost.(*hostSide).paste", Version: "v1",
			MirrorVersion: "v1.2.3", ClaudeVersion: "2.1.300", Origin: "alices-laptop", Count: 2},
		{At: t0.Add(time.Minute), Source: SourceMirror, Kind: "mirror.paste.failed", Message: msg, Location: "mirrorhost.(*hostSide).paste", Version: "v1",
			MirrorVersion: "v1.2.3", ClaudeVersion: "2.1.300", Origin: "bobs-desktop"},
	})
	f := &fakeIntake{}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "mst_intake-key", Version: "v1", Store: m, State: &MemState{}, Now: func() time.Time { return t0.Add(time.Hour) }}
	n, err := r.Pass(ctx)
	if err != nil || n != 1 || f.count() != 1 {
		t.Fatalf("sent %d (%v) in %d batch(es); want 1 error in exactly 1 batch", n, err, f.count())
	}
	body, rep := f.bodies[0], f.reports[0]
	if f.auth[0] != "Bearer mst_intake-key" {
		t.Errorf("authorization %q", f.auth[0])
	}
	for _, never := range []string{"alices-laptop", "bobs-desktop", "project/work", "192.0.2.7", "muster.example.test", "AbCdEf", "origin"} {
		if strings.Contains(body, never) {
			t.Errorf("the report carries %q:\n%s", never, body)
		}
	}
	if rep.Format != ReportFormat || !ValidInstallID(rep.InstallID) || rep.Version != "v1" || len(rep.Errors) != 1 {
		t.Fatalf("report %+v", rep)
	}
	e := rep.Errors[0]
	if e.Message != "open <path> from <addr> for <url> <x>" || e.Count != 3 || e.Kind != "mirror.paste.failed" ||
		e.Source != SourceMirror || e.MirrorVersion != "v1.2.3" || e.ClaudeVersion != "2.1.300" || !e.FirstSeen.Equal(t0) ||
		!e.LastSeen.Equal(t0.Add(time.Minute)) || e.Location != "mirrorhost.(*hostSide).paste" {
		t.Errorf("error %+v", e)
	}
	var raw struct {
		Errors []map[string]any `json:"errors"`
	}
	_ = json.Unmarshal([]byte(body), &raw)
	var keys []string
	for k := range raw.Errors[0] {
		keys = append(keys, k)
	}
	want := "claude_version count fingerprint first_seen kind last_seen location message mirror_version source version"
	if got := strings.Join(sortStrings(keys), " "); got != want {
		t.Errorf("an error's keys are %q, want exactly %q", got, want)
	}
}

func sortStrings(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

// TestAPassSendsOnlyWhatChangedAndKeepsItsPlaceOnAFailure: a second pass with
// nothing new sends nothing; a new event is sent alone; a refused report is
// recorded (LastError) and does not move the cursor, so the next pass sends
// it again.
func TestAPassSendsOnlyWhatChangedAndKeepsItsPlaceOnAFailure(t *testing.T) {
	clk := &testClock{t: t0.Add(time.Hour)}
	m, st := &Mem{Now: clk.now}, &MemState{}
	ctx := context.Background()
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceServer, Kind: "http.500", Message: "a"}})
	f := &fakeIntake{}
	srv := f.server(t)
	clk.tick()
	r := &Reporter{URL: srv.URL, Token: "k", Version: "v1", Store: m, State: st, Now: clk.now}
	if n, err := r.Pass(ctx); n != 1 || err != nil {
		t.Fatalf("first pass: %d, %v", n, err)
	}
	// The next pass sends the newest rows once more (the overlap: a write
	// not yet committed when the first read); the one after, nothing.
	clk.tick()
	if n, err := r.Pass(ctx); n > 1 || err != nil {
		t.Fatalf("the overlap's pass: %d, %v", n, err)
	}
	sentBefore := f.count()
	clk.tick()
	if n, err := r.Pass(ctx); n != 0 || err != nil || f.count() != sentBefore {
		t.Fatalf("a pass with nothing new: %d, %v, %d batches", n, err, f.count())
	}
	_, _ = m.Record(ctx, []Event{{At: t0.Add(time.Minute), Source: SourceServer, Kind: "http.502", Message: "b"}})
	clk.tick()
	f.status = http.StatusForbidden
	if _, err := r.Pass(ctx); err == nil {
		t.Fatal("a refused report reported no error")
	}
	if s := r.ReportStatus(); s.LastError == "" || !strings.Contains(s.LastError, "403") || s.LastSuccess.IsZero() || !s.LastSuccess.Before(clk.now()) {
		t.Errorf("status after a refusal: %+v", s)
	}
	f.status = 0
	if n, err := r.Pass(ctx); n != 1 || err != nil {
		t.Fatalf("after the refusal: %d, %v (want the new error sent again)", n, err)
	}
	if last := f.reports[len(f.reports)-1]; len(last.Errors) != 1 || last.Errors[0].Kind != "http.502" {
		t.Errorf("the retry sent %+v", last.Errors)
	}
	if s := r.ReportStatus(); s.LastError != "" {
		t.Errorf("a success left LastError %q", s.LastError)
	}
}

// TestALargeLogIsSentInBatches: more than ReportBatchMax errors go in several
// batches, none over the bound.
func TestALargeLogIsSentInBatches(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	var evs []Event
	for i := range ReportBatchMax + 7 {
		evs = append(evs, Event{At: t0.Add(time.Duration(i) * time.Second), Source: SourceServer, Kind: "k", Message: "m", Location: "internal/x.f" + itoa(i)})
	}
	_, _ = m.Record(ctx, evs)
	f := &fakeIntake{}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}}
	if n, err := r.Pass(ctx); n != ReportBatchMax+7 || err != nil || f.count() != 2 {
		t.Fatalf("sent %d (%v) in %d batches", n, err, f.count())
	}
	if len(f.reports[0].Errors) != ReportBatchMax || len(f.reports[1].Errors) != 7 {
		t.Errorf("batches of %d and %d", len(f.reports[0].Errors), len(f.reports[1].Errors))
	}
}

// TestRunBacksOffOnFailure: a failing intake is retried after a growing
// wait, never sooner than ReportBackoff/2, never later than ReportBackoffMax.
func TestRunBacksOffOnFailure(t *testing.T) {
	for fails := 1; fails < 30; fails++ {
		d := backoff(fails)
		if d < ReportBackoff/2 || d > ReportBackoffMax {
			t.Fatalf("backoff(%d) = %s", fails, d)
		}
	}
	m := &Mem{}
	_, _ = m.Record(context.Background(), []Event{{At: t0, Source: SourceServer, Kind: "k", Message: "m"}})
	f := &fakeIntake{status: http.StatusInternalServerError}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}}
	ctx, cancel := context.WithCancel(context.Background())
	waits := make(chan time.Duration, 8)
	after := func(d time.Duration) <-chan time.Time {
		waits <- d
		if len(waits) >= 4 {
			cancel()
		}
		c := make(chan time.Time, 1)
		c <- time.Time{}
		return c
	}
	r.Run(ctx, after)
	close(waits)
	var got []time.Duration
	for d := range waits {
		got = append(got, d)
	}
	if len(got) < 3 || got[0] != ReportFirstAfter || got[1] > ReportBackoff || got[2] > 2*ReportBackoff {
		t.Errorf("waits %v", got)
	}
}

// TestRunStopsWhenCancelledAsTheTimerFires: with ctx done and the timer ready
// at once, Run returns without another wait. A select between two ready cases
// picks at random, so one try passes half the time without the check; 64 do
// not.
func TestRunStopsWhenCancelledAsTheTimerFires(t *testing.T) {
	for range 64 {
		r := &Reporter{Token: "k", Store: &Mem{}, State: &MemState{}}
		ctx, cancel := context.WithCancel(context.Background())
		waits := 0
		r.Run(ctx, func(time.Duration) <-chan time.Time {
			waits++
			cancel()
			c := make(chan time.Time, 1)
			c <- time.Time{}
			return c
		})
		if waits != 1 {
			t.Fatalf("Run waited %d times, want 1: it went on after ctx ended", waits)
		}
	}
}

// TestEveryBatchFitsTheBodyLimit: 250 long non-ASCII groups, and 250 whose
// messages are mostly "<n>" (six bytes each under Go's default HTML escape),
// are cut into batches that each encode within ReportMaxBody and together
// carry every group; one group too long to fit alone is cut, not dropped.
func TestEveryBatchFitsTheBodyLimit(t *testing.T) {
	head := Batch{Format: ReportFormat, InstallID: NewReportInstallID(), Version: "v1", SentAt: t0}
	mk := func(msg func(i int) string) []ReportedError {
		var out []ReportedError
		for i := range 250 {
			out = append(out, ReportedError{Fingerprint: "0123456789abcdef", Source: SourceServer, Kind: "k", Message: msg(i), Count: 1, FirstSeen: t0, LastSeen: t0})
		}
		return out
	}
	for name, errs := range map[string][]ReportedError{
		"non-ASCII": mk(func(int) string { return strings.Repeat("ошибка ", MaxMessage/7) }),
		"<n>-heavy": mk(func(int) string { return strings.Repeat("<n> ", MaxMessage/4) }),
		"one huge":  {{Fingerprint: "0123456789abcdef", Source: SourceServer, Kind: "k", Message: strings.Repeat("é", ReportMaxBody)}},
	} {
		batches := reportBatches(head, errs)
		n := 0
		for _, b := range batches {
			h := head
			h.Errors = b
			body, _ := encodeReport(h)
			if len(body) > ReportMaxBody || len(b) > ReportBatchMax {
				t.Errorf("%s: a batch of %d errors is %d bytes", name, len(b), len(body))
			}
			n += len(b)
		}
		if n != len(errs) {
			t.Errorf("%s: %d of %d groups batched", name, n, len(errs))
		}
		if name != "one huge" && len(batches) < 2 {
			t.Errorf("%s: %d batch(es): the test did not exercise the cut", name, len(batches))
		}
	}
}

// TestAnErrorsCountIsItsTotalOverEveryHost: an error seen 100 times on host A
// and 5 on host B is reported as 105; one more on B reports 106 — never B's
// 6 alone (the intake replaces the count it holds). Red with Pass reporting
// only the changed rows (the audit's finding: 6).
func TestAnErrorsCountIsItsTotalOverEveryHost(t *testing.T) {
	clk := &testClock{t: t0}
	m := &Mem{Now: clk.now}
	ctx := context.Background()
	ev := func(origin string, n int64) Event {
		return Event{At: t0, Source: SourceMirror, Kind: "mirror.tunnel.lost", Message: "reset", Version: "v1", Origin: origin, Count: n}
	}
	_, _ = m.Record(ctx, []Event{ev("a", 100), ev("b", 5)})
	f := &fakeIntake{}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}, Now: clk.now}
	clk.tick()
	if _, err := r.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	clk.tick()
	_, _ = m.Record(ctx, []Event{ev("b", 1)})
	clk.tick()
	if n, err := r.Pass(ctx); n != 1 || err != nil {
		t.Fatalf("second pass: %d, %v", n, err)
	}
	if c1, c2 := f.reports[0].Errors[0].Count, f.reports[1].Errors[0].Count; c1 != 105 || c2 != 106 {
		t.Errorf("counts %d then %d, want 105 then 106", c1, c2)
	}
}

// TestAnOldEventTimeIsStillReported: a host's event time older than the last
// report (a slow clock) is still sent: the cursor is the server's write time.
func TestAnOldEventTimeIsStillReported(t *testing.T) {
	clk := &testClock{t: t0.Add(2 * time.Hour)}
	m := &Mem{Now: clk.now}
	ctx := context.Background()
	_, _ = m.Record(ctx, []Event{{At: t0.Add(time.Hour), Source: SourceServer, Kind: "a", Message: "a"}})
	f := &fakeIntake{}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}, Now: clk.now}
	clk.tick()
	_, _ = r.Pass(ctx)
	clk.tick()
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceMirror, Kind: "b", Message: "b", Origin: "h"}}) // older than the first
	clk.tick()
	n, err := r.Pass(ctx)
	sentB := false
	for _, e := range f.reports[len(f.reports)-1].Errors {
		sentB = sentB || e.Kind == "b"
	}
	if n < 1 || err != nil || !sentB {
		t.Errorf("an old event time was not sent: %d, %v", n, err)
	}
}

// TestAFullIntakeKeepsTheCursor: a 507 is not delivered: the next pass sends
// the same errors again.
func TestAFullIntakeKeepsTheCursor(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceServer, Kind: "a", Message: "a"}})
	f := &fakeIntake{status: http.StatusInsufficientStorage}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}}
	if _, err := r.Pass(ctx); err == nil {
		t.Fatal("a 507 counted as delivered")
	}
	f.status = 0
	if n, err := r.Pass(ctx); n != 1 || err != nil {
		t.Errorf("after the 507: %d, %v (want the error sent again)", n, err)
	}
}

// TestTheIntakeHoldsEachInstallToItsShare: past IntakeInstallRows an
// install's NEWER row replaces its oldest (its rows stay at the share and
// hold its newest errors); one older than all it holds is not kept; another
// install still has room.
func TestTheIntakeHoldsEachInstallToItsShare(t *testing.T) {
	in := &MemIntake{}
	ctx := context.Background()
	const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	loc := func(i int) string { return fmt.Sprintf("internal/x.f%d", i) }
	fp := func(i int) string { return SharedFingerprint("k", "", loc(i)) }
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * time.Second) }
	now := t0.Add(48 * time.Hour)
	for start := 0; start < IntakeInstallRows; start += ReportBatchMax {
		rep := Batch{Format: ReportFormat, InstallID: a}
		for i := start + 1; i <= start+ReportBatchMax; i++ {
			rep.Errors = append(rep.Errors, ReportedError{Fingerprint: fp(i), Location: loc(i), Source: SourceServer, Kind: "k", Count: 1, LastSeen: at(i)})
		}
		if _, err := in.Take(ctx, rep, now); err != nil {
			t.Fatal(err)
		}
	}
	one := func(install string, i int, seen time.Time) error {
		_, err := in.Take(ctx, Batch{Format: ReportFormat, InstallID: install, Errors: []ReportedError{{Fingerprint: fp(i), Location: loc(i), Source: SourceServer, Kind: "k", Count: 1, LastSeen: seen}}}, now)
		return err
	}
	if err := one(a, 5000, at(5000)); err != nil {
		t.Errorf("a newer row past the share: %v", err)
	}
	if err := one(a, 5001, at(0)); err != nil {
		t.Errorf("an older row past the share: %v", err)
	}
	if err := one(b, 1, at(1)); err != nil {
		t.Errorf("another install: %v", err)
	}
	rows, _ := in.Rows(ctx, time.Time{})
	have := map[string]bool{}
	mine := 0
	for _, r := range rows {
		if r.InstallID == a {
			mine++
			have[r.Fingerprint] = true
		}
	}
	if mine != IntakeInstallRows || !have[fp(5000)] || have[fp(5001)] || have[fp(1)] {
		t.Errorf("%d rows; newest kept %v, older-than-all kept %v, oldest kept %v", mine, have[fp(5000)], have[fp(5001)], have[fp(1)])
	}
}

// TestAFullShareStillLetsNewErrorsArrive: the audit's measured case — an
// install with 1100 groups, then one new error per pass — through the real
// reporter and the intake: each pass's new error lands. Red with the reporter
// sending oldest first AND the intake refusing past the share (the round-2
// finding: 0 delivered).
func TestAFullShareStillLetsNewErrorsArrive(t *testing.T) {
	clk := &testClock{t: t0.Add(2 * time.Hour)} // later than every earlier error
	m := &Mem{Now: clk.now}
	in := &MemIntake{Budget: IntakeBudget{RowsPerHour: 100000}}
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rep Batch
		_ = json.NewDecoder(r.Body).Decode(&rep)
		if _, err := in.Take(ctx, rep, clk.now()); errors.Is(err, ErrIntakeFull) {
			w.WriteHeader(http.StatusInsufficientStorage)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	var evs []Event
	for i := range 1100 {
		evs = append(evs, Event{At: t0.Add(time.Duration(i) * time.Second), Source: SourceServer, Kind: "k", Message: "m", Location: "internal/x.f" + itoa(i)})
	}
	_, _ = m.Record(ctx, evs)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}, Now: clk.now}
	clk.tick()
	_, _ = r.Pass(ctx)
	for pass := range 3 {
		clk.tick()
		loc := "internal/x.new" + itoa(pass)
		_, _ = m.Record(ctx, []Event{{At: clk.now(), Source: SourceServer, Kind: "k", Message: "m", Location: loc}})
		clk.tick()
		if _, err := r.Pass(ctx); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		want := SharedFingerprint("k", "m", loc)
		rows, _ := in.Rows(ctx, time.Time{})
		got := false
		for _, row := range rows {
			got = got || row.Fingerprint == want
		}
		if !got {
			t.Errorf("pass %d: the new error did not arrive (%d rows at the intake)", pass, len(rows))
		}
	}
}

// TestTheIntakeBudgetsNewRowsAndInstalls: past the hour's new installs a new
// install id is refused (ErrIntakeFull) while a known one is still counted;
// the next hour has room again.
func TestTheIntakeBudgetsNewRowsAndInstalls(t *testing.T) {
	in := &MemIntake{Budget: IntakeBudget{RowsPerHour: 1000, InstallsPerHour: 2}}
	ctx := context.Background()
	rep := func(id string) Batch {
		return Batch{Format: ReportFormat, InstallID: id, Errors: []ReportedError{{Fingerprint: "0123456789abcdef", Source: SourceServer, Kind: "k", Count: 1}}}
	}
	id := func(c byte) string { return strings.Repeat(string(c), 32) }
	for _, c := range []byte("ab") {
		if _, err := in.Take(ctx, rep(id(c)), t0); err != nil {
			t.Fatalf("install %c: %v", c, err)
		}
	}
	if _, err := in.Take(ctx, rep(id('c')), t0); !errors.Is(err, ErrIntakeFull) {
		t.Errorf("a third new install in the hour: %v", err)
	}
	if _, err := in.Take(ctx, rep(id('a')), t0); err != nil {
		t.Errorf("a known install's known row: %v", err)
	}
	if _, err := in.Take(ctx, rep(id('c')), t0.Add(time.Hour)); err != nil {
		t.Errorf("the next hour: %v", err)
	}
}

// testClock is one clock for a test's store and reporter; tick moves it
// past ReportOverlap, as the passes 15 minutes apart do.
type testClock struct{ t time.Time }

func (c *testClock) now() time.Time { return c.t }
func (c *testClock) tick()          { c.t = c.t.Add(ReportOverlap + time.Second) }

// TestTheReportedFingerprintIsTheScrubbedOnes: two errors that differ only in
// a name are ONE reported error, and its fingerprint is Fingerprint over the
// scrubbed message and location — never a row's local fingerprint (a hash of
// text holding the name, which a short word list can guess back). Red with
// the report keyed by the local fingerprint (mutation-checked).
func TestTheReportedFingerprintIsTheScrubbedOnes(t *testing.T) {
	m := &Mem{}
	ctx := context.Background()
	msg := func(host string) string { return "dial tcp: lookup " + host + " on [::1]:53: no such host" }
	_, _ = m.Record(ctx, []Event{
		{At: t0, Source: SourceMirror, Kind: "mirror.tunnel.connect", Message: msg("jdoes-laptop"), Location: "mirrorhost.(*Client).Run", Version: "v1"},
		{At: t0, Source: SourceMirror, Kind: "mirror.tunnel.connect", Message: msg("acme-payroll"), Location: "mirrorhost.(*Client).Run", Version: "v1"},
	})
	rows, _ := m.Rows(ctx, time.Time{}, 0)
	if len(rows) != 2 || rows[0].Fingerprint == rows[1].Fingerprint {
		t.Fatalf("CONTROL: %d rows, local fingerprints not distinct", len(rows))
	}
	errs := ReportedErrors(rows)
	if len(errs) != 1 || errs[0].Count != 2 {
		t.Fatalf("reported %+v; want one error counted twice", errs)
	}
	want := Fingerprint("mirror.tunnel.connect", Scrub(msg("jdoes-laptop")), ScrubLocation("mirrorhost.(*Client).Run"))
	if errs[0].Fingerprint != want || errs[0].Fingerprint == rows[0].Fingerprint || errs[0].Fingerprint == rows[1].Fingerprint {
		t.Errorf("reported fingerprint %s; want %s, and neither local one", errs[0].Fingerprint, want)
	}
	if strings.Contains(errs[0].Message, "jdoes") || strings.Contains(errs[0].Message, "payroll") {
		t.Errorf("message %q", errs[0].Message)
	}
}

// TestAProbeThatTheBudgetRefusesEvictsNobody: with the table full and the
// hour's new rows spent, a report from a fresh install id stores nothing
// (ErrIntakeFull) AND deletes nothing — the least recently active install's
// rows survive. Red with the table's eviction run before the budget's check
// (the round-3 finding).
func TestAProbeThatTheBudgetRefusesEvictsNobody(t *testing.T) {
	in := &MemIntake{MaxRows: 2, Budget: IntakeBudget{RowsPerHour: 2}}
	ctx := context.Background()
	id := func(c byte) string { return strings.Repeat(string(c), 32) }
	row := func(loc string) ReportedError {
		return ReportedError{Fingerprint: "0123456789abcdef", Source: SourceServer, Kind: "k", Location: loc, Count: 1}
	}
	if _, err := in.Take(ctx, Batch{Format: ReportFormat, InstallID: id('a'), Errors: []ReportedError{row("internal/x.f1")}}, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Take(ctx, Batch{Format: ReportFormat, InstallID: id('b'), Errors: []ReportedError{row("internal/x.f2")}}, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Take(ctx, Batch{Format: ReportFormat, InstallID: id('c'), Errors: []ReportedError{row("internal/x.f3")}}, t0.Add(2*time.Minute)); !errors.Is(err, ErrIntakeFull) {
		t.Errorf("the probe: %v", err)
	}
	rows, _ := in.Rows(ctx, time.Time{})
	if len(rows) != 2 || rows[0].InstallID == id('c') || rows[1].InstallID == id('c') {
		t.Errorf("after the probe: %+v; want a's and b's rows, untouched", rows)
	}
	// CONTROL: the next hour has budget, and the same report evicts the least
	// recently active install (a) to land.
	if _, err := in.Take(ctx, Batch{Format: ReportFormat, InstallID: id('c'), Errors: []ReportedError{row("internal/x.f3")}}, t0.Add(2*time.Hour)); err != nil {
		t.Errorf("CONTROL, the next hour: %v", err)
	}
}

// TestTheIntakeStoresItsOwnFingerprint: whatever fingerprint a sender claims,
// the row holds SharedFingerprint over its re-scrubbed fields.
func TestTheIntakeStoresItsOwnFingerprint(t *testing.T) {
	in := &MemIntake{}
	_, err := in.Take(context.Background(), Batch{Format: ReportFormat, InstallID: strings.Repeat("a", 32), Errors: []ReportedError{{
		Fingerprint: "ffffffffffffffff", Source: SourceServer, Kind: "k", Location: "internal/x.f", Message: "lookup jdoes-laptop: no such host", Count: 1}}}, t0)
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := in.Rows(context.Background(), time.Time{})
	if want := SharedFingerprint("k", "lookup jdoes-laptop: no such host", "internal/x.f"); len(rows) != 1 || rows[0].Fingerprint != want {
		t.Errorf("rows %+v; want the fingerprint %s", rows, want)
	}
}
