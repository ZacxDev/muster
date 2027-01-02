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
// (attention.Contract, migration 0251; docs/attention.md "A contract ask")
//
// Glanceable, with nothing to expand: the decision line (the ask's headline,
// as every ask's), "Why now: …" in the why slot, the options IN THE
// OFFICER'S ORDER with the recommended one marked Recommended
// (data-ask-recommended), and under them the badge's reason (decision) or
// "Used for: …" (opinion), then the no-answer line — a decision's "If no
// answer: <its on_expiry option>", qualified when it is NOT applied to this
// ask — by the ask's own snapshot, exactly what expiry acts on
// (askDefaultApplies) — and any other kind's "If no answer by <deadline>:
// …". Behind "Read more": what each option does.
//
// 🔴 AN ASK WITH NO CONTRACT IS DRAWN EXACTLY AS BEFORE: every helper here
// answers "" or the input unchanged for it (askContractOf is nil).
// ---------------------------------------------------------------------------

// The contract lines' words.
const (
	askRecommendedBadge = "Recommended"
	askWhyNowLabel      = "Why now:"
	askUsedForLabel     = "Used for:"
	askNoAnswerLabel    = "If no answer:"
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

// askRecommendedBadgeHTML is the Recommended badge.
const askRecommendedBadgeHTML = `<span class="` + ui.AskSummaryPillClass + `" data-ask-recommended-badge>` + askRecommendedBadge + `</span>`

// askOptionInner is option o's button content and the attribute marking the
// recommended one: o escaped, and — on a contract ask's recommended option —
// the Recommended badge.
func askOptionInner(c *attention.Contract, o string) (inner, attr string) {
	inner = html.EscapeString(o)
	if c != nil && c.Recommend != "" && o == c.Recommend {
		return inner + ` ` + askRecommendedBadgeHTML, ` data-ask-recommended`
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

// askDay is a day as the no-answer line names it.
func askDay(at time.Time) string { return at.UTC().Format("Jan 2, 15:04") + " UTC" }

// askDefaultApplies reports whether contract ask it's no-answer default IS
// applied at its deadline: EXACTLY what expiry decides
// (officers.ApplyAtExpiry) — the ask's own snapshot, taken when it was filed
// against its own deadline (c.DefaultApplies; never the time a sweep runs),
// unless its officer has switched defaults off since (it.defaultOff).
func askDefaultApplies(it attentionItem, c *attention.Contract) bool {
	return c.DefaultApplies && !it.defaultOff
}

// askNoAnswerHTML is a contract ask's no-answer line: a decision's default
// option — with, when it is NOT applied to this ask, why and what happens
// instead — any other kind's if_no_answer by its deadline.
func askNoAnswerHTML(it attentionItem, c *attention.Contract) string {
	esc := html.EscapeString
	if c.Kind == attention.ContractDecision && c.OnExpiry != "" {
		line := `<span class="font-semibold">` + askNoAnswerLabel + `</span> <span data-ask-default>` + esc(c.OnExpiry) + `</span>`
		if c.IfNoAnswer != "" {
			line += ` — ` + esc(c.IfNoAnswer)
		}
		switch {
		case askDefaultApplies(it, c):
		case c.DefaultNever || it.defaultOff:
			line += ` <span data-ask-default-pending>(never applied: defaults are off, so it comes back to you)</span>`
		default:
			line += ` <span data-ask-default-pending>(not applied to this ask: it comes back to you; defaults apply from <time datetime="` +
				c.DefaultFrom.UTC().Format(time.RFC3339) + `">` + esc(askDay(c.DefaultFrom)) + `</time>)</span>`
		}
		return `<p class="break-words text-xs text-fg2" data-ask-no-answer>` + line + `</p>`
	}
	if c.IfNoAnswer == "" {
		return ""
	}
	return `<p class="break-words text-xs text-fg2" data-ask-no-answer>` + askNoAnswerLead + `<time datetime="` + it.ask.ExpiresAt.UTC().Format(time.RFC3339) + `">` +
		esc(askDay(it.ask.ExpiresAt)) + `</time>: ` + esc(c.IfNoAnswer) + `</p>`
}

// askContractLinesHTML is what a contract ask draws under its options: the
// recommendation's reason beside its badge (decision) or what the answer is
// used for (opinion), the no-answer line, and — behind Read more — each
// option's effect. "" for an item with no contract.
func askContractLinesHTML(it attentionItem) string {
	c := askContractOf(it)
	if c == nil {
		return ""
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-1" data-ask-contract="` + esc(c.Kind) + `">`)
	switch {
	case c.Recommend != "" && c.RecommendWhy != "":
		b.WriteString(`<p class="break-words text-sm text-fg" data-ask-recommend>` + askRecommendedBadgeHTML + ` ` + esc(c.RecommendWhy) + `</p>`)
	case c.UsedFor != "":
		b.WriteString(`<p class="break-words text-sm text-fg" data-ask-used-for><span class="font-semibold">` + askUsedForLabel + `</span> ` + esc(c.UsedFor) + `</p>`)
	}
	b.WriteString(askNoAnswerHTML(it, c))
	var effects strings.Builder
	for _, o := range it.Options {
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
// for) and after its options (the no-answer line: a decision's default
// option), each one line; nil for an item with no contract.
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
	switch {
	case c.Kind == attention.ContractDecision && c.OnExpiry != "" && askDefaultApplies(it, c):
		after = append(after, push.CutClusters(askPushNoAnswer+pushLine(c.OnExpiry), attentionPushOptionsMax))
	case c.Kind == attention.ContractDecision && c.OnExpiry != "" && (c.DefaultNever || it.defaultOff):
		after = append(after, push.CutClusters(askPushNoAnswer+"comes back to you (never applied: defaults are off)", attentionPushOptionsMax))
	case c.Kind == attention.ContractDecision && c.OnExpiry != "":
		after = append(after, push.CutClusters(askPushNoAnswer+"comes back to you ("+pushLine(c.OnExpiry)+" not applied yet)", attentionPushOptionsMax))
	case c.IfNoAnswer != "":
		after = append(after, push.CutClusters(askPushNoAnswer+pushLine(c.IfNoAnswer), attentionPushOptionsMax))
	}
	return before, after
}
