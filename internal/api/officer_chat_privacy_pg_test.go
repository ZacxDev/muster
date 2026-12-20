package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
)

// TestATeamMemberCannotReadAPersonsOfficerChat: a person's chat with a TEAM
// officer is a session on one of the officer's instances — a team agent,
// which every member of the team may open. A member who is not that person
// (a viewer, an operator who does not manage the officer) must not read it
// through the instance's agent routes: its log (named, or as the agent's
// latest), its page (named, or bare: its session drawer and the session it
// opens on), its notification link, or its read mark. The person's words, the
// officer's reply and its tool rows each carry a canary.
// CONTROL: the same member reads the team agent's OWN chat on the same
// routes, so the routes are reachable and the canary is the scope; the
// person reads their own chat there.
//
// The same for A's chat after a MOVE (set aside: its key
// officer-chat-moved:<id>:<key>). RED at 792c9b045 for the moved shape: the
// guards read only the original key.
//
// RED at origin/main 2f1346c58 and at b0cda763d: a viewer and an operator
// member read it on the instance's chat log (named, and as its latest
// session) and its page (named) — a pre-existing exposure that the tool
// rows made larger.
func TestATeamMemberCannotReadAPersonsOfficerChat(t *testing.T) {
	for _, moved := range []bool{false, true} {
		name := "where it is"
		if moved {
			name = "set aside by a move"
		}
		t.Run(name, func(t *testing.T) { memberCannotReadPersonChat(t, newPersonChatFixtureMoved(t, moved)) })
	}
}

func memberCannotReadPersonChat(t *testing.T, f personChatFixture) {
	tw, w, inst, own, sid, canary := f.tw, f.tw.w, f.inst, f.own, f.sid, f.canary
	s := strconv.FormatInt(sid, 10)
	routes := []string{
		"/ui/agents/" + inst.Name + "/chat-log?session=" + s,
		"/ui/agents/" + inst.Name + "/chat-log",
		"/agents/" + inst.Name + "?session=" + s,
		// The bare page: its session drawer lists the agent's chats by their
		// titles (the person's words), and it opens on its latest.
		"/agents/" + inst.Name,
	}
	// CONTROL: the person whose chat it is still reads it there (the rule is
	// the person's, not "nobody").
	if rec := w.do(w.h, "GET", routes[0], "", cred{sessionUser: w.a.uid}); !strings.Contains(rec.Body.String(), "officer replies "+canary) {
		t.Fatalf("CONTROL: the person cannot read their own officer chat on the instance (%d)", rec.Code)
	}
	// The notifications, first (opening a page may mark the instance's own
	// session read): the person's chat is neither counted nor linked; the
	// instance's own unread reply is (CONTROL: the panel lists the instance).
	for _, who := range []isoUser{tw.v, w.b} {
		body := w.do(w.h, "GET", "/ui/notifications", "", cred{sessionUser: who.uid}).Body.String()
		if strings.Contains(body, "session="+s) {
			t.Errorf("LEAK: %s's notifications link the person's officer chat:\n%.2000s", who.name, body)
		}
		if !strings.Contains(body, "session="+strconv.FormatInt(own.ID, 10)) {
			t.Errorf("CONTROL: %s's notifications do not link the instance's own session:\n%.2000s", who.name, body)
		}
	}
	for _, who := range []isoUser{tw.v, w.b} {
		for _, p := range routes {
			rec := w.do(w.h, "GET", p, "", cred{sessionUser: who.uid})
			// The bare page answers with a redirect to the session it opens
			// on: followed once, and its address read too.
			if loc := rec.Header().Get("Location"); rec.Code/100 == 3 && loc != "" {
				if strings.Contains(loc, "session="+s) {
					t.Errorf("LEAK: %s (a member, not the person) GET %s is sent to the person's officer chat (%s)", who.name, p, loc)
				}
				rec = w.do(w.h, "GET", loc, "", cred{sessionUser: who.uid})
			}
			if strings.Contains(rec.Body.String(), canary) {
				t.Errorf("LEAK: %s (a member, not the person) GET %s → %d carries the person's officer chat", who.name, p, rec.Code)
			}
		}
		// Its read mark is not theirs to set.
		if rec := w.do(w.h, "POST", "/agents/sessions/"+s+"/read", "", cred{sessionUser: who.uid}); rec.Code == http.StatusNoContent {
			t.Errorf("%s marked the person's officer chat read (204)", who.name)
		}
		// CONTROL: the team agent's own chat is readable to them there.
		if rec := w.do(w.h, "GET", "/ui/agents/"+inst.Name+"/chat-log?session="+strconv.FormatInt(own.ID, 10), "", cred{sessionUser: who.uid}); rec.Code != http.StatusOK ||
			!strings.Contains(rec.Body.String(), "ownwork"+w.suffix) {
			t.Errorf("CONTROL: %s cannot read the instance's own chat (%d)", who.name, rec.Code)
		}
	}
}

