package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// AN OUTREACH BATCH'S PROJECTS LINE, AT THE CARD'S BOUND AND ON A FAILED READ
// (batchProjects, stepUpBatchProjects): the line is fitted in whole names and
// keeps "no project"; a batch that cannot be read says so. The lines are
// written out here, never derived.

// Four 57-character projects, distinct from each other and from every other
// field of the fixture: together (234 runes, 246 with "no project") they
// overshoot the card's 200-rune projects line; three of them do not.
const (
	tLongProjectA = "example-alpha-storefront-launch-campaign-for-the-spring-x"
	tLongProjectB = "example-bravo-storefront-launch-campaign-for-the-spring-x"
	tLongProjectC = "example-charlie-storefront-launch-campaign-for-the-spring"
	tLongProjectD = "example-delta-storefront-launch-campaign-for-the-spring-x"
)

// longProjectBatch is a batch of follows, one per entry of ps (nil: none),
// ids 81 up.
func longProjectBatch(ps ...*string) plugins.OutreachBatch {
	officer, venue, plugin := "marketing:acme", "x", int64(3)
	b := plugins.OutreachBatch{ID: plugins.BatchID(7, officer, "2026-03-02"), Owner: 7, Officer: officer, Day: "2026-03-02"}
	var ids []int64
	for i, p := range ps {
		kind, ref, why := plugins.TargetFollow, "@person-"+strconv.Itoa(i), "Engaged with the launch thread."
		d := plugins.Draft{ID: int64(81 + i), OwnerID: 7, PluginID: &plugin, Venue: &venue, TargetKind: &kind, TargetRef: &ref, Officer: &officer,
			OutreachReason: &why, Status: plugins.DraftPending, CreatedAt: designNow, ExpiresAt: designNow.Add(time.Hour),
			CheckState: plugins.CheckSendable, Project: p}
		b.Entries = append(b.Entries, d)
		ids = append(ids, d.ID)
	}
	b.SHA256 = plugins.BatchSHA256(ids)
	return b
}

// batchStepUpCard is the stored step-up card (through CleanStepUp and its
// JSON, as an ask keeps it) for a decision of batch b sending approve, its
// batch read from store st.
func batchStepUpCard(t *testing.T, st plugins.Store, b plugins.OutreachBatch, approve []int64) attention.StepUpCard {
	t.Helper()
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.ext.Plugins = st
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
	return stored
}

// TestABatchsProjectsLineFitsTheCardInWholeNames: a projects line longer
// than the card holds shows whole names and says how many it left out, and
// KEEPS "no project" when a sent entry names none — the card's own cut
// (fence.Cut at 200 runes) would cut a name mid-word and drop it. CONTROL:
// a line that fits is drawn whole, nothing left out.
func TestABatchsProjectsLineFitsTheCardInWholeNames(t *testing.T) {
	a, b, c, d := tLongProjectA, tLongProjectB, tLongProjectC, tLongProjectD
	for _, tc := range []struct {
		what string
		ps   []*string
		want string
	}{
		{"four long projects and an entry with none", []*string{&a, &b, nil, &c, &d},
			tLongProjectA + ", " + tLongProjectB + ", " + tLongProjectC + ", no project …and 1 more"},
		{"four long projects", []*string{&a, &b, &c, &d},
			tLongProjectA + ", " + tLongProjectB + ", " + tLongProjectC + " …and 1 more"},
		{"control: three long projects and an entry with none (fits)", []*string{&a, nil, &b, &c},
			tLongProjectA + ", " + tLongProjectB + ", " + tLongProjectC + ", no project"},
	} {
		batch := longProjectBatch(tc.ps...)
		var send []int64
		for _, e := range batch.Entries {
			send = append(send, e.ID)
		}
		card := batchStepUpCard(t, batchProjectStore{batch: batch}, batch, send)
		if card.Projects != tc.want {
			t.Errorf("%s: the card's projects line\n %q\nwant\n %q", tc.what, card.Projects, tc.want)
		}
		if n := utf8.RuneCountInString(card.Projects); n > attention.MaxStepUpProjectsRunes {
			t.Errorf("%s: the projects line is %d runes, past the card's %d", tc.what, n, attention.MaxStepUpProjectsRunes)
		}
		if line := "\n" + attention.StepUpProjectsPrefix + tc.want + "\n"; !strings.Contains(card.Text(), line) {
			t.Errorf("%s: the phone's prompt does not carry %q:\n%s", tc.what, line, card.Text())
		}
	}
}

// errBatchStore is a store whose batch read fails.
type errBatchStore struct{ plugins.Store }

func (errBatchStore) OutreachBatch(context.Context, string) (plugins.OutreachBatch, error) {
	return plugins.OutreachBatch{}, errors.New("connection refused")
}

// TestABatchThatCannotBeReadSaysSoOnItsCard: when the step-up card cannot
// read the batch it SAYS its projects could not be read, on the card's page,
// feed card and prompt — never the blank a batch of no project draws.
// CONTROL: the same decision with the batch readable names its project.
func TestABatchThatCannotBeReadSaysSoOnItsCard(t *testing.T) {
	p := draftProject
	batch := projectBatch(&p, &p, &p)
	send := []int64{61, 62, 63}
	if got := batchStepUpCard(t, batchProjectStore{batch: batch}, batch, send).Projects; got != draftProject {
		t.Fatalf("control: the readable batch's projects line %q; want %q", got, draftProject)
	}
	card := batchStepUpCard(t, errBatchStore{}, batch, send)
	const want = "Projects: could not be read — check the Drafts tab"
	if got := attention.StepUpProjectsPrefix + card.Projects; got != want {
		t.Fatalf("the unreadable batch's projects line %q; want %q", got, want)
	}
	for face, got := range map[string]string{"the step-up card's page": stepUpCardHTML(&card), "the step-up card's feed": stepUpFeedHTML(&card)} {
		el, ok := parseAsks(t, got).first("data-stepup-projects")
		if !ok {
			t.Errorf("%s draws no projects line; want %q", face, want)
			continue
		}
		if el.text() != want {
			t.Errorf("%s: the projects line %q; want %q", face, el.text(), want)
		}
	}
	if !strings.Contains(card.Text(), "\n"+want+"\n") {
		t.Errorf("the phone's prompt does not carry %q:\n%s", want, card.Text())
	}
}
