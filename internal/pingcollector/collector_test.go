package pingcollector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/usageping"
)

func pgStore(t *testing.T) (*PG, *pgxpool.Pool) {
	t.Helper()
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS usage_pings`); err != nil {
		t.Fatal(err)
	}
	p := NewPG(pool)
	if err := p.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema is not idempotent: %v", err)
	}
	return p, pool
}

const (
	idA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	idB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	idC = "cccccccccccccccccccccccccccccccc"
)

func serverBody(id, version, deploy, hosts, agents string) string {
	b, _ := json.Marshal(usageping.Payload{InstallID: id, Kind: usageping.KindServer, Version: version, Deploy: deploy,
		OS: "linux", Arch: "amd64", Hosts: hosts, Agents: agents})
	return string(b)
}

func mirrorBody(id, version string) string {
	b, _ := json.Marshal(usageping.Payload{InstallID: id, Kind: usageping.KindMirror, Version: version, Deploy: usageping.DeployBinary,
		OS: "darwin", Arch: "arm64"})
	return string(b)
}

// fakeStore records Upserts, for the handler tests that need no database.
type fakeStore struct{ n int }

func (f *fakeStore) Upsert(context.Context, time.Time, usageping.Payload, time.Time) error {
	f.n++
	return nil
}
func (f *fakeStore) Prune(context.Context, time.Time) error { return nil }
func (f *fakeStore) Stats(context.Context, time.Time, time.Time) (Stats, error) {
	return Stats{}, nil
}

func post(t *testing.T, h http.Handler, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/ping", strings.NewReader(body))
	req.RemoteAddr = "203.0.113.77:41234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestSchemaRejection(t *testing.T) {
	f := &fakeStore{}
	h := (&Server{Store: f}).Handler()
	good := serverBody(idA, "0.301.0", "compose", "1", "2-5")
	if code := post(t, h, good); code != http.StatusNoContent {
		t.Fatalf("a valid payload: %d (positive control)", code)
	}
	for name, body := range map[string]string{
		"unknown field":   strings.TrimSuffix(good, "}") + `,"hostname":"box"}`,
		"not json":        "hello",
		"two objects":     good + good,
		"array":           "[" + good + "]",
		"bad kind":        strings.Replace(good, `"server"`, `"laptop"`, 1),
		"raw count":       strings.Replace(good, `"hosts":"1"`, `"hosts":"3"`, 1),
		"missing version": strings.Replace(good, `"version":"0.301.0",`, "", 1),
		"mirror bands":    strings.Replace(good, `"server"`, `"mirror"`, 1),
	} {
		if code := post(t, h, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if f.n != 1 {
		t.Fatalf("stored %d, want only the valid one", f.n)
	}
}

func TestBodyLimit(t *testing.T) {
	f := &fakeStore{}
	h := (&Server{Store: f}).Handler()
	// Valid JSON with a big but schema-legal-looking pad: refused by size,
	// before it is parsed.
	big := `{"install_id":"` + idA + `","kind":"mirror","version":"1","deploy":"binary","os":"linux","arch":"amd64"}` + strings.Repeat(" ", usageping.MaxBody)
	if code := post(t, h, big); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("an oversized body: %d, want 413", code)
	}
	// Control: the same object, without the padding, is kept.
	if code := post(t, h, strings.TrimRight(big, " ")); code != http.StatusNoContent {
		t.Fatalf("the same body unpadded: %d, want 204", code)
	}
	if f.n != 1 {
		t.Fatalf("stored %d, want 1", f.n)
	}
}

func TestRateLimitPerInstallID(t *testing.T) {
	f := &fakeStore{}
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	s := &Server{Store: f, Limit: NewLimiter(3, time.Hour, 100), Now: func() time.Time { return now }}
	h := s.Handler()
	for i := 1; i <= 3; i++ {
		if code := post(t, h, mirrorBody(idA, "1")); code != http.StatusNoContent {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	if code := post(t, h, mirrorBody(idA, "1")); code != http.StatusTooManyRequests {
		t.Fatalf("the 4th in the hour: %d, want 429", code)
	}
	// Another install is not limited by the first.
	if code := post(t, h, mirrorBody(idB, "1")); code != http.StatusNoContent {
		t.Fatalf("another install: %d, want 204", code)
	}
	now = now.Add(time.Hour)
	if code := post(t, h, mirrorBody(idA, "1")); code != http.StatusNoContent {
		t.Fatalf("an hour later: %d, want 204", code)
	}
	if f.n != 5 {
		t.Fatalf("stored %d, want 5", f.n)
	}
}

func TestLimiterRefusesNewIDsWhenFull(t *testing.T) {
	l := NewLimiter(1, time.Hour, 2)
	t0 := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if !l.Allow(idA, t0) || !l.Allow(idB, t0) {
		t.Fatal("first two")
	}
	if l.Allow(idC, t0) {
		t.Fatal("a third id while full was allowed")
	}
	if !l.Allow(idC, t0.Add(time.Hour)) {
		t.Fatal("after the window, the expired ids are dropped and a new one is allowed")
	}
}

// TestOneRowPerInstallPerDayAndNoAddress: two heartbeats from one install on
// one day are one row holding the later fields; the next day is a second
// row; the table's columns are the payload's and nothing about the request,
// and no stored value is the client's address.
func TestOneRowPerInstallPerDayAndNoAddress(t *testing.T) {
	p, pool := pgStore(t)
	now := time.Date(2030, 6, 1, 9, 0, 0, 0, time.UTC)
	h := (&Server{Store: p, Now: func() time.Time { return now }}).Handler()
	if code := post(t, h, serverBody(idA, "0.300.0", "compose", "1", "1")); code != http.StatusNoContent {
		t.Fatal(code)
	}
	now = now.Add(5 * time.Hour)
	if code := post(t, h, serverBody(idA, "0.301.0", "compose", "2-5", "6+")); code != http.StatusNoContent {
		t.Fatal(code)
	}
	ctx := context.Background()
	var n int
	var version, hosts, agents string
	if err := pool.QueryRow(ctx, `SELECT count(*), max(version), max(hosts), max(agents) FROM usage_pings`).Scan(&n, &version, &hosts, &agents); err != nil {
		t.Fatal(err)
	}
	if n != 1 || version != "0.301.0" || hosts != "2-5" || agents != "6+" {
		t.Fatalf("rows=%d version=%s hosts=%s agents=%s; want one row with the later fields", n, version, hosts, agents)
	}
	now = now.Add(24 * time.Hour)
	if code := post(t, h, serverBody(idA, "0.301.0", "compose", "2-5", "6+")); code != http.StatusNoContent {
		t.Fatal(code)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM usage_pings`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows after the next day = %d (%v), want 2", n, err)
	}

	// The columns, as a literal: nothing about the request.
	rows, err := pool.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_name = 'usage_pings'`)
	if err != nil {
		t.Fatal(err)
	}
	var cols []string
	for rows.Next() {
		var c string
		_ = rows.Scan(&c)
		cols = append(cols, c)
	}
	rows.Close()
	sort.Strings(cols)
	want := []string{"agents", "arch", "day", "deploy", "hosts", "install_id", "kind", "os", "updated_at", "version"}
	if !reflect.DeepEqual(cols, want) {
		t.Fatalf("columns = %v, want %v", cols, want)
	}
	// And no stored value carries the address the requests came from.
	var hit int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM usage_pings t WHERE t::text LIKE '%203.0.113%'`).Scan(&hit); err != nil || hit != 0 {
		t.Fatalf("rows naming the client address = %d (%v)", hit, err)
	}
}

