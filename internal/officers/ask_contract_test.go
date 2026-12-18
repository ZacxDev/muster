package officers

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The fixtures' labels, effects and lines are pairwise distinct, and distinct
// from every constant the assertions name, so a mutant that copies one field
// into another, or hardcodes a literal, moves the output.

func validDecisionAsk() AskContractInput {
	return AskContractInput{
		Kind: "decision", Decision: "Move the launch post to Friday?", WhyNow: "The venue moved its opening this morning.",
		Options: []AskOption{
			{Label: "Move it", Effect: "I reschedule the post for Friday morning."},
			{Label: "Keep Thursday", Effect: "It posts Thursday with the old opening."},
		},
		Recommend: "Move it", RecommendWhy: "The old opening would be wrong in print.",
		IfNoAnswer: "It posts Thursday as planned.", OnExpiry: "Keep Thursday", Detail: "The venue wrote at nine.\nTheir new opening is Friday.",
	}
}

func validOpinionAsk() AskContractInput {
	return AskContractInput{Kind: "opinion", Decision: "Is this clip worth a reply from us?", WhyNow: "It names the shop and is spreading today.",
		UsedFor: "Whether I draft a reply for you to approve.", IfNoAnswer: "I leave it without a reply."}
}

// TestCheckAskContractAcceptsEachKindAsStored: a valid decision, opinion and
// info ask have no problem, and come back folded and trimmed, as stored —
// pinned literally.
func TestCheckAskContractAcceptsEachKindAsStored(t *testing.T) {
	in := validDecisionAsk()
	in.Decision = "  Move the launch post to Friday?  "
	in.Options[0].Effect = "I reschedule the post   for Friday morning."
	got, probs := CheckAskContract(in)
	want := AskContract{Kind: "decision", Decision: "Move the launch post to Friday?", WhyNow: "The venue moved its opening this morning.",
		Options:   []AskOption{{Label: "Move it", Effect: "I reschedule the post for Friday morning."}, {Label: "Keep Thursday", Effect: "It posts Thursday with the old opening."}},
		Recommend: "Move it", RecommendWhy: "The old opening would be wrong in print.", IfNoAnswer: "It posts Thursday as planned.",
		OnExpiry: "Keep Thursday", Detail: "The venue wrote at nine.\nTheir new opening is Friday."}
	if len(probs) != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("CheckAskContract = %+v, %+v\nwant %+v, no problem", got, probs, want)
	}
	if got.DefaultOption() != "Keep Thursday" || got.Labels()[1] != "Keep Thursday" || got.Effects()[0] != "I reschedule the post for Friday morning." {
		t.Fatalf("DefaultOption/Labels/Effects = %q %q %q", got.DefaultOption(), got.Labels(), got.Effects())
	}
	if _, probs := CheckAskContract(validOpinionAsk()); len(probs) != 0 {
		t.Fatalf("a valid opinion ask: %+v", probs)
	}
	info := AskContractInput{Kind: "info", Decision: "Which address takes the invoices?", WhyNow: "The first one goes out tomorrow.", IfNoAnswer: "It goes to the main address."}
	if _, probs := CheckAskContract(info); len(probs) != 0 {
		t.Fatalf("a valid info ask with a free answer: %+v", probs)
	}
}

