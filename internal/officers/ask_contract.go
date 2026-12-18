package officers

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// THE OFFICER ASK CONTRACT (docs/officers-builtin.md "The ask contract")
//
// Every question a builtin officer puts to a person — officer_ask_person,
// officer_complete{outcome: "escalated"} and attention_ask from an officer
// instance — carries the same fields, so its owner can decide from the card
// alone: what kind of ask it is, ONE decision line, why it is in front of
// them now, what happens with no answer, and by kind
//
//   - decision: 2-4 options, each with the effect picking it has, a
//     recommendation that is exactly one of them, with its reason, and
//     on_expiry: the option that is TAKEN when nobody answers (its no-answer
//     line is that option; if_no_answer may only add why, never name another
//     outcome) — so what the card shows is what expiry applies
//     (PlanAskExpiry);
//   - opinion: what the answer will be used for (instead of a
//     recommendation: "what do you think of this" has none), and
//     if_no_answer;
//   - info: a free answer (options optional), and if_no_answer.
//
// 🔴 ONE VALIDATOR: CheckAskContract owns every rule, and each of the three
// tool paths calls it (internal/api checkOfficerAsk). It never derives a
// missing field — from the question, the summary or a model: a field the
// officer did not send is reported missing, and the refusal (AskRefusal)
// lists EVERY problem at once with a filled example, so the instance fixes
// them all in one retry. Each problem carries a stable code
// (AskCode*) that tests and the tool result key on, never the words.
//
// The checks are mechanical only. That the why is true, the effects are
// accurate and the recommendation sound is the charter's and the tool
// description's to ask for; nothing here can judge it.
// ---------------------------------------------------------------------------

// The kinds of ask.
const (
	AskKindDecision = "decision"
	AskKindOpinion  = "opinion"
	AskKindInfo     = "info"
)

// AskKinds are the kinds, in the order the tool schemas list them.
var AskKinds = []string{AskKindDecision, AskKindOpinion, AskKindInfo}

// The contract's bounds, in characters (runes).
const (
	MaxAskDecisionRunes     = 80
	MaxAskWhyNowRunes       = 200
	MaxAskLineRunes         = 160 // recommend_why, used_for, if_no_answer
	MaxAskOptionLabelRunes  = 60
	MaxAskOptionEffectRunes = 140
	MaxAskDetailRunes       = 4000
	MinAskOptions           = 2
	MaxAskOptions           = 4
)

// The refusal codes, one per kind of problem.
const (
	AskCodeMissingFields      = "ask_missing_fields"
	AskCodeBadKind            = "ask_bad_kind"
	AskCodeFieldTooLong       = "ask_field_too_long"
	AskCodeFieldNotOneLine    = "ask_field_not_one_line"
	AskCodeBadOptions         = "ask_bad_options"
	AskCodeOptionNoEffect     = "ask_option_without_effect"
	AskCodeDuplicateOption    = "ask_duplicate_option"
	AskCodeRecommendNotOption = "ask_recommend_not_an_option"
	AskCodeRecommendNotKind   = "ask_recommend_not_allowed"
	AskCodeBadOnExpiry        = "ask_bad_on_expiry"
	AskCodeNoAnswerConflicts  = "ask_no_answer_names_other_option"
	AskCodeInternalIDs        = "ask_internal_ids"
)

// AskOption is one answer an ask offers: its label (the button) and the
// effect picking it has (what the officer or muster then does).
type AskOption struct {
	Label  string `json:"label"`
	Effect string `json:"effect,omitempty"`
}

// AskContractInput is an ask's contract fields as the instance sent them.
type AskContractInput struct {
	Kind, Decision, WhyNow                       string
	Options                                      []AskOption
	Recommend, RecommendWhy, UsedFor, IfNoAnswer string
	OnExpiry, Detail                             string
}

