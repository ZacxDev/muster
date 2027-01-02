package metrics

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// THE PROGRESS SCOREBOARD: per KPI an officer type declares (policy.kpis),
// weekly buckets over the officer's sent posts — the mean value, how many
// posts were measured (n), how many are missing, and the coverage check —
// against a BASELINE frozen from the first two QUALIFYING weeks
// (baselineCandidate). Computed on read; read-only, except that the first
// read which finds two such weeks stores the baseline, and the owner's
// explicit re-baseline (Rebaseline) stores a new one from the next two
// (officer_kpi_baselines, insert-only; the NEWEST row is the baseline).
//
// 🔴 NO STARS, NO NARRATION, NO ZEROS FOR NOTHING. A bucket whose coverage
// check fails is not_measured with no value; one still inside its
// measurement window is collecting with no value; one with fewer than
// MinBucketN measured posts is too_few_posts.

// Bounds of a scoreboard read.
const (
	// DefaultWeeks is how many weeks a read shows when it names none.
	DefaultWeeks = 8
	// MaxWeeks bounds a read.
	MaxWeeks = 26
	// MinBucketN: a week with fewer measured posts is "too few posts".
	MinBucketN = 5
	// baselineScanWeeks bounds how far back the baseline is looked for.
	baselineScanWeeks = 104
	// BaselineMinMeasured and BaselineMinMeasuredPercent: a week counts
	// toward a baseline only with at least this many measured posts AND at
	// least this share of its sent posts measured (and closed and covered).
	BaselineMinMeasured        = 5
	BaselineMinMeasuredPercent = 90
)

// BucketStatus is what a week's bucket says.
type BucketStatus string

// The bucket statuses, in the order they are decided.
const (
	// StatusCollecting: the week's measurement window has not closed.
	StatusCollecting BucketStatus = "collecting"
	// StatusNoPosts: nothing was sent that week.
	StatusNoPosts BucketStatus = "no_posts"
	// StatusNothingMeasurable: posts were sent, none of them measurable
	// (Unit.Measurable).
	StatusNothingMeasurable BucketStatus = "nothing_measurable"
	// StatusNotMeasured: the coverage check failed — the source observed
	// nothing on one of the week's venues — so no value.
	StatusNotMeasured BucketStatus = "not_measured"
	// StatusTooFew: fewer than MinBucketN posts measured.
	StatusTooFew BucketStatus = "too_few_posts"
	// StatusOK: a value over at least MinBucketN measured posts.
	StatusOK BucketStatus = "ok"
)

// Bucket is one KPI's week.
type Bucket struct {
	// WeekStart is the week's Monday, 00:00 UTC.
	WeekStart time.Time    `json:"week_start"`
	Status    BucketStatus `json:"status"`
	// Value is the mean over the measured posts; nil unless the week has
	// closed, its coverage passed and at least one post was measured.
	Value *float64 `json:"value"`
	// Posts is how many posts were sent that week; NotMeasurable how many
	// of them can never be measured (Unit.Measurable: excluded from N, from
	// Missing and from the baseline's share); N how many were measured;
	// Missing how many measurable ones have no measurement in their window.
	Posts         int `json:"posts"`
	NotMeasurable int `json:"not_measurable"`
	N             int `json:"n"`
	Missing       int `json:"missing"`
	// Coverage is the coverage check's answer; nil while it is not decided
	// (collecting, no posts).
	Coverage *bool `json:"coverage"`
	// UnobservedVenues are the week's venues the source observed nothing
	// on (when Coverage is false).
	UnobservedVenues []string `json:"unobserved_venues,omitempty"`

	sum float64
}

// Baseline is a KPI's frozen starting point.
type Baseline struct {
	Metric string  `json:"-"`
	Value  float64 `json:"value"`
	N      int     `json:"n"`
	// WeekA and WeekB are the two weeks it was computed from (Mondays).
	WeekA      time.Time `json:"week_a"`
	WeekB      time.Time `json:"week_b"`
	ComputedAt time.Time `json:"computed_at"`
}