// TestStatsAggregation: a fixed set of heartbeats over three days, and the
// stats' numbers as literals.
func TestStatsAggregation(t *testing.T) {
	p, _ := pgStore(t)
	d1 := time.Date(2030, 6, 1, 10, 0, 0, 0, time.UTC)
	d2, d3 := d1.AddDate(0, 0, 1), d1.AddDate(0, 0, 2)
	ctx := context.Background()
	put := func(day time.Time, body string) {
		var pl usageping.Payload
		if err := json.Unmarshal([]byte(body), &pl); err != nil {
			t.Fatal(err)
		}
		if err := p.Upsert(ctx, dayOf(day), pl, day); err != nil {
			t.Fatal(err)
		}
	}
	put(d1, serverBody(idA, "0.300.0", "compose", "1", "2-5"))
	put(d1, serverBody(idB, "0.301.0", "kubernetes", "6+", "6+"))
	put(d1, mirrorBody(idC, "0.301.0"))
	put(d2, serverBody(idA, "0.301.0", "compose", "2-5", "2-5"))
	put(d2, mirrorBody(idC, "0.301.0"))
	put(d2, mirrorBody(idA, "0.300.0")) // the same id as a server, another kind
	// An old row outside the window.
	put(d1.AddDate(0, 0, -40), serverBody(idC, "0.200.0", "binary", "0", "0"))

	now := d3.Add(time.Hour)
	s := &Server{Store: p, StatsToken: strings.Repeat("t", 32), Now: func() time.Time { return now }}
	h := s.Handler()
	get := func(q, auth string) (*httptest.ResponseRecorder, Stats) {
		req := httptest.NewRequest(http.MethodGet, "/v1/stats"+q, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var st Stats
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
				t.Fatal(err)
			}
		}
		return rec, st
	}
	if rec, _ := get("?days=3", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d, want 401", rec.Code)
	}
	if rec, _ := get("?days=3", "Bearer wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d, want 401", rec.Code)
	}
	if rec, _ := get("?days=91", "Bearer "+s.StatsToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("91 days: %d, want 400", rec.Code)
	}
	rec, st := get("?days=3", "Bearer "+s.StatsToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	if st.From != "2030-06-01" || st.To != "2030-06-03" {
		t.Fatalf("window %s..%s", st.From, st.To)
	}
	if !reflect.DeepEqual(st.Installs, map[string]int{"server": 2, "mirror": 2}) {
		t.Fatalf("installs = %v, want server 2, mirror 2", st.Installs)
	}
	if len(st.Days) != 3 {
		t.Fatalf("days = %d, want 3 (an empty day included)", len(st.Days))
	}
	day1, day2, day3 := st.Days[0], st.Days[1], st.Days[2]
	if day1.Servers != 2 || day1.Mirrors != 1 || day2.Servers != 1 || day2.Mirrors != 2 || day3.Servers != 0 || day3.Mirrors != 0 {
		t.Fatalf("per day servers/mirrors = %d/%d %d/%d %d/%d, want 2/1 1/2 0/0",
			day1.Servers, day1.Mirrors, day2.Servers, day2.Mirrors, day3.Servers, day3.Mirrors)
	}
	if want := map[string]map[string]int{"server": {"0.300.0": 1, "0.301.0": 1}, "mirror": {"0.301.0": 1}}; !reflect.DeepEqual(day1.ByVersion, want) {
		t.Fatalf("day 1 by version = %v, want %v", day1.ByVersion, want)
	}
	if want := map[string]map[string]int{"server": {"compose": 1, "kubernetes": 1}, "mirror": {"binary": 1}}; !reflect.DeepEqual(day1.ByDeploy, want) {
		t.Fatalf("day 1 by deploy = %v, want %v", day1.ByDeploy, want)
	}
	if want := map[string]int{"1": 1, "6+": 1}; !reflect.DeepEqual(day1.Hosts, want) {
		t.Fatalf("day 1 hosts = %v, want %v", day1.Hosts, want)
	}
	if want := map[string]int{"2-5": 1}; !reflect.DeepEqual(day2.Agents, want) {
		t.Fatalf("day 2 agents = %v, want %v", day2.Agents, want)
	}
	if want := map[string]map[string]int{"server": {"0.301.0": 1}, "mirror": {"0.301.0": 1, "0.300.0": 1}}; !reflect.DeepEqual(day2.ByVersion, want) {
		t.Fatalf("day 2 by version = %v, want %v", day2.ByVersion, want)
	}
	// Pruning at the retention boundary keeps the 40-day-old row; pruning
	// before day 1 drops it and nothing else.
	if err := p.Prune(ctx, dayOf(now.Add(-Retention))); err != nil {
		t.Fatal(err)
	}
	_, st = get("?days=90", "Bearer "+s.StatsToken)
	if !reflect.DeepEqual(st.Installs, map[string]int{"server": 3, "mirror": 2}) {
		t.Fatalf("installs over 90 days = %v, want server 3, mirror 2", st.Installs)
	}
	if err := p.Prune(ctx, d1); err != nil {
		t.Fatal(err)
	}
	_, st = get("?days=90", "Bearer "+s.StatsToken)
	if !reflect.DeepEqual(st.Installs, map[string]int{"server": 2, "mirror": 2}) {
		t.Fatalf("after pruning before day 1: %v, want server 2, mirror 2", st.Installs)
	}
}

func TestStatsOffWithoutAToken(t *testing.T) {
	h := (&Server{Store: &fakeStore{}}).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/stats", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("stats with no token configured: %d, want 404", rec.Code)
	}
}

func dayOf(t time.Time) time.Time { return day(t) }
