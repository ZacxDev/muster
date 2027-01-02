package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestBootSurvivesADatabaseThatStartsListeningLate drives buildApp — the real
// boot path — at a DSN whose port refuses connections for the first ~1.5 s and
// then forwards to the test database. That is the compose fresh-volume race:
// Postgres not yet on TCP when muster first connects. Before the retry,
// buildApp failed on the first refused connect.
func TestBootSurvivesADatabaseThatStartsListeningLate(t *testing.T) {
	oldInterval := dbConnectInterval
	dbConnectInterval = 200 * time.Millisecond
	t.Cleanup(func() { dbConnectInterval = oldInterval })

	real := dbtest.DSN(t)
	u, err := url.Parse(real)
	if err != nil {
		t.Fatal(err)
	}
	target := u.Host

	// Reserve a port, then release it: nothing listens there until the proxy starts.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	late := l.Addr().String()
	l.Close()

	started := make(chan struct{})
	go func() {
		time.Sleep(1500 * time.Millisecond)
		pl, err := net.Listen("tcp", late)
		if err != nil {
			t.Errorf("proxy listen: %v", err)
			close(started)
			return
		}
		close(started)
		t.Cleanup(func() { pl.Close() })
		for {
			c, err := pl.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, c) }()
				_, _ = io.Copy(c, up)
			}(c)
		}
	}()

	// Positive control on the setup: the late port really refuses at first.
	if c, err := net.DialTimeout("tcp", late, time.Second); err == nil {
		c.Close()
		t.Fatal("control FAILED: the late port accepted a connection before the proxy started")
	}

	u.Host = late
	cfg := dbConfig(t)
	cfg.Database = u.String()
	var buf bytes.Buffer
	app, err := buildApp(context.Background(), cfg, log.New(&buf, "", 0))
	<-started
	if err != nil {
		t.Fatalf("buildApp against a late-listening database: %v\nlog:\n%s", err, buf.String())
	}
	defer app.Close()
	if !strings.Contains(buf.String(), "connect attempt 1 failed") {
		t.Fatalf("expected at least one logged retry; log:\n%s", buf.String())
	}
}

