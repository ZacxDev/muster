package ui

import (
	"strings"
	"testing"
	"time"
)

// THE SIDEBAR ROW'S STALLED MARK (nav_stalled.go).

// navStalledRowOf is the rendered row (the <li>) whose anchor has id, "" for none.
func navStalledRowOf(t *testing.T, list, id string) string {
	t.Helper()
	i := strings.Index(list, `id="`+id+`"`)
	if i < 0 {
		t.Fatalf("no row %s in:\n%s", id, list)
	}
	row := list[i:]
	if j := strings.Index(row, "</li>"); j >= 0 {
		row = row[:j]
	}
	return row
}

// TestAStalledRowCarriesTheStalledMarkAndOnlyIt: the server marks a stalled
// session (StalledSince) and its row draws "Stalled" with how long, named for
// a screen reader in words; a row that is not stalled draws nothing; a row
// that waits on you draws its waiting mark and NOT the stalled one, even with
// a StalledSince (a wait outranks a stall, as the fleet's state says).
func TestAStalledRowCarriesTheStalledMarkAndOnlyIt(t *testing.T) {
	mirrors := []MirrorCardView{
		{Host: "laptop", Session: "s-stalled", Window: "@1", Label: "stalled:1", Online: true, Claude: true,
			ActiveAt: navNow.Add(-20 * time.Minute), StalledSince: navNow.Add(-12 * time.Minute)},
		{Host: "laptop", Session: "s-busy", Window: "@2", Label: "busy:1", Online: true, Claude: true,
			ActiveAt: navNow.Add(-time.Minute)},
	}
	agents := []AgentCardView{
		{ID: 51, Name: "stalled-agent", DisplayName: "stalled-agent", LastActiveAt: navNow.Add(-3 * time.Hour),
			StalledSince: navNow.Add(-3 * time.Hour)},
		{ID: 52, Name: "waiting-agent", DisplayName: "waiting-agent", AwaitingApproval: true,
			LastActiveAt: navNow.Add(-2 * time.Hour), StalledSince: navNow.Add(-2 * time.Hour)},
	}
	var b strings.Builder
	if err := RenderNavAgents(&b, agents, mirrors, "", navNow); err != nil {
		t.Fatal(err)
	}
	list := b.String()

	stalled := navStalledRowOf(t, list, "nav-"+mirrorCardID(mirrors[0]))
	for _, want := range []string{`data-nav-stalled=""`, `role="img"`, `aria-label="Stalled for 12 minutes"`, `>Stalled<`, `>· 12m<`} {
		if !strings.Contains(stalled, want) {
			t.Fatalf("the stalled row lacks %q:\n%s", want, stalled)
		}
	}
	if agent := navStalledRowOf(t, list, "nav-agent-51"); !strings.Contains(agent, `aria-label="Stalled for 3 hours"`) || !strings.Contains(agent, `>· 3h<`) {
		t.Fatalf("the stalled agent's row:\n%s", agent)
	}
	if busy := navStalledRowOf(t, list, "nav-"+mirrorCardID(mirrors[1])); strings.Contains(busy, "data-nav-stalled") {
		t.Fatalf("a row that is not stalled is marked:\n%s", busy)
	}
	waiting := navStalledRowOf(t, list, "nav-agent-52")
	if strings.Contains(waiting, "data-nav-stalled") || !strings.Contains(waiting, "data-nav-wait-dot") {
		t.Fatalf("a waiting row must carry the waiting mark and not the stalled one:\n%s", waiting)
	}
	if n := strings.Count(list, "data-nav-stalled"); n != 2 {
		t.Fatalf("%d stalled marks, want 2", n)
	}
}

// TestStalledForSaysHowLong pins the mark's lengths, short and in words, at
// each unit's boundary and in its middle.
func TestStalledForSaysHowLong(t *testing.T) {
	for _, c := range []struct {
		d            time.Duration
		short, words string
	}{
		{0, "<1m", "under a minute"},
		{59 * time.Second, "<1m", "under a minute"},
		{time.Minute, "1m", "1 minute"},
		{37 * time.Minute, "37m", "37 minutes"},
		{time.Hour, "1h", "1 hour"},
		{47*time.Hour + 59*time.Minute, "47h", "47 hours"},
		{48 * time.Hour, "2d", "2 days"},
		{9*24*time.Hour + 5*time.Hour, "9d", "9 days"},
	} {
		short, words := stalledFor(c.d)
		if short != c.short || words != c.words {
			t.Errorf("stalledFor(%v) = %q, %q; want %q, %q", c.d, short, words, c.short, c.words)
		}
	}
}
