package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
)

// A PERSON'S CHAT WITH AN OFFICER NEVER DRAWS THE INSTANCE'S START-UP PROMPT
// AS THEIR MESSAGE, through the real server and store.
//
// ⚠ THIS FILE NAMES ONLY WHAT origin/main ALREADY HAS (its routes, helpers
// and literal markup), so it compiles there and its test is shown RED against
// the code before the change, not merely absent.

// The person's words and the officer's replies (literal, pairwise distinct).
const (
	tStartupWords      = "Which drafts wait on me this week?"
	tStartupReply      = "Two drafts wait on you."
	tStartupKickReply  = "The queue has no open items, so nothing to claim."
	tStartupPromptMark = "You are officer "
)

// TestAStoredStartUpPromptIsNotDrawnAsThePersonsMessage: a person's chat
// session holding, as its FIRST row, the instance's start-up prompt (the
// kickoff an instance's first turn stored in its agent's newest session, which
// was the person's chat when the chat started the instance) — then the chat's
// first turn as the lane stores it (header, then the words), the reply, and
// the start-up prompt's own reply. The Chat tab's log draws ONE user bubble,
// the person's words, and nothing of the start-up prompt; the chief/MCP reader
// (operatorChatMessages) reads the same: the person's words first.
//
// CONTROL: before the start-up prompt is put in, the same chat draws the
// person's message as a user bubble (the bubble count is not zero by
// construction).
//
// RED at origin/main 0283b9e83: the start-up prompt was drawn as the first
// user bubble (two user bubbles), and the chief's reader read it first.
func TestAStoredStartUpPromptIsNotDrawnAsThePersonsMessage(t *testing.T) {
	gw := &laneChat{reply: func() (string, error) { return tStartupReply, nil }}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	if rec := w.post(tChatPath, url.Values{"text": {tStartupWords}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("send: %d", rec.Code)
	}
	w.srv.WaitForOfficerChats()
	const userBubble = `data-bubble="user"`
	if log := w.chatLog(); strings.Count(log, userBubble) != 1 || !strings.Contains(log, tStartupWords) {
		t.Fatalf("CONTROL: the person's sent message is not drawn as one user bubble:\n%.4000s", log)
	}

	o, _, ok := w.srv.operatorChatOfficer(1, builtinOfficerID)
	if !ok {
		t.Fatal("the officer does not chat")
	}
	chatID := officers.OperatorChatID(1, 1, builtinOfficerID)
	sys := authz.System(w.ctx)
	var agent, sess int64
	if err := w.f.pool.QueryRow(sys, `SELECT agent_id, id FROM chat_sessions WHERE session_key = $1`, officers.ChatSessionKey(chatID)).Scan(&agent, &sess); err != nil {
		t.Fatalf("the chat's session: %v", err)
	}
	// The session as an instance's kickoff left it: its start-up prompt first.
	if _, err := w.f.pool.Exec(sys, `DELETE FROM chat_messages WHERE session_id = $1`, sess); err != nil {
		t.Fatal(err)
	}
	kickoff := w.srv.officerKickoff(w.ctx, o, 1)
	if !strings.HasPrefix(kickoff, tStartupPromptMark) {
		t.Fatalf("the start-up prompt does not read as one: %.120q", kickoff)
	}
	// Stored in order, each at its own insert's time: after the turn this
	// replica holds began (withTurnShown), as the lane's rows are.
	for i, m := range []struct{ role, text string }{
		{"user", kickoff},
		{"user", officers.OperatorChatFirstTurn(o, tStartupWords)},
		{"assistant", tStartupReply},
		{"assistant", tStartupKickReply},
	} {
		if _, err := w.f.pool.Exec(sys, `INSERT INTO chat_messages (agent_id, owner_id, session_id, role, kind, content, created_at)
			VALUES ($1, 1, $2, $3, 'text', $4, clock_timestamp())`, agent, sess, m.role, m.text); err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
	}

	log := w.chatLog()
	if n := strings.Count(log, userBubble); n != 1 {
		t.Errorf("the chat log draws %d user bubbles; want 1 (the person's):\n%.4000s", n, log)
	}
	if strings.Contains(log, tStartupPromptMark) {
		t.Errorf("the chat log draws the instance's start-up prompt:\n%.4000s", log)
	}
	for _, want := range []string{tStartupWords, tStartupReply} {
		if !strings.Contains(log, want) {
			t.Errorf("the chat log lacks %q:\n%.4000s", want, log)
		}
	}

	msgs := w.srv.operatorChatMessages(asUser(1), o, chatID, operatorChatShown)
	if len(msgs) == 0 || msgs[0].Role != "user" || msgs[0].Text != tStartupWords {
		t.Errorf("the chief's reader reads %+v first; want the person's words", msgs)
	}
	for _, m := range msgs {
		if strings.Contains(m.Text, tStartupPromptMark) {
			t.Errorf("the chief's reader reads the start-up prompt: %.120q", m.Text)
		}
	}
}
