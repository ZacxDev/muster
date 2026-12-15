package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// HOW LONG EACH OF THE CHIEF'S TOOL CALLS TOOK (migration 0241,
// chat_messages.tool_ms), through the real turn runner and Postgres: a chief
// turn whose stream carries two tool calls is timed by the server's clock as
// each event arrives, stored on the tool_result rows in the same INSERT, read
// back by GET /api/agents/{name}/messages (`muster agent messages`) as toolMs,
// and drawn on the chat's collapsed step group as "2 steps · 1m55s".

// timedTurnPod is the proposal fixture's pod whose turn streams two tool
// calls, moving the server's clock between the events as a slow turn would:
// focus_search answers after 3.2 s, then fleet_list after 112 s.
type timedTurnPod struct {
	*answerTurnPod
	mu sync.Mutex
	at time.Time
}

func (p *timedTurnPod) now() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.at
}

func (p *timedTurnPod) wait(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at = p.at.Add(d)
}

func (p *timedTurnPod) ChatWithTools(ctx context.Context, _ agents.Agent, _, _, m string, _ []agents.ToolDef, _ agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	agents.MarkTurnAccepted(ctx, agents.TurnAcceptance{Lane: ownerLane})
	emit(agents.StreamEvent{Kind: "tool_call", ToolID: "call_fs", ToolName: "mcp__muster__focus_search", ToolArgs: `{"query":"ledger"}`})
	p.wait(3200 * time.Millisecond)
	emit(agents.StreamEvent{Kind: "tool_result", ToolID: "call_fs", ToolName: "mcp__muster__focus_search", ToolOK: true, ToolOutput: `{"results":[]}`})
	emit(agents.StreamEvent{Kind: "tool_call", ToolID: "call_fl", ToolName: "mcp__muster__fleet_list", ToolArgs: `{}`})
	p.wait(112 * time.Second)
	emit(agents.StreamEvent{Kind: "tool_result", ToolID: "call_fl", ToolName: "mcp__muster__fleet_list", ToolOK: true, ToolOutput: `{"sessions":[]}`})
	emit(agents.StreamEvent{Kind: "text", Text: "Nobody is on the ledger now."})
	return "Nobody is on the ledger now.", nil
}

// TestEachChiefToolCallIsTimedStoredAndShown: the turn's two tool_result rows
// carry 3200 and 112000 ms, the messages API answers them as toolMs (and no
// time on any other row), and the chat log draws "· 3.2s" and "· 1m52s" on
// the rows and "· 1m55s" on their group.
//
// RED on main: no column, no toolMs, no time drawn. RED by mutation: the
// collector given no clock in the turn runner (real time: ~0 ms each), or the
// INSERT dropping tool_ms (toolMs absent).
func TestEachChiefToolCallIsTimedStoredAndShown(t *testing.T) {
	f, answer := newProposalFixture(t)
	pod := &timedTurnPod{answerTurnPod: answer, at: time.Now().Truncate(time.Second)}
	f.srv.ext.Gateway = pod
	f.srv.now = pod.now
	sess, err := f.srv.ext.Agents.LatestOrCreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := f.srv.runUserTurn(f.asOwner, f.chief, sess, "Who is on the ledger?", nil)
	if err != nil {
		t.Fatalf("the turn: %v", err)
	}
	f.srv.persistTurn(f.asOwner, f.chief, sess, parts)

	// The messages API: `muster agent messages` prints this body.
	r := httptest.NewRequest(http.MethodGet, "/api/agents/"+f.chief.Name+"/messages?session="+itoa64(sess.ID), nil)
	r.SetPathValue("name", f.chief.Name)
	r = r.WithContext(f.asOwner)
	w := httptest.NewRecorder()
	f.srv.handleAPIAgentMessages(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("messages: HTTP %d %s", w.Code, w.Body.String())
	}
	var page struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range page.Messages {
		if ms, ok := m["toolMs"]; ok {
			got = append(got, m["kind"].(string)+" "+m["toolId"].(string)+" "+jsonNumber(ms))
		} else if m["kind"] == "tool_result" {
			got = append(got, "tool_result "+m["toolId"].(string)+" untimed")
		}
	}
	if want := []string{"tool_result call_fs 3200", "tool_result call_fl 112000"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("timed rows %q, want %q\n%s", got, want, w.Body.String())
	}

	// The chat log: the two rows and their group.
	msgs, err := f.srv.ext.Agents.ListRecentChatMessages(f.asOwner, sess.ID, chatHistoryCap)
	if err != nil {
		t.Fatal(err)
	}
	body, _, err := ui.ChatLogBody(ui.AgentDetailView{Name: f.chief.Name, Messages: chatLinesOf(msgs), ActiveSessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	for _, want := range []string{
		`data-tool-group-count="2"`,
		`data-tool-group-ms="115200"`, "· 1m55s",
		`data-tool-ms="3200"`, "· 3.2s",
		`data-tool-ms="112000"`, "· 1m52s",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the chat log lacks %q", want)
		}
	}
}

// itoa64 is n in decimal.
func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

// jsonNumber is a decoded JSON number in decimal.
func jsonNumber(v any) string { b, _ := json.Marshal(v); return string(b) }
