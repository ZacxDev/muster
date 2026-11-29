package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// A TERMINAL'S ?session= NAMES ONE OF THIS AGENT'S CHATS, OR NOTHING.
//
// Over the live session set (chief_terminal_fakes_test.go) plus one chat of
// ANOTHER agent's (keen-wren, a claude-code lane of its own): a ?session=
// naming that chat, or garbage, is a stale link — the Terminal page and its
// socket fall back to the chief's own pick (the primary, 154, lane
// "d928b032d082"), never the other agent's lane; and a named chat whose read
// FAILS is refused 409, never replaced by another chat's CLI.

const (
	foreignSession = 7001 // keen-wren's chat
	brokenSession  = 7002 // a read that fails
)

// sessionParamAgents is the live set with a foreign chat and a broken read.
type sessionParamAgents struct{ chiefTermAgents }

func (a sessionParamAgents) GetSession(ctx context.Context, id int64) (agents.ChatSession, error) {
	switch id {
	case foreignSession:
		return agents.ChatSession{ID: foreignSession, AgentID: 7, SessionKey: "agent:keen-wren:webchat:42", Runtime: agents.SessionRuntimeClaudeCode}, nil
	case brokenSession:
		return agents.ChatSession{}, errors.New("the database is unreachable")
	}
	return a.chiefTermAgents.GetSession(ctx, id)
}

func sessionParamServer(t *testing.T, prov Provisioner) (*Server, *httptest.Server) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Notes: stubNotesStore{}, Agents: sessionParamAgents{}, SessionLiveness: stubLiveness{}, Provisioner: prov})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

// TestATerminalNamingAnotherAgentsChatOrGarbageOpensTheAgentsOwnPick: the
// socket attaches the chief's own pick, and the page links back to it.
func TestATerminalNamingAnotherAgentsChatOrGarbageOpensTheAgentsOwnPick(t *testing.T) {
	foreignLane := agents.TerminalLane(agents.CCLaneID("agent:keen-wren:webchat:42"))
	for _, param := range []string{"7001", "abc", "-3", "0", "999999"} {
		t.Run(param, func(t *testing.T) {
			ft := newFakeTerminal()
			s, ts := sessionParamServer(t, ft)
			c, _, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session="+param)
			if err != nil {
				t.Fatal(err)
			}
			readUntil(t, c, "ready")
			c.CloseNow()
			calls, _, _, _, _ := ft.snapshot()
			if len(calls) != 1 || calls[0].lane != "d928b032d082" || calls[0].lane == foreignLane {
				t.Fatalf("?session=%s attaches %+v, want the chief's own pick (d928b032d082), never %q", param, calls, foreignLane)
			}
			resp, body := chiefTermGet(t, s, ts.URL, "/agents/chief/terminal?session="+param)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("page: %d", resp.StatusCode)
			}
			if !strings.Contains(body, `href="/agents/chief?session=154"`) || strings.Contains(body, "session=7001") {
				t.Fatalf("?session=%s: the page does not link back to the chief's own pick (154)", param)
			}
		})
	}
}

// TestATerminalWhoseNamedChatCannotBeReadIsRefused: a read error on the named
// chat refuses the socket 409 and attaches nothing (it would otherwise fall
// back to another chat's CLI). The control: the same server attaches a
// readable chat.
func TestATerminalWhoseNamedChatCannotBeReadIsRefused(t *testing.T) {
	ft := newFakeTerminal()
	s, ts := sessionParamServer(t, ft)
	_, resp, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session=7002")
	if err == nil {
		t.Fatal("the socket upgraded")
	}
	if resp == nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("refused with %v, want 409", resp)
	}
	if calls, _, _, _, _ := ft.snapshot(); len(calls) != 0 {
		t.Fatalf("attached %+v", calls)
	}
	c, _, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session=154")
	if err != nil {
		t.Fatalf("control: %v", err)
	}
	defer c.CloseNow()
	readUntil(t, c, "ready")
}
