package pages

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// THE REVIEW'S RANKING (rank: true; review.go, docs/pages.md#review): the
// approved and changed items of each group ranked 1, 2, 3… in one Save.

// rankBlocks is a review with rank of two groups — Module A (a-1 … a-3) and
// Module B (b-1, b-2) — and a markdown block before it.
const rankBlocks = `[
 {"type":"markdown","text":"# Posts"},
 {"type":"review","id":"posts","label":"Posts to rank","rank":true,
  "items":[
   {"id":"a-1","group":"Module A","title":"Tip A1","body":"x"},
   {"id":"a-2","group":"Module A","title":"Tip A2","body":"x"},
   {"id":"a-3","group":"Module A","title":"Tip A3","body":"x"},
   {"id":"b-1","group":"Module B","title":"Tip B1","body":"x"},
   {"id":"b-2","group":"Module B","title":"Tip B2","body":"x"}]}
]`

func mustRank(t *testing.T) []Block {
	t.Helper()
	b, _, err := Parse([]byte(rankBlocks))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return b
}

// refusal is err's sentence, without ErrInvalid's text ("" for no error, and
// the whole text for an error that is not ErrInvalid). Parse's sentence is
// its block's ("block 1 (review): …") with ErrInvalid's text after it.
func refusal(err error) string {
	if err == nil {
		return ""
	}
	if !errors.Is(err, ErrInvalid) {
		return "NOT ErrInvalid: " + err.Error()
	}
	return strings.Replace(err.Error(), ErrInvalid.Error()+": ", "", 1)
}

