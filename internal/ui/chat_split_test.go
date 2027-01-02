package ui

import (
	"sort"
	"strings"
	"testing"

	g "maragu.dev/gomponents"
)

// TestTheSplitIsDrawnWhereItIsAsked: an officer's run opened as a chat draws
// one line between the run's conversation and the person's follow-up — before
// Messages[SplitAt], or after them all when SplitAt is past them (a run with
// no follow-up yet), or first when it is 0 (a run with no conversation) —
// and a log with no Split draws none.
//
// 🔴 RED at origin/main: AgentDetailView had no Split.
func TestTheSplitIsDrawnWhereItIsAsked(t *testing.T) {
	msgs := []ChatLine{
		{Role: "user", Kind: "text", Content: "the run prompt", ID: 1},
		{Role: "assistant", Kind: "text", Content: "the run reply", ID: 2},
		{Role: "user", Kind: "text", Content: "the follow-up", ID: 90},
	}
	split := g.Raw(`<p data-split-marker>THE LINE</p>`)
	order := func(v AgentDetailView) []string {
		body, _, err := ChatLogBody(v)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		var out []string
		for _, w := range []string{"the run prompt", "the run reply", "THE LINE", "the follow-up"} {
			if strings.Contains(s, w) {
				out = append(out, w)
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return strings.Index(s, out[i]) < strings.Index(s, out[j]) })
		if n := strings.Count(s, "data-split-marker"); n > 1 {
			t.Errorf("the line is drawn %d times", n)
		}
		return out
	}
	for _, c := range []struct {
		at   int
		msgs []ChatLine
		want string
	}{
		{2, msgs, "the run prompt|the run reply|THE LINE|the follow-up"},
		{0, msgs[2:], "THE LINE|the follow-up"},
		{2, msgs[:2], "the run prompt|the run reply|THE LINE"},
		{0, nil, "THE LINE"},
	} {
		v := AgentDetailView{Status: "running", Surface: ChatSurfaceOfficer, Messages: c.msgs, Split: split, SplitAt: c.at}
		if got := strings.Join(order(v), "|"); got != c.want {
			t.Errorf("SplitAt %d over %d messages: %s, want %s", c.at, len(c.msgs), got, c.want)
		}
	}
	if got := strings.Join(order(AgentDetailView{Status: "running", Surface: ChatSurfaceOfficer, Messages: msgs, SplitAt: 1}), "|"); got != "the run prompt|the run reply|the follow-up" {
		t.Errorf("no Split: %s", got)
	}
}
