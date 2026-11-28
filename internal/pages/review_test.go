package pages

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// reviewBlocks is a page of a markdown block and one review: two groups, two
// variants, one item whose body is one string for both, and one with a meta
// line.
const reviewBlocks = `[
 {"type":"markdown","text":"# Posts\nDecide each one."},
 {"type":"review","id":"posts","label":"Posts to approve","variants":["ES","EN"],"required":true,"submit_label":"Save decisions",
  "items":[
   {"id":"tip-1","group":"Module A","title":"Tip 1","body":{"ES":"Uno *es*","EN":"One *en*"},"meta":"Source: notes"},
   {"id":"tip-2","group":"Module A","title":"Tip 2","body":"Same in both"},
   {"id":"tip-3","group":"Module B","title":"Tip 3","body":{"EN":"Three en","ES":"Tres es"}}]}
]`

func mustReview(t *testing.T) []Block {
	t.Helper()
	b, _, err := Parse([]byte(reviewBlocks))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return b
}

// TestParseAcceptsAReview: a review parses, and each body is stored as it
// was written — a string as a string, an object of variants as an object —
// and reads back per variant (a string body the same in every one).
func TestParseAcceptsAReview(t *testing.T) {
	blocks := mustReview(t)
	r := blocks[1]
	if r.Type != BlockReview || len(r.Items) != 3 || strings.Join(r.Variants, ",") != "ES,EN" || !r.Required {
		t.Fatalf("parsed %+v", r)
	}
	if got := strings.Join(r.ReviewDecisions(), ","); got != "approve,change,drop" {
		t.Errorf("a review without decisions offers %q, want all three", got)
	}
	one, two := r.Items[0].Body, r.Items[1].Body
	if one.For("ES") != "Uno *es*" || one.For("EN") != "One *en*" {
		t.Errorf("an object body reads %q / %q", one.For("ES"), one.For("EN"))
	}
	if two.For("ES") != "Same in both" || two.For("EN") != "Same in both" || two.Variants != nil {
		t.Errorf("a string body reads %q / %q (variants %v)", two.For("ES"), two.For("EN"), two.Variants)
	}
	enc, _ := json.Marshal(r.Items)
	for _, want := range []string{`"body":{"EN":"One *en*","ES":"Uno *es*"}`, `"body":"Same in both"`, `"meta":"Source: notes"`} {
		if !strings.Contains(string(enc), want) {
			t.Errorf("stored items lack %s: %s", want, enc)
		}
	}
	if strings.Contains(string(enc), `"asset"`) {
		t.Errorf("a review's items are stored with a gallery's asset field: %s", enc)
	}
	// Round trip: what was stored parses again to the same blocks.
	again, err := json.Marshal(blocks)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Parse(again); err != nil {
		t.Fatalf("the stored blocks do not parse again: %v", err)
	}
	// decisions narrows the set, in button order whatever order it is given.
	b, _, err := Parse([]byte(`[{"type":"review","id":"r","decisions":["drop","approve"],"items":[{"id":"a","title":"A","body":"x"}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(b[0].ReviewDecisions(), ","); got != "approve,drop" {
		t.Errorf("decisions [drop, approve] offers %q", got)
	}
}

// TestParseRefusesABadReview: each refusal names its mistake.
func TestParseRefusesABadReview(t *testing.T) {
	item := func(id string) string { return `{"id":"` + id + `","title":"T","body":"x"}` }
	many := make([]string, MaxReviewItems+1)
	for i := range many {
		many[i] = item(fmt.Sprintf("i%d", i))
	}
	review := func(extra, items string) string {
		return `[{"type":"review","id":"r"` + extra + `,"items":[` + items + `]}]`
	}
	for _, c := range []struct{ name, blocks, want string }{
		{"no items", review("", ""), "needs items"},
		{"too many items", review("", strings.Join(many, ",")), "at most 200 items (this one has 201)"},
		{"a duplicate item id", review("", item("a")+","+item("b")+","+item("A")), `id "A" is used twice (item 1 has it)`},
		{"a bad item id", review("", item("1a")), "must be a letter"},
		{"no item id", review("", `{"title":"T","body":"x"}`), "item 1 needs an id"},
		{"no title", review("", `{"id":"a","body":"x"}`), "needs a title"},
		{"a title too long", review("", `{"id":"a","title":"`+strings.Repeat("t", MaxReviewTitleRunes+1)+`","body":"x"}`), "the title is longer than 200 characters"},
		{"a two-line title", review("", `{"id":"a","title":"one\ntwo","body":"x"}`), "the title is one line"},
		{"no body", review("", `{"id":"a","title":"T"}`), "needs a body"},
		{"an empty body", review("", `{"id":"a","title":"T","body":"  "}`), "the body is empty"},
		{"a body that is a number", review("", `{"id":"a","title":"T","body":3}`), "markdown (a string), or an object"},
		{"an unknown variant key", review(`,"variants":["ES","EN"]`, `{"id":"a","title":"T","body":{"ES":"x","EN":"y","FR":"z"}}`), `variant "FR", which is not one of the block's variants`},
		{"a missing variant", review(`,"variants":["ES","EN"]`, `{"id":"a","title":"T","body":{"ES":"x"}}`), `the body has no "EN"`},
		{"an object body without variants", review("", `{"id":"a","title":"T","body":{"ES":"x"}}`), "the block has no variants"},
		{"one variant", review(`,"variants":["ES"]`, item("a")), "2 to 6 variants"},
		{"seven variants", review(`,"variants":["a","b","c","d","e","f","g"]`, item("a")), "2 to 6 variants"},
		{"a duplicate variant", review(`,"variants":["ES","ES"]`, item("a")), `variant "ES" is listed twice`},
		{"an unknown decision", review(`,"decisions":["approve","maybe"]`, item("a")), `decision "maybe" is not approve, change or drop`},
		{"a duplicate decision", review(`,"decisions":["drop","drop"]`, item("a")), `decision "drop" is listed twice`},
		{"a gallery's field on an item", review("", `{"id":"a","title":"T","body":"x","asset":"`+galRef(1)+`"}`), "asset and caption are a gallery's"},
		{"a review's field on a gallery item", `[{"type":"gallery","id":"g","items":[{"asset":"` + galRef(1) + `","title":"T"}]}]`, "id, title, body and meta are a review's"},
		{"a field the review does not take", review(`,"layout":"rows"`, item("a")), "does not take layout"},
		{"variants on another block", `[{"type":"approval","id":"a","label":"x","variants":["ES","EN"]}]`, "does not take variants"},
		{"an unknown item field", review("", `{"id":"a","title":"T","body":"x","colour":"red"}`), "colour"},
		{"a body over a markdown block", review("", `{"id":"a","title":"T","body":"`+strings.Repeat("b", MaxMarkdownBytes+1)+`"}`), "holds at most 64 KiB"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Parse([]byte(c.blocks))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse = %v, want ErrInvalid containing %q", err, c.want)
			}
		})
	}
}

