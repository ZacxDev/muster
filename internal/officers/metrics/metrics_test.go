package metrics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// TestEveryMetricVersionIsPinned: every (name, version) in the registry is
// pinned to the sha256 of its whole definition, and the frozen v1 snapshot
// evaluation file to its own sha256. 🔴 A FAILURE HERE IS AN EDIT IN PLACE: a
// change of meaning is a NEW VERSION appended to the registry (and, for a new
// rule, a new snapshot_vN.go), never an edit of a pinned one — do not update
// a pin to make this pass. A NEW metric adds its own pin.
func TestEveryMetricVersionIsPinned(t *testing.T) {
	pins := map[string]string{
		"post.interactions@1": "9663f7de327181e1dd99dd290c978b046b52e929a1df5df6c31c9f3835ec2f18",
		"post.reach@1":        "e7a1552872dc3d76ad981ee567cdfdd65b490ad9ef49a28e47f607ca8f05d7dc",
	}
	const snapshotV1File = "472201d5baaacfb4e82369792708294110b5cf1aa4d6d6913f5e26d027182d12"

	var refs []string
	for _, m := range All() {
		refs = append(refs, m.Ref())
		want, ok := pins[m.Ref()]
		if !ok {
			t.Errorf("%s has no pin: add its checksum %s to this test", m.Ref(), m.Checksum())
			continue
		}
		if got := m.Checksum(); got != want {
			t.Errorf("%s's definition changed in place (checksum %s, pinned %s): append a new version instead", m.Ref(), got, want)
		}
	}
	for ref := range pins {
		if !slices.Contains(refs, ref) {
			t.Errorf("%s is pinned but no longer in the registry: the registry is append-only", ref)
		}
	}
	b, err := os.ReadFile("snapshot_v1.go")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if got := hex.EncodeToString(sum[:]); got != snapshotV1File {
		t.Errorf("snapshot_v1.go changed (sha256 %s, pinned %s): its evaluation is frozen; write snapshot_v2.go and new versions instead", got, snapshotV1File)
	}
}

// fixture times: a post sent on a Tuesday; its measurement point T is a week
// later.
var (
	sentAt = time.Date(2030, 1, 8, 9, 13, 0, 0, time.UTC)
	pointT = sentAt.Add(7 * 24 * time.Hour)
	later  = time.Date(2030, 1, 25, 0, 0, 0, 0, time.UTC)
)

func iv(n int64) *int64 { return &n }

// snap is draft's snapshot at at reporting interactions v (nil: not reported)
// and reach v*10+3, so reading the wrong counter shows.
func snap(draft int64, venue string, at time.Time, v *int64) Snapshot {
	c := map[string]*int64{"interactions": v, "likes": nil}
	if v != nil {
		c["reach"] = iv(*v*10 + 3)
	}
	return Snapshot{DraftID: draft, Venue: venue, ObservedAt: at, Counters: c}
}

func mustLookup(t *testing.T, ref string) Metric {
	t.Helper()
	m, ok := Lookup(ref)
	if !ok {
		t.Fatalf("%s is not in the registry", ref)
	}
	return m
}