// KPI is one declared metric's scoreboard.
type KPI struct {
	Metric Metric
	// Baseline is the KPI's NEWEST stored baseline (nil: none yet).
	Baseline *Baseline
	// NextBaseline is what a re-baseline would store now: the first two
	// qualifying weeks after Baseline's second week (nil: not two yet, or no
	// baseline).
	NextBaseline *Baseline
	Buckets      []Bucket
}

// Scoreboard is one officer's read.
type Scoreboard struct {
	Officer string
	Weeks   int
	KPIs    []KPI
}

// WeekStart is the Monday 00:00 UTC of t's week.
func WeekStart(t time.Time) time.Time {
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	off := (int(d.Weekday()) + 6) % 7 // Monday 0 … Sunday 6
	return d.AddDate(0, 0, -off)
}

const week = 7 * 24 * time.Hour

// settleOf is how long after a unit's MeasureUntil its source may still
// deliver a measurement observed INSIDE the window: for post-metric reads, a
// read claimed just before it is settled missing is the plugin's for
// plugins.PostMetricLease, and its answer may carry an observed_at up to
// plugins.PostMetricObservedMaxAge before it arrives. A week is collecting
// until then, so a post is never scored missing (nor a baseline frozen)
// while a read of it can still land.
func settleOf(m Metric) time.Duration {
	if m.Source == SourcePostMetrics {
		return plugins.PostMetricLease + plugins.PostMetricObservedMaxAge
	}
	return 0
}

// bucketOf is m's bucket of the week starting ws: units are that week's
// posts, byDraft each unit's snapshots, obs every observation read.
func bucketOf(m Metric, ws time.Time, units []Unit, byDraft map[int64][]Snapshot, obs []Snapshot, now time.Time) Bucket {
	b := Bucket{WeekStart: ws, Posts: len(units)}
	we := ws.Add(week)
	var measurable []Unit
	for _, u := range units {
		if u.Measurable {
			measurable = append(measurable, u)
		} else {
			b.NotMeasurable++
		}
	}
	if now.Before(we.Add(m.MeasureUntil + settleOf(m))) {
		b.Status = StatusCollecting
		return b
	}
	if len(units) == 0 {
		b.Status = StatusNoPosts
		return b
	}
	if len(measurable) == 0 {
		b.Status = StatusNothingMeasurable
		return b
	}
	// The coverage check, per venue the week's MEASURABLE posts went to (a
	// venue whose posts are never read is not a source that saw nothing).
	var venues []string
	for _, u := range measurable {
		if !slices.Contains(venues, u.Venue) {
			venues = append(venues, u.Venue)
		}
	}
	slices.Sort(venues)
	from, to := ws.Add(m.MeasureFrom), we.Add(m.MeasureUntil)
	for _, v := range venues {
		if !m.Coverage(v, from, to, obs) {
			b.UnobservedVenues = append(b.UnobservedVenues, v)
		}
	}
	covered := len(b.UnobservedVenues) == 0
	b.Coverage = &covered
	if !covered {
		b.Status = StatusNotMeasured
		return b
	}
	for _, u := range measurable {
		switch o := m.Eval(u, byDraft[u.DraftID], now); o.State {
		case Measured:
			b.N++
			b.sum += o.Value
		case Missing:
			b.Missing++
		}
	}
	if b.N > 0 {
		v := b.sum / float64(b.N)
		b.Value = &v
	}
	if b.N < MinBucketN {
		b.Status = StatusTooFew
	} else {
		b.Status = StatusOK
	}
	return b
}

// buckets is m's buckets for every week from first through last (Mondays),
// oldest first.
func buckets(m Metric, first, last time.Time, units []Unit, byDraft map[int64][]Snapshot, obs []Snapshot, now time.Time) []Bucket {
	var out []Bucket
	for ws := first; !ws.After(last); ws = ws.Add(week) {
		var in []Unit
		for _, u := range units {
			if !u.SentAt.Before(ws) && u.SentAt.Before(ws.Add(week)) {
				in = append(in, u)
			}
		}
		out = append(out, bucketOf(m, ws, in, byDraft, obs, now))
	}
	return out
}

