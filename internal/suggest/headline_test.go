package suggest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// fakeHeadlineGen answers text (or err) and counts its calls and prompts.
type fakeHeadlineGen struct {
	text    string
	err     error
	calls   int
	prompts []string
}

func (f *fakeHeadlineGen) Headline(_ context.Context, _ int64, prompt string) (HeadlineGeneration, error) {
	f.calls++
	f.prompts = append(f.prompts, prompt)
	return HeadlineGeneration{Text: f.text}, f.err
}

func optedIn(context.Context, int64) bool  { return true }
func optedOut(context.Context, int64) bool { return false }

// TestTheHeadlineKillSwitchMakesNoCall: MUSTER_ASK_HEADLINES=off (Off), an
// owner who has not opted in, and a Headliner with no generator each make NO
// model call and return no text. The positive control — on, opted in — makes
// exactly one call and returns its line.
func TestTheHeadlineKillSwitchMakesNoCall(t *testing.T) {
	gen := &fakeHeadlineGen{text: "Pick the export bucket"}
	on := &Headliner{Gen: gen, OptedIn: optedIn}
	text, out, err := on.Summarize(context.Background(), 1, "Which bucket holds the export?", []string{"old", "new"})
	if err != nil || out != OutcomeGenerated || text != "Pick the export bucket" || gen.calls != 1 || on.CallCount() != 1 {
		t.Fatalf("CONTROL: on and opted in: %q %s %v, %d calls", text, out, err, gen.calls)
	}
	for _, c := range []struct {
		name string
		h    *Headliner
		want Outcome
	}{
		{"the kill switch", &Headliner{Gen: gen, Off: true, OptedIn: optedIn}, OutcomeOff},
		{"not opted in", &Headliner{Gen: gen, OptedIn: optedOut}, OutcomeUserOff},
		{"no consent function", &Headliner{Gen: gen}, OutcomeUserOff},
		{"no generator", &Headliner{OptedIn: optedIn}, OutcomeOff},
		{"nil", nil, OutcomeOff},
	} {
		before := gen.calls
		text, out, err := c.h.Summarize(context.Background(), 1, "Which bucket?", nil)
		if text != "" || out != c.want || err != nil || gen.calls != before {
			t.Errorf("%s: %q %s %v, %d new calls; want no call and %s", c.name, text, out, err, gen.calls-before, c.want)
		}
	}
}

// TestTheHeadlineCapRefusesBeforeTheCall: past the owner's hourly cap no
// call is made (ErrCapped).
func TestTheHeadlineCapRefusesBeforeTheCall(t *testing.T) {
	gen := &fakeHeadlineGen{text: "Line"}
	h := &Headliner{Gen: gen, OptedIn: optedIn, PerOwner: 1}
	if _, out, _ := h.Summarize(context.Background(), 1, "q", nil); out != OutcomeGenerated {
		t.Fatalf("CONTROL: the first call: %s", out)
	}
	if _, out, err := h.Summarize(context.Background(), 1, "q", nil); out != OutcomeFailed || !errors.Is(err, ErrCapped) || gen.calls != 1 {
		t.Fatalf("past the cap: %s %v, %d calls", out, err, gen.calls)
	}
}

// TestAnUnusableSummaryIsNotKept: a line FilterHeadline refuses is no
// summary (ErrNoHeadline), so nothing is stored.
func TestAnUnusableSummaryIsNotKept(t *testing.T) {
	h := &Headliner{Gen: &fakeHeadlineGen{text: "See https://example.test/x"}, OptedIn: optedIn}
	if text, out, err := h.Summarize(context.Background(), 1, "q", nil); text != "" || out != OutcomeFailed || !errors.Is(err, ErrNoHeadline) {
		t.Fatalf("%q %s %v", text, out, err)
	}
}

// TestFilterHeadline pins what is kept of a model's line.
func TestFilterHeadline(t *testing.T) {
	for in, want := range map[string]string{
		"Pick the export bucket":                     "Pick the export bucket",
		"  Summary: Pick the\nexport   bucket ":      "Pick the export bucket",
		`"Pick the export bucket"`:                   "Pick the export bucket",
		"Approve \u202ethe deploy":                   "Approve \uFFFDthe deploy",
		strings.Repeat("w", 100):                     strings.Repeat("w", 79) + "…",
		"Open https://example.test to decide":        "",
		"Pick one. Options: old · new":               "",
		"Run ```rm -rf``` now?":                      "",
		"Use ghp_0123abcd9 for the mirror":           "",
		"":                                           "",
		"Deploy to www.example.test or stay?":        "",
		"<b>Pick</b> the bucket — escaped elsewhere": "<b>Pick</b> the bucket — escaped elsewhere",
	} {
		if got := FilterHeadline(in); got != want {
			t.Errorf("FilterHeadline(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestTheHeadlinePromptLabelsTheQuestionAsDataAndRedactsIt: the question and
// options are inside their tags, a secret redacted; the request carries the
// headline instructions and the configured model, never the suggestions'.
func TestTheHeadlinePromptLabelsTheQuestionAsDataAndRedactsIt(t *testing.T) {
	p := HeadlinePrompt("Use ghp_0123abcd9 to push?", []string{"yes", "no"})
	if strings.Contains(p, "ghp_0123abcd9") || !strings.Contains(p, "<question>\nUse «redacted» to push?\n</question>") || !strings.Contains(p, "<options>\n- yes\n- no\n</options>") {
		t.Fatalf("prompt:\n%s", p)
	}
	o := &OpenRouter{Model: "small/model"}
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role, Content string
		} `json:"messages"`
	}
	if err := json.Unmarshal(o.HeadlineRequestBody(p), &req); err != nil {
		t.Fatal(err)
	}
	if req.Model != "small/model" || len(req.Messages) != 2 || req.Messages[0].Content != HeadlineInstructions || req.Messages[1].Content != p {
		t.Fatalf("request: %+v", req)
	}
}

// TestParseHeadlineCompletion reads the content's JSON, fenced or not, and
// refuses anything else.
func TestParseHeadlineCompletion(t *testing.T) {
	wrap := func(content string) []byte {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
		return b
	}
	for content, want := range map[string]string{
		`{"headline":"Pick the bucket"}`:                   "Pick the bucket",
		"```json\n{\"headline\":\"Pick the bucket\"}\n```": "Pick the bucket",
	} {
		g, err := ParseHeadlineCompletion(wrap(content))
		if err != nil || g.Text != want {
			t.Errorf("%q: %q %v", content, g.Text, err)
		}
	}
	for _, bad := range []string{`{"suggestions":[]}`, `not json`, `{"headline":3}`} {
		if _, err := ParseHeadlineCompletion(wrap(bad)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: %v, want ErrMalformed", bad, err)
		}
	}
}

// TestOwnerOptedInIsTheSuggestionsToggle: an owner's saved choice decides;
// with none, the default (off) does; the kill switch of the suggestions does
// not (the headline has its own).
func TestOwnerOptedInIsTheSuggestionsToggle(t *testing.T) {
	prefs := &memPrefs{off: map[int64]bool{1: false, 2: true}}
	e := &Engine{Prefs: prefs, Off: true}
	if !e.OwnerOptedIn(context.Background(), 1) {
		t.Error("owner 1 turned suggestions on")
	}
	if e.OwnerOptedIn(context.Background(), 2) || e.OwnerOptedIn(context.Background(), 3) {
		t.Error("owner 2 turned them off; owner 3 never chose (the default is off)")
	}
	var nilEngine *Engine
	if nilEngine.OwnerOptedIn(context.Background(), 1) {
		t.Error("no engine is no consent")
	}
}
