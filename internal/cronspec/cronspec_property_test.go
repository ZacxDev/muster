package cronspec

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"
)

// PROPERTY TESTS FOR THE ONE CRON GRAMMAR. The example tests (describe_test.go
// and the officers'/host jobs' own) pin a handful of expressions; these
// generate thousands, and check Parse and Next against a model that is
// written HERE, from the grammar in Cron's doc comment — never from Parse's
// own bit sets — so a mistake in Parse or Next cannot be copied into the
// oracle that grades it.
//
// 🔴 THE GENERATOR BUILDS EACH FIELD AND ITS ALLOWED SET TOGETHER. A field is
// spelled from a small structured choice (a star, a number, a range, a list,
// a step on a star, a range or a number) and the set the grammar says it
// allows is computed from that same choice, so the expectation is derived
// from the SPEC of the spelling, not from parsing the spelling back.
//
// Deterministic: a fixed seed, printed in every failure so a red run replays.
// Bounded: a few thousand expressions and a day-granular reference scan, well
// under a second.

const cronPropSeed = 20000101

// cronModel is one generated expression: its text and, per field, the values
// the grammar says it allows, plus whether each day field is a bare star.
type cronModel struct {
	expr             string
	sets             [5]map[int]bool
	domStar, dowStar bool
}

// genCronField spells one field of fd and returns the set it allows.
func genCronField(r *rand.Rand, fd cronField) (string, map[int]bool) {
	set := map[int]bool{}
	pick := func() int { return fd.min + r.Intn(fd.max-fd.min+1) }
	add := func(lo, hi, step int) {
		for v := lo; v <= hi; v += step {
			set[v] = true
		}
	}
	var parts []string
	for n := 1 + r.Intn(3); n > 0; n-- {
		switch r.Intn(6) {
		case 0:
			parts = append(parts, "*")
			add(fd.min, fd.max, 1)
		case 1:
			v := pick()
			parts = append(parts, strconv.Itoa(v))
			add(v, v, 1)
		case 2:
			a, b := pick(), pick()
			if a > b {
				a, b = b, a
			}
			parts = append(parts, fmt.Sprintf("%d-%d", a, b))
			add(a, b, 1)
		case 3:
			s := 1 + r.Intn(fd.max)
			parts = append(parts, fmt.Sprintf("*/%d", s))
			add(fd.min, fd.max, s)
		case 4:
			a, b := pick(), pick()
			if a > b {
				a, b = b, a
			}
			s := 1 + r.Intn(fd.max)
			parts = append(parts, fmt.Sprintf("%d-%d/%d", a, b, s))
			add(a, b, s)
		default: // "5/15" means 5, 20, 35, 50: from the number to the field's max
			v, s := pick(), 1+r.Intn(fd.max)
			parts = append(parts, fmt.Sprintf("%d/%d", v, s))
			add(v, fd.max, s)
		}
	}
	return strings.Join(parts, ","), set
}

func genCron(r *rand.Rand) cronModel {
	var m cronModel
	var fields [5]string
	for i, fd := range cronFields {
		// A bare star often enough that the day-field OR rule's three
		// branches (both star, one star, neither) are all exercised.
		if r.Intn(3) == 0 {
			fields[i], m.sets[i] = "*", map[int]bool{}
			for v := fd.min; v <= fd.max; v++ {
				m.sets[i][v] = true
			}
		} else {
			fields[i], m.sets[i] = genCronField(r, fd)
		}
	}
	if m.sets[4][7] { // the grammar: 7 is Sunday too
		m.sets[4][0] = true
	}
	m.domStar, m.dowStar = fields[2] == "*", fields[4] == "*"
	m.expr = strings.Join(fields[:], " ")
	return m
}

// dayOK is the day rule as Cron's doc states it: both day fields restricted
// means EITHER may match; a bare star leaves the other to decide.
func (m cronModel) dayOK(t time.Time) bool {
	if !m.sets[3][int(t.Month())] {
		return false
	}
	dom, dow := m.sets[2][t.Day()], m.sets[4][int(t.Weekday())]
	switch {
	case m.domStar && m.dowStar:
		return true
	case m.domStar:
		return dow
	case m.dowStar:
		return dom
	}
	return dom || dow
}

func (m cronModel) matches(t time.Time) bool {
	return m.dayOK(t) && m.sets[1][t.Hour()] && m.sets[0][t.Minute()]
}