// reviewPost is a realistic post of ~size bytes: a hook and numbered slides.
func reviewPost(lang string, n, size int) string {
	var b strings.Builder
	b.WriteString("**Hook " + lang + " " + fmt.Sprint(n) + ":** a line that stops the scroll.\n\n")
	for s := 1; b.Len() < size; s++ {
		fmt.Fprintf(&b, "%d. Slide %d in %s: one short step a beginner can follow at home today.\n", s, s, lang)
	}
	return b.String()
}

// realisticReview is MaxReviewItems items at a real page's density: each a
// post of ~perVariant bytes in two variants (a real page measured ~0.5-0.8 KB
// per bilingual item; ~500 bytes a variant is ~1 KB an item), with a group, a
// title and a source line.
func realisticReview(perVariant int) []Block {
	items := make([]GalleryItem, MaxReviewItems)
	for i := range items {
		items[i] = GalleryItem{ID: fmt.Sprintf("item-%03d", i), Group: fmt.Sprintf("Module %c · Topic for beginners", 'A'+i/16),
			Title: fmt.Sprintf("Tip %d: your first routine in five steps", i+1),
			Body:  &ReviewBody{Variants: map[string]string{"ES": reviewPost("ES", i, perVariant), "EN": reviewPost("EN", i, perVariant)}},
			Meta:  "Source: notes, part " + fmt.Sprint(i%12+1)}
	}
	return []Block{{Type: BlockReview, ID: "posts", Label: "200 posts", Variants: []string{"ES", "EN"}, Items: items}}
}