// TestParseTakesRankOnAReviewOnly: rank parses on a review and is stored;
// every other block refuses it; a review with rank refuses decisions that
// offer neither approve nor change, and a group whose items are not together.
func TestParseTakesRankOnAReviewOnly(t *testing.T) {
	b := mustRank(t)
	if !b[1].Rank {
		t.Fatal("rank was not kept")
	}
	enc, _ := json.Marshal(b[1])
	if !strings.Contains(string(enc), `"rank":true`) {
		t.Errorf("stored without rank: %s", enc)
	}
	// Ungrouped items are one group; a review without groups takes rank.
	if _, _, err := Parse([]byte(`[{"type":"review","id":"r","rank":true,"items":[{"id":"a","title":"A","body":"x"},{"id":"b","title":"B","body":"x"}]}]`)); err != nil {
		t.Errorf("an ungrouped review with rank: %v", err)
	}
	item := func(id, group string) string {
		return `{"id":"` + id + `","group":"` + group + `","title":"T","body":"x"}`
	}
	for _, c := range []struct{ name, blocks, want string }{
		{"rank on a gallery", `[{"type":"gallery","id":"g","rank":true,"items":[{"asset":"` + galRef(1) + `"}]}]`, "block 1 (gallery): a gallery block does not take rank"},
		{"rank on a question", `[{"type":"question","id":"q","label":"Q","rank":true}]`, "block 1 (question): a question block does not take rank"},
		{"rank with drop only", `[{"type":"review","id":"r","rank":true,"decisions":["drop"],"items":[` + item("a", "G") + `]}]`,
			"block 1 (review): rank orders the approved and changed items, so its decisions must offer approve or change"},
		{"a group split in two", `[{"type":"review","id":"r","rank":true,"items":[` + item("a", "A") + "," + item("b", "B") + "," + item("c", "A") + `]}]`,
			`block 1 (review): item 3 (c): with rank, a group's items are together, and group "A" began at item 1 and ended before this one (ranks are per group)`},
		{"the items with no group split in two", `[{"type":"review","id":"r","rank":true,"items":[` + item("a", "") + "," + item("b", "B") + "," + item("c", "") + `]}]`,
			`block 1 (review): item 3 (c): with rank, a group's items are together, and the items with no group began at item 1 and ended before this one (ranks are per group)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Parse([]byte(c.blocks))
			if got := refusal(err); got != c.want {
				t.Fatalf("Parse refused\n  %q\nwant\n  %q", got, c.want)
			}
		})
	}
	// The control: the same split group without rank is taken (two headings).
	if _, _, err := Parse([]byte(`[{"type":"review","id":"r","items":[` + item("a", "A") + "," + item("b", "B") + "," + item("c", "A") + `]}]`)); err != nil {
		t.Errorf("control: a split group without rank was refused: %v", err)
	}
	// And approve alone, or change alone, is enough to rank.
	for _, d := range []string{`["approve"]`, `["change","drop"]`} {
		if _, _, err := Parse([]byte(`[{"type":"review","id":"r","rank":true,"decisions":` + d + `,"items":[` + item("a", "G") + `]}]`)); err != nil {
			t.Errorf("rank with decisions %s: %v", d, err)
		}
	}
}

// TestCheckSubmitTakesRanksPerGroup: each group's ranks are its own — both
// groups have a 1 — a Change is ranked as an Approve is, an approved item may
// stay unranked, and the Save is stored with its ranks in the items' order.
func TestCheckSubmitTakesRanksPerGroup(t *testing.T) {
	blocks := mustRank(t)
	got, err := CheckSubmit(blocks, "posts", json.RawMessage(`{"decisions":[
	 {"id":"b-2","decision":"approve","rank":1},
	 {"id":"a-3","decision":"approve","rank":1},
	 {"id":"a-1","decision":"change","note":"shorter","rank":2},
	 {"id":"a-2","decision":"approve"},
	 {"id":"b-1","decision":"drop"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"decisions":[{"id":"a-1","decision":"change","note":"shorter","rank":2},{"id":"a-2","decision":"approve"},` +
		`{"id":"a-3","decision":"approve","rank":1},{"id":"b-1","decision":"drop"},{"id":"b-2","decision":"approve","rank":1}]}`
	if string(got) != want {
		t.Errorf("stored\n  %s\nwant\n  %s", got, want)
	}
	if tally := ReviewTally(got); tally != "3 approved, 1 to change, 1 dropped, 3 ranked" {
		t.Errorf("tally %q", tally)
	}
	// Ranking is optional: a Save with no rank at all is taken.
	if _, err := CheckSubmit(blocks, "posts", json.RawMessage(`{"decisions":[{"id":"a-1","decision":"approve"}]}`)); err != nil {
		t.Errorf("an unranked Save of a review with rank: %v", err)
	}
	// A null rank is no rank.
	if _, err := CheckSubmit(blocks, "posts", json.RawMessage(`{"decisions":[{"id":"a-1","decision":"approve","rank":null}]}`)); err != nil {
		t.Errorf("a null rank: %v", err)
	}
}

// TestCheckSubmitRefusesABadRank: each refusal of a rank, as its sentence.
func TestCheckSubmitRefusesABadRank(t *testing.T) {
	blocks := mustRank(t)
	plain := mustRank(t)
	plain[1].Rank = false
	ungrouped, _, err := Parse([]byte(`[{"type":"review","id":"posts","rank":true,"items":[{"id":"a","title":"A","body":"x"},{"id":"b","title":"B","body":"x"}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	ap := func(id string, rank string) string {
		return `{"id":"` + id + `","decision":"approve","rank":` + rank + `}`
	}
	for _, c := range []struct {
		name   string
		blocks []Block
		ds     string
		want   string
	}{
		{"a rank without rank", plain, ap("a-1", "1"), `item "a-1": this review does not rank its items (its block has no rank: true), so a decision takes no rank`},
		{"a rank on a drop", blocks, `{"id":"a-1","decision":"drop","rank":1}`, `item "a-1": a dropped item takes no rank; only an approved or changed item is ranked`},
		{"a gap", blocks, ap("a-1", "1") + "," + ap("a-2", "3"), `group "Module A": 2 items are ranked, so their ranks are 1 to 2 with no gap, and 2 is missing`},
		{"no 1", blocks, ap("a-1", "2"), `group "Module A": one item is ranked, so its rank is 1`},
		{"a duplicate", blocks, ap("a-1", "1") + "," + ap("a-2", "1"), `group "Module A": rank 1 is given twice (items "a-1" and "a-2"); each place in a group is given once`},
		// Per group: Module A's 1 and 2 do not make Module B's lone 3 whole,
		// nor its lone 2.
		{"ranks numbered across groups", blocks, ap("a-1", "1") + "," + ap("a-2", "2") + "," + ap("b-1", "3"),
			`group "Module B": one item is ranked, so its rank is 1`},
		{"a gap in the second group only", blocks, ap("a-1", "1") + "," + ap("b-1", "2"),
			`group "Module B": one item is ranked, so its rank is 1`},
		{"a gap among the items with no group", ungrouped, ap("a", "1") + "," + ap("b", "3"),
			`the items with no group: 2 items are ranked, so their ranks are 1 to 2 with no gap, and 2 is missing`},
		{"a zero", blocks, ap("a-1", "0"), `item "a-1": a rank is a whole number from 1, the item's place in its group`},
		{"a negative", blocks, ap("a-1", "-1"), `item "a-1": a rank is a whole number from 1, the item's place in its group`},
		{"a fraction", blocks, ap("a-1", "1.5"), `item "a-1": a rank is a whole number from 1, the item's place in its group`},
		{"a string", blocks, ap("a-1", `"1"`), `item "a-1": a rank is a whole number from 1, the item's place in its group`},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := CheckSubmit(c.blocks, "posts", json.RawMessage(`{"decisions":[`+c.ds+`]}`))
			if got := refusal(err); got != c.want {
				t.Fatalf("CheckSubmit refused\n  %q\nwant\n  %q", got, c.want)
			}
		})
	}
	// The controls: the same ranks made whole are taken — per group, and
	// across both — so each refusal above is its own rule's.
	for _, ds := range []string{
		ap("a-1", "1") + "," + ap("a-2", "2"),
		ap("a-1", "1") + "," + ap("a-2", "2") + "," + ap("b-1", "1"),
		ap("a-1", "2") + "," + ap("a-2", "1") + "," + ap("a-3", "3") + "," + ap("b-1", "2") + "," + ap("b-2", "1"),
	} {
		if _, err := CheckSubmit(blocks, "posts", json.RawMessage(`{"decisions":[`+ds+`]}`)); err != nil {
			t.Errorf("control %s: %v", ds, err)
		}
	}
}

// TestARankedReviewsCardShowsEachGroupsOrder: the owner's card lists each
// group's ranked items in their rank order — not the items' — a Change's
// among them, after the Changes; what was approved and not ranked follows.
func TestARankedReviewsCardShowsEachGroupsOrder(t *testing.T) {
	blocks := mustRank(t)
	data, err := CheckSubmit(blocks, "posts", json.RawMessage(`{"decisions":[
	 {"id":"a-1","decision":"approve","rank":3},{"id":"a-2","decision":"change","note":"shorter","rank":1},{"id":"a-3","decision":"approve","rank":2},
	 {"id":"b-1","decision":"approve"},{"id":"b-2","decision":"approve","rank":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	a := DescribeAnswer(blocks, "posts", data)
	want := []AnswerLine{
		{Label: "Decided", Value: "4 approved, 1 to change, 4 ranked"},
		{Label: "Change: Tip A2", Value: "shorter"},
		{Label: "Ranked: Module A", Value: "1. Tip A2, 2. Tip A3, 3. Tip A1"},
		{Label: "Ranked: Module B", Value: "1. Tip B2"},
		{Label: "Approved, not ranked", Value: "Tip B1"},
	}
	if a.Heading != "Posts to rank" || fmt.Sprint(a.Lines) != fmt.Sprint(want) {
		t.Errorf("the card is\n  %q %+v\nwant\n  %+v", a.Heading, a.Lines, want)
	}
	// Without ranks, a review with rank reads as any review's card.
	data, _ = CheckSubmit(blocks, "posts", json.RawMessage(`{"decisions":[{"id":"a-1","decision":"approve"}]}`))
	if got := fmt.Sprint(DescribeAnswer(blocks, "posts", data).Lines); got != fmt.Sprint([]AnswerLine{{Label: "Decided", Value: "1 approved"}, {Label: "Approved", Value: "Tip A1"}}) {
		t.Errorf("an unranked Save's card: %s", got)
	}
}

// TestARankedReviewsCardKeepsItsBudget: the round-1 audit's measured review
// (auditReview: 50 items, 20 Changes with 300-character notes, 10 Drops, 20
// Approvals) with rank, every Change and Approval ranked in two groups, is
// still whole on the card — every note, every drop, every ranked title —
// within maxReviewAnswerBudget, Dropped still right after the tally.
func TestARankedReviewsCardKeepsItsBudget(t *testing.T) {
	blocks, data, notes, dropped := auditReview(t)
	b := &blocks[0]
	b.Rank = true
	for i := range b.Items {
		b.Items[i].Group = "Module A"
		if i >= 25 {
			b.Items[i].Group = "Module B"
		}
	}
	var in struct {
		Decisions []ReviewDecision `json:"decisions"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		t.Fatal(err)
	}
	next := map[string]int{}
	var ranked []string
	for i := range in.Decisions {
		d := &in.Decisions[i]
		if d.Decision == DecisionDrop {
			continue
		}
		it, _ := Find(blocks, "posts")
		var g, title string
		for _, x := range it.Items {
			if x.ID == d.ID {
				g, title = x.Group, x.Title
			}
		}
		next[g]++
		d.Rank = next[g]
		ranked = append(ranked, fmt.Sprintf("%d. %s", d.Rank, title))
	}
	data, err := CheckSubmit(blocks, "posts", mustJSON(t, in))
	if err != nil {
		t.Fatal(err)
	}
	a, cut := describeReview(*b, data, false)
	text := linesText(a)
	if cut || strings.Contains(text, moreSuffix) {
		t.Fatalf("the card is cut: …%s", text[len(text)-200:])
	}
	for _, want := range append(append(append([]string{}, notes...), dropped...), ranked...) {
		if !strings.Contains(text, want) {
			t.Errorf("the card lost %q", want)
		}
	}
	used := 0
	for _, l := range a.Lines {
		used += len([]rune(l.Label)) + len([]rune(l.Value))
	}
	t.Logf("the ranked card draws %d runes of its %d budget", used, maxReviewAnswerBudget)
	if used > maxReviewAnswerBudget {
		t.Errorf("the card draws %d runes, past its budget %d", used, maxReviewAnswerBudget)
	}
	if a.Lines[1].Label != "Dropped" {
		t.Errorf("Dropped is not the line after the tally: %+v", a.Lines[1])
	}
}

// TestAReviewWithRankIsScriptFree: rank is the review's own markup and the
// SDK's script, so a version of a review with rank and markdown counts as
// having no html block, its markup carries no script, and the owner's view
// draws no "Send as you?" bar.
func TestAReviewWithRankIsScriptFree(t *testing.T) {
	blocks := mustRank(t)
	if HasHTML(blocks) {
		t.Fatal("a version of a review with rank and markdown counts as having an html block")
	}
	markup := contentBlocks(t, Content(Version{Title: "x", Version: 1, Blocks: blocks}, RenderOptions{}))
	if !strings.Contains(markup, `data-muster-rank `) {
		t.Fatalf("the markup has no rank badge, so this test sees nothing: %s", markup)
	}
	if strings.Contains(strings.ToLower(markup), "<script") || regexp.MustCompile(`(?i)\son[a-z]+=`).MatchString(markup) {
		t.Errorf("the ranked review's markup carries a script of its own: %s", markup)
	}
	shell := Shell(ShellView{Title: "x", FrameSrc: "/c", Base: "/pages/7/versions/1", Nonce: "N", Owner: &OwnerChrome{Version: 1, ScriptFree: !HasHTML(blocks)}})
	i := strings.Index(shell, "<script nonce=")
	if strings.Contains(shell[:i], "data-send-confirm") || strings.Contains(shell[i:], ",CONFIRM=true,") {
		t.Error("the owner's view of a review with rank draws the Send as you? bar")
	}
}

// TestARankedReviewIsDrawn: with rank, each item has its badge before its
// title (disabled, "–", until it is approved or changed), each group's
// heading its count and Clear ranking — the items with no group too, under a
// heading with no title — and the section says so; without rank, none of it.
func TestARankedReviewIsDrawn(t *testing.T) {
	evil := `<b>`
	v := Version{Title: "x", Version: 1, Blocks: []Block{{Type: BlockReview, ID: "rv", Rank: true, Items: []GalleryItem{
		{ID: "a", Title: "T " + evil, Body: &ReviewBody{Text: "x"}},
		{ID: "b", Group: "G " + evil, Title: "Two", Body: &ReviewBody{Text: "x"}},
	}}}}
	markup := contentBlocks(t, Content(v, RenderOptions{}))
	if strings.Contains(markup, evil) {
		t.Errorf("an author's markup came through unescaped: %s", markup)
	}
	for _, want := range []string{
		`data-muster-decisions="approve change drop" data-muster-rank aria-label="Review">`,
		// The items with no group: a heading of the count and Clear only.
		`<div class="mp-review-ghead"><span class="mp-review-rankcount" data-muster-rank-count="1">None to rank yet</span>` +
			`<button type="button" class="mp-secondary" data-muster-rank-clear="1" aria-label="Clear ranking" disabled>Clear ranking</button></div>`,
		`<li class="mp-review-item" data-muster-item="0" data-muster-id="a" data-muster-name="T &lt;b&gt;"><div class="mp-review-head">` +
			`<button type="button" class="mp-review-rank" data-muster-rank aria-pressed="false" aria-label="Rank T &lt;b&gt;: approve or change it first" disabled>–</button>` +
			`<button type="button" class="mp-review-toggle" aria-expanded="false" aria-controls="rv-b0"><span class="mp-review-title">T &lt;b&gt;</span><span class="mp-review-said" data-muster-said></span></button></div>`,
		`<div class="mp-review-ghead"><h3 class="mp-review-group" id="rv-g2">G &lt;b&gt;</h3><button type="button" class="mp-secondary" data-muster-approve-group="2" aria-label="Approve all remaining in G &lt;b&gt;">Approve all remaining</button>` +
			`<span class="mp-review-rankcount" data-muster-rank-count="2">None to rank yet</span>` +
			`<button type="button" class="mp-secondary" data-muster-rank-clear="2" aria-label="Clear ranking in G &lt;b&gt;" disabled>Clear ranking</button></div>`,
	} {
		if !strings.Contains(markup, want) {
			t.Errorf("the ranked review lacks\n  %s\nin\n  %s", want, markup)
		}
	}
	v.Blocks[0].Rank = false
	plain := contentBlocks(t, Content(v, RenderOptions{}))
	for _, not := range []string{"data-muster-rank", "mp-review-head", "mp-review-rankcount"} {
		if strings.Contains(plain, not) {
			t.Errorf("a review without rank draws %s: %s", not, plain)
		}
	}
	// Without rank, the items with no group have no heading at all.
	if strings.Count(plain, `class="mp-review-ghead"`) != 1 {
		t.Errorf("a review without rank draws a heading for its ungrouped items: %s", plain)
	}
}

// TestARankedReviewsKeepFitsItsBound: the shell keeps a review's unsaved
// state as {d, n, r, s, l, h} (decisions, notes, ranks, saved starts, what an
// unsaved start was read beside, the saved hash), refused
// past MaxReviewSubmitBytes characters of JSON. The largest a page keeps
// of printable text with ranks — 200 items with 64-character ids, every one
// a Change ranked in one group (1 to 200) with a 2000-character note of the
// printable character JSON writes widest (", two characters) — fits it. A
// control character escapes to six and can pass it; that keep fails safe
// ("not kept", Save still sends). The shape is pinned to the script's own keep, so a
// field added there fails here until this bound is measured again.
func TestARankedReviewsKeepFitsItsBound(t *testing.T) {
	doc := Content(Version{Title: "x", Version: 1, Blocks: mustRank(t)}, RenderOptions{})
	if !strings.Contains(doc, `send("keep",key,{d:d,n:m,r:r,s:v,l:l,h:savedSig},`) {
		t.Fatal("the review's keep is not {d, n, r, s, l, h}: measure its bound again for its new shape")
	}
	d, n, r := map[string]string{}, map[string]string{}, map[string]int{}
	for i := range MaxReviewItems {
		id := fmt.Sprintf("i%063d", i)
		d[id], n[id], r[id] = DecisionChange, strings.Repeat(`"`, MaxReviewNoteRunes), MaxReviewItems-i
	}
	kept, err := json.Marshal(map[string]any{"d": d, "n": n, "r": r, "s": r, "l": d, "h": "4294967295"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the largest printable ranked keep: %d characters; the bound is %d", len(kept), MaxReviewSubmitBytes)
	if len(kept) > MaxReviewSubmitBytes {
		t.Errorf("the largest printable ranked keep is %d characters, past the shell's per-key bound %d", len(kept), MaxReviewSubmitBytes)
	}
}
