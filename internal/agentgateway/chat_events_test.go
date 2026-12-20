package agentgateway

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestChatEventsTellsTheToolsTheRuntimeRanAndChatDoesNot: a toolless turn in
// which ccd's Claude Code ran a tool of its own (a native_tool_call item) tells
// ChatEvents' caller the tool's call and result as well as the reply's text —
// what an officer's chat lane stores as the transcript's tool rows — while
// Chat's text callback, on the same stream, still hears only the text (its
// filter is for a caller that draws the stream as the reply). Both answer the
// same reply.
func TestChatEventsTellsTheToolsTheRuntimeRanAndChatDoesNot(t *testing.T) {
	const answer = "two drafts are ready"
	var log hitLog
	srv := bothTransports(t, &log, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: response.output_item.done\n")
		fmt.Fprint(w, `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"native_tool_call","call_id":"call-7","name":"Bash","arguments":"{\"command\":\"ls\"}","status":"completed","output":"drafts"}}`+"\n\n")
		fmt.Fprint(w, "event: response.output_text.delta\n")
		fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":1,\"delta\":%q}\n\n", answer)
		fmt.Fprint(w, "event: response.completed\n")
		fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":%q}]}]}}\n\n", answer)
	})
	gw := newGateway(t, srv)

	var kinds []string
	var tool agents.StreamEvent
	reply, err := gw.ChatEvents(context.Background(), fixtureAgent(), "sess-ev", "what waits?", func(ev agents.StreamEvent) {
		kinds = append(kinds, ev.Kind)
		if ev.Kind == "tool_result" {
			tool = ev
		}
	})
	if err != nil {
		t.Fatalf("ChatEvents: %v", err)
	}
	if reply != answer {
		t.Errorf("reply = %q, want %q", reply, answer)
	}
	if got := strings.Join(kinds, " "); got != "tool_call tool_result text" {
		t.Errorf("ChatEvents told %q; want the tool's call, its result, then the text", got)
	}
	if tool.ToolID != "call-7" || tool.ToolName != "Bash" || !tool.ToolOK || tool.ToolOutput != "drafts" {
		t.Errorf("the tool's result = %+v", tool)
	}

	var streamed strings.Builder
	if r2, err := gw.Chat(context.Background(), fixtureAgent(), "sess-ev", "what waits?", func(d string) { streamed.WriteString(d) }); err != nil || r2 != answer {
		t.Fatalf("Chat: %q, %v", r2, err)
	}
	if streamed.String() != answer {
		t.Errorf("Chat's text callback heard %q; want only the text %q", streamed.String(), answer)
	}
}