// TestCheckAskContractEachRuleAlone: every refusal code is reached by a case
// that breaks ONLY its rule (every other check passes), and that case reports
// exactly that code on exactly that field.
func TestCheckAskContractEachRuleAlone(t *testing.T) {
	five := []AskOption{{"Move it", "First effect here."}, {"Keep Thursday", "Second effect here."}, {"Ask the venue", "Third effect here."},
		{"Post both", "Fourth effect here."}, {"Cancel the post", "Fifth effect here."}}
	cases := []struct {
		name        string
		edit        func(*AskContractInput)
		code, field string
	}{
		{"no kind", func(in *AskContractInput) { in.Kind = "" }, AskCodeMissingFields, "kind"},
		{"unknown kind", func(in *AskContractInput) { in.Kind = "choice" }, AskCodeBadKind, "kind"},
		{"no decision", func(in *AskContractInput) { in.Decision = " " }, AskCodeMissingFields, "decision"},
		{"no why_now", func(in *AskContractInput) { in.WhyNow = "" }, AskCodeMissingFields, "why_now"},
		{"no on_expiry", func(in *AskContractInput) { in.OnExpiry = " " }, AskCodeMissingFields, "on_expiry"},
		{"no recommend", func(in *AskContractInput) { in.Recommend = "" }, AskCodeMissingFields, "recommend"},
		{"no recommend_why", func(in *AskContractInput) { in.RecommendWhy = "" }, AskCodeMissingFields, "recommend_why"},
		{"decision 81 runes", func(in *AskContractInput) { in.Decision = strings.Repeat("é", 81) }, AskCodeFieldTooLong, "decision"},
		{"why_now 201 runes", func(in *AskContractInput) { in.WhyNow = strings.Repeat("w", 201) }, AskCodeFieldTooLong, "why_now"},
		{"if_no_answer 161 runes", func(in *AskContractInput) { in.IfNoAnswer = strings.Repeat("n", 161) }, AskCodeFieldTooLong, "if_no_answer"},
		{"recommend_why 161 runes", func(in *AskContractInput) { in.RecommendWhy = strings.Repeat("r", 161) }, AskCodeFieldTooLong, "recommend_why"},
		{"label 61 runes", func(in *AskContractInput) {
			l := strings.Repeat("L", 61)
			in.Options[0].Label, in.Recommend = l, l
		}, AskCodeFieldTooLong, "options"},
		{"effect 141 runes", func(in *AskContractInput) { in.Options[1].Effect = strings.Repeat("e", 141) }, AskCodeFieldTooLong, "options"},
		{"detail 4001 runes", func(in *AskContractInput) { in.Detail = strings.Repeat("d", 4001) }, AskCodeFieldTooLong, "detail"},
		{"decision on two lines", func(in *AskContractInput) { in.Decision = "Move the post\nto Friday?" }, AskCodeFieldNotOneLine, "decision"},
		{"why_now on two lines", func(in *AskContractInput) { in.WhyNow = "The venue moved.\r\nThis morning." }, AskCodeFieldNotOneLine, "why_now"},
		{"label on two lines", func(in *AskContractInput) { in.Options[1].Label = "Keep\nThursday" }, AskCodeFieldNotOneLine, "options"},
		{"effect on two lines", func(in *AskContractInput) { in.Options[0].Effect = "I reschedule it.\nFor Friday." }, AskCodeFieldNotOneLine, "options"},
		{"one option", func(in *AskContractInput) { in.Options = in.Options[:1]; in.OnExpiry = "Move it" }, AskCodeBadOptions, "options"},
		{"five options", func(in *AskContractInput) { in.Options = five }, AskCodeBadOptions, "options"},
		{"option without effect", func(in *AskContractInput) { in.Options[1].Effect = "" }, AskCodeOptionNoEffect, "options"},
		{"effect repeats label", func(in *AskContractInput) { in.Options[1].Effect = "keep thursday" }, AskCodeOptionNoEffect, "options"},
		{"duplicate label", func(in *AskContractInput) {
			in.Options = append(in.Options, AskOption{Label: "move IT", Effect: "A third, different effect."})
		}, AskCodeDuplicateOption, "options"},
		{"recommend not an option", func(in *AskContractInput) { in.Recommend = "Ask the venue" }, AskCodeRecommendNotOption, "recommend"},
		{"recommend differs in case", func(in *AskContractInput) { in.Recommend = "move it" }, AskCodeRecommendNotOption, "recommend"},
		{"on_expiry not an option", func(in *AskContractInput) { in.OnExpiry = "later" }, AskCodeBadOnExpiry, "on_expiry"},
		{"on_expiry wait", func(in *AskContractInput) { in.OnExpiry = "wait" }, AskCodeBadOnExpiry, "on_expiry"},
		{"on_expiry differs in case", func(in *AskContractInput) { in.OnExpiry = "keep thursday" }, AskCodeBadOnExpiry, "on_expiry"},
		{"if_no_answer names another option", func(in *AskContractInput) { in.IfNoAnswer = "Then I move it anyway." }, AskCodeNoAnswerConflicts, "if_no_answer"},
		{"subject key in decision", func(in *AskContractInput) { in.Decision = "Reply on clip:Ab12Cd34Ef today?" }, AskCodeInternalIDs, "decision"},
		{"bracket key in why_now", func(in *AskContractInput) { in.WhyNow = "It is trending [clip:abc] now." }, AskCodeInternalIDs, "why_now"},
		{"draft number in if_no_answer", func(in *AskContractInput) { in.IfNoAnswer = "Draft 31 is dropped." }, AskCodeInternalIDs, "if_no_answer"},
		{"hash id in recommend_why", func(in *AskContractInput) { in.RecommendWhy = "It matches #576 already." }, AskCodeInternalIDs, "recommend_why"},
		{"markup in a label", func(in *AskContractInput) { in.Options[1].Label = "**Keep** it"; in.OnExpiry = "Move it" }, AskCodeInternalIDs, "options"},
		{"code in decision", func(in *AskContractInput) { in.Decision = "Run `make css` again?" }, AskCodeInternalIDs, "decision"},
		{"link markup in why_now", func(in *AskContractInput) { in.WhyNow = "See [the post](https://example.com) today." }, AskCodeInternalIDs, "why_now"},
	}
	for _, c := range cases {
		in := validDecisionAsk()
		in.Options = append([]AskOption(nil), in.Options...)
		c.edit(&in)
		_, probs := CheckAskContract(in)
		if len(probs) != 1 || probs[0].Code != c.code || probs[0].Field != c.field {
			t.Errorf("%s: problems %+v; want exactly one %s on %s", c.name, probs, c.code, c.field)
		}
	}
}

