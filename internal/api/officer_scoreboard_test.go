package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/metrics"
)

// scoreboardFixture is a scoreboard with one KPI, a frozen baseline and one
// week of each kind the reader must tell apart (pairwise-distinct numbers).
func scoreboardFixture(t *testing.T) metrics.Scoreboard {
	t.Helper()
	m, ok := metrics.Lookup("post.interactions@1")
	if !ok {
		t.Fatal("post.interactions@1 is not in the registry")
	}
	v, tooFew := 30.2, 13.0
	yes, no := true, false
	monday := func(d int) time.Time { return time.Date(2030, 1, d, 0, 0, 0, 0, time.UTC) }
	return metrics.Scoreboard{Officer: "content:pilot", Weeks: 4, KPIs: []metrics.KPI{{
		Metric:       m,
		Baseline:     &metrics.Baseline{Metric: m.Ref(), Value: 27.5, N: 9, WeekA: monday(7), WeekB: monday(14), ComputedAt: time.Date(2030, 1, 30, 6, 1, 2, 0, time.UTC)},
		NextBaseline: &metrics.Baseline{Metric: m.Ref(), Value: 33.25, N: 12, WeekA: monday(21), WeekB: monday(28)},
		Buckets: []metrics.Bucket{
			{WeekStart: monday(7), Status: metrics.StatusOK, Value: &v, Posts: 9, NotMeasurable: 2, N: 6, Missing: 1, Coverage: &yes},
			{WeekStart: monday(14), Status: metrics.StatusNotMeasured, Posts: 3, Coverage: &no, UnobservedVenues: []string{"alpha"}},
			{WeekStart: monday(21), Status: metrics.StatusTooFew, Value: &tooFew, Posts: 2, N: 2, Coverage: &yes},
			{WeekStart: monday(28), Status: metrics.StatusCollecting, Posts: 8},
		},
	}}}
}

// TestTheScoreboardAnswersOneShape pins the API's and the tool's answer
// (scoreboardAnswer) literally: dates as days, a not-measured or collecting
// week's value null (never 0), the baseline's two weeks.
func TestTheScoreboardAnswersOneShape(t *testing.T) {
	b, err := json.Marshal(scoreboardAnswer(scoreboardFixture(t)))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kpis":[{"metric":"post.interactions@1","label":"Interactions per post","kind":"count",` +
		`"baseline":{"value":27.5,"n":9,"weeks":["2030-01-07","2030-01-14"],"computed_at":"2030-01-30T06:01:02Z"},"rebaseline_ready":true,"weeks":[` +
		`{"week_start":"2030-01-07","status":"ok","value":30.2,"n":6,"missing":1,"posts":9,"not_measurable":2,"coverage":true},` +
		`{"week_start":"2030-01-14","status":"not_measured","value":null,"n":0,"missing":0,"posts":3,"not_measurable":0,"coverage":false,"unobserved_venues":["alpha"]},` +
		`{"week_start":"2030-01-21","status":"too_few_posts","value":13,"n":2,"missing":0,"posts":2,"not_measurable":0,"coverage":true},` +
		`{"week_start":"2030-01-28","status":"collecting","value":null,"n":0,"missing":0,"posts":8,"not_measurable":0,"coverage":null}]}],` +
		`"min_posts_per_week":5,"officer":"content:pilot","weeks":4}`
	if string(b) != want {
		t.Errorf("the answer\n%s\nwant\n%s", b, want)
	}
	// No KPIs: an empty list, not null.
	if b, _ := json.Marshal(scoreboardAnswer(metrics.Scoreboard{Officer: "content:pilot", Weeks: 8})); !strings.Contains(string(b), `"kpis":[]`) {
		t.Errorf("no KPIs: %s; want kpis []", b)
	}
}

// TestTheScoreboardToolTakesWeeksOnly pins officer_scoreboard's definition:
// its name, one optional integer weeks bounded by metrics.MaxWeeks, and the
// weeks argument's bounds.
func TestTheScoreboardToolTakesWeeksOnly(t *testing.T) {
	d := scoreboardToolDef()
	if d.Name != "officer_scoreboard" || officers.ToolScoreboard != "officer_scoreboard" {
		t.Fatalf("name %q", d.Name)
	}
	props, _ := d.Parameters["properties"].(map[string]any)
	weeks, _ := props["weeks"].(map[string]any)
	if len(props) != 1 || weeks["type"] != "integer" || weeks["minimum"] != 1 || weeks["maximum"] != 26 {
		t.Fatalf("parameters %v; want only an integer weeks in 1..26", d.Parameters)
	}
	if req, _ := d.Parameters["required"].([]string); len(req) != 0 {
		t.Fatalf("required %v; want none", req)
	}
	for in, want := range map[string]int{"": 0, "3": 3, "26": 26} {
		if got, ok := scoreboardWeeksArg(in); !ok || got != want {
			t.Errorf("weeks %q: %d %v; want %d", in, got, ok, want)
		}
	}
	for _, bad := range []string{"0", "27", "-2", "x", "2.5"} {
		if _, ok := scoreboardWeeksArg(bad); ok {
			t.Errorf("weeks %q accepted", bad)
		}
	}
}

