package pages

import (
	"fmt"
	"strings"
	"testing"
)

// TestABigReviewIsCutAndWholeElsewhere: a review past its card's budget
// (200 items, a Change with a 2000-rune note every third) is cut on the card,
// which says so (DescribeAnswerCut), and DescribeAnswerWhole — the owner's
// view of the one response — holds every note and every dropped and approved
// title. The 50-item review is not cut.
func TestABigReviewIsCutAndWholeElsewhere(t *testing.T) {
	items := make([]GalleryItem, MaxReviewItems)
	var ds []ReviewDecision
	for i := range items {
		id := fmt.Sprintf("i-%03d", i)
		items[i] = GalleryItem{ID: id, Title: fmt.Sprintf("Item %03d", i), Body: &ReviewBody{Text: "x"}}
		d := ReviewDecision{ID: id, Decision: []string{DecisionChange, DecisionDrop, DecisionApprove}[i%3]}
		if d.Decision == DecisionChange {
			d.Note = fmt.Sprintf("note %03d ", i) + strings.Repeat("n", MaxReviewNoteRunes-9)
		}
		ds = append(ds, d)
	}
	blocks, _, err := Validate([]Block{{Type: BlockReview, ID: "posts", Items: items}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := CheckSubmit(blocks, "posts", mustJSON(t, map[string]any{"decisions": ds}))
	if err != nil {
		t.Fatal(err)
	}
	card, cut := DescribeAnswerCut(blocks, "posts", data)
	if !cut || !strings.Contains(linesText(card), moreSuffix) {
		t.Fatal("a 200-item review with long notes is not cut on its card")
	}
	text := linesText(DescribeAnswerWhole(blocks, "posts", data))
	if strings.Contains(text, moreSuffix) {
		t.Error("the whole view is cut")
	}
	for i, d := range ds {
		want := fmt.Sprintf("Item %03d", i)
		if d.Decision == DecisionChange {
			want = d.Note
		}
		if !strings.Contains(text, want) {
			t.Errorf("the whole view lacks item %d (%s)", i, d.Decision)
		}
	}
	small, sdata, _, _ := auditReview(t)
	if _, cut := DescribeAnswerCut(small, "posts", sdata); cut {
		t.Error("the 50-item review is cut")
	}
}