// AskContract is an ask's contract fields as muster stores them: each
// one-line field folded to one line and trimmed. Only an ask with no
// problems is stored as one (contract version 1).
type AskContract struct {
	Kind         string      `json:"kind"`
	Decision     string      `json:"decision"`
	WhyNow       string      `json:"why_now"`
	Options      []AskOption `json:"options,omitempty"`
	Recommend    string      `json:"recommend,omitempty"`
	RecommendWhy string      `json:"recommend_why,omitempty"`
	UsedFor      string      `json:"used_for,omitempty"`
	IfNoAnswer   string      `json:"if_no_answer,omitempty"`
	OnExpiry     string      `json:"on_expiry,omitempty"`
	Detail       string      `json:"detail,omitempty"`
	// DefaultApplies and DefaultFrom are THIS ASK'S SNAPSHOT of its no-answer
	// default, taken when it was filed (DefaultSnapshot) and shown on its
	// card: whether its on_expiry option is applied at its deadline, and from
	// when its officer's defaults apply (nil: they do not — switched off, or
	// not shown by this server). Expiry applies the default ONLY when the
	// snapshot said so (ApplyAtExpiry): a later change can turn it off, never
	// on, for an ask already filed.
	DefaultApplies bool       `json:"default_applies,omitempty"`
	DefaultFrom    *time.Time `json:"default_from,omitempty"`
}

// Labels are c's option labels, in order (nil for none).
func (c *AskContract) Labels() []string {
	if c == nil || len(c.Options) == 0 {
		return nil
	}
	out := make([]string, len(c.Options))
	for i, o := range c.Options {
		out[i] = o.Label
	}
	return out
}

// Effects are c's option effects, aligned to Labels (nil for none).
func (c *AskContract) Effects() []string {
	if c == nil || len(c.Options) == 0 {
		return nil
	}
	out := make([]string, len(c.Options))
	for i, o := range c.Options {
		out[i] = o.Effect
	}
	return out
}

// DefaultOption is the option c's on_expiry names — a decision's no-answer
// default — "" for none (an opinion or info ask, or one from before it).
func (c *AskContract) DefaultOption() string {
	if c == nil {
		return ""
	}
	for _, o := range c.Options {
		if o.Label == c.OnExpiry {
			return o.Label
		}
	}
	return ""
}

// AskProblem is one way an ask breaks the contract: its code, the field it
// is about and one sentence for the instance.
type AskProblem struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// internalIDPatterns are what an ask's top lines must not carry: internal
// keys and ids (they belong in refs) and markup (the card is plain text).
// Each pattern names what it found.
var internalIDPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\[[^\]\s]*:[^\]\s]*\]`),                        // [clip:Ab12Cd34Ef]
	regexp.MustCompile(`\b[a-z][a-z0-9-]*:[A-Za-z0-9_-]{4,}\b`),        // subject keys, x:1865…
	regexp.MustCompile(`#\d+`),                                         // #576
	regexp.MustCompile(`(?i)\b(?:item|draft|task|entry|pr)\s+#?\d+\b`), // draft 31
	regexp.MustCompile("\\*\\*|`|\\]\\("),                              // **bold**, `code`, [x](y)
}

// internalToken is the first internal id or piece of markup in s, "" for
// none.
func internalToken(s string) string {
	first, at := "", -1
	for _, re := range internalIDPatterns {
		if loc := re.FindStringIndex(s); loc != nil && (at < 0 || loc[0] < at) {
			first, at = s[loc[0]:loc[1]], loc[0]
		}
	}
	return first
}

