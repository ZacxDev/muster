package metrics

import "time"

// 🔴 FROZEN: THE SNAPSHOT METRICS' VERSION-1 EVALUATION. Every metric built
// by snapshotCounterV1 evaluates with the code in THIS FILE, and
// TestEveryMetricVersionIsPinned pins the file's sha256. Changing what a
// snapshot metric means is a new file (snapshot_v2.go) and new registry
// entries (name@2), never an edit here.

// The v1 snapshot measurement point and its tolerances.
const (
	// snapshotWindowV1: a post is measured at 7 days after it was sent.
	snapshotWindowV1 = 7 * 24 * time.Hour
	// snapshotEarlyV1: the measurement may be observed up to 24 h before
	// sent + 7 d.
	snapshotEarlyV1 = 24 * time.Hour
	// snapshotLateV1: ... or, when nothing was observed at or before
	// sent + 7 d, up to 24 h after it. muster files the "7d" read due AT
	// sent + 7 d and its plugin can claim it only once due
	// (internal/plugins post_metrics.go), so that read's observed_at is
	// always just after sent + 7 d; an at-or-before rule alone would leave
	// every post missing. 24 h is also when muster settles an unanswered
	// read missing (plugins.PostMetricMissingAfter).
	snapshotLateV1 = 24 * time.Hour
)

// snapshotUnitsSQLV1 is the officer's SENT POSTS ($1 owner, $2 officer, sent
// in [$3, $4)), each with whether it is MEASURABLE: muster scheduled its 7d
// read (a plugin_post_metrics row of offset 7d — filed only for a post its
// plugin reported with a post id while holding post_metrics). Only a
// measurable post is a unit; the rest (a story, a status, a post sent before
// post metrics were on) are counted apart, never missing and never 0. A
// measurable post with no answered read in its window is missing.
const snapshotUnitsSQLV1 = `SELECT d.id, d.venue, d.finished_at,
       EXISTS (SELECT 1 FROM plugin_post_metrics m WHERE m.draft_id = d.id AND m.offset_label = '7d')
  FROM plugin_reply_drafts d
 WHERE d.owner_id = $1 AND d.officer = $2 AND d.target_kind = 'post' AND d.status = 'sent'
   AND d.venue IS NOT NULL AND d.finished_at IS NOT NULL AND d.finished_at >= $3 AND d.finished_at < $4
 ORDER BY d.finished_at, d.id`

// snapshotObservationsSQLV1 is every ANSWERED read of the owner's ($1)
// observed in [$2, $3) — the units' own snapshots and the coverage check's
// observations alike. Only an answered read carries counters (0248).
const snapshotObservationsSQLV1 = `SELECT m.draft_id, m.venue, m.observed_at, m.counters FROM plugin_post_metrics m
 WHERE m.owner_id = $1 AND m.state = 'answered' AND m.observed_at >= $2 AND m.observed_at < $3
 ORDER BY m.observed_at, m.id`

// snapshotCounterV1 is the version-1 snapshot metric reading counter.
func snapshotCounterV1(name, version, label, counter string) Metric {
	return Metric{
		Name: name, Version: version, Label: label,
		Kind: Count, Unit: UnitPost, Source: SourcePostMetrics,
		Window:       snapshotWindowV1,
		MeasureFrom:  snapshotWindowV1 - snapshotEarlyV1,
		MeasureUntil: snapshotWindowV1 + snapshotLateV1,
		Definition: "counter=" + counter + "\n" +
			"rule=the cumulative counter of the latest answered snapshot with observed_at in [sent+window-early, sent+window]; " +
			"else of the earliest in (sent+window, sent+window+late]; a snapshot not reporting the counter (null) is skipped; " +
			"none: missing, never 0; before sent+window+late: pending\n" +
			"early=" + snapshotEarlyV1.String() + "\nlate=" + snapshotLateV1.String() + "\n" +
			"coverage=an answered snapshot reporting the counter on the venue, observed in the bucket's measurement window\n" +
			"units_sql=" + snapshotUnitsSQLV1 + "\n" +
			"observations_sql=" + snapshotObservationsSQLV1,
		Eval: func(u Unit, snaps []Snapshot, now time.Time) Outcome { return evalSnapshotV1(counter, u, snaps, now) },
		Coverage: func(venue string, from, to time.Time, obs []Snapshot) bool {
			return coveredV1(counter, venue, from, to, obs)
		},
	}
}

// evalSnapshotV1 is one unit's value of counter (see snapshotCounterV1's
// rule).
func evalSnapshotV1(counter string, u Unit, snaps []Snapshot, now time.Time) Outcome {
	target := u.SentAt.Add(snapshotWindowV1)
	if now.Before(target.Add(snapshotLateV1)) {
		return Outcome{State: Pending}
	}
	var before, after *Snapshot
	for i := range snaps {
		s := &snaps[i]
		if s.DraftID != u.DraftID {
			continue
		}
		v, ok := s.Counters[counter]
		if !ok || v == nil {
			continue
		}
		switch {
		case !s.ObservedAt.Before(target.Add(-snapshotEarlyV1)) && !s.ObservedAt.After(target):
			if before == nil || s.ObservedAt.After(before.ObservedAt) {
				before = s
			}
		case s.ObservedAt.After(target) && !s.ObservedAt.After(target.Add(snapshotLateV1)):
			if after == nil || s.ObservedAt.Before(after.ObservedAt) {
				after = s
			}
		}
	}
	pick := before
	if pick == nil {
		pick = after
	}
	if pick == nil {
		return Outcome{State: Missing}
	}
	return Outcome{State: Measured, Value: float64(*pick.Counters[counter])}
}

// coveredV1 is whether any answered snapshot on venue reporting counter was
// observed in [from, to).
func coveredV1(counter, venue string, from, to time.Time, obs []Snapshot) bool {
	for _, s := range obs {
		if s.Venue != venue || s.ObservedAt.Before(from) || !s.ObservedAt.Before(to) {
			continue
		}
		if v, ok := s.Counters[counter]; ok && v != nil {
			return true
		}
	}
	return false
}