// TestARealisticReviewFitsAVersion: a review of MaxReviewItems items at a
// real page's density (~1 KB an item across two variants) fits
// MaxVersionBytes with headroom — at most three quarters of it. The boundary:
// the same 200 items written three times as long pass the cap and are
// refused with a sentence that names it.
func TestARealisticReviewFitsAVersion(t *testing.T) {
	_, size, err := Validate(realisticReview(500))
	if err != nil {
		t.Fatalf("the realistic review is refused: %v", err)
	}
	t.Logf("200 items × ~500 bytes × 2 variants: %d bytes as stored (%d KiB of %d KiB)", size, size>>10, MaxVersionBytes>>10)
	if size > MaxVersionBytes*3/4 {
		t.Errorf("the realistic review is %d bytes: more than three quarters of MaxVersionBytes %d", size, MaxVersionBytes)
	}
	_, _, err = Validate(realisticReview(1500))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "KiB; a version holds at most 512 KiB") {
		t.Errorf("200 items × ~1.5 KB × 2 variants: %v, want the refusal naming the 512 KiB cap", err)
	} else {
		t.Logf("the boundary is refused: %v", err)
	}
}

func reviewSubmit(t *testing.T, blocks []Block, data string) (string, error) {
	t.Helper()
	out, err := CheckSubmit(blocks, "posts", json.RawMessage(data))
	return string(out), err
}

