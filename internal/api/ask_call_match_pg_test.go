package api

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// A CALL WHOSE RESULT IS STORED EMPTY (an opencode runtime's) IS MATCHED TO
// ITS ASK BY WHAT IT ASKED (ask_call_match.go), on a real Postgres. Every
// turn's rows here are written the way muster writes them: AFTER the turn,
// once its asks are filed — so every row's time is the turn's END. RED at
// f14e1d6 (and, for attention_ask, at origin/main): the ask was the one filed
// nearest that end.

// matchFixture is a member's chief with a chat session, whose cards are
// raised straight in the store as the tools raise them.
type matchFixture struct {
	*attnFixture
	sess agents.ChatSession
}

func newMatchFixture(t *testing.T) *matchFixture {
	t.Helper()
	f := newAttnFixture(t)
	sess, err := agents.NewPG(f.pool).LatestOrCreateSession(asUser(f.member), f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	return &matchFixture{attnFixture: f, sess: sess}
}

// raise files the chief's ask: an owner card asked in the fixture's chat
// (ask_owner's), or a plain question (attention_ask's).
func (f *matchFixture) raise(t *testing.T, owner bool, question string, options ...string) int64 {
	t.Helper()
	n := attention.New{Asker: callerOfAgent(f.chief).asker, Question: question, Options: options}
	if owner {
		n.OwnerCard, n.AskedSession = true, f.sess.SessionKey
	}
	a, err := f.attn.Create(asUser(f.member), n)
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}

// backdate moves ask id's filing back by secs.
func (f *matchFixture) backdate(t *testing.T, id int64, secs int) {
	t.Helper()
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET created_at = created_at - make_interval(secs => $2) WHERE id = $1`, id, secs); err != nil {
		t.Fatal(err)
	}
}

// emptyCall is a call of tool with args whose result is stored EMPTY.
func emptyCall(tool, toolID, args string) []agents.ChatMessage {
	return []agents.ChatMessage{
		{Role: "assistant", Kind: "tool_call", ToolID: toolID, ToolName: tool, Content: args},
		{Role: "assistant", Kind: "tool_result", ToolID: toolID, ToolName: tool, ToolOK: true, Content: ""},
	}
}

// drawn stores rows as the turn's end writes them and composes the chat.
func (f *matchFixture) drawn(t *testing.T, rows ...agents.ChatMessage) ui.AgentDetailView {
	t.Helper()
	rows = append([]agents.ChatMessage{{Role: "user", Content: "Two things to settle", TypedBy: f.member}}, rows...)
	sess := addRows(t, f.pool, f.member, f.chief, rows...)
	ctx := asUser(f.member)
	msgs, err := agents.NewPG(f.pool).ListChatMessages(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	v := ui.AgentDetailView{Name: f.chief.Name, Messages: chatLinesOf(msgs), ActiveSessionID: sess.ID}
	f.srv.withChatLogLive(ctx, &v, sess)
	return v
}

const (
	mBuildArgs  = `{"question":"Which build should ship?","options":[{"label":"Stable"},{"label":"Beta"}]}`
	mRegionArgs = `{"question":"Which region should host it?","options":[{"label":"east"},{"label":"west"}]}`
)

// TestTwoQuestionsOfOneTurnKeepTheirOwnCards (a): the chief asks two
// questions in one turn; each call's card is its own question's, never
// swapped — so a tap on A's card settles A.
func TestTwoQuestionsOfOneTurnKeepTheirOwnCards(t *testing.T) {
	f := newMatchFixture(t)
	a := f.raise(t, true, "Which build should ship?", "Stable", "Beta")
	b := f.raise(t, true, "Which region should host it?", "east", "west")
	v := f.drawn(t, append(emptyCall(askOwnerTool, "c_build", mBuildArgs), emptyCall(askOwnerTool, "c_region", mRegionArgs)...)...)
	if got := v.OwnerCards["c_build"].AskID; got != a {
		t.Errorf("the build question's card is ask %d, want %d (the region card is %d)", got, a, b)
	}
	if got := v.OwnerCards["c_region"].AskID; got != b {
		t.Errorf("the region question's card is ask %d, want %d", got, b)
	}
}

// TestARefusedQuestionTakesNoOtherCard (b): an ask_owner call the tool
// refused — stored OK and EMPTY all the same — takes no card filed in its
// turn, a dispatch's approval card least of all: its call is drawn as the
// transcript's card, bound to no ask.
func TestARefusedQuestionTakesNoOtherCard(t *testing.T) {
	f := newMatchFixture(t)
	approval := f.raise(t, true, "Approve dispatch?", "Start", "Don't start")
	v := f.drawn(t, emptyCall(askOwnerTool, "c_refused", mBuildArgs)...)
	if st, ok := v.OwnerCards["c_refused"]; ok {
		t.Errorf("the refused call took card %d (the approval card is %d)", st.AskID, approval)
	}
}

// TestACardFiledEarlyInALongTurnIsItsCall (c): the card was filed half a
// minute before the turn ended and its rows were stored: still its call's.
func TestACardFiledEarlyInALongTurnIsItsCall(t *testing.T) {
	f := newMatchFixture(t)
	a := f.raise(t, true, "Which build should ship?", "Stable", "Beta")
	f.backdate(t, a, 30)
	v := f.drawn(t, emptyCall(askOwnerTool, "c_build", mBuildArgs)...)
	if got := v.OwnerCards["c_build"].AskID; got != a {
		t.Errorf("the call's card is ask %d, want %d", got, a)
	}
}

// TestAnAttentionAskWithAnEmptyResultIsItsOwnAsk is (a) and (c) for
// attention_ask (#1343's fallback, the same rule): two questions of one turn
// keep their own asks, and one filed half a minute before the rows still
// matches.
func TestAnAttentionAskWithAnEmptyResultIsItsOwnAsk(t *testing.T) {
	f := newMatchFixture(t)
	x := f.raise(t, false, "Which week is the launch?", "This week", "Next week")
	f.backdate(t, x, 30)
	y := f.raise(t, false, "Which venue should we book?", "Hall", "Roof")
	// The chief's ask_owner card with a question an attention_ask also asks:
	// never that call's ask.
	card := f.raise(t, true, "Which room should we hold?", "Small", "Large")
	v := f.drawn(t, append(append(
		emptyCall(attentionAskTool, "c_week", `{"question":"Which week is the launch?","headline":"Launch week","options":["This week","Next week"]}`),
		emptyCall(attentionAskTool, "c_venue", `{"question":"Which venue should we book?","options":["Hall","Roof"]}`)...),
		emptyCall(attentionAskTool, "c_room", `{"question":"Which room should we hold?","options":["Small","Large"]}`)...)...)
	if c, ok := v.AskCards["c_room"]; ok {
		t.Errorf("an attention_ask call took the chief's question card %d (card %d)", c.ID, card)
	}
	if got := v.AskCards["c_week"].ID; got != x {
		t.Errorf("the week question's card is ask %d, want %d (the venue ask is %d)", got, x, y)
	}
	if got := v.AskCards["c_venue"].ID; got != y {
		t.Errorf("the venue question's card is ask %d, want %d", got, y)
	}
}