// TestASnapshotMetricTakesTheMeasurementInsideItsToleranceOnly: a post's
// value is the snapshot at sent+7d, the latest no earlier than 24 h before
// it, else the earliest no later than 24 h after it; a post with none is
// MISSING (never 0), and one whose window has not closed is PENDING.
func TestASnapshotMetricTakesTheMeasurementInsideItsToleranceOnly(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	u := Unit{DraftID: 401, Venue: "alpha", SentAt: sentAt}
	h := time.Hour
	cases := []struct {
		name  string
		snaps []Snapshot
		now   time.Time
		state State
		value float64
	}{
		{"at the point", []Snapshot{snap(401, "alpha", pointT, iv(31))}, later, Measured, 31},
		{"inside the early tolerance", []Snapshot{snap(401, "alpha", pointT.Add(-23*h), iv(47))}, later, Measured, 47},
		{"on the early edge", []Snapshot{snap(401, "alpha", pointT.Add(-24*h), iv(19))}, later, Measured, 19},
		{"outside the early tolerance", []Snapshot{snap(401, "alpha", pointT.Add(-25*h), iv(59))}, later, Missing, 0},
		{"the 72h read alone is too early", []Snapshot{snap(401, "alpha", sentAt.Add(72*h), iv(89))}, later, Missing, 0},
		{"inside the late tolerance", []Snapshot{snap(401, "alpha", pointT.Add(2*h), iv(13))}, later, Measured, 13},
		{"on the late edge", []Snapshot{snap(401, "alpha", pointT.Add(24*h), iv(23))}, later, Measured, 23},
		{"outside the late tolerance", []Snapshot{snap(401, "alpha", pointT.Add(25*h), iv(71))}, later, Missing, 0},
		{"at-or-before wins over after", []Snapshot{snap(401, "alpha", pointT.Add(h), iv(97)), snap(401, "alpha", pointT.Add(-3*h), iv(83))}, later, Measured, 83},
		{"the latest at-or-before", []Snapshot{snap(401, "alpha", pointT.Add(-2*h), iv(37)), snap(401, "alpha", pointT.Add(-20*h), iv(61))}, later, Measured, 37},
		{"the earliest after", []Snapshot{snap(401, "alpha", pointT.Add(20*h), iv(43)), snap(401, "alpha", pointT.Add(3*h), iv(29))}, later, Measured, 29},
		{"a null counter is skipped", []Snapshot{snap(401, "alpha", pointT.Add(-h), nil), snap(401, "alpha", pointT.Add(4*h), iv(53))}, later, Measured, 53},
		{"only a null counter: missing", []Snapshot{snap(401, "alpha", pointT, nil)}, later, Missing, 0},
		{"another post's snapshot is not this one's", []Snapshot{snap(402, "alpha", pointT, iv(67))}, later, Missing, 0},
		{"before the window closes: pending", []Snapshot{snap(401, "alpha", pointT, iv(31))}, pointT.Add(23 * h), Pending, 0},
	}
	for _, c := range cases {
		got := m.Eval(u, c.snaps, c.now)
		if got.State != c.state || got.Value != c.value {
			t.Errorf("%s: %+v; want %s %v", c.name, got, c.state, c.value)
		}
	}
	// The reach metric reads reach, not interactions.
	r := mustLookup(t, "post.reach@1")
	if got := r.Eval(u, []Snapshot{snap(401, "alpha", pointT, iv(31))}, later); got.State != Measured || got.Value != 313 {
		t.Errorf("reach at the point: %+v; want measured 313", got)
	}
}

// weekUnits is n posts on venue sent in the week of 2030-01-07, ids from
// first.
func weekUnits(first int64, venue string, n int) []Unit {
	var out []Unit
	for i := 0; i < n; i++ {
		out = append(out, Unit{DraftID: first + int64(i), Venue: venue, SentAt: sentAt.Add(time.Duration(i) * time.Hour), Measurable: true})
	}
	return out
}

// unmeasurable is n sends on venue, ids from first, in the week `weeks`
// after 2030-01-07, that muster never scheduled a read for.
func unmeasurable(weeks int, first int64, venue string, n int) []Unit {
	out := shifted(weekUnits(first, venue, n), time.Duration(weeks)*7*24*time.Hour)
	for i := range out {
		out[i].Measurable = false
	}
	return out
}

// atPoint is one snapshot per unit at its own measurement point, values in
// order.
func atPoint(units []Unit, values ...int64) []Snapshot {
	var out []Snapshot
	for i, v := range values {
		u := units[i]
		out = append(out, snap(u.DraftID, u.Venue, u.SentAt.Add(7*24*time.Hour), iv(v)))
	}
	return out
}

func bucketFor(m Metric, units []Unit, obs []Snapshot) Bucket {
	by := map[int64][]Snapshot{}
	for _, s := range obs {
		by[s.DraftID] = append(by[s.DraftID], s)
	}
	ws := WeekStart(sentAt)
	return buckets(m, ws, ws, units, by, obs, later)[0]
}

