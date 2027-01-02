package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/officers/metrics"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE OFFICER PAGE'S "PROGRESS" SECTION: the progress scoreboard
// (officer_scoreboard.go) drawn read-only — per KPI its weekly values as a
// small chart with the starting point (the frozen baseline) as a dashed line,
// and a week-by-week list. Kept in this file and hooked into the page by ONE
// line (renderOfficerDetail), so the page's own layout can change around it.
//
// 🔴 PLAIN WORDS (the non-technical UI rule): no metric names, versions,
// venues or links on screen; a week that was not measured says so and never
// shows a 0.

// progressBaselineSuffix is the page's Reset (POST /officers/{officer}…).
const progressBaselineSuffix = "/progress/baseline"

// registerOfficerProgressRoutes is the section's one write: Reset starting
// point, the owner's re-baseline from the page (the admin API's is POST
// /api/officers/defs/{officer}/scoreboard/baseline).
func (s *Server) registerOfficerProgressRoutes(mux Mux) {
	mux.HandleFunc("POST "+officersPagePath+"/{officer}"+progressBaselineSuffix, s.requireOperatorWrite(s.handleOfficerProgressBaseline))
}

// handleOfficerProgressBaseline is POST /officers/{officer}/progress/baseline:
// the person's own officer's re-baseline (builtin.Store.Rebaseline), then
// back to its Progress section. A team's officer, another person's and a
// ghost are all "no such officer" (the section is a person's own only).
func (s *Server) handleOfficerProgressBaseline(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scopeFor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("officer")
	if s.officerStore == nil || sc.Team || !sc.Manage {
		s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
		return
	}
	_, err := s.officerStore.Rebaseline(r.Context(), sc.Owner, id, s.officerNow())
	switch {
	case err == nil:
		http.Redirect(w, r, officerHref(sc, id, "")+"#officer-progress", http.StatusSeeOther)
	case errors.Is(err, builtin.ErrNotFound):
		s.renderNotice(w, r, http.StatusNotFound, "No such officer", officerNotFound)
	default:
		s.logger.Printf("officers: re-baseline officer %s of %d: %v", id, sc.Owner, err)
		s.renderNotice(w, r, http.StatusInternalServerError, "Could not reset the starting point", "Try again in a moment.")
	}
}

// officerProgressHTML is the section for owner's officer v, or "" when it
// has none: an officer not on the built-in backend, a team's officer (v1),
// or one whose type declares no KPIs.
func (s *Server) officerProgressHTML(ctx context.Context, sc officerScope, v declaredOfficerView) string {
	if s.officerStore == nil || sc.Team || v.Backend != officers.BackendBuiltin {
		return ""
	}
	sb, err := s.officerStore.Scoreboard(ctx, sc.Owner, v.ID, metrics.DefaultWeeks, s.officerNow())
	if err != nil {
		s.logger.Printf("officers: read officer %s of %d's scoreboard: %v", v.ID, sc.Owner, err)
		return progressSection(`<p class="text-sm text-fg2" data-progress-error>Its progress could not be read just now.</p>`)
	}
	return progressHTML(sb, officersPagePath+"/"+url.PathEscape(v.ID)+progressBaselineSuffix)
}

// progressSection wraps body in the section's card.
func progressSection(body string) string {
	return `<section class="` + adminCard + ` ` + ui.OfficerSpanClass + `" id="officer-progress">
<p class="text-xs font-semibold uppercase tracking-wide text-fg2">Progress</p>
` + body + `</section>`
}

// progressHTML draws sb ("" when it has no KPIs); reset is its Reset
// form's action.
func progressHTML(sb metrics.Scoreboard, reset string) string {
	if len(sb.KPIs) == 0 {
		return ""
	}
	var b strings.Builder
	for i, k := range sb.KPIs {
		b.WriteString(`<div class="flex flex-col gap-2" data-progress-kpi="` + strconv.Itoa(i) + `">`)
		b.WriteString(`<h2 class="text-base font-semibold text-fg">` + html.EscapeString(k.Metric.Label) + `</h2>`)
		if k.Baseline != nil {
			b.WriteString(`<p class="text-xs text-fg2" data-progress-baseline>Starting point: ` + progressNumber(k.Baseline.Value) +
				` a post, from the weeks of ` + k.Baseline.WeekA.Format("Jan 2") + ` and ` + k.Baseline.WeekB.Format("Jan 2") + ` (` + progressPosts(k.Baseline.N) + `).</p>`)
		} else {
			b.WriteString(`<p class="text-xs text-fg2" data-progress-baseline-none>No starting point yet: it is set once two full weeks have enough of their posts measured.</p>`)
		}
		b.WriteString(progressChart(k))
		b.WriteString(`<ul class="flex flex-col divide-y divide-line text-sm">`)
		for j := len(k.Buckets) - 1; j >= 0; j-- { // newest first
			w := k.Buckets[j]
			b.WriteString(`<li class="flex flex-wrap justify-between gap-2 py-1" data-progress-week="` + string(w.Status) + `">` +
				`<span class="text-fg2">Week of ` + w.WeekStart.Format("Jan 2") + `</span><span class="text-fg">` + progressWeekWords(w) + `</span>`)
			if w.NotMeasurable > 0 {
				b.WriteString(`<span class="w-full text-xs text-fg2" data-progress-not-measurable>` + progressPosts(w.NotMeasurable) +
					` can't be measured (for example, stories).</span>`)
			}
			b.WriteString(`</li>`)
		}
		b.WriteString(`</ul></div>`)
	}
	b.WriteString(progressResetHTML(sb, reset))
	return progressSection(b.String())
}

