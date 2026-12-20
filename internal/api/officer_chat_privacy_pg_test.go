package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
)

// TestATeamMemberCannotReadAPersonsOfficerChat: a person's chat with a TEAM
// officer is a session on one of the officer's instances — a team agent,
// which every member of the team may open. A member who is not that person
// (a viewer, an operator who does not manage the officer) must not read it
// through the instance's agent routes: its log, its page (named, or as the
// agent's latest session), its session list or its session's partial. The
// person's words, the officer's reply and its tool rows each carry a canary.
// CONTROL: the same member reads the team agent's OWN chat on the same
// routes, so the routes are reachable and the canary is the scope; the
// person reads their own chat there.
//
// RED at origin/main 2f1346c58 and at b0cda763d: a viewer and an operator
// member read it on the instance's chat log (named, and as its latest
// session) and its page (named) — a pre-existing exposure that the tool
// rows made larger.
func TestATeamMemberCannotReadAPersonsOfficerChat(t *testing.T) {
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
	// Its own (non-chat) session first, then the person's (A, the team's
	// manager) chat with the officer — the newest, so the instance's page
	// would open on it.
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
	s := strconv.FormatInt(sid, 10)
	routes := []string{
		"/ui/agents/" + inst.Name + "/chat-log?session=" + s,
		"/ui/agents/" + inst.Name + "/chat-log",
		"/agents/" + inst.Name + "?session=" + s,
		"/agents/" + inst.Name,
		"/agents/" + strconv.FormatInt(inst.ID, 10) + "/sessions",
	}
	// CONTROL: the person whose chat it is still reads it there (the rule is
	// the person's, not "nobody").
	if rec := w.do(w.h, "GET", routes[0], "", cred{sessionUser: w.a.uid}); !strings.Contains(rec.Body.String(), "officer replies "+canary) {
		t.Fatalf("CONTROL: the person cannot read their own officer chat on the instance (%d)", rec.Code)
	}
	for _, who := range []isoUser{tw.v, w.b} {
		for _, p := range routes {
			rec := w.do(w.h, "GET", p, "", cred{sessionUser: who.uid})
			if strings.Contains(rec.Body.String(), canary) {
				t.Errorf("LEAK: %s (a member, not the person) GET %s → %d carries the person's officer chat", who.name, p, rec.Code)
			}
		}
		// CONTROL: the team agent's own chat is readable to them there.
		if rec := w.do(w.h, "GET", "/ui/agents/"+inst.Name+"/chat-log?session="+strconv.FormatInt(own.ID, 10), "", cred{sessionUser: who.uid}); rec.Code != http.StatusOK ||
			!strings.Contains(rec.Body.String(), "ownwork"+w.suffix) {
			t.Errorf("CONTROL: %s cannot read the instance's own chat (%d)", who.name, rec.Code)
		}
	}
}
