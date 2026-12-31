package lander

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Number is one measured number, or why it was not measured. 🔴 NEVER 0 FOR
// "NOT MEASURED".
type Number struct {
	Value string
	// Unmeasured is why there is no value, "" when there is one.
	Unmeasured string
	Note       string
}

// Text is the number as the page shows it.
func (n Number) Text() string {
	if n.Unmeasured != "" {
		return "Not measured: " + n.Unmeasured
	}
	if n.Note != "" {
		return n.Value + " (" + n.Note + ")"
	}
	return n.Value
}

// Row is one line of the scoreboard.
type Row struct {
	Name string
	Number
}

// Score is one week, worked out from the tables alone.
type Score struct {
	From, To time.Time
	// Partial says which part of the week was measured, "" for all of it.
	Partial string
	Rows    []Row
}

// Tally works out the week from..to from everything recorded before now
// (PG.Report). It is deterministic: the same rows give the same page.
func Tally(from, to, watched time.Time, cs []Change, es []Event, bs []Batch) Score {
	s := Score{From: from, To: to}
	in := func(t time.Time) bool { return !t.IsZero() && !t.Before(from) && t.Before(to) }
	onFrom, onAll := onSpan(from, to, es)

	var landed, rejected []Change
	firstAsk := map[int]time.Time{}
	practiced := 0
	for _, c := range cs {
		if t, ok := firstAsk[c.PR]; !ok || c.AskedAt.Before(t) {
			firstAsk[c.PR] = c.AskedAt
		}
		if !in(c.EndedAt) {
			continue
		}
		switch c.State {
		case Landed:
			landed = append(landed, c)
		case Rejected:
			rejected = append(rejected, c)
		case WouldLand:
			practiced++
		}
	}
	// What was taken back, by a landed change or by a commit that went around
	// the Lander, whenever that was.
	revPRs, revSHAs := map[int]bool{}, []string{}
	reverts := 0
	for _, c := range cs {
		if c.State != Landed || len(c.RevertsPRs)+len(c.RevertsSHAs) == 0 {
			continue
		}
		for _, n := range c.RevertsPRs {
			revPRs[n] = true
		}
		revSHAs = append(revSHAs, c.RevertsSHAs...)
		if in(c.EndedAt) {
			reverts++
		}
	}
	direct := 0
	for _, e := range es {
		if e.Kind != EventDirect {
			continue
		}
		revSHAs = append(revSHAs, e.Reverts...)
		if in(e.At) {
			direct += e.Count
			if len(e.Reverts) > 0 {
				reverts++
			}
		}
	}
	isReverted := func(c Change) bool {
		return revPRs[c.PR] || slices.ContainsFunc(revSHAs, func(sha string) bool {
			return strings.HasPrefix(c.MergeSHA, sha) || strings.HasPrefix(c.HeadSHA, sha)
		})
	}

	off := ""
	switch {
	case onFrom.IsZero():
		off = "the Lander was not landing changes that week"
		if practiced > 0 {
			off = fmt.Sprintf("the Lander was only practising that week (it would have landed %d)", practiced)
		}
	case !onAll:
		s.Partial = "The Lander was landing changes for only part of this week, from " + onFrom.UTC().Format("Monday 2 January 15:04 UTC") + " on."
	}
	num := func(v string) Number {
		if off != "" {
			return Number{Unmeasured: off}
		}
		return Number{Value: v}
	}
	// share is over the landed changes, which there may be none of.
	share := func(f func(Change) bool) Number {
		if off != "" {
			return Number{Unmeasured: off}
		}
		if len(landed) == 0 {
			return Number{Unmeasured: "nothing landed that week"}
		}
		n := 0
		for _, c := range landed {
			if f(c) {
				n++
			}
		}
		return Number{Value: fmt.Sprintf("%d of %d", n, len(landed)), Note: fmt.Sprintf("%d%%", n*100/len(landed))}
	}
	by := func(caught func(Change) bool) string {
		prs := map[int]bool{} // one sent back twice is one caught
		for _, c := range rejected {
			if caught(c) {
				prs[c.PR] = true
			}
		}
		return fmt.Sprint(len(prs))
	}
	flaky := 0
	for _, b := range bs {
		if in(b.EndedAt) && len(b.Flaky) > 0 {
			flaky++
		}
	}

	add := func(name string, n Number) { s.Rows = append(s.Rows, Row{Name: name, Number: n}) }
	add("Changes landed", num(fmt.Sprint(len(landed))))
	add("Landed and not reverted so far", share(func(c Change) bool { return !isReverted(c) }))
	reverted := Number{Value: fmt.Sprint(reverts)}
	if watched.IsZero() || !watched.Before(to) {
		reverted = Number{Unmeasured: "the Lander was not watching yet"}
	} else if watched.After(from) {
		reverted.Note = "since " + watched.UTC().Format("Monday 2 January") + ", when it began watching"
	}
	add("Changes that took an earlier one back", reverted)
	add("Caught before landing, by tests", num(by(func(c Change) bool { return c.Kind == KindChecks || c.Kind == KindConflict })))
	add("Caught before landing, by a reviewer", num(by(func(c Change) bool { return c.Kind == KindReview || (c.Kind == KindOwner && c.Blocked) })))
	add("Landed with tests changed or added", share(func(c Change) bool { return c.HasTests }))
	add("Review rounds a landed change took", middle(off, landed, func(c Change) float64 { return float64(c.Round) }, func(v float64) string {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
	}))
	add("Time from the first request to landed", middle(off, landed, func(c Change) float64 { return float64(c.EndedAt.Sub(firstAsk[c.PR])) }, func(v float64) string {
		return hoursMinutes(time.Duration(v))
	}))
	straight := reverted
	straight.Value = fmt.Sprint(direct)
	add("Changes to the main version that went around the Lander", straight)
	add("Tests that failed once and then passed", num(fmt.Sprint(flaky)))
	add("Cost", Number{Value: "On subscriptions", Note: "the reviewers spend nothing extra; how much of the allowance they used is not measured"})
	return s
}