// progressWeekWords is what a week says.
func progressWeekWords(w metrics.Bucket) string {
	switch w.Status {
	case metrics.StatusCollecting:
		return "Still being measured"
	case metrics.StatusNoPosts:
		return "No posts"
	case metrics.StatusNotMeasured:
		return "Not measured"
	case metrics.StatusNothingMeasurable:
		return "No posts that can be measured"
	}
	words := ""
	if w.Value != nil {
		words = progressNumber(*w.Value) + ", "
	}
	if w.Status == metrics.StatusTooFew {
		words += "too few posts to tell (" + progressPosts(w.N) + ")"
	} else {
		words += "from " + progressPosts(w.N)
	}
	if w.Missing > 0 {
		words += "; " + strconv.Itoa(w.Missing) + " could not be measured"
	}
	return words
}

func progressPosts(n int) string {
	if n == 1 {
		return "1 post"
	}
	return strconv.Itoa(n) + " posts"
}

func progressNumber(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

// progressChart is k's weeks as a small line chart: a dot per week with a
// value (hollow when too few posts), a line through consecutive measured
// weeks, and the starting point as a dashed line. "" when no week has a
// value.
func progressChart(k metrics.KPI) string {
	top := 0.0
	has := false
	for _, w := range k.Buckets {
		if w.Value != nil {
			has = true
			top = max(top, *w.Value)
		}
	}
	if !has {
		return ""
	}
	if k.Baseline != nil {
		top = max(top, k.Baseline.Value)
	}
	if top <= 0 {
		top = 1
	}
	const width, height, pad = 320.0, 80.0, 6.0
	n := len(k.Buckets)
	x := func(i int) float64 {
		if n == 1 {
			return width / 2
		}
		return pad + float64(i)*(width-2*pad)/float64(n-1)
	}
	y := func(v float64) float64 { return height - pad - v/(top*1.1)*(height-2*pad) }
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 320 80" class="` + ui.ProgressChartClass + `" role="img" aria-label="Weekly values, with the starting point as a dashed line" data-progress-chart>`)
	if k.Baseline != nil {
		yb := f(y(k.Baseline.Value))
		b.WriteString(`<line x1="0" x2="320" y1="` + yb + `" y2="` + yb + `" stroke="currentColor" stroke-opacity="0.5" stroke-dasharray="4 3" data-progress-baseline-line/>`)
	}
	var run []string
	flush := func() {
		if len(run) > 1 {
			b.WriteString(`<polyline fill="none" stroke="currentColor" stroke-width="1.5" points="` + strings.Join(run, " ") + `"/>`)
		}
		run = run[:0]
	}
	for i, w := range k.Buckets {
		if w.Value == nil {
			flush()
			continue
		}
		run = append(run, f(x(i))+","+f(y(*w.Value)))
		fill := "currentColor"
		if w.Status == metrics.StatusTooFew {
			fill = "none"
		}
		b.WriteString(`<circle cx="` + f(x(i)) + `" cy="` + f(y(*w.Value)) + `" r="3" fill="` + fill + `" stroke="currentColor"/>`)
	}
	flush()
	b.WriteString(`</svg>`)
	return b.String()
}

// progressResetHTML is the Reset starting point control: offered only when a
// re-baseline would store something (a KPI with two qualifying weeks after
// its current starting point), behind a plain-words confirmation; otherwise a
// line saying when it will be, once there is a starting point at all.
func progressResetHTML(sb metrics.Scoreboard, action string) string {
	ready, has := false, false
	for _, k := range sb.KPIs {
		ready = ready || k.NextBaseline != nil
		has = has || k.Baseline != nil
	}
	switch {
	case ready:
		return `<details class="text-sm" data-progress-reset><summary class="cursor-pointer text-fg2">Reset starting point</summary>` +
			`<div class="flex flex-col gap-2 pt-2"><p class="text-fg2">This sets a new starting point from the two full weeks after the current one. ` +
			`The current starting point is kept, and nothing about the posts changes.</p>` +
			`<form method="POST" action="` + html.EscapeString(action) + `"><button type="submit" class="` + adminQuiet + `" data-progress-reset-confirm>Yes, reset the starting point</button></form></div></details>`
	case has:
		return `<p class="text-xs text-fg2" data-progress-reset-later>A new starting point can be set once two more full weeks have enough of their posts measured.</p>`
	}
	return ""
}
