package errlog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// The error log on a real Postgres: counting into one row, the versions as
// separate rows of one group, the redaction, the bound, the retention sweep,
// and that a user's principal reads and writes nothing (scope_all).

func pgStore(t *testing.T) (*PG, *pgxpool.Pool) {
	t.Helper()
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(dbtest.AsOperator(ctx), pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	dbtest.OwnerExec(t, dsn, `TRUNCATE error_events, error_reports, error_report_state`)
	return NewPG(pool), pool
}

func TestPGCountsRedactsAndGroups(t *testing.T) {
	s, _ := pgStore(t)
	ctx := context.Background()
	ev := func(win, version string, at time.Time) Event {
		return Event{At: at, Source: SourceMirror, Kind: "mirror.connect", Message: "dial " + win + ": token=" + fakeToken,
			Location: "internal/mirrorhost.(*Client).Run", Version: version, MirrorVersion: "v1.2.0", ClaudeVersion: "2.1.0", Origin: "ws"}
	}
	n, err := s.Record(ctx, []Event{ev("@1", "v1", t0), ev("@2", "v1", t0.Add(time.Minute)), ev("@3", "v2", t0.Add(2*time.Minute)),
		{Source: "nowhere", Kind: "x"}})
	if err != nil || n != 3 {
		t.Fatalf("recorded %d (%v), want 3", n, err)
	}
	rows, err := s.Rows(ctx, time.Time{}, 0)
	if err != nil || len(rows) != 2 {
		t.Fatalf("%d rows (%v), want 2", len(rows), err)
	}
	for _, r := range rows {
		if strings.Contains(r.Message, "AbCdEf") || !strings.Contains(r.Message, "«redacted»") {
			t.Errorf("message %q: not redacted", r.Message)
		}
	}
	gs := GroupRows(rows)
	if len(gs) != 1 || gs[0].Count != 3 || !gs[0].FirstSeen.Equal(t0) || !gs[0].LastSeen.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("groups %+v", gs)
	}
	g := gs[0]
	if strings.Join(g.Versions, ",") != "v2,v1" || g.Rows[1].Count != 2 || g.Rows[1].Message != "dial @2: token=«redacted»" ||
		g.Rows[0].ClaudeVersion != "2.1.0" || g.Rows[0].Origin != "ws" || g.Kind != "mirror.connect" || g.Source != SourceMirror {
		t.Errorf("group %+v", g)
	}
	// An earlier time moves first_seen back and leaves last_seen.
	if _, err := s.Record(ctx, []Event{ev("@9", "v1", t0.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	gs, _ = Groups(ctx, s, time.Time{})
	if !gs[0].FirstSeen.Equal(t0.Add(-time.Hour)) || !gs[0].LastSeen.Equal(t0.Add(2*time.Minute)) || gs[0].Count != 4 {
		t.Errorf("after an earlier event: %+v", gs[0])
	}

	// Retention: by last_seen.
	if n, err := s.Prune(ctx, t0.Add(90*time.Second)); err != nil || n != 1 {
		t.Errorf("pruned %d (%v), want 1 (the v1 row)", n, err)
	}
}

// TestPGAUserPrincipalReadsAndWritesNothing: the table is the system's. A
// member's principal, and an admin's, see no row and cannot insert one: only
// errlog's own system scope can (the admin check is the page's, in Go).
func TestPGAUserPrincipalReadsAndWritesNothing(t *testing.T) {
	s, pool := pgStore(t)
	if _, err := s.Record(context.Background(), []Event{{At: t0, Source: SourceServer, Kind: "http.500", Message: "m"}}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []authz.Role{authz.RoleMember, authz.RoleAdmin} {
		ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: authz.OperatorUserID, Role: role, Via: authz.ViaSession})
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM error_events`).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: sees %d rows (%v), want 0", role, n, err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO error_events (fingerprint, source, kind) VALUES ('0123456789abcdef', 'server', 'x')`); err == nil {
			t.Errorf("%s: inserted a row", role)
		}
	}
	var n int
	if err := pool.QueryRow(sys(context.Background()), `SELECT count(*) FROM error_events`).Scan(&n); err != nil || n != 1 {
		t.Errorf("CONTROL: the system scope sees %d rows (%v), want 1", n, err)
	}
}

// TestPGTheTableIsBounded: with the table at its bound, a new failure goes
// to the overflow row. The bound is lowered by writing with a small limit
// through write itself (MaxRows rows would make the test slow).
func TestPGTheTableIsBounded(t *testing.T) {
	s, _ := pgStore(t)
	ctx := sys(context.Background())
	p := func(kind string) prepared {
		r, _ := prepare(Event{At: t0, Source: SourceServer, Kind: kind, Message: "m"}, t0)
		return r
	}
	for _, k := range []string{"a", "b"} {
		if ok, err := s.write(ctx, p(k), Bounds{Total: 2, Source: 9, Origin: 9}); err != nil || !ok {
			t.Fatalf("write %s: %v %v", k, ok, err)
		}
	}
	if ok, err := s.write(ctx, p("c"), Bounds{Total: 2, Source: 9, Origin: 9}); err != nil || ok {
		t.Errorf("a third row under a bound of 2: written %v (%v)", ok, err)
	}
	if ok, err := s.write(ctx, p("a"), Bounds{Total: 2, Source: 9, Origin: 9}); err != nil || !ok {
		t.Errorf("a known row at the bound is still counted: %v (%v)", ok, err)
	}
	rows, _ := s.Rows(ctx, time.Time{}, 0)
	if len(rows) != 2 {
		t.Errorf("%d rows, want 2", len(rows))
	}
}

// TestPGReportStateKeepsOneInstallID: the first Load makes the id, a second
// keeps it; Save writes the progress and never the id.
func TestPGReportStateKeepsOneInstallID(t *testing.T) {
	s, _ := pgStore(t)
	st := NewPGState(s)
	ctx := context.Background()
	a, err := st.Load(ctx)
	if err != nil || !ValidInstallID(a.InstallID) || !a.LastSuccess.IsZero() {
		t.Fatalf("first load %+v (%v)", a, err)
	}
	a.SentThrough, a.LastSuccess, a.LastAttempt, a.LastError = t0, t0.Add(time.Minute), t0.Add(time.Minute), "it answered 403"
	a.InstallID = "0000000000000000000000000000000f"
	if err := st.Save(ctx, a); err != nil {
		t.Fatal(err)
	}
	b, err := NewPGState(s).Load(ctx)
	if err != nil || b.InstallID == "0000000000000000000000000000000f" || !b.SentThrough.Equal(t0) || !b.LastSuccess.Equal(t0.Add(time.Minute)) || b.LastError != "it answered 403" {
		t.Errorf("second load %+v (%v), first id %s", b, err, a.InstallID)
	}
}

// TestPGIntakeKeepsAnInstallsLatestTotal: a report re-sent is the same row,
// its count REPLACED; another install is another row; the stored message is
// normalised and redacted; a member's principal sees nothing.
func TestPGIntakeKeepsAnInstallsLatestTotal(t *testing.T) {
	s, pool := pgStore(t)
	in := NewPGIntake(s)
	ctx := context.Background()
	rep := func(install string, count int64) Batch {
		return Batch{Format: ReportFormat, InstallID: install, Errors: []ReportedError{{Fingerprint: "0123456789abcdef", Source: SourceServer,
			Kind: "http.500", Message: "GET /a/7 failed: token=" + fakeToken, Count: count, FirstSeen: t0, LastSeen: t0.Add(time.Minute), Version: "v1"}}}
	}
	const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	for _, r := range []Batch{rep(a, 2), rep(a, 5), rep(b, 1)} {
		if n, err := in.Take(ctx, r, t0.Add(time.Hour)); n != 1 || err != nil {
			t.Fatalf("take: %d, %v", n, err)
		}
	}
	rows, err := in.Rows(ctx, time.Time{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("%d rows (%v)", len(rows), err)
	}
	gs := GroupIntake(rows)
	if len(gs) != 1 || gs[0].Installs != 2 || gs[0].Count != 6 || gs[0].Message != "GET <path> failed: <x>" {
		t.Errorf("groups %+v", gs)
	}
	member := authz.WithPrincipal(context.Background(), authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaSession})
	var n int
	if err := pool.QueryRow(member, `SELECT count(*) FROM error_reports`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a user principal sees %d rows (%v)", n, err)
	}
	if _, err := in.Take(ctx, Batch{Format: "other"}, t0); err == nil {
		t.Error("a malformed report was taken")
	}
	if n, err := in.Prune(ctx, t0.Add(2*time.Hour)); n != 2 || err != nil {
		t.Errorf("pruned %d (%v)", n, err)
	}
}

// TestPGABrowserFloodCannotCrowdOutTheServer: browser rows from many users
// fill the browser's share (and each user is held to its own), and a NEW
// server error still gets its own row — the per-source bound, in SQL.
func TestPGABrowserFloodCannotCrowdOutTheServer(t *testing.T) {
	s, _ := pgStore(t)
	ctx := sys(context.Background())
	for i := range SourceRows[SourceBrowser] + 50 {
		ev := Event{At: t0, Source: SourceBrowser, Kind: "browser.error", Message: "m", Location: "l" + itoa(i),
			Origin: "user " + itoa(i/OriginRows)}
		if _, err := s.Record(ctx, []Event{ev}); err != nil {
			t.Fatal(err)
		}
	}
	// One user past its own share: counted into the browser's overflow.
	_, _ = s.Record(ctx, []Event{{At: t0, Source: SourceBrowser, Kind: "browser.error", Message: "m", Location: "one more", Origin: "user 0"}})
	if _, err := s.Record(ctx, []Event{{At: t0, Source: SourceServer, Kind: "http.500", Message: "a new server error"}}); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.Rows(ctx, time.Time{}, 0)
	var browser, server int
	var serverRow bool
	for _, r := range rows {
		switch {
		case r.Source == SourceBrowser && r.Kind != KindOverflow:
			browser++
		case r.Source == SourceServer && r.Kind == "http.500":
			serverRow = true
		}
		if r.Source == SourceServer {
			server++
		}
	}
	if browser != SourceRows[SourceBrowser] || !serverRow || server != 1 {
		t.Errorf("%d browser rows (want %d), the server's own row %v, %d server rows", browser, SourceRows[SourceBrowser], serverRow, server)
	}
}

// TestPGIntakeEvictsAnInstallsOldestPastItsShare: in SQL, a newer row past
// IntakeInstallRows replaces the install's oldest; an older one is not kept;
// past the hour's new installs a new id is ErrIntakeFull.
func TestPGIntakeEvictsAnInstallsOldestPastItsShare(t *testing.T) {
	s, _ := pgStore(t)
	in := NewPGIntake(s)
	in.Budget = IntakeBudget{RowsPerHour: 100000, InstallsPerHour: 1}
	ctx := context.Background()
	const a = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	now := t0.Add(48 * time.Hour)
	loc := func(i int) string { return fmt.Sprintf("internal/x.f%d", i) }
	fp := func(i int) string { return SharedFingerprint("k", "", loc(i)) }
	for start := 0; start < IntakeInstallRows; start += ReportBatchMax {
		rep := Batch{Format: ReportFormat, InstallID: a}
		for i := start + 1; i <= start+ReportBatchMax; i++ {
			rep.Errors = append(rep.Errors, ReportedError{Fingerprint: fp(i), Location: loc(i), Source: SourceServer, Kind: "k", Count: 1, LastSeen: t0.Add(time.Duration(i) * time.Second)})
		}
		if _, err := in.Take(ctx, rep, now); err != nil {
			t.Fatal(err)
		}
	}
	newer := Batch{Format: ReportFormat, InstallID: a, Errors: []ReportedError{{Fingerprint: fp(9999), Location: loc(9999), Source: SourceServer, Kind: "k", Count: 1, LastSeen: t0.Add(time.Hour)}}}
	if _, err := in.Take(ctx, newer, now); err != nil {
		t.Fatal(err)
	}
	rows, _ := in.Rows(ctx, time.Time{})
	have := map[string]bool{}
	for _, r := range rows {
		have[r.Fingerprint] = true
	}
	if len(rows) != IntakeInstallRows || !have[fp(9999)] || have[fp(1)] {
		t.Errorf("%d rows; the newer kept %v, the oldest kept %v", len(rows), have[fp(9999)], have[fp(1)])
	}
	// A fresh intake — a restart, or another replica — counts the hour from
	// the table, so the budget holds.
	again := NewPGIntake(s)
	again.Budget = IntakeBudget{RowsPerHour: 100000, InstallsPerHour: 1}
	other := Batch{Format: ReportFormat, InstallID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Errors: []ReportedError{{Fingerprint: fp(1), Location: loc(1), Source: SourceServer, Kind: "k", Count: 1}}}
	if _, err := again.Take(ctx, other, now); !errors.Is(err, ErrIntakeFull) {
		t.Errorf("a second new install in an hour of one, on a fresh intake: %v", err)
	}
	if _, err := again.Take(ctx, other, now.Add(2*time.Hour)); err != nil {
		t.Errorf("CONTROL, the next hour: %v", err)
	}
}