// personChatFixture is a team's officer instance (a team agent) with its own
// session, holding an unread reply, and — newer — the team manager A's chat
// with the officer: A's words, a tool call and its result, and the officer's
// reply, each carrying canary.
type personChatFixture struct {
	tw     *teamAgentWalk
	inst   agents.Agent
	own    agents.ChatSession
	sid    int64
	canary string
}

// newPersonChatFixtureMoved builds a personChatFixture; with moved, A's chat is
// set aside as a re-home leaves it (the real
// SetAsideOfficerChat: its key becomes officer-chat-moved:<id>:<key>, its
// history kept on the row).
func newPersonChatFixtureMoved(t *testing.T, moved bool) personChatFixture {
	t.Helper()
	tw := newTeamAgentWalk(t)
	w := tw.w
	const officer = "plan:team"
	canary := "occnry" + w.suffix
	as := agents.NewPG(w.pool)
	inst, err := as.Create(tw.teamCtx, agents.Agent{Name: officers.InstanceName(officer, 1) + "-" + w.suffix, DisplayName: "plan 1",
		Namespace: "ns-occ-" + w.suffix, Status: agents.StatusRunning, Kind: agents.KindClaudeCode, CCAccount: "acct",
		HooksToken: "occ-hooks-" + w.suffix})
	if err != nil {
		t.Fatal(err)
	}
	// The team's turn credential, as the walk's chief carries it: a member's
	// turn on a team agent runs as the team (turnActingContext).
	if err := as.SetGatewaySecret(tw.teamCtx, inst.ID, tw.secret); err != nil {
		t.Fatal(err)
	}
	own, err := as.LatestOrCreateSession(tw.teamCtx, inst.ID, inst.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := as.AddChatMessage(tw.teamCtx, agents.ChatMessage{AgentID: inst.ID, SessionID: own.ID, Role: "assistant", Kind: "text",
		Content: "instance work says ownwork" + w.suffix}); err != nil {
		t.Fatal(err)
	}
	key := officers.ChatSessionKey(officers.OperatorChatID(w.a.uid, tw.team, officer))
	var sid int64
	if err := w.pool.QueryRow(w.sys, `INSERT INTO chat_sessions (agent_id, owner_id, session_key, title) VALUES ($1, $2, $3, $4) RETURNING id`,
		inst.ID, tw.team, key, "person asks "+canary).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	for _, m := range []agents.ChatMessage{
		{Role: "user", Kind: "text", Content: "person asks " + canary},
		{Role: "assistant", Kind: "tool_call", ToolID: "c1", ToolName: "Bash", Content: `{"command":"cat ` + canary + `"}`},
		{Role: "assistant", Kind: "tool_result", ToolID: "c1", ToolName: "Bash", ToolOK: true, Content: "tool says " + canary},
		{Role: "assistant", Kind: "text", Content: "officer replies " + canary},
	} {
		m.AgentID, m.SessionID = inst.ID, sid
		if _, err := as.AddChatMessage(tw.teamCtx, m); err != nil {
			t.Fatal(err)
		}
	}
	if moved {
		if ok, err := as.SetAsideOfficerChat(tw.teamCtx, inst.ID, key); err != nil || !ok {
			t.Fatalf("set A's chat aside: %v %v", ok, err)
		}
	}
	// The person's chat is the instance's newest conversation.
	if _, err := w.pool.Exec(w.sys, `UPDATE chat_sessions SET updated_at = now() + interval '1 minute' WHERE id = $1`, sid); err != nil {
		t.Fatal(err)
	}
	return personChatFixture{tw: tw, inst: inst, own: own, sid: sid, canary: canary}
}

// rowsIn is how many messages session sid holds, and how many of the user's
// say text (a reply quoting it is not the message).
func (f personChatFixture) rowsIn(t *testing.T, sid int64, text string) (all, saying int) {
	t.Helper()
	if err := f.tw.w.pool.QueryRow(f.tw.w.sys, `SELECT count(*), count(*) FILTER (WHERE role = 'user' AND content LIKE '%' || $2 || '%') FROM chat_messages WHERE session_id = $1`,
		sid, text).Scan(&all, &saying); err != nil {
		t.Fatal(err)
	}
	return all, saying
}

// TestATeamMembersMessageNeverLandsInAPersonsOfficerChat: the team's shared
// room on an officer's instance is the instance's own conversation, never a
// person's chat with the officer, even when that chat is the newest. An
// operator member's message through the composer's POST and through the chat
// socket — with no session named, and naming the room — lands in the
// instance's own session; naming the person's chat is refused; and the
// person's chat never gains a row. The machine door's delivery (POST
// /api/agents/{name}/messages) picks the same session.
//
// The same for A's chat after a move: RED at 792c9b045 (the moved chat was
// the instance's latest session, so B's words landed in it).
//
// RED at 96b6295e1: the room was the agent's latest session, the person's
// chat, so B's words were stored in A's chat (2 more rows), and B's send
// naming the instance's own session was refused as "not the team room".
func TestATeamMembersMessageNeverLandsInAPersonsOfficerChat(t *testing.T) {
	for _, moved := range []bool{false, true} {
		name := "where it is"
		if moved {
			name = "set aside by a move"
		}
		t.Run(name, func(t *testing.T) { memberMessageMissesPersonChat(t, newPersonChatFixtureMoved(t, moved)) })
	}
}

func memberMessageMissesPersonChat(t *testing.T, f personChatFixture) {
	w, inst, own, sid := f.tw.w, f.inst, f.own, f.sid
	before, _ := f.rowsIn(t, sid, "")
	send := func(text, session string) int {
		form := url.Values{"text": {text}}
		if session != "" {
			form.Set("session", session)
		}
		return w.do(w.h, "POST", "/agents/"+inst.Name+"/send", form.Encode(), cred{sessionUser: w.b.uid}).Code
	}
	// A message is stored when the runtime takes it: a second one waits for
	// the turn before it (chat_busy.go), so the wait is a turn's, not a tick.
	landed := func(text string) {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for {
			if _, n := f.rowsIn(t, own.ID, text); n == 1 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("B's message %q was never stored in the instance's own session", text)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if code := send("member bare "+w.suffix, ""); code != http.StatusNoContent {
		t.Errorf("B's send with no session: %d; want 204", code)
	} else {
		landed("member bare " + w.suffix)
	}
	if code := send("member named "+w.suffix, strconv.FormatInt(own.ID, 10)); code != http.StatusNoContent {
		t.Errorf("B's send naming the instance's own session: %d; want 204 (it is the team room)", code)
	} else {
		landed("member named " + w.suffix)
	}
	if code := send("member into A "+w.suffix, strconv.FormatInt(sid, 10)); code != http.StatusForbidden {
		t.Errorf("B's send naming A's officer chat: %d; want 403", code)
	}

	// The chat socket, with no session named.
	ts := httptest.NewServer(w.h)
	t.Cleanup(ts.Close)
	h := http.Header{}
	h.Set("Cookie", sessionCookieFor(w.srv))
	h.Set(isoUserHeader, strconv.FormatInt(w.b.uid, 10))
	h.Set("Origin", ts.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/agents/"+inst.Name+"/ws", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("B dials the instance's chat socket with no session: %v (%d)", err, code)
	}
	t.Cleanup(func() { c.CloseNow() })
	go func() {
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"message","text":"member socket `+w.suffix+`"}`)); err != nil {
		t.Fatal(err)
	}
	landed("member socket " + w.suffix)

	// The machine door's delivery session (deliverySession), as the
	// instance's owner reads it: the instance's own conversation.
	room, err := w.srv.deliverySession(f.tw.teamCtx, inst)
	if err != nil || room.ID != own.ID {
		t.Errorf("the machine door's delivery session is %d (%v); want the instance's own %d", room.ID, err, own.ID)
	}

	if after, _ := f.rowsIn(t, sid, ""); after != before {
		t.Errorf("the person's officer chat went from %d to %d rows: a member's message landed in it", before, after)
	}
}

// TestThePersonChatKeyPrefixIsTheOfficersOwn: the store's mark of a person's
// chat with an officer (agents.PersonOfficerChatKeyPrefix) heads exactly the
// keys officers builds for one, and no HQ chat lane's.
func TestThePersonChatKeyPrefixIsTheOfficersOwn(t *testing.T) {
	if agents.OfficerChatKeyPrefix != officers.ChatSessionKeyPrefix {
		t.Errorf("agents.OfficerChatKeyPrefix %q is not officers.ChatSessionKeyPrefix %q", agents.OfficerChatKeyPrefix, officers.ChatSessionKeyPrefix)
	}
	person := officers.ChatSessionKey(officers.OperatorChatID(7, 3, "plan:main"))
	if !strings.HasPrefix(person, agents.PersonOfficerChatKeyPrefix) {
		t.Errorf("a person's chat key %q does not carry %q", person, agents.PersonOfficerChatKeyPrefix)
	}
	hq := officers.ChatSessionKey("c-41")
	for _, c := range []struct {
		key        string
		lane, move bool
		uid        int64
	}{
		{person, true, false, 7},
		{agents.OfficerChatMovedPrefix + "12:" + person, true, true, 7},
		{hq, true, false, 0},
		{agents.OfficerChatMovedPrefix + "9:" + hq, true, true, 0},
		{"agent:plan-1:webchat", false, false, 0},
		{"officer-chatter", false, false, 0},
		// Fail closed: a lane of no one (refused to every viewer, never latest).
		{agents.OfficerChatMovedPrefix + "x", true, true, agents.LaneOfNoOne},
		{agents.OfficerChatMovedPrefix + "abc:" + person, true, true, agents.LaneOfNoOne},
		{agents.OfficerChatMovedPrefix + "5:garbage", true, true, agents.LaneOfNoOne},
		{agents.OfficerChatMovedPrefix + "5:" + agents.OfficerChatMovedPrefix + "6:" + person, true, true, agents.LaneOfNoOne},
		{"officer-chat:operator-xyz", true, false, agents.LaneOfNoOne},
	} {
		if got := agents.ClassifySessionKey(c.key); got.Lane != c.lane || got.Moved != c.move || got.PersonUID != c.uid {
			t.Errorf("ClassifySessionKey(%q) = %+v; want lane %v moved %v person %d", c.key, got, c.lane, c.move, c.uid)
		}
	}
}

// TestAnOfficerChatLaneCannotBeMadePrimary: "Make primary" on an officer
// instance's chat with a person (a lane, agents.ClassifySessionKey) is
// refused (400), and the agent's primary does not move.
//
// RED at bc39fc425: the lane became the primary (200).
func TestAnOfficerChatLaneCannotBeMadePrimary(t *testing.T) {
	c := newChatPG(t)
	before, err := c.pg.DefaultSession(c.ctx, c.row.ID, c.row.Name)
	if err != nil {
		t.Fatal(err)
	}
	lane, err := c.pg.EnsureClaudeCodeSession(c.ctx, c.row.ID, officers.ChatSessionKey(officers.OperatorChatID(1, 1, offB)), "Chat")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/agents/x/sessions/y/default", nil)
	r.SetPathValue("id", strconv.FormatInt(c.row.ID, 10))
	r.SetPathValue("sid", strconv.FormatInt(lane.ID, 10))
	rec := httptest.NewRecorder()
	c.s.handleAgentSessionDefault(rec, r.WithContext(c.ctx))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("make primary on the person's chat: %d %s; want 400", rec.Code, rec.Body.String())
	}
	if after, err := c.pg.DefaultSession(c.ctx, c.row.ID, c.row.Name); err != nil || after.ID != before.ID {
		t.Errorf("the primary moved from %d to %d (%v)", before.ID, after.ID, err)
	}
}

// TestTheMachineDoorReadsTheSessionItDeliversTo: GET /api/agents/{name}/messages
// with no session names the session POST to the same door steers into — the
// agent's latest that is NOT an officer chat lane — even when a person's chat
// with the officer is the agent's newest session.
//
// RED at bc39fc425: it read the newest session, the person's chat.
func TestTheMachineDoorReadsTheSessionItDeliversTo(t *testing.T) {
	c := newChatPG(t)
	room, err := c.s.deliverySession(c.ctx, c.row)
	if err != nil {
		t.Fatal(err)
	}
	lane, err := c.pg.EnsureClaudeCodeSession(c.ctx, c.row.ID, officers.ChatSessionKey(officers.OperatorChatID(1, 1, offB)), "Chat")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/agents/x/messages", nil)
	r.SetPathValue("name", c.row.Name)
	rec := httptest.NewRecorder()
	c.s.handleAPIAgentMessages(rec, r.WithContext(c.ctx))
	var got struct {
		SessionID int64 `json:"sessionId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("the machine door's read: %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if got.SessionID == lane.ID || got.SessionID != room.ID {
		t.Errorf("the machine door reads session %d (the person's chat is %d); want the one it delivers to, %d", got.SessionID, lane.ID, room.ID)
	}
}
