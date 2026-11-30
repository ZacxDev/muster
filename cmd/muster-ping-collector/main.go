// Command muster-ping-collector receives muster's anonymous usage ping
// (docs/usage-ping.md) and serves aggregate counts of it. It is a separate,
// tiny service; muster itself never runs it. It lives in this repository so
// anyone can read exactly what is received and kept (internal/pingcollector).
//
//	POST /v1/ping    a heartbeat: strict JSON (usageping.Payload.Validate),
//	                 at most usageping.MaxBody bytes; 204 when kept.
//	GET  /v1/stats   aggregates for the last ?days=N (1-90, default 30):
//	                 installs and active hosts per day, by version and deploy
//	                 mode. Needs `Authorization: Bearer $MUSTER_PING_STATS_TOKEN`;
//	                 with no token set it is off (404).
//	GET  /v1/stats/page  the same numbers as one HTML table, behind the same
//	                 token (no script, nothing loaded from elsewhere).
//	GET  /healthz    ok.
//
// It keeps one row per install id, kind and UTC day — the payload's fields
// and nothing about the request: no address is read, stored or logged, and no
// request is logged at all. Rows older than 180 days are deleted.
//
// Environment:
//
//	DATABASE_URL              Postgres for the one table it creates (required)
//	MUSTER_PING_LISTEN        listen address (default :8080)
//	MUSTER_PING_STATS_TOKEN   bearer token for /v1/stats and /v1/stats/page ("" = both off)
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/pingcollector"
)

const (
	envDatabase   = "DATABASE_URL"
	envListen     = "MUSTER_PING_LISTEN"
	envStatsToken = "MUSTER_PING_STATS_TOKEN"
)

func main() {
	if err := run(os.Getenv); err != nil {
		fmt.Fprintf(os.Stderr, "muster-ping-collector: %v\n", err)
		os.Exit(1)
	}
}

func run(getenv func(string) string) error {
	dsn := getenv(envDatabase)
	if dsn == "" {
		return errors.New(envDatabase + " is required")
	}
	listen := getenv(envListen)
	if listen == "" {
		listen = ":8080"
	}
	token := getenv(envStatsToken)
	if token != "" && len(token) < 32 {
		return errors.New(envStatsToken + " must be at least 32 characters")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()
	store := pingcollector.NewPG(pool)
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = store.EnsureSchema(sctx)
	cancel()
	if err != nil {
		return fmt.Errorf("create the table: %w", err)
	}

	srv := &http.Server{
		Addr:              listen,
		Handler:           (&pingcollector.Server{Store: store, StatsToken: token}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8 << 10,
		// No ErrorLog of requests: net/http's own log names the remote
		// address on a TLS or protocol error, and this service logs none.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	stats := "off (no " + envStatsToken + ")"
	if token != "" {
		stats = "on (bearer token)"
	}
	log.Printf("muster-ping-collector: listening on %s; /v1/stats %s; rows kept %s", listen, stats, pingcollector.Retention)
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shctx, shcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shcancel()
	return srv.Shutdown(shctx)
}
