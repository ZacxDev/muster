package push

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestAnOptionsOnlyAskOffersItsOptionsAlone: an ask pushed AskOptionsOnly (an
// officer's task's dispatch card) offers exactly an ask_answer per option, by
// index — no suggestion, no inline Answer, no Dismiss — in the payload as
// sent, and still after the fit drops its suggestions. CONTROL, the same
// payload without AskOptionsOnly: every button, Answer and Dismiss included.
func TestAnOptionsOnlyAskOffersItsOptionsAlone(t *testing.T) {
	sent := func(only bool, body string, suggestions ...string) PayloadV2 {
		t.Helper()
		if len(suggestions) == 0 {
			suggestions = []string{strings.Repeat("問", MaxNativeChip)}
		}
		p := Payload{Type: "attention", Title: strings.Repeat("\x01", MaxNativeTitle), Body: body, AskActions: true, AskOptionsOnly: only,
			Ask: &V2Ask{ID: 4711, Options: []string{"Approve and start", "Don't start"}, Suggestions: suggestions}}
		b, err := nativeBody(p)
		if err != nil {
			t.Fatal(err)
		}
		var v PayloadV2
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	ids := func(v PayloadV2) string {
		var out []string
		for _, a := range v.Actions {
			switch {
			case a.Option != nil:
				out = append(out, "option"+string(rune('0'+*a.Option)))
			case a.Suggestion != nil:
				out = append(out, "suggestion")
			case a.Input:
				out = append(out, "input")
			default:
				out = append(out, a.ID)
			}
		}
		return strings.Join(out, ",")
	}
	if got := ids(sent(true, "Task #12: captures")); got != "option0,option1" {
		t.Fatalf("an options-only ask's buttons: %s; want option0,option1", got)
	}
	if got := ids(sent(false, "Task #12: captures")); got != "option0,option1,suggestion,input,ask_dismiss" {
		t.Fatalf("control: an ordinary ask's buttons: %s", got)
	}
	for _, a := range sent(true, "x").Actions {
		if a.ID != ActionAskAnswer || a.Target != "4711" || a.Label != "" {
			t.Fatalf("an options-only button: %+v", a)
		}
	}
	// Too long to keep the suggestions (each character JSON-escaped to six
	// bytes): the refit drops them and keeps the options alone, never Answer
	// and Dismiss back. CONTROL: the same payload without AskOptionsOnly is
	// refit too, and keeps its Answer and Dismiss.
	wide := strings.Repeat("\u2028", MaxNativeChip)
	long := sent(true, strings.Repeat("\x01", MaxNativeBody), wide, wide, wide)
	if len(long.Ask.Suggestions) != 0 {
		t.Fatalf("the fit kept %d suggestions: the payload was not over the cap, so this does not test the refit", len(long.Ask.Suggestions))
	}
	if got := ids(long); got != "option0,option1" {
		t.Fatalf("after the fit: %s; want option0,option1", got)
	}
	if got := ids(sent(false, strings.Repeat("\x01", MaxNativeBody), wide, wide, wide)); got != "option0,option1,input,ask_dismiss" {
		t.Fatalf("control after the fit: %s", got)
	}
}
