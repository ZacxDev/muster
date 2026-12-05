package api

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
)

// TestAChipNumbersItsOpenItems (UI audit B25): beside the header's "N open",
// a type chip that also counted the Done tab ("Questions 3" over "1 open")
// read as the two disagreeing. Off a search, a chip's number is how many open
// items it holds; a source whose items are all done keeps its chip (it still
// filters the Done tab) with no number. Red before: the chips counted every
// item of every tab.
func TestAChipNumbersItsOpenItems(t *testing.T) {
	var x askSources
	open := attentionItem{Key: "ask-1", Kind: attentionKindAsk, AskID: 1, Text: "ship?", OfficerID: "marketing:acme", owner: 1}
	done := []attentionItem{
		{Key: "ask-2", Kind: attentionKindAsk, AskID: 2, Text: "old?", OfficerID: "marketing:acme", owner: 1},
		{Key: "ask-3", Kind: attentionKindAsk, AskID: 3, Text: "older?", OfficerID: "product:acme", owner: 1},
	}
	c := newAsksChipCounts(asksFilter{})
	c.addItems(x, []attentionItem{open})
	c.addItems(x, done)
	c.addOpen(x, []attentionItem{open})
	v := asksChipsView(asksFilter{}, c, url.Values{})
	got := map[string]int{}
	for _, ch := range append(append(v.Types, v.Sources...), v.More...) {
		got[ch.Key] = ch.Count
	}
	for key, want := range map[string]int{
		askTypeQuestion:            1, // the open question, not the two done ones
		"officer:1:marketing:acme": 1,
		"officer:1:product:acme":   0, // a done-only source: drawn, unnumbered
	} {
		n, ok := got[key]
		if !ok {
			t.Errorf("no %s chip (chips: %v)", key, got)
			continue
		}
		if n != want {
			t.Errorf("the %s chip numbers %d, want %d", key, n, want)
		}
	}
	// A search's results are numbered as they are: every item.
	s := newAsksChipCounts(asksFilter{})
	s.addItems(x, append([]attentionItem{open}, done...))
	for _, ch := range asksChipsView(asksFilter{}, s, url.Values{}).Types {
		if ch.Key == askTypeQuestion && ch.Count != 3 {
			t.Errorf("a search's Questions chip numbers %d, want all 3 results", ch.Count)
		}
	}
}

// openAndClosedAsks is an attention store holding open asks and a Done page.
type openAndClosedAsks struct {
	emptyAttention
	open, closed []attention.Ask
}

func (a openAndClosedAsks) Open(context.Context) ([]attention.Ask, error) { return a.open, nil }
func (a openAndClosedAsks) Closed(context.Context, attention.ClosedPage) ([]attention.Ask, error) {
	return a.closed, nil
}

// TestBusiestFirstIsByTheShownNumber (UI audit B25, round 2): the source
// chips are ordered, and cut off into More, by the SAME number they show —
// off a search, their open items. Through the page: three officers with only
// done items (two each) and one with one open ask. The open one leads the
// row; the done-only ones follow by name, and the third of them is under
// More. Red before: the row sorted on every item, so the three done-only
// sources (2 each, numbered nothing) led and the one with an open ask (1,
// numbered 1) was pushed under More.
func TestBusiestFirstIsByTheShownNumber(t *testing.T) {
	now := time.Now()
	officerAsk := func(id int64, officer string, st attention.Status) attention.Ask {
		a := attention.Ask{ID: id, Owner: 1, Asker: attention.Asker{System: true, Label: "officer " + officer}, Question: "Q" + officer + "?",
			Status: st, CreatedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(time.Hour)}
		if st != attention.Open {
			a.ResolvedAt = now.Add(-time.Duration(id) * time.Minute)
		}
		return a
	}
	store := openAndClosedAsks{open: []attention.Ask{officerAsk(9201, "zeta:one", attention.Open)}}
	for i, o := range []string{"alpha:one", "beta:one", "gamma:one"} {
		store.closed = append(store.closed, officerAsk(int64(9210+2*i), o, attention.Answered), officerAsk(int64(9211+2*i), o, attention.Answered))
	}
	s, ts := attentionServer(t, &fakeMirror{})
	ext := s.ext
	ext.Attention = store
	s.UseExtensions(ext)
	resp, body := mirrorGet(t, s, ts, attentionPath)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the Asks page: %d\n%s", resp.StatusCode, body)
	}
	nav := regexp.MustCompile(`(?s)<nav [^>]*data-asks-chips>.*?</nav>`).FindString(body)
	if nav == "" {
		t.Fatalf("no chip row:\n%s", body)
	}
	inline, more, _ := strings.Cut(nav, "data-asks-chips-more")
	from := regexp.MustCompile(`data-asks-chip="from" data-asks-chip-key="([^"]+)">.*?</a>`)
	keys := func(s string) (out []string) {
		for _, m := range from.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return out
	}
	const pre = "officer:1:"
	if got, want := strings.Join(keys(inline), ","), pre+"zeta:one,"+pre+"alpha:one,"+pre+"beta:one"; got != want {
		t.Errorf("the inline sources are %s, want %s", got, want)
	}
	if got, want := strings.Join(keys(more), ","), pre+"gamma:one"; got != want {
		t.Errorf("the sources under More are %s, want %s", got, want)
	}
	// Positive control: the leading chip shows the number it was ordered by,
	// and a done-only chip shows none.
	zeta := regexp.MustCompile(`data-asks-chip-key="` + pre + `zeta:one">.*?</a>`).FindString(nav)
	if !strings.Contains(zeta, `data-asks-chip-count>1<`) {
		t.Errorf("the open source's chip does not number its one open ask: %s", zeta)
	}
	if alpha := regexp.MustCompile(`data-asks-chip-key="` + pre + `alpha:one">.*?</a>`).FindString(nav); alpha == "" || strings.Contains(alpha, "data-asks-chip-count") {
		t.Errorf("the done-only source's chip is missing or numbered: %q", alpha)
	}
}
