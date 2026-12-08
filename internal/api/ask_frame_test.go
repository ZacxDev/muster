package api

import (
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
)

// ---------------------------------------------------------------------------
// ONE CARD FOR EVERY ASK (ask_frame.go): these are STRUCTURE tests, never
// wording — every ask kind is drawn in the same frame, on the Asks feed's card
// and the card drawn with a return (the morning report's, an officer page's
// Needs you), its parts (data-ask-part) in one order.
// ---------------------------------------------------------------------------

// askPartsIn is the frame parts h draws (askFrameMarkers), in document
// order of each part's first marker.
func askPartsIn(h string) []string {
	at := map[string]int{}
	for part, markers := range askFrameMarkers {
		for _, m := range markers {
			if i := strings.Index(h, m); i >= 0 && (at[part] == 0 || i+1 < at[part]) {
				at[part] = i + 1
			}
		}
	}
	var out []string
	for part := range at {
		out = append(out, part)
	}
	sort.Slice(out, func(i, j int) bool { return at[out[i]] < at[out[j]] })
	return out
}

// inFrameOrder reports whether parts follow askFrameOrder.
func inFrameOrder(parts []string) bool {
	rank := map[string]int{}
	for i, p := range askFrameOrder {
		rank[p] = i
	}
	last := -1
	for _, p := range parts {
		r, ok := rank[p]
		if !ok || r < last {
			return false
		}
		last = r
	}
	return true
}

// hasPart reports whether h draws part (any of its markers).
func hasPart(h, part string) bool {
	for _, m := range askFrameMarkers[part] {
		if strings.Contains(h, m) {
			return true
		}
	}
	return false
}

// frameKinds is one ask of every kind, as its item, with the parts its frame
// must draw.
func frameKinds() []struct {
	name string
	it   attentionItem
	want []string
} {
	at := time.Unix(1_700_000_000, 0)
	officer := attention.Ask{ID: 901, Owner: 1, Asker: attention.Asker{System: true, Label: officerAskLabel("marketing:example")},
		Question: "Post the launch thread again?", Options: []string{"Post it", "Leave it"}, Status: attention.Open, CreatedAt: at,
		Why: &attention.AskWhy{Text: "It may not have gone out."},
		Context: &attention.ItemContext{Officer: "marketing:example", ItemID: 746, Kind: "plugin.note", Subject: "plugin:8:posts", Escalated: true,
			More: "A long account.", Source: &attention.SourceMessage{Plugin: "p", MessageID: 3, Body: "RAW SOURCE BODY"}}}
	officerIt := askItem(officer)
	officerIt.refCards = []askRefCard{{Kind: "draft", Title: "Post on X", State: "Sent", Final: true},
		{Kind: "item", ItemID: 746, Chip: "Note · waiting", Title: "A note from its plugin", State: "Waiting on an answer"}}
	officerIt.officerPage = "/officers/marketing:example"
	chief := attention.Ask{ID: 902, Owner: 1, Asker: attention.Asker{AgentID: 7, Label: "chief"}, OwnerCard: true,
		Question: "Start the billing migration today?", Options: []string{"Yes", "No"}, Status: attention.Open, CreatedAt: at,
		Why: &attention.AskWhy{Text: "The window closes tonight."}}
	app := attention.Ask{ID: 903, Owner: 1, Asker: attention.Asker{AgentID: 8, Label: "importer"},
		Question: "Which bucket holds the export?", Status: attention.Open, CreatedAt: at,
		Why: &attention.AskWhy{Focus: "Nightly export", Last: "I found two buckets."}}
	stepUp := attention.Ask{ID: 904, Owner: 1, Asker: attention.Asker{System: true, Label: "step-up"}, Options: []string{"Confirm", "Refuse"},
		Status: attention.Open, CreatedAt: at,
		StepUp: &attention.StepUpCard{Tool: "plugin_draft_decide", Title: "Post to X?", Why: "Launch announcement", Asker: "work:1",
			Preview: "We launched today.", Venue: "X", Platform: "x", Target: "post", DraftID: 5, Details: "A session asks to approve the draft."}}
	job := attention.Ask{ID: 905, Owner: 1, Kind: attention.KindNotice, Asker: attention.Asker{System: true, Label: hostJobNoticeLabelPrefix + "backup"},
		Question: "backup failed", Status: attention.Open, CreatedAt: at, Why: &attention.AskWhy{Text: "It failed twice in a row."}}
	jobIt := noticeItem(job, nil, nil)
	jobIt.hostJob = &hostJobCard{ask: 905, headline: "Backup failed", tail: "disk full"}
	return []struct {
		name string
		it   attentionItem
		want []string
	}{
		{"officer escalation", officerIt, []string{askPartWho, askPartSource, askPartHeadline, askPartWhy, askPartRefs, askPartAnswer, askPartMore, askPartDetails}},
		{"chief", askItem(chief), []string{askPartWho, askPartHeadline, askPartWhy, askPartAnswer}},
		{"app ask", askItem(app), []string{askPartWho, askPartHeadline, askPartWhy, askPartAnswer}},
		{"step-up", askItem(stepUp), []string{askPartWho, askPartHeadline}},
		{"job notice", jobIt, []string{askPartWho, askPartHeadline, askPartWhy}},
	}
}

