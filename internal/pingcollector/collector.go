// Package pingcollector receives muster's anonymous usage ping
// (internal/usageping; docs/usage-ping.md) and answers aggregate questions
// about it. cmd/muster-ping-collector serves it.
//
// 🔴 WHAT IT KEEPS IS EXACTLY THE PAYLOAD, ONE ROW PER (install id, kind, UTC
// day), AND NOTHING ABOUT THE REQUEST. The table has no column for an
// address, a user agent or a header (TestOneRowPerInstallPerDayAndNoAddress
// pins its column set), the handler never reads r.RemoteAddr or a forwarding
// header, and nothing here logs a request. A later heartbeat the same day
// replaces that day's row, so an install is one row a day whatever it sends.
// Rows older than Retention are deleted.
package pingcollector

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/usageping"
)

// Retention is how long a day's rows are kept.
const Retention = 180 * 24 * time.Hour

// MaxStatsDays is the longest window /v1/stats answers for.
const MaxStatsDays = 90

// Store is where the heartbeats go.
type Store interface {
	// Upsert keeps p as install p.InstallID's row for kind p.Kind on day,
	// replacing that day's earlier one.
	Upsert(ctx context.Context, day time.Time, p usageping.Payload, seen time.Time) error
	// Prune deletes the rows of days before day.
	Prune(ctx context.Context, before time.Time) error
	// Stats aggregates the days from..to (UTC dates, inclusive).
	Stats(ctx context.Context, from, to time.Time) (Stats, error)
}

// Stats is /v1/stats's answer: aggregates only, never an install id.
type Stats struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Installs is the distinct installs seen in the window, by kind.
	Installs map[string]int `json:"installs"`
	Days     []Day          `json:"days"`
}

// Day is one UTC day's counts. Servers and Mirrors are the installs of each
// kind that sent that day (each mirror is one active host); the maps count
// installs by version and by deploy mode per kind ("server" / "mirror"), and
// the servers by their banded host and agent counts.
type Day struct {
	Day       string                    `json:"day"`
	Servers   int                       `json:"servers"`
	Mirrors   int                       `json:"mirrors"`
	ByVersion map[string]map[string]int `json:"by_version"`
	ByDeploy  map[string]map[string]int `json:"by_deploy"`
	Hosts     map[string]int            `json:"server_hosts"`
	Agents    map[string]int            `json:"server_agents"`
}

// Server is the collector's HTTP side.
type Server struct {
	Store Store
	// StatsToken is the bearer token /v1/stats requires; "" turns /v1/stats
	// off (404).
	StatsToken string
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	pruneMu   sync.Mutex
	lastPrune time.Time
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Handler serves POST /v1/ping, GET /v1/stats and GET /healthz.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/ping", s.ping)
	mux.HandleFunc("GET /v1/stats", s.stats)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	return mux
}

// day is t's UTC date.
func day(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (s *Server) ping(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, usageping.MaxBody))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	var p usageping.Payload
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || dec.More() {
		http.Error(w, "malformed payload", http.StatusBadRequest)
		return
	}
	if err := p.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// No per-install rate limit: a repeat the same day only replaces that
	// day's one row, so it can add nothing, and a limiter's table filling up
	// would refuse real installs.
	now := s.now()
	if err := s.Store.Upsert(r.Context(), day(now), p, now); err != nil {
		http.Error(w, "not stored", http.StatusServiceUnavailable)
		return
	}
	s.maybePrune(r.Context(), now)
	w.WriteHeader(http.StatusNoContent)
}

// maybePrune deletes expired days at most once an hour, on the request path:
// one DELETE, so the collector needs no loop of its own.
func (s *Server) maybePrune(ctx context.Context, now time.Time) {
	s.pruneMu.Lock()
	due := now.Sub(s.lastPrune) >= time.Hour
	if due {
		s.lastPrune = now
	}
	s.pruneMu.Unlock()
	if due {
		_ = s.Store.Prune(ctx, day(now.Add(-Retention)))
	}
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	if s.StatsToken == "" {
		http.NotFound(w, r)
		return
	}
	got := []byte(r.Header.Get("Authorization"))
	want := []byte("Bearer " + s.StatsToken)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxStatsDays {
			http.Error(w, "days must be 1-"+strconv.Itoa(MaxStatsDays), http.StatusBadRequest)
			return
		}
		days = n
	}
	to := day(s.now())
	from := to.AddDate(0, 0, -(days - 1))
	st, err := s.Store.Stats(r.Context(), from, to)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(st)
}
