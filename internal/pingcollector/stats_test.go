package pingcollector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// statsStore answers Stats with a fixed value.
type statsStore struct {
	*fakeStore
	st Stats
}

func (s statsStore) Stats(context.Context, time.Time, time.Time) (Stats, error) { return s.st, nil }

// TestStatsPage: GET /v1/stats/page is behind the same gate as /v1/stats
// (404 with no token configured, 401 without or with a wrong bearer), and
// renders the Stats as one HTML table, newest day first, with literal
// numbers — no script and nothing loaded from elsewhere.
func TestStatsPage(t *testing.T) {
	token := strings.Repeat("t", 32)
	st := Stats{From: "2030-06-01", To: "2030-06-02", Installs: map[string]int{"server": 3, "mirror": 5},
		Days: []Day{
			{Day: "2030-06-01", Servers: 2, Mirrors: 4,
				ByVersion: map[string]map[string]int{"server": {"0.301.0": 1, "0.300.0": 1}, "mirror": {"0.301.0": 4}},
				ByDeploy:  map[string]map[string]int{"server": {"compose": 2}, "mirror": {"binary": 4}}},
			{Day: "2030-06-02", Servers: 1, Mirrors: 0,
				ByVersion: map[string]map[string]int{"server": {"0.301.0": 1}},
				ByDeploy:  map[string]map[string]int{"server": {"kubernetes": 1}}},
		}}
	get := func(s *Server, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/stats/page?days=2", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	if rec := get(&Server{Store: statsStore{&fakeStore{}, st}}, "Bearer "+token); rec.Code != http.StatusNotFound {
		t.Fatalf("no token configured: %d, want 404", rec.Code)
	}
	s := &Server{Store: statsStore{&fakeStore{}, st}, StatsToken: token}
	for _, auth := range []string{"", "Bearer wrong", token} {
		if rec := get(s, auth); rec.Code != http.StatusUnauthorized {
			t.Fatalf("Authorization %q: %d, want 401", auth, rec.Code)
		}
	}
	rec := get(s, "Bearer "+token)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") ||
		rec.Header().Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Fatalf("page: %d %v", rec.Code, rec.Header())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`2030-06-01 to 2030-06-02: <strong data-total="server">3</strong> server install(s), <strong data-total="mirror">5</strong> mirror install(s)`,
		`<tr data-day="2030-06-02"><td>2030-06-02</td><td class="n">1</td><td class="n">0</td><td>server 0.301.0: 1</td><td>server kubernetes: 1</td></tr>`,
		`<tr data-day="2030-06-01"><td>2030-06-01</td><td class="n">2</td><td class="n">4</td><td>server 0.300.0: 1, server 0.301.0: 1, mirror 0.301.0: 4</td><td>server compose: 2, mirror binary: 4</td></tr>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page lacks\n%s\nin\n%s", want, body)
		}
	}
	if strings.Index(body, `data-day="2030-06-02"`) > strings.Index(body, `data-day="2030-06-01"`) {
		t.Fatal("days are not newest first")
	}
	for _, bad := range []string{"<script", "src=", "href=", "http://", "https://"} {
		if strings.Contains(body, bad) {
			t.Fatalf("the page holds %q: it must load nothing", bad)
		}
	}
}
