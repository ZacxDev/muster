package api

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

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

// TestAChatWhoseFirstTurnRetentionDeletedStillShowsTheRest: the chat
// retention sweep (chatRetention, DeleteChatMessagesOlderThan) deletes a
// chat's first turn — the one row carrying muster's header — while its later
// turns, which carry none, remain. The Chat tab still draws the rest (the
// later message as the person's bubble, its reply) and the chief/MCP reader
// still reads them: a chat with no first turn left FAILS OPEN.
//
// CONTROL: the sweep really deleted the first turn (its words are gone from
// both readers).
//
// RED at 54a052e53: with no headed row left in the whole session, the readers
// read none of it as the chat's — 0 user bubbles, and the chief read nothing.
func TestAChatWhoseFirstTurnRetentionDeletedStillShowsTheRest(t *testing.T) {
	const (
		firstWords = "Which drafts wait on me this week?"
		firstReply = "Two drafts wait on you."
		laterWords = "Post the second one tomorrow morning."
		laterReply = "Held for tomorrow at nine."
	)
	var mu sync.Mutex
	replies := []string{firstReply, laterReply}
	gw := &laneChat{reply: func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		r := replies[0]
		replies = replies[1:]
		return r, nil
	}}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	for _, text := range []string{firstWords, laterWords} {
		if rec := w.post(tChatPath, url.Values{"text": {text}}); rec.Code != http.StatusSeeOther {
			t.Fatalf("send %q: %d", text, rec.Code)
		}
		w.srv.WaitForOfficerChats()
	}
	o, _, ok := w.srv.operatorChatOfficer(1, builtinOfficerID)
	if !ok {
		t.Fatal("the officer does not chat")
	}
	chatID := officers.OperatorChatID(1, 1, builtinOfficerID)
	sys := authz.System(w.ctx)
	// The first exchange (the headed first turn and its reply) aged past
	// retention, then the real sweep.
	tag, err := w.f.pool.Exec(sys, `UPDATE chat_messages SET created_at = now() - interval '91 days'
		WHERE session_id = (SELECT id FROM chat_sessions WHERE session_key = $1) AND (content LIKE $2 || '%' OR content = $3)`,
		officers.ChatSessionKey(chatID), officers.OperatorChatHeaderStart, firstReply)
	if err != nil || tag.RowsAffected() != 2 {
		t.Fatalf("age the first exchange: %v (%d rows; want 2)", err, tag.RowsAffected())
	}
	if n, err := w.srv.ext.Agents.DeleteChatMessagesOlderThan(sys, time.Now().Add(-chatRetention)); err != nil || n < 2 {
		t.Fatalf("the retention sweep: %d deleted, %v", n, err)
	}

	log := w.chatLog()
	if n := strings.Count(log, `data-bubble="user"`); n != 1 {
		t.Errorf("the chat log draws %d user bubbles; want 1 (the later message):\n%.4000s", n, log)
	}
	for _, want := range []string{laterWords, laterReply} {
		if !strings.Contains(log, want) {
			t.Errorf("the chat log lacks %q:\n%.4000s", want, log)
		}
	}
	msgs := w.srv.operatorChatMessages(asUser(1), o, chatID, operatorChatShown)
	if len(msgs) != 2 || msgs[0].Text != laterWords || msgs[1].Text != laterReply {
		t.Errorf("the chief's reader reads %+v; want the later message and its reply", msgs)
	}
	// CONTROL: the first turn is gone.
	if strings.Contains(log, firstWords) || strings.Contains(log, firstReply) {
		t.Errorf("CONTROL: the sweep left the first exchange:\n%.4000s", log)
	}
}