// baselineCandidate is whether b may be a baseline week: closed and covered
// (a status with a measured value: ok or too_few_posts), at least
// BaselineMinMeasured posts measured, and at least
// BaselineMinMeasuredPercent of the week's MEASURABLE posts measured (a post
// that can never be measured is not in the share). (The count
// floor is its own rule, not "status ok": MinBucketN is the scoreboard's
// display rule and may move apart from it.)
func baselineCandidate(b Bucket) bool {
	closedAndCovered := b.Status == StatusOK || b.Status == StatusTooFew
	return closedAndCovered && b.N >= BaselineMinMeasured && 100*b.N >= BaselineMinMeasuredPercent*(b.Posts-b.NotMeasurable)
}

// chooseBaseline is the baseline over the FIRST TWO candidate weeks of bs
// (oldest first) that start at or after from: the mean over both weeks'
// measured posts.
func chooseBaseline(metric string, bs []Bucket, from time.Time) (Baseline, bool) {
	var picked []Bucket
	for _, b := range bs {
		if b.WeekStart.Before(from) || !baselineCandidate(b) {
			continue
		}
		picked = append(picked, b)
		if len(picked) == 2 {
			break
		}
	}
	if len(picked) < 2 {
		return Baseline{}, false
	}
	n := picked[0].N + picked[1].N
	return Baseline{Metric: metric, Value: (picked[0].sum + picked[1].sum) / float64(n), N: n,
		WeekA: picked[0].WeekStart, WeekB: picked[1].WeekStart}, true
}

// Store is what Read reads and the two things it writes.
type Store interface {
	// Units is owner's officer's sent posts, sent in [from, to).
	Units(ctx context.Context, owner int64, officer string, from, to time.Time) ([]Unit, error)
	// Observations is owner's answered snapshots observed in [from, to).
	Observations(ctx context.Context, owner int64, from, to time.Time) ([]Snapshot, error)
	// FirstAnswered is when the officer's earliest post with an answered
	// read was sent (false: none).
	FirstAnswered(ctx context.Context, owner int64, officer string) (time.Time, bool, error)
	// Baseline is the officer's NEWEST stored baseline of metric (false:
	// none yet).
	Baseline(ctx context.Context, owner int64, officer, metric string) (Baseline, bool, error)
	// FreezeBaseline stores b only when NO baseline of its metric is stored
	// yet, and answers the newest stored one.
	FreezeBaseline(ctx context.Context, owner int64, officer string, b Baseline) (Baseline, error)
	// InsertBaseline stores b as a new row (the re-baseline) unless a row
	// of the same two weeks exists, and answers the newest stored one.
	InsertBaseline(ctx context.Context, owner int64, officer string, b Baseline) (Baseline, error)
}