// TestCheckAskContractByKind: an opinion needs used_for and takes no
// recommendation; neither opinion nor info takes a single option; an info
// ask needs no used_for.
func TestCheckAskContractByKind(t *testing.T) {
	cases := []struct {
		name        string
		edit        func(*AskContractInput)
		code, field string
	}{
		{"opinion without used_for", func(in *AskContractInput) { in.UsedFor = "" }, AskCodeMissingFields, "used_for"},
		{"opinion with a recommendation", func(in *AskContractInput) { in.Recommend = "Yes" }, AskCodeRecommendNotKind, "recommend"},
		{"opinion with a recommend_why", func(in *AskContractInput) { in.RecommendWhy = "It is good." }, AskCodeRecommendNotKind, "recommend"},
		{"opinion with one option", func(in *AskContractInput) { in.Options = []AskOption{{Label: "Worth it"}} }, AskCodeBadOptions, "options"},
		{"opinion used_for too long", func(in *AskContractInput) { in.UsedFor = strings.Repeat("u", 161) }, AskCodeFieldTooLong, "used_for"},
		{"opinion without if_no_answer", func(in *AskContractInput) { in.IfNoAnswer = "\n" }, AskCodeMissingFields, "if_no_answer"},
		{"opinion with on_expiry", func(in *AskContractInput) { in.OnExpiry = "drop" }, AskCodeBadOnExpiry, "on_expiry"},
		{"info with on_expiry", func(in *AskContractInput) { in.Kind, in.UsedFor, in.OnExpiry = "info", "", "wait" }, AskCodeBadOnExpiry, "on_expiry"},
		{"info with one option", func(in *AskContractInput) {
			in.Kind, in.UsedFor, in.Options = "info", "", []AskOption{{Label: "The main one"}}
		}, AskCodeBadOptions, "options"},
	}
	for _, c := range cases {
		in := validOpinionAsk()
		c.edit(&in)
		_, probs := CheckAskContract(in)
		if len(probs) != 1 || probs[0].Code != c.code || probs[0].Field != c.field {
			t.Errorf("%s: problems %+v; want exactly one %s on %s", c.name, probs, c.code, c.field)
		}
	}
	in := validOpinionAsk()
	in.Options = []AskOption{{Label: "Worth a reply"}, {Label: "Not this one"}}
	if _, probs := CheckAskContract(in); len(probs) != 0 {
		t.Fatalf("an opinion's options need no effect: %+v", probs)
	}
}

// TestCheckAskContractReportsEveryProblemAtOnce: a decision sent with its
// kind only reports every missing field in ONE problem, in order, and the
// missing options beside it; an ask with every kind of problem reports each.
func TestCheckAskContractReportsEveryProblemAtOnce(t *testing.T) {
	_, probs := CheckAskContract(AskContractInput{Kind: "decision"})
	want := []AskProblem{
		{Code: "ask_missing_fields", Field: "decision,why_now,recommend,recommend_why,on_expiry",
			Message: "missing: decision, why_now, recommend, recommend_why, on_expiry (decision is ONE line of at most 80 characters saying what is decided or asked; " +
				"why_now is one line on why this needs them now; recommend is the label of the option you would pick; recommend_why is one line on why; " +
				"on_expiry is the label of the option taken if nobody answers)"},
		{Code: "ask_bad_options", Field: "options", Message: "a decision ask has 2 to 4 options; it has 0"},
	}
	if !reflect.DeepEqual(probs, want) {
		t.Fatalf("problems:\n%+v\nwant\n%+v", probs, want)
	}
	_, probs = CheckAskContract(AskContractInput{
		Kind: "decision", Decision: "Repost draft 31 today?", WhyNow: "line one\nline two",
		Options:   []AskOption{{Label: "Yes"}, {Label: "yes", Effect: "Same again."}},
		Recommend: "Maybe", OnExpiry: "sometime",
	})
	got := AskCodes(probs)
	wantCodes := []string{"ask_bad_on_expiry", "ask_bad_options", "ask_duplicate_option", "ask_field_not_one_line", "ask_internal_ids", "ask_missing_fields", "ask_option_without_effect", "ask_recommend_not_an_option"}
	if !reflect.DeepEqual(got, wantCodes) {
		t.Fatalf("codes %q; want %q (problems %+v)", got, wantCodes, probs)
	}
}