// TestCheckSubmitStoresAReviewsDecisions: stored in the block's item order,
// a note trimmed, only the items decided.
func TestCheckSubmitStoresAReviewsDecisions(t *testing.T) {
	blocks := mustReview(t)
	blocks[1].Required = false
	got, err := reviewSubmit(t, blocks, `{"decisions":[{"id":"tip-3","decision":"drop"},{"id":"tip-1","decision":"change","note":"  shorter hook  "}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"decisions":[{"id":"tip-1","decision":"change","note":"shorter hook"},{"id":"tip-3","decision":"drop"}]}`; got != want {
		t.Errorf("stored %s, want %s", got, want)
	}
	if tally := ReviewTally([]byte(got)); tally != "1 to change, 1 dropped" {
		t.Errorf("tally %q", tally)
	}
	a := DescribeAnswer(blocks, "posts", []byte(got))
	if a.Heading != "Posts to approve" || len(a.Lines) != 3 || a.Lines[0].Value != "1 to change, 1 dropped" ||
		a.Lines[1] != (AnswerLine{Label: "Dropped", Value: "Tip 3"}) || a.Lines[2] != (AnswerLine{Label: "Change: Tip 1", Value: "shorter hook"}) {
		t.Errorf("described as %+v", a)
	}
}

// TestCheckSubmitRefusesWhatAReviewDoesNotSend: each refusal of a review's
// submit, named. checkReviewDecisions is what each one tests.
func TestCheckSubmitRefusesWhatAReviewDoesNotSend(t *testing.T) {
	blocks := mustReview(t)
	open := mustReview(t)
	open[1].Required = false
	narrow := mustReview(t)
	narrow[1].Required, narrow[1].Decisions = false, []string{DecisionApprove, DecisionChange}
	all := `{"id":"tip-1","decision":"approve"},{"id":"tip-2","decision":"approve"},{"id":"tip-3","decision":"approve"}`
	for _, c := range []struct {
		name   string
		blocks []Block
		data   string
		want   string
	}{
		{"an unknown id", open, `{"decisions":[{"id":"tip-9","decision":"approve"}]}`, `"tip-9" is not an item of this review`},
		{"a duplicate", open, `{"decisions":[{"id":"tip-1","decision":"approve"},{"id":"tip-1","decision":"drop"}]}`, `item "tip-1" is decided twice`},
		{"a change without a note", open, `{"decisions":[{"id":"tip-1","decision":"change"}]}`, `a change needs a note`},
		{"a change with a blank note", open, `{"decisions":[{"id":"tip-1","decision":"change","note":"   "}]}`, `a change needs a note`},
		{"an invalid decision", open, `{"decisions":[{"id":"tip-1","decision":"maybe"}]}`, `the decision is approve, change or drop`},
		{"a decision the block does not offer", narrow, `{"decisions":[{"id":"tip-1","decision":"drop"}]}`, `the decision is approve or change`},
		{"a note on an approval", open, `{"decisions":[{"id":"tip-1","decision":"approve","note":"nice"}]}`, `only a change takes a note`},
		{"a note too long", open, `{"decisions":[{"id":"tip-1","decision":"change","note":"` + strings.Repeat("n", MaxReviewNoteRunes+1) + `"}]}`, `longer than 2000 characters`},
		{"nothing decided", open, `{"decisions":[]}`, `decide at least one item`},
		{"required, not all decided", blocks, `{"decisions":[{"id":"tip-1","decision":"approve"}]}`, `every item must be decided: 1 of 3 are`},
		{"an unknown field", open, `{"decisions":[{"id":"tip-1","decision":"approve","why":"x"}]}`, `a review sends {decisions`},
		{"not the shape", open, `{"picks":[]}`, `a review sends {decisions`},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := reviewSubmit(t, c.blocks, c.data)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("CheckSubmit = %v, want ErrInvalid containing %q", err, c.want)
			}
		})
	}
	// The controls: a required review with every item decided is taken, and
	// a note at the bound is.
	if _, err := reviewSubmit(t, blocks, `{"decisions":[`+all+`]}`); err != nil {
		t.Errorf("control: every item decided was refused: %v", err)
	}
	if _, err := reviewSubmit(t, open, `{"decisions":[{"id":"tip-1","decision":"change","note":"`+strings.Repeat("é", MaxReviewNoteRunes)+`"}]}`); err != nil {
		t.Errorf("control: a note of %d letters was refused: %v", MaxReviewNoteRunes, err)
	}
}

