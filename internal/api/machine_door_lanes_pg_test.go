package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/officers"
)

// TestTheMachineDoorNeverListsAnotherPersonsOfficerChat: GET
// /api/agents/{name}/messages lists an officer instance's sessions (their
// titles are the person's own words) and reads one named by ?session=. Another
// person's chat with the officer — where it is, and set aside by a move (the
// real SetAsideOfficerChat) — is in neither: not in the index, and naming it is
// a 404, as a session of no agent's. CONTROL: the caller's own chat with the
// officer is listed, so the index does show lanes, and the filter is the
// person's rule.
//
// ⚠ AN INVARIANT GUARD, NOT A REPRODUCED LEAK: it builds another person's
// chat on a USER-owned instance, which production never produces (only a
// team officer's instance holds several people's chats, and no principal of
// this door reaches one). It pins the door to the agent page's rule.
// Red at origin/main 205f62f22 all the same: both of the other person's chats
// were listed, and the one named by ?session= was read.
func TestTheMachineDoorNeverListsAnotherPersonsOfficerChat(t *testing.T) {
	c := newChatPG(t)
	ensure := func(user int64) int64 {
		t.Helper()
		sess, err := c.pg.EnsureClaudeCodeSession(c.ctx, c.row.ID, officers.ChatSessionKey(officers.OperatorChatID(user, 1, offB)), "Chat")
		if err != nil {
			t.Fatal(err)
		}
		return sess.ID
	}
	// Person 2's chat, moved away (its key set aside), then person 2's chat
	// again on this instance, and the caller's (user 1's) own.
	moved := ensure(2)
	if ok, err := c.pg.SetAsideOfficerChat(c.ctx, c.row.ID, officers.ChatSessionKey(officers.OperatorChatID(2, 1, offB))); err != nil || !ok {
		t.Fatalf("set aside: %v %v", ok, err)
	}
	theirs := ensure(2)
	mine := ensure(1)

	get := func(query string) (int, map[int64]bool) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/agents/x/messages"+query, nil)
		r.SetPathValue("name", c.row.Name)
		rec := httptest.NewRecorder()
		c.s.handleAPIAgentMessages(rec, r.WithContext(c.ctx))
		var body struct {
			Sessions []struct {
				ID int64 `json:"id"`
			} `json:"sessions"`
		}
		listed := map[int64]bool{}
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("the index: %v %s", err, rec.Body.String())
			}
			for _, s := range body.Sessions {
				listed[s.ID] = true
			}
		}
		return rec.Code, listed
	}
	code, listed := get("")
	if code != http.StatusOK {
		t.Fatalf("the machine door's read: %d", code)
	}
	if !listed[mine] {
		t.Fatalf("CONTROL: the caller's own chat with the officer (%d) is not listed: %v", mine, listed)
	}
	for what, id := range map[string]int64{"where it is": theirs, "set aside by a move": moved} {
		if listed[id] {
			t.Errorf("the index lists another person's officer chat (%s, session %d)", what, id)
		}
		if code, _ := get("?session=" + strconv.FormatInt(id, 10)); code != http.StatusNotFound {
			t.Errorf("naming another person's officer chat (%s, session %d): %d; want 404", what, id, code)
		}
	}
}

// TestFocusAndTheFleetDrillNeverReadAPersonsOfficerChat: the focus tail of an
// agent (agentTail: what its focus summary is made from) and the fleet
// drill-in's last message (fleetLastMessage, with no open episode) read an
// agent's newest conversation — on a team officer's instance, as the TEAM
// (the principal both read a team agent under), whose newest session is a
// manager's chat with the officer, set aside by a move. Neither returns that
// chat's words: each reads the instance's own conversation (CONTROL: its own
// message is what they return, so they do read messages).
//
// ⚠ AT THE FUNCTIONS, NOT THROUGH A ROUTE: whether a member reaches a team
// instance's focus or drill-in by a request was not established here.
// RED at origin/main 205f62f22: both returned the manager's chat.
func TestFocusAndTheFleetDrillNeverReadAPersonsOfficerChat(t *testing.T) {
	f := newPersonChatFixtureMoved(t, true)
	ctx := f.tw.teamCtx
	own := "instance work says ownwork" + f.tw.w.suffix
	tail, err := f.tw.w.srv.agentTail(ctx, f.inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, e := range tail {
		texts = append(texts, e.Text)
	}
	joined := strings.Join(texts, "\n")
	if strings.Contains(joined, f.canary) {
		t.Errorf("the focus tail reads the manager's officer chat:\n%s", joined)
	}
	if !strings.Contains(joined, own) {
		t.Errorf("CONTROL: the focus tail does not read the instance's own conversation:\n%s", joined)
	}
	_, text, note := f.tw.w.srv.fleetLastMessage(ctx, fleetSubject{kind: chiefnudge.KindAgent, agent: f.inst})
	if strings.Contains(text, f.canary) {
		t.Errorf("the fleet drill-in's last message is the manager's officer chat: %q", text)
	}
	if text != own {
		t.Errorf("CONTROL: the fleet drill-in's last message is %q (%s); want the instance's own %q", text, note, own)
	}
}