// TestAWeekTheSourceNeverObservedIsNotMeasured: when the source observed
// nothing on a venue the week posted on, the week is not_measured with NO
// value (never 0) and names the venue — with snapshots on another venue, and
// with the venue's snapshots all lacking the counter. Positive control: the
// same posts measured on their own venue give a value.
func TestAWeekTheSourceNeverObservedIsNotMeasured(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	units := weekUnits(501, "alpha", 6)
	elsewhere := []Snapshot{snap(901, "beta", pointT, iv(11)), snap(902, "beta", pointT, iv(17))}
	var unreported []Snapshot
	for _, u := range units {
		unreported = append(unreported, snap(u.DraftID, "alpha", u.SentAt.Add(7*24*time.Hour), nil))
	}
	for name, obs := range map[string][]Snapshot{"another venue only": elsewhere, "the counter never reported": unreported, "nothing at all": nil} {
		b := bucketFor(m, units, obs)
		if b.Status != StatusNotMeasured || b.Value != nil || b.Coverage == nil || *b.Coverage || !slices.Equal(b.UnobservedVenues, []string{"alpha"}) || b.Posts != 6 {
			t.Errorf("%s: %+v; want not_measured, no value, coverage false, alpha unobserved, 6 posts", name, b)
		}
	}
	b := bucketFor(m, units, atPoint(units, 11, 17, 29, 41, 53, 67))
	if b.Status != StatusOK || b.Value == nil || math.Abs(*b.Value-218.0/6) > 1e-9 || b.Coverage == nil || !*b.Coverage || b.N != 6 {
		t.Errorf("CONTROL: measured on its own venue: %+v; want ok, mean 36.33, coverage true, n 6", b)
	}
}

// TestAWeekWithFewerThanFiveMeasuredPostsIsTooFew: n counts MEASURED posts
// (a missing one is counted apart), and a week under MinBucketN is
// too_few_posts; one at it is ok.
func TestAWeekWithFewerThanFiveMeasuredPostsIsTooFew(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	units := weekUnits(601, "alpha", 5)
	// four measured, the fifth missing.
	b := bucketFor(m, units, atPoint(units, 11, 17, 29, 41))
	if b.Status != StatusTooFew || b.N != 4 || b.Missing != 1 || b.Posts != 5 || b.Value == nil || *b.Value != 24.5 {
		t.Errorf("four measured of five: %+v; want too_few_posts, n 4, missing 1, mean 24.5", b)
	}
	b = bucketFor(m, units, atPoint(units, 11, 17, 29, 41, 53))
	if b.Status != StatusOK || b.N != 5 || b.Missing != 0 || b.Value == nil || math.Abs(*b.Value-30.2) > 1e-9 {
		t.Errorf("five measured: %+v; want ok, n 5, mean 30.2", b)
	}
}

// memStore is Store in memory: every baseline row per metric, oldest first;
// Baseline answers the newest.
type memStore struct {
	units     []Unit
	obs       []Snapshot
	first     time.Time
	baselines map[string][]Baseline
	inserts   int
	// freezes counts every FreezeBaseline call, stored or not.
	freezes int
}

func newMemStore() *memStore { return &memStore{first: sentAt, baselines: map[string][]Baseline{}} }

func (s *memStore) Units(_ context.Context, _ int64, _ string, from, to time.Time) ([]Unit, error) {
	var out []Unit
	for _, u := range s.units {
		if !u.SentAt.Before(from) && u.SentAt.Before(to) {
			out = append(out, u)
		}
	}
	return out, nil
}

func (s *memStore) Observations(_ context.Context, _ int64, from, to time.Time) ([]Snapshot, error) {
	var out []Snapshot
	for _, o := range s.obs {
		if !o.ObservedAt.Before(from) && o.ObservedAt.Before(to) {
			out = append(out, o)
		}
	}
	return out, nil
}

func (s *memStore) FirstAnswered(context.Context, int64, string) (time.Time, bool, error) {
	return s.first, !s.first.IsZero(), nil
}

func (s *memStore) Baseline(_ context.Context, _ int64, _, metric string) (Baseline, bool, error) {
	rows := s.baselines[metric]
	if len(rows) == 0 {
		return Baseline{}, false, nil
	}
	return rows[len(rows)-1], true, nil
}

