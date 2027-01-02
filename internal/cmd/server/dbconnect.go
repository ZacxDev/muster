package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/db"
)

// The boot-time database connect budget. Package variables so a test can
// shorten the interval; production never changes them.
var (
	dbConnectBudget   = 30 * time.Second
	dbConnectInterval = time.Second
)

// connectDB is db.Connect, retried for up to dbConnectBudget at boot.
//
// 🔴 WHY A RETRY AT ALL: a database that is about to accept connections is
// not a configuration error. Measured with deploy/docker-compose.yml on a
// fresh volume: Postgres's init runs a temporary socket-only server, a
// socket-level readiness probe passes during it, muster's first TCP connect is
// refused, and one failed connect used to be a Fatalf — so the container
// crash-looped and `up --wait` saw a restarting muster. The compose healthcheck
// now probes TCP too; this closes the same race for every other orchestrator.
//
// ⚠ A MALFORMED URL IS NOT RETRIED: it fails the same way forever, so it is
// refused at once, before the first attempt.
//
// 🔴 A REFUSED LOGIN (SQLSTATE class 28: a wrong password, no pg_hba.conf
// rule) IS RETRIED LIKE ANY OTHER FAILURE, unless stopOnRefusedLogin. A
// deployment with ONLY a DATABASE_URL (the Helm chart, every Kubernetes
// install) may see a refused login that heals inside the window, for example
// a password Secret rotated beside a database still starting, and it keeps
// exactly the retry it always had. Only connectDatabase, when there IS a
// fallback login to try, stops at once, so the fallback does not wait out the
// whole budget first.
func connectDB(ctx context.Context, dsn string, logger *log.Logger, stopOnRefusedLogin bool) (*pgxpool.Pool, error) {
	if _, err := pgxpool.ParseConfig(dsn); err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	deadline := time.Now().Add(dbConnectBudget)
	for attempt := 1; ; attempt++ {
		pool, err := db.Connect(ctx, dsn)
		if err == nil {
			if attempt > 1 {
				logger.Printf("db: connected on attempt %d", attempt)
			}
			return pool, nil
		}
		if stopOnRefusedLogin && isLoginRefused(err) {
			return nil, err
		}
		// The pooler's mode is configuration: it does not heal in the window.
		if errors.Is(err, db.ErrSessionSettingsLost) {
			return nil, err
		}
		if time.Now().Add(dbConnectInterval).After(deadline) {
			return nil, fmt.Errorf("%w (gave up after %d attempts over %s)", err, attempt, dbConnectBudget)
		}
		logger.Printf("db: connect attempt %d failed, retrying in %s: %v", attempt, dbConnectInterval, err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(dbConnectInterval):
		}
	}
}

// isLoginRefused: Postgres answered, and refused this login (SQLSTATE class
// 28, invalid authorization: a wrong or missing password, no pg_hba rule).
func isLoginRefused(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "28")
}

// Which login connectDatabase used, for the boot log and GET /api/doctor.
const (
	databaseSourceURL      = envDatabase
	databaseSourceFallback = envDatabaseFile + " (fallback)"
)

// connectDatabase is connectDB on cfg.Database, with ONE fallback.
//
// 🔴 THE FALLBACK IS FOR THE COMPOSE STACK'S UPGRADED INSTALLS. The stack
// connects over Postgres's Unix socket with no password (docker-compose.yml,
// DATABASE_URL), which Postgres's image allows through its default `local all
// all trust` rule. An install whose pg_hba.conf was customised without that
// rule refuses that login; every install made by muster-init still holds the
// DATABASE_URL it wrote, with the database's password. So when Postgres
// REFUSES THE LOGIN (and only then: an unreachable database is not a login
// question), the same connection is tried once more with that file's user and
// password. Which one was used is logged and reported by the doctor.
func connectDatabase(ctx context.Context, cfg config, logger *log.Logger) (*pgxpool.Pool, string, error) {
	// With no fallback, a refused login is retried for the whole window, as
	// it always was (connectDB's note); with one, it ends the first try.
	hasFallback := cfg.DatabaseFallback != ""
	pool, err := connectDB(ctx, cfg.Database, logger, hasFallback)
	if err == nil {
		logger.Printf("db: connected with %s", databaseSourceURL)
		return pool, databaseSourceURL, nil
	}
	if !hasFallback || !isLoginRefused(err) {
		return nil, "", err
	}
	logger.Printf("db: Postgres refused the login of %s (%v); trying the user and password in %s",
		envDatabase, err, envDatabaseFile)
	pool, ferr := connectDB(ctx, fallbackDSN(cfg.Database, cfg.DatabaseFallback), logger, true)
	if ferr != nil {
		return nil, "", fmt.Errorf("%w; and with %s's user and password: %v", err, envDatabaseFile, ferr)
	}
	logger.Printf("db: connected with %s's user and password, over %s's connection: this database refuses "+
		"%s's own login (its pg_hba.conf has no local trust rule)", envDatabaseFile, envDatabase, envDatabase)
	return pool, databaseSourceFallback, nil
}

// fallbackDSN is primary with the user and password of fallback: the same
// database over the same connection (the socket), another login. When either
// is not a postgres URL with a user, fallback itself.
func fallbackDSN(primary, fallback string) string {
	p, perr := url.Parse(primary)
	f, ferr := url.Parse(fallback)
	if perr != nil || ferr != nil || f.User == nil || (p.Scheme != "postgres" && p.Scheme != "postgresql") {
		return fallback
	}
	q := p.Query()
	q.Del("user")
	q.Del("password")
	p.RawQuery = q.Encode()
	p.User = f.User
	return p.String()
}

// databaseFallback is DATABASE_URL_FILE's URL when DATABASE_URL is set too
// (when it is not, the file IS the database URL: withSecretFiles), or "": no
// file named, or none there (an install that never had one).
func databaseFallback(getenv func(string) string, readFile func(string) ([]byte, error)) (string, error) {
	path := strings.TrimSpace(getenv(envDatabaseFile))
	if getenv(envDatabase) == "" || path == "" {
		return "", nil
	}
	b, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s=%s: %v", envDatabaseFile, path, err)
	}
	return strings.TrimSpace(string(b)), nil
}