// TestEveryAskKindIsDrawnInTheOneFrame (g): each kind's card draws who,
// headline and — where the kind has them — its source row, why, refs,
// answer, the officer's
// account and Details, in the frame's one order, on the Asks feed's card and
// the card drawn with a return alike.
func TestEveryAskKindIsDrawnInTheOneFrame(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	for _, k := range frameKinds() {
		for face, h := range map[string]string{
			"feed card":                       askFeedCardHTML(k.it, now),
			"morning report / Needs-you card": attentionItemHTML(k.it, now, "/s/x"),
		} {
			got := askPartsIn(h)
			if !inFrameOrder(got) {
				t.Errorf("%s on the %s: parts %v are not in the frame's order %v", k.name, face, got, askFrameOrder)
			}
			for _, p := range k.want {
				if !hasPart(h, p) {
					t.Errorf("%s on the %s: no %q part (parts %v)", k.name, face, p, got)
				}
			}
		}
	}
}

// headlineAt is where h's headline part begins (its first marker), or
// len(h) when it draws none.
func headlineAt(h string) int {
	at := len(h)
	for _, m := range askFrameMarkers[askPartHeadline] {
		if i := strings.Index(h, m); i >= 0 && i < at {
			at = i
		}
	}
	return at
}

// TestTheOfficerSourceDumpIsInAClosedDetails (h): the outside message an
// officer's ask is about — the raw dump that used to be drawn open under the
// question — is inside the frame's Details, which is closed, on both cards;
// the headline above it is the question alone.
func TestTheOfficerSourceDumpIsInAClosedDetails(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	it := frameKinds()[0].it
	details := regexp.MustCompile(`(?s)<details[^>]*data-ask-part="details"[^>]*>.*?</details>`)
	for face, h := range map[string]string{"feed card": askFeedCardHTML(it, now), "morning report / Needs-you card": attentionItemHTML(it, now, "/s/x")} {
		d := details.FindString(h)
		if d == "" {
			t.Fatalf("%s: no Details part:\n%s", face, h)
		}
		if strings.Contains(d[:strings.Index(d, ">")], " open") {
			t.Errorf("%s: the Details part is open by default: %s", face, d[:strings.Index(d, ">")+1])
		}
		if !strings.Contains(d, "data-officer-source-body>RAW SOURCE BODY</pre>") {
			t.Errorf("%s: the source body is not inside Details:\n%s", face, d)
		}
		if strings.Count(h, "RAW SOURCE BODY") != 1 {
			t.Errorf("%s: the source body is drawn outside Details too", face)
		}
		// The feed card draws the headline (ask_headline.go: this one-line
		// question is its own); the card drawn with a return, the question.
		if !strings.Contains(h, `data-attention-text>Post the launch thread again?</`) && !strings.Contains(h, `data-ask-headline-text>Post the launch thread again?</`) {
			t.Errorf("%s: the headline is not the question alone:\n%s", face, h)
		}
		// The escalation's mechanics line sits under the answer, the item's
		// ids behind its ⓘ — never in the headline.
		if !strings.Contains(h, "Answering sends your reply to Marketing officer (Example). Dismissing leaves it waiting.") {
			t.Errorf("%s: no line saying what answering and dismissing do", face)
		}
		head := h[:headlineAt(h)]
		if strings.Contains(head, "746") || strings.Contains(head, "plugin.note") {
			t.Errorf("%s: an id or item kind above the headline", face)
		}
	}
}
