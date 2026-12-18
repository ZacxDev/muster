package api

import (
	"context"
	"html"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/officers"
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
	return progressHTML(sb)
}

// progressSection wraps body in the section's card.
func progressSection(body string) string {
	return `<section class="` + adminCard + ` ` + ui.OfficerSpanClass + `" id="officer-progress">
<p class="text-xs font-semibold uppercase tracking-wide text-fg2">Progress</p>
` + body + `</section>`
}

// progressHTML draws sb ("" when it has no KPIs).
func progressHTML(sb metrics.Scoreboard) string {
	if len(sb.KPIs) == 0 {
		return ""
	}
	var b strings.Builder
	for i, k := range sb.KPIs {
		b.WriteString(`<div class="flex flex-col gap-2" data-progress-kpi="` + strconv.Itoa(i) + `">`)
		b.WriteString(`<h2 class="text-base font-semibold text-fg">` + html.EscapeString(k.Metric.Label) + `</h2>`)
		if k.Baseline != nil {
			b.WriteString(`<p class="text-xs text-fg2" data-progress-baseline>Starting point: ` + progressNumber(k.Baseline.Value) +
				` a post, from the first two full weeks that were measured (` + progressPosts(k.Baseline.N) + `).</p>`)
		} else {
			b.WriteString(`<p class="text-xs text-fg2" data-progress-baseline-none>No starting point yet: it is set once two full weeks have been measured.</p>`)
		}
		b.WriteString(progressChart(k))
		b.WriteString(`<ul class="flex flex-col divide-y divide-line text-sm">`)
		for j := len(k.Buckets) - 1; j >= 0; j-- { // newest first
			w := k.Buckets[j]
			b.WriteString(`<li class="flex flex-wrap justify-between gap-2 py-1" data-progress-week="` + string(w.Status) + `">` +
				`<span class="text-fg2">Week of ` + w.WeekStart.Format("Jan 2") + `</span><span class="text-fg">` + progressWeekWords(w) + `</span></li>`)
		}
		b.WriteString(`</ul></div>`)
	}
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
	b.WriteString(`<svg viewBox="0 0 320 80" class="h-20 w-full max-w-md text-fg" role="img" aria-label="Weekly values, with the starting point as a dashed line" data-progress-chart>`)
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
