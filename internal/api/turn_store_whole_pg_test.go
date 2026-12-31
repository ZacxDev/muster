package api

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// readerBetweenRows is the real store with an open chat reading beside it:
// after EVERY row the turn's end stores, read runs, on a connection of its own
// — the re-read a page makes on the turn's end, at the worst moment it can
// land, every time.
type readerBetweenRows struct {
	*agents.PGStore
	read func(stored agents.ChatMessage)
}

func (r *readerBetweenRows) AddChatMessage(ctx context.Context, m agents.ChatMessage) (agents.ChatMessage, error) {
	got, err := r.PGStore.AddChatMessage(ctx, m)
	if err == nil {
		r.read(got)
	}
	return got, err
}

var (
	ownerAskSection = regexp.MustCompile(`<section[^>]* data-owner-ask=""[^>]*>`)
	ownerAskIDAttr  = regexp.MustCompile(` data-owner-ask-id="(\d+)"`)
)

// TestAChatReReadWhileATurnIsStoredNeverDrawsHalfOfIt: a chat re-read between
// any two rows of a turn being stored draws the turn whole or not at all, so
// the question it asked is one card, and that card names its ask.
//
// The bug (seen in the browser suite's trace): the read landed after the
// ask_owner call's row and before its result's. The card it drew named no ask,
// so the owner's tap settled nothing, and their answered card said "waiting
// for you" from then on. Red with a turn's rows stored one by one: the read
// after the tool_call row draws a card with no ask id, beside the ask's own
// card at the chat's end.
func TestAChatReReadWhileATurnIsStoredNeverDrawsHalfOfIt(t *testing.T) {
	f := newMatchFixture(t)
	f.begin(t)
	card := f.raise(t, true, "Which build should ship?", "Stable", "Beta")
	ctx := asUser(f.member)
	real := agents.NewPG(f.pool)

	draw := func() (string, ui.AgentDetailView) {
		msgs, err := real.ListRecentChatMessages(ctx, f.sess.ID, chatHistoryCap)
		if err != nil {
			t.Fatal(err)
		}
		v := ui.AgentDetailView{Name: f.chief.Name, Messages: chatLinesOf(msgs), ActiveSessionID: f.sess.ID}
		f.srv.withChatLogLive(ctx, &v, f.sess)
		body, _, err := ui.ChatLogBody(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(body), v
	}
	// check is one reader's view of the chat: the question is drawn once, by a
	// card that names the ask.
	check := func(when string) {
		body, v := draw()
		sections := ownerAskSection.FindAllString(body, -1)
		for _, s := range sections {
			if m := ownerAskIDAttr.FindStringSubmatch(s); m == nil || m[1] != fmt.Sprint(card) {
				t.Errorf("%s: a question card that does not name ask %d, so its answer settles nothing: %s", when, card, s)
			}
		}
		slot := 0
		for _, id := range turnAskIDs(v) {
			if id == card {
				slot++
			}
		}
		if len(sections)+slot != 1 {
			t.Errorf("%s: the question is drawn %d times (%d at its call, %d at the chat's end), want once", when, len(sections)+slot, len(sections), slot)
		}
	}

	reads := 0
	f.srv.ext.Agents = &readerBetweenRows{PGStore: real, read: func(m agents.ChatMessage) {
		reads++
		check(fmt.Sprintf("read after row %d (%s) was written", reads, m.Kind))
	}}
	check("before the turn is stored")
	f.srv.persistTurn(ctx, f.chief, f.sess, []agents.TurnPart{
		{Kind: "text", Content: "One question first."},
		{Kind: "tool_call", ToolID: "c_build", ToolName: askOwnerTool, Content: mBuildArgs},
		{Kind: "tool_result", ToolID: "c_build", ToolName: askOwnerTool, ToolOK: true, Content: fmt.Sprintf(`{"ask_id":%d,"asked":true}`, card)},
	})
	if reads != 3 {
		t.Fatalf("the chat was read %d times while the turn was stored, want 3: this test covers nothing", reads)
	}
	check("after the turn is stored")
	if body, _ := draw(); len(ownerAskSection.FindAllString(body, -1)) != 1 || !strings.Contains(body, "One question first.") {
		t.Error("the stored turn is not drawn whole: its text and its question at the call")
	}
}