// TestAMalformedDatabaseURLIsNotRetried: a bad DSN fails identically forever,
// so it must be refused at once, not after the whole budget.
func TestAMalformedDatabaseURLIsNotRetried(t *testing.T) {
	start := time.Now()
	_, err := connectDB(context.Background(), "postgres://%zz", log.New(io.Discard, "", 0), false)
	if err == nil || !strings.Contains(err.Error(), "parse database url") {
		t.Fatalf("err = %v, want a parse error", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %s: a malformed URL was retried", d)
	}
}

// TestBootFallsBackToTheKeptDatabaseURLOnARefusedLogin is the Compose stack's
// upgraded install whose Postgres refuses the password-less login
// (docker-compose.yml's DATABASE_URL): the boot connects with
// DATABASE_URL_FILE's user and password instead, over DATABASE_URL's own
// connection, logs it, and the doctor's report names it. Without the file the
// same boot fails, and it fails AT ONCE (a refused login is not retried).
func TestBootFallsBackToTheKeptDatabaseURLOnARefusedLogin(t *testing.T) {
	real := dbtest.DSN(t)
	u, err := url.Parse(real)
	if err != nil {
		t.Fatal(err)
	}
	// NO password, as the stack's socket URL has none: what a database with a
	// password rule answers it is the case the fallback exists for (libpq
	// refuses it client-side, "no password supplied"; pgx must still read
	// it as a refused login). And a WRONG one, for completeness.
	refused := *u
	refused.User = url.User(u.User.Username())
	wrong := *u
	wrong.User = url.UserPassword(u.User.Username(), "not-the-password")

	// Control: both are really refused, and quickly.
	for _, dsn := range []string{refused.String(), wrong.String()} {
		start := time.Now()
		_, err = connectDB(context.Background(), dsn, log.New(io.Discard, "", 0), true)
		if err == nil || !isLoginRefused(err) {
			t.Fatalf("control FAILED: %s gave %v, want a refused login", dsn, err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("a refused login took %s: it was retried", d)
		}
	}

	cfg := dbConfig(t)
	cfg.Database = refused.String()
	cfg.DatabaseFallback = real
	var buf bytes.Buffer
	booted := time.Now()
	app, err := buildApp(context.Background(), cfg, log.New(&buf, "", 0))
	if err != nil {
		t.Fatalf("buildApp with a refused DATABASE_URL and the kept file: %v\nlog:\n%s", err, buf.String())
	}
	defer app.Close()
	// With a fallback, the refused login ends the first try at once: the
	// fallback does not wait out the retry window.
	if d := time.Since(booted); d > 10*time.Second {
		t.Fatalf("the fallback boot took %s: the refused DATABASE_URL login was retried first", d)
	}
	if !strings.Contains(buf.String(), "db: connected with DATABASE_URL_FILE's user and password") {
		t.Fatalf("the boot does not log that it used the fallback:\n%s", buf.String())
	}
	// The doctor's report names it, read as the CLI reads it.
	req := httptest.NewRequest(http.MethodGet, api.DoctorPath, nil)
	req.Header.Set("Authorization", "Bearer "+cfg.HookToken)
	w := httptest.NewRecorder()
	app.srv.Handler().ServeHTTP(w, req)
	var rep struct {
		Database string `json:"database"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rep) != nil || rep.Database != "DATABASE_URL_FILE (fallback)" {
		t.Fatalf("/api/doctor: %d, database %q; want the fallback named: %s", w.Code, rep.Database, w.Body)
	}

	// With no fallback the refused login is retried for the whole window (as
	// it always was; TestBootWithoutAFallbackRetriesARefusedLoginInTheWindow),
	// then fails: a short window here, so the case costs seconds.
	oldBudget, oldInterval := dbConnectBudget, dbConnectInterval
	dbConnectBudget, dbConnectInterval = 2*time.Second, 200*time.Millisecond
	t.Cleanup(func() { dbConnectBudget, dbConnectInterval = oldBudget, oldInterval })
	cfg.DatabaseFallback = ""
	if _, err := buildApp(context.Background(), cfg, log.New(io.Discard, "", 0)); err == nil {
		t.Fatal("with no fallback, a refused DATABASE_URL booted")
	} else if !strings.Contains(err.Error(), "gave up after") {
		t.Fatalf("with no fallback, a refused login was not retried through the window: %v", err)
	}
}

// TestBootUsesDatabaseURLFirst: when DATABASE_URL's own login works, the
// fallback is never used, and the log says which one was.
func TestBootUsesDatabaseURLFirst(t *testing.T) {
	cfg := dbConfig(t)
	cfg.DatabaseFallback = "postgres://muster:wrong@127.0.0.1:1/nothing?sslmode=disable"
	var buf bytes.Buffer
	app, err := buildApp(context.Background(), cfg, log.New(&buf, "", 0))
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	defer app.Close()
	if !strings.Contains(buf.String(), "db: connected with DATABASE_URL\n") || strings.Contains(buf.String(), "DATABASE_URL_FILE") {
		t.Fatalf("want DATABASE_URL used and the fallback untouched; log:\n%s", buf.String())
	}
}

// TestFallbackDSNKeepsTheConnectionAndTakesTheLogin: the socket URL the
// Compose stack sets, with the kept TCP URL's user and password.
func TestFallbackDSNKeepsTheConnectionAndTakesTheLogin(t *testing.T) {
	got := fallbackDSN("postgres:///muster?host=/run/postgresql&user=muster&sslmode=disable",
		"postgres://muster:p%40ss@postgres:5432/muster?sslmode=disable")
	want := "postgres://muster:p%40ss@/muster?host=%2Frun%2Fpostgresql&sslmode=disable"
	if got != want {
		t.Fatalf("fallbackDSN = %q, want %q", got, want)
	}
	// Not a URL on either side: the file's value as it is.
	if got := fallbackDSN("host=/run/postgresql user=muster", "postgres://m:p@h/db"); got != "postgres://m:p@h/db" {
		t.Fatalf("a keyword DSN primary: %q", got)
	}
}

// TestDatabaseFallbackIsTheFileOnlyBesideDatabaseURL: the file is a fallback
// only when DATABASE_URL is set too (alone, it IS the URL); a missing file is
// no fallback; an unreadable one is an error.
func TestDatabaseFallbackIsTheFileOnlyBesideDatabaseURL(t *testing.T) {
	read := func(path string) ([]byte, error) {
		switch path {
		case "/kept":
			return []byte("postgres://muster:kept@postgres:5432/muster\n"), nil
		case "/broken":
			return nil, fs.ErrPermission
		}
		return nil, fs.ErrNotExist
	}
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	for _, c := range []struct {
		getenv  func(string) string
		want    string
		wantErr bool
	}{
		{env(envDatabase, "postgres:///m", envDatabaseFile, "/kept"), "postgres://muster:kept@postgres:5432/muster", false},
		{env(envDatabaseFile, "/kept"), "", false},
		{env(envDatabase, "postgres:///m", envDatabaseFile, "/missing"), "", false},
		{env(envDatabase, "postgres:///m"), "", false},
		{env(envDatabase, "postgres:///m", envDatabaseFile, "/broken"), "", true},
	} {
		got, err := databaseFallback(c.getenv, read)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("databaseFallback = %q, %v; want %q (error %v)", got, err, c.want, c.wantErr)
		}
	}
}

// TestBootWithoutAFallbackRetriesARefusedLoginInTheWindow: a deployment with
// ONLY DATABASE_URL (the Helm chart, every Kubernetes install) keeps the retry
// it always had for a REFUSED LOGIN, not just for an unreachable database. The
// DSN's port answers every login with Postgres's own 28P01 for the first
// ~1.5 s, then forwards to the test database: buildApp, with no fallback, must
// retry through the refusals and boot. Stopping at the first refused login is
// only for a deployment that has a fallback to try.
func TestBootWithoutAFallbackRetriesARefusedLoginInTheWindow(t *testing.T) {
	oldInterval := dbConnectInterval
	dbConnectInterval = 200 * time.Millisecond
	t.Cleanup(func() { dbConnectInterval = oldInterval })

	real := dbtest.DSN(t)
	u, err := url.Parse(real)
	if err != nil {
		t.Fatal(err)
	}
	target := u.Host
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	accept := time.Now().Add(1500 * time.Millisecond)
	var refusals atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				if time.Now().Before(accept) {
					// Postgres refusing the login: the startup message, then
					// a FATAL 28P01.
					be := pgproto3.NewBackend(c, c)
					if _, err := be.ReceiveStartupMessage(); err != nil {
						return
					}
					be.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "28P01",
						Message: `password authentication failed for user "muster"`})
					_ = be.Flush()
					refusals.Add(1)
					return
				}
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, c) }()
				_, _ = io.Copy(c, up)
			}(c)
		}
	}()

	// Control: the port really refuses the login at first, as Postgres does.
	probe := *u
	probe.Host = l.Addr().String()
	if _, err := connectDB(context.Background(), probe.String(), log.New(io.Discard, "", 0), true); err == nil || !isLoginRefused(err) {
		t.Fatalf("control FAILED: the early port gave %v, want a refused login", err)
	}

	cfg := dbConfig(t)
	cfg.Database = probe.String()
	cfg.DatabaseFallback = ""
	var buf bytes.Buffer
	app, err := buildApp(context.Background(), cfg, log.New(&buf, "", 0))
	if err != nil {
		t.Fatalf("buildApp with no fallback, against a login refused for 1.5 s: %v\nlog:\n%s", err, buf.String())
	}
	defer app.Close()
	if refusals.Load() < 2 || !strings.Contains(buf.String(), "SQLSTATE 28P01") || !strings.Contains(buf.String(), "db: connected with DATABASE_URL\n") {
		t.Fatalf("want refused attempts retried and then DATABASE_URL connected (%d refusals); log:\n%s", refusals.Load(), buf.String())
	}
}

// TestConnectDBRefusesAPoolerThatLosesSessionSettingsAtOnce: the refusal is
// not retried for the whole window, and its sentence reaches the boot log.
func TestConnectDBRefusesAPoolerThatLosesSessionSettingsAtOnce(t *testing.T) {
	dsn := (&dbtest.Pooler{Size: 20}).Start(t, dbtest.DSN(t))
	var logs bytes.Buffer
	pool, err := connectDB(dbtest.AsOperator(context.Background()), dsn, log.New(&logs, "", 0), false)
	if err == nil {
		pool.Close()
	}
	if !errors.Is(err, db.ErrSessionSettingsLost) {
		t.Fatalf("connectDB = %v, want ErrSessionSettingsLost", err)
	}
	if logs.Len() != 0 {
		t.Errorf("connectDB retried: %s", logs.String())
	}
	if want := "DATABASE_URL goes through a connection pooler that does not keep session settings between " +
		"statements (transaction or statement pooling), which muster needs: switch the pooler to session " +
		"pooling, or point DATABASE_URL directly at Postgres"; err.Error() != want {
		t.Errorf("the refusal reads %q, want %q", err, want)
	}
}
