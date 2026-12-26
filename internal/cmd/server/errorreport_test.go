package server

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/errlog"
)

// runErrorReports builds this binary's reporter from env exactly as boot does
// (loadConfig, then buildErrorReporter over a log holding one error) and,
// when there is one, runs it with no start delay until its first pass is
// over; it returns how many requests a stub intake received.
func runErrorReports(t *testing.T, env map[string]string) int32 {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	if env[envErrorReportURL] == "stub" {
		env[envErrorReportURL] = srv.URL
	}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	store := &errlog.Mem{}
	_, _ = store.Record(context.Background(), []errlog.Event{{Source: errlog.SourceServer, Kind: "http.500", Message: "GET /x answered 500"}})
	r := buildErrorReporter(cfg, store, &errlog.MemState{}, log.New(io.Discard, "", 0))
	if r == nil {
		// Nothing to run: give a stray sender a window to show up.
		time.Sleep(50 * time.Millisecond)
		return n.Load()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	passes := 0
	go func() {
		// The first wait is the start delay: answered at once. The second is
		// the one after the first pass: cancelled, which ends Run.
		r.Run(ctx, func(time.Duration) <-chan time.Time {
			passes++
			c := make(chan time.Time, 1)
			if passes == 1 {
				c <- time.Time{}
			} else {
				cancel()
			}
			return c
		})
		close(done)
	}()
	<-done
	return n.Load()
}

// TestNoErrorReportIsSentUnlessTheURLIsSet: THE OFF-BY-DEFAULT GUARD. With
// MUSTER_ERROR_REPORT_URL unset nothing is built and nothing is sent, a
// token alone included; the POSITIVE CONTROL, with it set, sends exactly one
// batch to the stub. Red with buildErrorReporter's URL check removed
// (mutation-checked: the unset case then builds a reporter).
func TestNoErrorReportIsSentUnlessTheURLIsSet(t *testing.T) {
	if n := runErrorReports(t, map[string]string{}); n != 0 {
		t.Errorf("unset: %d report(s) sent", n)
	}
	cfg, err := loadConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if r := buildErrorReporter(cfg, &errlog.Mem{}, &errlog.MemState{}, log.New(io.Discard, "", 0)); r != nil {
		t.Errorf("unset: a reporter was built (to %q)", r.URL)
	}
	if n := runErrorReports(t, map[string]string{envErrorReportURL: "stub", envErrorReportToken: "mst_intake-key"}); n != 1 {
		t.Errorf("POSITIVE CONTROL: set, the stub received %d batch(es), want exactly 1", n)
	}
}

// TestErrorReportConfigRefusesHalfASetting: a URL without a token, a token
// without a URL, and a plain-http URL to another machine each refuse to boot,
// naming the variable; http to this machine's loopback is taken.
func TestErrorReportConfigRefusesHalfASetting(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"url alone":   {map[string]string{envErrorReportURL: "https://intake.example.test/api/error-reports"}, envErrorReportToken},
		"token alone": {map[string]string{envErrorReportToken: "mst_x"}, envErrorReportURL},
		"plain http":  {map[string]string{envErrorReportURL: "http://intake.example.test/x", envErrorReportToken: "mst_x"}, envErrorReportURL},
		"not a url":   {map[string]string{envErrorReportURL: "intake", envErrorReportToken: "mst_x"}, envErrorReportURL},
	} {
		if _, err := loadConfig(func(k string) string { return c.env[k] }); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: booted, or the refusal does not name %s: %v", name, c.want, err)
		}
	}
	env := map[string]string{envErrorReportURL: "http://127.0.0.1:9/api/error-reports", envErrorReportToken: "mst_x"}
	if cfg, err := loadConfig(func(k string) string { return env[k] }); err != nil || cfg.ErrorReportURL == "" {
		t.Errorf("loopback http: %v", err)
	}
}

// TestTheBannerSaysWhetherErrorReportsAreSent: OFF by default, naming the
// variable; ON naming the intake's host (never its path or the token).
func TestTheBannerSaysWhetherErrorReportsAreSent(t *testing.T) {
	pool := &pgxpool.Pool{}
	off := renderBannerWithPool(t, config{}, api.Extensions{}, pool)
	if !strings.Contains(off, "error reports: OFF ("+envErrorReportURL+" is not set)") {
		t.Errorf("off, the banner does not say so:\n%s", off)
	}
	on := renderBannerWithPool(t, config{ErrorReportURL: "https://intake.example.test/api/error-reports?k=v", ErrorReportToken: "mst_secret-token"}, api.Extensions{}, pool)
	if !strings.Contains(on, "error reports: ON — new error groups to intake.example.test") || strings.Contains(on, "mst_secret-token") || strings.Contains(on, "k=v") {
		t.Errorf("on, the banner does not name the intake's host alone:\n%s", on)
	}
	if noDB := renderBannerWithPool(t, config{ErrorReportURL: "https://intake.example.test/x", ErrorReportToken: "t"}, api.Extensions{}, nil); !strings.Contains(noDB, "error reports: OFF (there is no database") {
		t.Errorf("no database:\n%s", noDB)
	}
}
