package pages

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// auditReview is the round-1 audit's measured case: 50 items, 20 Changes
// with 300-character notes, 10 Drops and 20 Approvals, every note and title
// distinct.
func auditReview(t *testing.T) ([]Block, []byte, []string, []string) {
	t.Helper()
	items := make([]GalleryItem, 50)
	var ds []ReviewDecision
	var notes, dropped []string
	for i := range items {
		id := fmt.Sprintf("tip-%02d", i)
		items[i] = GalleryItem{ID: id, Title: fmt.Sprintf("Tip %02d: a title of its own", i), Body: &ReviewBody{Text: "x"}}
		switch {
		case i < 20:
			note := fmt.Sprintf("note %02d: ", i) + strings.Repeat("make the hook shorter and the slide clearer ", 7)[:291]
			notes = append(notes, note)
			ds = append(ds, ReviewDecision{ID: id, Decision: DecisionChange, Note: note})
		case i < 30:
			dropped = append(dropped, items[i].Title)
			ds = append(ds, ReviewDecision{ID: id, Decision: DecisionDrop})
		default:
			ds = append(ds, ReviewDecision{ID: id, Decision: DecisionApprove})
		}
	}
	blocks, _, err := Validate([]Block{{Type: BlockReview, ID: "posts", Label: "50 posts", Items: items}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := CheckSubmit(blocks, "posts", mustJSON(t, map[string]any{"decisions": ds}))
	if err != nil {
		t.Fatal(err)
	}
	return blocks, data, notes, dropped
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// linesText is an answer's labels and values, one per line.
func linesText(a Answer) string {
	var all strings.Builder
	for _, l := range a.Lines {
		all.WriteString(l.Label + "\n" + l.Value + "\n")
	}
	return all.String()
}

// TestAReviewsCardKeepsEveryNoteAndDrop (audit round 1, 🟡1): the owner's
// card of the measured review (DescribeAnswer) holds every Change's note and
// every dropped title, Dropped right after the tally. Red before: the card
// was cut at 4096 runes with Dropped last, so 8 notes and the whole Dropped
// list were "9 more not shown here".
func TestAReviewsCardKeepsEveryNoteAndDrop(t *testing.T) {
	blocks, data, notes, dropped := auditReview(t)
	a := DescribeAnswer(blocks, "posts", data)
	text := linesText(a)
	lost := 0
	for _, n := range notes {
		if !strings.Contains(text, n) {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("the card lost %d of %d notes", lost, len(notes))
	}
	for _, d := range dropped {
		if !strings.Contains(text, d) {
			t.Errorf("the card lost a dropped title: %s", d)
		}
	}
	if strings.Contains(text, moreSuffix) {
		t.Errorf("the card is cut: …%s", text[len(text)-120:])
	}
	if len(a.Lines) < 2 || a.Lines[1].Label != "Dropped" {
		t.Errorf("Dropped is not the line after the tally: %+v", a.Lines[:2])
	}
}
