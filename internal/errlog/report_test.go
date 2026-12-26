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
	m, st := &Mem{}, &MemState{}
	ctx := context.Background()
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceServer, Kind: "http.500", Message: "a"}})
	f := &fakeIntake{}
	srv := f.server(t)
	now := t0.Add(time.Hour)
	r := &Reporter{URL: srv.URL, Token: "k", Version: "v1", Store: m, State: st, Now: func() time.Time { return now }}
	if n, err := r.Pass(ctx); n != 1 || err != nil {
		t.Fatalf("first pass: %d, %v", n, err)
	}
	if n, err := r.Pass(ctx); n != 0 || err != nil || f.count() != 1 {
		t.Fatalf("a pass with nothing new: %d, %v, %d batches", n, err, f.count())
	}
	_, _ = m.Record(ctx, []Event{{At: t0.Add(time.Minute), Source: SourceServer, Kind: "http.502", Message: "b"}})
	f.status = http.StatusForbidden
	if _, err := r.Pass(ctx); err == nil {
		t.Fatal("a refused report reported no error")
	}
	if s := r.ReportStatus(); s.LastError == "" || !strings.Contains(s.LastError, "403") || !s.LastSuccess.Equal(now) {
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
		evs = append(evs, Event{At: t0.Add(time.Duration(i) * time.Second), Source: SourceServer, Kind: "k", Message: "m", Location: "l" + itoa(i)})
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
	m := &Mem{}
	ctx := context.Background()
	ev := func(origin string, n int64) Event {
		return Event{At: t0, Source: SourceMirror, Kind: "mirror.tunnel.lost", Message: "reset", Version: "v1", Origin: origin, Count: n}
	}
	_, _ = m.Record(ctx, []Event{ev("a", 100), ev("b", 5)})
	f := &fakeIntake{}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}}
	if _, err := r.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond) // the next write's written_at is later
	_, _ = m.Record(ctx, []Event{ev("b", 1)})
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
	m := &Mem{}
	ctx := context.Background()
	_, _ = m.Record(ctx, []Event{{At: t0.Add(time.Hour), Source: SourceServer, Kind: "a", Message: "a"}})
	f := &fakeIntake{}
	srv := f.server(t)
	r := &Reporter{URL: srv.URL, Token: "k", Store: m, State: &MemState{}}
	_, _ = r.Pass(ctx)
	time.Sleep(2 * time.Millisecond)
	_, _ = m.Record(ctx, []Event{{At: t0, Source: SourceMirror, Kind: "b", Message: "b", Origin: "h"}}) // older than the first
	if n, err := r.Pass(ctx); n != 1 || err != nil || f.reports[1].Errors[0].Kind != "b" {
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
// install's NEW rows are refused (ErrIntakeFull) while its existing ones
// still update, and another install still has room.
func TestTheIntakeHoldsEachInstallToItsShare(t *testing.T) {
	in := &MemIntake{}
	ctx := context.Background()
	const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	fp := func(i int) string { return fmt.Sprintf("%016x", i) }
	for start := 0; start < IntakeInstallRows; start += ReportBatchMax {
		rep := Batch{Format: ReportFormat, InstallID: a}
		for i := start; i < start+ReportBatchMax; i++ {
			rep.Errors = append(rep.Errors, ReportedError{Fingerprint: fp(i), Source: SourceServer, Kind: "k", Count: 1})
		}
		if _, err := in.Take(ctx, rep, t0); err != nil {
			t.Fatal(err)
		}
	}
	one := func(install string, i int, count int64) error {
		_, err := in.Take(ctx, Batch{Format: ReportFormat, InstallID: install, Errors: []ReportedError{{Fingerprint: fp(i), Source: SourceServer, Kind: "k", Count: count}}}, t0)
		return err
	}
	if err := one(a, IntakeInstallRows+1, 1); !errors.Is(err, ErrIntakeFull) {
		t.Errorf("a new row past the install's share: %v", err)
	}
	if err := one(a, 0, 9); err != nil {
		t.Errorf("an existing row at the share: %v", err)
	}
	if err := one(b, 0, 1); err != nil {
		t.Errorf("another install: %v", err)
	}
}
