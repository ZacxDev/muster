package api

import (
	"net/url"
	"testing"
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