// TestTheProgressSectionSpeaksPlainWords: the officer page's Progress section
// says each week in words — a not-measured week "Not measured", never a 0 —
// draws the starting point, and shows no metric name, version or venue.
func TestTheProgressSectionSpeaksPlainWords(t *testing.T) {
	h := progressHTML(scoreboardFixture(t), "/officers/content:pilot/progress/baseline")
	for _, want := range []string{`id="officer-progress"`, "Interactions per post", "Starting point: 27.5 a post, from the weeks of Jan 7 and Jan 14 (9 posts)",
		`data-progress-week="not_measured"`, "Not measured", "Still being measured", "30.2, from 6 posts; 1 could not be measured",
		"13.0, too few posts to tell (2 posts)", "Week of Jan 14",
		"2 posts can't be measured (for example, stories).", "data-progress-baseline-line", "data-progress-chart"} {
		if !strings.Contains(h, want) {
			t.Errorf("the section lacks %q:\n%s", want, h)
		}
	}
	for _, never := range []string{"post.interactions", "@1", "alpha", "http", ">0.0<", "0.0,"} {
		if strings.Contains(h, never) {
			t.Errorf("the section shows %q:\n%s", never, h)
		}
	}
	nm := h[strings.Index(h, `data-progress-week="not_measured"`):]
	nm = nm[:strings.Index(nm, "</li>")]
	if !strings.HasSuffix(nm, `<span class="text-fg">Not measured</span>`) {
		t.Errorf("the not-measured week reads %q; want exactly Not measured", nm)
	}
	if got := progressHTML(metrics.Scoreboard{Officer: "content:pilot", Weeks: 8}, "/officers/content:pilot/progress/baseline"); got != "" {
		t.Errorf("no KPIs drew %q; want nothing", got)
	}
}

// TestTheResetIsOfferedOnlyWhenItWouldStoreSomething: the Progress
// section's Reset starting point sits behind a plain-words confirmation and
// posts to the page's re-baseline; it is offered only when a KPI has a next
// pair of qualifying weeks — otherwise a line says when it will be (and,
// with no starting point at all, nothing).
func TestTheResetIsOfferedOnlyWhenItWouldStoreSomething(t *testing.T) {
	const action = "/officers/content:pilot/progress/baseline"
	sb := scoreboardFixture(t)
	h := progressHTML(sb, action)
	for _, want := range []string{"<details", "Reset starting point", "The current starting point is kept",
		`<form method="POST" action="` + action + `">`, "Yes, reset the starting point"} {
		if !strings.Contains(h, want) {
			t.Errorf("ready: the section lacks %q", want)
		}
	}
	if strings.Contains(h, "data-progress-reset-later") {
		t.Error("ready: the section also says a reset is not possible yet")
	}
	sb.KPIs[0].NextBaseline = nil
	h = progressHTML(sb, action)
	if strings.Contains(h, "data-progress-reset") && !strings.Contains(h, "data-progress-reset-later") || strings.Contains(h, "<form") {
		t.Errorf("not ready: a reset is offered:\n%s", h)
	}
	if !strings.Contains(h, "once two more full weeks have enough of their posts measured") {
		t.Errorf("not ready: the section does not say when:\n%s", h)
	}
	sb.KPIs[0].Baseline = nil
	if h = progressHTML(sb, action); strings.Contains(h, "data-progress-reset") {
		t.Errorf("no starting point: a reset line is drawn:\n%s", h)
	}
}

// TestOnlyAWeekWithUnmeasurableSendsSaysSo: the "can't be measured" line is
// drawn on the week that has such sends and on no other.
func TestOnlyAWeekWithUnmeasurableSendsSaysSo(t *testing.T) {
	h := progressHTML(scoreboardFixture(t), "/officers/content:pilot/progress/baseline")
	if n := strings.Count(h, "data-progress-not-measurable"); n != 1 {
		t.Fatalf("%d can't-be-measured lines; want 1 (only the week with 2 such sends)", n)
	}
}
