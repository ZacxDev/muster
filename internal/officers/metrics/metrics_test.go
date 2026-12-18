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
)

// TestEveryMetricVersionIsPinned: every (name, version) in the registry is
// pinned to the sha256 of its whole definition, and the frozen v1 snapshot
// evaluation file to its own sha256. 🔴 A FAILURE HERE IS AN EDIT IN PLACE: a
// change of meaning is a NEW VERSION appended to the registry (and, for a new
// rule, a new snapshot_vN.go), never an edit of a pinned one — do not update
// a pin to make this pass. A NEW metric adds its own pin.
func TestEveryMetricVersionIsPinned(t *testing.T) {
	pins := map[string]string{
		"post.interactions@1": "a1bc04eef526880e2c51f581a763777671515979735bf42ee1e8990445fbdc59",
		"post.reach@1":        "6845094577203835b9188a03302f3d965e58974027c89fc0087847d015a7006c",
	}
	const snapshotV1File = "d105a399d0b8c9e4c37439282633a2506dbd050208e6fada7c7cc019cb606622"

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
		out = append(out, Unit{DraftID: first + int64(i), Venue: venue, SentAt: sentAt.Add(time.Duration(i) * time.Hour)})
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

// memStore is Store in memory, counting the baseline inserts.
type memStore struct {
	units     []Unit
	obs       []Snapshot
	first     time.Time
	baselines map[string]Baseline
	inserts   int
	// freezes counts every FreezeBaseline call, stored or not.
	freezes int
}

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
	b, ok := s.baselines[metric]
	return b, ok, nil
}

func (s *memStore) FreezeBaseline(_ context.Context, _ int64, _ string, b Baseline) (Baseline, error) {
	s.freezes++
	if got, ok := s.baselines[b.Metric]; ok {
		return got, nil
	}
	s.inserts++
	b.ComputedAt = time.Date(2030, 2, 20, 6, 0, 0, 0, time.UTC)
	s.baselines[b.Metric] = b
	return b, nil
}

func shifted(units []Unit, d time.Duration) []Unit {
	out := slices.Clone(units)
	for i := range out {
		out[i].SentAt = out[i].SentAt.Add(d)
	}
	return out
}

// TestTheBaselineFreezesOnceFromTheFirstTwoMeasuredWeeks: the first read
// that finds two measured weeks — here the 1st and the 3rd, the 2nd not
// measured — stores their pooled mean; a later read, after the data under it
// changed, answers the SAME baseline and stores nothing. A read with only
// one measured week stores none.
func TestTheBaselineFreezesOnceFromTheFirstTwoMeasuredWeeks(t *testing.T) {
	m := mustLookup(t, "post.interactions@1")
	w0 := weekUnits(701, "alpha", 2)                           // week of 2030-01-07
	w1 := shifted(weekUnits(711, "beta", 3), 7*24*time.Hour)   // 2030-01-14, never observed
	w2 := shifted(weekUnits(721, "alpha", 3), 14*24*time.Hour) // 2030-01-21
	st := &memStore{first: sentAt, baselines: map[string]Baseline{}}
	st.units = append(append(append(st.units, w0...), w1...), w2...)
	st.obs = append(atPoint(w0, 11, 17), atPoint(w2, 29, 41, 53)...)
	now := time.Date(2030, 2, 20, 6, 0, 0, 0, time.UTC)

	// Only week 0 measured so far (week 2's posts not yet in): no baseline.
	early := &memStore{first: sentAt, baselines: map[string]Baseline{}, units: append(slices.Clone(w0), w1...), obs: atPoint(w0, 11, 17)}
	sb, err := Read(context.Background(), early, 1, "content:pilot", []Metric{m}, 3, now)
	if err != nil {
		t.Fatal(err)
	}
	if sb.KPIs[0].Baseline != nil || early.inserts != 0 {
		t.Fatalf("one measured week: baseline %+v, %d inserts; want none", sb.KPIs[0].Baseline, early.inserts)
	}

	sb, err = Read(context.Background(), st, 1, "content:pilot", []Metric{m}, 3, now)
	if err != nil {
		t.Fatal(err)
	}
	b := sb.KPIs[0].Baseline
	wantA, wantB := time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC), time.Date(2030, 1, 21, 0, 0, 0, 0, time.UTC)
	if b == nil || b.N != 5 || math.Abs(b.Value-30.2) > 1e-9 || !b.WeekA.Equal(wantA) || !b.WeekB.Equal(wantB) || st.inserts != 1 {
		t.Fatalf("first read: baseline %+v, %d inserts; want 30.2 over 5 posts from the weeks of Jan 7 and Jan 21, stored once", b, st.inserts)
	}
	// The data under it changes: week 0 gains a post, week 1 becomes measured.
	extra := Unit{DraftID: 709, Venue: "alpha", SentAt: sentAt.Add(5 * time.Hour)}
	st.units = append(st.units, extra)
	st.obs = append(append(st.obs, atPoint([]Unit{extra}, 97)...), atPoint(w1, 59, 61, 71)...)
	again, err := Read(context.Background(), st, 1, "content:pilot", []Metric{m}, 3, now.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got := again.KPIs[0].Baseline; got == nil || *got != *b || st.inserts != 1 {
		t.Fatalf("a later read: baseline %+v, %d inserts; want the frozen %+v, still one insert", got, st.inserts, *b)
	}
	// …and it never even offered one: a stored baseline is read, not recomputed.
	if st.freezes != 1 {
		t.Fatalf("a later read offered a baseline again (%d freezes in all); want the stored one read, never recomputed", st.freezes)
	}
}

// TestNothingMeasuredReadsNotMeasuredNeverZero: posts sent and no snapshot
// anywhere — every closed week with posts is not_measured with no value.
func TestNothingMeasuredReadsNotMeasuredNeverZero(t *testing.T) {
	m := mustLookup(t, "post.reach@1")
	st := &memStore{baselines: map[string]Baseline{}, units: append(weekUnits(801, "alpha", 6), shifted(weekUnits(811, "alpha", 7), 7*24*time.Hour)...)}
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
