package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/officers/metrics"
)

// ---------------------------------------------------------------------------
// THE PROGRESS SCOREBOARD (internal/officers/metrics; docs/officers-builtin.md
// "Progress: the scoreboard").
//
//	GET /api/officers/defs/{officer}/scoreboard?weeks=N   the owner's read
//	POST /api/officers/defs/{officer}/scoreboard/baseline the owner's re-baseline
//	officer_scoreboard{weeks?}                            the officer's own
//	the officer's page, "Progress"                        officer_progress.go
//
// Read-only, all three: one composer (scoreboardAnswer) shapes the API's and
// the tool's answer alike. The KPIs are the officer TYPE's policy.kpis; a
// type that declares none has an empty scoreboard.
// ---------------------------------------------------------------------------

// scoreboardWeek is one bucket as the API and the tool answer it.
type scoreboardWeek struct {
	WeekStart        string   `json:"week_start"`
	Status           string   `json:"status"`
	Value            *float64 `json:"value"`
	N                int      `json:"n"`
	Missing          int      `json:"missing"`
	Posts            int      `json:"posts"`
	NotMeasurable    int      `json:"not_measurable"`
	Coverage         *bool    `json:"coverage"`
	UnobservedVenues []string `json:"unobserved_venues,omitempty"`
}

// scoreboardBaseline is a KPI's frozen baseline as answered.
type scoreboardBaseline struct {
	Value      float64   `json:"value"`
	N          int       `json:"n"`
	Weeks      [2]string `json:"weeks"`
	ComputedAt time.Time `json:"computed_at"`
}

// scoreboardKPI is one KPI as answered.
type scoreboardKPI struct {
	Metric   string              `json:"metric"`
	Label    string              `json:"label"`
	Kind     string              `json:"kind"`
	Baseline *scoreboardBaseline `json:"baseline"`
	// RebaselineReady: a re-baseline would store a new baseline now (two
	// qualifying weeks after the current one exist).
	RebaselineReady bool             `json:"rebaseline_ready"`
	Weeks           []scoreboardWeek `json:"weeks"`
}

// baselineJSON is b as answered (nil stays nil).
func baselineJSON(b *metrics.Baseline) *scoreboardBaseline {
	if b == nil {
		return nil
	}
	day := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
	return &scoreboardBaseline{Value: b.Value, N: b.N, Weeks: [2]string{day(b.WeekA), day(b.WeekB)}, ComputedAt: b.ComputedAt.UTC()}
}

// scoreboardAnswer is THE shape of a scoreboard read, the API's and the
// tool's: per KPI its weekly buckets oldest first and its baseline (null
// until frozen). A value is null unless the week is measured: never a 0 for
// "nothing observed".
func scoreboardAnswer(sb metrics.Scoreboard) map[string]any {
	day := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
	kpis := make([]scoreboardKPI, 0, len(sb.KPIs))
	for _, k := range sb.KPIs {
		out := scoreboardKPI{Metric: k.Metric.Ref(), Label: k.Metric.Label, Kind: string(k.Metric.Kind), Baseline: baselineJSON(k.Baseline),
			RebaselineReady: k.NextBaseline != nil, Weeks: make([]scoreboardWeek, 0, len(k.Buckets))}
		for _, b := range k.Buckets {
			out.Weeks = append(out.Weeks, scoreboardWeek{WeekStart: day(b.WeekStart), Status: string(b.Status), Value: b.Value,
				N: b.N, Missing: b.Missing, Posts: b.Posts, NotMeasurable: b.NotMeasurable, Coverage: b.Coverage, UnobservedVenues: b.UnobservedVenues})
		}
		kpis = append(kpis, out)
	}
	return map[string]any{"officer": sb.Officer, "weeks": sb.Weeks, "kpis": kpis, "min_posts_per_week": metrics.MinBucketN}
}

// scoreboardWeeksArg is a weeks argument: 0 (absent) or 1..metrics.MaxWeeks.
func scoreboardWeeksArg(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > metrics.MaxWeeks {
		return 0, false
	}
	return n, true
}

// handleOfficerScoreboard is GET .../defs/{officer}/scoreboard?weeks=N.
func (s *Server) handleOfficerScoreboard(w http.ResponseWriter, r *http.Request) {
	weeks, ok := scoreboardWeeksArg(r.URL.Query().Get("weeks"))
	if !ok {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "weeks is 1 to " + strconv.Itoa(metrics.MaxWeeks)})
		return
	}
	sb, err := s.officerStore.Scoreboard(r.Context(), adminOwner(r), r.PathValue("officer"), weeks, s.officerNow())
	if errors.Is(err, metrics.ErrKPIs) {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "the officer type's " + err.Error(), "field": metrics.PolicyKPIs})
		return
	}
	if err != nil {
		s.adminStoreErr(w, "officer", err)
		return
	}
	s.writeJSON(w, http.StatusOK, scoreboardAnswer(sb))
}