// canFire reports whether any day of a leap year is one the model allows.
func (m cronModel) canFire() bool {
	for d := 0; d < 366; d++ {
		if m.dayOK(time.Date(2024, 1, 1+d, 0, 0, 0, 0, time.UTC)) {
			return true
		}
	}
	return false
}

// refNext is the brute-force reference: walk forward a day at a time and,
// on a day the model allows, minute by minute. No shortcut of Next's.
func (m cronModel) refNext(t time.Time) (time.Time, bool) {
	start := t.UTC().Truncate(time.Minute).Add(time.Minute)
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	for d := 0; d < 5*366; d++ {
		cur := day.AddDate(0, 0, d)
		if !m.dayOK(cur) {
			continue
		}
		for min := 0; min < 24*60; min++ {
			c := cur.Add(time.Duration(min) * time.Minute)
			if c.Before(start) {
				continue
			}
			if m.matches(c) {
				return c, true
			}
		}
	}
	return time.Time{}, false
}

func randInstant(r *rand.Rand) time.Time {
	base := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	return base.Add(time.Duration(r.Int63n(int64(30 * 365 * 24 * time.Hour)))).Add(time.Duration(r.Intn(60)) * time.Second)
}

// TestPropertyParseAcceptsTheGrammarAndNextIsTheFirstMatchingMinute is a
// DIFFERENTIAL property: for every generated expression and instant, Next
// equals the brute-force reference's first matching minute strictly after the
// instant (or both say there is none), and the minute it returns matches the
// model. It also checks Next is strictly later and lands on a whole minute, and
// that Parse refuses exactly the expressions no day of any year matches.
func TestPropertyParseAcceptsTheGrammarAndNextIsTheFirstMatchingMinute(t *testing.T) {
	r := rand.New(rand.NewSource(cronPropSeed))
	none := 0
	for i := 0; i < 1500; i++ {
		m := genCron(r)
		c, err := Parse(m.expr)
		if (err == nil) != m.canFire() {
			t.Fatalf("seed %d case %d: Parse(%q): %v; some day matches it: %v", cronPropSeed, i, m.expr, err, m.canFire())
		}
		if err != nil {
			none++
			continue
		}
		at := randInstant(r)
		got, ok := c.Next(at)
		want, wok := m.refNext(at)
		if ok != wok || !got.Equal(want) {
			t.Fatalf("seed %d case %d: %q Next(%s) = %s,%v; reference %s,%v", cronPropSeed, i, m.expr, at.Format(time.RFC3339), got.Format(time.RFC3339), ok, want.Format(time.RFC3339), wok)
		}
		if !ok {
			none++
			continue
		}
		if !got.After(at) || got.Second() != 0 || got.Nanosecond() != 0 || !m.matches(got) {
			t.Fatalf("seed %d case %d: %q Next(%s) = %s is not a later whole matching minute", cronPropSeed, i, m.expr, at, got)
		}
	}
	// CONTROL: the generator must not spell only never-firing expressions
	// (31 February), or the equality above is "false == false" every time.
	if none > 1500/4 {
		t.Fatalf("seed %d: %d of 1500 expressions never fire — the generator is not exercising Next", cronPropSeed, none)
	}
}

// TestPropertyNextChainsWithoutSkippingAFire: applying Next to its own result
// yields every fire in order — the k-th Next equals the reference's k-th
// match — so a Next that jumps a whole hour or day too far is caught even
// when the first fire happens to be right.
func TestPropertyNextChainsWithoutSkippingAFire(t *testing.T) {
	r := rand.New(rand.NewSource(cronPropSeed + 1))
	for i := 0; i < 300; i++ {
		m := genCron(r)
		if !m.canFire() {
			continue
		}
		c, err := Parse(m.expr)
		if err != nil {
			t.Fatalf("seed %d case %d: Parse(%q): %v", cronPropSeed+1, i, m.expr, err)
		}
		at := randInstant(r)
		for k := 0; k < 6; k++ {
			got, ok := c.Next(at)
			want, wok := m.refNext(at)
			if ok != wok || !got.Equal(want) {
				t.Fatalf("seed %d case %d fire %d: %q Next(%s) = %s,%v; reference %s,%v", cronPropSeed+1, i, k, m.expr, at, got, ok, want, wok)
			}
			if !ok {
				break
			}
			at = got
		}
	}
}