// TestTheLargestReviewSubmitFitsItsCap is the measurement
// MaxReviewSubmitBytes was derived from: 200 items with 64-character ids,
// every one a Change with a 2000-rune note — of three-byte runes (CJK), the
// widest a note typed in the page runs, and of two-byte letters — and, in a
// review with rank, every one ranked in its one group (1 to 200, the widest
// ranks). Each passes MaxSubmitBytes many times over, fits the review's cap,
// and is taken; every other component still keeps MaxSubmitBytes.
func TestTheLargestReviewSubmitFitsItsCap(t *testing.T) {
	items := make([]GalleryItem, MaxReviewItems)
	for i := range items {
		items[i] = GalleryItem{ID: fmt.Sprintf("i%063d", i), Title: "T", Body: &ReviewBody{Text: "x"}}
	}
	blocks, _, err := Validate([]Block{{Type: BlockReview, ID: "posts", Rank: true, Items: items}, {Type: BlockQuestion, ID: "q", Label: "Q"}})
	if err != nil {
		t.Fatal(err)
	}
	worst := func(letter string) []byte {
		ds := make([]ReviewDecision, MaxReviewItems)
		for i := range ds {
			ds[i] = ReviewDecision{ID: items[i].ID, Decision: DecisionChange, Note: strings.Repeat(letter, MaxReviewNoteRunes), Rank: MaxReviewItems - i}
		}
		data, _ := json.Marshal(map[string]any{"decisions": ds})
		return data
	}
	// The bound as a literal (pinned, not derived here): 1216 KiB, the
	// three-byte worst case rounded up to 64 KiB.
	if MaxReviewSubmitBytes != 1245184 || MaxReviewItems != 200 {
		t.Errorf("MaxReviewSubmitBytes %d (MaxReviewItems %d), want 1245184 (200)", MaxReviewSubmitBytes, MaxReviewItems)
	}
	var data []byte
	for _, c := range []struct{ name, letter string }{{"three-byte runes (CJK)", "漢"}, {"two-byte letters", "é"}} {
		data = worst(c.letter)
		t.Logf("200 Changes of 2000 %s: %d bytes (%d KiB); the cap is %d KiB", c.name, len(data), len(data)>>10, MaxReviewSubmitBytes>>10)
		if len(data) <= MaxSubmitBytes || len(data) > MaxReviewSubmitBytes {
			t.Fatalf("%s: the largest review submit is %d bytes: not between MaxSubmitBytes %d and MaxReviewSubmitBytes %d", c.name, len(data), MaxSubmitBytes, MaxReviewSubmitBytes)
		}
		if _, err := CheckSubmit(blocks, "posts", data); err != nil {
			t.Fatalf("%s: the largest review submit was refused: %v", c.name, err)
		}
	}
	big := `{"answer":"` + strings.Repeat("a", MaxSubmitBytes) + `"}`
	if _, err := CheckSubmit(blocks, "q", json.RawMessage(big)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "larger than 32 KiB") {
		t.Errorf("a question's 32 KiB answer beside a review: %v, want the 32 KiB refusal", err)
	}
	over := append([]byte(nil), data...)
	over = append(over[:len(over)-2], []byte(`,`+strings.Repeat(" ", MaxReviewSubmitBytes)+`]}`)...)
	if _, err := CheckSubmit(blocks, "posts", over); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "larger than 1216 KiB") {
		t.Errorf("a review submit over its cap: %v", err)
	}
}

// TestAReviewAndMarkdownVersionIsScriptFree: a review is muster's own
// component, not an html block — so a version of a review and markdown runs
// no script of the page's, and its owner's view gets no "Send as you?" bar.
func TestAReviewAndMarkdownVersionIsScriptFree(t *testing.T) {
	blocks := mustReview(t)
	if HasHTML(blocks) {
		t.Fatal("a version of a review and markdown counts as having an html block")
	}
	markup := contentBlocks(t, Content(Version{Title: "x", Version: 1, Blocks: blocks}, RenderOptions{Markdown: func(s string) string { return "<p>" + s + "</p>" }}))
	if strings.Contains(strings.ToLower(markup), "<script") {
		t.Errorf("the review's markup carries a script of its own: %s", markup)
	}
	// bar is whether the owner's shell for blocks draws the bar (its markup,
	// before the script) and its relay waits for it.
	bar := func(blocks []Block) (bool, bool) {
		shell := Shell(ShellView{Title: "x", FrameSrc: "/c", Base: "/pages/7/versions/1", Nonce: "N", Owner: &OwnerChrome{Version: 1, ScriptFree: !HasHTML(blocks)}})
		i := strings.Index(shell, "<script nonce=")
		return strings.Contains(shell[:i], "data-send-confirm"), strings.Contains(shell[i:], ",CONFIRM=true,")
	}
	if drawn, waits := bar(blocks); drawn || waits {
		t.Errorf("the owner's view of a review and markdown: bar drawn %v, relay waits %v; want neither", drawn, waits)
	}
	// The control: the same review beside an html block keeps it.
	with := append(append([]Block(nil), blocks...), Block{Type: BlockHTML, HTML: "<p>x</p>"})
	if drawn, waits := bar(with); !drawn || !waits {
		t.Errorf("control: a review beside an html block: bar drawn %v, relay waits %v; want both", drawn, waits)
	}
}

