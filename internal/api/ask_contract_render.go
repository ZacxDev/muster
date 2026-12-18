package api

import (
	"html"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S CONTRACT ASK, AS THE CARD, THE ASK PAGE AND THE PUSH DRAW IT
// (attention.Contract, migration 0247; docs/attention.md "A contract ask")
//
// Glanceable, with nothing to expand: the decision line (the ask's headline,
// as every ask's), "Why now: …" in the why slot, the options with the
// recommended one FIRST and marked Recommended (data-ask-recommended), one
// line under them — "Recommend: <label> — <why>" for a decision, "Used for:
// …" for an opinion — and the muted "If no answer by <deadline>: …" line.
// Behind "Read more": what each option does (its effect).
//
// 🔴 AN ASK WITH NO CONTRACT IS DRAWN EXACTLY AS BEFORE: every helper here
// answers "" or the input unchanged for it (askContractOf is nil).
// ---------------------------------------------------------------------------

// The contract lines' words.
const (
	askRecommendedBadge = "Recommended"
	askWhyNowLabel      = "Why now:"
	askRecommendLabel   = "Recommend:"
	askUsedForLabel     = "Used for:"
	askNoAnswerLead     = "If no answer by "
	askReadMoreLabel    = "Read more"
	askPushRecPrefix    = "Rec: "
	askPushForPrefix    = "For: "
	askPushNoAnswer     = "No answer: "
)

// askContractOf is ask item it's contract when it is an officer's ask that
// met the contract; nil for every other item.
func askContractOf(it attentionItem) *attention.Contract {
	if it.Kind != attentionKindAsk || it.ask == nil {
		return nil
	}
	return it.ask.Contract
}

// askContractOptions is options in the order a contract ask draws them: the
// recommended option first, the rest in the asker's order; options
// unchanged for no contract or no recommendation.
func askContractOptions(c *attention.Contract, options []string) []string {
	if c == nil || c.Recommend == "" {
		return options
	}
	out := make([]string, 0, len(options))
	for _, o := range options {
		if o == c.Recommend {
			out = append(out, o)
		}
	}
	if len(out) == 0 {
		return options
	}
	for _, o := range options {
		if o != c.Recommend {
			out = append(out, o)
		}
	}
	return out
}

// askOptionInner is option o's button content and the attribute marking the
// recommended one: o escaped, and — on a contract ask's recommended option —
// the Recommended badge.
func askOptionInner(c *attention.Contract, o string) (inner, attr string) {
	inner = html.EscapeString(o)
	if c != nil && c.Recommend != "" && o == c.Recommend {
		return inner + ` <span class="` + ui.AskSummaryPillClass + `" data-ask-recommended-badge>` + askRecommendedBadge + `</span>`, ` data-ask-recommended`
	}
	return inner, ""
}

// askWhyNowHTML is a contract ask's why slot ("Why now: …"), "" for an
// item with no contract or no why.
func askWhyNowHTML(it attentionItem) string {
	if askContractOf(it) == nil || it.Why == nil || strings.TrimSpace(it.Why.Text) == "" {
		return ""
	}
	return `<div class="` + ui.AskWhyClass + `" data-ask-why="agent" data-ask-why-now><span class="font-semibold">` + askWhyNowLabel + `</span> ` +
		ui.AskTextHTML(it.Why.Text) + `</div>`
}

// askDeadlineWords is an ask's deadline as its no-answer line names it.
func askDeadlineWords(at time.Time) string { return at.UTC().Format("Jan 2, 15:04") + " UTC" }

// askContractLinesHTML is what a contract ask draws under its options: its
// recommendation (decision) or what the answer is used for (opinion), the
// no-answer line, and — behind Read more — each option's effect. "" for an
// item with no contract.
func askContractLinesHTML(it attentionItem) string {
	c := askContractOf(it)
	if c == nil {
		return ""
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-1" data-ask-contract="` + esc(c.Kind) + `">`)
	switch {
	case c.Recommend != "":
		line := `<span class="font-semibold">` + askRecommendLabel + `</span> ` + esc(c.Recommend)
		if c.RecommendWhy != "" {
			line += ` — ` + esc(c.RecommendWhy)
		}
		b.WriteString(`<p class="break-words text-sm text-fg" data-ask-recommend>` + line + `</p>`)
	case c.UsedFor != "":
		b.WriteString(`<p class="break-words text-sm text-fg" data-ask-used-for><span class="font-semibold">` + askUsedForLabel + `</span> ` + esc(c.UsedFor) + `</p>`)
	}
	if c.IfNoAnswer != "" {
		b.WriteString(`<p class="break-words text-xs text-fg2" data-ask-no-answer>` + askNoAnswerLead + `<time datetime="` + it.ask.ExpiresAt.UTC().Format(time.RFC3339) + `">` +
			esc(askDeadlineWords(it.ask.ExpiresAt)) + `</time>: ` + esc(c.IfNoAnswer) + `</p>`)
	}
	var effects strings.Builder
	for _, o := range askContractOptions(c, it.Options) {
		if e := c.EffectOf(it.Options, o); e != "" {
			effects.WriteString(`<dt class="font-semibold text-fg">` + esc(o) + `</dt><dd class="mb-1 text-fg2" data-ask-effect>` + esc(e) + `</dd>`)
		}
	}
	if effects.Len() > 0 {
		b.WriteString(`<details class="min-w-0 text-sm" data-ask-read-more><summary class="cursor-pointer select-none text-sm font-semibold text-fg2">` + askReadMoreLabel +
			`</summary><dl class="mt-2 flex min-w-0 flex-col break-words">` + effects.String() + `</dl></details>`)
	}
	b.WriteString(`</div>` + "\n")
	return b.String()
}

// askContractPushLines are a contract ask's notification lines between its
// headline and its options (the recommendation, or what the answer is used
// for) and after its options (the no-answer line), each one line; nil for
// an item with no contract.
func askContractPushLines(it attentionItem) (before, after []string) {
	c := askContractOf(it)
	if c == nil {
		return nil, nil
	}
	switch {
	case c.Recommend != "":
		before = append(before, push.CutClusters(askPushRecPrefix+pushLine(c.Recommend), attentionPushOptionsMax))
	case c.UsedFor != "":
		before = append(before, push.CutClusters(askPushForPrefix+pushLine(c.UsedFor), attentionPushOptionsMax))
	}
	if c.IfNoAnswer != "" {
		after = append(after, push.CutClusters(askPushNoAnswer+pushLine(c.IfNoAnswer), attentionPushOptionsMax))
	}
	return before, after
}
