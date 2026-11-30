package pingcollector

import (
	"crypto/subtle"
	"encoding/json"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// readStats is the ONE gate and window both stats views use: off (404) with
// no token, 401 without the bearer, 400 for a bad ?days=, else the Stats for
// the last days (default 30). ok is false when it has answered already.
func (s *Server) readStats(w http.ResponseWriter, r *http.Request) (Stats, bool) {
	if s.StatsToken == "" {
		http.NotFound(w, r)
		return Stats{}, false
	}
	got := []byte(r.Header.Get("Authorization"))
	want := []byte("Bearer " + s.StatsToken)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return Stats{}, false
	}
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxStatsDays {
			http.Error(w, "days must be 1-"+strconv.Itoa(MaxStatsDays), http.StatusBadRequest)
			return Stats{}, false
		}
		days = n
	}
	to := day(s.now())
	from := to.AddDate(0, 0, -(days - 1))
	st, err := s.Store.Stats(r.Context(), from, to)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return Stats{}, false
	}
	return st, true
}

// stats is GET /v1/stats: the Stats as JSON.
func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	st, ok := s.readStats(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(st)
}

// statsPage is GET /v1/stats/page: the same Stats, behind the same gate, as
// one server-rendered HTML table — no script, no external asset (the
// Content-Security-Policy allows nothing but its own inline style).
func (s *Server) statsPage(w http.ResponseWriter, r *http.Request) {
	st, ok := s.readStats(w, r)
	if !ok {
		return
	}
	v := pageView{From: st.From, To: st.To, Servers: st.Installs["server"], Mirrors: st.Installs["mirror"]}
	// Newest day first.
	for i := len(st.Days) - 1; i >= 0; i-- {
		d := st.Days[i]
		v.Days = append(v.Days, pageDay{Day: d.Day, Servers: d.Servers, Mirrors: d.Mirrors,
			Versions: counts(d.ByVersion), Deploys: counts(d.ByDeploy)})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	_ = pageTmpl.Execute(w, v)
}

type pageView struct {
	From, To         string
	Servers, Mirrors int
	Days             []pageDay
}

type pageDay struct {
	Day               string
	Servers, Mirrors  int
	Versions, Deploys string
}

// counts renders {kind: {value: n}} as "server 0.301.0: 2, mirror 0.301.0: 1",
// servers first, then by value; "" when empty.
func counts(m map[string]map[string]int) string {
	var parts []string
	for _, kind := range []string{"server", "mirror"} {
		vals := make([]string, 0, len(m[kind]))
		for v := range m[kind] {
			vals = append(vals, v)
		}
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, kind+" "+v+": "+strconv.Itoa(m[kind][v]))
		}
	}
	return strings.Join(parts, ", ")
}

var pageTmpl = template.Must(template.New("stats").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>muster usage ping</title>
<style>body{font:14px system-ui,sans-serif;margin:2em}table{border-collapse:collapse}th,td{border:1px solid #ccc;padding:4px 8px;text-align:left;vertical-align:top}td.n{text-align:right}</style>
</head><body>
<h1>muster usage ping</h1>
<p>{{.From}} to {{.To}}: <strong data-total="server">{{.Servers}}</strong> server install(s), <strong data-total="mirror">{{.Mirrors}}</strong> mirror install(s) (active hosts).</p>
<table>
<thead><tr><th>day</th><th>servers</th><th>active hosts (mirrors)</th><th>by version</th><th>by deploy mode</th></tr></thead>
<tbody>
{{range .Days}}<tr data-day="{{.Day}}"><td>{{.Day}}</td><td class="n">{{.Servers}}</td><td class="n">{{.Mirrors}}</td><td>{{.Versions}}</td><td>{{.Deploys}}</td></tr>
{{end}}</tbody>
</table>
</body></html>
`))