// TestPropertyParseRefusesEveryOutOfRangeValue: a number one past either end
// of a field's bounds, alone, as a range end or as a step's start, is refused
// — and the refusal names that field.
func TestPropertyParseRefusesEveryOutOfRangeValue(t *testing.T) {
	r := rand.New(rand.NewSource(cronPropSeed + 2))
	for i := 0; i < 500; i++ {
		f := r.Intn(5)
		fd := cronFields[f]
		bad := fd.max + 1 + r.Intn(5)
		if r.Intn(2) == 0 && fd.min > 0 {
			bad = fd.min - 1
		}
		var spelled string
		switch r.Intn(3) {
		case 0:
			spelled = strconv.Itoa(bad)
		case 1:
			if bad < fd.min {
				spelled = fmt.Sprintf("%d-%d", bad, fd.max)
			} else {
				spelled = fmt.Sprintf("%d-%d", fd.min, bad)
			}
		default:
			spelled = fmt.Sprintf("%d/%d", bad, 1+r.Intn(fd.max))
		}
		fields := []string{"*", "*", "*", "*", "*"}
		fields[f] = spelled
		expr := strings.Join(fields, " ")
		_, err := Parse(expr)
		if err == nil {
			t.Fatalf("seed %d case %d: Parse(%q) accepted %s %d (bounds %d..%d)", cronPropSeed+2, i, expr, fd.name, bad, fd.min, fd.max)
		}
		if !strings.Contains(err.Error(), fd.name) {
			t.Fatalf("seed %d case %d: Parse(%q) error %q does not name the field %q", cronPropSeed+2, i, expr, err, fd.name)
		}
	}
}

// TestPropertyShortestIntervalIsAGapBetweenRealFires: ShortestInterval is
// either 0 or at least a minute, and never longer than the gap between the
// first two fires it can see — and it is exactly one minute when the minute
// field allows two adjacent minutes and every hour and day is allowed.
func TestPropertyShortestIntervalIsAGapBetweenRealFires(t *testing.T) {
	r := rand.New(rand.NewSource(cronPropSeed + 3))
	for i := 0; i < 300; i++ {
		m := genCron(r)
		if !m.canFire() {
			continue
		}
		c, err := Parse(m.expr)
		if err != nil {
			t.Fatalf("seed %d case %d: Parse(%q): %v", cronPropSeed+3, i, m.expr, err)
		}
		from := randInstant(r)
		got := c.ShortestInterval(from)
		if got != 0 && got < time.Minute {
			t.Fatalf("seed %d case %d: %q ShortestInterval = %s, under a minute", cronPropSeed+3, i, m.expr, got)
		}
		a, ok1 := m.refNext(from)
		b, ok2 := m.refNext(a)
		if ok1 && ok2 && !b.After(from.Add(8*24*time.Hour)) && (got == 0 || got > b.Sub(a)) {
			t.Fatalf("seed %d case %d: %q ShortestInterval = %s, but fires at %s and %s are %s apart", cronPropSeed+3, i, m.expr, got, a, b, b.Sub(a))
		}
	}
	for v := 0; v < 59; v++ {
		expr := fmt.Sprintf("%d,%d * * * *", v, v+1)
		c, err := Parse(expr)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.ShortestInterval(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)); got != time.Minute {
			t.Fatalf("%q ShortestInterval = %s, want 1m", expr, got)
		}
	}
}

// TestParseRefusesANumberPastTheMaxBeforeAStep is the REGRESSION test for what
// TestPropertyParseRefusesEveryOutOfRangeValue found (its first
// counterexample was "* * * * 9/2"): a number past the field's max with a step
// ("60/5") made lo the number and hi the max, so lo > hi, the bounds check saw
// nothing out of range, and the field allowed NO value — Parse accepted an
// expression that could never fire. Each field, one past its max.
func TestParseRefusesANumberPastTheMaxBeforeAStep(t *testing.T) {
	for _, expr := range []string{"60/5 * * * *", "* 24/1 * * *", "* * 32/2 * *", "* * * 13/1 *", "* * * * 8/1"} {
		if c, err := Parse(expr); err == nil {
			_, fires := c.Next(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
			t.Errorf("Parse(%q) accepted it (fires: %v), want a refusal", expr, fires)
		}
	}
}