// onSpan is when in from..to the Lander was first on, and whether it was on
// all of it, read from the mode events before to.
func onSpan(from, to time.Time, es []Event) (first time.Time, all bool) {
	on := false
	all = true
	for _, e := range es {
		if e.Kind != EventMode || !e.At.Before(to) {
			continue
		}
		now := e.Detail == string(ModeOn)
		if e.At.Before(from) {
			on = now
			continue
		}
		if on && first.IsZero() {
			first = from
		}
		if now && first.IsZero() {
			first = e.At
		}
		if !on || !now {
			all = false
		}
		on = now
	}
	if on && first.IsZero() {
		first = from
	}
	return first, all && !first.IsZero()
}

// middle is the median of f over the landed changes, with how many it is of.
func middle(off string, landed []Change, f func(Change) float64, show func(float64) string) Number {
	if off != "" {
		return Number{Unmeasured: off}
	}
	if len(landed) == 0 {
		return Number{Unmeasured: "nothing landed that week"}
	}
	var vs []float64
	for _, c := range landed {
		vs = append(vs, f(c))
	}
	slices.Sort(vs)
	m := vs[len(vs)/2]
	if len(vs)%2 == 0 {
		m = (vs[len(vs)/2-1] + m) / 2
	}
	return Number{Value: show(m), Note: fmt.Sprintf("the middle one of %d", len(vs))}
}

func hoursMinutes(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

// Markdown is the scoreboard page's text: the week, then the weeks before it.
func (s Score) Markdown(earlier []Score) string {
	var b strings.Builder
	day := func(t time.Time) string { return t.UTC().Format("2 January 2006") }
	last := s.To.Add(-time.Nanosecond)
	fmt.Fprintf(&b, "**%s to %s**\n\n", day(s.From), day(last))
	if s.Partial != "" {
		b.WriteString(s.Partial + "\n\n")
	}
	b.WriteString("| What | This week |\n|---|---|\n")
	for _, r := range s.Rows {
		fmt.Fprintf(&b, "| %s | %s |\n", r.Name, strings.ReplaceAll(r.Text(), "|", "/"))
	}
	b.WriteString("\n“Not reverted” means nobody has taken the change back yet. It does not mean the change has no defects.\n")
	if len(earlier) > 0 {
		b.WriteString("\n**Weeks before**\n\n| Week from | Landed | Not reverted so far | Around the Lander |\n|---|---|---|---|\n")
		cell := func(s Score, i int) string {
			if s.Rows[i].Unmeasured != "" {
				return "not measured"
			}
			return s.Rows[i].Value
		}
		for _, e := range earlier {
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", day(e.From), cell(e, 0), cell(e, 1), cell(e, 8))
		}
	}
	return b.String()
}