func (s *memStore) FreezeBaseline(ctx context.Context, owner int64, officer string, b Baseline) (Baseline, error) {
	s.freezes++
	if got, ok, _ := s.Baseline(ctx, owner, officer, b.Metric); ok {
		return got, nil
	}
	return s.InsertBaseline(ctx, owner, officer, b)
}

func (s *memStore) InsertBaseline(_ context.Context, _ int64, _ string, b Baseline) (Baseline, error) {
	s.inserts++
	b.ComputedAt = time.Date(2030, 2, 20, 6, s.inserts, 0, 0, time.UTC)
	s.baselines[b.Metric] = append(s.baselines[b.Metric], b)
	return b, nil
}

// addWeek adds a week of posts to st: n posts on venue sent in the week
// `weeks` after 2030-01-07 (ids from first), the first len(values) of them
// measured at their own measurement point with values. It answers the
// units.
func (st *memStore) addWeek(weeks int, first int64, venue string, n int, values ...int64) []Unit {
	units := shifted(weekUnits(first, venue, n), time.Duration(weeks)*7*24*time.Hour)
	st.units = append(st.units, units...)
	st.obs = append(st.obs, atPoint(units, values...)...)
	return units
}

// seq is n distinct values from start, step apart.
func seq(start, step int64, n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = start + int64(i)*step
	}
	return out
}

func shifted(units []Unit, d time.Duration) []Unit {
	out := slices.Clone(units)
	for i := range out {
		out[i].SentAt = out[i].SentAt.Add(d)
	}
	return out
}

func monday(month time.Month, day int) time.Time {
	return time.Date(2030, month, day, 0, 0, 0, 0, time.UTC)
}

// readAt is Read of the fixture officer over m, 3 weeks, at now.
func readAt(t *testing.T, st Store, m Metric, now time.Time) KPI {
	t.Helper()
	sb, err := Read(context.Background(), st, 1, "content:pilot", []Metric{m}, 3, now)
	if err != nil {
		t.Fatal(err)
	}
	return sb.KPIs[0]
}

var afterAll = time.Date(2030, 2, 20, 6, 0, 0, 0, time.UTC)

// TestOnlyAWeekWithFiveMeasuredAndNinetyPercentCountsTowardTheBaseline: a
// week counts toward the baseline only with at least 5 posts measured AND at
// least 90% of its sent posts measured. Fixtures on both sides of each floor,
// none on it: 4 measured of 4 (100%, too few) and 17 of 20 (85%) do not
// count; 6 of 6 (plus 2 sends that can never be measured, outside the
// share) and 19 of 20 (95%) do — so the baseline is those two, the
// pooled mean (11+17+29+41+53+67 + 101+103+…+137) / 25 = 2479/25 = 99.16.
func TestOnlyAWeekWithFiveMeasuredAndNinetyPercentCountsTowardTheBaseline(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	st := newMemStore()
	st.addWeek(0, 1001, "alpha", 4, 211, 223, 227, 229)     // 4 of 4: too few
	st.addWeek(1, 1101, "alpha", 20, seq(301, 2, 17)...)    // 17 of 20: 85%
	st.addWeek(2, 1201, "alpha", 6, 11, 17, 29, 41, 53, 67) // 6 of 6
	// …and 2 stories never readable: counted in the share they would make it
	// 6 of 8 (75%) and the week would not count.
	st.units = append(st.units, unmeasurable(2, 1251, "story", 2)...)
	st.addWeek(3, 1301, "alpha", 20, seq(101, 2, 19)...) // 19 of 20: 95%
	b := readAt(t, st, m, afterAll).Baseline
	if b == nil || !b.WeekA.Equal(monday(1, 21)) || !b.WeekB.Equal(monday(1, 28)) || b.N != 25 || math.Abs(b.Value-99.16) > 1e-9 {
		t.Fatalf("baseline %+v; want 99.16 over 25 posts from the weeks of Jan 21 and Jan 28", b)
	}
}