// handleOfficerRebaseline is POST .../defs/{officer}/scoreboard/baseline:
// the owner's RE-BASELINE. For each KPI with two qualifying weeks after its
// current baseline, a NEW baseline row (the next two) becomes the
// baseline; the old rows stay. 200 {officer, kpis: [{metric, reset,
// baseline}]} — reset false for a KPI with no such pair yet.
func (s *Server) handleOfficerRebaseline(w http.ResponseWriter, r *http.Request) {
	officer := r.PathValue("officer")
	resets, err := s.officerStore.Rebaseline(r.Context(), adminOwner(r), officer, s.officerNow())
	if errors.Is(err, metrics.ErrKPIs) {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "the officer type's " + err.Error(), "field": metrics.PolicyKPIs})
		return
	}
	if err != nil {
		s.adminStoreErr(w, "officer", err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"officer": officer, "kpis": rebaselineAnswer(resets)})
}

// rebaselineKPI is one KPI's re-baseline as answered.
type rebaselineKPI struct {
	Metric   string              `json:"metric"`
	Reset    bool                `json:"reset"`
	Baseline *scoreboardBaseline `json:"baseline"`
}

func rebaselineAnswer(resets []metrics.Reset) []rebaselineKPI {
	out := make([]rebaselineKPI, 0, len(resets))
	for _, r := range resets {
		out = append(out, rebaselineKPI{Metric: r.Metric.Ref(), Reset: r.Reset, Baseline: baselineJSON(r.Baseline)})
	}
	return out
}

// scoreboardToolDef is officer_scoreboard's definition.
func scoreboardToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: officers.ToolScoreboard,
		Description: "Read your PROGRESS SCOREBOARD: for each KPI your officer type declares (its policy's kpis, registry metrics named name@version), " +
			"weekly buckets over your sent posts, oldest first — value (the mean over the posts measured), n (posts measured), missing (posts with no measurement in their window), " +
			"posts (sent that week), not_measurable (sent posts that can never be measured — a story, a status, a post sent before post metrics were on: never in n or missing) and coverage (did the metric source observe that week's venues at all) — and the baseline: the newest stored, frozen from the first two qualifying weeks (closed, covered, at least " + strconv.Itoa(metrics.BaselineMinMeasured) + " posts and " + strconv.Itoa(metrics.BaselineMinMeasuredPercent) + "% of the week's posts measured) or set by your owner's re-baseline. " +
			"A week's status: ok; too_few_posts (fewer than " + strconv.Itoa(metrics.MinBucketN) + " measured: no conclusion); not_measured (coverage failed: the value is null, NEVER read it as 0); " +
			"collecting (its posts' measurement window has not closed); nothing_measurable (only posts that can never be measured); no_posts. A post is measured 7 days after it was sent. " +
			"Read-only. No significance is computed: a difference between weeks is not evidence of an effect.",
		Parameters: objSchema(map[string]any{
			"weeks": intProp("Optional: how many weeks, the current one last (default "+strconv.Itoa(metrics.DefaultWeeks)+").", 1, metrics.MaxWeeks),
		})}
}

// officerScoreboard is officer_scoreboard for officer o.
func (s *Server) officerScoreboard(ctx context.Context, a agents.Agent, o officers.Officer, arguments string) string {
	if !s.officerOutboundGranted(ctx, o) {
		return toolErr("%s is not one of officer %s's tools: its type does not grant %s", officers.ToolScoreboard, o.ID, builtin.CapOutboundDrafts)
	}
	if s.officerStore == nil {
		return toolErr("the scoreboard is not available on this server")
	}
	var in struct {
		Weeks json.RawMessage `json:"weeks"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil {
		return toolErr("arguments are {weeks?}: %v", err)
	}
	raw := strings.Trim(string(in.Weeks), `"`)
	if raw == "null" {
		raw = ""
	}
	weeks, ok := scoreboardWeeksArg(raw)
	if !ok {
		return toolErr("weeks is 1 to %d", metrics.MaxWeeks)
	}
	sb, err := s.officerStore.Scoreboard(s.officerPrincipal(ctx, o.Owner), o.Owner, o.ID, weeks, s.officerNow())
	switch {
	case err == nil:
	case errors.Is(err, metrics.ErrKPIs):
		return toolErr("your officer type's %v", err)
	case errors.Is(err, builtin.ErrNotFound):
		return toolErr("officer %s has no definition in the built-in store", o.ID)
	default:
		s.logger.Printf("officers: %s %s: %v", a.Name, officers.ToolScoreboard, err)
		return toolErr("the scoreboard could not be read")
	}
	out := scoreboardAnswer(sb)
	out["note"] = "Values are computed by muster from your posts' engagement reads. null is not 0: a week with no value was not measured, is still being measured, or had no posts."
	return toolJSON(out)
}