// TestAskRefusalIsTheWholeMessage pins the refusal of one missing field as a
// whole string: its code, the line naming what to send, the decision
// example and the tool to call again.
func TestAskRefusalIsTheWholeMessage(t *testing.T) {
	in := validDecisionAsk()
	in.WhyNow = ""
	_, probs := CheckAskContract(in)
	got := AskRefusal("officer_ask_person", in.Kind, probs)
	want := "ask refused (ask_missing_fields): your owner must be able to decide from the card alone.\n" +
		"- missing: why_now (why_now is one line on why this needs them now)\n" +
		`Example: {"kind":"decision","decision":"Shorten today's post so it can go out?","why_now":"It is 7 characters over the limit and today's slot closes at midnight.",` +
		`"options":[{"label":"Shorten it","effect":"I cut the last sentence and post it today."},{"label":"Skip today","effect":"Nothing posts today; tomorrow's goes out as planned."}],` +
		`"recommend":"Shorten it","recommend_why":"Only today's slot is lost otherwise.","on_expiry":"Skip today","if_no_answer":"Nothing goes out without your edit."}` + "\n" +
		"Call officer_ask_person again with every field above fixed."
	if got != want {
		t.Fatalf("AskRefusal =\n%s\nwant\n%s", got, want)
	}
	// an opinion's refusal carries the opinion example
	if got := AskRefusal("officer_complete", "opinion", probs); !strings.Contains(got, `Example: {"kind":"opinion"`) || !strings.HasSuffix(got, "Call officer_complete again with every field above fixed.") {
		t.Fatalf("an opinion's refusal: %s", got)
	}
	// the examples themselves meet the contract
	for _, ex := range []string{AskExampleDecision, AskExampleOpinion, AskExampleInfo} {
		var raw struct {
			Kind         string      `json:"kind"`
			Decision     string      `json:"decision"`
			WhyNow       string      `json:"why_now"`
			Options      []AskOption `json:"options"`
			Recommend    string      `json:"recommend"`
			RecommendWhy string      `json:"recommend_why"`
			UsedFor      string      `json:"used_for"`
			IfNoAnswer   string      `json:"if_no_answer"`
			OnExpiry     string      `json:"on_expiry"`
		}
		dec := json.NewDecoder(strings.NewReader(ex))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&raw); err != nil {
			t.Fatalf("example %s: %v", ex, err)
		}
		in := AskContractInput{Kind: raw.Kind, Decision: raw.Decision, WhyNow: raw.WhyNow, Options: raw.Options, Recommend: raw.Recommend,
			RecommendWhy: raw.RecommendWhy, UsedFor: raw.UsedFor, IfNoAnswer: raw.IfNoAnswer, OnExpiry: raw.OnExpiry}
		if _, probs := CheckAskContract(in); len(probs) != 0 {
			t.Errorf("the example %s breaks the contract: %+v", ex, probs)
		}
	}
}

// TestParseAskOptions: objects and bare labels both read; anything else is
// refused.
func TestParseAskOptions(t *testing.T) {
	got, err := ParseAskOptions([]byte(`[{"label":"Move it","effect":"I move it."},"Keep it"]`))
	want := []AskOption{{Label: "Move it", Effect: "I move it."}, {Label: "Keep it"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseAskOptions = %+v, %v", got, err)
	}
	for _, raw := range []string{``, `null`, ` `} {
		if got, err := ParseAskOptions([]byte(raw)); err != nil || got != nil {
			t.Errorf("%q: %+v, %v; want none", raw, got, err)
		}
	}
	for _, raw := range []string{`{"label":"x"}`, `[1]`, `"x"`} {
		if _, err := ParseAskOptions([]byte(raw)); err == nil {
			t.Errorf("%q was read", raw)
		}
	}
}