// TestAReviewIsDrawnEscaped: every author string escaped; a heading per run
// of a group with its own Approve all; each variant's body (all but the
// first hidden); the decision buttons the block offers; the note with Change.
func TestAReviewIsDrawnEscaped(t *testing.T) {
	evil := `<img src=x onerror=alert(1)>`
	esc := `&lt;img src=x onerror=alert(1)&gt;`
	md := func(s string) string {
		return "<p>" + strings.ReplaceAll(strings.ReplaceAll(s, "<", "&lt;"), ">", "&gt;") + "</p>"
	}
	v := Version{Title: "x", Version: 3, Blocks: []Block{{Type: BlockReview, ID: "rv", Label: "L " + evil, Variants: []string{"ES", "E" + evil}, Required: true,
		Items: []GalleryItem{
			{ID: "a", Group: "G " + evil, Title: "T " + evil, Body: &ReviewBody{Variants: map[string]string{"ES": "uno", "E" + evil: "one " + evil}}, Meta: "M " + evil},
			{ID: "b", Group: "G " + evil, Title: "Two", Body: &ReviewBody{Text: "both"}},
			{ID: "c", Group: "Other", Title: "Three", Body: &ReviewBody{Text: "x"}},
		}}}}
	blocks := contentBlocks(t, Content(v, RenderOptions{Markdown: md}))
	if n := strings.Count(blocks, evil); n != 0 {
		t.Errorf("an agent's markup came through unescaped %d time(s)", n)
	}
	for _, want := range []string{
		`<section class="mp-block mp-review" data-muster-component="rv" data-muster-kind="review" data-muster-items="3" data-muster-decisions="approve change drop" data-muster-required aria-labelledby="rv-l">`,
		`<p class="mp-label" id="rv-l">L ` + esc + `</p>`,
		`<button type="button" class="mp-secondary" data-muster-variant="ES" aria-pressed="true">ES</button><button type="button" class="mp-secondary" data-muster-variant="E` + esc + `" aria-pressed="false">E` + esc + `</button>`,
		`<span data-muster-progress>0 of 3 decided</span><button type="button" class="mp-secondary" data-muster-approve-all>Approve all remaining</button>`,
		`<h3 class="mp-review-group" id="rv-g1">G ` + esc + `</h3><button type="button" class="mp-secondary" data-muster-approve-group="1" aria-label="Approve all remaining in G ` + esc + `">`,
		`<ul class="mp-review-list" role="list" data-muster-group="1"><li class="mp-review-item" data-muster-item="0" data-muster-id="a" data-muster-name="T ` + esc + `">`,
		`<button type="button" class="mp-review-toggle" aria-expanded="false" aria-controls="rv-b0"><span class="mp-review-title">T ` + esc + `</span>`,
		`<div class="mp-review-body" id="rv-b0" hidden><div class="mp-review-text mp-markdown" data-muster-variant-body="ES"><p>uno</p></div>` +
			`<div class="mp-review-text mp-markdown" data-muster-variant-body="E` + esc + `" hidden><p>one ` + esc + `</p></div><div class="mp-review-meta mp-markdown"><p>M ` + esc + `</p></div></div>`,
		`<div class="mp-review-decide" role="group" aria-label="Decide: T ` + esc + `"><button type="button" class="mp-secondary" data-muster-decide="approve" aria-pressed="false">Approve</button>` +
			`<button type="button" class="mp-secondary" data-muster-decide="change" aria-pressed="false">Change</button><button type="button" class="mp-secondary" data-muster-decide="drop" aria-pressed="false">Drop</button></div>`,
		`<div class="mp-review-note" hidden><label for="rv-n0">What should change?</label><textarea id="rv-n0" rows="3" maxlength="2000" data-muster-note></textarea></div>`,
		// A string body: one, under every variant.
		`<div class="mp-review-body" id="rv-b1" hidden><div class="mp-review-text mp-markdown"><p>both</p></div></div>`,
		`</ul><div class="mp-review-ghead"><h3 class="mp-review-group" id="rv-g2">Other</h3>`,
		`<button type="button" data-muster-save aria-keyshortcuts="Control+Enter Meta+Enter">Save decisions</button>` + keysHint,
	} {
		if !strings.Contains(blocks, want) {
			t.Errorf("the review lacks %q\n%s", want, blocks)
		}
	}
	if n := strings.Count(blocks, `<h3 class="mp-review-group"`); n != 2 {
		t.Errorf("%d group headings, want 2 (one per run)", n)
	}
	// A review without approve has no Approve all; without change, no note.
	narrow := contentBlocks(t, Content(Version{Title: "x", Version: 1, Blocks: []Block{{Type: BlockReview, ID: "r", Decisions: []string{DecisionDrop},
		Items: []GalleryItem{{ID: "a", Group: "G", Title: "A", Body: &ReviewBody{Text: "x"}}}}}}, RenderOptions{}))
	if strings.Contains(narrow, "data-muster-approve") || strings.Contains(narrow, "data-muster-note") || strings.Contains(narrow, `data-muster-decide="approve"`) {
		t.Errorf("a drop-only review draws approve or a note: %s", narrow)
	}
}

