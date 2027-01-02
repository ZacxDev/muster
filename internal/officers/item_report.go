package officers

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/textscreen"
)

// ---------------------------------------------------------------------------
// A BUILTIN OFFICER'S ITEM REPORT: a HEADLINE and four short SECTIONS the
// officer writes for its owner when it finishes an item (officer_complete's
// headline, checked, did, proposes and needs_you), stored on the item
// (officer_items.headline and report_*). The officer page's Activity tab
// titles the item's row with the headline and draws the sections in its
// detail; the item's summary stays the full report, behind a disclosure.
//
// 🔴 REFUSED, NEVER GUESSED: a builtin officer's officer_complete that
// finishes an item (outcome done, no_action or escalated) without a headline
// is refused with ItemReportNeedsHeadline — one fixed message naming the
// field — so the instance retries with one. muster never derives a headline
// from the summary. A headline that is not one plain line of at most
// MaxItemHeadlineRunes, or a section over MaxItemSectionRunes, is refused
// the same way (naming the field), never cut: what the owner reads is what
// the officer wrote.
//
// The top layer of muster has no ids, links or code, so neither do these:
// a link or a backtick in any of them is refused (links go in `links`, the
// detail in the summary). An id cannot be told from a word mechanically; the
// tool's description asks for none.
// ---------------------------------------------------------------------------

// The bounds of an item report.
const (
	// MaxItemHeadlineRunes bounds the headline: one line on an activity row
	// (the same bound as an ask's headline, attention.MaxHeadlineRunes).
	MaxItemHeadlineRunes = 80
	// MaxItemSectionRunes bounds each section: a few short sentences.
	MaxItemSectionRunes = 600
)

// ItemReport is what an officer wrote for its owner about a finished item:
// its headline and the sections it filled ("" for one it left out).
type ItemReport struct {
	Headline string
	Checked  string
	Did      string
	Proposes string
	NeedsYou string
}

// ItemReportNeedsHeadline is THE refusal of a builtin officer's finishing
// officer_complete without a headline: what to send, worded for the
// instance, which retries with it.
const ItemReportNeedsHeadline = "headline is required with outcome done, no_action or escalated: ONE plain line for your owner, at most 80 characters, " +
	"saying what this item came to (e.g. \"Replied to two comments on the spring post\" or \"Checked the queue: nothing new\"). " +
	"Write it for a person who has not read the item: no ids, links, code or item kinds. " +
	"Optional, each at most 600 characters of plain text: checked (what you looked at), did (what you changed or did), " +
	"proposes (what you suggest your owner decide) and needs_you (what you need from your owner). Call " + ToolComplete + " again with them."

// ItemReportFieldsNotForJudgement is the refusal of a report on outcome
// needs_judgement: the item is not finished, and the judgement instance that
// finishes it writes its own.
const ItemReportFieldsNotForJudgement = "headline, checked, did, proposes and needs_you finish an item: with outcome " + OutcomeNeedsJudgement +
	" the item is not finished, so send none of them (the judgement instance that finishes it writes them)"

// FinishesItem reports whether a complete with outcome finishes the item (and
// so takes an item report): done, no_action and escalated do;
// needs_judgement hands it on.
func FinishesItem(outcome string) bool {
	return outcome == StatusDone || outcome == "no_action" || outcome == StatusEscalated
}

// CheckItemReport is a builtin officer's complete's headline and sections as
// the item stores them, or why they are refused (one sentence for the
// instance, naming the field). With an outcome that finishes the item the
// headline is required (ItemReportNeedsHeadline); with needs_judgement none
// may be sent (ItemReportFieldsNotForJudgement) and the report is nil.
func CheckItemReport(outcome, headline, checked, did, proposes, needsYou string) (*ItemReport, string) {
	if !FinishesItem(outcome) {
		for _, v := range []string{headline, checked, did, proposes, needsYou} {
			if strings.TrimSpace(v) != "" {
				return nil, ItemReportFieldsNotForJudgement
			}
		}
		return nil, ""
	}
	h := textscreen.NormalizeAgentText(headline)
	if strings.ContainsAny(h, "\r\n  ") {
		return nil, "headline must be ONE line (it titles the item's row): put the rest in did, proposes or the summary"
	}
	h = strings.Join(strings.Fields(h), " ")
	if h == "" {
		return nil, ItemReportNeedsHeadline
	}
	if bad := plainRefusal("headline", h); bad != "" {
		return nil, bad
	}
	if n := utf8.RuneCountInString(h); n > MaxItemHeadlineRunes {
		return nil, fmt.Sprintf("headline is %d characters; it must be at most %d: say what the item came to in one short line (the detail goes in did, proposes or the summary)", n, MaxItemHeadlineRunes)
	}
	r := &ItemReport{Headline: h}
	for _, f := range []struct {
		name string
		in   string
		out  *string
	}{{"checked", checked, &r.Checked}, {"did", did, &r.Did}, {"proposes", proposes, &r.Proposes}, {"needs_you", needsYou, &r.NeedsYou}} {
		v := sectionText(textscreen.NormalizeAgentText(f.in))
		if v == "" {
			continue
		}
		if bad := plainRefusal(f.name, v); bad != "" {
			return nil, bad
		}
		if n := utf8.RuneCountInString(v); n > MaxItemSectionRunes {
			return nil, fmt.Sprintf("%s is %d characters; it must be at most %d: a few short plain sentences (the detail goes in the summary)", f.name, n, MaxItemSectionRunes)
		}
		*f.out = v
	}
	return r, ""
}

// sectionText is a section as it is stored: each line's runs of space folded
// and trimmed, blank lines dropped, the lines joined by one line break.
func sectionText(s string) string {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// plainRefusal is why field's text v is refused for the top layer — an
// invisible character, a link or code — or "".
func plainRefusal(field, v string) string {
	if bad := textscreen.HiddenCharRefusal(v); bad != "" {
		return field + ": " + bad
	}
	low := strings.ToLower(v)
	if strings.Contains(low, "://") || strings.Contains(low, "www.") {
		return field + " must not hold a link: your owner reads it as plain words (put links in links, the detail in the summary)"
	}
	if strings.Contains(v, "`") {
		return field + " must not hold code: write it in plain words (the detail goes in the summary)"
	}
	return ""
}

// KnownItemKindWords is an item's kind as a person reads it, and whether the
// kind has words of its own (ItemKindWords' table without its fallback).
func KnownItemKindWords(kind string) (string, bool) {
	if w := ItemKindWords(kind); w != unknownItemKindWords {
		return w, true
	}
	return "", false
}