// TestTheBaselineFreezesOnceAndALaterReadNeverRecomputesIt: the first read
// that finds two qualifying weeks stores their baseline; a later read, after
// the data under it changed (an earlier week now qualifying, a value
// changed), answers the SAME baseline and offers none. With only one
// qualifying week, none is stored.
func TestTheBaselineFreezesOnceAndALaterReadNeverRecomputesIt(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	early := newMemStore()
	early.addWeek(0, 2001, "alpha", 6, seq(11, 6, 6)...)
	if k := readAt(t, early, m, afterAll); k.Baseline != nil || early.inserts != 0 {
		t.Fatalf("one qualifying week: baseline %+v, %d inserts; want none", k.Baseline, early.inserts)
	}

	st := newMemStore()
	st.addWeek(0, 2101, "beta", 6)                    // never observed: not measured
	st.addWeek(1, 2201, "alpha", 6, seq(11, 6, 6)...) // 11..41, sum 156
	st.addWeek(2, 2301, "alpha", 7, seq(53, 4, 7)...) // 53..77, sum 455
	b := readAt(t, st, m, afterAll).Baseline
	if b == nil || b.N != 13 || math.Abs(b.Value-47.0) > 1e-9 || !b.WeekA.Equal(monday(1, 14)) || !b.WeekB.Equal(monday(1, 21)) || st.inserts != 1 {
		t.Fatalf("first read: baseline %+v, %d inserts; want 47 over 13 posts from the weeks of Jan 14 and Jan 21, stored once", b, st.inserts)
	}
	// The data under it changes: the unmeasured week becomes measured.
	st.obs = append(st.obs, atPoint(st.units[:6], seq(401, 10, 6)...)...)
	got := readAt(t, st, m, afterAll.Add(48*time.Hour)).Baseline
	if got == nil || *got != *b || st.inserts != 1 {
		t.Fatalf("a later read: baseline %+v, %d inserts; want the frozen %+v, still one insert", got, st.inserts, *b)
	}
	if st.freezes != 1 {
		t.Fatalf("a later read offered a baseline again (%d freezes in all); want the stored one read, never recomputed", st.freezes)
	}
}

// TestARebaselineStoresANewRowFromTheNextTwoQualifyingWeeks: after the first
// baseline (weeks A and B), the next two QUALIFYING weeks after B — C and E,
// not D (4 measured) — are offered as NextBaseline; Rebaseline stores them as
// a NEW row, keeps the old one, and reads then answer the newest. A second
// re-baseline with no further pair stores nothing.
func TestARebaselineStoresANewRowFromTheNextTwoQualifyingWeeks(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	st := newMemStore()
	st.addWeek(0, 3001, "alpha", 6, seq(11, 2, 6)...)   // A: 11..21
	st.addWeek(1, 3101, "alpha", 6, seq(23, 2, 6)...)   // B: 23..33
	st.addWeek(2, 3201, "alpha", 6, seq(61, 4, 6)...)   // C: 61..81, sum 426
	st.addWeek(3, 3301, "alpha", 6, 701, 709, 719, 727) // D: 4 of 6 measured
	st.addWeek(4, 3401, "alpha", 7, seq(83, 4, 7)...)   // E: 83..107, sum 665
	k := readAt(t, st, m, afterAll)
	if k.Baseline == nil || !k.Baseline.WeekA.Equal(monday(1, 7)) || !k.Baseline.WeekB.Equal(monday(1, 14)) {
		t.Fatalf("first baseline %+v; want the weeks of Jan 7 and Jan 14", k.Baseline)
	}
	first := *k.Baseline
	if n := k.NextBaseline; n == nil || !n.WeekA.Equal(monday(1, 21)) || !n.WeekB.Equal(monday(2, 4)) {
		t.Fatalf("next baseline %+v; want the weeks of Jan 21 and Feb 4 (Jan 28 does not qualify)", n)
	}
	resets, err := Rebaseline(context.Background(), st, 1, "content:pilot", []Metric{m}, afterAll)
	if err != nil {
		t.Fatal(err)
	}
	r := resets[0]
	if !r.Reset || r.Baseline == nil || r.Baseline.N != 13 || math.Abs(r.Baseline.Value-1091.0/13) > 1e-9 ||
		!r.Baseline.WeekA.Equal(monday(1, 21)) || !r.Baseline.WeekB.Equal(monday(2, 4)) {
		t.Fatalf("re-baseline %+v; want reset to 1091/13 over 13 posts from Jan 21 and Feb 4", r)
	}
	if rows := st.baselines[m.Ref()]; len(rows) != 2 || rows[0] != first {
		t.Fatalf("baseline rows %+v; want the first kept and the new one after it", rows)
	}
	k = readAt(t, st, m, afterAll)
	if k.Baseline == nil || *k.Baseline != *r.Baseline || k.NextBaseline != nil {
		t.Fatalf("a read after the re-baseline: baseline %+v next %+v; want the new row, nothing next", k.Baseline, k.NextBaseline)
	}
	again, err := Rebaseline(context.Background(), st, 1, "content:pilot", []Metric{m}, afterAll)
	if err != nil {
		t.Fatal(err)
	}
	if again[0].Reset || st.inserts != 2 || again[0].Baseline == nil || *again[0].Baseline != *r.Baseline {
		t.Fatalf("a second re-baseline: %+v, %d inserts; want no reset and the current baseline", again[0], st.inserts)
	}
}

