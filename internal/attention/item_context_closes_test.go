package attention

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestAnItemContextKeepsTheAnswersThatCloseIt: an escalation's Closes (the
// answers that close the item, e.g. the time cap's "Drop it") survive the
// clean an ask is stored through and its JSON round trip, one line each and
// bounded; without them the card's line under its buttons says every answer
// goes to the officer.
func TestAnItemContextKeepsTheAnswersThatCloseIt(t *testing.T) {
	in := &ItemContext{Officer: "marketing:example", ItemID: 3, Escalated: true,
		Closes: []string{"Drop it", "", "two\nlines", "c", "d", "e"}}
	out, err := in.clean()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var back ItemContext
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	want := []string{"Drop it", "two ⏎ lines", "c", "d"}
	if !reflect.DeepEqual(back.Closes, want) {
		t.Fatalf("Closes after clean + JSON = %q, want %q", back.Closes, want)
	}
}
