package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// THE OWNER SEES THE PROJECT ON THE CARD THEY CONFIRM (migration 0195): an
// outbound draft's project decides which account its plugin posts from, so
// every face the owner approves it on says "Project: <name>" — the step-up
// card (its page, its Open-feed card and the phone's prompt), the Drafts
// tab's card and a chat's confirm card — and none says it for a draft filed
// without one. The literal line is written out here, never derived.

const tProjectLine = "Project: " + draftProject

// projectPostCard is an outbound post draft for the card tests, naming
// project p (nil: none). Its fields are distinct from the project, so no
// other field can draw the line.
func projectPostCard(p *string) plugins.DraftCard {
	plugin, venue, kind, officer := int64(3), "x", plugins.TargetPost, "marketing:acme"
	return plugins.DraftCard{Draft: plugins.Draft{ID: 52, PluginID: &plugin, Venue: &venue, TargetKind: &kind,
		Officer: &officer, Body: "Launch day: the new build is out.", Status: plugins.DraftPending, CreatedAt: designNow,
		ExpiresAt: designNow.Add(time.Hour), CheckState: plugins.CheckSendable, Project: p}, PluginLabel: "Acme relay"}
}

// projectFaces is every face the owner confirms draft dc on, by name: its
// HTML (the phone's prompt as text).
func projectFaces(t *testing.T, dc plugins.DraftCard) map[string]string {
	t.Helper()
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.ext.Plugins = chatDraftStore{card: dc}
	card := &attention.StepUpCard{Tool: pluginDraftDecideTool, Why: "w", Details: "d"}
	s.stepUpDraftCard(context.Background(), `{"id": 52, "decision": "approve", "body_sha256": "`+plugins.DraftBodySHA256(dc.Draft.Body)+`", "media_sha256": []}`, card)
	if card.Changed || card.Preview == "" {
		t.Fatalf("the step-up card was not filed for the draft: %+v", card)
	}
	// The card as an ask stores it: through its JSON, as the database does.
	clean, err := attention.CleanStepUp(card)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(clean)
	var stored attention.StepUpCard
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"the step-up card's page":    stepUpCardHTML(&stored),
		"the step-up card's feed":    stepUpFeedHTML(&stored),
		"the Drafts tab's card":      draftCardHTML(dc),
		"a chat's confirm card body": stepUpPostHTML(draftPostCard(dc), false),
		"the phone's prompt":         stored.Text(),
	}
}

// TestTheOwnerSeesTheProjectOnEveryFaceTheyConfirm: with a project, every
// face draws the line — on the HTML faces as its own element, the whole of
// its text — and the phone's prompt carries it; without one, no face says
// "Project". CONTROL: the faces without a project are drawn (they carry the
// post's text), so the absence is the line's.
func TestTheOwnerSeesTheProjectOnEveryFaceTheyConfirm(t *testing.T) {
	p := draftProject
	for face, got := range projectFaces(t, projectPostCard(&p)) {
		if face == "the phone's prompt" {
			if !strings.Contains(got, "\n"+tProjectLine+"\n") {
				t.Errorf("%s does not carry %q on its own line:\n%s", face, tProjectLine, got)
			}
			continue
		}
		line, ok := parseAsks(t, got).first("data-stepup-project")
		if !ok {
			t.Errorf("%s draws no project line; want %q", face, tProjectLine)
		} else if line.text() != tProjectLine {
			t.Errorf("%s: the project line %q; want %q", face, line.text(), tProjectLine)
		}
	}
	for face, got := range projectFaces(t, projectPostCard(nil)) {
		if !strings.Contains(got, "Launch day") {
			t.Errorf("control: %s does not draw the post:\n%s", face, got)
		}
		if strings.Contains(got, "Project") || strings.Contains(got, "data-stepup-project") {
			t.Errorf("%s names a project for a draft filed without one:\n%s", face, got)
		}
	}
}

// TestAStepUpCardNamingAnotherProjectIsNotTheWholeDraft: a stored step-up
// card whose project is not the draft's (filed before the draft's project
// was drawn, or naming another) is not a face an approval may be drawn on.
// CONTROL: the card naming the draft's own project is.
func TestAStepUpCardNamingAnotherProjectIsNotTheWholeDraft(t *testing.T) {
	p := draftProject
	dc := projectPostCard(&p)
	same := draftPostCard(dc)
	if !stepUpShowsWholeDraft(same, &dc, false) {
		t.Fatal("control: the card naming the draft's own project is not its whole draft")
	}
	for _, other := range []string{"", "other-project"} {
		c := *same
		c.Project = other
		if stepUpShowsWholeDraft(&c, &dc, false) {
			t.Errorf("a card naming project %q shows the whole draft of project %q", other, draftProject)
		}
	}
}
