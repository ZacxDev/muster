package api

import (
	"context"
	"encoding/json"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestCompleteEscalationRefusesTheFieldsOnAnHQOfficer: HQ delivers an HQ
// officer's escalations (with its own choices), so question, why, options
// and refs — each alone — are refused on its complete, never dropped; a
// complete without them passes. Literal messages, never the constants.
func TestCompleteEscalationRefusesTheFieldsOnAnHQOfficer(t *testing.T) {
	hq := officers.Officer{ID: "release:example-web"}
	const want = "question, why, options and refs are not served by officer release:example-web's HQ backend: put the question in the summary, and offer options as choices"
	for name, c := range map[string]struct {
		q, w string
		o    []string
		r    string
	}{
		"question": {q: "Roll back?"},
		"why":      {w: "It regressed."},
		"options":  {o: []string{"Yes", "No"}},
		"refs":     {r: `[{"kind":"draft","id":1}]`},
	} {
		for _, outcome := range []string{"escalated", "done"} {
			got, bad := completeEscalation(hq, outcome, c.q, c.w, c.o, json.RawMessage(c.r))
			if got != nil || bad != want {
				t.Errorf("%s on %s: %+v, %q; want the refusal", name, outcome, got, bad)
			}
		}
	}
	if got, bad := completeEscalation(hq, "escalated", "", "  ", nil, json.RawMessage("null")); got != nil || bad != "" {
		t.Fatalf("an HQ escalation without the fields: %+v, %q; want it passed", got, bad)
	}
}

// TestAnHQOfficersCompleteWithAQuestionReachesNoHQ: through the tool, an HQ
// officer's escalation sending question is refused with the message, nothing
// reaches the HQ API and the item stays claimed; the same escalation without
// it is sent (the positive control).
func TestAnHQOfficersCompleteWithAQuestionReachesNoHQ(t *testing.T) {
	r := newKubeOfficerRig(t)
	ctx := context.Background()
	judge := r.addNamed(offKJudge+"1", 2431)
	item := r.hq.AddTieredItem(offK, "followup.check", "question-refused", officers.TierJudgement)
	r.hq.SetClaim(item, judge.Name, time.Now().Add(10*time.Minute))
	r.hq.ResetRequests()
	out := r.s.dispatchAgentTool(ctx, judge, completeTool, `{"item_id":"`+item+`","outcome":"escalated","summary":"s","question":"Roll back?","why":"It regressed."}`)
	if !isToolErr(out) || !strings.Contains(out, "are not served by officer "+offK+"'s HQ backend") {
		t.Fatalf("an HQ escalation with question: %s, want muster's refusal", out)
	}
	if n := len(completeRequests(r.hq)); n != 0 || r.hq.Item(item).Status != "claimed" {
		t.Fatalf("%d complete request(s) reached HQ, item %s; want none, still claimed", n, r.hq.Item(item).Status)
	}
	if out := r.s.dispatchAgentTool(ctx, judge, completeTool, `{"item_id":"`+item+`","outcome":"escalated","summary":"s"}`); isToolErr(out) {
		t.Fatalf("the positive control was refused: %s", out)
	}
	if n := len(completeRequests(r.hq)); n != 1 {
		t.Fatalf("the positive control sent %d complete request(s), want 1", n)
	}
}

// TestCompleteEscalationFieldsOnlyEscalated: on a builtin officer the fields
// belong to outcome escalated: on any other outcome each alone is refused
// with the one message; without them the complete passes, and with them on
// an escalation they become its ask (the positive control).
func TestCompleteEscalationFieldsOnlyEscalated(t *testing.T) {
	b := officers.Officer{ID: "marketing:example", Backend: officers.BackendBuiltin}
	const want = "question, why, options and refs are for outcome escalated only: complete without them, or escalate"
	for _, outcome := range []string{"done", "no_action"} {
		for name, c := range map[string]struct {
			q, w string
			o    []string
			r    string
		}{
			"question": {q: "Post it?"},
			"why":      {w: "Unsure."},
			"options":  {o: []string{"Yes", "No"}},
			"refs":     {r: `[{"kind":"item","id":4}]`},
		} {
			got, bad := completeEscalation(b, outcome, c.q, c.w, c.o, json.RawMessage(c.r))
			if got != nil || bad != want {
				t.Errorf("%s on %s: %+v, %q; want %q", name, outcome, got, bad, want)
			}
		}
		if got, bad := completeEscalation(b, outcome, "", "", nil, nil); got != nil || bad != "" {
			t.Errorf("%s without the fields: %+v, %q; want it passed", outcome, got, bad)
		}
	}
	got, bad := completeEscalation(b, "escalated", "Post it?", "Unsure.", []string{"Yes", "No"}, nil)
	if bad != "" || got == nil || got.Question != "Post it?" || got.Why != "Unsure." {
		t.Fatalf("an escalation with them: %+v, %q; want its ask", got, bad)
	}
}

// TestAskEscalationLine: what answering and dismissing an escalation do, in
// plain words, naming the officer as the card does.
func TestAskEscalationLine(t *testing.T) {
	if got := askEscalationLine("Marketing officer (Example)", nil); got != "Answering sends your reply to Marketing officer (Example). Dismissing leaves it waiting." {
		t.Fatalf("askEscalationLine = %q", got)
	}
}

// TestTheTimeCapAsksLineSaysDropItCloses: the wall-time cap's escalation
// (officers.OverrunEscalation) answers "Try again" (back to the officer) or
// "Drop it" (the item closes, nothing done). Its card's line under the
// buttons must say which closes it, from the escalation's DropOn as
// officerNoticeAsk carries it, never "Answering sends your reply" for both.
func TestTheTimeCapAsksLineSaysDropItCloses(t *testing.T) {
	ctx := &attention.ItemContext{Officer: "marketing:example", ItemID: 7, Kind: "manual.run", Subject: "s"}
	n := builtin.DueNotice{Officer: "marketing:example", Item: 7, Summary: "stopped",
		Escalation: &officers.EscalationAsk{Question: "q", Why: "w",
			Options: []string{officers.OverrunTryAgain, officers.OverrunDropIt}, DropOn: []string{officers.OverrunDropIt}}}
	nw := officerNoticeAsk(n, ctx)
	h := askEscalationLineHTML("k", nw.Context)
	want := "“Drop it” closes it with nothing done; any other answer goes back to " + ui.OfficerSourceName("marketing:example") + ". Dismissing leaves it waiting."
	if !strings.Contains(h, html.EscapeString(want)) {
		t.Fatalf("time-cap line = %q, want it to contain %q", h, want)
	}
	if strings.Contains(h, "Answering sends your reply") {
		t.Fatalf("time-cap line still says every answer goes to the officer: %q", h)
	}
	// An officer's own escalation (no DropOn) keeps the plain line.
	n.Escalation.DropOn = nil
	if h := askEscalationLineHTML("k", officerNoticeAsk(n, ctx).Context); !strings.Contains(h, "Answering sends your reply to") {
		t.Fatalf("officer escalation line = %q", h)
	}
}

// TestItemKindWordsKnowsTheKindsThisPackageAndTheStoreName: the one kind
// table (officers.ItemKindWords) spells "manual.run" and "draft.refused" as
// literals; this pins it to the constants those kinds are written with, so
// a renamed kind cannot fall through to "A piece of work" unnoticed.
func TestItemKindWordsKnowsTheKindsThisPackageAndTheStoreName(t *testing.T) {
	for kind, want := range map[string]string{runNowKind: "A run you asked for", builtin.DraftRefusedKind: "A refused draft"} {
		if got := itemKindWords(kind); got != want {
			t.Errorf("itemKindWords(%q) = %q, want %q", kind, got, want)
		}
	}
}

// TestDraftRefStateNeverShowsTheRawStatus: a draft status muster has no
// words for reads as plain words on the card, never the enum (which its ⓘ
// carries); the known ones keep theirs.
func TestDraftRefStateNeverShowsTheRawStatus(t *testing.T) {
	if got, final := draftRefState(plugins.Draft{Status: plugins.DraftStatus("held_by_plugin")}); got != "State not known" || final {
		t.Fatalf("an unknown status: %q final %v; want \"State not known\", not final", got, final)
	}
	for st, want := range map[plugins.DraftStatus]string{plugins.DraftPending: "Waiting for your decision", plugins.DraftRejected: "Rejected — not sent",
		plugins.DraftUnconfirmed: "Unconfirmed — it may have gone out"} {
		if got, _ := draftRefState(plugins.Draft{Status: st}); got != want {
			t.Errorf("%s: %q, want %q", st, got, want)
		}
	}
}