// CheckAskContract checks in against the contract and answers it as muster
// stores it, with EVERY problem found (nil: none). The checks are independent
// of each other — one problem never hides another — except that the
// kind-specific ones need a known kind. The answer is filled from in even when
// there are problems, so a warn-mode ask is stored as the officer sent it.
func CheckAskContract(in AskContractInput) (AskContract, []AskProblem) {
	var probs []AskProblem
	var missing []string
	add := func(code, field, format string, args ...any) {
		probs = append(probs, AskProblem{Code: code, Field: field, Message: fmt.Sprintf(format, args...)})
	}
	// line checks one required-or-optional one-line field and answers it
	// trimmed (line breaks reported, then folded).
	line := func(field, v string, max int, required, topLine bool) string {
		t := strings.TrimSpace(v)
		if t == "" {
			if required {
				missing = append(missing, field)
			}
			return ""
		}
		if strings.ContainsAny(t, "\r\n") {
			add(AskCodeFieldNotOneLine, field, "%s must be ONE line: it has a line break (put the detail in detail)", field)
		}
		t = oneLineText(t)
		if n := utf8.RuneCountInString(t); n > max {
			add(AskCodeFieldTooLong, field, "%s is %d characters; it must be at most %d", field, n, max)
		}
		if topLine {
			if tok := internalToken(t); tok != "" {
				add(AskCodeInternalIDs, field, "%s carries %q: no internal ids, keys or markup in the card's lines (name what it is in words; put ids in refs)", field, tok)
			}
		}
		return t
	}
	out := AskContract{}
	kind := strings.TrimSpace(in.Kind)
	switch {
	case kind == "":
		missing = append(missing, "kind")
	case kind != AskKindDecision && kind != AskKindOpinion && kind != AskKindInfo:
		add(AskCodeBadKind, "kind", "kind %q is not one of decision, opinion, info", kind)
	}
	out.Kind = kind
	out.Decision = line("decision", in.Decision, MaxAskDecisionRunes, true, true)
	out.WhyNow = line("why_now", in.WhyNow, MaxAskWhyNowRunes, true, true)
	// a decision's no-answer line IS its on_expiry option (if_no_answer only
	// adds why); every other kind says what happens in if_no_answer
	out.IfNoAnswer = line("if_no_answer", in.IfNoAnswer, MaxAskLineRunes, kind != AskKindDecision, true)
	if d := strings.TrimSpace(in.Detail); d != "" {
		if n := utf8.RuneCountInString(d); n > MaxAskDetailRunes {
			add(AskCodeFieldTooLong, "detail", "detail is %d characters; it must be at most %d", n, MaxAskDetailRunes)
		}
		out.Detail = d
	}

	// The options: labels one line, bounded, distinct and plain; effects one
	// line and bounded.
	seen := map[string]bool{}
	for _, o := range in.Options {
		label := strings.TrimSpace(o.Label)
		if label == "" {
			continue
		}
		if strings.ContainsAny(label, "\r\n") {
			add(AskCodeFieldNotOneLine, "options", "option %q must be ONE line", oneLineText(label))
		}
		label = oneLineText(label)
		if n := utf8.RuneCountInString(label); n > MaxAskOptionLabelRunes {
			add(AskCodeFieldTooLong, "options", "option %q is %d characters; a label is at most %d (say the rest in its effect)", label, n, MaxAskOptionLabelRunes)
		}
		if tok := internalToken(label); tok != "" {
			add(AskCodeInternalIDs, "options", "option %q carries %q: no internal ids, keys or markup in a label", label, tok)
		}
		if k := strings.ToLower(label); seen[k] {
			add(AskCodeDuplicateOption, "options", "option %q is listed twice", label)
			continue
		} else {
			seen[k] = true
		}
		effect := strings.TrimSpace(o.Effect)
		if strings.ContainsAny(effect, "\r\n") {
			add(AskCodeFieldNotOneLine, "options", "the effect of option %q must be ONE line", label)
		}
		effect = oneLineText(effect)
		if n := utf8.RuneCountInString(effect); n > MaxAskOptionEffectRunes {
			add(AskCodeFieldTooLong, "options", "the effect of option %q is %d characters; it must be at most %d", label, n, MaxAskOptionEffectRunes)
		}
		out.Options = append(out.Options, AskOption{Label: label, Effect: effect})
	}
	n := len(out.Options)
	switch kind {
	case AskKindDecision:
		if n < MinAskOptions || n > MaxAskOptions {
			add(AskCodeBadOptions, "options", "a decision ask has %d to %d options; it has %d", MinAskOptions, MaxAskOptions, n)
		}
		for _, o := range out.Options {
			if o.Effect == "" || strings.EqualFold(o.Effect, o.Label) {
				add(AskCodeOptionNoEffect, "options", "option %q has no effect: say what happens if they pick it (at most %d characters)", o.Label, MaxAskOptionEffectRunes)
			}
		}
	case AskKindOpinion, AskKindInfo:
		if n != 0 && (n < MinAskOptions || n > MaxAskOptions) {
			add(AskCodeBadOptions, "options", "an %s ask has no options or %d to %d; it has %d", kind, MinAskOptions, MaxAskOptions, n)
		}
	}

	// The recommendation (decision) or what the answer is for (opinion).
	rec := strings.TrimSpace(in.Recommend)
	switch kind {
	case AskKindDecision:
		if rec == "" {
			missing = append(missing, "recommend")
		} else {
			found := false
			for _, o := range out.Options {
				found = found || o.Label == rec
			}
			if !found {
				add(AskCodeRecommendNotOption, "recommend", "recommend %q is not one of the option labels: send exactly the label of the option you would pick", rec)
			}
		}
		out.Recommend = rec
		out.RecommendWhy = line("recommend_why", in.RecommendWhy, MaxAskLineRunes, true, true)
		out.UsedFor = line("used_for", in.UsedFor, MaxAskLineRunes, false, true)
	case AskKindOpinion, AskKindInfo:
		if rec != "" || strings.TrimSpace(in.RecommendWhy) != "" {
			add(AskCodeRecommendNotKind, "recommend", "an %s ask carries no recommendation: say what the answer is used for in used_for", kind)
		}
		out.UsedFor = line("used_for", in.UsedFor, MaxAskLineRunes, kind == AskKindOpinion, true)
	}

	// on_expiry: a decision's option taken when nobody answers — required,
	// and exactly one of its labels; on no other kind (nothing is applied
	// to an opinion or info ask). if_no_answer may add why, never name
	// another option as the outcome.
	e := strings.TrimSpace(in.OnExpiry)
	switch {
	case kind == AskKindDecision && e == "":
		missing = append(missing, "on_expiry")
	case kind == AskKindDecision:
		found := false
		for _, o := range out.Options {
			found = found || o.Label == e
		}
		if !found {
			add(AskCodeBadOnExpiry, "on_expiry", "on_expiry %q is not one of the option labels: send exactly the label of the option taken when nobody answers", e)
		}
		for _, o := range out.Options {
			if o.Label != e && namesOption(out.IfNoAnswer, o.Label) {
				add(AskCodeNoAnswerConflicts, "if_no_answer", "if_no_answer names option %q, but on_expiry takes %q: say only why %q is taken", o.Label, e, e)
			}
		}
	case e != "" && (kind == AskKindOpinion || kind == AskKindInfo):
		add(AskCodeBadOnExpiry, "on_expiry", "an %s ask takes no on_expiry: nothing is applied when it goes unanswered (say what happens in if_no_answer)", kind)
	}
	out.OnExpiry = e

	if len(missing) > 0 {
		probs = append([]AskProblem{{Code: AskCodeMissingFields, Field: strings.Join(missing, ","),
			Message: "missing: " + strings.Join(missing, ", ") + " (" + missingHelp(missing) + ")"}}, probs...)
	}
	return out, probs
}