// TestAReviewsStateIsKeptUnderTheServersKeys: the shell keeps a review's
// decisions under "v<version>:<id>", and the variant under ReviewVariantKey
// only when a review has variants; the SDK carries the review's script and
// styles only with a review.
func TestAReviewsStateIsKeptUnderTheServersKeys(t *testing.T) {
	v := Version{Title: "x", Version: 4, Blocks: mustReview(t)}
	if got := strings.Join(KeepKeys(v), ","); got != "v4:posts,variant" {
		t.Errorf("KeepKeys = %s", got)
	}
	v.Blocks[1].Variants = nil
	for i := range v.Blocks[1].Items {
		v.Blocks[1].Items[i].Body = &ReviewBody{Text: "x"}
	}
	if got := strings.Join(KeepKeys(v), ","); got != "v4:posts" {
		t.Errorf("KeepKeys without variants = %s", got)
	}
	doc := Content(v, RenderOptions{})
	for _, want := range []string{"function revOne(sec){", `var RVER=4,`, ".mp-review-bar{position:sticky", `kind==="gallery"||kind==="review"`} {
		if !strings.Contains(doc, want) {
			t.Errorf("the content lacks %q", want)
		}
	}
	plain := Content(Version{Title: "x", Version: 1, Blocks: []Block{{Type: BlockMarkdown, Text: "x"}}}, RenderOptions{})
	if strings.Contains(plain, "function revOne(") || strings.Contains(plain, ".mp-review-bar") || !strings.Contains(plain, "function rev(){}") {
		t.Error("a version with no review carries the review's script or styles")
	}
	// Every page gets the jump list's script (it draws nothing under three
	// headings).
	if !strings.Contains(plain, `var hs=m.querySelectorAll("section.mp-markdown h2,.mp-review-group");if(hs.length<3)return;`) {
		t.Error("the content lacks the jump list")
	}
}

// TestAReviewsBodiesReferToThePagesAssets: an asset in a review's body (any
// variant) or meta is one the version refers to.
func TestAReviewsBodiesReferToThePagesAssets(t *testing.T) {
	b := []Block{{Type: BlockReview, ID: "r", Variants: []string{"ES", "EN"}, Items: []GalleryItem{
		{ID: "a", Title: "A", Body: &ReviewBody{Variants: map[string]string{"ES": "![x](" + galRef(1) + ")", "EN": "![x](" + galRef(2) + ")"}}, Meta: "![m](" + galRef(3) + ")"},
		{ID: "b", Title: "B", Body: &ReviewBody{Text: "![y](" + galRef(4) + ")"}},
	}}}
	if got, want := strings.Join(AssetRefs(b), ","), strings.Join([]string{assetID(1), assetID(2), assetID(3), assetID(4)}, ","); got != want {
		t.Errorf("AssetRefs = %s, want %s", got, want)
	}
}
