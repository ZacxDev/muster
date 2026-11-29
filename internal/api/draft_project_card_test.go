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
	"github.com/ZacxDev/muster/internal/officers/builtin"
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
//
// An outreach batch's faces too (assertBatchProjectFaces): a batch can mix
// projects, so each entry says its own, and the step-up card and its
// prompt list the projects of the entries the call sends.
func TestTheOwnerSeesTheProjectOnEveryFaceTheyConfirm(t *testing.T) {
	p, q := draftProject, tOtherProject
	t.Run("an outreach batch mixing projects", func(t *testing.T) {
		b := projectBatch(&p, &q, nil)
		assertBatchProjectFaces(t, b, []int64{61, 62, 63}, "example-launch-7, example-store-2, no project")
		// Only what the call sends: the like and the follow of @kai rejected.
		assertBatchProjectFaces(t, b, []int64{61}, "example-launch-7")
	})
	t.Run("an outreach batch of one project", func(t *testing.T) {
		assertBatchProjectFaces(t, projectBatch(&q, &q, &q), []int64{61, 62, 63}, "example-store-2")
	})
	t.Run("an outreach batch without projects", func(t *testing.T) {
		assertBatchProjectFaces(t, projectBatch(nil, nil, nil), []int64{61, 62, 63}, "")
	})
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

// --- the outreach batch (a batch is one officer's day: it can mix projects) ---

// tOtherProject is a second project for the batch faces, distinct from
// draftProject and from every other field of the fixture.
const tOtherProject = "example-store-2"

// batchProjectStore serves one outreach batch and its entries' cards.
type batchProjectStore struct {
	plugins.Store
	batch plugins.OutreachBatch
}

func (b batchProjectStore) OutreachBatch(context.Context, string) (plugins.OutreachBatch, error) {
	return b.batch, nil
}

func (b batchProjectStore) DraftCard(_ context.Context, id int64) (plugins.DraftCard, error) {
	for _, d := range b.batch.Entries {
		if d.ID == id {
			return plugins.DraftCard{Draft: d, PluginLabel: "Acme relay"}, nil
		}
	}
	return plugins.DraftCard{}, plugins.ErrNotFound
}

// projectBatch is a batch of a follow of @riley, a like of post 1777 and a
// follow of @kai, naming projects ps (nil: none) in that order.
func projectBatch(ps ...*string) plugins.OutreachBatch {
	officer, venue, plugin := "marketing:acme", "x", int64(3)
	b := plugins.OutreachBatch{ID: plugins.BatchID(7, officer, "2026-03-02"), Owner: 7, Officer: officer, Day: "2026-03-02"}
	targets := []struct{ kind, ref string }{{plugins.TargetFollow, "@riley"}, {plugins.TargetLike, "1777"}, {plugins.TargetFollow, "@kai"}}
	var ids []int64
	for i, tg := range targets {
		kind, ref, why := tg.kind, tg.ref, "Engaged with the launch thread."
		d := plugins.Draft{ID: int64(61 + i), OwnerID: 7, PluginID: &plugin, Venue: &venue, TargetKind: &kind, TargetRef: &ref, Officer: &officer,
			OutreachReason: &why, Status: plugins.DraftPending, CreatedAt: designNow, ExpiresAt: designNow.Add(time.Hour),
			CheckState: plugins.CheckSendable, Project: ps[i]}
		b.Entries = append(b.Entries, d)
		ids = append(ids, d.ID)
	}
	b.SHA256 = plugins.BatchSHA256(ids)
	return b
}

// projectBatchFaces is every face the owner confirms batch b on, sending the
// entries approve: the Drafts tab's batch card, a chat's confirm card, the
// step-up card's page and feed card, the phone's prompt (text) and
// plugin_outbound_batch_get's JSON.
func projectBatchFaces(t *testing.T, b plugins.OutreachBatch, approve []int64) map[string]string {
	t.Helper()
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.ext.Plugins = batchProjectStore{batch: b}
	var cards []plugins.DraftCard
	for _, d := range b.Entries {
		cards = append(cards, plugins.DraftCard{Draft: d, PluginLabel: "Acme relay"})
	}
	_, groups, _ := groupBatches(cards)
	if len(groups) != 1 {
		t.Fatalf("the batch's cards are %d batches; want 1", len(groups))
	}
	args, _ := json.Marshal(map[string]any{"batch_id": b.ID, "batch_sha256": b.SHA256, "approve_ids": approve})
	card := s.stepUpCardFor(context.Background(), "host-a", toolCaller{asker: attention.Asker{Label: "work:1"}}, pluginOutboundBatchDecideTool, string(args), "w", "", "d")
	clean, err := attention.CleanStepUp(card)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(clean)
	var stored attention.StepUpCard
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	view, _ := json.Marshal(viewOf(b, s.readOutreachBatch(context.Background(), b)))
	return map[string]string{
		"the Drafts tab's batch card":   outreachBatchCardHTML(groups[0]),
		"a chat's batch confirm card":   s.chatCardHTML(context.Background(), officerScope{}, builtin.ChatCard{ID: 2, Kind: builtin.CardBatch, Officer: "marketing", BatchID: b.ID, BatchSHA256: b.SHA256}),
		"the batch step-up card's page": stepUpCardHTML(&stored),
		"the batch step-up card's feed": stepUpFeedHTML(&stored),
		"the batch's phone prompt":      stored.Text(),
		"plugin_outbound_batch_get":     string(view),
	}
}

// assertBatchProjectFaces checks batch b's faces, sending approve: every
// entry naming a project draws "Project: <it>" as its own element (and
// carries "project" in the tool's JSON), one naming none draws nothing; the
// step-up card's page, feed and prompt carry projects line want, near the
// top of the prompt (the app's 1000-character confirms cut). want "" means
// no face says "Project" at all.
func assertBatchProjectFaces(t *testing.T, b plugins.OutreachBatch, approve []int64, want string) {
	t.Helper()
	for face, got := range projectBatchFaces(t, b, approve) {
		// CONTROL: the face is drawn — the entries' people, or (a step-up
		// card names no entry) its batch.
		drawn := strings.Contains(got, "riley") && strings.Contains(got, "kai")
		if strings.HasPrefix(face, "the batch") {
			drawn = strings.Contains(got, "Outreach batch 7:marketing:acme@2026-03-02")
		}
		if !drawn {
			t.Errorf("control: %s is not drawn:\n%s", face, got)
		}
		switch face {
		case "plugin_outbound_batch_get":
			var v struct {
				Entries []map[string]any `json:"entries"`
			}
			if err := json.Unmarshal([]byte(got), &v); err != nil || len(v.Entries) != len(b.Entries) {
				t.Fatalf("%s: %v\n%s", face, err, got)
			}
			for i, d := range b.Entries {
				p, has := v.Entries[i]["project"]
				switch {
				case d.Project == nil && has:
					t.Errorf("%s: entry %d carries project %v; it was filed without one", face, d.ID, p)
				case d.Project != nil && p != *d.Project:
					t.Errorf("%s: entry %d's project %v; want %q", face, d.ID, p, *d.Project)
				}
			}
		case "the Drafts tab's batch card", "a chat's batch confirm card":
			key := "data-outreach-entry"
			if face == "a chat's batch confirm card" {
				ul, ok := parseAsks(t, got).first("data-chat-card-entries")
				if !ok {
					t.Fatalf("%s draws no entries:\n%s", face, got)
				}
				lis := ul.children()
				if len(lis) != len(b.Entries) {
					t.Fatalf("%s draws %d entries; want %d", face, len(lis), len(b.Entries))
				}
				for i, d := range b.Entries {
					assertEntryProject(t, face, lis[i], d)
				}
				continue
			}
			lis := parseAsks(t, got).all(key)
			if len(lis) != len(b.Entries) {
				t.Fatalf("%s draws %d entries; want %d", face, len(lis), len(b.Entries))
			}
			for i, d := range b.Entries {
				assertEntryProject(t, face, lis[i], d)
			}
		case "the batch's phone prompt":
			line := attention.StepUpProjectsPrefix + want
			i := strings.Index(got, "\n"+line+"\n")
			switch {
			case want == "":
				if strings.Contains(got, "Project") {
					t.Errorf("%s names a project for a batch filed without one:\n%s", face, got)
				}
			case i < 0:
				t.Errorf("%s does not carry %q on its own line:\n%s", face, line, got)
			case len([]rune(got[:i+1+len(line)])) > 1000:
				t.Errorf("%s carries %q past the app's 1000-character confirms cut", face, line)
			}
		default: // the step-up card's page and feed card
			p, ok := parseAsks(t, got).first("data-stepup-projects")
			switch {
			case want == "" && ok:
				t.Errorf("%s draws a projects line %q for a batch filed without one", face, p.text())
			case want != "" && !ok:
				t.Errorf("%s draws no projects line; want %q", face, attention.StepUpProjectsPrefix+want)
			case want != "" && p.text() != attention.StepUpProjectsPrefix+want:
				t.Errorf("%s: the projects line %q; want %q", face, p.text(), attention.StepUpProjectsPrefix+want)
			}
		}
		if want == "" && strings.Contains(got, "roject") {
			t.Errorf("%s names a project for a batch filed without one:\n%s", face, got)
		}
	}
}

// TestAStepUpCardsProjectsLineIsABatchsOnly: a card carrying a draft refuses
// a projects line (it would sit beside the draft's own Project, context and
// media lines, past the question's bound). CONTROL: the same card without a
// draft is taken, the line kept.
func TestAStepUpCardsProjectsLineIsABatchsOnly(t *testing.T) {
	c := attention.StepUpCard{Tool: pluginOutboundBatchDecideTool, Title: "t", Why: "w", Details: "d", Projects: "example-store-2"}
	got, err := attention.CleanStepUp(&c)
	if err != nil || got.Projects != "example-store-2" {
		t.Fatalf("control: a batch card's projects line was not kept: %v %+v", err, got)
	}
	c.DraftID = 52
	if _, err := attention.CleanStepUp(&c); err == nil || !strings.Contains(err.Error(), "projects line") {
		t.Errorf("a draft's card took a projects line: %v", err)
	}
}

// assertEntryProject checks entry li of batch face face draws draft d's
// project as its own element, or none for a draft filed without one.
func assertEntryProject(t *testing.T, face string, li asksNode, d plugins.Draft) {
	t.Helper()
	line, ok := li.first("data-outreach-project")
	switch {
	case d.Project == nil && ok:
		t.Errorf("%s: entry %d draws %q; it was filed without a project", face, d.ID, line.text())
	case d.Project != nil && !ok:
		t.Errorf("%s: entry %d draws no project line; want %q", face, d.ID, "Project: "+*d.Project)
	case d.Project != nil && line.text() != "Project: "+*d.Project:
		t.Errorf("%s: entry %d's project line %q; want %q", face, d.ID, line.text(), "Project: "+*d.Project)
	}
}
