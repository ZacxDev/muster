package officers

import (
	"strings"
	"testing"
)

// TestCheckItemReport pins the item report's contract: a finishing outcome
// needs a headline (exactly ItemReportNeedsHeadline when it is missing or
// blank); the headline is one line of at most 80 characters with no link,
// code or hidden character; each section is at most 600 characters, kept
// with its line breaks and its runs of space folded; needs_judgement takes
// none and gives no report.
func TestCheckItemReport(t *testing.T) {
	for _, outcome := range []string{"done", "no_action", "escalated"} {
		for _, h := range []string{"", "   ", "\t \u00a0"} {
			if r, bad := CheckItemReport(outcome, h, "", "Replied to two people.", "", ""); r != nil || bad != ItemReportNeedsHeadline {
				t.Errorf("%s with headline %q: %+v %q; want the headline refusal", outcome, h, r, bad)
			}
		}
	}
	for name, c := range map[string]struct{ headline, did, want string }{
		"two lines":    {"Replied to two people\nand liked a post", "", "headline must be ONE line"},
		"CR":           {"Replied\rto two", "", "headline must be ONE line"},
		"81 runes":     {strings.Repeat("ü", 81), "", "headline is 81 characters; it must be at most 80"},
		"a link":       {"Read https://example.com/a", "", "headline must not hold a link"},
		"www":          {"Read www.example.com", "", "headline must not hold a link"},
		"code":         {"Ran `make`", "", "headline must not hold code"},
		"hidden":       {"Replied\u200bto two", "", "headline: it carries an invisible"},
		"long section": {"Replied", strings.Repeat("ü", 601), "did is 601 characters; it must be at most 600"},
		"section link": {"Replied", "See http://x.example", "did must not hold a link"},
		"section code": {"Replied", "Ran `ls`", "did must not hold code"},
		"section bidi": {"Replied", "Replied\u202eto", "did: it carries an invisible"},
	} {
		r, bad := CheckItemReport("done", c.headline, "", c.did, "", "")
		if r != nil || !strings.HasPrefix(bad, c.want) {
			t.Errorf("%s: %+v %q; want a refusal starting %q", name, r, bad, c.want)
		}
	}
	r, bad := CheckItemReport("escalated", "  Wants your   call on Friday  ", " Looked  at the queue ", "Replied.\n\n  Liked   three posts. \n", strings.Repeat("ü", 600), "A photo.")
	if bad != "" || r == nil {
		t.Fatalf("a good report refused: %q", bad)
	}
	want := ItemReport{Headline: "Wants your call on Friday", Checked: "Looked at the queue", Did: "Replied.\nLiked three posts.", Proposes: strings.Repeat("ü", 600), NeedsYou: "A photo."}
	if *r != want {
		t.Fatalf("stored %+v\nwant   %+v", *r, want)
	}
	if r, bad := CheckItemReport("done", strings.Repeat("ü", 80), "", "", "", ""); bad != "" || r.Headline != strings.Repeat("ü", 80) {
		t.Fatalf("an 80-character headline: %+v %q", r, bad)
	}
	// needs_judgement: none taken, none needed.
	if r, bad := CheckItemReport(OutcomeNeedsJudgement, "", "", "", "", ""); r != nil || bad != "" {
		t.Fatalf("needs_judgement with no report: %+v %q", r, bad)
	}
	for _, f := range []int{0, 1, 2, 3, 4} {
		v := make([]string, 5)
		v[f] = "Something"
		if r, bad := CheckItemReport(OutcomeNeedsJudgement, v[0], v[1], v[2], v[3], v[4]); r != nil || bad != ItemReportFieldsNotForJudgement {
			t.Errorf("needs_judgement with field %d: %+v %q", f, r, bad)
		}
	}
}

// TestKnownItemKindWords: a kind with words of its own is known; any other
// is not (ItemKindWords' "A piece of work" is never returned as known).
func TestKnownItemKindWords(t *testing.T) {
	if w, ok := KnownItemKindWords("plugin.reply"); !ok || w != "A reply to one of your posts" {
		t.Fatalf("plugin.reply: %q %v", w, ok)
	}
	if w, ok := KnownItemKindWords("acme.daily-check"); ok || w != "" {
		t.Fatalf("an unknown kind: %q %v", w, ok)
	}
}