// TestNothingMeasuredReadsNotMeasuredNeverZero: posts sent and no snapshot
// anywhere — every closed week with posts is not_measured with no value.
func TestNothingMeasuredReadsNotMeasuredNeverZero(t *testing.T) {
	m := mustLookup(t, "post.reach@1")
	st := &memStore{baselines: map[string][]Baseline{}, units: append(weekUnits(801, "alpha", 6), shifted(weekUnits(811, "alpha", 7), 7*24*time.Hour)...)}
	sb, err := Read(context.Background(), st, 1, "content:pilot", []Metric{m}, 5, time.Date(2030, 2, 6, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range sb.KPIs[0].Buckets {
		got = append(got, b.WeekStart.Format("01-02")+":"+string(b.Status))
		if b.Value != nil {
			t.Errorf("week %s carries value %v with nothing measured", b.WeekStart.Format("01-02"), *b.Value)
		}
	}
	want := []string{"01-07:not_measured", "01-14:not_measured", "01-21:no_posts", "01-28:collecting", "02-04:collecting"}
	if !slices.Equal(got, want) {
		t.Errorf("weeks %v; want %v", got, want)
	}
	if sb.KPIs[0].Baseline != nil || st.inserts != 0 {
		t.Errorf("a baseline from nothing measured: %+v", sb.KPIs[0].Baseline)
	}
}

// TestPolicyKPIsAreRegistryNamesOnly: an officer type's kpis are 1..4
// distinct registry names (name@version); an unknown name, a bare name, too
// many and a repeat are refused with ErrKPIs; none is no scoreboard.
func TestPolicyKPIsAreRegistryNamesOnly(t *testing.T) {
	for _, ok := range []string{`{}`, `{"kpis":null}`, `{"starter_prompts":["a","b","c"]}`, `{"kpis":["post.reach@1"]}`, `{"kpis":["post.interactions@1","post.reach@1"]}`} {
		if err := CheckKPIs(json.RawMessage(ok)); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{`{"kpis":["post.likes@1"]}`, `{"kpis":["post.reach"]}`, `{"kpis":["post.reach@2"]}`, `{"kpis":[]}`, `{"kpis":"post.reach@1"}`,
		`{"kpis":["post.reach@1","post.reach@1"]}`,
		`{"kpis":["post.reach@1","post.interactions@1","post.reach@1","post.interactions@1","post.reach@1"]}`} {
		if err := CheckKPIs(json.RawMessage(bad)); !errors.Is(err, ErrKPIs) {
			t.Errorf("%s: %v; want refused (ErrKPIs)", bad, err)
		}
	}
	// The cap refuses by its own rule (a five-name list also repeats a name
	// today: the registry has fewer than five, so the repeat must not be
	// what refuses it).
	five := `{"kpis":["post.reach@1","post.interactions@1","post.reach@1","post.interactions@1","post.reach@1"]}`
	if err := CheckKPIs(json.RawMessage(five)); err == nil || !strings.Contains(err.Error(), "names 1 to 4 metrics, not 5") {
		t.Errorf("five names: %v; want refused for the count", err)
	}
	if err := CheckKPIs(json.RawMessage(`{"kpis":["post.likes@1"]}`)); err == nil || !strings.Contains(err.Error(), `"post.likes@1"`) {
		t.Errorf("an unknown name's refusal does not name it: %v", err)
	}
	got, err := KPIs(json.RawMessage(`{"kpis":["post.reach@1","post.interactions@1"]}`))
	if err != nil || len(got) != 2 || got[0].Ref() != "post.reach@1" || got[1].Ref() != "post.interactions@1" {
		t.Errorf("KPIs: %v %v; want reach then interactions, in the policy's order", got, err)
	}
}

// TestWeekStartIsMondayUTC pins the bucket boundary.
func TestWeekStartIsMondayUTC(t *testing.T) {
	for in, want := range map[string]string{
		"2030-01-07T00:00:00Z": "2030-01-07", "2030-01-13T23:59:59Z": "2030-01-07", "2030-01-08T09:13:00Z": "2030-01-07",
		"2030-01-14T00:00:00Z": "2030-01-14", "2030-01-14T03:00:00+05:00": "2030-01-07",
	} {
		at, err := time.Parse(time.RFC3339, in)
		if err != nil {
			t.Fatal(err)
		}
		if got := WeekStart(at).Format("2006-01-02"); got != want {
			t.Errorf("WeekStart(%s) = %s; want %s", in, got, want)
		}
	}
}

// TestAWeekIsCollectingUntilALeasedReadCanNoLongerLand: a week stays
// collecting past its posts' measurement window for as long as a read of
// them claimed at the last moment can still be answered with an observed_at
// inside the window (the claim lease, then the answer's observed_at age);
// only then is a post without a read scored missing.
func TestAWeekIsCollectingUntilALeasedReadCanNoLongerLand(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	units := weekUnits(4001, "alpha", 6)
	obs := atPoint(units, 11, 17, 29, 41, 53) // the sixth not read (yet)
	by := map[int64][]Snapshot{}
	for _, o := range obs {
		by[o.DraftID] = append(by[o.DraftID], o)
	}
	ws := WeekStart(sentAt)
	closes := ws.Add(7*24*time.Hour + m.MeasureUntil)
	at := func(now time.Time) Bucket { return buckets(m, ws, ws, units, by, obs, now)[0] }
	if b := at(closes.Add(plugins.PostMetricLease)); b.Status != StatusCollecting || b.Missing != 0 || b.Value != nil {
		t.Fatalf("a lease after the window: %+v; want still collecting, nothing missing", b)
	}
	if b := at(closes.Add(plugins.PostMetricLease + plugins.PostMetricObservedMaxAge)); b.Status != StatusOK || b.N != 5 || b.Missing != 1 {
		t.Fatalf("once no read can land: %+v; want ok, 5 measured, 1 missing", b)
	}
}

// TestASendThatCanNeverBeMeasuredIsCountedApart: sends muster scheduled no
// read for (a story, a status, a post from before post metrics were on) are
// not units — not in n, not missing, not a venue the coverage check needs —
// and are counted apart; a week of only such sends is nothing_measurable,
// with no value.
func TestASendThatCanNeverBeMeasuredIsCountedApart(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	units := append(weekUnits(5001, "alpha", 6), unmeasurable(0, 5101, "story", 3)...)
	b := bucketFor(m, units, atPoint(units[:6], 11, 17, 29, 41, 53, 67))
	if b.Status != StatusOK || b.N != 6 || b.Missing != 0 || b.NotMeasurable != 3 || b.Posts != 9 ||
		b.Coverage == nil || !*b.Coverage || b.Value == nil || math.Abs(*b.Value-218.0/6) > 1e-9 {
		t.Fatalf("six measured and three stories: %+v; want ok, n 6, missing 0, 3 not measurable of 9, covered, mean 36.33", b)
	}
	only := bucketFor(m, unmeasurable(0, 5201, "story", 4), nil)
	if only.Status != StatusNothingMeasurable || only.Value != nil || only.NotMeasurable != 4 || only.Missing != 0 {
		t.Fatalf("only stories: %+v; want nothing_measurable, no value, 4 not measurable, none missing", only)
	}
}