// namesOption reports whether text names option label as a WHOLE phrase:
// case aside, not inside a longer word ("Nothing" does not name "No").
func namesOption(text, label string) bool {
	if strings.TrimSpace(text) == "" || strings.TrimSpace(label) == "" {
		return false
	}
	re := regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])` + regexp.QuoteMeta(label) + `(?:$|[^\p{L}\p{N}])`)
	return re.MatchString(text)
}

// fieldHelp is one clause per required field: what to send.
var fieldHelp = map[string]string{
	"kind":          `kind is "decision", "opinion" or "info"`,
	"decision":      "decision is ONE line of at most 80 characters saying what is decided or asked",
	"why_now":       "why_now is one line on why this needs them now",
	"if_no_answer":  "if_no_answer is one line on what happens if nobody answers by the deadline",
	"on_expiry":     "on_expiry is the label of the option taken if nobody answers",
	"recommend":     "recommend is the label of the option you would pick",
	"recommend_why": "recommend_why is one line on why",
	"used_for":      "used_for is one line on what you will use the answer for",
}

func missingHelp(missing []string) string {
	parts := make([]string, 0, len(missing))
	for _, f := range missing {
		parts = append(parts, fieldHelp[f])
	}
	return strings.Join(parts, "; ")
}

// AskCodes are probs' distinct codes, sorted.
func AskCodes(probs []AskProblem) []string {
	set := map[string]bool{}
	for _, p := range probs {
		set[p.Code] = true
	}
	out := make([]string, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// The filled examples a refusal ends with: generic, one per kind.
const (
	AskExampleDecision = `{"kind":"decision","decision":"Shorten today's post so it can go out?","why_now":"It is 7 characters over the limit and today's slot closes at midnight.",` +
		`"options":[{"label":"Shorten it","effect":"I cut the last sentence and post it today."},{"label":"Skip today","effect":"Nothing posts today; tomorrow's goes out as planned."}],` +
		`"recommend":"Shorten it","recommend_why":"Only today's slot is lost otherwise.","on_expiry":"Skip today","if_no_answer":"Nothing goes out without your edit."}`
	AskExampleOpinion = `{"kind":"opinion","decision":"Is this video worth a reply from us?","why_now":"It mentions us and is getting attention today.",` +
		`"used_for":"Whether I draft a reply for you to approve.","if_no_answer":"I do not reply."}`
	AskExampleInfo = `{"kind":"info","decision":"Which address should invoices go to?","why_now":"The first invoice goes out tomorrow.",` +
		`"used_for":"The billing contact I file it with.","if_no_answer":"It goes to the account's main address."}`
)

// AskExampleFor is the filled example for kind (the decision example for
// any other).
func AskExampleFor(kind string) string {
	switch kind {
	case AskKindOpinion:
		return AskExampleOpinion
	case AskKindInfo:
		return AskExampleInfo
	}
	return AskExampleDecision
}

// AskRefusal is THE refusal of an ask that breaks the contract: its codes,
// one line per problem (every problem, at once), a filled example of the
// kind sent and what to call. tool is the tool to call again.
func AskRefusal(tool, kind string, probs []AskProblem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ask refused (%s): your owner must be able to decide from the card alone.", strings.Join(AskCodes(probs), ", "))
	for _, p := range probs {
		b.WriteString("\n- " + p.Message)
	}
	b.WriteString("\nExample: " + AskExampleFor(kind))
	b.WriteString("\nCall " + tool + " again with every field above fixed.")
	return b.String()
}

// ParseAskOptions reads a tool's options: an array whose elements are each
// {label, effect} or a bare label (a string: a label with no effect, which
// the contract reports for a decision ask). Absent or null: none.
func ParseAskOptions(raw json.RawMessage) ([]AskOption, error) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("options must be an array of {label, effect}")
	}
	out := make([]AskOption, 0, len(items))
	for _, it := range items {
		var s string
		if json.Unmarshal(it, &s) == nil {
			out = append(out, AskOption{Label: s})
			continue
		}
		var o AskOption
		if err := json.Unmarshal(it, &o); err != nil {
			return nil, fmt.Errorf("options must be an array of {label, effect}")
		}
		out = append(out, o)
	}
	return out, nil
}

// AskOptionLabels are opts' labels, trimmed, blanks dropped.
func AskOptionLabels(opts []AskOption) []string {
	var out []string
	for _, o := range opts {
		if l := strings.TrimSpace(o.Label); l != "" {
			out = append(out, l)
		}
	}
	return out
}