// Read is owner's officer's scoreboard over kpis: the last weeks weeks
// (DefaultWeeks when 0, at most MaxWeeks), the current week last. A KPI
// with no baseline yet has one frozen when its first two qualifying weeks
// exist; a stored one is never recomputed. Each KPI's NextBaseline is what
// Rebaseline would store.
func Read(ctx context.Context, st Store, owner int64, officer string, kpis []Metric, weeks int, now time.Time) (Scoreboard, error) {
	if weeks <= 0 {
		weeks = DefaultWeeks
	}
	weeks = min(weeks, MaxWeeks)
	sb := Scoreboard{Officer: officer, Weeks: weeks, KPIs: []KPI{}}
	if len(kpis) == 0 {
		return sb, nil
	}
	cur := WeekStart(now)
	floor := cur.Add(-baselineScanWeeks * week)
	first := cur.Add(-time.Duration(weeks-1) * week)
	earlier := func(t time.Time) {
		if t.Before(floor) {
			t = floor
		}
		if t.Before(first) {
			first = t
		}
	}
	stored := make([]*Baseline, len(kpis))
	needBaseline := false
	for i, m := range kpis {
		b, ok, err := st.Baseline(ctx, owner, officer, m.Ref())
		if err != nil {
			return Scoreboard{}, fmt.Errorf("read %s's baseline of %s: %w", officer, m.Ref(), err)
		}
		if ok {
			stored[i] = &b
			earlier(b.WeekB.Add(week)) // its NextBaseline's weeks
		} else {
			needBaseline = true
		}
	}
	if needBaseline {
		at, ok, err := st.FirstAnswered(ctx, owner, officer)
		if err != nil {
			return Scoreboard{}, fmt.Errorf("read %s's first measured post: %w", officer, err)
		}
		if ok {
			earlier(WeekStart(at))
		}
	}
	end := cur.Add(week)
	units, err := st.Units(ctx, owner, officer, first, end)
	if err != nil {
		return Scoreboard{}, fmt.Errorf("read %s's sent posts: %w", officer, err)
	}
	var until time.Duration
	for _, m := range kpis {
		until = max(until, m.MeasureUntil)
	}
	obs, err := st.Observations(ctx, owner, first, end.Add(until))
	if err != nil {
		return Scoreboard{}, fmt.Errorf("read %s's post metrics: %w", officer, err)
	}
	byDraft := map[int64][]Snapshot{}
	for _, s := range obs {
		byDraft[s.DraftID] = append(byDraft[s.DraftID], s)
	}
	for i, m := range kpis {
		all := buckets(m, first, cur, units, byDraft, obs, now)
		k := KPI{Metric: m, Baseline: stored[i]}
		if k.Baseline == nil {
			if b, ok := chooseBaseline(m.Ref(), all, first); ok {
				got, err := st.FreezeBaseline(ctx, owner, officer, b)
				if err != nil {
					return Scoreboard{}, fmt.Errorf("store %s's baseline of %s: %w", officer, m.Ref(), err)
				}
				k.Baseline = &got
			}
		}
		if k.Baseline != nil {
			if b, ok := chooseBaseline(m.Ref(), all, k.Baseline.WeekB.Add(week)); ok {
				k.NextBaseline = &b
			}
		}
		k.Buckets = all[len(all)-weeks:]
		sb.KPIs = append(sb.KPIs, k)
	}
	return sb, nil
}

// Reset is one KPI's answer to a re-baseline.
type Reset struct {
	Metric Metric
	// Reset: a new baseline was stored (Baseline is it); false: not two
	// qualifying weeks after the current one yet (Baseline is the current
	// one, nil when there is none).
	Reset    bool
	Baseline *Baseline
}

// Rebaseline is the owner's explicit RE-BASELINE of every KPI: for each with
// a NextBaseline (the first two qualifying weeks after its current
// baseline's second week), a NEW row is stored and becomes the baseline;
// the old rows stay. A KPI with no next pair keeps its baseline (Reset
// false). It never edits a row.
func Rebaseline(ctx context.Context, st Store, owner int64, officer string, kpis []Metric, now time.Time) ([]Reset, error) {
	sb, err := Read(ctx, st, owner, officer, kpis, DefaultWeeks, now)
	if err != nil {
		return nil, err
	}
	out := make([]Reset, 0, len(sb.KPIs))
	for _, k := range sb.KPIs {
		r := Reset{Metric: k.Metric, Baseline: k.Baseline}
		if k.NextBaseline != nil {
			got, err := st.InsertBaseline(ctx, owner, officer, *k.NextBaseline)
			if err != nil {
				return nil, fmt.Errorf("store %s's new baseline of %s: %w", officer, k.Metric.Ref(), err)
			}
			r.Reset, r.Baseline = true, &got
		}
		out = append(out, r)
	}
	return out, nil
}
